#!/usr/bin/env bash
# Unit and integration tests for scripts/install-preflight.sh and install.sh.
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
T=$(mktemp -d /tmp/urmail-preflight-test.XXXXXX)
T_PHYS=$(cd "$T" && pwd -P)
trap 'rm -rf "$T"' EXIT

PASS_COUNT=0
FAIL_COUNT=0

pass() {
    PASS_COUNT=$((PASS_COUNT + 1))
    printf 'PASS: %s\n' "$1"
}

fail() {
    FAIL_COUNT=$((FAIL_COUNT + 1))
    printf 'FAIL: %s\n' "$1" >&2
}

# Run a bash snippet with install-preflight.sh sourced and optional mock PATH.
run_preflight_fn() {
    local mock_bin=$1
    shift
    PATH="$mock_bin:$PATH" bash -c "
        set -euo pipefail
        . '$ROOT/scripts/install-preflight.sh'
        $*
    "
}

expect_pass() {
    local name=$1 mock_bin=$2 cmd=$3
    local out="" rc=0
    out=$(run_preflight_fn "$mock_bin" "$cmd" 2>&1) || rc=$?
    if [ "$rc" -eq 0 ]; then
        pass "$name"
    else
        fail "$name (expected rc=0, got rc=$rc: $out)"
    fi
}

expect_fail() {
    local name=$1 mock_bin=$2 cmd=$3 expected_substr=${4:-}
    local out="" rc=0
    out=$(run_preflight_fn "$mock_bin" "$cmd" 2>&1) || rc=$?
    if [ "$rc" -eq 0 ]; then
        fail "$name (expected non-zero exit, got rc=0: $out)"
        return
    fi
    if [ -n "$expected_substr" ] && ! printf '%s' "$out" | grep -qiF "$expected_substr"; then
        fail "$name (expected output containing '$expected_substr', got: $out)"
        return
    fi
    pass "$name"
}

MOCK_DEFAULT="$T_PHYS/mock-default"
mkdir -p "$MOCK_DEFAULT"

# ---- 1. FQDN & Email validation ------------------------------------------
expect_pass "valid FQDN and email" "$MOCK_DEFAULT" \
    'preflight_validate_identity "mail.example.com" "example.com" "admin@example.com"'

expect_pass "valid subdomain FQDN with hyphens/digits" "$MOCK_DEFAULT" \
    'preflight_validate_identity "mx-1.sub.example.co.uk" "sub.example.co.uk" "ops+mail@sub.example.co.uk"'

expect_fail "reject IPv4 literal in DOMAIN" "$MOCK_DEFAULT" \
    'preflight_validate_identity "1.2.3.4" "example.com" "admin@example.com"' "IP address literal"

expect_fail "reject IPv6 literal in DOMAIN" "$MOCK_DEFAULT" \
    'preflight_validate_identity "[2001:db8::1]" "example.com" "admin@example.com"' "IPv6"

expect_fail "reject localhost in DOMAIN" "$MOCK_DEFAULT" \
    'preflight_validate_identity "localhost" "example.com" "admin@example.com"' "reserved"

expect_fail "reject .local in DOMAIN" "$MOCK_DEFAULT" \
    'preflight_validate_identity "mail.local" "example.com" "admin@example.com"' "reserved"

expect_fail "reject .internal in PRIMARY_DOMAIN" "$MOCK_DEFAULT" \
    'preflight_validate_identity "mail.example.com" "corp.internal" "admin@example.com"' "reserved"

expect_fail "reject .invalid in DOMAIN" "$MOCK_DEFAULT" \
    'preflight_validate_identity "mail.invalid" "example.com" "admin@example.com"' "reserved"

expect_fail "reject single-label hostname" "$MOCK_DEFAULT" \
    'preflight_validate_identity "mailserver" "example.com" "admin@example.com"' "fully qualified"

expect_fail "reject invalid RFC-1123 label" "$MOCK_DEFAULT" \
    'preflight_validate_identity "-bad.example.com" "example.com" "admin@example.com"' "invalid RFC-1123"

