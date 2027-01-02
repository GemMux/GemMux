// Package audio implements GemMux's /v1/audio/* endpoints:
//   - POST /v1/audio/transcriptions -> gemini-transcribe-1 (strictly locked to mode="verbatim")
//   - POST /v1/audio/translations   -> gemini-transcribe-1 (strictly locked to mode="verbatim", English target)
//   - POST /v1/audio/speech         -> gemini-3.8-flash-tts (24kHz PCM -> WAV/PCM)
//
// Files > 14 MiB automatically stream into internal/files (Store-and-Forward) so
// Whisper clients up to 8 hours work with zero client-side code changes.
package audio

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/gemmux/gemmux/internal/catalog"
	"github.com/gemmux/gemmux/internal/config"
	"github.com/gemmux/gemmux/internal/files"
	"github.com/gemmux/gemmux/internal/ledger"
	"github.com/gemmux/gemmux/internal/scheduler"
	"github.com/gemmux/gemmux/internal/upstream/aistudio"
	"github.com/gemmux/gemmux/internal/upstream/proxy"
	"github.com/gemmux/gemmux/internal/upstream/vertex"
	sdkaudio "github.com/gemmux/gemmux-sdk/audio"
	"github.com/gemmux/gemmux-sdk/resumable"
	"github.com/gemmux/gemmux-sdk/vertexnorm"
)

// Handler serves /v1/audio/transcriptions, /v1/audio/translations, and /v1/audio/speech.
type Handler struct {
	cfgMgr    *config.Manager
	catalog   *catalog.Catalog
	scheduler *scheduler.Scheduler
	ledger    *ledger.Ledger
	files     *files.Manager
	aistudio  *aistudio.Transport
	vertex    *vertex.Transport
}

// New constructs the Audio disguise handler.
func New(
	cfgMgr *config.Manager,
	cat *catalog.Catalog,
	sched *scheduler.Scheduler,
	led *ledger.Ledger,
	fm *files.Manager,
	ais *aistudio.Transport,
	vtx *vertex.Transport,
) *Handler {
	return &Handler{
		cfgMgr:    cfgMgr,
		catalog:   cat,
		scheduler: sched,
		ledger:    led,
		files:     fm,
		aistudio:  ais,
		vertex:    vtx,
	}
}

const (
	audioMetadataAllowanceBytes int64 = 1 << 20   // 1 MiB allowance for multipart metadata/boundaries
	maxAudioMultipartParts            = 32        // max total multipart fields per request
	maxAudioUnknownPartBytes    int64 = 64 << 10  // 64 KiB cap per unknown/ignored part
	maxAudioUnknownTotalBytes   int64 = 256 << 10 // 256 KiB total cap across all unknown parts
)

