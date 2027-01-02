// Package wasmhost implements Track B of GemMux's dual-track plugin bus using
// pure-Go zero-CGO wazero WebAssembly runtime with lightweight JSON+WASI ABI.
//
// Design guarantees:
//   - Binary streams (Files io.Reader & Live PCM WebSocket frames) are strictly bypassed.
//   - When no enabled WASM plugin subscribes to "request_json", MutatesRequestJSON()
//     returns false so the gateway keeps its Zero-Parse Fast-Path 100% active.
//   - Each invocation executes inside a memory-capped, timeout-bounded fresh WASI
//     instance with optional host_http_call restricted by explicit host allowlists.
//   - Hot-reloads *.wasm files from plugins.dir via fsnotify without restarting GemMux.
package wasmhost

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"

	"github.com/gemmux/gemmux/internal/config"
	"github.com/gemmux/gemmux/internal/upstream/proxy"
	"github.com/gemmux/gemmux/pkg/plugin"
)

const (
	maxWASMStdoutBytes     = 1 << 20 // 1 MiB host capture ceiling per invocation
	maxWASMStderrBytes     = 64 << 10
	maxUsageSettledWorkers = 16
)

type limitedBuffer struct {
	buf      bytes.Buffer
	limit    int
	overflow bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.limit <= 0 {
		return len(p), nil
	}
	rem := b.limit - b.buf.Len()
	if rem <= 0 {
		b.overflow = true
		return len(p), nil
	}
	if len(p) > rem {
		_, _ = b.buf.Write(p[:rem])
		b.overflow = true
		return len(p), nil
	}
	return b.buf.Write(p)
}

// PluginStatus exposes runtime telemetry of a loaded WASM plugin for the WebUI.
type PluginStatus struct {
	Name         string   `json:"name"`
	File         string   `json:"file"`
	SHA256       string   `json:"sha256"`
	Enabled      bool     `json:"enabled"`
	Hooks        []string `json:"hooks"`
	AllowHTTP    bool     `json:"allow_http"`
	AllowedHosts []string `json:"allowed_hosts,omitempty"`
	LoadedAt     string   `json:"loaded_at"`
	Error        string   `json:"error,omitempty"`
}

// InvocationInput is serialized as JSON onto the guest WASM module's WASI stdin.
type InvocationInput struct {
	Hook           string         `json:"hook"` // request_json | sse_text | usage_settled
	RequestID      string         `json:"request_id,omitempty"`
	TokenID        string         `json:"token_id,omitempty"`
	ClientProtocol string         `json:"client_protocol,omitempty"`
	Model          string         `json:"model,omitempty"`
	Body           string         `json:"body,omitempty"`
	Usage          any            `json:"usage,omitempty"`
	Config         map[string]any `json:"config,omitempty"`
}

// InvocationOutput is read as JSON from the guest WASM module's WASI stdout.
type InvocationOutput struct {
	Action string `json:"action"` // pass | mutate | block
	Body   string `json:"body,omitempty"`
	Error  string `json:"error,omitempty"`
}

