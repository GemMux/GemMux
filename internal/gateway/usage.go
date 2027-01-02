package gateway

import (
	"strings"

	"github.com/tidwall/gjson"

	"github.com/gemmux/gemmux/internal/catalog"
)

// extractUsageMetrics parses usage metadata from Gemini :generateContent,
// Google Interactions API, or OpenAI-compat response payloads.
func extractUsageMetrics(raw []byte, upstreamModel, serviceTier string, isFreeTier bool) catalog.UsageMetrics {
	m := catalog.UsageMetrics{
		Model:       upstreamModel,
		ServiceTier: serviceTier,
		IsFreeTier:  isFreeTier,
	}
	if len(raw) == 0 {
		return m
	}

	root := gjson.ParseBytes(raw)

	// 1. Gemini :generateContent format (`usageMetadata`)
	if um := root.Get("usageMetadata"); um.Exists() {
		m.PromptTokens = um.Get("promptTokenCount").Int()
		m.CachedTokens = um.Get("cachedContentTokenCount").Int()
		m.OutputTokens = um.Get("candidatesTokenCount").Int()
		m.ThinkingTokens = um.Get("thoughtsTokenCount").Int()
		for _, det := range um.Get("promptTokensDetails").Array() {
			if strings.EqualFold(det.Get("modality").String(), "AUDIO") {
				m.AudioInputTokens += det.Get("tokenCount").Int()
			}
		}
		for _, det := range um.Get("candidatesTokensDetails").Array() {
			if strings.EqualFold(det.Get("modality").String(), "VIDEO") {
				m.VideoOutputTokens += det.Get("tokenCount").Int()
			}
		}
		if st := strings.TrimSpace(um.Get("trafficType").String()); st != "" {
			m.ServiceTier = st
		}
		if gq := root.Get("candidates.0.groundingMetadata.webSearchQueries"); gq.IsArray() {
			m.GroundingQueries = int64(len(gq.Array()))
		}
		return m
	}

	// 2. Google Interactions API format (`usage` or `interaction.usage`)
	iu := root.Get("usage")
	if !iu.Exists() {
		iu = root.Get("interaction.usage")
	}
	if iu.Exists() {
		if v := iu.Get("total_input_tokens").Int(); v > 0 {
			m.PromptTokens = v
		} else if v := iu.Get("prompt_tokens").Int(); v > 0 {
			// OpenAI-compatible response
			m.PromptTokens = v
		}
		if v := iu.Get("total_cached_tokens").Int(); v > 0 {
			m.CachedTokens = v
		} else if v := iu.Get("prompt_tokens_details.cached_tokens").Int(); v > 0 {
			m.CachedTokens = v
		}
		if v := iu.Get("total_output_tokens").Int(); v > 0 {
			m.OutputTokens = v
		} else if v := iu.Get("completion_tokens").Int(); v > 0 {
			m.OutputTokens = v
		}
		if v := iu.Get("total_thought_tokens").Int(); v > 0 {
			m.ThinkingTokens = v
		} else if v := iu.Get("completion_tokens_details.reasoning_tokens").Int(); v > 0 {
			m.ThinkingTokens = v
		}
		if v := iu.Get("total_tool_use_tokens").Int(); v > 0 {
			m.PromptTokens += v
		}
		for _, det := range iu.Get("output_tokens_by_modality").Array() {
			if strings.EqualFold(det.Get("modality").String(), "video") {
				m.VideoOutputTokens += det.Get("tokens").Int()
			}
		}
	}

	return m
}

func mergeUsage(dst *catalog.UsageMetrics, src catalog.UsageMetrics) {
	if src.PromptTokens > dst.PromptTokens {
		dst.PromptTokens = src.PromptTokens
	}
	if src.CachedTokens > dst.CachedTokens {
		dst.CachedTokens = src.CachedTokens
	}
	if src.CacheWriteTokens > dst.CacheWriteTokens {
		dst.CacheWriteTokens = src.CacheWriteTokens
	}
	if src.AudioInputTokens > dst.AudioInputTokens {
		dst.AudioInputTokens = src.AudioInputTokens
	}
	if src.OutputTokens > dst.OutputTokens {
		dst.OutputTokens = src.OutputTokens
	}
	if src.VideoOutputTokens > dst.VideoOutputTokens {
		dst.VideoOutputTokens = src.VideoOutputTokens
	}
	if src.ThinkingTokens > dst.ThinkingTokens {
		dst.ThinkingTokens = src.ThinkingTokens
	}
	if src.GroundingQueries > dst.GroundingQueries {
		dst.GroundingQueries = src.GroundingQueries
	}
	if st := strings.TrimSpace(src.ServiceTier); st != "" {
		dst.ServiceTier = st
	}
}
