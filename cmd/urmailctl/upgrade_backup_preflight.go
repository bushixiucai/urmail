package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/bushixiucai/urmail/internal/backupauto"
	"github.com/bushixiucai/urmail/internal/config"
	"github.com/bushixiucai/urmail/internal/db"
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
	if cfg.DatabaseURLPlatform == "" {
		return evidence, errors.New("backup preflight requires URMAIL_DATABASE_URL_PLATFORM")
	}
	pool, err := db.OpenPlatform(ctx, cfg.DatabaseURLPlatform)
	if err != nil {
		return evidence, err
	}
	defer pool.Close()
	row, err := latestBackupPreflightRow(ctx, pool)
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
	latest, err := latestBackupPreflightRow(ctx, pool)
	if err != nil {
		return evidence, err
	}
	if latest != row {
		return evidence, errors.New("the newest backup changed during preflight")
	}
	return dashboardBackupEvidence{RunID: row.id, State: row.health.State, OffsiteState: row.health.OffsiteState, FinishedAt: row.finished, ManifestName: name, ManifestSHA256: digest}, nil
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

func latestBackupPreflightRow(ctx context.Context, pool *db.Pool) (backupPreflightRow, error) {
	var row backupPreflightRow
	tx, err := pool.PlatformTx(ctx)
	if err != nil {
		return row, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	err = tx.QueryRow(ctx, `SELECT id, run_uid, state, scope, started_at, finished_at,
		manifest_name, offsite_state, offsite_uri FROM backup_runs
		ORDER BY id DESC LIMIT 1`).
		Scan(&row.id, &row.health.RunUID, &row.health.State, &row.health.Scope, &row.health.StartedAt,
			&row.finished, &row.health.ManifestName, &row.health.OffsiteState, &row.health.OffsiteURI)
	if err != nil {
		return row, fmt.Errorf("read newest completed backup from PostgreSQL: %w", err)
	}
	row.health.StartedAt = row.health.StartedAt.UTC()
	row.finished = row.finished.UTC()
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
