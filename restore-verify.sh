#!/usr/bin/env bash
# urMail snapshot restore + verification (PostgreSQL 16).
#
# Restores a backup.sh snapshot into a NEW EMPTY directory and verifies it:
#   1. MANIFEST.sha256 of the snapshot (per-file)
#   2. restored PostgreSQL 16 dump (`pg_restore` into an isolated verify DB):
#      TOC check, schema_migrations version, table count, public.users &
#      identity.admin_profiles row counts
#   3. DKIM key sha256 unchanged
#   4. Maildir: per-file sha256 of a random sample vs the restored files
#   5. one random message fetched by Message-ID over IMAPS and compared
# Fail-closed: any failed check exits non-zero.
#
# Usage:
#   ./restore-verify.sh --snapshot DIR --target DIR [--sample N]
#                       [--pg-url URL] [--pg-service NAME]
#
# Env (IMAPS check; missing credentials FAIL the run — a restore is never
# reported PASS without a real mail round-trip):
#   URMAIL_IMAP_HOST (127.0.0.1) URMAIL_IMAP_PORT (1993)
#   URMAIL_IMAP_USER URMAIL_IMAP_PASS
#   URMAIL_PG_SERVICE (pg) URMAIL_PG_USER (urmail_admin)
#   URMAIL_RESTORE_PG_URL (optional PostgreSQL admin URL for isolated DB)
set -euo pipefail

SNAP=""; TARGET=""; SAMPLE=5
PG_URL="${URMAIL_RESTORE_PG_URL:-}"
PG_SERVICE="${URMAIL_PG_SERVICE:-pg}"
PG_USER="${URMAIL_PG_USER:-urmail_admin}"
VERIFY_DB="urmail_restore_verify_$$"
CREATED_VERIFY_DB=0
fails=0

die()  { printf '[restore] FATAL: %s\n' "$*" >&2; exit 5; }
log()  { printf '[restore] %s\n' "$*"; }
ok()   { printf '[restore] PASS  %s\n' "$*"; }
bad()  { printf '[restore] FAIL  %s\n' "$*" >&2; fails=$((fails+1)); }
usage(){ sed -n '2,23p' "$0"; exit 0; }

while [ $# -gt 0 ]; do
    case "$1" in
        --snapshot)   SNAP=$2; shift 2 ;;
        --target)     TARGET=$2; shift 2 ;;
        --sample)     SAMPLE=$2; shift 2 ;;
        --pg-url)     PG_URL=$2; shift 2 ;;
        --pg-service) PG_SERVICE=$2; shift 2 ;;
        -h|--help)    usage ;;
        *) die "unknown argument: $1" ;;
    esac
done
[ -n "$SNAP" ] && [ -n "$TARGET" ] || usage
SNAP=$(realpath -m "$SNAP")
TARGET=$(realpath -m "$TARGET")
[ -d "$SNAP" ] || die "snapshot not found: $SNAP"
[ -f "$SNAP/MANIFEST.sha256" ] || die "snapshot has no MANIFEST.sha256"
[ -f "$SNAP/COMPLETE" ] || die "snapshot is not marked COMPLETE (unfinished/failed backup)"
[ -f "$SNAP/db/urmail.dump" ] || die "snapshot missing db/urmail.dump"
if [ -e "$TARGET" ] && [ -n "$(ls -A "$TARGET" 2>/dev/null)" ]; then
    die "target dir is not empty: $TARGET (restore requires a fresh directory)"
fi

meta() { sed -n "s/^$1=//p" "$SNAP/META.txt" | head -n1; }

pg_admin_exec() {
    if [ -n "$PG_URL" ] && command -v psql >/dev/null 2>&1; then
        psql "$PG_URL" -At -v ON_ERROR_STOP=1 -c "$1"
        return
    fi
    docker compose exec -T "$PG_SERVICE" psql -U "$PG_USER" -d postgres -At -v ON_ERROR_STOP=1 -c "$1"
}

pg_verify_query() {
    if [ -n "$PG_URL" ] && command -v psql >/dev/null 2>&1; then
        local db_url="${PG_URL%/*}/$VERIFY_DB"
        psql "$db_url" -At -v ON_ERROR_STOP=1 -c "$1"
        return
    fi
    docker compose exec -T "$PG_SERVICE" psql -U "$PG_USER" -d "$VERIFY_DB" -At -v ON_ERROR_STOP=1 -c "$1"
}

