// Package gateway implements GemMux's Go stdlib net/http data plane:
//   - Clean root-domain routing (compatible with google-genai SDK & gemini-api --server-url)
//   - Zero-parse Fast-Path short-circuit preserving Gemini 4 95% implicit prefix cache
//   - Smart Dual-Mode routing for /v1/chat/completions
//   - Full stateful resource sub-routes (interactions/{id}, cachedContents, batches, voices, agents, environments)
//   - Pre-first-byte transparent retry & failover with strict project/thoughtSignature isolation
//   - Fixed-tier concurrency deposit & background-job durable hold settlement
package gateway

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	sdklive "github.com/gemmux/gemmux-sdk/live"
	"github.com/gemmux/gemmux-sdk/vertexnorm"
	"github.com/gemmux/gemmux/internal/affinity"
	"github.com/gemmux/gemmux/internal/audio"
	"github.com/gemmux/gemmux/internal/catalog"
	"github.com/gemmux/gemmux/internal/config"
	"github.com/gemmux/gemmux/internal/files"
	"github.com/gemmux/gemmux/internal/ledger"
	"github.com/gemmux/gemmux/internal/live"
	"github.com/gemmux/gemmux/internal/override"
	"github.com/gemmux/gemmux/internal/scheduler"
	"github.com/gemmux/gemmux/internal/telemetry"
	"github.com/gemmux/gemmux/internal/translator"
	"github.com/gemmux/gemmux/internal/upstream/aistudio"
	"github.com/gemmux/gemmux/internal/upstream/proxy"
	"github.com/gemmux/gemmux/internal/upstream/vertex"
	"github.com/gemmux/gemmux/pkg/plugin"
)

var bodyBufPool = sync.Pool{
	New: func() any {
		return bytes.NewBuffer(make([]byte, 0, 32*1024))
	},
}

// Gateway wires together config, catalog, affinity, scheduler, ledger, transports,
// translator, and Track A plugins into a single net/http.Handler.
type Gateway struct {
	cfgMgr     *config.Manager
	catalog    *catalog.Catalog
	affinity   *affinity.Store
	scheduler  *scheduler.Scheduler
	ledger     *ledger.Ledger
	aistudio   *aistudio.Transport
	vertex     *vertex.Transport
	translator translator.Engine
	plugins    *plugin.Registry
	files      *files.Manager
	audio      *audio.Handler
	live       *live.Handler
	telemetry  *telemetry.Provider
}

// Deps bundles the gateway dependencies.
type Deps struct {
	Config     *config.Manager
	Catalog    *catalog.Catalog
	Affinity   *affinity.Store
	Scheduler  *scheduler.Scheduler
	Ledger     *ledger.Ledger
	AIStudio   *aistudio.Transport
	Vertex     *vertex.Transport
	Translator translator.Engine
	Plugins    *plugin.Registry
	Files      *files.Manager
	Audio      *audio.Handler
	Live       *live.Handler
	Telemetry  *telemetry.Provider
}

// New constructs the data-plane Gateway.
func New(d Deps) *Gateway {
	if d.Plugins == nil {
		d.Plugins = plugin.NewRegistry()
	}
	if d.Translator == nil {
		d.Translator = translator.NewDefaultEngine(affinityIDResolver{store: d.Affinity}, nil)
	}
	if d.Ledger != nil && d.Config != nil {
		d.Ledger.SetBudgetResolver(ledger.BudgetResolverFromConfig(d.Config.Get))
	}
	return &Gateway{
		cfgMgr:     d.Config,
		catalog:    d.Catalog,
		affinity:   d.Affinity,
		scheduler:  d.Scheduler,
		ledger:     d.Ledger,
		aistudio:   d.AIStudio,
		vertex:     d.Vertex,
		translator: d.Translator,
		plugins:    d.Plugins,
		files:      d.Files,
		audio:      d.Audio,
		live:       d.Live,
		telemetry:  d.Telemetry,
	}
}

type affinityIDResolver struct {
	store *affinity.Store
}

func (a affinityIDResolver) ResolvePreviousResponseID(id string) (string, bool) {
	if a.store == nil {
		return "", false
	}
	rec, ok := a.store.Get(id)
	if !ok {
		return "", false
	}
	return rec.UpstreamID, true
}

