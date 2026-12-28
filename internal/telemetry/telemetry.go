// Package telemetry provides zero-CGO OpenTelemetry tracing/metrics (OTLP HTTP)
// and a built-in Prometheus /metrics exposition endpoint for GemMux.
package telemetry

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/gemmux/gemmux/internal/config"
	"github.com/gemmux/gemmux/internal/ledger"
)

var latencyBuckets = []float64{0.05, 0.25, 1.0, 5.0, 15.0, 60.0}

// RequestObservation records one completed proxied request for OTel + Prometheus.
type RequestObservation struct {
	Protocol       string
	Model          string
	BackendFamily  string
	StatusCode     int
	Latency        time.Duration
	FastPath       bool
	PromptTokens   int64
	CachedTokens   int64
	OutputTokens   int64
	ThinkingTokens int64
	CostUSD        float64
}

// Provider manages OpenTelemetry exporters and lock-free Prometheus counters.
type Provider struct {
	enabled        bool
	promEnabled    bool
	promPath       string
	tracer         trace.Tracer
	tracerProvider *sdktrace.TracerProvider
	meterProvider  *sdkmetric.MeterProvider
	reqCounter     metric.Int64Counter
	latHist        metric.Float64Histogram
	costCounter    metric.Float64Counter
	tokenCounter   metric.Int64Counter
	rate429Counter metric.Int64Counter

	scopeStatsFn func() []ledger.ScopeStats

	// Built-in Prometheus registry (always lightweight, zero CGO, zero external daemon needed).
	mu              sync.RWMutex
	reqCounts       map[string]int64
	costTotals      map[string]float64
	tokenTotals     map[string]int64
	rate429Totals   map[string]int64
	latBucketCounts []int64
	latSum          float64
	latCount        int64

	fastPathHits   atomic.Int64
	fastPathMisses atomic.Int64
	totalPromptTok atomic.Int64
	totalCachedTok atomic.Int64
}

// New initializes OpenTelemetry providers (if enabled) and returns a safe,
// always-usable Provider (no-op OTLP when disabled).
func New(ctx context.Context, cfg config.TelemetryConfig, scopeStatsFn func() []ledger.ScopeStats) (*Provider, error) {
	p := &Provider{
		enabled:         cfg.Enabled,
		promPath:        cfg.PrometheusPath,
		scopeStatsFn:    scopeStatsFn,
		reqCounts:       make(map[string]int64),
		costTotals:      make(map[string]float64),
		tokenTotals:     make(map[string]int64),
		rate429Totals:   make(map[string]int64),
		latBucketCounts: make([]int64, len(latencyBuckets)+1),
	}
	if p.promPath == "" {
		p.promPath = "/metrics"
	}
	if cfg.Enabled {
		p.promEnabled = cfg.PrometheusEnabled == nil || *cfg.PrometheusEnabled
	}

	serviceName := strings.TrimSpace(cfg.ServiceName)
	if serviceName == "" {
		serviceName = "gemmux"
	}

	res, err := resource.Merge(
		resource.Default(),
		resource.NewWithAttributes(
			semconv.SchemaURL,
			semconv.ServiceName(serviceName),
		),
	)
	if err != nil {
		res = resource.Default()
	}

	var tpOpts []sdktrace.TracerProviderOption
	tpOpts = append(tpOpts, sdktrace.WithResource(res))
	if cfg.SampleRatio > 0 && cfg.SampleRatio < 1.0 {
		tpOpts = append(tpOpts, sdktrace.WithSampler(sdktrace.ParentBased(sdktrace.TraceIDRatioBased(cfg.SampleRatio))))
	} else {
		tpOpts = append(tpOpts, sdktrace.WithSampler(sdktrace.AlwaysSample()))
	}

	var mpOpts []sdkmetric.Option
	mpOpts = append(mpOpts, sdkmetric.WithResource(res))

	if cfg.Enabled && strings.TrimSpace(cfg.OTLPEndpoint) != "" {
		endpoint := normalizeOTLPEndpoint(cfg.OTLPEndpoint)
		tOpts := []otlptracehttp.Option{otlptracehttp.WithEndpoint(endpoint)}
		mOpts := []otlpmetrichttp.Option{otlpmetrichttp.WithEndpoint(endpoint)}
		if cfg.Insecure || strings.HasPrefix(strings.ToLower(cfg.OTLPEndpoint), "http://") {
			tOpts = append(tOpts, otlptracehttp.WithInsecure())
			mOpts = append(mOpts, otlpmetrichttp.WithInsecure())
		}
		traceExp, tErr := otlptracehttp.New(ctx, tOpts...)
		if tErr != nil {
			return nil, fmt.Errorf("init otlp trace exporter: %w", tErr)
		}
		tpOpts = append(tpOpts, sdktrace.WithBatcher(traceExp))

		metricExp, mErr := otlpmetrichttp.New(ctx, mOpts...)
		if mErr != nil {
			return nil, fmt.Errorf("init otlp metric exporter: %w", mErr)
		}
		mpOpts = append(mpOpts, sdkmetric.WithReader(sdkmetric.NewPeriodicReader(metricExp, sdkmetric.WithInterval(15*time.Second))))
	}

	tp := sdktrace.NewTracerProvider(tpOpts...)
	mp := sdkmetric.NewMeterProvider(mpOpts...)
	otel.SetTracerProvider(tp)
	otel.SetMeterProvider(mp)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	))

	p.tracerProvider = tp
	p.meterProvider = mp
	p.tracer = tp.Tracer("github.com/gemmux/gemmux")

	meter := mp.Meter("github.com/gemmux/gemmux")
	p.reqCounter, _ = meter.Int64Counter("gemmux.requests.total")
	p.latHist, _ = meter.Float64Histogram("gemmux.request.duration", metric.WithUnit("s"))
	p.costCounter, _ = meter.Float64Counter("gemmux.settled.cost.usd", metric.WithUnit("USD"))
	p.tokenCounter, _ = meter.Int64Counter("gemmux.tokens.total")
	p.rate429Counter, _ = meter.Int64Counter("gemmux.upstream.429.total")

	return p, nil
}

