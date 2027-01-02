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

func TestSequenceMergePreservesPlaceholdersAndExpandsNewSecrets(t *testing.T) {
	tmp := t.TempDir()

	writeSecret := func(name, content string) string {
		p := filepath.Join(tmp, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		return p
	}

	tokFile1 := writeSecret("tok1.secret", "gm-sk-file-token-1")
	tokFileNew := writeSecret("tok-new.secret", "gm-sk-file-token-new")
	vtxSAFile1 := writeSecret("vtx1-sa.json", `{"type":"service_account","project_id":"demo-1","private_key_id":"vtx1-sa-secret"}`)
	vtxSAFile2 := writeSecret("vtx2-sa.json", `{"type":"service_account","project_id":"demo-2","private_key_id":"vtx2-sa-secret"}`)
	hookFile1 := writeSecret("hook1.secret", "https://hooks.example.test/from-file-1")
	hookFileNew := writeSecret("hook-new.secret", "https://hooks.example.test/from-file-new")
	keyFile2 := writeSecret("ais-key2.secret", "AIza-unnamed-file-key-2")

	t.Setenv("TEST_TOK_ENV_1", "gm-sk-env-token-1")
	t.Setenv("TEST_TOK_ENV_NEW", "gm-sk-env-token-new")
	t.Setenv("TEST_AIS_KEY_1", "AIza-unnamed-env-key-1")
	t.Setenv("TEST_AIS_KEY_NEW", "AIza-new-env-key")
	t.Setenv("TEST_VTX_EXPRESS_1", "vtx-express-env-1")
	t.Setenv("TEST_VTX_EXPRESS_NEW", "vtx-express-env-new")
	t.Setenv("TEST_HOOK_ENV_1", "https://hooks.example.test/from-env-1")
	t.Setenv("TEST_HOOK_ENV_NEW", "https://hooks.example.test/from-env-new")

	cfgPath := filepath.Join(tmp, "config.yaml")
	initialYAML := `# Top config comment
server:
  listen: ":8080"
  admin_secret: "admin-secret"
  sqlite_path: "./data/gemmux.db"
upstreams:
  aistudio:
    # primary aistudio pool
    - id: "ais-1"
      name: "AIStudio One"
      enabled: true
      priority: 0
      keys:
        - api_key: "${TEST_AIS_KEY_1}" # unnamed key 1 comment
          enabled: true
        - api_key: "file://` + keyFile2 + `" # unnamed key 2 comment
          enabled: true
      budget:
        webhooks:
          - url: "${TEST_HOOK_ENV_1}" # ais hook 1 comment
            format: "slack"
            thresholds: [50, 80]
          - url: "file://` + hookFile1 + `" # ais hook 2 comment
            format: "feishu"
            thresholds: [100]
    # secondary aistudio pool
    - id: "ais-2"
      name: "AIStudio Two"
      enabled: true
      priority: 1
      keys:
        - id: "ais2-k1"
          api_key: "AIza-plain-2"
          enabled: true
  vertex:
    # vertex sa channel
    - id: "vtx-1"
      name: "Vertex SA"
      enabled: true
      priority: 2
      project_id: "demo-1"
      auth_type: "service_account"
      credentials_json: "file://` + vtxSAFile1 + `" # vtx1 creds comment
    # vertex express channel
    - id: "vtx-2"
      name: "Vertex Express"
      enabled: true
      priority: 3
      auth_type: "express"
      express_api_key: "${TEST_VTX_EXPRESS_1}" # vtx2 express comment
models:
  - id: "gemini-4-neon"
    upstream_model: "gemini-4-neon"
    enabled: true
tokens:
  # env token comment
  - id: "tok-1"
    name: "Token One"
    key: "${TEST_TOK_ENV_1}" # tok1 key comment
    enabled: true
    budget:
      webhooks:
        - url: "${TEST_HOOK_ENV_1}" # tok hook 1 comment
          format: "generic"
          thresholds: [80]
        - url: "file://` + hookFile1 + `" # tok hook 2 comment
          format: "telegram"
          thresholds: [100]
  # file token comment
  - id: "tok-2"
    name: "Token Two"
    key: "file://` + tokFile1 + `" # tok2 key comment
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

	var lastNotified *Config
	mgr.OnReload(func(c *Config) {
		lastNotified = c
	})

	// 1. Add items with new ${ENV_VAR} and file:// placeholders across tokens,
	// upstreams.aistudio (and unnamed keys), upstreams.vertex, and webhooks.
	if err := mgr.Update(func(c *Config) error {
		c.Tokens = append(c.Tokens,
			ClientToken{
				ID:      "tok-3",
				Name:    "Token Three",
				Key:     "${TEST_TOK_ENV_NEW}",
				Enabled: true,
			},
			ClientToken{
				ID:      "tok-4",
				Name:    "Token Four",
				Key:     "file://" + tokFileNew,
				Enabled: true,
			},
		)
		c.Upstreams.AIStudio[0].Keys = append(c.Upstreams.AIStudio[0].Keys, AIStudioKey{
			ID:      "k-new",
			APIKey:  "${TEST_AIS_KEY_NEW}",
			Enabled: true,
		})
		c.Upstreams.AIStudio[0].Budget.Webhooks = append(c.Upstreams.AIStudio[0].Budget.Webhooks, WebhookTarget{
			URL:        "${TEST_HOOK_ENV_NEW}",
			Format:     "generic",
			Thresholds: []int{90},
		})
		c.Upstreams.AIStudio = append(c.Upstreams.AIStudio, AIStudioChannel{
			ID:       "ais-3",
			Name:     "AIStudio Three",
			Enabled:  true,
			Priority: 2,
			Keys: []AIStudioKey{
				{ID: "ais3-k1", APIKey: "${TEST_AIS_KEY_NEW}", Enabled: true},
			},
		})
		c.Upstreams.Vertex = append(c.Upstreams.Vertex, VertexChannel{
			ID:              "vtx-3",
			Name:            "Vertex Three",
			Enabled:         true,
			Priority:        4,
			ProjectID:       "demo-2",
			AuthType:        "service_account",
			CredentialsJSON: "file://" + vtxSAFile2,
			ExpressAPIKey:   "${TEST_VTX_EXPRESS_NEW}",
		})
		c.Tokens[0].Budget.Webhooks = append(c.Tokens[0].Budget.Webhooks, WebhookTarget{
			URL:        "file://" + hookFileNew,
			Format:     "slack",
			Thresholds: []int{50},
		})
		return nil
	}); err != nil {
		t.Fatalf("Update (add): %v", err)
	}

	// Verify immediate in-memory expansion and OnReload notification.
	live := mgr.Get()
	if lastNotified != live {
		t.Fatalf("expected OnReload listener to receive the updated live runtime config")
	}
	if live.Tokens[2].Key != "gm-sk-env-token-new" {
		t.Fatalf("expected newly added env token key expanded immediately, got %q", live.Tokens[2].Key)
	}
	if live.Tokens[3].Key != "gm-sk-file-token-new" {
		t.Fatalf("expected newly added file token key expanded immediately, got %q", live.Tokens[3].Key)
	}
	if live.Upstreams.AIStudio[0].Keys[2].APIKey != "AIza-new-env-key" {
		t.Fatalf("expected newly added aistudio key expanded immediately, got %q", live.Upstreams.AIStudio[0].Keys[2].APIKey)
	}
	if live.Upstreams.AIStudio[0].Budget.Webhooks[2].URL != "https://hooks.example.test/from-env-new" {
		t.Fatalf("expected newly added aistudio webhook expanded immediately, got %q", live.Upstreams.AIStudio[0].Budget.Webhooks[2].URL)
	}
	if live.Tokens[0].Budget.Webhooks[2].URL != "https://hooks.example.test/from-file-new" {
		t.Fatalf("expected newly added token file webhook expanded immediately, got %q", live.Tokens[0].Budget.Webhooks[2].URL)
	}
	if !strings.Contains(live.Upstreams.Vertex[2].CredentialsJSON, `"demo-2"`) {
		t.Fatalf("expected newly added vertex credentials_json expanded immediately, got %q", live.Upstreams.Vertex[2].CredentialsJSON)
	}
	if live.Upstreams.Vertex[2].ExpressAPIKey != "vtx-express-env-new" {
		t.Fatalf("expected newly added vertex express_api_key expanded immediately, got %q", live.Upstreams.Vertex[2].ExpressAPIKey)
	}

	// Verify on-disk YAML kept ALL existing & new placeholders and comments, and wrote NO plaintext secrets.
	assertDiskContains := func(step string, want []string, forbid []string) {
		t.Helper()
		onDisk, err := os.ReadFile(cfgPath)
		if err != nil {
			t.Fatalf("%s: read config.yaml: %v", step, err)
		}
		text := string(onDisk)
		for _, s := range want {
			if !strings.Contains(text, s) {
				t.Fatalf("%s: expected %q on disk, got:\n%s", step, s, text)
			}
		}
		for _, s := range forbid {
			if strings.Contains(text, s) {
				t.Fatalf("%s: plaintext secret %q leaked to disk:\n%s", step, s, text)
			}
		}
	}

	assertDiskContains("after add",
		[]string{
			"# Top config comment",
			"# tok1 key comment",
			"# tok2 key comment",
			"# unnamed key 1 comment",
			"# unnamed key 2 comment",
			"# ais hook 1 comment",
			"# ais hook 2 comment",
			"# vtx1 creds comment",
			"# vtx2 express comment",
			"${TEST_TOK_ENV_1}",
			"file://" + tokFile1,
			"${TEST_TOK_ENV_NEW}",
			"file://" + tokFileNew,
			"${TEST_AIS_KEY_1}",
			"file://" + keyFile2,
			"${TEST_AIS_KEY_NEW}",
			"${TEST_HOOK_ENV_1}",
			"file://" + hookFile1,
			"${TEST_HOOK_ENV_NEW}",
			"file://" + hookFileNew,
			"file://" + vtxSAFile1,
			"${TEST_VTX_EXPRESS_1}",
			"file://" + vtxSAFile2,
			"${TEST_VTX_EXPRESS_NEW}",
		},
		[]string{
			"gm-sk-env-token-1",
			"gm-sk-file-token-1",
			"gm-sk-env-token-new",
			"gm-sk-file-token-new",
			"AIza-unnamed-env-key-1",
			"AIza-unnamed-file-key-2",
			"AIza-new-env-key",
			"vtx-express-env-1",
			"vtx-express-env-new",
			"https://hooks.example.test/from-env-1",
			"https://hooks.example.test/from-file-1",
			"https://hooks.example.test/from-env-new",
			"https://hooks.example.test/from-file-new",
			"vtx1-sa-secret",
			"vtx2-sa-secret",
		},
	)

	// 2. Reorder sequences (tokens, aistudio channels, unnamed keys, vertex channels, webhooks).
	if err := mgr.Update(func(c *Config) error {
		c.Tokens = []ClientToken{c.Tokens[3], c.Tokens[1], c.Tokens[2], c.Tokens[0]}
		c.Upstreams.AIStudio[0].Keys = []AIStudioKey{
			c.Upstreams.AIStudio[0].Keys[2],
			c.Upstreams.AIStudio[0].Keys[1],
			c.Upstreams.AIStudio[0].Keys[0],
		}
		c.Upstreams.AIStudio[0].Budget.Webhooks = []WebhookTarget{
			c.Upstreams.AIStudio[0].Budget.Webhooks[2],
			c.Upstreams.AIStudio[0].Budget.Webhooks[0],
			c.Upstreams.AIStudio[0].Budget.Webhooks[1],
		}
		c.Upstreams.AIStudio = []AIStudioChannel{
			c.Upstreams.AIStudio[2],
			c.Upstreams.AIStudio[0],
			c.Upstreams.AIStudio[1],
		}
		c.Upstreams.Vertex = []VertexChannel{
			c.Upstreams.Vertex[2],
			c.Upstreams.Vertex[1],
			c.Upstreams.Vertex[0],
		}
		return nil
	}); err != nil {
		t.Fatalf("Update (reorder): %v", err)
	}

	assertDiskContains("after reorder",
		[]string{
			"# tok1 key comment",
			"# tok2 key comment",
			"# unnamed key 1 comment",
			"# unnamed key 2 comment",
			"# ais hook 1 comment",
			"# ais hook 2 comment",
			"# vtx1 creds comment",
			"# vtx2 express comment",
			"${TEST_TOK_ENV_1}",
			"file://" + tokFile1,
			"${TEST_AIS_KEY_1}",
			"file://" + keyFile2,
			"${TEST_HOOK_ENV_1}",
			"file://" + hookFile1,
			"file://" + vtxSAFile1,
			"${TEST_VTX_EXPRESS_1}",
		},
		[]string{
			"gm-sk-env-token-1",
			"gm-sk-file-token-1",
			"AIza-unnamed-env-key-1",
			"AIza-unnamed-file-key-2",
			"vtx-express-env-1",
			"https://hooks.example.test/from-env-1",
			"https://hooks.example.test/from-file-1",
		},
	)

	// 3. Delete items from each sequence and confirm surviving entries retain placeholders & comments.
	if err := mgr.Update(func(c *Config) error {
		// Delete tok-4 (index 0) and tok-3 (index 2), leaving tok-2 and tok-1.
		c.Tokens = []ClientToken{c.Tokens[1], c.Tokens[3]}
		// In ais-1 (now index 1), delete k-new (index 0), leaving unnamed key 2 and unnamed key 1.
		c.Upstreams.AIStudio[1].Keys = c.Upstreams.AIStudio[1].Keys[1:]
		// Delete ais-1's first webhook (TEST_HOOK_ENV_NEW), leaving TEST_HOOK_ENV_1 and hookFile1.
		c.Upstreams.AIStudio[1].Budget.Webhooks = c.Upstreams.AIStudio[1].Budget.Webhooks[1:]
		// Delete ais-3 (index 0), leaving ais-1 and ais-2.
		c.Upstreams.AIStudio = c.Upstreams.AIStudio[1:]
		// Delete vtx-3 (index 0), leaving vtx-2 and vtx-1.
		c.Upstreams.Vertex = c.Upstreams.Vertex[1:]
		return nil
	}); err != nil {
		t.Fatalf("Update (delete): %v", err)
	}

	assertDiskContains("after delete",
		[]string{
			"# tok1 key comment",
			"# tok2 key comment",
			"# unnamed key 1 comment",
			"# unnamed key 2 comment",
			"# ais hook 1 comment",
			"# ais hook 2 comment",
			"# vtx1 creds comment",
			"# vtx2 express comment",
			"${TEST_TOK_ENV_1}",
			"file://" + tokFile1,
			"${TEST_AIS_KEY_1}",
			"file://" + keyFile2,
			"${TEST_HOOK_ENV_1}",
			"file://" + hookFile1,
			"file://" + vtxSAFile1,
			"${TEST_VTX_EXPRESS_1}",
		},
		[]string{
			"gm-sk-env-token-1",
			"gm-sk-file-token-1",
			"AIza-unnamed-env-key-1",
			"AIza-unnamed-file-key-2",
			"vtx-express-env-1",
			"https://hooks.example.test/from-env-1",
			"https://hooks.example.test/from-file-1",
			"tok-3",
			"tok-4",
			"vtx-3",
			"ais-3",
		},
	)
}

func TestUpdateEdgeCasesUnresolvedPlaceholdersValidationAndFallback(t *testing.T) {
	t.Run("unresolved env and missing file placeholders survive sequence edits", func(t *testing.T) {
		tmp := t.TempDir()
		cfgPath := filepath.Join(tmp, "config.yaml")
		missingFile := filepath.Join(tmp, "does-not-exist.secret")
		initialYAML := `server:
  listen: ":8080"
  admin_secret: "admin"
  sqlite_path: "./data/gemmux.db"
upstreams:
  aistudio:
    - id: "ais-1"
      name: "Pool"
      enabled: true
      keys:
        - api_key: "${GEMMUX_UNSET_API_KEY}" # keep unset env
          enabled: true
        - api_key: "file://` + missingFile + `" # keep missing file
          enabled: true
tokens:
  - id: "t1"
    name: "T1"
    key: "${GEMMUX_UNSET_TOKEN_KEY}" # keep unset token
    enabled: true
`
		if err := os.WriteFile(cfgPath, []byte(initialYAML), 0o600); err != nil {
			t.Fatalf("write yaml: %v", err)
		}
		mgr, err := LoadOrCreate(cfgPath)
		if err != nil {
			t.Fatalf("LoadOrCreate: %v", err)
		}
		defer mgr.Close()

		if err := mgr.Update(func(c *Config) error {
			c.Tokens = append(c.Tokens, ClientToken{
				ID:      "t2",
				Name:    "T2",
				Key:     "gm-sk-second",
				Enabled: true,
			})
			c.Upstreams.AIStudio[0].Keys = []AIStudioKey{
				c.Upstreams.AIStudio[0].Keys[1],
				c.Upstreams.AIStudio[0].Keys[0],
			}
			return nil
		}); err != nil {
			t.Fatalf("Update: %v", err)
		}

		onDisk, err := os.ReadFile(cfgPath)
		if err != nil {
			t.Fatalf("read config: %v", err)
		}
		text := string(onDisk)
		for _, want := range []string{
			"${GEMMUX_UNSET_API_KEY}",
			"# keep unset env",
			"file://" + missingFile,
			"# keep missing file",
			"${GEMMUX_UNSET_TOKEN_KEY}",
			"# keep unset token",
		} {
			if !strings.Contains(text, want) {
				t.Fatalf("expected %q on disk, got:\n%s", want, text)
			}
		}
	})

	t.Run("validation after secret expansion rejects invalid expanded values before disk write", func(t *testing.T) {
		tmp := t.TempDir()
		cfgPath := filepath.Join(tmp, "config.yaml")
		t.Setenv("TEST_EMPTY_TOKEN", "")
		t.Setenv("TEST_DUP_TOKEN", "gm-sk-existing")

		initialYAML := `server:
  listen: ":8080"
  admin_secret: "admin"
  sqlite_path: "./data/gemmux.db"
tokens:
  - id: "t1"
    name: "T1"
    key: "gm-sk-existing"
    enabled: true
`
		if err := os.WriteFile(cfgPath, []byte(initialYAML), 0o600); err != nil {
			t.Fatalf("write yaml: %v", err)
		}
		mgr, err := LoadOrCreate(cfgPath)
		if err != nil {
			t.Fatalf("LoadOrCreate: %v", err)
		}
		defer mgr.Close()

		// Expanding to empty token key must fail validation without writing to disk.
		if err := mgr.Update(func(c *Config) error {
			c.Tokens = append(c.Tokens, ClientToken{
				ID:      "t-empty",
				Name:    "Empty",
				Key:     "${TEST_EMPTY_TOKEN}",
				Enabled: true,
			})
			return nil
		}); err == nil {
			t.Fatalf("expected validation error for token expanding to empty string")
		}

		// Expanding to duplicate token key must fail validation without writing to disk.
		if err := mgr.Update(func(c *Config) error {
			c.Tokens = append(c.Tokens, ClientToken{
				ID:      "t-dup",
				Name:    "Dup",
				Key:     "${TEST_DUP_TOKEN}",
				Enabled: true,
			})
			return nil
		}); err == nil {
			t.Fatalf("expected validation error for token expanding to duplicate key")
		}

		if len(mgr.Get().Tokens) != 1 {
			t.Fatalf("expected live config unchanged after failed updates, got %d tokens", len(mgr.Get().Tokens))
		}
		onDisk, err := os.ReadFile(cfgPath)
		if err != nil {
			t.Fatalf("read config: %v", err)
		}
		if string(onDisk) != initialYAML {
			t.Fatalf("expected on-disk YAML unchanged after failed updates:\n%s", string(onDisk))
		}
	})

	t.Run("empty or unparseable existing file falls back cleanly and expands secrets", func(t *testing.T) {
		tmp := t.TempDir()
		cfgPath := filepath.Join(tmp, "config.yaml")
		t.Setenv("TEST_FALLBACK_TOK", "gm-sk-fallback-expanded")

		mgr, err := LoadOrCreate(cfgPath)
		if err != nil {
			t.Fatalf("LoadOrCreate: %v", err)
		}
		defer mgr.Close()

		// Corrupt the file on disk to exercise mergePreservingYAMLNode fallback to nextRaw.
		if err := os.WriteFile(cfgPath, []byte(":::not-valid-yaml::: ["), 0o600); err != nil {
			t.Fatalf("write corrupt yaml: %v", err)
		}

		if err := mgr.Update(func(c *Config) error {
			c.Tokens = append(c.Tokens, ClientToken{
				ID:      "t-fallback",
				Name:    "Fallback",
				Key:     "${TEST_FALLBACK_TOK}",
				Enabled: true,
			})
			return nil
		}); err != nil {
			t.Fatalf("Update with corrupt existingRaw: %v", err)
		}

		got := mgr.Get()
		if got.Tokens[len(got.Tokens)-1].Key != "gm-sk-fallback-expanded" {
			t.Fatalf("expected expanded token in memory, got %q", got.Tokens[len(got.Tokens)-1].Key)
		}
		onDisk, err := os.ReadFile(cfgPath)
		if err != nil {
			t.Fatalf("read config: %v", err)
		}
		text := string(onDisk)
		if !strings.Contains(text, "${TEST_FALLBACK_TOK}") || strings.Contains(text, "gm-sk-fallback-expanded") {
			t.Fatalf("expected literal placeholder on disk without plaintext, got:\n%s", text)
		}
	})
}

func TestValidateRejectsPlaceholderKeysAndMissingCredentialsFile(t *testing.T) {
	t.Run("rejects enabled AI Studio placeholder key", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Upstreams.AIStudio = []AIStudioChannel{
			{
				ID:      "ais-example",
				Name:    "Example Pool",
				Enabled: true,
				Keys: []AIStudioKey{
					{ID: "free-key-1", APIKey: "AIzaSy-REPLACE-ME", Enabled: true},
				},
			},
		}
		cfg.ApplyDefaults()
		err := cfg.Validate()
		if err == nil || !strings.Contains(err.Error(), "placeholder") {
			t.Fatalf("expected placeholder validation error, got %v", err)
		}
	})

	t.Run("allows disabled AI Studio channel with placeholder key", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Upstreams.AIStudio = []AIStudioChannel{
			{
				ID:      "ais-disabled",
				Name:    "Disabled Pool",
				Enabled: false,
				Keys: []AIStudioKey{
					{ID: "free-key-1", APIKey: "AIzaSy-REPLACE-ME", Enabled: true},
				},
			},
		}
		cfg.ApplyDefaults()
		if err := cfg.Validate(); err != nil {
			t.Fatalf("expected disabled channel to pass validation, got %v", err)
		}
	})

	t.Run("rejects enabled Vertex service_account with missing credentials_file", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Upstreams.Vertex = []VertexChannel{
			{
				ID:              "vtx-missing",
				Name:            "Vertex Missing SA",
				Enabled:         true,
				ProjectID:       "demo-proj",
				AuthType:        "service_account",
				CredentialsFile: filepath.Join(t.TempDir(), "does-not-exist.json"),
			},
		}
		cfg.ApplyDefaults()
		err := cfg.Validate()
		if err == nil || !strings.Contains(err.Error(), "credentials_file") {
			t.Fatalf("expected missing credentials_file validation error, got %v", err)
		}
	})

	t.Run("accepts enabled Vertex service_account when credentials_file exists", func(t *testing.T) {
		saPath := filepath.Join(t.TempDir(), "sa.json")
		if err := os.WriteFile(saPath, []byte(`{"type":"service_account"}`), 0o600); err != nil {
			t.Fatalf("write sa.json: %v", err)
		}
		cfg := DefaultConfig()
		cfg.Upstreams.Vertex = []VertexChannel{
			{
				ID:              "vtx-ok",
				Name:            "Vertex OK",
				Enabled:         true,
				ProjectID:       "demo-proj",
				AuthType:        "service_account",
				CredentialsFile: saPath,
			},
		}
		cfg.ApplyDefaults()
		if err := cfg.Validate(); err != nil {
			t.Fatalf("expected existing credentials_file to pass validation, got %v", err)
		}
	})

	t.Run("rejects enabled Vertex express with placeholder key", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Upstreams.Vertex = []VertexChannel{
			{
				ID:            "vtx-exp",
				Name:          "Vertex Express",
				Enabled:       true,
				AuthType:      "express",
				ExpressAPIKey: "AIzaSy-REPLACE-ME",
			},
		}
		cfg.ApplyDefaults()
		err := cfg.Validate()
		if err == nil || !strings.Contains(err.Error(), "placeholder") {
			t.Fatalf("expected placeholder express key error, got %v", err)
		}
	})
}

func TestValidateRejectsEmptyOrDuplicateClientTokenID(t *testing.T) {
	t.Run("empty id", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Tokens = []ClientToken{
			{ID: "", Name: "No ID", Key: "gm-sk-1", Enabled: true},
		}
		if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "empty id") {
			t.Fatalf("expected empty id validation error, got %v", err)
		}
	})

	t.Run("whitespace-only id", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Tokens = []ClientToken{
			{ID: "   \t ", Name: "Blank ID", Key: "gm-sk-1", Enabled: true},
		}
		if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "empty id") {
			t.Fatalf("expected whitespace-only id validation error, got %v", err)
		}
	})

	t.Run("duplicate id", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Tokens = []ClientToken{
			{ID: "team-a", Name: "Team A 1", Key: "gm-sk-1", Enabled: true},
			{ID: "team-a", Name: "Team A 2", Key: "gm-sk-2", Enabled: true},
		}
		if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "duplicate client token id") {
			t.Fatalf("expected duplicate id validation error, got %v", err)
		}
	})

	t.Run("duplicate id after trimming whitespace", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Tokens = []ClientToken{
			{ID: "team-a", Name: "Team A 1", Key: "gm-sk-1", Enabled: true},
			{ID: " team-a ", Name: "Team A 2", Key: "gm-sk-2", Enabled: true},
		}
		if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "duplicate client token id") {
			t.Fatalf("expected duplicate trimmed id validation error, got %v", err)
		}
	})
}
