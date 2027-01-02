package live

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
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
	h.startWebRTCWatchdog(cfgMgr.Get(), lease, nil)
	h.startWebRTCWatchdog(cfgMgr.Get(), lease, nil)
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

type webrtcTestEnv struct {
	h      *Handler
	cfgMgr *config.Manager
	led    *ledger.Ledger
	aff    *affinity.Store
}

func newWebRTCTestEnv(t *testing.T, upstreamURL string, tokBudget, chBudget config.BudgetConfig) *webrtcTestEnv {
	t.Helper()
	dir := t.TempDir()
	cfgMgr, err := config.LoadOrCreate(filepath.Join(dir, "config.yaml"))
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	t.Cleanup(func() { _ = cfgMgr.Close() })
	if err := cfgMgr.Update(func(c *config.Config) error {
		c.Live.BillingPulseSec = 1
		c.Live.MaxSessionMinutes = 5
		c.Tokens = []config.ClientToken{{
			ID:      "tok-1",
			Key:     "gm-sk-1",
			Enabled: true,
			Budget:  tokBudget,
		}}
		c.Upstreams.AIStudio = []config.AIStudioChannel{{
			ID:       "ais-1",
			Enabled:  true,
			Priority: 0,
			BaseURL:  upstreamURL,
			Budget:   chBudget,
			Keys: []config.AIStudioKey{{
				ID:        "k1",
				APIKey:    "AIzaSy-test",
				ProjectID: "p1",
				Tier:      "paid",
				Enabled:   true,
			}},
		}}
		return nil
	}); err != nil {
		t.Fatalf("update config: %v", err)
	}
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
	t.Cleanup(h.Close)
	return &webrtcTestEnv{h: h, cfgMgr: cfgMgr, led: led, aff: aff}
}

func (e *webrtcTestEnv) seedInteraction(t *testing.T, interactionID string) {
	t.Helper()
	if err := e.aff.PutSync(affinity.Record{
		ResourceID:    interactionID,
		ResourceKind:  "interaction",
		BackendFamily: "aistudio",
		ChannelID:     "ais-1",
		ProjectID:     "p1",
		KeyID:         "k1",
		TokenID:       "tok-1",
	}); err != nil {
		t.Fatalf("seed affinity: %v", err)
	}
}

func (e *webrtcTestEnv) mintAuthToken(interactionID string) *httptest.ResponseRecorder {
	cfg := e.cfgMgr.Get()
	tok := &cfg.Tokens[0]
	req := httptest.NewRequest(http.MethodPost, "/v1beta/interactions/"+interactionID+"/auth_tokens", bytes.NewReader([]byte(`{}`)))
	rec := httptest.NewRecorder()
	e.h.HandleWebRTCAuthToken(rec, req, cfg, tok, interactionID)
	return rec
}

func (e *webrtcTestEnv) signalWebRTC(interactionID, authTok string) *httptest.ResponseRecorder {
	cfg := e.cfgMgr.Get()
	req := httptest.NewRequest(http.MethodPost, "/v1beta/interactions/"+interactionID+":webrtc?auth_token="+authTok, strings.NewReader("v=0\r\n"))
	rec := httptest.NewRecorder()
	e.h.HandleWebRTCSignaling(rec, req, cfg, interactionID)
	return rec
}

