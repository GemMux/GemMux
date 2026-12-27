//go:build !desktop

// Command gemmux runs the headless GemMux gateway + embedded WebUI server
// compiled with CGO_ENABLED=0 for single-binary CLI, Docker, and Homebrew use.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/gemmux/gemmux"
	"github.com/gemmux/gemmux/internal/admin"
	"github.com/gemmux/gemmux/internal/affinity"
	"github.com/gemmux/gemmux/internal/audio"
	"github.com/gemmux/gemmux/internal/catalog"
	"github.com/gemmux/gemmux/internal/config"
	"github.com/gemmux/gemmux/internal/files"
	"github.com/gemmux/gemmux/internal/gateway"
	"github.com/gemmux/gemmux/internal/ledger"
	"github.com/gemmux/gemmux/internal/live"
	"github.com/gemmux/gemmux/internal/scheduler"
	"github.com/gemmux/gemmux/internal/upstream/aistudio"
	"github.com/gemmux/gemmux/internal/upstream/proxy"
	"github.com/gemmux/gemmux/internal/upstream/vertex"
	"github.com/gemmux/gemmux/pkg/plugin"
)

var (
	version = "0.1.0-dev"
	commit  = "none"
	date    = "unknown"
)

func main() {
	var (
		configPath  string
		listenAddr  string
		showVersion bool
	)
	flag.StringVar(&configPath, "config", envOrDefault("GEMMUX_CONFIG", "config.yaml"), "Path to config.yaml")
	flag.StringVar(&listenAddr, "listen", envOrDefault("GEMMUX_LISTEN", ""), "Override HTTP listen address (e.g. :8080)")
	flag.BoolVar(&showVersion, "version", false, "Print version and exit")
	flag.Parse()

	if showVersion {
		fmt.Printf("gemmux %s (commit=%s, built=%s)\n", version, commit, date)
		return
	}

	cfgMgr, err := config.LoadOrCreate(configPath)
	if err != nil {
		log.Fatalf("[gemmux] failed to load config %s: %v", configPath, err)
	}
	defer cfgMgr.Close()

	cfg := cfgMgr.Get()
	if listenAddr == "" {
		listenAddr = cfg.Server.Listen
	}

	led, err := ledger.Open(cfg.Server.SQLitePath)
	if err != nil {
		log.Fatalf("[gemmux] failed to open sqlite ledger %s: %v", cfg.Server.SQLitePath, err)
	}
	defer led.Close()

	aff, err := affinity.New(led.DB(), 65536)
	if err != nil {
		log.Fatalf("[gemmux] failed to initialize affinity store: %v", err)
	}
	defer aff.Close()

	cat := catalog.New()
	if cfg.Server.PriceSyncURL != "" {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if n, err := cat.SyncRemotePricing(ctx, nil, cfg.Server.PriceSyncURL); err != nil {
				log.Printf("[gemmux] remote pricing sync warning: %v", err)
			} else if n > 0 {
				log.Printf("[gemmux] synced %d remote pricing specs", n)
			}
		}()
	}

	sched := scheduler.New()
	cfgMgr.OnReload(func(_ *config.Config) {
		log.Printf("[gemmux] config.yaml reloaded; refreshing scheduler health")
		sched.ResetDeadKeys()
	})
	if err := cfgMgr.StartWatch(func(err error) {
		log.Printf("[gemmux] config watch error: %v", err)
	}); err != nil {
		log.Printf("[gemmux] warning: fsnotify watch unavailable: %v", err)
	}

	proxyPool := proxy.NewPool()
	plugReg := plugin.NewRegistry()
	aisTrans := aistudio.New(proxyPool)
	vtxTrans := vertex.New(proxyPool)

	fileMgr, err := files.New(cfgMgr, led.DB(), proxyPool, vtxTrans)
	if err != nil {
		log.Fatalf("[gemmux] failed to initialize files staging manager: %v", err)
	}
	defer fileMgr.Close()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		fileMgr.ProbeGCSLifecycle(ctx)
	}()

	audioHandler := audio.New(cfgMgr, cat, sched, led, fileMgr, aisTrans, vtxTrans)
	liveHandler := live.New(cfgMgr, cat, aff, sched, led, aisTrans, vtxTrans, plugReg)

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

	srv := &http.Server{
		Addr:              listenAddr,
		Handler:           rootHandler,
		ReadHeaderTimeout: 15 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Printf("[gemmux] listening on %s (config=%s, sqlite=%s)", listenAddr, cfgMgr.Path(), cfg.Server.SQLitePath)
		log.Printf("[gemmux] WebUI Console -> http://127.0.0.1%s/", normalizedLocalAddr(listenAddr))
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	select {
	case sig := <-sigCh:
		log.Printf("[gemmux] received %s, shutting down gracefully...", sig)
	case err := <-errCh:
		log.Fatalf("[gemmux] server error: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		log.Printf("[gemmux] graceful shutdown warning: %v", err)
	}
	aff.Close()
	_ = led.Close()
	log.Printf("[gemmux] shutdown complete.")
}

func envOrDefault(k, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return fallback
}

func normalizedLocalAddr(addr string) string {
	if strings.HasPrefix(addr, ":") {
		return addr
	}
	if idx := strings.LastIndexByte(addr, ':'); idx >= 0 {
		return addr[idx:]
	}
	return ":8080"
}
