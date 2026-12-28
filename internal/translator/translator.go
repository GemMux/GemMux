// Package translator defines the pluggable cross-protocol translation interface
// for GemMux (Anthropic Messages, OpenAI Responses, OpenAI Chat <-> Gemini /
// Interactions). It decouples state resolution (IDResolver -> internal/affinity)
// and model capabilities (ModelCapabilityLookup -> internal/catalog), and ships
// with a working built-in translator so v0.1 runs end-to-end while also offering
// a drop-in adapter for github.com/gemmux/cpa-translator.
package translator

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/tidwall/gjson"

	"github.com/gemmux/gemmux-sdk/vertexnorm"
)

// IDResolver maps client synthetic response IDs to upstream Google interaction IDs.
type IDResolver interface {
	ResolvePreviousResponseID(id string) (upstreamID string, ok bool)
}

// ModelCapabilityLookup queries GemMux's catalog for model feature flags.
type ModelCapabilityLookup interface {
	SupportsInteractions(model string) bool
}

// StreamTranslator converts upstream SSE data chunks into downstream protocol SSE events.
type StreamTranslator interface {
	TranslateChunk(upstreamData []byte) ([][]byte, error)
	Flush() ([][]byte, error)
}

// Engine translates requests and streaming/non-streaming responses across protocols.
type Engine interface {
	TranslateRequest(ctx context.Context, from, to vertexnorm.Protocol, upstreamModel string, rawReq []byte, stream bool) ([]byte, error)
	TranslateNonStreamResponse(ctx context.Context, from, to vertexnorm.Protocol, requestedModel, upstreamModel string, rawReq, translatedReq, upstreamResp []byte) ([]byte, error)
	NewStreamTranslator(from, to vertexnorm.Protocol, requestedModel, upstreamModel string, rawReq, translatedReq []byte) StreamTranslator
}

// BuiltinEngine provides a clean, zero-external-dep baseline translator for
// Anthropic /v1/messages, OpenAI /v1/responses, and OpenAI /v1/chat/completions
// onto Google Gemini :generateContent and Interactions until swapped with
// github.com/gemmux/cpa-translator (build tag `cpa_translator`).
type BuiltinEngine struct {
	IDResolver   IDResolver
	Capabilities ModelCapabilityLookup
}

// NewDefaultEngine returns the active translator engine.
func NewDefaultEngine(resolver IDResolver, caps ModelCapabilityLookup) Engine {
	return newEngine(resolver, caps)
}

func (e *BuiltinEngine) TranslateRequest(_ context.Context, from, to vertexnorm.Protocol, upstreamModel string, rawReq []byte, stream bool) ([]byte, error) {
	if from == to {
		return rawReq, nil
	}
	switch {
	case from == vertexnorm.ProtocolAnthropic && to == vertexnorm.ProtocolGemini:
		return claudeToGeminiRequest(rawReq)
	case from == vertexnorm.ProtocolOpenAI && to == vertexnorm.ProtocolGemini:
		return openaiChatToGeminiRequest(rawReq)
	case from == vertexnorm.ProtocolOpenAIResponses && to == vertexnorm.ProtocolInteractions:
		return e.openaiResponsesToInteractionsRequest(upstreamModel, rawReq, stream)
	case from == vertexnorm.ProtocolOpenAIResponses && to == vertexnorm.ProtocolGemini:
		return openaiResponsesToGeminiRequest(rawReq)
	default:
		return nil, fmt.Errorf("translator: unsupported request pair %s -> %s", from, to)
	}
}

func (e *BuiltinEngine) TranslateNonStreamResponse(_ context.Context, from, to vertexnorm.Protocol, requestedModel, _ string, _, _, upstreamResp []byte) ([]byte, error) {
	if from == to {
		return upstreamResp, nil
	}
	switch {
	case from == vertexnorm.ProtocolAnthropic && to == vertexnorm.ProtocolGemini:
		return geminiToClaudeNonStream(requestedModel, upstreamResp)
	case from == vertexnorm.ProtocolOpenAI && to == vertexnorm.ProtocolGemini:
		return geminiToOpenAIChatNonStream(requestedModel, upstreamResp)
	case from == vertexnorm.ProtocolOpenAIResponses && to == vertexnorm.ProtocolInteractions:
		return interactionsToOpenAIResponsesNonStream(requestedModel, upstreamResp)
	case from == vertexnorm.ProtocolOpenAIResponses && to == vertexnorm.ProtocolGemini:
		return geminiToOpenAIResponsesNonStream(requestedModel, upstreamResp)
	default:
		return upstreamResp, nil
	}
}

