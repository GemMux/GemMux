package wasmhost

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gemmux/gemmux/internal/config"
	"github.com/gemmux/gemmux/pkg/plugin"
)

func TestWazeroHotLoadAndRealDLPMaskExecution(t *testing.T) {
	dir := t.TempDir()
	pluginsDir := filepath.Join(dir, "plugins")

	// Compile the real official dlp-mask example plugin to WASI .wasm!
	wasmOut := filepath.Join(pluginsDir, "dlp-mask.wasm")
	cmd := exec.Command("go", "build", "-o", wasmOut, "../../plugins/examples/dlp-mask")
	cmd.Env = append(cmd.Environ(), "GOOS=wasip1", "GOARCH=wasm")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compile dlp-mask.wasm failed: %v\n%s", err, string(out))
	}

	cfgMgr, err := config.LoadOrCreate(filepath.Join(dir, "config.yaml"))
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	_ = cfgMgr.Update(func(c *config.Config) error {
		c.Plugins.Dir = pluginsDir
		c.Plugins.TimeoutMS = 2000
		return nil
	})

	ctx := context.Background()
	mgr, err := New(ctx, cfgMgr)
	if err != nil {
		t.Fatalf("init wasmhost: %v", err)
	}
	defer mgr.Close(ctx)

	snap := mgr.Snapshot()
	if len(snap) != 1 || snap[0].Name != "dlp-mask" || snap[0].Error != "" {
		t.Fatalf("unexpected plugin snapshot: %+v", snap)
	}
	if !mgr.MutatesRequestJSON() {
		t.Fatalf("expected MutatesRequestJSON=true when dlp-mask is active")
	}

	rc := &plugin.RequestContext{
		RequestID:      "req-dlp-1",
		TokenID:        "tok-1",
		ClientProtocol: "gemini",
		TargetModel:    "gemini-4-neon",
		Body:           []byte(`{"contents":[{"role":"user","parts":[{"text":"Contact alice@example.com with key sk-1234567890abcdefghijkl"}]}]}`),
	}
	if err := mgr.OnRequestNormalized(ctx, rc); err != nil {
		t.Fatalf("OnRequestNormalized failed: %v", err)
	}
	if !rc.BodyMutated {
		t.Fatalf("expected BodyMutated=true")
	}
	got := string(rc.Body)
	if strings.Contains(got, "alice@example.com") || strings.Contains(got, "sk-1234567890") {
		t.Fatalf("DLP mask failed to redact sensitive strings: %s", got)
	}
	if !strings.Contains(got, "[REDACTED_EMAIL]") || !strings.Contains(got, "[REDACTED_KEY]") {
		t.Fatalf("expected redaction markers in %s", got)
	}
}
