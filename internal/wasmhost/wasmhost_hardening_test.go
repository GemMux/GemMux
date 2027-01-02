package wasmhost

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gemmux/gemmux/internal/config"
)

func TestIsHostAllowedHardening(t *testing.T) {
	allow := map[string]bool{
		"hooks.example.com": true,
		"*":                 true, // Wildcard must NOT bypass explicit host allowlist
	}

	if !isHostAllowed("https://hooks.example.com/v1/settle", allow) {
		t.Fatalf("expected allowlisted HTTPS host to be permitted")
	}

	blocked := []string{
		"http://hooks.example.com/v1/settle",            // Plaintext HTTP downgrade
		"https://evil.example.com/steal",                // Wildcard must not permit unlisted host
		"https://user:pass@hooks.example.com/v1/settle", // Embedded credentials
		"https://127.0.0.1/admin",                       // Loopback IP
		"https://169.254.169.254/latest/meta-data/",     // Cloud metadata IP
		"file:///etc/passwd",                            // Non-HTTPS scheme
	}
	for _, raw := range blocked {
		if isHostAllowed(raw, allow) {
			t.Errorf("expected URL %q to be rejected by isHostAllowed", raw)
		}
	}
}

func TestLimitedBufferCapsOutputAndFlagsOverflow(t *testing.T) {
	lb := &limitedBuffer{limit: 16}
	_, _ = lb.Write([]byte("0123456789"))
	if lb.overflow || lb.buf.Len() != 10 {
		t.Fatalf("unexpected pre-overflow state: len=%d overflow=%v", lb.buf.Len(), lb.overflow)
	}
	_, _ = lb.Write(bytes.Repeat([]byte("x"), 32))
	if !lb.overflow || lb.buf.Len() != 16 {
		t.Fatalf("expected capped len=16 and overflow=true, got len=%d overflow=%v", lb.buf.Len(), lb.overflow)
	}
}

func TestRegistryRejectsPlainHTTPAndPrivateLoopback(t *testing.T) {
	tmpDir := t.TempDir()
	cfgMgr, err := config.LoadOrCreate(filepath.Join(tmpDir, "config.yaml"))
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	defer cfgMgr.Close()
	_ = cfgMgr.Update(func(c *config.Config) error {
		c.Plugins.Dir = filepath.Join(tmpDir, "plugins")
		return nil
	})
	mgr, err := New(context.Background(), cfgMgr)
	if err != nil {
		t.Fatalf("wasmhost.New: %v", err)
	}
	defer mgr.Close(context.Background())

	if _, err := mgr.FetchRegistry(context.Background(), "http://example.com/index.json"); err == nil || !strings.Contains(err.Error(), "HTTPS required") {
		t.Fatalf("expected HTTPS required error for plain http registry, got: %v", err)
	}

	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer tlsSrv.Close()

	if _, err := mgr.FetchRegistry(context.Background(), tlsSrv.URL+"/index.json"); err == nil {
		t.Fatalf("expected default registry client to block loopback SSRF %s", tlsSrv.URL)
	}
	if _, err := mgr.InstallFromRegistry(context.Background(), InstallRequest{
		ID:      "evil",
		WASMURL: "http://example.com/evil.wasm",
		SHA256:  strings.Repeat("a", 64),
	}); err == nil || !strings.Contains(err.Error(), "HTTPS required") {
		t.Fatalf("expected HTTPS required error for plain http wasm_url, got: %v", err)
	}
}
