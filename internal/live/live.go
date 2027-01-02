// Package live implements GemMux's dual-generation real-time bidirectional
// audio/video proxy and governance engine:
//   - WSS /v1beta/interactions/live (gemini-live-duplex-1, gemini-live-1)
//   - WSS .../BidiGenerateContent (gemini-4-live, gemini-transcribe-live-1)
//   - 15-second real-spend pulse settlement + max-session & silence auto-cutoff
//   - Proxy-aware gating + background Watchdog for POST /v1beta/interactions/{id}:webrtc
//     and POST/DELETE /v1beta/interactions/{id}/auth_tokens
package live

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	xproxy "golang.org/x/net/proxy"

	"github.com/gemmux/gemmux/internal/affinity"
	"github.com/gemmux/gemmux/internal/catalog"
	"github.com/gemmux/gemmux/internal/config"
	"github.com/gemmux/gemmux/internal/ledger"
	"github.com/gemmux/gemmux/internal/scheduler"
	"github.com/gemmux/gemmux/internal/upstream/aistudio"
	"github.com/gemmux/gemmux/internal/upstream/proxy"
	"github.com/gemmux/gemmux/internal/upstream/vertex"
	"github.com/gemmux/gemmux/pkg/plugin"
	sdklive "github.com/gemmux/gemmux-sdk/live"
	"github.com/gemmux/gemmux-sdk/vertexnorm"
)

// ActiveSession summarizes a live WebSocket or WebRTC call for the Admin Dashboard.
type ActiveSession struct {
	SessionID      string    `json:"session_id"`
	Transport      string    `json:"transport"` // wss_live_interactions | wss_bidi | webrtc_direct
	InteractionID  string    `json:"interaction_id,omitempty"`
	TokenID        string    `json:"token_id"`
	ChannelID      string    `json:"channel_id"`
	BackendFamily  string    `json:"backend_family"`
	Model          string    `json:"model"`
	HasVideo       bool      `json:"has_video"`
	StartedAt      time.Time `json:"started_at"`
	ElapsedSeconds float64   `json:"elapsed_seconds"`
	SettledUSD     float64   `json:"settled_usd"`
}

type authTokenLease struct {
	AuthToken     string
	InteractionID string
	TokenID       string
	TokenBudget   config.BudgetConfig
	ChannelID     string
	ChannelBudget config.BudgetConfig
	Candidate     scheduler.Candidate
	Model         string
	ExpiresAt     time.Time
}

// Handler coordinates live WebSockets, WebRTC signaling, auth_tokens leases, and Watchdogs.
type Handler struct {
	cfgMgr    *config.Manager
	catalog   *catalog.Catalog
	affinity  *affinity.Store
	scheduler *scheduler.Scheduler
	ledger    *ledger.Ledger
	aistudio  *aistudio.Transport
	vertex    *vertex.Transport
	plugins   *plugin.Registry

	upgrader websocket.Upgrader

	sessMu           sync.RWMutex
	sessions         map[string]*activeSessionState
	webrtcByInteract map[string]string // interactionID -> sessionID (dedupes watchdogs)
	activeWSGlobal   int
	activeWSByToken  map[string]int

	leaseMu    sync.RWMutex
	authLeases map[string]*authTokenLease // auth_tokens/<hex> -> lease

	stopCh chan struct{}
	wg     sync.WaitGroup
}

type activeSessionState struct {
	mu             sync.Mutex
	sessionID      string
	transport      string
	interactionID  string
	tokenID        string
	channelID      string
	backendFamily  string
	model          string
	hasVideo       atomic.Bool
	startedAt      time.Time
	lastActivityAt atomic.Int64
	settledMicro   atomic.Int64
	cancel         context.CancelFunc
}

// New constructs the Live Interactions & Bidi handler.
func New(
	cfgMgr *config.Manager,
	cat *catalog.Catalog,
	aff *affinity.Store,
	sched *scheduler.Scheduler,
	led *ledger.Ledger,
	ais *aistudio.Transport,
	vtx *vertex.Transport,
	plugs *plugin.Registry,
) *Handler {
	if plugs == nil {
		plugs = plugin.NewRegistry()
	}
	h := &Handler{
		cfgMgr:    cfgMgr,
		catalog:   cat,
		affinity:  aff,
		scheduler: sched,
		ledger:    led,
		aistudio:  ais,
		vertex:    vtx,
		plugins:   plugs,
		upgrader: websocket.Upgrader{
			ReadBufferSize:  32 * 1024,
			WriteBufferSize: 32 * 1024,
		},
		sessions:         make(map[string]*activeSessionState),
		webrtcByInteract: make(map[string]string),
		activeWSByToken:  make(map[string]int),
		authLeases:       make(map[string]*authTokenLease),
		stopCh:           make(chan struct{}),
	}
	h.upgrader.CheckOrigin = h.checkOrigin
	h.wg.Add(1)
	go h.leaseSweeper()
	return h
}

const (
	defaultLiveSetupFrameLimitBytes      int64 = 64 << 10 // 64 KiB
	defaultLiveDownstreamFrameLimitBytes int64 = 16 << 20 // 16 MiB
	defaultLiveUpstreamFrameLimitBytes   int64 = 32 << 20 // 32 MiB
	defaultLiveMaxActiveSessions               = 64
	defaultLiveMaxTokenSessions                = 8
)

