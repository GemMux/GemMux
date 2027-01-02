// Package admin implements GemMux's native /api/admin/v1 REST control plane
// protected by a single Admin Secret (aligned with CLIProxyAPI's simplicity).
package admin

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gemmux/gemmux/internal/catalog"
	"github.com/gemmux/gemmux/internal/config"
	"github.com/gemmux/gemmux/internal/desktop"
	"github.com/gemmux/gemmux/internal/files"
	"github.com/gemmux/gemmux/internal/ledger"
	"github.com/gemmux/gemmux/internal/live"
	"github.com/gemmux/gemmux/internal/scheduler"
	"github.com/gemmux/gemmux/internal/upstream/proxy"
	"github.com/gemmux/gemmux/internal/upstream/vertex"
	"github.com/gemmux/gemmux/internal/wasmhost"
)

// Handler serves /api/admin/v1/* endpoints.
type Handler struct {
	cfgMgr      *config.Manager
	catalog     *catalog.Catalog
	scheduler   *scheduler.Scheduler
	ledger      *ledger.Ledger
	proxyPool   *proxy.Pool
	vertexTrans *vertex.Transport
	files       *files.Manager
	live        *live.Handler
	wasm        *wasmhost.Manager
	injector    *desktop.Injector
	mux         *http.ServeMux

	authMu     sync.Mutex
	failedAuth map[string][]time.Time
}

const (
	adminAuthMaxFailures = 20
	adminAuthWindow      = time.Minute
)

// New constructs the Admin REST API handler.
func New(cfgMgr *config.Manager, cat *catalog.Catalog, sched *scheduler.Scheduler, led *ledger.Ledger, pool *proxy.Pool) *Handler {
	h := &Handler{
		cfgMgr:      cfgMgr,
		catalog:     cat,
		scheduler:   sched,
		ledger:      led,
		proxyPool:   pool,
		vertexTrans: vertex.New(pool),
		mux:         http.NewServeMux(),
		failedAuth:  make(map[string][]time.Time),
	}
	h.routes()
	return h
}

// AttachRuntimeModules attaches optional v0.2 Files & Live telemetry providers.
func (h *Handler) AttachRuntimeModules(fm *files.Manager, lv *live.Handler) {
	h.files = fm
	h.live = lv
}

// AttachV03Modules attaches optional v0.3 wazero WASM host & local CLI tool injector.
func (h *Handler) AttachV03Modules(wm *wasmhost.Manager, inj *desktop.Injector) {
	h.wasm = wm
	h.injector = inj
}

func (h *Handler) routes() {
	h.mux.HandleFunc("GET /api/admin/v1/auth/status", h.handleAuthStatus)
	h.mux.HandleFunc("POST /api/admin/v1/auth/change-secret", h.handleChangeSecret)
	h.mux.HandleFunc("GET /api/admin/v1/dashboard", h.handleDashboard)
	h.mux.HandleFunc("POST /api/admin/v1/health/reset", h.handleHealthReset)
	h.mux.HandleFunc("GET /api/admin/v1/config", h.handleGetConfig)
	h.mux.HandleFunc("PUT /api/admin/v1/config", h.handlePutConfig)
	h.mux.HandleFunc("GET /api/admin/v1/config/yaml", h.handleGetYAML)
	h.mux.HandleFunc("PUT /api/admin/v1/config/yaml", h.handlePutYAML)
	h.mux.HandleFunc("GET /api/admin/v1/pricing", h.handlePricing)
	h.mux.HandleFunc("POST /api/admin/v1/pricing/sync", h.handlePricingSync)
	h.mux.HandleFunc("GET /api/admin/v1/usage", h.handleUsage)
	h.mux.HandleFunc("POST /api/admin/v1/upstreams/test", h.handleTestUpstream)
	h.mux.HandleFunc("POST /api/admin/v1/upstreams/fetch-models", h.handleFetchModels)
	h.mux.HandleFunc("POST /api/admin/v1/models/upsert", h.handleUpsertModel)
	h.mux.HandleFunc("DELETE /api/admin/v1/models/{id}", h.handleDeleteModel)
	h.mux.HandleFunc("POST /api/admin/v1/tokens", h.handleCreateToken)
	h.mux.HandleFunc("DELETE /api/admin/v1/tokens/{id}", h.handleDeleteToken)
	h.mux.HandleFunc("GET /api/admin/v1/files", h.handleFilesStatus)
	h.mux.HandleFunc("GET /api/admin/v1/live", h.handleLiveStatus)
	h.mux.HandleFunc("GET /api/admin/v1/plugins", h.handlePluginsStatus)
	h.mux.HandleFunc("POST /api/admin/v1/plugins/reload", h.handlePluginsReload)
	h.mux.HandleFunc("GET /api/admin/v1/plugins/registry", h.handlePluginsRegistry)
	h.mux.HandleFunc("POST /api/admin/v1/plugins/install", h.handlePluginsInstall)
	h.mux.HandleFunc("POST /api/admin/v1/plugins/toggle", h.handlePluginsToggle)
	h.mux.HandleFunc("DELETE /api/admin/v1/plugins/{name}", h.handlePluginsDelete)
	h.mux.HandleFunc("GET /api/admin/v1/desktop/clients", h.handleDesktopClients)
	h.mux.HandleFunc("POST /api/admin/v1/desktop/inject", h.handleDesktopInject)
	h.mux.HandleFunc("POST /api/admin/v1/desktop/restore", h.handleDesktopRestore)
}

func (h *Handler) pluginsStatusPayload(extra map[string]any) map[string]any {
	payload := map[string]any{"plugins": h.wasm.Snapshot()}
	if reg := h.wasm.CachedRegistryPlugins(); reg != nil {
		payload["registry_plugins"] = reg
	}
	for k, v := range extra {
		payload[k] = v
	}
	return payload
}

