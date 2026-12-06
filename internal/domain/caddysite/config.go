package caddysite

import (
	"errors"
	"net/netip"
	"net/url"
	"path"
	"regexp"
	"strings"

	"golang.org/x/crypto/bcrypt"
)

var (
	basicAuthUserPattern = regexp.MustCompile(`^[a-zA-Z0-9._-]{1,64}$`)
	durationPattern      = regexp.MustCompile(`^[0-9]{1,4}(ms|s|m|h)$`)
	sizePattern          = regexp.MustCompile(`^[0-9]{1,5}(KB|MB|GB|kb|mb|gb)$`)
	headerNamePattern    = regexp.MustCompile(`^[A-Za-z0-9-]+$`)
	extPattern           = regexp.MustCompile(`^[a-z0-9]{1,12}$`)
)

// BasicAuthUser stores a single Basic Auth credential (password is write-only; PasswordHash is persisted).
type BasicAuthUser struct {
	Username     string `json:"username"`
	Password     string `json:"password,omitempty"`
	PasswordHash string `json:"password_hash,omitempty"`
}

// BasicAuthConfig controls HTTP Basic authentication on the whole site or specific paths.
type BasicAuthConfig struct {
	Enabled bool            `json:"enabled"`
	Realm   string          `json:"realm,omitempty"`
	Paths   []string        `json:"paths,omitempty"`
	Users   []BasicAuthUser `json:"users,omitempty"`
}

// IPACLConfig controls allow/deny client IP lists.
type IPACLConfig struct {
	Mode  string   `json:"mode"` // off | allow | deny
	CIDRs []string `json:"cidrs,omitempty"`
	Paths []string `json:"paths,omitempty"`
}

// HotlinkConfig restricts cross-site asset embedding via Referer.
type HotlinkConfig struct {
	Enabled           bool     `json:"enabled"`
	AllowEmptyReferer bool     `json:"allow_empty_referer"`
	AllowedDomains    []string `json:"allowed_domains,omitempty"`
	Extensions        []string `json:"extensions,omitempty"`
}

// SecurityConfig aggregates site-level access protection, headers, caching, and error pages.
type SecurityConfig struct {
	BlockSensitiveFiles   bool              `json:"block_sensitive_files"`
	SecurityHeadersPreset string            `json:"security_headers_preset"` // off | standard | strict
	StaticCachePreset     string            `json:"static_cache_preset"`     // off | standard | aggressive
	BasicAuth             BasicAuthConfig   `json:"basic_auth"`
	IPACL                 IPACLConfig       `json:"ip_acl"`
	Hotlink               HotlinkConfig     `json:"hotlink"`
	ErrorPages            map[string]string `json:"error_pages,omitempty"` // "404" | "502" | "503" -> "/404.html"
}

// ProxyConfig configures multi-upstream load balancing, health checks, timeouts, and body limits.
type ProxyConfig struct {
	Upstreams      []string `json:"upstreams,omitempty"`
	LBPolicy       string   `json:"lb_policy,omitempty"` // round_robin | least_conn | ip_hash | first
	HealthURI      string   `json:"health_uri,omitempty"`
	HealthInterval string   `json:"health_interval,omitempty"`
	HealthTimeout  string   `json:"health_timeout,omitempty"`
	WebSocket      bool     `json:"websocket"`
	DialTimeout    string   `json:"dial_timeout,omitempty"`
	ReadTimeout    string   `json:"read_timeout,omitempty"`
	WriteTimeout   string   `json:"write_timeout,omitempty"`
	MaxBodySize    string   `json:"max_body_size,omitempty"`
}

// WAFRuleGroups toggles OWASP CRS attack categories.
type WAFRuleGroups struct {
	SQLi     bool `json:"sqli"`
	XSS      bool `json:"xss"`
	LFI      bool `json:"lfi"`
	RCE      bool `json:"rce"`
	Scanner  bool `json:"scanner"`
	Protocol bool `json:"protocol"`
}

