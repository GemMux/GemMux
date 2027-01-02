package admin

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gemmux/gemmux/internal/catalog"
	"github.com/gemmux/gemmux/internal/config"
	"github.com/gemmux/gemmux/internal/desktop"
	"github.com/gemmux/gemmux/internal/ledger"
	"github.com/gemmux/gemmux/internal/scheduler"
	"github.com/gemmux/gemmux/internal/upstream/proxy"
	"github.com/gemmux/gemmux/internal/wasmhost"
)

const testAdminSecret = "test-admin-secret-01"

func setTestAdminSecret(t *testing.T, cfgMgr *config.Manager) {
	t.Helper()
	if err := cfgMgr.Update(func(c *config.Config) error {
		c.Server.AdminSecret = testAdminSecret
		return nil
	}); err != nil {
		t.Fatalf("set test admin secret: %v", err)
	}
}

func TestAdminAuthAndModelUpsert(t *testing.T) {
	dir := t.TempDir()
	cfgMgr, err := config.LoadOrCreate(filepath.Join(dir, "config.yaml"))
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	setTestAdminSecret(t, cfgMgr)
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
	req.Header.Set("X-Admin-Secret", testAdminSecret)
	rec200 := httptest.NewRecorder()
	h.ServeHTTP(rec200, req)
	if rec200.Code != http.StatusOK {
		t.Fatalf("expected 200 with valid secret, got %d: %s", rec200.Code, rec200.Body.String())
	}

	// Upsert a custom alias model and confirm persistence in config.yaml.
	upsertReq := httptest.NewRequest(http.MethodPost, "/api/admin/v1/models/upsert",
		bytes.NewReader([]byte(`{"id":"custom-carbon","upstream_model":"gemini-4-carbon","enabled":true}`)))
	upsertReq.Header.Set("X-Admin-Secret", testAdminSecret)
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
		c.Server.AdminSecret = testAdminSecret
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
	req400.Header.Set("X-Admin-Secret", testAdminSecret)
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
	req502.Header.Set("X-Admin-Secret", testAdminSecret)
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
		c.Server.AdminSecret = testAdminSecret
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
	req.Header.Set("X-Admin-Secret", testAdminSecret)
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
	oldAuthReq.Header.Set("X-Admin-Secret", testAdminSecret)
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
	setTestAdminSecret(t, cfgMgr)
	led, err := ledger.Open(filepath.Join(dir, "gemmux.db"))
	if err != nil {
		t.Fatalf("open ledger: %v", err)
	}
	defer led.Close()

	h := New(cfgMgr, catalog.New(), scheduler.New(), led, proxy.NewPool())

	createReq := httptest.NewRequest(http.MethodPost, "/api/admin/v1/tokens",
		strings.NewReader(`{"name":"Laptop CLI","budget":{"daily_usd":15}}`))
	createReq.Header.Set("X-Admin-Secret", testAdminSecret)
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
	getReq.Header.Set("X-Admin-Secret", testAdminSecret)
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
		c.Server.AdminSecret = testAdminSecret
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

	// 1. Inject by token_id without sending plaintext api_key (direct loopback).
	req := httptest.NewRequest(http.MethodPost, "/api/admin/v1/desktop/inject",
		strings.NewReader(`{"tool_id":"claude-code","base_url":"http://127.0.0.1:8080","token_id":"tok-workstation"}`))
	req.RemoteAddr = "127.0.0.1:51234"
	req.Header.Set("X-Admin-Secret", testAdminSecret)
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
	disReq.RemoteAddr = "127.0.0.1:51234"
	disReq.Header.Set("X-Admin-Secret", testAdminSecret)
	disRec := httptest.NewRecorder()
	h.ServeHTTP(disRec, disReq)
	if disRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for disabled token_id, got %d", disRec.Code)
	}

	// 3. Unknown token_id must be rejected.
	missReq := httptest.NewRequest(http.MethodPost, "/api/admin/v1/desktop/inject",
		strings.NewReader(`{"tool_id":"claude-code","base_url":"http://127.0.0.1:8080","token_id":"does-not-exist"}`))
	missReq.RemoteAddr = "127.0.0.1:51234"
	missReq.Header.Set("X-Admin-Secret", testAdminSecret)
	missRec := httptest.NewRecorder()
	h.ServeHTTP(missRec, missReq)
	if missRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unknown token_id, got %d", missRec.Code)
	}
}

