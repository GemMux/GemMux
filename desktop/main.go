//go:build desktop

// GemMux Desktop builds the exact same Go gateway core (pkg/server) and
// embedded React WebUI (web/dist) into a lightweight ~15 MB native macOS /
// Windows / Linux desktop application via Wails, listening strictly on
// 127.0.0.1 for local developer safety.
//
// Build from desktop/:
//   wails build -tags desktop
package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/mac"

	"github.com/gemmux/gemmux/pkg/server"
)

type DesktopApp struct {
	srv *server.Server
}

func (a *DesktopApp) startup(ctx context.Context) {
	home, _ := os.UserHomeDir()
	cfgPath := filepath.Join(home, ".gemmux", "config.yaml")

	srv, err := server.New(ctx, server.Options{
		ConfigPath: cfgPath,
		ListenAddr: "127.0.0.1:8080",
	})
	if err != nil {
		log.Fatalf("[gemmux-desktop] failed to boot local gateway: %v", err)
	}
	a.srv = srv
	go func() {
		if err := srv.ListenAndServe(); err != nil {
			log.Printf("[gemmux-desktop] local server exited: %v", err)
		}
	}()
}

func (a *DesktopApp) shutdown(_ context.Context) {
	if a.srv == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = a.srv.Shutdown(ctx)
}

func main() {
	app := &DesktopApp{}

	err := wails.Run(&options.App{
		Title:             "GemMux — Google AI Studio & Google Cloud Gemini Platform (Vertex AI) Gateway",
		Width:             1220,
		Height:            820,
		MinWidth:          960,
		MinHeight:         640,
		HideWindowOnClose: true, // Keep running in tray / background on close
		AssetServer: &assetserver.Options{
			// Proxy WebView requests straight to the embedded in-process gateway + WebUI handler!
			Handler: httpHandlerProxy{app: app},
		},
		OnStartup:  app.startup,
		OnShutdown: app.shutdown,
		Mac: &mac.Options{
			TitleBar: mac.TitleBarDefault(),
			About: &mac.AboutInfo{
				Title:   "GemMux",
				Message: "Unified multi-protocol, bill-shock-proof gateway for Google AI Studio & Google Cloud Gemini Platform (Vertex AI).",
			},
		},
	})
	if err != nil {
		log.Fatal(err)
	}
}

type httpHandlerProxy struct {
	app *DesktopApp
}

func (p httpHandlerProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if p.app.srv != nil {
		p.app.srv.Handler().ServeHTTP(w, r)
		return
	}
	http.Error(w, "GemMux gateway starting...", http.StatusServiceUnavailable)
}