// RateLimitConfig controls per-IP request rate limiting.
type RateLimitConfig struct {
	Enabled       bool `json:"enabled"`
	Requests      int  `json:"requests"`
	WindowSeconds int  `json:"window_seconds"`
	Burst         int  `json:"burst"`
}

// WAFConfig configures Coraza OWASP WAF (with native fallback) and rate limiting.
type WAFConfig struct {
	Mode            string          `json:"mode"` // off | detection | blocking
	CRSEnabled      bool            `json:"crs_enabled"`
	RuleGroups      WAFRuleGroups   `json:"rule_groups"`
	ExcludedRuleIDs []int           `json:"excluded_rule_ids,omitempty"`
	RateLimit       RateLimitConfig `json:"rate_limit"`
}

// RedirectRule represents a visual HTTP redirect rule inside a site.
type RedirectRule struct {
	SourceHost string `json:"source_host,omitempty"`
	SourcePath string `json:"source_path"`
	TargetURL  string `json:"target_url"`
	Code       int    `json:"code"` // 301 | 302 | 307 | 308
	KeepPath   bool   `json:"keep_path"`
	Enabled    bool   `json:"enabled"`
}

// ValidateHeadersMap validates HTTP header name/value pairs against newline/Caddyfile injection.
func ValidateHeadersMap(headers map[string]string) error {
	for k, v := range headers {
		name := strings.TrimSpace(k)
		if !headerNamePattern.MatchString(name) || len(name) > 128 {
			return errors.New("CADDY_SITE_HEADER_INVALID")
		}
		if strings.ContainsAny(v, "\r\n{}\"") || len(v) > 2048 {
			return errors.New("CADDY_SITE_HEADER_INVALID")
		}
	}
	return nil
}

// ValidateAndNormalizeSecurityConfig validates security settings and hashes any new plaintext Basic Auth passwords.
func ValidateAndNormalizeSecurityConfig(cfg *SecurityConfig) error {
	if cfg == nil {
		return nil
	}
	switch cfg.SecurityHeadersPreset {
	case "", "off", "standard", "strict":
		if cfg.SecurityHeadersPreset == "" {
			cfg.SecurityHeadersPreset = "off"
		}
	default:
		return errors.New("CADDY_SITE_SECURITY_PRESET_INVALID")
	}
	switch cfg.StaticCachePreset {
	case "", "off", "standard", "aggressive":
		if cfg.StaticCachePreset == "" {
			cfg.StaticCachePreset = "off"
		}
	default:
		return errors.New("CADDY_SITE_CACHE_PRESET_INVALID")
	}

	if err := validateBasicAuth(&cfg.BasicAuth); err != nil {
		return err
	}
	if err := validateIPACL(&cfg.IPACL); err != nil {
		return err
	}
	if err := validateHotlink(&cfg.Hotlink); err != nil {
		return err
	}
	for code, target := range cfg.ErrorPages {
		switch code {
		case "404", "502", "503":
		default:
			return errors.New("CADDY_SITE_ERROR_PAGE_INVALID")
		}
		trimmed := strings.TrimSpace(target)
		if trimmed == "" {
			delete(cfg.ErrorPages, code)
			continue
		}
		if !strings.HasPrefix(trimmed, "/") || strings.Contains(trimmed, "..") || strings.ContainsAny(trimmed, " \t\r\n{}") {
			return errors.New("CADDY_SITE_ERROR_PAGE_INVALID")
		}
		cfg.ErrorPages[code] = path.Clean(trimmed)
	}
	return nil
}

