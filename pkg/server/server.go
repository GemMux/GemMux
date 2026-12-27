// Package server provides the embeddable, lifecycle-managed GemMux server
// engine shared by the headless CLI/Docker binary (cmd/gemmux), the Wails
// native desktop tray app (desktop/), and custom community Go distributions
// registering Track A pkg/plugin plugins.
package server

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/gemmux/gemmux"
	"github.com/gemmux/gemmux/internal/admin"
	"github.com/gemmux/gemmux/internal/affinity"
	"github.com/gemmux/gemmux/internal/audio"
	"github.com/gemmux/gemmux/internal/catalog"
	"github.com/gemmux/gemmux/internal/config"
	"github.com/gemmux/gemmux/internal/desktop"
	"github.com/gemmux/gemmux/internal/files"
	"github.com/gemmux/gemmux/internal/gateway"
	"github.com/gemmux/gemmux/internal/ledger"
	"github.com/gemmux/gemmux/internal/live"
	"github.com/gemmux/gemmux/internal/scheduler"
	"github.com/gemmux/gemmux/internal/upstream/aistudio"
	"github.com/gemmux/gemmux/internal/upstream/proxy"
	"github.com/gemmux/gemmux/internal/upstream/vertex"
	"github.com/gemmux/gemmux/internal/wasmhost"
	"github.com/gemmux/gemmux/pkg/plugin"
)

// Options configures an embedded or standalone GemMux Server instance.
type Options struct {
	ConfigPath string
	ListenAddr string
	Plugins    []plugin.Plugin // Optional Track A compile-time Go plugins
}

// Server owns all GemMux subsystems and HTTP lifecycle.
type Server struct {
	cfgMgr   *config.Manager
	ledger   *ledger.Ledger
	affinity *affinity.Store
	files    *files.Manager
	wasm     *wasmhost.Manager
	httpSrv  *http.Server
	addr     string
}

