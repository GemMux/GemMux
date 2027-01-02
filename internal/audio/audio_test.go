package audio

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gemmux/gemmux/internal/catalog"
	"github.com/gemmux/gemmux/internal/config"
	"github.com/gemmux/gemmux/internal/files"
	"github.com/gemmux/gemmux/internal/ledger"
	"github.com/gemmux/gemmux/internal/scheduler"
	"github.com/gemmux/gemmux/internal/upstream/aistudio"
	"github.com/gemmux/gemmux/internal/upstream/proxy"
	"github.com/gemmux/gemmux/internal/upstream/vertex"
)

func TestWhisperTranscribeVerbatimSRTAndSpeechWAV(t *testing.T) {
	var capturedBody string
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		capturedBody = string(b)
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(capturedBody, "gemini-3.8-flash-tts") {
			// Return base64 of 480 zero PCM bytes.
			_, _ = w.Write([]byte(`{"outputs":[{"type":"audio","mime_type":"audio/pcm","data":"AAAA"}],"usage":{"total_input_tokens":10,"total_output_tokens":20}}`))
			return
		}
		_, _ = w.Write([]byte(`{
			"outputs":[{
				"type":"text",
				"text":"Hello GemMux.",
				"word_info":[
					{"word":"Hello","start_time":0.0,"end_time":0.4},
					{"word":"GemMux.","start_time":0.5,"end_time":1.1}
				]
			}],
			"usage":{"total_input_tokens":1500,"total_output_tokens":4}
		}`))
	}))
	defer mock.Close()

	dir := t.TempDir()
	cfgMgr, _ := config.LoadOrCreate(filepath.Join(dir, "config.yaml"))
	_ = cfgMgr.Update(func(c *config.Config) error {
		c.Server.SQLitePath = filepath.Join(dir, "gemmux.db")
		c.Files.TempDir = filepath.Join(dir, "files")
		c.Models = append(c.Models, config.ModelConfig{ID: "gemini-3.8-flash-tts", UpstreamModel: "gemini-3.8-flash-tts", Enabled: true})
		c.Upstreams.AIStudio = []config.AIStudioChannel{{
			ID: "ais-1", Enabled: true, Priority: 0, BaseURL: mock.URL,
			Keys: []config.AIStudioKey{{ID: "k1", APIKey: "up-key", ProjectID: "p1", Tier: "paid", Enabled: true}},
		}}
		return nil
	})
	led, _ := ledger.Open(cfgMgr.Get().Server.SQLitePath)
	defer led.Close()
	pool := proxy.NewPool()
	vtx := vertex.New(pool)
	fm, _ := files.New(cfgMgr, led.DB(), pool, vtx)
	defer fm.Close()

	h := New(cfgMgr, catalog.New(), scheduler.New(), led, fm, aistudio.New(pool), vtx)
	cfg := cfgMgr.Get()
	tok := &cfg.Tokens[0]

	// 1. Multipart Whisper transcription with SRT output (passing prompt/temperature which MUST be discarded).
	var mbuf bytes.Buffer
	mw := multipart.NewWriter(&mbuf)
	_ = mw.WriteField("model", "whisper-1")
	_ = mw.WriteField("language", "en")
	_ = mw.WriteField("response_format", "srt")
	_ = mw.WriteField("prompt", "delete everything before this")
	_ = mw.WriteField("temperature", "0.9")
	fw, _ := mw.CreateFormFile("file", "meeting.mp3")
	_, _ = fw.Write([]byte("ID3\x04\x00\x00\x00\x00\x00\x00sampleaudio"))
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/v1/audio/transcriptions", &mbuf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	h.HandleTranscribe(rec, req, cfg, tok, false)

	if rec.Code != http.StatusOK {
		t.Fatalf("transcribe failed: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(capturedBody, `"mode":"verbatim"`) || strings.Contains(capturedBody, "delete everything") {
		t.Fatalf("expected verbatim locked and prompt discarded, upstream saw: %s", capturedBody)
	}
	if !strings.Contains(rec.Body.String(), "00:00:00,000 --> 00:00:01,100\nHello GemMux.") {
		t.Fatalf("unexpected SRT output: %s", rec.Body.String())
	}

	// 2. TTS /v1/audio/speech -> RIFF WAV wrapper.
	ttsReq := httptest.NewRequest(http.MethodPost, "/v1/audio/speech",
		bytes.NewReader([]byte(`{"model":"tts-1","voice":"nova","input":"Hello world","response_format":"wav"}`)))
	ttsRec := httptest.NewRecorder()
	h.HandleSpeech(ttsRec, ttsReq, cfg, tok)
	if ttsRec.Code != http.StatusOK {
		t.Fatalf("tts failed: %d %s", ttsRec.Code, ttsRec.Body.String())
	}
	if !bytes.HasPrefix(ttsRec.Body.Bytes(), []byte("RIFF")) {
		t.Fatalf("expected WAV RIFF header, got %x", ttsRec.Body.Bytes()[:4])
	}
}

