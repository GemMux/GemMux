package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSecretResolutionAndYAMLNodeCommentPreservation(t *testing.T) {
	tmp := t.TempDir()
	secretFile := filepath.Join(tmp, "sa.json")
	if err := os.WriteFile(secretFile, []byte(`{"type":"service_account","project_id":"demo"}`), 0o600); err != nil {
		t.Fatalf("write secret file: %v", err)
	}
	t.Setenv("TEST_GEMMUX_ADMIN", "super-secret-admin")
	t.Setenv("TEST_GEMMUX_KEY", "AIza-from-env")

	cfgPath := filepath.Join(tmp, "config.yaml")
	initialYAML := `# Keep this top header comment!
server:
  listen: ":8080"
  admin_secret: "${TEST_GEMMUX_ADMIN}" # keep inline comment
  sqlite_path: "./data/gemmux.db"
upstreams:
  aistudio:
    - id: "ais-free"
      name: "Free Pool"
      enabled: true
      priority: 0
      allow_unlisted_models: true
      keys:
        - id: "k1"
          api_key: "${TEST_GEMMUX_KEY}"
          enabled: true
  vertex:
    - id: "vtx-prod"
      name: "Vertex"
      enabled: true
      priority: 2
      project_id: "demo"
      default_location: "global"
      gcs_buckets:
        global: "bucket-us"
        us: "bucket-us"
        eu: "bucket-eu"
      auth_type: "service_account"
      credentials_json: "file://` + secretFile + `"
models:
  - id: "gemini-4-neon"
    upstream_model: "gemini-4-neon"
    enabled: true
tokens:
  - id: "dev"
    name: "Dev"
    key: "gm-sk-dev"
    enabled: true
`
	if err := os.WriteFile(cfgPath, []byte(initialYAML), 0o600); err != nil {
		t.Fatalf("write initial yaml: %v", err)
	}

	mgr, err := LoadOrCreate(cfgPath)
	if err != nil {
		t.Fatalf("LoadOrCreate: %v", err)
	}
	defer mgr.Close()

	cfg := mgr.Get()
	if cfg.Server.AdminSecret != "super-secret-admin" {
		t.Fatalf("expected expanded admin_secret, got %q", cfg.Server.AdminSecret)
	}
	if cfg.Upstreams.AIStudio[0].Keys[0].APIKey != "AIza-from-env" {
		t.Fatalf("expected expanded api_key, got %q", cfg.Upstreams.AIStudio[0].Keys[0].APIKey)
	}
	if !strings.Contains(cfg.Upstreams.Vertex[0].CredentialsJSON, `"service_account"`) {
		t.Fatalf("expected file:// credentials loaded, got %q", cfg.Upstreams.Vertex[0].CredentialsJSON)
	}
	if got := cfg.Upstreams.Vertex[0].BucketForLocation("eu"); got != "bucket-eu" {
		t.Fatalf("expected bucket-eu for eu, got %q", got)
	}
	if got := cfg.Upstreams.Vertex[0].BucketForLocation("us-central1"); got != "bucket-us" {
		t.Fatalf("expected bucket-us for us-central1, got %q", got)
	}

	// Simulate a WebUI config update (e.g. changing listen port): comments & ${ENV_VAR} placeholders MUST survive on disk!
	if err := mgr.Update(func(c *Config) error {
		c.Server.Listen = ":9090"
		return nil
	}); err != nil {
		t.Fatalf("Update: %v", err)
	}

	onDisk, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read saved yaml: %v", err)
	}
	text := string(onDisk)
	if !strings.Contains(text, "# Keep this top header comment!") {
		t.Fatalf("lost top header comment on save:\n%s", text)
	}
	if !strings.Contains(text, "${TEST_GEMMUX_ADMIN}") {
		t.Fatalf("secret placeholder was overwritten with plaintext:\n%s", text)
	}
	if !strings.Contains(text, "${TEST_GEMMUX_KEY}") {
		t.Fatalf("api_key placeholder was overwritten with plaintext:\n%s", text)
	}
	if !strings.Contains(text, ":9090") {
		t.Fatalf("updated listen address missing:\n%s", text)
	}
}