pg_restore_dump() {
    local dump="$TARGET/db/urmail.dump"
    if [ -n "$PG_URL" ] && command -v pg_restore >/dev/null 2>&1; then
        local db_url="${PG_URL%/*}/$VERIFY_DB"
        pg_restore --list "$dump" >/dev/null
        pg_restore --no-owner --no-privileges --exit-on-error -d "$db_url" "$dump"
        return
    fi
    docker compose exec -T "$PG_SERVICE" pg_restore --list < "$dump" >/dev/null
    docker compose exec -T "$PG_SERVICE" pg_restore -U "$PG_USER" -d "$VERIFY_DB" --no-owner --no-privileges --exit-on-error < "$dump"
}

cleanup_verify_db() {
    if [ "$CREATED_VERIFY_DB" -eq 1 ]; then
        pg_admin_exec "DROP DATABASE IF EXISTS \"$VERIFY_DB\";" >/dev/null 2>&1 || true
    fi
}
trap cleanup_verify_db EXIT

log "1/5 snapshot manifest"
if ( cd "$SNAP" && sha256sum -c --quiet MANIFEST.sha256 ); then
    ok "MANIFEST.sha256 verified ($(wc -l < "$SNAP/MANIFEST.sha256" | tr -d ' ') files)"
else
    bad "MANIFEST.sha256 mismatch in $SNAP"
fi

log "2/5 restore into fresh dir $TARGET"
mkdir -p "$TARGET"
for d in db mail config archive; do
    [ -d "$SNAP/$d" ] || continue
    mkdir -p "$TARGET/$d"
    cp -a "$SNAP/$d/." "$TARGET/$d/"
done

