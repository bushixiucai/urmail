package backupauto

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
)

func TestCASIncrementalBackupRestoreVerifyAndGC(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	identity, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	recipient := identity.Recipient().String()

	rootDir := t.TempDir()
	spoolDir := t.TempDir()
	mailRel := "srv/urmail/data/mail"
	mailAbs := filepath.Join(rootDir, filepath.FromSlash(mailRel))
	if err := os.MkdirAll(filepath.Join(mailAbs, "example.com/alice/cur"), 0o700); err != nil {
		t.Fatal(err)
	}

	// Seed 2 initial emails + 1 duplicate content email + 1 empty file.
	msg1Path := filepath.Join(mailAbs, "example.com/alice/cur/1.eml")
	msg2Path := filepath.Join(mailAbs, "example.com/alice/cur/2.eml")
	dupPath := filepath.Join(mailAbs, "example.com/alice/cur/dup.eml")
	emptyPath := filepath.Join(mailAbs, "example.com/alice/cur/empty.flag")
	if err := os.WriteFile(msg1Path, []byte("Subject: hello 1\r\n\r\nbody one"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(msg2Path, []byte("Subject: hello 2\r\n\r\nbody two"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dupPath, []byte("Subject: hello 1\r\n\r\nbody one"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(emptyPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	store := newRetentionStore()

	// Run 1: initial CAS backup should pack 2 unique non-empty files into 1 pack.
	t1 := mustTime(t, "2026-12-01T10:00:00Z")
	stamp1 := StampFor(t1)
	res1, err := BuildAndUploadMailCAS(ctx, CASBackupOptions{
		Stamp:     stamp1,
		RootDir:   rootDir,
		MailPaths: []string{mailRel},
		SpoolDir:  spoolDir,
		Store:     store,
		Recipient: recipient,
	})
	if err != nil {
		t.Fatalf("run 1 BuildAndUploadMailCAS: %v", err)
	}
	if len(res1.NewPacks) != 1 || res1.ReusedPacks != 0 || res1.NewFiles != 2 {
		t.Fatalf("run 1 unexpected stats: newPacks=%d reusedPacks=%d newFiles=%d", len(res1.NewPacks), res1.ReusedPacks, res1.NewFiles)
	}
	if err := SaveCASIndex(spoolDir, res1.UpdatedCache); err != nil {
		t.Fatal(err)
	}
	gen1Name, gen1Manifest, gen1Raw := uploadSyntheticV4Generation(t, store, recipient, t1, res1)

	// VerifyOffsite checks all artifacts AND all CAS packs (ciphertext + plaintext).
	verifyRes, err := VerifyOffsite(ctx, store, gen1Manifest, []age.Identity{identity})
	if err != nil {
		t.Fatalf("VerifyOffsite v4: %v", err)
	}
	if len(verifyRes) != len(gen1Manifest.Artifacts)+len(gen1Manifest.Packs) {
		t.Fatalf("expected %d verify results, got %d", len(gen1Manifest.Artifacts)+len(gen1Manifest.Packs), len(verifyRes))
	}
	for _, r := range verifyRes {
		if !r.OK() {
			t.Fatalf("VerifyOffsite failed for %s: %+v", r.Name, r)
		}
	}

	// Run 2: no changes to msg1/msg2, add msg3 -> should reuse pack 1 and upload only 1 new pack for msg3!
	msg3Path := filepath.Join(mailAbs, "example.com/alice/cur/3.eml")
	if err := os.WriteFile(msg3Path, []byte("Subject: hello 3\r\n\r\nbody three"), 0o600); err != nil {
		t.Fatal(err)
	}
	t2 := mustTime(t, "2026-12-05T10:00:00Z")
	stamp2 := StampFor(t2)
	res2, err := BuildAndUploadMailCAS(ctx, CASBackupOptions{
		Stamp:     stamp2,
		RootDir:   rootDir,
		MailPaths: []string{mailRel},
		SpoolDir:  spoolDir,
		Store:     store,
		Recipient: recipient,
	})
	if err != nil {
		t.Fatalf("run 2 BuildAndUploadMailCAS: %v", err)
	}
	if len(res2.NewPacks) != 1 || res2.ReusedPacks != 1 || res2.NewFiles != 1 || res2.ReusedFiles != 3 {
		t.Fatalf("run 2 unexpected incremental stats: newPacks=%d reusedPacks=%d newFiles=%d reusedFiles=%d",
			len(res2.NewPacks), res2.ReusedPacks, res2.NewFiles, res2.ReusedFiles)
	}
	if err := SaveCASIndex(spoolDir, res2.UpdatedCache); err != nil {
		t.Fatal(err)
	}
	gen2Name, gen2Manifest, gen2Raw := uploadSyntheticV4Generation(t, store, recipient, t2, res2)

	// Restore run 2 into a fresh directory and verify exact byte-for-byte contents.
	var idx2 MailIndex
	rawIdx2, err := os.ReadFile(res2.IndexArtifact.Path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(rawIdx2, &idx2); err != nil {
		t.Fatal(err)
	}
	restoreRoot := t.TempDir()
	if err := RestoreMailCAS(ctx, CASRestoreOptions{
		Manifest:   gen2Manifest,
		Index:      &idx2,
		Store:      store,
		Identities: []age.Identity{identity},
		TargetRoot: restoreRoot,
	}); err != nil {
		t.Fatalf("RestoreMailCAS: %v", err)
	}
	for rel, want := range map[string]string{
		"srv/urmail/data/mail/example.com/alice/cur/1.eml":      "Subject: hello 1\r\n\r\nbody one",
		"srv/urmail/data/mail/example.com/alice/cur/2.eml":      "Subject: hello 2\r\n\r\nbody two",
		"srv/urmail/data/mail/example.com/alice/cur/dup.eml":    "Subject: hello 1\r\n\r\nbody one",
		"srv/urmail/data/mail/example.com/alice/cur/3.eml":      "Subject: hello 3\r\n\r\nbody three",
		"srv/urmail/data/mail/example.com/alice/cur/empty.flag": "",
	} {
		got, err := os.ReadFile(filepath.Join(restoreRoot, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("read restored %s: %v", rel, err)
		}
		if string(got) != want {
			t.Fatalf("restored %s = %q, want %q", rel, string(got), want)
		}
	}

	// Mark-and-Sweep GC test:
	// Delete gen1 while keeping gen2 -> pack1 is STILL referenced by gen2 so pack1 MUST NOT be deleted!
	_ = gen1Raw
	w := &Worker{
		Store:                  store,
		Recipient:              recipient,
		Retention:              RetentionPolicy{KeepDaily: 1},
		RetentionSamplePercent: 100,
		Now:                    func() time.Time { return t2.Add(time.Hour) },
		manifestName:           gen2Name,
		manifestRaw:            gen2Raw,
	}
	deleted, plan, err := w.applyRetention(ctx)
	if err != nil {
		t.Fatalf("applyRetention (shared pack): %v", err)
	}
	if len(plan.Delete) != 1 || plan.Delete[0] != strings.TrimSuffix(gen1Name, ".manifest.json") {
		t.Fatalf("unexpected plan: %+v", plan)
	}
	// 4 per-gen artifacts + 1 manifest = 5 deleted, 0 packs deleted because pack1 is still used by gen2.
	if deleted != 5 {
		t.Fatalf("expected 5 deleted objects (no shared pack GC'd), got %d", deleted)
	}
	if _, ok := store.objects[res1.NewPacks[0].Name]; !ok {
		t.Fatalf("shared pack %s was erroneously deleted!", res1.NewPacks[0].Name)
	}

	// Now remove msg1, msg2, dup and run gen3 referencing only msg3 (pack2).
	// When gen2 is pruned, pack1 is now unreferenced and MUST be swept by GC!
	_ = os.Remove(msg1Path)
	_ = os.Remove(msg2Path)
	_ = os.Remove(dupPath)
	t3 := mustTime(t, "2026-12-10T10:00:00Z")
	stamp3 := StampFor(t3)
	res3, err := BuildAndUploadMailCAS(ctx, CASBackupOptions{
		Stamp:     stamp3,
		RootDir:   rootDir,
		MailPaths: []string{mailRel},
		SpoolDir:  spoolDir,
		Store:     store,
		Recipient: recipient,
	})
	if err != nil {
		t.Fatalf("run 3 BuildAndUploadMailCAS: %v", err)
	}
	if len(res3.NewPacks) != 0 || len(res3.Packs) != 1 || res3.Packs[0].Name != res2.NewPacks[0].Name {
		t.Fatalf("run 3 expected to reuse only pack2, got new=%d packs=%+v", len(res3.NewPacks), res3.Packs)
	}
	gen3Name, _, gen3Raw := uploadSyntheticV4Generation(t, store, recipient, t3, res3)
	w.Now = func() time.Time { return t3.Add(time.Hour) }
	w.manifestName = gen3Name
	w.manifestRaw = gen3Raw
	deleted, _, err = w.applyRetention(ctx)
	if err != nil {
		t.Fatalf("applyRetention (sweep dead pack): %v", err)
	}
	// 4 per-gen artifacts + 1 manifest + 1 unreferenced pack1 = 6 deleted!
	if deleted != 6 {
		t.Fatalf("expected 6 deleted objects (including dead pack1), got %d", deleted)
	}
	if _, ok := store.objects[res1.NewPacks[0].Name]; ok {
		t.Fatalf("unreferenced pack %s was not swept by GC", res1.NewPacks[0].Name)
	}
	if _, ok := store.objects[res2.NewPacks[0].Name]; !ok {
		t.Fatalf("still-referenced pack %s was erroneously swept by GC", res2.NewPacks[0].Name)
	}
}

func TestCASRetentionRefusesCorruptSampledPack(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	identity, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	recipient := identity.Recipient().String()
	rootDir := t.TempDir()
	spoolDir := t.TempDir()
	mailRel := "srv/urmail/data/mail"
	if err := os.MkdirAll(filepath.Join(rootDir, filepath.FromSlash(mailRel)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootDir, filepath.FromSlash(mailRel), "a.eml"), []byte("mail body"), 0o600); err != nil {
		t.Fatal(err)
	}
	store := newRetentionStore()

	t1 := mustTime(t, "2026-12-01T10:00:00Z")
	res1, err := BuildAndUploadMailCAS(ctx, CASBackupOptions{
		Stamp: StampFor(t1), RootDir: rootDir, MailPaths: []string{mailRel}, SpoolDir: spoolDir, Store: store, Recipient: recipient,
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = SaveCASIndex(spoolDir, res1.UpdatedCache)
	_, _, _ = uploadSyntheticV4Generation(t, store, recipient, t1, res1)

	t2 := mustTime(t, "2026-12-05T10:00:00Z")
	res2, err := BuildAndUploadMailCAS(ctx, CASBackupOptions{
		Stamp: StampFor(t2), RootDir: rootDir, MailPaths: []string{mailRel}, SpoolDir: spoolDir, Store: store, Recipient: recipient,
	})
	if err != nil {
		t.Fatal(err)
	}
	gen2Name, _, gen2Raw := uploadSyntheticV4Generation(t, store, recipient, t2, res2)

	// Corrupt a byte inside the historical pack while preserving its size.
	packName := res1.NewPacks[0].Name
	store.objects[packName][len(store.objects[packName])-1] ^= 0xff

	w := &Worker{
		Store:                  store,
		Recipient:              recipient,
		Retention:              RetentionPolicy{KeepDaily: 1},
		RetentionSamplePercent: 100,
		Now:                    func() time.Time { return t2.Add(time.Hour) },
		manifestName:           gen2Name,
		manifestRaw:            gen2Raw,
	}
	deleted, _, err := w.applyRetention(ctx)
	if err == nil || deleted != 0 || len(store.deletes) != 0 {
		t.Fatalf("expected corrupt sampled pack to refuse retention, got deleted=%d deletes=%v err=%v", deleted, store.deletes, err)
	}
}

func uploadSyntheticV4Generation(t *testing.T, store *retentionStoreFixture, recipient string, created time.Time, casRes *CASBackupResult) (string, *Manifest, string) {
	t.Helper()
	stamp := StampFor(created)
	r, err := ParseRecipient(recipient)
	if err != nil {
		t.Fatal(err)
	}
	m := &Manifest{
		Version:       ManifestVersion4,
		LayoutVersion: LayoutVersion1,
		Scope:         ScopeComplete,
		Consistent:    true,
		CreatedAt:     created,
		Encryption:    &EncryptionInfo{Algorithm: EncryptionAlgorithmAge, Recipient: recipient},
		Packs:         casRes.Packs,
		Slots: map[string]Slot{
			SlotConfigOperator:   {Artifact: "urmail-config-" + stamp + ".tar.gz", ArchivePath: "etc/urmail", Kind: "dir"},
			SlotMailStorage:      {Artifact: casRes.IndexArtifact.Name, ArchivePath: "srv/urmail/data/mail", Kind: "dir"},
			SlotMailPostfixQueue: {Artifact: "urmail-postfix-queue-" + stamp + ".tar.gz", ArchivePath: "srv/urmail/config/spool", Kind: "dir"},
		},
	}
	indexRaw, err := os.ReadFile(casRes.IndexArtifact.Path)
	if err != nil {
		t.Fatal(err)
	}
	items := []struct {
		name string
		kind string
		raw  []byte
	}{
		{"urmail-" + stamp + ".dump", KindPgDump, []byte("pg-dump-" + stamp)},
		{"urmail-config-" + stamp + ".tar.gz", KindConfigTar, []byte("config-" + stamp)},
		{casRes.IndexArtifact.Name, KindMailIndex, indexRaw},
		{"urmail-postfix-queue-" + stamp + ".tar.gz", KindPostfixQueueTar, []byte("queue-" + stamp)},
	}
	for _, it := range items {
		var cipher bytes.Buffer
		if err := EncryptTo(&cipher, bytes.NewReader(it.raw), r); err != nil {
			t.Fatal(err)
		}
		a := Artifact{
			Name:            it.name,
			Kind:            it.kind,
			Size:            int64(len(it.raw)),
			SHA256:          sha256Hex(it.raw),
			Mode:            0o600,
			EncryptedName:   EncryptedName(it.name),
			EncryptedSize:   int64(cipher.Len()),
			EncryptedSHA256: sha256Hex(cipher.Bytes()),
			Algorithm:       EncryptionAlgorithmAge,
		}
		m.Artifacts = append(m.Artifacts, a)
		if err := store.Upload(t.Context(), a.EncryptedName, bytes.NewReader(cipher.Bytes()), int64(cipher.Len())); err != nil {
			t.Fatal(err)
		}
	}
	encoded, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	text := string(encoded) + "\n"
	name := ManifestName(stamp)
	if err := store.Upload(t.Context(), name, strings.NewReader(text), int64(len(text))); err != nil {
		t.Fatal(err)
	}
	return name, m, text
}
