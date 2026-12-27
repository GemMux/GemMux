# GemMux

**GemMux** is a lightweight, zero-CGO, multi-protocol, bill-shock-proof API gateway built strictly for **Google AI Studio** and **Google Cloud Vertex AI**.

## Core Capabilities (`v0.1` – `v0.3`)

- **Clean Root Domain & Multi-Protocol Gateway**: Native AI Studio / Vertex AI endpoints compatible with `google-genai` SDKs & `gemini-api --server-url` (no `/v1beta` suffix required), OpenAI Smart Dual-Mode (`/v1/chat/completions`, `/v1/responses`, `/v1/embeddings`, `/v1/images/*`), and Anthropic Messages (`/v1/messages`) powered by [GemMux/cpa-translator](https://github.com/GemMux/cpa-translator).
- **Zero-Parse Fast-Path**: Native traffic without overrides, virtual files, or request-mutating WASM plugins bypasses JSON parsing bit-for-bit, preserving Gemini 4's 95% implicit prefix cache.
- **Full Stateful Affinity**: Sharded Memory-LRU + SQLite WAL persistent routing (55-day Paid Tier retention; synchronous WAL persistence for `background: true` jobs) covering `interactions/{id}` (`GET`/`DELETE`/`/cancel`/`:cancel`), `cachedContents`, `batches`, `voices`, `agents`, `environments`, and `fileSearchStores`, with strict project pinning and `thoughtSignature` backend-family isolation (`AI Studio <-> Vertex AI` forbidden).
- **Fixed-Tier Deposit Hard Circuit Breaker**: Lock-free per-concurrency fixed deposits (`inflight_deposit`) + `max_concurrency` / `max_bg_concurrency` + official multi-tier Google billing settlement (`Flex 0.5x` / `Standard 1.0x` / `Priority 1.8x`), holding background job deposits across restarts until terminal status.
- **Audio, Files & Dual-Generation Live (`v0.2`)**:
  - `/v1/audio/*` strictly locked `verbatim` Whisper (`gemini-transcribe-1`, up to 8h at ~$0.19/h) & TTS (`gemini-3.8-flash-tts`, 24kHz PCM → WAV).
  - `/upload/v1beta/files` Store-and-Forward with 4KB magic-byte + official MIME allowlist, streaming SHA-256 deduplication, local LRU eviction, `singleflight` lazy streaming to AI Studio / Vertex GCS (auto-backfilling `mimeType`), and 48h active GC + startup Lifecycle probe.
  - Dual-generation Live WebSockets (`WSS /v1beta/interactions/live` for `gemini-live-duplex-1` & `BidiGenerateContent`) with 15s real-spend pulse cutoff, silence/duration limits, plus proxy-gated `:webrtc` & `/auth_tokens` background Watchdog.
- **Dual-Track Plugins, Desktop & Package Managers (`v0.3`)**:
  - **Track A**: Compile-time Go native `pkg/plugin` (6 lifecycle hooks including binary/WebSocket frames) + embeddable `pkg/server`.
  - **Track B**: Zero-CGO `wazero` WASM hot-load sandbox (`./plugins/*.wasm`, 16 MiB memory cap, 500 ms timeout, allowlisted `env.gemmux_http_call`, binary streams bypassed) with official Go WASI examples in `plugins/examples/`.
  - **Desktop & Local CLI Setup**: Wails native desktop app (`desktop/`, isolated `go.mod` keeping server zero-CGO) + 1-click backup/inject/restore for Claude Code, Codex CLI, and `gemini-api` CLI.
  - **Multi-Platform Distribution**: Zero-CGO single binary, Docker image, Homebrew Tap (`brew services`), `npx gemmux`, `uvx gemmux`, and `winget`.
- **Reusable Zero-Dependency SDK**: `github.com/gemmux/gemmux/sdk` (`vertexnorm`, `resumable`, `audio`, `live`) with zero external dependencies.

## Quick Start

```bash
# 1. Build embedded WebUI
cd web && bun install && bun run build && cd ..

# 2. Build zero-CGO single binary
CGO_ENABLED=0 go build -o bin/gemmux ./cmd/gemmux

# 3. Copy example config and start
cp config.example.yaml config.yaml
./bin/gemmux --config config.yaml
```

Open the embedded WebUI console at `http://127.0.0.1:8080/` (default `admin_secret`: `gemmux-change-me`).

## Building Official WASM Example Plugins

```bash
GOOS=wasip1 GOARCH=wasm go build -o plugins/dlp-mask.wasm ./plugins/examples/dlp-mask
GOOS=wasip1 GOARCH=wasm go build -o plugins/hotwords.wasm ./plugins/examples/hotwords
GOOS=wasip1 GOARCH=wasm go build -o plugins/billing-webhook.wasm ./plugins/examples/billing-webhook
```

## Building Wails Desktop App

```bash
cd desktop && wails build -tags desktop
```

## License

Apache-2.0
