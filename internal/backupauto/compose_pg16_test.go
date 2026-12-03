package backupauto

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filippo.io/age"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/sqlitedb"
)

func openBackupRunsSQLitePool(t *testing.T) *db.Pool {
	t.Helper()
	ctx := context.Background()
	raw, err := sqlitedb.Open(ctx, filepath.Join(t.TempDir(), "backup-runs.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = raw.ExecContext(ctx, `
		CREATE TABLE backup_runs (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			run_uid TEXT NOT NULL UNIQUE,
			state TEXT NOT NULL,
			scope TEXT NOT NULL,
			started_at INTEGER NOT NULL,
			finished_at INTEGER,
			bytes INTEGER NOT NULL DEFAULT 0,
			duration_ms INTEGER NOT NULL DEFAULT 0,
			error TEXT NOT NULL DEFAULT '',
			manifest_name TEXT NOT NULL DEFAULT '',
			offsite_state TEXT NOT NULL DEFAULT '',
			offsite_uri TEXT NOT NULL DEFAULT '',
			retention_deleted INTEGER NOT NULL DEFAULT 0
		);
		CREATE TABLE notification_outbox (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			kind TEXT NOT NULL,
			message_key TEXT NOT NULL,
			params TEXT NOT NULL,
			dedupe_key TEXT NOT NULL UNIQUE,
			channel TEXT NOT NULL,
			state TEXT NOT NULL
		);
	`)
	if err != nil {
		_ = raw.Close()
		t.Fatal(err)
	}
	pool, err := db.NewSQLitePool(raw, isolation.ScopePlatform)
	if err != nil {
		_ = raw.Close()
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

type onlineComposeRunner struct {
	dir        string
	consistent bool
	calls      int
}

func (r *onlineComposeRunner) RunBackupManifest(_ context.Context, stamp string) (*Manifest, []LocalArtifact, error) {
	r.calls++
	entries, err := PlanBackupSet(PlannerConfig{OutDir: r.dir, Stamp: stamp, IncludeMail: true})
	if err != nil {
		return nil, nil, err
	}
	artifacts := make([]LocalArtifact, 0, len(entries))
	manifestArtifacts := make([]Artifact, 0, len(entries))
	slots := make(map[string]Slot)
	for _, entry := range entries {
		file := filepath.Join(r.dir, entry.Name)
		data := []byte("online compose fixture " + entry.Kind)
		if err := os.WriteFile(file, data, 0o600); err != nil {
			return nil, nil, err
		}
		sum := sha256.Sum256(data)
		hexSum := hex.EncodeToString(sum[:])
		artifacts = append(artifacts, LocalArtifact{
			Name:   entry.Name,
			Path:   file,
			Kind:   entry.Kind,
			Size:   int64(len(data)),
			SHA256: hexSum,
		})
		manifestArtifacts = append(manifestArtifacts, Artifact{
			Name:   entry.Name,
			Kind:   entry.Kind,
			Size:   int64(len(data)),
			SHA256: hexSum,
			Mode:   0o600,
		})
	}
	slots[SlotConfigOperator] = Slot{Artifact: "urmail-config-" + stamp + ".tar.gz", ArchivePath: "etc/urmail", Kind: "dir"}
	slots[SlotMailStorage] = Slot{Artifact: "urmail-mail-" + stamp + ".tar.gz", ArchivePath: "srv/urmail/data/mail", Kind: "dir"}
	slots[SlotMailPostfixQueue] = Slot{Artifact: "urmail-postfix-queue-" + stamp + ".tar.gz", ArchivePath: "srv/urmail/config/spool", Kind: "dir"}
	return &Manifest{
		Version:       ManifestVersion3,
		LayoutVersion: LayoutVersion1,
		Scope:         ScopeComplete,
		Consistent:    r.consistent,
		CreatedAt:     time.Now().UTC(),
		Artifacts:     manifestArtifacts,
		Slots:         slots,
	}, artifacts, nil
}

func (r *onlineComposeRunner) RunBackup(ctx context.Context, stamp string) ([]LocalArtifact, string, bool, error) {
	m, artifacts, err := r.RunBackupManifest(ctx, stamp)
	if err != nil {
		return nil, "", false, err
	}
	return artifacts, m.Scope, m.Consistent, nil
}

func TestWorkerOnlineComposePG16EncryptsUploadsVerifiesAndPrunes(t *testing.T) {
	ctx := context.Background()
	pool := openBackupRunsSQLitePool(t)
	store := newRetentionStore()
	identity, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)

	// Seed an old online-compose generation so retention pruning exercises
	// consistent_maintenance=false manifests as well.
	oldCreated := now.Add(-10 * 24 * time.Hour)
	oldStamp := StampFor(oldCreated)
	oldManifest := &Manifest{
		Version:       ManifestVersion3,
		LayoutVersion: LayoutVersion1,
		Scope:         ScopeComplete,
		Consistent:    false,
		CreatedAt:     oldCreated,
		Encryption:    &EncryptionInfo{Algorithm: EncryptionAlgorithmAge, Recipient: identity.Recipient().String()},
		Slots: map[string]Slot{
			SlotMailPostfixQueue: {Artifact: "urmail-postfix-queue-" + oldStamp + ".tar.gz", ArchivePath: "srv/urmail/config/spool", Kind: "dir"},
		},
	}
	oldEntries, _ := PlanBackupSet(PlannerConfig{OutDir: t.TempDir(), Stamp: oldStamp, IncludeMail: true})
	for _, entry := range oldEntries {
		raw := []byte("old online compose " + entry.Kind)
		var cipher strings.Builder
		r, err := ParseRecipient(identity.Recipient().String())
		if err != nil {
			t.Fatal(err)
		}
		if err := EncryptTo(&cipher, strings.NewReader(string(raw)), r); err != nil {
			t.Fatal(err)
		}
		a := Artifact{
			Name:            entry.Name,
			Kind:            entry.Kind,
			Size:            int64(len(raw)),
			SHA256:          sha256Hex(raw),
			Mode:            0o600,
			EncryptedName:   EncryptedName(entry.Name),
			EncryptedSize:   int64(cipher.Len()),
			EncryptedSHA256: sha256Hex([]byte(cipher.String())),
			Algorithm:       EncryptionAlgorithmAge,
		}
		oldManifest.Artifacts = append(oldManifest.Artifacts, a)
		if err := store.Upload(ctx, a.EncryptedName, strings.NewReader(cipher.String()), int64(cipher.Len())); err != nil {
			t.Fatal(err)
		}
	}
	oldEncoded, err := json.MarshalIndent(oldManifest, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	oldName := ManifestName(oldStamp)
	oldRaw := string(oldEncoded) + "\n"
	if err := store.Upload(ctx, oldName, strings.NewReader(oldRaw), int64(len(oldRaw))); err != nil {
		t.Fatal(err)
	}

	// Without AllowOnlineSnapshot, consistent_maintenance=false must still fail closed.
	strictRunner := &onlineComposeRunner{dir: t.TempDir(), consistent: false}
	strictWorker := &Worker{
		Pool:       pool,
		Runner:     strictRunner,
		Store:      store,
		Recipient:  identity.Recipient().String(),
		OffsiteURI: "s3://compose-backups/urmail",
		Now:        func() time.Time { return now },
	}
	if err := strictWorker.RunOnce(ctx); err == nil || !strings.Contains(err.Error(), "not a complete maintenance backup") {
		t.Fatalf("expected strict worker to reject online snapshot, got: %v", err)
	}

	// With AllowOnlineSnapshot, the full encrypt -> upload -> verify -> retention -> DB pipeline succeeds.
	runner := &onlineComposeRunner{dir: t.TempDir(), consistent: false}
	worker := &Worker{
		Pool:                pool,
		Runner:              runner,
		Store:               store,
		Recipient:           identity.Recipient().String(),
		OffsiteURI:          "s3://compose-backups/urmail",
		AllowOnlineSnapshot: true,
		Force:               true,
		Retention:           RetentionPolicy{KeepDaily: 1, KeepWeekly: 0, KeepMonthly: 0},
		Now:                 func() time.Time { return now },
	}
	if err := worker.RunOnce(ctx); err != nil {
		t.Fatalf("online compose worker RunOnce failed: %v", err)
	}

	health, err := (&StateRecorder{Pool: pool}).LastRunHealth(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if health.State != StateSuccess || health.OffsiteState != OffsiteStateUploaded {
		t.Fatalf("expected state=success offsite_state=uploaded, got state=%q offsite=%q error=%q", health.State, health.OffsiteState, health.Error)
	}
	if _, ok := store.objects[oldName]; ok {
		t.Fatalf("expected old online-compose generation %s to be pruned by retention", oldName)
	}
}

func TestWorkerIntervalSkipVsForce(t *testing.T) {
	ctx := context.Background()
	pool := openBackupRunsSQLitePool(t)
	store := newRetentionStore()
	identity, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)

	// Record a recent successful run 1 hour ago (newer than 24h interval).
	recorder := &StateRecorder{Pool: pool}
	uid, err := recorder.StartRun(ctx, ScopeComplete, now.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if err := recorder.SetOffsiteState(ctx, uid, OffsiteStateUploaded); err != nil {
		t.Fatal(err)
	}
	if err := recorder.FinishRun(ctx, uid, true, nil, 1024, time.Second, ManifestName(StampFor(now.Add(-time.Hour))), "s3://compose-backups/urmail", 0); err != nil {
		t.Fatal(err)
	}

	runner := &onlineComposeRunner{dir: t.TempDir(), consistent: false}
	timerWorker := &Worker{
		Pool:                pool,
		Runner:              runner,
		Store:               store,
		Recipient:           identity.Recipient().String(),
		OffsiteURI:          "s3://compose-backups/urmail",
		AllowOnlineSnapshot: true,
		Interval:            24 * time.Hour,
		Force:               false,
		Now:                 func() time.Time { return now },
	}
	if err := timerWorker.RunOnce(ctx); err != nil {
		t.Fatalf("timer RunOnce failed: %v", err)
	}
	if runner.calls != 0 {
		t.Fatalf("expected timer run within 24h interval to skip, got %d calls", runner.calls)
	}

	// Manual run with Force=true executes immediately despite recent success.
	manualWorker := &Worker{
		Pool:                pool,
		Runner:              runner,
		Store:               store,
		Recipient:           identity.Recipient().String(),
		OffsiteURI:          "s3://compose-backups/urmail",
		AllowOnlineSnapshot: true,
		Interval:            24 * time.Hour,
		Force:               true,
		Now:                 func() time.Time { return now },
	}
	if err := manualWorker.RunOnce(ctx); err != nil {
		t.Fatalf("forced RunOnce failed: %v", err)
	}
	if runner.calls != 1 {
		t.Fatalf("expected forced run to execute immediately, got %d calls", runner.calls)
	}
}
