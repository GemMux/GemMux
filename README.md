# GemMux

**GemMux** is a lightweight, zero-CGO, multi-protocol, bill-shock-proof API gateway built strictly for **Google AI Studio** and **Google Cloud Vertex AI**.

## Core Capabilities (v0.1)

- **Clean Root Domain Exposure**: Compatible with `google-genai` SDKs and `gemini-api --server-url` (no `/v1beta` suffix required), plus OpenAI (`/v1/chat/completions`, `/v1/responses`, `/v1/embeddings`, `/v1/images/*`) and Anthropic (`/v1/messages`) protocols.
- **Zero-Parse Fast-Path**: Native requests without active overrides or virtual files bypass JSON parsing bit-for-bit, preserving Gemini 4's 95% implicit prefix cache.
- **Full Stateful Affinity**: Memory-LRU + SQLite WAL persistent routing (55-day Paid Tier retention; synchronous WAL persistence for `background: true` jobs) covering `interactions/{id}` (`GET`/`DELETE`/`cancel`), `cachedContents`, `batches`, `voices`, `agents`, `environments`, and `fileSearchStores`, with strict project pinning and `thoughtSignature` backend-family isolation (`AI Studio <-> Vertex AI` forbidden).
- **Bill-Shock Hard Circuit Breaker**: Lock-free fixed-tier per-concurrency deposits (`inflight_deposit`) + `max_concurrency` / `max_bg_concurrency` + exact multi-tier official Google billing settlement (`Flex 0.5x` / `Standard 1.0x` / `Priority 1.8x`), keeping background job deposits held across restarts until terminal status.
- **Passive Key Pool Scheduler**: Zero active probe traffic; distinguishes RPM/TPM burst cooldowns vs Pacific-Midnight (`00:00 America/Los_Angeles`) RPD daily quota sleep with transparent pre-first-byte retry.
- **Declarative Config + Embedded WebUI**: `config.yaml` (`fsnotify` hot-reload) separated from pure-Go SQLite WAL ledger (`modernc.org/sqlite`), bundled with an embedded React console (`embed.FS`).
- **Modular SDK**: Stateless protocol helpers live in the zero-dependency sub-module `github.com/gemmux/gemmux/sdk` (`sdk/vertexnorm`).

## Quick Start

```bash
# 1. Build embedded WebUI
cd web && bun install && bun run build && cd ..

# 2. Build zero-CGO single binary
CGO_ENABLED=0 go build -o bin/gemmux ./cmd/gemmux

# 3. Copy example config and run
cp config.example.yaml config.yaml
./bin/gemmux --config config.yaml
```

Open the embedded WebUI console at `http://127.0.0.1:8080/` (default `admin_secret`: `gemmux-change-me`).

## Plugging in `github.com/gemmux/cpa-translator`

GemMux ships with a working baseline translator out of the box and supports dropping in the pruned MIT translator fork of [router-for-me/CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI):

1. Fork `https://github.com/router-for-me/CLIProxyAPI` into `GemMux/cpa-translator`.
2. Clone alongside this repo and prune unrelated providers/dependencies:
   ```bash
   git clone git@github.com:GemMux/cpa-translator.git ../cpa-translator
   ./scripts/prune-cpa-translator.sh ../cpa-translator
   ```
3. Copy `scripts/cpa_adapter.go.tmpl` to `internal/translator/cpa_adapter.go`, add `../cpa-translator` to `go.work`, and build with `-tags cpa_translator`:
   ```bash
   cp scripts/cpa_adapter.go.tmpl internal/translator/cpa_adapter.go
   go build -tags cpa_translator -o bin/gemmux ./cmd/gemmux
   ```

## License

Apache-2.0