// ServeHTTP dispatches all AI protocol traffic cleanly without Gin colon-route pitfalls.
func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/healthz" {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
		return
	}

	// Track A Plugin OnRouteMatch hook.
	if h, ok := g.plugins.MatchRoute(r.Context(), r); ok {
		h.ServeHTTP(w, r)
		return
	}

	cfg := g.cfgMgr.Get()
	clientProto := detectClientProtocol(r.URL.Path)

	// Reject path-traversal segments or encoded dot-segments before routing or forwarding upstream.
	if hasUnsafePath(r.URL.Path, r.URL.RawPath) {
		writeNormalizedError(w, clientProto, http.StatusBadRequest, "invalid request path")
		return
	}

	// 0. WebRTC signaling authenticated via ephemeral interaction auth_tokens/<hex>.
	if g.live != nil && strings.HasSuffix(r.URL.Path, ":webrtc") {
		if kind, id, ok := affinity.ParseStatefulResourcePath(r.URL.Path); ok && kind == "interaction" {
			g.live.HandleWebRTCSignaling(w, r, cfg, id)
			return
		}
	}

	// 1. Authenticate downstream client token (or tracked ephemeral auth_token for Live WS).
	tok, err := authenticateClient(cfg, r)
	if err != nil {
		// Allow ephemeral auth_token minted through GemMux on Live WebSocket routes.
		if g.live != nil {
			if _, isLiveWS := sdklive.DetectMode(r.URL.Path); isLiveWS {
				if lease, ok := g.live.ResolveAuthToken(r.URL.Query().Get("auth_token")); ok {
					for i := range cfg.Tokens {
						if cfg.Tokens[i].ID == lease.TokenID && cfg.Tokens[i].Enabled {
							tok = &cfg.Tokens[i]
							err = nil
							break
						}
					}
				}
			}
		}
		if err != nil {
			writeNormalizedError(w, clientProto, http.StatusUnauthorized, err.Error())
			return
		}
	}

	// 1b. Live bidirectional WebSockets (WSS /v1beta/interactions/live & BidiGenerateContent).
	if g.live != nil {
		if liveMode, isLiveWS := sdklive.DetectMode(r.URL.Path); isLiveWS {
			g.live.HandleWebSocket(w, r, cfg, tok, liveMode)
			return
		}
	}

	// 1c. Files streaming upload & metadata (/upload/v1beta/files, /v1beta/files/*).
	if g.files != nil {
		if strings.HasPrefix(r.URL.Path, "/upload/v1beta/files") || strings.HasPrefix(r.URL.Path, "/upload/v1/files") {
			g.files.HandleUpload(w, r, tok.ID)
			return
		}
		if r.URL.Path == "/v1beta/files" || strings.HasPrefix(r.URL.Path, "/v1beta/files/") ||
			r.URL.Path == "/v1/files" || strings.HasPrefix(r.URL.Path, "/v1/files/") {
			g.files.HandleFileMetadata(w, r, tok.ID)
			return
		}
	}

	// 1d. OpenAI Audio perfect verbatim disguise (/v1/audio/transcriptions, translations, speech).
	if g.audio != nil {
		switch r.URL.Path {
		case "/v1/audio/transcriptions":
			g.audio.HandleTranscribe(w, r, cfg, tok, false)
			return
		case "/v1/audio/translations":
			g.audio.HandleTranscribe(w, r, cfg, tok, true)
			return
		case "/v1/audio/speech":
			g.audio.HandleSpeech(w, r, cfg, tok)
			return
		}
	}

	// 1e. Live Interactions ephemeral auth_tokens mint/revoke (/v1beta/interactions/{id}/auth_tokens).
	if g.live != nil && strings.Contains(r.URL.Path, "/auth_tokens") {
		if kind, id, ok := affinity.ParseStatefulResourcePath(r.URL.Path); ok && kind == "interaction" {
			g.live.HandleWebRTCAuthToken(w, r, cfg, tok, id)
			return
		}
	}

	// 2. Model list & single-model detail endpoints (/v1/models, /v1beta/models, /v1beta/models/{model}).
	if r.Method == http.MethodGet && (r.URL.Path == "/v1/models" || r.URL.Path == "/v1beta/models") {
		g.handleListModels(w, r, cfg, tok)
		return
	}
	if r.Method == http.MethodGet && (strings.HasPrefix(r.URL.Path, "/v1beta/models/") || strings.HasPrefix(r.URL.Path, "/v1/models/")) {
		if _, action, _ := splitModelActionPath(r.URL.Path); action == "" {
			g.handleGetModel(w, r, cfg, tok)
			return
		}
	}

	// 3. Stateful resource sub-routes (GET/DELETE/POST /v1beta/interactions/{id}[/cancel|:cancel],
	//    cachedContents/{id}, batches/{id}, voices/{id}, agents/{id}, environments/{id}, fileSearchStores/{id}, operations/{id}, webhooks/{id}).
	if resKind, resID, isStateful := affinity.ParseStatefulResourcePath(r.URL.Path); isStateful {
		g.handleStatefulResourceSubroute(w, r, cfg, tok, resKind, resID)
		return
	}

	// 4. Read raw request body ONCE into pooled buffer (enforcing max bytes, preserving exact byte order).
	maxBody := cfg.Server.RequestMaxBytes
	if r.URL.Path == "/v1beta/decisions" || r.URL.Path == "/v1/decisions" {
		if cfg.Server.DecisionsMaxBytes > maxBody {
			maxBody = cfg.Server.DecisionsMaxBytes
		}
	}
	rawBody, releaseBuf, err := readPooledBody(r, maxBody)
	if err != nil {
		writeNormalizedError(w, clientProto, http.StatusRequestEntityTooLarge, err.Error())
		return
	}
	defer releaseBuf()

	// 5. Route by protocol family.
	switch {
	case strings.HasPrefix(r.URL.Path, "/v1beta/models/") || strings.HasPrefix(r.URL.Path, "/v1/models/"):
		g.handleNativeGeminiModelRoute(w, r, cfg, tok, rawBody)
	case r.URL.Path == "/v1beta/interactions" || r.URL.Path == "/v1/interactions":
		g.handleNativeInteractionsCreate(w, r, cfg, tok, rawBody)
	case r.URL.Path == "/v1beta/decisions" || r.URL.Path == "/v1/decisions":
		g.handleNativeBodyModelRoute(w, r, cfg, tok, rawBody, vertexnorm.ProtocolGemini, "")
	case isStatefulCollectionCreate(r.URL.Path):
		kind := statefulCollectionKind(r.URL.Path)
		g.handleNativeBodyModelRoute(w, r, cfg, tok, rawBody, vertexnorm.ProtocolGemini, kind)
	case r.URL.Path == "/v1/chat/completions":
		g.handleOpenAIChatCompletions(w, r, cfg, tok, rawBody)
	case r.URL.Path == "/v1/embeddings" || strings.HasPrefix(r.URL.Path, "/v1/images/"):
		g.handleOpenAICloudPassThrough(w, r, cfg, tok, rawBody)
	case r.URL.Path == "/v1/responses":
		g.handleOpenAIResponses(w, r, cfg, tok, rawBody)
	case r.URL.Path == "/v1/messages":
		g.handleAnthropicMessages(w, r, cfg, tok, rawBody)
	default:
		writeNormalizedError(w, clientProto, http.StatusNotFound, "unsupported GemMux endpoint: "+r.URL.Path)
	}
}

func detectClientProtocol(path string) vertexnorm.Protocol {
	switch {
	case strings.HasPrefix(path, "/v1/messages"):
		return vertexnorm.ProtocolAnthropic
	case strings.HasPrefix(path, "/v1/responses"):
		return vertexnorm.ProtocolOpenAIResponses
	case strings.HasPrefix(path, "/v1/chat/") || strings.HasPrefix(path, "/v1/embeddings") || strings.HasPrefix(path, "/v1/images/") || path == "/v1/models":
		return vertexnorm.ProtocolOpenAI
	case strings.HasPrefix(path, "/v1beta/interactions") || strings.HasPrefix(path, "/v1/interactions"):
		return vertexnorm.ProtocolInteractions
	default:
		return vertexnorm.ProtocolGemini
	}
}

func authenticateClient(cfg *config.Config, r *http.Request) (*config.ClientToken, error) {
	// Extract credential from Authorization: Bearer, x-goog-api-key, x-api-key, or ?key=
	key := ""
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); auth != "" {
		if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
			key = strings.TrimSpace(auth[7:])
		} else {
			key = auth
		}
	}
	if key == "" {
		key = strings.TrimSpace(r.Header.Get("x-goog-api-key"))
	}
	if key == "" {
		key = strings.TrimSpace(r.Header.Get("x-api-key"))
	}
	if key == "" {
		key = strings.TrimSpace(r.URL.Query().Get("key"))
	}
	if key == "" {
		return nil, errors.New("missing API key")
	}

	for i := range cfg.Tokens {
		t := &cfg.Tokens[i]
		if t.Enabled && t.Key == key {
			return t, nil
		}
	}
	return nil, errors.New("invalid or disabled API key")
}

func readPooledBody(r *http.Request, maxBytes int64) ([]byte, func(), error) {
	if r.Body == nil {
		return nil, func() {}, nil
	}
	buf := bodyBufPool.Get().(*bytes.Buffer)
	buf.Reset()
	release := func() {
		// Prevent retaining abnormally huge buffers in pool.
		if buf.Cap() <= 4<<20 {
			bodyBufPool.Put(buf)
		}
	}
	limited := io.LimitReader(r.Body, maxBytes+1)
	if _, err := io.Copy(buf, limited); err != nil {
		release()
		return nil, func() {}, err
	}
	if int64(buf.Len()) > maxBytes {
		release()
		return nil, func() {}, fmt.Errorf("request body exceeds limit of %d bytes", maxBytes)
	}
	return buf.Bytes(), release, nil
}

func (g *Gateway) handleListModels(w http.ResponseWriter, r *http.Request, cfg *config.Config, tok *config.ClientToken) {
	models := g.catalog.EnabledModelsForToken(cfg, tok)
	w.Header().Set("Content-Type", "application/json")

	if r.URL.Path == "/v1/models" {
		data := make([]map[string]any, 0, len(models))
		for _, m := range models {
			data = append(data, map[string]any{
				"id":       m.ID,
				"object":   "model",
				"created":  1764547200,
				"owned_by": "google",
			})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"object": "list",
			"data":   data,
		})
		return
	}

	items := make([]map[string]any, 0, len(models))
	for _, m := range models {
		items = append(items, map[string]any{
			"name":                       "models/" + m.ID,
			"baseModelId":                m.UpstreamModel,
			"displayName":                m.ID,
			"description":                "Mapped to " + m.UpstreamModel,
			"supportedGenerationMethods": []string{"generateContent", "streamGenerateContent", "countTokens", "embedContent"},
		})
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"models": items})
}

