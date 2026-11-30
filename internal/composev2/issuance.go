package composev2

// Preflight receipt issuance call point (wiring item 5, gap §1 line 4
// gap②): after a trusted backup record reads success+uploaded, bind that
// record into a signed receipt. Signing goes through the ReceiptSigner seam —
// the production ed25519 key supply is a PENDING operator/PM approval (gap
// §2 external decision), so the default production signer is nil and
// issuance fails closed until approved. Synthetic test keys are the only
// wired signers in this offline package.

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
)

// ErrSignerUnwired is returned when issuance is requested without an
// approved signer (production default: fail-closed until key supply).
var ErrSignerUnwired = errors.New("composev2 issuance: no approved receipt signer (production key supply pending operator/PM approval)")

// ErrIssuanceBackupNotTrusted is returned when the bound backup record does
// not read success+uploaded at issuance time.
var ErrIssuanceBackupNotTrusted = errors.New("composev2 issuance: bound backup record is not trusted (want success+uploaded)")

// ReceiptSigner signs the exact receipt JSON bytes (ed25519 detached hex).
type ReceiptSigner interface {
	Sign(receiptJSON []byte) (sigHex []byte, err error)
}

// Ed25519ReceiptSigner is the synthetic/test signing face over an
// in-memory key. NEVER constructed from production key material in this
// offline package.
type Ed25519ReceiptSigner struct {
	Priv ed25519.PrivateKey
}

// Sign implements ReceiptSigner over ed25519.
func (s Ed25519ReceiptSigner) Sign(receiptJSON []byte) ([]byte, error) {
	sig := ed25519.Sign(s.Priv, receiptJSON)
	sigHex := make([]byte, hex.EncodedLen(len(sig)))
	hex.Encode(sigHex, sig)
	return sigHex, nil
}

// IssuanceInput is the trusted material bound into the receipt.
type IssuanceInput struct {
	Generation     uint64
	Candidate      string
	SourceIdentity string
	BackupRunID    int64
	FreshWindowSec int64 // must be in (0, 86400]
	ManifestSHA256 string
	ManifestBytes  int64
	Nonce          string    // optional; empty → crypto/rand hex
	CreatedAt      time.Time // optional zero → now
}

// IssuedReceipt is the signed issuance result.
type IssuedReceipt struct {
	Receipt PreflightReceipt
	JSON    []byte
	SigHex  []byte
}

// IssuePreflightReceipt verifies the bound backup record via the read-only
// by-ID lookup and signs the receipt through the approved signer. Every
// precondition failure happens BEFORE any signing (no receipt escapes for an
// untrusted record).
func IssuePreflightReceipt(ctx context.Context, signer ReceiptSigner, lookup BackupStateQuery, in IssuanceInput) (IssuedReceipt, error) {
	var out IssuedReceipt
	if signer == nil {
		return out, ErrSignerUnwired
	}
	if lookup == nil {
		return out, errors.New("composev2 issuance: backup lookup nil (fail-closed)")
	}
	if in.SourceIdentity == "" || in.Candidate == "" {
		return out, errors.New("composev2 issuance: empty source identity or candidate (fail-closed)")
	}
	if in.FreshWindowSec <= 0 || in.FreshWindowSec > 86400 {
		return out, fmt.Errorf("composev2 issuance: FreshWindowSec %d outside (0, 86400]", in.FreshWindowSec)
	}
	// Bind ONLY an already-trusted backup record: the read-only by-ID lookup
	// must read success+uploaded at issuance time (gap §1 line 4 gap②).
	bs, offsite, err := lookup(ctx, in.BackupRunID)
	if err != nil {
		return out, fmt.Errorf("composev2 issuance: bound backup lookup: %w", err)
	}
	if bs != "success" || offsite != "uploaded" {
		return out, fmt.Errorf("%w: backup %d state=%q offsite=%q", ErrIssuanceBackupNotTrusted, in.BackupRunID, bs, offsite)
	}
	nonce := in.Nonce
	if nonce == "" {
		b := make([]byte, 16)
		if _, err := rand.Read(b); err != nil {
			return out, fmt.Errorf("composev2 issuance: nonce: %w", err)
		}
		nonce = hex.EncodeToString(b)
	}
	createdAt := in.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	r := PreflightReceipt{
		Version:        1,
		Nonce:          nonce,
		Generation:     in.Generation,
		Candidate:      in.Candidate,
		SourceIdentity: in.SourceIdentity,
		BackupRunID:    in.BackupRunID,
		BackupState:    bs,
		OffsiteState:   offsite,
		ManifestSHA256: in.ManifestSHA256,
		ManifestBytes:  in.ManifestBytes,
		CreatedAt:      createdAt,
		FreshWindowSec: in.FreshWindowSec,
	}
	receiptJSON, err := receiptJSONBytes(r)
	if err != nil {
		return out, fmt.Errorf("composev2 issuance: encode receipt: %w", err)
	}
	sigHex, err := signer.Sign(receiptJSON)
	if err != nil {
		return out, fmt.Errorf("composev2 issuance: sign: %w", err)
	}
	return IssuedReceipt{Receipt: r, JSON: receiptJSON, SigHex: sigHex}, nil
}