// checkOrigin allows requests without an Origin header (CLI / native SDKs) and
// otherwise requires the Origin host to match r.Host or an entry in live.allowed_origins.
func (h *Handler) checkOrigin(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	if r.Host != "" && strings.EqualFold(u.Host, r.Host) {
		return true
	}
	cfg := h.currentConfig(nil)
	if cfg == nil {
		return false
	}
	for _, raw := range cfg.Live.AllowedOrigins {
		allowed := strings.TrimSpace(raw)
		if allowed == "" {
			continue
		}
		if strings.Contains(allowed, "://") {
			au, aErr := url.Parse(allowed)
			if aErr == nil && au.Host != "" &&
				strings.EqualFold(u.Scheme, au.Scheme) &&
				strings.EqualFold(u.Host, au.Host) {
				return true
			}
			continue
		}
		if strings.EqualFold(u.Host, allowed) {
			return true
		}
	}
	return false
}

func (h *Handler) acquireWSSlot(cfg *config.Config, tokenID string) bool {
	maxGlobal := defaultLiveMaxActiveSessions
	maxPerToken := defaultLiveMaxTokenSessions
	if cfg != nil {
		if cfg.Live.MaxActiveSessions > 0 {
			maxGlobal = cfg.Live.MaxActiveSessions
		}
		if cfg.Live.MaxTokenSessions > 0 {
			maxPerToken = cfg.Live.MaxTokenSessions
		}
	}
	h.sessMu.Lock()
	defer h.sessMu.Unlock()
	if h.activeWSGlobal >= maxGlobal {
		return false
	}
	if tokenID != "" && h.activeWSByToken[tokenID] >= maxPerToken {
		return false
	}
	h.activeWSGlobal++
	if tokenID != "" {
		h.activeWSByToken[tokenID]++
	}
	return true
}

func (h *Handler) releaseWSSlot(tokenID string) {
	h.sessMu.Lock()
	defer h.sessMu.Unlock()
	if h.activeWSGlobal > 0 {
		h.activeWSGlobal--
	}
	if tokenID != "" {
		if cur := h.activeWSByToken[tokenID]; cur <= 1 {
			delete(h.activeWSByToken, tokenID)
		} else {
			h.activeWSByToken[tokenID] = cur - 1
		}
	}
}

// Close cancels all active live sessions and WebRTC watchdogs and waits for goroutines to exit.
func (h *Handler) Close() {
	if h == nil {
		return
	}
	select {
	case <-h.stopCh:
	default:
		close(h.stopCh)
	}
	h.sessMu.RLock()
	cancels := make([]context.CancelFunc, 0, len(h.sessions))
	for _, s := range h.sessions {
		if s.cancel != nil {
			cancels = append(cancels, s.cancel)
		}
	}
	h.sessMu.RUnlock()
	for _, c := range cancels {
		c()
	}
	h.wg.Wait()
}

func (h *Handler) leaseSweeper() {
	defer h.wg.Done()
	ticker := time.NewTicker(1 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-h.stopCh:
			return
		case now := <-ticker.C:
			utcNow := now.UTC()
			h.leaseMu.Lock()
			for k, l := range h.authLeases {
				if utcNow.After(l.ExpiresAt) {
					delete(h.authLeases, k)
				}
			}
			h.leaseMu.Unlock()
		}
	}
}

// ResolveAuthToken validates an ephemeral auth_tokens/<hex> minted through GemMux.
func (h *Handler) ResolveAuthToken(token string) (*authTokenLease, bool) {
	t := strings.TrimSpace(token)
	if t == "" {
		return nil, false
	}
	h.leaseMu.RLock()
	l, ok := h.authLeases[t]
	h.leaseMu.RUnlock()
	if !ok || time.Now().UTC().After(l.ExpiresAt) {
		return nil, false
	}
	return l, true
}

