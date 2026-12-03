#!/bin/sh
set -eu

CONFIG_FILE="/tmp/alertmanager.yml"
BOT_TOKEN="${URMAIL_ALERTMANAGER_TELEGRAM_BOT_TOKEN:-}"
CHAT_ID="${URMAIL_ALERTMANAGER_TELEGRAM_CHAT_ID:-}"
PORT="${URMAIL_ALERTMANAGER_PORT:-9093}"

yaml_quote() {
  printf "'%s'" "$(printf '%s' "$1" | sed "s/'/''/g")"
}

is_numeric_chat_id() {
  val="$1"
  case "$val" in
    -[0-9]*)
      val="${val#-}"
      ;;
  esac
  case "$val" in
    ''|*[!0-9]*) return 1 ;;
    *) return 0 ;;
  esac
}

# Restrict permissions before creating the config file so secrets are never world-readable.
umask 077

if [ -n "$BOT_TOKEN" ] && [ -n "$CHAT_ID" ]; then
  QUOTED_BOT_TOKEN="$(yaml_quote "$BOT_TOKEN")"
  if is_numeric_chat_id "$CHAT_ID"; then
    RENDERED_CHAT_ID="$CHAT_ID"
  else
    RENDERED_CHAT_ID="$(yaml_quote "$CHAT_ID")"
  fi

  cat >"$CONFIG_FILE" <<EOF
route:
  receiver: telegram
  group_by: ["alertname"]
  group_wait: 30s
  group_interval: 5m
  repeat_interval: 4h
receivers:
  - name: telegram
    telegram_configs:
      - bot_token: ${QUOTED_BOT_TOKEN}
        chat_id: ${RENDERED_CHAT_ID}
        parse_mode: HTML
        send_resolved: true
EOF
else
  cat >"$CONFIG_FILE" <<'EOF'
route:
  receiver: blackhole
  group_by: ["alertname"]
  group_wait: 30s
  group_interval: 5m
  repeat_interval: 4h
receivers:
  - name: blackhole
EOF
fi

chmod 0600 "$CONFIG_FILE"

exec /bin/alertmanager \
  --config.file="$CONFIG_FILE" \
  --storage.path=/alertmanager \
  --web.listen-address="127.0.0.1:${PORT}" \
  --cluster.listen-address=
