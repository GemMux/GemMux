package files

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/gemmux/gemmux/internal/config"
	"github.com/gemmux/gemmux/internal/ledger"
	"github.com/gemmux/gemmux/internal/scheduler"
	"github.com/gemmux/gemmux/internal/upstream/proxy"
	"github.com/gemmux/gemmux/internal/upstream/vertex"
)

func TestResumableDedupMagicCheckAndSingleflightUpload(t *testing.T) {
	dir := t.TempDir()
	cfgMgr, err := config.LoadOrCreate(filepath.Join(dir, "config.yaml"))
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	_ = cfgMgr.Update(func(c *config.Config) error {
		c.Server.SQLitePath = filepath.Join(dir, "gemmux.db")
		c.Files.TempDir = filepath.Join(dir, "files")
		return nil
	})
	led, err := ledger.Open(cfgMgr.Get().Server.SQLitePath)
	if err != nil {
		t.Fatalf("open ledger: %v", err)
	}
	defer led.Close()

	pool := proxy.NewPool()
	mgr, err := New(cfgMgr, led.DB(), pool, vertex.New(pool))
	if err != nil {
		t.Fatalf("new files mgr: %v", err)
	}
	defer mgr.Close()

	// 1. Malicious MZ executable claiming image/png MUST be rejected with 415!
	badReq := httptest.NewRequest(http.MethodPost, "/upload/v1beta/files", bytes.NewReader([]byte("MZ\x90\x00\x03\x00\x00\x00evil")))
	badReq.Header.Set("Content-Type", "image/png")
	badRec := httptest.NewRecorder()
	mgr.HandleUpload(badRec, badReq, "tok-1")
	if badRec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("expected 415 for MZ exe masquerading as PNG, got %d: %s", badRec.Code, badRec.Body.String())
	}

	// 2. Valid MP3 ingested twice -> SHA-256 deduplication returns identical gmux_id!
	mp3 := append([]byte("ID3\x04\x00\x00\x00\x00\x00\x00"), bytes.Repeat([]byte{0x55}, 1024)...)
	res1, err := mgr.IngestReader("tok-1", "a.mp3", "audio/mpeg", bytes.NewReader(mp3))
	if err != nil {
		t.Fatalf("ingest 1 failed: %v", err)
	}
	res2, err := mgr.IngestReader("tok-1", "b.mp3", "audio/mpeg", bytes.NewReader(mp3))
	if err != nil {
		t.Fatalf("ingest 2 failed: %v", err)
	}
	if res1.Name != res2.Name {
		t.Fatalf("expected SHA-256 deduplication to return same virtual file ID: %s vs %s", res1.Name, res2.Name)
	}
	gmuxID := strings.TrimPrefix(res1.Name, "files/")

	// 3. 5 concurrent ResolveForCandidate calls MUST trigger ONLY ONE upstream AI Studio upload (singleflight)!
	var upstreamUploads atomic.Int32
	mockAIS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Goog-Upload-Command") == "start" {
			w.Header().Set("X-Goog-Upload-URL", "http://"+r.Host+"/put-chunk")
			w.WriteHeader(http.StatusOK)
			return
		}
		upstreamUploads.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"file":{"name":"files/upstream_999","uri":"https://generativelanguage.googleapis.com/v1beta/files/upstream_999"}}`))
	}))
	defer mockAIS.Close()

	cand := scheduler.Candidate{
		BackendFamily: "aistudio",
		ChannelID:     "ais-1",
		ProjectID:     "proj-1",
		AIStudioChannel: &config.AIStudioChannel{
			ID:      "ais-1",
			BaseURL: mockAIS.URL,
		},
		AIStudioKey: &config.AIStudioKey{
			ID:     "k1",
			APIKey: "secret-key",
		},
	}

	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := mgr.ResolveForTokenCandidateWithModel(context.Background(), "tok-1", gmuxID, cand, "")
			if err != nil {
				t.Errorf("resolve failed: %v", err)
				return
			}
			if got.URI != "https://generativelanguage.googleapis.com/v1beta/files/upstream_999" || got.MIMEType != "audio/mpeg" {
				t.Errorf("unexpected resolution: %+v", got)
			}
		}()
	}
	wg.Wait()

	if upstreamUploads.Load() != 1 {
		t.Fatalf("expected singleflight to collapse 5 concurrent uploads into 1, got %d", upstreamUploads.Load())
	}
}
