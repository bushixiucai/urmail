package caddysite

import "testing"

func TestValidateSiteKey(t *testing.T) {
	for _, ok := range []string{"blog-example-com", "home_urmail_cn", "a_b"} {
		if err := ValidateSiteKey(ok); err != nil {
			t.Fatalf("expected valid site key %q, got %v", ok, err)
		}
	}
	for _, bad := range []string{"", "../etc", "Blog", "_bad", "-bad", "a.b"} {
		if err := ValidateSiteKey(bad); err == nil {
			t.Fatalf("expected error for site key %q", bad)
		}
	}
}

func TestValidateDomainAndAliases(t *testing.T) {
	reserved := []string{"box.example.com", "mail.example.com"}
	transport := []string{"example.com"}

	isMailRoot, err := ValidateDomainAndAliases("example.com", []string{"www.example.com"}, reserved, transport)
	if err != nil || !isMailRoot {
		t.Fatalf("expected transport root domain allowed with isMailRoot=true, got %v, %v", isMailRoot, err)
	}

	if _, err := ValidateDomainAndAliases("box.example.com", nil, reserved, transport); err == nil {
		t.Fatal("expected reserved panel host to be rejected")
	}
	if _, err := ValidateDomainAndAliases("blog.example.com", []string{"blog.example.com"}, reserved, transport); err == nil {
		t.Fatal("expected duplicate alias to be rejected")
	}
}

func TestValidateUpstreamURL(t *testing.T) {
	for _, ok := range []string{"http://127.0.0.1:9999", "https://api.internal.local:8443", "http://10.0.0.5:3001"} {
		if err := ValidateUpstreamURL(ok); err != nil {
			t.Fatalf("expected %q valid, got %v", ok, err)
		}
	}
	for _, bad := range []string{
		"",
		"unix//run/urmail-caddy/admin.sock",
		"http://127.0.0.1:8080",
		"http://localhost:5432",
		"http://[::1]:3000",
		"http://127.0.0.1:8081",
		"ftp://example.com",
	} {
		if err := ValidateUpstreamURL(bad); err == nil {
			t.Fatalf("expected %q to be rejected", bad)
		}
	}
}

func TestValidateCustomDirectives(t *testing.T) {
	ok := `
header {
  X-Frame-Options "SAMEORIGIN"
}
rewrite /old /new
`
	if err := ValidateCustomDirectives(ok, "my-site"); err != nil {
		t.Fatalf("expected valid directives, got %v", err)
	}

	badCases := []string{
		`respond 200 } :80 { respond 500`,
		`import /etc/passwd`,
		`admin 0.0.0.0:2019`,
		`root * /var/lib/urmail-agent`,
		`reverse_proxy 127.0.0.1:8080`,
		`reverse_proxy unix//run/urmail-caddy/admin.sock`,
		`header {`,
	}
	for _, bad := range badCases {
		if err := ValidateCustomDirectives(bad, "my-site"); err == nil {
			t.Fatalf("expected directives %q to be rejected", bad)
		}
	}
}

func TestValidateCloudflareProxyAllowed(t *testing.T) {
	mailHosts := []string{"box.example.com"}
	mxTargets := []string{"mx.example.com"}

	if err := ValidateCloudflareProxyAllowed("example.com", mailHosts, mxTargets); err != nil {
		t.Fatalf("expected apex web domain allowed when MX is separate, got %v", err)
	}
	for _, forbidden := range []string{"box.example.com", "mx.example.com", "mail.example.com", "autoconfig.example.com"} {
		if err := ValidateCloudflareProxyAllowed(forbidden, mailHosts, mxTargets); err == nil {
			t.Fatalf("expected mail host %q to forbid Cloudflare proxy", forbidden)
		}
	}
}