func (g *Gateway) handleGetModel(w http.ResponseWriter, r *http.Request, cfg *config.Config, tok *config.ClientToken) {
	modelID, _, _ := splitModelActionPath(r.URL.Path)
	resolved, err := g.catalog.ResolveModel(cfg, tok, modelID)
	if err != nil {
		writeModelResolveError(w, detectClientProtocol(r.URL.Path), err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if strings.HasPrefix(r.URL.Path, "/v1/models/") {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":       resolved.RequestedID,
			"object":   "model",
			"created":  1764547200,
			"owned_by": "google",
		})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"name":                       "models/" + resolved.RequestedID,
		"baseModelId":                resolved.UpstreamModel,
		"displayName":                resolved.RequestedID,
		"description":                "Mapped to " + resolved.UpstreamModel,
		"supportedGenerationMethods": []string{"generateContent", "streamGenerateContent", "countTokens", "embedContent"},
	})
}

// --- Native Gemini /v1beta/models/{model}:{action} ---

func (g *Gateway) handleNativeGeminiModelRoute(w http.ResponseWriter, r *http.Request, cfg *config.Config, tok *config.ClientToken, rawBody []byte) {
	modelID, action, prefix := splitModelActionPath(r.URL.Path)
	if modelID == "" {
		writeNormalizedError(w, vertexnorm.ProtocolGemini, http.StatusBadRequest, "missing model in path")
		return
	}
	resolved, err := g.catalog.ResolveModel(cfg, tok, modelID)
	if err != nil {
		writeModelResolveError(w, vertexnorm.ProtocolGemini, err)
		return
	}

	upstreamPath := prefix + "/models/" + resolved.UpstreamModel
	if action != "" {
		upstreamPath += ":" + action
	}
	isStream := strings.EqualFold(action, "streamGenerateContent") || strings.EqualFold(r.URL.Query().Get("alt"), "sse")
	skipDeposit := strings.EqualFold(action, "countTokens")

	g.dispatch(w, r, dispatchPlan{
		cfg:               cfg,
		tok:               tok,
		clientProto:       vertexnorm.ProtocolGemini,
		upstreamProto:     vertexnorm.ProtocolGemini,
		resolved:          resolved,
		upstreamPath:      upstreamPath,
		rawQuery:          r.URL.RawQuery,
		rawBody:           rawBody,
		isStream:          isStream,
		skipDeposit:       skipDeposit,
		modelInBody:       false, // Model lives in URL path -> Fast-Path preserves 100% raw body!
		backfillRespModel: false,
	})
}

// --- Native /v1beta/interactions Create ---

func (g *Gateway) handleNativeInteractionsCreate(w http.ResponseWriter, r *http.Request, cfg *config.Config, tok *config.ClientToken, rawBody []byte) {
	modelID, _ := vertexnorm.ExtractTopLevelStringField(rawBody, "model")
	if modelID == "" {
		modelID, _ = vertexnorm.ExtractTopLevelStringField(rawBody, "agent")
	}
	resolved, err := g.catalog.ResolveModel(cfg, tok, modelID)
	if err != nil {
		writeModelResolveError(w, vertexnorm.ProtocolInteractions, err)
		return
	}

	isBG, _ := vertexnorm.ExtractTopLevelBoolField(rawBody, "background")
	isStream, _ := vertexnorm.ExtractTopLevelBoolField(rawBody, "stream")

	g.dispatch(w, r, dispatchPlan{
		cfg:                cfg,
		tok:                tok,
		clientProto:        vertexnorm.ProtocolInteractions,
		upstreamProto:      vertexnorm.ProtocolInteractions,
		resolved:           resolved,
		upstreamPath:       r.URL.Path,
		rawQuery:           r.URL.RawQuery,
		rawBody:            rawBody,
		isStream:           isStream && !isBG,
		isBackground:       isBG,
		modelInBody:        true,
		recordResourceKind: "interaction",
		backfillRespModel:  resolved.RequestedID != resolved.UpstreamModel,
	})
}

// --- Native Decisions & Stateful Resource Collection Creates (voices/agents/batches/cachedContents/environments) ---

func (g *Gateway) handleNativeBodyModelRoute(w http.ResponseWriter, r *http.Request, cfg *config.Config, tok *config.ClientToken, rawBody []byte, proto vertexnorm.Protocol, resourceKind string) {
	modelID, _ := vertexnorm.ExtractTopLevelStringField(rawBody, "model")
	requireModel := resourceKind == "" || resourceKind == "cached_content" || resourceKind == "batch"
	if modelID == "" && requireModel {
		writeNormalizedError(w, proto, http.StatusBadRequest, "missing required model field")
		return
	}
	var resolved *catalog.ResolvedModel
	if modelID != "" {
		var err error
		resolved, err = g.catalog.ResolveModel(cfg, tok, modelID)
		if err != nil {
			writeModelResolveError(w, proto, err)
			return
		}
	}

	g.dispatch(w, r, dispatchPlan{
		cfg:                cfg,
		tok:                tok,
		clientProto:        proto,
		upstreamProto:      proto,
		resolved:           resolved,
		upstreamPath:       r.URL.Path,
		rawQuery:           r.URL.RawQuery,
		rawBody:            rawBody,
		modelInBody:        modelID != "",
		recordResourceKind: resourceKind,
	})
}

// --- Stateful Resource Sub-Routes (GET/DELETE/cancel /v1beta/interactions/{id}, voices/{id}, etc.) ---

func (g *Gateway) handleStatefulResourceSubroute(w http.ResponseWriter, r *http.Request, cfg *config.Config, tok *config.ClientToken, resKind, resID string) {
	rec, ok := g.affinity.Get(resID)
	if !ok || tok == nil || tok.ID == "" || rec.TokenID == "" || rec.TokenID != tok.ID {
		writeNormalizedError(w, detectClientProtocol(r.URL.Path), http.StatusNotFound,
			fmt.Sprintf("stateful %s %q not found in GemMux affinity store", resKind, resID))
		return
	}

	rawBody, releaseBuf, err := readPooledBody(r, cfg.Server.RequestMaxBytes)
	if err != nil {
		writeNormalizedError(w, detectClientProtocol(r.URL.Path), http.StatusRequestEntityTooLarge, err.Error())
		return
	}
	defer releaseBuf()

	// Normalize `:cancel` colon suffix to official `/cancel` if present on interactions.
	upstreamPath := r.URL.Path
	if resKind == "interaction" && strings.HasSuffix(upstreamPath, ":cancel") {
		upstreamPath = strings.TrimSuffix(upstreamPath, ":cancel") + "/cancel"
	}

	g.dispatch(w, r, dispatchPlan{
		cfg:              cfg,
		tok:              tok,
		clientProto:      detectClientProtocol(r.URL.Path),
		upstreamProto:    detectClientProtocol(r.URL.Path),
		upstreamPath:     upstreamPath,
		rawQuery:         r.URL.RawQuery,
		rawBody:          rawBody,
		pinBackendFamily: rec.BackendFamily,
		pinProjectID:     rec.ProjectID,
		pinChannelID:     rec.ChannelID,
		statefulLookupID: resID,
		statefulKind:     resKind,
		skipDeposit:      true, // Polling/cancel/delete does not incur a new inference deposit.
	})
}