expect_fail "reject invalid email syntax" "$MOCK_DEFAULT" \
    'preflight_validate_identity "mail.example.com" "example.com" "not-an-email"' "valid email"

expect_fail "reject email with .local domain" "$MOCK_DEFAULT" \
    'preflight_validate_identity "mail.example.com" "example.com" "admin@host.local"' "reserved"

# ---- 2. Public IPv4 validation -------------------------------------------
expect_pass "valid public IPv4" "$MOCK_DEFAULT" \
    'preflight_validate_public_ipv4 "203.0.114.10"'

expect_fail "reject empty public IPv4" "$MOCK_DEFAULT" \
    'preflight_validate_public_ipv4 ""' "empty"

expect_fail "reject loopback 127.0.0.1" "$MOCK_DEFAULT" \
    'preflight_validate_public_ipv4 "127.0.0.1"' "loopback"

expect_fail "reject RFC1918 10.0.0.1" "$MOCK_DEFAULT" \
    'preflight_validate_public_ipv4 "10.0.0.1"' "RFC1918"

expect_fail "reject RFC1918 172.16.0.1" "$MOCK_DEFAULT" \
    'preflight_validate_public_ipv4 "172.16.0.1"' "RFC1918"

expect_fail "reject RFC1918 192.168.1.1" "$MOCK_DEFAULT" \
    'preflight_validate_public_ipv4 "192.168.1.1"' "RFC1918"

expect_fail "reject CGNAT 100.64.0.1" "$MOCK_DEFAULT" \
    'preflight_validate_public_ipv4 "100.64.0.1"' "CGNAT"

expect_fail "reject link-local 169.254.1.1" "$MOCK_DEFAULT" \
    'preflight_validate_public_ipv4 "169.254.1.1"' "link-local"

expect_fail "reject multicast 224.0.0.1" "$MOCK_DEFAULT" \
    'preflight_validate_public_ipv4 "224.0.0.1"' "multicast"

expect_fail "reject reserved 240.0.0.1" "$MOCK_DEFAULT" \
    'preflight_validate_public_ipv4 "240.0.0.1"' "reserved"

expect_fail "reject IPv6 address" "$MOCK_DEFAULT" \
    'preflight_validate_public_ipv4 "2001:db8::1"' "not an IPv4"

# ---- 3. Data root safety -------------------------------------------------
SAFE_DIR="$T_PHYS/safe-data"
mkdir -p "$SAFE_DIR"
chmod 0750 "$SAFE_DIR"
expect_pass "valid existing data root (0750)" "$MOCK_DEFAULT" \
    "preflight_check_data_root '$SAFE_DIR'"

expect_pass "valid non-existent data root" "$MOCK_DEFAULT" \
    "preflight_check_data_root '$T_PHYS/new-data-root'"

for bad_dir in / /etc /usr /var /bin /sbin /lib /boot /root /home; do
    expect_fail "reject forbidden data root $bad_dir" "$MOCK_DEFAULT" \
        "preflight_check_data_root '$bad_dir'" "forbidden system directory"
done

ln -s "$SAFE_DIR" "$T_PHYS/symlink-data"
expect_fail "reject symlink data root" "$MOCK_DEFAULT" \
    "preflight_check_data_root '$T_PHYS/symlink-data'" "symlink"

mkdir -p "$T_PHYS/real-parent"
ln -s "$T_PHYS/real-parent" "$T_PHYS/symlink-parent"
expect_fail "reject symlink traversal in parent" "$MOCK_DEFAULT" \
    "preflight_check_data_root '$T_PHYS/symlink-parent/data'" "symlink"

WORLD_WRITABLE="$T_PHYS/world-writable"
mkdir -p "$WORLD_WRITABLE"
chmod 0777 "$WORLD_WRITABLE"
expect_fail "reject world-writable (0002) data root" "$MOCK_DEFAULT" \
    "preflight_check_data_root '$WORLD_WRITABLE'" "world-writable"

