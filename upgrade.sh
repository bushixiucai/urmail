#!/usr/bin/env bash
# urMail compose upgrader skeleton (Phase 2, ARCH-PLAN §1.4, QA round 2).
#
# IMPORTANT: the compose-form upgrade chain must NOT be used on production
# until the compose form itself passes its Phase-3 acceptance (compose/README.md).
#
# Gate order (QA round 2 design):
#   clean tree -> tag -> fresh-backup pre-flight (one-off urmailctl container;
#   reuses the binary's own pre-flight, never reimplemented; a rejection
#   aborts BEFORE anything is touched) -> NATIVE compose fence (hold marker in
#   the data root + stop urmaild/postfix/dovecot, pg stays) -> checkout tag ->
#   compose build -> URMAIL_AUTO_MIGRATE=0 up -d -> controlled migrate
#   (one-off container) -> readiness probe -> readiness-record -> start
#   writers -> clear hold.
#
# Failure semantics (QA ruling):
#   - failure before `up -d`: old stack is intact -> writers restarted, hold
#     cleared (auto resume+release equivalent);
#   - failure after `up -d` (migrate/probe/record): fence/hold is KEPT (an
#     un-migrated new stack must not receive writers) and a rollback runbook
#     is printed into the evidence file; the script never auto-releases an
#     unverified new stack.
# Exit paths all funnel through finish_failure with a re-entry guard so ERR
# and EXIT cannot double-fire the release logic. Never prints secrets.
#
# Usage: ./upgrade.sh vX [--dry-run] [-h]
# -E (errtrace): the ERR trap must fire inside functions too — without it a
# `die` (return 4) or any other unhandled failure inside main() only reached
# the evidence EXIT trap (rc line), never finish_failure, so the pre-up
# restore / post-up rollback-runbook semantics were unreachable (D2).
set -Eeuo pipefail

V=""
DRY_RUN=0
WRITERS_STOPPED=""
CANONICAL_COMPOSE_WRITERS="urmaild postfix dovecot"
FENCED=0
RELEASED=0
HANDLED=0
PHASE=pre-up
HOLD=""
EVIDENCE=""
T0=0
PREV_TAG=""

log()  { printf '[upgrade] %s\n' "$*"; }
warn() { printf '[upgrade] WARNING: %s\n' "$*" >&2; }
die()  { printf '[upgrade] ABORT: %s\n' "$*" >&2; return 4; }
usage(){ sed -n '2,15p' "$0"; exit 0; }

# Idempotently ensure KEY in an env file has a non-empty value, generating a
# random hex secret when it is missing or empty (D10 plugin-secret split: a
# .env written by an older install lacks the dedicated plugin secrets). Never
# prints the value, never rotates an existing one, preserves file mode/owner.
ensure_env_secret_append() {
    local file=$1 key=$2 bytes=${3:-32} tmp
    [ -f "$file" ] || return 0
    if grep -Eq "^${key}=[^[:space:]]" "$file"; then
        return 0
    fi
    command -v openssl >/dev/null 2>&1 || { warn "openssl missing; cannot generate $key"; return 0; }
    tmp=$(mktemp "${TMPDIR:-/tmp}/env-secret.XXXXXX")
    # Drop an empty placeholder (KEY= / KEY=  ) so the key stays unique.
    { grep -Ev "^${key}=[[:space:]]*$" "$file" || true; } > "$tmp"
    printf '%s=%s\n' "$key" "$(openssl rand -hex "$bytes")" >> "$tmp"
    cat "$tmp" > "$file"
    rm -f "$tmp"
    log "generated missing $key in $file"
}

# E5 #4: validate --writers-stopped congruence against canonical Compose writers.
validate_writers_congruence() {
    local raw="${1:-}"
    [ -n "$raw" ] || return 0
    local norm
    norm=$(printf '%s' "$raw" | tr ',' ' ')
    local got_sorted want_sorted
    got_sorted=$(printf '%s\n' $norm | grep -v '^$' | sort -u | tr '\n' ' ')
    want_sorted=$(printf '%s\n' $CANONICAL_COMPOSE_WRITERS | sort -u | tr '\n' ' ')
    if [ "$got_sorted" != "$want_sorted" ]; then
        die "--writers-stopped ($got_sorted) must be congruent with canonical writer set ($want_sorted)"
    fi
}

