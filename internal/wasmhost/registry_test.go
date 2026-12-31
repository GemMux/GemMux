package wasmhost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gemmux/gemmux/internal/config"
)

func TestRegistryFetchStrictSHA256InstallToggleUninstall(t *testing.T) {
	tmpDir := t.TempDir()
	// Compile real dlp-mask WASM binary to serve from mock registry.
	wasmSrc := filepath.Join(tmpDir, "dlp-mask-src.wasm")
	cmd := exec.Command("go", "build", "-o", wasmSrc, "../../plugins/examples/dlp-mask")
	cmd.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compile wasip1 plugin: %v\n%s", err, string(out))
	}
	wasmBytes, err := os.ReadFile(wasmSrc)
	if err != nil {
		t.Fatalf("read wasm: %v", err)
	}
	sum := sha256.Sum256(wasmBytes)
	validSHA := hex.EncodeToString(sum[:])

	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/index.json":
			idx := RegistryIndex{
				SchemaVersion: 1,
				GeneratedAt:   "2026-12-28T00:00:00Z",
				Plugins: []RegistryPluginEntry{
					{
						ID:          "dlp-mask",
						Name:        "DLP PII Masker",
						Version:     "1.0.0",
						Description: "Test DLP plugin",
						Hooks:       []string{"OnBeforeRequest"},
						WASMURL:     srv.URL + "/dlp-mask.wasm",
						SHA256:      validSHA,
					},
				},
			}
			_ = json.NewEncoder(w).Encode(idx)
		case "/dlp-mask.wasm":
			_, _ = w.Write(wasmBytes)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	plugDir := filepath.Join(tmpDir, "plugins")
	cfgPath := filepath.Join(tmpDir, "config.yaml")
	cfgMgr, err := config.LoadOrCreate(cfgPath)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	defer cfgMgr.Close()
	if err := cfgMgr.Update(func(c *config.Config) error {
		c.Plugins.Dir = plugDir
		c.Plugins.RegistryURL = srv.URL + "/index.json"
		return nil
	}); err != nil {
		t.Fatalf("update config: %v", err)
	}

	mgr, err := New(context.Background(), cfgMgr)
	if err != nil {
		t.Fatalf("wasmhost.New: %v", err)
	}
	defer mgr.Close(context.Background())
	mgr.registryClientFactory = func(time.Duration) *http.Client { return srv.Client() }

	// 1. Fetch registry before install.
	idx, err := mgr.FetchRegistry(context.Background(), "")
	if err != nil || len(idx.Plugins) != 1 || idx.Plugins[0].Installed {
		t.Fatalf("unexpected pre-install registry: idx=%+v err=%v", idx, err)
	}

	// 2. Reject tampered SHA-256 strictly.
	_, err = mgr.InstallFromRegistry(context.Background(), InstallRequest{
		ID:      "dlp-mask",
		WASMURL: srv.URL + "/dlp-mask.wasm",
		SHA256:  strings.Repeat("0", 64),
	})
	if err == nil || !strings.Contains(err.Error(), "sha256 verification failed") {
		t.Fatalf("expected sha256 verification failure, got: %v", err)
	}

	// 3. Reject path traversal plugin IDs.
	_, err = mgr.InstallFromRegistry(context.Background(), InstallRequest{
		ID:      "../evil",
		WASMURL: srv.URL + "/dlp-mask.wasm",
		SHA256:  validSHA,
	})
	if err == nil {
		t.Fatalf("expected invalid plugin id rejection")
	}

	// 4. Valid SHA-256 installs, compiles, and enables request_json hook (via OnBeforeRequest alias).
	st, err := mgr.InstallFromRegistry(context.Background(), InstallRequest{
		ID:      "dlp-mask",
		Name:    "DLP PII Masker",
		WASMURL: srv.URL + "/dlp-mask.wasm",
		SHA256:  validSHA,
		Hooks:   []string{"OnBeforeRequest"},
	})
	if err != nil {
		t.Fatalf("valid install failed: %v", err)
	}
	if st.Error != "" || st.SHA256 != validSHA || !mgr.MutatesRequestJSON() {
		t.Fatalf("unexpected installed status: %+v mutates=%v", st, mgr.MutatesRequestJSON())
	}

	// 5. Fetch registry now shows installed=true, update_available=false.
	idx2, err := mgr.FetchRegistry(context.Background(), "")
	if err != nil || !idx2.Plugins[0].Installed || idx2.Plugins[0].UpdateAvailable {
		t.Fatalf("expected installed=true update_available=false, got: %+v err=%v", idx2.Plugins[0], err)
	}

	// 6. Toggle disabled restores Fast-Path (MutatesRequestJSON() == false).
	if err := mgr.SetEnabled(context.Background(), "dlp-mask", false); err != nil {
		t.Fatalf("SetEnabled(false): %v", err)
	}
	if mgr.MutatesRequestJSON() {
		t.Fatalf("expected MutatesRequestJSON=false after disabling plugin")
	}

	// 7. Uninstall cleans up cleanly.
	if err := mgr.Uninstall(context.Background(), "dlp-mask"); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	if len(mgr.Snapshot()) != 0 {
		t.Fatalf("expected 0 plugins after uninstall, got %d", len(mgr.Snapshot()))
	}
}
