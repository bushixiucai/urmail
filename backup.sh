#!/usr/bin/env bash
# urMail full-snapshot backup (Phase 4 cut-over tool).
#
# One verifiable snapshot of a DATA_ROOT: SQLite (consistent online export),
# Maildir, rendered config (incl. master.key + DKIM private key), archive
# volume, version/commit metadata, per-file MANIFEST.sha256 and size stats.
# Fail-closed: any step error exits non-zero and marks the snapshot FAILED.
#
# Usage:
#   ./backup.sh --data-root DIR --out DIR --mode fenced [--label TEXT]
#               [--hold-file PATH] [--sqlite-bin PATH]
#
# --mode fenced is REQUIRED: the tool refuses to produce an online (non-fenced)
# snapshot, because a cut-over snapshot must be taken with the writers stopped.
# The hold marker (default <DATA_ROOT>/holds/upgrade.hold) must exist; the
# SQLite database is copied to a private staging dir and exported from THAT
# copy, so the source data root is never opened read-write.
#
# Env:
#   URMAIL_SQLITE_IMAGE   image used when the host has no sqlite3
#                         (default: urmail-local:drill-new)
set -euo pipefail

DATA_ROOT=""; OUT=""; LABEL=""; SQLITE_BIN=""; MODE=""; HOLD_FILE=""; INCLUDE_SITES=0
die()  { printf '[backup] FATAL: %s\n' "$*" >&2; exit 5; }
log()  { printf '[backup] %s\n' "$*"; }
usage(){ sed -n '2,15p' "$0"; exit 0; }

while [ $# -gt 0 ]; do
    case "$1" in
        --data-root) DATA_ROOT=$2; shift 2 ;;
        --out)       OUT=$2; shift 2 ;;
        --label)     LABEL=$2; shift 2 ;;
        --sqlite-bin) SQLITE_BIN=$2; shift 2 ;;
        --mode)      MODE=$2; shift 2 ;;
        --hold-file) HOLD_FILE=$2; shift 2 ;;
        --include-sites) INCLUDE_SITES=1; shift ;;
        -h|--help)   usage ;;
        *) die "unknown argument: $1" ;;
    esac
done
[ -n "$DATA_ROOT" ] || usage
[ -n "$OUT" ] || usage
DATA_ROOT=$(realpath -m "$DATA_ROOT")
OUT=$(realpath -m "$OUT")
[ -d "$DATA_ROOT" ] || die "data root not found: $DATA_ROOT"

DB="$DATA_ROOT/db/urmail.sqlite"
[ -f "$DB" ] || die "SQLite DB missing: $DB (refusing an incomplete snapshot)"

# ---- 0. fence gate (fail-closed) -----------------------------------------
# Online snapshots are NOT usable as a cut-over backup: mail delivery and DB
# writes may land during the copy.  Refuse at the script level.
[ "$MODE" = "fenced" ] || die "NOT_FOR_CUTOVER: --mode fenced is required; online snapshots are refused (stop the writers and write the hold first)"
HOLD_FILE=${HOLD_FILE:-$DATA_ROOT/holds/upgrade.hold}
[ -f "$HOLD_FILE" ] || die "no hold marker at $HOLD_FILE: the stack is not fenced (refusing)"

# Target must be new/empty: never merge two snapshots.
if [ -e "$OUT" ] && [ -n "$(ls -A "$OUT" 2>/dev/null)" ]; then
    die "output dir is not empty: $OUT (refusing to overwrite)"
fi
mkdir -p "$OUT"/{db,mail,config,archive}
chmod 700 "$OUT"
FAILED=0
trap 'rc=$?; if [ "$rc" -ne 0 ]; then printf "failed rc=%s at %s\n" "$rc" "$(date -u +%FT%TZ)" > "$OUT/BACKUP.FAILED"; fi' EXIT

T0=$(date -u +%FT%TZ)
SECONDS=0
log "snapshot start $T0 data_root=$DATA_ROOT out=$OUT"

