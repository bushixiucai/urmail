#!/usr/bin/env bash
# Mandatory security and readiness preflight checks for install.sh.
# Sourced by install.sh (and scripts/test-install-preflight.sh); callers may
# define log(), warn(), and die().

if ! declare -F log >/dev/null 2>&1; then
    log() { printf '[install] %s\n' "$*"; }
fi
if ! declare -F warn >/dev/null 2>&1; then
    warn() { printf '[install] WARNING: %s\n' "$*" >&2; }
fi
if ! declare -F die >/dev/null 2>&1; then
    die() { printf '[install] ABORT: %s\n' "$*" >&2; exit 4; }
fi

# Validate $DOMAIN, $PRIMARY_DOMAIN (RFC-1123 FQDNs) and $ADMIN_EMAIL.
preflight_validate_identity() {
    local domain=${1:-}
    local primary_domain=${2:-}
    local admin_email=${3:-}
    local err=""

    err=$(PREFLIGHT_DOMAIN="$domain" \
          PREFLIGHT_PRIMARY_DOMAIN="$primary_domain" \
          PREFLIGHT_ADMIN_EMAIL="$admin_email" \
          python3 - <<'PY' 2>&1
import ipaddress
import os
import re
import sys

LABEL_RE = re.compile(r"^[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?$")
LOCAL_RE = re.compile(r"^[A-Za-z0-9.!#$%&'*+/=?^_\x60{|}~-]+$")
RESERVED_SUFFIXES = (".local", ".internal", ".invalid", ".localhost")
RESERVED_EXACT = {"localhost", "local", "internal", "invalid"}

def validate_fqdn(raw: str, name: str) -> None:
    val = raw.strip()
    if not val:
        raise ValueError(f"{name} is required and must be a valid FQDN")
    if any(c.isspace() for c in val):
        raise ValueError(f"{name} '{raw}' must not contain whitespace")
    host = val[:-1] if val.endswith(".") else val
    if not host or len(host) > 253:
        raise ValueError(f"{name} '{raw}' exceeds valid FQDN length (1..253)")
    # Reject IP literals (IPv4 or IPv6, bracketed or bare).
    stripped = host.strip("[]")
    if ":" in stripped:
        raise ValueError(f"{name} '{raw}' must be an FQDN, not an IPv6 literal")
    try:
        ipaddress.ip_address(stripped)
        raise ValueError(f"{name} '{raw}' must be an FQDN, not an IP address literal")
    except ValueError as exc:
        if "must be an FQDN" in str(exc):
            raise
    lower = host.lower()
    if lower in RESERVED_EXACT or any(lower.endswith(sfx) for sfx in RESERVED_SUFFIXES):
        raise ValueError(f"{name} '{raw}' uses a reserved/non-routable domain (localhost/.local/.internal/.invalid)")
    labels = host.split(".")
    if len(labels) < 2:
        raise ValueError(f"{name} '{raw}' must be a fully qualified domain name (e.g. mail.example.com)")
    for label in labels:
        if not label or not LABEL_RE.match(label):
            raise ValueError(f"{name} '{raw}' has invalid RFC-1123 label '{label}'")
    tld = labels[-1]
    if tld.isdigit() or len(tld) < 2:
        raise ValueError(f"{name} '{raw}' has invalid TLD '{tld}'")

def validate_email(raw: str) -> None:
    val = raw.strip()
    if not val or val.count("@") != 1:
        raise ValueError(f"ADMIN_EMAIL '{raw}' must be a valid email address (local@domain)")
    local, dom = val.split("@", 1)
    if not local or len(local) > 64:
        raise ValueError(f"ADMIN_EMAIL '{raw}' has invalid local-part length")
    if local.startswith(".") or local.endswith(".") or ".." in local or not LOCAL_RE.match(local):
        raise ValueError(f"ADMIN_EMAIL '{raw}' has invalid email local-part '{local}'")
    validate_fqdn(dom, "ADMIN_EMAIL domain")
    return dom

def same_domain(a: str, b: str) -> bool:
    return a.strip().rstrip(".").lower() == b.strip().rstrip(".").lower()

try:
    validate_fqdn(os.environ["PREFLIGHT_DOMAIN"], "DOMAIN")
    validate_fqdn(os.environ["PREFLIGHT_PRIMARY_DOMAIN"], "PRIMARY_DOMAIN")
    email_domain = validate_email(os.environ["PREFLIGHT_ADMIN_EMAIL"])
    # Administrators sign in with their mailbox, so the address must live on the primary domain.
    if not same_domain(email_domain, os.environ["PREFLIGHT_PRIMARY_DOMAIN"]):
        raise ValueError(
            f"ADMIN_EMAIL '{os.environ['PREFLIGHT_ADMIN_EMAIL']}' must be an address on the primary domain "
            f"'{os.environ['PREFLIGHT_PRIMARY_DOMAIN']}' (the administrator is the mailbox account)"
        )
except ValueError as exc:
    print(exc, file=sys.stderr)
    sys.exit(1)
PY
    ) || die "invalid domain or email configuration: $err"
    log "preflight: FQDN ($domain, $primary_domain) and admin email ($admin_email) syntax valid"
}

