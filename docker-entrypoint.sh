#!/bin/sh
# urMail compose skeleton entrypoint (Phase 2).
# Only the urmaild container manages shared secret/config state (QA review
# 2026-11-19): postfix/dovecot boot through this image untouched — they never
# create or modify the master key or the env file. That removes the race
# where a root-started postfix would leave a root-owned 0600 key/env that
# uid-5000 urmaild could not read.
#   - New installations use PostgreSQL. An existing current-schema SQLite
#     database can be served during migration, without initializing another.
set -eu

# Hold gate (QA final ③): writer containers must not start while a compose
# upgrade hold marker exists — a manual `compose start` cannot bypass the
# fence. urmaild deliberately sets URMAIL_HOLD_GUARD=0 (probe/readiness need
# it up during the hold). The marker lives in the (read-only) data root.
hold_guard="${URMAIL_HOLD_GUARD:-1}"
hold_file="${URMAIL_HOLD_FILE:-/srv/urmail/holds/upgrade.hold}"
if [ "$hold_guard" = "1" ] && [ -f "$hold_file" ]; then
    while [ -f "$hold_file" ]; do
        echo "[entrypoint] upgrade hold active ($hold_file); waiting"
        sleep 5
    done
    echo "[entrypoint] hold cleared; continuing"
fi

cmd="${1:-}"

# --------------------------------------------------------------------------
# Single-writer lease (P3-DW-01).  Exactly one urmaild may own a data root.
# The lease is an exclusive flock(2) on <DATA_ROOT>/.urmail-writer.lease; the
# kernel drops the lock when the holder dies, so a crashed writer is taken
# over on the next boot while a LIVE writer can never be preempted.  The lock
# fd stays open across `exec "$@"` and is released by the kernel on SIGTERM.
# Metadata (pid/boot_id/version/started_at/container) is written for the
# operator and for the install.sh/upgrade.sh pre-flight.
# --------------------------------------------------------------------------
acquire_writer_lease() {
    lease="${URMAIL_WRITER_LEASE:-/srv/urmail/data-root/.urmail-writer.lease}"
    boot_id=$(cat /proc/sys/kernel/random/boot_id 2>/dev/null || echo unknown)
    version="${URMAIL_VERSION:-unknown}"
    container="${URMAIL_WRITER_NAME:-$(cat /etc/hostname 2>/dev/null || echo unknown)}"
    mkdir -p "$(dirname "$lease")" 2>/dev/null || true
    # fd 9 is deliberately NOT close-on-exec: the lock must live as long as
    # the daemon does, and the kernel releases it when the process exits.
    if ! exec 9>>"$lease"; then
        echo "[lease] FATAL: cannot open lease $lease" >&2
        exit 73
    fi
    if ! flock -n 9; then
        holder=$(tr '\n' ' ' < "$lease" 2>/dev/null || true)
        echo "[lease] REFUSED: data root already has a live writer: ${holder:-metadata unreadable}" >&2
        echo "[lease] lease=$lease; refusing to start a second writer (fail-closed)" >&2
        exit 75
    fi
    # Explicit contract for the product binary (urmaild): it validates the
    # inherited descriptor instead of locking a second time.  fd 9 stays open
    # across exec, so the daemon owns the lock for its whole lifetime.
    export URMAIL_WRITER_LEASE_FD=9
    echo "[lease] exported URMAIL_WRITER_LEASE_FD=9 (fd open, lock held)"
    prev=$(cat "$lease" 2>/dev/null || true)
    prev_pid=$(printf '%s\n' "$prev" | sed -n 's/^pid=//p')
    prev_boot=$(printf '%s\n' "$prev" | sed -n 's/^boot_id=//p')
    if [ -n "$prev_pid" ]; then
        if [ "$prev_boot" != "$boot_id" ]; then
            echo "[lease] stale holder (boot_id ${prev_boot:-none} != $boot_id); taking over"
        elif ! kill -0 "$prev_pid" 2>/dev/null; then
            echo "[lease] stale holder (pid $prev_pid gone); taking over"
        else
            echo "[lease] previous holder pid $prev_pid not visible here; lock was free, taking over"
        fi
    fi
    : > "$lease"
    {
        printf 'pid=%s\n' "$$"
        printf 'boot_id=%s\n' "$boot_id"
        printf 'version=%s\n' "$version"
        printf 'started_at=%s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)"
        printf 'container=%s\n' "$container"
    } >&9
    echo "[lease] acquired $lease pid=$$ version=$version container=$container"
}