# ---- 4. Port checks ------------------------------------------------------
MOCK_PORTS_FREE="$T_PHYS/mock-ports-free"
mkdir -p "$MOCK_PORTS_FREE"
cat > "$MOCK_PORTS_FREE/ss" <<'EOF'
#!/bin/sh
cat <<'OUT'
State  Recv-Q Send-Q Local Address:Port  Peer Address:Port Process
LISTEN 0      128    0.0.0.0:22          0.0.0.0:*         users:(("sshd",pid=100,fd=3))
LISTEN 0      128    0.0.0.0:2525        0.0.0.0:*         users:(("custom",pid=101,fd=4))
OUT
EOF
chmod 0755 "$MOCK_PORTS_FREE/ss"
expect_pass "ports free (ignores 22 and 2525)" "$MOCK_PORTS_FREE" 'preflight_check_ports'

MOCK_PORTS_BUSY="$T_PHYS/mock-ports-busy"
mkdir -p "$MOCK_PORTS_BUSY"
cat > "$MOCK_PORTS_BUSY/ss" <<'EOF'
#!/bin/sh
cat <<'OUT'
State  Recv-Q Send-Q Local Address:Port  Peer Address:Port Process
LISTEN 0      128    0.0.0.0:25          0.0.0.0:*         users:(("postfix",pid=200,fd=5))
LISTEN 0      128    [::]:443            [::]:*            users:(("nginx",pid=201,fd=6))
OUT
EOF
chmod 0755 "$MOCK_PORTS_BUSY/ss"
expect_fail "ports busy identifies postfix on 25 and nginx on 443" "$MOCK_PORTS_BUSY" \
    'preflight_check_ports' "port 25 (process: postfix), port 443 (process: nginx)"

# ---- 5. Resource minimums ------------------------------------------------
MOCK_RES_OK="$T_PHYS/mock-res-ok"
mkdir -p "$MOCK_RES_OK"
cat > "$MOCK_RES_OK/df" <<'EOF'
#!/bin/sh
printf 'Filesystem 1M-blocks Used Available Capacity Mounted on\n/dev/sda1 10240 6144 4096 60%% /\n'
EOF
chmod 0755 "$MOCK_RES_OK/df"
expect_pass "resources ok (4096 MiB disk, 512+512 MiB RAM+swap)" "$MOCK_RES_OK" \
    "preflight_check_resources '$SAFE_DIR' 512 512"

expect_fail "reject insufficient RAM+swap (< 1024 MiB)" "$MOCK_RES_OK" \
    "preflight_check_resources '$SAFE_DIR' 512 511" "insufficient memory"

MOCK_RES_LOWDISK="$T_PHYS/mock-res-lowdisk"
mkdir -p "$MOCK_RES_LOWDISK"
cat > "$MOCK_RES_LOWDISK/df" <<'EOF'
#!/bin/sh
printf 'Filesystem 1M-blocks Used Available Capacity Mounted on\n/dev/sda1 4096 2049 2047 51%% /\n'
EOF
chmod 0755 "$MOCK_RES_LOWDISK/df"
expect_fail "reject insufficient disk (< 2048 MiB)" "$MOCK_RES_LOWDISK" \
    "preflight_check_resources '$SAFE_DIR' 1024 0" "insufficient disk space"

# ---- 6. Primary domain A record check ------------------------------------
MOCK_DNS_OK="$T_PHYS/mock-dns-ok"
mkdir -p "$MOCK_DNS_OK"
cat > "$MOCK_DNS_OK/dig" <<'EOF'
#!/bin/sh
echo "203.0.114.10"
EOF
chmod 0755 "$MOCK_DNS_OK/dig"
expect_pass "A record matches public IPv4" "$MOCK_DNS_OK" \
    'preflight_check_dns_a "mail.example.com" "203.0.114.10" 0 0 0'

