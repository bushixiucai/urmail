package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/backupauto"
	"github.com/bushixiucai/urmail/internal/config"
)

func TestPostfixQueueLayoutAllowsOnlyNativeAndComposeInstallPaths(t *testing.T) {
	t.Setenv("URMAIL_CONFIG_DIR", "/srv/urmail/config")
	for _, tc := range []struct {
		name, storage, wantRoot, wantArchive string
	}{
		{"native", "/var/mail", "/var/spool/postfix", "var/spool/postfix"},
		{"compose host coordinator", "/home/user-data", "/home/user-data/config/spool", "home/user-data/config/spool"},
		{"compose data root", "/srv/urmail/data", "/srv/urmail/config/spool", "srv/urmail/config/spool"},
		{"compose", "/srv/urmail/data/mail", "/srv/urmail/config/spool", "srv/urmail/config/spool"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, archive, err := postfixQueueLayout(&config.Config{StorageRoot: tc.storage})
			if err != nil || root != tc.wantRoot || archive != tc.wantArchive {
				t.Fatalf("postfixQueueLayout() = %q %q %v", root, archive, err)
			}
		})
	}
	if _, _, err := postfixQueueLayout(&config.Config{StorageRoot: "/tmp/mail"}); err == nil {
		t.Fatal("unsupported storage root was accepted")
	}
	t.Setenv("URMAIL_CONFIG_DIR", "/tmp/config")
	if _, _, err := postfixQueueLayout(&config.Config{StorageRoot: "/srv/urmail/data/mail"}); err == nil {
		t.Fatal("Compose layout without its exact config bind root was accepted")
	}
	if _, _, err := postfixQueueLayout(&config.Config{StorageRoot: "/srv/urmail/data"}); err == nil {
		t.Fatal("Compose data root without its exact config bind root was accepted")
	}
	if composeBackupRuntime(&config.Config{StorageRoot: "/srv/urmail/data"}) {
		t.Fatal("Compose data root with wrong config dir must not pass composeBackupRuntime")
	}
	t.Setenv("URMAIL_CONFIG_DIR", "/srv/urmail/config")
	if !composeBackupRuntime(&config.Config{StorageRoot: "/srv/urmail/data"}) {
		t.Fatal("Compose data root with /srv/urmail/config should pass composeBackupRuntime")
	}
	if !composeBackupRuntime(&config.Config{StorageRoot: "/home/user-data"}) {
		t.Fatal("fixed Compose host storage root fell through to native systemd handling")
	}
}