// --- OpenAI /v1/chat/completions (Smart Dual-Mode) ---

func (g *Gateway) handleOpenAIChatCompletions(w http.ResponseWriter, r *http.Request, cfg *config.Config, tok *config.ClientToken, rawBody []byte) {
	modelID, _ := vertexnorm.ExtractTopLevelStringField(rawBody, "model")
	resolved, err := g.catalog.ResolveModel(cfg, tok, modelID)
	if err != nil {
		writeModelResolveError(w, vertexnorm.ProtocolOpenAI, err)
		return
	}
	isStream, _ := vertexnorm.ExtractTopLevelBoolField(rawBody, "stream")

	// Smart Dual-Mode decision:
	// Use official Google cloud /v1beta/openai/chat/completions pass-through by default;
	// automatically switch to local translator when hitting gmux_* virtual files,
	// native Gemini JSONPath overrides, or models marked SupportsOpenAICompat=false.
	needLocalTranslate := !resolved.SupportsOpenAICompat ||
		vertexnorm.HasVirtualFileURI(rawBody) ||
		override.HasAny(cfg.Overrides, tok.Overrides) ||
		g.plugins.HasJSONMutationHook()

	if !needLocalTranslate {
		g.dispatch(w, r, dispatchPlan{
			cfg:               cfg,
			tok:               tok,
			clientProto:       vertexnorm.ProtocolOpenAI,
			upstreamProto:     vertexnorm.ProtocolOpenAI,
			resolved:          resolved,
			upstreamPath:      "/v1beta/openai/chat/completions",
			rawQuery:          r.URL.RawQuery,
			rawBody:           rawBody,
			isStream:          isStream,
			isOpenAICloud:     true,
			modelInBody:       true,
			backfillRespModel: resolved.RequestedID != resolved.UpstreamModel,
		})
		return
	}

	action := "generateContent"
	rawQuery := ""
	if isStream {
		action = "streamGenerateContent"
		rawQuery = "alt=sse"
	}
	g.dispatch(w, r, dispatchPlan{
		cfg:           cfg,
		tok:           tok,
		clientProto:   vertexnorm.ProtocolOpenAI,
		upstreamProto: vertexnorm.ProtocolGemini,
		resolved:      resolved,
		upstreamPath:  "/v1beta/models/" + resolved.UpstreamModel + ":" + action,
		rawQuery:      rawQuery,
		rawBody:       rawBody,
		isStream:      isStream,
	})
}

func (g *Gateway) handleOpenAICloudPassThrough(w http.ResponseWriter, r *http.Request, cfg *config.Config, tok *config.ClientToken, rawBody []byte) {
	modelID, _ := vertexnorm.ExtractTopLevelStringField(rawBody, "model")
	if modelID == "" {
		writeNormalizedError(w, vertexnorm.ProtocolOpenAI, http.StatusBadRequest, "missing required model field")
		return
	}
	resolved, err := g.catalog.ResolveModel(cfg, tok, modelID)
	if err != nil {
		writeModelResolveError(w, vertexnorm.ProtocolOpenAI, err)
		return
	}
	sub := strings.TrimPrefix(r.URL.Path, "/v1")
	g.dispatch(w, r, dispatchPlan{
		cfg:               cfg,
		tok:               tok,
		clientProto:       vertexnorm.ProtocolOpenAI,
		upstreamProto:     vertexnorm.ProtocolOpenAI,
		resolved:          resolved,
		upstreamPath:      "/v1beta/openai" + sub,
		rawQuery:          r.URL.RawQuery,
		rawBody:           rawBody,
		isOpenAICloud:     true,
		modelInBody:       modelID != "",
		backfillRespModel: resolved != nil && resolved.RequestedID != resolved.UpstreamModel,
	})
}

// --- OpenAI /v1/responses -> Interactions (or Gemini fallback) ---

func (g *Gateway) handleOpenAIResponses(w http.ResponseWriter, r *http.Request, cfg *config.Config, tok *config.ClientToken, rawBody []byte) {
	modelID, _ := vertexnorm.ExtractTopLevelStringField(rawBody, "model")
	resolved, err := g.catalog.ResolveModel(cfg, tok, modelID)
	if err != nil {
		writeModelResolveError(w, vertexnorm.ProtocolOpenAIResponses, err)
		return
	}
	isStream, _ := vertexnorm.ExtractTopLevelBoolField(rawBody, "stream")
	isBG, _ := vertexnorm.ExtractTopLevelBoolField(rawBody, "background")

	if resolved.SupportsInteractions {
		g.dispatch(w, r, dispatchPlan{
			cfg:                cfg,
			tok:                tok,
			clientProto:        vertexnorm.ProtocolOpenAIResponses,
			upstreamProto:      vertexnorm.ProtocolInteractions,
			resolved:           resolved,
			upstreamPath:       "/v1beta/interactions",
			rawBody:            rawBody,
			isStream:           isStream && !isBG,
			isBackground:       isBG,
			recordResourceKind: "interaction",
		})
		return
	}

	action := "generateContent"
	rawQuery := ""
	if isStream {
		action = "streamGenerateContent"
		rawQuery = "alt=sse"
	}
	g.dispatch(w, r, dispatchPlan{
		cfg:           cfg,
		tok:           tok,
		clientProto:   vertexnorm.ProtocolOpenAIResponses,
		upstreamProto: vertexnorm.ProtocolGemini,
		resolved:      resolved,
		upstreamPath:  "/v1beta/models/" + resolved.UpstreamModel + ":" + action,
		rawQuery:      rawQuery,
		rawBody:       rawBody,
		isStream:      isStream,
	})
}

// --- Anthropic /v1/messages -> Gemini :generateContent ---

func (g *Gateway) handleAnthropicMessages(w http.ResponseWriter, r *http.Request, cfg *config.Config, tok *config.ClientToken, rawBody []byte) {
	modelID, _ := vertexnorm.ExtractTopLevelStringField(rawBody, "model")
	resolved, err := g.catalog.ResolveModel(cfg, tok, modelID)
	if err != nil {
		writeModelResolveError(w, vertexnorm.ProtocolAnthropic, err)
		return
	}
	isStream, _ := vertexnorm.ExtractTopLevelBoolField(rawBody, "stream")
	action := "generateContent"
	rawQuery := ""
	if isStream {
		action = "streamGenerateContent"
		rawQuery = "alt=sse"
	}
	g.dispatch(w, r, dispatchPlan{
		cfg:           cfg,
		tok:           tok,
		clientProto:   vertexnorm.ProtocolAnthropic,
		upstreamProto: vertexnorm.ProtocolGemini,
		resolved:      resolved,
		upstreamPath:  "/v1beta/models/" + resolved.UpstreamModel + ":" + action,
		rawQuery:      rawQuery,
		rawBody:       rawBody,
		isStream:      isStream,
	})
}

// --- Unified Dispatch Pipeline (Fast-Path + Pre-First-Byte Failover + Ledger) ---