# Validate $PUBLIC_IPV4 is present and a globally routable public IPv4 address.
preflight_validate_public_ipv4() {
    local ip=${1:-}
    local err=""

    err=$(PREFLIGHT_PUBLIC_IPV4="$ip" python3 - <<'PY' 2>&1
import ipaddress
import os
import sys

raw = os.environ.get("PREFLIGHT_PUBLIC_IPV4", "").strip()
if not raw:
    print("public IPv4 address is empty; set URMAIL_PUBLIC_IPV4 or ensure outbound HTTPS to ipify/ifconfig works", file=sys.stderr)
    sys.exit(1)

try:
    addr = ipaddress.ip_address(raw)
except ValueError:
    print(f"'{raw}' is not a valid IP address", file=sys.stderr)
    sys.exit(1)

if not isinstance(addr, ipaddress.IPv4Address):
    print(f"'{raw}' is not an IPv4 address (public IPv4 is required)", file=sys.stderr)
    sys.exit(1)

DISALLOWED = [
    (ipaddress.IPv4Network("0.0.0.0/8"), "unspecified/this-network (0.0.0.0/8)"),
    (ipaddress.IPv4Network("10.0.0.0/8"), "RFC1918 private (10.0.0.0/8)"),
    (ipaddress.IPv4Network("100.64.0.0/10"), "CGNAT shared address space (100.64.0.0/10)"),
    (ipaddress.IPv4Network("127.0.0.0/8"), "loopback (127.0.0.0/8)"),
    (ipaddress.IPv4Network("169.254.0.0/16"), "link-local (169.254.0.0/16)"),
    (ipaddress.IPv4Network("172.16.0.0/12"), "RFC1918 private (172.16.0.0/12)"),
    (ipaddress.IPv4Network("192.0.0.0/24"), "IETF protocol assignment (192.0.0.0/24)"),
    (ipaddress.IPv4Network("192.0.2.0/24"), "TEST-NET-1 documentation (192.0.2.0/24)"),
    (ipaddress.IPv4Network("192.168.0.0/16"), "RFC1918 private (192.168.0.0/16)"),
    (ipaddress.IPv4Network("198.18.0.0/15"), "benchmarking (198.18.0.0/15)"),
    (ipaddress.IPv4Network("198.51.100.0/24"), "TEST-NET-2 documentation (198.51.100.0/24)"),
    (ipaddress.IPv4Network("203.0.113.0/24"), "TEST-NET-3 documentation (203.0.113.0/24)"),
    (ipaddress.IPv4Network("224.0.0.0/4"), "multicast (224.0.0.0/4)"),
    (ipaddress.IPv4Network("240.0.0.0/4"), "reserved/broadcast (240.0.0.0/4)"),
]

for net, label in DISALLOWED:
    if addr in net:
        print(f"public IPv4 '{raw}' is not routable: {label}", file=sys.stderr)
        sys.exit(1)

if not addr.is_global:
    print(f"public IPv4 '{raw}' is not a global unicast address", file=sys.stderr)
    sys.exit(1)
PY
    ) || die "public IPv4 check failed: $err"
    log "preflight: public IPv4 $ip validated"
}

