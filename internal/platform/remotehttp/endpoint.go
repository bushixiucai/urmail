package remotehttp

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// 端点与白名单的校验错误。调用方只依赖 errors.Is，不向应用泄露内部细节。
var (
	ErrInvalidEndpoint = errors.New("remotehttp: invalid endpoint")
	ErrInvalidRule     = errors.New("remotehttp: invalid allowlist rule")
)

// DefaultPublicPorts 是公网目标默认允许的端口；其它端口需要管理员白名单规则显式列出。
var DefaultPublicPorts = []int{443, 8443}

// Endpoint 是规范化后的远程服务端点。
type Endpoint struct {
	// Host 是小写主机名或规范 IP 字面量（IPv6 不含方括号）。
	Host string
	Port int
	// BasePath 以 "/" 开头、不以 "/" 结尾（根路径为空串）。
	BasePath string
	// IPLiteral 为 true 表示 Host 是 IP 字面量。
	IPLiteral bool
}

var (
	labelPattern   = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	numericLabel   = regexp.MustCompile(`^(0[xX][0-9a-fA-F]*|[0-9]+)$`)
	basePathSegOK  = regexp.MustCompile(`^[A-Za-z0-9._~-]+$`)
	maxEndpointLen = 512
)

// ParseEndpoint 严格解析并规范化远程端点 URL。只接受：
//   - https 方案，无 userinfo / 查询 / 片段；
//   - ASCII 主机名（规范化为小写；IDN 须为 punycode），或规范形式的 IP 字面量；
//     十进制（2130706433）、八进制（0177.0.0.1）、十六进制（0x7f.1）、缩写（127.1）等写法一律拒绝，
//     因为 libc 解析器会把它们当作 IPv4 而 Go 的 IP 解析器不会，两者不一致正是 SSRF 绕过的来源；
//   - 无尾点、无百分号编码的主机、无反斜杠 / 控制字符；
//   - 路径段仅含 [A-Za-z0-9._~-]，不含 "." / ".."。
func ParseEndpoint(raw string) (Endpoint, error) {
	fail := func(format string, args ...any) (Endpoint, error) {
		return Endpoint{}, fmt.Errorf("%w: %s", ErrInvalidEndpoint, fmt.Sprintf(format, args...))
	}
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > maxEndpointLen {
		return fail("empty or too long")
	}
	for _, r := range raw {
		if r < 0x21 || r == 0x7f || r == '\\' || r > 0x7e {
			return fail("contains control, space, backslash or non-ASCII characters")
		}
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fail("not a valid URL")
	}
	if !strings.EqualFold(u.Scheme, "https") || u.Opaque != "" {
		return fail("only https is allowed")
	}
	if u.User != nil {
		return fail("userinfo is not allowed")
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(raw, "#") || strings.Contains(raw, "?") {
		return fail("query and fragment are not allowed")
	}
	if strings.Contains(u.Host, "%") {
		return fail("percent-encoded host is not allowed")
	}
	hostname := strings.ToLower(u.Hostname())
	if hostname == "" || strings.HasSuffix(hostname, ".") {
		return fail("host is empty or has a trailing dot")
	}
	port := 443
	if p := u.Port(); p != "" {
		n, convErr := strconv.Atoi(p)
		if convErr != nil || n < 1 || n > 65535 || strconv.Itoa(n) != p {
			return fail("invalid port")
		}
		port = n
	} else if strings.HasSuffix(u.Host, ":") {
		return fail("empty port")
	}

	ep := Endpoint{Port: port}
	if strings.HasPrefix(u.Host, "[") {
		addr, perr := netip.ParseAddr(hostname)
		if perr != nil || !addr.Is6() || addr.Is4In6() || addr.Zone() != "" || addr.String() != hostname {
			return fail("invalid IPv6 literal")
		}
		ep.Host, ep.IPLiteral = hostname, true
	} else if addr, perr := netip.ParseAddr(hostname); perr == nil {
		if !addr.Is4() || addr.String() != hostname {
			return fail("IP literal must be canonical dotted-decimal IPv4 or bracketed IPv6")
		}
		ep.Host, ep.IPLiteral = hostname, true
	} else {
		if err := validateHostname(hostname); err != nil {
			return fail("%v", err)
		}
		ep.Host = hostname
	}

	p := u.EscapedPath()
	if p != u.Path {
		return fail("percent-encoded path is not allowed")
	}
	p = strings.TrimRight(p, "/")
	if p != "" {
		for _, seg := range strings.Split(strings.TrimPrefix(p, "/"), "/") {
			if seg == "" || seg == "." || seg == ".." || !basePathSegOK.MatchString(seg) {
				return fail("invalid path segment")
			}
		}
	}
	ep.BasePath = p
	return ep, nil
}

func validateHostname(host string) error {
	if len(host) > 253 {
		return errors.New("host too long")
	}
	labels := strings.Split(host, ".")
	allNumeric := true
	for _, l := range labels {
		if !labelPattern.MatchString(l) {
			return errors.New("host has an invalid label")
		}
		if !numericLabel.MatchString(l) {
			allNumeric = false
		}
	}
	// 所有标签都是数字 / 0x 十六进制（且至多 4 段）会被 inet_aton 之类解析为 IPv4。
	// 最后一段为纯数字或 0x 形式同样可被某些解析器当作 IPv4 的最后一个组成部分。
	if allNumeric || numericLabel.MatchString(labels[len(labels)-1]) {
		return errors.New("host looks like a non-canonical IP address")
	}
	return nil
}

// HostPort 返回 host:port（IPv6 带方括号）。
func (e Endpoint) HostPort() string {
	h := e.Host
	if strings.Contains(h, ":") {
		h = "[" + h + "]"
	}
	return h + ":" + strconv.Itoa(e.Port)
}

// URL 返回规范化的基础 URL（不含尾部斜杠）。
func (e Endpoint) URL() string {
	return "https://" + e.HostPort() + e.BasePath
}

// Join 把 path（必须以 "/" 开头且无查询）拼接到基础 URL 之后。
func (e Endpoint) Join(path string) (string, error) {
	if !strings.HasPrefix(path, "/") || strings.ContainsAny(path, "?#\\") || strings.Contains(path, "..") {
		return "", fmt.Errorf("%w: invalid request path", ErrInvalidEndpoint)
	}
	return e.URL() + path, nil
}
