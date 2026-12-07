package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"filippo.io/age"

	"github.com/bushixiucai/urmail/internal/backupauto"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/testdb"
)

var (
	ops009PGBinResolved bool
	ops009PGBin         struct {
		dump, restore, psql string
	}
)

func ops009RequireBinaries(t *testing.T) {
	t.Helper()
	for _, name := range []string{"pg_dump", "pg_restore", "psql"} {
		if _, err := exec.LookPath(name); err != nil {
			t.Skip("PostgreSQL utilities unavailable; skipping OPS-009 drill")
		}
	}
	if !ops009PGBinResolved {
		dump, _ := exec.LookPath("pg_dump")
		restore, _ := exec.LookPath("pg_restore")
		psql, _ := exec.LookPath("psql")
		ops009PGBin.dump, ops009PGBin.restore, ops009PGBin.psql = dump, restore, psql
		ops009PGBinResolved = true
	}
}

func ops009RoleURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	q := u.Query()
	q.Set("role", "urmail_migrate")
	u.RawQuery = q.Encode()
	return u.String()
}

func ops009PSToolURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	q := u.Query()
	if role := q.Get("role"); role != "" {
		q.Del("role")
		options := "-c role=" + role
		if existing := q.Get("options"); existing != "" {
			options = existing + " " + options
		}
		q.Set("options", options)
	}
	u.RawQuery = strings.ReplaceAll(q.Encode(), "+", "%20")
	return u.String()
}