// HandleWebSocket upgrades and proxies both WSS /v1beta/interactions/live and BidiGenerateContent.
func (h *Handler) HandleWebSocket(w http.ResponseWriter, r *http.Request, cfg *config.Config, tok *config.ClientToken, mode sdklive.Mode) {
	cfg = h.currentConfig(cfg)

	// Pre-upgrade model allowlist check when a model query parameter is provided.
	if queryModel := strings.TrimSpace(r.URL.Query().Get("model")); queryModel != "" {
		if _, err := h.catalog.ResolveModel(cfg, tok, queryModel); err != nil {
			status := http.StatusForbidden
			if errors.Is(err, catalog.ErrModelNotEnabled) {
				status = http.StatusNotFound
			}
			writeJSONErr(w, status, err.Error())
			return
		}
	}

	var tokenID string
	if tok != nil {
		tokenID = tok.ID
	}
	if !h.acquireWSSlot(cfg, tokenID) {
		writeJSONErr(w, http.StatusTooManyRequests, "active live websocket session limit exceeded")
		return
	}
	defer h.releaseWSSlot(tokenID)

	downConn, err := h.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer downConn.Close()

	// 1. Read the first setup JSON frame from downstream client under a strict setup cap.
	setupLimit := defaultLiveSetupFrameLimitBytes
	if cfg != nil && cfg.Live.MaxDownstreamFrameBytes > 0 && cfg.Live.MaxDownstreamFrameBytes < setupLimit {
		setupLimit = cfg.Live.MaxDownstreamFrameBytes
	}
	downConn.SetReadLimit(setupLimit)
	_ = downConn.SetReadDeadline(time.Now().Add(30 * time.Second))
	firstMsgType, firstFrame, err := downConn.ReadMessage()
	if err != nil {
		return
	}
	_ = downConn.SetReadDeadline(time.Time{})

	requestedModel := sdklive.ExtractFirstFrameModel(mode, firstFrame)
	if requestedModel == "" {
		requestedModel = strings.TrimSpace(r.URL.Query().Get("model"))
	}
	if requestedModel == "" {
		if mode == sdklive.ModeLiveInteractions {
			requestedModel = "gemini-live-duplex-1"
		} else {
			_ = downConn.WriteControl(websocket.CloseMessage,
				websocket.FormatCloseMessage(websocket.ClosePolicyViolation, "missing setup.model in first frame"),
				time.Now().Add(2*time.Second))
			return
		}
	}

	resolved, err := h.catalog.ResolveModel(cfg, tok, requestedModel)
	if err != nil {
		_ = downConn.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.ClosePolicyViolation, err.Error()),
			time.Now().Add(2*time.Second))
		return
	}

	// 2. Select upstream candidate (honoring token pinned_upstream) and reserve fixed concurrency deposit.
	cand, err := h.scheduler.Select(cfg, scheduler.SelectConstraints{
		UpstreamModel:   resolved.UpstreamModel,
		AllowedBackends: resolved.Config.Backends,
		PinChannelID:    strings.TrimSpace(tok.PinnedUpstream),
	})
	if err != nil {
		_ = downConn.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseTryAgainLater, err.Error()),
			time.Now().Add(2*time.Second))
		return
	}

	var chBudget config.BudgetConfig
	var proxyURL, aiBase, apiKey, vtxProj, vtxLoc, bearer string
	if cand.BackendFamily == "vertex" {
		chBudget = cand.VertexChannel.Budget
		proxyURL = cand.VertexChannel.ProxyURL
		vtxProj = cand.VertexChannel.ProjectID
		vtxLoc = vertexnorm.RegionForModel(resolved.UpstreamModel, cand.VertexChannel.DefaultLocation)
		if strings.EqualFold(cand.VertexChannel.AuthType, "express") {
			apiKey = cand.VertexChannel.ExpressAPIKey
		} else {
			bearer, err = h.vertex.AccessToken(r.Context(), cand.VertexChannel)
			if err != nil {
				_ = downConn.WriteControl(websocket.CloseMessage,
					websocket.FormatCloseMessage(websocket.CloseInternalServerErr, "vertex oauth failed"),
					time.Now().Add(2*time.Second))
				return
			}
		}
	} else {
		chBudget = cand.AIStudioChannel.Budget
		proxyURL = cand.AIStudioChannel.ProxyURL
		aiBase = cand.AIStudioChannel.BaseURL
		apiKey = cand.AIStudioKey.APIKey
	}

	deposit := resolved.DepositMicroUSD
	if cand.IsFreeTier {
		deposit = 0
	}
	lease, err := h.ledger.Reserve(tok.ID, cand.ChannelID, deposit, false, tok.Budget, chBudget)
	if err != nil {
		_ = downConn.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.ClosePolicyViolation, err.Error()),
			time.Now().Add(2*time.Second))
		return
	}
	defer lease.Release()

	// 3. Rewrite first frame model/Vertex path and dial upstream via proxy-aware WebSocket dialer.
	rewrittenFirst, _, err := sdklive.RewriteFirstFrameModel(mode, firstFrame, cand.BackendFamily, vtxProj, vtxLoc, resolved.UpstreamModel)
	if err == nil {
		firstFrame = rewrittenFirst
	}

	authTokenParam := strings.TrimSpace(r.URL.Query().Get("auth_token"))
	upURL, upHeaders, err := sdklive.BuildUpstreamWSURL(mode, cand.BackendFamily, aiBase, vtxProj, vtxLoc, apiKey, bearer, authTokenParam, r.URL.RawQuery)
	if err != nil {
		return
	}

	dialer, err := buildWSDialer(proxyURL)
	if err != nil {
		return
	}
	upConn, _, err := dialer.DialContext(r.Context(), upURL, upHeaders)
	if err != nil {
		h.scheduler.ReportFailure(cand, http.StatusBadGateway, nil, []byte(proxy.SanitizeError(err)))
		_ = downConn.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseInternalServerErr, "upstream ws dial failed"),
			time.Now().Add(2*time.Second))
		return
	}
	defer upConn.Close()

	// Forward rewritten setup frame immediately.
	if err := upConn.WriteMessage(firstMsgType, firstFrame); err != nil {
		return
	}

	// 4. Register live session & start 15-second real-spend pulse + max duration / silence cutoff.
	sessCtx, cancel := context.WithCancel(r.Context())
	defer cancel()

	sessID := "live_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
	now := time.Now().UTC()
	transportTag := "wss_bidi"
	if mode == sdklive.ModeLiveInteractions {
		transportTag = "wss_live_interactions"
	}
	state := &activeSessionState{
		sessionID:     sessID,
		transport:     transportTag,
		tokenID:       tok.ID,
		channelID:     cand.ChannelID,
		backendFamily: cand.BackendFamily,
		model:         resolved.UpstreamModel,
		startedAt:     now,
		cancel:        cancel,
	}
	state.lastActivityAt.Store(now.Unix())
	h.registerSession(state)
	defer h.unregisterSession(sessID)

	var upWriteMu, downWriteMu sync.Mutex
	var prevPromptTok, prevCachedTok, prevOutTok, prevThinkTok atomic.Int64

	pulseInterval := time.Duration(cfg.Live.BillingPulseSec) * time.Second
	maxDuration := time.Duration(cfg.Live.MaxSessionMinutes) * time.Minute
	silenceLimit := time.Duration(cfg.Live.SilenceTimeoutSec) * time.Second

	terminateGracefully := func(reason string) {
		state.mu.Lock()
		iid := state.interactionID
		state.mu.Unlock()
		if mode == sdklive.ModeLiveInteractions {
			upWriteMu.Lock()
			_ = upConn.WriteMessage(websocket.TextMessage, sdklive.BuildCompleteFrame(iid))
			upWriteMu.Unlock()
		}
		downWriteMu.Lock()
		_ = downConn.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.ClosePolicyViolation, reason),
			time.Now().Add(2*time.Second))
		downWriteMu.Unlock()
		cancel()
		_ = upConn.Close()
		_ = downConn.Close()
	}

	// Background 15s real-spend pulse & duration/silence watchdog goroutine.
	go func() {
		ticker := time.NewTicker(pulseInterval)
		defer ticker.Stop()
		lastTick := now
		for {
			select {
			case <-sessCtx.Done():
				return
			case tickNow := <-ticker.C:
				elapsedPulse := tickNow.Sub(lastTick).Seconds()
				lastTick = tickNow

				// Compute real already-elapsed duration cost for this tick.
				um := catalog.UsageMetrics{
					Model:      resolved.UpstreamModel,
					IsFreeTier: cand.IsFreeTier,
				}
				if state.hasVideo.Load() {
					um.LiveVideoSeconds = elapsedPulse
				} else {
					um.LiveAudioSeconds = elapsedPulse
				}
				deltaCost := h.catalog.CalculateCostMicroUSD(cfg, um)
				if deltaCost > 0 {
					state.settledMicro.Add(deltaCost)
					if h.ledger.RecordIncrementalSpend(tok.ID, cand.ChannelID, deltaCost, tok.Budget, chBudget) {
						terminateGracefully("hard spend budget exceeded")
						return
					}
				}

				if maxDuration > 0 && tickNow.Sub(now) >= maxDuration {
					terminateGracefully("max live session duration exceeded")
					return
				}
				lastAct := time.Unix(state.lastActivityAt.Load(), 0)
				if silenceLimit > 0 && tickNow.Sub(lastAct) >= silenceLimit {
					terminateGracefully("live session silence timeout")
					return
				}
			}
		}
	}()

	// 5. Bidirectional zero-copy pumps (Client <-> Upstream) with bounded frame limits.
	downLimit := defaultLiveDownstreamFrameLimitBytes
	upLimit := defaultLiveUpstreamFrameLimitBytes
	if cfg != nil {
		if cfg.Live.MaxDownstreamFrameBytes > 0 {
			downLimit = cfg.Live.MaxDownstreamFrameBytes
		}
		if cfg.Live.MaxUpstreamFrameBytes > 0 {
			upLimit = cfg.Live.MaxUpstreamFrameBytes
		}
	}
	downConn.SetReadLimit(downLimit)
	upConn.SetReadLimit(upLimit)

	// Closing both sockets on either pump's exit guarantees one-sided disconnects
	// immediately unblock the peer ReadMessage and release leases without hanging.
	var closeOnce sync.Once
	closeBoth := func() {
		closeOnce.Do(func() {
			cancel()
			_ = upConn.Close()
			_ = downConn.Close()
		})
	}
	defer closeBoth()

	var wg sync.WaitGroup
	wg.Add(2)

	// Client -> Upstream
	go func() {
		defer wg.Done()
		defer closeBoth()
		for {
			mt, payload, err := downConn.ReadMessage()
			if err != nil {
				// Proactively send interaction.complete upstream on unexpected client
				// disconnect so continuous rendering models (e.g. genie-4 at $0.10/sec)
				// stop server-side billing immediately.
				if mode == sdklive.ModeLiveInteractions {
					state.mu.Lock()
					iid := state.interactionID
					state.mu.Unlock()
					upWriteMu.Lock()
					_ = upConn.SetWriteDeadline(time.Now().Add(2 * time.Second))
					_ = upConn.WriteMessage(websocket.TextMessage, sdklive.BuildCompleteFrame(iid))
					upWriteMu.Unlock()
				}
				return
			}
			if mt == websocket.TextMessage {
				hasVid, active := sdklive.TapClientFrame(payload)
				if hasVid {
					state.hasVideo.Store(true)
				}
				if active {
					state.lastActivityAt.Store(time.Now().UTC().Unix())
				}
			}
			if len(h.plugins.List()) > 0 {
				_ = h.plugins.RunWebSocketFrame(sessCtx, &plugin.WebSocketFrameContext{
					SessionID:   sessID,
					Direction:   "client_to_upstream",
					MessageType: mt,
					Payload:     payload,
				})
			}
			upWriteMu.Lock()
			wErr := upConn.WriteMessage(mt, payload)
			upWriteMu.Unlock()
			if wErr != nil {
				return
			}
		}
	}()

	// Upstream -> Client
	go func() {
		defer wg.Done()
		defer closeBoth()
		for {
			mt, payload, err := upConn.ReadMessage()
			if err != nil {
				return
			}
			if mt == websocket.TextMessage {
				tel := sdklive.TapServerFrame(payload)
				if tel.InteractionID != "" {
					state.mu.Lock()
					state.interactionID = tel.InteractionID
					state.mu.Unlock()
				}
				// Incrementally settle delta background thinking/tool tokens as they arrive.
				dPrompt := maxDelta(&prevPromptTok, tel.PromptTokens)
				dCached := maxDelta(&prevCachedTok, tel.CachedTokens)
				dOut := maxDelta(&prevOutTok, tel.OutputTokens)
				dThink := maxDelta(&prevThinkTok, tel.ThinkingTokens)
				if dPrompt > 0 || dOut > 0 || dThink > 0 {
					tokCost := h.catalog.CalculateCostMicroUSD(cfg, catalog.UsageMetrics{
						Model:          resolved.UpstreamModel,
						PromptTokens:   dPrompt,
						CachedTokens:   dCached,
						OutputTokens:   dOut,
						ThinkingTokens: dThink,
						IsFreeTier:     cand.IsFreeTier,
					})
					if tokCost > 0 {
						state.settledMicro.Add(tokCost)
						if h.ledger.RecordIncrementalSpend(tok.ID, cand.ChannelID, tokCost, tok.Budget, chBudget) {
							terminateGracefully("hard spend budget exceeded")
							return
						}
					}
				}
			}
			if len(h.plugins.List()) > 0 {
				_ = h.plugins.RunWebSocketFrame(sessCtx, &plugin.WebSocketFrameContext{
					SessionID:   sessID,
					Direction:   "upstream_to_client",
					MessageType: mt,
					Payload:     payload,
				})
			}
			downWriteMu.Lock()
			wErr := downConn.WriteMessage(mt, payload)
			downWriteMu.Unlock()
			if wErr != nil {
				return
			}
		}
	}()

	wg.Wait()

	// Final audit log entry (incremental costs were already added to spend buckets; record delta=0 to avoid double-billing).
	totalSec := time.Since(now).Seconds()
	entry := ledger.UsageLogEntry{
		RequestID:      sessID,
		TokenID:        tok.ID,
		ChannelID:      cand.ChannelID,
		BackendFamily:  cand.BackendFamily,
		Model:          resolved.UpstreamModel,
		ServiceTier:    "standard",
		PromptTokens:   prevPromptTok.Load(),
		CachedTokens:   prevCachedTok.Load(),
		OutputTokens:   prevOutTok.Load(),
		ThinkingTokens: prevThinkTok.Load(),
		CostMicroUSD:   0, // Already incrementally added to spend buckets on each 15s pulse.
		StatusCode:     http.StatusSwitchingProtocols,
		LatencyMS:      time.Since(now).Milliseconds(),
	}
	if state.hasVideo.Load() {
		entry.LiveVideoSeconds = totalSec
	} else {
		entry.LiveAudioSeconds = totalSec
	}
	lease.Settle(entry)
}