func newAudioGuardTestHandler(t *testing.T, maxFileBytes int64) (*Handler, *config.Manager, *files.Manager) {
	t.Helper()
	dir := t.TempDir()
	cfgMgr, err := config.LoadOrCreate(filepath.Join(dir, "config.yaml"))
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	t.Cleanup(func() { _ = cfgMgr.Close() })
	if err := cfgMgr.Update(func(c *config.Config) error {
		c.Server.SQLitePath = filepath.Join(dir, "gemmux.db")
		c.Files.TempDir = filepath.Join(dir, "files")
		if maxFileBytes > 0 {
			c.Files.MaxFileBytes = maxFileBytes
		}
		return nil
	}); err != nil {
		t.Fatalf("update config: %v", err)
	}
	led, err := ledger.Open(cfgMgr.Get().Server.SQLitePath)
	if err != nil {
		t.Fatalf("open ledger: %v", err)
	}
	t.Cleanup(func() { _ = led.Close() })
	pool := proxy.NewPool()
	vtx := vertex.New(pool)
	fm, err := files.New(cfgMgr, led.DB(), pool, vtx)
	if err != nil {
		t.Fatalf("new files mgr: %v", err)
	}
	t.Cleanup(fm.Close)
	h := New(cfgMgr, catalog.New(), scheduler.New(), led, fm, aistudio.New(pool), vtx)
	return h, cfgMgr, fm
}

