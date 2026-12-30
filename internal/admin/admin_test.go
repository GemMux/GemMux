package admin

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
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

func TestAdminFetchModelsSanitizesProxyAndTransportErrors(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	closedAddr := ln.Addr().String()
	_ = ln.Close()

	dir := t.TempDir()
	cfgMgr, err := config.LoadOrCreate(filepath.Join(dir, "config.yaml"))
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	err = cfgMgr.Update(func(c *config.Config) error {
		c.Upstreams.AIStudio = []config.AIStudioChannel{
			{
				ID:       "ais-bad-proxy",
				Name:     "Malformed Proxy",
				Enabled:  true,
				BaseURL:  "http://generativelanguage.googleapis.com",
				ProxyURL: "http://alice:supersecret@bad host:8080",
				Keys: []config.AIStudioKey{
					{ID: "k1", APIKey: "aistudio-key-1", Enabled: true},
				},
			},
			{
				ID:       "ais-dead-proxy",
				Name:     "Unreachable Proxy",
				Enabled:  true,
				BaseURL:  "http://generativelanguage.googleapis.com",
				ProxyURL: "http://bob:hunter2@" + closedAddr,
				Keys: []config.AIStudioKey{
					{ID: "k2", APIKey: "aistudio-key-2", Enabled: true},
				},
			},
		}
		return nil
	})
	if err != nil {
		t.Fatalf("update config: %v", err)
	}

	led, err := ledger.Open(filepath.Join(dir, "gemmux.db"))
	if err != nil {
		t.Fatalf("open ledger: %v", err)
	}
	defer led.Close()

	h := New(cfgMgr, catalog.New(), scheduler.New(), led, proxy.NewPool())

	// 1. Malformed proxy_url -> HTTP 400 with credentials redacted.
	req400 := httptest.NewRequest(http.MethodPost, "/api/admin/v1/upstreams/fetch-models",
		bytes.NewReader([]byte(`{"channel_id":"ais-bad-proxy"}`)))
	req400.Header.Set("X-Admin-Secret", "gemmux-change-me")
	rec400 := httptest.NewRecorder()
	h.ServeHTTP(rec400, req400)
	if rec400.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", rec400.Code, rec400.Body.String())
	}
	var errResp struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(rec400.Body.Bytes(), &errResp); err != nil {
		t.Fatalf("decode 400 response: %v", err)
	}
	if errResp.Error == "" {
		t.Fatalf("expected non-empty error message")
	}
	for _, forbidden := range []string{"alice", "supersecret", "bad host"} {
		if strings.Contains(errResp.Error, forbidden) {
			t.Fatalf("admin 400 response leaked %q: %q", forbidden, errResp.Error)
		}
	}

	// 2. Unreachable proxy -> HTTP 502 with credentials and query params redacted, diagnostics preserved.
	req502 := httptest.NewRequest(http.MethodPost, "/api/admin/v1/upstreams/fetch-models",
		bytes.NewReader([]byte(`{"channel_id":"ais-dead-proxy"}`)))
	req502.Header.Set("X-Admin-Secret", "gemmux-change-me")
	rec502 := httptest.NewRecorder()
	h.ServeHTTP(rec502, req502)
	if rec502.Code != http.StatusBadGateway {
		t.Fatalf("expected 502, got %d: %s", rec502.Code, rec502.Body.String())
	}
	errResp.Error = ""
	if err := json.Unmarshal(rec502.Body.Bytes(), &errResp); err != nil {
		t.Fatalf("decode 502 response: %v", err)
	}
	for _, forbidden := range []string{"bob", "hunter2", "pageSize=200"} {
		if strings.Contains(errResp.Error, forbidden) {
			t.Fatalf("admin 502 response leaked %q: %q", forbidden, errResp.Error)
		}
	}
	if !strings.Contains(errResp.Error, closedAddr) {
		t.Fatalf("expected non-sensitive proxy address diagnostic preserved, got %q", errResp.Error)
	}
}
