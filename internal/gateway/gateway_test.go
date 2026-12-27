package gateway

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gemmux/gemmux/internal/affinity"
	"github.com/gemmux/gemmux/internal/catalog"
	"github.com/gemmux/gemmux/internal/config"
	"github.com/gemmux/gemmux/internal/ledger"
	"github.com/gemmux/gemmux/internal/scheduler"
	"github.com/gemmux/gemmux/internal/upstream/aistudio"
	"github.com/gemmux/gemmux/internal/upstream/proxy"
	"github.com/gemmux/gemmux/internal/upstream/vertex"
)

func setupTestGateway(t *testing.T, mockAIStudioURL string) (*Gateway, *ledger.Ledger, *config.Manager) {
	t.Helper()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")

	cfgMgr, err := config.LoadOrCreate(cfgPath)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	err = cfgMgr.Update(func(c *config.Config) error {
		c.Server.SQLitePath = filepath.Join(dir, "gemmux.db")
		c.Upstreams.AIStudio = []config.AIStudioChannel{
			{
				ID:       "ais-test",
				Name:     "Mock AI Studio",
				Enabled:  true,
				Priority: 0,
				Weight:   1,
				BaseURL:  mockAIStudioURL,
				Keys: []config.AIStudioKey{
					{ID: "k1", APIKey: "upstream-key-1", ProjectID: "proj-1", Tier: "paid", Enabled: true},
					{ID: "k2", APIKey: "upstream-key-2", ProjectID: "proj-2", Tier: "paid", Enabled: true},
				},
			},
		}
		return nil
	})
	if err != nil {
		t.Fatalf("update config: %v", err)
	}

	led, err := ledger.Open(cfgMgr.Get().Server.SQLitePath)
	if err != nil {
		t.Fatalf("open ledger: %v", err)
	}
	t.Cleanup(func() { _ = led.Close() })

	aff, err := affinity.New(led.DB(), 1024)
	if err != nil {
		t.Fatalf("open affinity: %v", err)
	}
	t.Cleanup(func() { aff.Close() })

	pool := proxy.NewPool()
	gw := New(Deps{
		Config:    cfgMgr,
		Catalog:   catalog.New(),
		Affinity:  aff,
		Scheduler: scheduler.New(),
		Ledger:    led,
		AIStudio:  aistudio.New(pool),
		Vertex:    vertex.New(pool),
	})
	return gw, led, cfgMgr
}

