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
	Model            string
	ServiceTier      string // standard | flex | batch | priority
	PromptTokens     int64
	CachedTokens     int64
	CacheWriteTokens int64
	AudioInputTokens int64
	OutputTokens     int64
	ThinkingTokens   int64
	GroundingQueries int64
	LiveAudioSeconds float64
	LiveVideoSeconds float64
	LiveStandbySec   float64
	IsFreeTier       bool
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
}

// UpstreamModelInfo represents a model discovered from live Google AI Studio / Vertex endpoints.
type UpstreamModelInfo struct {
	ID          string   `json:"id"`
	DisplayName string   `json:"display_name"`
	Description string   `json:"description,omitempty"`
	Source      string   `json:"source"` // aistudio | vertex
	Methods     []string `json:"supported_methods,omitempty"`
}

// Catalog holds the official built-in + remote-synced pricing table and evaluates model access.
type Catalog struct {
	mu      sync.RWMutex
	pricing map[string]PricingSpec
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
			ModelID:        "gemini-omni-1.2-flash",
			InputPer1M:     1.50,
			OutputPer1M:    15.00,
			CacheReadMult:  0.05,
			CacheWriteMult: 1.0,
			FlexMult:       1.0,
			PriorityMult:   1.0,
			DepositUSD:     0.50,
		},
		{
			ModelID:        "gemini-decision-2",
			InputPer1M:     0.50,
			OutputPer1M:    0.00,
			CacheReadMult:  0.05,
			CacheWriteMult: 1.0,
			FlexMult:       0.5,
			PriorityMult:   1.8,
			DepositUSD:     0.01,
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
	if matched == nil {
		return nil, fmt.Errorf("%w: %s", ErrModelNotEnabled, reqNorm)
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
	case "flex", "batch":
		if spec.FlexMult > 0 {
			tierMult = spec.FlexMult
		}
	case "priority":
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

	usd := (float64(uncachedPrompt)/1e6)*inputRate +
		(float64(m.AudioInputTokens)/1e6)*audioRate +
		(float64(m.CachedTokens)/1e6)*(inputRate*spec.CacheReadMult) +
		(float64(m.CacheWriteTokens)/1e6)*(inputRate*spec.CacheWriteMult) +
		(float64(m.OutputTokens+m.ThinkingTokens)/1e6)*outputRate +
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

// SyncRemotePricing fetches a JSON array of PricingSpec from remoteURL and merges it in-memory.
func (c *Catalog) SyncRemotePricing(ctx context.Context, client *http.Client, remoteURL string) (int, error) {
	if strings.TrimSpace(remoteURL) == "" {
		return 0, nil
	}
	if client == nil {
		client = http.DefaultClient
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, remoteURL, nil)
	if err != nil {
		return 0, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("remote pricing HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return 0, err
	}
	var specs []PricingSpec
	if err := json.Unmarshal(body, &specs); err != nil {
		return 0, err
	}
	c.mu.Lock()
	for _, s := range specs {
		if strings.TrimSpace(s.ModelID) == "" {
			continue
		}
		c.pricing[strings.ToLower(s.ModelID)] = s
	}
	c.mu.Unlock()
	return len(specs), nil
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
