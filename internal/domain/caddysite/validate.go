// Package caddysite contains pure-domain validation rules for Caddy custom
// sites, routes, controlled directives, and Cloudflare proxy eligibility.
package caddysite

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"path"
	"regexp"
	"strings"

	"github.com/bushixiucai/urmail/internal/dnsprovider"
)

// SitesRoot is the read-only container mount point for custom static sites.
const SitesRoot = "/srv/urmail/sites"

var (
	siteKeyPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	fqdnPattern    = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)
)

// BlockedLoopbackPorts lists urMail internal service ports that must never be
// exposed through custom reverse_proxy rules.
var BlockedLoopbackPorts = map[string]struct{}{
	"25":    {},
	"143":   {},
	"465":   {},
	"587":   {},
	"993":   {},
	"3000":  {},
	"4190":  {},
	"5432":  {},
	"8080":  {},
	"8081":  {},
	"9090":  {},
	"9100":  {},
	"11334": {},
	"18082": {},
}

// SiteRoute models an ordered path override rule inside a custom site.
type SiteRoute struct {
	PathPattern string `json:"path_pattern"`
	StripPrefix bool   `json:"strip_prefix"`
	RouteType   string `json:"route_type"` // reverse_proxy | static | redirect
	Target      string `json:"target"`
}

// ValidateSiteKey checks that siteKey is a safe single-directory slug.
func ValidateSiteKey(key string) error {
	if !siteKeyPattern.MatchString(key) {
		return errors.New("CADDY_SITE_KEY_INVALID")
	}
	return nil
}

// NormalizeFQDN normalizes a domain name to lowercase without trailing dot.
func NormalizeFQDN(raw string) string {
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(raw), "."))
}

// ValidateFQDN checks basic DNS hostname syntax.
func ValidateFQDN(raw string) error {
	fqdn := NormalizeFQDN(raw)
	if len(fqdn) > 253 || !fqdnPattern.MatchString(fqdn) {
		return fmt.Errorf("CADDY_SITE_DOMAIN_INVALID: %s", raw)
	}
	return nil
}

// ValidateDomainAndAliases validates the primary domain and optional aliases against
// reserved panel/webmail/brand hostnames. It returns whether the primary domain
// matches a TransportOnly mail root domain (allowed, auto-preserves MTA-STS/ACME).
func ValidateDomainAndAliases(
	domain string,
	aliases []string,
	reservedWebHosts []string,
	transportOnlyDomains []string,
) (isMailRoot bool, err error) {
	primary := NormalizeFQDN(domain)
	if err := ValidateFQDN(primary); err != nil {
		return false, err
	}

	reserved := make(map[string]struct{}, len(reservedWebHosts))
	for _, h := range reservedWebHosts {
		if nh := NormalizeFQDN(h); nh != "" {
			reserved[nh] = struct{}{}
		}
	}
	transport := make(map[string]struct{}, len(transportOnlyDomains))
	for _, d := range transportOnlyDomains {
		if nd := NormalizeFQDN(d); nd != "" {
			transport[nd] = struct{}{}
		}
	}

	if _, bad := reserved[primary]; bad {
		return false, errors.New("CADDY_SITE_DOMAIN_CONFLICTS_WITH_URMAIL")
	}
	_, isMailRoot = transport[primary]

	seen := map[string]struct{}{primary: {}}
	for _, rawAlias := range aliases {
		alias := NormalizeFQDN(rawAlias)
		if alias == "" {
			continue
		}
		if err := ValidateFQDN(alias); err != nil {
			return false, err
		}
		if _, dup := seen[alias]; dup {
			return false, errors.New("CADDY_SITE_ALIAS_DUPLICATE")
		}
		if _, bad := reserved[alias]; bad {
			return false, errors.New("CADDY_SITE_DOMAIN_CONFLICTS_WITH_URMAIL")
		}
		if _, isTransport := transport[alias]; isTransport {
			return false, errors.New("CADDY_SITE_ALIAS_CONFLICTS_WITH_MAIL_DOMAIN")
		}
		seen[alias] = struct{}{}
	}
	return isMailRoot, nil
}