// HandleTranscribe handles POST /v1/audio/transcriptions and /v1/audio/translations.
func (h *Handler) HandleTranscribe(w http.ResponseWriter, r *http.Request, cfg *config.Config, tok *config.ClientToken, translateToEN bool) {
	startTime := time.Now()

	maxFileBytes := int64(2 << 30)
	if cfg != nil && cfg.Files.MaxFileBytes > 0 {
		maxFileBytes = cfg.Files.MaxFileBytes
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxFileBytes+audioMetadataAllowanceBytes)

	mr, err := r.MultipartReader()
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid multipart/form-data: "+err.Error())
		return
	}

	var (
		requestedModel        string
		languageISO           string
		responseFormat        = "json"
		audioMIME             string
		inlineAudio           []byte
		stagedFileURI         string
		stagedGmuxID          string
		partCount             int
		unknownBytesDiscarded int64
	)

	// Stream multipart parts without buffering giant recordings in RAM.
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			status := http.StatusBadRequest
			var maxBytesErr *http.MaxBytesError
			if errors.As(err, &maxBytesErr) {
				status = http.StatusRequestEntityTooLarge
			}
			writeOpenAIError(w, status, "read multipart field: "+err.Error())
			return
		}

		partCount++
		if partCount > maxAudioMultipartParts {
			_ = part.Close()
			writeOpenAIError(w, http.StatusBadRequest, fmt.Sprintf("too many multipart parts (max %d)", maxAudioMultipartParts))
			return
		}

		name := part.FormName()
		switch name {
		case "model":
			b, readErr := io.ReadAll(io.LimitReader(part, 256))
			if readErr != nil {
				_ = part.Close()
				status := http.StatusBadRequest
				var maxBytesErr *http.MaxBytesError
				if errors.As(readErr, &maxBytesErr) {
					status = http.StatusRequestEntityTooLarge
				}
				writeOpenAIError(w, status, "read multipart field: "+readErr.Error())
				return
			}
			requestedModel = strings.TrimSpace(string(b))
		case "language":
			b, readErr := io.ReadAll(io.LimitReader(part, 64))
			if readErr != nil {
				_ = part.Close()
				status := http.StatusBadRequest
				var maxBytesErr *http.MaxBytesError
				if errors.As(readErr, &maxBytesErr) {
					status = http.StatusRequestEntityTooLarge
				}
				writeOpenAIError(w, status, "read multipart field: "+readErr.Error())
				return
			}
			languageISO = strings.TrimSpace(string(b))
		case "response_format":
			b, readErr := io.ReadAll(io.LimitReader(part, 64))
			if readErr != nil {
				_ = part.Close()
				status := http.StatusBadRequest
				var maxBytesErr *http.MaxBytesError
				if errors.As(readErr, &maxBytesErr) {
					status = http.StatusRequestEntityTooLarge
				}
				writeOpenAIError(w, status, "read multipart field: "+readErr.Error())
				return
			}
			if v := strings.TrimSpace(string(b)); v != "" {
				responseFormat = v
			}
		case "file":
			if len(inlineAudio) > 0 || stagedFileURI != "" {
				_ = part.Close()
				writeOpenAIError(w, http.StatusBadRequest, "duplicate multipart field 'file'")
				return
			}
			filename := part.FileName()
			declMIME := part.Header.Get("Content-Type")
			if declMIME == "" || declMIME == "application/octet-stream" {
				if ext := filepath.Ext(filename); ext != "" {
					if guessed := mime.TypeByExtension(ext); guessed != "" {
						declMIME = guessed
					}
				}
			}
			// Read up to InlineAudioLimitBytes+1 to decide inline vs Store-and-Forward Files engine!
			buf := make([]byte, sdkaudio.InlineAudioLimitBytes+1)
			n, readErr := io.ReadFull(part, buf)
			if readErr != nil && readErr != io.EOF && readErr != io.ErrUnexpectedEOF {
				_ = part.Close()
				status := http.StatusBadRequest
				var maxBytesErr *http.MaxBytesError
				if errors.As(readErr, &maxBytesErr) {
					status = http.StatusRequestEntityTooLarge
				}
				writeOpenAIError(w, status, "read audio file: "+readErr.Error())
				return
			}
			head := buf[:n]

			// Always validate audio magic bytes & official Gemini MIME allowlist!
			verifiedMIME, vErr := resumable.ValidateMagicAndMIME(declMIME, head)
			if vErr != nil {
				_ = part.Close()
				writeOpenAIError(w, http.StatusUnsupportedMediaType, vErr.Error())
				return
			}
			audioMIME = verifiedMIME

			if n <= sdkaudio.InlineAudioLimitBytes && (readErr == io.EOF || readErr == io.ErrUnexpectedEOF) {
				inlineAudio = head
			} else {
				// > 14 MiB: transparently stream into Store-and-Forward Files engine!
				if h.files == nil {
					_ = part.Close()
					writeOpenAIError(w, http.StatusRequestEntityTooLarge, "files manager unavailable for >14MB audio")
					return
				}
				combined := io.MultiReader(bytes.NewReader(head), part)
				staged, sErr := h.files.IngestReader(tok.ID, filename, verifiedMIME, combined)
				if sErr != nil {
					_ = part.Close()
					status := http.StatusBadRequest
					var maxBytesErr *http.MaxBytesError
					if errors.Is(sErr, files.ErrFileTooLarge) || errors.As(sErr, &maxBytesErr) {
						status = http.StatusRequestEntityTooLarge
					} else if errors.Is(sErr, files.ErrStorageQuotaExceeded) {
						status = http.StatusInsufficientStorage
					}
					writeOpenAIError(w, status, sErr.Error())
					return
				}
				stagedFileURI = staged.URI
				stagedGmuxID = strings.TrimPrefix(staged.Name, "files/")
				// Register cleanup immediately so downstream multipart, model-auth, or builder errors never leak staged files.
				if stagedGmuxID != "" {
					idToDelete := stagedGmuxID
					defer h.files.DeleteFile(context.Background(), idToDelete)
				}
			}
		default:
			// Intentionally discard prompt, temperature, diarization, and any non-standard params
			// to strictly preserve pure verbatim Whisper downgrade compatibility, while bounding
			// discarded bytes to prevent CPU and bandwidth exhaustion.
			remainingTotal := maxAudioUnknownTotalBytes - unknownBytesDiscarded
			partLimit := maxAudioUnknownPartBytes
			if remainingTotal < partLimit {
				partLimit = remainingTotal
			}
			n, copyErr := io.Copy(io.Discard, io.LimitReader(part, partLimit+1))
			if copyErr != nil {
				_ = part.Close()
				status := http.StatusBadRequest
				var maxBytesErr *http.MaxBytesError
				if errors.As(copyErr, &maxBytesErr) {
					status = http.StatusRequestEntityTooLarge
				}
				writeOpenAIError(w, status, "read multipart field: "+copyErr.Error())
				return
			}
			unknownBytesDiscarded += n
			if n > maxAudioUnknownPartBytes || unknownBytesDiscarded > maxAudioUnknownTotalBytes {
				_ = part.Close()
				writeOpenAIError(w, http.StatusRequestEntityTooLarge, "unknown multipart field exceeds maximum allowed size")
				return
			}
		}
		_ = part.Close()
	}

	if len(inlineAudio) == 0 && stagedFileURI == "" {
		writeOpenAIError(w, http.StatusBadRequest, "missing required multipart field 'file'")
		return
	}
	if requestedModel == "" {
		requestedModel = "whisper-1"
	}

	resolved, err := h.catalog.ResolveModel(cfg, tok, requestedModel)
	if err != nil {
		// Also check if gemini-transcribe-1 is directly onboarded when whisper-1 alias isn't explicitly defined.
		if requestedModel == "whisper-1" {
			resolved, err = h.catalog.ResolveModel(cfg, tok, "gemini-transcribe-1")
		}
		if err != nil {
			status := http.StatusForbidden
			if errors.Is(err, catalog.ErrModelNotEnabled) {
				status = http.StatusNotFound
			}
			writeOpenAIError(w, status, err.Error())
			return
		}
	}

	// Build strictly verbatim Interactions request.
	reqBody, err := sdkaudio.BuildTranscribeInteractionRequest(sdkaudio.TranscribeRequest{
		RequestedModel: requestedModel,
		UpstreamModel:  resolved.UpstreamModel,
		LanguageISO:    languageISO,
		ResponseFormat: responseFormat,
		TranslateToEN:  translateToEN,
		MIMEType:       audioMIME,
		FileURI:        stagedFileURI,
		InlineBytes:    inlineAudio,
	})
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, err.Error())
		return
	}

	respBytes, status, err := h.dispatchInteraction(r.Context(), cfg, tok, resolved, reqBody, startTime)
	if err != nil {
		writeOpenAIError(w, status, err.Error())
		return
	}

	text, words, dur, err := sdkaudio.ExtractTranscriptFromInteraction(respBytes)
	if err != nil {
		writeOpenAIError(w, http.StatusBadGateway, err.Error())
		return
	}

	ct, out := sdkaudio.FormatWhisperResponse(responseFormat, languageISO, text, words, dur, translateToEN)
	w.Header().Set("Content-Type", ct)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(out)
}

