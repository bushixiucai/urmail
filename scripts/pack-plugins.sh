#!/usr/bin/env bash
# Build and package official WASM plugins (.urplug) into OUT_DIR (default: dist/plugins).
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
GO="${GO:-go}"
NPM="${NPM:-npm}"
OUT_DIR="${OUT_DIR:-$REPO_ROOT/dist/plugins}"
SKIP_WEB_BUILD="${SKIP_WEB_BUILD:-0}"
SIGNING_KEY="${URMAIL_PLUGIN_SIGNING_KEY:-}"

cd "$REPO_ROOT"

if [[ "$SKIP_WEB_BUILD" != "1" ]]; then
  if [[ ! -d "$REPO_ROOT/plugins/telegram-bot/web/node_modules" ]]; then
    "$NPM" --prefix "$REPO_ROOT/plugins/telegram-bot/web" ci --no-audit --no-fund
  fi
  (cd "$REPO_ROOT/plugins/telegram-bot/web" && "$NPM" run build)
fi

TG_DIST_DIR="$REPO_ROOT/plugins/telegram-bot/web/dist"
if [[ ! -d "$TG_DIST_DIR" ]]; then
  echo "missing plugins/telegram-bot/web build output at $TG_DIST_DIR" >&2
  exit 1
fi

STAGE_DIR="$(mktemp -d)"
trap 'rm -rf "$STAGE_DIR"' EXIT

TG_STAGE="$STAGE_DIR/telegram-bot"
mkdir -p "$TG_STAGE/static"

cp "$REPO_ROOT/plugins/telegram-bot/manifest.json" "$TG_STAGE/manifest.json"
GOOS=wasip1 GOARCH=wasm "$GO" build -buildmode=c-shared -trimpath \
  -o "$TG_STAGE/plugin.wasm" ./plugins/telegram-bot
cp -a "$TG_DIST_DIR/." "$TG_STAGE/static/"

if [[ -d "$REPO_ROOT/plugins/telegram-bot/ui" ]]; then
  mkdir -p "$TG_STAGE/ui"
  cp -a "$REPO_ROOT/plugins/telegram-bot/ui/." "$TG_STAGE/ui/"
fi

if [[ -d "$REPO_ROOT/plugins/telegram-bot/i18n" ]]; then
  mkdir -p "$TG_STAGE/i18n"
  cp -a "$REPO_ROOT/plugins/telegram-bot/i18n/." "$TG_STAGE/i18n/"
fi

mkdir -p "$OUT_DIR"
PACK_ARGS=(
  run ./cmd/urmailctl plugin pack
  --dir "$TG_STAGE"
  --out "$OUT_DIR/telegram-bot.urplug"
)
if [[ -n "$SIGNING_KEY" ]]; then
  PACK_ARGS+=(--key "$SIGNING_KEY")
fi

"$GO" "${PACK_ARGS[@]}"

AI_STAGE="$STAGE_DIR/urmail-ai"
mkdir -p "$AI_STAGE"
cp "$REPO_ROOT/plugins/urmail-ai/manifest.json" "$AI_STAGE/manifest.json"
GOOS=wasip1 GOARCH=wasm "$GO" build -buildmode=c-shared -trimpath \
  -o "$AI_STAGE/plugin.wasm" ./plugins/urmail-ai
if [[ -d "$REPO_ROOT/plugins/urmail-ai/ui" ]]; then
  mkdir -p "$AI_STAGE/ui"
  cp -a "$REPO_ROOT/plugins/urmail-ai/ui/." "$AI_STAGE/ui/"
fi

if [[ -d "$REPO_ROOT/plugins/urmail-ai/i18n" ]]; then
  mkdir -p "$AI_STAGE/i18n"
  cp -a "$REPO_ROOT/plugins/urmail-ai/i18n/." "$AI_STAGE/i18n/"
fi

AI_PACK_ARGS=(
  run ./cmd/urmailctl plugin pack
  --dir "$AI_STAGE"
  --out "$OUT_DIR/urmail-ai.urplug"
)
if [[ -n "$SIGNING_KEY" ]]; then
  AI_PACK_ARGS+=(--key "$SIGNING_KEY")
fi

"$GO" "${AI_PACK_ARGS[@]}"

EXT_STAGE="$STAGE_DIR/external-mail"
mkdir -p "$EXT_STAGE"
cp "$REPO_ROOT/plugins/external-mail/manifest.json" "$EXT_STAGE/manifest.json"
GOOS=wasip1 GOARCH=wasm "$GO" build -buildmode=c-shared -trimpath \
  -o "$EXT_STAGE/plugin.wasm" ./plugins/external-mail
if [[ -d "$REPO_ROOT/plugins/external-mail/ui" ]]; then
  mkdir -p "$EXT_STAGE/ui"
  cp -a "$REPO_ROOT/plugins/external-mail/ui/." "$EXT_STAGE/ui/"
fi

if [[ -d "$REPO_ROOT/plugins/external-mail/i18n" ]]; then
  mkdir -p "$EXT_STAGE/i18n"
  cp -a "$REPO_ROOT/plugins/external-mail/i18n/." "$EXT_STAGE/i18n/"
fi

EXT_PACK_ARGS=(
  run ./cmd/urmailctl plugin pack
  --dir "$EXT_STAGE"
  --out "$OUT_DIR/external-mail.urplug"
)
if [[ -n "$SIGNING_KEY" ]]; then
  EXT_PACK_ARGS+=(--key "$SIGNING_KEY")
fi

"$GO" "${EXT_PACK_ARGS[@]}"
