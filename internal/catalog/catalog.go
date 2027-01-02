// Package catalog implements GemMux's explicit model onboarding allowlist,
// Google official multi-tier pricing dictionary, fixed per-concurrency deposit
// lookup, and live upstream model fetching from AI Studio & Vertex AI.
package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gemmux/gemmux/internal/config"
)

var (
	// ErrModelNotEnabled is returned when a client requests a model that has not been
	// explicitly onboarded and enabled in config.yaml.
	ErrModelNotEnabled = errors.New("model is not enabled in GemMux catalog")
	// ErrTokenModelForbidden is returned when a downstream client token is not allowed to use a model.
	ErrTokenModelForbidden = errors.New("client token is not permitted to use this model")
)

// PricingSpec represents multi-dimensional official Google billing rates (USD).
type PricingSpec struct {
	ModelID          string  `json:"model_id"`
	InputPer1M       float64 `json:"input_per_1m"`
	OutputPer1M      float64 `json:"output_per_1m"`
	VideoOutputPer1M float64 `json:"video_output_per_1m,omitempty"` // e.g. gemini-omni-1.2-flash $12/1M video vs $9/1M text
	AudioInputPer1M  float64 `json:"audio_input_per_1m,omitempty"`
	CacheReadMult    float64 `json:"cache_read_mult"`  // default 0.05 (95% discount)
	CacheWriteMult   float64 `json:"cache_write_mult"` // 1.25x effective 2027-01-12
	FlexMult         float64 `json:"flex_mult"`        // 0.5x
	PriorityMult     float64 `json:"priority_mult"`    // 1.8x
	GroundingPerCall float64 `json:"grounding_per_call"`
	LiveAudioPerMin  float64 `json:"live_audio_per_min,omitempty"`
	LiveVideoPerMin  float64 `json:"live_video_per_min,omitempty"`
	LiveStandbyMin   float64 `json:"live_standby_per_min,omitempty"`
	DepositUSD       float64 `json:"deposit_usd"` // Fixed per-concurrency deposit
	HasFreeTier      bool    `json:"has_free_tier"`
}

// UsageMetrics contains extracted token/tool/live metrics for exact micro-USD calculation.
type UsageMetrics struct {
	Model             string
	ServiceTier       string // standard | flex | batch | priority
	PromptTokens      int64
	CachedTokens      int64
	CacheWriteTokens  int64
	AudioInputTokens  int64
	OutputTokens      int64
	VideoOutputTokens int64
	ThinkingTokens    int64
	GroundingQueries  int64
	LiveAudioSeconds  float64
	LiveVideoSeconds  float64
	LiveStandbySec    float64
	IsFreeTier        bool
}

// ResolvedModel holds the resolved allowlist entry, canonical upstream model, and pricing/deposit.
type ResolvedModel struct {
	RequestedID          string
	UpstreamModel        string
	Config               config.ModelConfig
	Pricing              PricingSpec
	DepositMicroUSD      int64
	SupportsInteractions bool
	SupportsOpenAICompat bool
	UnlistedOnly         bool // Admitted via AI Studio allow_unlisted_models; never spill to strict/Vertex pools
}

// UpstreamModelInfo represents a model discovered from live Google AI Studio / Vertex endpoints.
type UpstreamModelInfo struct {
	ID          string   `json:"id"`
	DisplayName string   `json:"display_name"`
	Description string   `json:"description,omitempty"`
	Source      string   `json:"source"` // aistudio | vertex
	Methods     []string `json:"supported_methods,omitempty"`
}

// SyncStatus exposes telemetry for automated & manual remote pricing updates.
type SyncStatus struct {
	LastSyncedAt  string `json:"last_synced_at,omitempty"`
	LastSyncCount int    `json:"last_sync_count"`
	LastSyncError string `json:"last_sync_error,omitempty"`
}

// Catalog holds the official built-in + remote-synced pricing table and evaluates model access.
type Catalog struct {
	mu         sync.RWMutex
	pricing    map[string]PricingSpec
	syncStatus SyncStatus
}

