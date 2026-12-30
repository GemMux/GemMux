package admin

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gemmux/gemmux/internal/catalog"
	"github.com/gemmux/gemmux/internal/config"
	"github.com/gemmux/gemmux/internal/desktop"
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

func TestAdminGetConfigRedactsSecretsAndURLsWithoutMutatingSnapshot(t *testing.T) {
	dir := t.TempDir()
	cfgMgr, err := config.LoadOrCreate(filepath.Join(dir, "config.yaml"))
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	err = cfgMgr.Update(func(c *config.Config) error {
		c.Server.AdminSecret = "super-admin-secret-42"
		c.Storage.Driver = "sqlite"
		c.Storage.PostgresDSN = "postgres://pguser:pgpass99@db.internal:5432/gemmux?sslmode=require&password=leak"
		c.Storage.RedisURL = "rediss://default:redispass77@redis.internal:6379/2?token=abc"
		c.Upstreams.AIStudio = []config.AIStudioChannel{
			{
				ID:       "ais-main",
				Name:     "AI Studio Main",
				Enabled:  true,
				Priority: 0,
				ProxyURL: "socks5h://proxyuser:proxypass1@proxy.internal:1080",
				Keys: []config.AIStudioKey{
					{ID: "k1", APIKey: "AIzaSySecretKeyOne123", Enabled: true},
				},
				Budget: config.BudgetConfig{
					DailyUSD: 25,
					Webhooks: []config.WebhookTarget{
						{URL: "https://hooku:hookp1@hooks.example.com/ais/alert?token=secret1", Format: "generic", Thresholds: []int{80}},
					},
				},
			},
		}
		c.Upstreams.Vertex = []config.VertexChannel{
			{
				ID:              "vtx-main",
				Name:            "Vertex Main",
				Enabled:         true,
				Priority:        2,
				ProjectID:       "demo-proj",
				AuthType:        "service_account",
				ProxyURL:        "http://vtxuser:vtxpass2@vtx-proxy.internal:8080/path",
				ExpressAPIKey:   "vtx-express-secret-88",
				CredentialsJSON: `{"type":"service_account","private_key":"-----BEGIN PRIVATE KEY-----\nSECRET\n"}`,
				Budget: config.BudgetConfig{
					DailyUSD: 100,
					Webhooks: []config.WebhookTarget{
						{URL: "https://vtxu:vtxp2@hooks.example.com/vtx/alert?key=secret2", Format: "slack", Thresholds: []int{100}},
					},
				},
			},
		}
		c.Tokens = []config.ClientToken{
			{
				ID:      "tok-1",
				Name:    "Workstation",
				Key:     "gm-sk-plaintext-token-999",
				Enabled: true,
				Budget: config.BudgetConfig{
					DailyUSD: 10,
					Webhooks: []config.WebhookTarget{
						{URL: "https://toku:tokp3@hooks.example.com/tok/alert?secret=secret3", Format: "feishu", Thresholds: []int{50}},
					},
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

	req := httptest.NewRequest(http.MethodGet, "/api/admin/v1/config", nil)
	req.Header.Set("X-Admin-Secret", "super-admin-secret-42")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /config status = %d: %s", rec.Code, rec.Body.String())
	}

	rawBody := rec.Body.String()
	for _, secret := range []string{
		"super-admin-secret-42",
		"pguser", "pgpass99", "password=leak",
		"redispass77", "token=abc",
		"proxyuser", "proxypass1",
		"AIzaSySecretKeyOne123",
		"hooku", "hookp1", "secret1",
		"vtxuser", "vtxpass2",
		"vtx-express-secret-88",
		"BEGIN PRIVATE KEY",
		"vtxu", "vtxp2", "secret2",
		"gm-sk-plaintext-token-999",
		"toku", "tokp3", "secret3",
	} {
		if strings.Contains(rawBody, secret) {
			t.Fatalf("GET /api/admin/v1/config leaked secret %q in body:\n%s", secret, rawBody)
		}
	}

	var got config.Config
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode redacted config: %v", err)
	}
	if got.Server.AdminSecret != RedactedSecret {
		t.Fatalf("expected redacted admin_secret, got %q", got.Server.AdminSecret)
	}
	if got.Storage.PostgresDSN != "postgres://db.internal:5432/gemmux" {
		t.Fatalf("unexpected sanitized postgres_dsn: %q", got.Storage.PostgresDSN)
	}
	if got.Storage.RedisURL != "rediss://redis.internal:6379/2" {
		t.Fatalf("unexpected sanitized redis_url: %q", got.Storage.RedisURL)
	}
	if got.Upstreams.AIStudio[0].ProxyURL != "socks5h://proxy.internal:1080" {
		t.Fatalf("unexpected sanitized aistudio proxy_url: %q", got.Upstreams.AIStudio[0].ProxyURL)
	}
	if got.Upstreams.AIStudio[0].Keys[0].APIKey != RedactedSecret {
		t.Fatalf("expected redacted aistudio api_key, got %q", got.Upstreams.AIStudio[0].Keys[0].APIKey)
	}
	if got.Upstreams.AIStudio[0].Budget.Webhooks[0].URL != "https://hooks.example.com/ais/alert" {
		t.Fatalf("unexpected sanitized aistudio webhook url: %q", got.Upstreams.AIStudio[0].Budget.Webhooks[0].URL)
	}
	if got.Upstreams.Vertex[0].ProxyURL != "http://vtx-proxy.internal:8080/path" {
		t.Fatalf("unexpected sanitized vertex proxy_url: %q", got.Upstreams.Vertex[0].ProxyURL)
	}
	if got.Upstreams.Vertex[0].ExpressAPIKey != RedactedSecret {
		t.Fatalf("expected redacted vertex express_api_key, got %q", got.Upstreams.Vertex[0].ExpressAPIKey)
	}
	if got.Upstreams.Vertex[0].CredentialsJSON != RedactedSecret {
		t.Fatalf("expected redacted vertex credentials_json, got %q", got.Upstreams.Vertex[0].CredentialsJSON)
	}
	if got.Upstreams.Vertex[0].Budget.Webhooks[0].URL != "https://hooks.example.com/vtx/alert" {
		t.Fatalf("unexpected sanitized vertex webhook url: %q", got.Upstreams.Vertex[0].Budget.Webhooks[0].URL)
	}
	if got.Tokens[0].Key != RedactedSecret {
		t.Fatalf("expected redacted token key, got %q", got.Tokens[0].Key)
	}
	if got.Tokens[0].Budget.Webhooks[0].URL != "https://hooks.example.com/tok/alert" {
		t.Fatalf("unexpected sanitized token webhook url: %q", got.Tokens[0].Budget.Webhooks[0].URL)
	}

	// Verify libpq key=value DSN sanitization too.
	if clean := sanitizeURLOrDSN("host=pg.internal port=5432 user=admin password='my secret' dbname=gemmux sslmode=require"); strings.Contains(clean, "admin") || strings.Contains(clean, "my secret") || !strings.Contains(clean, "host=pg.internal") || !strings.Contains(clean, "dbname=gemmux") {
		t.Fatalf("unexpected sanitized libpq DSN: %q", clean)
	}

	// Confirm the live snapshot returned by h.cfgMgr.Get() was NOT mutated.
	live := cfgMgr.Get()
	if live.Server.AdminSecret != "super-admin-secret-42" ||
		live.Upstreams.AIStudio[0].Keys[0].APIKey != "AIzaSySecretKeyOne123" ||
		live.Upstreams.Vertex[0].ExpressAPIKey != "vtx-express-secret-88" ||
		!strings.Contains(live.Upstreams.Vertex[0].CredentialsJSON, "BEGIN PRIVATE KEY") ||
		live.Tokens[0].Key != "gm-sk-plaintext-token-999" ||
		live.Storage.PostgresDSN != "postgres://pguser:pgpass99@db.internal:5432/gemmux?sslmode=require&password=leak" {
		t.Fatalf("redactConfig mutated the live config snapshot")
	}
}

func TestAdminPutConfigPreservesSentinelsOmittedSectionsAndPlaceholders(t *testing.T) {
	dir := t.TempDir()
	saFile := filepath.Join(dir, "sa.json")
	if err := os.WriteFile(saFile, []byte(`{"type":"service_account","project_id":"demo","private_key_id":"sa-secret-id"}`), 0o600); err != nil {
		t.Fatalf("write sa file: %v", err)
	}

	t.Setenv("TEST_ADMIN_SEC", "env-admin-secret")
	t.Setenv("TEST_AIS_KEY", "AIza-env-key-1")
	t.Setenv("TEST_VTX_EXP", "vtx-env-express-1")
	t.Setenv("TEST_TOK_KEY", "gm-sk-env-token-1")
	t.Setenv("TEST_PROXY_URL", "http://puser:ppass@proxy.corp:8080")
	t.Setenv("TEST_REDIS_URL", "redis://:rpass@redis.corp:6379/0")
	t.Setenv("TEST_HOOK_URL", "https://hu:hp@hooks.corp/budget")

	cfgPath := filepath.Join(dir, "config.yaml")
	initialYAML := `# Keep this comment
server:
  listen: ":8080"
  admin_secret: "${TEST_ADMIN_SEC}"
  sqlite_path: "./data/gemmux.db"
storage:
  driver: "sqlite"
  redis_url: "${TEST_REDIS_URL}"
  redis_key_prefix: "custom:"
telemetry:
  enabled: true
  service_name: "gemmux-prod"
  otlp_endpoint: "http://127.0.0.1:4318"
files:
  temp_dir: "/var/tmp/gemmux-files"
  retention_hours: 72
live:
  max_session_minutes: 45
  silence_timeout_sec: 120
plugins:
  dir: "/opt/gemmux/plugins"
  timeout_ms: 750
overrides:
  strip_paths:
    - "safetySettings"
upstreams:
  aistudio:
    - id: "ais-1"
      name: "AIStudio Pool"
      enabled: true
      priority: 0
      proxy_url: "${TEST_PROXY_URL}"
      keys:
        - id: "k1"
          api_key: "${TEST_AIS_KEY}"
          enabled: true
      budget:
        daily_usd: 50
        webhooks:
          - url: "${TEST_HOOK_URL}"
            format: "slack"
            thresholds: [80]
  vertex:
    - id: "vtx-1"
      name: "Vertex Prod"
      enabled: true
      priority: 2
      project_id: "demo"
      auth_type: "service_account"
      proxy_url: "${TEST_PROXY_URL}"
      credentials_file: "/etc/secrets/sa.json"
      credentials_json: "file://` + saFile + `"
      express_api_key: "${TEST_VTX_EXP}"
models:
  - id: "gemini-4-neon"
    upstream_model: "gemini-4-neon"
    enabled: true
tokens:
  - id: "tok-1"
    name: "Dev Token"
    key: "${TEST_TOK_KEY}"
    enabled: true
`
	if err := os.WriteFile(cfgPath, []byte(initialYAML), 0o600); err != nil {
		t.Fatalf("write initial config.yaml: %v", err)
	}

	cfgMgr, err := config.LoadOrCreate(cfgPath)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	led, err := ledger.Open(filepath.Join(dir, "gemmux.db"))
	if err != nil {
		t.Fatalf("open ledger: %v", err)
	}
	defer led.Close()

	h := New(cfgMgr, catalog.New(), scheduler.New(), led, proxy.NewPool())

	// Partial payload omitting server.admin_secret, storage, telemetry, files, live,
	// plugins, overrides, and Vertex credential fields, while echoing redacted sentinels
	// and sanitized proxy URLs.
	partialPayload := `{
		"server": {"listen": ":9090", "sqlite_path": "./data/gemmux.db"},
		"upstreams": {
			"aistudio": [{
				"id": "ais-1",
				"name": "AIStudio Pool Updated",
				"enabled": true,
				"priority": 0,
				"proxy_url": "http://proxy.corp:8080",
				"keys": [{"id": "k1", "api_key": "` + RedactedSecret + `", "enabled": true}]
			}],
			"vertex": [{
				"id": "vtx-1",
				"name": "Vertex Prod",
				"enabled": true,
				"priority": 2,
				"project_id": "demo",
				"auth_type": "service_account",
				"proxy_url": "http://proxy.corp:8080"
			}]
		},
		"models": [{"id": "gemini-4-neon", "upstream_model": "gemini-4-neon", "enabled": true}],
		"tokens": [{"id": "tok-1", "name": "Dev Token", "key": "` + RedactedSecret + `", "enabled": true}]
	}`

	putReq := httptest.NewRequest(http.MethodPut, "/api/admin/v1/config", strings.NewReader(partialPayload))
	putReq.Header.Set("X-Admin-Secret", "env-admin-secret")
	putRec := httptest.NewRecorder()
	h.ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT /config failed: %d %s", putRec.Code, putRec.Body.String())
	}

	// Response itself must be redacted.
	for _, secret := range []string{"env-admin-secret", "AIza-env-key-1", "vtx-env-express-1", "gm-sk-env-token-1", "ppass", "rpass", "sa-secret-id", "hu:hp"} {
		if strings.Contains(putRec.Body.String(), secret) {
			t.Fatalf("PUT /config response leaked secret %q: %s", secret, putRec.Body.String())
		}
	}

	// Live config must preserve all secrets, omitted sections, and Vertex credentials.
	live := cfgMgr.Get()
	if live.Server.Listen != ":9090" {
		t.Fatalf("expected listen :9090, got %q", live.Server.Listen)
	}
	if live.Server.AdminSecret != "env-admin-secret" {
		t.Fatalf("admin_secret lost: %q", live.Server.AdminSecret)
	}
	if live.Storage.RedisURL != "redis://:rpass@redis.corp:6379/0" || live.Storage.RedisKeyPrefix != "custom:" {
		t.Fatalf("storage section lost: %+v", live.Storage)
	}
	if !live.Telemetry.Enabled || live.Telemetry.ServiceName != "gemmux-prod" {
		t.Fatalf("telemetry section lost: %+v", live.Telemetry)
	}
	if live.Files.TempDir != "/var/tmp/gemmux-files" || live.Files.RetentionHours != 72 {
		t.Fatalf("files section lost: %+v", live.Files)
	}
	if live.Live.MaxSessionMinutes != 45 || live.Live.SilenceTimeoutSec != 120 {
		t.Fatalf("live section lost: %+v", live.Live)
	}
	if live.Plugins.Dir != "/opt/gemmux/plugins" || live.Plugins.TimeoutMS != 750 {
		t.Fatalf("plugins section lost: %+v", live.Plugins)
	}
	if len(live.Overrides.StripPaths) != 1 || live.Overrides.StripPaths[0] != "safetySettings" {
		t.Fatalf("overrides section lost: %+v", live.Overrides)
	}
	if live.Upstreams.AIStudio[0].ProxyURL != "http://puser:ppass@proxy.corp:8080" {
		t.Fatalf("aistudio proxy_url lost: %q", live.Upstreams.AIStudio[0].ProxyURL)
	}
	if live.Upstreams.AIStudio[0].Keys[0].APIKey != "AIza-env-key-1" {
		t.Fatalf("aistudio api_key lost: %q", live.Upstreams.AIStudio[0].Keys[0].APIKey)
	}
	if len(live.Upstreams.AIStudio[0].Budget.Webhooks) != 1 || live.Upstreams.AIStudio[0].Budget.Webhooks[0].URL != "https://hu:hp@hooks.corp/budget" {
		t.Fatalf("aistudio webhook lost: %+v", live.Upstreams.AIStudio[0].Budget.Webhooks)
	}
	if live.Upstreams.Vertex[0].CredentialsFile != "/etc/secrets/sa.json" ||
		!strings.Contains(live.Upstreams.Vertex[0].CredentialsJSON, "sa-secret-id") ||
		live.Upstreams.Vertex[0].ExpressAPIKey != "vtx-env-express-1" ||
		live.Upstreams.Vertex[0].ProxyURL != "http://puser:ppass@proxy.corp:8080" {
		t.Fatalf("vertex credentials lost: %+v", live.Upstreams.Vertex[0])
	}
	if live.Tokens[0].Key != "gm-sk-env-token-1" {
		t.Fatalf("token key lost: %q", live.Tokens[0].Key)
	}

	// On-disk config.yaml must preserve all ${ENV_VAR} and file:// placeholders and comments.
	onDiskBytes, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read config.yaml: %v", err)
	}
	onDisk := string(onDiskBytes)
	for _, want := range []string{
		"# Keep this comment",
		"${TEST_ADMIN_SEC}",
		"${TEST_REDIS_URL}",
		"${TEST_PROXY_URL}",
		"${TEST_AIS_KEY}",
		"${TEST_HOOK_URL}",
		"file://" + saFile,
		"${TEST_VTX_EXP}",
		"${TEST_TOK_KEY}",
	} {
		if !strings.Contains(onDisk, want) {
			t.Fatalf("expected placeholder/comment %q preserved on disk:\n%s", want, onDisk)
		}
	}

	// Round-trip: GET /config -> PUT /config verbatim must also preserve all credentials.
	getReq := httptest.NewRequest(http.MethodGet, "/api/admin/v1/config", nil)
	getReq.Header.Set("X-Admin-Secret", "env-admin-secret")
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET /config failed: %d", getRec.Code)
	}
	rtReq := httptest.NewRequest(http.MethodPut, "/api/admin/v1/config", bytes.NewReader(getRec.Body.Bytes()))
	rtReq.Header.Set("X-Admin-Secret", "env-admin-secret")
	rtRec := httptest.NewRecorder()
	h.ServeHTTP(rtRec, rtReq)
	if rtRec.Code != http.StatusOK {
		t.Fatalf("round-trip PUT /config failed: %d %s", rtRec.Code, rtRec.Body.String())
	}
	if cfgMgr.Get().Storage.RedisURL != "redis://:rpass@redis.corp:6379/0" ||
		cfgMgr.Get().Upstreams.AIStudio[0].Budget.Webhooks[0].URL != "https://hu:hp@hooks.corp/budget" {
		t.Fatalf("round-trip PUT /config corrupted secret URLs")
	}
}

