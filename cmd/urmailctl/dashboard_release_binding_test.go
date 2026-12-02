package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/composev2"
)

func TestDashboardReleaseSealBindsBackupSupplementAndHost(t *testing.T) {
	pub, priv, err := composev2.GenerateSyntheticKey()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	start := now.Add(-DefaultFreshBackupWindow - time.Hour)
	round := uint64(start.UnixNano())
	backup := dashboardBackupEvidence{RunID: 17, State: "success", OffsiteState: "uploaded", FinishedAt: now.Add(-time.Minute), ManifestName: "urmail-20261202T120000Z.manifest.json", ManifestSHA256: strings.Repeat("a", 64)}
	supplement := dashboardSupplementEvidence{RunID: 17, NativeManifestSHA256: backup.ManifestSHA256, CipherSHA256: strings.Repeat("c", 64), DestinationSHA256: strings.Repeat("d", 64)}
	ready := dashboardReadiness{Generation: round, Candidate: dashboardCandidate, Started: start, Plan: dashboardCutoverPlan{Host: "host"}, Supplement: supplement, Backup: backup}
	issue := func(ready dashboardReadiness) dashboardSigned {
		t.Helper()
		raw, err := json.Marshal(ready)
		if err != nil {
			t.Fatal(err)
		}
		issued, err := composev2.IssuePreflightReceipt(t.Context(), composev2.Ed25519ReceiptSigner{Priv: priv},
			func(_ context.Context, id int64) (string, string, error) {
				return ready.Backup.State, ready.Backup.OffsiteState, nil
			},
			composev2.IssuanceInput{Generation: round, Candidate: dashboardCandidate, SourceIdentity: sha256Sum(raw), BackupRunID: ready.Backup.RunID,
				FreshWindowSec: 3600, ManifestSHA256: ready.Backup.ManifestSHA256, ManifestBytes: 10, CreatedAt: now})
		if err != nil {
			t.Fatal(err)
		}
		return dashboardSigned{Payload: issued.JSON, Signature: string(issued.SigHex)}
	}
	seal := issue(ready)
	if _, err := verifyDashboardSeal(pub, seal, ready, round, backup, now); err != nil {
		t.Fatal(err)
	}
	if _, err := verifyDashboardSeal(pub, seal, ready, round+1, backup, now); err == nil {
		t.Fatal("accepted another round")
	}
	for _, change := range []func(*dashboardReadiness){
		func(v *dashboardReadiness) { v.Plan.Host = "other" }, func(v *dashboardReadiness) { v.Candidate = "different" }, func(v *dashboardReadiness) { v.Supplement.CipherSHA256 = strings.Repeat("f", 64) },
		func(v *dashboardReadiness) { v.Supplement.DestinationSHA256 = strings.Repeat("e", 64) }, func(v *dashboardReadiness) { v.Backup.ManifestSHA256 = strings.Repeat("0", 64) },
	} {
		modified := ready
		change(&modified)
		if _, err := verifyDashboardSeal(pub, seal, modified, round, backup, now); err == nil {
			t.Fatal("accepted changed signed inputs")
		}
	}
	for _, change := range []func(*dashboardBackupEvidence){
		func(v *dashboardBackupEvidence) { v.RunID++ }, func(v *dashboardBackupEvidence) { v.State = "failed" },
		func(v *dashboardBackupEvidence) { v.OffsiteState = "pending_local_only" }, func(v *dashboardBackupEvidence) { v.FinishedAt = v.FinishedAt.Add(-time.Second) },
	} {
		changed := backup
		change(&changed)
		if _, err := verifyDashboardSeal(pub, seal, ready, round, changed, now); err == nil {
			t.Fatal("accepted changed ledger row")
		}
	}
	// A newly issued valid signature cannot make an old backup fresh.
	old := ready
	old.Backup.FinishedAt = now.Add(-DefaultFreshBackupWindow - time.Minute)
	if _, err := verifyDashboardSeal(pub, issue(old), old, round, old.Backup, now); err == nil {
		t.Fatal("accepted newly signed stale backup")
	}
	window := ready
	window.Backup.FinishedAt = now.Add(-61 * time.Minute)
	if _, err := verifyDashboardSeal(pub, issue(window), window, round, window.Backup, now); err != nil {
		t.Fatalf("fresh native backup with new receipt: %v", err)
	}
	if _, err := verifyDashboardSeal(pub, seal, ready, round, backup, now.Add(61*time.Minute)); err == nil {
		t.Fatal("accepted a receipt after its first-consumption window")
	}
	other, _, err := composev2.GenerateSyntheticKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := verifyDashboardSeal(other, seal, ready, round, backup, now); err == nil {
		t.Fatal("accepted another signing key")
	}
}
