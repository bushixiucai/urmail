#!/usr/bin/env bash
# urMail turnkey Docker Compose installer.
# One-shot: prerequisites (Docker/Swap) -> optional Cloudflare DNS -> .env ->
# hardened data dirs & keys -> bootstrap TLS -> build & up -> setup -> ACME.
# Never prints secrets; --dry-run performs read-only checks and prints the plan.
#
# Usage: ./install.sh [--domain FQDN] [--primary-domain FQDN] [--app-name NAME]
#                     [--admin-email ADDR] [--admin-password SECRET]
#                     [--pg-password SECRET] [--pg-password-file FILE]
#                     [--data-root DIR] [--admin-ip-port PORT|auto|none]
#                     [--cloudflare-token TOKEN] [--with-observability|--no-observability]
#                     [--proxy URL] [--skip-acme] [--skip-dns-check] [--yes] [--dry-run]
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$SCRIPT_DIR"

DATA_ROOT=""
DOMAIN=""
PRIMARY_DOMAIN=""
APP_NAME=""
ADMIN_EMAIL=""
ADMIN_PASSWORD=""
ADMIN_PW_SOURCE="generated"
PG_PASSWORD=""
PG_PW_SOURCE="generated"
ADMIN_IP_PORT="auto"
CLOUDFLARE_TOKEN=""
OBSERVABILITY_MODE="auto" # auto | on | off
PROXY=""
SKIP_ACME=0
SKIP_DNS_CHECK=0
YES=0
DRY_RUN=0

log()  { printf '[install] %s\n' "$*"; }
warn() { printf '[install] WARNING: %s\n' "$*" >&2; }
die()  { printf '[install] ABORT: %s\n' "$*" >&2; exit 4; }

usage() { sed -n '2,13p' "$0"; exit 0; }

need_arg() { [ "$1" -ge 2 ] || die "option $2 requires an argument"; }

while [ $# -gt 0 ]; do
    case "$1" in
        --data-root)         need_arg $# "$1"; DATA_ROOT=$2; shift 2 ;;
        --domain)            need_arg $# "$1"; DOMAIN=$2; shift 2 ;;
        --primary-domain)    need_arg $# "$1"; PRIMARY_DOMAIN=$2; shift 2 ;;
        --app-name)          need_arg $# "$1"; APP_NAME=$2; shift 2 ;;
        --admin-email)       need_arg $# "$1"; ADMIN_EMAIL=$2; shift 2 ;;
        --admin-password)    need_arg $# "$1"; ADMIN_PASSWORD=$2; ADMIN_PW_SOURCE="flag"; shift 2 ;;
        --pg-password)       need_arg $# "$1"; PG_PASSWORD=$2; PG_PW_SOURCE="flag"; shift 2 ;;
        --pg-password-file)  need_arg $# "$1"; PG_PASSWORD=$(cat "$2"); PG_PW_SOURCE="file"; shift 2 ;;
        --admin-ip-port)     need_arg $# "$1"; ADMIN_IP_PORT=$2; shift 2 ;;
        --cloudflare-token)  need_arg $# "$1"; CLOUDFLARE_TOKEN=$2; shift 2 ;;
        --with-observability) OBSERVABILITY_MODE="on"; shift ;;
        --no-observability)  OBSERVABILITY_MODE="off"; shift ;;
        --proxy)             need_arg $# "$1"; PROXY=$2; shift 2 ;;
        --skip-acme)         SKIP_ACME=1; shift ;;
        --skip-dns-check)    SKIP_DNS_CHECK=1; shift ;;
        --yes|-y)            YES=1; shift ;;
        --dry-run)           DRY_RUN=1; shift ;;
        -h|--help)           usage ;;
        *) die "unknown argument: $1" ;;
    esac
done

run() {
    local desc=$1; shift
    if [ "$DRY_RUN" = 1 ]; then
        printf '[dry-run] would %s: %s\n' "$desc" "$*"
    else
        log "$desc"
        "$@"
    fi
}

[ "$(uname -s)" = "Linux" ] || die "Linux is required (got: $(uname -s))"
[ "$EUID" = 0 ] || [ "$DRY_RUN" = 1 ] || die "root is required (run with sudo or as root)"
command -v python3 >/dev/null 2>&1 || die "python3 is required"
command -v openssl >/dev/null 2>&1 || die "openssl is required"

