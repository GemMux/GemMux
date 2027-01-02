package server

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestServerHTTPIdleTimeoutAndStreamingTimeouts(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	srv, err := New(ctx, Options{
		ConfigPath: filepath.Join(dir, "config.yaml"),
		ListenAddr: "127.0.0.1:0",
	})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	t.Cleanup(func() {
		shCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shCtx)
	})

	if srv.httpSrv == nil {
		t.Fatalf("expected httpSrv to be initialized")
	}
	if srv.httpSrv.IdleTimeout <= 0 {
		t.Fatalf("expected non-zero IdleTimeout, got %v", srv.httpSrv.IdleTimeout)
	}
	if srv.httpSrv.ReadHeaderTimeout <= 0 {
		t.Fatalf("expected non-zero ReadHeaderTimeout, got %v", srv.httpSrv.ReadHeaderTimeout)
	}
	if srv.httpSrv.ReadTimeout != 0 {
		t.Fatalf("expected ReadTimeout == 0 for long-lived SSE/WS streams, got %v", srv.httpSrv.ReadTimeout)
	}
	if srv.httpSrv.WriteTimeout != 0 {
		t.Fatalf("expected WriteTimeout == 0 for long-lived SSE/WS streams, got %v", srv.httpSrv.WriteTimeout)
	}
}