// New initializes every GemMux subsystem (config, SQLite ledger, affinity,
// Files Store-and-Forward, Audio, Live WS/WebRTC, wazero WASM host, Admin API,
// and embedded WebUI) without starting to listen yet.
func New(ctx context.Context, opts Options) (*Server, error) {
	if strings.TrimSpace(opts.ConfigPath) == "" {
		opts.ConfigPath = "config.yaml"
	}
	cfgMgr, err := config.LoadOrCreate(opts.ConfigPath)
	if err != nil {
		return nil, fmt.Errorf("load config %s: %w", opts.ConfigPath, err)
	}

	cfg := cfgMgr.Get()
	listenAddr := opts.ListenAddr
	if listenAddr == "" {
		listenAddr = cfg.Server.Listen
	}

	led, err := ledger.Open(cfg.Server.SQLitePath)
	if err != nil {
		_ = cfgMgr.Close()
		return nil, fmt.Errorf("open sqlite ledger: %w", err)
	}

	aff, err := affinity.New(led.DB(), 65536)
	if err != nil {
		_ = led.Close()
		_ = cfgMgr.Close()
		return nil, fmt.Errorf("init affinity store: %w", err)
	}

	cat := catalog.New()
	if cfg.Server.PriceSyncURL != "" {
		go func() {
			pCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if n, err := cat.SyncRemotePricing(pCtx, nil, cfg.Server.PriceSyncURL); err != nil {
				log.Printf("[gemmux] remote pricing sync warning: %v", err)
			} else if n > 0 {
				log.Printf("[gemmux] synced %d remote pricing specs", n)
			}
		}()
	}

	sched := scheduler.New()
	proxyPool := proxy.NewPool()
	aisTrans := aistudio.New(proxyPool)
	vtxTrans := vertex.New(proxyPool)

	fileMgr, err := files.New(cfgMgr, led.DB(), proxyPool, vtxTrans)
	if err != nil {
		aff.Close()
		_ = led.Close()
		_ = cfgMgr.Close()
		return nil, fmt.Errorf("init files manager: %w", err)
	}
	go func() {
		pCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		fileMgr.ProbeGCSLifecycle(pCtx)
	}()

	plugReg := plugin.NewRegistry()
	for _, p := range opts.Plugins {
		plugReg.Register(p)
	}

	wasmMgr, err := wasmhost.New(ctx, cfgMgr)
	if err != nil {
		log.Printf("[gemmux] warning: wazero wasmhost init failed: %v", err)
	} else {
		plugReg.Register(wasmMgr)
		if err := wasmMgr.StartWatch(func(wErr error) {
			log.Printf("[gemmux] wasm plugin watch error: %v", wErr)
		}); err != nil {
			log.Printf("[gemmux] warning: wasm plugin watcher unavailable: %v", err)
		}
	}

	cfgMgr.OnReload(func(_ *config.Config) {
		log.Printf("[gemmux] config.yaml reloaded; refreshing scheduler & wasm plugins")
		sched.ResetDeadKeys()
		if wasmMgr != nil {
			_ = wasmMgr.Reload(context.Background())
		}
	})
	if err := cfgMgr.StartWatch(func(wErr error) {
		log.Printf("[gemmux] config watch error: %v", wErr)
	}); err != nil {
		log.Printf("[gemmux] warning: fsnotify config watch unavailable: %v", err)
	}

	audioHandler := audio.New(cfgMgr, cat, sched, led, fileMgr, aisTrans, vtxTrans)
	liveHandler := live.New(cfgMgr, cat, aff, sched, led, aisTrans, vtxTrans, plugReg)
	inj, _ := desktop.NewInjector("")

	gw := gateway.New(gateway.Deps{
		Config:    cfgMgr,
		Catalog:   cat,
		Affinity:  aff,
		Scheduler: sched,
		Ledger:    led,
		AIStudio:  aisTrans,
		Vertex:    vtxTrans,
		Plugins:   plugReg,
		Files:     fileMgr,
		Audio:     audioHandler,
		Live:      liveHandler,
	})
	adm := admin.New(cfgMgr, cat, sched, led, proxyPool)
	adm.AttachRuntimeModules(fileMgr, liveHandler)
	adm.AttachV03Modules(wasmMgr, inj)
	ui := gemmux.WebUIHandler()

	rootHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		switch {
		case strings.HasPrefix(p, "/api/admin/"):
			adm.ServeHTTP(w, r)
		case p == "/healthz" || strings.HasPrefix(p, "/v1/") || strings.HasPrefix(p, "/v1beta/") || strings.HasPrefix(p, "/upload/") || strings.HasPrefix(p, "/ws/"):
			gw.ServeHTTP(w, r)
		default:
			ui.ServeHTTP(w, r)
		}
	})

	return &Server{
		cfgMgr:   cfgMgr,
		ledger:   led,
		affinity: aff,
		files:    fileMgr,
		wasm:     wasmMgr,
		addr:     listenAddr,
		httpSrv: &http.Server{
			Addr:              listenAddr,
			Handler:           rootHandler,
			ReadHeaderTimeout: 15 * time.Second,
		},
	}, nil
}

// ListenAndServe binds the configured TCP address and serves HTTP until Shutdown is called.
func (s *Server) ListenAndServe() error {
	ln, err := net.Listen("tcp", s.addr)
	if err != nil {
		return err
	}
	s.addr = ln.Addr().String()
	log.Printf("[gemmux] listening on %s (config=%s)", s.addr, s.cfgMgr.Path())
	log.Printf("[gemmux] WebUI Console -> http://127.0.0.1%s/", portSuffix(s.addr))
	if err := s.httpSrv.Serve(ln); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

// Addr returns the effective listen address.
func (s *Server) Addr() string {
	return s.addr
}

// Handler exposes the root http.Handler (used directly by Wails AssetServer / tests).
func (s *Server) Handler() http.Handler {
	return s.httpSrv.Handler
}

// Shutdown gracefully stops HTTP traffic and flushes WAL affinity, ledger, files, and wazero.
func (s *Server) Shutdown(ctx context.Context) error {
	var firstErr error
	if err := s.httpSrv.Shutdown(ctx); err != nil {
		firstErr = err
	}
	if s.wasm != nil {
		_ = s.wasm.Close(ctx)
	}
	if s.files != nil {
		s.files.Close()
	}
	if s.affinity != nil {
		s.affinity.Close()
	}
	if s.ledger != nil {
		_ = s.ledger.Close()
	}
	if s.cfgMgr != nil {
		_ = s.cfgMgr.Close()
	}
	return firstErr
}

func portSuffix(addr string) string {
	if idx := strings.LastIndexByte(addr, ':'); idx >= 0 {
		return addr[idx:]
	}
	return ":8080"
}