main() {
    # Snapshot BEFORE parsing: `shift` empties "$@", and the TMPDIR re-exec
    # below must forward the original arguments.
    UPGRADE_ARGS=("$@")
    while [ $# -gt 0 ]; do
        case "$1" in
            --dry-run) DRY_RUN=1; shift ;;
            --writers-stopped) [ $# -ge 2 ] || die "--writers-stopped requires a value"; WRITERS_STOPPED="$2"; shift 2 ;;
            --writers-stopped=*) WRITERS_STOPPED="${1#--writers-stopped=}"; shift ;;
            -h|--help) usage ;;
            -*) die "unknown flag: $1" ;;
            *)  if [ -n "$V" ]; then die "unexpected argument: $1"; fi
                V=$1; shift ;;
        esac
    done
    [ -n "$V" ] || usage
    printf '%s' "$V" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+$' || die "version must look like vX.Y.Z (got: $V)"
    validate_writers_congruence "$WRITERS_STOPPED"

    # ---- 0. upgrade protocol gate (P1 return: PM c8185cfa; QA 1c891226) ----
    # The default compose-native protocol has NO v2 readiness/release path:
    # the in-container urmailctl rejects legacy v1 fences for readiness-record
    # AND release (cmd/urmailctl/upgrade.go: fenceV2, :303-307). Refusal must
    # sit at the EARLIEST side-effect-free point — BEFORE the TMPDIR
    # self-rewrite, the one-off pre-flight container (urmailctl upgrade fence
    # has SERVER-SIDE side effects on success: lock, write protection,
    # reload, persistent hold, writer stop; its || true swallows exits), the
    # native fence, and ANY write/service operation. The exit clears the
    # failure traps explicitly: nothing has been started or stopped, so there
    # is nothing to restore. Bypass requires the explicit rig switch
    # (URMAIL_ALLOW_RECORDLESS_RIG=1) — a test-isolation path, never
    # production authorization. A real v2 protocol path with approved
    # same-generation signed evidence is NOT implemented and is the
    # precondition for any default auto-complete (No-go until then).
    if [ "${URMAIL_ALLOW_RECORDLESS_RIG:-0}" != "1" ]; then
        trap - EXIT ERR INT TERM
        printf '[upgrade] ABORT: default compose upgrade refused at the earliest side-effect-free point — no v2 readiness/release protocol path is wired (in-container urmailctl rejects legacy v1 fences for readiness-record and release). Nothing has run: no pre-flight container, no fence, no hold, no writers stop/start, no writes. Missing runtime condition: an approved v2 readiness/release protocol path with same-generation signed evidence.\n' >&2
        exit 4
    fi

    # Self-rewrite guard (QA): `git checkout $V` rewrites this very script
    # while bash may still be reading it (undefined behaviour). Re-exec from
    # a private copy in TMPDIR before entering the gated section.
    if [ "${URMAIL_UPGRADE_EXECED:-}" != "1" ]; then
        exec_copy=$(mktemp "${TMPDIR:-/tmp}/upgrade-exec.XXXXXX")
        cp "$0" "$exec_copy"
        chmod 0700 "$exec_copy"
        export URMAIL_UPGRADE_EXECED=1
        exec bash "$exec_copy" "${UPGRADE_ARGS[@]}"
    fi

    [ "$EUID" = 0 ] || [ "$DRY_RUN" = 1 ] || die "root is required (container fence + docker need it)"
    git rev-parse --is-inside-work-tree >/dev/null 2>&1 || die "must run from the urMail checkout"
    [ -f compose.yaml ] || die "compose.yaml not found — run from the checkout root"

    # DATA_ROOT is assigned BEFORE the evidence block (QA C1 fix): the
    # evidence file and the hold marker both live under it, and the previous
    # order forward-referenced $DATA_ROOT under `set -u`, crashing every
    # invocation (dry-run included) before any evidence was written.
    DATA_ROOT="${URMAIL_DATA_ROOT:-data}"
    # The data root may not exist yet on a fresh clone (gitignored dirs are
    # not checked out); the evidence write must not crash on it (S1 finding).
    mkdir -p "$DATA_ROOT" || die "cannot create DATA_ROOT: $DATA_ROOT"
    # ---- 1. clean tree (plan §1.8) ----------------------------------------
    # Evidence on ALL exit paths (QA #28 fix 2): created before the clean-tree
    # gate so even pre-gate aborts leave a trace. It lands in the DATA ROOT
    # (persistent, operator-retrievable) — never in TMPDIR, which dies with
    # the invoking session. data/ is gitignored, so the evidence file never
    # trips the clean-tree gate below.
    EVIDENCE="$DATA_ROOT/upgrade-evidence-$V-$(date -u +%Y%m%dT%H%M%SZ).log"
    : > "$EVIDENCE"
    note() { printf '[upgrade] %s\n' "$*" | tee -a "$EVIDENCE" >&2; }
    trap 'rc=$?; printf "[upgrade] exit rc=%s\n" "$rc" >> "'"$EVIDENCE"'"; exit $rc' EXIT
    [ -z "$(git status --porcelain)" ] || die "work tree is dirty; commit or stash before upgrading"
    log "work tree clean at $(git rev-parse HEAD)"

    # ---- 2. tag resolvable (read-only) ------------------------------------
    if ! git rev-parse -q --verify "refs/tags/$V" >/dev/null; then
        if [ "$DRY_RUN" = 1 ]; then
            printf '[dry-run] would run: git fetch origin --tags (tag %s not local yet)\n' "$V"
        else
            git fetch origin --tags
        fi
    fi
    git rev-parse -q --verify "refs/tags/$V" >/dev/null || die "tag $V not found after fetch"
    tag_commit=$(git rev-parse "$V^{commit}")
    log "tag $V resolves to $tag_commit"
    PREV_TAG=$(git describe --tags --abbrev=0 HEAD 2>/dev/null || echo "<previous-tag>")

    docker version >/dev/null 2>&1 || die "docker not reachable"
    docker compose version >/dev/null 2>&1 || die "docker compose v2 not reachable"

    # E5 #12: unified protocol hold path under maintenance/ (shadow holds/ retired).
    HOLD="$DATA_ROOT/maintenance/upgrade.hold"

    if [ "$DRY_RUN" = 1 ]; then
        cat <<PLAN