type dispatchPlan struct {
	cfg                *config.Config
	tok                *config.ClientToken
	clientProto        vertexnorm.Protocol
	upstreamProto      vertexnorm.Protocol
	resolved           *catalog.ResolvedModel
	upstreamPath       string
	rawQuery           string
	rawBody            []byte
	isStream           bool
	isBackground       bool
	isOpenAICloud      bool
	modelInBody        bool
	backfillRespModel  bool
	recordResourceKind string
	pinBackendFamily   string
	pinProjectID       string
	pinChannelID       string
	statefulLookupID   string
	statefulKind       string
	skipDeposit        bool
}

func (g *Gateway) dispatch(w http.ResponseWriter, r *http.Request, p dispatchPlan) {
	startTime := time.Now()
	reqID := uuid.NewString()

	upstreamModel := ""
	requestedModel := ""
	var depositMicro int64
	var allowedBackends []string
	if p.resolved != nil {
		upstreamModel = p.resolved.UpstreamModel
		requestedModel = p.resolved.RequestedID
		depositMicro = p.resolved.DepositMicroUSD
		allowedBackends = p.resolved.Config.Backends
	}

	// 1. Resolve stateful affinity from body (previous_interaction_id, previous_response_id, cachedContent).
	pinProject := p.pinProjectID
	pinFamily := p.pinBackendFamily
	pinChannel := p.pinChannelID
	if pinProject == "" && len(p.rawBody) > 0 {
		for _, field := range []string{"previous_interaction_id", "previous_response_id", "cachedContent"} {
			if refID, ok := vertexnorm.ExtractTopLevelStringField(p.rawBody, field); ok && refID != "" {
				lookupID := refID
				if field == "cachedContent" {
					if idx := strings.LastIndexByte(lookupID, '/'); idx >= 0 {
						lookupID = lookupID[idx+1:]
					}
				}
				if lookupID == "" {
					continue
				}
				if rec, found := g.affinity.Get(lookupID); found {
					if p.tok == nil || p.tok.ID == "" || rec.TokenID == "" || rec.TokenID != p.tok.ID {
						writeNormalizedError(w, p.clientProto, http.StatusNotFound,
							fmt.Sprintf("referenced %s %q not found", field, refID))
						return
					}
					pinProject = rec.ProjectID
					pinFamily = rec.BackendFamily
					pinChannel = rec.ChannelID
					break
				}
			}
		}
	}

	// 2. Enforce thoughtSignature backend-family isolation (forbids AI Studio <-> Vertex failover).
	hasThoughtSig := scheduler.HasThoughtSignature(p.rawBody)

	// 3. Prepare base request body (Fast-Path zero-parse vs translator).
	sendBody := p.rawBody
	needsTranslate := p.clientProto != p.upstreamProto
	if needsTranslate {
		var err error
		sendBody, err = g.translator.TranslateRequest(r.Context(), p.clientProto, p.upstreamProto, upstreamModel, p.rawBody, p.isStream)
		if err != nil {
			writeNormalizedError(w, p.clientProto, http.StatusBadRequest, "protocol translation failed: "+err.Error())
			return
		}
	} else if p.modelInBody && upstreamModel != "" {
		// Fast-Path zero-parse top-level "model" byte-span splice (preserves 95% implicit prefix cache).
		if spliced, changed, err := vertexnorm.ReplaceTopLevelStringField(sendBody, "model", upstreamModel); err == nil && changed {
			sendBody = spliced
		}
	}

	// Track A Plugin OnRequestNormalized hook.
	if g.plugins.HasJSONMutationHook() || len(g.plugins.List()) > 0 {
		rc := &plugin.RequestContext{
			RequestID:      reqID,
			TokenID:        p.tok.ID,
			ClientProtocol: string(p.clientProto),
			RequestedModel: requestedModel,
			TargetModel:    upstreamModel,
			UpstreamPath:   p.upstreamPath,
			Headers:        r.Header,
			Body:           sendBody,
			Metadata:       map[string]any{},
		}
		if err := g.plugins.RunRequestNormalized(r.Context(), rc); err != nil {
			writeNormalizedError(w, p.clientProto, http.StatusForbidden, err.Error())
			return
		}
		if rc.BodyMutated {
			sendBody = rc.Body
		}
	}

	serviceTier := ""
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Vertex-AI-LLM-Shared-Request-Type")), "priority") {
		serviceTier = "priority"
	} else if isBatchRoute(p) {
		serviceTier = "batch"
	}

	// Honor token-level pinned_upstream when no stateful affinity pin overrides it.
	if pinChannel == "" && p.tok != nil && strings.TrimSpace(p.tok.PinnedUpstream) != "" {
		pinChannel = strings.TrimSpace(p.tok.PinnedUpstream)
	}
	requireUnlisted := p.resolved != nil && p.resolved.UnlistedOnly

	// 4. Pre-first-byte retry & failover loop across priority tiers.
	excluded := make(map[string]bool)
	const maxAttempts = 4
	var lastStatus int
	var lastBody []byte
	var lastErr error

	for attempt := 0; attempt < maxAttempts; attempt++ {
		cand, err := g.scheduler.Select(p.cfg, scheduler.SelectConstraints{
			UpstreamModel:        upstreamModel,
			AllowedBackends:      allowedBackends,
			PinBackendFamily:     pinFamily,
			PinProjectID:         pinProject,
			PinChannelID:         pinChannel,
			RequireAllowUnlisted: requireUnlisted,
			Exclude:              excluded,
		})
		if err != nil {
			if lastStatus != 0 {
				break
			}
			writeNormalizedError(w, p.clientProto, http.StatusServiceUnavailable, err.Error())
			return
		}
		excluded[cand.UniqueKey()] = true

		// Once thoughtSignature is present, lock all subsequent retry attempts to this backend family.
		if hasThoughtSig && pinFamily == "" {
			pinFamily = cand.BackendFamily
		}

		// Apply JSONPath overrides ONLY when rules exist (preserves Fast-Path when empty!).
		candBody := sendBody
		var chOverrides config.OverrideRules
		var chBudget config.BudgetConfig
		if cand.AIStudioChannel != nil {
			chOverrides = cand.AIStudioChannel.Overrides
			chBudget = cand.AIStudioChannel.Budget
		} else if cand.VertexChannel != nil {
			chOverrides = cand.VertexChannel.Overrides
			chBudget = cand.VertexChannel.Budget
		}
		if override.HasAny(p.cfg.Overrides, chOverrides, p.tok.Overrides) {
			patched, _, err := override.Apply(candBody, p.cfg.Overrides, chOverrides, p.tok.Overrides)
			if err != nil {
				writeNormalizedError(w, p.clientProto, http.StatusBadRequest, "request parameter override failed: "+err.Error())
				return
			}
			candBody = patched
		}

		// Lazily push any staged files/gmux_* virtual URIs to this candidate (with tenant ownership + singleflight + multi-region GCS + Vertex mimeType backfill!).
		if g.files != nil && vertexnorm.HasVirtualFileURI(candBody) {
			rewritten, _, rErr := vertexnorm.RewriteVirtualFileURIs(candBody, func(gmuxID string) (vertexnorm.FileResolution, error) {
				return g.files.ResolveForTokenCandidateWithModel(r.Context(), p.tok.ID, gmuxID, cand, upstreamModel)
			})
			if rErr != nil {
				safeErr := proxy.SanitizeError(rErr)
				if errors.Is(rErr, files.ErrProjectStorageFull) {
					lastStatus = http.StatusTooManyRequests
					lastBody = []byte(safeErr)
					lastErr = errors.New(safeErr)
					continue
				}
				writeNormalizedError(w, p.clientProto, http.StatusBadGateway, "files bridge error: "+safeErr)
				return
			}
			candBody = rewritten
		}

		// Reserve fixed-tier concurrency deposit (micro-second lock-free check).
		var lease *ledger.Lease
		if !p.skipDeposit {
			effDeposit := depositMicro
			if cand.IsFreeTier {
				effDeposit = 0
			}
			lease, err = g.ledger.Reserve(p.tok.ID, cand.ChannelID, effDeposit, p.isBackground, p.tok.Budget, chBudget)
			if err != nil {
				// If a channel budget is exhausted (e.g. Vertex cap hit), try another eligible channel;
				// if the client token's own budget is exhausted, reject immediately!
				if strings.HasPrefix(err.Error(), "token ") {
					writeNormalizedError(w, p.clientProto, http.StatusTooManyRequests, err.Error())
					return
				}
				lastStatus = http.StatusTooManyRequests
				lastBody = []byte(err.Error())
				lastErr = err
				continue
			}
			defer lease.Release()
		}

		// Execute upstream HTTP request.
		resp, targetURL, doErr := g.doUpstream(r.Context(), cand, upstreamModel, r.Method, p.upstreamPath, p.rawQuery, r.Header, candBody, p.isOpenAICloud, reqID)
		if doErr != nil {
			lease.Release()
			safeErr := proxy.SanitizeError(doErr)
			g.scheduler.ReportFailure(cand, http.StatusBadGateway, nil, []byte(safeErr))
			lastStatus = http.StatusBadGateway
			lastBody = []byte(safeErr)
			lastErr = doErr
			continue
		}

		// Pre-first-byte retry check on retryable upstream errors (429 / 5xx).
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
			_ = resp.Body.Close()
			lease.Release()
			g.scheduler.ReportFailure(cand, resp.StatusCode, resp.Header, errBody)
			if resp.StatusCode == http.StatusTooManyRequests && g.telemetry != nil {
				kind := "rpm"
				lower := strings.ToLower(string(errBody))
				if strings.Contains(lower, "perday") || strings.Contains(lower, "daily") || strings.Contains(lower, "rpd") {
					kind = "rpd"
				}
				g.telemetry.Record429(r.Context(), cand.BackendFamily, cand.ChannelID, kind)
			}
			lastStatus = resp.StatusCode
			lastBody = errBody
			continue
		}

		// Non-retryable 4xx (e.g. 400 invalid argument or 401/403 bad key).
		if resp.StatusCode >= 400 {
			errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
			_ = resp.Body.Close()
			lease.Release()
			if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden ||
				bytes.Contains(errBody, []byte("API_KEY_INVALID")) {
				g.scheduler.ReportFailure(cand, resp.StatusCode, resp.Header, errBody)
				lastStatus = resp.StatusCode
				lastBody = errBody
				continue
			}
			ct, outErr := vertexnorm.NormalizeErrorEnvelope(p.clientProto, resp.StatusCode, errBody)
			w.Header().Set("Content-Type", ct)
			w.WriteHeader(resp.StatusCode)
			_, _ = w.Write(outErr)
			return
		}

		// --- 2xx Success: commit response stream or non-stream payload ---
		g.scheduler.ReportSuccess(cand)
		_ = targetURL
		g.handleSuccessResponse(w, r, p, cand, lease, resp, sendBody, reqID, requestedModel, upstreamModel, serviceTier, startTime)
		return
	}

	// All candidates failed.
	if lastStatus == 0 {
		lastStatus = http.StatusBadGateway
	}
	if len(lastBody) == 0 && lastErr != nil {
		lastBody = []byte(proxy.SanitizeError(lastErr))
	}
	ct, outErr := vertexnorm.NormalizeErrorEnvelope(p.clientProto, lastStatus, lastBody)
	w.Header().Set("Content-Type", ct)
	w.WriteHeader(lastStatus)
	_, _ = w.Write(outErr)
}