# ---- 1. hardware / RAM / swap detection ----------------------------------
MEM_MIB=$(awk '/MemTotal:/ {printf "%d", $2/1024}' "${URMAIL_MEMINFO:-/proc/meminfo}" 2>/dev/null || echo 0)
SWAP_MIB=$(awk '/SwapTotal:/ {printf "%d", $2/1024}' "${URMAIL_MEMINFO:-/proc/meminfo}" 2>/dev/null || echo 0)
log "system memory: ${MEM_MIB} MiB RAM, ${SWAP_MIB} MiB swap"

if [ "$OBSERVABILITY_MODE" = "auto" ]; then
    if [ "${MEM_MIB:-0}" -lt 1024 ]; then
        OBSERVABILITY_MODE="off"
        log "observability auto-disabled (RAM ${MEM_MIB} MiB < 1024 MiB; override with --with-observability)"
    else
        OBSERVABILITY_MODE="on"
    fi
fi

# ---- 2. interactive prompts when TTY and not --yes -----------------------
DOMAIN=${DOMAIN:-${URMAIL_MYHOSTNAME:-}}
PRIMARY_DOMAIN=${PRIMARY_DOMAIN:-${URMAIL_PRIMARY_DOMAIN:-}}
APP_NAME=${APP_NAME:-${URMAIL_APP_NAME:-urMail}}
CLOUDFLARE_TOKEN=${CLOUDFLARE_TOKEN:-${URMAIL_CLOUDFLARE_TOKEN:-}}

if [ "$YES" != 1 ] && [ "$DRY_RUN" != 1 ] && [ -t 0 ]; then
    if [ -z "$DOMAIN" ]; then
        printf 'Mail server hostname (FQDN, e.g. mail.example.com): '
        read -r DOMAIN
    fi
    if [ -z "$PRIMARY_DOMAIN" ]; then
        printf 'Primary mail domain [%s]: ' "$DOMAIN"
        read -r PRIMARY_DOMAIN
        PRIMARY_DOMAIN=${PRIMARY_DOMAIN:-$DOMAIN}
    fi
    printf 'Application brand name [%s]: ' "$APP_NAME"
    read -r input_app_name
    APP_NAME=${input_app_name:-$APP_NAME}
    if [ -z "$ADMIN_EMAIL" ]; then
        printf 'Initial admin email [admin@%s]: ' "$PRIMARY_DOMAIN"
        read -r ADMIN_EMAIL
        ADMIN_EMAIL=${ADMIN_EMAIL:-admin@$PRIMARY_DOMAIN}
    fi
    if [ -z "$CLOUDFLARE_TOKEN" ]; then
        printf 'Cloudflare API token for DNS A record automation (optional, Enter to skip): '
        read -r -s CLOUDFLARE_TOKEN
        echo
    fi
fi

[ -n "$DOMAIN" ] || { [ "$DRY_RUN" = 1 ] && DOMAIN="mail.example.test"; } || die "--domain (or URMAIL_MYHOSTNAME) is required"
[ -n "$PRIMARY_DOMAIN" ] || PRIMARY_DOMAIN=$DOMAIN
[ -n "$ADMIN_EMAIL" ] || ADMIN_EMAIL="admin@$PRIMARY_DOMAIN"

root_helper="$SCRIPT_DIR/scripts/install-compose-root.py"
DATA_ROOT=$(python3 "$root_helper" resolve "$DATA_ROOT") || die "invalid installation data root"
export URMAIL_DATA_ROOT="$DATA_ROOT"

[ -f "$SCRIPT_DIR/scripts/install-preflight.sh" ] || die "scripts/install-preflight.sh missing"
# shellcheck source=scripts/install-preflight.sh
. "$SCRIPT_DIR/scripts/install-preflight.sh"
preflight_validate_identity "$DOMAIN" "$PRIMARY_DOMAIN" "$ADMIN_EMAIL"
preflight_check_data_root "$DATA_ROOT"

# ---- 3. auto swap + Docker/Compose installation --------------------------
if [ "${MEM_MIB:-0}" -lt 2048 ] && [ "${SWAP_MIB:-0}" -eq 0 ]; then
    avail_gb=$(df -BG --output=avail / 2>/dev/null | tail -n1 | tr -dc '0-9' || echo 0)
    swap_gb=0
    if [ "${avail_gb:-0}" -ge 8 ]; then
        swap_gb=4
    elif [ "${avail_gb:-0}" -ge 4 ]; then
        swap_gb=2
    elif [ "${avail_gb:-0}" -ge 2 ]; then
        swap_gb=1
    fi
    if [ "$swap_gb" -gt 0 ] && [ ! -e /swapfile ]; then
        if [ "$DRY_RUN" = 1 ]; then
            printf '[dry-run] would create %sG /swapfile and enable swap\n' "$swap_gb"
        else
            log "creating ${swap_gb}G swap at /swapfile (RAM ${MEM_MIB} MiB < 2048 MiB)"
            fallocate -l "${swap_gb}G" /swapfile || dd if=/dev/zero of=/swapfile bs=1M count=$((swap_gb * 1024)) status=none
            chmod 0600 /swapfile
            mkswap /swapfile >/dev/null
            swapon /swapfile
            grep -q '^/swapfile ' /etc/fstab || echo '/swapfile none swap sw 0 0' >> /etc/fstab
        fi
    fi
