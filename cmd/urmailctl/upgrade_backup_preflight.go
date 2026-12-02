package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/bushixiucai/urmail/internal/backupauto"
	"github.com/bushixiucai/urmail/internal/config"
	"github.com/bushixiucai/urmail/internal/sqlitedb"
)

type dashboardBackupEvidence struct {
	RunID          int64     `json:"run_id"`
	State          string    `json:"state"`
	OffsiteState   string    `json:"offsite_state"`
	FinishedAt     time.Time `json:"finished_at"`
	ManifestName   string    `json:"manifest_name"`
	ManifestSHA256 string    `json:"manifest_sha256"`
}

func runUpgradeBackupPreflight(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("backup-preflight", flag.ContinueOnError)
	runID := flags.Int64("run-id", 0, "exact backup_runs.id to verify")
	since := flags.String("since", "", "start of the maintenance round in RFC3339 format")
	if err := flags.Parse(args); err != nil {
		return err
	}
	start, err := time.Parse(time.RFC3339, *since)
	if err != nil || flags.NArg() != 0 {
		return errors.New("usage: upgrade backup-preflight --run-id ID --since RFC3339 (current or past)")
	}
	evidence, err := verifyDashboardBackup(ctx, *runID, start)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(evidence)
}

// verifyDashboardBackup reads the configured ledger and spool without acquiring
// a maintenance fence or writing an upgrade receipt.
func verifyDashboardBackup(ctx context.Context, runID int64, since time.Time) (dashboardBackupEvidence, error) {
	var evidence dashboardBackupEvidence
	if runID <= 0 || since.IsZero() || since.After(time.Now()) {
		return evidence, errors.New("backup preflight requires a positive run ID and a current or past round start")
	}
	cfg, err := config.Load()
	if err != nil {
		return evidence, errors.New("backup preflight could not load the configured database")
	}
	if !cfg.IsSQLite() {
		return evidence, errors.New("backup preflight requires the configured SQLite ledger")
	}
	db, err := openBackupLedgerReadOnly(cfg.SQLitePath)
	if err != nil {
		return evidence, err
	}
	defer func() { _ = db.Close() }()
	row, err := latestBackupPreflightRow(ctx, db)
	if err != nil {
		return evidence, err
	}
	now := time.Now().UTC()
	if row.id != runID {
		return evidence, errors.New("the selected backup is not the newest ledger row")
	}
	if row.health.State != backupauto.StateSuccess || row.health.OffsiteState != backupauto.OffsiteStateUploaded || strings.TrimSpace(row.health.OffsiteURI) == "" {
		return evidence, errors.New("the selected backup must be successful with a recorded upload")
	}
	if row.health.StartedAt.Before(since) || row.finished.Before(row.health.StartedAt) || row.finished.After(now) {
		return evidence, errors.New("backup run times are outside the current round")
	}
	if _, err := checkFreshBackupRow(&row.health, DefaultFreshBackupWindow, now); err != nil {
		return evidence, err
	}

	spool := backupSpoolDir()
	name := row.health.ManifestName
	stamp, err := manifestStamp(name)
	if err != nil || name != backupauto.ManifestName(stamp) || !filepath.IsAbs(spool) {
		return evidence, errors.New("backup generation must have a canonical name in the configured spool")
	}
	generation, err := time.Parse("20060102T150405Z", stamp)
	if err != nil || generation.Before(since) || generation.After(row.finished) {
		return evidence, errors.New("backup generation is outside the current round")
	}
	digest, err := checkRoundBackupManifest(spool, name, generation, row.finished)
	if err != nil {
		return evidence, err
	}
	if err := verifyFreeSpace(spool); err != nil {
		return evidence, err
	}
	// Hashing large archives can take minutes. Do not report a row that was
	// superseded or edited while checking its files.
	latest, err := latestBackupPreflightRow(ctx, db)
	if err != nil {
		return evidence, err
	}
	if latest != row {
		return evidence, errors.New("the newest backup changed during preflight")
	}
	return dashboardBackupEvidence{RunID: row.id, State: row.health.State, OffsiteState: row.health.OffsiteState, FinishedAt: row.finished, ManifestName: name, ManifestSHA256: digest}, nil
}

func openBackupLedgerReadOnly(path string) (*sql.DB, error) {
	if !filepath.IsAbs(path) {
		return nil, errors.New("the configured SQLite path must be absolute")
	}
	file, err := openPreflightFile(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()

	// A read-only SQLite connection may create WAL sidecars on a writable
	// directory. Require the live index and WAL before opening a WAL ledger.
	// immutable=1 would silently ignore a live WAL.
	var header [20]byte
	if _, err := io.ReadFull(file, header[:]); err != nil {
		return nil, err
	}
	if header[18] == 2 || header[19] == 2 {
		for _, suffix := range []string{"-wal", "-shm"} {
			info, err := os.Lstat(path + suffix)
			if err != nil || !info.Mode().IsRegular() {
				return nil, errors.New("live WAL and shared-memory files are required for read-only preflight")
			}
		}
	}
	dsn := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&readonly_shm=1&_pragma=query_only(1)&_pragma=busy_timeout(5000)"}
	return sql.Open("sqlite", dsn.String())
}

func openPreflightFile(path string) (*os.File, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0) // #nosec G304 -- local operator-selected regular file opened read-only without following the final symlink.
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, errors.New("backup preflight requires regular files")
	}
	return file, nil
}