log "3/5 restored PostgreSQL 16 (isolated db $VERIFY_DB)"
if pg_admin_exec "CREATE DATABASE \"$VERIFY_DB\";" >/dev/null; then
    CREATED_VERIFY_DB=1
    if pg_restore_dump; then
        ok "pg_restore succeeded into $VERIFY_DB"
        MIG_VER=$(pg_verify_query "SELECT coalesce(max(version), 0) FROM public.schema_migrations;" | head -n1)
        TAB=$(pg_verify_query "SELECT count(*) FROM information_schema.tables WHERE table_schema NOT IN ('pg_catalog', 'information_schema');" | head -n1)
        PW=$(pg_verify_query "SELECT count(*) FROM public.users WHERE password_hash IS NOT NULL AND password_hash <> '';" | head -n1)
        AP=$(pg_verify_query "SELECT count(*) FROM identity.admin_profiles;" | head -n1)
        [ "$MIG_VER" = "$(meta pg_schema_version)" ] && ok "schema_version=$MIG_VER (matches snapshot)" || bad "schema_version=$MIG_VER != snapshot $(meta pg_schema_version)"
        [ "$TAB" = "$(meta pg_tables)" ] && ok "tables=$TAB (matches snapshot)" || bad "tables=$TAB != snapshot $(meta pg_tables)"
        [ "$PW" = "$(meta admin_password_hash_rows)" ] && ok "admin password hashes=$PW (matches snapshot)" || bad "admin password hash rows=$PW != snapshot $(meta admin_password_hash_rows)"
        [ "$AP" = "$(meta admin_profile_rows)" ] && ok "identity.admin_profiles=$AP (matches snapshot)" || bad "admin_profile_rows=$AP != snapshot $(meta admin_profile_rows)"

        DKIM_DB=$(pg_verify_query "SELECT dkim_private_key FROM public.domains WHERE dkim_private_key IS NOT NULL AND dkim_private_key <> '' ORDER BY id LIMIT 1;" 2>/dev/null || true)
        if [ -n "$DKIM_DB" ]; then
            DKIM_SHA=$(printf '%s\n' "$DKIM_DB" | sha256sum | cut -d' ' -f1)
            DKIM_SOURCE="db:domains.dkim_private_key"
        else
            DKIM_KEY=$(find "$TARGET/config/dkim" -name '*.key' 2>/dev/null | head -n1 || true)
            if [ -n "$DKIM_KEY" ]; then
                DKIM_SHA=$(sha256sum "$DKIM_KEY" | cut -d' ' -f1)
                DKIM_SOURCE=${DKIM_KEY#"$TARGET"/}
            else
                DKIM_SHA=""; DKIM_SOURCE="none"
            fi
        fi
        if [ -n "$DKIM_SHA" ] && [ "$DKIM_SHA" = "$(meta dkim_key_sha256)" ]; then
            ok "DKIM private key sha256 unchanged ($DKIM_SOURCE)"
        else
            bad "DKIM key missing or changed ($DKIM_SOURCE)"
        fi
    else
        bad "pg_restore failed for $TARGET/db/urmail.dump"
    fi
else
    bad "cannot create isolated verify database $VERIFY_DB"
fi

log "4/5 Maildir sample ($SAMPLE files)"
mapfile -t MSGS < <(find "$TARGET/mail" -type f \( -path '*/cur/*' -o -path '*/new/*' \) | sort)
if [ "${#MSGS[@]}" -eq 0 ]; then
    bad "no mail files in the restored tree"
else
    n=0; mism=0
    for f in $(printf '%s\n' "${MSGS[@]}" | shuf -n "$SAMPLE"); do
        rel="./${f#"$TARGET"/}"
        want=$(awk -v p="$rel" '$2 == p { print $1 }' "$SNAP/MANIFEST.sha256" | head -n1)
        got=$(sha256sum "$f" | cut -d' ' -f1)
        n=$((n+1))
        [ "$want" = "$got" ] || { mism=$((mism+1)); printf '[restore]   mismatch %s\n' "$rel"; }
    done
    [ "$mism" -eq 0 ] && ok "Maildir sample: $n/$n sha256 match" || bad "Maildir sample: $mism/$n mismatch"
fi

log "5/5 IMAPS round-trip (Message-ID)"
if [ -z "${URMAIL_IMAP_USER:-}" ] || [ -z "${URMAIL_IMAP_PASS:-}" ]; then
    bad "IMAPS check NOT_RUN: URMAIL_IMAP_USER/URMAIL_IMAP_PASS not set (cannot claim a mail round-trip)"
elif [ "${#MSGS[@]}" -eq 0 ]; then
    bad "IMAPS check NOT_RUN: no message to fetch"
else
    PICK=$(printf '%s\n' "${MSGS[@]}" | shuf -n1)
    if URMAIL_IMAP_HOST="${URMAIL_IMAP_HOST:-127.0.0.1}" URMAIL_IMAP_PORT="${URMAIL_IMAP_PORT:-1993}" \
       python3 - "$PICK" <<'PY'
import imaplib, os, re, ssl, sys
path = sys.argv[1]
raw = open(path, "rb").read()
m = re.search(rb"(?im)^Message-ID:\s*(<[^>]+>)", raw)
if not m:
    print("[restore]   file has no Message-ID header"); sys.exit(2)
mid = m.group(1).decode()
ctx = ssl._create_unverified_context()
c = imaplib.IMAP4_SSL(os.environ["URMAIL_IMAP_HOST"], int(os.environ["URMAIL_IMAP_PORT"]), ssl_context=ctx)
c.login(os.environ["URMAIL_IMAP_USER"], os.environ["URMAIL_IMAP_PASS"])
c.select("INBOX")
typ, data = c.search(None, "HEADER", "Message-ID", mid)
ids = data[0].split()
if not ids:
    print(f"[restore]   Message-ID {mid} not found over IMAPS"); sys.exit(3)
typ, data = c.fetch(ids[0], "(BODY.PEEK[])")
body = data[0][1]
c.logout()
norm = lambda b: b.replace(b"\r\n", b"\n").strip()
print(f"[restore]   fetched {mid} ({len(body)} bytes) from IMAPS")
print(f"[restore]   restored file {len(raw)} bytes")
sys.exit(0 if norm(body) == norm(raw) else 4)
PY
    then ok "IMAPS body matches the restored Maildir file"; else bad "IMAPS round-trip failed (exit $?)"; fi
fi

echo
if [ "$fails" -eq 0 ]; then
    printf '[restore] RESULT=PASS (target=%s)\n' "$TARGET"; exit 0
else
    printf '[restore] RESULT=FAIL failures=%s (target=%s)\n' "$fails" "$TARGET" >&2; exit 1
fi