// HandleWebRTCAuthToken handles POST /v1beta/interactions/{id}/auth_tokens and DELETE .../auth_tokens/{token}.
// Records the minted ephemeral token lease so WebRTC calls can be authenticated & monitored by Watchdog.
func (h *Handler) HandleWebRTCAuthToken(w http.ResponseWriter, r *http.Request, cfg *config.Config, tok *config.ClientToken, interactionID string) {
	cfg = h.currentConfig(cfg)
	rec, ok := h.affinity.Get(interactionID)
	if !ok || (tok != nil && rec.TokenID != "" && rec.TokenID != tok.ID) {
		writeJSONErr(w, http.StatusNotFound, "interaction not found in GemMux affinity store")
		return
	}
	cand, err := h.scheduler.Select(cfg, scheduler.SelectConstraints{
		PinBackendFamily: rec.BackendFamily,
		PinProjectID:     rec.ProjectID,
		PinChannelID:     rec.ChannelID,
	})
	if err != nil {
		writeJSONErr(w, http.StatusServiceUnavailable, err.Error())
		return
	}

	if r.Method == http.MethodPost && !h.isWebRTCAllowed(cfg, cand) {
		writeJSONErr(w, http.StatusUnprocessableEntity,
			"WebRTC direct mode is disabled on proxied channels (UDP RTP cannot traverse SOCKS5/HTTP proxy); connect via WSS /v1beta/interactions/live instead")
		return
	}

	var tokenID string
	var tokBudget config.BudgetConfig
	if tok != nil {
		tokenID = tok.ID
		tokBudget = tok.Budget
	} else {
		tokenID = rec.TokenID
	}
	if liveBudget, active, found := resolveTokenState(cfg, tokenID); found {
		if !active {
			writeJSONErr(w, http.StatusUnauthorized, "client token has been revoked or disabled")
			return
		}
		tokBudget = liveBudget
	}
	chBudget := resolveChannelBudget(cfg, cand, cand.ChannelID)

	if r.Method == http.MethodPost && h.ledger != nil {
		deposit := h.webrtcDepositMicroUSD(cfg, "gemini-live-duplex-1", cand.IsFreeTier)
		mintLease, err := h.ledger.Reserve(tokenID, cand.ChannelID, deposit, false, tokBudget, chBudget)
		if err != nil {
			writeReserveErr(w, err)
			return
		}
		defer mintLease.Release()
	}

	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	resp, err := h.forwardHTTP(r.Context(), cand, r.Method, r.URL.Path, r.URL.RawQuery, r.Header, body)
	if err != nil {
		writeJSONErr(w, http.StatusBadGateway, proxy.SanitizeError(err))
		return
	}
	defer resp.Body.Close()
	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))

	if r.Method == http.MethodDelete && resp.StatusCode >= 200 && resp.StatusCode < 300 {
		h.revokeLocalAuthToken(interactionID, r.URL.Path)
	}

	if r.Method == http.MethodPost && resp.StatusCode >= 200 && resp.StatusCode < 300 {
		var minted struct {
			Token string `json:"token"`
			Name  string `json:"name"`
		}
		_ = json.Unmarshal(respBytes, &minted)
		authTok := minted.Token
		if authTok == "" {
			authTok = minted.Name
		}
		if authTok != "" {
			lease := &authTokenLease{
				AuthToken:     authTok,
				InteractionID: interactionID,
				TokenID:       tokenID,
				TokenBudget:   tokBudget,
				ChannelID:     cand.ChannelID,
				ChannelBudget: chBudget,
				Candidate:     cand,
				Model:         "gemini-live-duplex-1",
				ExpiresAt:     time.Now().UTC().Add(time.Duration(cfg.Live.MaxSessionMinutes) * time.Minute),
			}
			h.leaseMu.Lock()
			h.authLeases[authTok] = lease
			h.leaseMu.Unlock()
		}
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(respBytes)
}

