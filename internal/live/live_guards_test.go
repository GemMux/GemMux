package live

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/gemmux/gemmux/internal/affinity"
	"github.com/gemmux/gemmux/internal/catalog"
	"github.com/gemmux/gemmux/internal/config"
	"github.com/gemmux/gemmux/internal/ledger"
	"github.com/gemmux/gemmux/internal/scheduler"
	"github.com/gemmux/gemmux/internal/upstream/aistudio"
	"github.com/gemmux/gemmux/internal/upstream/proxy"
	"github.com/gemmux/gemmux/internal/upstream/vertex"
	sdklive "github.com/gemmux/gemmux-sdk/live"
)

type wsGuardEnv struct {
	h        *Handler
	cfgMgr   *config.Manager
	proxySrv *httptest.Server
	mockUp   *httptest.Server
}

func newWSGuardEnv(t *testing.T, mutate func(*config.Config)) *wsGuardEnv {
	t.Helper()

	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	mockUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		mt, _, err := c.ReadMessage()
		if err != nil {
			return
		}
		_ = c.WriteMessage(mt, []byte(`{"type":"interaction.start","interaction":{"id":"v1_guard_1"}}`))
		for {
			mt2, msg2, err := c.ReadMessage()
			if err != nil {
				return
			}
			_ = c.WriteMessage(mt2, msg2)
		}
	}))
	t.Cleanup(mockUp.Close)

	dir := t.TempDir()
	cfgMgr, err := config.LoadOrCreate(filepath.Join(dir, "config.yaml"))
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	t.Cleanup(func() { _ = cfgMgr.Close() })

	if err := cfgMgr.Update(func(c *config.Config) error {
		c.Server.SQLitePath = filepath.Join(dir, "gemmux.db")
		c.Models = []config.ModelConfig{
			{ID: "gemini-live-duplex-1", UpstreamModel: "gemini-live-duplex-1", Enabled: true},
			{ID: "restricted-model", UpstreamModel: "gemini-4-live", Enabled: true},
		}
		c.Tokens = []config.ClientToken{
			{ID: "tok-1", Key: "gm-sk-1", Enabled: true, AllowedModels: []string{"gemini-live-duplex-1"}},
			{ID: "tok-2", Key: "gm-sk-2", Enabled: true},
		}
		c.Upstreams.AIStudio = []config.AIStudioChannel{{
			ID: "ais-live", Enabled: true, Priority: 0, BaseURL: mockUp.URL,
			Keys: []config.AIStudioKey{{ID: "k1", APIKey: "secret-up", ProjectID: "p1", Tier: "paid", Enabled: true}},
		}}
		if mutate != nil {
			mutate(c)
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
	aff, err := affinity.New(led.DB(), 64)
	if err != nil {
		t.Fatalf("open affinity: %v", err)
	}
	t.Cleanup(aff.Close)
	pool := proxy.NewPool()
	h := New(cfgMgr, catalog.New(), aff, scheduler.New(), led, aistudio.New(pool), vertex.New(pool), nil)
	t.Cleanup(h.Close)

	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cfg := cfgMgr.Get()
		tok := &cfg.Tokens[0]
		if r.Header.Get("X-Test-Token") == "tok-2" {
			tok = &cfg.Tokens[1]
		}
		h.HandleWebSocket(w, r, cfg, tok, sdklive.ModeLiveInteractions)
	}))
	t.Cleanup(proxySrv.Close)

	return &wsGuardEnv{h: h, cfgMgr: cfgMgr, proxySrv: proxySrv, mockUp: mockUp}
}

func TestLiveWebSocketOriginValidation(t *testing.T) {
	env := newWSGuardEnv(t, func(c *config.Config) {
		c.Live.AllowedOrigins = []string{"https://trusted.example.com", "console.example.com:8443"}
	})
	wsURL := "ws" + strings.TrimPrefix(env.proxySrv.URL, "http") + "/v1beta/interactions/live"

	// 1. Untrusted Origin must be rejected with HTTP 403 before upgrade.
	_, resp, err := websocket.DefaultDialer.Dial(wsURL, http.Header{"Origin": []string{"https://evil.example.com"}})
	if err == nil {
		t.Fatalf("expected untrusted origin dial to fail")
	}
	if resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected HTTP 403 for untrusted origin, got resp=%v err=%v", resp, err)
	}

	// 2. Malformed Origin must be rejected with HTTP 403.
	_, resp, err = websocket.DefaultDialer.Dial(wsURL, http.Header{"Origin": []string{"not-a-valid-origin"}})
	if err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected HTTP 403 for malformed origin, got resp=%v err=%v", resp, err)
	}

	// 3. Missing Origin (native SDKs / CLI tools) must succeed.
	connNoOrigin, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("expected missing Origin to succeed, got: %v", err)
	}
	_ = connNoOrigin.Close()

	// 4. Same-origin must succeed.
	connSameOrigin, _, err := websocket.DefaultDialer.Dial(wsURL, http.Header{"Origin": []string{env.proxySrv.URL}})
	if err != nil {
		t.Fatalf("expected same-origin to succeed, got: %v", err)
	}
	_ = connSameOrigin.Close()

	// 5. Full URL in live.allowed_origins must succeed.
	connAllowedFull, _, err := websocket.DefaultDialer.Dial(wsURL, http.Header{"Origin": []string{"https://trusted.example.com"}})
	if err != nil {
		t.Fatalf("expected allowlisted full origin to succeed, got: %v", err)
	}
	_ = connAllowedFull.Close()

	// 6. Host:port in live.allowed_origins must succeed.
	connAllowedHost, _, err := websocket.DefaultDialer.Dial(wsURL, http.Header{"Origin": []string{"https://console.example.com:8443"}})
	if err != nil {
		t.Fatalf("expected allowlisted host:port origin to succeed, got: %v", err)
	}
	_ = connAllowedHost.Close()
}