func waitActiveSessions(t *testing.T, h *Handler, want int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if len(h.ActiveSessionsSnapshot()) == want {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for active sessions=%d, got %d", want, len(h.ActiveSessionsSnapshot()))
}

func TestWebRTCOverBudgetRejectionTokenAndChannel(t *testing.T) {
	var upstreamCalls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/auth_tokens") {
			_, _ = w.Write([]byte(`{"token":"auth_tokens/tok-ok"}`))
			return
		}
		_, _ = w.Write([]byte(`{"sdp":"answer"}`))
	}))
	defer up.Close()

	// 1. Token daily USD budget already exhausted -> both auth_tokens and :webrtc return 429 with zero upstream calls.
	envTok := newWebRTCTestEnv(t, up.URL, config.BudgetConfig{DailyUSD: 0.05}, config.BudgetConfig{})
	envTok.seedInteraction(t, "v1_over_tok")

	rec := envTok.mintAuthToken("v1_over_tok")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 on over-budget token auth_tokens, got %d: %s", rec.Code, rec.Body.String())
	}
	if upstreamCalls.Load() != 0 {
		t.Fatalf("expected zero upstream calls on over-budget auth_tokens, got %d", upstreamCalls.Load())
	}

	// Pre-seed a valid authTokenLease so we can exercise HandleWebRTCSignaling directly.
	cfg := envTok.cfgMgr.Get()
	envTok.h.leaseMu.Lock()
	envTok.h.authLeases["auth_tokens/seeded-tok"] = &authTokenLease{
		AuthToken:     "auth_tokens/seeded-tok",
		InteractionID: "v1_over_tok",
		TokenID:       "tok-1",
		ChannelID:     "ais-1",
		Candidate: scheduler.Candidate{
			BackendFamily:   "aistudio",
			ChannelID:       "ais-1",
			KeyID:           "k1",
			AIStudioChannel: &cfg.Upstreams.AIStudio[0],
			AIStudioKey:     &cfg.Upstreams.AIStudio[0].Keys[0],
		},
		Model:     "gemini-live-duplex-1",
		ExpiresAt: time.Now().UTC().Add(5 * time.Minute),
	}
	envTok.h.leaseMu.Unlock()

	sigRec := envTok.signalWebRTC("v1_over_tok", "auth_tokens/seeded-tok")
	if sigRec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 on over-budget token :webrtc, got %d: %s", sigRec.Code, sigRec.Body.String())
	}
	if upstreamCalls.Load() != 0 {
		t.Fatalf("expected zero upstream calls on over-budget :webrtc, got %d", upstreamCalls.Load())
	}

	// 2. Channel USD budget already exhausted -> both auth_tokens and :webrtc return 429 with zero upstream calls.
	envCh := newWebRTCTestEnv(t, up.URL, config.BudgetConfig{}, config.BudgetConfig{TotalUSD: 0.05})
	envCh.seedInteraction(t, "v1_over_ch")

	recCh := envCh.mintAuthToken("v1_over_ch")
	if recCh.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 on over-budget channel auth_tokens, got %d: %s", recCh.Code, recCh.Body.String())
	}
	if upstreamCalls.Load() != 0 {
		t.Fatalf("expected zero upstream calls on over-budget channel auth_tokens, got %d", upstreamCalls.Load())
	}

	cfgCh := envCh.cfgMgr.Get()
	envCh.h.leaseMu.Lock()
	envCh.h.authLeases["auth_tokens/seeded-ch"] = &authTokenLease{
		AuthToken:     "auth_tokens/seeded-ch",
		InteractionID: "v1_over_ch",
		TokenID:       "tok-1",
		ChannelID:     "ais-1",
		Candidate: scheduler.Candidate{
			BackendFamily:   "aistudio",
			ChannelID:       "ais-1",
			KeyID:           "k1",
			AIStudioChannel: &cfgCh.Upstreams.AIStudio[0],
			AIStudioKey:     &cfgCh.Upstreams.AIStudio[0].Keys[0],
		},
		Model:     "gemini-live-duplex-1",
		ExpiresAt: time.Now().UTC().Add(5 * time.Minute),
	}
	envCh.h.leaseMu.Unlock()

	sigRecCh := envCh.signalWebRTC("v1_over_ch", "auth_tokens/seeded-ch")
	if sigRecCh.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 on over-budget channel :webrtc, got %d: %s", sigRecCh.Code, sigRecCh.Body.String())
	}
	if upstreamCalls.Load() != 0 {
		t.Fatalf("expected zero upstream calls on over-budget channel :webrtc, got %d", upstreamCalls.Load())
	}
}