func (h *Handler) handlePluginsStatus(w http.ResponseWriter, _ *http.Request) {
	if h.wasm == nil {
		writeJSON(w, http.StatusOK, map[string]any{"plugins": []any{}})
		return
	}
	writeJSON(w, http.StatusOK, h.pluginsStatusPayload(nil))
}

func (h *Handler) handlePluginsReload(w http.ResponseWriter, r *http.Request) {
	if h.wasm == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "wasmhost unavailable"})
		return
	}
	if err := h.wasm.Reload(r.Context()); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, h.pluginsStatusPayload(nil))
}

func (h *Handler) handlePluginsRegistry(w http.ResponseWriter, r *http.Request) {
	if h.wasm == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "wasmhost unavailable"})
		return
	}
	idx, err := h.wasm.FetchRegistry(r.Context(), r.URL.Query().Get("url"))
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, idx)
}

func (h *Handler) handlePluginsInstall(w http.ResponseWriter, r *http.Request) {
	if h.wasm == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "wasmhost unavailable"})
		return
	}
	var req wasmhost.InstallRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	st, err := h.wasm.InstallFromRegistry(r.Context(), req)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, h.pluginsStatusPayload(map[string]any{"plugin": st}))
}

func (h *Handler) handlePluginsToggle(w http.ResponseWriter, r *http.Request) {
	if h.wasm == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "wasmhost unavailable"})
		return
	}
	var req struct {
		Name    string `json:"name"`
		Enabled bool   `json:"enabled"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 32<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := h.wasm.SetEnabled(r.Context(), req.Name, req.Enabled); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, h.pluginsStatusPayload(nil))
}

func (h *Handler) handlePluginsDelete(w http.ResponseWriter, r *http.Request) {
	if h.wasm == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "wasmhost unavailable"})
		return
	}
	name := r.PathValue("name")
	if err := h.wasm.Uninstall(r.Context(), name); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, h.pluginsStatusPayload(nil))
}

func (h *Handler) handleDesktopClients(w http.ResponseWriter, _ *http.Request) {
	if h.injector == nil {
		writeJSON(w, http.StatusOK, map[string]any{"clients": []any{}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"clients": h.injector.ListClients()})
}

func (h *Handler) handleDesktopInject(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackAdminRequest(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "local CLI config injection is restricted to direct loopback (127.0.0.1 / ::1) requests"})
		return
	}
	if h.injector == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "desktop injector unavailable"})
		return
	}
	var req struct {
		ToolID  string `json:"tool_id"`
		BaseURL string `json:"base_url"`
		APIKey  string `json:"api_key"`
		TokenID string `json:"token_id"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 32<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	apiKey, err := h.resolveInjectAPIKey(req.TokenID, req.APIKey)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	st, err := h.injector.Inject(req.ToolID, req.BaseURL, apiKey)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (h *Handler) resolveInjectAPIKey(tokenID, rawAPIKey string) (string, error) {
	cfg := h.cfgMgr.Get()
	if id := strings.TrimSpace(tokenID); id != "" {
		for _, tok := range cfg.Tokens {
			if tok.ID == id {
				if !tok.Enabled {
					return "", &injectResolveError{msg: "client token is disabled"}
				}
				if strings.TrimSpace(tok.Key) == "" {
					return "", &injectResolveError{msg: "client token has empty key"}
				}
				return tok.Key, nil
			}
		}
		return "", &injectResolveError{msg: "client token not found"}
	}
	if key := strings.TrimSpace(rawAPIKey); key != "" && key != RedactedSecret {
		return key, nil
	}
	for _, tok := range cfg.Tokens {
		if tok.Enabled && strings.TrimSpace(tok.Key) != "" {
			return tok.Key, nil
		}
	}
	return "", &injectResolveError{msg: "no enabled client token available"}
}

type injectResolveError struct {
	msg string
}

func (e *injectResolveError) Error() string {
	return e.msg
}

func (h *Handler) handleDesktopRestore(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackAdminRequest(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "local CLI config restoration is restricted to direct loopback (127.0.0.1 / ::1) requests"})
		return
	}
	if h.injector == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "desktop injector unavailable"})
		return
	}
	var req struct {
		ToolID string `json:"tool_id"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 32<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	st, err := h.injector.Restore(req.ToolID)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (h *Handler) handleFilesStatus(w http.ResponseWriter, _ *http.Request) {
	if h.files == nil {
		writeJSON(w, http.StatusOK, map[string]any{"entries": []any{}, "lifecycle_warnings": []any{}})
		return
	}
	writeJSON(w, http.StatusOK, h.files.SnapshotStatus())
}

func (h *Handler) handleLiveStatus(w http.ResponseWriter, _ *http.Request) {
	if h.live == nil {
		writeJSON(w, http.StatusOK, map[string]any{"sessions": []any{}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sessions": h.live.ActiveSessionsSnapshot()})
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if isMutatingMethod(r.Method) && !isAllowedOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "cross-origin admin mutation rejected"})
		return
	}
	ip := clientIP(r)
	if h.isAuthRateLimited(ip) {
		w.Header().Set("Retry-After", "60")
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many failed authentication attempts; retry in 60 seconds"})
		return
	}
	if !h.authorized(r) {
		h.recordAuthFailure(ip)
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid or missing admin secret"})
		return
	}
	h.clearAuthFailures(ip)
	if h.isDefaultAdminSecret() && !isAllowedDuringSecretRotation(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{
			"error":                    "default admin secret active; rotate server.admin_secret via POST /api/admin/v1/auth/change-secret first",
			"must_change_admin_secret": true,
		})
		return
	}
	h.mux.ServeHTTP(w, r)
}

func isAllowedDuringSecretRotation(r *http.Request) bool {
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/admin/v1/auth/status":
		return true
	case r.Method == http.MethodPost && r.URL.Path == "/api/admin/v1/auth/change-secret":
		return true
	default:
		return false
	}
}

func isLoopbackAdminRequest(r *http.Request) bool {
	if strings.TrimSpace(r.Header.Get("X-Forwarded-For")) != "" ||
		strings.TrimSpace(r.Header.Get("Forwarded")) != "" ||
		strings.TrimSpace(r.Header.Get("X-Real-IP")) != "" {
		return false
	}
	ip := net.ParseIP(strings.Trim(clientIP(r), "[]"))
	return ip != nil && ip.IsLoopback()
}

func (h *Handler) authorized(r *http.Request) bool {
	secret := strings.TrimSpace(h.cfgMgr.Get().Server.AdminSecret)
	// Fail-closed: never grant unauthenticated admin access if admin_secret is empty.
	if secret == "" {
		return false
	}
	provided := strings.TrimSpace(r.Header.Get("X-Admin-Secret"))
	if provided == "" {
		auth := strings.TrimSpace(r.Header.Get("Authorization"))
		if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
			provided = strings.TrimSpace(auth[7:])
		}
	}
	return subtle.ConstantTimeCompare([]byte(provided), []byte(secret)) == 1
}

func (h *Handler) isDefaultAdminSecret() bool {
	return strings.TrimSpace(h.cfgMgr.Get().Server.AdminSecret) == config.DefaultAdminSecret
}

func (h *Handler) handleAuthStatus(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"must_change_admin_secret": h.isDefaultAdminSecret(),
	})
}

func (h *Handler) handleChangeSecret(w http.ResponseWriter, r *http.Request) {
	var req struct {
		NewSecret string `json:"new_secret"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	next := strings.TrimSpace(req.NewSecret)
	if len(next) < 8 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "new admin secret must be at least 8 characters"})
		return
	}
	if next == config.DefaultAdminSecret || next == RedactedSecret {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "new admin secret cannot be the default or redacted placeholder"})
		return
	}
	if err := h.cfgMgr.Update(func(c *config.Config) error {
		c.Server.AdminSecret = next
		return nil
	}); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":                   "updated",
		"must_change_admin_secret": false,
	})
}

func isMutatingMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

func isAllowedOrigin(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	// Allow Wails desktop WebView origin.
	if strings.EqualFold(u.Scheme, "wails") || strings.EqualFold(u.Hostname(), "wails.localhost") {
		return true
	}
	if r.Host == "" {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}

func clientIP(r *http.Request) string {
	if host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr)); err == nil && host != "" {
		return host
	}
	if ra := strings.TrimSpace(r.RemoteAddr); ra != "" {
		return ra
	}
	return "local"
}

func (h *Handler) isAuthRateLimited(ip string) bool {
	cutoff := time.Now().Add(-adminAuthWindow)
	h.authMu.Lock()
	defer h.authMu.Unlock()
	list := h.failedAuth[ip]
	if len(list) == 0 {
		return false
	}
	kept := list[:0]
	for _, ts := range list {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) == 0 {
		delete(h.failedAuth, ip)
		return false
	}
	h.failedAuth[ip] = kept
	return len(kept) >= adminAuthMaxFailures
}

func (h *Handler) recordAuthFailure(ip string) {
	now := time.Now()
	cutoff := now.Add(-adminAuthWindow)
	h.authMu.Lock()
	defer h.authMu.Unlock()
	// Bound tracked IP entries to prevent memory growth under distributed scans.
	if len(h.failedAuth) > 4096 {
		for k, v := range h.failedAuth {
			if len(v) == 0 || !v[len(v)-1].After(cutoff) {
				delete(h.failedAuth, k)
			}
		}
	}
	list := h.failedAuth[ip]
	kept := list[:0]
	for _, ts := range list {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	h.failedAuth[ip] = append(kept, now)
}

func (h *Handler) clearAuthFailures(ip string) {
	h.authMu.Lock()
	delete(h.failedAuth, ip)
	h.authMu.Unlock()
}

func (h *Handler) handleDashboard(w http.ResponseWriter, _ *http.Request) {
	cfg := h.cfgMgr.Get()
	enabledModels := 0
	for _, m := range cfg.Models {
		if m.Enabled {
			enabledModels++
		}
	}
	activeTokens := 0
	for _, t := range cfg.Tokens {
		if t.Enabled {
			activeTokens++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"must_change_admin_secret": h.isDefaultAdminSecret(),
		"summary": map[string]any{
			"aistudio_channels": len(cfg.Upstreams.AIStudio),
			"vertex_channels":   len(cfg.Upstreams.Vertex),
			"enabled_models":    enabledModels,
			"total_models":      len(cfg.Models),
			"active_tokens":     activeTokens,
		},
		"scopes": h.ledger.SnapshotStats(),
		"health": h.scheduler.HealthSnapshot(cfg),
	})
}

func (h *Handler) handleGetConfig(w http.ResponseWriter, _ *http.Request) {
	redacted, err := redactConfig(h.cfgMgr.Get())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, redacted)
}

func (h *Handler) handlePutConfig(w http.ResponseWriter, r *http.Request) {
	rawBody, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	err = h.cfgMgr.Update(func(c *config.Config) error {
		merged, mergeErr := mergeConfigJSON(c, rawBody)
		if mergeErr != nil {
			return mergeErr
		}
		*c = *merged
		return nil
	})
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	h.scheduler.ResetDeadKeys()
	redacted, err := redactConfig(h.cfgMgr.Get())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, redacted)
}