func TestAdminPutConfigRotatesExplicitSecrets(t *testing.T) {
	dir := t.TempDir()
	cfgMgr, err := config.LoadOrCreate(filepath.Join(dir, "config.yaml"))
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	if err := cfgMgr.Update(func(c *config.Config) error {
		c.Upstreams.AIStudio = []config.AIStudioChannel{
			{
				ID:       "ais-1",
				Name:     "AIS",
				Enabled:  true,
				ProxyURL: "http://old:pass@proxy.local:8080",
				Keys:     []config.AIStudioKey{{ID: "k1", APIKey: "AIza-old", Enabled: true}},
			},
		}
		c.Upstreams.Vertex = []config.VertexChannel{
			{
				ID:            "vtx-1",
				Name:          "VTX",
				Enabled:       true,
				ProjectID:     "p1",
				AuthType:      "express",
				ExpressAPIKey: "vtx-old",
			},
		}
		return nil
	}); err != nil {
		t.Fatalf("seed config: %v", err)
	}

	led, err := ledger.Open(filepath.Join(dir, "gemmux.db"))
	if err != nil {
		t.Fatalf("open ledger: %v", err)
	}
	defer led.Close()

	h := New(cfgMgr, catalog.New(), scheduler.New(), led, proxy.NewPool())

	rotatePayload := `{
		"server": {"admin_secret": "rotated-admin-secret"},
		"upstreams": {
			"aistudio": [{
				"id": "ais-1",
				"proxy_url": "http://newu:newp@proxy2.local:8080",
				"keys": [{"id": "k1", "api_key": "AIza-rotated", "enabled": true}]
			}],
			"vertex": [{
				"id": "vtx-1",
				"express_api_key": "vtx-rotated",
				"credentials_json": "{\"type\":\"service_account\",\"project_id\":\"p2\"}"
			}]
		},
		"tokens": [{
			"id": "default-local",
			"name": "Rotated Token",
			"key": "gm-sk-rotated-999",
			"enabled": true
		}]
	}`

	req := httptest.NewRequest(http.MethodPut, "/api/admin/v1/config", strings.NewReader(rotatePayload))
	req.Header.Set("X-Admin-Secret", "gemmux-change-me")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("rotate PUT /config failed: %d %s", rec.Code, rec.Body.String())
	}

	live := cfgMgr.Get()
	if live.Server.AdminSecret != "rotated-admin-secret" {
		t.Fatalf("expected rotated admin_secret, got %q", live.Server.AdminSecret)
	}
	if live.Upstreams.AIStudio[0].Keys[0].APIKey != "AIza-rotated" {
		t.Fatalf("expected rotated aistudio key, got %q", live.Upstreams.AIStudio[0].Keys[0].APIKey)
	}
	if live.Upstreams.AIStudio[0].ProxyURL != "http://newu:newp@proxy2.local:8080" {
		t.Fatalf("expected rotated proxy_url, got %q", live.Upstreams.AIStudio[0].ProxyURL)
	}
	if live.Upstreams.Vertex[0].ExpressAPIKey != "vtx-rotated" {
		t.Fatalf("expected rotated vertex express_api_key, got %q", live.Upstreams.Vertex[0].ExpressAPIKey)
	}
	if !strings.Contains(live.Upstreams.Vertex[0].CredentialsJSON, `"p2"`) {
		t.Fatalf("expected rotated vertex credentials_json, got %q", live.Upstreams.Vertex[0].CredentialsJSON)
	}
	if live.Tokens[0].Key != "gm-sk-rotated-999" {
		t.Fatalf("expected rotated token key, got %q", live.Tokens[0].Key)
	}

	// Old admin_secret must now be rejected; new admin_secret must be accepted.
	oldAuthRec := httptest.NewRecorder()
	oldAuthReq := httptest.NewRequest(http.MethodGet, "/api/admin/v1/config", nil)
	oldAuthReq.Header.Set("X-Admin-Secret", "gemmux-change-me")
	h.ServeHTTP(oldAuthRec, oldAuthReq)
	if oldAuthRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 with old secret, got %d", oldAuthRec.Code)
	}

	// Reject redacted sentinel for a brand-new token.
	badNewTokReq := httptest.NewRequest(http.MethodPut, "/api/admin/v1/config",
		strings.NewReader(`{"tokens":[{"id":"brand-new","name":"Bad","key":"`+RedactedSecret+`","enabled":true}]}`))
	badNewTokReq.Header.Set("Authorization", "Bearer rotated-admin-secret")
	badNewTokRec := httptest.NewRecorder()
	h.ServeHTTP(badNewTokRec, badNewTokReq)
	if badNewTokRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when setting redacted sentinel on new token, got %d: %s", badNewTokRec.Code, badNewTokRec.Body.String())
	}
}