fi
if [ "${MEM_MIB:-0}" -lt 2048 ] && { [ "${swap_gb:-0}" -gt 0 ] || grep -q '^/' /proc/swaps 2>/dev/null; }; then
    swappiness=$(sysctl -n vm.swappiness 2>/dev/null || echo 60)
    if [ "${swappiness:-60}" -lt 10 ]; then
        if [ "$DRY_RUN" = 1 ]; then
            printf '[dry-run] would set vm.swappiness=60 (currently %s)\n' "$swappiness"
        else
            sysctl -w vm.swappiness=60 >/dev/null
            mkdir -p /etc/sysctl.d
            printf 'vm.swappiness = 60\n' > /etc/sysctl.d/99-urmail-swap.conf
            log "set vm.swappiness=60 (was ${swappiness})"
        fi
    fi
fi

docker_ok() {
    local major compose_ver minor_ok
    major=$(docker version --format '{{.Server.Version}}' 2>/dev/null | cut -d. -f1) || true
    [ "${major:-0}" -ge 24 ] 2>/dev/null || return 1
    compose_ver=$(docker compose version --short 2>/dev/null) || true
    minor_ok=$(printf '%s\n' "$compose_ver" | awk '{
        v=$1; sub(/^v/, "", v); n=split(v, a, ".");
        if (n >= 2 && (a[1] > 2 || (a[1] == 2 && a[2] >= 20))) print "yes"; else print "no"
    }') || true
    [ "$minor_ok" = "yes" ]
}

if ! docker_ok; then
    if [ "$DRY_RUN" = 1 ]; then
        printf '[dry-run] would install Docker >= 24 and docker compose v2.20+\n'
    else
        log "installing Docker and Compose v2..."
        if command -v apt-get >/dev/null 2>&1; then
            export DEBIAN_FRONTEND=noninteractive
            apt-get update -qq
            apt-get install -y -qq curl ca-certificates gnupg dnsutils >/dev/null
        fi
        if curl -fsSL https://get.docker.com | sh; then
            systemctl enable --now docker >/dev/null 2>&1 || service docker start >/dev/null 2>&1 || true
        else
            die "automatic Docker installation failed; install Docker >= 24 and Compose v2.20+ manually"
        fi
        docker_ok || die "Docker >= 24 and docker compose v2.20+ still not reachable after install"
    fi
fi
log "prerequisites: Docker and Compose v2 ready"
SWAP_MIB=$(awk '/SwapTotal:/ {printf "%d", $2/1024}' "${URMAIL_MEMINFO:-/proc/meminfo}" 2>/dev/null || echo "${SWAP_MIB:-0}")
preflight_check_resources "$DATA_ROOT" "$MEM_MIB" "$SWAP_MIB"

# ---- 4. port checks & random IP admin port -------------------------------
port_in_use() {
    local p=$1
    if command -v ss >/dev/null 2>&1; then
        ss -tln 2>/dev/null | awk '{print $4}' | grep -qE "(^|:)${p}\$"
        return $?
    fi
    if command -v netstat >/dev/null 2>&1; then
        netstat -tln 2>/dev/null | awk '{print $4}' | grep -qE "(^|:)${p}\$"
        return $?
    fi
    if command -v python3 >/dev/null 2>&1; then
        python3 -c 'import socket,sys; s=socket.socket(); rc=s.connect_ex(("127.0.0.1", int(sys.argv[1]))); s.close(); sys.exit(0 if rc==0 else 1)' "$p" 2>/dev/null
        return $?
    fi
    return 1
}

preflight_check_ports

if [ "$ADMIN_IP_PORT" = "none" ] || [ "$ADMIN_IP_PORT" = "0" ]; then
    ADMIN_IP_PORT=""
