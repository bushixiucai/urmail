package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/bushixiucai/urmail/internal/agentd"
	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
	"github.com/bushixiucai/urmail/internal/store"
)

type stubQueueReader struct {
	snap agentd.QueueSnapshot
}

func (s stubQueueReader) QueueSnapshot(context.Context) (agentd.QueueSnapshot, error) {
	return s.snap, nil
}

type stubAgentStatusReader struct {
	status agentd.ApplyStatus
	err    error
}

func (s stubAgentStatusReader) ApplyStatus(context.Context) (agentd.ApplyStatus, error) {
	return s.status, s.err
}

func TestConsoleReadAgentStatusWrappedAndRPCFallback(t *testing.T) {
	t.Run("wrapped applyManifest JSON", func(t *testing.T) {
		tmpDir := t.TempDir()
		manifestPath := filepath.Join(tmpDir, "manifest.json")
		now := time.Now().UTC().Truncate(time.Second)
		raw, err := json.Marshal(struct {
			Status agentd.ApplyStatus `json:"status"`
		}{
			Status: agentd.ApplyStatus{
				Desired:   "gen-99",
				Applied:   "gen-99",
				AppliedAt: now,
				Ready:     true,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(manifestPath, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		h := &ConsoleHandler{ManifestPath: manifestPath}
		got := h.readAgentStatus(t.Context())
		if got.Status != "synced" || got.DesiredGeneration != "gen-99" || got.AppliedGeneration != "gen-99" || !got.Ready {
			t.Fatalf("unexpected wrapped status: %#v", got)
		}
	})

	t.Run("RPC fallback when manifest unreadable", func(t *testing.T) {
		h := &ConsoleHandler{
			ManifestPath: filepath.Join(t.TempDir(), "missing-manifest.json"),
			Agent: stubAgentStatusReader{
				status: agentd.ApplyStatus{
					Desired: "gen-101",
					Applied: "gen-100",
					Ready:   false,
				},
			},
		}
		got := h.readAgentStatus(t.Context())
		if got.Status != "pending" || got.DesiredGeneration != "gen-101" || got.AppliedGeneration != "gen-100" {
			t.Fatalf("unexpected RPC fallback status: %#v", got)
		}
	})
}

func TestConsoleOverviewAgentManifestAndRBAC(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tmpDir := t.TempDir()
	manifestPath := filepath.Join(tmpDir, "manifest.json")
	raw, _ := json.Marshal(agentd.ApplyStatus{
		Desired:   "gen-42",
		Applied:   "gen-42",
		AppliedAt: time.Now().UTC(),
		Ready:     true,
	})
	if err := os.WriteFile(manifestPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	h := &ConsoleHandler{
		Version:      "1.2.3",
		DevMode:      true,
		ManifestPath: manifestPath,
		Queue: stubQueueReader{snap: agentd.QueueSnapshot{
			Entries: []agentd.QueueEntry{{QueueID: "Q1234"}},
		}},
	}

	// Case 1: mail_admin without delivery:read or admins:read
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/console/overview", nil)
	c.Set(middleware.ContextTenantID, int64(1))
	c.Set(middleware.ContextAdminAccess, &middleware.AdminAccess{
		RolePreset:  rbac.PresetMailAdmin,
		Permissions: []string{rbac.PermDomainsRead},
	})
	h.Overview(c)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	platform := resp["platform"].(map[string]any)
	agent := platform["agent"].(map[string]any)
	if agent["status"] != "synced" || agent["desired_generation"] != "gen-42" {
		t.Fatalf("unexpected agent status: %#v", agent)
	}
	health := resp["health"].(map[string]any)
	if _, hasDelivery := health["delivery_24h"]; hasDelivery {
		t.Fatalf("delivery_24h should be omitted without delivery:read")
	}

	// Case 2: super_admin sees delivery_24h and queue_depth
	w2 := httptest.NewRecorder()
	c2, _ := gin.CreateTestContext(w2)
	c2.Request = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/console/overview", nil)
	c2.Set(middleware.ContextTenantID, int64(1))
	c2.Set(middleware.ContextAdminAccess, &middleware.AdminAccess{
		RolePreset:   rbac.PresetSuperAdmin,
		IsSuperAdmin: true,
	})
	h.Overview(c2)
	if w2.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w2.Code)
	}
	var resp2 map[string]any
	if err := json.Unmarshal(w2.Body.Bytes(), &resp2); err != nil {
		t.Fatal(err)
	}
	health2 := resp2["health"].(map[string]any)
	if health2["queue_depth"] != float64(1) {
		t.Fatalf("expected queue_depth=1, got %#v", health2["queue_depth"])
	}
}

func TestConsoleSearchRequiresTenantContext(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &ConsoleHandler{}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/console/search?q=example", nil)
	h.Search(c)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", w.Code)
	}
}

type consoleSearchDBTX struct {
	domains   []store.ListDomainsByTenantRow
	mailboxes []store.Mailboxes
}

func (db *consoleSearchDBTX) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, errors.New("unexpected Exec")
}

func (db *consoleSearchDBTX) Query(_ context.Context, sql string, _ ...any) (pgx.Rows, error) {
	switch {
	case strings.Contains(sql, "ListDomainsByTenant"):
		rows := make([][]any, 0, len(db.domains))
		for _, d := range db.domains {
			rows = append(rows, []any{
				d.ID, d.TenantID, d.Fqdn, d.Mode, d.Status, d.DnsProvider, d.ProviderRef,
				d.VerificationToken, d.VerifiedAt, d.MxHost, d.TlsMode, d.DkimSelector,
				d.DkimPrivateKey, d.CreatedAt, d.VerificationIssuedAt, d.VerificationExpiresAt,
				d.ProvisioningState, d.DnsExplicit,
			})
		}
		return &fakePGXRows{rows: rows}, nil
	case strings.Contains(sql, "ListMailboxesByTenant"):
		rows := make([][]any, 0, len(db.mailboxes))
		for _, m := range db.mailboxes {
			rows = append(rows, []any{
				m.ID, m.TenantID, m.DomainID, m.LocalPart, m.Address, m.DisplayName,
				m.PasswordHash, m.QuotaBytes, m.Status, m.SendEnabled, m.SieveScript,
				m.CreatedAt, m.BytesUsed, m.UsageMeasuredAt, m.UsageError,
				m.PasswordVersion, m.PasswordRevokePending, m.SieveMode,
			})
		}
		return &fakePGXRows{rows: rows}, nil
	default:
		return &fakePGXRows{}, nil
	}
}

func (db *consoleSearchDBTX) QueryRow(context.Context, string, ...any) pgx.Row {
	return fakePGXRow{err: pgx.ErrNoRows}
}

type fakePGXRow struct {
	err error
}

func (r fakePGXRow) Scan(...any) error { return r.err }

type fakePGXRows struct {
	rows [][]any
	idx  int
}

func (r *fakePGXRows) Close()                                       {}
func (r *fakePGXRows) Err() error                                   { return nil }
func (r *fakePGXRows) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (r *fakePGXRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (r *fakePGXRows) RawValues() [][]byte                          { return nil }
func (r *fakePGXRows) Conn() *pgx.Conn                              { return nil }
func (r *fakePGXRows) TypeMap() *pgtype.Map                         { return nil }
func (r *fakePGXRows) Values() ([]any, error)                       { return nil, nil }

func (r *fakePGXRows) Next() bool {
	if r.idx >= len(r.rows) {
		return false
	}
	r.idx++
	return true
}

func (r *fakePGXRows) Scan(dest ...any) error {
	row := r.rows[r.idx-1]
	for i := range dest {
		switch d := dest[i].(type) {
		case *int64:
			*d = row[i].(int64)
		case *string:
			*d = row[i].(string)
		case *bool:
			*d = row[i].(bool)
		case *pgtype.Text:
			*d = row[i].(pgtype.Text)
		case *pgtype.Int8:
			*d = row[i].(pgtype.Int8)
		case *pgtype.Timestamptz:
			*d = row[i].(pgtype.Timestamptz)
		}
	}
	return nil
}

func TestConsoleSearchRBACDomainScopeAndQuery(t *testing.T) {
	gin.SetMode(gin.TestMode)

	db := &consoleSearchDBTX{
		domains: []store.ListDomainsByTenantRow{
			{ID: 10, TenantID: 1, Fqdn: "alpha.example.test", Status: "active", ProvisioningState: "ready"},
			{ID: 20, TenantID: 1, Fqdn: "beta.example.test", Status: "active", ProvisioningState: "ready"},
		},
		mailboxes: []store.Mailboxes{
			{ID: 101, TenantID: 1, DomainID: 10, Address: "alice@alpha.example.test", DisplayName: pgtype.Text{String: "Alice Ops", Valid: true}, Status: "active"},
			{ID: 102, TenantID: 1, DomainID: 20, Address: "alice@beta.example.test", DisplayName: pgtype.Text{String: "Alice Beta", Valid: true}, Status: "active"},
			{ID: 103, TenantID: 1, DomainID: 10, Address: "bob@alpha.example.test", DisplayName: pgtype.Text{String: "Bob Support", Valid: true}, Status: "active"},
		},
	}
	h := &ConsoleHandler{Store: store.New(db)}

	runSearch := func(query string, access *middleware.AdminAccess) (int, []map[string]any, []map[string]any) {
		t.Helper()
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/console/search"+query, nil)
		c.Set(middleware.ContextTenantID, int64(1))
		if access != nil {
			c.Set(middleware.ContextAdminAccess, access)
		}
		h.Search(c)
		var body struct {
			Domains   []map[string]any `json:"domains"`
			Mailboxes []map[string]any `json:"mailboxes"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal response: %v (body=%s)", err, w.Body.String())
		}
		return w.Code, body.Domains, body.Mailboxes
	}

	t.Run("domains:read only omits mailboxes", func(t *testing.T) {
		code, domains, mailboxes := runSearch("", &middleware.AdminAccess{
			Permissions: []string{rbac.PermDomainsRead},
			DomainScope: rbac.DomainScopeAll,
		})
		if code != http.StatusOK || len(domains) != 2 || len(mailboxes) != 0 {
			t.Fatalf("code=%d domains=%d mailboxes=%d", code, len(domains), len(mailboxes))
		}
	})

	t.Run("mailboxes:read only omits domains", func(t *testing.T) {
		code, domains, mailboxes := runSearch("", &middleware.AdminAccess{
			Permissions: []string{rbac.PermMailboxesRead},
			DomainScope: rbac.DomainScopeAll,
		})
		if code != http.StatusOK || len(domains) != 0 || len(mailboxes) != 3 {
			t.Fatalf("code=%d domains=%d mailboxes=%d", code, len(domains), len(mailboxes))
		}
	})

	t.Run("aliases:read only returns empty results", func(t *testing.T) {
		code, domains, mailboxes := runSearch("", &middleware.AdminAccess{
			Permissions: []string{rbac.PermAliasesRead},
			DomainScope: rbac.DomainScopeAll,
		})
		if code != http.StatusOK || len(domains) != 0 || len(mailboxes) != 0 {
			t.Fatalf("code=%d domains=%d mailboxes=%d", code, len(domains), len(mailboxes))
		}
	})

	t.Run("empty permissions returns empty results", func(t *testing.T) {
		code, domains, mailboxes := runSearch("?q=alpha", &middleware.AdminAccess{
			Permissions: nil,
			DomainScope: rbac.DomainScopeAll,
		})
		if code != http.StatusOK || len(domains) != 0 || len(mailboxes) != 0 {
			t.Fatalf("code=%d domains=%d mailboxes=%d", code, len(domains), len(mailboxes))
		}
	})

	t.Run("domain_scope selected isolates domains and mailboxes", func(t *testing.T) {
		code, domains, mailboxes := runSearch("", &middleware.AdminAccess{
			Permissions:      []string{rbac.PermDomainsRead, rbac.PermMailboxesRead},
			DomainScope:      rbac.DomainScopeSelected,
			AllowedDomainIDs: []int64{10},
		})
		if code != http.StatusOK {
			t.Fatalf("expected 200, got %d", code)
		}
		if len(domains) != 1 || domains[0]["fqdn"] != "alpha.example.test" {
			t.Fatalf("unexpected domains: %#v", domains)
		}
		if len(mailboxes) != 2 {
			t.Fatalf("expected 2 mailboxes in domain 10, got %#v", mailboxes)
		}
		for _, m := range mailboxes {
			addr, _ := m["address"].(string)
			if strings.Contains(addr, "beta.example.test") {
				t.Fatalf("out-of-scope mailbox leaked: %s", addr)
			}
		}
	})

	t.Run("query matches address display_name and fqdn with trimming", func(t *testing.T) {
		code, domains, mailboxes := runSearch("?q=%20SUPPORT%20", &middleware.AdminAccess{
			IsSuperAdmin: true,
			DomainScope:  rbac.DomainScopeAll,
		})
		if code != http.StatusOK || len(domains) != 0 || len(mailboxes) != 1 {
			t.Fatalf("code=%d domains=%#v mailboxes=%#v", code, domains, mailboxes)
		}
		if mailboxes[0]["address"] != "bob@alpha.example.test" {
			t.Fatalf("unexpected mailbox: %#v", mailboxes[0])
		}

		code2, domains2, mailboxes2 := runSearch("?q=beta.example&limit=1", &middleware.AdminAccess{
			IsSuperAdmin: true,
			DomainScope:  rbac.DomainScopeAll,
		})
		if code2 != http.StatusOK || len(domains2) != 1 || domains2[0]["fqdn"] != "beta.example.test" || len(mailboxes2) != 1 {
			t.Fatalf("code=%d domains=%#v mailboxes=%#v", code2, domains2, mailboxes2)
		}
	})
}
