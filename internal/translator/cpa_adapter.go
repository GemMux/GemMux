//go:build !standalone_translator

// Default production adapter backed by github.com/gemmux/cpa-translator
// (pruned MIT fork of router-for-me/CLIProxyAPI retaining ONLY Google Gemini &
// Interactions upstream translators).
package translator

import (
	"context"
	"fmt"

	cpatranslator "github.com/gemmux/cpa-translator/sdk/translator"
	"github.com/gemmux/cpa-translator/sdk/translator/builtin"

	"github.com/gemmux/gemmux-sdk/vertexnorm"
)

type cpaEngine struct {
	resolver IDResolver
	caps     ModelCapabilityLookup
}

func newEngine(resolver IDResolver, caps ModelCapabilityLookup) Engine {
	// Ensure builtin Google translators are registered and wire GemMux's durable
	// memory-LRU + SQLite WAL affinity resolver into OpenAI Responses <-> Interactions.
	_ = builtin.Registry()
	if resolver != nil {
		builtin.SetExternalPreviousResponseResolver(resolver.ResolvePreviousResponseID)
	}
	return &cpaEngine{resolver: resolver, caps: caps}
}

func mapFormat(p vertexnorm.Protocol) cpatranslator.Format {
	switch p {
	case vertexnorm.ProtocolAnthropic:
		return cpatranslator.FormatClaude
	case vertexnorm.ProtocolOpenAI:
		return cpatranslator.FormatOpenAI
	case vertexnorm.ProtocolOpenAIResponses:
		return cpatranslator.FormatOpenAIResponse
	case vertexnorm.ProtocolInteractions:
		return cpatranslator.FormatInteractions
	default:
		return cpatranslator.FormatGemini
	}
}

func (c *cpaEngine) TranslateRequest(_ context.Context, from, to vertexnorm.Protocol, upstreamModel string, rawReq []byte, stream bool) ([]byte, error) {
	if from == to {
		return rawReq, nil
	}
	out := cpatranslator.TranslateRequestByFormatName(mapFormat(from), mapFormat(to), upstreamModel, rawReq, stream)
	if len(out) == 0 {
		return nil, fmt.Errorf("cpa-translator returned empty payload for %s -> %s", from, to)
	}
	return out, nil
}

func (c *cpaEngine) TranslateNonStreamResponse(ctx context.Context, from, to vertexnorm.Protocol, requestedModel, upstreamModel string, rawReq, translatedReq, upstreamResp []byte) ([]byte, error) {
	if from == to {
		return upstreamResp, nil
	}
	var param any
	modelLabel := requestedModel
	if modelLabel == "" {
		modelLabel = upstreamModel
	}
	out := cpatranslator.TranslateNonStreamByFormatName(ctx, mapFormat(to), mapFormat(from), modelLabel, rawReq, translatedReq, upstreamResp, &param)
	if len(out) == 0 {
		return nil, fmt.Errorf("cpa-translator returned empty non-stream response for %s -> %s", to, from)
	}
	if requestedModel != "" {
		if patched, changed, err := vertexnorm.ReplaceTopLevelStringField(out, "model", requestedModel); err == nil && changed {
			out = patched
		}
	}
	return out, nil
}

func (c *cpaEngine) NewStreamTranslator(from, to vertexnorm.Protocol, requestedModel, upstreamModel string, rawReq, translatedReq []byte) StreamTranslator {
	modelLabel := requestedModel
	if modelLabel == "" {
		modelLabel = upstreamModel
	}
	return &cpaStreamTranslator{
		from:           mapFormat(to),
		to:             mapFormat(from),
		requestedModel: requestedModel,
		modelLabel:     modelLabel,
		rawReq:         rawReq,
		translatedReq:  translatedReq,
	}
}

type cpaStreamTranslator struct {
	from, to       cpatranslator.Format
	requestedModel string
	modelLabel     string
	rawReq         []byte
	translatedReq  []byte
	param          any
}

func (s *cpaStreamTranslator) TranslateChunk(upstreamData []byte) ([][]byte, error) {
	// cpa-translator stream translators expect raw SSE line bytes ("data: {...}").
	line := append([]byte("data: "), upstreamData...)
	chunks := cpatranslator.TranslateStreamByFormatName(context.Background(), s.from, s.to, s.modelLabel, s.rawReq, s.translatedReq, line, &s.param)
	return chunks, nil
}

func (s *cpaStreamTranslator) Flush() ([][]byte, error) {
	chunks := cpatranslator.TranslateStreamByFormatName(context.Background(), s.from, s.to, s.modelLabel, s.rawReq, s.translatedReq, []byte("data: [DONE]"), &s.param)
	return chunks, nil
}
