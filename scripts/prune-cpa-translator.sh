#!/usr/bin/env bash
# Prune a forked https://github.com/router-for-me/CLIProxyAPI repository down to
# the slim github.com/gemmux/cpa-translator module retaining ONLY the Google
# (Gemini + Interactions) upstream translator packages and their exact verified
# transitive package closure, plus GemMux's KV shim & external affinity hook.
#
# Usage:
#   git clone git@github.com:GemMux/cpa-translator.git ../cpa-translator
#   ./scripts/prune-cpa-translator.sh ../cpa-translator
set -euo pipefail

TARGET_DIR="${1:-../cpa-translator}"
if [ ! -d "$TARGET_DIR/.git" ]; then
  echo "Error: $TARGET_DIR is not a git repository." >&2
  exit 1
fi

cd "$TARGET_DIR"

echo "==> Removing non-translator top-level directories..."
rm -rf cmd assets examples auths docs test .github/scripts

echo "==> Pruning non-Google upstream translators..."
rm -rf \
  internal/translator/antigravity \
  internal/translator/codex \
  internal/translator/claude \
  internal/translator/openai/claude \
  internal/translator/openai/gemini \
  internal/translator/openai/openai

echo "==> Removing unused server, runtime, storage, WebRTC, TUI, and C-ABI plugin packages..."
rm -rf \
  internal/access \
  internal/api \
  internal/browser \
  internal/buildinfo \
  internal/clienterror \
  internal/cmd \
  internal/codexvideo \
  internal/discovery \
  internal/home \
  internal/htmlsanitize \
  internal/httpwire \
  internal/logging \
  internal/managementasset \
  internal/modelconfig \
  internal/pluginhost \
  internal/pluginwire \
  internal/redisqueue \
  internal/runtime \
  internal/safemode \
  internal/store \
  internal/tui \
  internal/watcher \
  internal/wsrelay \
  internal/wstunnel \
  sdk/access \
  sdk/api \
  sdk/httptransport \
  sdk/logging \
  sdk/pluginabi \
  sdk/pluginhost \
  sdk/translator/builtin/responses.go

# Prune unused internal/auth subpackages except antigravity (referenced by antigravitycatalog)
if [ -d internal/auth ]; then
  find internal/auth -mindepth 1 -maxdepth 1 ! -name 'antigravity' -exec rm -rf {} +
fi
# Prune unused internal/client subpackages except codex/apply-patch
if [ -d internal/client ]; then
  find internal/client -mindepth 1 -maxdepth 1 ! -name 'codex' -exec rm -rf {} +
  if [ -d internal/client/codex ]; then
    find internal/client/codex -mindepth 1 -maxdepth 1 ! -name 'apply-patch' -exec rm -rf {} +
  fi
fi
# Prune unused sdk/auth subpackages except antigravityhttp
if [ -d sdk/auth ]; then
  find sdk/auth -mindepth 1 -maxdepth 1 ! -name 'antigravityhttp' -exec rm -rf {} +
fi
# Prune unused sdk/cliproxy files/subpackages except executionregistry & modelcatalog
if [ -d sdk/cliproxy ]; then
  find sdk/cliproxy -mindepth 1 -maxdepth 1 ! -name 'executionregistry' ! -name 'modelcatalog' -exec rm -rf {} +
fi

echo "==> Rewriting module path to github.com/gemmux/cpa-translator..."
perl -pi -e 's|github\.com/router-for-me/CLIProxyAPI/v8|github.com/gemmux/cpa-translator|g' \
  go.mod $(find . -name '*.go' -type f)

echo "==> Writing slim internal/home/kv_shim.go..."
mkdir -p internal/home
cat <<'EOF' > internal/home/kv_shim.go
package home

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"github.com/gemmux/cpa-translator/internal/kvstore"
)

type KVSetOptions = kvstore.KVSetOptions

type Client struct{}

var currentClient atomic.Pointer[Client]

func init() {
	kvstore.RegisterHomeProvider(func() (kvstore.KVClient, bool, error) {
		if currentClient.Load() == nil {
			return nil, false, nil
		}
		return nil, true, errors.New("home kv disabled in slim cpa-translator")
	})
}

