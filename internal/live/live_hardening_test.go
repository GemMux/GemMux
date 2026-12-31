package live

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gemmux/gemmux/internal/affinity"
	"github.com/gemmux/gemmux/internal/catalog"
	"github.com/gemmux/gemmux/internal/config"
	"github.com/gemmux/gemmux/internal/ledger"
	"github.com/gemmux/gemmux/internal/scheduler"
	"github.com/gemmux/gemmux/internal/upstream/aistudio"
	"github.com/gemmux/gemmux/internal/upstream/proxy"
	"github.com/gemmux/gemmux/internal/upstream/vertex"
)

func TestWebRTCWatchdogDetectsCompletedStatusAndDeduplicates(t *testing.T) {
	var polls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		polls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"v1_rtc_1","status":"completed"}`))
	}))
	defer up.Close()

	dir := t.TempDir()
	cfgMgr, err := config.LoadOrCreate(filepath.Join(dir, "config.yaml"))
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	t.Cleanup(func() { _ = cfgMgr.Close() })
	_ = cfgMgr.Update(func(c *config.Config) error {
		c.Live.BillingPulseSec = 1
		c.Live.MaxSessionMinutes = 5
		c.Tokens = []config.ClientToken{{ID: "tok-1", Key: "gm-sk-1", Enabled: true}}
		return nil
	})
	led, err := ledger.Open(filepath.Join(dir, "ledger.db"))
	if err != nil {
		t.Fatalf("open ledger: %v", err)
	}
	t.Cleanup(func() { _ = led.Close() })
	aff, err := affinity.New(led.DB(), 64)
	if err != nil {
		t.Fatalf("open affinity: %v", err)
	}
	t.Cleanup(aff.Close)
	pool := proxy.NewPool()
	h := New(cfgMgr, catalog.New(), aff, scheduler.New(), led, aistudio.New(pool), vertex.New(pool), nil)
	defer h.Close()

	ch := &config.AIStudioChannel{ID: "ais-1", BaseURL: up.URL, Enabled: true}
	key := &config.AIStudioKey{ID: "k1", APIKey: "AIzaSy-test", Enabled: true}
	lease := &authTokenLease{
		AuthToken:     "auth_tokens/abc",
		InteractionID: "v1_rtc_1",
		TokenID:       "tok-1",
		ChannelID:     "ais-1",
		Candidate: scheduler.Candidate{
			BackendFamily:   "aistudio",
			ChannelID:       "ais-1",
			KeyID:           "k1",
			AIStudioChannel: ch,
			AIStudioKey:     key,
		},
		Model:     "gemini-live-duplex-1",
		ExpiresAt: time.Now().UTC().Add(5 * time.Minute),
	}

	// Start twice -> second call must deduplicate.
	h.startWebRTCWatchdog(cfgMgr.Get(), lease)
	h.startWebRTCWatchdog(cfgMgr.Get(), lease)
	if got := len(h.ActiveSessionsSnapshot()); got != 1 {
		t.Fatalf("expected deduplicated single WebRTC watchdog session, got %d", got)
	}

	// Watchdog should read status="completed" on the first 1s poll and exit cleanly.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if len(h.ActiveSessionsSnapshot()) == 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if got := len(h.ActiveSessionsSnapshot()); got != 0 {
		t.Fatalf("expected WebRTC watchdog to exit after upstream returned status=completed, still active=%d", got)
	}
	if polls.Load() == 0 {
		t.Fatalf("expected at least one upstream poll")
	}

	// Signaling with mismatched interactionID must be rejected with 403.
	h.leaseMu.Lock()
	h.authLeases[lease.AuthToken] = lease
	h.leaseMu.Unlock()
	sigReq := httptest.NewRequest(http.MethodPost, "/v1beta/interactions/v1_other:webrtc?auth_token=auth_tokens/abc", nil)
	sigRec := httptest.NewRecorder()
	h.HandleWebRTCSignaling(sigRec, sigReq, cfgMgr.Get(), "v1_other")
	if sigRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for mismatched interactionID in WebRTC signaling, got %d", sigRec.Code)
	}
}