elif [ "$ADMIN_IP_PORT" = "auto" ]; then
    ADMIN_IP_PORT=$(python3 -c '
import random, socket
reserved = {3000, 5432, 8080, 9090, 9093, 9100, 12301}
for _ in range(128):
    p = random.randint(20000, 59999)
    if p in reserved:
        continue
    s = socket.socket()
    try:
        s.bind(("0.0.0.0", p))
        print(p)
        break
    except OSError:
        pass
    finally:
        s.close()
')
    [ -n "$ADMIN_IP_PORT" ] || die "failed to pick a free random IP admin port"
else
    case "$ADMIN_IP_PORT" in
        ''|*[!0-9]*) die "invalid --admin-ip-port: $ADMIN_IP_PORT" ;;
    esac
    if [ "$ADMIN_IP_PORT" -lt 1024 ] || [ "$ADMIN_IP_PORT" -gt 65535 ]; then
        die "--admin-ip-port must be in 1024..65535"
    fi
    if port_in_use "$ADMIN_IP_PORT"; then
        die "port $ADMIN_IP_PORT is already in use"
    fi
fi

# ---- 5. public IPv4 & optional Cloudflare DNS A record -------------------
PUBLIC_IPV4=${URMAIL_PUBLIC_IPV4:-}
if [ -z "$PUBLIC_IPV4" ]; then
    PUBLIC_IPV4=$(curl -4 -fsS -m 5 https://api.ipify.org 2>/dev/null || curl -4 -fsS -m 5 https://ifconfig.me 2>/dev/null || true)
fi
if [ -n "$PUBLIC_IPV4" ]; then
    log "detected public IPv4: $PUBLIC_IPV4"
fi
preflight_validate_public_ipv4 "$PUBLIC_IPV4"

CF_UPSERTED=0
if [ -n "$CLOUDFLARE_TOKEN" ] && [ -n "$PUBLIC_IPV4" ]; then
    if [ "$DRY_RUN" = 1 ]; then
        printf '[dry-run] would upsert Cloudflare DNS A record %s -> %s (proxied=false)\n' "$DOMAIN" "$PUBLIC_IPV4"
    else
        log "upserting Cloudflare DNS A record: $DOMAIN -> $PUBLIC_IPV4"
        CF_TOKEN="$CLOUDFLARE_TOKEN" CF_HOST="$DOMAIN" CF_IP="$PUBLIC_IPV4" python3 - <<'PY'
import json, os, sys, urllib.error, urllib.parse, urllib.request

token = os.environ["CF_TOKEN"]
host = os.environ["CF_HOST"].rstrip(".")
ip = os.environ["CF_IP"]
headers = {"Authorization": f"Bearer {token}", "Content-Type": "application/json"}

def cf_req(method, path, body=None):
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(f"https://api.cloudflare.com/client/v4{path}", data=data, headers=headers, method=method)
    with urllib.request.urlopen(req, timeout=15) as resp:
        payload = json.loads(resp.read().decode())
    if not payload.get("success"):
        raise RuntimeError(f"Cloudflare API error: {payload.get('errors')}")
    return payload["result"]

zones = cf_req("GET", "/zones?status=active&per_page=50")
matches = [z for z in zones if host == z["name"] or host.endswith("." + z["name"])]
if not matches:
    raise SystemExit(f"no active Cloudflare zone matches {host}")
zone = max(matches, key=lambda z: len(z["name"]))
existing = cf_req("GET", f"/zones/{zone['id']}/dns_records?type=A&name={urllib.parse.quote(host)}")
record_body = {"type": "A", "name": host, "content": ip, "ttl": 120, "proxied": False}
if existing:
    cf_req("PUT", f"/zones/{zone['id']}/dns_records/{existing[0]['id']}", record_body)
else:
    cf_req("POST", f"/zones/{zone['id']}/dns_records", record_body)
PY
        CF_UPSERTED=1
        # Mail routing records for the primary domain. Existing MX/SPF/DMARC are never
        # overwritten (they may be deliberate); missing ones are created. DKIM is published
        # after init by the DNS plan service once the domain's key exists. Non-fatal.
        log "ensuring Cloudflare MX/SPF/DMARC records for $PRIMARY_DOMAIN (missing ones only)"
        CF_TOKEN="$CLOUDFLARE_TOKEN" CF_PRIMARY="$PRIMARY_DOMAIN" CF_MX_HOST="$DOMAIN" python3 - <<'PY' || warn "could not ensure MX/SPF/DMARC via Cloudflare; configure them manually (see the summary below)"
import json, os, sys, urllib.parse, urllib.request

token = os.environ["CF_TOKEN"]
primary = os.environ["CF_PRIMARY"].rstrip(".").lower()
mx_host = os.environ["CF_MX_HOST"].rstrip(".").lower()
headers = {"Authorization": f"Bearer {token}", "Content-Type": "application/json"}

def cf_req(method, path, body=None):
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(f"https://api.cloudflare.com/client/v4{path}", data=data, headers=headers, method=method)
    with urllib.request.urlopen(req, timeout=15) as resp:
        payload = json.loads(resp.read().decode())
    if not payload.get("success"):
        raise RuntimeError(f"Cloudflare API error: {payload.get('errors')}")
    return payload["result"]

zones = cf_req("GET", "/zones?status=active&per_page=50")
matches = [z for z in zones if primary == z["name"] or primary.endswith("." + z["name"])]
if not matches:
    raise SystemExit(f"no active Cloudflare zone matches {primary}")
zone = max(matches, key=lambda z: len(z["name"]))
zid = zone["id"]

def existing(rtype, name):
    return cf_req("GET", f"/zones/{zid}/dns_records?type={rtype}&name={urllib.parse.quote(name)}")

def ensure(rtype, name, content, predicate, **extra):
    current = existing(rtype, name)
    if any(predicate(r) for r in current):
        print(f"{rtype} {name}: present, left unchanged")
        return
    if current and rtype == "MX":
        print(f"{rtype} {name}: other records exist, left unchanged")
        return
    cf_req("POST", f"/zones/{zid}/dns_records", {"type": rtype, "name": name, "content": content, "ttl": 300, **extra})
    print(f"{rtype} {name}: created")

ensure("MX", primary, mx_host, lambda r: True, priority=10)
ensure("TXT", primary, "v=spf1 mx -all", lambda r: "v=spf1" in r.get("content", "").lower())
ensure("TXT", f"_dmarc.{primary}", f"v=DMARC1; p=quarantine; rua=mailto:dmarc@{primary}", lambda r: "v=dmarc1" in r.get("content", "").lower())
PY
    fi
fi

preflight_check_dns_a "$DOMAIN" "$PUBLIC_IPV4" "$CF_UPSERTED" "$SKIP_DNS_CHECK" "$DRY_RUN"
preflight_advisory_dns_checks "$DOMAIN" "$PRIMARY_DOMAIN" "$PUBLIC_IPV4"

# ---- 6. write .env (never echoes secrets) --------------------------------
get_env_var() {
    local file=$1 key=$2
    [ -f "$file" ] || return 0
    ENV_FILE="$file" ENV_KEY="$key" python3 - <<'PY'
import os, re
from pathlib import Path

key = os.environ["ENV_KEY"]
pattern = re.compile(rf"^{re.escape(key)}=(.*)$")
for line in Path(os.environ["ENV_FILE"]).read_text().splitlines():
    m = pattern.match(line)
    if m:
        print(m.group(1))
        break
PY
}

set_env_var() {
    local file=$1 key=$2 val=$3
    ENV_FILE="$file" ENV_KEY="$key" ENV_VAL="$val" python3 - <<'PY'
import os, re
from pathlib import Path

path = Path(os.environ["ENV_FILE"])
key = os.environ["ENV_KEY"]
val = os.environ["ENV_VAL"]
lines = path.read_text().splitlines() if path.exists() else []
pattern = re.compile(rf"^(?:#\s*)?{re.escape(key)}=")
out = []
replaced = False
for line in lines:
    if not replaced and pattern.match(line):
        out.append(f"{key}={val}")
        replaced = True
    else:
        out.append(line)
if not replaced:
    out.append(f"{key}={val}")
path.write_text("\n".join(out) + "\n")
PY
}

ensure_env_secret() {
    local file=$1 key=$2 bytes=$3 existing=""
    existing=$(get_env_var "$file" "$key")
    if [ -z "$existing" ]; then
        set_env_var "$file" "$key" "$(openssl rand -hex "$bytes")"
    fi
}

ensure_env_default() {
    local file=$1 key=$2 default_val=$3 existing=""
    existing=$(get_env_var "$file" "$key")
    if [ -z "$existing" ]; then
        set_env_var "$file" "$key" "$default_val"
    fi
}

if [ "$DRY_RUN" = 1 ]; then
    printf '[dry-run] would write .env (domain=%s primary=%s app=%s data_root=%s ip_port=%s obs=%s)\n' \
        "$DOMAIN" "$PRIMARY_DOMAIN" "$APP_NAME" "$DATA_ROOT" "${ADMIN_IP_PORT:-disabled}" "$OBSERVABILITY_MODE"
else
    if [ ! -f .env ]; then
        [ -f .env.example ] || die ".env.example missing"
        cp .env.example .env
        chmod 0600 .env
    fi
    set_env_var .env URMAIL_DATA_ROOT "$DATA_ROOT"
    set_env_var .env URMAIL_APP_NAME "$APP_NAME"
    set_env_var .env URMAIL_MYHOSTNAME "$DOMAIN"
    set_env_var .env URMAIL_PRIMARY_DOMAIN "$PRIMARY_DOMAIN"
    set_env_var .env URMAIL_GRAFANA_HOSTNAME "$DOMAIN"
    set_env_var .env URMAIL_ADMIN_IP_PORT "$ADMIN_IP_PORT"
    ensure_env_default .env URMAIL_MAIL_USER vmail
    ensure_env_default .env URMAIL_MAIL_GROUP vmail
    [ -n "$PUBLIC_IPV4" ] && set_env_var .env URMAIL_PUBLIC_IPV4 "$PUBLIC_IPV4"
    if [ -n "$PG_PASSWORD" ]; then
        set_env_var .env URMAIL_PG_SUPERUSER_PASSWORD "$PG_PASSWORD"
    else
        ensure_env_secret .env URMAIL_PG_SUPERUSER_PASSWORD 24
    fi
    ensure_env_secret .env URMAIL_PG_APP_PASSWORD 24
    ensure_env_secret .env URMAIL_PG_PLATFORM_PASSWORD 24
    ensure_env_secret .env URMAIL_PG_MIGRATE_PASSWORD 24
    ensure_env_secret .env URMAIL_PG_DOVECOT_PASSWORD 24
    ensure_env_secret .env URMAIL_METRICS_TOKEN 24
    ensure_env_secret .env URMAIL_QUOTE_HMAC_KEY 32
    ensure_env_secret .env URMAIL_PRINCIPAL_SECRET 32
    ensure_env_secret .env URMAIL_API_KEY_PEPPER 32
    ensure_env_secret .env URMAIL_PLUGIN_INTERNAL_SECRET 32
    # Plugin-plane secret split (D10): control plane (urmaild <-> plugin-host)
    # and hook/route calls (core, milters, signer -> plugin-host).
    ensure_env_secret .env URMAIL_PLUGIN_HOST_CONTROL_SECRET 32
    ensure_env_secret .env URMAIL_PLUGIN_HOOK_SECRET 32
    if [ "$OBSERVABILITY_MODE" = "on" ]; then
        set_env_var .env COMPOSE_PROFILES "observability"
        ensure_env_secret .env URMAIL_GRAFANA_ADMIN_PASSWORD 16
    else
        set_env_var .env COMPOSE_PROFILES ""
    fi
    if [ -n "$CLOUDFLARE_TOKEN" ]; then
        set_env_var .env URMAIL_DNS_PROVIDER "cloudflare"
        set_env_var .env URMAIL_CLOUDFLARE_TOKEN "$CLOUDFLARE_TOKEN"
    fi
    if [ -n "$PROXY" ]; then
        set_env_var .env COMPOSE_BUILD_https_proxy "$PROXY"
        set_env_var .env COMPOSE_BUILD_http_proxy "$PROXY"
        set_env_var .env COMPOSE_BUILD_no_proxy "localhost,127.0.0.1,.local"
    fi
    chmod 0600 .env
    log ".env configured (chmod 0600)"
    python3 "$root_helper" persist "$DATA_ROOT" || die "cannot persist selected data root"
fi

# ---- 7. hardened directories, keys & bootstrap TLS -----------------------
if [ "$DRY_RUN" = 1 ]; then
    printf '[dry-run] would prepare directories, master.key, bootstrap SAN TLS cert, and seed Caddyfile under %s\n' "$DATA_ROOT"
else
    [ -d compose ] && chmod -R a+rX compose || true
    install -d -o 5000 -g 5000 -m 0750 "$DATA_ROOT"
    for d in db mail config holds archive cache/extmail agent-run \
             sieve caddy-admin caddy-data caddy-config dkim dkim/keys; do
        install -d -o 5000 -g 5000 -m 0750 "$DATA_ROOT/$d"
    done
    for d in config/run logs; do
        install -d -o 5000 -g 5001 -m 0750 "$DATA_ROOT/$d"
    done
    for d in backup maintenance; do
        install -d -o 0 -g 0 -m 0700 "$DATA_ROOT/$d"
    done
    for d in config/spool config/postfix config/dovecot config/dovecot-run sites logs/caddy; do
        install -d -o 0 -g 0 -m 0755 "$DATA_ROOT/$d"
    done
    for d in config/caddy certs certs/panel certs/mail certs/domains acme agent-state; do
        install -d -o 5000 -g 5000 -m 0755 "$DATA_ROOT/$d"
    done
    install -d -o 65534 -g 65534 -m 0750 "$DATA_ROOT/prometheus" "$DATA_ROOT/alertmanager"
    install -d -o 472 -g 472 -m 0750 "$DATA_ROOT/grafana"

    if [ ! -s "$DATA_ROOT/config/master.key" ]; then
        openssl rand -out "$DATA_ROOT/config/master.key" 32
        chown 5000:5000 "$DATA_ROOT/config/master.key"
        chmod 0600 "$DATA_ROOT/config/master.key"
        log "generated 32-byte master.key"
    fi

    panel_cert="$DATA_ROOT/certs/panel/fullchain.pem"
    panel_key="$DATA_ROOT/certs/panel/privkey.pem"
    mail_cert="$DATA_ROOT/certs/mail/${DOMAIN}.cert"
    mail_key="$DATA_ROOT/certs/mail/${DOMAIN}.key"
    if [ ! -s "$panel_cert" ] || [ ! -s "$panel_key" ]; then
        san="DNS:${DOMAIN}"
        [ -n "$PUBLIC_IPV4" ] && san="${san},IP:${PUBLIC_IPV4}"
        openssl req -x509 -newkey rsa:2048 -nodes -days 90 \
            -subj "/CN=${DOMAIN}" -addext "subjectAltName=${san}" \
            -keyout "$panel_key" -out "$panel_cert" >/dev/null 2>&1
        chown 5000:5000 "$panel_cert" "$panel_key"
        chmod 0644 "$panel_cert"
        chmod 0600 "$panel_key"
        log "generated bootstrap SAN certificate for ${DOMAIN}"
    fi
    if [ ! -s "$mail_cert" ] || [ ! -s "$mail_key" ]; then
        cp "$panel_cert" "$mail_cert"
        cp "$panel_key" "$mail_key"
        chown 5000:5000 "$mail_cert" "$mail_key"
        chmod 0644 "$mail_cert"
        chmod 0600 "$mail_key"
    fi

    if [ ! -s "$DATA_ROOT/config/caddy/Caddyfile" ] && [ -f compose/caddy/Caddyfile ]; then
        cp compose/caddy/Caddyfile "$DATA_ROOT/config/caddy/Caddyfile"
        chown 5000:5000 "$DATA_ROOT/config/caddy/Caddyfile"
        chmod 0644 "$DATA_ROOT/config/caddy/Caddyfile"
    fi

    [ -f scripts/writer-lease-preflight.sh ] || die "scripts/writer-lease-preflight.sh missing"
    # shellcheck source=scripts/writer-lease-preflight.sh
    . scripts/writer-lease-preflight.sh
    data_root_fs_preflight "$DATA_ROOT"
    lease_preflight "$DATA_ROOT/.urmail-writer.lease"
fi

# ---- 8. build, start & wait for health -----------------------------------
if [ "${MEM_MIB:-0}" -lt 1024 ]; then
    run "build urmaild and caddy images (low-RAM mode)" env \
        COMPOSE_BAKE=false \
        COMPOSE_BUILD_NODE_OPTIONS=--max-old-space-size=1024 \
        COMPOSE_BUILD_GOMAXPROCS=1 \
        docker compose build urmaild caddy
else
    run "build urmaild and caddy images" docker compose build urmaild caddy
fi
run "start compose stack" docker compose up -d

if [ "$DRY_RUN" = 1 ]; then
    printf '[dry-run] would bootstrap admin (%s) and primary domain (%s)\n' "$ADMIN_EMAIL" "$PRIMARY_DOMAIN"
    exit 0
fi

log "waiting for urmaild health (max 10m)"
deadline=$(( $(date +%s) + 600 ))
svc=""
while [ "$(date +%s)" -lt "$deadline" ]; do
    svc=$(docker compose ps --format '{{.Service}} {{.Status}}' 2>/dev/null | grep '^urmaild' || true)
    case $svc in *healthy*) break ;; esac
    sleep 5