[dry-run] plan (QA round-2 semantics):
  1. native compose fence: write hold marker $HOLD,
     docker compose stop urmaild postfix dovecot (pg stays up)
  2. fresh-backup pre-flight in a one-off urmaild container (binary's own
     gate; a rejection aborts before the migration)
  3. git checkout $V (HEAD == $tag_commit); docker compose build
  4. URMAIL_AUTO_MIGRATE=0 up -d; controlled migrate (one-off urmailctl)
  5. readiness probe (healthz inside urmaild, max 5m); readiness-record
  6. start writers (postfix/dovecot), clear hold
  failure before up -d : writers restarted, hold cleared (old stack keeps serving)
  failure after  up -d : fence/hold KEPT + rollback runbook printed into the
                         evidence file (never auto-release an unverified stack)
PLAN
        exit 0
    fi

    # ---- gated section -----------------------------------------------------
    # Evidence was already created BEFORE the clean-tree gate (QA #28) and the
    # EXIT trap is already bound to that file. The duplicate re-creation that
    # used to live here re-stamped a fresh timestamp mid-run, orphaning the
    # trap's evidence path; removed (QA C1 fix).

    # ---- 2a. single-writer lease pre-flight (P3-DW-01) ---------------------
    # Read-only and first: the live urmaild holds an exclusive flock on
    # <DATA_ROOT>/.urmail-writer.lease.  The holder is allowed only when it IS
    # this stack's urmaild (the one the fence below stops); any other holder
    # means a second stack owns the data root and the upgrade must not proceed.
    [ -f scripts/writer-lease-preflight.sh ] || die "scripts/writer-lease-preflight.sh missing from this checkout"
    # shellcheck source=scripts/writer-lease-preflight.sh
    . scripts/writer-lease-preflight.sh
    data_root_fs_preflight "$DATA_ROOT"
    lease_preflight "$DATA_ROOT/.urmail-writer.lease"

    # ---- 2b. fresh-backup pre-flight: one-off urmailctl container ----------
    # The binary runs its own gate first (step 0 of upgrade fence), before any
    # systemd touch — a one-off container therefore yields the verdict even
    # though the systemd parts of `fence` cannot work inside a container.
    note "fresh-backup pre-flight (one-off urmailctl container)"
    preflight_out=$(docker compose run --rm --no-deps --user 0:0 \
        -e URMAIL_ENV_FILE=/srv/urmail/config/urmail.env \
        -e URMAIL_MAINTENANCE_ROOT=/tmp/maint \
        --entrypoint /usr/local/bin/urmailctl urmaild \
        upgrade fence --reason "fresh-backup pre-flight check (compose native)" 2>&1) || true
    printf '%s\n' "$preflight_out" >>"$EVIDENCE"
    if printf '%s\n' "$preflight_out" | grep -q \
        "refusing to fence.*fresh-backup pre-flight"; then
        note "fresh-backup pre-flight REJECTED the upgrade; original text above; nothing was touched"
        die "fresh-backup pre-flight rejected (see evidence)"
    fi
    # C2 (QA/PM ruling): the four degraded paths of preflightFreshBackup
    # (config.Load / empty platform DSN / db open / read-newest failures) all
    # return nil and print `[preflight degraded: ...]`; letting that string
    # pass would void the gate on EVERY upgrade once the SQLite stack drops
    # the PG URL. Degraded output is therefore an explicit rejection; only a
    # real verdict (`newest complete successful run` / `not provisioned on
    # this installation`) may pass.
    if printf '%s\n' "$preflight_out" | grep -q "preflight degraded"; then
        note "fresh-backup pre-flight DEGRADED (platform DB unreachable); refusing (fail-closed, C2)"
        die "fresh-backup pre-flight degraded — no fresh-backup verdict; refusing (see evidence)"
    fi
    if ! printf '%s\n' "$preflight_out" | grep -qE \
        "newest complete successful run|not provisioned on this installation"; then
        note "pre-flight verdict unreadable (unexpected output above); aborting"
        die "pre-flight verdict unreadable"
    fi
    note "fresh-backup pre-flight passed"

    # ---- 3. native compose fence -------------------------------------------
    # (P1 return: the default-path protocol refusal now lives at section 0,
    # BEFORE the pre-flight container and this fence — pre-flight
    # `urmailctl upgrade fence` has server-side side effects and must never
    # run on the unsupported default topology. This section is reachable only
    # via the explicit rig switch.)
    T0=$(date +%s)
    mkdir -p "$(dirname "$HOLD")"
    printf 'compose upgrade %s (%s)\n' "$V" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" > "$HOLD"
    chmod 0644 "$HOLD"
    # FENCED=1 must be set BEFORE the stop loop (QA P2-1): if a stop fails
    # midway, the already-stopped urmaild must be restored by the failure
    # handler rather than left behind with no fence registration.
    FENCED=1
    # intentional word split: URMAIL_WRITERS is a space-separated service list
    # shellcheck disable=SC2086
    # Fence stop: absent writer services (smoke rigs) must not abort the
    # fence; a failed stop of a PRESENT writer still dies (fail-closed).
    fence_stop_ok=1
    for w in urmaild ${URMAIL_WRITERS:-postfix dovecot}; do
        # shellcheck disable=SC2086
        if [ -z "$(docker compose ps -aq "$w" 2>/dev/null)" ]; then
            echo "fence stop: $w has no container; skipped" >>"$EVIDENCE"
            continue
        fi
        docker compose stop "$w" >>"$EVIDENCE" 2>&1 || fence_stop_ok=0
    done
    [ "$fence_stop_ok" = "1" ] || die "aborting during fence stop; hold kept"
    note "native fence: hold written ($HOLD), writers stopped (pg kept)"

    # ---- 4. checkout the tag ------------------------------------------------
    git fetch origin --tags >>"$EVIDENCE" 2>&1 || note "git fetch failed; using local tags"
    git checkout "$V" >>"$EVIDENCE" 2>&1
    [ "$(git rev-parse HEAD)" = "$tag_commit" ] || die "HEAD $(git rev-parse HEAD) != tag $V ($tag_commit)"
    note "checked out $V ($tag_commit)"

    # Plugin-plane secret split (D10): older .env files only carry
    # URMAIL_PLUGIN_INTERNAL_SECRET. Generate the dedicated control-plane and
    # hook secrets once (idempotent). NOTE: recreate urmail-plugin-host,
    # urmail-signer and urmail-milter-inbound together with urmaild so every
    # holder picks up the same values.
    ensure_env_secret_append .env URMAIL_PLUGIN_HOST_CONTROL_SECRET 32
    ensure_env_secret_append .env URMAIL_PLUGIN_HOOK_SECRET 32

    # ---- 5. build + up (auto-migrate off on the release path) ---------------
    # Caddy render (§1.3, fail-closed): a configured renderer must succeed
    # BEFORE the new stack starts; a failure lands in evidence and the
    # failure handler keeps the fence / restores the old writers.
    if [ -n "${URMAIL_CADDY_RENDER_CMD:-}" ]; then
        note "rendering Caddyfile (URMAIL_CADDY_RENDER_CMD)"
        bash -c "$URMAIL_CADDY_RENDER_CMD" >>"$EVIDENCE" 2>&1
    fi
    docker compose build >>"$EVIDENCE" 2>&1
    # PHASE flips to post-up BEFORE up: once the new image's urmaild is being
    # started, failures must keep the fence (QA timing ruling).
    PHASE=post-up
    URMAIL_AUTO_MIGRATE=0 docker compose up -d --no-deps urmaild >>"$EVIDENCE" 2>&1
    note "new stack up (urmaild); failures from here keep the fence and print the rollback runbook"

    # ---- 6. controlled migration (one-off urmailctl) ------------------------
    docker compose run --rm --no-deps \
        --entrypoint /usr/local/bin/urmailctl urmaild migrate up >>"$EVIDENCE" 2>&1
    note "migrations applied under the fence"

    # ---- 7. readiness probe (healthz inside urmaild) ------------------------
    deadline=$(( $(date +%s) + 300 ))
    until docker compose exec -T urmaild curl -fsS http://127.0.0.1:8080/api/v1/healthz \
            | grep -q '"status":"ok"'; do
        if [ "$(date +%s)" -lt "$deadline" ]; then
            sleep 5
        else
            # QA (rig revival): a silent 5-minute probe death is undiagnosable
            # from the evidence alone (run 45981664331); capture the container
            # state before failing.
            { echo "--- readiness probe timeout diagnostics ---"
              docker compose logs --no-color urmaild | tail -60
              echo "--- last healthz response ---"
              docker compose exec -T urmaild curl -sS -m 5 http://127.0.0.1:8080/api/v1/healthz || true
            } >>"$EVIDENCE" 2>&1 || true
            die "readiness probe timed out (5m)"
        fi
    done
    note "readiness ok"

    # ---- 8. readiness-record + start writers + clear hold -------------------
    # P1 (QA): the maintenance root must be ROOT-owned for every urmailctl
    # one-off (AcquireLock validates uid==0 when euid==0). The previous
    # upgrade's chown-back to 5000 breaks the NEXT upgrade — normalize to
    # root before each one-off, hand back to 5000 after the one-offs.
    docker compose run --rm --no-deps --user 0:0 \
        --entrypoint /bin/chown urmaild -R 0:0 \
        /srv/urmail/data/maintenance >>"$EVIDENCE" 2>&1
    # P1 (PM ruling): readiness-record is fail-closed by default. The
    # compose-native fence does not produce the urmailctl v2 hold+receipt,
    # so the record step fails; only the explicit rig switch may skip it.
    if [ "${URMAIL_ALLOW_RECORDLESS_RIG:-0}" = "1" ]; then
        note "readiness-record: skipped (URMAIL_ALLOW_RECORDLESS_RIG=1, compose-native fence has no v2 receipt; healthz probe is the readiness evidence)"
    else
        docker compose run --rm --no-deps --user 0:0 \
            -e URMAIL_ENV_FILE=/srv/urmail/config/urmail.env \
            -e URMAIL_MAINTENANCE_ROOT=/srv/urmail/data/maintenance \
            --entrypoint /usr/local/bin/urmailctl urmaild upgrade readiness-record >>"$EVIDENCE" 2>&1
    fi
    # QA P2-1: hand the dir back to uid 5000 (backup-auto/usage-sync locks) —
    # the root one-off leaves root-owned files in the 5000-owned maintenance
    # dir; a single chown-back here covers the readiness-record receipt too
    # (the second duplicate chown was dead code, removed per QA P3).
    docker compose run --rm --no-deps --user 0:0 \
        --entrypoint /bin/chown urmaild -R 5000:5000 \
        /srv/urmail/data/maintenance >>"$EVIDENCE" 2>&1
    # Writers: fail-closed on the production path (QA/PM ruling). A service
    # missing from the compose project is only tolerated with the explicit
    # URMAIL_SMOKE_RIG=1 switch, and every skip is recorded in the evidence.
    writers_ok=1
    writers_absent=""
    for w in ${URMAIL_WRITERS:-postfix dovecot}; do
        # shellcheck disable=SC2086
        ids=$(docker compose ps -aq "$w" 2>/dev/null)
        if [ -z "$ids" ]; then
            if [ "${URMAIL_SMOKE_RIG:-0}" = "1" ]; then
                echo "writer $w absent from this rig; skipped (URMAIL_SMOKE_RIG=1)" >>"$EVIDENCE"
                writers_absent+=" $w"
                continue
            fi
            echo "writer $w has no container; refusing (production fail-closed)" >>"$EVIDENCE"
            writers_ok=0
            continue
        fi
        docker compose start "$w" >>"$EVIDENCE" 2>&1 || writers_ok=0
    done
    # The running-assertion set excludes writers skipped under URMAIL_SMOKE_RIG=1
    # (they have no container here); the rig mode passes when the whole list
    # resolved absent, recorded in the evidence. Production fail-closed
    # semantics are unchanged.
    for w in ${URMAIL_WRITERS:-postfix dovecot}; do
        # shellcheck disable=SC2086
        case " $writers_absent " in *" $w "*) continue ;; esac
        # b3: a bare `ps --status running` check races the writer process
        # exit — a crashing container reports running for a few hundred ms,
        # the check passes, and the hold is cleared on a dead stack (observed
        # E_injection_ready=yes with rc=0). Assert deterministically: the
        # service must stay running AND its containers' RestartCount must be
        # unchanged across a stability window — an instant crash under a
        # restart policy bumps RestartCount, and with restart: no the
        # container leaves the running set.
        restarts_before=$(docker compose ps -aq "$w" 2>/dev/null | xargs -r docker inspect --format '{{.RestartCount}}' 2>/dev/null | awk '{s+=$1} END {print s+0}')
        stable=0
        running=""
        restarts_now="$restarts_before"
        for _ in 1 2 3 4 5; do
            sleep 1
            running=$(docker compose ps --status running -q "$w" 2>/dev/null | grep -c . || true)
            restarts_now=$(docker compose ps -aq "$w" 2>/dev/null | xargs -r docker inspect --format '{{.RestartCount}}' 2>/dev/null | awk '{s+=$1} END {print s+0}')
            if [ "${running:-0}" -ge 1 ] && [ "$restarts_now" -eq "$restarts_before" ]; then
                stable=$((stable + 1))
            else
                stable=0
            fi
        done
        if [ "$stable" -lt 3 ]; then
            echo "writer $w not stably running after start (running=${running:-0} restarts $restarts_before->$restarts_now)" >>"$EVIDENCE"
            writers_ok=0
        fi
    done
    if [ -n "$(printf '%s' "$writers_absent" | tr -d ' ')" ]; then
        echo "rig mode: absent writers skipped:$writers_absent (URMAIL_SMOKE_RIG=1)" >>"$EVIDENCE"
    fi
    if [ "$writers_ok" != "1" ]; then
        die "writers failed to start; fence/hold kept (post-up)"
    fi
    # E5 #12: release via protocol command (no bare shadow rm -f on production path).
    if [ "${URMAIL_ALLOW_RECORDLESS_RIG:-0}" = "1" ]; then
        rm -f "$HOLD"
        note "rig mode: maintenance hold cleared under URMAIL_ALLOW_RECORDLESS_RIG=1"
    else
        docker compose run --rm --no-deps --user 0:0 \
            -e URMAIL_ENV_FILE=/srv/urmail/config/urmail.env \
            -e URMAIL_MAINTENANCE_ROOT=/srv/urmail/data/maintenance \
            --entrypoint /usr/local/bin/urmailctl urmaild upgrade release >>"$EVIDENCE" 2>&1
    fi
    RELEASED=1
    T1=$(date +%s)
    note "writers started, hold cleared; fence window $((T1 - T0))s"
    log "upgrade to $V complete; evidence: $EVIDENCE"
}

