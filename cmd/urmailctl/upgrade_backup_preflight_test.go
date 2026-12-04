package main

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filippo.io/age"

	"github.com/bushixiucai/urmail/internal/backupauto"
	"github.com/bushixiucai/urmail/internal/sqlitedb"
)

func TestUpgradeBackupPreflightSelectsFreshSQLiteGeneration(t *testing.T) {
	ctx := t.Context()
	if since := os.Getenv("URMAIL_TEST_BACKUP_CLI_SINCE"); since != "" {
		if err := runUpgrade(ctx, []string{"backup-preflight", "--run-id", "17", "--since", since}); err != nil {
			t.Fatal(err)
		}
		return
	}
	path := buildRestoreFixture(t, t.TempDir(), "ledger #1.sqlite")
	setSqlitePreflightEnv(t, path)
	spool := t.TempDir()
	t.Setenv("URMAIL_BACKUP_SPOOL", spool)
	root := t.TempDir()
	t.Setenv("URMAIL_MAINTENANCE_ROOT", root)
	db, err := sqlitedb.OpenExisting(ctx, path, sqlitedb.ExpectedSchemaVersion)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()

	start := time.Now().UTC().Truncate(time.Second).Add(-2 * time.Minute)
	gen := start.Add(time.Minute)
	finish := gen.Add(5 * time.Second)
	stamp := backupauto.StampFor(gen)
	name := writeGeneration(t, spool, stamp, sqliteArts(stamp))
	manifestPath := filepath.Join(spool, name)
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var m backupauto.Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	m.Version, m.LayoutVersion, m.CreatedAt, m.Consistent = 3, 1, gen, true
	configName := "urmail-config-" + stamp + ".tar.gz"
	m.Slots = map[string]backupauto.Slot{
		backupauto.SlotMailStorage:      {ArchivePath: "var/mail", Artifact: "urmail-mail-" + stamp + ".tar.gz", Kind: "dir"},
		backupauto.SlotMailPostfixQueue: {ArchivePath: "var/spool/postfix", Artifact: "urmail-postfix-queue-" + stamp + ".tar.gz", Kind: "dir"},
		backupauto.SlotConfigOperator:   {ArchivePath: "etc/urmail", Artifact: configName, Kind: "dir"},
		backupauto.SlotConfigMasterKey:  {ArchivePath: "etc/urmail/master.key", Artifact: configName, Kind: "file"},
		backupauto.SlotConfigAgentCerts: {ArchivePath: "var/lib/urmail-agent/certs", Artifact: configName, Kind: "dir"},
	}
	encode := func() {
		t.Helper()
		raw, err = json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(manifestPath, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	encode()
	update := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	update(`INSERT INTO backup_runs (id,run_uid,state,scope,started_at,finished_at,manifest_name,offsite_state,offsite_uri)
		VALUES (17,'round-001','success',?,?,?,?,'uploaded','s3://private-host.example/private-spool')`, m.Scope, gen.UnixMicro(), finish.UnixMicro(), name)
	args := []string{"--run-id", "17", "--since", start.Format(time.RFC3339)}
	check := func(t *testing.T, args []string, wantErr bool) {
		t.Helper()
		var out bytes.Buffer
		err := runUpgradeBackupPreflight(ctx, args, &out)
		if (err != nil) != wantErr {
			t.Fatalf("error=%v output=%s want error=%t", err, &out, wantErr)
		}
		if wantErr {
			if out.Len() != 0 {
				t.Fatal("failed check published a success report")
			}
			return
		}
		var report dashboardBackupEvidence
		if err := json.Unmarshal(out.Bytes(), &report); err != nil {
			t.Fatal(err)
		}
		if report != (dashboardBackupEvidence{RunID: 17, State: "success", OffsiteState: "uploaded", FinishedAt: finish, ManifestName: name, ManifestSHA256: fmt.Sprintf("%x", sha256.Sum256(raw))}) || strings.Contains(out.String(), "s3://") {
			t.Fatalf("wrong or unredacted report: %s", &out)
		}
	}
	t.Run("current v3 generation in live WAL and JSON receipt", func(t *testing.T) {
		ledgerFiles := func() [3][32]byte {
			t.Helper()
			var digests [3][32]byte
			for i, suffix := range []string{"", "-wal", "-shm"} {
				b, err := os.ReadFile(path + suffix)
				if err != nil {
					t.Fatal(err)
				}
				digests[i] = sha256.Sum256(b)
			}
			return digests
		}
		// A separate CLI process has its own read-only SQLite shared-memory
		// mapping. The daemon process holds the live writer connection.
		before := ledgerFiles()
		child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestUpgradeBackupPreflightSelectsFreshSQLiteGeneration$")
		child.Env = append(os.Environ(), "URMAIL_TEST_BACKUP_CLI_SINCE="+args[3])
		output, err := child.CombinedOutput()
		if err != nil {
			t.Fatalf("backup-preflight CLI: %v: %s", err, output)
		}
		var receipt dashboardBackupEvidence
		if err := json.NewDecoder(bytes.NewReader(output)).Decode(&receipt); err != nil || receipt.RunID != 17 || receipt.ManifestName != name || receipt.State != "success" || receipt.OffsiteState != "uploaded" {
			t.Fatalf("wrong subprocess receipt: %s (%v)", output, err)
		}
		if ledgerFiles() != before {
			t.Fatal("read-only preflight changed SQLite/WAL/index bytes")
		}
		if files, err := os.ReadDir(root); err != nil || len(files) != 0 {
			t.Fatalf("unexpected maintenance side effects: files=%v err=%v", files, err)
		}
		ro, err := openBackupLedgerReadOnly(path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = ro.Close() }()
		if _, err := ro.ExecContext(ctx, "DELETE FROM backup_runs"); err == nil {
			t.Fatal("read-only verifier connection accepted a write")
		}
	})
	t.Run("wrong run id", func(t *testing.T) { check(t, []string{"--run-id", "16", "--since", start.Format(time.RFC3339)}, true) })
	t.Run("older generation uploaded in this round", func(t *testing.T) {
		update("UPDATE backup_runs SET started_at=?", finish.UnixMicro())
		check(t, []string{"--run-id", "17", "--since", finish.Format(time.RFC3339)}, true)
		update("UPDATE backup_runs SET started_at=?", gen.UnixMicro())
	})
	t.Run("older row cannot skip newest running run", func(t *testing.T) {
		update("INSERT INTO backup_runs (id,run_uid,state,started_at) VALUES (18,'next-001','running',?)", finish.UnixMicro())
		check(t, args, true)
		update("DELETE FROM backup_runs WHERE id=18")
	})
	t.Run("missing completion or future completion", func(t *testing.T) {
		for _, at := range []any{nil, start.UnixMicro(), time.Now().Add(time.Hour).UnixMicro()} {
			update("UPDATE backup_runs SET finished_at=?", at)
			check(t, args, true)
		}
		update("UPDATE backup_runs SET finished_at=?", finish.UnixMicro())
	})
	t.Run("pending local only or missing upload destination", func(t *testing.T) {
		update("UPDATE backup_runs SET offsite_state='pending_local_only'")
		check(t, args, true)
		update("UPDATE backup_runs SET offsite_state='uploaded',offsite_uri=''")
		check(t, args, true)
		update("UPDATE backup_runs SET offsite_uri='s3://private-host.example/private-spool'")
	})
	t.Run("manifest scope consistency version and timestamps", func(t *testing.T) {
		for _, mutate := range []func(){func() { m.Scope = "metadata-only" }, func() { m.Consistent = false }, func() { m.Version = 1 }, func() { m.CreatedAt = finish.Add(time.Hour) }} {
			prev := m
			mutate()
			encode()
			check(t, args, true)
			m = prev
		}
		encode()
	})
	t.Run("missing or mismatched v3 slot", func(t *testing.T) {
		slot := m.Slots[backupauto.SlotMailStorage]
		delete(m.Slots, backupauto.SlotMailStorage)
		encode()
		check(t, args, true)
		m.Slots[backupauto.SlotMailStorage] = m.Slots[backupauto.SlotConfigOperator]
		encode()
		check(t, args, true)
		slot.Kind = "file"
		m.Slots[backupauto.SlotMailStorage] = slot
		encode()
		check(t, args, true)
		slot.Kind = "dir"
		m.Slots[backupauto.SlotMailStorage] = slot
		m.Slots["config/unknown"] = backupauto.Slot{Artifact: configName, ArchivePath: "elsewhere", Kind: "dir"}
		encode()
		check(t, args, true)
		delete(m.Slots, "config/unknown")
		encode()
	})
	t.Run("size or final byte mismatch", func(t *testing.T) {
		m.Artifacts[0].Size++
		encode()
		check(t, args, true)
		m.Artifacts[0].Size--
		encode()
		target := filepath.Join(spool, m.Artifacts[0].Name)
		if err := os.WriteFile(target, []byte("snapshoX"), 0600); err != nil {
			t.Fatal(err)
		}
		check(t, args, true)
		if err := os.WriteFile(target, []byte("snapshot"), 0600); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("complete encrypted v2 requires actual ciphertext", func(t *testing.T) {
		m.Version, m.LayoutVersion, m.Slots = 2, 0, nil
		id, err := age.GenerateX25519Identity()
		if err != nil {
			t.Fatal(err)
		}
		m.Encryption = &backupauto.EncryptionInfo{Algorithm: backupauto.EncryptionAlgorithmAge, Recipient: id.Recipient().String()}
		for i := range m.Artifacts {
			a := &m.Artifacts[i]
			plain, err := os.ReadFile(filepath.Join(spool, a.Name))
			if err != nil {
				t.Fatal(err)
			}
			var encrypted bytes.Buffer
			if err := backupauto.EncryptTo(&encrypted, bytes.NewReader(plain), id.Recipient()); err != nil {
				t.Fatal(err)
			}
			b := encrypted.Bytes()
			a.Algorithm, a.EncryptedName, a.EncryptedSize, a.EncryptedSHA256 = backupauto.EncryptionAlgorithmAge, backupauto.EncryptedName(a.Name), int64(len(b)), fmt.Sprintf("%x", sha256.Sum256(b))
			if err := os.WriteFile(filepath.Join(spool, a.EncryptedName), b, 0600); err != nil {
				t.Fatal(err)
			}
		}
		encode()
		check(t, args, false)
		if err := os.Remove(filepath.Join(spool, m.Artifacts[0].EncryptedName)); err != nil {
			t.Fatal(err)
		}
		check(t, args, true)
	})
}

func TestUpgradeBackupPreflightRefusesToCreateSQLiteFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "closed.sqlite")
	if _, err := openBackupLedgerReadOnly(path); err == nil {
		t.Fatal("accepted a missing database")
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), "PRAGMA journal_mode=WAL; CREATE TABLE sample (value)"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := openBackupLedgerReadOnly(path); err == nil {
		t.Fatal("opened closed WAL database without live sidecars")
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Fatalf("unwanted sidecar creation: %v %v", files, err)
	}
}
