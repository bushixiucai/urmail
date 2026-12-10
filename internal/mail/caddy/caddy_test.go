package caddy

import (
	"flag"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/bushixiucai/urmail/internal/domain/caddysite"
	"github.com/bushixiucai/urmail/internal/mail/nginx"
)

// TestDashboardRouteEmbeddedInPrimarySite pins the 2026-11-27 entry-path
// decision: the monitoring plane lives at https://<primary host>/dashboard
// inside the same site block with its subpath and forward_auth intact. The
// deprecated standalone grafana.<domain> host block is never emitted.
func TestDashboardRouteEmbeddedInPrimarySite(t *testing.T) {
	snapshot := nginx.Snapshot{
		Domains: []nginx.DomainConfig{
			{FQDN: "box.example.test", TLSCertFile: "/certs/box.cert", TLSKeyFile: "/certs/box.key"},
			{FQDN: "mail.example.test", TLSCertFile: "/certs/mail.cert", TLSKeyFile: "/certs/mail.key"},
		},
		GrafanaHostname: "box.example.test",
	}
	files, err := Generate(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	out := files[FileName]
	for _, want := range []string{
		"box.example.test {",
		"\tredir /dashboard /dashboard/ 301",
		"\thandle /dashboard/* {",
		"\t\tforward_auth 127.0.0.1:8080 {",
		"\t\t\turi /api/v1/auth/check",
		"\t\t\tcopy_headers X-URMAIL-Mailbox>X-WEBAUTH-USER X-WEBAUTH-ROLE",
		"\t\t}",
		"\t\treverse_proxy 127.0.0.1:3000",
		"\t}",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("dashboard route missing %q:\n%s", want, out)
		}
	}
	// The shell must terminate at urmaild. Only a successful auth check
	// can reach Grafana, including a manually supplied continuation flag.
	ordered := []string{
		"vars @dashboardPage dashboard_page yes",
		"not query __urmail_enter=1",
		"reverse_proxy @guide 127.0.0.1:8080",
		"rewrite /login",
		"request_header @dashboardPage -Authorization",
		"forward_auth ",
		"copy_headers X-URMAIL-Mailbox>X-WEBAUTH-USER X-WEBAUTH-ROLE",
		"handle_response @denied",
		"reverse_proxy @wasPage 127.0.0.1:8080",
		"copy_response",
		"uri @dashboardPage query -__urmail_enter",
		"reverse_proxy 127.0.0.1:3000",
	}
	rest := out
	for _, fragment := range ordered {
		var found bool
		_, rest, found = strings.Cut(rest, fragment)
		if !found {
			t.Fatalf("missing or out-of-order directive %q", fragment)
		}
	}
	if strings.Count(out, "forward_auth") != 1 {
		t.Fatalf("unexpected extra forward_auth blocks:\n%s", out)
	}
	// PF-1/PF-2 regression: the prefix-keeping handle (never handle_path,
	// which cannot take a named matcher and structurally loops with
	// serve-from-sub-path) plus the 301 normalizer must be the only
	// dashboard plumbing.
	if strings.Contains(out, "handle_path") {
		t.Fatalf("handle_path must not render:\n%s", out)
	}
	// No standalone grafana site block exists.
	if strings.Contains(out, "grafana.") {
		t.Fatalf("deprecated grafana subdomain block rendered:\n%s", out)
	}
	if !strings.Contains(out, "\thandle /api/open/v1/* {\n\t\treverse_proxy 127.0.0.1:8080\n\t}") {
		t.Fatalf("missing /api/open/v1/* proxy:\n%s", out)
	}
	if strings.Contains(out, "/hooks/telegram") || strings.Contains(out, "/tg") {
		t.Fatalf("legacy per-plugin telegram proxy must not render:\n%s", out)
	}
	// The mail site stays a plain proxy.
	if strings.Contains(strings.SplitN(out, "mail.example.test {", 2)[1], "dashboard") {
		t.Fatalf("dashboard route leaked into a non-primary site:\n%s", out)
	}

	// An explicit proxy target replaces the host loopback default.
	snapshot.AuthProxyTarget = "urmaild:8080"
	files, err = Generate(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(files[FileName], "forward_auth urmaild:8080 {") {
		t.Fatalf("custom auth proxy target lost:\n%s", files[FileName])
	}

	// A configured host that renders no site is skipped fail-closed.
	files, err = Generate(nginx.Snapshot{Domains: snapshot.Domains, GrafanaHostname: "other.example.test"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(files[FileName], "forward_auth") || strings.Contains(files[FileName], "@dashboardPage") {
		t.Fatalf("dashboard route rendered for a host without a site:\n%s", files[FileName])
	}

	// Without a hostname the monitoring route is absent entirely.
	files, err = Generate(nginx.Snapshot{Domains: snapshot.Domains})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(files[FileName], "forward_auth") {
		t.Fatalf("monitoring route rendered without a hostname:\n%s", files[FileName])
	}
}

// TestTransportOnlyDomainPolicyOnly pins the compose mirror of the host
// nginx TransportOnly contract (pm-compose-mtasts-policy-only-1): a
// transport-only mail domain serves exactly the MTA-STS policy and refuses
// every other path — never the generic application upstream, never the
// dashboard route.
func TestTransportOnlyDomainPolicyOnly(t *testing.T) {
	snapshot := nginx.Snapshot{
		Domains: []nginx.DomainConfig{
			{FQDN: "box.example.test", TLSCertFile: "/certs/box.cert", TLSKeyFile: "/certs/box.key"},
			{FQDN: "mail.example.test", TLSCertFile: "/certs/mail.cert", TLSKeyFile: "/certs/mail.key", TransportOnly: true},
		},
		GrafanaHostname: "box.example.test",
	}
	files, err := Generate(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	out := files[FileName]

	// Extract the mail.example.test site block.
	start := strings.Index(out, "mail.example.test {")
	if start < 0 {
		t.Fatalf("transport site block missing:\n%s", out)
	}
	end := strings.Index(out[start:], "\n}\n")
	block := out[start : start+end+3]
	for _, want := range []string{
		"\ttls /certs/mail.cert /certs/mail.key",
		"\thandle /.well-known/mta-sts.txt {",
		"\t\treverse_proxy 127.0.0.1:8080",
		"\t}",
		"\thandle {",
		"\t\trespond 404",
	} {
		if !strings.Contains(block, want) {
			t.Fatalf("policy block missing %q:\n%s", want, block)
		}
	}
	// No web product plumbing on the transport domain.
	for _, forbidden := range []string{
		"\treverse_proxy 127.0.0.1:8080\n}\n",
		"forward_auth",
		"/dashboard",
		"/mail/",
		"/hooks/telegram/webhook",
	} {
		if strings.Contains(block, forbidden) {
			t.Fatalf("transport block must not carry web product plumbing %q:\n%s", forbidden, block)
		}
	}

	// Normal domains do not regress: the primary site keeps its dashboard
	// route and site proxy.
	if !strings.Contains(out, "box.example.test {") || !strings.Contains(out, "reverse_proxy 127.0.0.1:8080\n}\n\nmail.example.test {") {
		t.Fatalf("normal domain regressed:\n%s", out)
	}

	// Same input renders byte-identically (repeat-render determinism).
	again, err := Generate(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if again[FileName] != out {
		t.Fatal("repeat render diverged")
	}
}

// TestEncodeCompressionPresent pins REVIEW-FE-001/UX-005 compression: every
// site block carries on-the-fly zstd/gzip so the ~800KB uncompressed vendor
// JS long-tail (three client drops) is compressed on the wire.
func TestEncodeCompressionPresent(t *testing.T) {
	snapshot := nginx.Snapshot{
		Domains: []nginx.DomainConfig{
			{FQDN: "box.example.test", TLSCertFile: "/certs/box.cert", TLSKeyFile: "/certs/box.key"},
			{FQDN: "mail.example.test", TLSCertFile: "/certs/mail.cert", TLSKeyFile: "/certs/mail.key", TransportOnly: true},
		},
	}
	files, err := Generate(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	out := files[FileName]
	if got := strings.Count(out, "\tencode zstd gzip"); got != 2 {
		t.Fatalf("encode blocks = %d, want one per site block:\n%s", got, out)
	}
}

func TestACMEHTTP01Routing(t *testing.T) {
	snapshot := nginx.Snapshot{
		Domains: []nginx.DomainConfig{
			{FQDN: "box.example.test", TLSCertFile: "/certs/box.cert", TLSKeyFile: "/certs/box.key"},
			{FQDN: "mail.example.test", TLSCertFile: "/certs/mail.cert", TLSKeyFile: "/certs/mail.key", TransportOnly: true},
		},
	}
	files, err := Generate(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	out := files[FileName]

	// Explicit http:// block for all managed domains serves ACME HTTP-01 and redirects everything else.
	wantHTTPBlock := "http://box.example.test, http://mail.example.test {\n" +
		"\thandle /.well-known/acme-challenge/* {\n" +
		"\t\troot * /var/lib/urmail-acme\n" +
		"\t\tfile_server\n" +
		"\t}\n" +
		"\thandle {\n" +
		"\t\tredir https://{host}{uri} 308\n" +
		"\t}\n" +
		"}"
	if !strings.Contains(out, wantHTTPBlock) {
		t.Fatalf("missing expected http:// ACME block:\n%s", out)
	}

	// Defense-in-depth: each HTTPS site block also handles /.well-known/acme-challenge/* before other handlers.
	if got := strings.Count(out, "\thandle /.well-known/acme-challenge/* {\n\t\troot * /var/lib/urmail-acme\n\t\tfile_server\n\t}"); got != 3 {
		t.Fatalf("expected 3 ACME challenge handlers (2 HTTPS + 1 HTTP), got %d:\n%s", got, out)
	}
}

func TestCaddyHardeningAdminUnixSocketAndInternalRouteBlocks(t *testing.T) {
	emptyFiles, err := Generate(nginx.Snapshot{})
	if err != nil {
		t.Fatal(err)
	}
	emptyOut := emptyFiles[FileName]
	if !strings.Contains(emptyOut, "admin unix//run/urmail-caddy/admin.sock") {
		t.Fatalf("empty snapshot missing unix admin socket:\n%s", emptyOut)
	}
	if strings.Contains(emptyOut, ":2019") {
		t.Fatalf("empty snapshot must not expose :2019:\n%s", emptyOut)
	}

	files, err := Generate(nginx.Snapshot{
		Domains: []nginx.DomainConfig{
			{FQDN: "box.example.test", TLSCertFile: "/certs/box.cert", TLSKeyFile: "/certs/box.key"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	out := files[FileName]
	if !strings.Contains(out, "admin unix//run/urmail-caddy/admin.sock") {
		t.Fatalf("non-empty snapshot missing unix admin socket:\n%s", out)
	}
	if strings.Contains(out, ":2019") {
		t.Fatalf("non-empty snapshot must not expose :2019:\n%s", out)
	}
	proxyIdx := strings.Index(out, "\treverse_proxy 127.0.0.1:8080")
	if proxyIdx < 0 {
		t.Fatalf("missing fallback reverse_proxy:\n%s", out)
	}
	for _, block := range []string{
		"\thandle /internal/* {\n\t\trespond 404\n\t}",
		"\thandle /api/v1/internal/* {\n\t\trespond 404\n\t}",
		"\thandle /metrics {\n\t\trespond 404\n\t}",
	} {
		idx := strings.Index(out, block)
		if idx < 0 || idx > proxyIdx {
			t.Fatalf("internal block %q missing or placed after reverse_proxy:\n%s", block, out)
		}
	}
}

func TestAdminIPPortHTTPSBlock(t *testing.T) {
	files, err := Generate(nginx.Snapshot{
		Domains: []nginx.DomainConfig{
			{FQDN: "mail.example.test", TLSCertFile: "/certs/mail.cert", TLSKeyFile: "/certs/mail.key"},
		},
		GrafanaHostname: "mail.example.test",
		AdminIPPort:     34567,
		PanelCertFile:   "/certs/panel/fullchain.pem",
		PanelKeyFile:    "/certs/panel/privkey.pem",
	})
	if err != nil {
		t.Fatal(err)
	}
	out := files[FileName]
	for _, want := range []string{
		":34567 {\n",
		"\ttls /certs/panel/fullchain.pem /certs/panel/privkey.pem\n",
		"\thandle /api/v1/internal/* {\n\t\trespond 404\n\t}",
		"\treverse_proxy 127.0.0.1:8080\n",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("admin IP port block missing %q:\n%s", want, out)
		}
	}
}

func TestCustomSitesAndAutoHTTPSOff(t *testing.T) {
	snap := nginx.Snapshot{
		Domains: []nginx.DomainConfig{
			{FQDN: "example.com", TransportOnly: true, TLSCertFile: "/certs/example.cert", TLSKeyFile: "/certs/example.key"},
		},
		CustomSites: []nginx.CustomSiteConfig{
			{
				SiteKey:           "apex-site",
				Domain:            "example.com",
				Aliases:           []string{"www.example.com"},
				RedirectAliases:   true,
				Mode:              "static",
				StaticSPAFallback: true,
				TLSMode:           "mail_cert",
				Routes: []nginx.CustomSiteRouteConfig{
					{PathPattern: "/api/*", StripPrefix: true, RouteType: "reverse_proxy", Target: "http://127.0.0.1:9000"},
				},
			},
			{
				SiteKey:     "app-site",
				Domain:      "app.example.net",
				Mode:        "reverse_proxy",
				UpstreamURL: "http://127.0.0.1:9001",
				TLSMode:     "certificate",
				TLSCertFile: "/certs/custom/app.cert",
				TLSKeyFile:  "/certs/custom/app.key",
			},
			{
				SiteKey: "http-only-site",
				Domain:  "plain.example.net",
				Mode:    "static",
				TLSMode: "http_only",
			},
		},
	}

	files, err := Generate(snap)
	if err != nil {
		t.Fatal(err)
	}
	out := files[FileName]

	for _, want := range []string{
		"auto_https off",
		"handle /.well-known/mta-sts.txt",
		"handle_path /api/* {\n\t\treverse_proxy http://127.0.0.1:9000",
		"root * /srv/urmail/sites/apex-site",
		"try_files {path} /index.html",
		"www.example.com {\n\ttls /certs/example.cert /certs/example.key\n\tredir https://example.com{uri} 301",
		"app.example.net {\n\ttls /certs/custom/app.cert /certs/custom/app.key",
		"reverse_proxy http://127.0.0.1:9001",
		"http://plain.example.net {",
		"root * /srv/urmail/sites/http-only-site",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("custom site output missing %q:\n%s", want, out)
		}
	}
	if strings.Count(out, "\nexample.com {") != 1 {
		t.Fatalf("expected transport mail domain and custom site to merge into one site block:\n%s", out)
	}
}

func TestCustomSiteBaotaControls(t *testing.T) {
	snap := nginx.Snapshot{
		CaddySupportsCoraza:    true,
		CaddySupportsRateLimit: true,
		CustomSites: []nginx.CustomSiteConfig{
			{
				SiteKey:               "waf-site",
				Domain:                "waf.example.com",
				Enabled:               true,
				Mode:                  "reverse_proxy",
				TLSMode:               "certificate",
				TLSCertFile:           "/certs/waf.pem",
				TLSKeyFile:            "/certs/waf.key",
				ForceHTTPS:            true,
				HSTSEnabled:           true,
				HSTSMaxAge:            31536000,
				HSTSIncludeSubdomains: true,
				CompressionEnabled:    true,
				DisabledBehavior:      "maintenance",
				AccessLogEnabled:      true,
				ProxyConfig: caddysite.ProxyConfig{
					Upstreams:   []string{"http://127.0.0.1:9001", "http://127.0.0.1:9002"},
					LBPolicy:    "least_conn",
					HealthURI:   "/healthz",
					DialTimeout: "5s",
					MaxBodySize: "50MB",
					WebSocket:   true,
				},
				SecurityConfig: caddysite.SecurityConfig{
					BlockSensitiveFiles:   true,
					SecurityHeadersPreset: "strict",
					StaticCachePreset:     "aggressive",
					BasicAuth: caddysite.BasicAuthConfig{
						Enabled: true,
						Users:   []caddysite.BasicAuthUser{{Username: "admin", PasswordHash: "$2a$10$hashvalue"}},
					},
					IPACL: caddysite.IPACLConfig{
						Mode:  "allow",
						CIDRs: []string{"10.0.0.0/8"},
					},
					Hotlink: caddysite.HotlinkConfig{
						Enabled:           true,
						AllowEmptyReferer: true,
						AllowedDomains:    []string{"waf.example.com"},
					},
					ErrorPages: map[string]string{"404": "/404.html"},
				},
				WAFConfig: caddysite.WAFConfig{
					Mode:            "blocking",
					CRSEnabled:      true,
					RuleGroups:      caddysite.WAFRuleGroups{SQLi: true, XSS: true},
					ExcludedRuleIDs: []int{942100},
					RateLimit: caddysite.RateLimitConfig{
						Enabled:       true,
						Requests:      100,
						WindowSeconds: 60,
					},
				},
				RedirectRules: []caddysite.RedirectRule{
					{SourcePath: "/old/*", TargetURL: "/new", Code: 301, KeepPath: true, Enabled: true},
				},
			},
			{
				SiteKey:          "maint-site",
				Domain:           "maint.example.com",
				Enabled:          false,
				Mode:             "static",
				TLSMode:          "http_only",
				DisabledBehavior: "maintenance",
				MaintenanceHTML:  "<h1>Scheduled Maintenance</h1>",
			},
		},
	}

	files, err := Generate(snap)
	if err != nil {
		t.Fatal(err)
	}
	out := files[FileName]

	for _, want := range []string{
		"order coraza_waf first",
		"order rate_limit before basic_auth",
		"Strict-Transport-Security \"max-age=31536000; includeSubDomains\"",
		"coraza_waf {",
		"SecRuleEngine On",
		"SecRuleRemoveById 942100",
		"rate_limit {",
		"basic_auth {",
		"admin $2a$10$hashvalue",
		"not remote_ip 10.0.0.0/8",
		"lb_policy least_conn",
		"health_uri /healthz",
		"max_size 50MB",
		"redir /old/* /new{uri} 301",
		"handle_errors {",
		"respond \"<h1>Scheduled Maintenance</h1>\" 503",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing expected Caddy directive %q in:\n%s", want, out)
		}
	}
}

func TestCustomSiteMergesNonTransportDomainWithoutAmbiguity(t *testing.T) {
	snap := nginx.Snapshot{
		Domains: []nginx.DomainConfig{
			{FQDN: "example.com", TransportOnly: false, TLSCertFile: "/certs/urmail.cert", TLSKeyFile: "/certs/urmail.key"},
		},
		CustomSites: []nginx.CustomSiteConfig{
			{
				SiteKey:         "urmail-cn",
				Domain:          "example.com",
				Aliases:         []string{"www.example.com"},
				RedirectAliases: true,
				Enabled:         true,
				Mode:            "static",
				TLSMode:         "acme_auto",
			},
		},
	}

	files, err := Generate(snap)
	if err != nil {
		t.Fatal(err)
	}
	out := files[FileName]
	if count := strings.Count(out, "\nexample.com {"); count != 1 {
		t.Fatalf("expected exactly 1 example.com site block, got %d:\n%s", count, out)
	}
	if !strings.Contains(out, "root * /srv/urmail/sites/urmail-cn") {
		t.Fatalf("expected merged custom static root in:\n%s", out)
	}
}

func TestStaticFrontendSingleDomainThreeAppsAndFE001(t *testing.T) {
	snap := nginx.Snapshot{
		Domains: []nginx.DomainConfig{
			{FQDN: "box.example.test", TLSCertFile: "/certs/box.cert", TLSKeyFile: "/certs/box.key"},
		},
		GrafanaHostname: "box.example.test",
	}

	files, err := GenerateWithConfig(snap, RenderConfig{
		StaticFrontend: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	out := files[FileName]

	for _, want := range []string{
		// Unified SPA static root and FE-001 cache contract
		"\troot * /srv/urmail/web\n",
		"\thandle /assets/* {\n",
		"\t\t@hashed_asset_app {\n",
		// Legacy webmail 301 redirects (W-03) and unified login redirect
		"\tredir /console/login /login?next=/console 301\n",
		"\tredir /webmail/login /login 301\n",
		"\tredir /webmail /workspace/mail 301\n",
		"\tredir /webmail/ /workspace/mail 301\n",
		"\tredir /webmail/inbox /workspace/mail 301\n",
		"\tredir /webmail/calendar /workspace/calendar 301\n",
		"\tredir /webmail/contacts /workspace/contacts 301\n",
		"\thandle_path /webmail/* {\n\t\tredir * /workspace/mail{uri} 301\n\t}\n",
		// Legacy console 301 redirects
		"\tredir /admins /console{uri} 301\n",
		"\tredir /admins/* /console{uri} 301\n",
		"\tredir /system /console{uri} 301\n",
		"\tredir /system/* /console{uri} 301\n",
		"\tredir /open-api /console{uri} 301\n",
		"\tredir /open-api/* /console{uri} 301\n",
		// FE-001 cache contract
		`path_regexp ^/assets/.*-[A-Za-z0-9_-]{8}\.[^/]+$`,
		`header Cache-Control "public, max-age=31536000, immutable"`,
		`header Cache-Control "no-cache"`,
		"respond 404",
		"try_files {path} /index.html",
		// Explicit protocol & API routes
		"\thandle /.well-known/acme-challenge/* {\n\t\troot * /var/lib/urmail-acme\n\t\tfile_server\n\t}\n",
		"\thandle /.well-known/* {\n\t\treverse_proxy 127.0.0.1:8080\n\t}\n",
		"\thandle /.well-known/oauth-authorization-server {\n\t\treverse_proxy 127.0.0.1:8080\n\t}\n",
		"\thandle /.well-known/oauth-protected-resource {\n\t\treverse_proxy 127.0.0.1:8080\n\t}\n",
		"\thandle /api/* {\n\t\treverse_proxy 127.0.0.1:8080\n\t}\n",
		"\thandle /api/v1/* {\n\t\treverse_proxy 127.0.0.1:8080\n\t}\n",
		"\thandle /api/client/v1/* {\n\t\treverse_proxy 127.0.0.1:8080\n\t}\n",
		"\thandle /api/open/v1/* {\n\t\treverse_proxy 127.0.0.1:8080\n\t}\n",
		"\thandle /_plugin-ui/* {\n\t\treverse_proxy 127.0.0.1:8080\n\t}\n",
		"\thandle /_ext/* {\n\t\treverse_proxy 127.0.0.1:8080\n\t}\n",
		"\thandle /_plugin-sdk/* {\n\t\treverse_proxy 127.0.0.1:8080\n\t}\n",
		"\t@mcp path /mcp /mcp/*\n\thandle @mcp {\n\t\treverse_proxy 127.0.0.1:8080\n\t}\n",
		"\thandle /oauth/authorize {\n\t\treverse_proxy 127.0.0.1:8080\n\t}\n",
		"\thandle /caldav/* {\n\t\treverse_proxy 127.0.0.1:8080\n\t}\n",
		"\thandle /Microsoft-Server-ActiveSync {\n\t\treverse_proxy 127.0.0.1:8080\n\t}\n",
		"\thandle /mail/config-v1.1.xml {\n\t\treverse_proxy 127.0.0.1:8080\n\t}\n",
		"\thandle /autodiscover/* {\n\t\treverse_proxy 127.0.0.1:8080\n\t}\n",
		"\thandle /Autodiscover/* {\n\t\treverse_proxy 127.0.0.1:8080\n\t}\n",
		"\thandle /dashboard/* {",
		"\t\t\thandle @guide {",
		"\t\t\t\troot * /srv/urmail/web",
		"\t\t\t\trewrite * /index.html",
		"\t\t\t\theader Cache-Control no-store",
		"\t\t\t\tfile_server",
		"\t\tforward_auth 127.0.0.1:8080 {",
		"\t\t\t\t\t\thandle @wasPage {",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("static frontend output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "redir @guide /console/login") || strings.Contains(out, "redir @wasPage /console/login") {
		t.Fatalf("static frontend must serve SPA instead of redirecting dashboard to /console/login:\n%s", out)
	}
	if strings.Contains(out, "\tredir / /webmail/ 302\n") {
		t.Fatalf("default static frontend must not redirect / to /webmail/:\n%s", out)
	}
	if strings.Contains(out, "redir /login ") || strings.Contains(out, "redir /login/* ") {
		t.Fatalf("unexpected /login redirect in Caddyfile:\n%s", out)
	}

	// Custom DefaultLanding overrides "/" redirect target.
	customFiles, err := GenerateWithConfig(snap, RenderConfig{
		StaticFrontend: true,
		DefaultLanding: "/console/",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(customFiles[FileName], "\tredir / /console/ 302\n") {
		t.Fatalf("custom DefaultLanding not applied:\n%s", customFiles[FileName])
	}
}

func TestStaticFrontendDualSubdomainIsolation(t *testing.T) {
	snap := nginx.Snapshot{
		Domains: []nginx.DomainConfig{
			{FQDN: "console.example.test", TLSCertFile: "/certs/console.cert", TLSKeyFile: "/certs/console.key"},
			{FQDN: "mail.example.test", TLSCertFile: "/certs/mail.cert", TLSKeyFile: "/certs/mail.key"},
		},
		GrafanaHostname: "console.example.test",
	}

	files, err := GenerateWithConfig(snap, RenderConfig{
		StaticFrontend: true,
		ConsoleHost:    "console.example.test",
		WebmailHost:    "mail.example.test",
	})
	if err != nil {
		t.Fatal(err)
	}
	out := files[FileName]

	// Each isolated subdomain appears exactly once (no duplicate site blocks).
	if count := strings.Count(out, "\nconsole.example.test {"); count != 1 {
		t.Fatalf("expected 1 console.example.test site block, got %d:\n%s", count, out)
	}
	if count := strings.Count(out, "\nmail.example.test {"); count != 1 {
		t.Fatalf("expected 1 mail.example.test site block, got %d:\n%s", count, out)
	}

	// Extract console block and verify isolation + TLS + dashboard.
	consoleStart := strings.Index(out, "console.example.test {")
	mailStart := strings.Index(out, "mail.example.test {")
	if consoleStart < 0 || mailStart < 0 || mailStart <= consoleStart {
		t.Fatalf("unexpected site block ordering:\n%s", out)
	}
	consoleBlock := out[consoleStart:mailStart]
	for _, want := range []string{
		"\ttls /certs/console.cert /certs/console.key\n",
		"\thandle /dashboard/* {",
		"\thandle /webmail/* {\n\t\trespond 404\n\t}\n",
		"\t\troot * /srv/urmail/web\n",
	} {
		if !strings.Contains(consoleBlock, want) {
			t.Fatalf("console isolated block missing %q:\n%s", want, consoleBlock)
		}
	}

	// Extract mail block and verify isolation + TLS + no dashboard.
	httpStart := strings.Index(out, "http://console.example.test")
	if httpStart < 0 || httpStart <= mailStart {
		t.Fatalf("missing http:// ACME redirect block for isolated hosts:\n%s", out)
	}
	mailBlock := out[mailStart:httpStart]
	for _, want := range []string{
		"\ttls /certs/mail.cert /certs/mail.key\n",
		"\thandle /console/* {\n\t\trespond 404\n\t}\n",
		"\t\troot * /srv/urmail/web\n",
		"\thandle /caldav/* {\n\t\treverse_proxy 127.0.0.1:8080\n\t}\n",
	} {
		if !strings.Contains(mailBlock, want) {
			t.Fatalf("mail isolated block missing %q:\n%s", want, mailBlock)
		}
	}
	if strings.Contains(mailBlock, "forward_auth") {
		t.Fatalf("mail isolated block must not expose dashboard forward_auth:\n%s", mailBlock)
	}
}

// TestPluginNamespaceRouteIsFixed pins D7: plugin HTTP is reachable only below
// /_plugin/, rendered as one fixed block that never depends on installed
// plugins, so a plugin cannot hijack core paths like /oauth/authorize.
func TestPluginNamespaceRouteIsFixed(t *testing.T) {
	base := nginx.Snapshot{
		Domains: []nginx.DomainConfig{
			{FQDN: "box.example.test", TLSCertFile: "/certs/box.cert", TLSKeyFile: "/certs/box.key"},
		},
	}
	for name, snap := range map[string]nginx.Snapshot{"empty": base} {
		for _, static := range []bool{false, true} {
			files, err := GenerateWithConfig(snap, RenderConfig{StaticFrontend: static})
			if err != nil {
				t.Fatal(err)
			}
			out := files[FileName]
			block := "\thandle /_plugin/* {\n\t\treverse_proxy 127.0.0.1:18082\n\t}\n"
			if got := strings.Count(out, block); got != 1 {
				t.Fatalf("%s static=%v: want exactly one /_plugin/* block, got %d:\n%s", name, static, got, out)
			}
			if got := strings.Count(out, "127.0.0.1:18082"); got != 1 {
				t.Fatalf("%s static=%v: plugin-host upstream must appear only in the namespace block, got %d:\n%s", name, static, got, out)
			}
			for _, hijack := range []string{"/tg-app", "handle /mcp* ", "handle /oauth/authorize* "} {
				if strings.Contains(out, hijack) {
					t.Fatalf("%s static=%v: legacy plugin route %q leaked:\n%s", name, static, hijack, out)
				}
			}
		}
	}
}

// TestPluginHostControlPlaneBlockedAheadOfAPI pins D10: the plugin-host
// control plane is answered with 404 before any /api handler (and before the
// final catch-all proxy) in every site block shape.
func TestPluginHostControlPlaneBlockedAheadOfAPI(t *testing.T) {
	snap := nginx.Snapshot{
		Domains: []nginx.DomainConfig{
			{FQDN: "console.example.test", TLSCertFile: "/certs/c.cert", TLSKeyFile: "/certs/c.key"},
			{FQDN: "mail.example.test", TLSCertFile: "/certs/m.cert", TLSKeyFile: "/certs/m.key"},
		},
		AdminIPPort: 34567,
	}
	cases := map[string]RenderConfig{
		"legacy":    {},
		"static":    {StaticFrontend: true},
		"dual-host": {StaticFrontend: true, ConsoleHost: "console.example.test", WebmailHost: "mail.example.test"},
	}
	block := "\thandle /api/plugin/v1/_host/* {\n\t\trespond 404\n\t}\n"
	for name, cfg := range cases {
		files, err := GenerateWithConfig(snap, cfg)
		if err != nil {
			t.Fatal(err)
		}
		out := files[FileName]
		// Every site block that proxies the app must carry the block.
		sites := strings.Count(out, "\treverse_proxy 127.0.0.1:8080\n}\n")
		if got := strings.Count(out, block); got < 1 || (name != "dual-host" && got != sites) {
			t.Fatalf("%s: _host block count = %d, app site blocks = %d:\n%s", name, got, sites, out)
		}
		// In each block the 404 must precede /api/* and the catch-all proxy.
		for _, siteBody := range strings.Split(out, "\n}\n") {
			idx := strings.Index(siteBody, block)
			if idx < 0 {
				continue
			}
			if api := strings.Index(siteBody, "\thandle /api/* {"); api >= 0 && api < idx {
				t.Fatalf("%s: /api/* precedes the _host block:\n%s", name, siteBody)
			}
			if api := strings.Index(siteBody, "\thandle /api/v1/* {"); api >= 0 && api < idx {
				t.Fatalf("%s: /api/v1/* precedes the _host block:\n%s", name, siteBody)
			}
			if fb := strings.LastIndex(siteBody, "\treverse_proxy 127.0.0.1:8080"); fb >= 0 && fb < idx {
				t.Fatalf("%s: catch-all proxy precedes the _host block:\n%s", name, siteBody)
			}
		}
	}
}

func TestAccessLogRedactsPluginSecrets(t *testing.T) {
	snapshot := nginx.Snapshot{
		Domains: []nginx.DomainConfig{
			{FQDN: "box.example.test", TLSCertFile: "/certs/box.cert", TLSKeyFile: "/certs/box.key"},
		},
		CustomSites: []nginx.CustomSiteConfig{
			{
				SiteKey:          "blog",
				Domain:           "blog.example.test",
				Enabled:          true,
				Mode:             "static",
				TLSMode:          "http_only",
				AccessLogEnabled: true,
			},
		},
	}
	files, err := Generate(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	out := files[FileName]
	for _, want := range []string{
		"format filter {",
		"wrap json",
		"request>uri regexp (/_plugin/[^/]+/webhook/)[^/?]+|([?&](?i:access_token|token|code|state)=)[^&]* ${1}${2}***",
		`site-primary-box-example-test.log`,
		`site-blog.log`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("access-log redaction missing %q:\n%s", want, out)
		}
	}
	// Caddy keeps one filter per field: a second `request>uri` line would silently
	// replace the first, so exactly one must be rendered per log block.
	if got, want := strings.Count(out, "request>uri "), strings.Count(out, "format filter {"); got != want {
		t.Fatalf("expected one request>uri filter per log block, got %d for %d blocks:\n%s", got, want, out)
	}
	re := regexp.MustCompile(accessLogURIRedactPattern)
	for in, want := range map[string]string{
		"/_plugin/telegram-bot/webhook/SECRET123":         "/_plugin/telegram-bot/webhook/***",
		"/_plugin/telegram-bot/webhook/SECRET123/sub?x=1": "/_plugin/telegram-bot/webhook/***/sub?x=1",
		"/_plugin/telegram-bot/app?access_token=abc&x=1":  "/_plugin/telegram-bot/app?access_token=***&x=1",
		"/a?x=1&Token=t&code=c%2Fd/e&state=s":             "/a?x=1&Token=***&code=***&state=***",
		"/a?tokenx=1&mytoken=2":                           "/a?tokenx=1&mytoken=2",
	} {
		if got := re.ReplaceAllString(in, "${1}${2}***"); got != want {
			t.Fatalf("redact(%q) = %q, want %q", in, got, want)
		}
	}
	if strings.Contains(out, "\t\tformat json\n") {
		t.Fatalf("unfiltered format json must not remain once redaction is enabled:\n%s", out)
	}
}

var updateGolden = flag.Bool("update", false, "update golden files")

// TestCaddyfileGolden snapshots the full static-frontend Caddyfile so any
// change to the route order (plugin namespace, _host block, core handlers)
// shows up as a reviewable diff. Run with -update to regenerate.
func TestCaddyfileGolden(t *testing.T) {
	cases := []struct {
		name string
		snap nginx.Snapshot
		cfg  RenderConfig
	}{
		{
			name: "single_domain_static_frontend",
			snap: nginx.Snapshot{
				Domains: []nginx.DomainConfig{
					{FQDN: "box.example.test", TLSCertFile: "/certs/box.cert", TLSKeyFile: "/certs/box.key"},
				},
				GrafanaHostname: "box.example.test",
			},
			cfg: RenderConfig{StaticFrontend: true},
		},
		{
			name: "single_domain_legacy_frontend",
			snap: nginx.Snapshot{
				Domains: []nginx.DomainConfig{
					{FQDN: "box.example.test", TLSCertFile: "/certs/box.cert", TLSKeyFile: "/certs/box.key"},
				},
			},
			cfg: RenderConfig{},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			files, err := GenerateWithConfig(tc.snap, tc.cfg)
			if err != nil {
				t.Fatal(err)
			}
			got := files[FileName]
			goldenFile := filepath.Join("testdata", "golden", tc.name, FileName)
			if *updateGolden {
				if err := os.MkdirAll(filepath.Dir(goldenFile), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(goldenFile, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(goldenFile)
			if err != nil {
				t.Fatalf("read golden %s (run with -update): %v", goldenFile, err)
			}
			if string(want) != got {
				t.Fatalf("Caddyfile differs from golden %s (run with -update to accept):\n--- got ---\n%s", goldenFile, got)
			}
		})
	}
}