// HandleWebRTCSignaling handles POST /v1beta/interactions/{id}:webrtc, enforcing
// proxy-aware gating, pre-flight ledger reservation, and spawning a background Watchdog
// that holds the concurrency lease and revokes auth_tokens / cancels the interaction
// upstream if budget, token status, or max duration is reached.
func (h *Handler) HandleWebRTCSignaling(w http.ResponseWriter, r *http.Request, cfg *config.Config, interactionID string) {
	cfg = h.currentConfig(cfg)
	authTok := strings.TrimSpace(r.URL.Query().Get("auth_token"))
	if authTok == "" {
		authTok = strings.TrimSpace(r.Header.Get("x-goog-api-key"))
	}
	lease, ok := h.ResolveAuthToken(authTok)
	if !ok {
		writeJSONErr(w, http.StatusUnauthorized, "invalid or expired interaction auth_token")
		return
	}
	if lease.InteractionID != interactionID {
		writeJSONErr(w, http.StatusForbidden, "auth_token is not bound to this interaction")
		return
	}
	tokBudget, active, _ := resolveTokenState(cfg, lease.TokenID)
	if !active {
		writeJSONErr(w, http.StatusUnauthorized, "client token has been revoked or disabled")
		return
	}
	if !h.isWebRTCAllowed(cfg, lease.Candidate) {
		writeJSONErr(w, http.StatusUnprocessableEntity,
			"WebRTC UDP direct mode is disabled on proxied channels; use WSS /v1beta/interactions/live")
		return
	}

	chBudget := resolveChannelBudget(cfg, lease.Candidate, lease.ChannelID)
	var ledgerLease *ledger.Lease
	if h.ledger != nil {
		deposit := h.webrtcDepositMicroUSD(cfg, lease.Model, lease.Candidate.IsFreeTier)
		var err error
		ledgerLease, err = h.ledger.Reserve(lease.TokenID, lease.ChannelID, deposit, false, tokBudget, chBudget)
		if err != nil {
			writeReserveErr(w, err)
			return
		}
	}
	transferred := false
	defer func() {
		if !transferred && ledgerLease != nil {
			ledgerLease.Release()
		}
	}()

	sdpOffer, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	resp, err := h.forwardHTTP(r.Context(), lease.Candidate, http.MethodPost, r.URL.Path, r.URL.RawQuery, r.Header, sdpOffer)
	if err != nil {
		writeJSONErr(w, http.StatusBadGateway, proxy.SanitizeError(err))
		return
	}
	defer resp.Body.Close()
	answer, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		transferred = h.startWebRTCWatchdog(cfg, lease, ledgerLease)
	}

	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(answer)
}