func (e *BuiltinEngine) NewStreamTranslator(from, to vertexnorm.Protocol, requestedModel, _ string, _, _ []byte) StreamTranslator {
	return &builtinStreamTranslator{
		from:           from,
		to:             to,
		requestedModel: requestedModel,
		msgID:          "msg_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:20],
		respID:         "resp_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:20],
		chatID:         "chatcmpl-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:20],
	}
}

// --- Anthropic Messages -> Gemini :generateContent ---

func claudeToGeminiRequest(raw []byte) ([]byte, error) {
	var in struct {
		System      any     `json:"system"`
		Messages    []any   `json:"messages"`
		MaxTokens   int     `json:"max_tokens"`
		Temperature *float64 `json:"temperature"`
		TopP        *float64 `json:"top_p"`
		StopSeqs    []string `json:"stop_sequences"`
		Tools       []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			InputSchema any    `json:"input_schema"`
		} `json:"tools"`
		Thinking *struct {
			Type         string `json:"type"`
			BudgetTokens int    `json:"budget_tokens"`
		} `json:"thinking"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, fmt.Errorf("parse anthropic request: %w", err)
	}

	out := map[string]any{}

	// System instruction
	if sysParts := extractClaudeSystem(in.System); len(sysParts) > 0 {
		out["systemInstruction"] = map[string]any{"parts": sysParts}
	}

	// Messages -> contents
	contents := make([]map[string]any, 0, len(in.Messages))
	toolNameByID := make(map[string]string)
	for _, mAny := range in.Messages {
		m, ok := mAny.(map[string]any)
		if !ok {
			continue
		}
		role, _ := m["role"].(string)
		gRole := "user"
		if role == "assistant" {
			gRole = "model"
		}
		parts := convertClaudeContentToParts(m["content"], toolNameByID)
		if len(parts) > 0 {
			contents = append(contents, map[string]any{
				"role":  gRole,
				"parts": parts,
			})
		}
	}
	out["contents"] = contents

	// Generation config
	genCfg := map[string]any{}
	if in.MaxTokens > 0 {
		genCfg["maxOutputTokens"] = in.MaxTokens
	}
	if in.Temperature != nil {
		genCfg["temperature"] = *in.Temperature
	}
	if in.TopP != nil {
		genCfg["topP"] = *in.TopP
	}
	if len(in.StopSeqs) > 0 {
		genCfg["stopSequences"] = in.StopSeqs
	}
	if in.Thinking != nil && in.Thinking.Type == "enabled" {
		tc := map[string]any{"includeThoughts": true}
		if in.Thinking.BudgetTokens > 0 {
			tc["thinkingBudget"] = in.Thinking.BudgetTokens
		}
		genCfg["thinkingConfig"] = tc
	}
	if len(genCfg) > 0 {
		out["generationConfig"] = genCfg
	}

	// Tools
	if len(in.Tools) > 0 {
		decls := make([]map[string]any, 0, len(in.Tools))
		for _, t := range in.Tools {
			d := map[string]any{
				"name":        t.Name,
				"description": t.Description,
			}
			if t.InputSchema != nil {
				d["parameters"] = sanitizeGeminiSchema(t.InputSchema)
			}
			decls = append(decls, d)
		}
		out["tools"] = []map[string]any{{"functionDeclarations": decls}}
	}

	return json.Marshal(out)
}

func extractClaudeSystem(sys any) []map[string]any {
	switch v := sys.(type) {
	case string:
		if strings.TrimSpace(v) != "" {
			return []map[string]any{{"text": v}}
		}
	case []any:
		var parts []map[string]any
		for _, item := range v {
			if m, ok := item.(map[string]any); ok {
				if txt, _ := m["text"].(string); txt != "" {
					parts = append(parts, map[string]any{"text": txt})
				}
			}
		}
		return parts
	}
	return nil
}

func convertClaudeContentToParts(content any, toolNameByID map[string]string) []map[string]any {
	switch v := content.(type) {
	case string:
		if v == "" {
			return nil
		}
		return []map[string]any{{"text": v}}
	case []any:
		parts := make([]map[string]any, 0, len(v))
		for _, item := range v {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			switch m["type"] {
			case "text":
				if txt, _ := m["text"].(string); txt != "" {
					parts = append(parts, map[string]any{"text": txt})
				}
			case "thinking":
				p := map[string]any{"thought": true}
				if txt, _ := m["thinking"].(string); txt != "" {
					p["text"] = txt
				}
				if sig, _ := m["signature"].(string); sig != "" {
					p["thoughtSignature"] = sig
				}
				parts = append(parts, p)
			case "image":
				if src, ok := m["source"].(map[string]any); ok && src["type"] == "base64" {
					parts = append(parts, map[string]any{
						"inlineData": map[string]any{
							"mimeType": src["media_type"],
							"data":     src["data"],
						},
					})
				}
			case "tool_use":
				id, _ := m["id"].(string)
				name, _ := m["name"].(string)
				if id != "" && name != "" {
					toolNameByID[id] = name
				}
				fc := map[string]any{
					"name": name,
					"args": m["input"],
				}
				if id != "" {
					fc["id"] = id
				}
				parts = append(parts, map[string]any{"functionCall": fc})
			case "tool_result":
				callID, _ := m["tool_use_id"].(string)
				name := toolNameByID[callID]
				if name == "" {
					name = "tool"
				}
				resText := extractToolResultText(m["content"])
				fr := map[string]any{
					"name":     name,
					"response": map[string]any{"result": resText},
				}
				if callID != "" {
					fr["id"] = callID
				}
				parts = append(parts, map[string]any{"functionResponse": fr})
			}
		}
		return parts
	}
	return nil
}

func extractToolResultText(c any) string {
	switch v := c.(type) {
	case string:
		return v
	case []any:
		var sb strings.Builder
		for _, item := range v {
			if m, ok := item.(map[string]any); ok {
				if txt, _ := m["text"].(string); txt != "" {
					sb.WriteString(txt)
				}
			}
		}
		return sb.String()
	default:
		b, _ := json.Marshal(c)
		return string(b)
	}
}

func sanitizeGeminiSchema(schema any) any {
	m, ok := schema.(map[string]any)
	if !ok {
		return schema
	}
	cleaned := make(map[string]any, len(m))
	for k, v := range m {
		// Remove JSON Schema keywords that Gemini's OpenAPI subset rejects.
		if k == "$schema" || k == "additionalProperties" {
			continue
		}
		if k == "properties" {
			if props, ok := v.(map[string]any); ok {
				cp := make(map[string]any, len(props))
				for pk, pv := range props {
					cp[pk] = sanitizeGeminiSchema(pv)
				}
				cleaned[k] = cp
				continue
			}
		}
		if k == "items" {
			cleaned[k] = sanitizeGeminiSchema(v)
			continue
		}
		cleaned[k] = v
	}
	return cleaned
}

func geminiToClaudeNonStream(requestedModel string, raw []byte) ([]byte, error) {
	root := gjson.ParseBytes(raw)
	cand := root.Get("candidates.0")
	contentBlocks := make([]map[string]any, 0)
	stopReason := "end_turn"

	for _, part := range cand.Get("content.parts").Array() {
		if part.Get("thought").Bool() {
			blk := map[string]any{
				"type":     "thinking",
				"thinking": part.Get("text").String(),
			}
			if sig := part.Get("thoughtSignature").String(); sig != "" {
				blk["signature"] = sig
			}
			contentBlocks = append(contentBlocks, blk)
			continue
		}
		if txt := part.Get("text"); txt.Exists() {
			contentBlocks = append(contentBlocks, map[string]any{
				"type": "text",
				"text": txt.String(),
			})
		}
		if fc := part.Get("functionCall"); fc.Exists() {
			stopReason = "tool_use"
			callID := fc.Get("id").String()
			if callID == "" {
				callID = "toolu_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
			}
			var args any
			_ = json.Unmarshal([]byte(fc.Get("args").Raw), &args)
			if args == nil {
				args = map[string]any{}
			}
			contentBlocks = append(contentBlocks, map[string]any{
				"type":  "tool_use",
				"id":    callID,
				"name":  fc.Get("name").String(),
				"input": args,
			})
		}
	}

	if fr := cand.Get("finishReason").String(); fr == "MAX_TOKENS" {
		stopReason = "max_tokens"
	}

	promptTok := root.Get("usageMetadata.promptTokenCount").Int()
	cachedTok := root.Get("usageMetadata.cachedContentTokenCount").Int()
	outTok := root.Get("usageMetadata.candidatesTokenCount").Int() + root.Get("usageMetadata.thoughtsTokenCount").Int()

	resp := map[string]any{
		"id":            "msg_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:20],
		"type":          "message",
		"role":          "assistant",
		"model":         requestedModel,
		"content":       contentBlocks,
		"stop_reason":   stopReason,
		"stop_sequence": nil,
		"usage": map[string]any{
			"input_tokens":              promptTok - cachedTok,
			"cache_read_input_tokens":   cachedTok,
			"output_tokens":             outTok,
		},
	}
	return json.Marshal(resp)
}

// --- OpenAI Chat Completions -> Gemini :generateContent (Smart Dual-Mode Fallback) ---

func openaiChatToGeminiRequest(raw []byte) ([]byte, error) {
	var in struct {
		Messages        []map[string]any `json:"messages"`
		MaxTokens       int              `json:"max_tokens"`
		MaxCompletion   int              `json:"max_completion_tokens"`
		Temperature     *float64         `json:"temperature"`
		TopP            *float64         `json:"top_p"`
		ReasoningEffort string           `json:"reasoning_effort"`
		Tools           []map[string]any `json:"tools"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, fmt.Errorf("parse openai chat request: %w", err)
	}

	out := map[string]any{}
	var sysParts []map[string]any
	var contents []map[string]any
	toolNameByID := make(map[string]string)

	for _, msg := range in.Messages {
		role, _ := msg["role"].(string)
		if role == "system" || role == "developer" {
			if txt, ok := msg["content"].(string); ok && txt != "" {
				sysParts = append(sysParts, map[string]any{"text": txt})
			}
			continue
		}
		if role == "tool" {
			callID, _ := msg["tool_call_id"].(string)
			name := toolNameByID[callID]
			if name == "" {
				name = "tool"
			}
			txt, _ := msg["content"].(string)
			contents = append(contents, map[string]any{
				"role": "user",
				"parts": []map[string]any{{
					"functionResponse": map[string]any{
						"id":       callID,
						"name":     name,
						"response": map[string]any{"result": txt},
					},
				}},
			})
			continue
		}

		gRole := "user"
		if role == "assistant" {
			gRole = "model"
		}
		parts := convertOpenAIContentToParts(msg["content"])
		if tcs, ok := msg["tool_calls"].([]any); ok {
			for _, tcAny := range tcs {
				tc, ok := tcAny.(map[string]any)
				if !ok {
					continue
				}
				id, _ := tc["id"].(string)
				fn, _ := tc["function"].(map[string]any)
				if fn == nil {
					continue
				}
				name, _ := fn["name"].(string)
				if id != "" && name != "" {
					toolNameByID[id] = name
				}
				var args any = map[string]any{}
				if argStr, ok := fn["arguments"].(string); ok && argStr != "" {
					_ = json.Unmarshal([]byte(argStr), &args)
				}
				parts = append(parts, map[string]any{
					"functionCall": map[string]any{
						"id":   id,
						"name": name,
						"args": args,
					},
				})
			}
		}
		if len(parts) > 0 {
			contents = append(contents, map[string]any{"role": gRole, "parts": parts})
		}
	}

	if len(sysParts) > 0 {
		out["systemInstruction"] = map[string]any{"parts": sysParts}
	}
	out["contents"] = contents

	genCfg := map[string]any{}
	if in.MaxCompletion > 0 {
		genCfg["maxOutputTokens"] = in.MaxCompletion
	} else if in.MaxTokens > 0 {
		genCfg["maxOutputTokens"] = in.MaxTokens
	}
	if in.Temperature != nil {
		genCfg["temperature"] = *in.Temperature
	}
	if in.TopP != nil {
		genCfg["topP"] = *in.TopP
	}
	if in.ReasoningEffort != "" {
		genCfg["thinkingConfig"] = map[string]any{
			"thinkingLevel": strings.ToLower(in.ReasoningEffort),
		}
	}
	if len(genCfg) > 0 {
		out["generationConfig"] = genCfg
	}

	if len(in.Tools) > 0 {
		var decls []map[string]any
		for _, t := range in.Tools {
			if fn, ok := t["function"].(map[string]any); ok {
				d := map[string]any{
					"name":        fn["name"],
					"description": fn["description"],
				}
				if params := fn["parameters"]; params != nil {
					d["parameters"] = sanitizeGeminiSchema(params)
				}
				decls = append(decls, d)
			}
		}
		if len(decls) > 0 {
			out["tools"] = []map[string]any{{"functionDeclarations": decls}}
		}
	}

	return json.Marshal(out)
}

