#!/usr/bin/env bash
# urMail full-snapshot backup (PostgreSQL 16 + Maildir + config + archive).
#
# One verifiable snapshot of a DATA_ROOT: PostgreSQL 16 custom-format dump
# (`pg_dump -Fc`), Maildir, rendered config (incl. master.key + DKIM keys),
# archive volume, version/commit metadata, per-file MANIFEST.sha256 and size stats.
# Fail-closed: any step error exits non-zero and marks the snapshot FAILED.
#
# Usage:
#   ./backup.sh --data-root DIR --out DIR --mode fenced [--label TEXT]
#               [--hold-file PATH] [--pg-url URL] [--pg-service NAME]
#               [--include-sites]
#
# --mode fenced is REQUIRED: the tool refuses to produce an online (non-fenced)
# snapshot, because a cut-over snapshot must be taken with the writers stopped.
# The hold marker (default <DATA_ROOT>/maintenance/upgrade.hold, or legacy
# <DATA_ROOT>/holds/upgrade.hold) must exist.
#
# Env:
#   URMAIL_DATABASE_URL   PostgreSQL connection URL (uses host pg_dump/psql)
#   URMAIL_PG_SERVICE     Compose service name (default: pg)
#   URMAIL_PG_USER        PostgreSQL superuser (default: urmail_admin)
#   URMAIL_PG_DB          PostgreSQL database name (default: urmail)
set -euo pipefail

DATA_ROOT=""; OUT=""; LABEL=""; MODE=""; HOLD_FILE=""; INCLUDE_SITES=0
PG_URL="${URMAIL_DATABASE_URL:-}"
PG_SERVICE="${URMAIL_PG_SERVICE:-pg}"
PG_USER="${URMAIL_PG_USER:-urmail_admin}"
PG_DB="${URMAIL_PG_DB:-urmail}"

die()  { printf '[backup] FATAL: %s\n' "$*" >&2; exit 5; }
log()  { printf '[backup] %s\n' "$*"; }
usage(){ sed -n '2,17p' "$0"; exit 0; }

while [ $# -gt 0 ]; do
    case "$1" in
        --data-root)  DATA_ROOT=$2; shift 2 ;;
        --out)        OUT=$2; shift 2 ;;
        --label)      LABEL=$2; shift 2 ;;
        --mode)       MODE=$2; shift 2 ;;
        --hold-file)  HOLD_FILE=$2; shift 2 ;;
        --pg-url)     PG_URL=$2; shift 2 ;;
        --pg-service) PG_SERVICE=$2; shift 2 ;;
        --include-sites) INCLUDE_SITES=1; shift ;;
        -h|--help)    usage ;;
        *) die "unknown argument: $1" ;;
    esac
done
[ -n "$DATA_ROOT" ] || usage
[ -n "$OUT" ] || usage
DATA_ROOT=$(realpath -m "$DATA_ROOT")
OUT=$(realpath -m "$OUT")
[ -d "$DATA_ROOT" ] || die "data root not found: $DATA_ROOT"

# ---- 0. fence gate (fail-closed) -----------------------------------------
# Online snapshots are NOT usable as a cut-over backup: mail delivery and DB
# writes may land during the copy.  Refuse at the script level.
[ "$MODE" = "fenced" ] || die "NOT_FOR_CUTOVER: --mode fenced is required; online snapshots are refused (stop the writers and write the hold first)"
if [ -z "$HOLD_FILE" ]; then
    if [ -f "$DATA_ROOT/maintenance/upgrade.hold" ]; then
        HOLD_FILE="$DATA_ROOT/maintenance/upgrade.hold"
    else
        HOLD_FILE="$DATA_ROOT/holds/upgrade.hold"
    fi
fi
[ -f "$HOLD_FILE" ] || die "no hold marker at $HOLD_FILE: the stack is not fenced (refusing)"

# Target must be new/empty: never merge two snapshots.
if [ -e "$OUT" ] && [ -n "$(ls -A "$OUT" 2>/dev/null)" ]; then
    die "output dir is not empty: $OUT (refusing to overwrite)"
fi
mkdir -p "$OUT"/{db,mail,config,archive}
chmod 700 "$OUT"
trap 'rc=$?; if [ "$rc" -ne 0 ]; then printf "failed rc=%s at %s\n" "$rc" "$(date -u +%FT%TZ)" > "$OUT/BACKUP.FAILED"; fi' EXIT

T0=$(date -u +%FT%TZ)
SECONDS=0
log "snapshot start $T0 data_root=$DATA_ROOT out=$OUT"

# ---- 1. PostgreSQL 16: custom-format dump (`pg_dump -Fc`) ----------------
SNAP_DB="$OUT/db/urmail.dump"

