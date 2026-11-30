package composev2

// End-to-end assembly test: ONE test-reachable entry binds watcher, by-ID
// lookup, issuance and the three probes; the full release round runs green
// over local synthetic fixtures (loopback responders + in-memory SQLite
// ledger + synthetic key). Reuses the probe fixtures from probes_test.go.

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func newLedgerWithGoodRow(t *testing.T, id int64) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.ExecContext(t.Context(), `CREATE TABLE backup_runs (id INTEGER PRIMARY KEY, run_uid TEXT, state TEXT, offsite_state TEXT);
INSERT INTO backup_runs (id, run_uid, state, offsite_state) VALUES ($1, 'run-good', 'success', 'uploaded');`, id); err != nil {
		t.Fatalf("fixture ledger: %v", err)
	}
	return db
}

func TestAssembleReleaseWiringEndToEnd(t *testing.T) {
	dir := t.TempDir()
	ledger := newLedgerWithGoodRow(t, 7)
	pub, priv, err := GenerateSyntheticKey()
	if err != nil {
		t.Fatalf("key: %v", err)
	}
	smtp := &smtpFixture{greeting: "220 probe esmtp", rcptCode: "553 refuse"}
	smtpAddr := smtp.serve(t)
	imap := &imapFixture{greeting: "* OK ready", selectOK: true}
	imapAddr := imap.serve(t)
	hz := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("alive"))
	}))
	defer hz.Close()
	witness, releaseLock, err := AcquireOpLock(filepath.Join(dir, "operation.lock"))
	if err != nil {
		t.Fatalf("acquire lock: %v", err)
	}
	defer func() { _ = releaseLock() }()

	bundle, err := AssembleReleaseWiring(WiringInputs{
		Project:        SyntheticProject,
		AllowedProject: SyntheticProject,
		Writers:        []string{"urmaild", "postfix", "dovecot"},
		SidecarDir:     dir,
		Generation:     3,
		LockWitness:    witness,
		Runner:         &spyRunner{state: map[string]string{"urmaild": "stopped", "postfix": "stopped", "dovecot": "stopped"}},
		Ledger:         ledger,
		SMTPAddr:       smtpAddr,
		MailFrom:       "probe@x.invalid",
		RefuseRcpt:     "refuse@x.invalid",
		IMAPAddr:       imapAddr,
		IMAPUser:       "probe-once",
		IMAPPass:       "one-shot",
		HealthzURL:     hz.URL,
		ProbeTimeout:   time.Second,
		Signer:         Ed25519ReceiptSigner{Priv: priv},
	})
	if err != nil {
		t.Fatalf("assemble: %v", err)
	}
	if !bundle.SignerOK() {
		t.Fatal("approved synthetic signer must be OK")
	}

	// The verified manifest: digest is computed first so issuance binds the
	// exact bytes the state machine will recompute.
	manifest := []byte(`{"manifest":"wiring-package-bytes"}`)
	sum := sha256.Sum256(manifest)
	manifestDigest := hex.EncodeToString(sum[:])

	// 1) Issuance over the SAME wired lookup binds the trusted backup row.
	issued, err := IssuePreflightReceipt(context.Background(), bundle.Signer, bundle.Lookup, IssuanceInput{
		Generation:     3,
		Candidate:      "cand-wiring",
		SourceIdentity: "identity-1",
		BackupRunID:    7,
		FreshWindowSec: 600,
		ManifestSHA256: manifestDigest,
		ManifestBytes:  int64(len(manifest)),
	})
	if err != nil {
		t.Fatalf("issue: %v", err)
	}

	// 2) Full release round through the SAME bundle (probes = wired fixtures).
	res, err := bundle.SM.Run(pub, ReleaseInputs{
		ReceiptJSON:            issued.JSON,
		SigHex:                 issued.SigHex,
		PubKey:                 pub,
		Generation:             3,
		Candidate:              "cand-wiring",
		ManifestOnDisk:         manifest,
		ManifestExist:          true,
		TempStartApproved:      []string{"urmaild"},
		Registry:               NewConsumptionRegistry(filepath.Join(dir, "consumption.json")),
		ExpectedSourceIdentity: "identity-1",
		OpLockFingerprint:      "fingerprint-1",
	})
	if err != nil {
		t.Fatalf("release round: %v (transcript=%s)", err, string(bundle.SM.Transcript.Marshal()))
	}
	if res.State != StateReleaseCommit {
		t.Fatalf("final state=%s want RELEASE-COMMIT", res.State)
	}
	if len(res.ProbeDigests) != 3 {
		t.Fatalf("probe digests=%d want 3 (healthz+imap+smtp)", len(res.ProbeDigests))
	}
	for _, d := range res.ProbeDigests {
		if !d.OK {
			t.Fatalf("probe %s not OK: %+v", d.Name, d)
		}
	}
	if len(res.StartedSet) != 1 || res.StartedSet[0] != "urmaild" {
		t.Fatalf("started set=%v want [urmaild]", res.StartedSet)
	}

	// 3) The SAME bundle's watcher writes the heartbeat and reconciles an
	// active hold (writer stopped through the whitelisted entry path).
	if err := WriteHoldState(dir, HoldState{HoldActive: true, ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatalf("write hold state: %v", err)
	}
	wres, err := bundle.Watcher.RunOnce()
	if err != nil {
		t.Fatalf("watcher round: %v", err)
	}
	if len(wres.HeldWriters) != 1 || wres.HeldWriters[0] != "urmaild" {
		t.Fatalf("watcher held writers=%v want [urmaild]", wres.HeldWriters)
	}
	if _, err := os.Stat(filepath.Join(dir, HeartbeatFileName)); err != nil {
		t.Fatalf("watcher heartbeat missing: %v", err)
	}
}