# Validate $DATA_ROOT is not a sensitive system path, has no symlink traversal,
# and is not world-writable if it already exists.
preflight_check_data_root() {
    local data_root=${1:-}
    local err=""

    err=$(PREFLIGHT_DATA_ROOT="$data_root" python3 - <<'PY' 2>&1
import os
import stat
import sys

raw = os.environ.get("PREFLIGHT_DATA_ROOT", "").strip()
if not raw or not raw.startswith("/"):
    print(f"DATA_ROOT '{raw}' must be an absolute path", file=sys.stderr)
    sys.exit(1)

normalized = os.path.normpath(raw)
FORBIDDEN = {
    "/", "/etc", "/usr", "/var", "/bin", "/sbin",
    "/lib", "/lib64", "/boot", "/root", "/home",
}
if normalized in FORBIDDEN:
    print(f"DATA_ROOT '{normalized}' is a forbidden system directory; choose a dedicated path such as /srv/urmail/data", file=sys.stderr)
    sys.exit(1)

# Check each path component from root down for symlinks (reject symlink traversal).
parts = normalized.strip("/").split("/")
cur = ""
for part in parts:
    cur = f"{cur}/{part}"
    if os.path.lexists(cur):
        st = os.lstat(cur)
        if stat.S_ISLNK(st.st_mode):
            print(f"DATA_ROOT '{normalized}' traverses symlink '{cur}'; use a real non-symlink path", file=sys.stderr)
            sys.exit(1)

# If the target already exists, verify it is a directory and not world-writable (0002).
if os.path.lexists(normalized):
    st = os.lstat(normalized)
    if not stat.S_ISDIR(st.st_mode):
        print(f"DATA_ROOT '{normalized}' exists and is not a directory", file=sys.stderr)
        sys.exit(1)
    mode = stat.S_IMODE(st.st_mode)
    if mode & 0o002:
        print(f"DATA_ROOT '{normalized}' has world-writable permissions (0{mode:03o}); run chmod o-w '{normalized}' or choose a safe directory", file=sys.stderr)
        sys.exit(1)
PY
    ) || die "DATA_ROOT safety check failed: $err"
    log "preflight: DATA_ROOT ($data_root) safety check passed"
}

# Check required host ports (25 80 443 465 587 993) are free; identify process if in use.
preflight_check_ports() {
    local required_ports="25 80 443 465 587 993"
    local conflicts=""
    local port_out=""

    if command -v ss >/dev/null 2>&1; then
        port_out=$(ss -tlnp 2>/dev/null || ss -tln 2>/dev/null || true)
    elif command -v netstat >/dev/null 2>&1; then
        port_out=$(netstat -tln 2>/dev/null || true)
    elif command -v python3 >/dev/null 2>&1; then
        local port desc
        for port in $required_ports; do
            if python3 -c 'import socket,sys; s=socket.socket(); rc=s.connect_ex(("127.0.0.1", int(sys.argv[1]))); s.close(); sys.exit(0 if rc==0 else 1)' "$port" 2>/dev/null; then
                desc="port $port"
                if [ -n "$conflicts" ]; then
                    conflicts="$conflicts, $desc"
                else
                    conflicts="$desc"
                fi
            fi
        done
        if [ -n "$conflicts" ]; then
            die "required ports already in use: $conflicts. Stop the conflicting service(s) (e.g. systemctl stop nginx apache2 caddy postfix dovecot) so ports 25/80/443/465/587/993 are free"
        fi
        log "ports 25/80/443/465/587/993 are free"
        return 0
    else
        warn "neither ss, netstat, nor python3 found; cannot verify host ports ($required_ports) are free"
        return 0
    fi

    local port line proc desc
    for port in $required_ports; do
        line=$(printf '%s\n' "$port_out" | awk -v p=":$port" '$4 ~ (p "$") {print; exit}')
        if [ -n "$line" ]; then
            proc=$(printf '%s\n' "$line" | sed -n 's/.*users:(("\([^"]*\)".*/\1/p')
            if [ -n "$proc" ]; then
                desc="port $port (process: $proc)"
            else
                desc="port $port"
            fi
            if [ -n "$conflicts" ]; then
                conflicts="$conflicts, $desc"
            else
                conflicts="$desc"
            fi
        fi
    done

    if [ -n "$conflicts" ]; then
        die "required ports already in use: $conflicts. Stop the conflicting service(s) (e.g. systemctl stop nginx apache2 caddy postfix dovecot) so ports 25/80/443/465/587/993 are free"
    fi
    log "ports 25/80/443/465/587/993 are free"
}