pg_dump_custom() {
    if [ -n "$PG_URL" ] && command -v pg_dump >/dev/null 2>&1; then
        pg_dump -Fc --no-owner --no-privileges -f "$SNAP_DB" "$PG_URL"
        return
    fi
    command -v docker >/dev/null 2>&1 || die "no pg_dump/URMAIL_DATABASE_URL and no docker available for PostgreSQL dump"
    docker compose exec -T "$PG_SERVICE" pg_dump -U "$PG_USER" -d "$PG_DB" -Fc --no-owner --no-privileges > "$SNAP_DB"
}

pg_verify_dump_toc() {
    if command -v pg_restore >/dev/null 2>&1; then
        pg_restore --list "$SNAP_DB" >/dev/null
        return
    fi
    docker compose exec -T "$PG_SERVICE" pg_restore --list < "$SNAP_DB" >/dev/null
}

pg_query() {
    if [ -n "$PG_URL" ] && command -v psql >/dev/null 2>&1; then
        psql "$PG_URL" -At -v ON_ERROR_STOP=1 -c "$1"
        return
    fi
    docker compose exec -T "$PG_SERVICE" psql -U "$PG_USER" -d "$PG_DB" -At -v ON_ERROR_STOP=1 -c "$1"
}

log "pg16: dumping $PG_DB -> $SNAP_DB (custom format -Fc)"
pg_dump_custom || die "pg_dump -Fc failed"
[ -s "$SNAP_DB" ] || die "PostgreSQL dump is empty"
pg_verify_dump_toc || die "pg_restore --list failed on $SNAP_DB"

# ---- 1b. PostgreSQL 16 stats ---------------------------------------------
PG_VER=$(pg_query "SHOW server_version;" | head -n1)
MIG_VER=$(pg_query "SELECT coalesce(max(version), 0) FROM public.schema_migrations;" | head -n1)
TAB=$(pg_query "SELECT count(*) FROM information_schema.tables WHERE table_schema NOT IN ('pg_catalog', 'information_schema');" | head -n1)
if ! AH=$(pg_query "SELECT count(*) FROM public.users WHERE password_hash IS NOT NULL AND password_hash <> '';"); then
    die "cannot read the admin credential count from PostgreSQL; refusing to record a backup"
fi
if ! AP=$(pg_query "SELECT count(*) FROM identity.admin_profiles;"); then
    die "cannot read the identity.admin_profiles count from PostgreSQL; refusing to record a backup"
fi
AH=$(printf '%s\n' "$AH" | head -n1)
AP=$(printf '%s\n' "$AP" | head -n1)
log "pg16: server_version=$PG_VER schema_version=$MIG_VER tables=$TAB admin_credentials=${AH:-0} admin_profiles=${AP:-0}"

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
DKIM_DB=$(pg_query "SELECT dkim_private_key FROM public.domains WHERE dkim_private_key IS NOT NULL AND dkim_private_key <> '' ORDER BY id LIMIT 1;" 2>/dev/null || true)
if [ -n "$DKIM_DB" ]; then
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
DUMP_SHA=$(sha256sum "$SNAP_DB" | cut -d' ' -f1)
SZ_DB=$(du -sb "$OUT/db" | cut -f1); SZ_MAIL=$(du -sb "$OUT/mail" | cut -f1)
SZ_CFG=$(du -sb "$OUT/config" | cut -f1); SZ_ARC=$(du -sb "$OUT/archive" | cut -f1)

cat > "$OUT/META.txt" <<META
label=$LABEL
mode=$MODE
hold_marker=$HOLD_FILE
pg_dump_format=custom
pg_dump_path=db/urmail.dump
pg_dump_sha256=$DUMP_SHA
pg_server_version=$PG_VER
pg_schema_version=$MIG_VER
pg_tables=$TAB
snapshot_started=$T0
snapshot_finished=$(date -u +%FT%TZ)
duration_s=$SECONDS
data_root=$DATA_ROOT
repo_version=$VERSION
repo_commit=$COMMIT
admin_password_hash_rows=${AH:-0}
admin_profile_rows=${AP:-0}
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
[ "$MF_LINES" -ge 1 ] || die "manifest too small ($MF_LINES files)"
TOTAL=$(du -sb "$OUT" | cut -f1)
printf 'manifest_files=%s\ntotal_bytes=%s\n' "$MF_LINES" "$TOTAL" >> "$OUT/META.txt"
printf 'ok %s\n' "$(date -u +%FT%TZ)" > "$OUT/COMPLETE"
log "snapshot complete: $MF_LINES files, $TOTAL bytes, ${SECONDS}s -> $OUT"
