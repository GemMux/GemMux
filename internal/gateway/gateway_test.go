package gateway

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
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

func TestGatewayModelGetCountTokensDecisionsUnlistedAndPinnedUpstream(t *testing.T) {
	var upstreamCalls atomic.Int32
	var gotPriorityHeader string
	var gotChannelKey string

	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		gotKey := r.Header.Get("x-goog-api-key")
		gotChannelKey = gotKey
		if h := r.Header.Get("X-Vertex-AI-LLM-Shared-Request-Type"); h != "" {
			gotPriorityHeader = h
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, ":countTokens"):
			_, _ = w.Write([]byte(`{"totalTokens":42}`))
		case r.URL.Path == "/v1beta/decisions":
			_, _ = w.Write([]byte(`{"scores":[0.95],"usageMetadata":{"promptTokenCount":1000000,"candidatesTokenCount":0}}`))
		default:
			_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]}}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5}}`))
		}
	}))
	defer mock.Close()

	gw, led, cfgMgr := setupTestGateway(t, mock.URL)

	// Configure a second AI Studio channel with allow_unlisted_models=true + a P0 Vertex channel
	// (with invalid SA so any accidental routing to Vertex fails cleanly) + gemini-decision-1/2 models.
	_ = cfgMgr.Update(func(c *config.Config) error {
		c.Models = append(c.Models,
			config.ModelConfig{ID: "gemini-decision-1", UpstreamModel: "gemini-decision-1", Enabled: true},
			config.ModelConfig{ID: "gemini-decision-2", UpstreamModel: "gemini-decision-2", Enabled: true},
		)
		c.Upstreams.AIStudio[0].Priority = 2
		c.Upstreams.AIStudio = append(c.Upstreams.AIStudio, config.AIStudioChannel{
			ID:                  "ais-day0",
			Name:                "AI Studio Day-0 Unlisted",
			Enabled:             true,
			Priority:            1,
			BaseURL:             mock.URL,
			AllowUnlistedModels: true,
			Keys: []config.AIStudioKey{
				{ID: "k-day0", APIKey: "day0-secret-key", ProjectID: "proj-day0", Tier: "paid", Enabled: true},
			},
		})
		c.Upstreams.Vertex = []config.VertexChannel{
			{
				ID:              "vtx-p0",
				Enabled:         true,
				Priority:        0, // Higher priority than AI Studio!
				ProjectID:       "dummy-proj",
				AuthType:        "service_account",
				CredentialsJSON: `{"type":"invalid"}`,
			},
		}
		c.Tokens = append(c.Tokens, config.ClientToken{
			ID:             "pinned-tok",
			Name:           "Pinned Token",
			Key:            "gm-sk-pinned",
			Enabled:        true,
			PinnedUpstream: "ais-test",
			Budget: config.BudgetConfig{
				DailyUSD:       0.0001, // Below gemini-4-neon's $0.10 deposit to verify :countTokens bypass!
				MaxConcurrency: 5,
			},
		})
		return nil
	})

	// 1. GET /v1beta/models/gemini-4-neon and /v1/models/gemini-4-neon return 200 locally with ZERO upstream calls!
	reqGetBeta := httptest.NewRequest(http.MethodGet, "/v1beta/models/gemini-4-neon", nil)
	reqGetBeta.Header.Set("x-goog-api-key", "gm-sk-local-dev")
	recGetBeta := httptest.NewRecorder()
	gw.ServeHTTP(recGetBeta, reqGetBeta)
	if recGetBeta.Code != http.StatusOK || !strings.Contains(recGetBeta.Body.String(), `"name":"models/gemini-4-neon"`) {
		t.Fatalf("GET /v1beta/models/gemini-4-neon failed: %d %s", recGetBeta.Code, recGetBeta.Body.String())
	}

	reqGetV1 := httptest.NewRequest(http.MethodGet, "/v1/models/gemini-4-neon", nil)
	reqGetV1.Header.Set("Authorization", "Bearer gm-sk-local-dev")
	recGetV1 := httptest.NewRecorder()
	gw.ServeHTTP(recGetV1, reqGetV1)
	if recGetV1.Code != http.StatusOK || !strings.Contains(recGetV1.Body.String(), `"id":"gemini-4-neon"`) {
		t.Fatalf("GET /v1/models/gemini-4-neon failed: %d %s", recGetV1.Code, recGetV1.Body.String())
	}
	if upstreamCalls.Load() != 0 {
		t.Fatalf("expected 0 upstream calls for local model get, got %d", upstreamCalls.Load())
	}

	// 2. :countTokens bypasses concurrency deposit even when token budget ($0.0001) < deposit ($0.10) AND honors pinned_upstream!
	reqCount := httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-4-neon:countTokens", bytes.NewReader([]byte(`{"contents":[{"parts":[{"text":"hi"}]}]}`)))
	reqCount.Header.Set("x-goog-api-key", "gm-sk-pinned")
	recCount := httptest.NewRecorder()
	gw.ServeHTTP(recCount, reqCount)
	if recCount.Code != http.StatusOK || !strings.Contains(recCount.Body.String(), `"totalTokens":42`) {
		t.Fatalf(":countTokens failed: %d %s", recCount.Code, recCount.Body.String())
	}
	if gotChannelKey != "upstream-key-1" && gotChannelKey != "upstream-key-2" {
		t.Fatalf("expected pinned_upstream ais-test key, got %q", gotChannelKey)
	}

	// 3. Day-0 unlisted model admitted ONLY on AI Studio channel with allow_unlisted_models=true (NEVER Vertex P0!).
	reqUnlisted := httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-5-preview-day0:generateContent", bytes.NewReader([]byte(`{"contents":[{"parts":[{"text":"hello"}]}]}`)))
	reqUnlisted.Header.Set("x-goog-api-key", "gm-sk-local-dev")
	recUnlisted := httptest.NewRecorder()
	gw.ServeHTTP(recUnlisted, reqUnlisted)
	if recUnlisted.Code != http.StatusOK {
		t.Fatalf("unlisted Day-0 model on AI Studio failed: %d %s", recUnlisted.Code, recUnlisted.Body.String())
	}
	if gotChannelKey != "day0-secret-key" {
		t.Fatalf("expected Day-0 unlisted model routed strictly to ais-day0, got key %q", gotChannelKey)
	}

	// 4. gemini-decision-1 is strictly locked to AI Studio (never picks Vertex P0).
	reqDec1 := httptest.NewRequest(http.MethodPost, "/v1beta/decisions", bytes.NewReader([]byte(`{"model":"gemini-decision-1","query":"test","documents":["a"]}`)))
	reqDec1.Header.Set("x-goog-api-key", "gm-sk-local-dev")
	recDec1 := httptest.NewRecorder()
	gw.ServeHTTP(recDec1, reqDec1)
	if recDec1.Code != http.StatusOK {
		t.Fatalf("gemini-decision-1 should lock to AI Studio and succeed, got %d %s", recDec1.Code, recDec1.Body.String())
	}

	// 5. /v1beta/decisions with X-Vertex-AI-LLM-Shared-Request-Type: priority applies 1.8x priority billing on gemini-decision-2.
	// Disable dummy vertex channel so this test routes to mock AI Studio while exercising priority header parsing & settlement.
	_ = cfgMgr.Update(func(c *config.Config) error {
		c.Upstreams.Vertex[0].Enabled = false
		return nil
	})
	reqDec2 := httptest.NewRequest(http.MethodPost, "/v1beta/decisions", bytes.NewReader([]byte(`{"model":"gemini-decision-2","query":"rank","documents":["a","b"]}`)))
	reqDec2.Header.Set("x-goog-api-key", "gm-sk-local-dev")
	reqDec2.Header.Set("X-Vertex-AI-LLM-Shared-Request-Type", "priority")
	recDec2 := httptest.NewRecorder()
	gw.ServeHTTP(recDec2, reqDec2)
	if recDec2.Code != http.StatusOK {
		t.Fatalf("gemini-decision-2 priority request failed: %d %s", recDec2.Code, recDec2.Body.String())
	}
	if gotPriorityHeader != "priority" {
		t.Fatalf("expected priority header forwarded upstream, got %q", gotPriorityHeader)
	}
	// Verify settled daily spend on ais-day0 includes ~$0.198 (1M tokens * $0.11 * 1.8 priority multiplier).
	foundPrioritySpend := false
	for _, s := range led.SnapshotStats() {
		if s.ScopeType == "channel" && s.ScopeID == "ais-day0" && s.DailySpentUSD >= 0.19 {
			foundPrioritySpend = true
		}
	}
	if !foundPrioritySpend {
		t.Fatalf("expected priority 1.8x billing (~$0.198) settled on ais-day0, stats=%+v", led.SnapshotStats())
	}
}

func TestGatewaySanitizesVertexExpressAndProxyErrors(t *testing.T) {
	// Bind and immediately close a local listener to get a deterministically unreachable proxy port.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	closedAddr := ln.Addr().String()
	_ = ln.Close()

	gw, _, cfgMgr := setupTestGateway(t, "http://127.0.0.1:1")
	err = cfgMgr.Update(func(c *config.Config) error {
		c.Upstreams.AIStudio = nil
		c.Upstreams.Vertex = []config.VertexChannel{
			{
				ID:            "vtx-express",
				Name:          "Vertex Express Test",
				Enabled:       true,
				Priority:      0,
				Weight:        1,
				AuthType:      "express",
				ExpressAPIKey: "AIzaSySecretExpressKey999",
				ProxyURL:      "http://proxyuser:proxypass@" + closedAddr,
			},
		}
		return nil
	})
	if err != nil {
		t.Fatalf("update config: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-4-neon:generateContent", bytes.NewReader([]byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)))
	req.Header.Set("x-goog-api-key", "gm-sk-local-dev")
	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadGateway {
		t.Fatalf("expected 502, got %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, forbidden := range []string{"AIzaSySecretExpressKey999", "key=", "proxyuser", "proxypass"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("gateway 502 response leaked %q: %s", forbidden, body)
		}
	}
	var env map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("expected valid normalized JSON error envelope, got %v: %s", err, body)
	}
	if !strings.Contains(body, "aiplatform.googleapis.com") {
		t.Fatalf("expected non-sensitive upstream host diagnostic preserved, got: %s", body)
	}

	// Malformed proxy_url with embedded credentials must also be redacted on HTTP 502.
	err = cfgMgr.Update(func(c *config.Config) error {
		c.Upstreams.Vertex[0].ID = "vtx-express-badproxy"
		c.Upstreams.Vertex[0].ProxyURL = "http://baduser:badpass@bad host:8080"
		return nil
	})
	if err != nil {
		t.Fatalf("update config: %v", err)
	}

	reqBad := httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-4-neon:generateContent", bytes.NewReader([]byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)))
	reqBad.Header.Set("x-goog-api-key", "gm-sk-local-dev")
	recBad := httptest.NewRecorder()
	gw.ServeHTTP(recBad, reqBad)

	if recBad.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 for bad proxy_url, got %d: %s", recBad.Code, recBad.Body.String())
	}
	badBody := recBad.Body.String()
	for _, forbidden := range []string{"baduser", "badpass", "AIzaSySecretExpressKey999"} {
		if strings.Contains(badBody, forbidden) {
			t.Fatalf("gateway 502 response leaked %q: %s", forbidden, badBody)
		}
	}
}

func TestGatewayBackground2xxWithoutResourceIDReleasesLease(t *testing.T) {
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		// 2xx background response intentionally missing "id".
		_, _ = w.Write([]byte(`{"status":"in_progress","usage":{"total_input_tokens":500,"total_output_tokens":100}}`))
	}))
	defer mock.Close()

	gw, led, _ := setupTestGateway(t, mock.URL)

	req := httptest.NewRequest(http.MethodPost, "/v1beta/interactions", bytes.NewReader([]byte(`{"model":"deep-research-preview-04-2026","background":true,"input":"Missing ID test"}`)))
	req.Header.Set("x-goog-api-key", "gm-sk-local-dev")
	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	for _, s := range led.SnapshotStats() {
		if s.InflightDepositUSD != 0 || s.InflightBGConcurrency != 0 || s.InflightConcurrency != 0 {
			t.Fatalf("expected zero leaked inflight holds when 2xx background response lacks id, got %+v", s)
		}
	}
}

type panickingResponseWriter struct {
	hdr http.Header
}

func (p *panickingResponseWriter) Header() http.Header {
	if p.hdr == nil {
		p.hdr = make(http.Header)
	}
	return p.hdr
}

func (p *panickingResponseWriter) WriteHeader(int) {
	panic("simulated panic in handleSuccessResponse")
}

func (p *panickingResponseWriter) Write([]byte) (int, error) {
	panic("simulated panic in handleSuccessResponse")
}

func TestGatewayPanicInHandleSuccessResponseReleasesLease(t *testing.T) {
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"hi"}]}}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5}}`))
	}))
	defer mock.Close()

	gw, led, _ := setupTestGateway(t, mock.URL)

	req := httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-4-neon:generateContent", bytes.NewReader([]byte(`{"contents":[{"role":"user","parts":[{"text":"panic test"}]}]}`)))
	req.Header.Set("x-goog-api-key", "gm-sk-local-dev")

	var panicked bool
	func() {
		defer func() {
			if recover() != nil {
				panicked = true
			}
		}()
		gw.ServeHTTP(&panickingResponseWriter{}, req)
	}()

	if !panicked {
		t.Fatalf("expected panic from panickingResponseWriter")
	}

	for _, s := range led.SnapshotStats() {
		if s.InflightDepositUSD != 0 || s.InflightConcurrency != 0 || s.InflightBGConcurrency != 0 {
			t.Fatalf("expected defer lease.Release() to free lease after panic, got %+v", s)
		}
	}
}

