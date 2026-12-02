package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/bushixiucai/urmail/internal/backupauto"
	"github.com/bushixiucai/urmail/internal/composev2"
	"github.com/bushixiucai/urmail/internal/config"
	"github.com/bushixiucai/urmail/internal/maintenance"
)

//go:embed dashboard_probe.py
var dashboardProbe []byte

const dashboardCandidate = "ba6fbf6c40d8ae3a97de7d393558de171a4a01cc"

type dashboardReadiness struct {
	Generation uint64                      `json:"generation"`
	Candidate  string                      `json:"candidate"`
	Started    time.Time                   `json:"started"`
	Plan       dashboardCutoverPlan        `json:"cutover"`
	Mail       dashboardMailRepairPlan     `json:"isolated_mail_repair"`
	Supplement dashboardSupplementEvidence `json:"supplement"`
	Backup     dashboardBackupEvidence     `json:"backup"`
}

type dashboardReleaseRecord struct {
	Kind       string    `json:"kind"`
	Readiness  string    `json:"readiness_sha256"`
	Preflight  string    `json:"preflight_sha256"`
	Generation uint64    `json:"generation"`
	Candidate  string    `json:"candidate"`
	Completed  time.Time `json:"completed"`
	ProbeHash  string    `json:"probe_sha256"`
	Instance   string    `json:"container_lifecycle"`
}

type dashboardSigned struct {
	Payload   json.RawMessage `json:"payload"`
	Signature string          `json:"signature"`
}

type dashboardApproval struct {
	Ready dashboardReadiness `json:"readiness"`
	Seal  dashboardSigned    `json:"preflight"`
}

func dashboardSave(dir, name string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".record-")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(file.Name()) }()
	_, writeErr := file.Write(raw)
	syncErr := file.Sync()
	closeErr := file.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		return err
	}
	if err := os.Link(file.Name(), filepath.Join(dir, name)); err != nil {
		return err
	}
	return maintenance.SyncDirectory(dir)
}

func dashboardLoad(dir, name string, value any) error {
	file, info, err := openRegularPrivate(filepath.Join(dir, name))
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	if info.Mode().Perm() != 0o600 {
		return errors.New("release evidence is not private")
	}
	raw, err := readPrivateBoundedFrom(file, 1<<20)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, value)
}

// The Docker lifecycle timestamps and restart counter distinguish one continuous
// candidate run from a recreation or an in-place restart under the same tag.
func dashboardInstance(ctx context.Context) (string, error) {
	out, err := dashDocker(ctx, nil, "inspect", "--format", "{{.Id}} {{.State.StartedAt}} {{.RestartCount}} {{.State.Running}}", dashApp)
	if err != nil {
		return "", err
	}
	fields := strings.Fields(string(out))
	if len(fields) != 4 || len(fields[0]) != 64 || fields[3] != "true" {
		return "", errors.New("cannot attest the running application instance")
	}
	return strings.Join(fields, " "), nil
}

func dashboardRuntimeProbe(ctx context.Context, mode string) ([]byte, error) {
	probeCtx, cancel := context.WithTimeout(ctx, 110*time.Second)
	defer cancel()
	cmd := exec.CommandContext(probeCtx, "/usr/bin/python3", "-I", "-", mode)
	cmd.Stdin = bytes.NewReader(dashboardProbe)
	out, err := cmd.CombinedOutput()
	// The embedded probe emits only fixed labels, never remote response bodies.
	fmt.Print(string(out))
	return out, err
}