func (h *Handler) handleGetYAML(w http.ResponseWriter, _ *http.Request) {
	raw, err := h.cfgMgr.RawYAML()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "text/yaml; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

func (h *Handler) handlePutYAML(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := h.cfgMgr.ReplaceRawYAML(raw); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	h.scheduler.ResetDeadKeys()
	writeJSON(w, http.StatusOK, map[string]string{"status": "saved"})
}

func (h *Handler) handlePricing(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"pricing":        h.catalog.AllPricingSpecs(),
		"sync_status":    h.catalog.PricingSyncStatus(),
		"price_sync_url": h.cfgMgr.Get().Server.PriceSyncURL,
	})
}

func (h *Handler) handlePricingSync(w http.ResponseWriter, r *http.Request) {
	var req struct {
		URL string `json:"url,omitempty"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&req)
	syncURL := strings.TrimSpace(req.URL)
	if syncURL == "" {
		syncURL = strings.TrimSpace(h.cfgMgr.Get().Server.PriceSyncURL)
	}
	if syncURL == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "no price_sync_url configured or provided"})
		return
	}
	n, err := h.catalog.SyncRemotePricing(r.Context(), nil, syncURL)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"synced":      n,
		"sync_status": h.catalog.PricingSyncStatus(),
		"pricing":     h.catalog.AllPricingSpecs(),
	})
}

func (h *Handler) handleHealthReset(w http.ResponseWriter, r *http.Request) {
	var req struct {
		UniqueKey string `json:"unique_key"`
	}
	if r.Body != nil {
		raw, err := io.ReadAll(io.LimitReader(r.Body, 16<<10))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if len(strings.TrimSpace(string(raw))) > 0 {
			if err := json.Unmarshal(raw, &req); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
		}
	}
	if key := strings.TrimSpace(req.UniqueKey); key != "" {
		h.scheduler.ResetKey(key)
	} else {
		h.scheduler.ResetDeadKeys()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"health": h.scheduler.HealthSnapshot(h.cfgMgr.Get()),
	})
}

func (h *Handler) handleUsage(w http.ResponseWriter, r *http.Request) {
	qv := r.URL.Query()
	query := ledger.UsageQuery{
		TokenID:   strings.TrimSpace(qv.Get("token_id")),
		ChannelID: strings.TrimSpace(qv.Get("channel_id")),
		Model:     strings.TrimSpace(qv.Get("model")),
		RequestID: strings.TrimSpace(qv.Get("request_id")),
		Limit:     100,
	}
	if raw := strings.TrimSpace(qv.Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid limit parameter"})
			return
		}
		query.Limit = n
	}
	if raw := strings.TrimSpace(qv.Get("status_code")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid status_code parameter"})
			return
		}
		query.StatusCode = n
	}
	if raw := strings.TrimSpace(qv.Get("before_id")); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n <= 0 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid before_id parameter"})
			return
		}
		query.BeforeID = n
	}
	logs, nextBeforeID, err := h.ledger.QueryUsage(query)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	resp := map[string]any{"logs": logs}
	if nextBeforeID > 0 {
		resp["next_before_id"] = nextBeforeID
	}
	writeJSON(w, http.StatusOK, resp)
}

type upstreamTestRequest struct {
	Backend   string                  `json:"backend"`
	ChannelID string                  `json:"channel_id,omitempty"`
	KeyID     string                  `json:"key_id,omitempty"`
	AIStudio  *config.AIStudioChannel `json:"aistudio,omitempty"`
	Vertex    *config.VertexChannel   `json:"vertex,omitempty"`
}

type upstreamTestResponse struct {
	OK         bool                        `json:"ok"`
	Status     string                      `json:"status"` // healthy | invalid
	Backend    string                      `json:"backend"`
	ChannelID  string                      `json:"channel_id,omitempty"`
	KeyID      string                      `json:"key_id,omitempty"`
	LatencyMS  int64                       `json:"latency_ms"`
	ModelCount int                         `json:"model_count,omitempty"`
	Models     []catalog.UpstreamModelInfo `json:"models,omitempty"`
	Endpoint   string                      `json:"endpoint,omitempty"`
	Message    string                      `json:"message,omitempty"`
	Error      string                      `json:"error,omitempty"`
}

func sanitizeUpstreamError(err error, secrets ...string) string {
	if err == nil {
		return ""
	}
	msg := proxy.SanitizeError(err)
	for _, s := range secrets {
		trimmed := strings.TrimSpace(s)
		if trimmed != "" && len(trimmed) >= 4 {
			msg = strings.ReplaceAll(msg, trimmed, "[REDACTED]")
		}
	}
	if len(msg) > 320 {
		msg = msg[:320] + "…"
	}
	return msg
}

func endpointHost(rawURL, fallback string) string {
	if u, err := url.Parse(strings.TrimSpace(rawURL)); err == nil && u.Host != "" {
		return u.Host
	}
	return fallback
}

func (h *Handler) handleTestUpstream(w http.ResponseWriter, r *http.Request) {
	var req upstreamTestRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 512<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	cfg := h.cfgMgr.Get()
	backend := strings.ToLower(strings.TrimSpace(req.Backend))
	if backend == "" {
		switch {
		case req.AIStudio != nil:
			backend = "aistudio"
		case req.Vertex != nil:
			backend = "vertex"
		case strings.TrimSpace(req.ChannelID) != "":
			for i := range cfg.Upstreams.AIStudio {
				if cfg.Upstreams.AIStudio[i].ID == req.ChannelID {
					backend = "aistudio"
					break
				}
			}
			if backend == "" {
				for i := range cfg.Upstreams.Vertex {
					if cfg.Upstreams.Vertex[i].ID == req.ChannelID {
						backend = "vertex"
						break
					}
				}
			}
		}
	}

	switch backend {
	case "aistudio":
		h.probeAIStudio(w, r, cfg, req)
	case "vertex":
		h.probeVertex(w, r, cfg, req)
	default:
		if strings.TrimSpace(req.ChannelID) != "" {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "upstream channel not found"})
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "backend must be aistudio or vertex"})
	}
}

func (h *Handler) probeAIStudio(w http.ResponseWriter, r *http.Request, cfg *config.Config, req upstreamTestRequest) {
	var ch config.AIStudioChannel
	var existing *config.AIStudioChannel
	lookupID := strings.TrimSpace(req.ChannelID)
	if lookupID == "" && req.AIStudio != nil {
		lookupID = strings.TrimSpace(req.AIStudio.ID)
	}
	if lookupID != "" {
		for i := range cfg.Upstreams.AIStudio {
			if cfg.Upstreams.AIStudio[i].ID == lookupID {
				existing = &cfg.Upstreams.AIStudio[i]
				break
			}
		}
	}

	savedLookup := req.AIStudio == nil
	baseURLChanged := false
	proxyURLChanged := false
	if req.AIStudio != nil {
		ch = *req.AIStudio
		if existing != nil {
			if restoredBase, err := restoreSanitizedURL(ch.BaseURL, existing.BaseURL, "base_url"); err == nil {
				ch.BaseURL = restoredBase
			}
			if restoredProxy, err := restoreSanitizedURL(ch.ProxyURL, existing.ProxyURL, "proxy_url"); err == nil {
				ch.ProxyURL = restoredProxy
			}
			normBase := func(u string) string {
				u = strings.TrimRight(strings.TrimSpace(config.ResolveEnvOnly(u)), "/")
				if u == "" {
					return "https://generativelanguage.googleapis.com"
				}
				return u
			}
			normProxy := func(u string) string {
				return strings.TrimSpace(config.ResolveSecretValue(u))
			}
			baseURLChanged = !strings.EqualFold(normBase(ch.BaseURL), normBase(existing.BaseURL))
			proxyURLChanged = normProxy(ch.ProxyURL) != normProxy(existing.ProxyURL)

			existingKeys := make(map[string]config.AIStudioKey, len(existing.Keys))
			for _, k := range existing.Keys {
				if k.ID != "" {
					existingKeys[k.ID] = k
				}
			}
			keysCopy := make([]config.AIStudioKey, len(ch.Keys))
			for idx, k := range ch.Keys {
				// Never restore a saved redacted API key when the draft changed base_url
				// or proxy_url (prevents exfiltrating a saved credential to an untrusted host/proxy).
				if k.APIKey == RedactedSecret && !baseURLChanged && !proxyURLChanged {
					if prev, ok := existingKeys[k.ID]; ok {
						k.APIKey = prev.APIKey
					} else if idx < len(existing.Keys) {
						k.APIKey = existing.Keys[idx].APIKey
					}
				}
				keysCopy[idx] = k
			}
			ch.Keys = keysCopy
		}
		// Expand ${ENV_VAR} / file:// references on unsaved draft probes.
		ch.BaseURL = config.ResolveEnvOnly(ch.BaseURL)
		ch.ProxyURL = config.ResolveSecretValue(ch.ProxyURL)
		for i := range ch.Keys {
			if ch.Keys[i].APIKey != RedactedSecret {
				ch.Keys[i].APIKey = config.ResolveSecretValue(ch.Keys[i].APIKey)
			}
		}
	} else if existing != nil {
		ch = *existing
	} else {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "aistudio channel not found"})
		return
	}

	if strings.TrimSpace(ch.BaseURL) == "" {
		ch.BaseURL = "https://generativelanguage.googleapis.com"
	}
	ch.BaseURL = strings.TrimRight(ch.BaseURL, "/")
	host := endpointHost(ch.BaseURL, "generativelanguage.googleapis.com")

	var targetKey *config.AIStudioKey
	for i := range ch.Keys {
		k := &ch.Keys[i]
		if strings.TrimSpace(k.ID) == "" && strings.TrimSpace(ch.ID) != "" {
			k.ID = fmt.Sprintf("%s-k%d", ch.ID, i+1)
		}
		if req.KeyID != "" && k.ID != req.KeyID {
			continue
		}
		if req.KeyID == "" && !k.Enabled && len(ch.Keys) > 1 {
			continue
		}
		if strings.TrimSpace(k.APIKey) != "" {
			targetKey = k
			break
		}
	}

	start := time.Now()
	if targetKey == nil {
		writeJSON(w, http.StatusOK, upstreamTestResponse{
			OK:        false,
			Status:    "invalid",
			Backend:   "aistudio",
			ChannelID: ch.ID,
			LatencyMS: time.Since(start).Milliseconds(),
			Endpoint:  host,
			Error:     "no enabled API key configured in channel",
		})
		return
	}

	cand := scheduler.Candidate{
		BackendFamily:   "aistudio",
		ChannelID:       ch.ID,
		ChannelName:     ch.Name,
		KeyID:           targetKey.ID,
		ProjectID:       targetKey.ProjectID,
		AIStudioChannel: &ch,
		AIStudioKey:     targetKey,
	}

	if targetKey.APIKey == RedactedSecret {
		errMsg := "API key is redacted; enter an API key to test"
		if baseURLChanged {
			errMsg = "base_url changed; re-enter the API key to probe a new endpoint"
		} else if proxyURLChanged {
			errMsg = "proxy_url changed; re-enter the API key to probe through a new proxy"
		} else if savedLookup && ch.ID != "" {
			h.scheduler.ReportProbeFailure(cand, errMsg)
		}
		writeJSON(w, http.StatusOK, upstreamTestResponse{
			OK:        false,
			Status:    "invalid",
			Backend:   "aistudio",
			ChannelID: ch.ID,
			KeyID:     targetKey.ID,
			LatencyMS: time.Since(start).Milliseconds(),
			Endpoint:  host,
			Error:     errMsg,
		})
		return
	}

	if config.IsPlaceholderSecret(targetKey.APIKey) {
		errMsg := "placeholder API key detected; replace with a real Google AI Studio key"
		if savedLookup && ch.ID != "" {
			h.scheduler.ReportProbeFailure(cand, errMsg)
		}
		writeJSON(w, http.StatusOK, upstreamTestResponse{
			OK:        false,
			Status:    "invalid",
			Backend:   "aistudio",
			ChannelID: ch.ID,
			KeyID:     targetKey.ID,
			LatencyMS: time.Since(start).Milliseconds(),
			Endpoint:  host,
			Error:     errMsg,
		})
		return
	}

	client, err := h.proxyPool.ClientFor(ch.ProxyURL)
	if err != nil {
		errMsg := sanitizeUpstreamError(err, targetKey.APIKey)
		if savedLookup && ch.ID != "" {
			h.scheduler.ReportProbeFailure(cand, errMsg)
		}
		writeJSON(w, http.StatusOK, upstreamTestResponse{
			OK:        false,
			Status:    "invalid",
			Backend:   "aistudio",
			ChannelID: ch.ID,
			KeyID:     targetKey.ID,
			LatencyMS: time.Since(start).Milliseconds(),
			Endpoint:  host,
			Error:     errMsg,
		})
		return
	}

	models, err := catalog.FetchAIStudioModels(r.Context(), client, ch.BaseURL, targetKey.APIKey)
	latency := time.Since(start).Milliseconds()
	if err != nil {
		errMsg := sanitizeUpstreamError(err, targetKey.APIKey)
		if savedLookup && ch.ID != "" {
			h.scheduler.ReportProbeFailure(cand, errMsg)
		}
		writeJSON(w, http.StatusOK, upstreamTestResponse{
			OK:        false,
			Status:    "invalid",
			Backend:   "aistudio",
			ChannelID: ch.ID,
			KeyID:     targetKey.ID,
			LatencyMS: latency,
			Endpoint:  host,
			Error:     errMsg,
		})
		return
	}

	msg := fmt.Sprintf("Probe passed in %d ms · %d models reachable via %s", latency, len(models), host)
	if ch.ID != "" && targetKey.ID != "" {
		h.scheduler.ReportProbeSuccess(cand, fmt.Sprintf("Verified (%d ms · %d models)", latency, len(models)))
	}
	writeJSON(w, http.StatusOK, upstreamTestResponse{
		OK:         true,
		Status:     "healthy",
		Backend:    "aistudio",
		ChannelID:  ch.ID,
		KeyID:      targetKey.ID,
		LatencyMS:  latency,
		ModelCount: len(models),
		Models:     models,
		Endpoint:   host,
		Message:    msg,
	})
}

func (h *Handler) probeVertex(w http.ResponseWriter, r *http.Request, cfg *config.Config, req upstreamTestRequest) {
	var ch config.VertexChannel
	var existing *config.VertexChannel
	lookupID := strings.TrimSpace(req.ChannelID)
	if lookupID == "" && req.Vertex != nil {
		lookupID = strings.TrimSpace(req.Vertex.ID)
	}
	if lookupID != "" {
		for i := range cfg.Upstreams.Vertex {
			if cfg.Upstreams.Vertex[i].ID == lookupID {
				existing = &cfg.Upstreams.Vertex[i]
				break
			}
		}
	}

	savedLookup := req.Vertex == nil
	proxyURLChanged := false
	if req.Vertex != nil {
		ch = *req.Vertex
		if existing != nil {
			if restoredProxy, err := restoreSanitizedURL(ch.ProxyURL, existing.ProxyURL, "proxy_url"); err == nil {
				ch.ProxyURL = restoredProxy
			}
			proxyURLChanged = strings.TrimSpace(config.ResolveSecretValue(ch.ProxyURL)) != strings.TrimSpace(config.ResolveSecretValue(existing.ProxyURL))
			if !proxyURLChanged {
				if ch.ExpressAPIKey == RedactedSecret {
					ch.ExpressAPIKey = existing.ExpressAPIKey
				}
				if ch.CredentialsJSON == RedactedSecret {
					ch.CredentialsJSON = existing.CredentialsJSON
				}
			}
		}
		// Expand ${ENV_VAR} / file:// references on unsaved draft probes.
		ch.ProxyURL = config.ResolveSecretValue(ch.ProxyURL)
		if ch.ExpressAPIKey != RedactedSecret {
			ch.ExpressAPIKey = config.ResolveSecretValue(ch.ExpressAPIKey)
		}
		ch.CredentialsFile = config.ResolveSecretValue(ch.CredentialsFile)
		if ch.CredentialsJSON != RedactedSecret {
			ch.CredentialsJSON = config.ResolveSecretValue(ch.CredentialsJSON)
		}
	} else if existing != nil {
		ch = *existing
	} else {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "vertex channel not found"})
		return
	}

	if strings.TrimSpace(ch.DefaultLocation) == "" {
		ch.DefaultLocation = "global"
	}
	if !isValidVertexLocation(ch.DefaultLocation) {
		writeJSON(w, http.StatusOK, upstreamTestResponse{
			OK:        false,
			Status:    "invalid",
			Backend:   "vertex",
			ChannelID: ch.ID,
			KeyID:     "vertex-default",
			Error:     "invalid default_location: must be a lowercase Google Cloud region label (e.g. global, us-central1)",
		})
		return
	}
	if proj := strings.TrimSpace(ch.ProjectID); proj != "" && !isValidVertexProjectID(proj) {
		writeJSON(w, http.StatusOK, upstreamTestResponse{
			OK:        false,
			Status:    "invalid",
			Backend:   "vertex",
			ChannelID: ch.ID,
			KeyID:     "vertex-default",
			Error:     "invalid project_id format",
		})
		return
	}
	if proxyURLChanged && (ch.ExpressAPIKey == RedactedSecret || ch.CredentialsJSON == RedactedSecret) {
		writeJSON(w, http.StatusOK, upstreamTestResponse{
			OK:        false,
			Status:    "invalid",
			Backend:   "vertex",
			ChannelID: ch.ID,
			KeyID:     "vertex-default",
			Error:     "proxy_url changed; re-enter Vertex credentials to probe through a new proxy",
		})
		return
	}
	if strings.TrimSpace(ch.AuthType) == "" {
		switch {
		case strings.TrimSpace(ch.ExpressAPIKey) != "":
			ch.AuthType = "express"
		case strings.TrimSpace(ch.CredentialsJSON) != "" || strings.TrimSpace(ch.CredentialsFile) != "":
			ch.AuthType = "service_account"
		default:
			ch.AuthType = "adc"
		}
	}

	cand := scheduler.Candidate{
		BackendFamily: "vertex",
		ChannelID:     ch.ID,
		ChannelName:   ch.Name,
		KeyID:         "vertex-default",
		ProjectID:     ch.ProjectID,
		VertexChannel: &ch,
	}

	start := time.Now()
	endpoint, err := h.vertexTrans.Probe(r.Context(), &ch)
	latency := time.Since(start).Milliseconds()
	if err != nil {
		errMsg := sanitizeUpstreamError(err, ch.ExpressAPIKey, ch.CredentialsJSON)
		if savedLookup && ch.ID != "" {
			h.scheduler.ReportProbeFailure(cand, errMsg)
		}
		writeJSON(w, http.StatusOK, upstreamTestResponse{
			OK:        false,
			Status:    "invalid",
			Backend:   "vertex",
			ChannelID: ch.ID,
			KeyID:     "vertex-default",
			LatencyMS: latency,
			Endpoint:  endpoint,
			Error:     errMsg,
		})
		return
	}

	specs := h.catalog.AllPricingSpecs()
	msg := fmt.Sprintf("Probe passed in %d ms · %s auth verified via %s", latency, ch.AuthType, endpoint)
	if ch.ID != "" {
		h.scheduler.ReportProbeSuccess(cand, fmt.Sprintf("Verified (%d ms · %s)", latency, ch.AuthType))
	}
	writeJSON(w, http.StatusOK, upstreamTestResponse{
		OK:         true,
		Status:     "healthy",
		Backend:    "vertex",
		ChannelID:  ch.ID,
		KeyID:      "vertex-default",
		LatencyMS:  latency,
		ModelCount: len(specs),
		Endpoint:   endpoint,
		Message:    msg,
	})
}

func (h *Handler) handleFetchModels(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ChannelID string `json:"channel_id"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	cfg := h.cfgMgr.Get()
	for i := range cfg.Upstreams.AIStudio {
		ch := &cfg.Upstreams.AIStudio[i]
		if ch.ID != req.ChannelID {
			continue
		}
		var targetKey *config.AIStudioKey
		for j := range ch.Keys {
			if ch.Keys[j].Enabled && strings.TrimSpace(ch.Keys[j].APIKey) != "" {
				targetKey = &ch.Keys[j]
				break
			}
		}
		if targetKey == nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "no enabled API key in channel"})
			return
		}
		cand := scheduler.Candidate{
			BackendFamily:   "aistudio",
			ChannelID:       ch.ID,
			ChannelName:     ch.Name,
			KeyID:           targetKey.ID,
			ProjectID:       targetKey.ProjectID,
			AIStudioChannel: ch,
			AIStudioKey:     targetKey,
		}
		if config.IsPlaceholderSecret(targetKey.APIKey) {
			errMsg := "placeholder API key detected; replace with a real Google AI Studio key"
			h.scheduler.ReportProbeFailure(cand, errMsg)
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": errMsg})
			return
		}
		client, err := h.proxyPool.ClientFor(ch.ProxyURL)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": sanitizeUpstreamError(err, targetKey.APIKey)})
			return
		}
		start := time.Now()
		models, err := catalog.FetchAIStudioModels(r.Context(), client, ch.BaseURL, targetKey.APIKey)
		if err != nil {
			errMsg := sanitizeUpstreamError(err, targetKey.APIKey)
			h.scheduler.ReportProbeFailure(cand, errMsg)
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": errMsg})
			return
		}
		h.scheduler.ReportProbeSuccess(cand, fmt.Sprintf("Verified (%d ms · %d models)", time.Since(start).Milliseconds(), len(models)))
		writeJSON(w, http.StatusOK, map[string]any{"models": models})
		return
	}

	// Verify live Vertex credentials before returning the Vertex publisher catalog baseline.
	for i := range cfg.Upstreams.Vertex {
		ch := &cfg.Upstreams.Vertex[i]
		if ch.ID != req.ChannelID {
			continue
		}
		cand := scheduler.Candidate{
			BackendFamily: "vertex",
			ChannelID:     ch.ID,
			ChannelName:   ch.Name,
			KeyID:         "vertex-default",
			ProjectID:     ch.ProjectID,
			VertexChannel: ch,
		}
		start := time.Now()
		if _, err := h.vertexTrans.Probe(r.Context(), ch); err != nil {
			errMsg := sanitizeUpstreamError(err, ch.ExpressAPIKey, ch.CredentialsJSON)
			h.scheduler.ReportProbeFailure(cand, errMsg)
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": errMsg})
			return
		}
		h.scheduler.ReportProbeSuccess(cand, fmt.Sprintf("Verified (%d ms · %s)", time.Since(start).Milliseconds(), ch.AuthType))
		specs := h.catalog.AllPricingSpecs()
		models := make([]catalog.UpstreamModelInfo, 0, len(specs))
		for _, s := range specs {
			models = append(models, catalog.UpstreamModelInfo{
				ID:          s.ModelID,
				DisplayName: s.ModelID,
				Source:      "vertex",
			})
		}
		writeJSON(w, http.StatusOK, map[string]any{"models": models})
		return
	}

	writeJSON(w, http.StatusNotFound, map[string]string{"error": "upstream channel not found"})
}