func TestComposeBackupWritersReceiptIsGenerationBoundAndFailClosed(t *testing.T) {
	t.Setenv("URMAIL_ALLOW_TEST_USER", "1")
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	gen := "20261202T120000Z"
	now := time.Date(2026, 12, 2, 12, 1, 0, 0, time.UTC)
	const coordinatorPID, coordinatorTicks = 42, uint64(9001)
	processTicks := func(pid int) (uint64, error) {
		if pid != coordinatorPID {
			return 0, os.ErrNotExist
		}
		return coordinatorTicks, nil
	}
	verify := func() error {
		return verifyComposeBackupWritersReceiptWithProcess(dir, gen, now, 100, coordinatorPID, processTicks)
	}
	write := func(receipt composeBackupWritersReceipt) {
		t.Helper()
		b, err := json.Marshal(receipt)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(dir, "compose-writers-stopped.json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	good := composeBackupWritersReceipt{Version: 1, Generation: gen, CreatedAt: now.Add(-time.Minute), Project: "urmail", CoordinatorPID: coordinatorPID, CoordinatorStartTicks: coordinatorTicks, StoppedServices: []string{"urmaild", "postfix", "dovecot", "urmail-signer"}}
	if err := verify(); err == nil {
		t.Fatal("missing receipt was accepted")
	}
	write(good)
	if err := verify(); err != nil {
		t.Fatalf("valid receipt rejected: %v", err)
	}
	wrongGeneration := good
	wrongGeneration.Generation = "20261202T115959Z"
	write(wrongGeneration)
	if err := verify(); err == nil {
		t.Fatal("receipt from another generation was accepted")
	}
	future := good
	future.CreatedAt = now.Add(time.Minute)
	write(future)
	if err := verify(); err == nil {
		t.Fatal("future-dated receipt was accepted")
	}
	orphan := good
	orphan.CoordinatorPID = 41
	write(orphan)
	if err := verify(); err == nil {
		t.Fatal("receipt from a non-parent coordinator was accepted")
	}
	reusedPID := good
	reusedPID.CoordinatorStartTicks++
	write(reusedPID)
	if err := verify(); err == nil {
		t.Fatal("receipt for a reused coordinator PID was accepted")
	}
	missingWriter := good
	missingWriter.StoppedServices = []string{"urmaild", "postfix", "dovecot"}
	write(missingWriter)
	if err := verify(); err == nil {
		t.Fatal("receipt missing signer stop was accepted")
	}
}

func TestRestoreQueueSlotMapsNativeAndComposeLayouts(t *testing.T) {
	native, kind := targetDirectoryForSlot(backupauto.SlotMailPostfixQueue, nil, "")
	if native != "/var/spool/postfix" || kind != "dir" || rootToSlotName("var/spool/postfix", nil) != backupauto.SlotMailPostfixQueue {
		t.Fatalf("native queue mapping = %q %q", native, kind)
	}
	composeCfg := &config.Config{StorageRoot: "/srv/urmail/data/mail"}
	compose, kind := targetDirectoryForSlot(backupauto.SlotMailPostfixQueue, composeCfg, "")
	if compose != "/srv/urmail/config/spool" || kind != "dir" || rootToSlotName("srv/urmail/config/spool", composeCfg) != backupauto.SlotMailPostfixQueue {
		t.Fatalf("Compose queue mapping = %q %q", compose, kind)
	}
	hostCompose := &config.Config{StorageRoot: "/home/user-data"}
	if got, kind := targetDirectoryForSlot(backupauto.SlotMailPostfixQueue, hostCompose, ""); got != "/home/user-data/config/spool" || kind != "dir" || rootToSlotName("home/user-data/config/spool", hostCompose) != backupauto.SlotMailPostfixQueue {
		t.Fatalf("host Compose queue mapping = %q %q", got, kind)
	}
}

func TestCompleteRestoreManifestRequiresPostfixQueueArtifact(t *testing.T) {
	stamp := "20261202T120000Z"
	manifest := backupauto.Manifest{
		Version: backupauto.ManifestVersion1, Scope: backupauto.ScopeComplete, Consistent: true,
		Artifacts: []backupauto.Artifact{{Name: "urmail-" + stamp + ".dump", Kind: backupauto.KindPgDump}},
	}
	manifestPath := filepath.Join(t.TempDir(), "manifest.json")
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(manifestPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err = verifyBackupManifest(manifestPath, nil, true); err == nil || !strings.Contains(err.Error(), "Postfix queue artifact") {
		t.Fatalf("complete manifest without queue err=%v", err)
	}
}

func TestV3PostfixQueueManifestSlotIsUniqueAndPathBound(t *testing.T) {
	created := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	stamp := backupauto.StampFor(created)
	queue := backupauto.Artifact{Name: "urmail-postfix-queue-" + stamp + ".tar.gz", Kind: backupauto.KindPostfixQueueTar}
	manifest := &backupauto.Manifest{
		Version: backupauto.ManifestVersion3, CreatedAt: created,
		Artifacts: []backupauto.Artifact{queue},
		Slots:     map[string]backupauto.Slot{backupauto.SlotMailPostfixQueue: {Artifact: queue.Name, ArchivePath: "var/spool/postfix", Kind: "dir"}},
	}
	if err := validatePostfixQueueManifestSlot(manifest, &config.Config{StorageRoot: "/var/mail"}); err != nil {
		t.Fatalf("valid native queue slot rejected: %v", err)
	}
	wrongPath := *manifest
	wrongPath.Slots = map[string]backupauto.Slot{backupauto.SlotMailPostfixQueue: {Artifact: queue.Name, ArchivePath: "var/mail/anything", Kind: "dir"}}
	if err := validatePostfixQueueManifestSlot(&wrongPath, &config.Config{StorageRoot: "/var/mail"}); err == nil {
		t.Fatal("arbitrary queue archive path was accepted")
	}
	wrongArtifact := *manifest
	wrongArtifact.Slots = map[string]backupauto.Slot{backupauto.SlotMailPostfixQueue: {Artifact: "other.tar.gz", ArchivePath: "var/spool/postfix", Kind: "dir"}}
	if err := validatePostfixQueueManifestSlot(&wrongArtifact, &config.Config{StorageRoot: "/var/mail"}); err == nil {
		t.Fatal("queue slot referencing a different artifact was accepted")
	}
	duplicate := *manifest
	duplicate.Artifacts = append(append([]backupauto.Artifact(nil), manifest.Artifacts...), queue)
	if err := validatePostfixQueueManifestSlot(&duplicate, &config.Config{StorageRoot: "/var/mail"}); err == nil {
		t.Fatal("duplicate queue-kind artifact was accepted")
	}
}

func TestPostfixQueueRestoreRequiresNoExistingFiles(t *testing.T) {
	root := t.TempDir()
	queue := filepath.Join(root, "var/spool/postfix")
	if err := os.MkdirAll(filepath.Join(queue, "active"), 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{StorageRoot: "/var/mail"}
	if err := ensurePostfixQueueRestoreTargetHasNoFiles(cfg, root); err != nil {
		t.Fatalf("empty queue directory tree rejected: %v", err)
	}
	if err := os.WriteFile(filepath.Join(queue, "active", "newer-job"), []byte("queued after backup"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ensurePostfixQueueRestoreTargetHasNoFiles(cfg, root); err == nil || !strings.Contains(err.Error(), "existing non-directory") {
		t.Fatalf("queue containing a stale/new job was accepted: %v", err)
	}
}
