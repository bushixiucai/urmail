package onboarding

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/bushixiucai/urmail/internal/dnsprovider"
	domainmail "github.com/bushixiucai/urmail/internal/domain/mail"
	"github.com/bushixiucai/urmail/internal/store"
)

type stubFullResolver struct {
	mx    map[string][]*net.MX
	txt   map[string][]string
	cname map[string]string
	ns    map[string][]*net.NS
	a     map[string][]net.IP
	aaaa  map[string][]net.IP
}

func (s *stubFullResolver) LookupMX(_ context.Context, name string) ([]*net.MX, error) {
	if v, ok := s.mx[name]; ok {
		return v, nil
	}
	return nil, errors.New("nxdomain")
}

func (s *stubFullResolver) LookupTXT(_ context.Context, name string) ([]string, error) {
	if v, ok := s.txt[name]; ok {
		return v, nil
	}
	return nil, errors.New("nxdomain")
}

func (s *stubFullResolver) LookupCNAME(_ context.Context, host string) (string, error) {
	if v, ok := s.cname[host]; ok {
		return v, nil
	}
	return "", errors.New("nxdomain")
}

func (s *stubFullResolver) LookupNS(_ context.Context, name string) ([]*net.NS, error) {
	if v, ok := s.ns[name]; ok {
		return v, nil
	}
	return nil, errors.New("nxdomain")
}

func (s *stubFullResolver) LookupA(_ context.Context, host string) ([]net.IP, error) {
	if v, ok := s.a[host]; ok {
		return v, nil
	}
	return nil, errors.New("nxdomain")
}

func (s *stubFullResolver) LookupAAAA(_ context.Context, host string) ([]net.IP, error) {
	if v, ok := s.aaaa[host]; ok {
		return v, nil
	}
	return nil, errors.New("nxdomain")
}

func testDKIMKeyPEM(t *testing.T) (string, string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	raw := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	pub, err := domainmail.PublicKeyTXT(string(raw))
	if err != nil {
		t.Fatalf("PublicKeyTXT: %v", err)
	}
	return string(raw), pub
}

func TestNewFallbackResolverDefaults(t *testing.T) {
	r := NewFallbackResolver()
	var _ Resolver = r
	if len(r.resolvers) != 4 {
		t.Fatalf("expected 4 resolvers (system + 3 fallbacks), got %d", len(r.resolvers))
	}
	if r.timeout != 2500*time.Millisecond {
		t.Fatalf("expected 2.5s timeout, got %v", r.timeout)
	}
}

