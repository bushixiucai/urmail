package composev2

// Receipt issuance call-point tests: bind only trusted backup records,
// fail-closed signer gating, nonce uniqueness, round-trip verification.

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func fixtureLookup(states map[int64][2]string) BackupStateQuery {
	return func(_ context.Context, id int64) (string, string, error) {
		if v, ok := states[id]; ok {
			return v[0], v[1], nil
		}
		return "", "", errors.New("no such row")
	}
}

func TestIssuePreflightReceiptPositiveRoundTrip(t *testing.T) {
	pub, priv, err := GenerateSyntheticKey()
	if err != nil {
		t.Fatalf("key: %v", err)
	}
	lookup := fixtureLookup(map[int64][2]string{11: {"success", "uploaded"}})
	issued, err := IssuePreflightReceipt(context.Background(), Ed25519ReceiptSigner{Priv: priv}, lookup, IssuanceInput{
		Generation:     5,
		Candidate:      "cand-b6a41ad2",
		SourceIdentity: "host-identity-digest",
		BackupRunID:    11,
		FreshWindowSec: 900,
		ManifestSHA256: "deadbeef",
		ManifestBytes:  42,
	})
	if err != nil {
		t.Fatalf("issuance: %v", err)
	}
	// Round trip: exact-bytes verification over the issued JSON.
	back, err := VerifyReceipt(pub, issued.JSON, issued.SigHex, time.Now())
	if err != nil {
		t.Fatalf("verify issued receipt: %v", err)
	}
	if back.Nonce != issued.Receipt.Nonce || back.Generation != 5 || back.BackupRunID != 11 {
		t.Fatalf("round trip mismatch: %+v", back)
	}
	if back.BackupState != "success" || back.OffsiteState != "uploaded" {
		t.Fatalf("receipt states=%s/%s want success/uploaded", back.BackupState, back.OffsiteState)
	}
}

func TestIssuePreflightReceiptRejectsUntrustedBackup(t *testing.T) {
	_, priv, err := GenerateSyntheticKey()
	if err != nil {
		t.Fatalf("key: %v", err)
	}
	signer := Ed25519ReceiptSigner{Priv: priv}
	cases := map[string]BackupStateQuery{
		"failed_row":       fixtureLookup(map[int64][2]string{3: {"failed", "uploaded"}}),
		"pending_row":      fixtureLookup(map[int64][2]string{2: {"success", "pending_local_only"}}),
		"missing_row":      fixtureLookup(map[int64][2]string{}),
		"lookup_nil_state": fixtureLookup(map[int64][2]string{9: {"", "uploaded"}}),
	}
	for name, lookup := range cases {
		t.Run(name, func(t *testing.T) {
			in := IssuanceInput{
				Generation: 5, Candidate: "c", SourceIdentity: "s",
				BackupRunID: 3, FreshWindowSec: 600,
				ManifestSHA256: "m", ManifestBytes: 1,
			}
			if name == "pending_row" {
				in.BackupRunID = 2
			}
			if name == "missing_row" {
				in.BackupRunID = 404
			}
			if name == "lookup_nil_state" {
				in.BackupRunID = 9
			}
			issued, err := IssuePreflightReceipt(context.Background(), signer, lookup, in)
			if err == nil {
				t.Fatalf("case %s: issuance must be refused", name)
			}
			if issued.JSON != nil || issued.SigHex != nil {
				t.Fatalf("case %s: refused issuance produced artifacts", name)
			}
			if !strings.Contains(err.Error(), "issuance") && !errors.Is(err, ErrIssuanceBackupNotTrusted) {
				t.Fatalf("case %s: unexpected error shape: %v", name, err)
			}
		})
	}
}

func TestIssuePreflightReceiptNilSignerFailsClosed(t *testing.T) {
	lookup := fixtureLookup(map[int64][2]string{1: {"success", "uploaded"}})
	// Production default: no approved signer → refusal BEFORE any artifact.
	issued, err := IssuePreflightReceipt(context.Background(), nil, lookup, IssuanceInput{
		Generation: 1, Candidate: "c", SourceIdentity: "s",
		BackupRunID: 1, FreshWindowSec: 300, ManifestSHA256: "m", ManifestBytes: 1,
	})
	if !errors.Is(err, ErrSignerUnwired) {
		t.Fatalf("nil signer err=%v want ErrSignerUnwired", err)
	}
	if issued.JSON != nil {
		t.Fatal("nil signer produced receipt bytes")
	}
}

func TestIssuePreflightReceiptWindowAndIdentityGates(t *testing.T) {
	_, priv, err := GenerateSyntheticKey()
	if err != nil {
		t.Fatalf("key: %v", err)
	}
	signer := Ed25519ReceiptSigner{Priv: priv}
	lookup := fixtureLookup(map[int64][2]string{1: {"success", "uploaded"}})
	base := IssuanceInput{
		Generation: 1, Candidate: "c", SourceIdentity: "s",
		BackupRunID: 1, FreshWindowSec: 300, ManifestSHA256: "m", ManifestBytes: 1,
	}
	for name, mutate := range map[string]func(*IssuanceInput){
		"zero_window":     func(i *IssuanceInput) { i.FreshWindowSec = 0 },
		"negative_window": func(i *IssuanceInput) { i.FreshWindowSec = -5 },
		"over_max_window": func(i *IssuanceInput) { i.FreshWindowSec = 86401 },
		"empty_identity":  func(i *IssuanceInput) { i.SourceIdentity = "" },
		"empty_candidate": func(i *IssuanceInput) { i.Candidate = "" },
	} {
		t.Run(name, func(t *testing.T) {
			in := base
			mutate(&in)
			if _, err := IssuePreflightReceipt(context.Background(), signer, lookup, in); err == nil {
				t.Fatalf("case %s must be refused", name)
			}
		})
	}
}

func TestIssuePreflightReceiptNonceUnique(t *testing.T) {
	_, priv, err := GenerateSyntheticKey()
	if err != nil {
		t.Fatalf("key: %v", err)
	}
	signer := Ed25519ReceiptSigner{Priv: priv}
	lookup := fixtureLookup(map[int64][2]string{1: {"success", "uploaded"}})
	in := IssuanceInput{
		Generation: 1, Candidate: "c", SourceIdentity: "s",
		BackupRunID: 1, FreshWindowSec: 300, ManifestSHA256: "m", ManifestBytes: 1,
	}
	first, err := IssuePreflightReceipt(context.Background(), signer, lookup, in)
	if err != nil {
		t.Fatalf("first issuance: %v", err)
	}
	second, err := IssuePreflightReceipt(context.Background(), signer, lookup, in)
	if err != nil {
		t.Fatalf("second issuance: %v", err)
	}
	if first.Receipt.Nonce == second.Receipt.Nonce {
		t.Fatalf("nonces must be unique per issuance: %s", first.Receipt.Nonce)
	}
	if len(first.Receipt.Nonce) < 16 {
		t.Fatalf("random nonce too short: %q", first.Receipt.Nonce)
	}
}
