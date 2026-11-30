package composev2

// Synthetic receipt-core tests: temporary Ed25519 key generated in-memory
// (never persisted); fail-closed rejection of wrong signatures, expiry,
// cross-generation reuse, double consumption and manifest drift; the only
// PASS path is a signature-valid, fresh, same-generation, unconsumed receipt
// whose bound manifest recomputes byte-identical.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func sampleReceipt(now time.Time) PreflightReceipt {
	return PreflightReceipt{
		Version: 1, Nonce: "n-1", Generation: 7, Candidate: "cand-joint-56f3bd88",
		SourceIdentity: "host-synthetic/db-synthetic", BackupRunID: 19,
		BackupState: "success", OffsiteState: "uploaded",
		ManifestSHA256: "", ManifestBytes: 10,
		CreatedAt: now, FreshWindowSec: 3600,
	}
}

func TestReceiptSignVerifyAndRejections(t *testing.T) {
	pub, priv, err := GenerateSyntheticKey()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	r := sampleReceipt(now)
	manifest := bytes.Repeat([]byte{0xAB}, 10)
	mSum := sha256.Sum256(manifest)
	manifestSHA := hex.EncodeToString(mSum[:])
	r.ManifestSHA256 = manifestSHA
	receiptJSON, sig, err := SignReceipt(priv, r)
	if err != nil {
		t.Fatal(err)
	}

	// PASS path: verify + all consume checks
	got, err := VerifyReceipt(pub, receiptJSON, sig, now)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if err := ConsumeReceiptChecks(got, 7, map[string]bool{}, manifest, true); err != nil {
		t.Fatalf("consume checks: %v", err)
	}

	// wrong signature (different key)
	_, otherPriv, _ := GenerateSyntheticKey()
	badJSON, badSig, _ := SignReceipt(otherPriv, r)
	if _, err := VerifyReceipt(pub, badJSON, badSig, now); !errors.Is(err, ErrWrongSignature) {
		t.Fatalf("wrong-signature = %v, want ErrWrongSignature", err)
	}

	// tampered receipt bytes
	tampered := append([]byte{}, receiptJSON...)
	tampered[len(tampered)-2] = '}'
	if _, err := VerifyReceipt(pub, tampered, sig, now); !errors.Is(err, ErrWrongSignature) {
		t.Fatalf("tampered = %v, want ErrWrongSignature", err)
	}

	// expired
	expired := r
	expired.CreatedAt = now.Add(-2 * time.Hour)
	expJSON, expSig, _ := SignReceipt(priv, expired)
	if _, err := VerifyReceipt(pub, expJSON, expSig, now); !errors.Is(err, ErrReceiptExpired) {
		t.Fatalf("expired = %v, want ErrReceiptExpired", err)
	}

	// generation mismatch
	if err := ConsumeReceiptChecks(got, 8, map[string]bool{}, manifest, true); !errors.Is(err, ErrGenerationMatch) {
		t.Fatalf("generation mismatch = %v", err)
	}

	// anti-reuse: second fence with the same nonce
	consumed := map[string]bool{"n-1": true}
	if err := ConsumeReceiptChecks(got, 7, consumed, manifest, true); !errors.Is(err, ErrReceiptReused) {
		t.Fatalf("reuse = %v, want ErrReceiptReused", err)
	}

	// bound backup record not success+uploaded
	bad := got
	bad.BackupState = "failed"
	badJSON2, _ := json.Marshal(bad)
	_ = badJSON2
	if err := ConsumeReceiptChecks(bad, 7, map[string]bool{}, manifest, true); !errors.Is(err, ErrBackupNotGood) {
		t.Fatalf("backup-not-good = %v", err)
	}

	// manifest drift / absence (full-byte recomputation, no head-read downgrade)
	if err := ConsumeReceiptChecks(got, 7, map[string]bool{}, []byte("drift"), true); !errors.Is(err, ErrManifestDrift) {
		t.Fatalf("manifest drift = %v", err)
	}
	if err := ConsumeReceiptChecks(got, 7, map[string]bool{}, manifest, false); !errors.Is(err, ErrManifestAbsent) {
		t.Fatalf("manifest absent = %v", err)
	}
}

func TestReceiptVerifyWindowBoundsAndFutureSkew(t *testing.T) {
	pub, priv, err := GenerateSyntheticKey()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	cases := []struct {
		name           string
		createdAt      time.Time
		freshWindowSec int64
	}{
		{name: "zero FreshWindowSec", createdAt: now, freshWindowSec: 0},
		{name: "negative FreshWindowSec", createdAt: now, freshWindowSec: -10},
		{name: "over-max FreshWindowSec (>86400)", createdAt: now, freshWindowSec: 86401},
		{name: "future CreatedAt (>2min)", createdAt: now.Add(3 * time.Minute), freshWindowSec: 3600},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := PreflightReceipt{
				Version: 1, Nonce: "n-bound", Generation: 1, Candidate: "c",
				SourceIdentity: "host/db", BackupRunID: 1,
				BackupState: "success", OffsiteState: "uploaded",
				ManifestSHA256: "abc", CreatedAt: tc.createdAt,
				FreshWindowSec: tc.freshWindowSec,
			}
			rj, sig, sErr := SignReceipt(priv, r)
			if sErr != nil {
				t.Fatal(sErr)
			}
			if _, vErr := VerifyReceipt(pub, rj, sig, now); !errors.Is(vErr, ErrReceiptExpired) {
				t.Fatalf("%s: got %v, want ErrReceiptExpired", tc.name, vErr)
			}
		})
	}
}
