package reversemigrate

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/backupauto"
)

func writeTestArtifact(t *testing.T, dir, name, kind string, data []byte) backupauto.Artifact {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatalf("write artifact %s: %v", name, err)
	}
	sum := sha256.Sum256(data)
	return backupauto.Artifact{
		Name:   name,
		Kind:   kind,
		Size:   int64(len(data)),
		SHA256: hex.EncodeToString(sum[:]),
		Mode:   0o600,
	}
}

func buildValidV3ManifestFixture(t *testing.T, stamp string) (string, string, backupauto.Manifest) {
	t.Helper()
	dir := t.TempDir()
	sqliteData := []byte("sqlite-snapshot-bytes")
	sqliteName := "urmail-" + stamp + ".sqlite"
	aSQLite := writeTestArtifact(t, dir, sqliteName, backupauto.KindSqliteSnapshot, sqliteData)
	aConfig := writeTestArtifact(t, dir, "urmail-config-"+stamp+".tar.gz", backupauto.KindConfigTar, []byte("config-tar"))
	aMail := writeTestArtifact(t, dir, "urmail-mail-"+stamp+".tar.gz", backupauto.KindMailTar, []byte("mail-tar"))
	aQueue := writeTestArtifact(t, dir, "urmail-postfix-queue-"+stamp+".tar.gz", backupauto.KindPostfixQueueTar, []byte("queue-tar"))
	aTopo := writeTestArtifact(t, dir, "urmail-topology-"+stamp+".tar.gz", "compose_topology_tar", []byte("topo-tar"))

	m := backupauto.Manifest{
		Version:       backupauto.ManifestVersion3,
		LayoutVersion: backupauto.LayoutVersion1,
		Scope:         "local-mail-and-metadata",
		Consistent:    true,
		CreatedAt:     time.Date(2026, 12, 2, 14, 47, 0, 0, time.UTC),
		Artifacts:     []backupauto.Artifact{aSQLite, aConfig, aMail, aQueue, aTopo},
		Slots: map[string]backupauto.Slot{
			backupauto.SlotMailPostfixQueue: {
				Artifact:    aQueue.Name,
				ArchivePath: "home/user-data/config/spool",
				Kind:        "dir",
				TargetPath:  "/home/user-data/config/spool",
			},
		},
	}
	manifestPath := filepath.Join(dir, "urmail-"+stamp+".manifest.json")
	writeManifestJSON(t, manifestPath, m)
	return manifestPath, filepath.Join(dir, sqliteName), m
}

func writeManifestJSON(t *testing.T, path string, m backupauto.Manifest) {
	t.Helper()
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("write manifest %s: %v", path, err)
	}
}

func TestVerifyBackupManifestCompleteV3Success(t *testing.T) {
	const stamp = "20261202T144541Z"
	manifestPath, sqlitePath, _ := buildValidV3ManifestFixture(t, stamp)

	rep, err := VerifyBackupManifest(manifestPath, sqlitePath, stamp)
	if err != nil {
		t.Fatalf("VerifyBackupManifest failed: %v", err)
	}
	if !rep.Verified || !rep.ConsistentMaintenance {
		t.Fatalf("expected verified & consistent report, got %+v", rep)
	}
	if rep.Generation != stamp || rep.ArtifactsVerified != 5 {
		t.Fatalf("unexpected generation/artifact count: %+v", rep)
	}
	if rep.QueueArchiveName != "urmail-postfix-queue-"+stamp+".tar.gz" {
		t.Fatalf("unexpected queue archive name: %q", rep.QueueArchiveName)
	}
}

