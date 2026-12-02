package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
	"github.com/bushixiucai/urmail/internal/backupauto"
	"github.com/bushixiucai/urmail/internal/sqlitedb"
)

func TestDashboardSupplementMatchesCompletedBackupWindow(t *testing.T) {
	const spool = "/var/backups/urmail"
	stamp := "20261202T120000Z"
	now, err := time.Parse("20060102T150405Z", stamp)
	if err != nil {
		t.Fatal(err)
	}
	native := backupauto.ManifestName(stamp)
	backup := dashboardBackupEvidence{RunID: 9, State: "success", OffsiteState: "uploaded", ManifestName: native, ManifestSHA256: sha256Sum([]byte("native")), FinishedAt: now.Add(time.Minute)}
	state := dashboardBackupState{Stamp: stamp, Phase: "complete", Manifest: filepath.Join(spool, native), ManifestHash: backup.ManifestSHA256,
		Archive: filepath.Join(spool, "urmail-topology-"+stamp+".tar.gz"), ArchiveHash: sha256Sum([]byte("topology")),
		Stopped: map[string]string{}, TimerStops: []string{}, Pending: json.RawMessage("null")}
	test := func(s dashboardBackupState, since time.Time, refuse bool) {
		t.Helper()
		raw, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		e, err := supplementState(raw, spool, backup, since)
		if (err != nil) != refuse {
			t.Fatalf("verdict=%v, expected refusal=%v", err, refuse)
		}
		if !refuse && (e.RunID != 9 || e.StateSHA256 != sha256Sum(raw) || e.SHA256 != state.ArchiveHash || e.NativeManifestSHA256 != backup.ManifestSHA256) {
			t.Fatal("incomplete evidence")
		}
	}
	test(state, now, false)
	for _, change := range []func(*dashboardBackupState){
		func(s *dashboardBackupState) { s.Phase = "in_progress" }, func(s *dashboardBackupState) { s.Phase = "aborted" }, func(s *dashboardBackupState) { s.Stopped = map[string]string{"writer": "finished"} },
		func(s *dashboardBackupState) { s.TimerStops = []string{"native.timer"} }, func(s *dashboardBackupState) { s.Pending = json.RawMessage(`"writer"`) },
		func(s *dashboardBackupState) { s.ManifestHash = sha256Sum([]byte("different")) }, func(s *dashboardBackupState) { s.Archive = "/unrelated/private-file" }, func(s *dashboardBackupState) { s.Stamp = "20251202T120000Z" },
	} {
		s := state
		change(&s)
		test(s, now, true)
	}
	test(state, now.Add(time.Second), true)
}

type supplementFileStore struct{ fileStore }

func (s supplementFileStore) HeadSize(_ context.Context, name string) (int64, error) {
	i, err := os.Stat(filepath.Join(s.dir, name))
	if err != nil {
		return 0, err
	}
	return i.Size(), nil
}