var errModelNotFound = errors.New("model not found")

func normalizeModelBackends(backends []string) []string {
	if len(backends) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(backends))
	out := make([]string, 0, len(backends))
	for _, b := range backends {
		norm := strings.ToLower(strings.TrimSpace(b))
		if norm == "" {
			continue
		}
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (h *Handler) handleUpsertModel(w http.ResponseWriter, r *http.Request) {
	rawBody, err := io.ReadAll(io.LimitReader(r.Body, 128<<10))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	var rawFields map[string]json.RawMessage
	if err := json.Unmarshal(rawBody, &rawFields); err != nil || rawFields == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "request body must be a JSON object"})
		return
	}
	var m config.ModelConfig
	if err := json.Unmarshal(rawBody, &m); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	m.ID = strings.TrimSpace(m.ID)
	if m.ID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "model id is required"})
		return
	}
	if m.DepositUSD != nil && (math.IsNaN(*m.DepositUSD) || math.IsInf(*m.DepositUSD, 0) || *m.DepositUSD < 0) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "deposit_usd must be a non-negative number"})
		return
	}
	m.UpstreamModel = strings.TrimSpace(m.UpstreamModel)
	m.Backends = normalizeModelBackends(m.Backends)

	hasKey := func(k string) bool {
		_, ok := rawFields[k]
		return ok
	}

	err = h.cfgMgr.Update(func(c *config.Config) error {
		for i := range c.Models {
			if strings.EqualFold(c.Models[i].ID, m.ID) {
				merged := c.Models[i]
				if hasKey("upstream_model") {
					if m.UpstreamModel != "" {
						merged.UpstreamModel = m.UpstreamModel
					} else {
						merged.UpstreamModel = merged.ID
					}
				}
				if hasKey("enabled") {
					merged.Enabled = m.Enabled
				}
				if hasKey("backends") {
					merged.Backends = m.Backends
				}
				if hasKey("deposit_usd") {
					merged.DepositUSD = m.DepositUSD
				}
				if hasKey("supports_interactions") {
					merged.SupportsInteractions = m.SupportsInteractions
				}
				if hasKey("supports_openai_compat") {
					merged.SupportsOpenAICompat = m.SupportsOpenAICompat
				}
				if hasKey("pricing") {
					merged.Pricing = m.Pricing
				}
				c.Models[i] = merged
				return nil
			}
		}
		if m.UpstreamModel == "" {
			m.UpstreamModel = m.ID
		}
		c.Models = append(c.Models, m)
		return nil
	})
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"models": h.cfgMgr.Get().Models})
}