func convertOpenAIContentToParts(content any) []map[string]any {
	switch v := content.(type) {
	case string:
		if v == "" {
			return nil
		}
		return []map[string]any{{"text": v}}
	case []any:
		var parts []map[string]any
		for _, item := range v {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			switch m["type"] {
			case "text":
				if txt, _ := m["text"].(string); txt != "" {
					parts = append(parts, map[string]any{"text": txt})
				}
			case "image_url":
				if iu, ok := m["image_url"].(map[string]any); ok {
					u, _ := iu["url"].(string)
					if strings.HasPrefix(u, "data:") {
						if comma := strings.IndexByte(u, ','); comma > 0 {
							meta := strings.TrimPrefix(u[:comma], "data:")
							mime := strings.Split(meta, ";")[0]
							parts = append(parts, map[string]any{
								"inlineData": map[string]any{
									"mimeType": mime,
									"data":     u[comma+1:],
								},
							})
						}
					} else if u != "" {
						parts = append(parts, map[string]any{
							"fileData": map[string]any{"fileUri": u},
						})
					}
				}
			}
		}
		return parts
	}
	return nil
}

func geminiToOpenAIChatNonStream(requestedModel string, raw []byte) ([]byte, error) {
	root := gjson.ParseBytes(raw)
	cand := root.Get("candidates.0")
	var textBuf strings.Builder
	var toolCalls []map[string]any

	for _, part := range cand.Get("content.parts").Array() {
		if part.Get("thought").Bool() {
			continue
		}
		if txt := part.Get("text"); txt.Exists() {
			textBuf.WriteString(txt.String())
		}
		if fc := part.Get("functionCall"); fc.Exists() {
			id := fc.Get("id").String()
			if id == "" {
				id = "call_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
			}
			toolCalls = append(toolCalls, map[string]any{
				"id":   id,
				"type": "function",
				"function": map[string]any{
					"name":      fc.Get("name").String(),
					"arguments": fc.Get("args").Raw,
				},
			})
		}
	}

	finishReason := "stop"
	if len(toolCalls) > 0 {
		finishReason = "tool_calls"
	} else if cand.Get("finishReason").String() == "MAX_TOKENS" {
		finishReason = "length"
	}

	msg := map[string]any{
		"role":    "assistant",
		"content": textBuf.String(),
	}
	if len(toolCalls) > 0 {
		msg["tool_calls"] = toolCalls
	}

	promptTok := root.Get("usageMetadata.promptTokenCount").Int()
	compTok := root.Get("usageMetadata.candidatesTokenCount").Int() + root.Get("usageMetadata.thoughtsTokenCount").Int()

	resp := map[string]any{
		"id":      "chatcmpl-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:20],
		"object":  "chat.completion",
		"created": time.Now().Unix(),
		"model":   requestedModel,
		"choices": []map[string]any{{
			"index":         0,
			"message":       msg,
			"finish_reason": finishReason,
		}},
		"usage": map[string]any{
			"prompt_tokens":     promptTok,
			"completion_tokens": compTok,
			"total_tokens":      promptTok + compTok,
		},
	}
	return json.Marshal(resp)
}