// New creates a Catalog populated with official December 2026 Google pricing benchmarks.
func New() *Catalog {
	c := &Catalog{
		pricing: make(map[string]PricingSpec),
	}
	for _, spec := range builtinPricingSpecs() {
		c.pricing[strings.ToLower(spec.ModelID)] = spec
	}
	return c
}

func builtinPricingSpecs() []PricingSpec {
	return []PricingSpec{
		{
			ModelID:          "gemini-4-carbon",
			InputPer1M:       4.00,
			OutputPer1M:      20.00,
			CacheReadMult:    0.05,
			CacheWriteMult:   1.25,
			FlexMult:         0.5,
			PriorityMult:     1.8,
			GroundingPerCall: 0.014,
			DepositUSD:       0.25,
		},
		{
			ModelID:          "gemini-4-neon",
			InputPer1M:       3.00,
			OutputPer1M:      15.00,
			CacheReadMult:    0.05,
			CacheWriteMult:   1.25,
			FlexMult:         0.5,
			PriorityMult:     1.8,
			GroundingPerCall: 0.014,
			DepositUSD:       0.10,
		},
		{
			ModelID:          "gemini-4-hydrogen",
			InputPer1M:       1.50,
			OutputPer1M:      7.50,
			CacheReadMult:    0.05,
			CacheWriteMult:   1.25,
			FlexMult:         0.5,
			PriorityMult:     1.8,
			GroundingPerCall: 0.014,
			DepositUSD:       0.02,
			HasFreeTier:      true,
		},
		{
			ModelID:          "gemini-helium",
			InputPer1M:       1.50,
			OutputPer1M:      7.50,
			CacheReadMult:    0.05,
			CacheWriteMult:   1.25,
			FlexMult:         0.5,
			PriorityMult:     1.8,
			GroundingPerCall: 0.014,
			DepositUSD:       0.02,
			HasFreeTier:      true,
		},
		{
			ModelID:          "gemini-3.8-flash",
			InputPer1M:       0.50,
			OutputPer1M:      3.00,
			CacheReadMult:    0.05,
			CacheWriteMult:   1.0,
			FlexMult:         0.5,
			PriorityMult:     1.8,
			GroundingPerCall: 0.014,
			DepositUSD:       0.02,
			HasFreeTier:      true,
		},
		{
			ModelID:          "gemini-3.5-flash-lite",
			InputPer1M:       0.15,
			OutputPer1M:      0.60,
			CacheReadMult:    0.05,
			CacheWriteMult:   1.0,
			FlexMult:         0.5,
			PriorityMult:     1.8,
			GroundingPerCall: 0.014,
			DepositUSD:       0.01,
			HasFreeTier:      true,
		},
		{
			ModelID:         "gemini-transcribe-1",
			InputPer1M:      1.25,
			AudioInputPer1M: 1.25,
			OutputPer1M:     7.50,
			CacheReadMult:   0.05,
			CacheWriteMult:  1.0,
			FlexMult:        1.0,
			PriorityMult:    1.0,
			DepositUSD:      0.02,
			HasFreeTier:     true,
		},
		{
			ModelID:         "gemini-transcribe-live-1",
			InputPer1M:      1.25,
			AudioInputPer1M: 1.25,
			OutputPer1M:     15.00,
			CacheReadMult:   0.05,
			CacheWriteMult:  1.0,
			FlexMult:        1.0,
			PriorityMult:    1.0,
			DepositUSD:      0.05,
			HasFreeTier:     true,
		},
		{
			ModelID:          "gemini-live-duplex-1",
			InputPer1M:       1.50,
			OutputPer1M:      7.50,
			CacheReadMult:    0.05,
			CacheWriteMult:   1.0,
			FlexMult:         1.0,
			PriorityMult:     1.0,
			LiveAudioPerMin:  0.09,
			LiveVideoPerMin:  0.105,
			LiveStandbyMin:   0.02,
			GroundingPerCall: 0.014,
			DepositUSD:       0.10,
			HasFreeTier:      true,
		},
		{
			ModelID:          "gemini-live-1",
			InputPer1M:       1.50,
			OutputPer1M:      7.50,
			CacheReadMult:    0.05,
			CacheWriteMult:   1.0,
			FlexMult:         1.0,
			PriorityMult:     1.0,
			LiveAudioPerMin:  0.09,
			LiveVideoPerMin:  0.105,
			GroundingPerCall: 0.014,
			DepositUSD:       0.10,
			HasFreeTier:      true,
		},
		{
			ModelID:          "deep-research-preview-04-2026",
			InputPer1M:       3.00,
			OutputPer1M:      15.00,
			CacheReadMult:    0.05,
			CacheWriteMult:   1.25,
			FlexMult:         1.0,
			PriorityMult:     1.0,
			GroundingPerCall: 0.014,
			DepositUSD:       2.00,
		},
		{
			ModelID:          "deep-research-max-preview-04-2026",
			InputPer1M:       4.00,
			OutputPer1M:      20.00,
			CacheReadMult:    0.05,
			CacheWriteMult:   1.25,
			FlexMult:         1.0,
			PriorityMult:     1.0,
			GroundingPerCall: 0.014,
			DepositUSD:       5.00,
		},
		{
			ModelID:        "gemini-3.8-flash-tts",
			InputPer1M:     0.50,
			OutputPer1M:    10.00,
			CacheReadMult:  0.05,
			CacheWriteMult: 1.0,
			FlexMult:       1.0,
			PriorityMult:   1.0,
			DepositUSD:     0.02,
		},
		{
			ModelID:        "gemini-3.8-flash-lite-tts",
			InputPer1M:     0.25,
			OutputPer1M:    5.00,
			CacheReadMult:  0.05,
			CacheWriteMult: 1.0,
			FlexMult:       1.0,
			PriorityMult:   1.0,
			DepositUSD:     0.01,
		},
		{
			ModelID:        "gemini-nano-banana-3",
			InputPer1M:     1.50,
			OutputPer1M:    30.00,
			CacheReadMult:  0.05,
			CacheWriteMult: 1.0,
			FlexMult:       0.5,
			PriorityMult:   1.8,
			DepositUSD:     0.15,
		},
		{
			ModelID:          "gemini-omni-1.2-flash",
			InputPer1M:       1.50,
			OutputPer1M:      9.00,  // Text output $9/1M
			VideoOutputPer1M: 12.00, // Video output $12/1M
			CacheReadMult:    0.05,
			CacheWriteMult:   1.0,
			FlexMult:         1.0,
			PriorityMult:     1.0,
			DepositUSD:       0.50,
		},
		{
			ModelID:        "lyria-4",
			InputPer1M:     1.50,
			OutputPer1M:    15.00,
			CacheReadMult:  0.05,
			CacheWriteMult: 1.0,
			FlexMult:       1.0,
			PriorityMult:   1.0,
			DepositUSD:     0.15,
		},
		{
			ModelID:         "genie-4",
			InputPer1M:      4.00,
			OutputPer1M:     20.00,
			CacheReadMult:   0.05,
			CacheWriteMult:  1.0,
			FlexMult:        1.0,
			PriorityMult:    1.0,
			LiveAudioPerMin: 6.00, // $0.10/sec interactive world rendering
			LiveVideoPerMin: 6.00,
			DepositUSD:      1.00,
		},
		{
			ModelID:         "gemini-4-live-translate",
			InputPer1M:      1.50,
			OutputPer1M:     7.50,
			CacheReadMult:   0.05,
			CacheWriteMult:  1.0,
			FlexMult:        1.0,
			PriorityMult:    1.0,
			LiveAudioPerMin: 0.09,
			DepositUSD:      0.05,
			HasFreeTier:     true,
		},
		{
			ModelID:        "gemini-decision-2",
			InputPer1M:     0.11, // Standard $0.11/1M; Priority (1.8x) ~$0.198/1M
			OutputPer1M:    0.00,
			CacheReadMult:  0.05,
			CacheWriteMult: 1.0,
			FlexMult:       0.5,
			PriorityMult:   1.8,
			DepositUSD:     0.01,
		},
		{
			ModelID:        "gemini-decision-1",
			InputPer1M:     0.10, // Standard $0.10/1M; Priority (1.8x) $0.18/1M (AI Studio only)
			OutputPer1M:    0.00,
			CacheReadMult:  0.05,
			CacheWriteMult: 1.0,
			FlexMult:       0.5,
			PriorityMult:   1.8,
			DepositUSD:     0.01,
			HasFreeTier:    true,
		},
		{
			ModelID:        "gemini-embedding-2",
			InputPer1M:     0.15,
			OutputPer1M:    0.00,
			CacheReadMult:  1.0,
			CacheWriteMult: 1.0,
			FlexMult:       0.5,
			PriorityMult:   1.0,
			DepositUSD:     0.01,
		},
	}
}