// HandleSpeech handles POST /v1/audio/speech -> gemini-3.8-flash-tts.
func (h *Handler) HandleSpeech(w http.ResponseWriter, r *http.Request, cfg *config.Config, tok *config.ClientToken) {
	startTime := time.Now()
	var req sdkaudio.OpenAISpeechRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&req); err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid speech JSON: "+err.Error())
		return
	}
	if req.Model == "" {
		req.Model = "tts-1"
	}

	resolved, err := h.catalog.ResolveModel(cfg, tok, req.Model)
	if err != nil {
		if req.Model == "tts-1" || req.Model == "tts-1-hd" {
			resolved, err = h.catalog.ResolveModel(cfg, tok, "gemini-3.8-flash-tts")
		}
		if err != nil {
			status := http.StatusForbidden
			if errors.Is(err, catalog.ErrModelNotEnabled) {
				status = http.StatusNotFound
			}
			writeOpenAIError(w, status, err.Error())
			return
		}
	}

	reqBody, err := sdkaudio.BuildTTSInteractionRequest(resolved.UpstreamModel, req)
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, err.Error())
		return
	}

	respBytes, status, err := h.dispatchInteraction(r.Context(), cfg, tok, resolved, reqBody, startTime)
	if err != nil {
		writeOpenAIError(w, status, err.Error())
		return
	}

	audioBytes, upstreamMIME, err := sdkaudio.ExtractAudioPCMFromInteraction(respBytes)
	if err != nil {
		writeOpenAIError(w, http.StatusBadGateway, err.Error())
		return
	}

	format := strings.ToLower(strings.TrimSpace(req.ResponseFormat))
	if format == "pcm" {
		w.Header().Set("Content-Type", "audio/pcm")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(audioBytes)
		return
	}

	// If upstream already returned WAV/MP3/OGG container bytes, stream directly;
	// otherwise encapsulate raw 24kHz PCM into a standard RIFF WAV container.
	if strings.Contains(strings.ToLower(upstreamMIME), "wav") || bytes.HasPrefix(audioBytes, []byte("RIFF")) {
		w.Header().Set("Content-Type", "audio/wav")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(audioBytes)
		return
	}
	if strings.Contains(strings.ToLower(upstreamMIME), "mpeg") || strings.Contains(strings.ToLower(upstreamMIME), "mp3") {
		w.Header().Set("Content-Type", "audio/mpeg")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(audioBytes)
		return
	}

	wav := sdkaudio.WrapPCM24kMonoWAV(audioBytes)
	w.Header().Set("Content-Type", "audio/wav")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(wav)
}

