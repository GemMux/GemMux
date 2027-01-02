// Package config manages GemMux's declarative config.yaml lifecycle including
// lock-free atomic reads, fsnotify live reloading, and crash-safe atomic saves
// triggered from the Admin API / WebUI.
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fsnotify/fsnotify"
	"gopkg.in/yaml.v3"
)

// Config is the root configuration persisted in config.yaml.
type Config struct {
	Server    ServerConfig    `yaml:"server" json:"server"`
	Storage   StorageConfig   `yaml:"storage,omitempty" json:"storage,omitempty"`
	Telemetry TelemetryConfig `yaml:"telemetry,omitempty" json:"telemetry,omitempty"`
	Files     FilesConfig     `yaml:"files,omitempty" json:"files,omitempty"`
	Live      LiveConfig      `yaml:"live,omitempty" json:"live,omitempty"`
	Plugins   PluginsConfig   `yaml:"plugins,omitempty" json:"plugins,omitempty"`
	Upstreams UpstreamsConfig `yaml:"upstreams" json:"upstreams"`
	Models    []ModelConfig   `yaml:"models" json:"models"`
	Tokens    []ClientToken   `yaml:"tokens" json:"tokens"`
	Overrides OverrideRules   `yaml:"overrides,omitempty" json:"overrides,omitempty"`
}

// StorageConfig selects between zero-dep local SQLite WAL (default) and
// multi-replica PostgreSQL + Redis distributed ledger/deposit drivers.
type StorageConfig struct {
	Driver           string `yaml:"driver,omitempty" json:"driver,omitempty"`                         // sqlite (default) | postgres
	PostgresDSN      string `yaml:"postgres_dsn,omitempty" json:"postgres_dsn,omitempty"`             // required when driver=postgres
	RedisURL         string `yaml:"redis_url,omitempty" json:"redis_url,omitempty"`                   // optional Redis Lua atomic deposit gate
	RedisKeyPrefix   string `yaml:"redis_key_prefix,omitempty" json:"redis_key_prefix,omitempty"`     // default: gemmux:
	RedisLeaseTTLSec int    `yaml:"redis_lease_ttl_sec,omitempty" json:"redis_lease_ttl_sec,omitempty"` // default: 900 (15m auto-heal)
}