// --- OpenAI /v1/responses <-> Google Interactions / Gemini ---

func (e *BuiltinEngine) openaiResponsesToInteractionsRequest(upstreamModel string, raw []byte, stream bool) ([]byte, error) {
	var in map[string]any
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, fmt.Errorf("parse openai responses request: %w", err)
	}
	out := map[string]any{
		"model": upstreamModel,
	}
	if stream {
		out["stream"] = true
	}
	if instr, ok := in["instructions"].(string); ok && instr != "" {
		out["system_instruction"] = instr
	}
	if prevID, ok := in["previous_response_id"].(string); ok && prevID != "" {
		if e.IDResolver != nil {
			if resolved, found := e.IDResolver.ResolvePreviousResponseID(prevID); found {
				prevID = resolved
			}
		}
		out["previous_interaction_id"] = prevID
	}
	if st, ok := in["service_tier"].(string); ok && st != "" {
		out["service_tier"] = st
	}
	if bg, ok := in["background"].(bool); ok && bg {
		out["background"] = true
	}
	if store, ok := in["store"].(bool); ok {
		out["store"] = store
	}
	if inp, ok := in["input"]; ok {
		out["input"] = inp
	}
	return json.Marshal(out)
}

func openaiResponsesToGeminiRequest(raw []byte) ([]byte, error) {
	root := gjson.ParseBytes(raw)
	out := map[string]any{}
	if instr := root.Get("instructions").String(); instr != "" {
		out["systemInstruction"] = map[string]any{"parts": []map[string]any{{"text": instr}}}
	}
	inp := root.Get("input")
	var contents []map[string]any
	if inp.Type == gjson.String {
		contents = append(contents, map[string]any{
			"role":  "user",
			"parts": []map[string]any{{"text": inp.String()}},
		})
	} else if inp.IsArray() {
		for _, item := range inp.Array() {
			role := item.Get("role").String()
			gRole := "user"
			if role == "assistant" {
				gRole = "model"
			}
			var parts []map[string]any
			c := item.Get("content")
			if c.Type == gjson.String {
				parts = append(parts, map[string]any{"text": c.String()})
			} else if c.IsArray() {
				for _, sub := range c.Array() {
					if txt := sub.Get("text").String(); txt != "" {
						parts = append(parts, map[string]any{"text": txt})
					}
				}
			}
			if len(parts) > 0 {
				contents = append(contents, map[string]any{"role": gRole, "parts": parts})
			}
		}
	}
	out["contents"] = contents
	return json.Marshal(out)
}