type hostHTTPRequest struct {
	Method  string            `json:"method"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    string            `json:"body,omitempty"`
}

type hostHTTPResponse struct {
	Status int    `json:"status"`
	Body   string `json:"body,omitempty"`
	Error  string `json:"error,omitempty"`
}

type compiledPlugin struct {
	entry     config.WASMPluginEntry
	sha256Hex string
	compiled  wazero.CompiledModule
	loadedAt  time.Time
	loadErr   string
	hookSet   map[string]bool
}

type ctxPolicyKey struct{}

type httpPolicy struct {
	allowHTTP    bool
	allowedHosts map[string]bool
}

// Manager compiles, hot-reloads, and executes Track B WASM plugins inside wazero.
type Manager struct {
	plugin.BasePlugin

	cfgMgr                *config.Manager
	httpClient            *http.Client
	registryClientFactory func(timeout time.Duration) *http.Client
	usageSem              chan struct{}

	mu       sync.RWMutex
	runtime  wazero.Runtime
	plugins  []*compiledPlugin
	hasReqJS bool

	registryMu     sync.RWMutex
	cachedRegistry *RegistryIndex

	watcher *fsnotify.Watcher
	stopCh  chan struct{}
}

// New initializes the wazero runtime and loads any configured/discovered .wasm plugins.
func New(ctx context.Context, cfgMgr *config.Manager) (*Manager, error) {
	cfg := cfgMgr.Get().Plugins
	_ = os.MkdirAll(cfg.Dir, 0o755)

	safeTransport := &http.Transport{
		DialContext:           proxy.DialSafePublicContext(&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}),
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 5 * time.Second,
		MaxIdleConns:          32,
	}
	m := &Manager{
		cfgMgr: cfgMgr,
		httpClient: &http.Client{
			Timeout:   5 * time.Second,
			Transport: safeTransport,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		usageSem: make(chan struct{}, maxUsageSettledWorkers),
		stopCh:   make(chan struct{}),
	}
	if err := m.initRuntime(ctx, cfg.MaxMemoryPages); err != nil {
		return nil, err
	}
	if err := m.Reload(ctx); err != nil {
		_ = m.Close(ctx)
		return nil, err
	}
	return m, nil
}

func (m *Manager) initRuntime(ctx context.Context, maxPages uint32) error {
	if maxPages == 0 {
		maxPages = 256
	}
	rCfg := wazero.NewRuntimeConfig().
		WithCloseOnContextDone(true).
		WithMemoryLimitPages(maxPages)

	rt := wazero.NewRuntimeWithConfig(ctx, rCfg)
	if _, err := wasi_snapshot_preview1.Instantiate(ctx, rt); err != nil {
		_ = rt.Close(ctx)
		return fmt.Errorf("init wasi_snapshot_preview1: %w", err)
	}

	// Register controlled "env.gemmux_http_call" host function gated by per-plugin allowlists.
	_, err := rt.NewHostModuleBuilder("env").
		NewFunctionBuilder().
		WithFunc(m.hostHTTPCall).
		Export("gemmux_http_call").
		Instantiate(ctx)
	if err != nil {
		_ = rt.Close(ctx)
		return fmt.Errorf("init gemmux env host module: %w", err)
	}

	m.mu.Lock()
	old := m.runtime
	m.runtime = rt
	m.mu.Unlock()
	if old != nil {
		_ = old.Close(ctx)
	}
	return nil
}

// hostHTTPCall provides sandboxed outbound HTTP calls strictly gated by plugin policy.
// Signature: (reqPtr, reqLen, respPtr, respCap uint32) -> int32 (written bytes, or negative error code).
func (m *Manager) hostHTTPCall(ctx context.Context, mod api.Module, reqPtr, reqLen, respPtr, respCap uint32) int32 {
	mem := mod.Memory()
	if mem == nil {
		return -1
	}
	reqBytes, ok := mem.Read(reqPtr, reqLen)
	if !ok {
		return -2
	}

	pol, _ := ctx.Value(ctxPolicyKey{}).(httpPolicy)
	var out hostHTTPResponse
	if !pol.allowHTTP {
		out = hostHTTPResponse{Status: 403, Error: "host_http_call denied: allow_http is false"}
	} else {
		var hReq hostHTTPRequest
		if err := json.Unmarshal(reqBytes, &hReq); err != nil {
			out = hostHTTPResponse{Status: 400, Error: "invalid host_http_call JSON"}
		} else if !isHostAllowed(hReq.URL, pol.allowedHosts) {
			out = hostHTTPResponse{Status: 403, Error: "target host not in plugin allowed_hosts"}
		} else {
			method := hReq.Method
			if method == "" {
				method = http.MethodPost
			}
			httpReq, err := http.NewRequestWithContext(ctx, method, hReq.URL, strings.NewReader(hReq.Body))
			if err != nil {
				out = hostHTTPResponse{Status: 400, Error: err.Error()}
			} else {
				for k, v := range hReq.Headers {
					httpReq.Header.Set(k, v)
				}
				resp, err := m.httpClient.Do(httpReq)
				if err != nil {
					out = hostHTTPResponse{Status: 502, Error: err.Error()}
				} else {
					b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
					_ = resp.Body.Close()
					out = hostHTTPResponse{Status: resp.StatusCode, Body: string(b)}
				}
			}
		}
	}

	encoded, _ := json.Marshal(out)
	if uint32(len(encoded)) > respCap {
		return -3
	}
	if !mem.Write(respPtr, encoded) {
		return -4
	}
	return int32(len(encoded))
}

func isHostAllowed(rawURL string, allow map[string]bool) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.User != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return false
	}
	if ip := net.ParseIP(host); ip != nil && proxy.IsBlockedSSRFIP(ip) {
		return false
	}
	return allow[host]
}

// Reload scans config.yaml plugin entries + plugins.dir/*.wasm and recompiles modules cleanly.
func (m *Manager) Reload(ctx context.Context) error {
	cfg := m.cfgMgr.Get().Plugins
	_ = os.MkdirAll(cfg.Dir, 0o755)

	// Merge explicit config entries and auto-discovered *.wasm files in plugins.dir.
	byFile := make(map[string]config.WASMPluginEntry)
	for _, e := range cfg.Entries {
		fname := filepath.Base(e.File)
		if fname == "" || fname == "." {
			continue
		}
		if e.Name == "" {
			e.Name = strings.TrimSuffix(fname, ".wasm")
		}
		byFile[fname] = e
	}

	if dirEntries, err := os.ReadDir(cfg.Dir); err == nil {
		for _, de := range dirEntries {
			if de.IsDir() || !strings.HasSuffix(strings.ToLower(de.Name()), ".wasm") {
				continue
			}
			if _, exists := byFile[de.Name()]; exists {
				continue
			}
			entry := config.WASMPluginEntry{
				Name:    strings.TrimSuffix(de.Name(), ".wasm"),
				File:    de.Name(),
				Enabled: true,
				Hooks:   []string{"request_json"},
			}
			// Check optional sidecar <name>.json manifest.
			manifestPath := filepath.Join(cfg.Dir, entry.Name+".json")
			if rawM, err := os.ReadFile(manifestPath); err == nil {
				var rawMap map[string]any
				_ = json.Unmarshal(rawM, &rawMap)
				var sidecar config.WASMPluginEntry
				if json.Unmarshal(rawM, &sidecar) == nil {
					if sidecar.Name != "" {
						entry.Name = sidecar.Name
					}
					if _, hasEnabled := rawMap["enabled"]; hasEnabled {
						entry.Enabled = sidecar.Enabled
					}
					if len(sidecar.Hooks) > 0 {
						entry.Hooks = sidecar.Hooks
					}
					// Never let an unmanaged sidecar manifest self-grant outbound HTTP privileges
					// without explicit config.yaml approval.
					entry.AllowHTTP = false
					entry.AllowedHosts = nil
					entry.Config = sidecar.Config
					entry.SHA256 = sidecar.SHA256
				}
			}
			byFile[de.Name()] = entry
		}
	}

	names := make([]string, 0, len(byFile))
	for k := range byFile {
		names = append(names, k)
	}
	sort.Strings(names)

	m.mu.RLock()
	rt := m.runtime
	m.mu.RUnlock()

	loaded := make([]*compiledPlugin, 0, len(names))
	hasReq := false

	for _, fname := range names {
		entry := byFile[fname]
		fullPath := entry.File
		if !filepath.IsAbs(fullPath) {
			fullPath = filepath.Join(cfg.Dir, fname)
		}
		cp := &compiledPlugin{
			entry:    entry,
			loadedAt: time.Now().UTC(),
			hookSet:  make(map[string]bool),
		}
		for _, h := range entry.Hooks {
			cp.hookSet[normalizeHookName(h)] = true
		}
		if len(cp.hookSet) == 0 {
			cp.hookSet["request_json"] = true
		}

		wasmBytes, err := os.ReadFile(fullPath)
		if err != nil {
			cp.loadErr = err.Error()
			loaded = append(loaded, cp)
			continue
		}
		sum := sha256.Sum256(wasmBytes)
		cp.sha256Hex = hex.EncodeToString(sum[:])

		if entry.SHA256 != "" && !strings.EqualFold(strings.TrimSpace(entry.SHA256), cp.sha256Hex) {
			cp.loadErr = fmt.Sprintf("sha256 mismatch: expected %s, got %s", entry.SHA256, cp.sha256Hex)
			loaded = append(loaded, cp)
			continue
		}

		mod, err := rt.CompileModule(ctx, wasmBytes)
		if err != nil {
			cp.loadErr = fmt.Sprintf("compile wasm: %v", err)
			loaded = append(loaded, cp)
			continue
		}
		cp.compiled = mod
		if entry.Enabled && cp.hookSet["request_json"] {
			hasReq = true
		}
		loaded = append(loaded, cp)
	}

	m.mu.Lock()
	oldPlugins := m.plugins
	m.plugins = loaded
	m.hasReqJS = hasReq
	m.mu.Unlock()

	for _, old := range oldPlugins {
		if old.compiled != nil {
			_ = old.compiled.Close(ctx)
		}
	}
	return nil
}

// StartWatch watches plugins.dir for hot-reloading newly dropped or updated .wasm plugins.
func (m *Manager) StartWatch(onErr func(error)) error {
	dir := m.cfgMgr.Get().Plugins.Dir
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	if err := w.Add(dir); err != nil {
		_ = w.Close()
		return err
	}
	m.watcher = w

	go func() {
		var debounce *time.Timer
		for {
			select {
			case <-m.stopCh:
				if debounce != nil {
					debounce.Stop()
				}
				return
			case ev, ok := <-w.Events:
				if !ok {
					return
				}
				if !strings.HasSuffix(ev.Name, ".wasm") && !strings.HasSuffix(ev.Name, ".json") {
					continue
				}
				if debounce != nil {
					debounce.Stop()
				}
				debounce = time.AfterFunc(200*time.Millisecond, func() {
					if err := m.Reload(context.Background()); err != nil && onErr != nil {
						onErr(err)
					}
				})
			case err, ok := <-w.Errors:
				if !ok {
					return
				}
				if onErr != nil {
					onErr(err)
				}
			}
		}
	}()
	return nil
}

// Close shuts down the watcher and wazero runtime cleanly.
func (m *Manager) Close(ctx context.Context) error {
	select {
	case <-m.stopCh:
	default:
		close(m.stopCh)
	}
	if m.watcher != nil {
		_ = m.watcher.Close()
	}
	m.mu.Lock()
	rt := m.runtime
	m.runtime = nil
	m.mu.Unlock()
	if rt != nil {
		return rt.Close(ctx)
	}
	return nil
}

// Snapshot returns live metadata of all loaded/errored WASM plugins for the Admin API.
func (m *Manager) Snapshot() []PluginStatus {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]PluginStatus, 0, len(m.plugins))
	for _, p := range m.plugins {
		out = append(out, PluginStatus{
			Name:         p.entry.Name,
			File:         p.entry.File,
			SHA256:       p.sha256Hex,
			Enabled:      p.entry.Enabled,
			Hooks:        p.entry.Hooks,
			AllowHTTP:    p.entry.AllowHTTP,
			AllowedHosts: p.entry.AllowedHosts,
			LoadedAt:     p.loadedAt.Format(time.RFC3339),
			Error:        p.loadErr,
		})
	}
	return out
}

// --- pkg/plugin.Plugin implementation ---

func (m *Manager) Name() string  { return "wasmhost" }
func (m *Manager) Priority() int { return 50 }

// MutatesRequestJSON returns false when no enabled WASM plugin subscribes to request_json,
// keeping GemMux's Zero-Parse Fast-Path 100% active.
func (m *Manager) MutatesRequestJSON() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.hasReqJS
}

func (m *Manager) OnRequestNormalized(ctx context.Context, rc *plugin.RequestContext) error {
	targets := m.activeForHook("request_json")
	if len(targets) == 0 {
		return nil
	}
	for _, cp := range targets {
		out, err := m.invoke(ctx, cp, InvocationInput{
			Hook:           "request_json",
			RequestID:      rc.RequestID,
			TokenID:        rc.TokenID,
			ClientProtocol: rc.ClientProtocol,
			Model:          rc.TargetModel,
			Body:           string(rc.Body),
			Config:         cp.entry.Config,
		})
		if err != nil {
			// Sandbox fault isolation: log/ignore non-blocking plugin crash or honor explicit block.
			continue
		}
		switch strings.ToLower(out.Action) {
		case "block":
			msg := out.Error
			if msg == "" {
				msg = fmt.Sprintf("request blocked by wasm plugin %q", cp.entry.Name)
			}
			return errors.New(msg)
		case "mutate":
			if out.Body != "" {
				rc.Body = []byte(out.Body)
				rc.BodyMutated = true
			}
		}
	}
	return nil
}

func (m *Manager) OnStreamChunk(ctx context.Context, chunk *plugin.StreamChunkContext) error {
	targets := m.activeForHook("sse_text")
	if len(targets) == 0 {
		return nil
	}
	for _, cp := range targets {
		_, _ = m.invoke(ctx, cp, InvocationInput{
			Hook:           "sse_text",
			RequestID:      chunk.RequestID,
			ClientProtocol: chunk.ClientProtocol,
			Model:          chunk.Model,
			Body:           string(chunk.Chunk),
			Config:         cp.entry.Config,
		})
	}
	return nil
}

// OnWebSocketFrame intentionally bypasses WASM for zero-copy PCM audio/video throughput.
func (m *Manager) OnWebSocketFrame(context.Context, *plugin.WebSocketFrameContext) error {
	return nil
}

func (m *Manager) OnUsageSettled(_ context.Context, usage *plugin.UsageRecord) {
	targets := m.activeForHook("usage_settled")
	if len(targets) == 0 {
		return
	}
	for _, cp := range targets {
		pluginCopy := cp
		select {
		case m.usageSem <- struct{}{}:
			go func() {
				defer func() { <-m.usageSem }()
				_, _ = m.invoke(context.Background(), pluginCopy, InvocationInput{
					Hook:      "usage_settled",
					RequestID: usage.RequestID,
					TokenID:   usage.TokenID,
					Model:     usage.Model,
					Usage:     usage,
					Config:    pluginCopy.entry.Config,
				})
			}()
		default:
			// Bounded worker pool saturated; drop non-blocking telemetry webhook rather than exhausting RAM.
		}
	}
}

func (m *Manager) activeForHook(hook string) []*compiledPlugin {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []*compiledPlugin
	for _, p := range m.plugins {
		if p.entry.Enabled && p.compiled != nil && p.hookSet[hook] {
			out = append(out, p)
		}
	}
	return out
}

func (m *Manager) invoke(ctx context.Context, cp *compiledPlugin, in InvocationInput) (InvocationOutput, error) {
	timeout := time.Duration(m.cfgMgr.Get().Plugins.TimeoutMS) * time.Millisecond
	if timeout <= 0 {
		timeout = 500 * time.Millisecond
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	allowMap := make(map[string]bool, len(cp.entry.AllowedHosts))
	for _, h := range cp.entry.AllowedHosts {
		allowMap[strings.ToLower(strings.TrimSpace(h))] = true
	}
	runCtx = context.WithValue(runCtx, ctxPolicyKey{}, httpPolicy{
		allowHTTP:    cp.entry.AllowHTTP,
		allowedHosts: allowMap,
	})

	stdinBytes, err := json.Marshal(in)
	if err != nil {
		return InvocationOutput{}, err
	}
	stdout := &limitedBuffer{limit: maxWASMStdoutBytes}
	stderr := &limitedBuffer{limit: maxWASMStderrBytes}

	modCfg := wazero.NewModuleConfig().
		WithName("").
		WithStdin(bytes.NewReader(stdinBytes)).
		WithStdout(stdout).
		WithStderr(stderr).
		WithArgs(cp.entry.Name)

	m.mu.RLock()
	rt := m.runtime
	m.mu.RUnlock()
	if rt == nil {
		return InvocationOutput{}, errors.New("wazero runtime closed")
	}

	inst, err := rt.InstantiateModule(runCtx, cp.compiled, modCfg)
	if inst != nil {
		_ = inst.Close(context.Background())
	}
	if err != nil {
		return InvocationOutput{}, fmt.Errorf("wasm plugin %q failed: %w (stderr=%s)", cp.entry.Name, err, stderr.buf.String())
	}
	if stdout.overflow {
		return InvocationOutput{}, fmt.Errorf("wasm plugin %q stdout exceeded %d byte limit", cp.entry.Name, maxWASMStdoutBytes)
	}

	rawOut := bytes.TrimSpace(stdout.buf.Bytes())
	if len(rawOut) == 0 {
		return InvocationOutput{Action: "pass"}, nil
	}
	var out InvocationOutput
	if err := json.Unmarshal(rawOut, &out); err != nil {
		return InvocationOutput{}, fmt.Errorf("wasm plugin %q invalid JSON output: %w", cp.entry.Name, err)
	}
	return out, nil
}
