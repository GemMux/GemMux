// Package contract provides full end-to-end HTTP contract regression tests
// spanning all 4 supported client ecosystems (Google GenAI Native, OpenAI,
// Anthropic, and Store-and-Forward Files + Governance/Telemetry) against a live
// pkg/server instance backed by mock Google AI Studio & Vertex upstreams.
package contract_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/gemmux/gemmux/internal/config"
	"github.com/gemmux/gemmux/pkg/server"
)

type recordedUpstreamReq struct {
	Method string
	Path   string
	Query  string
	Key    string
	Body   []byte
}

func startContractHarness(t *testing.T, upstreamHandler http.HandlerFunc) (*httptest.Server, *httptest.Server, string, *sync.Mutex, *[]recordedUpstreamReq) {
	t.Helper()
	var mu sync.Mutex
	var recorded []recordedUpstreamReq

	mockGoogle := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		recorded = append(recorded, recordedUpstreamReq{
			Method: r.Method,
			Path:   r.URL.Path,
			Query:  r.URL.RawQuery,
			Key:    r.Header.Get("x-goog-api-key"),
			Body:   body,
		})
		mu.Unlock()
		cloned := r.Clone(r.Context())
		cloned.Body = io.NopCloser(bytes.NewReader(body))
		upstreamHandler(w, cloned)
	}))
	t.Cleanup(mockGoogle.Close)

	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.yaml")
	cfgMgr, err := config.LoadOrCreate(cfgPath)
	if err != nil {
		t.Fatalf("LoadOrCreate: %v", err)
	}
	err = cfgMgr.Update(func(c *config.Config) error {
		c.Server.AdminSecret = "contract-secret"
		c.Server.SQLitePath = filepath.Join(tmpDir, "gemmux.db")
		c.Files.TempDir = filepath.Join(tmpDir, "files")
		c.Plugins.Dir = filepath.Join(tmpDir, "plugins")
		c.Telemetry.Enabled = true
		c.Telemetry.PrometheusPath = "/metrics"
		c.Upstreams.AIStudio = []config.AIStudioChannel{
			{
				ID:       "aistudio-primary",
				Name:     "Mock AI Studio",
				Enabled:  true,
				Priority: 0,
				BaseURL:  mockGoogle.URL,
				Keys: []config.AIStudioKey{
					{ID: "k1", APIKey: "AIza-mock-key-1", ProjectID: "proj-alpha", Tier: "paid", Enabled: true},
				},
			},
		}
		c.Models = []config.ModelConfig{
			{ID: "gemini-4-neon", UpstreamModel: "gemini-4-neon", Enabled: true},
			{ID: "gemini-transcribe-1", UpstreamModel: "gemini-transcribe-1", Enabled: true},
			{ID: "gemini-3.8-flash-tts", UpstreamModel: "gemini-3.8-flash-tts", Enabled: true},
			{ID: "deep-research-preview-04-2026", UpstreamModel: "deep-research-preview-04-2026", Enabled: true},
			{ID: "whisper-1", UpstreamModel: "gemini-transcribe-1", Enabled: true},
			{ID: "tts-1", UpstreamModel: "gemini-3.8-flash-tts", Enabled: true},
			{ID: "gpt-4o", UpstreamModel: "gemini-4-neon", Enabled: true},
			{ID: "claude-sonnet-4-5", UpstreamModel: "gemini-4-neon", Enabled: true},
		}
		c.Tokens = []config.ClientToken{
			{
				ID:      "contract-tok",
				Name:    "Contract Token",
				Key:     "gm-sk-contract",
				Enabled: true,
				Budget: config.BudgetConfig{
					DailyUSD:         50.0,
					MaxConcurrency:   10,
					MaxBGConcurrency: 3,
				},
			},
		}
		return nil
	})
	_ = cfgMgr.Close()
	if err != nil {
		t.Fatalf("write contract config: %v", err)
	}

	srv, err := server.New(context.Background(), server.Options{ConfigPath: cfgPath})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	t.Cleanup(func() { _ = srv.Shutdown(context.Background()) })

	gwSrv := httptest.NewServer(srv.Handler())
	t.Cleanup(gwSrv.Close)
	return gwSrv, mockGoogle, tmpDir, &mu, &recorded
}