func TestAssembleReleaseWiringFailClosedGates(t *testing.T) {
	dir := t.TempDir()
	ledger := newLedgerWithGoodRow(t, 1)
	base := WiringInputs{
		Project:        SyntheticProject,
		AllowedProject: SyntheticProject,
		Writers:        []string{"urmaild"},
		SidecarDir:     dir,
		LockWitness:    func() bool { return true },
		Runner:         &spyRunner{state: map[string]string{}},
		Ledger:         ledger,
		SMTPAddr:       "127.0.0.1:1",
		IMAPAddr:       "127.0.0.1:2",
		HealthzURL:     "http://127.0.0.1:3/healthz",
	}
	if _, err := AssembleReleaseWiring(base); err != nil {
		t.Fatalf("baseline assembly: %v", err)
	}

	t.Run("project_mismatch", func(t *testing.T) {
		in := base
		in.Project = "other"
		if _, err := AssembleReleaseWiring(in); !errors.Is(err, ErrProjectIdentityMismatch) {
			t.Fatalf("err=%v want ErrProjectIdentityMismatch", err)
		}
	})
	t.Run("nil_witness", func(t *testing.T) {
		in := base
		in.LockWitness = nil
		if _, err := AssembleReleaseWiring(in); !errors.Is(err, ErrNoOpLock) {
			t.Fatalf("err=%v want ErrNoOpLock", err)
		}
	})
	t.Run("nil_runner", func(t *testing.T) {
		in := base
		in.Runner = nil
		if _, err := AssembleReleaseWiring(in); !errors.Is(err, ErrRunnerUnwired) {
			t.Fatalf("err=%v want ErrRunnerUnwired", err)
		}
	})
	t.Run("nil_ledger", func(t *testing.T) {
		in := base
		in.Ledger = nil
		if _, err := AssembleReleaseWiring(in); !errors.Is(err, ErrLedgerUnwired) {
			t.Fatalf("err=%v want ErrLedgerUnwired", err)
		}
	})
	t.Run("missing_probe_target", func(t *testing.T) {
		in := base
		in.SMTPAddr = ""
		if _, err := AssembleReleaseWiring(in); !errors.Is(err, ErrProbeTargetMissing) {
			t.Fatalf("err=%v want ErrProbeTargetMissing", err)
		}
	})
	t.Run("unapproved_signer_gate", func(t *testing.T) {
		in := base
		in.Signer = nil
		b, err := AssembleReleaseWiring(in)
		if err != nil {
			t.Fatalf("assembly with nil signer must succeed (gate closed later): %v", err)
		}
		if b.SignerOK() {
			t.Fatal("nil signer must report NOT OK")
		}
		// Issuance through the bundle refuses before any artifact exists.
		issued, iErr := IssuePreflightReceipt(context.Background(), b.Signer, b.Lookup, IssuanceInput{
			Generation: 1, Candidate: "c", SourceIdentity: "s",
			BackupRunID: 1, FreshWindowSec: 300, ManifestSHA256: "m", ManifestBytes: 1,
		})
		if !errors.Is(iErr, ErrSignerUnwired) || issued.JSON != nil {
			t.Fatalf("nil signer issuance err=%v want ErrSignerUnwired with no artifacts", iErr)
		}
	})
}
