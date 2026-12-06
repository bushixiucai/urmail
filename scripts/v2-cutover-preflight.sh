#!/usr/bin/env bash
set -euo pipefail

# v2.0 one-shot cutover preflight gate (§5.1).
# Validates:
#   1. Fresh backup presence
#   2. Upgrade / hold fence state
#   3. Paired migrations 0183-0185 (up + down)
#   4. Shadow traffic diff threshold environment variables
#   5. i18n catalog consistency & PostgreSQL sqllint checks

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

DATA_ROOT="${URMAIL_DATA_ROOT:-./data}"
BACKUP_DIR="${URMAIL_BACKUP_HOST_DIR:-${DATA_ROOT}/backup}"
BACKUP_MAX_AGE_HOURS="${URMAIL_CUTOVER_BACKUP_MAX_AGE_HOURS:-24}"
HOLDS_DIR="${DATA_ROOT}/holds"
AGENT_STATE_DIR="${URMAIL_AGENT_STATE_HOST_DIR:-${DATA_ROOT}/agent-state}"

SHADOW_DIFF_MAX_RATE="${URMAIL_SHADOW_DIFF_MAX_RATE:-0.01}"
SHADOW_SAMPLE_RATE="${URMAIL_SHADOW_SAMPLE_RATE:-0.0}"
SHADOW_OBSERVED_DIFF_RATE="${URMAIL_SHADOW_OBSERVED_DIFF_RATE:-}"

FAILURES=0

pass() {
  printf '[PASS] %s\n' "$1"
}

fail() {
  printf '[FAIL] %s\n' "$1" >&2
  FAILURES=$((FAILURES + 1))
}

info() {
  printf '[INFO] %s\n' "$1"
}

check_fresh_backup() {
  info "Checking fresh backup in ${BACKUP_DIR} (max age: ${BACKUP_MAX_AGE_HOURS}h)..."
  if [[ ! -d "$BACKUP_DIR" ]]; then
    fail "Backup directory does not exist: ${BACKUP_DIR}"
    return
  fi

  local max_mins=$((BACKUP_MAX_AGE_HOURS * 60))
  local fresh_file
  fresh_file="$(find "$BACKUP_DIR" -maxdepth 3 -type f -size +0c -mmin "-${max_mins}" 2>/dev/null | head -n 1 || true)"
  if [[ -z "$fresh_file" ]]; then
    fail "No non-empty backup file modified within the last ${BACKUP_MAX_AGE_HOURS}h found in ${BACKUP_DIR}"
  else
    pass "Fresh backup found: ${fresh_file}"
  fi
}

check_upgrade_fence() {
  info "Checking upgrade/hold fence state..."
  local fence_found=""
  if [[ -d "$HOLDS_DIR" ]]; then
    fence_found="$(find "$HOLDS_DIR" -maxdepth 2 -type f \( -name '*.hold' -o -name 'hold.json' -o -name 'upgrade.lock' \) 2>/dev/null | head -n 1 || true)"
  fi
  if [[ -z "$fence_found" && -d "$AGENT_STATE_DIR" ]]; then
    fence_found="$(find "$AGENT_STATE_DIR" -maxdepth 2 -type f \( -name '*.hold' -o -name 'hold.json' -o -name 'upgrade.lock' \) 2>/dev/null | head -n 1 || true)"
  fi

  if [[ -n "$fence_found" ]]; then
    fail "Active hold/upgrade fence detected: ${fence_found}"
  else
    pass "No active hold/upgrade fence detected"
  fi
}

check_paired_migrations() {
  info "Checking paired migrations 0183-0185..."
  local seq
  for seq in 0183 0184 0185; do
    local up_file down_file
    up_file="$(ls migrations/"${seq}"_*.up.sql 2>/dev/null | head -n 1 || true)"
    down_file="$(ls migrations/"${seq}"_*.down.sql 2>/dev/null | head -n 1 || true)"
    if [[ -z "$up_file" || ! -s "$up_file" ]]; then
      fail "Missing or empty up migration for ${seq}"
      continue
    fi
    if [[ -z "$down_file" || ! -s "$down_file" ]]; then
      fail "Missing or empty down migration for ${seq}"
      continue
    fi
    local up_base down_base
    up_base="${up_file%.up.sql}"
    down_base="${down_file%.down.sql}"
    if [[ "$up_base" != "$down_base" ]]; then
      fail "Migration ${seq} up/down basenames do not match: ${up_file} vs ${down_file}"
      continue
    fi
    pass "Migration ${seq} paired: $(basename "$up_file") / $(basename "$down_file")"
  done
}

is_unit_float() {
  local val="$1"
  awk -v v="$val" 'BEGIN {
    if (v !~ /^[0-9]+(\.[0-9]+)?$/) exit 1;
    if (v + 0 < 0 || v + 0 > 1) exit 1;
    exit 0;
  }'
}

check_shadow_thresholds() {
  info "Checking shadow traffic diff threshold environment variables..."
  if ! is_unit_float "$SHADOW_DIFF_MAX_RATE"; then
    fail "URMAIL_SHADOW_DIFF_MAX_RATE must be a number in [0, 1], got: ${SHADOW_DIFF_MAX_RATE}"
    return
  fi
  if ! is_unit_float "$SHADOW_SAMPLE_RATE"; then
    fail "URMAIL_SHADOW_SAMPLE_RATE must be a number in [0, 1], got: ${SHADOW_SAMPLE_RATE}"
    return
  fi
  if [[ -n "$SHADOW_OBSERVED_DIFF_RATE" ]]; then
    if ! is_unit_float "$SHADOW_OBSERVED_DIFF_RATE"; then
      fail "URMAIL_SHADOW_OBSERVED_DIFF_RATE must be a number in [0, 1], got: ${SHADOW_OBSERVED_DIFF_RATE}"
      return
    fi
    if ! awk -v obs="$SHADOW_OBSERVED_DIFF_RATE" -v max="$SHADOW_DIFF_MAX_RATE" 'BEGIN { exit (obs + 0 <= max + 0) ? 0 : 1 }'; then
      fail "Observed shadow diff rate (${SHADOW_OBSERVED_DIFF_RATE}) exceeds threshold (${SHADOW_DIFF_MAX_RATE})"
      return
    fi
  fi
  pass "Shadow traffic thresholds valid (max_rate=${SHADOW_DIFF_MAX_RATE}, sample_rate=${SHADOW_SAMPLE_RATE})"
}

check_i18n_and_sqllint() {
  info "Running i18n consistency check..."
  if go run ./cmd/i18ncheck >/dev/null; then
    pass "i18ncheck passed"
  else
    fail "i18ncheck failed"
  fi

  info "Running PostgreSQL sqllint check..."
  if go run ./cmd/sqllint internal/store/queries_postgres >/dev/null; then
    pass "sqllint passed"
  else
    fail "sqllint failed"
  fi
}

check_fresh_backup
check_upgrade_fence
check_paired_migrations
check_shadow_thresholds
check_i18n_and_sqllint

if [[ "$FAILURES" -gt 0 ]]; then
  printf '\nCutover preflight FAILED with %d error(s).\n' "$FAILURES" >&2
  exit 1
fi

printf '\nCutover preflight PASSED.\n'