// PricingFor looks up official pricing by model name (exact match, then prefix heuristic).
func (c *Catalog) PricingFor(model string, override *config.PricingOverride) PricingSpec {
	norm := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(model), "models/"))

	c.mu.RLock()
	spec, ok := c.pricing[norm]
	if !ok {
		// Prefix match for dated snapshots (e.g. gemini-4-neon-001).
		for k, v := range c.pricing {
			if strings.HasPrefix(norm, k) {
				spec = v
				ok = true
				break
			}
		}
	}
	c.mu.RUnlock()

	if !ok {
		spec = defaultConservativeSpec(norm)
	}
	if override != nil {
		if override.InputPer1M > 0 {
			spec.InputPer1M = override.InputPer1M
		}
		if override.OutputPer1M > 0 {
			spec.OutputPer1M = override.OutputPer1M
		}
		if override.AudioInputPer1M > 0 {
			spec.AudioInputPer1M = override.AudioInputPer1M
		}
		if override.CacheReadMult > 0 {
			spec.CacheReadMult = override.CacheReadMult
		}
		if override.CacheWriteMult > 0 {
			spec.CacheWriteMult = override.CacheWriteMult
		}
		if override.FlexMult > 0 {
			spec.FlexMult = override.FlexMult
		}
		if override.PriorityMult > 0 {
			spec.PriorityMult = override.PriorityMult
		}
	}
	return spec
}

