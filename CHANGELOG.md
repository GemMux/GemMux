# Changelog

All notable changes to **GemMux** will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [0.4.1] - 2027-01-02

### Added

- **Console v2 Modular WebUI & First-Login Forced Secret Rotation**:
  - Modularized the embedded WebUI console into 7 dedicated operational views (`Overview`, `Live & Files`, `Upstreams`, `Models & Pricing`, `Client Tokens`, `Plugins & CLI`, `config.yaml`) with Light/Dark themes, zero-FOWT bootstrap, collapsible 240px navigation sidebar, WCAG 2.2 AA contrast, zero-dependency overlay focus traps, LIFO Escape stack, and keyboard-accessible table row controls (#24).
  - Added a standalone non-dismissible first-login rotation gate (`ForceChangeSecretModal`) backed by `GET /api/admin/v1/auth/status` and `POST /api/admin/v1/auth/change-secret` with **Generate Strong Secret** (32-char CSPRNG), Show/Hide, and Copy controls—enforced by a backend HTTP `403` gate that blocks all other `/api/admin/v1/*` routes until `gemmux-change-me` is rotated.
  - Replaced inline upstream forms with a unified slide-over `ChannelEditorDrawer` featuring dirty-draft confirmation guards, auto-invalidating probe bars, AI Studio budget controls, and structured Google Cloud Gemini Platform (Vertex AI) Service Account JSON validation tabs (#28).
  - Added safe field-preserving model CRUD (`POST /api/admin/v1/models/upsert`, `DELETE /api/admin/v1/models/{id}`), inline allowlist editing, confirmed deletion, pricing catalog search, cache/free-tier indicators, and 1-click model onboarding (#29).
  - Added an interactive `PluginPermissionModal` (least-privilege outbound host toggles with strict hostname/SSRF validation), `PluginDiagnosticsDrawer`, and server-cached unified installed/registry plugin state synchronization (#30).
  - Scoped Console v2 resource loaders per tab with direct mutation patching, `AbortController` request cancellation, and visibility-aware overview polling to eliminate unnecessary SQLite contention (#25).

### Security & Hardening

- **Authoritative Billing & Parameter Governance**:
  - Eliminated client `service_tier` billing spoofing by settling from authoritative upstream `usageMetadata.trafficType`, mapping Vertex AI `ON_DEMAND_PRIORITY` / `ON_DEMAND_FLEX`, and gating batch discounts to batch routes (#20).
  - Rejected duplicate JSON keys during `override.Apply` (preserving the Zero-Parse Fast-Path when no overrides are configured) and made override failures fail closed with HTTP `400` (#21).
- **Multi-Tenant Isolation & Control-Plane Hardening**:
  - Enforced strict fail-closed tenant ownership (`token_id`) across `cachedContent` normalization, stateful subroutes, virtual Files (resolving single-connection SQLite eviction deadlocks), and WebRTC auth tokens; required non-empty unique `ClientToken.ID` in config validation (#26).
  - Hardened `/api/admin/v1/*` with fail-closed empty `admin_secret` (`401`), per-IP brute-force rate limiting (`429`), same-origin CSRF protection (`403`), `64 KiB` regular-file caps on `file://` secrets, `${ENV_VAR}`-only `AIStudio.BaseURL` expansion with redaction, and draft probe location/proxy-swap credential protection.
  - Extracted shared `proxy.CopyForwardHeaders` across AI Studio and Vertex AI transports to strip `Cookie`, `X-Admin-Secret`, `X-Goog-User-Project`, forwarding-chain headers, and RFC 9110 `Connection`-nominated headers (#22).
  - Hardened local CLI injector (`internal/desktop`) with strict Codex TOML basic-string escaping, control-character and symlink rejection, `0700` directory permissions, and direct loopback-only enforcement on `/desktop/inject` and `/desktop/restore`.
- **Bounded Streaming, WebRTC & WASM Sandbox Protections**:
  - Enforced pre-flight `Ledger.Reserve` and live budget lookups on WebRTC auth-token minting and SDP signaling, paired with WebRTC watchdog deduplication, graceful `Close()`, and lease sweeping (#23).
  - Added Live WebSocket Origin validation (`live.allowed_origins` + same-host + non-browser CLI), frame read limits, global/per-token session caps, pre-upgrade model allowlist checks, Audio multipart field/unknown-part caps with immediate staged-file cleanup, Files resumable session/in-flight byte accounting (`server.public_base_url` / `trust_proxy_headers`), and HTTP `IdleTimeout: 60s` (#27).
  - Bounded `wazero` plugin stdout/stderr buffers, added a 16-worker usage hook semaphore, enforced HTTPS + SSRF-safe dialing on `env.gemmux_http_call` and registry fetches, and made `config.yaml` authoritative for `allow_http`.
- **Supply Chain & Container Hardening**:
  - Switched the production Docker image to non-root user `gemmux` (`UID 10001`) with `bun install --frozen-lockfile`, documented Linux bind-mount permissions in bilingual READMEs & `config.example.yaml` (#18), scoped `release.yml` `contents: write` exclusively to the final release job, and hardened npm/PyPI launcher wrappers.

### Changed

- **Ecosystem & Toolchain Upgrades**:
  - Upgraded [`github.com/gemmux/gemmux-sdk`](https://github.com/GemMux/gemmux-sdk) to **`v1.0.3`** (byte-span `EnsureVertexContentRoles` and `RewriteVirtualFileURIs` splicers preserving Gemini 4 implicit prefix caches, per-call URI memoization, escaped-URI detection, authoritative MIME enforcement, tool/schema pruning, `TapServerFrame` media fast-path, strict `DetectMode` boundaries, and strict URL/resumable validation).
  - Upgraded [`github.com/gemmux/cpa-translator`](https://github.com/GemMux/cpa-translator) to **`v0.1.3`** (eliminating 20+ transitive `gin` dependencies, pruning unused legacy plugin/catalog fetchers, adding `ojson` object-key escaping OOM/injection guards, bounded cache memory caps, and Gemini/Interactions streaming & non-streaming fidelity fixes).
  - Upgraded Go toolchain to `1.26.12`, `github.com/tidwall/sjson` to `v1.2.13` (#15), Wails desktop to `v2.17.7` (#16, synced in `release.yml`), Vite to `8.4.6`, and TypeScript to `7.1.2` (#17, with `vite/client` ambient types in #19).
  - Standardized UI, desktop metadata, and documentation branding on **Google Cloud Gemini Platform (Vertex AI)** and migrated the repository workflow to `develop` + `main` with `pull_request`-based `main-pr-guard.yml`.

## [0.4.0] - 2026-12-28

### Added

- **2026.12 Gemini Endpoint & Multi-Region Parity**:
  - Added local zero-upstream `GET /v1beta/models/{model}` and `GET /v1/models/{model}` responses for `gemini-api models get` and SDK metadata discovery, and exempted `:countTokens` from concurrency deposits.
  - Added independent 110 MiB body limit (`server.decisions_max_bytes`) for `/v1beta/decisions`, locked `gemini-decision-1` strictly to AI Studio, routed Vertex `gemini-decision-2` through multi-region `aiplatform.{us|eu}.rep.googleapis.com` (`gemmux-sdk v1.0.1`), and honored `X-Vertex-AI-LLM-Shared-Request-Type: priority` tier billing.
  - Added proactive upstream `interaction.complete` termination when a Live Interactions WebSocket client disconnects unexpectedly (preventing runaway `$0.10/sec` `genie-4` server billing).
  - Updated the built-in 2026.12 pricing catalog with `genie-4`, `lyria-4`, `gemini-decision-1`, `gemini-decision-2`, `gemini-3.8-flash-lite-tts`, `gemini-4-live-translate`, and split text (`$9/1M`) vs video (`$12/1M`) output pricing for `gemini-omni-1.2-flash`.
  - Extended 55-day stateful affinity routing to cover `/v1beta/operations/{id}` and `/v1beta/webhooks/{id}`.
- **Secret Expansion, AST-Preserving Config & Tiered Allowlist**:
  - Added `${ENV_VAR}` and `file:///path/to/secret` runtime resolution in `config.yaml`, `yaml.Node` AST-preserving WebUI saves (keeping comments and secret placeholders intact), and SHA-256 content-hash debouncing to suppress `fsnotify` self-write reload loops.
  - Added optional Day-0 `allow_unlisted_models` on AI Studio channels (Vertex AI channels remain strictly allowlisted), per-token `pinned_upstream`, and multi-region Vertex `gcs_buckets: {global, us, eu}` with startup lifecycle probing across all configured buckets.
- **Standalone MIT Ecosystem Extraction (`GemMux/gemmux-sdk` & `GemMux/gemmux-plugins`)**: Extracted zero-dependency Google wire codecs (`vertexnorm`, `resumable`, `audio`, `live`) into standalone MIT module [`github.com/gemmux/gemmux-sdk v1.0.1`](https://github.com/GemMux/gemmux-sdk) and published the official WASI WASM plugin registry [`GemMux/gemmux-plugins v1.0.0`](https://github.com/GemMux/gemmux-plugins) with deterministic SHA-256 `index.json`.
- **Optional Distributed Cluster Storage (`storage:` PostgreSQL + Redis Lua)**: Added pure-Go PostgreSQL (`pgx/v5/stdlib`) durable storage support for `usage_logs`, `spend_buckets`, `active_background_deposits`, and `resource_affinity`, paired with an atomic Redis (`go-redis/v9`) Lua script deposit & concurrency gate for multi-replica budget protection while retaining zero-dep SQLite WAL as the default.
- **OpenTelemetry & Prometheus Observability (`internal/telemetry`)**: Added configurable OTLP HTTP tracing/metrics (`telemetry:`) plus a zero-dependency Prometheus `/metrics` exposition endpoint reporting request totals, latency histograms, Fast-Path hit counts, cumulative prefix cache hit ratio, settled USD, passive 429 rates, and live inflight deposits.
- **WebUI Community WASM Plugin Marketplace & Remote Pricing Sync**: Added `/api/admin/v1/plugins/{registry,install,toggle,{name}}` with mandatory SHA-256 verification and WebUI 1-click install/toggle/remove, plus periodic & manual remote pricing sync (`POST /api/admin/v1/pricing/sync`) protected by negative/anomalous rate sanity guards.
- **4-SDK E2E Contract Regression Suite & CI/Release Pipelines**: Added `test/contract/contract_test.go` validating Native GenAI Fast-Path bit-for-bit preservation, background Interactions affinity, OpenAI Chat/Audio, Anthropic Messages streaming, explicit model allowlist, and `/metrics`; added `.github/workflows/{ci,release}.yml` and hardened `scripts/prune-cpa-translator.sh`.

### Changed

- **Automated Version-Driven Releases (`VERSION` + `release.yml`)**: Added root `VERSION` file (`0.4.0`) and upgraded `.github/workflows/release.yml` (aligned with the FeedCourier atomic release pattern) so merging a PR that bumps `VERSION` into `main` automatically builds all 6 zero-CGO server archives + 3 Wails desktop bundles, publishes multi-arch Docker Hub images, creates and pushes the annotated `v<VERSION>` Git tag, and creates the GitHub Release with `CHANGELOG.md` notes and `checksums.txt`—while skipping non-version-bump commits on `main`.
- **Container Registry Migrated to Docker Hub**: Switched `.github/workflows/release.yml`, `Dockerfile`, and documentation from GHCR to Docker Hub (`elleryhe/gemmux:latest` by default, configurable via `DOCKERHUB_USERNAME`, `DOCKERHUB_TOKEN`, and `vars.DOCKERHUB_REPO`), updated Docker base images to `golang:1.27-alpine` and `alpine:3.25` with QEMU multi-arch support and build-time version ldflags, and aligned container working directory to `/app` with `GEMMUX_CONFIG=/app/config.yaml`.
- **Distribution & Desktop Alignment**: Removed unpublished package managers (`brew`, `npx`, `uvx`, `winget`) from user-facing documentation and disabled the Homebrew tap block in `.goreleaser.yaml`; locked `desktop/go.mod` & `desktop/go.sum`, aligned all package/desktop metadata to `0.4.0`, and enabled `webkit2_41` for Ubuntu 24.04 Wails desktop builds.

### Fixed

- **Wails Desktop Multi-Platform Release Build**: Passed `-skipbindings` to `wails build` (preventing Wails' bindings generator from failing on `//go:build desktop` across Linux, macOS, and Windows), aligned `desktop/go.mod` and CI Wails CLI to `v2.17.5`, preserved macOS `.app` symlinks via `zip -rqy`, and bundled `desktop/build/appicon.png` with the official GemMux brand icon.
- **CI/CD & Dependabot Hygiene**: Switched `/web` Dependabot ecosystem from `npm` to `bun` (`web/bun.lock`), upgraded all GitHub Actions in `ci.yml` and `release.yml` to Node 24 native major versions (`checkout@v7`, `setup-go@v7`, `upload-artifact@v7`, `download-artifact@v8`, `docker/*`, `action-gh-release@v3`), and normalized the PR `#3` commit-title typo (`v0.3.2`) cleanly into the canonical `v0.4.0` release.

## [0.3.0] - 2026-12-28

### Added

- **Zero-CGO `wazero` WASM Plugin Runtime (`internal/wasmhost`)**: Added hot-loadable `./plugins/*.wasm` execution with JSON + WASI ABI, 16 MiB memory cap, 500 ms execution timeout, explicit host-allowlisted `env.gemmux_http_call`, and automatic bypass for binary Files and Live PCM streams.
- **Official Go WASI Plugin Examples (`plugins/examples/`)**: Shipped `dlp-mask`, `hotwords`, and `billing-webhook` reference plugins targeting `GOOS=wasip1 GOARCH=wasm`.
- **Embeddable Gateway Engine (`pkg/server`) & Isolated Wails Desktop (`desktop/`)**: Extracted the reusable server runtime shared between headless CLI and the isolated Wails v2 desktop app (`desktop/go.mod`), preserving `CGO_ENABLED=0` for server and Docker builds.
- **1-Click Local CLI Config Injector (`internal/desktop`)**: Added non-destructive backup, inject, and restore helpers for Claude Code, Codex CLI, and `gemini-api` CLI, exposed via the embedded WebUI **Plugins & CLI** tab.
- **Brand Identity & Bilingual Documentation Suite**: Added geometric vector logos (`assets/logo-light.svg`, `assets/logo-dark.svg`, `assets/favicon.svg`, `assets/org-avatar.png`), synced WebUI branding, bilingual READMEs, `NOTICE`, and standalone VitePress documentation site (`GemMux/gemmux-site`).

### Changed

- **Licensing Alignment**: Standardized `GemMux/GemMux` under the **Apache License 2.0** while keeping `GemMux/cpa-translator` and extracted ecosystem packages (`GemMux/gemmux-sdk`, `GemMux/gemmux-plugins`) under **MIT**.

## [0.2.0] - 2026-12-28

### Added

- **Strictly Locked Verbatim Audio Disguise (`internal/audio`, `sdk/audio`)**: Implemented `/v1/audio/transcriptions`, `/v1/audio/translations` (locked to `mode: verbatim`, `diarization_mode: "none"`, dropping `prompt`/`temperature`) over `gemini-transcribe-1`, and `/v1/audio/speech` over `gemini-3.8-flash-tts` (24 kHz PCM to WAV), automatically routing payloads `> 14 MiB` through the Store-and-Forward Files bridge.
- **Hardened Store-and-Forward Files Engine (`internal/files`, `sdk/resumable`)**: Implemented `/upload/v1beta/files` and `/v1beta/files/{id}` with 4 KB magic-byte + official MIME allowlist validation, streaming SHA-256 deduplication, 30-minute idle chunk reaper, 85% watermark local LRU eviction, `singleflight.Group` lazy streaming to AI Studio and Vertex GCS (auto-backfilling mandatory `mimeType`), AI Studio 20 GB overflow key rotation, 48-hour active GC, and startup GCS Lifecycle probes.
- **Dual-Generation Live WebSocket & WebRTC Watchdog (`internal/live`, `sdk/live`)**: Added full-duplex proxying for both `WSS /v1beta/interactions/live` (`gemini-live-duplex-1`) and `BidiGenerateContent` with 15-second real-spend pulse settlement and silence/duration cutoffs, plus proxy-gated `:webrtc` and `/auth_tokens` background Watchdog enforcement.

## [0.1.0] - 2026-12-28

### Added

- **Core Zero-CGO Gateway (`internal/gateway`, `cmd/gemmux`)**: Built native Google AI Studio and Vertex AI multi-protocol gateway on Go stdlib `net/http` and pure-Go `modernc.org/sqlite` with embedded React 19 + Vite 6 + Tailwind v4 WebUI console.
- **Zero-Parse Fast-Path & Prefix Cache Preservation**: Native requests without overrides, `files/gmux_*` rewriting, or request-mutating WASM plugins stream bit-for-bit without JSON re-serialization, preserving Gemini 4's 95% implicit prefix cache.
- **Protocol Translation Bridge (`GemMux/cpa-translator`)**: Integrated Smart Dual-Mode OpenAI `/v1/chat/completions`, `/v1/responses`, `/v1/embeddings`, `/v1/images/*`, and Anthropic `/v1/messages` translation.
- **55-Day Sharded Memory-LRU + SQLite WAL Affinity (`internal/affinity`)**: Added persistent routing across `interactions/{id}` (`GET`/`DELETE`/`/cancel`/`:cancel`), `cachedContents`, `batches`, `voices`, `agents`, `environments`, and `fileSearchStores` with strict project pinning and `thoughtSignature` backend-family isolation.
- **Fixed-Tier Deposit Hard Circuit Breaker (`internal/ledger`, `internal/scheduler`)**: Implemented atomic per-concurrency deposits, `max_concurrency` / `max_bg_concurrency` gates, durable background task holds across restarts, official multi-tier Google pricing settlement, and passive `429` RPM / Pacific-Midnight RPD key pool scheduling.
- **Compile-Time Go Plugin Interface (`pkg/plugin`) & Zero-Dependency `sdk/`**: Defined 6 lifecycle hooks (`pkg/plugin`) and stateless wire codecs (`sdk/vertexnorm`, `sdk/resumable`, `sdk/audio`, `sdk/live`).
