package remotehttp

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// ErrBlocked 表示目标被 SSRF 策略拒绝。具体原因见 BlockedError.Reason。
var ErrBlocked = errors.New("remotehttp: destination blocked")

// BlockedError 描述一次拒绝。Reason 是稳定的短码（可写入审计 / 统计），不含目标地址。
type BlockedError struct {
	Reason string
}

// Error 实现 error。
func (e *BlockedError) Error() string { return "remotehttp: destination blocked: " + e.Reason }

// Is 让 errors.Is(err, ErrBlocked) 成立。
func (e *BlockedError) Is(target error) bool { return target == ErrBlocked }

// 拒绝原因短码。
const (
	ReasonAddressNever         = "address_never"
	ReasonAddressInternal      = "address_internal_not_allowlisted"
	ReasonCloudConsentRequired = "cloud_consent_required"
	ReasonPortNotAllowed       = "port_not_allowed"
	ReasonResolveFailed        = "resolve_failed"
	ReasonNoAddress            = "no_address"
)

// HostRule 放行一个主机名（小写）或规范 IP 字面量。命中时允许 public / private 类地址，
// 但不允许 special / never 类（回环、保留等必须用显式 CIDR）。
type HostRule struct {
	Host  string
	Ports []int
}

// CIDRRule 放行一个网段内的地址（never 类除外）。
type CIDRRule struct {
	Prefix netip.Prefix
	Ports  []int
}

// Policy 是某个应用的出站白名单快照。零值表示「只允许公网 + 默认端口」。
// DenyPublic 为 true 时拒绝所有公网 IP（用于未取得成员云端 Consent 时的本地限制）。
type Policy struct {
	Hosts      []HostRule
	CIDRs      []CIDRRule
	DenyPublic bool
}

var defaultRulePorts = []int{443}

func rulePorts(ports []int) []int {
	if len(ports) == 0 {
		return defaultRulePorts
	}
	return ports
}

// ParseHostRule 校验并规范化主机规则。
func ParseHostRule(host string, ports []int) (HostRule, error) {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		return HostRule{}, fmt.Errorf("%w: invalid host", ErrInvalidRule)
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		if addr.String() != host || addr.Zone() != "" {
			return HostRule{}, fmt.Errorf("%w: IP literal must be canonical", ErrInvalidRule)
		}
	} else if err := validateHostname(host); err != nil {
		return HostRule{}, fmt.Errorf("%w: %w", ErrInvalidRule, err)
	}
	ports, err := normalizePorts(ports)
	if err != nil {
		return HostRule{}, err
	}
	return HostRule{Host: host, Ports: ports}, nil
}

// ParseCIDRRule 校验并规范化网段规则。拒绝过宽的网段（IPv4 < /8、IPv6 < /16）以及完全落在 never 类的网段。
func ParseCIDRRule(cidr string, ports []int) (CIDRRule, error) {
	prefix, err := netip.ParsePrefix(strings.TrimSpace(cidr))
	if err != nil || prefix.Addr().Zone() != "" {
		return CIDRRule{}, fmt.Errorf("%w: invalid CIDR", ErrInvalidRule)
	}
	prefix = prefix.Masked()
	if prefix.Addr().Is4In6() {
		return CIDRRule{}, fmt.Errorf("%w: IPv4-mapped IPv6 prefixes are not allowed", ErrInvalidRule)
	}
	minBits := 16
	if prefix.Addr().Is4() {
		minBits = 8
	}
	if prefix.Bits() < minBits {
		return CIDRRule{}, fmt.Errorf("%w: prefix is too broad", ErrInvalidRule)
	}
	if ClassifyAddr(prefix.Addr()) == ClassNever {
		return CIDRRule{}, fmt.Errorf("%w: prefix is never routable for remote calls", ErrInvalidRule)
	}
	ports, err = normalizePorts(ports)
	if err != nil {
		return CIDRRule{}, err
	}
	return CIDRRule{Prefix: prefix, Ports: ports}, nil
}

func normalizePorts(ports []int) ([]int, error) {
	if len(ports) > 8 {
		return nil, fmt.Errorf("%w: too many ports", ErrInvalidRule)
	}
	out := make([]int, 0, len(ports))
	for _, p := range ports {
		if p < 1 || p > 65535 {
			return nil, fmt.Errorf("%w: invalid port %d", ErrInvalidRule, p)
		}
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	sort.Ints(out)
	return out, nil
}

// Evaluate 判定连接到 host（请求中的主机名或 IP 字面量）解析出的 addr:port 是否被允许。
func (p Policy) Evaluate(host string, addr netip.Addr, port int) error {
	host = strings.ToLower(host)
	switch ClassifyAddr(addr) {
	case ClassNever:
		return &BlockedError{Reason: ReasonAddressNever}
	case ClassPublic:
		if !slices.Contains(DefaultPublicPorts, port) && !p.ruleAllowsPort(host, addr, port) {
			return &BlockedError{Reason: ReasonPortNotAllowed}
		}
		if p.DenyPublic {
			return &BlockedError{Reason: ReasonCloudConsentRequired}
		}
		return nil
	case ClassPrivate:
		for _, r := range p.Hosts {
			if r.Host == host {
				if slices.Contains(rulePorts(r.Ports), port) {
					return nil
				}
				return &BlockedError{Reason: ReasonPortNotAllowed}
			}
		}
		fallthrough
	default: // ClassSpecial，以及未命中主机规则的 private
		portSeen := false
		for _, r := range p.CIDRs {
			if r.Prefix.Contains(addr) {
				if slices.Contains(rulePorts(r.Ports), port) {
					return nil
				}
				portSeen = true
			}
		}
		if portSeen {
			return &BlockedError{Reason: ReasonPortNotAllowed}
		}
		return &BlockedError{Reason: ReasonAddressInternal}
	}
}

func (p Policy) ruleAllowsPort(host string, addr netip.Addr, port int) bool {
	for _, r := range p.Hosts {
		if r.Host == host && slices.Contains(rulePorts(r.Ports), port) {
			return true
		}
	}
	for _, r := range p.CIDRs {
		if r.Prefix.Contains(addr) && slices.Contains(rulePorts(r.Ports), port) {
			return true
		}
	}
	return false
}

// Fingerprint 返回策略的稳定摘要，用作传输层缓存键：白名单一变，旧连接池即作废。
func (p Policy) Fingerprint() string {
	var parts []string
	for _, r := range p.Hosts {
		parts = append(parts, "h:"+r.Host+":"+joinInts(rulePorts(r.Ports)))
	}
	for _, r := range p.CIDRs {
		parts = append(parts, "c:"+r.Prefix.String()+":"+joinInts(rulePorts(r.Ports)))
	}
	if p.DenyPublic {
		parts = append(parts, "deny_public:1")
	}
	sort.Strings(parts)
	sum := sha256.Sum256([]byte(strings.Join(parts, "|")))
	return hex.EncodeToString(sum[:8])
}

func joinInts(v []int) string {
	s := make([]string, len(v))
	for i, n := range v {
		s[i] = strconv.Itoa(n)
	}
	return strings.Join(s, ",")
}