func TestCheckDomainDNSStatuses(t *testing.T) {
	privPEM, dkimTXT := testDKIMKeyPEM(t)
	wf := store.PlatformDNSDomainWorkflow{
		ID:             1,
		TenantID:       1,
		Fqdn:           "example.test",
		Mode:           "delegated",
		Status:         "active",
		VerifiedAt:     pgtype.Timestamptz{Time: time.Now(), Valid: true},
		DkimSelector:   "mail",
		DkimPrivateKey: pgtype.Text{String: privPEM, Valid: true},
	}

	t.Run("healthy when all required and optional pass", func(t *testing.T) {
		res := &stubFullResolver{
			mx: map[string][]*net.MX{"example.test": {{Host: "mail.example.test.", Pref: 10}}},
			txt: map[string][]string{
				"example.test":                 {"v=spf1 mx -all"},
				"mail._domainkey.example.test": {dkimTXT},
				"_dmarc.example.test":          {"v=DMARC1; p=quarantine"},
			},
			cname: map[string]string{
				"autoconfig.example.test":   "mail.example.test.",
				"autodiscover.example.test": "mail.example.test.",
			},
		}
		got, err := CheckDomainDNS(context.Background(), res, wf, "mail.example.test", nil)
		if err != nil {
			t.Fatalf("CheckDomainDNS error: %v", err)
		}
		if got.HealthStatus != "healthy" {
			t.Fatalf("expected healthy, got %s (%+v)", got.HealthStatus, got.Records)
		}
		if len(got.AdvisoryWarnings) != 0 {
			t.Fatalf("expected no advisory warnings, got %+v", got.AdvisoryWarnings)
		}
	})

	t.Run("warning when required pass and optional missing", func(t *testing.T) {
		res := &stubFullResolver{
			mx: map[string][]*net.MX{"example.test": {{Host: "mail.example.test.", Pref: 10}}},
			txt: map[string][]string{
				"example.test":                 {"v=spf1 mx -all"},
				"mail._domainkey.example.test": {dkimTXT},
			},
		}
		got, err := CheckDomainDNS(context.Background(), res, wf, "mail.example.test", nil)
		if err != nil {
			t.Fatalf("CheckDomainDNS error: %v", err)
		}
		if got.HealthStatus != "warning" {
			t.Fatalf("expected warning, got %s", got.HealthStatus)
		}
		for _, want := range []string{"dmarc_missing", "autoconfig_missing", "autodiscover_missing"} {
			if !slices.Contains(got.AdvisoryWarnings, want) {
				t.Fatalf("expected %q in advisory warnings %+v", want, got.AdvisoryWarnings)
			}
		}
	})

	t.Run("drifted when required MX missing", func(t *testing.T) {
		res := &stubFullResolver{
			txt: map[string][]string{
				"example.test":                 {"v=spf1 mx -all"},
				"mail._domainkey.example.test": {dkimTXT},
			},
		}
		got, err := CheckDomainDNS(context.Background(), res, wf, "mail.example.test", nil)
		if err != nil {
			t.Fatalf("CheckDomainDNS error: %v", err)
		}
		if got.HealthStatus != "drifted" {
			t.Fatalf("expected drifted, got %s", got.HealthStatus)
		}
	})

	t.Run("pending_dns checks verification token and managed NS", func(t *testing.T) {
		pending := wf
		pending.Mode = "managed"
		pending.Status = "pending_dns"
		pending.VerifiedAt = pgtype.Timestamptz{}
		pending.VerificationToken = "verify-token-123"
		res := &stubFullResolver{
			txt: map[string][]string{
				"_urmail-verify.example.test":  {"verify-token-123"},
				"example.test":                 {"v=spf1 mx -all"},
				"mail._domainkey.example.test": {dkimTXT},
			},
			ns: map[string][]*net.NS{
				"example.test": {{Host: "ns1.example.test."}, {Host: "ns2.example.test."}},
			},
			mx: map[string][]*net.MX{"example.test": {{Host: "mail.example.test.", Pref: 10}}},
		}
		got, err := CheckDomainDNS(context.Background(), res, pending, "mail.example.test", []string{"ns1.example.test", "ns2.example.test"})
		if err != nil {
			t.Fatalf("CheckDomainDNS error: %v", err)
		}
		var foundVerify, foundNS bool
		for _, r := range got.Records {
			if r.Key == "verification" && r.Required && r.Status == "ok" {
				foundVerify = true
			}
			if r.Key == "ns" && r.Required && r.Status == "ok" {
				foundNS = true
			}
		}
		if !foundVerify || !foundNS {
			t.Fatalf("expected verification and ns checks to pass, got %+v", got.Records)
		}
	})
}

func TestDiscoverPublicRecords(t *testing.T) {
	res := &stubFullResolver{
		a: map[string][]net.IP{
			"example.test":     {net.ParseIP("192.0.2.10")},
			"www.example.test": {net.ParseIP("192.0.2.11")},
		},
		aaaa: map[string][]net.IP{
			"example.test": {net.ParseIP("2001:db8::10")},
		},
		mx: map[string][]*net.MX{
			"example.test": {{Host: "mx.thirdparty.test.", Pref: 20}},
		},
		txt: map[string][]string{
			"example.test":        {"v=spf1 include:thirdparty.test ~all"},
			"_dmarc.example.test": {"v=DMARC1; p=none"},
		},
		cname: map[string]string{
			"autoconfig.example.test": "mail.thirdparty.test.",
		},
	}
	records, err := DiscoverPublicRecords(context.Background(), res, "Example.TEST.")
	if err != nil {
		t.Fatalf("DiscoverPublicRecords error: %v", err)
	}
	if len(records) != 7 {
		t.Fatalf("expected 7 discovered records, got %d: %+v", len(records), records)
	}
	hasTypeName := func(typ dnsprovider.RecordType, name, val string) bool {
		for _, r := range records {
			if r.Type == typ && r.Name == name && r.Value == val {
				return true
			}
		}
		return false
	}
	if !hasTypeName(dnsprovider.RecordTypeA, "example.test", "192.0.2.10") ||
		!hasTypeName(dnsprovider.RecordTypeAAAA, "example.test", "2001:db8::10") ||
		!hasTypeName(dnsprovider.RecordTypeMX, "example.test", "mx.thirdparty.test") ||
		!hasTypeName(dnsprovider.RecordTypeA, "www.example.test", "192.0.2.11") ||
		!hasTypeName(dnsprovider.RecordTypeTXT, "_dmarc.example.test", "v=DMARC1; p=none") ||
		!hasTypeName(dnsprovider.RecordTypeCNAME, "autoconfig.example.test", "mail.thirdparty.test") {
		t.Fatalf("unexpected discovered records: %+v", records)
	}
}