// ValidateUpstreamURL validates a reverse_proxy upstream target, blocking unix
// sockets and urMail internal loopback ports.
func ValidateUpstreamURL(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return errors.New("CADDY_SITE_UPSTREAM_REQUIRED")
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "unix/") || strings.Contains(strings.ToLower(trimmed), "unix:") {
		return errors.New("CADDY_SITE_UPSTREAM_FORBIDDEN")
	}
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errors.New("CADDY_SITE_UPSTREAM_INVALID")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("CADDY_SITE_UPSTREAM_INVALID")
	}
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if port == "" {
		if u.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	if isLoopbackOrWildcardHost(host) {
		if _, blocked := BlockedLoopbackPorts[port]; blocked {
			return errors.New("CADDY_SITE_UPSTREAM_INTERNAL_PORT_FORBIDDEN")
		}
	}
	return nil
}

func isLoopbackOrWildcardHost(host string) bool {
	if host == "localhost" || host == "0.0.0.0" || host == "::" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsLoopback() || ip.IsUnspecified())
}

// ValidateRoute validates a per-site ordered path override rule.
func ValidateRoute(r SiteRoute, _ string) error {
	p := strings.TrimSpace(r.PathPattern)
	if !strings.HasPrefix(p, "/") || strings.ContainsAny(p, " \t\r\n{}") {
		return errors.New("CADDY_SITE_ROUTE_PATH_INVALID")
	}
	if strings.HasPrefix(strings.ToLower(p), "/.well-known") {
		return errors.New("CADDY_SITE_ROUTE_WELLKNOWN_RESERVED")
	}
	switch r.RouteType {
	case "reverse_proxy":
		return ValidateUpstreamURL(r.Target)
	case "static":
		rel := strings.TrimSpace(r.Target)
		if rel == "" || rel == "." {
			return nil
		}
		if strings.HasPrefix(rel, "/") || strings.Contains(rel, "..") || strings.ContainsAny(rel, "\\\r\n{}") {
			return errors.New("CADDY_SITE_ROUTE_STATIC_TARGET_INVALID")
		}
		cleaned := path.Clean(rel)
		if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
			return errors.New("CADDY_SITE_ROUTE_STATIC_TARGET_INVALID")
		}
		return nil
	case "redirect":
		target := strings.TrimSpace(r.Target)
		if target == "" || strings.ContainsAny(target, " \t\r\n{}") {
			return errors.New("CADDY_SITE_ROUTE_REDIRECT_INVALID")
		}
		if strings.HasPrefix(target, "/") {
			return nil
		}
		u, err := url.Parse(target)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return errors.New("CADDY_SITE_ROUTE_REDIRECT_INVALID")
		}
		return nil
	default:
		return errors.New("CADDY_SITE_ROUTE_TYPE_INVALID")
	}
}

// ValidateCustomDirectives enforces controlled in-block Caddyfile directive rules:
// - Balanced braces (cannot escape current site block)
// - No import, admin, log file output, or unix-socket fastcgi
// - No root escaping /srv/urmail/sites/<siteKey>
// - No reverse_proxy targeting blocked internal ports or unix/ sockets
func ValidateCustomDirectives(raw string, siteKey string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	if len(trimmed) > 16384 {
		return errors.New("CADDY_SITE_DIRECTIVES_TOO_LARGE")
	}

	depth := 0
	lines := strings.Split(trimmed, "\n")
	allowedSiteRoot := path.Join(SitesRoot, siteKey)

	for _, line := range lines {
		cleanLine := stripCaddyComment(line)
		if cleanLine == "" {
			continue
		}
		tokens := tokenizeCaddyLine(cleanLine)
		for _, tok := range tokens {
			switch tok {
			case "{":
				depth++
			case "}":
				depth--
				if depth < 0 {
					return errors.New("CADDY_SITE_DIRECTIVES_BRACE_ESCAPE")
				}
			}
		}
		if len(tokens) == 0 {
			continue
		}
		dir := strings.ToLower(tokens[0])
		switch dir {
		case "import", "admin":
			return errors.New("CADDY_SITE_DIRECTIVES_FORBIDDEN")
		case "log":
			return errors.New("CADDY_SITE_DIRECTIVES_FORBIDDEN")
		case "php_fastcgi":
			for _, arg := range tokens[1:] {
				if strings.HasPrefix(strings.ToLower(arg), "unix/") || strings.Contains(strings.ToLower(arg), "unix:") {
					return errors.New("CADDY_SITE_DIRECTIVES_FORBIDDEN")
				}
			}
		case "root":
			if err := validateDirectiveRoot(tokens[1:], allowedSiteRoot); err != nil {
				return err
			}
		case "reverse_proxy":
			if err := validateDirectiveReverseProxy(tokens[1:]); err != nil {
				return err
			}
		}
	}

	if depth != 0 {
		return errors.New("CADDY_SITE_DIRECTIVES_UNBALANCED_BRACES")
	}
	return nil
}

