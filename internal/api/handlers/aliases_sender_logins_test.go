package handlers

import (
	"slices"
	"testing"

	"github.com/bushixiucai/urmail/internal/store"
)

func TestValidateTenantSenderLogins(t *testing.T) {
	mailboxes := []store.ListMailboxesByTenantRow{
		{Address: "alice@urmail.cn", Status: "active", SendEnabled: true},
		{Address: "bob@urmail.cn", Status: "active", SendEnabled: true},
		{Address: "disabled@urmail.cn", Status: "disabled", SendEnabled: true},
		{Address: "nosend@urmail.cn", Status: "active", SendEnabled: false},
	}

	got, ok := validateTenantSenderLogins("alias", []string{"BOB@urmail.cn", "alice@urmail.cn", "bob@urmail.cn"}, mailboxes)
	if !ok || !slices.Equal(got, []string{"alice@urmail.cn", "bob@urmail.cn"}) {
		t.Fatalf("unexpected valid sender_logins: got=%v ok=%v", got, ok)
	}

	empty, ok := validateTenantSenderLogins("alias", []string{}, mailboxes)
	if !ok || len(empty) != 0 {
		t.Fatalf("expected empty list allowed, got=%v ok=%v", empty, ok)
	}

	if _, ok := validateTenantSenderLogins("catchall", []string{"alice@urmail.cn"}, mailboxes); ok {
		t.Fatal("catchall accepted a sender identity")
	}

	for _, bad := range [][]string{
		{"foreign@other-tenant.test"},
		{"disabled@urmail.cn"},
		{"nosend@urmail.cn"},
		{"not-an-email"},
	} {
		if _, ok := validateTenantSenderLogins("alias", bad, mailboxes); ok {
			t.Fatalf("expected rejection for %v", bad)
		}
	}
}