func TestVerifyDNSSkipsOptionalRecords(t *testing.T) {
	privPEM, dkimTXT := testDKIMKeyPEM(t)
	w := NewWorker(WorkerOptions{
		Service: &Service{Hostname: "mail.example.test"},
		Resolver: &stubFullResolver{
			mx: map[string][]*net.MX{"example.test": {{Host: "mail.example.test.", Pref: 10}}},
			txt: map[string][]string{
				"example.test":                 {"v=spf1 mx -all"},
				"mail._domainkey.example.test": {dkimTXT},
			},
			// Note: DMARC, autoconfig, and autodiscover are intentionally absent.
		},
	})
	row := store.PlatformDNSDomainRow{
		ID:             1,
		TenantID:       1,
		Fqdn:           "example.test",
		Mode:           "delegated",
		Status:         "active",
		VerifiedAt:     1,
		DkimSelector:   "mail",
		DkimPrivateKey: pgtype.Text{String: privPEM, Valid: true},
	}
	if err := w.verifyDNS(context.Background(), row); err != nil {
		t.Fatalf("verifyDNS should not block on optional DMARC/autoconfig/autodiscover: %v", err)
	}
}

func TestCheckDomainDNSDKIMSemanticMatch(t *testing.T) {
	privPEM, dkimTXT := testDKIMKeyPEM(t)
	pubPart := strings.TrimPrefix(dkimTXT, "v=DKIM1; k=rsa; ")
	taggedDKIM := "v=DKIM1; h=sha256; k=rsa; s=email; " + pubPart

	res := &stubFullResolver{
		mx: map[string][]*net.MX{"example.test": {{Host: "mail.example.test.", Pref: 10}}},
		txt: map[string][]string{
			"example.test":                 {"v=spf1 mx -all"},
			"mail._domainkey.example.test": {taggedDKIM},
			"_dmarc.example.test":          {"v=DMARC1; p=quarantine"},
		},
		cname: map[string]string{
			"autoconfig.example.test":   "mail.example.test.",
			"autodiscover.example.test": "mail.example.test.",
		},
	}
	wf := store.PlatformDNSDomainWorkflow{
		ID:             1,
		TenantID:       1,
		Fqdn:           "example.test",
		Mode:           "delegated",
		Status:         "active",
		VerifiedAt:     pgtype.Timestamptz{Time: time.Now(), Valid: true},
		DkimSelector:   "mail",
		DkimPrivateKey: pgtype.Text{String: privPEM, Valid: true},
	}
	out, err := CheckDomainDNS(context.Background(), res, wf, "mail.example.test", nil)
	if err != nil {
		t.Fatalf("CheckDomainDNS error: %v", err)
	}
	if out.HealthStatus != "healthy" {
		t.Fatalf("expected healthy with RFC 6376 tags, got %s (%+v)", out.HealthStatus, out.Records)
	}
	if dkimEquivalent("v=DKIM1; h=sha256; k=rsa; s=email; p=WRONGKEY", dkimTXT) {
		t.Fatal("expected mismatched public key to fail dkimEquivalent")
	}
}

func TestNewFallbackResolverPrioritizesPublicUpstreams(t *testing.T) {
	r := NewFallbackResolver()
	if len(r.resolvers) != 4 {
		t.Fatalf("expected 4 resolvers (3 public + default), got %d", len(r.resolvers))
	}
	if r.resolvers[0] == net.DefaultResolver {
		t.Fatal("expected public resolvers before net.DefaultResolver")
	}
	if r.resolvers[len(r.resolvers)-1] != net.DefaultResolver {
		t.Fatal("expected net.DefaultResolver as final fallback")
	}
}