done
case $svc in *healthy*) log "urmaild healthy" ;;
    *) die "urmaild did not become healthy in 10m; inspect: docker compose logs urmaild" ;;
esac
docker compose exec -T urmaild curl -fsS http://127.0.0.1:8080/api/v1/healthz >/dev/null

# ---- 9. bootstrap admin + primary domain + initial reconcile -------------
pw_file="$DATA_ROOT/config/.initial-admin-password"
if [ -z "$ADMIN_PASSWORD" ]; then
    ADMIN_PASSWORD=$(openssl rand -base64 18 | tr -dc 'A-Za-z0-9' | head -c 20)
fi

setup_status=0
setup_out=$(docker compose exec -T \
    -e URMAIL_INIT_PASSWORD="$ADMIN_PASSWORD" \
    -e URMAIL_CLOUDFLARE_TOKEN="$CLOUDFLARE_TOKEN" \
    urmaild urmailctl init \
    --domain "$PRIMARY_DOMAIN" \
    --email "$ADMIN_EMAIL" \
    --brand-name "$APP_NAME" 2>&1) || setup_status=$?

if [ "$setup_status" -eq 0 ]; then
    umask 077
    printf '%s\n' "$ADMIN_PASSWORD" > "$pw_file"
    chown 0:0 "$pw_file"
    chmod 0600 "$pw_file"
    log "admin, primary domain, and initial mailbox bootstrapped"