func TestGatewayIgnoresSpoofedClientServiceTierOnInteractiveRoutes(t *testing.T) {
	var lastGotBody []byte
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastGotBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasPrefix(r.URL.Path, "/v1beta/openai/"):
			_, _ = w.Write([]byte(`{"id":"oa-1","model":"gemini-4-neon","usage":{"prompt_tokens":1000000,"completion_tokens":0}}`))
		case r.URL.Path == "/v1beta/interactions":
			_, _ = w.Write([]byte(`{"id":"v1_int_1","status":"completed","usage":{"total_input_tokens":1000000,"total_output_tokens":0}}`))
		default:
			_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]}}],"usageMetadata":{"promptTokenCount":1000000,"candidatesTokenCount":0}}`))
		}
	}))
	defer mock.Close()

	gw, led, _ := setupTestGateway(t, mock.URL)

	// gemini-4-neon standard input rate is $3.00 / 1M tokens = 3_000_000 microUSD.
	const wantStandardMicro int64 = 3_000_000

	for _, spoofedTier := range []string{"flex", "batch"} {
		routes := []struct {
			name      string
			path      string
			body      string
			checkFast bool
		}{
			{
				name: "openai_chat_completions",
				path: "/v1/chat/completions",
				body: `{"model":"gemini-4-neon","service_tier":"` + spoofedTier + `","messages":[{"role":"user","content":"hi"}]}`,
			},
			{
				name: "openai_embeddings",
				path: "/v1/embeddings",
				body: `{"model":"gemini-4-neon","service_tier":"` + spoofedTier + `","input":"hi"}`,
			},
			{
				name: "openai_images",
				path: "/v1/images/generations",
				body: `{"model":"gemini-4-neon","service_tier":"` + spoofedTier + `","prompt":"cat"}`,
			},
			{
				name: "openai_responses",
				path: "/v1/responses",
				body: `{"model":"gemini-4-neon","service_tier":"` + spoofedTier + `","input":"hi"}`,
			},
			{
				name: "native_interactions",
				path: "/v1beta/interactions",
				body: `{"model":"gemini-4-neon","service_tier":"` + spoofedTier + `","input":"hi"}`,
			},
			{
				name:      "native_gemini_generate_content",
				path:      "/v1beta/models/gemini-4-neon:generateContent",
				body:      "{\n  \"service_tier\": \"" + spoofedTier + "\",  \"contents\": [{\"role\":\"user\",\"parts\":[{\"text\":\"hi\"}]}]\n}",
				checkFast: true,
			},
		}

		for _, tc := range routes {
			t.Run(tc.name+"_"+spoofedTier, func(t *testing.T) {
				rawIn := []byte(tc.body)
				req := httptest.NewRequest(http.MethodPost, tc.path, bytes.NewReader(rawIn))
				req.Header.Set("x-goog-api-key", "gm-sk-local-dev")
				rec := httptest.NewRecorder()
				gw.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
				}
				if tc.checkFast && !bytes.Equal(lastGotBody, rawIn) {
					t.Fatalf("native Gemini fast-path mutated request body!\ngot:  %s\nwant: %s", lastGotBody, rawIn)
				}
				entries, err := led.RecentUsage(1)
				if err != nil || len(entries) == 0 {
					t.Fatalf("expected recent usage entry, got len=%d err=%v", len(entries), err)
				}
				if entries[0].CostMicroUSD != wantStandardMicro {
					t.Fatalf("route %s with spoofed %q settled cost %d microUSD, want standard %d", tc.path, spoofedTier, entries[0].CostMicroUSD, wantStandardMicro)
				}
				if entries[0].ServiceTier != "standard" {
					t.Fatalf("route %s with spoofed %q settled tier %q, want %q", tc.path, spoofedTier, entries[0].ServiceTier, "standard")
				}
			})
		}
	}
}

func TestGatewayAuthoritativeUpstreamTrafficTypeAndSSE(t *testing.T) {
	var upstreamResp string
	var isSSE bool

	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isSSE {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte(upstreamResp))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(upstreamResp))
	}))
	defer mock.Close()

	gw, led, _ := setupTestGateway(t, mock.URL)

	cases := []struct {
		name           string
		path           string
		priorityHeader string
		sse            bool
		respBody       string
		wantTier       string
		wantCostMicro  int64
	}{
		{
			name:          "non_stream_on_demand_priority_overrides_spoofed_flex",
			path:          "/v1beta/models/gemini-4-neon:generateContent",
			respBody:      `{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]}}],"usageMetadata":{"promptTokenCount":1000000,"candidatesTokenCount":0,"trafficType":"ON_DEMAND_PRIORITY"}}`,
			wantTier:      "ON_DEMAND_PRIORITY",
			wantCostMicro: 5_400_000,
		},
		{
			name:          "non_stream_on_demand_flex",
			path:          "/v1beta/models/gemini-4-neon:generateContent",
			respBody:      `{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]}}],"usageMetadata":{"promptTokenCount":1000000,"candidatesTokenCount":0,"trafficType":"ON_DEMAND_FLEX"}}`,
			wantTier:      "ON_DEMAND_FLEX",
			wantCostMicro: 1_500_000,
		},
		{
			name:           "non_stream_on_demand_overrides_priority_header",
			path:           "/v1beta/models/gemini-4-neon:generateContent",
			priorityHeader: "priority",
			respBody:       `{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]}}],"usageMetadata":{"promptTokenCount":1000000,"candidatesTokenCount":0,"trafficType":"ON_DEMAND"}}`,
			wantTier:       "ON_DEMAND",
			wantCostMicro:  3_000_000,
		},
		{
			name: "sse_trailing_on_demand_priority",
			path: "/v1beta/models/gemini-4-neon:streamGenerateContent?alt=sse",
			sse:  true,
			respBody: "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"hel\"}]}}]}\n\n" +
				"data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"lo\"}]}}],\"usageMetadata\":{\"promptTokenCount\":1000000,\"candidatesTokenCount\":0,\"trafficType\":\"ON_DEMAND_PRIORITY\"}}\n\n",
			wantTier:      "ON_DEMAND_PRIORITY",
			wantCostMicro: 5_400_000,
		},
		{
			name: "sse_trailing_on_demand_flex",
			path: "/v1beta/models/gemini-4-neon:streamGenerateContent?alt=sse",
			sse:  true,
			respBody: "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"hel\"}]}}]}\n\n" +
				"data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"lo\"}]}}],\"usageMetadata\":{\"promptTokenCount\":1000000,\"candidatesTokenCount\":0,\"trafficType\":\"ON_DEMAND_FLEX\"}}\n\n",
			wantTier:      "ON_DEMAND_FLEX",
			wantCostMicro: 1_500_000,
		},
		{
			name:           "sse_earlier_traffic_type_not_clobbered_by_later_chunk_or_fallback",
			path:           "/v1beta/models/gemini-4-neon:streamGenerateContent?alt=sse",
			priorityHeader: "priority",
			sse:            true,
			respBody: "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"a\"}]}}],\"usageMetadata\":{\"promptTokenCount\":500000,\"trafficType\":\"ON_DEMAND_FLEX\"}}\n\n" +
				"data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"b\"}]}}],\"usageMetadata\":{\"promptTokenCount\":1000000,\"candidatesTokenCount\":0}}\n\n",
			wantTier:      "ON_DEMAND_FLEX",
			wantCostMicro: 1_500_000,
		},
		{
			name: "sse_without_traffic_type_defaults_to_standard",
			path: "/v1beta/models/gemini-4-neon:streamGenerateContent?alt=sse",
			sse:  true,
			respBody: "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"hi\"}]}}],\"usageMetadata\":{\"promptTokenCount\":1000000,\"candidatesTokenCount\":0}}\n\n",
			wantTier:      "standard",
			wantCostMicro: 3_000_000,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			isSSE = tc.sse
			upstreamResp = tc.respBody
			req := httptest.NewRequest(http.MethodPost, tc.path, bytes.NewReader([]byte(`{"service_tier":"flex","contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)))
			req.Header.Set("x-goog-api-key", "gm-sk-local-dev")
			if tc.priorityHeader != "" {
				req.Header.Set("X-Vertex-AI-LLM-Shared-Request-Type", tc.priorityHeader)
			}
			rec := httptest.NewRecorder()
			gw.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
			}
			entries, err := led.RecentUsage(1)
			if err != nil || len(entries) == 0 {
				t.Fatalf("expected recent usage entry, got len=%d err=%v", len(entries), err)
			}
			if entries[0].ServiceTier != tc.wantTier {
				t.Fatalf("settled tier = %q, want %q", entries[0].ServiceTier, tc.wantTier)
			}
			if entries[0].CostMicroUSD != tc.wantCostMicro {
				t.Fatalf("settled cost = %d microUSD, want %d", entries[0].CostMicroUSD, tc.wantCostMicro)
			}
		})
	}
}