func runDashboardRelease(ctx context.Context, args []string) error {
	if err := checkUpgradePrivileges(); err != nil {
		return err
	}
	if len(args) < 1 || (args[0] != "begin" && args[0] != "apply" && args[0] != "observe") {
		return errors.New("usage: upgrade dashboard begin | apply --round N --run-id ID | observe --round N")
	}
	mode := args[0]
	flags := flag.NewFlagSet("dashboard", flag.ContinueOnError)
	round := flags.Uint64("round", 0, "round ID from begin")
	runID := flags.Int64("run-id", 0, "current round uploaded backup ID")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 || (mode == "begin" && (*round != 0 || *runID != 0)) ||
		(mode != "begin" && *round == 0) || (mode == "apply" && *runID <= 0) || (mode == "observe" && *runID != 0) {
		return errors.New("invalid dashboard release round or backup ID")
	}
	if currentMaintenanceRoot() != backupMaintenanceRoot || os.Getenv(maintenance.InstallerLeaseEnv) != "" {
		return errors.New("dashboard release requires the host maintenance root and its own operation lock")
	}
	if err := validatePrivateBackupDirectory(backupMaintenanceRoot); err != nil {
		return err
	}
	cfg, err := config.Load()
	if err != nil || !cfg.IsSQLite() || cfg.SQLitePath != dashDB || backupSpoolDir() != "/var/backups/urmail" {
		return errors.New("release requires the live SQLite database and backup spool")
	}
	const windowRoot = "/var/lib/urmail-compose-mail-backup"
	window, err := maintenance.AcquireLockWithTimeout(ctx, windowRoot, "window.lock", 5*time.Second)
	if err != nil {
		return err
	}
	defer func() { _ = maintenance.ReleaseLock(window) }()
	if _, err := os.Lstat(filepath.Join(windowRoot, "active.json")); !errors.Is(err, os.ErrNotExist) {
		return errors.New("an unfinished Compose backup window must be reconciled first")
	}
	lock, err := maintenance.AcquireLockWithTimeout(ctx, backupMaintenanceRoot, maintenance.DefaultLockName, 5*time.Second)
	if err != nil {
		return err
	}
	defer func() { _ = maintenance.ReleaseLock(lock) }()
	if held, err := backupWritersHeldChecked(); err != nil || held {
		return errors.New("existing restore or upgrade hold prevents dashboard release")
	}
	if _, err := os.Lstat(filepath.Join(backupMaintenanceRoot, backupReceiptName)); !errors.Is(err, os.ErrNotExist) {
		return errors.New("unfinished backup maintenance prevents dashboard release")
	}
	signer, err := composev2.OpenFileSigner(defaultReleaseSigningKeyPath)
	if err != nil {
		return err
	}
	root := filepath.Join(backupMaintenanceRoot, "dashboard-releases")
	if err := os.Mkdir(root, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	if err := validatePrivateBackupDirectory(root); err != nil {
		return err
	}
	if mode == "begin" {
		now := time.Now().UTC()
		// The ID is also the earliest eligible backup-generation time.
		*round = uint64(now.UnixNano())
		if _, err := prepareDashboardCutover(ctx); err != nil {
			return err
		}
		if _, err := prepareDashboardMailRepair(ctx); err != nil {
			return err
		}
		if _, err := dashboardRuntimeProbe(ctx, "baseline"); err != nil {
			return fmt.Errorf("baseline protocol checks: %w", err)
		}
		dir := filepath.Join(root, strconv.FormatUint(*round, 10))
		if err := os.Mkdir(dir, 0o700); err != nil {
			return err
		}
		if err := dashboardSave(dir, "start.json", now); err != nil {
			return err
		}
		fmt.Printf("dashboard round=%d since=%s candidate=%s\n", *round, now.Format(time.RFC3339Nano), dashboardCandidate)
		return nil
	}
	dir := filepath.Join(root, strconv.FormatUint(*round, 10))
	if err := validatePrivateBackupDirectory(dir); err != nil {
		return err
	}
	var started time.Time
	if err := dashboardLoad(dir, "start.json", &started); err != nil {
		return err
	}
	if started.UnixNano() <= 0 || uint64(started.UnixNano()) != *round || time.Now().Before(started) {
		return errors.New("release round start mismatch")
	}
	if mode == "observe" {
		return observeDashboardRelease(ctx, dir, *round, signer)
	}
	// A held operation lock serializes verification, receipt consumption,
	// replacement and the final signed commit across all release processes.
	if time.Since(started) > 24*time.Hour {
		return errors.New("dashboard release round expired")
	}
	return applyDashboardRound(ctx, root, dir, *round, started, *runID, signer)
}

func applyDashboardRound(ctx context.Context, root, dir string, round uint64, since time.Time, id int64, signer *composev2.FileSigner) error {
	if _, err := os.Lstat(filepath.Join(dir, "release.json")); !errors.Is(err, os.ErrNotExist) {
		return errors.New("release already recorded; use observe")
	}
	backup, err := verifyDashboardBackup(ctx, id, since)
	if err != nil {
		return err
	}
	var approval dashboardApproval
	err = dashboardLoad(dir, "approval.json", &approval)
	if errors.Is(err, os.ErrNotExist) {
		plan, prepErr := prepareDashboardCutover(ctx)
		if prepErr != nil {
			return prepErr
		}
		if _, probeErr := dashboardRuntimeProbe(ctx, "baseline"); probeErr != nil {
			return probeErr
		}
		mail, err := prepareDashboardMailRepair(ctx)
		if err != nil {
			return err
		}
		supplement, supplementErr := storeDashboardSupplement(ctx, backup, since)
		if supplementErr != nil {
			return supplementErr
		}
		approval.Ready = dashboardReadiness{Generation: round, Candidate: dashboardCandidate, Started: since, Plan: plan, Mail: mail, Backup: backup, Supplement: supplement}
		state, marshalErr := json.Marshal(approval.Ready)
		if marshalErr != nil {
			return marshalErr
		}
		manifest, readErr := os.ReadFile(filepath.Join(backupSpoolDir(), backup.ManifestName))
		if readErr != nil || sha256Sum(manifest) != backup.ManifestSHA256 {
			return errors.New("backup manifest changed before signing")
		}
		lookup := func(_ context.Context, requestID int64) (string, string, error) {
			if requestID != backup.RunID {
				return "", "", errors.New("backup ID mismatch")
			}
			return backup.State, backup.OffsiteState, nil
		}
		issued, issueErr := composev2.IssuePreflightReceipt(ctx, signer, lookup, composev2.IssuanceInput{
			Generation: round, Candidate: dashboardCandidate, SourceIdentity: sha256Sum(state), BackupRunID: id,
			FreshWindowSec: 3600, ManifestSHA256: backup.ManifestSHA256, ManifestBytes: int64(len(manifest)),
		})
		if issueErr != nil {
			return issueErr
		}
		approval.Seal = dashboardSigned{Payload: issued.JSON, Signature: string(issued.SigHex)}
		if err := dashboardSave(dir, "approval.json", approval); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	ready, seal := approval.Ready, approval.Seal
	if err := verifyDashboardSupplement(ctx, backup, since, ready.Supplement); err != nil {
		return err
	}
	// On recovery, authenticate and match the exact nonce under the operation lock.
	// Expiry is checked at first consumption; an unfinished, previously admitted
	// attempt is bound to its recorded consumption time and the same full backup.
	var signedFields composev2.PreflightReceipt
	if err := json.Unmarshal(seal.Payload, &signedFields); err != nil {
		return err
	}
	registry := composev2.NewConsumptionRegistry(filepath.Join(root, "consumed.json"))
	prior, err := registry.Find(signedFields.Nonce)
	if err != nil {
		return err
	}
	admittedAt := time.Now()
	if prior != nil {
		admittedAt = prior.ConsumedAt
	}
	r, err := verifyDashboardSeal(signer.PublicKey(), seal, ready, round, backup, admittedAt)
	if err != nil {
		return err
	}
	manifest, err := os.ReadFile(filepath.Join(backupSpoolDir(), backup.ManifestName))
	if err != nil {
		return err
	}
	if err := composev2.ConsumeReceiptChecks(r, round, nil, manifest, true); err != nil || int64(len(manifest)) != r.ManifestBytes {
		return errors.New("signed backup manifest verification failed")
	}
	record := composev2.ConsumptionRecord{Nonce: r.Nonce, Generation: round, Candidate: r.Candidate, SourceIdentity: r.SourceIdentity, BackupRunID: id, OpLockFingerprint: filepath.Join(backupMaintenanceRoot, maintenance.DefaultLockName)}
	if prior == nil {
		if err := registry.Consume(record); err != nil {
			return err
		}
	} else {
		record.ConsumedAt = prior.ConsumedAt
		if record != *prior {
			return errors.New("prior receipt consumption belongs to a different attempt")
		}
	}
	if err := applyDashboardMailRepair(ctx, ready.Mail); err != nil {
		return err
	}
	if err := applyDashboardCutover(ctx, ready.Plan); err != nil {
		return err
	}
	if err := verifyDashboardCutover(ctx, ready.Plan); err != nil {
		return err
	}
	if err := verifyDashboardMailRepair(ctx, ready.Mail); err != nil {
		return err
	}
	probes, err := dashboardRuntimeProbe(ctx, "cutover")
	if err != nil {
		return fmt.Errorf("candidate protocol checks: %w", err)
	}
	checked, err := verifyDashboardBackup(ctx, id, since)
	if err != nil {
		return err
	}
	if checked != backup {
		return errors.New("backup row or manifest changed during release")
	}
	if err := verifyDashboardSupplement(ctx, checked, since, ready.Supplement); err != nil {
		return err
	}
	instance, err := dashboardInstance(ctx)
	if err != nil {
		return err
	}
	release := dashboardReleaseRecord{Kind: "dashboard-release-v2", Readiness: r.SourceIdentity, Preflight: sha256Sum(seal.Payload), Generation: round, Candidate: dashboardCandidate, Completed: time.Now().UTC(), ProbeHash: sha256Sum(probes), Instance: instance}

	payload, err := json.Marshal(release)
	if err != nil {
		return err
	}
	sig, err := signer.SignRelease(payload)
	if err != nil {
		return err
	}
	if err := composev2.VerifyReleaseSignature(signer.PublicKey(), payload, sig); err != nil {
		return err
	}
	if err := dashboardSave(dir, "release.json", dashboardSigned{Payload: payload, Signature: string(sig)}); err != nil {
		return err
	}
	fmt.Printf("released candidate=%s round=%d time=%s\n", dashboardCandidate, round, release.Completed.Format(time.RFC3339Nano))
	return nil
}

func verifyDashboardSeal(pub ed25519.PublicKey, seal dashboardSigned, ready dashboardReadiness, round uint64, backup dashboardBackupEvidence, now time.Time) (composev2.PreflightReceipt, error) {
	r, err := composev2.VerifyReceipt(pub, seal.Payload, []byte(seal.Signature), now)
	if err != nil {
		return r, err
	}
	raw, err := json.Marshal(ready)
	if err != nil {
		return r, err
	}
	if round == 0 || uint64(ready.Started.UnixNano()) != round || now.Before(ready.Started) || backup.FinishedAt.Before(ready.Started) || now.Before(backup.FinishedAt) || now.Sub(backup.FinishedAt) > DefaultFreshBackupWindow || ready.Candidate != dashboardCandidate || ready.Generation != round || !ready.Backup.FinishedAt.Equal(backup.FinishedAt) ||
		ready.Backup.RunID != backup.RunID || ready.Backup.ManifestName != backup.ManifestName || ready.Backup.ManifestSHA256 != backup.ManifestSHA256 ||
		backup.State != backupauto.StateSuccess || backup.OffsiteState != backupauto.OffsiteStateUploaded ||
		r.SourceIdentity != sha256Sum(raw) || r.Generation != round || r.Candidate != dashboardCandidate || r.BackupRunID != backup.RunID || r.ManifestSHA256 != backup.ManifestSHA256 {
		return r, errors.New("signed readiness, backup or candidate identity mismatch")
	}
	return r, nil
}

func observeDashboardRelease(ctx context.Context, dir string, round uint64, signer *composev2.FileSigner) error {
	var signed dashboardSigned
	var approval dashboardApproval
	for _, item := range []struct {
		name  string
		value any
	}{{"release.json", &signed}, {"approval.json", &approval}} {
		if err := dashboardLoad(dir, item.name, item.value); err != nil {
			return err
		}
	}
	if err := composev2.VerifyReleaseSignature(signer.PublicKey(), signed.Payload, []byte(signed.Signature)); err != nil {
		return err
	}
	var release dashboardReleaseRecord
	if err := json.Unmarshal(signed.Payload, &release); err != nil {
		return err
	}
	ready, preflight := approval.Ready, approval.Seal
	raw, err := json.Marshal(ready)
	if err != nil {
		return err
	}
	if release.Kind != "dashboard-release-v2" || release.Generation != round || release.Candidate != dashboardCandidate || release.Readiness != sha256Sum(raw) || release.Preflight != sha256Sum(preflight.Payload) || release.ProbeHash == "" {
		return errors.New("signed release identity mismatch")
	}
	if err := verifyDashboardCutover(ctx, ready.Plan); err != nil {
		return err
	}
	instance, err := dashboardInstance(ctx)
	if err != nil || instance != release.Instance {
		return errors.New("application container lifecycle differs from the signed release")
	}
	if time.Since(release.Completed) < time.Hour {
		return fmt.Errorf("one-hour observation still in progress: %s", time.Since(release.Completed).Round(time.Second))
	}
	if _, err := dashboardRuntimeProbe(ctx, "observe"); err != nil {
		return err
	}
	instance, err = dashboardInstance(ctx)
	if err != nil || instance != release.Instance {
		return errors.New("application instance changed during observation")
	}
	fmt.Printf("observation ok candidate=%s elapsed=%s\n", dashboardCandidate, time.Since(release.Completed).Round(time.Second))
	return nil
}
