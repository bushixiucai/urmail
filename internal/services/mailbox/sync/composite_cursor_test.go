package sync

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestCompositeCursor_RoundTripAllProviders(t *testing.T) {
	now := time.Date(2026, 12, 6, 13, 0, 0, 0, time.UTC)
	codec, err := NewCodec([]byte("super-secret-cursor-key"), WithClock(func() time.Time { return now }))
	if err != nil {
		t.Fatalf("NewCodec failed: %v", err)
	}

	cur := NewCompositeCursor(42, now)
	cur, err = cur.WithAccountState(AccountCursorState{
		LinkedAccountID: 101,
		Provider:        ProviderLocalDovecot,
		UIDValidity:     1700001,
		HighestModSeq:   98765,
		UpdatedAt:       now.Unix(),
	})
	if err != nil {
		t.Fatalf("WithAccountState local_dovecot: %v", err)
	}
	cur, err = cur.WithAccountState(AccountCursorState{
		LinkedAccountID: 102,
		Provider:        ProviderGmail,
		HistoryID:       "9918273645",
		UpdatedAt:       now.Unix(),
	})
	if err != nil {
		t.Fatalf("WithAccountState gmail: %v", err)
	}
	cur, err = cur.WithAccountState(AccountCursorState{
		LinkedAccountID: 103,
		Provider:        ProviderMSGraph,
		DeltaLink:       "https://graph.microsoft.com/v1.0/me/mailFolders/inbox/messages/delta?$deltatoken=abc123",
		UpdatedAt:       now.Unix(),
	})
	if err != nil {
		t.Fatalf("WithAccountState msgraph: %v", err)
	}
	cur, err = cur.WithAccountState(AccountCursorState{
		LinkedAccountID: 104,
		Provider:        ProviderGenericIMAPSMTP,
		UIDValidity:     554433,
		ModSeq:          1200,
		UpdatedAt:       now.Unix(),
	})
	if err != nil {
		t.Fatalf("WithAccountState generic_imap_smtp: %v", err)
	}

	token, err := codec.Encode(cur)
	if err != nil {
		t.Fatalf("Encode failed: %v", err)
	}
	if strings.ContainsAny(token, "+/=") {
		t.Fatalf("expected opaque Base64URL without padding, got %q", token)
	}

	decoded, err := codec.DecodeForProfile(token, 42)
	if err != nil {
		t.Fatalf("DecodeForProfile failed: %v", err)
	}
	if decoded.Version != CursorVersionV1 || decoded.AccountProfileID != 42 {
		t.Fatalf("unexpected header: %+v", decoded)
	}
	if len(decoded.Accounts) != 4 {
		t.Fatalf("expected 4 accounts, got %d", len(decoded.Accounts))
	}
	if decoded.Accounts[101].UIDValidity != 1700001 || decoded.Accounts[101].HighestModSeq != 98765 {
		t.Fatalf("local_dovecot mismatch: %+v", decoded.Accounts[101])
	}
	if decoded.Accounts[102].HistoryID != "9918273645" {
		t.Fatalf("gmail mismatch: %+v", decoded.Accounts[102])
	}
	if !strings.Contains(decoded.Accounts[103].DeltaLink, "deltatoken=abc123") {
		t.Fatalf("msgraph mismatch: %+v", decoded.Accounts[103])
	}
	if decoded.Accounts[104].UIDValidity != 554433 || decoded.Accounts[104].ModSeq != 1200 {
		t.Fatalf("generic_imap_smtp mismatch: %+v", decoded.Accounts[104])
	}
}

