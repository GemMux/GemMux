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