func TestLiveWebSocketPreUpgradeModelValidation(t *testing.T) {
	env := newWSGuardEnv(t, nil)
	baseWS := "ws" + strings.TrimPrefix(env.proxySrv.URL, "http") + "/v1beta/interactions/live"

	// Non-enabled model query param must fail with 404 before upgrade.
	_, resp, err := websocket.DefaultDialer.Dial(baseWS+"?model=unknown-model", nil)
	if err == nil || resp == nil || resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected HTTP 404 for unknown query model, got resp=%v err=%v", resp, err)
	}

	// Model disallowed for tok-1 must fail with 403 before upgrade.
	_, resp, err = websocket.DefaultDialer.Dial(baseWS+"?model=restricted-model", nil)
	if err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected HTTP 403 for forbidden query model, got resp=%v err=%v", resp, err)
	}
}

func TestLiveWebSocketSessionCaps(t *testing.T) {
	env := newWSGuardEnv(t, func(c *config.Config) {
		c.Live.MaxTokenSessions = 2
		c.Live.MaxActiveSessions = 3
	})
	wsURL := "ws" + strings.TrimPrefix(env.proxySrv.URL, "http") + "/v1beta/interactions/live"

	openSession := func(tokHeader string) *websocket.Conn {
		t.Helper()
		hdr := http.Header{}
		if tokHeader != "" {
			hdr.Set("X-Test-Token", tokHeader)
		}
		c, _, err := websocket.DefaultDialer.Dial(wsURL, hdr)
		if err != nil {
			t.Fatalf("dial session (%s): %v", tokHeader, err)
		}
		if err := c.WriteMessage(websocket.TextMessage, []byte(`{"model":"gemini-live-duplex-1"}`)); err != nil {
			t.Fatalf("write setup: %v", err)
		}
		_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
		if _, _, err := c.ReadMessage(); err != nil {
			t.Fatalf("read start: %v", err)
		}
		return c
	}

	// Open 2 sessions for tok-1 -> hits per-token cap (2).
	c1 := openSession("tok-1")
	defer c1.Close()
	c2 := openSession("tok-1")
	defer c2.Close()

	// 3rd session for tok-1 must be rejected with HTTP 429 before upgrade.
	_, resp, err := websocket.DefaultDialer.Dial(wsURL, http.Header{"X-Test-Token": []string{"tok-1"}})
	if err == nil || resp == nil || resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected HTTP 429 when per-token WS cap reached, got resp=%v err=%v", resp, err)
	}

	// tok-2 can open 1 session -> hits global cap (3).
	c3 := openSession("tok-2")
	defer c3.Close()

	// 2nd session for tok-2 must be rejected with HTTP 429 due to global cap.
	_, resp, err = websocket.DefaultDialer.Dial(wsURL, http.Header{"X-Test-Token": []string{"tok-2"}})
	if err == nil || resp == nil || resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected HTTP 429 when global WS cap reached, got resp=%v err=%v", resp, err)
	}

	// Closing c1 must release its slot so tok-1 can connect again.
	_ = c1.Close()
	deadline := time.Now().Add(3 * time.Second)
	var c4 *websocket.Conn
	for time.Now().Before(deadline) {
		var dialErr error
		c4, _, dialErr = websocket.DefaultDialer.Dial(wsURL, http.Header{"X-Test-Token": []string{"tok-1"}})
		if dialErr == nil {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if c4 == nil {
		t.Fatalf("expected WS slot to be released after closing c1")
	}
	_ = c4.Close()
}

func TestLiveWebSocketFrameReadLimits(t *testing.T) {
	env := newWSGuardEnv(t, func(c *config.Config) {
		c.Live.MaxDownstreamFrameBytes = 4096
		c.Live.MaxUpstreamFrameBytes = 4096
	})
	wsURL := "ws" + strings.TrimPrefix(env.proxySrv.URL, "http") + "/v1beta/interactions/live"

	// 1. Oversized setup frame (> 4096 bytes) must terminate the connection cleanly.
	connSetup, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial for setup limit test: %v", err)
	}
	defer connSetup.Close()
	oversizedSetup := `{"model":"gemini-live-duplex-1","pad":"` + strings.Repeat("a", 5000) + `"}`
	_ = connSetup.WriteMessage(websocket.TextMessage, []byte(oversizedSetup))
	_ = connSetup.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, _, err := connSetup.ReadMessage(); err == nil {
		t.Fatalf("expected connection to close on oversized setup frame")
	}

	// 2. Valid setup followed by oversized media frame must close cleanly.
	connMedia, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial for media limit test: %v", err)
	}
	defer connMedia.Close()
	if err := connMedia.WriteMessage(websocket.TextMessage, []byte(`{"model":"gemini-live-duplex-1"}`)); err != nil {
		t.Fatalf("write setup: %v", err)
	}
	_ = connMedia.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, _, err := connMedia.ReadMessage(); err != nil {
		t.Fatalf("read start: %v", err)
	}

	var wg sync.WaitGroup
	wg.Add(1)
	readErrCh := make(chan error, 1)
	go func() {
		defer wg.Done()
		_ = connMedia.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, _, rErr := connMedia.ReadMessage()
		readErrCh <- rErr
	}()

	_ = connMedia.WriteMessage(websocket.BinaryMessage, make([]byte, 8192))
	wg.Wait()
	if rErr := <-readErrCh; rErr == nil {
		t.Fatalf("expected connection to close on oversized media frame")
	}
}
