package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/agentd"
	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/dnsprovider"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
	"github.com/bushixiucai/urmail/internal/onboarding"
)

type stubRecordManager struct {
	zones map[string]dnsprovider.Zone
}

func (s *stubRecordManager) Probe(_ context.Context, name string) (dnsprovider.Zone, error) {
	if z, ok := s.zones[name]; ok {
		return z, nil
	}
	return dnsprovider.Zone{}, errors.New("zone not found")
}

func (s *stubRecordManager) List(_ context.Context, _ dnsprovider.Zone) ([]dnsprovider.RemoteRecord, error) {
	return nil, nil
}

func (s *stubRecordManager) Create(_ context.Context, _ dnsprovider.Zone, _ dnsprovider.Record) (dnsprovider.RemoteRecord, error) {
	return dnsprovider.RemoteRecord{}, nil
}

func (s *stubRecordManager) Update(_ context.Context, _ dnsprovider.Zone, _ dnsprovider.RemoteRecord, _ dnsprovider.Record) (dnsprovider.RemoteRecord, error) {
	return dnsprovider.RemoteRecord{}, nil
}

func (s *stubRecordManager) Delete(_ context.Context, _ dnsprovider.Zone, _ dnsprovider.RemoteRecord) error {
	return nil
}

type stubPreflightResolver struct {
	ips  map[string][]net.IP
	ptrs map[string][]string
}

func (r *stubPreflightResolver) LookupA(_ context.Context, host string) ([]net.IP, error) {
	return r.ips[host], nil
}

func (r *stubPreflightResolver) LookupPTR(_ context.Context, ip string) ([]string, error) {
	return r.ptrs[ip], nil
}

type stubCertAgent struct {
	trusted bool
	err     error
}

func (a *stubCertAgent) Do(_ context.Context, _ string, _ any) (*agentd.Response, error) {
	if a.err != nil {
		return nil, a.err
	}
	raw, _ := json.Marshal(agentd.CertificateStatus{Domain: "mail.example.com", Trusted: a.trusted})
	return &agentd.Response{Stdout: string(raw)}, nil
}

func TestDNSWorkflowProbeMatchingZone(t *testing.T) {
	mgr := &stubRecordManager{
		zones: map[string]dnsprovider.Zone{
			"example.com": {ID: "zone-123", Name: "example.com"},
		},
	}
	z, ok := probeMatchingZone(context.Background(), mgr, "mail.sub.example.com")
	if !ok || z.Name != "example.com" || z.ID != "zone-123" {
		t.Fatalf("expected example.com zone match, got ok=%v zone=%+v", ok, z)
	}
	if _, ok := probeMatchingZone(context.Background(), mgr, "other.org"); ok {
		t.Fatal("expected no match for other.org")
	}
}

func TestDNSWorkflowPlatformCredentialRBAC(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cases := []struct {
		name   string
		access *middleware.AdminAccess
		want   bool
	}{
		{
			name:   "super admin allowed",
			access: &middleware.AdminAccess{IsSuperAdmin: true, DomainScope: rbac.DomainScopeSelected},
			want:   true,
		},
		{
			name:   "domains write all scope allowed",
			access: &middleware.AdminAccess{Permissions: []string{rbac.PermDomainsWrite}, DomainScope: rbac.DomainScopeAll},
			want:   true,
		},
		{
			name:   "domains write selected scope denied",
			access: &middleware.AdminAccess{Permissions: []string{rbac.PermDomainsWrite}, DomainScope: rbac.DomainScopeSelected},
			want:   false,
		},
		{
			name:   "system manage selected scope allowed",
			access: &middleware.AdminAccess{Permissions: []string{rbac.PermSystemManage}, DomainScope: rbac.DomainScopeSelected},
			want:   true,
		},
		{
			name:   "domains read only denied",
			access: &middleware.AdminAccess{Permissions: []string{rbac.PermDomainsRead}, DomainScope: rbac.DomainScopeAll},
			want:   false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/dns/credentials", nil)
			c.Set(middleware.ContextAdminAccess, tc.access)
			got := requirePlatformDNSCredentialWriteAccess(c)
			if got != tc.want {
				t.Fatalf("got %v, want %v (status=%d)", got, tc.want, w.Code)
			}
		})
	}
}

func TestDNSWorkflowDeploymentPreflightHandler(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	h := &DeploymentPreflightHandler{
		Hostname: "mail.example.com",
		Resolver: &stubPreflightResolver{
			ips:  map[string][]net.IP{"mail.example.com": {net.ParseIP("192.0.2.10")}},
			ptrs: map[string][]string{"192.0.2.10": {"mail.example.com."}},
		},
		Agent: &stubCertAgent{trusted: true},
	}
	r.GET("/api/v1/system/deployment-preflight", func(c *gin.Context) {
		c.Set(middleware.ContextTenantID, int64(1))
		h.Get(c)
	})

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/system/deployment-preflight", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var body struct {
		Hostname         string   `json:"hostname"`
		HostnameARecords []string `json:"hostname_a_records"`
		PTRRecords       []string `json:"ptr_records"`
		TLSReady         bool     `json:"tls_ready"`
		NeedsOnboarding  bool     `json:"needs_onboarding"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Hostname != "mail.example.com" || len(body.HostnameARecords) != 1 || body.HostnameARecords[0] != "192.0.2.10" {
		t.Fatalf("unexpected A records: %+v", body)
	}
	if len(body.PTRRecords) != 1 || body.PTRRecords[0] != "mail.example.com." {
		t.Fatalf("unexpected PTR records: %+v", body)
	}
	if !body.TLSReady || !body.NeedsOnboarding {
		t.Fatalf("unexpected readiness flags: %+v", body)
	}
}

func TestDNSWorkflowPreflightRBAC(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &DNSPlanHandler{
		Service: &onboarding.Service{Pool: &db.Pool{}},
	}
	r := gin.New()
	r.PUT("/domains/:id/dns/credentials", func(c *gin.Context) {
		c.Set(middleware.ContextTenantID, int64(1))
		c.Set(middleware.ContextUserID, int64(2))
		c.Set(middleware.ContextAdminAccess, &middleware.AdminAccess{
			Permissions: []string{rbac.PermDomainsRead},
			DomainScope: rbac.DomainScopeAll,
		})
		h.Preflight(c)
	}, func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPut, "/domains/10/dns/credentials", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for missing domains:write, got %d: %s", w.Code, w.Body.String())
	}
}