func TestDashboardSupplementPinsNativeRemoteManifestAndRecipient(t *testing.T) {
	stamp := "20261202T120000Z"
	spool := t.TempDir()
	name := writeGeneration(t, spool, stamp, sqliteArts(stamp))
	raw, err := os.ReadFile(filepath.Join(spool, name))
	if err != nil {
		t.Fatal(err)
	}
	var local backupauto.Manifest
	if err := json.Unmarshal(raw, &local); err != nil {
		t.Fatal(err)
	}
	local.Version, local.LayoutVersion, local.Consistent = 3, 1, true
	local.Slots = map[string]backupauto.Slot{backupauto.SlotMailStorage: {Artifact: "urmail-mail-" + stamp + ".tar.gz", ArchivePath: "mail", Kind: "dir"}}
	l, err := json.Marshal(local)
	if err != nil {
		t.Fatal(err)
	}
	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	recipient := id.Recipient().String()
	remote := local
	remote.Encryption = &backupauto.EncryptionInfo{Algorithm: backupauto.EncryptionAlgorithmAge, Recipient: recipient}
	store := supplementFileStore{fileStore{dir: t.TempDir()}}
	for i, a := range remote.Artifacts {
		entry, err := backupauto.EncryptAndUpload(t.Context(), store, backupauto.LocalArtifact{Name: a.Name, Kind: a.Kind, Path: filepath.Join(spool, a.Name), Size: a.Size, SHA256: a.SHA256}, recipient)
		if err != nil {
			t.Fatal(err)
		}
		remote.Artifacts[i] = entry
	}
	r, err := json.Marshal(remote)
	if err != nil {
		t.Fatal(err)
	}
	if err := matchSupplementNative(t.Context(), store, l, r, recipient); err != nil {
		t.Fatal(err)
	}
	if err := matchSupplementNative(t.Context(), store, l, r, "different-recipient"); err == nil {
		t.Fatal("accepted different age recipient")
	}
	for i, a := range remote.Artifacts {
		name := filepath.Join(store.dir, a.EncryptedName)
		original, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		switch i {
		case 0:
			err = os.Remove(name)
		case 1:
			err = os.WriteFile(name, original[:len(original)-1], 0600)
		case 2:
			corrupt := bytes.Clone(original)
			corrupt[len(corrupt)-1] ^= 1
			err = os.WriteFile(name, corrupt, 0600)
		}
		if err != nil {
			t.Fatal(err)
		}
		if err = matchSupplementNative(t.Context(), store, l, r, recipient); err == nil {
			t.Fatalf("accepted damaged native object %d", i)
		}
		if err = os.WriteFile(name, original, 0600); err != nil {
			t.Fatal(err)
		}
	}
	remote.Artifacts[1].SHA256 = sha256Sum([]byte("other generation"))
	r, err = json.Marshal(remote)
	if err != nil {
		t.Fatal(err)
	}
	if err := matchSupplementNative(t.Context(), store, l, r, recipient); err == nil {
		t.Fatal("accepted mismatched plaintext identity")
	}
}

func TestDashboardSupplementAgeUploadHeadAndFullReadback(t *testing.T) {
	ctx := t.Context()
	serverData := map[string][]byte{}
	var methods []string
	invalidSize, tamper, redirect := false, false, false
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method)
		key := path.Base(r.URL.Path)
		if !strings.HasPrefix(r.URL.Path, "/test-bucket/prefix/") || r.Header.Get("Authorization") == "" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if redirect {
			w.Header().Set("Location", "/should-never-be-followed")
			w.WriteHeader(http.StatusTemporaryRedirect)
			return
		}
		switch r.Method {
		case http.MethodPut:
			b, err := io.ReadAll(r.Body)
			if err != nil || int64(len(b)) != r.ContentLength {
				w.WriteHeader(400)
				return
			}
			serverData[key] = b
		case http.MethodHead, http.MethodGet:
			b, ok := serverData[key]
			if !ok {
				w.WriteHeader(404)
				return
			}
			length := len(b)
			if r.Method == http.MethodHead && invalidSize {
				length++
			}
			w.Header().Set("Content-Length", strconv.Itoa(length))
			w.WriteHeader(200)
			if r.Method == http.MethodGet {
				b = bytes.Clone(b)
				if tamper {
					b[len(b)-1] ^= 1
				}
				_, _ = w.Write(b)
			}
		default:
			w.WriteHeader(405)
		}
	}))
	defer s.Close()
	store, err := backupauto.OpenS3ObjectStore("s3://test-bucket/prefix", backupauto.S3Credentials{AccessKeyID: "synthetic", SecretKey: "synthetic", Endpoint: s.URL})
	if err != nil {
		t.Fatal(err)
	}
	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("synthetic archive contains no mail")
	file := filepath.Join(t.TempDir(), "bundle")
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	input := dashboardSupplementEvidence{Name: "urmail-topology-20261202T120000Z.tar.gz", Bytes: int64(len(data)), SHA256: sha256Sum(data)}
	out, err := uploadDashboardSupplement(ctx, supplementTarget{store: store, recipient: id.Recipient().String()}, input, file)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(methods, ",") != "PUT,HEAD,GET" || len(serverData) != 1 {
		t.Fatalf("object operations: %v", methods)
	}
	cipher := serverData[out.CipherName]
	if bytes.Contains(cipher, data) || !bytes.HasPrefix(cipher, []byte("age-encryption.org/v1\n")) || int64(len(cipher)) != out.CipherBytes || sha256Sum(cipher) != out.CipherSHA256 {
		t.Fatal("wrong ciphertext evidence")
	}
	reader, err := age.Decrypt(bytes.NewReader(cipher), id)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := io.ReadAll(reader)
	if err != nil || !bytes.Equal(plain, data) {
		t.Fatal("isolated decrypted bytes differ")
	}
	methods = nil
	if err := verifySupplementCipher(ctx, store, out); err != nil {
		t.Fatal(err)
	}
	if strings.Join(methods, ",") != "HEAD,GET" {
		t.Fatalf("verification must only read: %v", methods)
	}
	tamper = true
	if err := verifySupplementCipher(ctx, store, out); err == nil {
		t.Fatal("accepted altered final ciphertext byte")
	}
	tamper = false
	invalidSize = true
	if err := verifySupplementCipher(ctx, store, out); err == nil {
		t.Fatal("accepted incorrect remote header")
	}
	invalidSize = false
	redirect = true
	methods = nil
	if err := verifySupplementCipher(ctx, store, out); err == nil || len(methods) != 1 {
		t.Fatal("followed a remote redirect")
	}
	redirect = false
	methods = nil
	next, err := uploadDashboardSupplement(ctx, supplementTarget{store: store, recipient: id.Recipient().String()}, input, file)
	if err != nil || next.CipherName == out.CipherName || !bytes.Equal(serverData[out.CipherName], cipher) {
		t.Fatal("retry did not preserve first encrypted copy")
	}
}

