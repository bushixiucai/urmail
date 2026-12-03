package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/config"
)

func TestAutomaticBackupWriterBoundaryAndReceiptValidation(t *testing.T) {
	current := backupWriterUnits()
	for _, unit := range current {
		if strings.Contains(unit, "backup-auto") {
			t.Fatal("backup maintenance would stop its own cgroup", unit)
		}
	}
	restoreHas := map[string]bool{}
	for _, unit := range restoreWriterUnits {
		restoreHas[unit] = true
	}
	for _, unit := range []string{"urmail-backup-auto.timer", "urmail-backup-auto.service"} {
		if !restoreHas[unit] {
			t.Fatal("restore leaves a backup writer running", unit)
		}
	}
	receipt := backupMaintenanceReceipt{Version: 1, CreatedAt: time.Now(), Units: []string{"urmaild-agent.service", "urmaild.service"}}
	if err := validateBackupMaintenanceReceipt(receipt); err != nil {
		t.Fatal(err)
	}
	for _, units := range [][]string{{"urmail-backup-auto.service"}, {"other.service"}, {"urmaild.service", "urmaild.service"}} {
		receipt.Units = units
		if validateBackupMaintenanceReceipt(receipt) == nil {
			t.Fatal("unowned or duplicate unit accepted", units)
		}
	}
}
func TestBackupGenerationStampRejectsPathAndMalformedInputBeforeMaintenance(t *testing.T) {
	for _, stamp := range []string{"../other", "20261028T120000Z/owned", "20261328T120000Z", "20261028", ""} {
		err := runBackup(context.Background(), []string{"--include-mail", "--maintenance", "--stamp", stamp})
		if err == nil || !strings.Contains(err.Error(), "stamp") {
			t.Fatal("invalid stamp reached maintenance", stamp, err)
		}
	}
	if err := runBackup(context.Background(), []string{"--stamp"}); err == nil {
		t.Fatal("missing stamp accepted")
	}
}
func TestAutomaticBackupEntrypointsRejectArguments(t *testing.T) {
	if runBackupAuto(t.Context(), []string{"--out-dir", "/tmp"}) == nil {
		t.Fatal("automatic job accepts caller paths")
	}
	if runBackupAutoResume(t.Context(), []string{"other.service"}) == nil {
		t.Fatal("automatic resume accepts caller units")
	}
}

func TestComposeBackupAutoDelegatesToHostWithoutTouchingWorkerState(t *testing.T) {
	oldUID, oldLoad := backupAutoEffectiveUID, backupAutoLoadConfig
	backupAutoEffectiveUID = func() int { return 0 }
	backupAutoLoadConfig = func() (*config.Config, error) {
		return &config.Config{StorageRoot: "/home/user-data", DBEngine: "sqlite"}, nil
	}
	t.Cleanup(func() {
		backupAutoEffectiveUID, backupAutoLoadConfig = oldUID, oldLoad
	})
	if err := runBackupAuto(t.Context(), nil); err != nil {
		t.Fatalf("SQLite Compose backup worker did not delegate: %v", err)
	}
}

func TestComposePG16BackupAutoDoesNotShortCircuit(t *testing.T) {
	t.Setenv("URMAIL_CONFIG_DIR", "/srv/urmail/config")
	t.Setenv("URMAIL_MAINTENANCE_ROOT", t.TempDir())
	oldUID, oldLoad := backupAutoEffectiveUID, backupAutoLoadConfig
	backupAutoEffectiveUID = func() int { return 0 }
	backupAutoLoadConfig = func() (*config.Config, error) {
		return &config.Config{StorageRoot: "/srv/urmail/data/mail", DBEngine: "postgres"}, nil
	}
	t.Cleanup(func() {
		backupAutoEffectiveUID, backupAutoLoadConfig = oldUID, oldLoad
	})
	// Without a root-owned maintenance dir, backupLock fails — proving PG16 Compose
	// entered the real backup-auto pipeline instead of short-circuiting as a no-op.
	if err := runBackupAuto(t.Context(), nil); err == nil {
		t.Fatal("Compose PG16 backup-auto short-circuited as a no-op")
	}
	if err := runBackupAuto(t.Context(), []string{"--force"}); err == nil {
		t.Fatal("Compose PG16 backup-auto --force short-circuited as a no-op")
	}
}

func TestRunBackupOnlineComposeAndMaintenanceReceipt(t *testing.T) {
	stamp := "20261203T120000Z"
	if err := runBackup(t.Context(), []string{"--include-mail", "--stamp", stamp}); err == nil || !strings.Contains(err.Error(), "--maintenance") {
		t.Fatalf("expected --include-mail without mode flag to require --maintenance, got: %v", err)
	}
	if err := runBackup(t.Context(), []string{"--include-mail", "--maintenance", "--online-compose", "--stamp", stamp}); err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
		t.Fatalf("expected mutually exclusive error, got: %v", err)
	}

	// --maintenance on Compose runtime must still strictly require the writers-stopped receipt.
	t.Setenv("URMAIL_ALLOW_TEST_USER", "1")
	t.Setenv("URMAIL_CONFIG_DIR", "/srv/urmail/config")
	maintDir := t.TempDir()
	if err := os.Chmod(maintDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("URMAIL_MAINTENANCE_ROOT", maintDir)
	if _, err := pauseBackupWritersForGeneration(t.Context(), &config.Config{StorageRoot: "/srv/urmail/data/mail"}, stamp); err == nil {
		t.Fatal("expected --maintenance Compose path to strictly require writers-stopped receipt")
	}

	// runTarArchive tolerates GNU tar exit code 1 only when allowChanged is true, and fails on exit code > 1.
	scriptDir := t.TempDir()
	exit1 := filepath.Join(scriptDir, "tar-exit1.sh")
	exit2 := filepath.Join(scriptDir, "tar-exit2.sh")
	if err := os.WriteFile(exit1, []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exit2, []byte("#!/bin/sh\nexit 2\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	oldTar := tarExecutable
	t.Cleanup(func() { tarExecutable = oldTar })
	tarExecutable = exit1
	if err := runTarArchive(t.Context(), true, "-czf", "out.tar.gz"); err != nil {
		t.Fatalf("expected exit code 1 to be tolerated when allowChanged=true, got: %v", err)
	}
	if err := runTarArchive(t.Context(), false, "-czf", "out.tar.gz"); err == nil {
		t.Fatal("expected exit code 1 to fail when allowChanged=false")
	}
	tarExecutable = exit2
	if err := runTarArchive(t.Context(), true, "-czf", "out.tar.gz"); err == nil {
		t.Fatal("expected tar exit code > 1 to fail even when allowChanged=true")
	}
}
