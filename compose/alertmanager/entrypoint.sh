#!/bin/sh
set -eu

CONFIG_FILE="/tmp/alertmanager.yml"
DASHBOARD_TMPL="/tmp/dashboard-base.tmpl"
BOT_TOKEN="${URMAIL_ALERTMANAGER_TELEGRAM_BOT_TOKEN:-}"
CHAT_ID="${URMAIL_ALERTMANAGER_TELEGRAM_CHAT_ID:-}"
PORT="${URMAIL_ALERTMANAGER_PORT:-9093}"
DASHBOARD_URL="${URMAIL_DASHBOARD_URL:-}"
DASHBOARD_URL="${DASHBOARD_URL%/}"

yaml_quote() {
  printf "'%s'" "$(printf '%s' "$1" | sed "s/'/''/g")"
}

html_escape() {
  printf '%s' "$1" | sed \
    -e 's/&/\&amp;/g' \
    -e 's/</\&lt;/g' \
    -e 's/>/\&gt;/g' \
    -e 's/"/\&quot;/g' \
    -e "s/'/\&#39;/g"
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

# Restrict permissions before creating config files so secrets are never world-readable.
umask 077

ESCAPED_DASHBOARD_URL="$(html_escape "$DASHBOARD_URL")"
cat >"$DASHBOARD_TMPL" <<EOF
{{ define "urmail.dashboard_base" }}${ESCAPED_DASHBOARD_URL}{{ end }}
EOF
chmod 0600 "$DASHBOARD_TMPL"

if [ -n "$BOT_TOKEN" ] && [ -n "$CHAT_ID" ]; then
  QUOTED_BOT_TOKEN="$(yaml_quote "$BOT_TOKEN")"
  if is_numeric_chat_id "$CHAT_ID"; then
    RENDERED_CHAT_ID="$CHAT_ID"
  else
    RENDERED_CHAT_ID="$(yaml_quote "$CHAT_ID")"
  fi

  cat >"$CONFIG_FILE" <<EOF
templates:
  - "/etc/alertmanager/telegram.tmpl"
  - "${DASHBOARD_TMPL}"

route:
  receiver: telegram
  group_by: ["alertname", "kind", "severity"]
  group_wait: 30s
  group_interval: 5m
  repeat_interval: 12h
  routes:
    - matchers:
        - 'severity="info"'
      receiver: blackhole
    - matchers:
        - 'category="backup"'
      receiver: telegram
      repeat_interval: 12h
    - matchers:
        - 'severity="critical"'
      receiver: telegram
      repeat_interval: 2h
    - matchers:
        - 'severity="warning"'
      receiver: telegram
      repeat_interval: 12h

inhibit_rules:
  - source_matchers:
      - 'alertname="UrmaildTargetDown"'
    target_matchers:
      - 'job="urmaild"'
      - 'alertname!="UrmaildTargetDown"'
  - source_matchers:
      - 'alertname="UrmailDatabaseUnreachable"'
    target_matchers:
      - 'alertname=~"UrmailReconcileNotReady|UrmailBackupFailed|UrmailBackupStale|UrmailActiveAlert|UrmailAuditWriteFailed|UrmailDovecotAuthSnapshotStale"'
  - source_matchers:
      - 'alertname="UrmailCertificateExpiringCritical"'
    target_matchers:
      - 'alertname="UrmailCertificateExpiringSoon"'
  - source_matchers:
      - 'alertname="NodeExporterDown"'
    target_matchers:
      - 'alertname=~"HostRootDiskLow|HostMemoryLow"'

receivers:
  - name: telegram
    telegram_configs:
      - bot_token: ${QUOTED_BOT_TOKEN}
        chat_id: ${RENDERED_CHAT_ID}
        parse_mode: HTML
        send_resolved: true
        message: '{{ template "urmail.telegram.message" . }}'
  - name: blackhole
EOF
else
  cat >"$CONFIG_FILE" <<'EOF'
route:
  receiver: blackhole
  group_by: ["alertname", "kind", "severity"]
  group_wait: 30s
  group_interval: 5m
  repeat_interval: 12h

inhibit_rules:
  - source_matchers:
      - 'alertname="UrmaildTargetDown"'
    target_matchers:
      - 'job="urmaild"'
      - 'alertname!="UrmaildTargetDown"'
  - source_matchers:
      - 'alertname="UrmailDatabaseUnreachable"'
    target_matchers:
      - 'alertname=~"UrmailReconcileNotReady|UrmailBackupFailed|UrmailBackupStale|UrmailActiveAlert|UrmailAuditWriteFailed|UrmailDovecotAuthSnapshotStale"'
  - source_matchers:
      - 'alertname="UrmailCertificateExpiringCritical"'
    target_matchers:
      - 'alertname="UrmailCertificateExpiringSoon"'
  - source_matchers:
      - 'alertname="NodeExporterDown"'
    target_matchers:
      - 'alertname=~"HostRootDiskLow|HostMemoryLow"'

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