func TestAdminUpstreamsTestAndVertexLiveDiscovery(t *testing.T) {
	// Mock AI Studio endpoint.
	aisSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-goog-api-key") == "AIzaSyLiveValidKey999" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"models":[{"name":"models/gemini-4-neon","displayName":"Gemini 4 Neon"},{"name":"models/gemini-3.8-flash","displayName":"Gemini 3.8 Flash"}]}`))
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"API key invalid: ` + r.Header.Get("x-goog-api-key") + `"}}`))
	}))
	defer aisSrv.Close()

	// Mock Vertex Express endpoint.
	vtxSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("key") == "vtx-live-express-valid" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"models":[]}`))
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"API_KEY_INVALID"}}`))
	}))
	defer vtxSrv.Close()

	dir := t.TempDir()
	cfgMgr, err := config.LoadOrCreate(filepath.Join(dir, "config.yaml"))
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	setTestAdminSecret(t, cfgMgr)
	led, err := ledger.Open(filepath.Join(dir, "gemmux.db"))
	if err != nil {
		t.Fatalf("open ledger: %v", err)
	}
	defer led.Close()

	sched := scheduler.New()
	h := New(cfgMgr, catalog.New(), sched, led, proxy.NewPool())
	h.vertexTrans.SetProbeBaseURLForTesting(vtxSrv.URL)

	// 1. Test unsaved AI Studio channel with placeholder key -> ok=false, clear error, config untouched.
	phReq := httptest.NewRequest(http.MethodPost, "/api/admin/v1/upstreams/test", strings.NewReader(`{
		"backend": "aistudio",
		"aistudio": {
			"id": "ais-new",
			"base_url": "`+aisSrv.URL+`",
			"keys": [{"id": "k1", "api_key": "AIzaSy-REPLACE-ME", "enabled": true}]
		}
	}`))
	phReq.Header.Set("X-Admin-Secret", testAdminSecret)
	phRec := httptest.NewRecorder()
	h.ServeHTTP(phRec, phReq)
	if phRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for probe response, got %d: %s", phRec.Code, phRec.Body.String())
	}
	var phResp upstreamTestResponse
	if err := json.Unmarshal(phRec.Body.Bytes(), &phResp); err != nil {
		t.Fatalf("decode placeholder probe response: %v", err)
	}
	if phResp.OK || phResp.Status != "invalid" || !strings.Contains(phResp.Error, "placeholder") {
		t.Fatalf("unexpected placeholder probe response: %+v", phResp)
	}

	// 2. Test unsaved AI Studio channel with bad key -> ok=false and raw key must NOT leak in response.
	badReq := httptest.NewRequest(http.MethodPost, "/api/admin/v1/upstreams/test", strings.NewReader(`{
		"backend": "aistudio",
		"aistudio": {
			"id": "ais-new",
			"base_url": "`+aisSrv.URL+`",
			"keys": [{"id": "k1", "api_key": "AIzaSySuperSecretBadKey", "enabled": true}]
		}
	}`))
	badReq.Header.Set("X-Admin-Secret", testAdminSecret)
	badRec := httptest.NewRecorder()
	h.ServeHTTP(badRec, badReq)
	if strings.Contains(badRec.Body.String(), "AIzaSySuperSecretBadKey") {
		t.Fatalf("probe error leaked raw API key: %s", badRec.Body.String())
	}

	// 3. Test unsaved AI Studio channel with valid key -> ok=true, model_count=2, config still untouched.
	okReq := httptest.NewRequest(http.MethodPost, "/api/admin/v1/upstreams/test", strings.NewReader(`{
		"backend": "aistudio",
		"aistudio": {
			"id": "ais-primary",
			"base_url": "`+aisSrv.URL+`",
			"keys": [{"id": "ais-primary-k1", "api_key": "AIzaSyLiveValidKey999", "enabled": true}]
		}
	}`))
	okReq.Header.Set("X-Admin-Secret", testAdminSecret)
	okRec := httptest.NewRecorder()
	h.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", okRec.Code, okRec.Body.String())
	}
	var okResp upstreamTestResponse
	if err := json.Unmarshal(okRec.Body.Bytes(), &okResp); err != nil {
		t.Fatalf("decode ok probe response: %v", err)
	}
	if !okResp.OK || okResp.Status != "healthy" || okResp.ModelCount != 2 {
		t.Fatalf("expected healthy probe with 2 models, got %+v", okResp)
	}
	if len(cfgMgr.Get().Upstreams.AIStudio) != 0 {
		t.Fatalf("probe must not modify config.yaml")
	}

	// 4. Save Vertex channels (one broken express, one valid express) and verify handleFetchModels enforces live auth.
	if err := cfgMgr.Update(func(c *config.Config) error {
		c.Upstreams.Vertex = []config.VertexChannel{
			{
				ID:            "vtx-broken",
				Name:          "Broken Vertex",
				Enabled:       true,
				Priority:      2,
				AuthType:      "express",
				ExpressAPIKey: "vtx-bad-secret-key",
			},
			{
				ID:            "vtx-good",
				Name:          "Good Vertex",
				Enabled:       true,
				Priority:      2,
				AuthType:      "express",
				ExpressAPIKey: "vtx-live-express-valid",
			},
		}
		return nil
	}); err != nil {
		t.Fatalf("seed vertex channels: %v", err)
	}

	// Broken Vertex channel MUST fail Discover Vertex Models instead of returning local pricing catalog.
	brokenFetch := httptest.NewRequest(http.MethodPost, "/api/admin/v1/upstreams/fetch-models", strings.NewReader(`{"channel_id":"vtx-broken"}`))
	brokenFetch.Header.Set("X-Admin-Secret", testAdminSecret)
	brokenRec := httptest.NewRecorder()
	h.ServeHTTP(brokenRec, brokenFetch)
	if brokenRec.Code == http.StatusOK {
		t.Fatalf("expected Discover Vertex Models to fail for broken auth, got 200: %s", brokenRec.Body.String())
	}
	if strings.Contains(brokenRec.Body.String(), "vtx-bad-secret-key") {
		t.Fatalf("Discover Vertex Models leaked raw express key: %s", brokenRec.Body.String())
	}

	// Good Vertex channel passes live auth and returns catalog models, transitioning health to healthy.
	goodFetch := httptest.NewRequest(http.MethodPost, "/api/admin/v1/upstreams/fetch-models", strings.NewReader(`{"channel_id":"vtx-good"}`))
	goodFetch.Header.Set("X-Admin-Secret", testAdminSecret)
	goodRec := httptest.NewRecorder()
	h.ServeHTTP(goodRec, goodFetch)
	if goodRec.Code != http.StatusOK {
		t.Fatalf("expected Discover Vertex Models to succeed for valid auth, got %d: %s", goodRec.Code, goodRec.Body.String())
	}
	var fetched struct {
		Models []catalog.UpstreamModelInfo `json:"models"`
	}
	if err := json.Unmarshal(goodRec.Body.Bytes(), &fetched); err != nil || len(fetched.Models) == 0 {
		t.Fatalf("expected non-empty Vertex model catalog, got err=%v count=%d", err, len(fetched.Models))
	}

	snap := sched.HealthSnapshot(cfgMgr.Get())
	states := make(map[string]string, len(snap))
	for _, st := range snap {
		states[st.ChannelID] = st.State
	}
	if states["vtx-broken"] != "invalid" {
		t.Fatalf("expected vtx-broken health state invalid, got %q", states["vtx-broken"])
	}
	if states["vtx-good"] != "healthy" {
		t.Fatalf("expected vtx-good health state healthy, got %q", states["vtx-good"])
	}
}

func TestAdminHealthResetSingleAndBulk(t *testing.T) {
	dir := t.TempDir()
	cfgMgr, err := config.LoadOrCreate(filepath.Join(dir, "config.yaml"))
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	err = cfgMgr.Update(func(c *config.Config) error {
		c.Server.AdminSecret = testAdminSecret
		c.Upstreams.AIStudio = []config.AIStudioChannel{
			{
				ID:      "ais-pool",
				Name:    "AI Studio Pool",
				Enabled: true,
				Keys: []config.AIStudioKey{
					{ID: "k-dead", APIKey: "AIzaSyDeadKey111111", Enabled: true},
					{ID: "k-cool", APIKey: "AIzaSyCoolKey222222", Enabled: true},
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

	sched := scheduler.New()
	cfg := cfgMgr.Get()
	ch := &cfg.Upstreams.AIStudio[0]
	cDead := scheduler.Candidate{BackendFamily: "aistudio", ChannelID: ch.ID, KeyID: "k-dead", AIStudioChannel: ch, AIStudioKey: &ch.Keys[0]}
	cCool := scheduler.Candidate{BackendFamily: "aistudio", ChannelID: ch.ID, KeyID: "k-cool", AIStudioChannel: ch, AIStudioKey: &ch.Keys[1]}

	sched.ReportFailure(cDead, http.StatusForbidden, nil, []byte("permission denied"))
	sched.ReportFailure(cCool, http.StatusTooManyRequests, nil, []byte("rate limit per minute"))

	h := New(cfgMgr, catalog.New(), sched, led, proxy.NewPool())

	// 1. Reset only the cooled-down key via unique_key.
	reqSingle := httptest.NewRequest(http.MethodPost, "/api/admin/v1/health/reset",
		strings.NewReader(`{"unique_key":"aistudio:ais-pool:k-cool"}`))
	reqSingle.Header.Set("X-Admin-Secret", testAdminSecret)
	recSingle := httptest.NewRecorder()
	h.ServeHTTP(recSingle, reqSingle)
	if recSingle.Code != http.StatusOK {
		t.Fatalf("expected 200 on single health reset, got %d: %s", recSingle.Code, recSingle.Body.String())
	}
	var resp struct {
		Health []scheduler.KeyHealthStatus `json:"health"`
	}
	if err := json.Unmarshal(recSingle.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	byKey := make(map[string]scheduler.KeyHealthStatus, len(resp.Health))
	for _, st := range resp.Health {
		byKey[st.UniqueKey] = st
	}
	if byKey[cCool.UniqueKey()].State != "unverified" {
		t.Fatalf("expected k-cool reset to unverified, got %+v", byKey[cCool.UniqueKey()])
	}
	if byKey[cDead.UniqueKey()].State != "dead" {
		t.Fatalf("expected k-dead to remain dead after single reset, got %+v", byKey[cDead.UniqueKey()])
	}

	// 2. Put k-cool back in rpm_cooldown, then reset all dead keys with empty body.
	sched.ReportFailure(cCool, http.StatusTooManyRequests, nil, []byte("rate limit per minute"))
	reqBulk := httptest.NewRequest(http.MethodPost, "/api/admin/v1/health/reset", nil)
	reqBulk.Header.Set("X-Admin-Secret", testAdminSecret)
	recBulk := httptest.NewRecorder()
	h.ServeHTTP(recBulk, reqBulk)
	if recBulk.Code != http.StatusOK {
		t.Fatalf("expected 200 on bulk health reset, got %d: %s", recBulk.Code, recBulk.Body.String())
	}
	resp.Health = nil
	if err := json.Unmarshal(recBulk.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode bulk response: %v", err)
	}
	for _, st := range resp.Health {
		byKey[st.UniqueKey] = st
	}
	if byKey[cDead.UniqueKey()].State != "unverified" {
		t.Fatalf("expected k-dead cleared by bulk reset, got %+v", byKey[cDead.UniqueKey()])
	}
	if byKey[cCool.UniqueKey()].State != "rpm_cooldown" {
		t.Fatalf("expected k-cool rpm_cooldown untouched by bulk dead reset, got %+v", byKey[cCool.UniqueKey()])
	}
}

func TestAdminUsageFiltersAndPagination(t *testing.T) {
	dir := t.TempDir()
	cfgMgr, err := config.LoadOrCreate(filepath.Join(dir, "config.yaml"))
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	setTestAdminSecret(t, cfgMgr)
	led, err := ledger.Open(filepath.Join(dir, "gemmux.db"))
	if err != nil {
		t.Fatalf("open ledger: %v", err)
	}
	defer led.Close()

	seed := []ledger.UsageLogEntry{
		{RequestID: "req_1001", TokenID: "tok-a", ChannelID: "vtx-1", BackendFamily: "vertex", Model: "gemini-2.5-pro", StatusCode: 200, CostMicroUSD: 1000},
		{RequestID: "req_1002", TokenID: "tok-b", ChannelID: "ais-1", BackendFamily: "aistudio", Model: "gemini-2.5-flash", StatusCode: 429, CostMicroUSD: 0},
		{RequestID: "req_1003", TokenID: "tok-a", ChannelID: "vtx-1", BackendFamily: "vertex", Model: "gemini-2.5-pro", StatusCode: 200, CostMicroUSD: 2000},
	}
	for _, e := range seed {
		ls, err := led.Reserve(e.TokenID, e.ChannelID, 0, false, config.BudgetConfig{}, config.BudgetConfig{})
		if err != nil {
			t.Fatalf("reserve: %v", err)
		}
		ls.Settle(e)
	}

	h := New(cfgMgr, catalog.New(), scheduler.New(), led, proxy.NewPool())

	// Filter by token_id, channel_id, model, status_code, limit=1 -> returns newest match + next_before_id.
	req := httptest.NewRequest(http.MethodGet,
		"/api/admin/v1/usage?token_id=tok-a&channel_id=vtx-1&model=gemini-2.5-pro&status_code=200&limit=1", nil)
	req.Header.Set("X-Admin-Secret", testAdminSecret)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var page1 struct {
		Logs         []ledger.UsageLogEntry `json:"logs"`
		NextBeforeID int64                  `json:"next_before_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page1); err != nil {
		t.Fatalf("decode page1: %v", err)
	}
	if len(page1.Logs) != 1 || page1.Logs[0].RequestID != "req_1003" || page1.NextBeforeID != page1.Logs[0].ID {
		t.Fatalf("unexpected page1: %+v", page1)
	}

	// Follow next_before_id cursor to page 2 -> returns req_1001 and omits next_before_id.
	req2 := httptest.NewRequest(http.MethodGet,
		"/api/admin/v1/usage?token_id=tok-a&channel_id=vtx-1&model=gemini-2.5-pro&status_code=200&limit=1&before_id="+strings.TrimSpace(strconv.FormatInt(page1.NextBeforeID, 10)), nil)
	req2.Header.Set("X-Admin-Secret", testAdminSecret)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200 on page2, got %d: %s", rec2.Code, rec2.Body.String())
	}
	var page2 struct {
		Logs         []ledger.UsageLogEntry `json:"logs"`
		NextBeforeID int64                  `json:"next_before_id"`
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &page2); err != nil {
		t.Fatalf("decode page2: %v", err)
	}
	if len(page2.Logs) != 1 || page2.Logs[0].RequestID != "req_1001" || page2.NextBeforeID != 0 {
		t.Fatalf("unexpected page2: %+v", page2)
	}

	// Invalid status_code returns 400.
	reqBad := httptest.NewRequest(http.MethodGet, "/api/admin/v1/usage?status_code=notanumber", nil)
	reqBad.Header.Set("X-Admin-Secret", testAdminSecret)
	recBad := httptest.NewRecorder()
	h.ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid status_code, got %d", recBad.Code)
	}
}