func validateBasicAuth(ba *BasicAuthConfig) error {
	if strings.ContainsAny(ba.Realm, "\r\n{}\"") || len(ba.Realm) > 64 {
		return errors.New("CADDY_SITE_BASIC_AUTH_INVALID")
	}
	for _, p := range ba.Paths {
		if err := validateSafePathPattern(p); err != nil {
			return errors.New("CADDY_SITE_BASIC_AUTH_INVALID")
		}
	}
	seen := make(map[string]struct{}, len(ba.Users))
	for i := range ba.Users {
		u := &ba.Users[i]
		u.Username = strings.TrimSpace(u.Username)
		if !basicAuthUserPattern.MatchString(u.Username) {
			return errors.New("CADDY_SITE_BASIC_AUTH_INVALID")
		}
		if _, dup := seen[u.Username]; dup {
			return errors.New("CADDY_SITE_BASIC_AUTH_INVALID")
		}
		seen[u.Username] = struct{}{}
		if pw := u.Password; pw != "" {
			hashed, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
			if err != nil {
				return errors.New("CADDY_SITE_BASIC_AUTH_INVALID")
			}
			u.PasswordHash = string(hashed)
			u.Password = ""
		}
		if !strings.HasPrefix(u.PasswordHash, "$2a$") && !strings.HasPrefix(u.PasswordHash, "$2b$") && !strings.HasPrefix(u.PasswordHash, "$2y$") {
			return errors.New("CADDY_SITE_BASIC_AUTH_INVALID")
		}
		if strings.ContainsAny(u.PasswordHash, " \t\r\n{}") {
			return errors.New("CADDY_SITE_BASIC_AUTH_INVALID")
		}
	}
	if ba.Enabled && len(ba.Users) == 0 {
		return errors.New("CADDY_SITE_BASIC_AUTH_USERS_REQUIRED")
	}
	return nil
}

// RedactSecurityConfig returns a copy with Basic Auth password hashes stripped for API responses.
func RedactSecurityConfig(cfg SecurityConfig) SecurityConfig {
	out := cfg
	if len(cfg.BasicAuth.Users) > 0 {
		users := make([]BasicAuthUser, len(cfg.BasicAuth.Users))
		for i, u := range cfg.BasicAuth.Users {
			users[i] = BasicAuthUser{Username: u.Username}
		}
		out.BasicAuth.Users = users
	}
	return out
}

// PreserveBasicAuthHashes carries forward existing password hashes when updating users without changing passwords.
func PreserveBasicAuthHashes(incoming *SecurityConfig, existing SecurityConfig) {
	if incoming == nil {
		return
	}
	existingMap := make(map[string]string, len(existing.BasicAuth.Users))
	for _, u := range existing.BasicAuth.Users {
		existingMap[u.Username] = u.PasswordHash
	}
	for i := range incoming.BasicAuth.Users {
		u := &incoming.BasicAuth.Users[i]
		if u.Password == "" && u.PasswordHash == "" {
			if h, ok := existingMap[u.Username]; ok {
				u.PasswordHash = h
			}
		}
	}
}

func validateIPACL(acl *IPACLConfig) error {
	switch acl.Mode {
	case "", "off", "allow", "deny":
		if acl.Mode == "" {
			acl.Mode = "off"
		}
	default:
		return errors.New("CADDY_SITE_IP_ACL_INVALID")
	}
	for _, raw := range acl.CIDRs {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		if _, err := netip.ParsePrefix(s); err != nil {
			if _, addrErr := netip.ParseAddr(s); addrErr != nil {
				return errors.New("CADDY_SITE_IP_ACL_INVALID")
			}
		}
	}
	for _, p := range acl.Paths {
		if err := validateSafePathPattern(p); err != nil {
			return errors.New("CADDY_SITE_IP_ACL_INVALID")
		}
	}
	return nil
}

func validateHotlink(hl *HotlinkConfig) error {
	for _, d := range hl.AllowedDomains {
		trimmed := NormalizeFQDN(strings.TrimPrefix(strings.TrimSpace(d), "*."))
		if trimmed == "" {
			continue
		}
		if err := ValidateFQDN(trimmed); err != nil {
			return errors.New("CADDY_SITE_HOTLINK_INVALID")
		}
	}
	for _, ext := range hl.Extensions {
		e := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(ext), "."))
		if e == "" {
			continue
		}
		if !extPattern.MatchString(e) {
			return errors.New("CADDY_SITE_HOTLINK_INVALID")
		}
	}
	return nil
}

func validateSafePathPattern(p string) error {
	trimmed := strings.TrimSpace(p)
	if !strings.HasPrefix(trimmed, "/") || strings.ContainsAny(trimmed, " \t\r\n{}") {
		return errors.New("invalid path pattern")
	}
	return nil
}