MOCK_DNS_MISSING="$T_PHYS/mock-dns-missing"
mkdir -p "$MOCK_DNS_MISSING"
cat > "$MOCK_DNS_MISSING/dig" <<'EOF'
#!/bin/sh
exit 0
EOF
chmod 0755 "$MOCK_DNS_MISSING/dig"
expect_fail "reject missing A record" "$MOCK_DNS_MISSING" \
    'preflight_check_dns_a "mail.example.com" "203.0.114.10" 0 0 0' "disable any Cloudflare/CDN proxy"

MOCK_DNS_CF="$T_PHYS/mock-dns-cf"
mkdir -p "$MOCK_DNS_CF"
cat > "$MOCK_DNS_CF/dig" <<'EOF'
#!/bin/sh
echo "104.21.10.10"
EOF
chmod 0755 "$MOCK_DNS_CF/dig"
expect_fail "reject mismatched/proxied A record" "$MOCK_DNS_CF" \
    'preflight_check_dns_a "mail.example.com" "203.0.114.10" 0 0 0' "104.21.10.10"

# Polling after Cloudflare upsert: 1st call empty, 2nd call returns expected IP.
MOCK_DNS_POLL="$T_PHYS/mock-dns-poll"
mkdir -p "$MOCK_DNS_POLL"
POLL_STATE="$T_PHYS/dns-poll-count"
cat > "$MOCK_DNS_POLL/dig" <<EOF
#!/bin/sh
c=\$(cat "$POLL_STATE" 2>/dev/null || echo 0)
c=\$((c + 1))
echo "\$c" > "$POLL_STATE"
if [ "\$c" -ge 2 ]; then
    echo "203.0.114.10"
fi
EOF
chmod 0755 "$MOCK_DNS_POLL/dig"
expect_pass "A record polling succeeds after Cloudflare upsert" "$MOCK_DNS_POLL" \
    'URMAIL_PREFLIGHT_DNS_POLL_TIMEOUT=5 URMAIL_PREFLIGHT_DNS_POLL_INTERVAL=0 preflight_check_dns_a "mail.example.com" "203.0.114.10" 1 0 0'

expect_fail "reject --skip-dns-check without --dry-run" "$MOCK_DNS_MISSING" \
    'preflight_check_dns_a "mail.example.com" "203.0.114.10" 0 1 0' "only permitted with --dry-run"

expect_pass "allow --skip-dns-check with --dry-run" "$MOCK_DNS_MISSING" \
    'preflight_check_dns_a "mail.example.com" "203.0.114.10" 0 1 1'

expect_pass "allow URMAIL_INSTALL_SKIP_DNS_CHECK=1" "$MOCK_DNS_MISSING" \
    'URMAIL_INSTALL_SKIP_DNS_CHECK=1 preflight_check_dns_a "mail.example.com" "203.0.114.10" 0 0 0'

# ---- 7. Non-blocking advisory checks -------------------------------------
MOCK_ADV_WARN="$T_PHYS/mock-adv-warn"
mkdir -p "$MOCK_ADV_WARN"
cat > "$MOCK_ADV_WARN/dig" <<'EOF'
#!/bin/sh
case "$*" in
    *" AAAA"*) echo "2001:db8::1" ;;
    *) exit 0 ;;
esac
EOF
chmod 0755 "$MOCK_ADV_WARN/dig"

adv_out=""
adv_rc=0
adv_out=$(run_preflight_fn "$MOCK_ADV_WARN" 'preflight_advisory_dns_checks "mail.example.com" "example.com" "203.0.114.10"' 2>&1) || adv_rc=$?
if [ "$adv_rc" -eq 0 ] \
    && printf '%s' "$adv_out" | grep -q "no MX record" \
    && printf '%s' "$adv_out" | grep -q "no SPF TXT record" \
    && printf '%s' "$adv_out" | grep -q "no DMARC TXT record" \
    && printf '%s' "$adv_out" | grep -q "no PTR" \
    && printf '%s' "$adv_out" | grep -q "IPv6 AAAA record" \
    && printf '%s' "$adv_out" | grep -q "outbound TCP port 25"; then
    pass "advisory checks emit all warnings without aborting"
else
    fail "advisory checks missing expected warnings or aborted (rc=$adv_rc): $adv_out"
