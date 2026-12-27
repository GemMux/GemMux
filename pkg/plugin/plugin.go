// Package plugin defines Track A compile-time Go native plugin lifecycle hooks
// for GemMux. Community distributions can import github.com/gemmux/gemmux/pkg/plugin
// to register custom routes, request/response filters, streaming side-taps,
// WebSocket frame processors, and external billing callbacks with zero overhead.
package plugin

import (
	"context"
	"net/http"
	"sort"
	"sync"
	"time"
)

// RequestContext holds normalized inbound request metadata and raw body bytes.
type RequestContext struct {
	RequestID       string
	TokenID         string
	ClientProtocol  string // gemini | interactions | openai | openai-responses | anthropic
	RequestedModel  string
	TargetModel     string
	UpstreamPath    string
	Headers         http.Header
	Body            []byte
	BodyMutated     bool
	Metadata        map[string]any
}

// UpstreamRequestContext is invoked right before dispatching to Google AI Studio or Vertex AI.
type UpstreamRequestContext struct {
	RequestID     string
	BackendFamily string // aistudio | vertex
	ChannelID     string
	KeyID         string
	TargetURL     string
	Headers       http.Header
	Body          []byte
	Metadata      map[string]any
}

// StreamChunkContext provides read-only access to streamed SSE chunks.
type StreamChunkContext struct {
	RequestID      string
	ClientProtocol string
	Model          string
	Chunk          []byte
	Seq            int
}

// WebSocketFrameContext provides direct access to bidirectional Live WebSocket frames
// (exclusive to Track A Go native plugins; bypassed by Track B WASM plugins).
type WebSocketFrameContext struct {
	SessionID   string
	Direction   string // client_to_upstream | upstream_to_client
	MessageType int
	Payload     []byte
}

// UsageRecord summarizes settled token/session consumption after a request completes.
type UsageRecord struct {
	RequestID            string
	TokenID              string
	ChannelID            string
	BackendFamily        string
	Model                string
	ServiceTier          string
	PromptTokens         int64
	CachedTokens         int64
	CacheWriteTokens     int64
	OutputTokens         int64
	ThinkingTokens       int64
	GroundingQueries     int64
	LiveAudioSeconds     float64
	LiveVideoSeconds     float64
	CostMicroUSD         int64
	Latency              time.Duration
	StatusCode           int
	SettledAt            time.Time
}

// Plugin defines the six compile-time lifecycle hooks of GemMux Track A.
type Plugin interface {
	Name() string
	Priority() int
	// MutatesRequestJSON signals whether this plugin inspects/rewrites request JSON.
	// When no registered plugin returns true, GemMux keeps zero-parse Fast-Path active.
	MutatesRequestJSON() bool

	OnRouteMatch(ctx context.Context, r *http.Request) (http.Handler, bool)
	OnRequestNormalized(ctx context.Context, req *RequestContext) error
	OnBeforeUpstream(ctx context.Context, req *UpstreamRequestContext) error
	OnStreamChunk(ctx context.Context, chunk *StreamChunkContext) error
	OnWebSocketFrame(ctx context.Context, frame *WebSocketFrameContext) error
	OnUsageSettled(ctx context.Context, usage *UsageRecord)
}

// BasePlugin provides no-op defaults so plugins only implement needed hooks.
type BasePlugin struct{}

func (BasePlugin) Priority() int                                                         { return 100 }
func (BasePlugin) MutatesRequestJSON() bool                                              { return false }
func (BasePlugin) OnRouteMatch(context.Context, *http.Request) (http.Handler, bool)      { return nil, false }
func (BasePlugin) OnRequestNormalized(context.Context, *RequestContext) error            { return nil }
func (BasePlugin) OnBeforeUpstream(context.Context, *UpstreamRequestContext) error       { return nil }
func (BasePlugin) OnStreamChunk(context.Context, *StreamChunkContext) error              { return nil }
func (BasePlugin) OnWebSocketFrame(context.Context, *WebSocketFrameContext) error        { return nil }
func (BasePlugin) OnUsageSettled(context.Context, *UsageRecord)                          {}

// Registry manages ordered Track A plugins safely for concurrent execution.
type Registry struct {
	mu          sync.RWMutex
	plugins     []Plugin
	hasJSONHook bool
}

// NewRegistry creates an empty plugin registry.
func NewRegistry() *Registry {
	return &Registry{}
}

// Register adds a plugin and keeps the chain sorted by Priority ascending.
func (r *Registry) Register(p Plugin) {
	if p == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.plugins = append(r.plugins, p)
	sort.SliceStable(r.plugins, func(i, j int) bool {
		return r.plugins[i].Priority() < r.plugins[j].Priority()
	})
	if p.MutatesRequestJSON() {
		r.hasJSONHook = true
	}
}

// HasJSONMutationHook returns true if any registered plugin needs request JSON inspection/mutation.
func (r *Registry) HasJSONMutationHook() bool {
	if r == nil {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.hasJSONHook
}

// List returns a snapshot of registered plugins.
func (r *Registry) List() []Plugin {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Plugin, len(r.plugins))
	copy(out, r.plugins)
	return out
}

// MatchRoute runs OnRouteMatch across registered plugins in priority order.
func (r *Registry) MatchRoute(ctx context.Context, req *http.Request) (http.Handler, bool) {
	for _, p := range r.List() {
		if h, ok := p.OnRouteMatch(ctx, req); ok && h != nil {
			return h, true
		}
	}
	return nil, false
}

// RunRequestNormalized executes OnRequestNormalized across all plugins.
func (r *Registry) RunRequestNormalized(ctx context.Context, rc *RequestContext) error {
	for _, p := range r.List() {
		if err := p.OnRequestNormalized(ctx, rc); err != nil {
			return err
		}
	}
	return nil
}

// RunBeforeUpstream executes OnBeforeUpstream across all plugins.
func (r *Registry) RunBeforeUpstream(ctx context.Context, uc *UpstreamRequestContext) error {
	for _, p := range r.List() {
		if err := p.OnBeforeUpstream(ctx, uc); err != nil {
			return err
		}
	}
	return nil
}

// RunStreamChunk executes OnStreamChunk across all plugins.
func (r *Registry) RunStreamChunk(ctx context.Context, sc *StreamChunkContext) error {
	for _, p := range r.List() {
		if err := p.OnStreamChunk(ctx, sc); err != nil {
			return err
		}
	}
	return nil
}

// RunWebSocketFrame executes OnWebSocketFrame across all plugins.
func (r *Registry) RunWebSocketFrame(ctx context.Context, fc *WebSocketFrameContext) error {
	for _, p := range r.List() {
		if err := p.OnWebSocketFrame(ctx, fc); err != nil {
			return err
		}
	}
	return nil
}

// NotifyUsageSettled fans out settled usage records to all plugins.
func (r *Registry) NotifyUsageSettled(ctx context.Context, u *UsageRecord) {
	for _, p := range r.List() {
		p.OnUsageSettled(ctx, u)
	}
}
