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
