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

	sessMu   sync.RWMutex
	sessions map[string]*activeSessionState

	leaseMu    sync.RWMutex
	authLeases map[string]*authTokenLease // auth_tokens/<hex> -> lease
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
	return &Handler{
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
			CheckOrigin:     func(*http.Request) bool { return true },
		},
		sessions:   make(map[string]*activeSessionState),
		authLeases: make(map[string]*authTokenLease),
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
	downConn, err := h.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer downConn.Close()

	// 1. Read the first setup JSON frame from downstream client to resolve model allowlist & backend.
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

	// 2. Select upstream candidate and reserve fixed concurrency deposit.
	cand, err := h.scheduler.Select(cfg, scheduler.SelectConstraints{
		UpstreamModel:   resolved.UpstreamModel,
		AllowedBackends: resolved.Config.Backends,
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
		h.scheduler.ReportFailure(cand, http.StatusBadGateway, nil, []byte(err.Error()))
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

	// 5. Bidirectional zero-copy pumps (Client <-> Upstream).
	var wg sync.WaitGroup
	wg.Add(2)

	// Client -> Upstream
	go func() {
		defer wg.Done()
		defer cancel()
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
		defer cancel()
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
	rec, ok := h.affinity.Get(interactionID)
	if !ok {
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

	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	resp, err := h.forwardHTTP(r.Context(), cand, r.Method, r.URL.Path, r.URL.RawQuery, r.Header, body)
	if err != nil {
		writeJSONErr(w, http.StatusBadGateway, err.Error())
		return
	}
	defer resp.Body.Close()
	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))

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
			var chBudget config.BudgetConfig
			if cand.VertexChannel != nil {
				chBudget = cand.VertexChannel.Budget
			} else if cand.AIStudioChannel != nil {
				chBudget = cand.AIStudioChannel.Budget
			}
			lease := &authTokenLease{
				AuthToken:     authTok,
				InteractionID: interactionID,
				TokenID:       tok.ID,
				TokenBudget:   tok.Budget,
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
// proxy-aware gating and spawning a background Watchdog that revokes auth_tokens
// and cancels the interaction upstream if budget or max duration is reached.
func (h *Handler) HandleWebRTCSignaling(w http.ResponseWriter, r *http.Request, cfg *config.Config, interactionID string) {
	authTok := strings.TrimSpace(r.URL.Query().Get("auth_token"))
	if authTok == "" {
		authTok = strings.TrimSpace(r.Header.Get("x-goog-api-key"))
	}
	lease, ok := h.ResolveAuthToken(authTok)
	if !ok {
		writeJSONErr(w, http.StatusUnauthorized, "invalid or expired interaction auth_token")
		return
	}
	if !h.isWebRTCAllowed(cfg, lease.Candidate) {
		writeJSONErr(w, http.StatusUnprocessableEntity,
			"WebRTC UDP direct mode is disabled on proxied channels; use WSS /v1beta/interactions/live")
		return
	}

	sdpOffer, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	resp, err := h.forwardHTTP(r.Context(), lease.Candidate, http.MethodPost, r.URL.Path, r.URL.RawQuery, r.Header, sdpOffer)
	if err != nil {
		writeJSONErr(w, http.StatusBadGateway, err.Error())
		return
	}
	defer resp.Body.Close()
	answer, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		h.startWebRTCWatchdog(cfg, lease)
	}

	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(answer)
}

func (h *Handler) startWebRTCWatchdog(cfg *config.Config, lease *authTokenLease) {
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
	h.registerSession(state)

	go func() {
		defer h.unregisterSession(sessID)
		defer cancel()

		pulse := time.Duration(cfg.Live.BillingPulseSec) * time.Second
		maxDur := time.Duration(cfg.Live.MaxSessionMinutes) * time.Minute
		ticker := time.NewTicker(pulse)
		defer ticker.Stop()

		lastTick := now
		for {
			select {
			case <-sessCtx.Done():
				return
			case tickNow := <-ticker.C:
				// Poll upstream GET /v1beta/interactions/{id} to detect natural session completion.
				pollCtx, pCancel := context.WithTimeout(context.Background(), 5*time.Second)
				resp, err := h.forwardHTTP(pollCtx, lease.Candidate, http.MethodGet, "/v1beta/interactions/"+lease.InteractionID, "", nil, nil)
				pCancel()
				if err == nil && resp != nil {
					b, _ := io.ReadAll(io.LimitReader(resp.Body, 128<<10))
					_ = resp.Body.Close()
					st, _ := vertexnorm.ExtractTopLevelStringField(b, "status")
					if st == "completed" || st == "cancelled" || st == "failed" {
						return
					}
				}

				deltaSec := tickNow.Sub(lastTick).Seconds()
				lastTick = tickNow
				deltaCost := h.catalog.CalculateCostMicroUSD(cfg, catalog.UsageMetrics{
					Model:            lease.Model,
					LiveAudioSeconds: deltaSec,
					IsFreeTier:       lease.Candidate.IsFreeTier,
				})
				budgetHit := false
				if deltaCost > 0 {
					state.settledMicro.Add(deltaCost)
					budgetHit = h.ledger.RecordIncrementalSpend(lease.TokenID, lease.ChannelID, deltaCost, lease.TokenBudget, lease.ChannelBudget)
				}

				if budgetHit || (maxDur > 0 && tickNow.Sub(now) >= maxDur) {
					// Remote WebRTC hard cutoff: revoke ephemeral auth_token + cancel interaction upstream!
					h.revokeWebRTCUpstream(lease)
					return
				}
			}
		}
	}()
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