func defaultConservativeSpec(norm string) PricingSpec {
	switch {
	case strings.Contains(norm, "deep-research"):
		return PricingSpec{ModelID: norm, InputPer1M: 4.0, OutputPer1M: 20.0, CacheReadMult: 0.05, CacheWriteMult: 1.25, FlexMult: 1.0, PriorityMult: 1.0, GroundingPerCall: 0.014, DepositUSD: 2.00}
	case strings.Contains(norm, "carbon") || strings.Contains(norm, "pro"):
		return PricingSpec{ModelID: norm, InputPer1M: 4.0, OutputPer1M: 20.0, CacheReadMult: 0.05, CacheWriteMult: 1.25, FlexMult: 0.5, PriorityMult: 1.8, GroundingPerCall: 0.014, DepositUSD: 0.25}
	case strings.Contains(norm, "flash") || strings.Contains(norm, "hydrogen") || strings.Contains(norm, "helium"):
		return PricingSpec{ModelID: norm, InputPer1M: 1.5, OutputPer1M: 7.5, CacheReadMult: 0.05, CacheWriteMult: 1.25, FlexMult: 0.5, PriorityMult: 1.8, GroundingPerCall: 0.014, DepositUSD: 0.02}
	default:
		return PricingSpec{ModelID: norm, InputPer1M: 3.0, OutputPer1M: 15.0, CacheReadMult: 0.05, CacheWriteMult: 1.25, FlexMult: 0.5, PriorityMult: 1.8, GroundingPerCall: 0.014, DepositUSD: 0.10}
	}
}