func (h *Handler) handleDeleteModel(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "model id is required"})
		return
	}
	err := h.cfgMgr.Update(func(c *config.Config) error {
		filtered := make([]config.ModelConfig, 0, len(c.Models))
		found := false
		for _, m := range c.Models {
			if strings.EqualFold(m.ID, id) {
				found = true
				continue
			}
			filtered = append(filtered, m)
		}
		if !found {
			return errModelNotFound
		}
		c.Models = filtered
		return nil
	})
	if errors.Is(err, errModelNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "model not found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"models": h.cfgMgr.Get().Models})
}

func (h *Handler) handleCreateToken(w http.ResponseWriter, r *http.Request) {
	var tok config.ClientToken
	if err := json.NewDecoder(io.LimitReader(r.Body, 128<<10)).Decode(&tok); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if strings.TrimSpace(tok.Key) == "" {
		tok.Key = "gm-sk-" + randomHex(20)
	}
	if strings.TrimSpace(tok.ID) == "" {
		tok.ID = "tok-" + randomHex(6)
	}
	if strings.TrimSpace(tok.Name) == "" {
		tok.Name = tok.ID
	}
	tok.Enabled = true
	err := h.cfgMgr.Update(func(c *config.Config) error {
		c.Tokens = append(c.Tokens, tok)
		return nil
	})
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusCreated, tok)
}

func (h *Handler) handleDeleteToken(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	err := h.cfgMgr.Update(func(c *config.Config) error {
		filtered := make([]config.ClientToken, 0, len(c.Tokens))
		for _, t := range c.Tokens {
			if t.ID != id {
				filtered = append(filtered, t)
			}
		}
		c.Tokens = filtered
		return nil
	})
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"deleted": id})
}

func isValidVertexLocation(loc string) bool {
	s := strings.TrimSpace(loc)
	if len(s) == 0 || len(s) > 63 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isLower := c >= 'a' && c <= 'z'
		isDigit := c >= '0' && c <= '9'
		isHyphen := c == '-'
		if !isLower && !isDigit && !isHyphen {
			return false
		}
		if (i == 0 || i == len(s)-1) && isHyphen {
			return false
		}
	}
	return true
}

func isValidVertexProjectID(proj string) bool {
	if len(proj) == 0 || len(proj) > 128 {
		return false
	}
	if strings.Contains(proj, "..") || strings.ContainsAny(proj, "/\\?#@ \t\r\n") {
		return false
	}
	return true
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