func (g *Gateway) doUpstream(
	ctx context.Context,
	cand scheduler.Candidate,
	upstreamModel, method, path, rawQuery string,
	headers http.Header,
	body []byte,
	isOpenAICloud bool,
	reqID string,
) (*http.Response, string, error) {
	if len(g.plugins.List()) > 0 {
		uc := &plugin.UpstreamRequestContext{
			RequestID:     reqID,
			BackendFamily: cand.BackendFamily,
			ChannelID:     cand.ChannelID,
			KeyID:         cand.KeyID,
			Headers:       headers,
			Body:          body,
			Metadata:      map[string]any{},
		}
		if err := g.plugins.RunBeforeUpstream(ctx, uc); err != nil {
			return nil, "", err
		}
		body = uc.Body
	}

	if cand.BackendFamily == "vertex" {
		return g.vertex.Do(ctx, cand.VertexChannel, upstreamModel, method, path, rawQuery, headers, body)
	}
	return g.aistudio.Do(ctx, cand.AIStudioChannel, cand.AIStudioKey, method, path, rawQuery, headers, body, isOpenAICloud)
}

func (g *Gateway) handleSuccessResponse(
	w http.ResponseWriter,
	r *http.Request,
	p dispatchPlan,
	cand scheduler.Candidate,
	lease *ledger.Lease,
	resp *http.Response,
	translatedReq []byte,
	reqID, requestedModel, upstreamModel, serviceTier string,
	startTime time.Time,
) {
	defer resp.Body.Close()
	defer lease.Release()

	ct := resp.Header.Get("Content-Type")
	isSSE := p.isStream || strings.Contains(strings.ToLower(ct), "text/event-stream")

	if isSSE {
		g.streamSSEResponse(w, r, p, cand, lease, resp, translatedReq, reqID, requestedModel, upstreamModel, serviceTier, startTime)
		return
	}

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 100<<20))
	if err != nil {
		lease.Release()
		writeNormalizedError(w, p.clientProto, http.StatusBadGateway, "read upstream response: "+proxy.SanitizeError(err))
		return
	}

	// Extract usage & stateful resource ID from raw upstream JSON before translating.
	usage := extractUsageMetrics(respBytes, upstreamModel, serviceTier, cand.IsFreeTier)
	if usage.ServiceTier == "" {
		usage.ServiceTier = "standard"
	}
	costMicro := g.catalog.CalculateCostMicroUSD(p.cfg, usage)

	// Record stateful resource affinity if this created a new interaction/voice/agent/batch/cache/env.
	createdID := extractCreatedResourceID(respBytes, p.recordResourceKind)
	bgKept := false
	if p.recordResourceKind != "" && createdID != "" {
		ttl := affinity.PaidTierRetention
		if cand.IsFreeTier {
			ttl = affinity.FreeTierRetention
		}
		rec := affinity.Record{
			ResourceID:    createdID,
			ResourceKind:  p.recordResourceKind,
			UpstreamID:    createdID,
			TokenID:       p.tok.ID,
			BackendFamily: cand.BackendFamily,
			ChannelID:     cand.ChannelID,
			ProjectID:     cand.ProjectID,
			KeyID:         cand.KeyID,
			IsBackground:  p.isBackground,
			ExpiresAt:     time.Now().UTC().Add(ttl),
		}
		if p.isBackground {
			// Synchronous WAL persist + keep deposit held until terminal status!
			_ = g.affinity.PutSync(rec)
			if keepErr := lease.KeepForBackgroundJob(createdID, 2*time.Hour); keepErr == nil {
				bgKept = true
			}
		} else {
			g.affinity.Put(rec)
		}
	}

	// If this was a stateful poll/cancel/delete on an interaction, check terminal status to settle held background deposit!
	if p.statefulKind == "interaction" && p.statefulLookupID != "" {
		status, _ := vertexnorm.ExtractTopLevelStringField(respBytes, "status")
		if r.Method == http.MethodDelete || strings.HasSuffix(p.upstreamPath, "/cancel") || isTerminalInteractionStatus(status) {
			g.ledger.CompleteBackgroundJob(p.statefulLookupID, ledger.UsageLogEntry{
				RequestID:        reqID,
				TokenID:          p.tok.ID,
				ChannelID:        cand.ChannelID,
				BackendFamily:    cand.BackendFamily,
				Model:            upstreamModel,
				ServiceTier:      usage.ServiceTier,
				PromptTokens:     usage.PromptTokens,
				CachedTokens:     usage.CachedTokens,
				OutputTokens:     usage.OutputTokens,
				ThinkingTokens:   usage.ThinkingTokens,
				GroundingQueries: usage.GroundingQueries,
				CostMicroUSD:     costMicro,
				StatusCode:       resp.StatusCode,
				LatencyMS:        time.Since(startTime).Milliseconds(),
			})
			if r.Method == http.MethodDelete {
				g.affinity.Delete(p.statefulLookupID)
			}
		}
	}

	// Translate response back to downstream protocol if needed.
	outBytes := respBytes
	if p.clientProto != p.upstreamProto {
		translated, tErr := g.translator.TranslateNonStreamResponse(r.Context(), p.clientProto, p.upstreamProto, requestedModel, upstreamModel, p.rawBody, translatedReq, respBytes)
		if tErr == nil && len(translated) > 0 {
			outBytes = translated
		}
	} else if p.backfillRespModel && requestedModel != "" {
		if patched, changed, _ := vertexnorm.ReplaceTopLevelStringField(outBytes, "model", requestedModel); changed {
			outBytes = patched
		}
	}

	if ct == "" {
		ct = "application/json"
	}
	w.Header().Set("Content-Type", ct)
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(outBytes)

	// Settle lease (no-op if promoted to background job or skipDeposit).
	// For 2xx background responses lacking a createdID (or where KeepForBackgroundJob failed),
	// bgKept remains false so actual usage is settled and the hold is freed immediately.
	if !bgKept && !p.skipDeposit {
		entry := ledger.UsageLogEntry{
			RequestID:        reqID,
			TokenID:          p.tok.ID,
			ChannelID:        cand.ChannelID,
			BackendFamily:    cand.BackendFamily,
			Model:            upstreamModel,
			ServiceTier:      usage.ServiceTier,
			PromptTokens:     usage.PromptTokens,
			CachedTokens:     usage.CachedTokens,
			CacheWriteTokens: usage.CacheWriteTokens,
			OutputTokens:     usage.OutputTokens,
			ThinkingTokens:   usage.ThinkingTokens,
			GroundingQueries: usage.GroundingQueries,
			CostMicroUSD:     costMicro,
			StatusCode:       resp.StatusCode,
			LatencyMS:        time.Since(startTime).Milliseconds(),
		}
		lease.Settle(entry)
		g.plugins.NotifyUsageSettled(r.Context(), toPluginUsage(entry, time.Since(startTime)))
	}
	if g.telemetry != nil {
		g.telemetry.RecordRequest(r.Context(), telemetry.RequestObservation{
			Protocol:       string(p.clientProto),
			Model:          upstreamModel,
			BackendFamily:  cand.BackendFamily,
			StatusCode:     resp.StatusCode,
			Latency:        time.Since(startTime),
			FastPath:       p.clientProto == p.upstreamProto && !p.isOpenAICloud && !g.plugins.HasJSONMutationHook(),
			PromptTokens:   usage.PromptTokens,
			CachedTokens:   usage.CachedTokens,
			OutputTokens:   usage.OutputTokens,
			ThinkingTokens: usage.ThinkingTokens,
			CostUSD:        catalog.MicroToUSD(costMicro),
		})
	}
}