# Check minimum disk space (>= 2048 MiB on $DATA_ROOT filesystem) and RAM + swap (>= 1024 MiB).
preflight_check_resources() {
    local data_root=${1:-}
    local mem_mib=${2:-}
    local swap_mib=${3:-}
    local meminfo_file=${URMAIL_MEMINFO:-/proc/meminfo}

    if [ -z "$mem_mib" ]; then
        mem_mib=$(awk '/MemTotal:/ {printf "%d", $2/1024}' "$meminfo_file" 2>/dev/null || echo 0)
    fi
    if [ -z "$swap_mib" ]; then
        swap_mib=$(awk '/SwapTotal:/ {printf "%d", $2/1024}' "$meminfo_file" 2>/dev/null || echo 0)
    fi

    local total_mem_mib=$(( ${mem_mib:-0} + ${swap_mib:-0} ))
    if [ "$total_mem_mib" -lt 1024 ]; then
        die "insufficient memory: ${mem_mib:-0} MiB RAM + ${swap_mib:-0} MiB swap = ${total_mem_mib} MiB (minimum 1024 MiB total RAM + swap required)"
    fi

    local probe="$data_root"
    while [ ! -e "$probe" ] && [ "$probe" != "/" ] && [ "$probe" != "." ]; do
        probe=$(dirname "$probe")
    done
    local avail_mib
    avail_mib=$(df -Pm "$probe" 2>/dev/null | awk 'NR==2 {print $4}' | tr -dc '0-9')
    if [ -z "$avail_mib" ]; then
        die "cannot determine free disk space for DATA_ROOT=$data_root (probe=$probe)"
    fi
    if [ "$avail_mib" -lt 2048 ]; then
        die "insufficient disk space on $probe (for DATA_ROOT=$data_root): ${avail_mib} MiB available (minimum 2048 MiB required)"
    fi

    log "preflight: resources ok (${avail_mib} MiB disk free, ${total_mem_mib} MiB RAM+swap)"
}

# Resolve A records for $1 using dig, getent, or python3.
preflight_lookup_a_records() {
    local domain=$1
    if command -v dig >/dev/null 2>&1; then
        dig +short +time=3 +tries=1 "$domain" A 2>/dev/null \
            | grep -E '^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$' || true
        return 0
    fi
    if command -v getent >/dev/null 2>&1; then
        getent ahostsv4 "$domain" 2>/dev/null | awk '{print $1}' | sort -u || true
        return 0
    fi
    python3 -c '
import socket, sys
try:
    infos = socket.getaddrinfo(sys.argv[1], None, socket.AF_INET)
    for addr in sorted({i[4][0] for i in infos}):
        print(addr)
except Exception:
    pass
' "$domain" 2>/dev/null || true
}