# ---- 1. SQLite: export from a private staged copy ------------------------
# The source data root is NEVER opened read-write: the DB (and -wal/-shm if
# present) is copied to a 0700 staging dir and `.backup` runs on the copy.
# Under the fence there is no concurrent writer, so the copy is consistent.
SNAP_DB="$OUT/db/urmail.sqlite"
STAGE=$(mktemp -d "${TMPDIR:-/tmp}/urmail-backup-stage.XXXXXX")
chmod 700 "$STAGE"
cleanup_stage() { [ -n "${STAGE:-}" ] && rm -rf "$STAGE"; }
trap 'rc=$?; cleanup_stage; if [ "$rc" -ne 0 ]; then printf "failed rc=%s at %s\n" "$rc" "$(date -u +%FT%TZ)" > "$OUT/BACKUP.FAILED"; fi' EXIT

src_names() { ( cd "$DATA_ROOT/db" && ls -1 urmail.sqlite* 2>/dev/null | sort ); }
src_digest() {
    ( cd "$DATA_ROOT/db" || exit 1
      for f in urmail.sqlite urmail.sqlite-wal urmail.sqlite-shm; do
          [ -e "$f" ] || continue
          printf '%s %s %s ' "$f" "$(stat -c '%s %Y' "$f")" "$(sha256sum "$f" | cut -d' ' -f1)"
      done )
}
SRC_NAMES_BEFORE=$(src_names)
SRC_BEFORE=$(src_digest)
[ -n "$SRC_BEFORE" ] || die "cannot read the SQLite source $DB"
log "sqlite: staging copy of $DB -> $STAGE (source stays read-only)"
cp "$DB" "$STAGE/urmail.sqlite" || die "cannot copy the SQLite DB to the staging dir"
for f in urmail.sqlite-wal urmail.sqlite-shm; do
    if [ -e "$DATA_ROOT/db/$f" ]; then cp "$DATA_ROOT/db/$f" "$STAGE/$f" || die "staging copy failed: $f"; fi
done
SRC_AFTER_COPY=$(src_digest)

sqlite_export() {
    if [ -n "$SQLITE_BIN" ] || command -v sqlite3 >/dev/null 2>&1; then
        local bin="${SQLITE_BIN:-sqlite3}"
        "$bin" "$STAGE/urmail.sqlite" ".backup '$SNAP_DB'"
        return
    fi
    local img="${URMAIL_SQLITE_IMAGE:-urmail-local:drill-new}"
    command -v docker >/dev/null 2>&1 || die "no sqlite3 and no docker for the SQLite export"
    docker image inspect "$img" >/dev/null 2>&1 || die "sqlite helper image missing: $img"
    docker run --rm -u 0 -v "$STAGE":/stage -v "$OUT/db":/out "$img" \
        sqlite3 /stage/urmail.sqlite ".backup /out/$(basename "$SNAP_DB")"
}
sqlite_snap_query() { # query the SNAPSHOT copy
    if [ -n "$SQLITE_BIN" ] || command -v sqlite3 >/dev/null 2>&1; then
        local bin="${SQLITE_BIN:-sqlite3}"
        "$bin" "$SNAP_DB" "$1"
        return
    fi
    local img="${URMAIL_SQLITE_IMAGE:-urmail-local:drill-new}"
    docker run --rm -u 0 -v "$OUT/db":/out "$img" \
        sqlite3 "/out/$(basename "$SNAP_DB")" "$1"
}
log "sqlite: .backup from the staged copy -> $SNAP_DB"
sqlite_export || die "sqlite .backup failed"
[ -s "$SNAP_DB" ] || die "sqlite backup is empty"

# ---- 1b. snapshot SQLite stats + the source must not have changed ---------
INT=$(sqlite_snap_query "PRAGMA integrity_check;" | head -n1)
[ "$INT" = "ok" ] || die "snapshot SQLite integrity_check=$INT"
UV=$(sqlite_snap_query "PRAGMA user_version;" | head -n1)
TAB=$(sqlite_snap_query "SELECT count(*) FROM sqlite_master WHERE type='table';" | head -n1)
if ! AH=$(sqlite_snap_query "SELECT count(*) FROM users WHERE password_hash IS NOT NULL AND password_hash<>'';"); then
    die "cannot read the admin credential count from the snapshot; refusing to record a backup"