func TestAdminCreateTokenReturnsPlaintextOnceThenRedacts(t *testing.T) {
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

	createReq := httptest.NewRequest(http.MethodPost, "/api/admin/v1/tokens",
		strings.NewReader(`{"name":"Laptop CLI","budget":{"daily_usd":15}}`))
	createReq.Header.Set("X-Admin-Secret", "gemmux-change-me")
	createRec := httptest.NewRecorder()
	h.ServeHTTP(createRec, createReq)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("POST /tokens failed: %d %s", createRec.Code, createRec.Body.String())
	}
	var created config.ClientToken
	if err := json.Unmarshal(createRec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created token: %v", err)
	}
	if !strings.HasPrefix(created.Key, "gm-sk-") || created.Key == RedactedSecret {
		t.Fatalf("expected full plaintext key on creation, got %q", created.Key)
	}

	// Subsequent GET /config must not return the plaintext key.
	getReq := httptest.NewRequest(http.MethodGet, "/api/admin/v1/config", nil)
	getReq.Header.Set("X-Admin-Secret", "gemmux-change-me")
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET /config failed: %d", getRec.Code)
	}
	if strings.Contains(getRec.Body.String(), created.Key) {
		t.Fatalf("GET /config leaked newly created token key %q", created.Key)
	}
}

