<div align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="./assets/logo-dark.svg">
    <source media="(prefers-color-scheme: light)" srcset="./assets/logo-light.svg">
    <img alt="GemMux" src="./assets/logo.png" width="96" height="96">
  </picture>

  # GemMux

  A lightweight, zero-CGO, multi-protocol, bill-shock-proof **API gateway built strictly for Google AI Studio (Gemini Developer API) and Google Cloud Gemini platform (formerly Vertex AI)**. It preserves Gemini 4's 95% implicit prefix cache via a Zero-Parse Fast-Path, bridges OpenAI and Anthropic clients via `GemMux/cpa-translator`, enforces hard budget caps with per-concurrency deposits, and ships an embedded React console and zero-CGO `wazero` WASM plugin runtime in a single binary.

  [![CI](https://github.com/GemMux/GemMux/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/GemMux/GemMux/actions/workflows/ci.yml)
  [![Go Version](https://img.shields.io/badge/Go-1.26+-00ADD8?logo=go&logoColor=white)](./go.mod)
  [![Zero CGO](https://img.shields.io/badge/Build-CGO__ENABLED%3D0-2563EB)](#quick-start)
  [![License: Apache-2.0](https://img.shields.io/badge/License-Apache--2.0-blue.svg)](./LICENSE)
  [![Docs](https://img.shields.io/badge/Docs-gemmux.ellery.me-06B6D4)](https://gemmux.ellery.me)

  **English** | [简体中文](./README.zh-CN.md) | [Documentation](https://gemmux.ellery.me) | [Release RSS](https://gemmux.ellery.me/feed.xml)
</div>

---

## Key Features

- **Zero-Parse Fast-Path & Clean Root Domain** — Exposes native Google AI Studio and Gemini platform (formerly Vertex AI) routes directly at the root origin for `google-genai` SDKs and Google's official `gemini-api` CLI (`--server-url`, no extra path prefix required). Unmodified native requests stream byte-for-byte past the JSON parser, preserving Gemini 4's 95% implicit prefix cache.
- **Multi-Protocol Smart Dual-Mode (`Native` / `OpenAI` / `Anthropic`)** — Passes `/v1/chat/completions`, `/v1/embeddings`, and `/v1/images/*` straight to Google's official `/v1beta/openai/*` endpoint by default, switching automatically to [GemMux/cpa-translator](https://github.com/GemMux/cpa-translator) when virtual files, overrides, or mutating plugins apply; translates `/v1/responses` and `/v1/messages` cleanly with stateful `previous_response_id` support.
- **Full 55-Day Stateful Affinity & `thoughtSignature` Isolation** — Persists project affinity across `interactions/{id}` (`GET`/`DELETE`/`/cancel`/`:cancel`), `cachedContents`, `batches`, `voices`, `agents`, `environments`, `fileSearchStores`, `operations`, and `webhooks`. Locks `gemini-decision-1` to AI Studio, routes Gemini platform `gemini-decision-2` via multi-region `.rep.googleapis.com`, and strictly forbids cross-family (`AI Studio <-> Gemini platform / Vertex AI`) failover when `thoughtSignature` is present.
- **Bill-Shock-Proof Fixed-Tier Deposit Circuit Breaker** — Eliminates concurrent overspend bursts without local tokenizers or Base64 `Content-Length` false trips via atomic per-concurrency fixed deposits, `max_concurrency` / `max_bg_concurrency` gates, multi-tier Google pricing (`Flex 0.5x` / `Standard 1.0x` / `Priority 1.8x` including `X-Vertex-AI-LLM-Shared-Request-Type: priority`), and restart-durable holds for background Deep Research jobs; pairs with passive `429` RPM backoff and Pacific-Midnight (`America/Los_Angeles`) RPD recovery.
- **Audio, Store-and-Forward Files & Dual-Generation Live** — Locks `/v1/audio/*` strictly to `mode: verbatim` (`diarization_mode: "none"`) over `gemini-transcribe-1` and `gemini-3.8-flash-tts`; protects `/upload/v1beta/files` with 4 KB magic-byte + MIME allowlist checks, streaming SHA-256 deduplication, `singleflight` lazy push to AI Studio / multi-region Vertex GCS (auto-backfilling mandatory `mimeType`), and 48 h active GC + startup Lifecycle probes; proxies both `WSS /v1beta/interactions/live` and `BidiGenerateContent` with 15 s real-spend pulses, unexpected-disconnect `interaction.complete` stop-loss (protecting `genie-4`), and proxy-gated `:webrtc` / `auth_tokens`.
- **Plugins, Cluster Mode, Secrets & Observability** — Supports `${ENV_VAR}` / `file://` secrets with comment-preserving saves, compile-time Go plugins (`pkg/plugin`), and a zero-CGO `wazero` WASM sandbox with 1-click SHA-256 verified installs from [`GemMux/gemmux-plugins`](https://github.com/GemMux/gemmux-plugins); scales via optional PostgreSQL + Redis Lua atomic deposit gating, exports OpenTelemetry OTLP traces/metrics + Prometheus `/metrics`, and bundles an embedded React 19 console and 1-click CLI injector.

```mermaid
flowchart LR
    Clients["gemini-api CLI / GenAI SDK / OpenAI / Anthropic / Live"] --> Guard["Auth + Model Allowlist + Fixed Deposit Gate"]
    Guard --> Router{"Protocol & Fast-Path Decision"}
    Router -- "Native (No Override)" --> FastPath["Zero-Parse Byte Pass-Through"]
    Router -- "OpenAI / Anthropic" --> Bridge["Smart Dual-Mode + cpa-translator"]
    Router -- "Files / Audio / Live" --> Media["Store-and-Forward Files + Verbatim Audio + Dual-Gen Live"]
    FastPath --> Pool["Affinity Pin + Passive 429 Scheduler"]
    Bridge --> Pool
    Media --> Pool
    Pool --> AIStudio["Google AI Studio (Gemini Developer API)"]
    Pool --> Vertex["Google Cloud Gemini platform (formerly Vertex AI)"]
    DB[("SQLite WAL / PostgreSQL + Redis")] <--> Guard
    DB <--> Pool
    UI["Embedded WebUI + WASM Sandbox"] <--> DB
```

---

## Quick Start

### Docker Run (Docker Hub)

```bash
cp config.example.yaml config.yaml
mkdir -p data plugins
# Linux bind mounts only: container runs as non-root `gemmux` (UID 10001)
sudo chown -R 10001:10001 ./data ./plugins
sudo chown 10001:10001 ./config.yaml # required for WebUI secret rotation & config saves

docker run -d \
  --name gemmux \
  --restart unless-stopped \
  -p 8080:8080 \
  -v "$(pwd)/config.yaml:/app/config.yaml" \
  -v "$(pwd)/data:/app/data" \
  -v "$(pwd)/plugins:/app/plugins" \
  elleryhe/gemmux:latest
```

### Docker Compose

```yaml
services:
  gemmux:
    image: elleryhe/gemmux:latest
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

> **Linux bind-mount permissions:** The Docker image runs as non-root `gemmux` (UID `10001`). On Linux hosts, create `./data` and `./plugins` beforehand and grant UID `10001` ownership (`chown -R 10001:10001 ./data ./plugins`), and ensure `./config.yaml` is writable by UID `10001` when rotating secrets or saving settings from the WebUI. If you mount `./config.yaml` read-only, replace `gemmux-change-me` in `config.yaml` before container startup because first-login secret rotation writes back to `config.yaml`. (Docker Desktop on macOS/Windows handles bind-mount permissions automatically.)

### Build Zero-CGO Single Binary from Source

```bash
# 1. Build embedded WebUI console
cd web && bun install --frozen-lockfile && bun run build && cd ..

# 2. Build zero-CGO binary (pure Go + modernc.org/sqlite + wazero)
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/gemmux ./cmd/gemmux

# 3. Copy example config and start
cp config.example.yaml config.yaml
./bin/gemmux --config config.yaml
```

Open `http://127.0.0.1:8080/` and unlock the embedded console with `server.admin_secret` (default `gemmux-change-me` in [`config.example.yaml`](./config.example.yaml); signing in with `gemmux-change-me` forces rotation to a new secret of at least 8 characters).

### Connect Google's Official `gemini-api` CLI in 10 Seconds

Point Google's official [`gemini-api`](https://gemmux.ellery.me/clients/gemini-api-cli) CLI straight at your GemMux gateway using your GemMux API key:

```bash
# Save custom server URL & GemMux API key to ~/.config/gemini-api/config.yaml
gemini-api configure --server-url http://127.0.0.1:8080 --api-key gm-sk-local-dev

# Verify auth & run a request through GemMux (Zero-Parse Fast-Path)
gemini-api whoami
gemini-api generate --model gemini-4-neon "Summarize Raft consensus in 3 bullet points."
```

> See the complete walkthrough—including `--no-keyring` for headless servers, `GEMINI_API_KEY` precedence rules, `decide`, `image`, `tts`, `transcribe`, `files upload`, and `agent run --background`—in the **[`gemini-api` CLI Guide](https://gemmux.ellery.me/clients/gemini-api-cli)**.

---

## Documentation

Full bilingual documentation is hosted at **[gemmux.ellery.me](https://gemmux.ellery.me)** (maintained in [`GemMux/gemmux-site`](https://github.com/GemMux/gemmux-site)):

| Manual | Section | Core Topics |
| :--- | :--- | :--- |
| **User Guide** | **Getting Started** | [What is GemMux](https://gemmux.ellery.me/guide/introduction) · [Quick Start](https://gemmux.ellery.me/guide/quick-start) |
| **User Guide** | **Configuration** | [Basic Configuration](https://gemmux.ellery.me/config/basic) · [Upstream Providers & Models](https://gemmux.ellery.me/config/upstreams) · [Budgets, Quotas & Alerts](https://gemmux.ellery.me/config/budgets) · [Operations & Scaling](https://gemmux.ellery.me/config/operations) |
| **User Guide** | **Client Setup** | [Google `gemini-api` CLI](https://gemmux.ellery.me/clients/gemini-api-cli) · [Google GenAI SDKs](https://gemmux.ellery.me/clients/google-genai-sdk) · [Claude Code & Anthropic](https://gemmux.ellery.me/clients/claude-code) · [OpenAI & Codex CLI](https://gemmux.ellery.me/clients/openai-and-codex) · [Audio, Files & Live Voice](https://gemmux.ellery.me/clients/audio-files-live) |
| **User Guide** | **Management & Help** | [Web Console, Desktop & Plugins](https://gemmux.ellery.me/management/webui-and-plugins) · [Troubleshooting & FAQ](https://gemmux.ellery.me/management/faq) |
| **Architecture Manual** | **Internals & Reference** | [System Architecture](https://gemmux.ellery.me/reference/architecture) · [Protocol Routing & Fast-Path](https://gemmux.ellery.me/reference/protocol-matrix) · [Stateful Affinity, Files & Live Engine](https://gemmux.ellery.me/reference/stateful-and-realtime) · [Security, Deposits & Plugins](https://gemmux.ellery.me/reference/security-and-plugins) · [Storage Schema & Redis Lua](https://gemmux.ellery.me/reference/database-schema) · [Admin API & Telemetry](https://gemmux.ellery.me/reference/admin-api) · [SDK & Release Pipeline](https://gemmux.ellery.me/reference/sdk-and-releasing) |

---

## License & Compliance

- **Main Gateway (`GemMux/GemMux`)**: Licensed under **[Apache-2.0](./LICENSE)** (see [`NOTICE`](./NOTICE) for third-party attributions).
- **Companion Protocol & Ecosystem Components**: [`GemMux/cpa-translator`](https://github.com/GemMux/cpa-translator) (pruned Google protocol fork of [`router-for-me/CLIProxyAPI`](https://github.com/router-for-me/CLIProxyAPI)), [`GemMux/gemmux-sdk`](https://github.com/GemMux/gemmux-sdk) (zero-dependency Google wire codecs), and [`GemMux/gemmux-plugins`](https://github.com/GemMux/gemmux-plugins) (official WASI WASM plugin registry) are licensed under **MIT**.

Deploying and operating GemMux requires complying with the [Google AI Studio / Gemini Developer API Terms of Service](https://ai.google.dev/gemini-api/terms) and [Google Cloud Service Terms (Gemini platform / formerly Vertex AI)](https://cloud.google.com/terms/service-terms). GemMux is designed strictly for official Google AI Studio API keys and official Google Cloud Gemini platform (formerly Vertex AI) Service Accounts, ADC, and Express Mode keys; it does not include unofficial subscription OAuth scraping or terms-violating relay workarounds. GemMux is an independent open-source project not affiliated with or endorsed by Google.