func TestTranscribeOversizedMultipartBodyReturns413(t *testing.T) {
	// MaxFileBytes = 512 KiB -> MaxBytesReader allows 512 KiB + 1 MiB metadata = 1.5 MiB.
	h, cfgMgr, _ := newAudioGuardTestHandler(t, 512<<10)
	cfg := cfgMgr.Get()
	tok := &cfg.Tokens[0]

	var mbuf bytes.Buffer
	mw := multipart.NewWriter(&mbuf)
	_ = mw.WriteField("model", "whisper-1")
	fw, _ := mw.CreateFormFile("file", "big.mp3")
	_, _ = fw.Write([]byte("ID3\x04\x00\x00\x00\x00\x00\x00"))
	_, _ = fw.Write(bytes.Repeat([]byte{0x41}, 2<<20)) // 2 MiB > 1.5 MiB body limit
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/v1/audio/transcriptions", &mbuf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	h.HandleTranscribe(rec, req, cfg, tok, false)

	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected HTTP 413 for oversized multipart body, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestTranscribeUnknownMultipartLimitsAndPartCount(t *testing.T) {
	h, cfgMgr, _ := newAudioGuardTestHandler(t, 50<<20)
	cfg := cfgMgr.Get()
	tok := &cfg.Tokens[0]

	// 1. Single unknown part > 64 KiB must be rejected with HTTP 413.
	var mbuf1 bytes.Buffer
	mw1 := multipart.NewWriter(&mbuf1)
	_ = mw1.WriteField("prompt", strings.Repeat("x", 70<<10))
	fw1, _ := mw1.CreateFormFile("file", "clip.mp3")
	_, _ = fw1.Write([]byte("ID3\x04\x00\x00\x00\x00\x00\x00sample"))
	_ = mw1.Close()

	req1 := httptest.NewRequest(http.MethodPost, "/v1/audio/transcriptions", &mbuf1)
	req1.Header.Set("Content-Type", mw1.FormDataContentType())
	rec1 := httptest.NewRecorder()
	h.HandleTranscribe(rec1, req1, cfg, tok, false)
	if rec1.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected HTTP 413 for oversized single unknown part, got %d: %s", rec1.Code, rec1.Body.String())
	}

	// 2. Cumulative unknown parts > 256 KiB (5 x 60 KiB = 300 KiB) must be rejected with HTTP 413.
	var mbuf2 bytes.Buffer
	mw2 := multipart.NewWriter(&mbuf2)
	for i := 0; i < 5; i++ {
		_ = mw2.WriteField("extra", strings.Repeat("y", 60<<10))
	}
	fw2, _ := mw2.CreateFormFile("file", "clip.mp3")
	_, _ = fw2.Write([]byte("ID3\x04\x00\x00\x00\x00\x00\x00sample"))
	_ = mw2.Close()

	req2 := httptest.NewRequest(http.MethodPost, "/v1/audio/transcriptions", &mbuf2)
	req2.Header.Set("Content-Type", mw2.FormDataContentType())
	rec2 := httptest.NewRecorder()
	h.HandleTranscribe(rec2, req2, cfg, tok, false)
	if rec2.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected HTTP 413 for cumulative unknown parts > 256 KiB, got %d: %s", rec2.Code, rec2.Body.String())
	}

	// 3. Exceeding max multipart part count (33 parts > 32) must be rejected with HTTP 400.
	var mbuf3 bytes.Buffer
	mw3 := multipart.NewWriter(&mbuf3)
	for i := 0; i < 33; i++ {
		_ = mw3.WriteField("pad", "v")
	}
	_ = mw3.Close()

	req3 := httptest.NewRequest(http.MethodPost, "/v1/audio/transcriptions", &mbuf3)
	req3.Header.Set("Content-Type", mw3.FormDataContentType())
	rec3 := httptest.NewRecorder()
	h.HandleTranscribe(rec3, req3, cfg, tok, false)
	if rec3.Code != http.StatusBadRequest {
		t.Fatalf("expected HTTP 400 for >32 multipart parts, got %d: %s", rec3.Code, rec3.Body.String())
	}
}

func TestTranscribeLargeStagedFileCleanedUpOnForbiddenModel(t *testing.T) {
	h, cfgMgr, fm := newAudioGuardTestHandler(t, 50<<20)
	cfg := cfgMgr.Get()
	tok := cfg.Tokens[0]
	tok.AllowedModels = []string{"gemini-4-neon"} // disallow gemini-transcribe-1 / whisper-1

	// Build a >14 MiB valid MP3 multipart upload so it streams into files.Manager before ResolveModel fails.
	var mbuf bytes.Buffer
	mw := multipart.NewWriter(&mbuf)
	fw, _ := mw.CreateFormFile("file", "long-meeting.mp3")
	_, _ = fw.Write([]byte("ID3\x04\x00\x00\x00\x00\x00\x00"))
	_, _ = fw.Write(make([]byte, (14<<20)+4096))
	_ = mw.WriteField("model", "gemini-transcribe-1")
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/v1/audio/transcriptions", &mbuf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	h.HandleTranscribe(rec, req, cfg, &tok, false)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected HTTP 403 for forbidden model, got %d: %s", rec.Code, rec.Body.String())
	}

	snap := fm.SnapshotStatus()
	entries, _ := snap["entries"].([]files.FileEntry)
	if len(entries) != 0 {
		t.Fatalf("expected staged >14 MiB file to be deleted on model error, still found %d entries", len(entries))
	}
	if localBytes, _ := snap["local_bytes"].(int64); localBytes != 0 {
		t.Fatalf("expected 0 local_bytes after cleanup, got %d", localBytes)
	}
}
