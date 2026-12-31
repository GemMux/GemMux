> [!IMPORTANT]
> **Target the `develop` branch (not `main`)** — `main` is reserved exclusively for release merges from `develop`. All feature, bugfix, documentation, and dependency PRs must target `develop`.
> **请将目标分支设为 `develop`（而非 `main`）** — `main` 仅用于从 `develop` 合并发布正式版本。

## Summary

<!-- Briefly describe what this PR changes and why. -->

## Linked Issue

<!-- e.g. Fixes #123, or "N/A" for small fixes. -->

## Verification Checklist

- [ ] Target branch is set to `develop` (not `main`)
- [ ] `cd web && bun run build` passes (if `web/` changed)
- [ ] `go test -race -count=1 ./...` passes (including 4-SDK contract suite)
- [ ] `CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/gemmux ./cmd/gemmux` succeeds
- [ ] Architectural invariants (`AGENTS.md`): Zero-Parse Fast-Path, stateful/`thoughtSignature` isolation, official `googleapis.com` Vertex hosts, Verbatim audio lock, and WASM sandbox isolation remain intact
- [ ] No real secrets, credentials, `VERSION` bumps (unless releasing), or `.stitch/` local files are committed