func (h *Handler) startWebRTCWatchdog(cfg *config.Config, lease *authTokenLease, ledgerLease *ledger.Lease) bool {
	cfg = h.currentConfig(cfg)
	sessCtx, cancel := context.WithCancel(context.Background())
	sessID := "webrtc_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:14]
	now := time.Now().UTC()
	state := &activeSessionState{
		sessionID:     sessID,
		transport:     "webrtc_direct",
		interactionID: lease.InteractionID,
		tokenID:       lease.TokenID,
		channelID:     lease.ChannelID,
		backendFamily: lease.Candidate.BackendFamily,
		model:         lease.Model,
		startedAt:     now,
		cancel:        cancel,
	}

	// Deduplicate WebRTC watchdogs per interactionID so repeated signaling cannot double-bill
	// or leak concurrency slots/deposits.
	h.sessMu.Lock()
	if _, exists := h.webrtcByInteract[lease.InteractionID]; exists {
		h.sessMu.Unlock()
		cancel()
		ledgerLease.Release()
		return false
	}
	h.sessions[state.sessionID] = state
	h.webrtcByInteract[lease.InteractionID] = state.sessionID
	h.sessMu.Unlock()

	h.wg.Add(1)
	go func() {
		defer h.wg.Done()
		defer ledgerLease.Release()
		defer func() {
			h.sessMu.Lock()
			delete(h.sessions, sessID)
			if h.webrtcByInteract[lease.InteractionID] == sessID {
				delete(h.webrtcByInteract, lease.InteractionID)
			}
			h.sessMu.Unlock()
		}()
		defer cancel()

		settleSession := func(statusCode int) {
			if ledgerLease == nil {
				return
			}
			ledgerLease.Settle(ledger.UsageLogEntry{
				RequestID:        sessID,
				TokenID:          lease.TokenID,
				ChannelID:        lease.ChannelID,
				BackendFamily:    lease.Candidate.BackendFamily,
				Model:            lease.Model,
				ServiceTier:      "standard",
				LiveAudioSeconds: time.Since(now).Seconds(),
				CostMicroUSD:     0, // Already incrementally added to spend buckets on each pulse.
				StatusCode:       statusCode,
				LatencyMS:        time.Since(now).Milliseconds(),
			})
		}

		pulse := time.Duration(cfg.Live.BillingPulseSec) * time.Second
		if pulse <= 0 {
			pulse = 15 * time.Second
		}
		maxDur := time.Duration(cfg.Live.MaxSessionMinutes) * time.Minute
		ticker := time.NewTicker(pulse)
		defer ticker.Stop()

		pollFinished := func() bool {
			pollCtx, pCancel := context.WithTimeout(sessCtx, 5*time.Second)
			defer pCancel()
			resp, err := h.forwardHTTP(pollCtx, lease.Candidate, http.MethodGet, "/v1beta/interactions/"+lease.InteractionID, "", nil, nil)
			if err != nil || resp == nil {
				return false
			}
			b, readErr := io.ReadAll(io.LimitReader(resp.Body, 128<<10))
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusNotFound {
				return true
			}
			if readErr != nil {
				return false
			}
			st, _ := vertexnorm.ExtractTopLevelStringField(b, "status")
			return st == "completed" || st == "cancelled" || st == "failed"
		}

		lastTick := now
		for {
			select {
			case <-h.stopCh:
				return
			case <-sessCtx.Done():
				return
			case tickNow := <-ticker.C:
				if pollFinished() {
					settleSession(http.StatusOK)
					return
				}

				liveCfg := h.currentConfig(cfg)
				tokBudget, tokActive, _ := resolveTokenState(liveCfg, lease.TokenID)
				if !tokActive {
					h.revokeWebRTCUpstream(lease)
					settleSession(http.StatusUnauthorized)
					return
				}
				chBudget := resolveChannelBudget(liveCfg, lease.Candidate, lease.ChannelID)

				deltaSec := tickNow.Sub(lastTick).Seconds()
				lastTick = tickNow
				deltaCost := h.catalog.CalculateCostMicroUSD(liveCfg, catalog.UsageMetrics{
					Model:            lease.Model,
					LiveAudioSeconds: deltaSec,
					IsFreeTier:       lease.Candidate.IsFreeTier,
				})
				budgetHit := false
				if deltaCost > 0 {
					state.settledMicro.Add(deltaCost)
					if h.ledger != nil {
						budgetHit = h.ledger.RecordIncrementalSpend(lease.TokenID, lease.ChannelID, deltaCost, tokBudget, chBudget)
					}
				}

				liveMaxDur := maxDur
				if liveCfg != nil && liveCfg.Live.MaxSessionMinutes > 0 {
					liveMaxDur = time.Duration(liveCfg.Live.MaxSessionMinutes) * time.Minute
				}
				if budgetHit || (liveMaxDur > 0 && tickNow.Sub(now) >= liveMaxDur) {
					// Remote WebRTC hard cutoff: revoke ephemeral auth_token + cancel interaction upstream!
					h.revokeWebRTCUpstream(lease)
					settleSession(http.StatusOK)
					return
				}
			}
		}
	}()
	return true
}

