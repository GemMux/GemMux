<div align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="./assets/logo-dark.svg">
    <source media="(prefers-color-scheme: light)" srcset="./assets/logo-light.svg">
    <img alt="GemMux" src="./assets/logo.png" width="96" height="96">
  </picture>

  # GemMux

  A lightweight, zero-CGO, multi-protocol, bill-shock-proof **API gateway built strictly for Google AI Studio and Google Cloud Vertex AI**. It preserves Gemini 4's 95% implicit prefix cache via a Zero-Parse Fast-Path, bridges OpenAI and Anthropic clients via `GemMux/cpa-translator`, enforces hard budget caps with per-concurrency deposits, and ships an embedded React console and zero-CGO `wazero` WASM plugin runtime in a single binary.

  [![CI](https://github.com/GemMux/GemMux/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/GemMux/GemMux/actions/workflows/ci.yml)
  [![Go Version](https://img.shields.io/badge/Go-1.24+-00ADD8?logo=go&logoColor=white)](./go.mod)
  [![Zero CGO](https://img.shields.io/badge/Build-CGO__ENABLED%3D0-2563EB)](#quick-start)
  [![License: Apache-2.0](https://img.shields.io/badge/License-Apache--2.0-blue.svg)](./LICENSE)
  [![Docs](https://img.shields.io/badge/Docs-gemmux.ellery.me-06B6D4)](https://gemmux.ellery.me)

  **English** | [简体中文](./README.zh-CN.md) | [Documentation](https://gemmux.ellery.me) | [Release RSS](https://gemmux.ellery.me/feed.xml)
</div>

---

## Key Features

- **Zero-Parse Fast-Path & Clean Root Domain** — Exposes native Google AI Studio and Vertex AI routes directly at the root origin for `google-genai` SDKs and `gemini-api --server-url` (no extra path prefix required). Native traffic without JSONPath overrides, virtual files, or request-mutating WASM plugins streams byte-for-byte past the JSON parser, preserving Gemini 4's 95% implicit prefix cache.
- **Multi-Protocol Smart Dual-Mode (`Native` / `OpenAI` / `Anthropic`)** — Routes `/v1/chat/completions`, `/v1/embeddings`, and `/v1/images/*` to Google's official `/v1beta/openai/*` cloud pass-through by default, switching automatically to local [GemMux/cpa-translator](https://github.com/GemMux/cpa-translator) when hitting `files/gmux_*`, native overrides, or mutating WASM plugins; translates `/v1/responses` and `/v1/messages` cleanly with stateful `previous_response_id` resolution.
- **Full 55-Day Stateful Affinity & `thoughtSignature` Isolation** — Combines sharded Memory-LRU with SQLite WAL persistence (synchronous WAL commit for `background: true` jobs) across `interactions/{id}` (`GET`/`DELETE`/`/cancel`/`:cancel`), `cachedContents`, `batches`, `voices`, `agents`, `environments`, and `fileSearchStores`. Enforces strict project pinning and forbids cross-family (`AI Studio <-> Vertex AI`) failover when `thoughtSignature` is present.
- **Bill-Shock-Proof Fixed-Tier Deposit Circuit Breaker** — Eliminates concurrent overspend bursts without local tokenizers or Base64 `Content-Length` false trips via lock-free per-concurrency fixed deposits (`inflight_deposit`), `max_concurrency` / `max_bg_concurrency` gates, multi-tier official Google pricing (`Flex 0.5x` / `Standard 1.0x` / `Priority 1.8x`), and restart-durable holds for background Deep Research tasks; pairs with passive `429` RPM backoff and Pacific-Midnight (`America/Los_Angeles`) RPD recovery.
- **Audio, Store-and-Forward Files & Dual-Generation Live** — Locks `/v1/audio/*` strictly to `mode: verbatim` (`diarization_mode: "none"`) over `gemini-transcribe-1` and `gemini-3.8-flash-tts`; protects `/upload/v1beta/files` with 4 KB magic-byte + MIME allowlist validation, streaming SHA-256 deduplication, `singleflight` lazy push to AI Studio / Vertex GCS (auto-backfilling mandatory `mimeType`), and 48 h active GC + startup Lifecycle probes; proxies both `WSS /v1beta/interactions/live` (`gemini-live-duplex-1`) and `BidiGenerateContent` with 15 s real-spend pulse settlement plus proxy-gated `:webrtc` / `auth_tokens` Watchdog enforcement.
- **Dual-Track Plugins, Distributed Cluster Mode & Observability** — Supports compile-time Go plugins (`pkg/plugin`, 6 hooks) alongside a zero-CGO `wazero` WASM hot-load sandbox (`./plugins/*.wasm`, 16 MiB memory cap, 500 ms timeout, allowlisted `env.gemmux_http_call`, binary streams bypassed) with 1-click SHA-256 verified installation from [`GemMux/gemmux-plugins`](https://github.com/GemMux/gemmux-plugins); scales horizontally via optional pure-Go PostgreSQL (`pgx/v5`) + Redis Lua atomic deposit gating (`storage:`), exports OpenTelemetry OTLP traces/metrics + Prometheus `/metrics`, and ships an embedded React 19 console, isolated Wails desktop wrapper (`desktop/`), and 1-click CLI setup for Claude Code, Codex CLI, and `gemini-api` CLI.

```mermaid
flowchart LR
    Clients["Native GenAI / OpenAI / Anthropic / Audio / Live Clients"] --> Guard["Auth + Explicit Model Allowlist + Fixed Deposit Gate"]
    Guard --> Router{"Protocol & Fast-Path Decision"}
    Router -- "Native (No Override)" --> FastPath["Zero-Parse Byte Pass-Through"]
    Router -- "OpenAI / Anthropic" --> Bridge["Smart Dual-Mode + cpa-translator"]
    Router -- "Files / Audio / Live" --> Media["Store-and-Forward Files + Verbatim Audio + Dual-Gen Live"]
    FastPath --> Pool["Affinity Pin + Passive 429 Scheduler"]
    Bridge --> Pool
    Media --> Pool
    Pool --> AIStudio["Google AI Studio (Custom Base URL / Proxy)"]
    Pool --> Vertex["Google Cloud Vertex AI (Official Regional + Proxy)"]
    DB[("SQLite WAL Ledger & Affinity")] <--> Guard
    DB <--> Pool
    UI["Embedded WebUI + WASM Sandbox"] <--> DB
```

---

## Quick Start

### Docker Run

```bash
docker run -d \
  --name gemmux \
  --restart unless-stopped \
  -p 8080:8080 \
  -v "$(pwd)/config.yaml:/app/config.yaml:ro" \
  -v "$(pwd)/data:/app/data" \
  -v "$(pwd)/plugins:/app/plugins" \
  ghcr.io/gemmux/gemmux:latest
```

### Docker Compose

```yaml
services:
  gemmux:
    image: ghcr.io/gemmux/gemmux:latest
    container_name: gemmux
    restart: unless-stopped
    ports:
      - "8080:8080"
    volumes:
      - ./config.yaml:/app/config.yaml
      - ./data:/app/data
      - ./plugins:/app/plugins
    environment:
      TZ: America/Los_Angeles
```

### Build Zero-CGO Single Binary from Source

```bash
# 1. Build embedded WebUI console
cd web && bun install && bun run build && cd ..

# 2. Build zero-CGO binary (pure Go + modernc.org/sqlite + wazero)
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/gemmux ./cmd/gemmux

# 3. Copy example config and start
cp config.example.yaml config.yaml
./bin/gemmux --config config.yaml
```

Open `http://127.0.0.1:8080/` and unlock the embedded console with `server.admin_secret` (default `gemmux-change-me` in [`config.example.yaml`](./config.example.yaml)). For **Homebrew, `npx gemmux`, `uvx gemmux`, `winget`, Wails Desktop, and WASM Plugin builds**, see the [Quick Start Guide](https://gemmux.ellery.me/guide/quick-start).

---

## Documentation

Full bilingual documentation is hosted at **[gemmux.ellery.me](https://gemmux.ellery.me)** (maintained in [`GemMux/gemmux-site`](https://github.com/GemMux/gemmux-site)):

| Manual | Section | Core Topics |
| :--- | :--- | :--- |
| **User Guide** | **Getting Started** | [Project Overview](https://gemmux.ellery.me/guide/introduction) · [Quick Start](https://gemmux.ellery.me/guide/quick-start) · [Desktop & CLI Setup](https://gemmux.ellery.me/guide/desktop-and-cli) · [Configuration & Proxy](https://gemmux.ellery.me/guide/configuration) · [Backup & Maintenance](https://gemmux.ellery.me/guide/operations) |
| **User Guide** | **Protocols & Routing** | [Native Fast-Path & Cache](https://gemmux.ellery.me/protocols/native-fastpath) · [OpenAI Dual-Mode & Responses](https://gemmux.ellery.me/protocols/openai) · [Anthropic Messages](https://gemmux.ellery.me/protocols/anthropic) · [Stateful Affinity & Isolation](https://gemmux.ellery.me/protocols/affinity) |
| **User Guide** | **Multimodal & Live** | [Verbatim Whisper & TTS](https://gemmux.ellery.me/media/audio) · [Store-and-Forward Files & GCS](https://gemmux.ellery.me/media/files) · [Dual-Generation Live & WebRTC](https://gemmux.ellery.me/media/live) |
| **User Guide** | **Governance & Plugins** | [Deposits, Budgets & 429 Pool](https://gemmux.ellery.me/governance/billing-and-quotas) · [Go & WASM Plugins](https://gemmux.ellery.me/governance/plugins) |
| **Architecture Manual** | **Architecture & Reference** | [System Architecture](https://gemmux.ellery.me/reference/architecture) · [Protocol Matrix](https://gemmux.ellery.me/reference/protocol-matrix) · [Security & WASM Sandbox](https://gemmux.ellery.me/reference/security) · [SQLite Ledger Schema](https://gemmux.ellery.me/reference/database-schema) · [Admin REST API](https://gemmux.ellery.me/reference/admin-api) · [SDK & Release Pipeline](https://gemmux.ellery.me/reference/sdk-and-releasing) |

---

## License & Compliance

- **Main Gateway (`GemMux/GemMux`)**: Licensed under **[Apache-2.0](./LICENSE)** (see [`NOTICE`](./NOTICE) for third-party attributions).
- **Companion Protocol & Ecosystem Components**: [`GemMux/cpa-translator`](https://github.com/GemMux/cpa-translator) (pruned Google protocol fork of [`router-for-me/CLIProxyAPI`](https://github.com/router-for-me/CLIProxyAPI)), [`GemMux/gemmux-sdk`](https://github.com/GemMux/gemmux-sdk) (zero-dependency Google wire codecs), and [`GemMux/gemmux-plugins`](https://github.com/GemMux/gemmux-plugins) (official WASI WASM plugin registry) are licensed under **MIT**.

Deploying and operating GemMux requires complying with the [Google AI Studio / Gemini API Terms of Service](https://ai.google.dev/gemini-api/terms) and [Google Cloud Vertex AI Terms of Service](https://cloud.google.com/terms/service-terms). GemMux is designed strictly for official Google AI Studio API keys and Google Cloud Vertex AI Service Accounts/ADC; it does not include unofficial subscription OAuth scraping or terms-violating relay workarounds. GemMux is an independent open-source project not affiliated with or endorsed by Google.