func (h *Handler) dispatchInteraction(
	ctx context.Context,
	cfg *config.Config,
	tok *config.ClientToken,
	resolved *catalog.ResolvedModel,
	reqBody []byte,
	startTime time.Time,
) ([]byte, int, error) {
	excluded := make(map[string]bool)
	reqID := uuid.NewString()
	var lastStatus int
	var lastErr error

	for attempt := 0; attempt < 4; attempt++ {
		cand, err := h.scheduler.Select(cfg, scheduler.SelectConstraints{
			UpstreamModel:   resolved.UpstreamModel,
			AllowedBackends: resolved.Config.Backends,
			PinChannelID:    strings.TrimSpace(tok.PinnedUpstream),
			Exclude:         excluded,
		})
		if err != nil {
			if lastStatus != 0 {
				break
			}
			return nil, http.StatusServiceUnavailable, err
		}
		excluded[cand.UniqueKey()] = true

		// Resolve any >14 MiB gmux_* virtual file URI onto this specific candidate (with tenant ownership + singleflight + mimeType backfill!).
		candBody := reqBody
		if h.files != nil && vertexnorm.HasVirtualFileURI(candBody) {
			rewritten, _, rErr := vertexnorm.RewriteVirtualFileURIs(candBody, func(gmuxID string) (vertexnorm.FileResolution, error) {
				return h.files.ResolveForTokenCandidateWithModel(ctx, tok.ID, gmuxID, cand, resolved.UpstreamModel)
			})
			if rErr != nil {
				if errors.Is(rErr, files.ErrProjectStorageFull) {
					lastStatus = http.StatusTooManyRequests
					lastErr = errors.New(proxy.SanitizeError(rErr))
					continue
				}
				return nil, http.StatusBadGateway, errors.New(proxy.SanitizeError(rErr))
			}
			candBody = rewritten
		}

		var chBudget config.BudgetConfig
		if cand.AIStudioChannel != nil {
			chBudget = cand.AIStudioChannel.Budget
		} else if cand.VertexChannel != nil {
			chBudget = cand.VertexChannel.Budget
		}

		deposit := resolved.DepositMicroUSD
		if cand.IsFreeTier {
			deposit = 0
		}
		lease, err := h.ledger.Reserve(tok.ID, cand.ChannelID, deposit, false, tok.Budget, chBudget)
		if err != nil {
			if strings.HasPrefix(err.Error(), "token ") {
				return nil, http.StatusTooManyRequests, err
			}
			lastStatus = http.StatusTooManyRequests
			lastErr = err
			continue
		}

		var resp *http.Response
		if cand.BackendFamily == "vertex" {
			resp, _, err = h.vertex.Do(ctx, cand.VertexChannel, resolved.UpstreamModel, http.MethodPost, "/v1beta/interactions", "", nil, candBody)
		} else {
			resp, _, err = h.aistudio.Do(ctx, cand.AIStudioChannel, cand.AIStudioKey, http.MethodPost, "/v1beta/interactions", "", nil, candBody, false)
		}
		if err != nil {
			lease.Release()
			safeErr := proxy.SanitizeError(err)
			h.scheduler.ReportFailure(cand, http.StatusBadGateway, nil, []byte(safeErr))
			lastStatus = http.StatusBadGateway
			lastErr = errors.New(safeErr)
			continue
		}

		body, _ := io.ReadAll(io.LimitReader(resp.Body, 50<<20))
		_ = resp.Body.Close()

		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			lease.Release()
			h.scheduler.ReportFailure(cand, resp.StatusCode, resp.Header, body)
			lastStatus = resp.StatusCode
			lastErr = fmt.Errorf("%s", string(body))
			continue
		}
		if resp.StatusCode >= 400 {
			lease.Release()
			return nil, resp.StatusCode, fmt.Errorf("%s", string(body))
		}

		h.scheduler.ReportSuccess(cand)

		// Settle real usage tokens from the Interactions response.
		var usage struct {
			Usage struct {
				TotalInputTokens  int64 `json:"total_input_tokens"`
				TotalOutputTokens int64 `json:"total_output_tokens"`
			} `json:"usage"`
		}
		_ = json.Unmarshal(body, &usage)
		um := catalog.UsageMetrics{
			Model:            resolved.UpstreamModel,
			ServiceTier:      "standard",
			AudioInputTokens: usage.Usage.TotalInputTokens,
			OutputTokens:     usage.Usage.TotalOutputTokens,
			IsFreeTier:       cand.IsFreeTier,
		}
		costMicro := h.catalog.CalculateCostMicroUSD(cfg, um)
		lease.Settle(ledger.UsageLogEntry{
			RequestID:     reqID,
			TokenID:       tok.ID,
			ChannelID:     cand.ChannelID,
			BackendFamily: cand.BackendFamily,
			Model:         resolved.UpstreamModel,
			ServiceTier:   "standard",
			PromptTokens:  usage.Usage.TotalInputTokens,
			OutputTokens:  usage.Usage.TotalOutputTokens,
			CostMicroUSD:  costMicro,
			StatusCode:    resp.StatusCode,
			LatencyMS:     time.Since(startTime).Milliseconds(),
		})
		return body, resp.StatusCode, nil
	}

	if lastStatus == 0 {
		lastStatus = http.StatusBadGateway
	}
	if lastErr == nil {
		lastErr = errors.New("all upstream attempts failed")
	}
	return nil, lastStatus, lastErr
}

func writeOpenAIError(w http.ResponseWriter, status int, msg string) {
	ct, body := vertexnorm.NormalizeErrorEnvelope(vertexnorm.ProtocolOpenAI, status, []byte(msg))
	w.Header().Set("Content-Type", ct)
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// Compile-time check that multipart is used cleanly.
var _ *multipart.Reader
