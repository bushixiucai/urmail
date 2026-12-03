package webmail

import (
	"fmt"
	"testing"
	"time"
)

func TestMemoryVaultPerTenantQuotaPreventsCrossTenantDoS(t *testing.T) {
	now := time.Now()
	v := NewMemoryVault()
	v.now = func() time.Time { return now }
	v.maxEntries = 10
	v.maxMailbox = 5
	v.maxPerTenant = 3

	for i := int64(1); i <= 3; i++ {
		err := v.PutSession(Session{
			TokenHash: fmt.Sprintf("t1-%d", i),
			TenantID:  1,
			MailboxID: i,
			ExpiresAt: now.Add(time.Minute),
		}, "pw")
		if err != nil {
			t.Fatalf("tenant 1 slot %d rejected unexpectedly: %v", i, err)
		}
	}
	if err := v.PutSession(Session{
		TokenHash: "t1-4",
		TenantID:  1,
		MailboxID: 4,
		ExpiresAt: now.Add(time.Minute),
	}, "pw"); err == nil {
		t.Fatal("expected tenant 1 to be capped at maxPerTenant")
	}

	// Tenant 2 must still be able to log in.
	if err := v.PutSession(Session{
		TokenHash: "t2-1",
		TenantID:  2,
		MailboxID: 10,
		ExpiresAt: now.Add(time.Minute),
	}, "pw"); err != nil {
		t.Fatalf("tenant 2 blocked by tenant 1: %v", err)
	}
}

func TestParseBareEnvelopeAddressRejectsParameterInjection(t *testing.T) {
	for _, bad := range []string{
		"",
		"victim@example.com> NOTIFY=NEVER",
		"victim@example.com> ORCPT=rfc822;attacker@evil.com",
		"Name <victim@example.com>",
		"victim@example.com\r\nBcc: x@y.com",
	} {
		if _, err := parseBareEnvelopeAddress(bad); err == nil {
			t.Fatalf("expected error for %q", bad)
		}
	}
	got, err := parseBareEnvelopeAddress("Victim@Example.COM")
	if err != nil || got != "victim@example.com" {
		t.Fatalf("unexpected result for valid address: %q %v", got, err)
	}
}
