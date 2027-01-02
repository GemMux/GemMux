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

func newHardeningGateway(t *testing.T) (*Gateway, *affinity.Store) {
	t.Helper()
	dir := t.TempDir()
	cfgMgr, err := config.LoadOrCreate(filepath.Join(dir, "config.yaml"))
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	t.Cleanup(func() { _ = cfgMgr.Close() })
	_ = cfgMgr.Update(func(c *config.Config) error {
		c.Tokens = []config.ClientToken{
			{ID: "tok-a", Name: "Tenant A", Key: "gm-sk-a", Enabled: true},
			{ID: "tok-b", Name: "Tenant B", Key: "gm-sk-b", Enabled: true},
		}
		return nil
	})
	led, err := ledger.Open(filepath.Join(dir, "ledger.db"))
	if err != nil {
		t.Fatalf("open ledger: %v", err)
	}
	t.Cleanup(func() { _ = led.Close() })
	aff, err := affinity.New(led.DB(), 1024)
	if err != nil {
		t.Fatalf("open affinity: %v", err)
	}
	t.Cleanup(aff.Close)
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
	return gw, aff
}

func TestGatewayRejectsPathTraversalAndMissingModelAndCrossTenantAffinity(t *testing.T) {
	gw, aff := newHardeningGateway(t)

	// 1. Path traversal with .. must be rejected with 400.
	travReq := httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-4-neon:generateContent", strings.NewReader(`{}`))
	travReq.URL.RawPath = "/v1beta/models/..%2fsecret:generateContent"
	travReq.Header.Set("Authorization", "Bearer gm-sk-a")
	travRec := httptest.NewRecorder()
	gw.ServeHTTP(travRec, travReq)
	if travRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for encoded path traversal, got %d", travRec.Code)
	}

	// 2. Missing model field on /v1beta/decisions and /v1/embeddings must return 400.
	for _, ep := range []string{"/v1beta/decisions", "/v1/embeddings"} {
		req := httptest.NewRequest(http.MethodPost, ep, strings.NewReader(`{"input":"hello"}`))
		req.Header.Set("Authorization", "Bearer gm-sk-a")
		rec := httptest.NewRecorder()
		gw.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for missing model on %s, got %d (%s)", ep, rec.Code, rec.Body.String())
		}
	}

	// 3. Cross-tenant stateful interaction lookup must return 404.
	_ = aff.PutSync(affinity.Record{
		ResourceID:    "v1_tenant_a_job",
		ResourceKind:  "interaction",
		UpstreamID:    "v1_tenant_a_job",
		TokenID:       "tok-a",
		BackendFamily: "aistudio",
		ChannelID:     "ch-1",
		ProjectID:     "proj-1",
	})
	getReq := httptest.NewRequest(http.MethodGet, "/v1beta/interactions/v1_tenant_a_job", nil)
	getReq.Header.Set("Authorization", "Bearer gm-sk-b")
	getRec := httptest.NewRecorder()
	gw.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for cross-tenant stateful subroute, got %d", getRec.Code)
	}
}

func TestGatewayDuplicateJSONKeysOverrideGovernance(t *testing.T) {
	dupPayload := []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"temperature":0.1,"temperature":2.0}}`)

	var upstreamHits atomic.Int32
	var gotUpstreamBody []byte
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		gotUpstreamBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]}}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":2}}`))
	}))
	defer mock.Close()

	gw, _, cfgMgr := setupTestGateway(t, mock.URL)

	// 1. With no overrides configured, duplicate keys pass through bit-for-bit via Zero-Parse Fast-Path.
	reqPass := httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-4-neon:generateContent", bytes.NewReader(dupPayload))
	reqPass.Header.Set("x-goog-api-key", "gm-sk-local-dev")
	recPass := httptest.NewRecorder()
	gw.ServeHTTP(recPass, reqPass)
	if recPass.Code != http.StatusOK {
		t.Fatalf("expected 200 without overrides, got %d: %s", recPass.Code, recPass.Body.String())
	}
	if upstreamHits.Load() != 1 {
		t.Fatalf("expected 1 upstream hit without overrides, got %d", upstreamHits.Load())
	}
	if !bytes.Equal(gotUpstreamBody, dupPayload) {
		t.Fatalf("expected bit-for-bit Fast-Path passthrough\ngot:  %s\nwant: %s", gotUpstreamBody, dupPayload)
	}

	// 2. With active overrides, duplicate JSON keys must fail closed with HTTP 400 and never hit upstream.
	if err := cfgMgr.Update(func(c *config.Config) error {
		c.Overrides = config.OverrideRules{
			ForceSet: map[string]any{
				"generationConfig.temperature": 0.2,
			},
		}
		return nil
	}); err != nil {
		t.Fatalf("update overrides: %v", err)
	}

	reqReject := httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-4-neon:generateContent", bytes.NewReader(dupPayload))
	reqReject.Header.Set("x-goog-api-key", "gm-sk-local-dev")
	recReject := httptest.NewRecorder()
	gw.ServeHTTP(recReject, reqReject)
	if recReject.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for duplicate JSON keys with active overrides, got %d: %s", recReject.Code, recReject.Body.String())
	}
	if !strings.Contains(recReject.Body.String(), "duplicate JSON key") {
		t.Fatalf("expected error message mentioning duplicate JSON key, got %s", recReject.Body.String())
	}
	if upstreamHits.Load() != 1 {
		t.Fatalf("expected upstream not to be called on duplicate-key rejection, got %d total hits", upstreamHits.Load())
	}
}