fi
if ! PA=$(sqlite_snap_query "SELECT count(*) FROM platform_admins;"); then
    die "cannot read the platform admin count from the snapshot; refusing to record a backup"
fi
AH=$(printf '%s\n' "$AH" | head -n1); PA=$(printf '%s\n' "$PA" | head -n1)
SRC_AFTER=$(src_digest)
SRC_NAMES_AFTER=$(src_names)
NEW_SOURCE_FILES=$(comm -13 <(printf '%s\n' "$SRC_NAMES_BEFORE") <(printf '%s\n' "$SRC_NAMES_AFTER") | grep -c . || true)
SOURCE_UNCHANGED=yes
[ "$SRC_BEFORE" = "$SRC_AFTER" ] && [ "$SRC_AFTER_COPY" = "$SRC_AFTER" ] && [ "${NEW_SOURCE_FILES:-0}" = "0" ] || SOURCE_UNCHANGED=no
[ "$SOURCE_UNCHANGED" = yes ] || die "the SQLite source changed during the export (new_file_count=$NEW_SOURCE_FILES); snapshot is not quiescent"
log "sqlite: integrity=ok user_version=$UV tables=$TAB admin_credentials=${AH:-0} platform_admins=${PA:-0}"

# ---- 2. Maildir / config / archive ---------------------------------------
mail_list() { find "$DATA_ROOT/mail" -type f -printf '%p %s %T@\n' 2>/dev/null | sort; }
BEFORE=$(mail_list | sha256sum | cut -d' ' -f1)
log "mail: copying $DATA_ROOT/mail"
if [ -d "$DATA_ROOT/mail" ]; then cp -a "$DATA_ROOT/mail/." "$OUT/mail/"; fi
AFTER=$(mail_list | sha256sum | cut -d' ' -f1)
QUIET=$([ "$BEFORE" = "$AFTER" ] && echo yes || echo no)
[ "$QUIET" = yes ] || log "WARNING: mail tree changed during the copy (snapshot may miss a concurrent delivery)"

log "config: copying rendered config (secrets stay inside the 0700 snapshot)"
if [ -d "$DATA_ROOT/config" ]; then
    mkdir -p "$OUT/config"
    ( cd "$DATA_ROOT/config" && tar -cf - --exclude=run . ) | ( cd "$OUT/config" && tar -xf - )
fi
log "archive: copying $DATA_ROOT/archive"
if [ -d "$DATA_ROOT/archive" ]; then cp -a "$DATA_ROOT/archive/." "$OUT/archive/"; fi
if [ "$INCLUDE_SITES" -eq 1 ] && [ -d "$DATA_ROOT/sites" ]; then
    log "sites: copying $DATA_ROOT/sites (--include-sites)"
    mkdir -p "$OUT/sites"
    cp -a "$DATA_ROOT/sites/." "$OUT/sites/"
fi

# ---- 3. metadata ---------------------------------------------------------
REPO=$(cd "$(dirname "$0")" && pwd)
VERSION="${URMAIL_VERSION:-}"; COMMIT="${URMAIL_COMMIT:-}"
if [ -z "$VERSION" ] && [ -f "$REPO/VERSION" ]; then VERSION=$(cat "$REPO/VERSION"); fi
if [ -z "$COMMIT" ] && git -C "$REPO" rev-parse --is-inside-work-tree >/dev/null 2>&1; then
    COMMIT=$(git -C "$REPO" rev-parse HEAD 2>/dev/null || true)
fi
DKIM_SHA=""; DKIM_SOURCE=""
# The product stores the per-domain DKIM key in the database
# (domains.dkim_private_key); the file form is the pre-single-engine layout and
# is only a fallback. An empty result must not abort the script under set -e.
DKIM_DB=$(sqlite_snap_query "SELECT dkim_private_key FROM domains WHERE dkim_private_key IS NOT NULL AND dkim_private_key<>'' ORDER BY id LIMIT 1;" 2>/dev/null || true)
if [ -n "$DKIM_DB" ]; then
    # Hash the whole PEM value (it spans lines); command substitution strips the
    # same trailing newlines on both the backup and the verify side.
    DKIM_SHA=$(printf '%s\n' "$DKIM_DB" | sha256sum | cut -d' ' -f1)
    DKIM_SOURCE="db:domains.dkim_private_key"