finish_failure() {
    local rc=${1:-$?}
    [ "$HANDLED" = 1 ] && return 0
    HANDLED=1
    trap - ERR EXIT INT TERM
    if [ "$FENCED" = 1 ] && [ "$RELEASED" = 0 ]; then
        if [ "$PHASE" = "pre-up" ]; then
            {
                echo "== pre-up failure (rc=$rc): old stack intact; restoring writers"
                # intentional word split: URMAIL_WRITERS is a service list
                # shellcheck disable=SC2086
                docker compose start urmaild ${URMAIL_WRITERS:-postfix dovecot} 2>&1 || true
                rm -f "${URMAIL_DATA_ROOT:-data}/maintenance/upgrade.hold" && echo "maintenance hold cleared (pre-up abort)"
                echo "old stack keeps serving; no data-plane change was made"
            } >>"$EVIDENCE" 2>&1
            note "pre-up failure: writers restored, hold cleared (old stack keeps serving); evidence: $EVIDENCE"
        else
            {
                echo "== post-up failure (rc=$rc): fence/hold KEPT by design (un-migrated new stack)"
                cat <<RUNBOOK
Rollback runbook (execute in a second maintenance window, hold stays in place):
  1. git checkout $PREV_TAG
  2. docker compose build
  3. docker compose up -d --no-deps urmaild   (migrations of the new stack may
     need manual assessment first: docker compose logs urmaild)
  4. confirm healthz ok, then start writers: docker compose start postfix dovecot
  5. clear the hold via protocol: urmailctl upgrade release (maintenance dir: ${URMAIL_DATA_ROOT:-data}/maintenance/upgrade.hold)
The script deliberately does NOT auto-release an unverified new stack.
RUNBOOK
            } >>"$EVIDENCE" 2>&1
            note "post-up failure: fence/hold KEPT; rollback runbook in $EVIDENCE"
        fi
    fi
    exit "$rc"
}
trap 'finish_failure $?' ERR
trap 'finish_failure 130' INT TERM
trap 'finish_failure $?' EXIT

main "$@"
