package mail

import (
	"encoding/hex"
	"strings"
	"testing"
)

func TestArchiveRecipientSignedRoundTripAndTamperRejection(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	otherKey := []byte("fedcba9876543210fedcba9876543210")

	addr, err := EncodeArchiveRecipientSigned(7, 11, "Alice@Example.COM", key)
	if err != nil {
		t.Fatalf("EncodeArchiveRecipientSigned: %v", err)
	}
	got, err := DecodeArchiveRecipientSigned(addr, key)
	if err != nil {
		t.Fatalf("DecodeArchiveRecipientSigned: %v", err)
	}
	if got.TenantID != 7 || got.MailboxID != 11 || got.Address != "alice@example.com" {
		t.Fatalf("unexpected decoded binding: %+v", got)
	}

	// Reject wrong key
	if _, err := DecodeArchiveRecipientSigned(addr, otherKey); err == nil {
		t.Fatal("expected mismatch error with wrong key")
	}

	// Reject short key
	if _, err := EncodeArchiveRecipientSigned(7, 11, "alice@example.com", []byte("short")); err == nil {
		t.Fatal("expected error for short key on encode")
	}
	if _, err := DecodeArchiveRecipientSigned(addr, []byte("short")); err == nil {
		t.Fatal("expected error for short key on decode")
	}

	// Reject legacy unsigned v2 recipient
	v2 := "archive+" + hex.EncodeToString([]byte("v2:7:11:alice@example.com")) + "@archive.invalid"
	if _, err := DecodeArchiveRecipientSigned(v2, key); err == nil {
		t.Fatal("expected rejection of unauthenticated v2 archive recipient")
	}

	// Reject tampered payload keeping valid format
	rawHex := strings.TrimSuffix(strings.TrimPrefix(addr, "archive+"), "@archive.invalid")
	rawBytes, _ := hex.DecodeString(rawHex)
	tampered := strings.Replace(string(rawBytes), "v3:7:11:", "v3:8:11:", 1)
	tamperedAddr := "archive+" + hex.EncodeToString([]byte(tampered)) + "@archive.invalid"
	if _, err := DecodeArchiveRecipientSigned(tamperedAddr, key); err == nil {
		t.Fatal("expected rejection of tampered v3 archive recipient")
	}
}