else
    DKIM_KEY=$(find "$OUT/config/dkim" -name '*.key' 2>/dev/null | head -n1 || true)
    if [ -n "$DKIM_KEY" ]; then
        DKIM_SHA=$(sha256sum "$DKIM_KEY" | cut -d' ' -f1)
        DKIM_SOURCE=${DKIM_KEY#"$OUT"/}
    fi
fi
MAIL_FILES=$(find "$OUT/mail" -type f 2>/dev/null | wc -l | tr -d ' ')
SQLITE_SHA=$(sha256sum "$OUT/db/urmail.sqlite" | cut -d' ' -f1)
SZ_DB=$(du -sb "$OUT/db" | cut -f1); SZ_MAIL=$(du -sb "$OUT/mail" | cut -f1)
SZ_CFG=$(du -sb "$OUT/config" | cut -f1); SZ_ARC=$(du -sb "$OUT/archive" | cut -f1)

cat > "$OUT/META.txt" <<META
label=$LABEL
mode=$MODE
hold_marker=$HOLD_FILE
sqlite_export=staged-copy(.backup)
source_db_sha256_before=$(printf '%s' "$SRC_BEFORE" | awk '{print $4}')
source_db_sha256_after=$(printf '%s' "$SRC_AFTER" | awk '{print $4}')
source_db_size_before=$(printf '%s' "$SRC_BEFORE" | awk '{print $2}')
source_db_size_after=$(printf '%s' "$SRC_AFTER" | awk '{print $2}')
source_db_mtime_before=$(printf '%s' "$SRC_BEFORE" | awk '{print $3}')
source_db_mtime_after=$(printf '%s' "$SRC_AFTER" | awk '{print $3}')
source_extra_files_before=$(printf '%s\n' "$SRC_NAMES_BEFORE" | grep -c . || true)
source_extra_files_after=$(printf '%s\n' "$SRC_NAMES_AFTER" | grep -c . || true)
source_new_sqlite_files=${NEW_SOURCE_FILES:-0}
source_unchanged=$SOURCE_UNCHANGED
snapshot_started=$T0
snapshot_finished=$(date -u +%FT%TZ)
duration_s=$SECONDS
data_root=$DATA_ROOT
repo_version=$VERSION
repo_commit=$COMMIT
sqlite_path=db/urmail.sqlite
sqlite_sha256=$SQLITE_SHA
sqlite_user_version=$UV
sqlite_tables=$TAB
sqlite_integrity=$INT
admin_password_hash_rows=${AH:-0}
platform_admin_rows=${PA:-0}
dkim_key_path=${DKIM_SOURCE}
dkim_key_sha256=$DKIM_SHA
mail_files=$MAIL_FILES
mail_tree_changed_during_copy=$([ "$QUIET" = yes ] && echo no || echo yes)
bytes_db=$SZ_DB
bytes_mail=$SZ_MAIL
bytes_config=$SZ_CFG
bytes_archive=$SZ_ARC
META

# ---- 4. per-file manifest ------------------------------------------------
( cd "$OUT" && find . -type f \
    ! -name MANIFEST.sha256 ! -name META.txt ! -name BACKUP.FAILED ! -name COMPLETE \
    -print0 | sort -z | xargs -0 -r sha256sum ) > "$OUT/MANIFEST.sha256"
MF_LINES=$(wc -l < "$OUT/MANIFEST.sha256" | tr -d ' ')
[ "$MF_LINES" -ge 3 ] || die "manifest too small ($MF_LINES files)"
TOTAL=$(du -sb "$OUT" | cut -f1)
printf 'manifest_files=%s\ntotal_bytes=%s\n' "$MF_LINES" "$TOTAL" >> "$OUT/META.txt"
printf 'ok %s\n' "$(date -u +%FT%TZ)" > "$OUT/COMPLETE"
log "snapshot complete: $MF_LINES files, $TOTAL bytes, ${SECONDS}s -> $OUT"