func TestCompositeCursor_TamperAndProfileMismatchRejected(t *testing.T) {
	now := time.Date(2026, 12, 6, 13, 0, 0, 0, time.UTC)
	codec, err := NewCodec([]byte("secret-a"))
	if err != nil {
		t.Fatalf("NewCodec failed: %v", err)
	}
	otherCodec, err := NewCodec([]byte("secret-b"))
	if err != nil {
		t.Fatalf("NewCodec other failed: %v", err)
	}

	cur, err := NewCompositeCursor(77, now).WithAccountState(AccountCursorState{
		LinkedAccountID: 1,
		Provider:        ProviderLocalDovecot,
		UIDValidity:     10,
		HighestModSeq:   20,
	})
	if err != nil {
		t.Fatalf("WithAccountState failed: %v", err)
	}

	token, err := codec.Encode(cur)
	if err != nil {
		t.Fatalf("Encode failed: %v", err)
	}

	// 1. Tamper payload while keeping signature.
	parts := strings.Split(token, ".")
	rawPayload, _ := base64.RawURLEncoding.DecodeString(parts[0])
	var tampered CompositeCursor
	_ = json.Unmarshal(rawPayload, &tampered)
	tampered.AccountProfileID = 88
	tamperedBytes, _ := json.Marshal(tampered)
	tamperedToken := base64.RawURLEncoding.EncodeToString(tamperedBytes) + "." + parts[1]

	if _, err := codec.Decode(tamperedToken); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature for tampered payload, got %v", err)
	}

	// 2. Wrong secret.
	if _, err := otherCodec.Decode(token); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature for wrong secret, got %v", err)
	}

	// 3. Malformed tokens.
	for _, bad := range []string{"", "abc", "a.b.c", ".sig", "payload."} {
		if _, err := codec.Decode(bad); !errors.Is(err, ErrInvalidCursor) {
			t.Fatalf("expected ErrInvalidCursor for %q, got %v", bad, err)
		}
	}

	// 4. Cross-profile token rejected.
	if _, err := codec.DecodeForProfile(token, 999); !errors.Is(err, ErrProfileMismatch) {
		t.Fatalf("expected ErrProfileMismatch, got %v", err)
	}
}

func TestCompositeCursor_SmoothEvolutionOnLinkAndUnlink(t *testing.T) {
	now := time.Date(2026, 12, 6, 13, 0, 0, 0, time.UTC)
	cur := NewCompositeCursor(10, now)
	cur, _ = cur.WithAccountState(AccountCursorState{
		LinkedAccountID: 1,
		Provider:        ProviderLocalDovecot,
		UIDValidity:     42,
		HighestModSeq:   500,
	})
	cur, _ = cur.WithAccountState(AccountCursorState{
		LinkedAccountID: 2,
		Provider:        ProviderGmail,
		HistoryID:       "hist-2",
	})
	cur, _ = cur.WithAccountState(AccountCursorState{
		LinkedAccountID: 3,
		Provider:        ProviderMSGraph,
		DeltaLink:       "delta-3",
	})

	// Unlink account 2, keep account 1, change provider on 3, add account 4.
	evolved, needsInit, changed := cur.Evolve([]LinkedAccountSpec{
		{LinkedAccountID: 1, Provider: ProviderLocalDovecot},
		{LinkedAccountID: 3, Provider: ProviderGenericIMAPSMTP},
		{LinkedAccountID: 4, Provider: ProviderGmail},
	})

	if !changed {
		t.Fatalf("expected changed=true when account unlinked and provider changed")
	}
	if len(needsInit) != 2 || needsInit[0] != 3 || needsInit[1] != 4 {
		t.Fatalf("expected needsInit=[3,4], got %v", needsInit)
	}
	if _, ok := evolved.Accounts[2]; ok {
		t.Fatalf("expected unlinked account 2 to be pruned")
	}
	if evolved.Accounts[1].HighestModSeq != 500 || evolved.Accounts[1].UIDValidity != 42 {
		t.Fatalf("expected account 1 state preserved, got %+v", evolved.Accounts[1])
	}
	if _, ok := evolved.Accounts[3]; ok {
		t.Fatalf("expected provider-changed account 3 to be reset")
	}
}

func TestCompositeCursor_ValidationErrors(t *testing.T) {
	cases := []AccountCursorState{
		{LinkedAccountID: 0, Provider: ProviderLocalDovecot, UIDValidity: 1},
		{LinkedAccountID: 1, Provider: "unknown_provider"},
		{LinkedAccountID: 1, Provider: ProviderLocalDovecot, UIDValidity: 0},
		{LinkedAccountID: 1, Provider: ProviderGmail, HistoryID: ""},
		{LinkedAccountID: 1, Provider: ProviderMSGraph, DeltaLink: "   "},
		{LinkedAccountID: 1, Provider: ProviderGenericIMAPSMTP, UIDValidity: 0},
	}
	for i, tc := range cases {
		if err := ValidateState(tc); !errors.Is(err, ErrInvalidState) {
			t.Fatalf("case %d: expected ErrInvalidState, got %v", i, err)
		}
	}
}