func TestWebRTCMaxConcurrencyEnforcementAndCleanRelease(t *testing.T) {
	var completeFirst atomic.Bool
	var secondSignalingHits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/auth_tokens"):
			if strings.Contains(r.URL.Path, "v1_conc_1") {
				_, _ = w.Write([]byte(`{"token":"auth_tokens/c1"}`))
			} else {
				_, _ = w.Write([]byte(`{"token":"auth_tokens/c2"}`))
			}
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, ":webrtc"):
			if strings.Contains(r.URL.Path, "v1_conc_2") {
				secondSignalingHits.Add(1)
			}
			_, _ = w.Write([]byte(`{"sdp":"answer"}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1beta/interactions/"):
			if strings.HasSuffix(r.URL.Path, "v1_conc_1") && completeFirst.Load() {
				_, _ = w.Write([]byte(`{"id":"v1_conc_1","status":"completed"}`))
				return
			}
			_, _ = w.Write([]byte(`{"id":"v1_conc_1","status":"in_progress"}`))
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer up.Close()

	env := newWebRTCTestEnv(t, up.URL, config.BudgetConfig{MaxConcurrency: 1}, config.BudgetConfig{})
	env.seedInteraction(t, "v1_conc_1")
	env.seedInteraction(t, "v1_conc_2")

	// Mint both auth tokens sequentially before starting any WebRTC session:
	// each minting lease must be released when HandleWebRTCAuthToken returns.
	if rec := env.mintAuthToken("v1_conc_1"); rec.Code != http.StatusOK {
		t.Fatalf("mint c1 failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec := env.mintAuthToken("v1_conc_2"); rec.Code != http.StatusOK {
		t.Fatalf("mint c2 failed (minting lease leaked?): %d %s", rec.Code, rec.Body.String())
	}

	// Start session 1 -> acquires the single MaxConcurrency slot and transfers it to watchdog.
	if rec := env.signalWebRTC("v1_conc_1", "auth_tokens/c1"); rec.Code != http.StatusOK {
		t.Fatalf("signal c1 failed: %d %s", rec.Code, rec.Body.String())
	}
	waitActiveSessions(t, env.h, 1, 2*time.Second)

	// While session 1 is active, session 2 signaling AND new auth_token minting must fail with 429 and zero upstream calls.
	if rec := env.signalWebRTC("v1_conc_2", "auth_tokens/c2"); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 for concurrent session 2 :webrtc, got %d: %s", rec.Code, rec.Body.String())
	}
	if secondSignalingHits.Load() != 0 {
		t.Fatalf("expected zero upstream signaling calls for rejected session 2, got %d", secondSignalingHits.Load())
	}
	if rec := env.mintAuthToken("v1_conc_2"); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 for concurrent auth_tokens while slot held, got %d: %s", rec.Code, rec.Body.String())
	}

	// Allow session 1 to finish cleanly -> watchdog settles with CostMicroUSD=0 and releases the slot.
	completeFirst.Store(true)
	waitActiveSessions(t, env.h, 0, 4*time.Second)

	// Now session 2 must succeed!
	if rec := env.signalWebRTC("v1_conc_2", "auth_tokens/c2"); rec.Code != http.StatusOK {
		t.Fatalf("expected session 2 to succeed after session 1 exited, got %d: %s", rec.Code, rec.Body.String())
	}
	waitActiveSessions(t, env.h, 1, 2*time.Second)
	if secondSignalingHits.Load() != 1 {
		t.Fatalf("expected 1 upstream signaling call for session 2, got %d", secondSignalingHits.Load())
	}

	// Handler.Close() must cleanly release the held concurrency slot.
	env.h.Close()
	lease, err := env.led.Reserve("tok-1", "ais-1", 0, false, config.BudgetConfig{MaxConcurrency: 1}, config.BudgetConfig{})
	if err != nil {
		t.Fatalf("expected slot released after Handler.Close(), got Reserve err: %v", err)
	}
	lease.Release()
}

func TestWebRTCDuplicateSignalingAndUpstreamErrorDoNotLeakLease(t *testing.T) {
	var failSignaling atomic.Bool
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/auth_tokens"):
			if strings.Contains(r.URL.Path, "v1_dup_1") {
				_, _ = w.Write([]byte(`{"token":"auth_tokens/d1"}`))
			} else {
				_, _ = w.Write([]byte(`{"token":"auth_tokens/d2"}`))
			}
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, ":webrtc"):
			if failSignaling.Load() {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"error":"upstream boom"}`))
				return
			}
			_, _ = w.Write([]byte(`{"sdp":"answer"}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1beta/interactions/"):
			_, _ = w.Write([]byte(`{"status":"in_progress"}`))
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer up.Close()

	// Allow MaxConcurrency=2 and TotalUSD=0.25 (enough for 2 deposits of $0.10, NOT 3).
	env := newWebRTCTestEnv(t, up.URL, config.BudgetConfig{MaxConcurrency: 2, TotalUSD: 0.25}, config.BudgetConfig{})
	env.seedInteraction(t, "v1_dup_1")
	env.seedInteraction(t, "v1_dup_2")

	if rec := env.mintAuthToken("v1_dup_1"); rec.Code != http.StatusOK {
		t.Fatalf("mint d1: %d", rec.Code)
	}
	if rec := env.mintAuthToken("v1_dup_2"); rec.Code != http.StatusOK {
		t.Fatalf("mint d2: %d", rec.Code)
	}

	// Non-2xx upstream signaling must release its lease immediately.
	failSignaling.Store(true)
	if rec := env.signalWebRTC("v1_dup_1", "auth_tokens/d1"); rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 on failed signaling, got %d", rec.Code)
	}
	failSignaling.Store(false)

	// Start v1_dup_1, then send repeated :webrtc signaling for the SAME interactionID multiple times.
	if rec := env.signalWebRTC("v1_dup_1", "auth_tokens/d1"); rec.Code != http.StatusOK {
		t.Fatalf("first signal d1: %d %s", rec.Code, rec.Body.String())
	}
	for i := 0; i < 3; i++ {
		if rec := env.signalWebRTC("v1_dup_1", "auth_tokens/d1"); rec.Code != http.StatusOK {
			t.Fatalf("duplicate signal #%d for d1 failed (slot/deposit leaked?): %d %s", i+1, rec.Code, rec.Body.String())
		}
	}
	if got := len(env.h.ActiveSessionsSnapshot()); got != 1 {
		t.Fatalf("expected 1 deduplicated watchdog session, got %d", got)
	}

	// Starting v1_dup_2 must still succeed because duplicates released their slots and deposits.
	if rec := env.signalWebRTC("v1_dup_2", "auth_tokens/d2"); rec.Code != http.StatusOK {
		t.Fatalf("expected d2 to acquire slot 2 without leak, got %d: %s", rec.Code, rec.Body.String())
	}
	waitActiveSessions(t, env.h, 2, 2*time.Second)
}

func TestWebRTCWatchdogLiveBudgetReductionAndTokenDisableCutoff(t *testing.T) {
	t.Run("live token budget reduction", func(t *testing.T) {
		var revokes atomic.Int32
		var cancels atomic.Int32
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/auth_tokens"):
				_, _ = w.Write([]byte(`{"token":"auth_tokens/live-b1"}`))
			case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, ":webrtc"):
				_, _ = w.Write([]byte(`{"sdp":"answer"}`))
			case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1beta/interactions/"):
				_, _ = w.Write([]byte(`{"id":"v1_live_b1","status":"in_progress"}`))
			case r.Method == http.MethodDelete && strings.Contains(r.URL.Path, "/auth_tokens/"):
				revokes.Add(1)
				w.WriteHeader(http.StatusOK)
			case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/cancel"):
				cancels.Add(1)
				w.WriteHeader(http.StatusOK)
			default:
				w.WriteHeader(http.StatusOK)
			}
		}))
		defer up.Close()

		// Start with generous token budget ($100) and MaxConcurrency=1.
		env := newWebRTCTestEnv(t, up.URL, config.BudgetConfig{DailyUSD: 100.0, MaxConcurrency: 1}, config.BudgetConfig{})
		env.seedInteraction(t, "v1_live_b1")

		if rec := env.mintAuthToken("v1_live_b1"); rec.Code != http.StatusOK {
			t.Fatalf("mint failed: %d %s", rec.Code, rec.Body.String())
		}
		if rec := env.signalWebRTC("v1_live_b1", "auth_tokens/live-b1"); rec.Code != http.StatusOK {
			t.Fatalf("signal failed: %d %s", rec.Code, rec.Body.String())
		}
		waitActiveSessions(t, env.h, 1, 2*time.Second)

		// Admin lowers token DailyUSD cap below a single 1s pulse (~$0.0015).
		if err := env.cfgMgr.Update(func(c *config.Config) error {
			c.Tokens[0].Budget.DailyUSD = 0.0001
			return nil
		}); err != nil {
			t.Fatalf("update token budget: %v", err)
		}

		// Watchdog must cut off the session on the next 1s billing pulse.
		waitActiveSessions(t, env.h, 0, 4*time.Second)
		if revokes.Load() == 0 || cancels.Load() == 0 {
			t.Fatalf("expected upstream revoke (%d) and cancel (%d) after live budget reduction", revokes.Load(), cancels.Load())
		}

		// Verify the concurrency slot was released.
		ls, err := env.led.Reserve("tok-1", "ais-1", 0, false, config.BudgetConfig{MaxConcurrency: 1}, config.BudgetConfig{})
		if err != nil {
			t.Fatalf("expected concurrency slot released after budget cutoff, got: %v", err)
		}
		ls.Release()
	})

	t.Run("live channel budget reduction", func(t *testing.T) {
		var cancels atomic.Int32
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/auth_tokens"):
				_, _ = w.Write([]byte(`{"token":"auth_tokens/live-c1"}`))
			case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, ":webrtc"):
				_, _ = w.Write([]byte(`{"sdp":"answer"}`))
			case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1beta/interactions/"):
				_, _ = w.Write([]byte(`{"id":"v1_live_c1","status":"in_progress"}`))
			case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/cancel"):
				cancels.Add(1)
				w.WriteHeader(http.StatusOK)
			default:
				w.WriteHeader(http.StatusOK)
			}
		}))
		defer up.Close()

		env := newWebRTCTestEnv(t, up.URL, config.BudgetConfig{}, config.BudgetConfig{DailyUSD: 100.0})
		env.seedInteraction(t, "v1_live_c1")

		if rec := env.mintAuthToken("v1_live_c1"); rec.Code != http.StatusOK {
			t.Fatalf("mint failed: %d", rec.Code)
		}
		if rec := env.signalWebRTC("v1_live_c1", "auth_tokens/live-c1"); rec.Code != http.StatusOK {
			t.Fatalf("signal failed: %d", rec.Code)
		}
		waitActiveSessions(t, env.h, 1, 2*time.Second)

		if err := env.cfgMgr.Update(func(c *config.Config) error {
			c.Upstreams.AIStudio[0].Budget.DailyUSD = 0.0001
			return nil
		}); err != nil {
			t.Fatalf("update channel budget: %v", err)
		}

		waitActiveSessions(t, env.h, 0, 4*time.Second)
		if cancels.Load() == 0 {
			t.Fatalf("expected upstream cancel after live channel budget reduction")
		}
	})

	t.Run("live token disable", func(t *testing.T) {
		var cancels atomic.Int32
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/auth_tokens"):
				_, _ = w.Write([]byte(`{"token":"auth_tokens/live-d1"}`))
			case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, ":webrtc"):
				_, _ = w.Write([]byte(`{"sdp":"answer"}`))
			case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1beta/interactions/"):
				_, _ = w.Write([]byte(`{"id":"v1_live_d1","status":"in_progress"}`))
			case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/cancel"):
				cancels.Add(1)
				w.WriteHeader(http.StatusOK)
			default:
				w.WriteHeader(http.StatusOK)
			}
		}))
		defer up.Close()

		env := newWebRTCTestEnv(t, up.URL, config.BudgetConfig{MaxConcurrency: 1}, config.BudgetConfig{})
		env.seedInteraction(t, "v1_live_d1")

		if rec := env.mintAuthToken("v1_live_d1"); rec.Code != http.StatusOK {
			t.Fatalf("mint failed: %d", rec.Code)
		}
		if rec := env.signalWebRTC("v1_live_d1", "auth_tokens/live-d1"); rec.Code != http.StatusOK {
			t.Fatalf("signal failed: %d", rec.Code)
		}
		waitActiveSessions(t, env.h, 1, 2*time.Second)

		if err := env.cfgMgr.Update(func(c *config.Config) error {
			c.Tokens[0].Enabled = false
			return nil
		}); err != nil {
			t.Fatalf("disable token: %v", err)
		}

		waitActiveSessions(t, env.h, 0, 4*time.Second)
		if cancels.Load() == 0 {
			t.Fatalf("expected upstream cancel after live token disable")
		}
	})
}

func TestWebRTCFailClosedOnEmptyTokenID(t *testing.T) {
	var upstreamHits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"token":"auth_tokens/should-not-mint"}`))
	}))
	defer up.Close()

	env := newWebRTCTestEnv(t, up.URL, config.BudgetConfig{}, config.BudgetConfig{})
	env.seedInteraction(t, "v1_owned")

	// Seed an ownerless legacy interaction (TokenID == "").
	if err := env.aff.PutSync(affinity.Record{
		ResourceID:    "v1_ownerless",
		ResourceKind:  "interaction",
		BackendFamily: "aistudio",
		ChannelID:     "ais-1",
		ProjectID:     "p1",
		KeyID:         "k1",
		TokenID:       "",
	}); err != nil {
		t.Fatalf("seed ownerless affinity: %v", err)
	}

	cfg := env.cfgMgr.Get()
	validTok := &cfg.Tokens[0]

	// 1. HandleWebRTCAuthToken must return 404 when tok is nil, tok.ID is empty, or rec.TokenID is empty.
	cases := []struct {
		name          string
		tok           *config.ClientToken
		interactionID string
	}{
		{name: "nil token", tok: nil, interactionID: "v1_owned"},
		{name: "empty token id", tok: &config.ClientToken{ID: "", Key: "gm-sk-empty", Enabled: true}, interactionID: "v1_owned"},
		{name: "ownerless affinity record", tok: validTok, interactionID: "v1_ownerless"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/v1beta/interactions/"+tc.interactionID+"/auth_tokens", bytes.NewReader([]byte(`{}`)))
			rec := httptest.NewRecorder()
			env.h.HandleWebRTCAuthToken(rec, req, cfg, tc.tok, tc.interactionID)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("expected 404 for %s, got %d: %s", tc.name, rec.Code, rec.Body.String())
			}
		})
	}

	// 2. resolveTokenState must return active=false for an empty tokenID.
	if _, active, found := resolveTokenState(cfg, ""); active || found {
		t.Fatalf("expected resolveTokenState(cfg, \"\") to return active=false, found=false; got active=%v found=%v", active, found)
	}

	// 3. HandleWebRTCSignaling must reject a lease with empty TokenID with HTTP 401.
	env.h.leaseMu.Lock()
	env.h.authLeases["auth_tokens/empty-tok"] = &authTokenLease{
		AuthToken:     "auth_tokens/empty-tok",
		InteractionID: "v1_owned",
		TokenID:       "",
		ChannelID:     "ais-1",
		Candidate: scheduler.Candidate{
			BackendFamily:   "aistudio",
			ChannelID:       "ais-1",
			AIStudioChannel: &cfg.Upstreams.AIStudio[0],
			AIStudioKey:     &cfg.Upstreams.AIStudio[0].Keys[0],
		},
		Model:     "gemini-live-duplex-1",
		ExpiresAt: time.Now().UTC().Add(5 * time.Minute),
	}
	env.h.leaseMu.Unlock()

	sigRec := env.signalWebRTC("v1_owned", "auth_tokens/empty-tok")
	if sigRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for WebRTC signaling with empty lease TokenID, got %d: %s", sigRec.Code, sigRec.Body.String())
	}
	if upstreamHits.Load() != 0 {
		t.Fatalf("expected 0 upstream hits for fail-closed WebRTC checks, got %d", upstreamHits.Load())
	}
}
