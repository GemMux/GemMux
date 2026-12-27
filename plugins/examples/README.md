# GemMux Official Track B WASM Example Plugins

All plugins use standard Go WASI (`GOOS=wasip1 GOARCH=wasm`) with zero external dependencies and run safely inside GemMux's `wazero` sandbox (16 MiB memory cap, 500 ms timeout, explicit host allowlist for `gemmux_http_call`).

## Build All Examples

```bash
GOOS=wasip1 GOARCH=wasm go build -o ../dlp-mask.wasm ./dlp-mask
GOOS=wasip1 GOARCH=wasm go build -o ../hotwords.wasm ./hotwords
GOOS=wasip1 GOARCH=wasm go build -o ../billing-webhook.wasm ./billing-webhook
```

Drop any `.wasm` file (plus optional `<name>.json` sidecar manifest) into `./plugins/` and GemMux hot-loads it automatically via `fsnotify`.
