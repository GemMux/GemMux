package live

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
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

func TestLiveWebSocketProxyAndProxiedWebRTCGating(t *testing.T) {
	// 1. Mock upstream Live Interactions WebSocket server.
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	var upstreamReceivedFirst string
	mockUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		mt, msg, err := c.ReadMessage()
		if err != nil {
			return
		}
		upstreamReceivedFirst = string(msg)
		_ = c.WriteMessage(mt, []byte(`{"type":"interaction.start","interaction":{"id":"v1_live_sess_1"}}`))
		for {
			mt2, msg2, err := c.ReadMessage()
			if err != nil {
				return
			}
			_ = c.WriteMessage(mt2, msg2)
		}
	}))
	defer mockUp.Close()

	dir := t.TempDir()
	cfgMgr, _ := config.LoadOrCreate(filepath.Join(dir, "config.yaml"))
	_ = cfgMgr.Update(func(c *config.Config) error {
		c.Server.SQLitePath = filepath.Join(dir, "gemmux.db")
		c.Models = append(c.Models, config.ModelConfig{
			ID: "my-duplex", UpstreamModel: "gemini-live-duplex-1", Enabled: true,
		})
		c.Upstreams.AIStudio = []config.AIStudioChannel{{
			ID: "ais-live", Enabled: true, Priority: 0, BaseURL: mockUp.URL,
			Keys: []config.AIStudioKey{{ID: "k1", APIKey: "secret-up", ProjectID: "p1", Tier: "paid", Enabled: true}},
		}}
		return nil
	})

	led, _ := ledger.Open(cfgMgr.Get().Server.SQLitePath)
	defer led.Close()
	aff, _ := affinity.New(led.DB(), 256)
	defer aff.Close()
	pool := proxy.NewPool()
	h := New(cfgMgr, catalog.New(), aff, scheduler.New(), led, aistudio.New(pool), vertex.New(pool), nil)

	cfg := cfgMgr.Get()
	tok := &cfg.Tokens[0]

	// 2. Expose GemMux Live Interactions WSS endpoint on a test server.
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.HandleWebSocket(w, r, cfgMgr.Get(), tok, sdklive.ModeLiveInteractions)
	}))
	defer proxySrv.Close()

	wsURL := "ws" + strings.TrimPrefix(proxySrv.URL, "http") + "/v1beta/interactions/live"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial gemmux ws: %v", err)
	}
	defer conn.Close()

	// Send setup frame using alias "my-duplex" -> must be rewritten to "gemini-live-duplex-1".
	if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"model":"my-duplex","store":false}`)); err != nil {
		t.Fatalf("write setup: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, respMsg, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read start event: %v", err)
	}
	if !strings.Contains(string(respMsg), "v1_live_sess_1") {
		t.Fatalf("unexpected ws reply: %s", respMsg)
	}
	if !strings.Contains(upstreamReceivedFirst, "gemini-live-duplex-1") {
		t.Fatalf("expected alias rewritten to gemini-live-duplex-1 upstream, got: %s", upstreamReceivedFirst)
	}

	// 3. Verify WebRTC auth_tokens is rejected with 422 when channel uses proxy_url!
	_ = aff.PutSync(affinity.Record{
		ResourceID: "v1_proxied_inter", ResourceKind: "interaction", TokenID: tok.ID,
		BackendFamily: "aistudio", ChannelID: "ais-proxied", ProjectID: "p-proxy", KeyID: "kp",
	})
	_ = cfgMgr.Update(func(c *config.Config) error {
		c.Upstreams.AIStudio = append(c.Upstreams.AIStudio, config.AIStudioChannel{
			ID: "ais-proxied", Enabled: true, Priority: 1, ProxyURL: "socks5://127.0.0.1:1080",
			Keys: []config.AIStudioKey{{ID: "kp", APIKey: "k", ProjectID: "p-proxy", Enabled: true}},
		})
		return nil
	})

	reqRTC := httptest.NewRequest(http.MethodPost, "/v1beta/interactions/v1_proxied_inter/auth_tokens", bytes.NewReader([]byte(`{}`)))
	recRTC := httptest.NewRecorder()
	h.HandleWebRTCAuthToken(recRTC, reqRTC, cfgMgr.Get(), tok, "v1_proxied_inter")
	if recRTC.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 gating WebRTC on proxied channel, got %d: %s", recRTC.Code, recRTC.Body.String())
	}
}

func TestLiveUnexpectedClientDisconnectSendsInteractionComplete(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	completeCh := make(chan string, 1)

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
		_ = c.WriteMessage(mt, []byte(`{"type":"interaction.start","interaction":{"id":"v1_genie4_sess_99"}}`))
		for {
			_, msg, err := c.ReadMessage()
			if err != nil {
				return
			}
			if strings.Contains(string(msg), "interaction.complete") {
				select {
				case completeCh <- string(msg):
				default:
				}
				return
			}
		}
	}))
	defer mockUp.Close()

	dir := t.TempDir()
	cfgMgr, _ := config.LoadOrCreate(filepath.Join(dir, "config.yaml"))
	_ = cfgMgr.Update(func(c *config.Config) error {
		c.Server.SQLitePath = filepath.Join(dir, "gemmux.db")
		c.Models = append(c.Models, config.ModelConfig{
			ID: "genie-4", UpstreamModel: "genie-4", Enabled: true,
		})
		c.Upstreams.AIStudio = []config.AIStudioChannel{{
			ID: "ais-genie", Enabled: true, Priority: 0, BaseURL: mockUp.URL,
			Keys: []config.AIStudioKey{{ID: "k1", APIKey: "secret-up", ProjectID: "p1", Tier: "paid", Enabled: true}},
		}}
		return nil
	})

	led, _ := ledger.Open(cfgMgr.Get().Server.SQLitePath)
	defer led.Close()
	aff, _ := affinity.New(led.DB(), 64)
	defer aff.Close()
	pool := proxy.NewPool()
	h := New(cfgMgr, catalog.New(), aff, scheduler.New(), led, aistudio.New(pool), vertex.New(pool), nil)

	tok := &cfgMgr.Get().Tokens[0]
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.HandleWebSocket(w, r, cfgMgr.Get(), tok, sdklive.ModeLiveInteractions)
	}))
	defer proxySrv.Close()

	wsURL := "ws" + strings.TrimPrefix(proxySrv.URL, "http") + "/v1beta/interactions/live"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial gemmux ws: %v", err)
	}
	if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"model":"genie-4"}`)); err != nil {
		t.Fatalf("write setup: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, _, err := conn.ReadMessage(); err != nil {
		t.Fatalf("read start event: %v", err)
	}

	// Abruptly close client connection without sending interaction.complete.
	_ = conn.Close()

	select {
	case frame := <-completeCh:
		if !strings.Contains(frame, "v1_genie4_sess_99") {
			t.Fatalf("expected interaction.complete to include interaction id v1_genie4_sess_99, got %s", frame)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for proactive upstream interaction.complete on client disconnect")
	}
}
