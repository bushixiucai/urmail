// Package nginx generates canonical tenant reverse proxy configuration.
package nginx

import (
	"github.com/bushixiucai/urmail/internal/domain/caddysite"
)

// NodeConfig holds global node web server options.
type NodeConfig struct {
	PrimaryDomain  string // e.g. example.com
	StorageRoot    string // e.g. /var/mail
	BackendHTTP    string // e.g. 127.0.0.1:8080 (urmaild)
	WebmailBackend string // e.g. 127.0.0.1:8888 (optional roundcube)
	ZPushBackend   string // e.g. 127.0.0.1:8889 (optional z-push)
}

// DomainConfig specifies TLS and proxy settings for an active web domain.
type DomainConfig struct {
	ACMEOnly          bool   // Verified brand waiting for a trusted certificate; expose no HTTPS product routes.
	TransportOnly     bool   // Expose only the MTA-STS policy, never panel or mailbox routes.
	FQDN              string // e.g. mail.example.com
	TLSCertFile       string // path to TLS cert
	TLSKeyFile        string // path to TLS key
	ClientMaxBodySize string // e.g. "128M" or "256M", default "128M"
	EnableWebmail     bool   // whether /mail proxy is enabled for this domain
}

// CustomSiteRouteConfig describes an ordered path override rule for a Caddy custom site.
type CustomSiteRouteConfig struct {
	PathPattern        string
	StripPrefix        bool
	RouteType          string // reverse_proxy | static | redirect
	Target             string
	PreserveHost       bool
	InsecureSkipVerify bool
	RedirectCode       int
}

// CustomSiteConfig describes a super-admin-managed static or reverse-proxy site.
type CustomSiteConfig struct {
	SiteKey               string
	Domain                string
	Aliases               []string
	RedirectAliases       bool
	Enabled               bool
	Mode                  string // static | reverse_proxy
	StaticSPAFallback     bool
	StaticBrowse          bool
	StaticIndexFiles      []string
	UpstreamURL           string
	PreserveHost          bool
	InsecureSkipVerify    bool
	ExtraHeadersUp        map[string]string
	ExtraHeadersDown      map[string]string
	TLSMode               string // acme_auto | certificate | mail_cert | http_only
	TLSCertFile           string
	TLSKeyFile            string
	CustomDirectives      string
	ForceHTTPS            bool
	HSTSEnabled           bool
	HSTSMaxAge            int
	HSTSIncludeSubdomains bool
	CompressionEnabled    bool
	DisabledBehavior      string // maintenance | offline
	MaintenanceHTML       string
	AccessLogEnabled      bool
	SecurityConfig        caddysite.SecurityConfig
	ProxyConfig           caddysite.ProxyConfig
	WAFConfig             caddysite.WAFConfig
	RedirectRules         []caddysite.RedirectRule
	Routes                []CustomSiteRouteConfig
}

// PluginRoute describes a dynamic reverse-proxy route contributed by an enabled plugin.
type PluginRoute struct {
	PluginID   string
	PathPrefix string
	Upstream   string
}

// Snapshot represents the set of domains to be configured.
type Snapshot struct {
	Domains                []DomainConfig
	CustomSites            []CustomSiteConfig
	PluginRoutes           []PluginRoute
	CaddySupportsCoraza    bool
	CaddySupportsRateLimit bool
	CaddyLogsDir           string
	// GrafanaHostname and AuthProxyTarget are consumed only by the compose
	// Caddy renderer: GrafanaHostname names the primary site host that
	// carries the /dashboard monitoring route (user decision 2026-11-27
	// replaced the deprecated grafana.<domain> subdomain) and
	// AuthProxyTarget is where that route's forward_auth dials urmaild
	// (default 127.0.0.1:8080 on the host loopback chain). The host nginx
	// renderer ignores them.
	GrafanaHostname string
	AuthProxyTarget string
	AdminIPPort     int
	PanelCertFile   string
	PanelKeyFile    string
}

// ACMEWebroot is root-owned and publicly traversable by nginx workers.
const ACMEWebroot = "/var/lib/urmail-acme"