func validateDirectiveRoot(args []string, allowedSiteRoot string) error {
	for _, arg := range args {
		if arg == "{" || arg == "}" || strings.HasPrefix(arg, "@") || arg == "*" {
			continue
		}
		cleaned := path.Clean(arg)
		if cleaned != allowedSiteRoot && !strings.HasPrefix(cleaned, allowedSiteRoot+"/") {
			return errors.New("CADDY_SITE_DIRECTIVES_ROOT_OUT_OF_SCOPE")
		}
	}
	return nil
}

func validateDirectiveReverseProxy(args []string) error {
	for _, arg := range args {
		if arg == "{" || arg == "}" || strings.HasPrefix(arg, "@") {
			continue
		}
		lower := strings.ToLower(arg)
		if strings.HasPrefix(lower, "unix/") || strings.Contains(lower, "unix:") {
			return errors.New("CADDY_SITE_UPSTREAM_FORBIDDEN")
		}
		candidate := arg
		if !strings.Contains(candidate, "://") {
			candidate = "http://" + candidate
		}
		if u, err := url.Parse(candidate); err == nil && u.Host != "" {
			host := strings.ToLower(u.Hostname())
			port := u.Port()
			if port == "" {
				if u.Scheme == "https" {
					port = "443"
				} else {
					port = "80"
				}
			}
			if isLoopbackOrWildcardHost(host) {
				if _, blocked := BlockedLoopbackPorts[port]; blocked {
					return errors.New("CADDY_SITE_UPSTREAM_INTERNAL_PORT_FORBIDDEN")
				}
			}
		}
	}
	return nil
}

func stripCaddyComment(line string) string {
	inQuote := false
	escaped := false
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if escaped {
			escaped = false
			continue
		}
		if ch == '\\' && inQuote {
			escaped = true
			continue
		}
		if ch == '"' {
			inQuote = !inQuote
			continue
		}
		if ch == '#' && !inQuote {
			return strings.TrimSpace(line[:i])
		}
	}
	return strings.TrimSpace(line)
}

func tokenizeCaddyLine(line string) []string {
	var tokens []string
	var cur strings.Builder
	inQuote := false
	escaped := false
	flush := func() {
		if cur.Len() > 0 {
			tokens = append(tokens, cur.String())
			cur.Reset()
		}
	}
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if escaped {
			cur.WriteByte(ch)
			escaped = false
			continue
		}
		if ch == '\\' && inQuote {
			escaped = true
			continue
		}
		if ch == '"' {
			inQuote = !inQuote
			continue
		}
		if !inQuote && (ch == ' ' || ch == '\t' || ch == '\r') {
			flush()
			continue
		}
		if !inQuote && (ch == '{' || ch == '}') {
			flush()
			tokens = append(tokens, string(ch))
			continue
		}
		cur.WriteByte(ch)
	}
	flush()
	return tokens
}

// ValidateCloudflareProxyAllowed checks whether Cloudflare orange-cloud proxy may
// be enabled for a website domain. All mail-related hosts and MX targets are
// strictly prohibited from enabling proxy.
func ValidateCloudflareProxyAllowed(domain string, mailHosts []string, mxTargets []string) error {
	clean := NormalizeFQDN(domain)
	allMail := make([]string, 0, len(mailHosts)+len(mxTargets))
	allMail = append(allMail, mailHosts...)
	allMail = append(allMail, mxTargets...)
	if dnsprovider.IsMailRelatedHost(clean, allMail) {
		return errors.New("CADDY_SITE_MAIL_HOST_PROXY_FORBIDDEN")
	}
	return nil
}
