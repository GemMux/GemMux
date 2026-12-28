# GemMux Contributor & AI Agent Guide (`AGENTS.md`)

This document outlines the repository structure, build commands, and non-negotiable architectural invariants for human contributors and AI coding agents working on **GemMux**.

## Repository Layout

```text
GemMux/
├── cmd/gemmux/           # Zero-CGO headless server CLI entrypoint
├── pkg/
│   ├── plugin/           # Track A compile-time Go plugin interface (6 hooks)
│   └── server/           # Embeddable gateway server shared by CLI & desktop
├── internal/
│   ├── admin/            # Control-plane REST API (/api/admin/v1/*)
│   ├── affinity/         # Sharded Memory-LRU + SQLite WAL 55-day stateful routing
│   ├── audio/            # Strictly locked verbatim Whisper & TTS handlers
│   ├── catalog/          # Official Google multi-tier pricing & model metadata
│   ├── config/           # YAML loader, validation, atomic save, fsnotify reload
│   ├── desktop/          # Local CLI config backup/inject/restore helpers
│   ├── files/            # Store-and-Forward Files bridge + GCS lifecycle probe
│   ├── gateway/          # Root HTTP mux, Fast-Path, Smart Dual-Mode, SSE usage
│   ├── ledger/           # SQLite WAL / PostgreSQL ledger + Redis Lua atomic deposit gate
│   ├── live/             # Dual-generation Live WSS + WebRTC Watchdog
│   ├── override/         # Model splice & JSONPath override engine
│   ├── scheduler/        # Passive 429 RPM/RPD scheduler & family isolation
│   ├── telemetry/        # OpenTelemetry OTLP traces/metrics + Prometheus /metrics
│   ├── translator/       # GemMux/cpa-translator adapter
│   ├── upstream/         # AI Studio, Vertex AI & unified SOCKS5/HTTP(S) proxy
│   └── wasmhost/         # Track B zero-CGO wazero WASM hot-load sandbox & SHA-256 registry
├── test/contract/        # 4-SDK E2E contract regression suite
├── plugins/examples/     # Local WASI Go WASM plugin examples (registry: GemMux/gemmux-plugins)
├── web/                  # Embedded React 19 + Vite 6 + Tailwind v4 WebUI console
├── desktop/              # Isolated Wails v2 desktop module (desktop/go.mod)
├── packaging/            # npm (npx), PyPI (uvx), winget wrappers
└── assets/               # Brand SVG/PNG logos & GitHub organization avatar
```

## Non-Negotiable Architectural Invariants

1. **Zero-CGO Server Binary**: `CGO_ENABLED=0 go build ./cmd/gemmux` must always succeed. Never introduce CGO dependencies into root `go.mod`. Wails desktop bindings remain strictly isolated inside `desktop/go.mod`.
2. **Zero-Dependency `GemMux/gemmux-sdk` Boundary**: Stateless Google wire codecs live in standalone MIT module `github.com/gemmux/gemmux-sdk` with zero external dependencies (never import `internal/*`, SQLite, `wazero`, or Wails).
3. **Zero-Parse Fast-Path Preservation**: Native Google API traffic without overrides, `files/gmux_*` rewriting, or request-mutating WASM plugins must bypass JSON unmarshal/marshal bit-for-bit to protect Gemini 4's 95% implicit prefix cache.
4. **Strict Stateful & Family Isolation**:
   - Requests carrying `previous_interaction_id` or stateful resource IDs must remain pinned to their originating project/channel.
   - Requests carrying `thoughtSignature` must never fail over across `AI Studio <-> Vertex AI`.
5. **Upstream Boundary Discipline**:
   - Vertex AI channels strictly use official `googleapis.com` regional hosts (never add custom `base_url` to Vertex channels) and route all traffic (inference, OAuth2, GCS, WebSocket) through the channel's `proxy_url`.
   - AI Studio channels support both custom `base_url` and `proxy_url`.
6. **Verbatim Audio Lock**: `/v1/audio/transcriptions` and `/v1/audio/translations` must remain locked to `mode: verbatim` with `diarization_mode: "none"`, discarding `prompt` and `temperature`.
7. **WASM Sandbox Isolation**: Track B `wazero` plugins must never intercept binary Files streams or Live PCM WebSocket frames, and outbound HTTP calls via `env.gemmux_http_call` must remain strictly host-allowlisted.
8. **Licensing**: `GemMux/GemMux` is licensed under **Apache-2.0**; `GemMux/cpa-translator` and future extracted components (`GemMux/gemmux-sdk`, `GemMux/gemmux-plugins`) are licensed under **MIT**.

## Standard Verification Commands

```bash
# Frontend console build
cd web && bun install && bun run build && cd ..

# Race-enabled Go test suite (including 4-SDK contract tests)
go test -race ./...

# Zero-CGO production binary build
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/gemmux ./cmd/gemmux

# WASI WASM plugin compilation check
GOOS=wasip1 GOARCH=wasm go build -o /tmp/dlp-mask.wasm ./plugins/examples/dlp-mask
GOOS=wasip1 GOARCH=wasm go build -o /tmp/hotwords.wasm ./plugins/examples/hotwords
GOOS=wasip1 GOARCH=wasm go build -o /tmp/billing-webhook.wasm ./plugins/examples/billing-webhook
```
