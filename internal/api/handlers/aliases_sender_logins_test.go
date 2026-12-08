package handlers

import (
	"slices"
	"testing"

	"github.com/bushixiucai/urmail/internal/store"
)

func TestValidateTenantSenderLogins(t *testing.T) {
	mailboxes := []store.ListMailboxesByTenantRow{
		{Address: "alice@example.com", Status: "active", SendEnabled: true},
		{Address: "bob@example.com", Status: "active", SendEnabled: true},
		{Address: "disabled@example.com", Status: "disabled", SendEnabled: true},
		{Address: "nosend@example.com", Status: "active", SendEnabled: false},
	}

	got, ok := validateTenantSenderLogins("alias", []string{"BOB@example.com", "alice@example.com", "bob@example.com"}, mailboxes)
	if !ok || !slices.Equal(got, []string{"alice@example.com", "bob@example.com"}) {
		t.Fatalf("unexpected valid sender_logins: got=%v ok=%v", got, ok)
	}

	empty, ok := validateTenantSenderLogins("alias", []string{}, mailboxes)
	if !ok || len(empty) != 0 {
		t.Fatalf("expected empty list allowed, got=%v ok=%v", empty, ok)
	}

	if _, ok := validateTenantSenderLogins("catchall", []string{"alice@example.com"}, mailboxes); ok {
		t.Fatal("catchall accepted a sender identity")
	}

	for _, bad := range [][]string{
		{"foreign@other-tenant.test"},
		{"disabled@example.com"},
		{"nosend@example.com"},
		{"not-an-email"},
	} {
		if _, ok := validateTenantSenderLogins("alias", bad, mailboxes); ok {
			t.Fatalf("expected rejection for %v", bad)
		}
	}
}
