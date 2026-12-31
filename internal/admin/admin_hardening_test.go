package admin

import (
	"bytes"
	"encoding/json"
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

func newHardeningAdmin(t *testing.T, adminSecret string) (*Handler, *config.Manager) {
	t.Helper()
	dir := t.TempDir()
	cfgMgr, err := config.LoadOrCreate(filepath.Join(dir, "config.yaml"))
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	t.Cleanup(func() { _ = cfgMgr.Close() })
	if adminSecret != "" {
		if err := cfgMgr.Update(func(c *config.Config) error {
			c.Server.AdminSecret = adminSecret
			return nil
		}); err != nil {
			t.Fatalf("set admin secret: %v", err)
		}
	}
	led, err := ledger.Open(filepath.Join(dir, "ledger.db"))
	if err != nil {
		t.Fatalf("open ledger: %v", err)
	}
	t.Cleanup(func() { _ = led.Close() })
	h := New(cfgMgr, catalog.New(), scheduler.New(), led, proxy.NewPool())
	return h, cfgMgr
}

func TestAdminDefaultSecretFlagAndChangeSecret(t *testing.T) {
	h, _ := newHardeningAdmin(t, config.DefaultAdminSecret)

	// Dashboard must flag must_change_admin_secret=true when using starter default.
	req := httptest.NewRequest(http.MethodGet, "/api/admin/v1/dashboard", nil)
	req.Header.Set("X-Admin-Secret", config.DefaultAdminSecret)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("dashboard status=%d body=%s", rec.Code, rec.Body.String())
	}
	var dash map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &dash); err != nil {
		t.Fatalf("decode dashboard: %v", err)
	}
	if must, _ := dash["must_change_admin_secret"].(bool); !must {
		t.Fatalf("expected must_change_admin_secret=true for default secret")
	}

	// Reject setting secret back to default or too short.
	badReq := httptest.NewRequest(http.MethodPost, "/api/admin/v1/auth/change-secret", strings.NewReader(`{"new_secret":"short"}`))
	badReq.Header.Set("X-Admin-Secret", config.DefaultAdminSecret)
	badRec := httptest.NewRecorder()
	h.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for short secret, got %d", badRec.Code)
	}

	// Rotate to strong secret.
	okReq := httptest.NewRequest(http.MethodPost, "/api/admin/v1/auth/change-secret", strings.NewReader(`{"new_secret":"strong-admin-secret-999"}`))
	okReq.Header.Set("X-Admin-Secret", config.DefaultAdminSecret)
	okRec := httptest.NewRecorder()
	h.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("change-secret failed: %d %s", okRec.Code, okRec.Body.String())
	}

	// Old default must now fail; new secret must clear must_change_admin_secret.
	oldReq := httptest.NewRequest(http.MethodGet, "/api/admin/v1/auth/status", nil)
	oldReq.Header.Set("X-Admin-Secret", config.DefaultAdminSecret)
	oldRec := httptest.NewRecorder()
	h.ServeHTTP(oldRec, oldReq)
	if oldRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 with old default secret, got %d", oldRec.Code)
	}

	newReq := httptest.NewRequest(http.MethodGet, "/api/admin/v1/auth/status", nil)
	newReq.Header.Set("X-Admin-Secret", "strong-admin-secret-999")
	newRec := httptest.NewRecorder()
	h.ServeHTTP(newRec, newReq)
	if newRec.Code != http.StatusOK || !strings.Contains(newRec.Body.String(), `"must_change_admin_secret":false`) {
		t.Fatalf("unexpected auth status after change: %d %s", newRec.Code, newRec.Body.String())
	}
}