// ResolveModel enforces the explicit onboarding allowlist and token permissions.
func (c *Catalog) ResolveModel(cfg *config.Config, token *config.ClientToken, requested string) (*ResolvedModel, error) {
	reqNorm := strings.TrimPrefix(strings.TrimSpace(requested), "models/")
	if reqNorm == "" {
		return nil, ErrModelNotEnabled
	}

	var matched *config.ModelConfig
	for i := range cfg.Models {
		m := &cfg.Models[i]
		if !m.Enabled {
			continue
		}
		if strings.EqualFold(m.ID, reqNorm) {
			matched = m
			break
		}
	}
	unlistedOnly := false
	if matched == nil {
		// Tiered allowlist: Vertex AI channels strictly require explicit onboarding,
		// while AI Studio free/dev channels may opt in via allow_unlisted_models=true.
		hasUnlistedAIStudio := false
		for i := range cfg.Upstreams.AIStudio {
			ch := &cfg.Upstreams.AIStudio[i]
			if !ch.Enabled || !ch.AllowUnlistedModels {
				continue
			}
			if token != nil && token.PinnedUpstream != "" && token.PinnedUpstream != ch.ID {
				continue
			}
			hasUnlistedAIStudio = true
			break
		}
		if !hasUnlistedAIStudio {
			return nil, fmt.Errorf("%w: %s", ErrModelNotEnabled, reqNorm)
		}
		synthetic := config.ModelConfig{
			ID:            reqNorm,
			UpstreamModel: reqNorm,
			Enabled:       true,
			Backends:      []string{"aistudio"},
		}
		matched = &synthetic
		unlistedOnly = true
	}

	if token != nil && len(token.AllowedModels) > 0 {
		allowed := false
		for _, pattern := range token.AllowedModels {
			if matchModelPattern(pattern, matched.ID) || matchModelPattern(pattern, matched.UpstreamModel) {
				allowed = true
				break
			}
		}
		if !allowed {
			return nil, fmt.Errorf("%w: %s", ErrTokenModelForbidden, reqNorm)
		}
	}

	spec := c.PricingFor(matched.UpstreamModel, matched.Pricing)
	depositUSD := spec.DepositUSD
	if matched.DepositUSD != nil && *matched.DepositUSD >= 0 {
		depositUSD = *matched.DepositUSD
	}

	supportsInteractions := true
	if matched.SupportsInteractions != nil {
		supportsInteractions = *matched.SupportsInteractions
	}
	supportsOpenAI := true
	if matched.SupportsOpenAICompat != nil {
		supportsOpenAI = *matched.SupportsOpenAICompat
	}

	return &ResolvedModel{
		RequestedID:          matched.ID,
		UpstreamModel:        matched.UpstreamModel,
		Config:               *matched,
		Pricing:              spec,
		DepositMicroUSD:      USDToMicro(depositUSD),
		SupportsInteractions: supportsInteractions,
		SupportsOpenAICompat: supportsOpenAI,
		UnlistedOnly:         unlistedOnly,
	}, nil
}

// EnabledModelsForToken returns all onboarded models visible to a specific client token.
func (c *Catalog) EnabledModelsForToken(cfg *config.Config, token *config.ClientToken) []config.ModelConfig {
	out := make([]config.ModelConfig, 0, len(cfg.Models))
	for _, m := range cfg.Models {
		if !m.Enabled {
			continue
		}
		if token != nil && len(token.AllowedModels) > 0 {
			ok := false
			for _, pat := range token.AllowedModels {
				if matchModelPattern(pat, m.ID) || matchModelPattern(pat, m.UpstreamModel) {
					ok = true
					break
				}
			}
			if !ok {
				continue
			}
		}
		out = append(out, m)
	}
	return out
}

func matchModelPattern(pattern, model string) bool {
	pattern = strings.TrimSpace(pattern)
	if pattern == "*" {
		return true
	}
	if strings.HasSuffix(pattern, "*") {
		return strings.HasPrefix(strings.ToLower(model), strings.ToLower(strings.TrimSuffix(pattern, "*")))
	}
	return strings.EqualFold(pattern, model)
}