func interactionsToOpenAIResponsesNonStream(requestedModel string, raw []byte) ([]byte, error) {
	root := gjson.ParseBytes(raw)
	id := root.Get("id").String()
	if id == "" {
		id = "resp_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:20]
	}
	var textBuf strings.Builder
	for _, outItem := range root.Get("outputs").Array() {
		if txt := outItem.Get("text").String(); txt != "" {
			textBuf.WriteString(txt)
		}
	}
	for _, step := range root.Get("steps").Array() {
		if step.Get("type").String() == "model_output" {
			for _, c := range step.Get("content").Array() {
				if c.Get("type").String() == "text" {
					textBuf.WriteString(c.Get("text").String())
				}
			}
		}
	}

	resp := map[string]any{
		"id":         id,
		"object":     "response",
		"created_at": time.Now().Unix(),
		"status":     mapInteractionStatus(root.Get("status").String()),
		"model":      requestedModel,
		"output": []map[string]any{{
			"id":     "msg_" + id,
			"type":   "message",
			"status": "completed",
			"role":   "assistant",
			"content": []map[string]any{{
				"type": "output_text",
				"text": textBuf.String(),
			}},
		}},
		"usage": map[string]any{
			"input_tokens":  root.Get("usage.total_input_tokens").Int(),
			"output_tokens": root.Get("usage.total_output_tokens").Int(),
			"total_tokens":  root.Get("usage.total_tokens").Int(),
		},
	}
	return json.Marshal(resp)
}