func TestAdminDesktopInjectResolvesTokenIDServerSide(t *testing.T) {
	dir := t.TempDir()
	cfgMgr, err := config.LoadOrCreate(filepath.Join(dir, "config.yaml"))
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	if err := cfgMgr.Update(func(c *config.Config) error {
		c.Tokens = []config.ClientToken{
			{ID: "tok-disabled", Name: "Disabled", Key: "gm-sk-disabled", Enabled: false},
			{ID: "tok-workstation", Name: "Workstation", Key: "gm-sk-resolved-secret-777", Enabled: true},
		}
		return nil
	}); err != nil {
		t.Fatalf("update tokens: %v", err)
	}

	led, err := ledger.Open(filepath.Join(dir, "gemmux.db"))
	if err != nil {
		t.Fatalf("open ledger: %v", err)
	}
	defer led.Close()

	homeDir := t.TempDir()
	inj, err := desktop.NewInjector(homeDir)
	if err != nil {
		t.Fatalf("new injector: %v", err)
	}

	h := New(cfgMgr, catalog.New(), scheduler.New(), led, proxy.NewPool())
	h.AttachV03Modules(nil, inj)

	// 1. Inject by token_id without sending plaintext api_key.
	req := httptest.NewRequest(http.MethodPost, "/api/admin/v1/desktop/inject",
		strings.NewReader(`{"tool_id":"claude-code","base_url":"http://127.0.0.1:8080","token_id":"tok-workstation"}`))
	req.Header.Set("X-Admin-Secret", "gemmux-change-me")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("inject by token_id failed: %d %s", rec.Code, rec.Body.String())
	}
	settingsRaw, err := os.ReadFile(filepath.Join(homeDir, ".claude", "settings.json"))
	if err != nil {
		t.Fatalf("read injected settings.json: %v", err)
	}
	if !strings.Contains(string(settingsRaw), "gm-sk-resolved-secret-777") {
		t.Fatalf("expected server-resolved key in claude settings.json, got:\n%s", string(settingsRaw))
	}

	// 2. Disabled token_id must be rejected.
	disReq := httptest.NewRequest(http.MethodPost, "/api/admin/v1/desktop/inject",
		strings.NewReader(`{"tool_id":"claude-code","base_url":"http://127.0.0.1:8080","token_id":"tok-disabled"}`))
	disReq.Header.Set("X-Admin-Secret", "gemmux-change-me")
	disRec := httptest.NewRecorder()
	h.ServeHTTP(disRec, disReq)
	if disRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for disabled token_id, got %d", disRec.Code)
	}

	// 3. Unknown token_id must be rejected.
	missReq := httptest.NewRequest(http.MethodPost, "/api/admin/v1/desktop/inject",
		strings.NewReader(`{"tool_id":"claude-code","base_url":"http://127.0.0.1:8080","token_id":"does-not-exist"}`))
	missReq.Header.Set("X-Admin-Secret", "gemmux-change-me")
	missRec := httptest.NewRecorder()
	h.ServeHTTP(missRec, missReq)
	if missRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unknown token_id, got %d", missRec.Code)
	}
}