// CalculateCostMicroUSD computes exact settled cost in micro-USD (1 USD = 1_000_000 microUSD).
func (c *Catalog) CalculateCostMicroUSD(cfg *config.Config, m UsageMetrics) int64 {
	if m.IsFreeTier {
		return 0
	}
	var override *config.PricingOverride
	if cfg != nil {
		for i := range cfg.Models {
			if strings.EqualFold(cfg.Models[i].UpstreamModel, m.Model) || strings.EqualFold(cfg.Models[i].ID, m.Model) {
				override = cfg.Models[i].Pricing
				break
			}
		}
	}
	spec := c.PricingFor(m.Model, override)

	tierMult := 1.0
	switch strings.ToLower(strings.TrimSpace(m.ServiceTier)) {
	case "flex", "batch", "on_demand_flex":
		if spec.FlexMult > 0 {
			tierMult = spec.FlexMult
		}
	case "priority", "on_demand_priority":
		if spec.PriorityMult > 0 {
			tierMult = spec.PriorityMult
		}
	}

	uncachedPrompt := m.PromptTokens - m.CachedTokens - m.CacheWriteTokens - m.AudioInputTokens
	if uncachedPrompt < 0 {
		uncachedPrompt = 0
	}

	inputRate := spec.InputPer1M * tierMult
	audioRate := inputRate
	if spec.AudioInputPer1M > 0 {
		audioRate = spec.AudioInputPer1M * tierMult
	}
	outputRate := spec.OutputPer1M * tierMult
	videoOutRate := outputRate
	if spec.VideoOutputPer1M > 0 {
		videoOutRate = spec.VideoOutputPer1M * tierMult
	}
	textOutput := m.OutputTokens - m.VideoOutputTokens
	if textOutput < 0 {
		textOutput = 0
	}

	usd := (float64(uncachedPrompt)/1e6)*inputRate +
		(float64(m.AudioInputTokens)/1e6)*audioRate +
		(float64(m.CachedTokens)/1e6)*(inputRate*spec.CacheReadMult) +
		(float64(m.CacheWriteTokens)/1e6)*(inputRate*spec.CacheWriteMult) +
		(float64(textOutput+m.ThinkingTokens)/1e6)*outputRate +
		(float64(m.VideoOutputTokens)/1e6)*videoOutRate +
		float64(m.GroundingQueries)*spec.GroundingPerCall +
		(m.LiveAudioSeconds/60.0)*spec.LiveAudioPerMin +
		(m.LiveVideoSeconds/60.0)*spec.LiveVideoPerMin +
		(m.LiveStandbySec/60.0)*spec.LiveStandbyMin

	return USDToMicro(usd)
}

// AllPricingSpecs returns a snapshot of the official pricing dictionary.
func (c *Catalog) AllPricingSpecs() []PricingSpec {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]PricingSpec, 0, len(c.pricing))
	for _, v := range c.pricing {
		out = append(out, v)
	}
	return out
}

// PricingSyncStatus returns the latest remote pricing sync outcome.
func (c *Catalog) PricingSyncStatus() SyncStatus {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.syncStatus
}

// ValidatePricingSpec enforces sanity guardrails so malformed remote feeds can never zero out billing.
func ValidatePricingSpec(s PricingSpec) error {
	if strings.TrimSpace(s.ModelID) == "" {
		return errors.New("pricing spec missing model_id")
	}
	nums := []float64{
		s.InputPer1M, s.OutputPer1M, s.AudioInputPer1M,
		s.CacheReadMult, s.CacheWriteMult, s.FlexMult, s.PriorityMult,
		s.GroundingPerCall, s.LiveAudioPerMin, s.LiveVideoPerMin, s.LiveStandbyMin, s.DepositUSD,
	}
	for _, v := range nums {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return fmt.Errorf("invalid negative/non-finite rate for %s", s.ModelID)
		}
	}
	if s.InputPer1M > 1000 || s.OutputPer1M > 5000 {
		return fmt.Errorf("anomalous per-1M token rate for %s (input=%.2f output=%.2f)", s.ModelID, s.InputPer1M, s.OutputPer1M)
	}
	if s.CacheReadMult > 1.0 {
		return fmt.Errorf("invalid cache_read_mult %.3f > 1.0 for %s", s.CacheReadMult, s.ModelID)
	}
	return nil
}