type backupPreflightRow struct {
	id       int64
	finished time.Time
	health   backupauto.RunHealth
}

func latestBackupPreflightRow(ctx context.Context, db *sql.DB) (backupPreflightRow, error) {
	// Match LastRunHealth's ORDER BY exactly. Read ID, times and migration
	// state in the same SQLite statement snapshot as the run fields.
	var row backupPreflightRow
	var started, finished int64
	err := db.QueryRowContext(ctx, `SELECT id, run_uid, state, scope, started_at, finished_at,
		manifest_name, offsite_state, offsite_uri FROM backup_runs
		WHERE (SELECT user_version FROM pragma_user_version) = ?
		AND NOT EXISTS (SELECT 1 FROM schema_migrations WHERE dirty <> 0)
		ORDER BY id DESC LIMIT 1`, sqlitedb.ExpectedSchemaVersion).
		Scan(&row.id, &row.health.RunUID, &row.health.State, &row.health.Scope, &started,
			&finished, &row.health.ManifestName, &row.health.OffsiteState, &row.health.OffsiteURI)
	if err != nil {
		return row, fmt.Errorf("read newest completed backup from the configured SQLite schema: %w", err)
	}
	row.health.StartedAt = time.UnixMicro(started).UTC()
	row.finished = time.UnixMicro(finished).UTC()
	return row, nil
}

func checkRoundBackupManifest(spool, name string, generation, finished time.Time) (string, error) {
	file, err := openPreflightFile(filepath.Join(spool, name))
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	hash := sha256.New()
	manifest, err := backupauto.DecodeManifest(io.TeeReader(file, hash))
	if err != nil {
		return "", err
	}
	if manifest.Version < backupauto.ManifestVersion2 || manifest.Scope != backupauto.ScopeComplete || !manifest.Consistent {
		return "", errors.New("backup requires a complete, maintenance-consistent v2 or v3 manifest")
	}
	if manifest.CreatedAt.Before(generation) || manifest.CreatedAt.After(finished) {
		return "", errors.New("backup manifest creation time does not match the ledger generation")
	}
	artifacts, err := backupauto.ArtifactByName(manifest)
	if err != nil {
		return "", err
	}
	if manifest.Version == backupauto.ManifestVersion3 {
		if err := validatePostfixQueueManifestSlot(manifest, nil); err != nil {
			return "", err
		}
		for _, required := range []string{backupauto.SlotMailStorage, backupauto.SlotMailPostfixQueue, backupauto.SlotConfigOperator, backupauto.SlotConfigMasterKey, backupauto.SlotConfigAgentCerts} {
			if _, ok := manifest.Slots[required]; !ok {
				return "", fmt.Errorf("missing required backup slot %s", required)
			}
		}
		for slotName, slot := range manifest.Slots {
			_, wantKind := targetDirectoryForSlot(slotName, nil, "")
			if wantKind == "" || slot.Kind != wantKind || filepath.IsAbs(slot.ArchivePath) || filepath.Clean(slot.ArchivePath) != slot.ArchivePath {
				return "", fmt.Errorf("backup slot %s has an invalid kind or archive path", slotName)
			}
			want := backupauto.KindConfigTar
			if slotName == backupauto.SlotMailPostfixQueue {
				want = backupauto.KindPostfixQueueTar
			} else if strings.HasPrefix(slotName, "mail/") {
				want = backupauto.KindMailTar
			}
			if artifacts[slot.Artifact].Kind != want {
				return "", fmt.Errorf("backup slot %s references an incorrect archive", slotName)
			}
		}
	}
	if e := manifest.Encryption; e != nil {
		if _, err := backupauto.ParseRecipient(e.Recipient); err != nil || e.Algorithm != backupauto.EncryptionAlgorithmAge {
			return "", errors.New("invalid backup encryption metadata")
		}
	}
	for _, a := range manifest.Artifacts {
		if manifest.Encryption == nil {
			if a.Algorithm != "" || a.EncryptedName != "" || a.EncryptedSHA256 != "" || a.EncryptedSize != 0 {
				return "", errors.New("encrypted artifact requires backup encryption metadata")
			}
		} else if a.Algorithm != backupauto.EncryptionAlgorithmAge || a.EncryptedName != backupauto.EncryptedName(a.Name) {
			return "", errors.New("invalid encrypted backup artifact metadata")
		}
	}
	if err := verifyGenerationFiles(spool, name, true, manifest.Artifacts, true); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", hash.Sum(nil)), nil
}