func Current() *Client           { return currentClient.Load() }
func SetCurrent(c *Client)       { currentClient.Store(c) }
func ClearCurrent()              { currentClient.Store(nil) }
func ClearCurrentIf(c *Client)   { currentClient.CompareAndSwap(c, nil) }
func HashKeyPart(value string) string { return kvstore.HashKeyPart(value) }
func CurrentKVClient() (kvstore.KVClient, bool, error) { return kvstore.CurrentKVClient() }
func KVGetJSONRequired(ctx context.Context, key string, out any) (bool, bool, error) { return kvstore.KVGetJSONRequired(ctx, key, out) }
func KVSetJSONRequired(ctx context.Context, key string, value any, ttl time.Duration) (bool, error) { return kvstore.KVSetJSONRequired(ctx, key, value, ttl) }
func KVSetBytesRequired(ctx context.Context, key string, value []byte, ttl time.Duration) (bool, error) { return kvstore.KVSetBytesRequired(ctx, key, value, ttl) }
func KVSetNXRequired(ctx context.Context, key string, value []byte, ttl time.Duration) (bool, bool, error) { return kvstore.KVSetNXRequired(ctx, key, value, ttl) }
func KVDelRequired(ctx context.Context, keys ...string) (bool, int64, error) { return kvstore.KVDelRequired(ctx, keys...) }
func KVExpireRequired(ctx context.Context, key string, ttl time.Duration) (bool, error) { return kvstore.KVExpireRequired(ctx, key, ttl) }
func KVGetJSONBestEffort(ctx context.Context, key string, out any) (bool, bool) { return kvstore.KVGetJSONBestEffort(ctx, key, out) }
func KVSetJSONBestEffort(ctx context.Context, key string, value any, ttl time.Duration) bool { return kvstore.KVSetJSONBestEffort(ctx, key, value, ttl) }
func KVSetBytesBestEffort(ctx context.Context, key string, value []byte, ttl time.Duration) bool { return kvstore.KVSetBytesBestEffort(ctx, key, value, ttl) }
func KVSetNXBestEffort(ctx context.Context, key string, value []byte, ttl time.Duration) bool { return kvstore.KVSetNXBestEffort(ctx, key, value, ttl) }
func KVDelBestEffort(ctx context.Context, keys ...string) bool { return kvstore.KVDelBestEffort(ctx, keys...) }
func KVExpireBestEffort(ctx context.Context, key string, ttl time.Duration) bool { return kvstore.KVExpireBestEffort(ctx, key, ttl) }
EOF

echo "==> Writing external previous_response_id resolver hook..."
cat <<'EOF' > internal/translator/openai/interactions/responses/external_resolver.go
package responses

import "sync/atomic"

type prevResponseResolverFunc func(id string) (string, bool)

var externalPrevResponseResolver atomic.Pointer[prevResponseResolverFunc]

// SetExternalPreviousResponseResolver injects an external durable affinity resolver
// (e.g. GemMux's memory-LRU + SQLite WAL store) checked before CPA's local LRU.
func SetExternalPreviousResponseResolver(fn func(id string) (string, bool)) {
	if fn == nil {
		externalPrevResponseResolver.Store(nil)
		return
	}
	var f prevResponseResolverFunc = fn
	externalPrevResponseResolver.Store(&f)
}

func resolveExternalPreviousResponseID(id string) (string, bool) {
	if p := externalPrevResponseResolver.Load(); p != nil && *p != nil {
		return (*p)(id)
	}
	return "", false
}
EOF

cat <<'EOF' > sdk/translator/builtin/hooks.go
package builtin

import (
	oiresponses "github.com/gemmux/cpa-translator/internal/translator/openai/interactions/responses"
)

// SetExternalPreviousResponseResolver wires GemMux's persistent affinity store
// into CLIProxyAPI's OpenAI Responses <-> Google Interactions translator.
func SetExternalPreviousResponseResolver(fn func(id string) (string, bool)) {
	oiresponses.SetExternalPreviousResponseResolver(fn)
}
EOF

cat <<'EOF' > internal/translator/init.go
package translator

import (
	_ "github.com/gemmux/cpa-translator/internal/translator/gemini/claude"
	_ "github.com/gemmux/cpa-translator/internal/translator/gemini/gemini"
	_ "github.com/gemmux/cpa-translator/internal/translator/gemini/interactions"
	_ "github.com/gemmux/cpa-translator/internal/translator/gemini/openai/chat-completions"
	_ "github.com/gemmux/cpa-translator/internal/translator/gemini/openai/responses"
	_ "github.com/gemmux/cpa-translator/internal/translator/interactions/claude"
	_ "github.com/gemmux/cpa-translator/internal/translator/openai/interactions/chat-completions"
	_ "github.com/gemmux/cpa-translator/internal/translator/openai/interactions/responses"
)
EOF

echo "==> Running go mod tidy..."
go mod tidy

echo "==> Done! Verify with: cd $TARGET_DIR && go test ./sdk/translator/... ./internal/translator/..."