func TestDashboardSupplementDestinationMatchesCurrentNativeLedger(t *testing.T) {
	ctx := t.Context()
	path := buildRestoreFixture(t, t.TempDir(), "ledger.sqlite")
	setSqlitePreflightEnv(t, path)
	db, err := sqlitedb.OpenExisting(ctx, path, sqlitedb.ExpectedSchemaVersion)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now().UTC().Truncate(time.Microsecond)
	uri := "s3://fixture-bucket/generations"
	name := backupauto.ManifestName(backupauto.StampFor(now))
	_, err = db.ExecContext(ctx, `INSERT INTO backup_runs(id,run_uid,state,scope,started_at,finished_at,manifest_name,offsite_state,offsite_uri)
		VALUES(1,'fixture-001','success',?,?,?,?,'uploaded',?)`, backupauto.ScopeComplete, now.UnixMicro(), now.UnixMicro(), name, uri)
	if err != nil {
		t.Fatal(err)
	}
	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("URMAIL_BACKUP_AGE_RECIPIENT", id.Recipient().String())
	t.Setenv("URMAIL_BACKUP_OFFSITE_URI", uri)
	t.Setenv("URMAIL_BACKUP_S3_ACCESS_KEY_ID", "synthetic")
	t.Setenv("URMAIL_BACKUP_S3_SECRET_KEY", "synthetic")
	t.Setenv("URMAIL_BACKUP_S3_REGION", "fixture")
	t.Setenv("URMAIL_BACKUP_S3_ENDPOINT", "https://example.invalid")
	e := dashboardBackupEvidence{RunID: 1, FinishedAt: now, ManifestName: name}
	original, err := currentSupplementTarget(ctx, e)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("URMAIL_BACKUP_S3_ENDPOINT", "https://other.invalid")
	changed, err := currentSupplementTarget(ctx, e)
	if err != nil || changed.digest == original.digest {
		t.Fatal("endpoint drift absent from evidence")
	}
	t.Setenv("URMAIL_BACKUP_OFFSITE_URI", "s3://different-bucket/generations")
	if _, err := currentSupplementTarget(ctx, e); err == nil {
		t.Fatal("accepted S3 URI which was not used by native backup")
	}
	t.Setenv("URMAIL_BACKUP_OFFSITE_URI", uri)
	if _, err := db.ExecContext(ctx, `INSERT INTO backup_runs(id,run_uid,state,started_at) VALUES(2,'fixture-002','running',?)`, now.UnixMicro()); err != nil {
		t.Fatal(err)
	}
	if _, err := currentSupplementTarget(ctx, e); err == nil {
		t.Fatal("accepted a superseded native ledger row")
	}
}