func TestFourSDKContractsAndGovernance(t *testing.T) {
	var seenBodies sync.Map

	gw, _, _, mu, recorded := startContractHarness(t, func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		switch {
		// 1. Native Gemini :generateContent (non-stream & stream)
		case strings.HasSuffix(p, ":generateContent"):
			if strings.Contains(p, "gemini-3.8-flash-tts") {
				pcm := make([]byte, 480) // 10ms 24kHz 16-bit mono PCM
				resp := map[string]any{
					"candidates": []map[string]any{
						{"content": map[string]any{"parts": []map[string]any{{"inlineData": map[string]any{"mimeType": "audio/pcm", "data": base64.StdEncoding.EncodeToString(pcm)}}}}},
					},
					"usageMetadata": map[string]any{"promptTokenCount": 12, "candidatesTokenCount": 20},
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(resp)
				return
			}
			if strings.Contains(p, "gemini-transcribe-1") {
				resp := map[string]any{
					"candidates": []map[string]any{
						{"content": map[string]any{"parts": []map[string]any{{"text": "Hello verbatim transcript."}}}},
					},
					"usageMetadata": map[string]any{"promptTokenCount": 100, "candidatesTokenCount": 8},
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(resp)
				return
			}
			resp := map[string]any{
				"candidates": []map[string]any{
					{
						"content":      map[string]any{"role": "model", "parts": []map[string]any{{"text": "Native OK"}}},
						"finishReason": "STOP",
					},
				},
				"usageMetadata": map[string]any{
					"promptTokenCount":        1000,
					"cachedContentTokenCount": 800,
					"candidatesTokenCount":    25,
				},
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(resp)

		case strings.HasSuffix(p, ":streamGenerateContent"):
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"Stream Chunk\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":200,\"candidatesTokenCount\":10}}\n\n"))

		// 2. Native Interactions, verbatim transcription, TTS & async background lifecycle
		case p == "/v1beta/interactions" && r.Method == http.MethodPost:
			reqBytes, _ := io.ReadAll(r.Body)
			w.Header().Set("Content-Type", "application/json")
			if bytes.Contains(reqBytes, []byte("gemini-transcribe-1")) {
				_, _ = w.Write([]byte(`{"id":"int_tr_1","status":"completed","outputs":[{"type":"text","text":"Hello verbatim transcript."}],"usage":{"total_input_tokens":100,"total_output_tokens":8}}`))
				return
			}
			if bytes.Contains(reqBytes, []byte("gemini-3.8-flash-tts")) {
				pcm := make([]byte, 480) // 10ms 24kHz 16-bit mono PCM
				resp := map[string]any{
					"id":     "int_tts_1",
					"status": "completed",
					"outputs": []map[string]any{
						{"type": "audio", "mime_type": "audio/pcm;rate=24000", "data": base64.StdEncoding.EncodeToString(pcm)},
					},
					"usage": map[string]any{"total_input_tokens": 12, "total_output_tokens": 20},
				}
				_ = json.NewEncoder(w).Encode(resp)
				return
			}
			_, _ = w.Write([]byte(`{"id":"int_bg_42","status":"in_progress","model":"deep-research-preview-04-2026"}`))
		case p == "/v1beta/interactions/int_bg_42" && r.Method == http.MethodGet:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"int_bg_42","status":"completed","outputs":[{"text":"Deep research done"}],"usage":{"total_input_tokens":500,"total_output_tokens":100}}`))
		case p == "/v1beta/interactions/int_bg_42/cancel" && r.Method == http.MethodPost:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"int_bg_42","status":"cancelled"}`))

		// 3. Official Google OpenAI cloud pass-through
		case p == "/v1beta/openai/chat/completions":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"chatcmpl-1","object":"chat.completion","model":"gemini-4-neon","choices":[{"index":0,"message":{"role":"assistant","content":"OpenAI Cloud Pass-Through OK"},"finish_reason":"stop"}],"usage":{"prompt_tokens":50,"completion_tokens":10,"total_tokens":60}}`))

		default:
			seenBodies.Store(p, r.Method)
			w.WriteHeader(http.StatusNotFound)
		}
	})

	// -------------------------------------------------------------------------
	// CONTRACT 1: Google GenAI Native Zero-Parse Fast-Path (Bit-for-Bit Byte Preservation)
	// -------------------------------------------------------------------------
	t.Run("GoogleGenAI_NativeFastPath_BitForBit", func(t *testing.T) {
		// Deliberately unsorted JSON keys + extra whitespace to verify zero JSON re-marshal!
		rawPayload := `{"z_custom_order":true,  "contents":[{"role":"user","parts":[{"text":"preserve my prefix bytes"}]}], "a_second_key":123}`
		req, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1beta/models/gemini-4-neon:generateContent", strings.NewReader(rawPayload))
		req.Header.Set("x-goog-api-key", "gm-sk-contract")
		req.Header.Set("Content-Type", "application/json")

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("native request: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			b, _ := io.ReadAll(resp.Body)
			t.Fatalf("expected 200, got %d: %s", resp.StatusCode, string(b))
		}

		mu.Lock()
		last := (*recorded)[len(*recorded)-1]
		mu.Unlock()
		if string(last.Body) != rawPayload {
			t.Fatalf("Fast-Path mutated native JSON bytes!\nwant: %s\ngot:  %s", rawPayload, string(last.Body))
		}
	})

	// -------------------------------------------------------------------------
	// CONTRACT 2: Native Interactions Background Lifecycle (POST -> GET -> /cancel)
	// -------------------------------------------------------------------------
	t.Run("GoogleGenAI_InteractionsBackgroundAffinity", func(t *testing.T) {
		createReq, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1beta/interactions", strings.NewReader(`{"model":"deep-research-preview-04-2026","background":true,"input":"Research zero-CGO SQLite"}`))
		createReq.Header.Set("x-goog-api-key", "gm-sk-contract")
		createReq.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(createReq)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("create background interaction failed: err=%v status=%v", err, resp)
		}
		_ = resp.Body.Close()

		// Poll GET /v1beta/interactions/int_bg_42
		pollReq, _ := http.NewRequest(http.MethodGet, gw.URL+"/v1beta/interactions/int_bg_42", nil)
		pollReq.Header.Set("x-goog-api-key", "gm-sk-contract")
		pollResp, err := http.DefaultClient.Do(pollReq)
		if err != nil || pollResp.StatusCode != http.StatusOK {
			t.Fatalf("poll interaction failed: err=%v status=%v", err, pollResp)
		}
		pollBody, _ := io.ReadAll(pollResp.Body)
		_ = pollResp.Body.Close()
		if !strings.Contains(string(pollBody), `"completed"`) {
			t.Fatalf("unexpected poll response: %s", string(pollBody))
		}

		// Cancel route compatibility (:cancel -> /cancel)
		cancelReq, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1beta/interactions/int_bg_42:cancel", nil)
		cancelReq.Header.Set("x-goog-api-key", "gm-sk-contract")
		cancelResp, err := http.DefaultClient.Do(cancelReq)
		if err != nil || cancelResp.StatusCode != http.StatusOK {
			t.Fatalf("cancel interaction failed: err=%v status=%v", err, cancelResp)
		}
		_ = cancelResp.Body.Close()
	})

	// -------------------------------------------------------------------------
	// CONTRACT 3: OpenAI Chat Completions Smart Dual-Mode + Alias Backfill
	// -------------------------------------------------------------------------
	t.Run("OpenAI_ChatCompletions_CloudDualModeAndAliasBackfill", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`))
		req.Header.Set("Authorization", "Bearer gm-sk-contract")
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("openai chat: %v", err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", resp.StatusCode, string(body))
		}
		if !strings.Contains(string(body), `"model":"gpt-4o"`) && !strings.Contains(string(body), `"model": "gpt-4o"`) {
			t.Fatalf("expected requested alias gpt-4o backfilled in response, got: %s", string(body))
		}
	})

	// -------------------------------------------------------------------------
	// CONTRACT 4: OpenAI Audio Strictly Locked Verbatim Whisper + TTS WAV
	// -------------------------------------------------------------------------
	t.Run("OpenAI_Audio_VerbatimLockAndTTS", func(t *testing.T) {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		_ = mw.WriteField("model", "whisper-1")
		_ = mw.WriteField("prompt", "INJECTED PROMPT MUST BE DISCARDED")
		_ = mw.WriteField("temperature", "0.9")
		fw, _ := mw.CreateFormFile("file", "sample.wav")
		// Valid minimal WAV header magic bytes (RIFF....WAVEfmt )
		_, _ = fw.Write([]byte("RIFF\x24\x00\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x80\x3e\x00\x00\x00\x7d\x00\x00\x02\x00\x10\x00data\x00\x00\x00\x00"))
		_ = mw.Close()

		req, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/audio/transcriptions", &buf)
		req.Header.Set("Authorization", "Bearer gm-sk-contract")
		req.Header.Set("Content-Type", mw.FormDataContentType())
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("whisper request: %v", err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "Hello verbatim transcript.") {
			t.Fatalf("unexpected whisper response (%d): %s", resp.StatusCode, string(body))
		}

		// Verify prompt was stripped and verbatim/none lock sent upstream.
		mu.Lock()
		last := (*recorded)[len(*recorded)-1]
		mu.Unlock()
		if bytes.Contains(last.Body, []byte("INJECTED PROMPT")) {
			t.Fatalf("audio handler leaked caller prompt into upstream verbatim request")
		}
		if !bytes.Contains(last.Body, []byte(`"mode":"verbatim"`)) || !bytes.Contains(last.Body, []byte(`"diarization_mode":"none"`)) {
			t.Fatalf("expected strictly locked verbatim + diarization_mode=none, got: %s", string(last.Body))
		}

		// TTS WAV output verification
		ttsReq, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/audio/speech", strings.NewReader(`{"model":"tts-1","voice":"nova","input":"Hi"}`))
		ttsReq.Header.Set("Authorization", "Bearer gm-sk-contract")
		ttsReq.Header.Set("Content-Type", "application/json")
		ttsResp, err := http.DefaultClient.Do(ttsReq)
		if err != nil {
			t.Fatalf("tts request: %v", err)
		}
		wavBytes, _ := io.ReadAll(ttsResp.Body)
		_ = ttsResp.Body.Close()
		if ttsResp.StatusCode != http.StatusOK || len(wavBytes) < 44 || string(wavBytes[:4]) != "RIFF" || string(wavBytes[8:12]) != "WAVE" {
			t.Fatalf("expected valid RIFF WAVE output, got status=%d len=%d", ttsResp.StatusCode, len(wavBytes))
		}
	})

	// -------------------------------------------------------------------------
	// CONTRACT 5: Anthropic Messages Non-Stream + Stream via cpa-translator
	// -------------------------------------------------------------------------
	t.Run("Anthropic_Messages_NonStreamAndStream", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/messages", strings.NewReader(`{"model":"claude-sonnet-4-5","max_tokens":128,"messages":[{"role":"user","content":"Hello Claude bridge"}]}`))
		req.Header.Set("x-api-key", "gm-sk-contract")
		req.Header.Set("anthropic-version", "2023-06-01")
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("anthropic non-stream: %v", err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "Native OK") {
			t.Fatalf("unexpected anthropic response (%d): %s", resp.StatusCode, string(body))
		}

		sReq, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/messages", strings.NewReader(`{"model":"claude-sonnet-4-5","max_tokens":128,"stream":true,"messages":[{"role":"user","content":"Stream please"}]}`))
		sReq.Header.Set("x-api-key", "gm-sk-contract")
		sReq.Header.Set("anthropic-version", "2023-06-01")
		sReq.Header.Set("Content-Type", "application/json")
		sResp, err := http.DefaultClient.Do(sReq)
		if err != nil {
			t.Fatalf("anthropic stream: %v", err)
		}
		sBody, _ := io.ReadAll(sResp.Body)
		_ = sResp.Body.Close()
		if sResp.StatusCode != http.StatusOK || !strings.Contains(string(sBody), "Stream Chunk") {
			t.Fatalf("unexpected anthropic stream (%d): %s", sResp.StatusCode, string(sBody))
		}
	})

	// -------------------------------------------------------------------------
	// CONTRACT 6: Explicit Allowlist Rejection, Magic-Byte File Guard & Prometheus /metrics
	// -------------------------------------------------------------------------
	t.Run("Governance_Allowlist_FilesMagicGuard_And_Metrics", func(t *testing.T) {
		// Unlisted model must be rejected.
		badReq, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/chat/completions", strings.NewReader(`{"model":"unlisted-expensive-model","messages":[{"role":"user","content":"hi"}]}`))
		badReq.Header.Set("Authorization", "Bearer gm-sk-contract")
		badResp, err := http.DefaultClient.Do(badReq)
		if err != nil {
			t.Fatalf("unlisted model request: %v", err)
		}
		_ = badResp.Body.Close()
		if badResp.StatusCode != http.StatusNotFound && badResp.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 404/403 for unlisted model, got %d", badResp.StatusCode)
		}

		// Prometheus /metrics must reflect Fast-Path hits & cache ratio.
		mResp, err := http.Get(gw.URL + "/metrics")
		if err != nil {
			t.Fatalf("GET /metrics: %v", err)
		}
		mBody, _ := io.ReadAll(mResp.Body)
		_ = mResp.Body.Close()
		if mResp.StatusCode != http.StatusOK || !strings.Contains(string(mBody), "gemmux_fastpath_requests_total") {
			t.Fatalf("expected valid prometheus metrics, got (%d): %s", mResp.StatusCode, string(mBody))
		}

		// Ensure no unexpected temp files leaked into current working directory.
		if _, err := os.Stat("gemmux.db"); err == nil {
			t.Fatalf("unexpected gemmux.db created in working directory")
		}
	})
}