fi

# ---- 8. End-to-end install.sh --dry-run integration ----------------------
E2E_DIR="$T_PHYS/e2e"
E2E_BIN="$E2E_DIR/bin"
mkdir -p "$E2E_BIN"
cat > "$E2E_BIN/uname" <<'EOF'
#!/bin/sh
echo Linux
EOF
cat > "$E2E_BIN/docker" <<'EOF'
#!/bin/sh
case "$*" in
    *--format*Server.Version*) echo "27.0.0" ;;
    *compose*version*) echo "Docker Compose version v2.32.4" ;;
    *) exit 1 ;;
esac
EOF
cp "$MOCK_PORTS_FREE/ss" "$E2E_BIN/ss"
cp "$MOCK_RES_OK/df" "$E2E_BIN/df"
cp "$MOCK_DNS_OK/dig" "$E2E_BIN/dig"
chmod 0755 "$E2E_BIN/uname" "$E2E_BIN/docker"

MEMINFO_FIXTURE="$T_PHYS/meminfo"
printf 'MemTotal:        2097152 kB\nSwapTotal:             0 kB\n' > "$MEMINFO_FIXTURE"

e2e_out=""
e2e_rc=0
e2e_out=$(cd "$ROOT" && PATH="$E2E_BIN:$PATH" \
    URMAIL_PUBLIC_IPV4="203.0.114.10" \
    URMAIL_MEMINFO="$MEMINFO_FIXTURE" \
    bash "$ROOT/install.sh" \
    --data-root "$E2E_DIR/data" \
    --domain "mail.example.test" \
    --primary-domain "example.test" \
    --admin-email "admin@example.test" \
    --dry-run 2>&1) || e2e_rc=$?
if [ "$e2e_rc" -eq 0 ] && [ ! -e "$ROOT/.env" ]; then
    pass "install.sh --dry-run passes preflight and does not write .env"
else
    fail "install.sh --dry-run failed (rc=$e2e_rc): $e2e_out"
fi

e2e_bad_rc=0
e2e_bad_out=$(cd "$ROOT" && PATH="$E2E_BIN:$PATH" \
    URMAIL_PUBLIC_IPV4="203.0.114.10" \
    URMAIL_MEMINFO="$MEMINFO_FIXTURE" \
    bash "$ROOT/install.sh" \
    --data-root "$E2E_DIR/data" \
    --domain "1.2.3.4" \
    --primary-domain "example.test" \
    --admin-email "admin@example.test" \
    --dry-run 2>&1) || e2e_bad_rc=$?
if [ "$e2e_bad_rc" -ne 0 ] && printf '%s' "$e2e_bad_out" | grep -qi "IP address literal"; then
    pass "install.sh --dry-run aborts on invalid FQDN"
else
    fail "install.sh --dry-run should have aborted on IP literal domain (rc=$e2e_bad_rc): $e2e_bad_out"
fi

e2e_mismatch_rc=0
e2e_mismatch_out=$(cd "$ROOT" && PATH="$E2E_BIN:$PATH" \
    URMAIL_PUBLIC_IPV4="203.0.114.10" \
    URMAIL_MEMINFO="$MEMINFO_FIXTURE" \
    bash "$ROOT/install.sh" \
    --data-root "$E2E_DIR/data" \
    --domain "mail.example.test" \
    --primary-domain "example.test" \
    --admin-email "admin@other.example" \
    --dry-run 2>&1) || e2e_mismatch_rc=$?
if [ "$e2e_mismatch_rc" -ne 0 ] && printf '%s' "$e2e_mismatch_out" | grep -q "must be an address on the primary domain"; then
    pass "install.sh --dry-run rejects an admin email outside the primary domain"
else
    fail "install.sh --dry-run should reject admin email outside primary domain (rc=$e2e_mismatch_rc): $e2e_mismatch_out"
fi

echo "Summary: $PASS_COUNT passed, $FAIL_COUNT failed"
[ "$FAIL_COUNT" -eq 0 ]