func TestGatewayFastPathCachePreservationAndAllowlist(t *testing.T) {
	// Deliberate irregular JSON whitespace & key order to assert 100% byte-for-byte Fast-Path pass-through.
	rawIn := []byte("{\n  \"contents\": [ { \"role\":\"user\",  \"parts\": [ {\"text\": \"\\u4f60\\u597d\"} ] } ]\n}")
	var gotBody []byte
	var gotKey string

	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey = r.Header.Get("x-goog-api-key")
		gotBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"hi"}]}}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5}}`))
	}))
	defer mock.Close()

	gw, _, _ := setupTestGateway(t, mock.URL)

	// 1. Unlisted model MUST be rejected by explicit onboarding allowlist.
	reqBad := httptest.NewRequest(http.MethodPost, "/v1beta/models/not-onboarded-model:generateContent", bytes.NewReader(rawIn))
	reqBad.Header.Set("x-goog-api-key", "gm-sk-local-dev")
	recBad := httptest.NewRecorder()
	gw.ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for un-onboarded model, got %d: %s", recBad.Code, recBad.Body.String())
	}

	// 2. Onboarded model MUST pass through bit-for-bit untouched via Fast-Path!
	reqOK := httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-4-neon:generateContent", bytes.NewReader(rawIn))
	reqOK.Header.Set("x-goog-api-key", "gm-sk-local-dev")
	recOK := httptest.NewRecorder()
	gw.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", recOK.Code, recOK.Body.String())
	}
	if !bytes.Equal(gotBody, rawIn) {
		t.Fatalf("Fast-Path mutated request bytes!\ngot:  %s\nwant: %s", gotBody, rawIn)
	}
	if gotKey != "upstream-key-1" && gotKey != "upstream-key-2" {
		t.Fatalf("expected upstream API key swapped in, got %q", gotKey)
	}
}

func TestGatewayBackgroundInteractionStickySubroutesAndDepositSettlement(t *testing.T) {
	var createKey, pollKey string
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1beta/interactions":
			createKey = r.Header.Get("x-goog-api-key")
			_, _ = w.Write([]byte(`{"id":"v1_dr_job_42","status":"in_progress"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1beta/interactions/v1_dr_job_42":
			pollKey = r.Header.Get("x-goog-api-key")
			_, _ = w.Write([]byte(`{"id":"v1_dr_job_42","status":"completed","usage":{"total_input_tokens":10000,"total_output_tokens":2000}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mock.Close()

	gw, led, _ := setupTestGateway(t, mock.URL)

	// 1. Create background Deep Research interaction -> holds $2.00 deposit!
	reqCreate := httptest.NewRequest(http.MethodPost, "/v1beta/interactions", bytes.NewReader([]byte(`{"model":"deep-research-preview-04-2026","background":true,"input":"Compare Raft vs Paxos"}`)))
	reqCreate.Header.Set("x-goog-api-key", "gm-sk-local-dev")
	recCreate := httptest.NewRecorder()
	gw.ServeHTTP(recCreate, reqCreate)
	if recCreate.Code != http.StatusOK {
		t.Fatalf("create failed: %d %s", recCreate.Code, recCreate.Body.String())
	}

	// Verify deposit ($2.00) is STILL held after POST returns 200!
	statsMid := led.SnapshotStats()
	foundHeld := false
	for _, s := range statsMid {
		if s.ScopeType == "channel" && s.ScopeID == "ais-test" && s.InflightDepositUSD >= 1.99 && s.InflightBGConcurrency == 1 {
			foundHeld = true
		}
	}
	if !foundHeld {
		t.Fatalf("expected $2.00 background deposit still held while job in_progress, stats=%+v", statsMid)
	}

	// 2. Poll GET /v1beta/interactions/v1_dr_job_42 -> MUST hit exact same project key & settle deposit!
	reqPoll := httptest.NewRequest(http.MethodGet, "/v1beta/interactions/v1_dr_job_42", nil)
	reqPoll.Header.Set("x-goog-api-key", "gm-sk-local-dev")
	recPoll := httptest.NewRecorder()
	gw.ServeHTTP(recPoll, reqPoll)
	if recPoll.Code != http.StatusOK {
		t.Fatalf("poll failed: %d %s", recPoll.Code, recPoll.Body.String())
	}
	if pollKey != createKey {
		t.Fatalf("sticky affinity broken: create hit %q, poll hit %q", createKey, pollKey)
	}

	// Deposit must now be released and real cost settled!
	for _, s := range led.SnapshotStats() {
		if s.ScopeType == "channel" && s.ScopeID == "ais-test" {
			if s.InflightDepositUSD != 0 || s.InflightBGConcurrency != 0 {
				t.Fatalf("expected deposit & bg concurrency released on completed poll, got %+v", s)
			}
			if s.DailySpentUSD <= 0 {
				t.Fatalf("expected positive real usage cost settled, got %+v", s)
			}
		}
	}
}

func TestGatewayAnthropicTranslationAndPreFirstByteFailover(t *testing.T) {
	var attempts atomic.Int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		if n == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"code":429,"message":"Rate limit per minute"}}`))
			return
		}
		if !strings.Contains(r.URL.Path, "gemini-4-neon:generateContent") {
			t.Errorf("expected mapped gemini-4-neon path, got %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"Hello from Gemini!"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":20,"candidatesTokenCount":6}}`))
	}))
	defer mock.Close()

	gw, _, _ := setupTestGateway(t, mock.URL)

	req := httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader([]byte(`{
		"model": "claude-sonnet-4-5",
		"max_tokens": 128,
		"messages": [{"role": "user", "content": "Say hello"}]
	}`)))
	req.Header.Set("x-api-key", "gm-sk-local-dev")
	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 after transparent retry, got %d: %s", rec.Code, rec.Body.String())
	}
	if attempts.Load() != 2 {
		t.Fatalf("expected 2 upstream attempts (1st 429, 2nd 200), got %d", attempts.Load())
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"model":"claude-sonnet-4-5"`) || !strings.Contains(body, "Hello from Gemini!") {
		t.Fatalf("unexpected translated claude response: %s", body)
	}
}
