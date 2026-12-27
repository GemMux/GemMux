package admin

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/gemmux/gemmux/internal/catalog"
	"github.com/gemmux/gemmux/internal/config"
	"github.com/gemmux/gemmux/internal/ledger"
	"github.com/gemmux/gemmux/internal/scheduler"
	"github.com/gemmux/gemmux/internal/upstream/proxy"
)

func TestAdminAuthAndModelUpsert(t *testing.T) {
	dir := t.TempDir()
	cfgMgr, err := config.LoadOrCreate(filepath.Join(dir, "config.yaml"))
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	led, err := ledger.Open(filepath.Join(dir, "gemmux.db"))
	if err != nil {
		t.Fatalf("open ledger: %v", err)
	}
	defer led.Close()

	h := New(cfgMgr, catalog.New(), scheduler.New(), led, proxy.NewPool())

	// Unauthorized without admin secret.
	rec401 := httptest.NewRecorder()
	h.ServeHTTP(rec401, httptest.NewRequest(http.MethodGet, "/api/admin/v1/dashboard", nil))
	if rec401.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without secret, got %d", rec401.Code)
	}

	// Authorized dashboard check.
	req := httptest.NewRequest(http.MethodGet, "/api/admin/v1/dashboard", nil)
	req.Header.Set("X-Admin-Secret", "gemmux-change-me")
	rec200 := httptest.NewRecorder()
	h.ServeHTTP(rec200, req)
	if rec200.Code != http.StatusOK {
		t.Fatalf("expected 200 with valid secret, got %d: %s", rec200.Code, rec200.Body.String())
	}

	// Upsert a custom alias model and confirm persistence in config.yaml.
	upsertReq := httptest.NewRequest(http.MethodPost, "/api/admin/v1/models/upsert",
		bytes.NewReader([]byte(`{"id":"custom-carbon","upstream_model":"gemini-4-carbon","enabled":true}`)))
	upsertReq.Header.Set("X-Admin-Secret", "gemmux-change-me")
	recUpsert := httptest.NewRecorder()
	h.ServeHTTP(recUpsert, upsertReq)
	if recUpsert.Code != http.StatusOK {
		t.Fatalf("upsert failed: %d %s", recUpsert.Code, recUpsert.Body.String())
	}

	var parsed struct {
		Models []config.ModelConfig `json:"models"`
	}
	if err := json.Unmarshal(recUpsert.Body.Bytes(), &parsed); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	found := false
	for _, m := range parsed.Models {
		if m.ID == "custom-carbon" && m.UpstreamModel == "gemini-4-carbon" && m.Enabled {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected custom-carbon in persisted config models")
	}
}