func ops009Release(t *testing.T, dsn string) bool {
	t.Helper()
	pool, err := db.OpenPlatform(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	tx, err := pool.PlatformTx(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	var released bool
	if err = tx.QueryRow(context.Background(), "SELECT urmail_release_restore_quarantine()").Scan(&released); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(context.Background()); err != nil {
		t.Fatal(err)
	}
	return released
}

func ops009RestoreDatabaseArchive(ctx context.Context, dsn, dump, workDir string) error {
	list := exec.CommandContext(ctx, ops009PGBin.restore, "--list", "--", dump)
	var toc restoreTOCBuffer
	list.Stdout = &toc
	list.Stderr = io.Discard
	if err := list.Run(); err != nil {
		return fmt.Errorf("read restore object list: %w", err)
	}
	filtered, err := db.FilterRestoreTOC(toc.String())
	if err != nil {
		return err
	}
	listPath := filepath.Join(workDir, "ops009-restore.list")
	if err = os.WriteFile(listPath, []byte(filtered), 0o600); err != nil {
		return err
	}
	sqlPath := filepath.Join(workDir, "ops009-restore.sql")
	producer := exec.CommandContext(ctx, ops009PGBin.restore, "--no-owner", "--use-list", listPath, "--file=-", "--", dump)
	var sqlBuffer bytes.Buffer
	producer.Stdout = &sqlBuffer
	producer.Stderr = io.Discard
	if err = producer.Run(); err != nil {
		return fmt.Errorf("prepare complete restore SQL: %w", err)
	}
	full := db.RestoreSQLPrefix + sqlBuffer.String() + "\nCOMMIT;\n"
	if err = os.WriteFile(sqlPath, []byte(full), 0o600); err != nil {
		return err
	}
	consumer := exec.CommandContext(ctx, ops009PGBin.psql, "--no-psqlrc", "--set=ON_ERROR_STOP=1", "--file", sqlPath, "--dbname", ops009PSToolURL(ops009RoleURL(dsn)))
	var stderr bytes.Buffer
	consumer.Stderr = &stderr
	if err = consumer.Run(); err != nil {
		return fmt.Errorf("atomic database restore failed; writers remain quarantined: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func ops009RestorePipeline(t *testing.T, dsn, dump, restoreID string) {
	t.Helper()
	ctx := context.Background()
	work := t.TempDir()
	if err := ops009RestoreDatabaseArchive(ctx, dsn, dump, work); err != nil {
		t.Fatal(err)
	}
	if err := db.FinalizeRestore(ctx, ops009RoleURL(dsn), restoreID); err != nil {
		t.Fatal(err)
	}
	migrator, err := db.NewMigrator(ops009RoleURL(dsn))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = migrator.Close() }()
	if err = migrator.Up(ctx); err != nil {
		t.Fatal(err)
	}
	if err = db.HoldRestoredSideEffects(ctx, ops009RoleURL(dsn), restoreID); err != nil {
		t.Fatal(err)
	}
	if err = db.VerifyRuntimePrivileges(ctx, ops009RoleURL(dsn)); err != nil {
		t.Fatal(err)
	}
}

type completeScopeRunner struct{ dump, config, mail, queue string }

func (r completeScopeRunner) RunBackup(ctx context.Context, stamp string) ([]backupauto.LocalArtifact, string, bool, error) {
	entries, scope, consistent, err := (journeyRunner{dumpPath: r.dump}).RunBackup(ctx, stamp)
	if err != nil {
		return nil, "", false, err
	}
	for _, item := range []struct{ file, kind, name string }{
		{r.config, backupauto.KindConfigTar, "urmail-config-" + stamp + ".tar.gz"},
		{r.mail, backupauto.KindMailTar, "urmail-mail-" + stamp + ".tar.gz"},
		{r.queue, backupauto.KindPostfixQueueTar, "urmail-postfix-queue-" + stamp + ".tar.gz"},
	} {
		hash, size, e := plainFileHash(item.file)
		if e != nil {
			return nil, "", false, e
		}
		entries = append(entries, backupauto.LocalArtifact{Path: item.file, Name: item.name, Kind: item.kind, Size: size, SHA256: hash})
	}
	return entries, scope, consistent, nil
}

// This verifies a complete generation with all four actual age
// envelopes and byte-faithful Maildir/config/key extraction. Transport is a
// directory; application of files to a booted machine is a separate drill.
func TestEncryptedCompleteScopeDatabaseMailConfigAndKeys(t *testing.T) {
	journeyRequireBinaries(t)
	ops009RequireBinaries(t)
	source := testdb.New(t)
	journeyMigrate(t, source)
	journeySeed(t, source)
	spool := t.TempDir()
	dump := filepath.Join(spool, "full.dump")
	if out, err := exec.CommandContext(t.Context(), journeyPGBin.dump, "--format=custom", "--file", dump, "--dbname", source).CombinedOutput(); err != nil {
		t.Fatalf("dump: %v %s", err, out)
	}
	configTar := filepath.Join(spool, "urmail-config-full.tar.gz")
	mailTar := filepath.Join(spool, "urmail-mail-full.tar.gz")
	queueTar := filepath.Join(spool, "urmail-postfix-queue-full.tar.gz")
	configFacts := map[string]string{
		"etc/urmail/urmail.env":                                    "URMAIL_SESSION_ENCRYPTION_KEY=original-session-key\nURMAIL_NODE_FQDN=mail.restore.test\n",
		"etc/opendkim/keys/restore.test/mail.private":              "private-DKIM-key-preserved\n",
		"var/lib/urmail-agent/certs/mail.restore.test/privkey.pem": "private-TLS-key-preserved\n",
	}
	mailFacts := map[string]string{
		"var/mail/mail/mailboxes/journey.example.test/alice/new/one":   "From: old@example.test\r\nContent-Type: multipart/mixed; boundary=b\r\n\r\n--b\r\n\r\nbody-original\r\n--b\r\nContent-Type: application/octet-stream\r\nContent-Transfer-Encoding: base64\r\n\r\nAQIDBA==\r\n--b--\r\n",
		"var/mail/mail/mailboxes/journey.example.test/bob/cur/two:2,S": "From: bob@example.test\r\n\r\nprivate-second-mailbox\r\n",
	}
	queueFacts := map[string]string{"var/spool/postfix/active/queue-file": "queued-message-fixture"}
	buildTarGz(t, configTar, configFacts)
	buildTarGz(t, mailTar, mailFacts)
	buildTarGz(t, queueTar, queueFacts)
	identity, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	identityPath := filepath.Join(spool, "private-identity.agekey")
	if err = os.WriteFile(identityPath, []byte(identity.String()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	offsite := t.TempDir()
	pool, err := db.OpenPlatform(t.Context(), source)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	worker := backupauto.Worker{Pool: pool, Runner: completeScopeRunner{dump, configTar, mailTar, queueTar}, Store: dirOffsite{offsite}, Recipient: identity.Recipient().String(), OffsiteURI: "dir://" + offsite}
	if err = worker.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	objects, err := os.ReadDir(offsite)
	if err != nil {
		t.Fatal(err)
	}
	manifestPath := ""
	for _, e := range objects {
		if filepath.Ext(e.Name()) == ".json" {
			manifestPath = filepath.Join(offsite, e.Name())
		}
	}
	manifest, err := backupauto.LoadManifest(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(manifest.Artifacts) != 4 {
		t.Fatalf("complete manifest omits artifacts: %d", len(manifest.Artifacts))
	}
	output := t.TempDir()
	var decrypted []string
	var decryptedDump string
	root := t.TempDir()
	for _, artifact := range manifest.Artifacts {
		destination := filepath.Join(output, artifact.Name)
		if err = decryptBackupArtifact(manifestPath, artifact.Name, destination, identityPath); err != nil {
			t.Fatal(err)
		}
		decrypted = append(decrypted, destination)
		if artifact.Kind == backupauto.KindPgDump {
			decryptedDump = destination
			continue
		}
		if err = validateRestoreArchive(destination); err != nil {
			t.Fatal(err)
		}
		if out, e := exec.CommandContext(t.Context(), "tar", "-xzf", destination, "-C", root).CombinedOutput(); e != nil {
			t.Fatalf("extract: %v %s", e, out)
		}
	}
	// verifyBackupManifest is the production all-artifact scope gate.
	copiedManifest := filepath.Join(output, "manifest.json")
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(copiedManifest, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err = verifyBackupManifest(copiedManifest, decrypted, true); err != nil {
		t.Fatal(err)
	}
	for _, facts := range []map[string]string{configFacts, mailFacts, queueFacts} {
		for name, want := range facts {
			actual, e := os.ReadFile(filepath.Join(root, name))
			if e != nil || string(actual) != want {
				t.Fatalf("byte-faithful file %s: %v", name, e)
			}
		}
	}
	target := testdb.New(t)
	journeyMigrate(t, target)
	journeyBeginQuarantine(t, target)
	ops009RestorePipeline(t, target, decryptedDump, "complete-scope-recovery")
	journeyAssertFacts(t, target)
	if !ops009Release(t, target) {
		t.Fatal("complete scope target not releasable")
	}
}
