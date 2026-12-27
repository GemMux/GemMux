#!/usr/bin/env bash
# Prune a forked https://github.com/router-for-me/CLIProxyAPI repository down to
# the slim github.com/gemmux/cpa-translator module retaining ONLY the Google
# (Gemini + Interactions) upstream translator packages and their exact verified
# transitive package closure.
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
  sdk/pluginhost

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