func TestGatewayLegitimateBatchRoutesReceiveFlexDiscount(t *testing.T) {
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"name":"batches/b-1","usageMetadata":{"promptTokenCount":1000000,"candidatesTokenCount":0}}`))
	}))
	defer mock.Close()

	gw, led, _ := setupTestGateway(t, mock.URL)

	routes := []struct {
		name string
		path string
		body string
	}{
		{
			name: "batches_collection_create",
			path: "/v1beta/batches",
			body: `{"model":"gemini-4-neon","input_config":{}}`,
		},
		{
			name: "batch_generate_content_action",
			path: "/v1beta/models/gemini-4-neon:batchGenerateContent",
			body: `{"batch":{"input_config":{}}}`,
		},
		{
			name: "async_batch_embed_content_action",
			path: "/v1beta/models/gemini-4-neon:asyncBatchEmbedContent",
			body: `{"batch":{"input_config":{}}}`,
		},
	}

	for _, tc := range routes {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, tc.path, bytes.NewReader([]byte(tc.body)))
			req.Header.Set("x-goog-api-key", "gm-sk-local-dev")
			rec := httptest.NewRecorder()
			gw.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
			}
			entries, err := led.RecentUsage(1)
			if err != nil || len(entries) == 0 {
				t.Fatalf("expected recent usage entry, got len=%d err=%v", len(entries), err)
			}
			if entries[0].ServiceTier != "batch" {
				t.Fatalf("settled tier = %q, want %q", entries[0].ServiceTier, "batch")
			}
			// gemini-4-neon FlexMult = 0.5 -> $1.50 = 1_500_000 microUSD.
			if entries[0].CostMicroUSD != 1_500_000 {
				t.Fatalf("settled cost = %d microUSD, want 1_500_000", entries[0].CostMicroUSD)
			}
		})
	}
}
