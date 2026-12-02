#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
INSTALL_DIR="${INSTALL_DIR:-$HOME/.local/bin}"
BINARY_PATH="$INSTALL_DIR/wiki"

if ! command -v go >/dev/null 2>&1; then
  echo "error: 'go' is required to build wiki" >&2
  exit 1
fi

VERSION="$(git -C "$SCRIPT_DIR" describe --tags --always --dirty 2>/dev/null || echo "0.1.0-dev")"

echo "-> Building wiki ($VERSION)..."
mkdir -p "$INSTALL_DIR"
(
  cd "$SCRIPT_DIR"
  go build -ldflags "-s -w -X main.version=$VERSION" -o "$BINARY_PATH" ./cmd/wiki
)
chmod +x "$BINARY_PATH"
echo "-> Installed: $BINARY_PATH"

# Initialize ~/.config/wiki/settings.json on first install if sibling vault/ exists.
SETTINGS_PATH="$("$BINARY_PATH" config path)"
SIBLING_VAULT="$(cd "$SCRIPT_DIR/.." && pwd)/vault"
SIBLING_ENV="$(cd "$SCRIPT_DIR/.." && pwd)/.env"

if [ ! -f "$SETTINGS_PATH" ] && [ -d "$SIBLING_VAULT" ]; then
  echo "-> Initializing $SETTINGS_PATH with vault: $SIBLING_VAULT"
  "$BINARY_PATH" config set vault_dir "$SIBLING_VAULT" >/dev/null

  if [ -f "$SIBLING_ENV" ]; then
    seed_from_env() {
      local env_key="$1"
      local cfg_key="$2"
      local val
      val="$(grep -E "^[[:space:]]*${env_key}=" "$SIBLING_ENV" | tail -n 1 | cut -d= -f2- | sed -e 's/^[[:space:]]*//' -e 's/[[:space:]]*$//' -e 's/^["'\'']//' -e 's/["'\'']$//')"
      if [ -n "$val" ]; then
        "$BINARY_PATH" config set "$cfg_key" "$val" >/dev/null || true
      fi
    }
    seed_from_env LLM_URL llm_url
    seed_from_env MODEL_NAME model
    seed_from_env LLM_API_KEY api_key
    seed_from_env MAX_CHARS max_chars
    seed_from_env LLM_TIMEOUT timeout_sec
    seed_from_env LLM_CONCURRENCY concurrency
  fi
fi

case ":$PATH:" in
  *":$INSTALL_DIR:"*)
    echo "-> Ready! Run 'wiki' from any directory."
    ;;
  *)
    echo ""
    echo "NOTE: $INSTALL_DIR is not in your PATH."
    echo "Add this line to ~/.bashrc or ~/.zshrc:"
    echo "  export PATH=\"$INSTALL_DIR:\$PATH\""
    ;;
esac