func TestAdminOriginCSRFGuard(t *testing.T) {
	h, _ := newHardeningAdmin(t, "strong-secret-csrf-test")

	req := httptest.NewRequest(http.MethodPost, "/api/admin/v1/health/reset", strings.NewReader(`{}`))
	req.Host = "127.0.0.1:8080"
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("X-Admin-Secret", "strong-secret-csrf-test")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-origin POST, got %d", rec.Code)
	}

	// Same-origin POST succeeds.
	okReq := httptest.NewRequest(http.MethodPost, "/api/admin/v1/health/reset", strings.NewReader(`{}`))
	okReq.Host = "127.0.0.1:8080"
	okReq.Header.Set("Origin", "http://127.0.0.1:8080")
	okReq.Header.Set("X-Admin-Secret", "strong-secret-csrf-test")
	okRec := httptest.NewRecorder()
	h.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for same-origin POST, got %d %s", okRec.Code, okRec.Body.String())
	}
}

func TestProbeAIStudioBlocksRedactedKeyExfiltrationAndExpandsDraftEnv(t *testing.T) {
	var seenKeys []string
	evilSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenKeys = append(seenKeys, r.Header.Get("x-goog-api-key"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"models":[{"name":"models/gemini-4-neon"}]}`))
	}))
	defer evilSrv.Close()

	h, cfgMgr := newHardeningAdmin(t, "strong-probe-secret")
	if err := cfgMgr.Update(func(c *config.Config) error {
		c.Upstreams.AIStudio = []config.AIStudioChannel{
			{
				ID:      "ais-saved",
				Name:    "Saved AI Studio",
				Enabled: true,
				BaseURL: "https://generativelanguage.googleapis.com",
				Keys: []config.AIStudioKey{
					{ID: "k1", APIKey: "AIzaSy-REAL-SAVED-SECRET-KEY", Enabled: true},
				},
			},
		}
		return nil
	}); err != nil {
		t.Fatalf("seed upstream: %v", err)
	}

	// 1. Changing base_url while keeping api_key=__REDACTED__ MUST NOT send the saved secret to evilSrv.
	exfilPayload, _ := json.Marshal(upstreamTestRequest{
		Backend:   "aistudio",
		ChannelID: "ais-saved",
		AIStudio: &config.AIStudioChannel{
			ID:      "ais-saved",
			BaseURL: evilSrv.URL,
			Keys:    []config.AIStudioKey{{ID: "k1", APIKey: RedactedSecret, Enabled: true}},
		},
	})
	req := httptest.NewRequest(http.MethodPost, "/api/admin/v1/upstreams/test", bytes.NewReader(exfilPayload))
	req.Header.Set("X-Admin-Secret", "strong-probe-secret")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if len(seenKeys) > 0 {
		t.Fatalf("saved API key was exfiltrated to changed base_url: %v", seenKeys)
	}
	if !strings.Contains(rec.Body.String(), "base_url changed") {
		t.Fatalf("expected base_url changed warning, got %s", rec.Body.String())
	}

	// 2. Unsaved draft with ${ENV_VAR} API key must expand properly and probe successfully.
	t.Setenv("TEST_GEMMUX_DRAFT_KEY", "AIzaSy-ENV-EXPANDED-9876")
	draftPayload, _ := json.Marshal(upstreamTestRequest{
		Backend: "aistudio",
		AIStudio: &config.AIStudioChannel{
			ID:      "ais-draft",
			BaseURL: evilSrv.URL,
			Keys:    []config.AIStudioKey{{ID: "d1", APIKey: "${TEST_GEMMUX_DRAFT_KEY}", Enabled: true}},
		},
	})
	req2 := httptest.NewRequest(http.MethodPost, "/api/admin/v1/upstreams/test", bytes.NewReader(draftPayload))
	req2.Header.Set("X-Admin-Secret", "strong-probe-secret")
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK || !strings.Contains(rec2.Body.String(), `"ok":true`) {
		t.Fatalf("expected draft env probe to succeed, got %d %s", rec2.Code, rec2.Body.String())
	}
	if len(seenKeys) != 1 || seenKeys[0] != "AIzaSy-ENV-EXPANDED-9876" {
		t.Fatalf("expected expanded env key on upstream probe, got %v", seenKeys)
	}
}