func geminiToOpenAIResponsesNonStream(requestedModel string, raw []byte) ([]byte, error) {
	root := gjson.ParseBytes(raw)
	var textBuf strings.Builder
	for _, p := range root.Get("candidates.0.content.parts").Array() {
		if !p.Get("thought").Bool() {
			textBuf.WriteString(p.Get("text").String())
		}
	}
	id := "resp_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:20]
	inTok := root.Get("usageMetadata.promptTokenCount").Int()
	outTok := root.Get("usageMetadata.candidatesTokenCount").Int() + root.Get("usageMetadata.thoughtsTokenCount").Int()
	resp := map[string]any{
		"id":         id,
		"object":     "response",
		"created_at": time.Now().Unix(),
		"status":     "completed",
		"model":      requestedModel,
		"output": []map[string]any{{
			"id":     "msg_" + id,
			"type":   "message",
			"status": "completed",
			"role":   "assistant",
			"content": []map[string]any{{
				"type": "output_text",
				"text": textBuf.String(),
			}},
		}},
		"usage": map[string]any{
			"input_tokens":  inTok,
			"output_tokens": outTok,
			"total_tokens":  inTok + outTok,
		},
	}
	return json.Marshal(resp)
}

func mapInteractionStatus(s string) string {
	switch s {
	case "in_progress", "queued":
		return "in_progress"
	case "failed":
		return "failed"
	case "cancelled":
		return "cancelled"
	default:
		return "completed"
	}
}