// SyncRemotePricing fetches a JSON array (or {"pricing": [...]}) of PricingSpec from remoteURL,
// validates every entry against sanity guardrails, and merges atomically in-memory.
func (c *Catalog) SyncRemotePricing(ctx context.Context, client *http.Client, remoteURL string) (int, error) {
	if strings.TrimSpace(remoteURL) == "" {
		return 0, nil
	}
	if client == nil {
		client = http.DefaultClient
	}
	recordErr := func(err error) (int, error) {
		c.mu.Lock()
		c.syncStatus.LastSyncError = err.Error()
		c.mu.Unlock()
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, remoteURL, nil)
	if err != nil {
		return recordErr(err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return recordErr(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return recordErr(fmt.Errorf("remote pricing HTTP %d", resp.StatusCode))
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return recordErr(err)
	}
	var specs []PricingSpec
	if err := json.Unmarshal(body, &specs); err != nil {
		var wrapped struct {
			Pricing []PricingSpec `json:"pricing"`
		}
		if wErr := json.Unmarshal(body, &wrapped); wErr != nil || len(wrapped.Pricing) == 0 {
			return recordErr(fmt.Errorf("decode remote pricing JSON: %w", err))
		}
		specs = wrapped.Pricing
	}
	if len(specs) == 0 {
		return recordErr(errors.New("remote pricing payload is empty"))
	}
	validated := make([]PricingSpec, 0, len(specs))
	for _, s := range specs {
		if err := ValidatePricingSpec(s); err != nil {
			return recordErr(err)
		}
		if s.CacheReadMult == 0 {
			s.CacheReadMult = 0.05
		}
		if s.CacheWriteMult == 0 {
			s.CacheWriteMult = 1.0
		}
		if s.FlexMult == 0 {
			s.FlexMult = 0.5
		}
		if s.PriorityMult == 0 {
			s.PriorityMult = 1.8
		}
		validated = append(validated, s)
	}

	c.mu.Lock()
	for _, s := range validated {
		c.pricing[strings.ToLower(s.ModelID)] = s
	}
	c.syncStatus = SyncStatus{
		LastSyncedAt:  time.Now().UTC().Format(time.RFC3339),
		LastSyncCount: len(validated),
		LastSyncError: "",
	}
	c.mu.Unlock()
	return len(validated), nil
}

// FetchAIStudioModels queries Google AI Studio /v1beta/models to let admins selectively onboard models.
func FetchAIStudioModels(ctx context.Context, client *http.Client, baseURL, apiKey string) ([]UpstreamModelInfo, error) {
	if client == nil {
		client = http.DefaultClient
	}
	base := strings.TrimRight(baseURL, "/")
	if base == "" {
		base = "https://generativelanguage.googleapis.com"
	}
	url := base + "/v1beta/models?pageSize=200"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("x-goog-api-key", apiKey)

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("aistudio models HTTP %d: %s", resp.StatusCode, string(body))
	}
	var parsed struct {
		Models []struct {
			Name                       string   `json:"name"`
			DisplayName                string   `json:"displayName"`
			Description                string   `json:"description"`
			SupportedGenerationMethods []string `json:"supportedGenerationMethods"`
		} `json:"models"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, err
	}
	out := make([]UpstreamModelInfo, 0, len(parsed.Models))
	for _, m := range parsed.Models {
		id := strings.TrimPrefix(m.Name, "models/")
		out = append(out, UpstreamModelInfo{
			ID:          id,
			DisplayName: m.DisplayName,
			Description: m.Description,
			Source:      "aistudio",
			Methods:     m.SupportedGenerationMethods,
		})
	}
	return out, nil
}

// USDToMicro converts floating USD into integer micro-USD (1 USD = 1_000_000).
func USDToMicro(usd float64) int64 {
	if usd <= 0 || math.IsNaN(usd) || math.IsInf(usd, 0) {
		return 0
	}
	return int64(math.Round(usd * 1_000_000))
}

// MicroToUSD converts integer micro-USD into USD float.
func MicroToUSD(micro int64) float64 {
	return float64(micro) / 1_000_000.0
}