func TestAdminModelUpsertPreservesOmittedOverridesAndClearsExplicitNulls(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	cfgMgr, err := config.LoadOrCreate(cfgPath)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	deposit := 0.75
	interactions := true
	openaiCompat := false
	err = cfgMgr.Update(func(c *config.Config) error {
		c.Server.AdminSecret = testAdminSecret
		c.Models = []config.ModelConfig{
			{
				ID:                   "gemini-2.5-pro",
				UpstreamModel:        "gemini-2.5-pro-preview",
				Enabled:              false,
				Backends:             []string{"aistudio"},
				DepositUSD:           &deposit,
				SupportsInteractions: &interactions,
				SupportsOpenAICompat: &openaiCompat,
				Pricing: &config.PricingOverride{
					InputPer1M:  2.5,
					OutputPer1M: 12.5,
				},
			},
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seed config: %v", err)
	}
	led, err := ledger.Open(filepath.Join(dir, "gemmux.db"))
	if err != nil {
		t.Fatalf("open ledger: %v", err)
	}
	defer led.Close()

	h := New(cfgMgr, catalog.New(), scheduler.New(), led, proxy.NewPool())

	// 1. Re-enable with minimal payload (case-insensitive ID) -> must preserve all omitted overrides.
	req := httptest.NewRequest(http.MethodPost, "/api/admin/v1/models/upsert",
		bytes.NewReader([]byte(`{"id":"GEMINI-2.5-PRO","upstream_model":"gemini-2.5-pro","enabled":true}`)))
	req.Header.Set("X-Admin-Secret", testAdminSecret)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var parsed struct {
		Models []config.ModelConfig `json:"models"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &parsed); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(parsed.Models) != 1 {
		t.Fatalf("expected 1 model, got %d", len(parsed.Models))
	}
	got := parsed.Models[0]
	if got.ID != "gemini-2.5-pro" || got.UpstreamModel != "gemini-2.5-pro" || !got.Enabled {
		t.Fatalf("unexpected core fields: %+v", got)
	}
	if len(got.Backends) != 1 || got.Backends[0] != "aistudio" {
		t.Fatalf("expected backends preserved as [aistudio], got %v", got.Backends)
	}
	if got.DepositUSD == nil || *got.DepositUSD != 0.75 {
		t.Fatalf("expected deposit_usd preserved as 0.75, got %v", got.DepositUSD)
	}
	if got.SupportsInteractions == nil || !*got.SupportsInteractions {
		t.Fatalf("expected supports_interactions preserved as true, got %v", got.SupportsInteractions)
	}
	if got.SupportsOpenAICompat == nil || *got.SupportsOpenAICompat {
		t.Fatalf("expected supports_openai_compat preserved as false, got %v", got.SupportsOpenAICompat)
	}
	if got.Pricing == nil || got.Pricing.InputPer1M != 2.5 || got.Pricing.OutputPer1M != 12.5 {
		t.Fatalf("expected pricing override preserved, got %+v", got.Pricing)
	}

	// 2. Explicitly clear backends ([]) and deposit_usd (null) while leaving pricing & capability flags omitted.
	reqClear := httptest.NewRequest(http.MethodPost, "/api/admin/v1/models/upsert",
		bytes.NewReader([]byte(`{"id":"gemini-2.5-pro","backends":[],"deposit_usd":null}`)))
	reqClear.Header.Set("X-Admin-Secret", testAdminSecret)
	recClear := httptest.NewRecorder()
	h.ServeHTTP(recClear, reqClear)
	if recClear.Code != http.StatusOK {
		t.Fatalf("expected 200 on clear, got %d: %s", recClear.Code, recClear.Body.String())
	}
	var parsedClear struct {
		Models []config.ModelConfig `json:"models"`
	}
	if err := json.Unmarshal(recClear.Body.Bytes(), &parsedClear); err != nil {
		t.Fatalf("decode clear response: %v", err)
	}
	got = parsedClear.Models[0]
	if len(got.Backends) != 0 {
		t.Fatalf("expected backends cleared, got %v", got.Backends)
	}
	if got.DepositUSD != nil {
		t.Fatalf("expected deposit_usd cleared to nil, got %v", *got.DepositUSD)
	}
	if !got.Enabled || got.UpstreamModel != "gemini-2.5-pro" {
		t.Fatalf("expected omitted enabled & upstream_model preserved, got %+v", got)
	}
	if got.SupportsInteractions == nil || !*got.SupportsInteractions || got.Pricing == nil || got.Pricing.InputPer1M != 2.5 {
		t.Fatalf("expected omitted capability & pricing overrides preserved, got %+v", got)
	}

	// 3. Negative deposit_usd returns HTTP 400.
	reqNeg := httptest.NewRequest(http.MethodPost, "/api/admin/v1/models/upsert",
		bytes.NewReader([]byte(`{"id":"gemini-2.5-pro","deposit_usd":-1}`)))
	reqNeg.Header.Set("X-Admin-Secret", testAdminSecret)
	recNeg := httptest.NewRecorder()
	h.ServeHTTP(recNeg, reqNeg)
	if recNeg.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for negative deposit_usd, got %d", recNeg.Code)
	}
}

func TestAdminDeleteModel(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	cfgMgr, err := config.LoadOrCreate(cfgPath)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	err = cfgMgr.Update(func(c *config.Config) error {
		c.Server.AdminSecret = testAdminSecret
		c.Models = []config.ModelConfig{
			{ID: "gemini-2.5-pro", UpstreamModel: "gemini-2.5-pro", Enabled: true},
			{ID: "prod-fast", UpstreamModel: "gemini-2.5-flash-lite", Enabled: false},
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seed config: %v", err)
	}
	led, err := ledger.Open(filepath.Join(dir, "gemmux.db"))
	if err != nil {
		t.Fatalf("open ledger: %v", err)
	}
	defer led.Close()

	h := New(cfgMgr, catalog.New(), scheduler.New(), led, proxy.NewPool())

	// 1. Delete unknown model -> HTTP 404.
	req404 := httptest.NewRequest(http.MethodDelete, "/api/admin/v1/models/does-not-exist", nil)
	req404.Header.Set("X-Admin-Secret", testAdminSecret)
	rec404 := httptest.NewRecorder()
	h.ServeHTTP(rec404, req404)
	if rec404.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown model, got %d: %s", rec404.Code, rec404.Body.String())
	}

	// 2. Delete existing model case-insensitively -> HTTP 200 with remaining models persisted.
	reqDel := httptest.NewRequest(http.MethodDelete, "/api/admin/v1/models/PROD-FAST", nil)
	reqDel.Header.Set("X-Admin-Secret", testAdminSecret)
	recDel := httptest.NewRecorder()
	h.ServeHTTP(recDel, reqDel)
	if recDel.Code != http.StatusOK {
		t.Fatalf("expected 200 on delete, got %d: %s", recDel.Code, recDel.Body.String())
	}

	var parsed struct {
		Models []config.ModelConfig `json:"models"`
	}
	if err := json.Unmarshal(recDel.Body.Bytes(), &parsed); err != nil {
		t.Fatalf("decode delete response: %v", err)
	}
	if len(parsed.Models) != 1 || parsed.Models[0].ID != "gemini-2.5-pro" {
		t.Fatalf("expected only gemini-2.5-pro remaining, got %+v", parsed.Models)
	}

	// Confirm persisted to disk.
	reloaded, err := config.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("reload config from disk: %v", err)
	}
	if len(reloaded.Models) != 1 || reloaded.Models[0].ID != "gemini-2.5-pro" {
		t.Fatalf("expected deletion persisted to disk, got %+v", reloaded.Models)
	}
}

func TestAdminPluginsUnifiedStatusAndRegistrySync(t *testing.T) {
	dir := t.TempDir()
	wasmSrc := filepath.Join(dir, "dlp-mask-src.wasm")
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

	var regSrv *httptest.Server
	regSrv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/index.json":
			_ = json.NewEncoder(w).Encode(wasmhost.RegistryIndex{
				SchemaVersion: 1,
				GeneratedAt:   "2026-12-28T00:00:00Z",
				Plugins: []wasmhost.RegistryPluginEntry{
					{
						ID:           "dlp-mask",
						Name:         "DLP Mask",
						Version:      "1.0.0",
						Description:  "Mask PII",
						Hooks:        []string{"request_json"},
						AllowHTTP:    true,
						AllowedHosts: []string{"hooks.slack.com", "events.pagerduty.com"},
						WASMURL:      regSrv.URL + "/dlp-mask.wasm",
						SHA256:       validSHA,
						SizeBytes:    int64(len(wasmBytes)),
					},
				},
			})
		case "/dlp-mask.wasm":
			_, _ = w.Write(wasmBytes)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer regSrv.Close()

	cfgMgr, err := config.LoadOrCreate(filepath.Join(dir, "config.yaml"))
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	defer cfgMgr.Close()
	if err := cfgMgr.Update(func(c *config.Config) error {
		c.Server.AdminSecret = testAdminSecret
		c.Plugins.Dir = filepath.Join(dir, "plugins")
		c.Plugins.RegistryURL = regSrv.URL + "/index.json"
		return nil
	}); err != nil {
		t.Fatalf("update config: %v", err)
	}

	led, err := ledger.Open(filepath.Join(dir, "gemmux.db"))
	if err != nil {
		t.Fatalf("open ledger: %v", err)
	}
	defer led.Close()

	wm, err := wasmhost.New(context.Background(), cfgMgr)
	if err != nil {
		t.Fatalf("wasmhost.New: %v", err)
	}
	defer wm.Close(context.Background())
	wm.SetRegistryClientFactory(func(time.Duration) *http.Client { return regSrv.Client() })

	h := New(cfgMgr, catalog.New(), scheduler.New(), led, proxy.NewPool())
	h.AttachV03Modules(wm, nil)

	doReq := func(method, path string, body []byte) *httptest.ResponseRecorder {
		var rdr *bytes.Reader
		if body != nil {
			rdr = bytes.NewReader(body)
		} else {
			rdr = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, path, rdr)
		req.Header.Set("X-Admin-Secret", testAdminSecret)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// 1. Before registry fetch, GET /api/admin/v1/plugins omits registry_plugins.
	recBefore := doReq(http.MethodGet, "/api/admin/v1/plugins", nil)
	if recBefore.Code != http.StatusOK {
		t.Fatalf("GET /plugins: %d %s", recBefore.Code, recBefore.Body.String())
	}
	var rawBefore map[string]json.RawMessage
	if err := json.Unmarshal(recBefore.Body.Bytes(), &rawBefore); err != nil {
		t.Fatalf("decode before: %v", err)
	}
	if _, hasReg := rawBefore["registry_plugins"]; hasReg {
		t.Fatalf("expected registry_plugins omitted before first fetch")
	}

	// 2. Fetch registry index to warm cache.
	recReg := doReq(http.MethodGet, "/api/admin/v1/plugins/registry", nil)
	if recReg.Code != http.StatusOK {
		t.Fatalf("GET /plugins/registry: %d %s", recReg.Code, recReg.Body.String())
	}

	// 3. Install with restricted host subset returns unified plugins + registry_plugins (installed=true).
	installBody, _ := json.Marshal(wasmhost.InstallRequest{
		ID:           "dlp-mask",
		Name:         "DLP Mask",
		WASMURL:      regSrv.URL + "/dlp-mask.wasm",
		SHA256:       validSHA,
		Hooks:        []string{"request_json"},
		AllowHTTP:    true,
		AllowedHosts: []string{"hooks.slack.com"},
	})
	recInstall := doReq(http.MethodPost, "/api/admin/v1/plugins/install", installBody)
	if recInstall.Code != http.StatusOK {
		t.Fatalf("POST /plugins/install: %d %s", recInstall.Code, recInstall.Body.String())
	}
	var installResp struct {
		Plugins         []wasmhost.PluginStatus        `json:"plugins"`
		RegistryPlugins []wasmhost.RegistryPluginEntry `json:"registry_plugins"`
	}
	if err := json.Unmarshal(recInstall.Body.Bytes(), &installResp); err != nil {
		t.Fatalf("decode install resp: %v", err)
	}
	if len(installResp.Plugins) != 1 || len(installResp.Plugins[0].AllowedHosts) != 1 || installResp.Plugins[0].AllowedHosts[0] != "hooks.slack.com" {
		t.Fatalf("unexpected installed plugins: %+v", installResp.Plugins)
	}
	if len(installResp.RegistryPlugins) != 1 || !installResp.RegistryPlugins[0].Installed {
		t.Fatalf("expected registry_plugins[0].installed=true on install, got %+v", installResp.RegistryPlugins)
	}

	// 4. Toggle and reload also include synchronized registry_plugins.
	recToggle := doReq(http.MethodPost, "/api/admin/v1/plugins/toggle", []byte(`{"name":"dlp-mask","enabled":false}`))
	if recToggle.Code != http.StatusOK {
		t.Fatalf("POST /plugins/toggle: %d %s", recToggle.Code, recToggle.Body.String())
	}
	var toggleResp struct {
		Plugins         []wasmhost.PluginStatus        `json:"plugins"`
		RegistryPlugins []wasmhost.RegistryPluginEntry `json:"registry_plugins"`
	}
	_ = json.Unmarshal(recToggle.Body.Bytes(), &toggleResp)
	if len(toggleResp.Plugins) != 1 || toggleResp.Plugins[0].Enabled || len(toggleResp.RegistryPlugins) != 1 || !toggleResp.RegistryPlugins[0].Installed {
		t.Fatalf("unexpected toggle response: %+v", toggleResp)
	}

	recReload := doReq(http.MethodPost, "/api/admin/v1/plugins/reload", nil)
	if recReload.Code != http.StatusOK {
		t.Fatalf("POST /plugins/reload: %d %s", recReload.Code, recReload.Body.String())
	}

	// 5. Delete immediately returns plugins=[] and registry_plugins[0].installed=false.
	recDel := doReq(http.MethodDelete, "/api/admin/v1/plugins/dlp-mask", nil)
	if recDel.Code != http.StatusOK {
		t.Fatalf("DELETE /plugins/dlp-mask: %d %s", recDel.Code, recDel.Body.String())
	}
	var delResp struct {
		Plugins         []wasmhost.PluginStatus        `json:"plugins"`
		RegistryPlugins []wasmhost.RegistryPluginEntry `json:"registry_plugins"`
	}
	if err := json.Unmarshal(recDel.Body.Bytes(), &delResp); err != nil {
		t.Fatalf("decode delete resp: %v", err)
	}
	if len(delResp.Plugins) != 0 {
		t.Fatalf("expected 0 plugins after delete, got %+v", delResp.Plugins)
	}
	if len(delResp.RegistryPlugins) != 1 || delResp.RegistryPlugins[0].Installed {
		t.Fatalf("expected registry_plugins[0].installed=false after delete, got %+v", delResp.RegistryPlugins)
	}
}