// --- Streaming SSE Translator ---

type builtinStreamTranslator struct {
	from           vertexnorm.Protocol
	to             vertexnorm.Protocol
	requestedModel string
	msgID          string
	respID         string
	chatID         string
	started        bool
	textBlockOpen  bool
	outTokens      int64
}

func (st *builtinStreamTranslator) TranslateChunk(upstreamData []byte) ([][]byte, error) {
	trimmed := bytes.TrimSpace(upstreamData)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("[DONE]")) {
		return nil, nil
	}

	switch st.from {
	case vertexnorm.ProtocolAnthropic:
		return st.translateGeminiChunkToClaude(trimmed)
	case vertexnorm.ProtocolOpenAI:
		return st.translateGeminiChunkToOpenAIChat(trimmed)
	case vertexnorm.ProtocolOpenAIResponses:
		return st.translateChunkToOpenAIResponses(trimmed)
	default:
		return [][]byte{formatSSE("", trimmed)}, nil
	}
}

func (st *builtinStreamTranslator) Flush() ([][]byte, error) {
	switch st.from {
	case vertexnorm.ProtocolAnthropic:
		var out [][]byte
		if !st.started {
			out = append(out, st.claudeMessageStart(0))
			st.started = true
		}
		if st.textBlockOpen {
			out = append(out, formatSSE("content_block_stop", []byte(`{"type":"content_block_stop","index":0}`)))
			st.textBlockOpen = false
		}
		delta, _ := json.Marshal(map[string]any{
			"type":  "message_delta",
			"delta": map[string]any{"stop_reason": "end_turn", "stop_sequence": nil},
			"usage": map[string]any{"output_tokens": st.outTokens},
		})
		out = append(out, formatSSE("message_delta", delta))
		out = append(out, formatSSE("message_stop", []byte(`{"type":"message_stop"}`)))
		return out, nil
	case vertexnorm.ProtocolOpenAI:
		return [][]byte{[]byte("data: [DONE]\n\n")}, nil
	case vertexnorm.ProtocolOpenAIResponses:
		done, _ := json.Marshal(map[string]any{
			"type": "response.completed",
			"response": map[string]any{
				"id":     st.respID,
				"object": "response",
				"status": "completed",
				"model":  st.requestedModel,
			},
		})
		return [][]byte{formatSSE("response.completed", done)}, nil
	default:
		return nil, nil
	}
}

