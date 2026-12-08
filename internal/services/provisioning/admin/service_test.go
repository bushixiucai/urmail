package admin

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/principal"
)

type memStore struct {
	mu        sync.Mutex
	nextID    int64
	tenants   map[int64]Tenant
	domains   map[int64]Domain
	mailboxes map[int64]Mailbox
	aliases   map[int64]Alias
}

func newMemStore() *memStore {
	return &memStore{
		tenants:   make(map[int64]Tenant),
		domains:   make(map[int64]Domain),
		mailboxes: make(map[int64]Mailbox),
		aliases:   make(map[int64]Alias),
	}
}

func (m *memStore) allocID() int64 {
	m.nextID++
	return m.nextID
}

func (m *memStore) CreateTenant(_ context.Context, t Tenant) (Tenant, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, existing := range m.tenants {
		if existing.BrandID == t.BrandID && existing.Slug == t.Slug {
			return Tenant{}, ErrConflict
		}
	}
	t.ID = m.allocID()
	t.ETag = FormatETag("tenant", t.ID, t.Version)
	m.tenants[t.ID] = t
	return t, nil
}

func (m *memStore) GetTenant(_ context.Context, tenantID int64) (Tenant, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tenants[tenantID]
	if !ok {
		return Tenant{}, ErrNotFound
	}
	return t, nil
}

