package admin

import (
	"context"
	"errors"
	"testing"

	"github.com/bushixiucai/urmail/internal/platform/principal"
)

func TestCreateAliasValidationConflictAndCycle(t *testing.T) {
	ctx := context.Background()
	st := newMemStore()
	svc, err := New(st)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	p := principal.Principal{
		TenantID:     1,
		SubType:      principal.SubTypeAdmin,
		IsSuperAdmin: true,
		DomainScope:  "all",
		Scopes:       []string{ScopeAliasesWrite, ScopeDomainsWrite, ScopeMailboxesWrite},
	}

	dom, err := st.CreateDomain(ctx, Domain{TenantID: 1, FQDN: "example.com"})
	if err != nil {
		t.Fatalf("CreateDomain: %v", err)
	}
	if _, err := st.CreateMailbox(ctx, Mailbox{
		TenantID:  1,
		DomainID:  dom.ID,
		LocalPart: "alice",
		Address:   "alice@example.com",
	}); err != nil {
		t.Fatalf("CreateMailbox: %v", err)
	}

	// 1. Invalid local_part syntax.
	if _, err := svc.CreateAlias(ctx, p, CreateAliasInput{
		TenantID:  1,
		DomainID:  dom.ID,
		LocalPart: "bad local!",
		Target:    "alice@example.com",
		Active:    true,
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("invalid local_part: got %v, want ErrInvalidInput", err)
	}

	// 2. Invalid target email syntax.
	if _, err := svc.CreateAlias(ctx, p, CreateAliasInput{
		TenantID:  1,
		DomainID:  dom.ID,
		LocalPart: "sales",
		Target:    "not-an-email",
		Active:    true,
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("invalid target: got %v, want ErrInvalidInput", err)
	}

	// 3. Conflict with existing mailbox.
	if _, err := svc.CreateAlias(ctx, p, CreateAliasInput{
		TenantID:  1,
		DomainID:  dom.ID,
		LocalPart: "alice",
		Target:    "bob@external.example",
		Active:    true,
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("mailbox conflict: got %v, want ErrConflict", err)
	}

	// 4. Direct self-cycle.
	if _, err := svc.CreateAlias(ctx, p, CreateAliasInput{
		TenantID:  1,
		DomainID:  dom.ID,
		LocalPart: "loop",
		Target:    "loop@example.com",
		Active:    true,
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("self cycle: got %v, want ErrConflict", err)
	}

	// 5. Multi-hop routing cycle: a@example.com -> b@example.com, then b@example.com -> a@example.com.
	if _, err := svc.CreateAlias(ctx, p, CreateAliasInput{
		TenantID:  1,
		DomainID:  dom.ID,
		LocalPart: "a",
		Target:    "b@example.com",
		Active:    true,
	}); err != nil {
		t.Fatalf("CreateAlias a->b: %v", err)
	}
	if _, err := svc.CreateAlias(ctx, p, CreateAliasInput{
		TenantID:  1,
		DomainID:  dom.ID,
		LocalPart: "b",
		Target:    "a@example.com",
		Active:    true,
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("multi-hop cycle: got %v, want ErrConflict", err)
	}
}