else
    case "$setup_out" in
        *"already initialized"*|*"already exists"*|*"already configured"*)
            if [ "$ADMIN_PW_SOURCE" = "flag" ] || [ ! -s "$pw_file" ]; then
                umask 077
                printf '%s\n' "$ADMIN_PASSWORD" > "$pw_file"
                chown 0:0 "$pw_file"
                chmod 0600 "$pw_file"
            fi
            log "initial setup already applied"
            ;;
        *) die "urmailctl init failed: $setup_out" ;;
    esac
fi

# Wait up to 60s for urmail-agent to report ready in manifest.json (initial reconcile)
manifest_ready=0
manifest_deadline=$(( $(date +%s) + 60 ))
while [ "$(date +%s)" -lt "$manifest_deadline" ]; do
    if [ -s "$DATA_ROOT/agent-state/manifest.json" ] && grep -q '"ready":true' "$DATA_ROOT/agent-state/manifest.json"; then
        manifest_ready=1
        sleep 2
        break
    fi
    sleep 2
done
if [ "$manifest_ready" != 1 ]; then
    warn "urmail-agent did not report ready in $DATA_ROOT/agent-state/manifest.json within 60s; check 'docker compose logs urmail-agent'"
fi

# ---- 10. optional ACME TLS certificate -----------------------------------
if [ "$SKIP_ACME" != 1 ] && [ -n "$PUBLIC_IPV4" ]; then
    resolved_ip=$(python3 -c '
import socket, sys
try:
    print(socket.gethostbyname(sys.argv[1]))
except Exception:
    pass
' "$DOMAIN" 2>/dev/null || true)
    if [ "$resolved_ip" = "$PUBLIC_IPV4" ]; then
        log "DNS $DOMAIN -> $PUBLIC_IPV4 verified; requesting ACME certificate..."
        if docker compose exec -T urmaild urmailctl cert issue "$DOMAIN"; then
            log "ACME certificate issued for $DOMAIN"
        else
            warn "ACME certificate issue failed; bootstrap self-signed cert remains active"
        fi
    else
        warn "DNS $DOMAIN resolves to '${resolved_ip:-none}' (expected $PUBLIC_IPV4); skipping ACME for now"
    fi
fi

# ---- 11. final summary ---------------------------------------------------
cat <<SUMMARY

========================================================================
${APP_NAME} installation complete!
========================================================================
  Domain Web UI : https://${DOMAIN}
$([ -n "$ADMIN_IP_PORT" ] && [ -n "$PUBLIC_IPV4" ] && printf '  Direct IP UI  : https://%s:%s\n' "$PUBLIC_IPV4" "$ADMIN_IP_PORT")
  Admin Email   : ${ADMIN_EMAIL}
  Admin Password: stored in ${pw_file} (chmod 0600)
  Observability : ${OBSERVABILITY_MODE}
  Data Root     : ${DATA_ROOT}

Required DNS records for ${PRIMARY_DOMAIN}:
  A     ${DOMAIN}.                -> ${PUBLIC_IPV4:-<server-public-ipv4>}
  MX    ${PRIMARY_DOMAIN}.        -> 10 ${DOMAIN}.
  SPF   ${PRIMARY_DOMAIN}.        -> "v=spf1 mx -all"
  DMARC _dmarc.${PRIMARY_DOMAIN}. -> "v=DMARC1; p=quarantine; rua=mailto:dmarc@${PRIMARY_DOMAIN}"
  DKIM  (copy TXT key from the Domains page in the Admin UI)
  PTR   ${PUBLIC_IPV4:-<server-public-ipv4>} -> ${DOMAIN} (configure with your VPS provider)
========================================================================
SUMMARY