func (h *Handler) currentConfig(fallback *config.Config) *config.Config {
	if h != nil && h.cfgMgr != nil {
		if liveCfg := h.cfgMgr.Get(); liveCfg != nil {
			return liveCfg
		}
	}
	return fallback
}

func resolveTokenState(cfg *config.Config, tokenID string) (config.BudgetConfig, bool, bool) {
	if tokenID == "" {
		return config.BudgetConfig{}, true, false
	}
	if cfg == nil {
		return config.BudgetConfig{}, false, false
	}
	for i := range cfg.Tokens {
		if cfg.Tokens[i].ID == tokenID {
			return cfg.Tokens[i].Budget, cfg.Tokens[i].Enabled, true
		}
	}
	return config.BudgetConfig{}, false, false
}

func resolveChannelBudget(cfg *config.Config, cand scheduler.Candidate, channelID string) config.BudgetConfig {
	if cfg != nil && channelID != "" {
		if cand.BackendFamily == "vertex" || cand.BackendFamily == "" {
			for i := range cfg.Upstreams.Vertex {
				if cfg.Upstreams.Vertex[i].ID == channelID {
					return cfg.Upstreams.Vertex[i].Budget
				}
			}
		}
		if cand.BackendFamily != "vertex" {
			for i := range cfg.Upstreams.AIStudio {
				if cfg.Upstreams.AIStudio[i].ID == channelID {
					return cfg.Upstreams.AIStudio[i].Budget
				}
			}
		}
	}
	if cand.VertexChannel != nil {
		return cand.VertexChannel.Budget
	}
	if cand.AIStudioChannel != nil {
		return cand.AIStudioChannel.Budget
	}
	return config.BudgetConfig{}
}

func (h *Handler) webrtcDepositMicroUSD(cfg *config.Config, model string, isFreeTier bool) int64 {
	if isFreeTier {
		return 0
	}
	if model == "" {
		model = "gemini-live-duplex-1"
	}
	var override *config.PricingOverride
	var depositOverride *float64
	if cfg != nil {
		for i := range cfg.Models {
			if strings.EqualFold(cfg.Models[i].UpstreamModel, model) || strings.EqualFold(cfg.Models[i].ID, model) {
				override = cfg.Models[i].Pricing
				depositOverride = cfg.Models[i].DepositUSD
				break
			}
		}
	}
	if depositOverride != nil && *depositOverride >= 0 {
		return catalog.USDToMicro(*depositOverride)
	}
	if h.catalog == nil {
		return 0
	}
	spec := h.catalog.PricingFor(model, override)
	return catalog.USDToMicro(spec.DepositUSD)
}

func writeReserveErr(w http.ResponseWriter, err error) {
	if errors.Is(err, ledger.ErrBudgetExceeded) || errors.Is(err, ledger.ErrConcurrencyExceeded) {
		writeJSONErr(w, http.StatusTooManyRequests, err.Error())
		return
	}
	writeJSONErr(w, http.StatusServiceUnavailable, err.Error())
}

func (h *Handler) revokeLocalAuthToken(interactionID, reqPath string) {
	idx := strings.Index(reqPath, "/auth_tokens/")
	suffix := ""
	if idx >= 0 {
		suffix = strings.Trim(reqPath[idx+len("/auth_tokens/"):], "/")
	}
	h.leaseMu.Lock()
	for k, l := range h.authLeases {
		if l.InteractionID != interactionID {
			continue
		}
		if suffix == "" || k == suffix || strings.TrimPrefix(k, "auth_tokens/") == suffix {
			delete(h.authLeases, k)
		}
	}
	h.leaseMu.Unlock()
}