# Verify $DOMAIN A record resolves to $PUBLIC_IPV4 (polling up to 30s if Cloudflare upsert ran).
preflight_check_dns_a() {
    local domain=${1:-}
    local public_ipv4=${2:-}
    local cf_upserted=${3:-0}
    local skip_flag=${4:-0}
    local dry_run=${5:-0}

    if [ "${URMAIL_INSTALL_SKIP_DNS_CHECK:-0}" = 1 ]; then
        warn "skipping DNS A-record check (URMAIL_INSTALL_SKIP_DNS_CHECK=1)"
        return 0
    fi
    if [ "$skip_flag" = 1 ]; then
        if [ "$dry_run" = 1 ]; then
            warn "skipping DNS A-record check (--skip-dns-check with --dry-run)"
            return 0
        fi
        die "--skip-dns-check is only permitted with --dry-run (or URMAIL_INSTALL_SKIP_DNS_CHECK=1 for test harnesses)"
    fi

    local poll_timeout=${URMAIL_PREFLIGHT_DNS_POLL_TIMEOUT:-30}
    local poll_interval=${URMAIL_PREFLIGHT_DNS_POLL_INTERVAL:-2}
    local deadline=0
    if [ "$cf_upserted" = 1 ]; then
        deadline=$(( $(date +%s) + poll_timeout ))
    fi

    local resolved="" matched=0
    while :; do
        resolved=$(preflight_lookup_a_records "$domain")
        matched=0
        if [ -n "$resolved" ]; then
            while IFS= read -r ip; do
                if [ "$ip" = "$public_ipv4" ]; then
                    matched=1
                    break
                fi
            done <<< "$resolved"
        fi
        if [ "$matched" = 1 ]; then
            log "preflight: DNS A record $domain -> $public_ipv4 verified"
            return 0
        fi
        if [ "$cf_upserted" != 1 ] || [ "$(date +%s)" -ge "$deadline" ]; then
            break
        fi
        sleep "$poll_interval"
    done

    local resolved_fmt="none"
    if [ -n "$resolved" ]; then
        resolved_fmt=$(printf '%s\n' "$resolved" | tr '\n' ',' | sed 's/,$//')
    fi
    die "DNS A record for $domain resolves to '$resolved_fmt' (expected $public_ipv4). Point $domain A record directly to $public_ipv4 and disable any Cloudflare/CDN proxy (proxied=false)"
}

# Non-blocking advisory DNS and outbound port 25 checks (warn only).
preflight_advisory_dns_checks() {
    local domain=${1:-}
    local primary_domain=${2:-}
    local public_ipv4=${3:-}

    if command -v dig >/dev/null 2>&1; then
        local mx spf dmarc ptr aaaa
        mx=$(dig +short +time=3 +tries=1 "$primary_domain" MX 2>/dev/null | head -n 5 | awk '{printf "%s%s", (NR>1?"; ":""), $0}' || true)
        if [ -z "$mx" ]; then
            warn "advisory: no MX record found for $primary_domain (recommended: 10 $domain.)"
        elif ! printf '%s\n' "$mx" | grep -qiF "$domain"; then
            warn "advisory: MX record for $primary_domain ($mx) does not point to $domain"
        fi

        spf=$(dig +short +time=3 +tries=1 "$primary_domain" TXT 2>/dev/null | grep -i 'v=spf1' || true)
        if [ -z "$spf" ]; then
            warn "advisory: no SPF TXT record (v=spf1) found for $primary_domain (recommended: \"v=spf1 mx -all\")"
        fi

        dmarc=$(dig +short +time=3 +tries=1 "_dmarc.$primary_domain" TXT 2>/dev/null | grep -i 'v=DMARC1' || true)
        if [ -z "$dmarc" ]; then
            warn "advisory: no DMARC TXT record (v=DMARC1) found at _dmarc.$primary_domain (recommended: \"v=DMARC1; p=quarantine; rua=mailto:dmarc@$primary_domain\")"
        fi

        if [ -n "$public_ipv4" ]; then
            ptr=$(dig +short +time=3 +tries=1 -x "$public_ipv4" 2>/dev/null | head -n 1 | sed 's/\.$//' || true)
            if [ -z "$ptr" ]; then
                warn "advisory: no PTR (reverse DNS) record found for $public_ipv4 (recommended: $domain; configure with your VPS provider)"
            elif [ "$(printf '%s' "$ptr" | tr '[:upper:]' '[:lower:]')" != "$(printf '%s' "$domain" | tr '[:upper:]' '[:lower:]')" ]; then
                warn "advisory: PTR record for $public_ipv4 ($ptr) does not match $domain"
            fi
        fi

        aaaa=$(dig +short +time=3 +tries=1 "$domain" AAAA 2>/dev/null | grep -E ':' | head -n 3 | tr '\n' ',' | sed 's/,$//' || true)
        if [ -n "$aaaa" ]; then
            warn "advisory: IPv6 AAAA record found for $domain ($aaaa); ensure IPv6 connectivity and IPv6 PTR are configured or remove AAAA if IPv4-only"
        fi
    else
        warn "advisory: dig not found; skipping MX/SPF/DMARC/PTR/AAAA advisory DNS checks"
    fi

    warn "advisory: outbound TCP port 25 is required to send mail; verify your VPS/cloud provider does not block outbound port 25"
    return 0
}