// ValidateProxyConfig validates multi-upstream LB, health checks, timeouts, and body size.
func ValidateProxyConfig(cfg *ProxyConfig) error {
	if cfg == nil {
		return nil
	}
	for _, u := range cfg.Upstreams {
		if strings.TrimSpace(u) == "" {
			continue
		}
		if err := ValidateUpstreamURL(u); err != nil {
			return err
		}
	}
	switch cfg.LBPolicy {
	case "", "round_robin", "least_conn", "ip_hash", "first":
	default:
		return errors.New("CADDY_SITE_PROXY_CONFIG_INVALID")
	}
	if cfg.HealthURI != "" && (!strings.HasPrefix(cfg.HealthURI, "/") || strings.ContainsAny(cfg.HealthURI, " \t\r\n{}")) {
		return errors.New("CADDY_SITE_PROXY_CONFIG_INVALID")
	}
	for _, d := range []string{cfg.HealthInterval, cfg.HealthTimeout, cfg.DialTimeout, cfg.ReadTimeout, cfg.WriteTimeout} {
		if d != "" && !durationPattern.MatchString(strings.TrimSpace(d)) {
			return errors.New("CADDY_SITE_PROXY_CONFIG_INVALID")
		}
	}
	if cfg.MaxBodySize != "" && !sizePattern.MatchString(strings.TrimSpace(cfg.MaxBodySize)) {
		return errors.New("CADDY_SITE_PROXY_CONFIG_INVALID")
	}
	return nil
}

// ValidateWAFConfig validates WAF mode, rule exclusions, and per-IP rate limiting.
func ValidateWAFConfig(cfg *WAFConfig) error {
	if cfg == nil {
		return nil
	}
	switch cfg.Mode {
	case "", "off", "detection", "blocking":
		if cfg.Mode == "" {
			cfg.Mode = "off"
		}
	default:
		return errors.New("CADDY_SITE_WAF_CONFIG_INVALID")
	}
	for _, id := range cfg.ExcludedRuleIDs {
		if id <= 0 || id > 9999999 {
			return errors.New("CADDY_SITE_WAF_CONFIG_INVALID")
		}
	}
	if cfg.RateLimit.Enabled {
		if cfg.RateLimit.Requests < 1 || cfg.RateLimit.Requests > 100000 {
			return errors.New("CADDY_SITE_RATE_LIMIT_INVALID")
		}
		if cfg.RateLimit.WindowSeconds < 1 || cfg.RateLimit.WindowSeconds > 3600 {
			return errors.New("CADDY_SITE_RATE_LIMIT_INVALID")
		}
		if cfg.RateLimit.Burst < 0 || cfg.RateLimit.Burst > 10000 {
			return errors.New("CADDY_SITE_RATE_LIMIT_INVALID")
		}
	}
	return nil
}

// ValidateRedirectRules validates visual HTTP redirect rules.
func ValidateRedirectRules(rules []RedirectRule) error {
	for _, r := range rules {
		if r.SourceHost != "" {
			if err := ValidateFQDN(r.SourceHost); err != nil {
				return errors.New("CADDY_SITE_REDIRECT_RULE_INVALID")
			}
		}
		if err := validateSafePathPattern(r.SourcePath); err != nil {
			return errors.New("CADDY_SITE_REDIRECT_RULE_INVALID")
		}
		target := strings.TrimSpace(r.TargetURL)
		if target == "" || strings.ContainsAny(target, " \t\r\n{}") {
			return errors.New("CADDY_SITE_REDIRECT_RULE_INVALID")
		}
		if !strings.HasPrefix(target, "/") {
			u, err := url.Parse(target)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				return errors.New("CADDY_SITE_REDIRECT_RULE_INVALID")
			}
		}
		switch r.Code {
		case 0, 301, 302, 307, 308:
		default:
			return errors.New("CADDY_SITE_REDIRECT_RULE_INVALID")
		}
	}
	return nil
}