func (h *Handler) revokeWebRTCUpstream(lease *authTokenLease) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	h.leaseMu.Lock()
	delete(h.authLeases, lease.AuthToken)
	h.leaseMu.Unlock()

	tokSuffix := strings.TrimPrefix(lease.AuthToken, "auth_tokens/")
	delPath := fmt.Sprintf("/v1beta/interactions/%s/auth_tokens/%s", lease.InteractionID, tokSuffix)
	if resp, err := h.forwardHTTP(ctx, lease.Candidate, http.MethodDelete, delPath, "", nil, nil); err == nil && resp != nil {
		_ = resp.Body.Close()
	}
	cancelPath := fmt.Sprintf("/v1beta/interactions/%s/cancel", lease.InteractionID)
	if resp, err := h.forwardHTTP(ctx, lease.Candidate, http.MethodPost, cancelPath, "", nil, nil); err == nil && resp != nil {
		_ = resp.Body.Close()
	}
}

func (h *Handler) isWebRTCAllowed(cfg *config.Config, cand scheduler.Candidate) bool {
	if cfg.Live.AllowWebRTCDirect != nil && !*cfg.Live.AllowWebRTCDirect {
		return false
	}
	// Restricted networks using proxy_url cannot tunnel WebRTC UDP RTP directly to Google.
	if cand.AIStudioChannel != nil && strings.TrimSpace(cand.AIStudioChannel.ProxyURL) != "" {
		return false
	}
	if cand.VertexChannel != nil && strings.TrimSpace(cand.VertexChannel.ProxyURL) != "" {
		return false
	}
	return true
}

func (h *Handler) forwardHTTP(ctx context.Context, cand scheduler.Candidate, method, path, rawQuery string, hdrs http.Header, body []byte) (*http.Response, error) {
	if cand.BackendFamily == "vertex" {
		resp, _, err := h.vertex.Do(ctx, cand.VertexChannel, "gemini-live-duplex-1", method, path, rawQuery, hdrs, body)
		return resp, err
	}
	resp, _, err := h.aistudio.Do(ctx, cand.AIStudioChannel, cand.AIStudioKey, method, path, rawQuery, hdrs, body, false)
	return resp, err
}

// ActiveSessionsSnapshot returns all currently open Live WS and WebRTC sessions for the WebUI.
func (h *Handler) ActiveSessionsSnapshot() []ActiveSession {
	now := time.Now().UTC()
	h.sessMu.RLock()
	defer h.sessMu.RUnlock()
	out := make([]ActiveSession, 0, len(h.sessions))
	for _, s := range h.sessions {
		s.mu.Lock()
		iid := s.interactionID
		s.mu.Unlock()
		out = append(out, ActiveSession{
			SessionID:      s.sessionID,
			Transport:      s.transport,
			InteractionID:  iid,
			TokenID:        s.tokenID,
			ChannelID:      s.channelID,
			BackendFamily:  s.backendFamily,
			Model:          s.model,
			HasVideo:       s.hasVideo.Load(),
			StartedAt:      s.startedAt,
			ElapsedSeconds: now.Sub(s.startedAt).Seconds(),
			SettledUSD:     catalog.MicroToUSD(s.settledMicro.Load()),
		})
	}
	return out
}

func (h *Handler) registerSession(s *activeSessionState) {
	h.sessMu.Lock()
	h.sessions[s.sessionID] = s
	h.sessMu.Unlock()
}

func (h *Handler) unregisterSession(id string) {
	h.sessMu.Lock()
	delete(h.sessions, id)
	h.sessMu.Unlock()
}

func buildWSDialer(proxyURL string) (*websocket.Dialer, error) {
	d := &websocket.Dialer{
		HandshakeTimeout: 20 * time.Second,
		ReadBufferSize:   32 * 1024,
		WriteBufferSize:  32 * 1024,
	}
	p := strings.TrimSpace(proxyURL)
	if p == "" {
		d.Proxy = http.ProxyFromEnvironment
		return d, nil
	}
	u, err := url.Parse(p)
	if err != nil {
		return nil, err
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		d.Proxy = http.ProxyURL(u)
		return d, nil
	case "socks5", "socks5h":
		baseDialer := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
		sd, err := xproxy.FromURL(u, baseDialer)
		if err != nil {
			return nil, err
		}
		if ctxDialer, ok := sd.(xproxy.ContextDialer); ok {
			d.NetDialContext = ctxDialer.DialContext
		} else {
			d.NetDialContext = func(_ context.Context, network, addr string) (net.Conn, error) {
				return sd.Dial(network, addr)
			}
		}
		d.Proxy = nil
		return d, nil
	default:
		return nil, errors.New("unsupported websocket proxy scheme: " + u.Scheme)
	}
}

func maxDelta(prev *atomic.Int64, latest int64) int64 {
	if latest <= 0 {
		return 0
	}
	for {
		cur := prev.Load()
		if latest <= cur {
			return 0
		}
		if prev.CompareAndSwap(cur, latest) {
			return latest - cur
		}
	}
}

func writeJSONErr(w http.ResponseWriter, status int, msg string) {
	ct, body := vertexnorm.NormalizeErrorEnvelope(vertexnorm.ProtocolInteractions, status, []byte(msg))
	w.Header().Set("Content-Type", ct)
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// Keep bytes imported cleanly for future binary helpers.
var _ = bytes.Contains
