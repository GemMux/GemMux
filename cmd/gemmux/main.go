//go:build !desktop

// Command gemmux runs the headless GemMux gateway + embedded WebUI server
// compiled with CGO_ENABLED=0 for single-binary CLI, Docker, and Homebrew use.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/gemmux/gemmux/pkg/server"
)

var (
	version = "0.3.0-dev"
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

	srv, err := server.New(context.Background(), server.Options{
		ConfigPath: configPath,
		ListenAddr: listenAddr,
	})
	if err != nil {
		log.Fatalf("[gemmux] startup failed: %v", err)
	}

	errCh := make(chan error, 1)
	go func() {
		if err := srv.ListenAndServe(); err != nil {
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
	log.Printf("[gemmux] shutdown complete.")
}

func envOrDefault(k, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return fallback
}