func (m *memStore) ListTenants(_ context.Context, afterID int64, limit int) ([]Tenant, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Tenant
	for _, t := range m.tenants {
		if t.ID > afterID {
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *memStore) UpdateTenant(_ context.Context, t Tenant, expectedETag string) (Tenant, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.tenants[t.ID]
	if !ok {
		return Tenant{}, ErrNotFound
	}
	if cur.ETag != expectedETag {
		return Tenant{}, ErrETagMismatch
	}
	t.ETag = FormatETag("tenant", t.ID, t.Version)
	m.tenants[t.ID] = t
	return t, nil
}

func (m *memStore) CreateDomain(_ context.Context, d Domain) (Domain, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, existing := range m.domains {
		if existing.FQDN == d.FQDN {
			return Domain{}, ErrConflict
		}
	}
	d.ID = m.allocID()
	d.ETag = FormatETag("domain", d.ID, d.Version)
	m.domains[d.ID] = d
	return d, nil
}

func (m *memStore) GetDomain(_ context.Context, tenantID, domainID int64) (Domain, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.domains[domainID]
	if !ok || d.TenantID != tenantID {
		return Domain{}, ErrNotFound
	}
	return d, nil
}

func (m *memStore) ListDomains(_ context.Context, tenantID, afterID int64, limit int) ([]Domain, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Domain
	for _, d := range m.domains {
		if d.TenantID == tenantID && d.ID > afterID {
			out = append(out, d)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *memStore) UpdateDomain(_ context.Context, d Domain, expectedETag string) (Domain, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.domains[d.ID]
	if !ok || cur.TenantID != d.TenantID {
		return Domain{}, ErrNotFound
	}
	if cur.ETag != expectedETag {
		return Domain{}, ErrETagMismatch
	}
	d.ETag = FormatETag("domain", d.ID, d.Version)
	m.domains[d.ID] = d
	return d, nil
}

func (m *memStore) CreateMailbox(_ context.Context, mb Mailbox) (Mailbox, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, existing := range m.mailboxes {
		if existing.Address == mb.Address {
			return Mailbox{}, ErrConflict
		}
	}
	mb.ID = m.allocID()
	mb.ETag = FormatETag("mailbox", mb.ID, mb.Version)
	m.mailboxes[mb.ID] = mb
	return mb, nil
}

func (m *memStore) GetMailbox(_ context.Context, tenantID, mailboxID int64) (Mailbox, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	mb, ok := m.mailboxes[mailboxID]
	if !ok || mb.TenantID != tenantID {
		return Mailbox{}, ErrNotFound
	}
	return mb, nil
}

func (m *memStore) ListMailboxes(_ context.Context, tenantID, afterID int64, limit int) ([]Mailbox, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Mailbox
	for _, mb := range m.mailboxes {
		if mb.TenantID == tenantID && mb.ID > afterID {
			out = append(out, mb)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *memStore) UpdateMailbox(_ context.Context, mb Mailbox, expectedETag string) (Mailbox, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.mailboxes[mb.ID]
	if !ok || cur.TenantID != mb.TenantID {
		return Mailbox{}, ErrNotFound
	}
	if cur.ETag != expectedETag {
		return Mailbox{}, ErrETagMismatch
	}
	mb.ETag = FormatETag("mailbox", mb.ID, mb.Version)
	m.mailboxes[mb.ID] = mb
	return mb, nil
}

func (m *memStore) DeleteMailbox(_ context.Context, tenantID, mailboxID int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	mb, ok := m.mailboxes[mailboxID]
	if !ok || mb.TenantID != tenantID {
		return ErrNotFound
	}
	delete(m.mailboxes, mailboxID)
	return nil
}

func (m *memStore) CreateAlias(_ context.Context, a Alias) (Alias, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a.ID = m.allocID()
	a.ETag = FormatETag("alias", a.ID, a.Version)
	m.aliases[a.ID] = a
	return a, nil
}

func (m *memStore) ListAliases(_ context.Context, tenantID, afterID int64, limit int) ([]Alias, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Alias
	for _, a := range m.aliases {
		if a.TenantID == tenantID && a.ID > afterID {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *memStore) DeleteAlias(_ context.Context, tenantID, aliasID int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.aliases[aliasID]
	if !ok || a.TenantID != tenantID {
		return ErrNotFound
	}
	delete(m.aliases, aliasID)
	return nil
}

type stubDNSVerifier struct {
	ok  bool
	err error
}

func (v stubDNSVerifier) VerifyDomainDNS(_ context.Context, _, _ string) (bool, error) {
	return v.ok, v.err
}

func platformPrincipal(scopes ...string) principal.Principal {
	return principal.Principal{
		Role:   principal.RolePlatformAdmin,
		Scopes: scopes,
	}
}

func tenantPrincipal(tenantID int64, scopes ...string) principal.Principal {
	return principal.Principal{
		TenantID: tenantID,
		Role:     "admin",
		Scopes:   scopes,
	}
}

func TestTenantCursorPagination(t *testing.T) {
	ctx := context.Background()
	svc, err := New(newMemStore(), WithClock(func() time.Time { return time.Unix(1700000000, 0).UTC() }))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	plat := platformPrincipal(ScopeTenantsWrite, ScopeTenantsRead)

	for _, slug := range []string{"alpha", "beta", "gamma", "delta", "epsilon"} {
		if _, err := svc.CreateTenant(ctx, plat, CreateTenantInput{
			BrandID:    1,
			Name:       slug,
			Slug:       slug,
			QuotaBytes: 1024,
		}); err != nil {
			t.Fatalf("CreateTenant(%s): %v", slug, err)
		}
	}

	page1, err := svc.ListTenants(ctx, plat, PageRequest{Limit: 2})
	if err != nil {
		t.Fatalf("ListTenants page1: %v", err)
	}
	if len(page1.Items) != 2 || !page1.Page.HasMore || page1.Page.NextCursor == "" {
		t.Fatalf("unexpected page1: %+v", page1)
	}

	page2, err := svc.ListTenants(ctx, plat, PageRequest{Cursor: page1.Page.NextCursor, Limit: 2})
	if err != nil {
		t.Fatalf("ListTenants page2: %v", err)
	}
	if len(page2.Items) != 2 || !page2.Page.HasMore || page2.Page.NextCursor == "" {
		t.Fatalf("unexpected page2: %+v", page2)
	}

	page3, err := svc.ListTenants(ctx, plat, PageRequest{Cursor: page2.Page.NextCursor, Limit: 2})
	if err != nil {
		t.Fatalf("ListTenants page3: %v", err)
	}
	if len(page3.Items) != 1 || page3.Page.HasMore || page3.Page.NextCursor != "" {
		t.Fatalf("unexpected page3: %+v", page3)
	}

	got := make([]string, 0, len(page1.Items)+len(page2.Items)+len(page3.Items))
	for _, it := range append(append(page1.Items, page2.Items...), page3.Items...) {
		got = append(got, it.Slug)
	}
	want := []string{"alpha", "beta", "gamma", "delta", "epsilon"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("slug[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestETagMismatchConflict(t *testing.T) {
	ctx := context.Background()
	svc, err := New(newMemStore())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	plat := platformPrincipal(ScopeTenantsWrite, ScopeTenantsRead)

	ten, err := svc.CreateTenant(ctx, plat, CreateTenantInput{
		BrandID:    1,
		Name:       "Acme",
		Slug:       "acme",
		QuotaBytes: 1000,
	})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}

	updated, err := svc.UpdateTenantQuota(ctx, plat, UpdateTenantQuotaInput{
		TenantID:   ten.ID,
		QuotaBytes: 2000,
		ETag:       ten.ETag,
	})
	if err != nil {
		t.Fatalf("UpdateTenantQuota: %v", err)
	}
	if updated.ETag == ten.ETag {
		t.Fatalf("expected ETag to rotate after update")
	}

	// Stale ETag must fail with ErrETagMismatch.
	if _, err := svc.SuspendTenant(ctx, plat, TenantStateChangeInput{
		TenantID: ten.ID,
		ETag:     ten.ETag,
	}); !errors.Is(err, ErrETagMismatch) {
		t.Fatalf("SuspendTenant stale ETag err = %v, want ErrETagMismatch", err)
	}

	// Valid ETag succeeds for suspend and resume.
	suspended, err := svc.SuspendTenant(ctx, plat, TenantStateChangeInput{
		TenantID: ten.ID,
		ETag:     updated.ETag,
	})
	if err != nil || suspended.Status != TenantStatusSuspended {
		t.Fatalf("SuspendTenant: got (%+v, %v)", suspended, err)
	}
	resumed, err := svc.ResumeTenant(ctx, plat, TenantStateChangeInput{
		TenantID: ten.ID,
		ETag:     suspended.ETag,
	})
	if err != nil || resumed.Status != TenantStatusActive {
		t.Fatalf("ResumeTenant: got (%+v, %v)", resumed, err)
	}

	// Mailbox ETag conflict check.
	tp := tenantPrincipal(ten.ID, ScopeDomainsWrite, ScopeMailboxesWrite)
	dom, err := svc.CreateDomain(ctx, tp, CreateDomainInput{TenantID: ten.ID, FQDN: "acme.test"})
	if err != nil {
		t.Fatalf("CreateDomain: %v", err)
	}
	mb, err := svc.CreateMailbox(ctx, tp, CreateMailboxInput{
		TenantID:    ten.ID,
		DomainID:    dom.ID,
		LocalPart:   "alice",
		DisplayName: "Alice",
		QuotaBytes:  512,
		SendEnabled: true,
	})
	if err != nil {
		t.Fatalf("CreateMailbox: %v", err)
	}
	newName := "Alice Updated"
	mb2, err := svc.UpdateMailbox(ctx, tp, UpdateMailboxInput{
		TenantID:    ten.ID,
		MailboxID:   mb.ID,
		DisplayName: &newName,
		ETag:        mb.ETag,
	})
	if err != nil {
		t.Fatalf("UpdateMailbox: %v", err)
	}
	if _, err := svc.UpdateMailbox(ctx, tp, UpdateMailboxInput{
		TenantID:    ten.ID,
		MailboxID:   mb.ID,
		DisplayName: &newName,
		ETag:        mb.ETag,
	}); !errors.Is(err, ErrETagMismatch) {
		t.Fatalf("UpdateMailbox stale ETag err = %v, want ErrETagMismatch", err)
	}
	if mb2.DisplayName != newName {
		t.Fatalf("DisplayName = %q, want %q", mb2.DisplayName, newName)
	}
}

func TestCrossTenantAndMissingScopeRejection(t *testing.T) {
	ctx := context.Background()
	svc, err := New(newMemStore())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	plat := platformPrincipal(ScopeTenantsWrite)
	t1, err := svc.CreateTenant(ctx, plat, CreateTenantInput{BrandID: 1, Name: "T1", Slug: "t1", QuotaBytes: 100})
	if err != nil {
		t.Fatalf("CreateTenant T1: %v", err)
	}
	t2, err := svc.CreateTenant(ctx, plat, CreateTenantInput{BrandID: 1, Name: "T2", Slug: "t2", QuotaBytes: 100})
	if err != nil {
		t.Fatalf("CreateTenant T2: %v", err)
	}

	// Non-platform principal cannot call platform ops.
	t1Admin := tenantPrincipal(t1.ID, ScopeTenantsWrite, ScopeDomainsWrite, ScopeMailboxesWrite, ScopeAliasesWrite, ScopeDirectorySync)
	if _, err := svc.CreateTenant(ctx, t1Admin, CreateTenantInput{BrandID: 1, Name: "T3", Slug: "t3"}); !errors.Is(err, principal.ErrPlatformRequired) {
		t.Fatalf("CreateTenant by tenant principal err = %v, want ErrPlatformRequired", err)
	}

	// Cross-tenant rejection on domain, mailbox, alias, directory sync.
	if _, err := svc.CreateDomain(ctx, t1Admin, CreateDomainInput{TenantID: t2.ID, FQDN: "t2.test"}); !errors.Is(err, principal.ErrTenantMismatch) {
		t.Fatalf("cross-tenant CreateDomain err = %v, want ErrTenantMismatch", err)
	}
	if _, err := svc.ListMailboxes(ctx, t1Admin, t2.ID, PageRequest{}); !errors.Is(err, principal.ErrTenantMismatch) {
		t.Fatalf("cross-tenant ListMailboxes err = %v, want ErrTenantMismatch", err)
	}
	if _, err := svc.CreateAlias(ctx, t1Admin, CreateAliasInput{TenantID: t2.ID, DomainID: 1, LocalPart: "info", Target: "a@t2.test"}); !errors.Is(err, principal.ErrTenantMismatch) {
		t.Fatalf("cross-tenant CreateAlias err = %v, want ErrTenantMismatch", err)
	}
	if _, err := svc.SyncDirectory(ctx, t1Admin, SyncDirectoryInput{TenantID: t2.ID, DomainID: 1}); !errors.Is(err, principal.ErrTenantMismatch) {
		t.Fatalf("cross-tenant SyncDirectory err = %v, want ErrTenantMismatch", err)
	}

	// Missing scope rejection.
	platNoScope := platformPrincipal(ScopeTenantsRead)
	if _, err := svc.CreateTenant(ctx, platNoScope, CreateTenantInput{BrandID: 1, Name: "T3", Slug: "t3"}); !errors.Is(err, ErrForbiddenScope) {
		t.Fatalf("CreateTenant missing scope err = %v, want ErrForbiddenScope", err)
	}
	t1ReadOnly := tenantPrincipal(t1.ID, ScopeDomainsRead, ScopeMailboxesRead, ScopeAliasesRead)
	if _, err := svc.CreateDomain(ctx, t1ReadOnly, CreateDomainInput{TenantID: t1.ID, FQDN: "t1.test"}); !errors.Is(err, ErrForbiddenScope) {
		t.Fatalf("CreateDomain missing scope err = %v, want ErrForbiddenScope", err)
	}
	if _, err := svc.CreateMailbox(ctx, t1ReadOnly, CreateMailboxInput{TenantID: t1.ID, DomainID: 1, LocalPart: "bob"}); !errors.Is(err, ErrForbiddenScope) {
		t.Fatalf("CreateMailbox missing scope err = %v, want ErrForbiddenScope", err)
	}
	if _, err := svc.CreateAlias(ctx, t1ReadOnly, CreateAliasInput{TenantID: t1.ID, DomainID: 1, LocalPart: "sales", Target: "bob@t1.test"}); !errors.Is(err, ErrForbiddenScope) {
		t.Fatalf("CreateAlias missing scope err = %v, want ErrForbiddenScope", err)
	}
	if _, err := svc.SyncDirectory(ctx, t1ReadOnly, SyncDirectoryInput{TenantID: t1.ID, DomainID: 1}); !errors.Is(err, ErrForbiddenScope) {
		t.Fatalf("SyncDirectory missing scope err = %v, want ErrForbiddenScope", err)
	}
}

func TestDomainVerifyAliasAndSyncDirectory(t *testing.T) {
	ctx := context.Background()
	svc, err := New(newMemStore(), WithDNSVerifier(stubDNSVerifier{ok: true}))
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	plat := platformPrincipal(ScopeTenantsWrite)
	ten, err := svc.CreateTenant(ctx, plat, CreateTenantInput{BrandID: 1, Name: "Corp", Slug: "corp", QuotaBytes: 10000})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	tp := tenantPrincipal(ten.ID, ScopeDomainsWrite, ScopeMailboxesWrite, ScopeAliasesWrite, ScopeDirectorySync)

	dom, err := svc.CreateDomain(ctx, tp, CreateDomainInput{TenantID: ten.ID, FQDN: "corp.example"})
	if err != nil {
		t.Fatalf("CreateDomain: %v", err)
	}
	verified, err := svc.VerifyDomain(ctx, tp, VerifyDomainInput{TenantID: ten.ID, DomainID: dom.ID, ETag: dom.ETag})
	if err != nil || verified.Status != DomainStatusActive || verified.VerifiedAt == nil {
		t.Fatalf("VerifyDomain: got (%+v, %v)", verified, err)
	}

	// Alias CRUD
	al, err := svc.CreateAlias(ctx, tp, CreateAliasInput{
		TenantID:  ten.ID,
		DomainID:  dom.ID,
		LocalPart: "support",
		Target:    "alice@corp.example",
		Kind:      AliasKindAlias,
		Active:    true,
	})
	if err != nil {
		t.Fatalf("CreateAlias: %v", err)
	}
	aliases, err := svc.ListAliases(ctx, tp, ten.ID, PageRequest{})
	if err != nil || len(aliases.Items) != 1 || aliases.Items[0].ID != al.ID {
		t.Fatalf("ListAliases: got (%+v, %v)", aliases, err)
	}
	if err := svc.DeleteAlias(ctx, tp, ten.ID, al.ID); err != nil {
		t.Fatalf("DeleteAlias: %v", err)
	}

	// Initial directory sync creates 2 mailboxes.
	res1, err := svc.SyncDirectory(ctx, tp, SyncDirectoryInput{
		TenantID: ten.ID,
		DomainID: dom.ID,
		Entries: []DirectoryEntry{
			{LocalPart: "alice", DisplayName: "Alice", QuotaBytes: 1024, Active: true},
			{LocalPart: "bob", DisplayName: "Bob", QuotaBytes: 1024, Active: true},
		},
	})
	if err != nil {
		t.Fatalf("SyncDirectory 1: %v", err)
	}
	if res1.Created != 2 || res1.Updated != 0 || res1.Disabled != 0 || res1.Unchanged != 0 {
		t.Fatalf("unexpected SyncDirectory 1 result: %+v", res1)
	}

	// Second sync: alice unchanged, bob updated, charlie created, none disabled yet.
	// Third sync with DisableMissing=true without bob disables bob.
	res2, err := svc.SyncDirectory(ctx, tp, SyncDirectoryInput{
		TenantID:       ten.ID,
		DomainID:       dom.ID,
		DisableMissing: true,
		Entries: []DirectoryEntry{
			{LocalPart: "alice", DisplayName: "Alice", QuotaBytes: 1024, Active: true},
			{LocalPart: "charlie", DisplayName: "Charlie", QuotaBytes: 2048, Active: true},
		},
	})
	if err != nil {
		t.Fatalf("SyncDirectory 2: %v", err)
	}
	if res2.Created != 1 || res2.Unchanged != 1 || res2.Disabled != 1 {
		t.Fatalf("unexpected SyncDirectory 2 result: %+v", res2)
	}
}

func TestSelectedDomainScopeEnforcement(t *testing.T) {
	ctx := context.Background()
	svc, err := New(newMemStore(), WithDNSVerifier(stubDNSVerifier{ok: true}))
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	plat := platformPrincipal(ScopeTenantsWrite)
	ten, err := svc.CreateTenant(ctx, plat, CreateTenantInput{BrandID: 1, Name: "Corp", Slug: "corp", QuotaBytes: 10000})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	fullAdmin := tenantPrincipal(ten.ID, ScopeDomainsWrite, ScopeMailboxesWrite, ScopeAliasesWrite, ScopeDirectorySync)
	d1, err := svc.CreateDomain(ctx, fullAdmin, CreateDomainInput{TenantID: ten.ID, FQDN: "d1.example"})
	if err != nil {
		t.Fatalf("CreateDomain d1: %v", err)
	}
	d2, err := svc.CreateDomain(ctx, fullAdmin, CreateDomainInput{TenantID: ten.ID, FQDN: "d2.example"})
	if err != nil {
		t.Fatalf("CreateDomain d2: %v", err)
	}
	m1, err := svc.CreateMailbox(ctx, fullAdmin, CreateMailboxInput{TenantID: ten.ID, DomainID: d1.ID, LocalPart: "a1", QuotaBytes: 100})
	if err != nil {
		t.Fatalf("CreateMailbox m1: %v", err)
	}
	m2, err := svc.CreateMailbox(ctx, fullAdmin, CreateMailboxInput{TenantID: ten.ID, DomainID: d2.ID, LocalPart: "a2", QuotaBytes: 100})
	if err != nil {
		t.Fatalf("CreateMailbox m2: %v", err)
	}
	al1, err := svc.CreateAlias(ctx, fullAdmin, CreateAliasInput{TenantID: ten.ID, DomainID: d1.ID, LocalPart: "s1", Target: "a1@d1.example", Kind: AliasKindAlias, Active: true})
	if err != nil {
		t.Fatalf("CreateAlias al1: %v", err)
	}
	al2, err := svc.CreateAlias(ctx, fullAdmin, CreateAliasInput{TenantID: ten.ID, DomainID: d2.ID, LocalPart: "s2", Target: "a2@d2.example", Kind: AliasKindAlias, Active: true})
	if err != nil {
		t.Fatalf("CreateAlias al2: %v", err)
	}

	scoped := principal.Principal{
		TenantID:         ten.ID,
		UserID:           42,
		Role:             "admin",
		DomainScope:      "selected",
		AllowedDomainIDs: []int64{d1.ID},
		Scopes:           []string{ScopeDomainsRead, ScopeDomainsWrite, ScopeMailboxesRead, ScopeMailboxesWrite, ScopeAliasesRead, ScopeAliasesWrite, ScopeDirectorySync},
	}

	// CreateDomain and SyncDirectory must be rejected with ErrForbidden.
	if _, err := svc.CreateDomain(ctx, scoped, CreateDomainInput{TenantID: ten.ID, FQDN: "d3.example"}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("CreateDomain scoped err = %v, want ErrForbidden", err)
	}
	if _, err := svc.SyncDirectory(ctx, scoped, SyncDirectoryInput{TenantID: ten.ID, DomainID: d1.ID}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("SyncDirectory scoped err = %v, want ErrForbidden", err)
	}

	// ListDomains, ListMailboxes, ListAliases must filter to d1 only.
	doms, err := svc.ListDomains(ctx, scoped, ten.ID, PageRequest{})
	if err != nil || len(doms.Items) != 1 || doms.Items[0].ID != d1.ID {
		t.Fatalf("ListDomains scoped got (%+v, %v), want only d1", doms, err)
	}
	mbs, err := svc.ListMailboxes(ctx, scoped, ten.ID, PageRequest{})
	if err != nil || len(mbs.Items) != 1 || mbs.Items[0].ID != m1.ID {
		t.Fatalf("ListMailboxes scoped got (%+v, %v), want only m1", mbs, err)
	}
	als, err := svc.ListAliases(ctx, scoped, ten.ID, PageRequest{})
	if err != nil || len(als.Items) != 1 || als.Items[0].ID != al1.ID {
		t.Fatalf("ListAliases scoped got (%+v, %v), want only al1", als, err)
	}

	// Out-of-scope domain operations must fail with ErrForbidden.
	if _, err := svc.VerifyDomain(ctx, scoped, VerifyDomainInput{TenantID: ten.ID, DomainID: d2.ID}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("VerifyDomain out-of-scope err = %v, want ErrForbidden", err)
	}
	if _, err := svc.CreateMailbox(ctx, scoped, CreateMailboxInput{TenantID: ten.ID, DomainID: d2.ID, LocalPart: "x", QuotaBytes: 100}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("CreateMailbox out-of-scope err = %v, want ErrForbidden", err)
	}
	if _, err := svc.CreateAlias(ctx, scoped, CreateAliasInput{TenantID: ten.ID, DomainID: d2.ID, LocalPart: "x", Target: "a2@d2.example", Kind: AliasKindAlias}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("CreateAlias out-of-scope err = %v, want ErrForbidden", err)
	}
	newName := "Updated"
	if _, err := svc.UpdateMailbox(ctx, scoped, UpdateMailboxInput{TenantID: ten.ID, MailboxID: m2.ID, DisplayName: &newName, ETag: m2.ETag}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("UpdateMailbox out-of-scope err = %v, want ErrForbidden", err)
	}
	if err := svc.DeleteMailbox(ctx, scoped, ten.ID, m2.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("DeleteMailbox out-of-scope err = %v, want ErrForbidden", err)
	}
	if err := svc.DeleteAlias(ctx, scoped, ten.ID, al2.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("DeleteAlias out-of-scope err = %v, want ErrForbidden", err)
	}

	// In-scope domain operations succeed.
	if _, err := svc.VerifyDomain(ctx, scoped, VerifyDomainInput{TenantID: ten.ID, DomainID: d1.ID}); err != nil {
		t.Fatalf("VerifyDomain in-scope failed: %v", err)
	}
	if _, err := svc.CreateMailbox(ctx, scoped, CreateMailboxInput{TenantID: ten.ID, DomainID: d1.ID, LocalPart: "inscope", QuotaBytes: 100}); err != nil {
		t.Fatalf("CreateMailbox in-scope failed: %v", err)
	}
	if _, err := svc.CreateAlias(ctx, scoped, CreateAliasInput{TenantID: ten.ID, DomainID: d1.ID, LocalPart: "inscope-al", Target: "a1@d1.example", Kind: AliasKindAlias}); err != nil {
		t.Fatalf("CreateAlias in-scope failed: %v", err)
	}
	if err := svc.DeleteMailbox(ctx, scoped, ten.ID, m1.ID); err != nil {
		t.Fatalf("DeleteMailbox in-scope failed: %v", err)
	}
	if err := svc.DeleteAlias(ctx, scoped, ten.ID, al1.ID); err != nil {
		t.Fatalf("DeleteAlias in-scope failed: %v", err)
	}
}

func TestVerifyDomainFailsClosedWithoutVerifier(t *testing.T) {
	ctx := context.Background()
	svc, err := New(newMemStore())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	plat := platformPrincipal(ScopeTenantsWrite)
	ten, err := svc.CreateTenant(ctx, plat, CreateTenantInput{BrandID: 1, Name: "Corp", Slug: "corp-noverify", QuotaBytes: 10000})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	tp := tenantPrincipal(ten.ID, ScopeDomainsWrite)
	dom, err := svc.CreateDomain(ctx, tp, CreateDomainInput{TenantID: ten.ID, FQDN: "noverify.example"})
	if err != nil {
		t.Fatalf("CreateDomain: %v", err)
	}
	if _, err := svc.VerifyDomain(ctx, tp, VerifyDomainInput{TenantID: ten.ID, DomainID: dom.ID}); !errors.Is(err, ErrDNSVerifierNotConfigured) {
		t.Fatalf("VerifyDomain without verifier err = %v, want ErrDNSVerifierNotConfigured", err)
	}
}

func TestCreateDomainTokenAndNormalization(t *testing.T) {
	ctx := context.Background()
	svc, err := New(newMemStore(), WithDNSVerifier(stubDNSVerifier{ok: true}))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	plat := platformPrincipal(ScopeTenantsWrite)
	ten, err := svc.CreateTenant(ctx, plat, CreateTenantInput{BrandID: 1, Name: "Corp", Slug: "corp-norm", QuotaBytes: 10000})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	tp := tenantPrincipal(ten.ID, ScopeDomainsWrite)

	d1, err := svc.CreateDomain(ctx, tp, CreateDomainInput{TenantID: ten.ID, FQDN: "  EXAMPLE.COM. "})
	if err != nil {
		t.Fatalf("CreateDomain d1: %v", err)
	}
	if d1.FQDN != "example.com" {
		t.Fatalf("normalized FQDN = %q, want %q", d1.FQDN, "example.com")
	}
	if !strings.HasPrefix(d1.VerificationToken, "urmail-verify=") || len(d1.VerificationToken) != len("urmail-verify=")+32 {
		t.Fatalf("unexpected verification token format: %q", d1.VerificationToken)
	}

	d2, err := svc.CreateDomain(ctx, tp, CreateDomainInput{TenantID: ten.ID, FQDN: "example.org"})
	if err != nil {
		t.Fatalf("CreateDomain d2: %v", err)
	}
	if d1.VerificationToken == d2.VerificationToken {
		t.Fatalf("expected distinct CSPRNG verification tokens, got %q", d1.VerificationToken)
	}

	if _, err := svc.CreateDomain(ctx, tp, CreateDomainInput{TenantID: ten.ID, FQDN: "invalid domain!"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for invalid domain, got %v", err)
	}
}