func TestGatewayCachedContentNormalizationAndFailClosedAffinity(t *testing.T) {
	var hitsA, hitsB atomic.Int32
	mockA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitsA.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"from-A"}]}}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":2}}`))
	}))
	defer mockA.Close()

	mockB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitsB.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"from-B"}]}}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":2}}`))
	}))
	defer mockB.Close()

	dir := t.TempDir()
	cfgMgr, err := config.LoadOrCreate(filepath.Join(dir, "config.yaml"))
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	t.Cleanup(func() { _ = cfgMgr.Close() })
	if err := cfgMgr.Update(func(c *config.Config) error {
		c.Tokens = []config.ClientToken{
			{ID: "tok-a", Name: "Tenant A", Key: "gm-sk-a", Enabled: true},
			{ID: "tok-b", Name: "Tenant B", Key: "gm-sk-b", Enabled: true},
		}
		// Give channel B higher priority (0) than channel A (1) so unpinned requests go to B.
		c.Upstreams.AIStudio = []config.AIStudioChannel{
			{
				ID:                  "ais-b",
				Name:                "Channel B",
				Enabled:             true,
				Priority:            0,
				BaseURL:             mockB.URL,
				AllowUnlistedModels: true,
				Keys: []config.AIStudioKey{
					{ID: "kb1", APIKey: "AIza-test-b", ProjectID: "proj-b", Tier: "paid", Enabled: true},
				},
			},
			{
				ID:                  "ais-a",
				Name:                "Channel A",
				Enabled:             true,
				Priority:            1,
				BaseURL:             mockA.URL,
				AllowUnlistedModels: true,
				Keys: []config.AIStudioKey{
					{ID: "ka1", APIKey: "AIza-test-a", ProjectID: "proj-a", Tier: "paid", Enabled: true},
				},
			},
		}
		return nil
	}); err != nil {
		t.Fatalf("update config: %v", err)
	}

	led, err := ledger.Open(filepath.Join(dir, "ledger.db"))
	if err != nil {
		t.Fatalf("open ledger: %v", err)
	}
	t.Cleanup(func() { _ = led.Close() })
	aff, err := affinity.New(led.DB(), 1024)
	if err != nil {
		t.Fatalf("open affinity: %v", err)
	}
	t.Cleanup(aff.Close)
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

	// Seed bare cachedContent key (matching extractCreatedResourceID) owned by tok-a on channel A.
	if err := aff.PutSync(affinity.Record{
		ResourceID:    "cc_123",
		ResourceKind:  "cached_content",
		UpstreamID:    "cc_123",
		TokenID:       "tok-a",
		BackendFamily: "aistudio",
		ChannelID:     "ais-a",
		ProjectID:     "proj-a",
	}); err != nil {
		t.Fatalf("seed cachedContent affinity: %v", err)
	}

	// Seed legacy ownerless records (TokenID == "").
	if err := aff.PutSync(affinity.Record{
		ResourceID:    "cc_legacy",
		ResourceKind:  "cached_content",
		UpstreamID:    "cc_legacy",
		TokenID:       "",
		BackendFamily: "aistudio",
		ChannelID:     "ais-a",
		ProjectID:     "proj-a",
	}); err != nil {
		t.Fatalf("seed legacy cachedContent affinity: %v", err)
	}
	if err := aff.PutSync(affinity.Record{
		ResourceID:    "v1_legacy_job",
		ResourceKind:  "interaction",
		UpstreamID:    "v1_legacy_job",
		TokenID:       "",
		BackendFamily: "aistudio",
		ChannelID:     "ais-a",
		ProjectID:     "proj-a",
	}); err != nil {
		t.Fatalf("seed legacy interaction affinity: %v", err)
	}

	refs := []string{
		"cc_123",
		"cachedContents/cc_123",
		"projects/p/locations/us-central1/cachedContents/cc_123",
	}

	// 1. Owning tenant A must match bare key and pin to channel A for all reference formats.
	for i, ref := range refs {
		body := `{"cachedContent":"` + ref + `","contents":[{"role":"user","parts":[{"text":"hi"}]}]}`
		req := httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-4-neon:generateContent", strings.NewReader(body))
		req.Header.Set("x-goog-api-key", "gm-sk-a")
		rec := httptest.NewRecorder()
		gw.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("owner request for %q failed: %d %s", ref, rec.Code, rec.Body.String())
		}
		if hitsA.Load() != int32(i+1) || hitsB.Load() != 0 {
			t.Fatalf("expected %q to pin to channel A (hitsA=%d, hitsB=%d)", ref, hitsA.Load(), hitsB.Load())
		}
	}

	// 2. Non-owning tenant B must receive HTTP 404 without forwarding upstream for all reference formats.
	for _, ref := range refs {
		body := `{"cachedContent":"` + ref + `","contents":[{"role":"user","parts":[{"text":"hi"}]}]}`
		req := httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-4-neon:generateContent", strings.NewReader(body))
		req.Header.Set("x-goog-api-key", "gm-sk-b")
		rec := httptest.NewRecorder()
		gw.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("expected 404 for cross-tenant cachedContent %q, got %d: %s", ref, rec.Code, rec.Body.String())
		}
	}
	if hitsA.Load() != int32(len(refs)) || hitsB.Load() != 0 {
		t.Fatalf("cross-tenant cachedContent requests must not hit upstream (hitsA=%d, hitsB=%d)", hitsA.Load(), hitsB.Load())
	}

	// 3. Legacy ownerless cachedContent must fail closed with HTTP 404 in dispatch.
	legacyReq := httptest.NewRequest(
		http.MethodPost,
		"/v1beta/models/gemini-4-neon:generateContent",
		strings.NewReader(`{"cachedContent":"cachedContents/cc_legacy","contents":[{"role":"user","parts":[{"text":"hi"}]}]}`),
	)
	legacyReq.Header.Set("x-goog-api-key", "gm-sk-a")
	legacyRec := httptest.NewRecorder()
	gw.ServeHTTP(legacyRec, legacyReq)
	if legacyRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for ownerless cachedContent in dispatch, got %d: %s", legacyRec.Code, legacyRec.Body.String())
	}

	// 4. dispatch must fail closed with HTTP 404 when tok is nil or tok.ID is empty.
	cfg := cfgMgr.Get()
	for _, badTok := range []*config.ClientToken{nil, {ID: "", Key: "gm-sk-empty", Enabled: true}} {
		req := httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-4-neon:generateContent", nil)
		rec := httptest.NewRecorder()
		gw.dispatch(rec, req, dispatchPlan{
			cfg:           cfg,
			tok:           badTok,
			clientProto:   "gemini",
			upstreamProto: "gemini",
			upstreamPath:  "/v1beta/models/gemini-4-neon:generateContent",
			rawBody:       []byte(`{"cachedContent":"cachedContents/cc_123"}`),
		})
		if rec.Code != http.StatusNotFound {
			t.Fatalf("expected 404 in dispatch for tok=%+v, got %d: %s", badTok, rec.Code, rec.Body.String())
		}
	}

	// 5. handleStatefulResourceSubroute must fail closed with HTTP 404 for ownerless records and nil/empty tok.
	subLegacyReq := httptest.NewRequest(http.MethodGet, "/v1beta/interactions/v1_legacy_job", nil)
	subLegacyReq.Header.Set("Authorization", "Bearer gm-sk-a")
	subLegacyRec := httptest.NewRecorder()
	gw.ServeHTTP(subLegacyRec, subLegacyReq)
	if subLegacyRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for ownerless stateful subroute, got %d: %s", subLegacyRec.Code, subLegacyRec.Body.String())
	}
	for _, badTok := range []*config.ClientToken{nil, {ID: "", Key: "gm-sk-empty", Enabled: true}} {
		req := httptest.NewRequest(http.MethodGet, "/v1beta/cachedContents/cc_123", nil)
		rec := httptest.NewRecorder()
		gw.handleStatefulResourceSubroute(rec, req, cfg, badTok, "cached_content", "cc_123")
		if rec.Code != http.StatusNotFound {
			t.Fatalf("expected 404 in handleStatefulResourceSubroute for tok=%+v, got %d", badTok, rec.Code)
		}
	}
	if hitsA.Load() != int32(len(refs)) || hitsB.Load() != 0 {
		t.Fatalf("fail-closed requests must not hit upstream (hitsA=%d, hitsB=%d)", hitsA.Load(), hitsB.Load())
	}
}
