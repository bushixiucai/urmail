package webhooks

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestSignAndVerifyRoundtrip(t *testing.T) {
	secret := []byte("whsec_test_secret_value")
	msgID := "msg_2abc123"
	ts := time.Unix(1733328000, 0).UTC()
	payload := []byte(`{"event":"message.received","tenant_id":42}`)

	sig, err := Sign(secret, msgID, ts, payload)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	if !strings.HasPrefix(sig, "v1,") {
		t.Fatalf("expected v1, prefix, got %q", sig)
	}

	if err := VerifyAt(secret, msgID, ts, payload, sig, 5*time.Minute, ts.Add(2*time.Minute)); err != nil {
		t.Fatalf("VerifyAt within tolerance: %v", err)
	}

	// Multiple space-separated signatures (key rotation)
	rotatedHeader := "v1,aW52YWxpZA== " + sig
	if err := VerifyAt(secret, msgID, ts, payload, rotatedHeader, 5*time.Minute, ts); err != nil {
		t.Fatalf("VerifyAt with rotated header: %v", err)
	}
}

func TestVerify_ToleranceAndTampering(t *testing.T) {
	secret := []byte("whsec_test_secret_value")
	msgID := "msg_2abc123"
	ts := time.Unix(1733328000, 0).UTC()
	payload := []byte(`{"event":"message.sent"}`)

	sig, err := Sign(secret, msgID, ts, payload)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}

	// Outside tolerance (past and future)
	if err := VerifyAt(secret, msgID, ts, payload, sig, 5*time.Minute, ts.Add(6*time.Minute)); !errors.Is(err, ErrTimestampSkew) {
		t.Fatalf("expected ErrTimestampSkew for stale timestamp, got %v", err)
	}
	if err := VerifyAt(secret, msgID, ts, payload, sig, 5*time.Minute, ts.Add(-6*time.Minute)); !errors.Is(err, ErrTimestampSkew) {
		t.Fatalf("expected ErrTimestampSkew for future timestamp, got %v", err)
	}

	// Tampered payload
	if err := VerifyAt(secret, msgID, ts, []byte(`{"event":"tampered"}`), sig, 5*time.Minute, ts); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature for tampered payload, got %v", err)
	}

	// Wrong secret
	if err := VerifyAt([]byte("wrong-secret"), msgID, ts, payload, sig, 5*time.Minute, ts); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature for wrong secret, got %v", err)
	}

	// Tampered signature
	if err := VerifyAt(secret, msgID, ts, payload, "v1,AAAA", 5*time.Minute, ts); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature for bad sig, got %v", err)
	}

	// Missing header
	if err := VerifyAt(secret, msgID, ts, payload, "", 5*time.Minute, ts); !errors.Is(err, ErrMissingSignature) {
		t.Fatalf("expected ErrMissingSignature, got %v", err)
	}
}

func TestBackoffAndShouldDisable(t *testing.T) {
	if d := NextBackoff(0); d != 15*time.Second {
		t.Fatalf("attempt 0: expected 15s, got %v", d)
	}
	if d := NextBackoff(1); d != 30*time.Second {
		t.Fatalf("attempt 1: expected 30s, got %v", d)
	}
	if d := NextBackoff(2); d != 60*time.Second {
		t.Fatalf("attempt 2: expected 60s, got %v", d)
	}
	if d := NextBackoff(10); d != 1*time.Hour {
		t.Fatalf("attempt 10: expected 1h cap, got %v", d)
	}
	if d := NextBackoff(100); d != 1*time.Hour {
		t.Fatalf("attempt 100: expected 1h cap, got %v", d)
	}

	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if ShouldDisable(time.Time{}, start) {
		t.Fatal("zero firstFailedAt must not disable")
	}
	if ShouldDisable(start, start.Add(71*time.Hour+59*time.Minute)) {
		t.Fatal("expected not disabled before 72h")
	}
	if !ShouldDisable(start, start.Add(72*time.Hour)) {
		t.Fatal("expected disabled at 72h")
	}
	if !ShouldDisable(start, start.Add(73*time.Hour)) {
		t.Fatal("expected disabled after 72h")
	}
}
