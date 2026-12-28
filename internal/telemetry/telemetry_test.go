package telemetry

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gemmux/gemmux/internal/config"
	"github.com/gemmux/gemmux/internal/ledger"
)

func TestTelemetryPrometheusExpositionAndMetrics(t *testing.T) {
	p, err := New(context.Background(), config.TelemetryConfig{
		Enabled:        true,
		ServiceName:    "gemmux-test",
		PrometheusPath: "/metrics",
	}, func() []ledger.ScopeStats {
		return []ledger.ScopeStats{
			{
				ScopeType:           "channel",
				ScopeID:             "vertex-prod",
				DailySpentUSD:       1.25,
				InflightDepositUSD:  0.10,
				InflightConcurrency: 2,
			},
		}
	})
	if err != nil {
		t.Fatalf("telemetry.New: %v", err)
	}
	defer p.Shutdown(context.Background())

	p.RecordRequest(context.Background(), RequestObservation{
		Protocol:       "native",
		Model:          "gemini-4-neon",
		BackendFamily:  "vertex",
		StatusCode:     200,
		Latency:        120 * time.Millisecond,
		FastPath:       true,
		PromptTokens:   10000,
		CachedTokens:   8000,
		OutputTokens:   500,
		ThinkingTokens: 200,
		CostUSD:        0.042,
	})
	p.Record429(context.Background(), "aistudio", "free-pool", "rpd")

	rec := httptest.NewRecorder()
	p.PrometheusHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`gemmux_requests_total{protocol="native",model="gemini-4-neon",backend_family="vertex",status_class="2xx"} 1`,
		`gemmux_fastpath_requests_total{hit="true"} 1`,
		`gemmux_cache_hit_ratio 0.800000`,
		`gemmux_upstream_429_total{backend_family="aistudio",channel_id="free-pool",kind="rpd"} 1`,
		`gemmux_inflight_deposits_usd{scope_type="channel",scope_id="vertex-prod"} 0.100000`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing expected prometheus metric %q in:\n%s", want, body)
		}
	}
}