if [ "$cmd" = "urmaild" ] || [ "$cmd" = "serve" ]; then
    CONFIG_DIR="${URMAIL_CONFIG_DIR:-/srv/urmail/config}"
    export URMAIL_ENV_FILE="${URMAIL_ENV_FILE:-$CONFIG_DIR/urmail.env}"
    # Retain the single-writer fence before opening any database. The product
    # resolves the env file and process settings before key or database setup.
    acquire_writer_lease
    target=$(urmailctl config startup-database)
    case "$target" in
        postgres) export URMAIL_DB_ENGINE=postgres ;;
        *) echo "[entrypoint] unrecognized startup database" >&2; exit 1 ;;
    esac
    mkdir -p "$CONFIG_DIR"
    key="$CONFIG_DIR/master.key"

    if [ "$target" = postgres ] && [ ! -f "$key" ]; then
        # Exclusive + atomic create (QA final): build the key in a tmp file
        # (a killed download leaves only a harmless tmp), then mv -n — atomic
        # rename that never overwrites the winner of a concurrent race.
        tmp="$CONFIG_DIR/master.key.tmp.$$"
        umask 077
        head -c 32 /dev/urandom > "$tmp"
        mv -n "$tmp" "$key"
        umask 022
        if [ -f "$tmp" ]; then
            rm -f "$tmp"
            echo "[entrypoint] master key already present (lost exclusive create)"
        else
            echo "[entrypoint] generated master key at $key"
        fi
    fi
    # Owner self-heal runs on every boot (QA final): a key/env created by an
    # older root-run entrypoint must become readable/writable by uid 5000.
    if [ "$(id -u)" = "0" ]; then
        for f in "$key" "$CONFIG_DIR/urmail.env"; do
            if [ -f "$f" ] && [ "$(stat -c %u "$f")" = "0" ]; then
                chown 5000:5000 "$f"
                echo "[entrypoint] healed owner of $f (was root)"
            fi
        done
    fi
    if [ "$target" = postgres ] || [ -f "$key" ]; then
        export URMAIL_MASTER_KEY_PATH="${URMAIL_MASTER_KEY_PATH:-$key}"
    fi
    if [ ! -f "$URMAIL_ENV_FILE" ]; then
        : > "$URMAIL_ENV_FILE"
        chmod 600 "$URMAIL_ENV_FILE"
    fi
    if [ "$target" = postgres ] && [ "${URMAIL_AUTO_MIGRATE:-1}" = 1 ]; then
        echo "[entrypoint] applying pending PostgreSQL schema migrations"
        urmailctl migrate up
    fi
fi

stamp_signature() {
    s1=$(stat -c '%Y:%s' "$1" 2>/dev/null || echo none)
    s2=$(stat -c '%Y:%s' "$2" 2>/dev/null || echo none)
    printf '%s|%s\n' "$s1" "$s2"
}

watch_reload_stamps() {
    svc="$1"
    f1="$2"
    f2="$3"
    shift 3
    last=$(stamp_signature "$f1" "$f2")
    (
        while :; do
            sleep 0.5
            cur=$(stamp_signature "$f1" "$f2")
            if [ "$cur" != "$last" ]; then
                last="$cur"
                if "$@"; then
                    echo "[entrypoint] reloaded $svc after config/cert stamp update"
                else
                    echo "[entrypoint] $svc reload failed" >&2
                fi
            fi
        done
    ) &
}

ensure_postfix_chroot_etc() {
    mkdir -p /var/spool/postfix/etc
    chmod 0755 /var/spool/postfix/etc
    for f in resolv.conf hosts services nsswitch.conf localtime; do
        if [ -r "/etc/$f" ]; then
            cp -f "/etc/$f" "/var/spool/postfix/etc/$f" 2>/dev/null || true
            chmod 0644 "/var/spool/postfix/etc/$f" 2>/dev/null || true
        fi
    done
}

reload_postfix() {
    ensure_postfix_chroot_etc
    postfix -c /srv/urmail/config/postfix reload >/dev/null 2>&1 && return 0
    pidfile=/var/spool/postfix/pid/master.pid
    if [ -s "$pidfile" ]; then
        kill -HUP "$(cat "$pidfile")" 2>/dev/null && return 0
    fi
    return 1
}

ensure_mail_log() {
    log_dir="/var/log/urmail"
    log_file="$log_dir/mail.log"
    mkdir -p "$log_dir"
    chgrp urmail-mail "$log_dir" 2>/dev/null || true
    chmod 0750 "$log_dir"
    if [ -L "$log_file" ] || { [ -e "$log_file" ] && [ ! -f "$log_file" ]; }; then
        rm -f "$log_file"
    fi
    if [ ! -e "$log_file" ]; then
        : > "$log_file"
    fi
    chgrp urmail-mail "$log_file" 2>/dev/null || true
    chmod 0660 "$log_file"
}

if [ "$cmd" = "postfix" ] || [ "$cmd" = "dovecot" ]; then
    ensure_mail_log
fi
if [ "$cmd" = "postfix" ]; then
    ensure_postfix_chroot_etc
fi

if [ "${URMAIL_CONFIG_WATCH:-0}" = "1" ]; then
    if [ "$cmd" = "postfix" ]; then
        while [ ! -s /srv/urmail/config/postfix/main.cf ]; do
            echo "[entrypoint] waiting for rendered /srv/urmail/config/postfix/main.cf"
            sleep 1
            if [ "$hold_guard" = "1" ] && [ -f "$hold_file" ]; then
                while [ -f "$hold_file" ]; do
                    echo "[entrypoint] upgrade hold active ($hold_file); waiting"
                    sleep 5
                done
            fi
        done
        watch_reload_stamps postfix \
            /srv/urmail/config/postfix/.reload-stamp \
            /srv/urmail/config/postfix/.cert-reload-stamp \
            reload_postfix
    elif [ "$cmd" = "dovecot" ]; then
        while [ ! -s /srv/urmail/config/dovecot/dovecot.conf ]; do
            echo "[entrypoint] waiting for rendered /srv/urmail/config/dovecot/dovecot.conf"
            sleep 1
            if [ "$hold_guard" = "1" ] && [ -f "$hold_file" ]; then
                while [ -f "$hold_file" ]; do
                    echo "[entrypoint] upgrade hold active ($hold_file); waiting"
                    sleep 5
                done
            fi
        done
        watch_reload_stamps dovecot \
            /srv/urmail/config/dovecot/.reload-stamp \
            /srv/urmail/config/dovecot/.cert-reload-stamp \
            doveadm -c /srv/urmail/config/dovecot/dovecot.conf reload
    fi
fi

exec "$@"