// TelemetryConfig controls OpenTelemetry metrics/tracing and Prometheus exposition.
type TelemetryConfig struct {
	Enabled           bool    `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	ServiceName       string  `yaml:"service_name,omitempty" json:"service_name,omitempty"`             // default: gemmux
	OTLPEndpoint      string  `yaml:"otlp_endpoint,omitempty" json:"otlp_endpoint,omitempty"`           // e.g. http://127.0.0.1:4318
	Insecure          bool    `yaml:"insecure,omitempty" json:"insecure,omitempty"`                     // use HTTP instead of HTTPS for OTLP
	SampleRatio       float64 `yaml:"sample_ratio,omitempty" json:"sample_ratio,omitempty"`             // default: 1.0
	PrometheusEnabled *bool   `yaml:"prometheus_enabled,omitempty" json:"prometheus_enabled,omitempty"` // default: true when enabled
	PrometheusPath    string  `yaml:"prometheus_path,omitempty" json:"prometheus_path,omitempty"`       // default: /metrics
}

// PluginsConfig controls Track B wazero WASM hot-load plugins.
type PluginsConfig struct {
	Dir            string            `yaml:"dir,omitempty" json:"dir,omitempty"`                           // default: ./plugins
	RegistryURL    string            `yaml:"registry_url,omitempty" json:"registry_url,omitempty"`         // default: GemMux/gemmux-plugins index.json
	TimeoutMS      int               `yaml:"timeout_ms,omitempty" json:"timeout_ms,omitempty"`             // default: 500
	MaxMemoryPages uint32            `yaml:"max_memory_pages,omitempty" json:"max_memory_pages,omitempty"` // default: 256 (16 MiB)
	Entries        []WASMPluginEntry `yaml:"entries,omitempty" json:"entries,omitempty"`
}

// WASMPluginEntry configures a hot-loaded .wasm plugin's permissions and settings.
type WASMPluginEntry struct {
	Name         string         `yaml:"name" json:"name"`
	File         string         `yaml:"file" json:"file"`
	Enabled      bool           `yaml:"enabled" json:"enabled"`
	SHA256       string         `yaml:"sha256,omitempty" json:"sha256,omitempty"`
	Hooks        []string       `yaml:"hooks,omitempty" json:"hooks,omitempty"` // request_json | sse_text | usage_settled
	AllowHTTP    bool           `yaml:"allow_http,omitempty" json:"allow_http,omitempty"`
	AllowedHosts []string       `yaml:"allowed_hosts,omitempty" json:"allowed_hosts,omitempty"`
	Config       map[string]any `yaml:"config,omitempty" json:"config,omitempty"`
}

// FilesConfig controls local Store-and-Forward staging, security caps, and GCS GC.
type FilesConfig struct {
	TempDir            string `yaml:"temp_dir,omitempty" json:"temp_dir,omitempty"`                         // default: ./data/files
	MaxLocalBytes      int64  `yaml:"max_local_bytes,omitempty" json:"max_local_bytes,omitempty"`           // default: 20 GiB
	MaxFileBytes       int64  `yaml:"max_file_bytes,omitempty" json:"max_file_bytes,omitempty"`             // default: 2 GiB
	MaxPDFBytes        int64  `yaml:"max_pdf_bytes,omitempty" json:"max_pdf_bytes,omitempty"`               // default: 50 MiB
	GCSMaxActiveBytes  int64  `yaml:"gcs_max_active_bytes,omitempty" json:"gcs_max_active_bytes,omitempty"` // default: 50 GiB
	RetentionHours     int    `yaml:"retention_hours,omitempty" json:"retention_hours,omitempty"`           // default: 48
	UploadIdleMin             int    `yaml:"upload_idle_min,omitempty" json:"upload_idle_min,omitempty"`                           // default: 30
	GCSPrefix                 string `yaml:"gcs_prefix,omitempty" json:"gcs_prefix,omitempty"`                                     // default: gemmux-tmp/
	MaxResumableSessions      int    `yaml:"max_resumable_sessions,omitempty" json:"max_resumable_sessions,omitempty"`             // default: 64
	MaxTokenResumableSessions int    `yaml:"max_token_resumable_sessions,omitempty" json:"max_token_resumable_sessions,omitempty"` // default: 8
}

// LiveConfig controls bidirectional Live Interactions / Bidi WS & WebRTC governance.
type LiveConfig struct {
	MaxSessionMinutes       int      `yaml:"max_session_minutes,omitempty" json:"max_session_minutes,omitempty"`               // default: 30
	SilenceTimeoutSec       int      `yaml:"silence_timeout_sec,omitempty" json:"silence_timeout_sec,omitempty"`               // default: 90
	BillingPulseSec         int      `yaml:"billing_pulse_sec,omitempty" json:"billing_pulse_sec,omitempty"`                   // default: 15
	AllowWebRTCDirect       *bool    `yaml:"allow_webrtc_direct,omitempty" json:"allow_webrtc_direct,omitempty"`               // default: true on non-proxied channels
	AllowedOrigins          []string `yaml:"allowed_origins,omitempty" json:"allowed_origins,omitempty"`                       // optional WebSocket Origin allowlist
	MaxActiveSessions       int      `yaml:"max_active_sessions,omitempty" json:"max_active_sessions,omitempty"`               // default: 64
	MaxTokenSessions        int      `yaml:"max_token_sessions,omitempty" json:"max_token_sessions,omitempty"`                 // default: 8
	MaxDownstreamFrameBytes int64    `yaml:"max_downstream_frame_bytes,omitempty" json:"max_downstream_frame_bytes,omitempty"` // default: 16 MiB
	MaxUpstreamFrameBytes   int64    `yaml:"max_upstream_frame_bytes,omitempty" json:"max_upstream_frame_bytes,omitempty"`     // default: 32 MiB
}

// ServerConfig holds gateway listener, admin auth, and storage settings.
type ServerConfig struct {
	Listen                 string `yaml:"listen" json:"listen"`
	AdminSecret            string `yaml:"admin_secret" json:"admin_secret"`
	SQLitePath             string `yaml:"sqlite_path" json:"sqlite_path"`
	PriceSyncURL           string `yaml:"price_sync_url,omitempty" json:"price_sync_url,omitempty"`
	PriceSyncIntervalHours int    `yaml:"price_sync_interval_hours,omitempty" json:"price_sync_interval_hours,omitempty"`
	RequestMaxBytes        int64  `yaml:"request_max_bytes,omitempty" json:"request_max_bytes,omitempty"`
	DecisionsMaxBytes      int64  `yaml:"decisions_max_bytes,omitempty" json:"decisions_max_bytes,omitempty"` // default: 110 MiB for /v1beta/decisions
	PublicBaseURL          string `yaml:"public_base_url,omitempty" json:"public_base_url,omitempty"`
	TrustProxyHeaders      bool   `yaml:"trust_proxy_headers,omitempty" json:"trust_proxy_headers,omitempty"`
}

// UpstreamsConfig groups official Google AI Studio and Vertex AI channels.
type UpstreamsConfig struct {
	AIStudio []AIStudioChannel `yaml:"aistudio" json:"aistudio"`
	Vertex   []VertexChannel   `yaml:"vertex" json:"vertex"`
}

// AIStudioChannel configures a Google AI Studio API key pool.
// Supports both custom base_url (for reverse proxies in restricted networks)
// and SOCKS5/HTTP(S) proxy_url.
type AIStudioChannel struct {
	ID                  string        `yaml:"id" json:"id"`
	Name                string        `yaml:"name" json:"name"`
	Enabled             bool          `yaml:"enabled" json:"enabled"`
	Priority            int           `yaml:"priority" json:"priority"` // Lower = preferred (0=Free, 1=Paid)
	Weight              int           `yaml:"weight" json:"weight"`
	AllowUnlistedModels bool          `yaml:"allow_unlisted_models,omitempty" json:"allow_unlisted_models,omitempty"` // Optional Day-0 pass-through on AI Studio free/dev pools
	BaseURL             string        `yaml:"base_url,omitempty" json:"base_url,omitempty"`
	ProxyURL            string        `yaml:"proxy_url,omitempty" json:"proxy_url,omitempty"`
	Keys                []AIStudioKey `yaml:"keys" json:"keys"`
	Models              []string      `yaml:"models,omitempty" json:"models,omitempty"`
	Budget              BudgetConfig  `yaml:"budget,omitempty" json:"budget,omitempty"`
	Overrides           OverrideRules `yaml:"overrides,omitempty" json:"overrides,omitempty"`
}

// AIStudioKey represents one API key inside an AI Studio channel pool.
type AIStudioKey struct {
	ID        string `yaml:"id" json:"id"`
	APIKey    string `yaml:"api_key" json:"api_key"`
	ProjectID string `yaml:"project_id,omitempty" json:"project_id,omitempty"`
	Tier      string `yaml:"tier,omitempty" json:"tier,omitempty"` // free | paid
	Enabled   bool   `yaml:"enabled" json:"enabled"`
}

// VertexChannel configures a Google Cloud Vertex AI upstream.
// Intentionally does NOT allow base_url overrides (uses official regional googleapis.com endpoints)
// and supports unified SOCKS5/HTTP(S) proxy_url for inference, OAuth2 token exchange, and GCS.
type VertexChannel struct {
	ID              string            `yaml:"id" json:"id"`
	Name            string            `yaml:"name" json:"name"`
	Enabled         bool              `yaml:"enabled" json:"enabled"`
	Priority        int               `yaml:"priority" json:"priority"` // Typically >= 2
	Weight          int               `yaml:"weight" json:"weight"`
	ProjectID       string            `yaml:"project_id" json:"project_id"`
	DefaultLocation string            `yaml:"default_location,omitempty" json:"default_location,omitempty"` // default: global
	GCSBucket       string            `yaml:"gcs_bucket,omitempty" json:"gcs_bucket,omitempty"`
	GCSBuckets      map[string]string `yaml:"gcs_buckets,omitempty" json:"gcs_buckets,omitempty"` // Multi-region buckets: global/us/eu -> bucket
	ProxyURL        string            `yaml:"proxy_url,omitempty" json:"proxy_url,omitempty"`
	AuthType        string            `yaml:"auth_type" json:"auth_type"` // service_account | adc | express
	CredentialsFile string            `yaml:"credentials_file,omitempty" json:"credentials_file,omitempty"`
	CredentialsJSON string            `yaml:"credentials_json,omitempty" json:"credentials_json,omitempty"`
	ExpressAPIKey   string            `yaml:"express_api_key,omitempty" json:"express_api_key,omitempty"`
	Models          []string          `yaml:"models,omitempty" json:"models,omitempty"`
	Budget          BudgetConfig      `yaml:"budget,omitempty" json:"budget,omitempty"`
	Overrides       OverrideRules     `yaml:"overrides,omitempty" json:"overrides,omitempty"`
}

// BucketForLocation resolves the matching multi-region GCS bucket (us/eu/global)
// with fallback to the legacy single gcs_bucket field.
func (v VertexChannel) BucketForLocation(loc string) string {
	norm := strings.ToLower(strings.TrimSpace(loc))
	if len(v.GCSBuckets) > 0 {
		if b := strings.TrimSpace(v.GCSBuckets[norm]); b != "" {
			return b
		}
		if strings.HasPrefix(norm, "us") {
			if b := strings.TrimSpace(v.GCSBuckets["us"]); b != "" {
				return b
			}
		}
		if strings.HasPrefix(norm, "europe") || strings.HasPrefix(norm, "eu") {
			if b := strings.TrimSpace(v.GCSBuckets["eu"]); b != "" {
				return b
			}
		}
		if b := strings.TrimSpace(v.GCSBuckets["global"]); b != "" {
			return b
		}
	}
	return strings.TrimSpace(v.GCSBucket)
}

// BudgetConfig defines hard spend caps, concurrency caps, and alert webhooks.
type BudgetConfig struct {
	DailyUSD         float64         `yaml:"daily_usd,omitempty" json:"daily_usd,omitempty"`
	MonthlyUSD       float64         `yaml:"monthly_usd,omitempty" json:"monthly_usd,omitempty"`
	TotalUSD         float64         `yaml:"total_usd,omitempty" json:"total_usd,omitempty"`
	MaxConcurrency   int64           `yaml:"max_concurrency,omitempty" json:"max_concurrency,omitempty"`
	MaxBGConcurrency int64           `yaml:"max_bg_concurrency,omitempty" json:"max_bg_concurrency,omitempty"`
	Webhooks         []WebhookTarget `yaml:"webhooks,omitempty" json:"webhooks,omitempty"`
}

// WebhookTarget configures budget threshold alerts (50% / 80% / 100%).
type WebhookTarget struct {
	URL        string `yaml:"url" json:"url"`
	Format     string `yaml:"format,omitempty" json:"format,omitempty"` // generic | feishu | telegram | slack
	Thresholds []int  `yaml:"thresholds,omitempty" json:"thresholds,omitempty"`
}

// ModelConfig defines an explicitly onboarded model in GemMux's allowlist.
// Models not present with enabled=true cannot be invoked by clients.
type ModelConfig struct {
	ID                   string           `yaml:"id" json:"id"`                                         // Downstream exposed name / alias
	UpstreamModel        string           `yaml:"upstream_model" json:"upstream_model"`                 // Canonical Google model name
	Enabled              bool             `yaml:"enabled" json:"enabled"`
	Backends             []string         `yaml:"backends,omitempty" json:"backends,omitempty"`         // Optional filter: ["aistudio","vertex"]
	DepositUSD           *float64         `yaml:"deposit_usd,omitempty" json:"deposit_usd,omitempty"`   // Fixed per-concurrency deposit override
	SupportsInteractions *bool            `yaml:"supports_interactions,omitempty" json:"supports_interactions,omitempty"`
	SupportsOpenAICompat *bool            `yaml:"supports_openai_compat,omitempty" json:"supports_openai_compat,omitempty"`
	Pricing              *PricingOverride `yaml:"pricing,omitempty" json:"pricing,omitempty"`
}

// PricingOverride allows custom per-1M USD prices for any onboarded model.
type PricingOverride struct {
	InputPer1M      float64 `yaml:"input_per_1m,omitempty" json:"input_per_1m,omitempty"`
	OutputPer1M     float64 `yaml:"output_per_1m,omitempty" json:"output_per_1m,omitempty"`
	AudioInputPer1M float64 `yaml:"audio_input_per_1m,omitempty" json:"audio_input_per_1m,omitempty"`
	CacheReadMult   float64 `yaml:"cache_read_mult,omitempty" json:"cache_read_mult,omitempty"`
	CacheWriteMult  float64 `yaml:"cache_write_mult,omitempty" json:"cache_write_mult,omitempty"`
	FlexMult        float64 `yaml:"flex_mult,omitempty" json:"flex_mult,omitempty"`
	PriorityMult    float64 `yaml:"priority_mult,omitempty" json:"priority_mult,omitempty"`
}

// ClientToken represents a downstream issued API key with scoped permissions.
type ClientToken struct {
	ID             string        `yaml:"id" json:"id"`
	Name           string        `yaml:"name" json:"name"`
	Key            string        `yaml:"key" json:"key"`
	Enabled        bool          `yaml:"enabled" json:"enabled"`
	AllowedModels  []string      `yaml:"allowed_models,omitempty" json:"allowed_models,omitempty"`   // empty = all enabled models
	PinnedUpstream string        `yaml:"pinned_upstream,omitempty" json:"pinned_upstream,omitempty"` // optional fixed upstream channel ID (e.g. for fileSearchStores/environments)
	Budget         BudgetConfig  `yaml:"budget,omitempty" json:"budget,omitempty"`
	Overrides      OverrideRules `yaml:"overrides,omitempty" json:"overrides,omitempty"`
}

// OverrideRules configures JSONPath / dot-path parameter governance.
type OverrideRules struct {
	ForceSet   map[string]any `yaml:"force_set,omitempty" json:"force_set,omitempty"`
	DefaultSet map[string]any `yaml:"default_set,omitempty" json:"default_set,omitempty"`
	StripPaths []string       `yaml:"strip_paths,omitempty" json:"strip_paths,omitempty"`
}

// IsEmpty returns true when no parameter override rules are configured.
func (o OverrideRules) IsEmpty() bool {
	return len(o.ForceSet) == 0 && len(o.DefaultSet) == 0 && len(o.StripPaths) == 0
}

// DefaultAdminSecret is the starter admin secret written by DefaultConfig.
// Operators are prompted to replace it on first console login.
const DefaultAdminSecret = "gemmux-change-me"

// DefaultConfig returns a minimal ready-to-run starter configuration.
func DefaultConfig() *Config {
	return &Config{
		Server: ServerConfig{
			Listen:          ":8080",
			AdminSecret:     DefaultAdminSecret,
			SQLitePath:      "./data/gemmux.db",
			RequestMaxBytes: 100 << 20, // 100 MiB
		},
		Models: []ModelConfig{
			{ID: "gemini-4-neon", UpstreamModel: "gemini-4-neon", Enabled: true},
			{ID: "gemini-4-hydrogen", UpstreamModel: "gemini-4-hydrogen", Enabled: true},
			{ID: "gemini-4-carbon", UpstreamModel: "gemini-4-carbon", Enabled: true},
			{ID: "gemini-helium", UpstreamModel: "gemini-helium", Enabled: true},
			{ID: "gemini-3.8-flash", UpstreamModel: "gemini-3.8-flash", Enabled: true},
			{ID: "gemini-transcribe-1", UpstreamModel: "gemini-transcribe-1", Enabled: true},
			{ID: "deep-research-preview-04-2026", UpstreamModel: "deep-research-preview-04-2026", Enabled: true},
			{ID: "claude-sonnet-4-5", UpstreamModel: "gemini-4-neon", Enabled: true},
			{ID: "gpt-4o", UpstreamModel: "gemini-4-neon", Enabled: true},
		},
		Tokens: []ClientToken{
			{
				ID:      "default-local",
				Name:    "Local Dev Token",
				Key:     "gm-sk-local-dev",
				Enabled: true,
			},
		},
	}
}

// ApplyDefaults fills missing optional fields and normalizes values.
func (c *Config) ApplyDefaults() {
	if strings.TrimSpace(c.Server.Listen) == "" {
		c.Server.Listen = ":8080"
	}
	if strings.TrimSpace(c.Server.SQLitePath) == "" {
		c.Server.SQLitePath = "./data/gemmux.db"
	}
	if c.Server.RequestMaxBytes <= 0 {
		c.Server.RequestMaxBytes = 100 << 20
	}
	if c.Server.DecisionsMaxBytes <= 0 {
		c.Server.DecisionsMaxBytes = 110 << 20 // 110 MiB for /v1beta/decisions
	}
	if c.Server.PriceSyncIntervalHours <= 0 {
		c.Server.PriceSyncIntervalHours = 24
	}
	if strings.TrimSpace(c.Storage.Driver) == "" {
		c.Storage.Driver = "sqlite"
	}
	c.Storage.Driver = strings.ToLower(strings.TrimSpace(c.Storage.Driver))
	if strings.TrimSpace(c.Storage.RedisKeyPrefix) == "" {
		c.Storage.RedisKeyPrefix = "gemmux:"
	}
	if c.Storage.RedisLeaseTTLSec <= 0 {
		c.Storage.RedisLeaseTTLSec = 900
	}
	if strings.TrimSpace(c.Telemetry.ServiceName) == "" {
		c.Telemetry.ServiceName = "gemmux"
	}
	if c.Telemetry.SampleRatio <= 0 || c.Telemetry.SampleRatio > 1 {
		c.Telemetry.SampleRatio = 1.0
	}
	if strings.TrimSpace(c.Telemetry.PrometheusPath) == "" {
		c.Telemetry.PrometheusPath = "/metrics"
	}
	if !strings.HasPrefix(c.Telemetry.PrometheusPath, "/") {
		c.Telemetry.PrometheusPath = "/" + c.Telemetry.PrometheusPath
	}
	if strings.TrimSpace(c.Files.TempDir) == "" {
		c.Files.TempDir = "./data/files"
	}
	if c.Files.MaxLocalBytes <= 0 {
		c.Files.MaxLocalBytes = 20 << 30 // 20 GiB
	}
	if c.Files.MaxFileBytes <= 0 {
		c.Files.MaxFileBytes = 2 << 30 // 2 GiB
	}
	if c.Files.MaxPDFBytes <= 0 {
		c.Files.MaxPDFBytes = 50 << 20 // 50 MiB
	}
	if c.Files.GCSMaxActiveBytes <= 0 {
		c.Files.GCSMaxActiveBytes = 50 << 30 // 50 GiB
	}
	if c.Files.RetentionHours <= 0 {
		c.Files.RetentionHours = 48
	}
	if c.Files.UploadIdleMin <= 0 {
		c.Files.UploadIdleMin = 30
	}
	if strings.TrimSpace(c.Files.GCSPrefix) == "" {
		c.Files.GCSPrefix = "gemmux-tmp/"
	}
	if !strings.HasSuffix(c.Files.GCSPrefix, "/") {
		c.Files.GCSPrefix += "/"
	}
	if c.Files.MaxResumableSessions <= 0 {
		c.Files.MaxResumableSessions = 64
	}
	if c.Files.MaxTokenResumableSessions <= 0 {
		c.Files.MaxTokenResumableSessions = 8
	}
	if c.Live.MaxSessionMinutes <= 0 {
		c.Live.MaxSessionMinutes = 30
	}
	if c.Live.SilenceTimeoutSec <= 0 {
		c.Live.SilenceTimeoutSec = 90
	}
	if c.Live.BillingPulseSec <= 0 {
		c.Live.BillingPulseSec = 15
	}
	if c.Live.MaxActiveSessions <= 0 {
		c.Live.MaxActiveSessions = 64
	}
	if c.Live.MaxTokenSessions <= 0 {
		c.Live.MaxTokenSessions = 8
	}
	if c.Live.MaxDownstreamFrameBytes <= 0 {
		c.Live.MaxDownstreamFrameBytes = 16 << 20 // 16 MiB
	}
	if c.Live.MaxUpstreamFrameBytes <= 0 {
		c.Live.MaxUpstreamFrameBytes = 32 << 20 // 32 MiB
	}
	if strings.TrimSpace(c.Plugins.Dir) == "" {
		c.Plugins.Dir = "./plugins"
	}
	if strings.TrimSpace(c.Plugins.RegistryURL) == "" {
		c.Plugins.RegistryURL = "https://raw.githubusercontent.com/GemMux/gemmux-plugins/main/index.json"
	}
	if c.Plugins.TimeoutMS <= 0 {
		c.Plugins.TimeoutMS = 500
	}
	if c.Plugins.MaxMemoryPages == 0 {
		c.Plugins.MaxMemoryPages = 256 // 16 MiB
	}
	for i := range c.Upstreams.AIStudio {
		ch := &c.Upstreams.AIStudio[i]
		if strings.TrimSpace(ch.BaseURL) == "" {
			ch.BaseURL = "https://generativelanguage.googleapis.com"
		}
		ch.BaseURL = strings.TrimRight(ch.BaseURL, "/")
		if ch.Weight <= 0 {
			ch.Weight = 1
		}
		for j := range ch.Keys {
			if strings.TrimSpace(ch.Keys[j].ID) == "" {
				ch.Keys[j].ID = fmt.Sprintf("%s-k%d", ch.ID, j+1)
			}
			if strings.TrimSpace(ch.Keys[j].ProjectID) == "" {
				ch.Keys[j].ProjectID = ch.Keys[j].ID
			}
			if strings.TrimSpace(ch.Keys[j].Tier) == "" {
				if ch.Priority == 0 {
					ch.Keys[j].Tier = "free"
				} else {
					ch.Keys[j].Tier = "paid"
				}
			}
		}
	}
	for i := range c.Upstreams.Vertex {
		ch := &c.Upstreams.Vertex[i]
		if strings.TrimSpace(ch.DefaultLocation) == "" {
			ch.DefaultLocation = "global"
		}
		if ch.Weight <= 0 {
			ch.Weight = 1
		}
		if strings.TrimSpace(ch.AuthType) == "" {
			switch {
			case ch.ExpressAPIKey != "":
				ch.AuthType = "express"
			case ch.CredentialsJSON != "" || ch.CredentialsFile != "":
				ch.AuthType = "service_account"
			default:
				ch.AuthType = "adc"
			}
		}
	}
	for i := range c.Models {
		if strings.TrimSpace(c.Models[i].UpstreamModel) == "" {
			c.Models[i].UpstreamModel = c.Models[i].ID
		}
	}
}

// IsPlaceholderSecret reports whether v looks like an unreplaced example or template secret.
func IsPlaceholderSecret(v string) bool {
	trimmed := strings.TrimSpace(v)
	if trimmed == "" {
		return false
	}
	if strings.HasPrefix(trimmed, "file://") || (strings.HasPrefix(trimmed, "${") && strings.HasSuffix(trimmed, "}")) {
		return false
	}
	upper := strings.ToUpper(trimmed)
	for _, marker := range []string{
		"REPLACE-ME",
		"REPLACE_ME",
		"YOUR_API_KEY",
		"YOUR-API-KEY",
		"YOUR_KEY",
		"YOUR-KEY",
		"INSERT_API_KEY",
		"INSERT-API-KEY",
		"PLACEHOLDER",
	} {
		if strings.Contains(upper, marker) {
			return true
		}
	}
	return upper == "CHANGE-ME" || upper == "CHANGE_ME"
}

// Validate checks structural invariants before activating or saving a Config.
func (c *Config) Validate() error {
	if strings.TrimSpace(c.Server.AdminSecret) == "" {
		return fmt.Errorf("server.admin_secret cannot be empty")
	}
	switch c.Storage.Driver {
	case "", "sqlite":
	case "postgres":
		if strings.TrimSpace(c.Storage.PostgresDSN) == "" {
			return fmt.Errorf("storage.driver=postgres requires storage.postgres_dsn")
		}
	default:
		return fmt.Errorf("unsupported storage.driver %q (expected sqlite or postgres)", c.Storage.Driver)
	}
	seenChannels := make(map[string]bool)
	for _, ch := range c.Upstreams.AIStudio {
		if strings.TrimSpace(ch.ID) == "" {
			return fmt.Errorf("aistudio channel missing id")
		}
		if seenChannels[ch.ID] {
			return fmt.Errorf("duplicate upstream channel id %q", ch.ID)
		}
		seenChannels[ch.ID] = true
		if ch.Enabled {
			for idx, k := range ch.Keys {
				if !k.Enabled {
					continue
				}
				if IsPlaceholderSecret(k.APIKey) {
					keyLabel := strings.TrimSpace(k.ID)
					if keyLabel == "" {
						keyLabel = fmt.Sprintf("keys[%d]", idx)
					}
					return fmt.Errorf("aistudio channel %q key %q uses a placeholder api_key; replace it with a real Google AI Studio key", ch.ID, keyLabel)
				}
			}
		}
	}
	for _, ch := range c.Upstreams.Vertex {
		if strings.TrimSpace(ch.ID) == "" {
			return fmt.Errorf("vertex channel missing id")
		}
		if seenChannels[ch.ID] {
			return fmt.Errorf("duplicate upstream channel id %q", ch.ID)
		}
		seenChannels[ch.ID] = true
		if ch.AuthType != "express" && strings.TrimSpace(ch.ProjectID) == "" {
			return fmt.Errorf("vertex channel %q requires project_id", ch.ID)
		}
		if ch.Enabled {
			if strings.EqualFold(ch.AuthType, "express") && IsPlaceholderSecret(ch.ExpressAPIKey) {
				return fmt.Errorf("vertex channel %q uses a placeholder express_api_key; replace it with a real key", ch.ID)
			}
			if strings.EqualFold(ch.AuthType, "service_account") &&
				strings.TrimSpace(ch.CredentialsJSON) == "" &&
				strings.TrimSpace(ch.CredentialsFile) != "" {
				info, err := os.Stat(ch.CredentialsFile)
				if err != nil {
					return fmt.Errorf("vertex channel %q credentials_file %q not accessible: %w", ch.ID, ch.CredentialsFile, err)
				}
				if info.IsDir() {
					return fmt.Errorf("vertex channel %q credentials_file %q is a directory", ch.ID, ch.CredentialsFile)
				}
			}
		}
	}
	seenTokenIDs := make(map[string]bool)
	seenTokens := make(map[string]bool)
	for i, tok := range c.Tokens {
		tokID := strings.TrimSpace(tok.ID)
		if tokID == "" {
			return fmt.Errorf("client token at index %d has empty id", i)
		}
		if seenTokenIDs[tokID] {
			return fmt.Errorf("duplicate client token id %q", tokID)
		}
		seenTokenIDs[tokID] = true
		if strings.TrimSpace(tok.Key) == "" {
			return fmt.Errorf("client token %q has empty key", tok.ID)
		}
		if seenTokens[tok.Key] {
			return fmt.Errorf("duplicate client token key for %q", tok.ID)
		}
		seenTokens[tok.Key] = true
	}
	return nil
}

// Clone deep-copies a Config via YAML round-trip so mutations never alias live snapshots.
func (c *Config) Clone() (*Config, error) {
	raw, err := yaml.Marshal(c)
	if err != nil {
		return nil, err
	}
	var copyCfg Config
	if err := yaml.Unmarshal(raw, &copyCfg); err != nil {
		return nil, err
	}
	copyCfg.ApplyDefaults()
	return &copyCfg, nil
}

// Manager holds the live atomic Config snapshot and coordinates fsnotify hot-reload + atomic saves.
type Manager struct {
	path         string
	current      atomic.Pointer[Config]
	writeMu      sync.Mutex
	lastFileHash string // Suppresses fsnotify self-write reload loops
	subMu        sync.RWMutex
	listeners    []func(*Config)
	watcher      *fsnotify.Watcher
	stopCh       chan struct{}
}

// LoadOrCreate reads path from disk (or writes DefaultConfig if missing) and returns a Manager.
func LoadOrCreate(path string) (*Manager, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	var cfg *Config
	var rawOnDisk []byte
	if _, statErr := os.Stat(absPath); os.IsNotExist(statErr) {
		cfg = DefaultConfig()
		cfg.ApplyDefaults()
		rawOnDisk, err = yaml.Marshal(cfg)
		if err != nil {
			return nil, err
		}
		if err := atomicWriteBytes(absPath, rawOnDisk); err != nil {
			return nil, fmt.Errorf("create default config: %w", err)
		}
		cfg.expandSecrets()
	} else {
		rawOnDisk, err = os.ReadFile(absPath)
		if err != nil {
			return nil, err
		}
		cfg, err = ParseYAML(rawOnDisk)
		if err != nil {
			return nil, err
		}
	}
	m := &Manager{
		path:         absPath,
		lastFileHash: sha256Hex(rawOnDisk),
		stopCh:       make(chan struct{}),
	}
	m.current.Store(cfg)
	return m, nil
}

// ReadFile parses, normalizes, expands ${ENV_VAR}/file:// secrets, and validates a YAML config file.
func ReadFile(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseYAML(raw)
}

// ParseYAML parses, normalizes, expands ${ENV_VAR}/file:// secrets, and validates YAML bytes.
func ParseYAML(raw []byte) (*Config, error) {
	var cfg Config
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("parse config yaml: %w", err)
	}
	cfg.expandSecrets()
	cfg.ApplyDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("validate config: %w", err)
	}
	return &cfg, nil
}

// Get returns the active immutable Config snapshot in < 10 ns.
func (m *Manager) Get() *Config {
	return m.current.Load()
}

// Path returns the absolute path to config.yaml.
func (m *Manager) Path() string {
	return m.path
}

// RawYAML returns the serialized YAML bytes of the current configuration.
func (m *Manager) RawYAML() ([]byte, error) {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	if b, err := os.ReadFile(m.path); err == nil {
		return b, nil
	}
	return yaml.Marshal(m.Get())
}

// OnReload registers a listener invoked whenever config.yaml reloads or updates.
func (m *Manager) OnReload(fn func(*Config)) {
	m.subMu.Lock()
	defer m.subMu.Unlock()
	m.listeners = append(m.listeners, fn)
}

// Update clones the active config, runs mutator, preserves on-disk placeholders/comments,
// expands and validates the merged config, atomically writes config.yaml to disk,
// swaps the live pointer, and notifies listeners.
func (m *Manager) Update(mutator func(*Config) error) error {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()

	next, err := m.Get().Clone()
	if err != nil {
		return err
	}
	if err := mutator(next); err != nil {
		return err
	}
	next.ApplyDefaults()
	existingRaw, _ := os.ReadFile(m.path)
	mergedRaw, err := mergePreservingYAMLNode(existingRaw, next)
	if err != nil {
		return err
	}
	runtimeCfg, err := ParseYAML(mergedRaw)
	if err != nil {
		return err
	}
	if err := atomicWriteBytes(m.path, mergedRaw); err != nil {
		return err
	}
	m.lastFileHash = sha256Hex(mergedRaw)
	m.current.Store(runtimeCfg)
	m.notify(runtimeCfg)
	return nil
}

// ReplaceRawYAML validates raw YAML text, atomically writes it to config.yaml, and activates it.
func (m *Manager) ReplaceRawYAML(raw []byte) error {
	next, err := ParseYAML(raw)
	if err != nil {
		return err
	}
	m.writeMu.Lock()
	defer m.writeMu.Unlock()

	if err := atomicWriteBytes(m.path, raw); err != nil {
		return err
	}
	m.lastFileHash = sha256Hex(raw)
	m.current.Store(next)
	m.notify(next)
	return nil
}

// StartWatch begins watching config.yaml's parent directory via fsnotify for live hot-reloads.
func (m *Manager) StartWatch(onErr func(error)) error {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	dir := filepath.Dir(m.path)
	if err := w.Add(dir); err != nil {
		_ = w.Close()
		return err
	}
	m.watcher = w
	baseName := filepath.Base(m.path)

	go func() {
		var debounce *time.Timer
		for {
			select {
			case <-m.stopCh:
				if debounce != nil {
					debounce.Stop()
				}
				return
			case ev, ok := <-w.Events:
				if !ok {
					return
				}
				if filepath.Base(ev.Name) != baseName {
					continue
				}
				if ev.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Rename) == 0 {
					continue
				}
				if debounce != nil {
					debounce.Stop()
				}
				debounce = time.AfterFunc(150*time.Millisecond, func() {
					m.writeMu.Lock()
					raw, readErr := os.ReadFile(m.path)
					if readErr != nil {
						m.writeMu.Unlock()
						if onErr != nil {
							onErr(readErr)
						}
						return
					}
					h := sha256Hex(raw)
					if h == m.lastFileHash {
						// Self-write or no-op save; suppress reload loop.
						m.writeMu.Unlock()
						return
					}
					cfg, err := ParseYAML(raw)
					if err != nil {
						m.writeMu.Unlock()
						if onErr != nil {
							onErr(err)
						}
						return
					}
					m.lastFileHash = h
					m.current.Store(cfg)
					m.writeMu.Unlock()
					m.notify(cfg)
				})
			case err, ok := <-w.Errors:
				if !ok {
					return
				}
				if onErr != nil {
					onErr(err)
				}
			}
		}
	}()
	return nil
}

// Close stops the fsnotify watcher cleanly.
func (m *Manager) Close() error {
	select {
	case <-m.stopCh:
	default:
		close(m.stopCh)
	}
	if m.watcher != nil {
		return m.watcher.Close()
	}
	return nil
}

func (m *Manager) notify(cfg *Config) {
	m.subMu.RLock()
	subs := append([]func(*Config){}, m.listeners...)
	m.subMu.RUnlock()
	for _, fn := range subs {
		fn(cfg)
	}
}

func atomicWriteYAML(path string, cfg *Config) error {
	raw, err := yaml.Marshal(cfg)
	if err != nil {
		return err
	}
	return atomicWriteBytes(path, raw)
}

func atomicWriteBytes(path string, raw []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".gemmux-config-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return os.Rename(tmpPath, path)
}