func (st *builtinStreamTranslator) claudeMessageStart(inTok int64) []byte {
	ev, _ := json.Marshal(map[string]any{
		"type": "message_start",
		"message": map[string]any{
			"id":      st.msgID,
			"type":    "message",
			"role":    "assistant",
			"model":   st.requestedModel,
			"content": []any{},
			"usage":   map[string]any{"input_tokens": inTok, "output_tokens": 0},
		},
	})
	return formatSSE("message_start", ev)
}

func (st *builtinStreamTranslator) translateGeminiChunkToClaude(raw []byte) ([][]byte, error) {
	root := gjson.ParseBytes(raw)
	var events [][]byte
	inTok := root.Get("usageMetadata.promptTokenCount").Int()
	if ot := root.Get("usageMetadata.candidatesTokenCount").Int() + root.Get("usageMetadata.thoughtsTokenCount").Int(); ot > 0 {
		st.outTokens = ot
	}

	if !st.started {
		st.started = true
		events = append(events, st.claudeMessageStart(inTok))
	}

	for _, part := range root.Get("candidates.0.content.parts").Array() {
		if part.Get("thought").Bool() {
			continue
		}
		if txt := part.Get("text").String(); txt != "" {
			if !st.textBlockOpen {
				st.textBlockOpen = true
				events = append(events, formatSSE("content_block_start", []byte(`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`)))
			}
			d, _ := json.Marshal(map[string]any{
				"type":  "content_block_delta",
				"index": 0,
				"delta": map[string]any{"type": "text_delta", "text": txt},
			})
			events = append(events, formatSSE("content_block_delta", d))
		}
	}
	return events, nil
}

func (st *builtinStreamTranslator) translateGeminiChunkToOpenAIChat(raw []byte) ([][]byte, error) {
	root := gjson.ParseBytes(raw)
	var txtBuf strings.Builder
	for _, part := range root.Get("candidates.0.content.parts").Array() {
		if !part.Get("thought").Bool() {
			txtBuf.WriteString(part.Get("text").String())
		}
	}
	var finish any
	if fr := root.Get("candidates.0.finishReason").String(); fr != "" && fr != "FINISH_REASON_UNSPECIFIED" {
		if fr == "MAX_TOKENS" {
			finish = "length"
		} else {
			finish = "stop"
		}
	}
	if txtBuf.Len() == 0 && finish == nil {
		return nil, nil
	}
	chunk, _ := json.Marshal(map[string]any{
		"id":      st.chatID,
		"object":  "chat.completion.chunk",
		"created": time.Now().Unix(),
		"model":   st.requestedModel,
		"choices": []map[string]any{{
			"index":         0,
			"delta":         map[string]any{"role": "assistant", "content": txtBuf.String()},
			"finish_reason": finish,
		}},
	})
	return [][]byte{formatSSE("", chunk)}, nil
}

func (st *builtinStreamTranslator) translateChunkToOpenAIResponses(raw []byte) ([][]byte, error) {
	root := gjson.ParseBytes(raw)
	var deltaText string
	if st.to == vertexnorm.ProtocolInteractions {
		if id := root.Get("interaction.id").String(); id != "" {
			st.respID = id
		}
		if root.Get("delta.type").String() == "text" {
			deltaText = root.Get("delta.text").String()
		}
	} else {
		for _, p := range root.Get("candidates.0.content.parts").Array() {
			if !p.Get("thought").Bool() {
				deltaText += p.Get("text").String()
			}
		}
	}
	if deltaText == "" {
		return nil, nil
	}
	ev, _ := json.Marshal(map[string]any{
		"type":  "response.output_text.delta",
		"delta": deltaText,
	})
	return [][]byte{formatSSE("response.output_text.delta", ev)}, nil
}

func formatSSE(event string, data []byte) []byte {
	var b bytes.Buffer
	if event != "" {
		b.WriteString("event: ")
		b.WriteString(event)
		b.WriteByte('\n')
	}
	b.WriteString("data: ")
	b.Write(data)
	b.WriteString("\n\n")
	return b.Bytes()
}