func TestVerifyBackupManifestRejectsInvalidCases(t *testing.T) {
	const stamp = "20261202T144541Z"

	t.Run("non_consistent_maintenance", func(t *testing.T) {
		manifestPath, sqlitePath, m := buildValidV3ManifestFixture(t, stamp)
		m.Consistent = false
		writeManifestJSON(t, manifestPath, m)
		if _, err := VerifyBackupManifest(manifestPath, sqlitePath, stamp); err == nil || !strings.Contains(err.Error(), "consistent_maintenance=true") {
			t.Fatalf("expected consistent_maintenance error, got %v", err)
		}
	})

	t.Run("missing_postfix_queue_artifact", func(t *testing.T) {
		manifestPath, sqlitePath, m := buildValidV3ManifestFixture(t, stamp)
		m.Artifacts = []backupauto.Artifact{m.Artifacts[0], m.Artifacts[1], m.Artifacts[2]}
		writeManifestJSON(t, manifestPath, m)
		if _, err := VerifyBackupManifest(manifestPath, sqlitePath, stamp); err == nil || !strings.Contains(err.Error(), "postfix_queue_tar") {
			t.Fatalf("expected missing postfix_queue_tar error, got %v", err)
		}
	})

	t.Run("missing_postfix_queue_slot_v3", func(t *testing.T) {
		manifestPath, sqlitePath, m := buildValidV3ManifestFixture(t, stamp)
		m.Slots = map[string]backupauto.Slot{
			backupauto.SlotMailStorage: {
				Artifact:    "urmail-mail-" + stamp + ".tar.gz",
				ArchivePath: "home/user-data/mail",
				Kind:        "dir",
			},
		}
		writeManifestJSON(t, manifestPath, m)
		if _, err := VerifyBackupManifest(manifestPath, sqlitePath, stamp); err == nil || !strings.Contains(err.Error(), backupauto.SlotMailPostfixQueue) {
			t.Fatalf("expected missing mail/postfix-queue slot error, got %v", err)
		}
	})

	t.Run("tampered_artifact_sha256", func(t *testing.T) {
		manifestPath, sqlitePath, m := buildValidV3ManifestFixture(t, stamp)
		m.Artifacts[3].SHA256 = strings.Repeat("0", 64)
		writeManifestJSON(t, manifestPath, m)
		if _, err := VerifyBackupManifest(manifestPath, sqlitePath, stamp); err == nil || !strings.Contains(err.Error(), "sha256 mismatch") {
			t.Fatalf("expected sha256 mismatch error, got %v", err)
		}
	})

	t.Run("artifact_size_mismatch", func(t *testing.T) {
		manifestPath, sqlitePath, m := buildValidV3ManifestFixture(t, stamp)
		m.Artifacts[2].Size++
		writeManifestJSON(t, manifestPath, m)
		if _, err := VerifyBackupManifest(manifestPath, sqlitePath, stamp); err == nil || !strings.Contains(err.Error(), "size=") {
			t.Fatalf("expected size mismatch error, got %v", err)
		}
	})

	t.Run("sqlite_sha256_mismatch", func(t *testing.T) {
		manifestPath, _, _ := buildValidV3ManifestFixture(t, stamp)
		otherSQLite := filepath.Join(t.TempDir(), "other.sqlite")
		if err := os.WriteFile(otherSQLite, []byte("different-sqlite-bytes"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := VerifyBackupManifest(manifestPath, otherSQLite, stamp); err == nil || !strings.Contains(err.Error(), "sha256 does not match") {
			t.Fatalf("expected sqlite sha256 mismatch error, got %v", err)
		}
	})

	t.Run("generation_mismatch", func(t *testing.T) {
		manifestPath, sqlitePath, _ := buildValidV3ManifestFixture(t, stamp)
		if _, err := VerifyBackupManifest(manifestPath, sqlitePath, "20261202T144542Z"); err == nil || !strings.Contains(err.Error(), "does not match expected generation") {
			t.Fatalf("expected generation mismatch error, got %v", err)
		}
	})

	t.Run("symlink_artifact_rejected", func(t *testing.T) {
		manifestPath, sqlitePath, m := buildValidV3ManifestFixture(t, stamp)
		dir := filepath.Dir(manifestPath)
		queuePath := filepath.Join(dir, m.Artifacts[3].Name)
		realTarget := filepath.Join(dir, "real-queue.tar.gz")
		if err := os.Rename(queuePath, realTarget); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(realTarget, queuePath); err != nil {
			t.Fatal(err)
		}
		if _, err := VerifyBackupManifest(manifestPath, sqlitePath, stamp); err == nil || !strings.Contains(err.Error(), "symlinks rejected") {
			t.Fatalf("expected symlink rejection error, got %v", err)
		}
	})

	t.Run("bad_manifest_filename", func(t *testing.T) {
		badPath := filepath.Join(t.TempDir(), "manifest.json")
		if err := os.WriteFile(badPath, []byte(`{}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := VerifyBackupManifest(badPath, "", ""); err == nil || !strings.Contains(err.Error(), "urmail-<STAMP>.manifest.json") {
			t.Fatalf("expected bad filename error, got %v", err)
		}
	})
}

func TestReconciliationPassesWithVerifiedManifestInspectedEmptyQueueAndExternalDNS(t *testing.T) {
	cfg := Config{
		SQLitePath:                "/source.sqlite",
		TargetPGURL:               "postgres://urmail_migrate@127.0.0.1:5432/urmail",
		BackupManifestPath:        "/var/backups/urmail/urmail-20261202T144541Z.manifest.json",
		SrcMaildir:                "/source/mail",
		TgtMaildir:                "/target/mail",
		SrcQueueInspected:         true,
		SrcTLSCert:                "/source/tls.crt",
		SrcTLSKey:                 "/source/tls.key",
		TgtTLSCert:                "/target/tls.crt",
		TgtTLSKey:                 "/target/tls.key",
		TLSBackupDir:              "/protected/tls-backup",
		ExternalDNSNoManagedZones: true,
	}
	rep := Report{
		Isolation: IsolationReport{State: LockStateLocked},
		Backup:    &BackupManifestReport{Verified: true, Generation: "20261202T144541Z"},
		DB:        &DBReport{ZeroDiff: true},
		Maildir:   &MaildirReport{},
		IMAP:      &IMAPReport{UIDValidityMatch: true},
		Queue:     &QueueReport{},
		TLS:       &TLSReport{Verified: true},
		DNS:       &DNSReport{Verified: true, ZeroDNSCutover: true, ZonesChecked: 0},
	}

	if blockers := productionReconciliationBlockers(cfg, rep); len(blockers) != 0 {
		t.Fatalf("expected zero reconciliation blockers, got %v", blockers)
	}

	// Reject if ManagedZoneChanged=true even when ExternalDNSNoManagedZones=true.
	changedCfg := cfg
	changedCfg.ManagedZoneChanged = true
	if blockers := productionReconciliationBlockers(changedCfg, rep); len(blockers) == 0 {
		t.Fatal("expected blockers when ManagedZoneChanged=true with zero zone files")
	}

	// Reject if Backup is not verified.
	unverifiedRep := rep
	unverifiedRep.Backup = &BackupManifestReport{Verified: false}
	if blockers := productionReconciliationBlockers(cfg, unverifiedRep); len(blockers) == 0 {
		t.Fatal("expected blockers when Backup.Verified=false")
	}
}