// Enabled reports whether telemetry is enabled.
func (p *Provider) Enabled() bool {
	return p != nil && p.enabled
}

// PrometheusPath returns the configured Prometheus scrape path when enabled, or empty string.
func (p *Provider) PrometheusPath() string {
	if p == nil || !p.enabled || !p.promEnabled {
		return ""
	}
	return p.promPath
}

// StartSpan starts a child OTel span when telemetry is active.
func (p *Provider) StartSpan(ctx context.Context, name string, attrs ...attribute.KeyValue) (context.Context, trace.Span) {
	if p == nil || p.tracer == nil {
		return ctx, trace.SpanFromContext(ctx)
	}
	return p.tracer.Start(ctx, name, trace.WithAttributes(attrs...))
}

// WrapHTTP instruments an http.Handler with OpenTelemetry tracing spans.
func (p *Provider) WrapHTTP(next http.Handler) http.Handler {
	if p == nil || !p.enabled {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := otel.GetTextMapPropagator().Extract(r.Context(), propagation.HeaderCarrier(r.Header))
		ctx, span := p.StartSpan(ctx, "gemmux.http",
			attribute.String("http.method", r.Method),
			attribute.String("url.path", r.URL.Path),
		)
		defer span.End()

		rw := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		start := time.Now()
		next.ServeHTTP(rw, r.WithContext(ctx))
		span.SetAttributes(
			attribute.Int("http.response.status_code", rw.status),
			attribute.Float64("gemmux.latency_ms", float64(time.Since(start).Milliseconds())),
		)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (sr *statusRecorder) WriteHeader(code int) {
	sr.status = code
	sr.ResponseWriter.WriteHeader(code)
}

func (sr *statusRecorder) Flush() {
	if f, ok := sr.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// RecordRequest records completed request latency, tokens, cost, and Fast-Path stats.
func (p *Provider) RecordRequest(ctx context.Context, obs RequestObservation) {
	if p == nil {
		return
	}
	proto := nonEmpty(obs.Protocol, "unknown")
	model := nonEmpty(obs.Model, "unknown")
	family := nonEmpty(obs.BackendFamily, "unknown")
	statusClass := fmt.Sprintf("%dxx", obs.StatusCode/100)
	secs := obs.Latency.Seconds()
	if secs < 0 || math.IsNaN(secs) {
		secs = 0
	}

	if obs.FastPath {
		p.fastPathHits.Add(1)
	} else {
		p.fastPathMisses.Add(1)
	}
	if obs.PromptTokens > 0 {
		p.totalPromptTok.Add(obs.PromptTokens)
	}
	if obs.CachedTokens > 0 {
		p.totalCachedTok.Add(obs.CachedTokens)
	}

	reqKey := fmt.Sprintf(`protocol=%q,model=%q,backend_family=%q,status_class=%q`, proto, model, family, statusClass)
	costKey := fmt.Sprintf(`backend_family=%q,model=%q`, family, model)

	p.mu.Lock()
	p.reqCounts[reqKey]++
	if obs.CostUSD > 0 {
		p.costTotals[costKey] += obs.CostUSD
	}
	if obs.PromptTokens > 0 {
		p.tokenTotals[fmt.Sprintf(`type="prompt",model=%q`, model)] += obs.PromptTokens
	}
	if obs.CachedTokens > 0 {
		p.tokenTotals[fmt.Sprintf(`type="cached",model=%q`, model)] += obs.CachedTokens
	}
	if obs.OutputTokens > 0 {
		p.tokenTotals[fmt.Sprintf(`type="output",model=%q`, model)] += obs.OutputTokens
	}
	if obs.ThinkingTokens > 0 {
		p.tokenTotals[fmt.Sprintf(`type="thinking",model=%q`, model)] += obs.ThinkingTokens
	}
	p.latSum += secs
	p.latCount++
	for i, b := range latencyBuckets {
		if secs <= b {
			p.latBucketCounts[i]++
		}
	}
	p.latBucketCounts[len(latencyBuckets)]++
	p.mu.Unlock()

	if p.reqCounter != nil {
		attrs := metric.WithAttributes(
			attribute.String("protocol", proto),
			attribute.String("model", model),
			attribute.String("backend_family", family),
			attribute.String("status_class", statusClass),
			attribute.Bool("fast_path", obs.FastPath),
		)
		p.reqCounter.Add(ctx, 1, attrs)
		p.latHist.Record(ctx, secs, attrs)
		if obs.CostUSD > 0 {
			p.costCounter.Add(ctx, obs.CostUSD, metric.WithAttributes(
				attribute.String("backend_family", family),
				attribute.String("model", model),
			))
		}
		if obs.PromptTokens > 0 {
			p.tokenCounter.Add(ctx, obs.PromptTokens, metric.WithAttributes(attribute.String("type", "prompt"), attribute.String("model", model)))
		}
		if obs.CachedTokens > 0 {
			p.tokenCounter.Add(ctx, obs.CachedTokens, metric.WithAttributes(attribute.String("type", "cached"), attribute.String("model", model)))
		}
		if obs.OutputTokens > 0 {
			p.tokenCounter.Add(ctx, obs.OutputTokens, metric.WithAttributes(attribute.String("type", "output"), attribute.String("model", model)))
		}
	}
}

// Record429 records a passive upstream 429 cooldown/sleep event.
func (p *Provider) Record429(ctx context.Context, family, channelID, kind string) {
	if p == nil {
		return
	}
	key := fmt.Sprintf(`backend_family=%q,channel_id=%q,kind=%q`, nonEmpty(family, "unknown"), nonEmpty(channelID, "unknown"), nonEmpty(kind, "rpm"))
	p.mu.Lock()
	p.rate429Totals[key]++
	p.mu.Unlock()

	if p.rate429Counter != nil {
		p.rate429Counter.Add(ctx, 1, metric.WithAttributes(
			attribute.String("backend_family", family),
			attribute.String("channel_id", channelID),
			attribute.String("kind", kind),
		))
	}
}

// PrometheusHandler renders metrics in standard Prometheus text exposition format (0.0.4).
func (p *Provider) PrometheusHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		var b strings.Builder

		p.mu.RLock()
		b.WriteString("# HELP gemmux_requests_total Total requests handled by GemMux.\n")
		b.WriteString("# TYPE gemmux_requests_total counter\n")
		for _, k := range sortedKeys(p.reqCounts) {
			fmt.Fprintf(&b, "gemmux_requests_total{%s} %d\n", k, p.reqCounts[k])
		}

		b.WriteString("# HELP gemmux_fastpath_requests_total Native Zero-Parse Fast-Path hits vs misses.\n")
		b.WriteString("# TYPE gemmux_fastpath_requests_total counter\n")
		fmt.Fprintf(&b, "gemmux_fastpath_requests_total{hit=\"true\"} %d\n", p.fastPathHits.Load())
		fmt.Fprintf(&b, "gemmux_fastpath_requests_total{hit=\"false\"} %d\n", p.fastPathMisses.Load())

		b.WriteString("# HELP gemmux_request_duration_seconds End-to-end request duration in seconds.\n")
		b.WriteString("# TYPE gemmux_request_duration_seconds histogram\n")
		for i, bound := range latencyBuckets {
			fmt.Fprintf(&b, "gemmux_request_duration_seconds_bucket{le=\"%.2f\"} %d\n", bound, p.latBucketCounts[i])
		}
		fmt.Fprintf(&b, "gemmux_request_duration_seconds_bucket{le=\"+Inf\"} %d\n", p.latBucketCounts[len(latencyBuckets)])
		fmt.Fprintf(&b, "gemmux_request_duration_seconds_sum %.6f\n", p.latSum)
		fmt.Fprintf(&b, "gemmux_request_duration_seconds_count %d\n", p.latCount)

		b.WriteString("# HELP gemmux_settled_cost_usd_total Total settled USD cost across backends.\n")
		b.WriteString("# TYPE gemmux_settled_cost_usd_total counter\n")
		for _, k := range sortedFloatKeys(p.costTotals) {
			fmt.Fprintf(&b, "gemmux_settled_cost_usd_total{%s} %.6f\n", k, p.costTotals[k])
		}

		b.WriteString("# HELP gemmux_tokens_total Total tokens processed by type and model.\n")
		b.WriteString("# TYPE gemmux_tokens_total counter\n")
		for _, k := range sortedKeys(p.tokenTotals) {
			fmt.Fprintf(&b, "gemmux_tokens_total{%s} %d\n", k, p.tokenTotals[k])
		}

		promptTok := p.totalPromptTok.Load()
		cachedTok := p.totalCachedTok.Load()
		ratio := 0.0
		if promptTok > 0 {
			ratio = float64(cachedTok) / float64(promptTok)
		}
		b.WriteString("# HELP gemmux_cache_hit_ratio Cumulative cached prompt token ratio.\n")
		b.WriteString("# TYPE gemmux_cache_hit_ratio gauge\n")
		fmt.Fprintf(&b, "gemmux_cache_hit_ratio %.6f\n", ratio)

		b.WriteString("# HELP gemmux_upstream_429_total Total passive upstream 429 cooldown/sleep events.\n")
		b.WriteString("# TYPE gemmux_upstream_429_total counter\n")
		for _, k := range sortedKeys(p.rate429Totals) {
			fmt.Fprintf(&b, "gemmux_upstream_429_total{%s} %d\n", k, p.rate429Totals[k])
		}
		p.mu.RUnlock()

		if p.scopeStatsFn != nil {
			stats := p.scopeStatsFn()
			b.WriteString("# HELP gemmux_inflight_deposits_usd Active in-flight concurrency deposit reservations (USD).\n")
			b.WriteString("# TYPE gemmux_inflight_deposits_usd gauge\n")
			for _, st := range stats {
				fmt.Fprintf(&b, "gemmux_inflight_deposits_usd{scope_type=%q,scope_id=%q} %.6f\n", st.ScopeType, st.ScopeID, st.InflightDepositUSD)
			}
			b.WriteString("# HELP gemmux_inflight_concurrency Active in-flight interactive concurrency slots.\n")
			b.WriteString("# TYPE gemmux_inflight_concurrency gauge\n")
			for _, st := range stats {
				fmt.Fprintf(&b, "gemmux_inflight_concurrency{scope_type=%q,scope_id=%q} %d\n", st.ScopeType, st.ScopeID, st.InflightConcurrency)
			}
			b.WriteString("# HELP gemmux_daily_spent_usd Settled daily USD spend per scope.\n")
			b.WriteString("# TYPE gemmux_daily_spent_usd gauge\n")
			for _, st := range stats {
				fmt.Fprintf(&b, "gemmux_daily_spent_usd{scope_type=%q,scope_id=%q} %.6f\n", st.ScopeType, st.ScopeID, st.DailySpentUSD)
			}
		}

		_, _ = w.Write([]byte(b.String()))
	})
}

// Shutdown flushes OpenTelemetry trace & metric exporters cleanly.
func (p *Provider) Shutdown(ctx context.Context) error {
	if p == nil {
		return nil
	}
	var firstErr error
	if p.tracerProvider != nil {
		if err := p.tracerProvider.Shutdown(ctx); err != nil {
			firstErr = err
		}
	}
	if p.meterProvider != nil {
		if err := p.meterProvider.Shutdown(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func normalizeOTLPEndpoint(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "http://")
	s = strings.TrimPrefix(s, "https://")
	return strings.TrimRight(s, "/")
}

func nonEmpty(v, fallback string) string {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	return v
}

func sortedKeys(m map[string]int64) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func sortedFloatKeys(m map[string]float64) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