func (g *Gateway) streamSSEResponse(
	w http.ResponseWriter,
	r *http.Request,
	p dispatchPlan,
	cand scheduler.Candidate,
	lease *ledger.Lease,
	resp *http.Response,
	translatedReq []byte,
	reqID, requestedModel, upstreamModel, serviceTier string,
	startTime time.Time,
) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(resp.StatusCode)

	flusher, _ := w.(http.Flusher)
	if flusher != nil {
		flusher.Flush()
	}

	var st translator.StreamTranslator
	if p.clientProto != p.upstreamProto {
		st = g.translator.NewStreamTranslator(p.clientProto, p.upstreamProto, requestedModel, upstreamModel, p.rawBody, translatedReq)
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 64*1024), 8*1024*1024)

	aggUsage := catalog.UsageMetrics{
		Model:       upstreamModel,
		ServiceTier: serviceTier,
		IsFreeTier:  cand.IsFreeTier,
	}
	seq := 0
	var recordedInteractionID string

	for scanner.Scan() {
		line := scanner.Bytes()
		if bytes.HasPrefix(line, []byte("data:")) {
			data := bytes.TrimSpace(line[5:])
			if len(data) > 0 && !bytes.Equal(data, []byte("[DONE]")) {
				u := extractUsageMetrics(data, upstreamModel, "", cand.IsFreeTier)
				mergeUsage(&aggUsage, u)

				if p.recordResourceKind == "interaction" && recordedInteractionID == "" {
					if id := extractCreatedResourceID(data, "interaction"); id != "" {
						recordedInteractionID = id
						ttl := affinity.PaidTierRetention
						if cand.IsFreeTier {
							ttl = affinity.FreeTierRetention
						}
						g.affinity.Put(affinity.Record{
							ResourceID:    id,
							ResourceKind:  "interaction",
							UpstreamID:    id,
							TokenID:       p.tok.ID,
							BackendFamily: cand.BackendFamily,
							ChannelID:     cand.ChannelID,
							ProjectID:     cand.ProjectID,
							KeyID:         cand.KeyID,
							ExpiresAt:     time.Now().UTC().Add(ttl),
						})
					}
				}
			}

			seq++
			if len(g.plugins.List()) > 0 {
				_ = g.plugins.RunStreamChunk(r.Context(), &plugin.StreamChunkContext{
					RequestID:      reqID,
					ClientProtocol: string(p.clientProto),
					Model:          upstreamModel,
					Chunk:          data,
					Seq:            seq,
				})
			}

			if st != nil {
				outChunks, _ := st.TranslateChunk(data)
				for _, ch := range outChunks {
					_, _ = w.Write(ch)
				}
			} else {
				if p.backfillRespModel && requestedModel != "" && len(data) > 0 && data[0] == '{' {
					if patched, changed, _ := vertexnorm.ReplaceTopLevelStringField(data, "model", requestedModel); changed {
						_, _ = w.Write([]byte("data: "))
						_, _ = w.Write(patched)
						_, _ = w.Write([]byte("\n\n"))
						if flusher != nil {
							flusher.Flush()
						}
						continue
					}
				}
				_, _ = w.Write(line)
				_, _ = w.Write([]byte("\n"))
			}
			if flusher != nil {
				flusher.Flush()
			}
			continue
		}

		// Forward non-data SSE lines (event:, empty separators) on pass-through streams.
		if st == nil {
			_, _ = w.Write(line)
			_, _ = w.Write([]byte("\n"))
			if len(line) == 0 && flusher != nil {
				flusher.Flush()
			}
		}
	}

	if st != nil {
		if tail, err := st.Flush(); err == nil {
			for _, ch := range tail {
				_, _ = w.Write(ch)
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
	}

	if aggUsage.ServiceTier == "" {
		aggUsage.ServiceTier = "standard"
	}
	costMicro := g.catalog.CalculateCostMicroUSD(p.cfg, aggUsage)
	if !p.skipDeposit {
		entry := ledger.UsageLogEntry{
			RequestID:        reqID,
			TokenID:          p.tok.ID,
			ChannelID:        cand.ChannelID,
			BackendFamily:    cand.BackendFamily,
			Model:            upstreamModel,
			ServiceTier:      aggUsage.ServiceTier,
			PromptTokens:     aggUsage.PromptTokens,
			CachedTokens:     aggUsage.CachedTokens,
			CacheWriteTokens: aggUsage.CacheWriteTokens,
			OutputTokens:     aggUsage.OutputTokens,
			ThinkingTokens:   aggUsage.ThinkingTokens,
			GroundingQueries: aggUsage.GroundingQueries,
			CostMicroUSD:     costMicro,
			StatusCode:       resp.StatusCode,
			LatencyMS:        time.Since(startTime).Milliseconds(),
		}
		lease.Settle(entry)
		g.plugins.NotifyUsageSettled(r.Context(), toPluginUsage(entry, time.Since(startTime)))
	}
	if g.telemetry != nil {
		g.telemetry.RecordRequest(r.Context(), telemetry.RequestObservation{
			Protocol:       string(p.clientProto),
			Model:          upstreamModel,
			BackendFamily:  cand.BackendFamily,
			StatusCode:     resp.StatusCode,
			Latency:        time.Since(startTime),
			FastPath:       p.clientProto == p.upstreamProto && !p.isOpenAICloud && !g.plugins.HasJSONMutationHook(),
			PromptTokens:   aggUsage.PromptTokens,
			CachedTokens:   aggUsage.CachedTokens,
			OutputTokens:   aggUsage.OutputTokens,
			ThinkingTokens: aggUsage.ThinkingTokens,
			CostUSD:        catalog.MicroToUSD(costMicro),
		})
	}
}

func hasUnsafePath(cleanPath, rawPath string) bool {
	check := func(s string) bool {
		if s == "" {
			return false
		}
		if strings.Contains(s, "\\") || strings.Contains(s, "\x00") {
			return true
		}
		lower := strings.ToLower(s)
		if strings.Contains(lower, "%2e") || strings.Contains(lower, "%2f") || strings.Contains(lower, "%5c") {
			return true
		}
		for _, seg := range strings.Split(s, "/") {
			if seg == ".." || seg == "." {
				return true
			}
		}
		return false
	}
	return check(cleanPath) || check(rawPath)
}

func splitModelActionPath(path string) (model, action, prefix string) {
	if strings.HasPrefix(path, "/v1beta/models/") {
		prefix = "/v1beta"
		path = strings.TrimPrefix(path, "/v1beta/models/")
	} else if strings.HasPrefix(path, "/v1/models/") {
		prefix = "/v1"
		path = strings.TrimPrefix(path, "/v1/models/")
	} else {
		return "", "", ""
	}
	if idx := strings.IndexByte(path, ':'); idx >= 0 {
		return path[:idx], path[idx+1:], prefix
	}
	return strings.Trim(path, "/"), "", prefix
}

func isBatchRoute(p dispatchPlan) bool {
	if p.recordResourceKind == "batch" || p.statefulKind == "batch" {
		return true
	}
	_, action, _ := splitModelActionPath(p.upstreamPath)
	return strings.EqualFold(action, "batchGenerateContent") || strings.EqualFold(action, "asyncBatchEmbedContent")
}

func isStatefulCollectionCreate(path string) bool {
	return statefulCollectionKind(path) != ""
}

func statefulCollectionKind(path string) string {
	rest := strings.TrimPrefix(strings.TrimPrefix(path, "/v1beta/"), "/v1/")
	switch strings.Trim(rest, "/") {
	case "cachedContents":
		return "cached_content"
	case "batches":
		return "batch"
	case "voices":
		return "voice"
	case "agents", "agents/templates":
		return "agent"
	case "environments":
		return "environment"
	case "fileSearchStores":
		return "file_search_store"
	case "operations":
		return "operation"
	case "webhooks":
		return "webhook"
	default:
		return ""
	}
}

func extractCreatedResourceID(raw []byte, kind string) string {
	if id, ok := vertexnorm.ExtractTopLevelStringField(raw, "id"); ok && id != "" {
		return id
	}
	if name, ok := vertexnorm.ExtractTopLevelStringField(raw, "name"); ok && name != "" {
		if idx := strings.LastIndexByte(name, '/'); idx >= 0 {
			return name[idx+1:]
		}
		return name
	}
	// Streaming interaction.start event carries nested interaction.id.
	if kind == "interaction" && bytes.Contains(raw, []byte(`"interaction"`)) {
		var env struct {
			Interaction struct {
				ID string `json:"id"`
			} `json:"interaction"`
		}
		if json.Unmarshal(raw, &env) == nil && env.Interaction.ID != "" {
			return env.Interaction.ID
		}
	}
	return ""
}

func isTerminalInteractionStatus(status string) bool {
	switch status {
	case "completed", "failed", "cancelled", "incomplete", "budget_exceeded":
		return true
	default:
		return false
	}
}

func writeModelResolveError(w http.ResponseWriter, proto vertexnorm.Protocol, err error) {
	status := http.StatusForbidden
	if errors.Is(err, catalog.ErrModelNotEnabled) {
		status = http.StatusNotFound
	}
	writeNormalizedError(w, proto, status, err.Error())
}

func writeNormalizedError(w http.ResponseWriter, proto vertexnorm.Protocol, status int, msg string) {
	ct, body := vertexnorm.NormalizeErrorEnvelope(proto, status, []byte(msg))
	w.Header().Set("Content-Type", ct)
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

func toPluginUsage(e ledger.UsageLogEntry, lat time.Duration) *plugin.UsageRecord {
	return &plugin.UsageRecord{
		RequestID:        e.RequestID,
		TokenID:          e.TokenID,
		ChannelID:        e.ChannelID,
		BackendFamily:    e.BackendFamily,
		Model:            e.Model,
		ServiceTier:      e.ServiceTier,
		PromptTokens:     e.PromptTokens,
		CachedTokens:     e.CachedTokens,
		CacheWriteTokens: e.CacheWriteTokens,
		OutputTokens:     e.OutputTokens,
		ThinkingTokens:   e.ThinkingTokens,
		GroundingQueries: e.GroundingQueries,
		LiveAudioSeconds: e.LiveAudioSeconds,
		LiveVideoSeconds: e.LiveVideoSeconds,
		CostMicroUSD:     e.CostMicroUSD,
		Latency:          lat,
		StatusCode:       e.StatusCode,
		SettledAt:        e.CreatedAt,
	}
}
