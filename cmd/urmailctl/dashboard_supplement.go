package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"

	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"time"

	"github.com/bushixiucai/urmail/internal/backupauto"
	"github.com/bushixiucai/urmail/internal/config"
)

const dashboardBackupStateDir = "/var/lib/urmail-compose-mail-backup"
const dashboardManifestLimit = 1 << 20

// Only hashes, sizes, the ledger ID and opaque artifact names enter the
// signed host readiness record. Destination credentials and recipient stay local.
type dashboardSupplementEvidence struct {
	RunID                 int64  `json:"backup_run_id"`
	StateSHA256           string `json:"backup_state_sha256"`
	NativeManifestSHA256  string `json:"native_manifest_sha256"`
	OffsiteManifestSHA256 string `json:"offsite_manifest_sha256"`
	DestinationSHA256     string `json:"destination_sha256"`
	RecipientSHA256       string `json:"recipient_sha256"`
	Name                  string `json:"name"`
	Bytes                 int64  `json:"bytes"`
	SHA256                string `json:"sha256"`
	CipherName            string `json:"cipher_name"`
	CipherBytes           int64  `json:"cipher_bytes"`
	CipherSHA256          string `json:"cipher_sha256"`
}

type dashboardBackupState struct {
	Stamp        string            `json:"stamp"`
	Phase        string            `json:"phase"`
	Manifest     string            `json:"native_manifest"`
	ManifestHash string            `json:"native_manifest_sha256"`
	Archive      string            `json:"topology_archive"`
	ArchiveHash  string            `json:"topology_archive_sha256"`
	Stopped      map[string]string `json:"stopped"`
	TimerStops   []string          `json:"timer_stops"`
	Pending      json.RawMessage   `json:"pending"`
}

func supplementFile(path string) (*os.File, os.FileInfo, error) {
	f, err := openPreflightFile(path)
	if err != nil {
		return nil, nil, err
	}
	i, err := f.Stat()
	if err == nil && i.Mode().Perm() == 0600 && i.Sys().(*syscall.Stat_t).Uid == 0 {
		return f, i, nil
	}
	_ = f.Close()
	return nil, nil, errors.New("supplement requires a root-owned 0600 regular file")
}

func supplementJSON(path string) ([]byte, error) {
	f, st, err := supplementFile(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if st.Size() <= 0 || st.Size() > dashboardManifestLimit {
		return nil, errors.New("invalid backup metadata size")
	}
	raw, err := io.ReadAll(io.LimitReader(f, dashboardManifestLimit+1))
	if err != nil || int64(len(raw)) != st.Size() {
		return nil, errors.New("backup metadata changed during read")
	}
	return raw, nil
}

func supplementState(raw []byte, spool string, backup dashboardBackupEvidence, since time.Time) (dashboardSupplementEvidence, error) {
	var e dashboardSupplementEvidence
	var s dashboardBackupState
	if err := json.Unmarshal(raw, &s); err != nil {
		return e, errors.New("invalid backup completion journal")
	}
	stamp, err := time.Parse("20060102T150405Z", s.Stamp)
	if err != nil || since.IsZero() || stamp.Before(since) || stamp.After(backup.FinishedAt) ||
		backup.RunID <= 0 || backup.State != backupauto.StateSuccess || backup.OffsiteState != backupauto.OffsiteStateUploaded ||
		s.Phase != "complete" || s.Stopped == nil || len(s.Stopped) != 0 || s.TimerStops == nil || len(s.TimerStops) != 0 || string(s.Pending) != "null" ||
		backup.ManifestName != backupauto.ManifestName(s.Stamp) || s.Manifest != filepath.Join(spool, backup.ManifestName) ||
		!validSHA256(s.ManifestHash) || s.ManifestHash != backup.ManifestSHA256 || !validSHA256(s.ArchiveHash) {
		return e, errors.New("backup completion journal does not match a finished backup in this round")
	}
	name := "urmail-topology-" + s.Stamp + ".tar.gz"
	if s.Archive != filepath.Join(spool, name) {
		return e, errors.New("invalid supplemental archive path")
	}
	return dashboardSupplementEvidence{RunID: backup.RunID, StateSHA256: sha256Sum(raw), NativeManifestSHA256: s.ManifestHash, Name: name, SHA256: s.ArchiveHash}, nil
}

type supplementTarget struct {
	store     backupauto.S3ObjectStore
	recipient string
	digest    string
}

func currentSupplementTarget(ctx context.Context, backup dashboardBackupEvidence) (supplementTarget, error) {
	var t supplementTarget
	cfg, err := config.Load()
	if err != nil || !cfg.IsSQLite() {
		return t, errors.New("configured SQLite ledger required")
	}
	db, err := openBackupLedgerReadOnly(cfg.SQLitePath)
	if err != nil {
		return t, err
	}
	defer db.Close()
	row, err := latestBackupPreflightRow(ctx, db)
	if err != nil || row.id != backup.RunID || row.health.ManifestName != backup.ManifestName || !row.finished.Equal(backup.FinishedAt) ||
		row.health.State != backupauto.StateSuccess || row.health.OffsiteState != backupauto.OffsiteStateUploaded ||
		row.health.Scope != backupauto.ScopeComplete {
		return t, errors.New("supplement requires the same successful uploaded native run")
	}
	uri := os.Getenv("URMAIL_BACKUP_OFFSITE_URI")
	if uri == "" || uri != row.health.OffsiteURI {
		return t, errors.New("configured S3 destination differs from the native run")
	}
	t.recipient = os.Getenv("URMAIL_BACKUP_AGE_RECIPIENT")
	if _, err := backupauto.ParseRecipient(t.recipient); err != nil {
		return t, errors.New("configured age recipient required")
	}
	creds, err := offsiteEnv()
	if err != nil {
		return t, errors.New("configured S3 credentials required")
	}
	t.store, err = backupauto.OpenS3ObjectStore(uri, creds.S3)
	if err != nil {
		return t, errors.New("configured S3 destination unavailable")
	}
	t.digest = sha256Sum([]byte(uri + "\x00" + creds.S3.Endpoint + "\x00" + creds.S3.Region))
	return t, nil
}

// The HEAD and GET must agree. Bound the write even when the server supplies
// different response sizes, and stream large ciphertext directly to SHA-256.
type supplementWriter struct {
	w         io.Writer
	remaining int64
}

func (w *supplementWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > w.remaining {
		return 0, errors.New("object exceeds expected length")
	}
	n, err := w.w.Write(p)
	w.remaining -= int64(n)
	return n, err
}
func readSupplementObject(ctx context.Context, s backupauto.S3ObjectStore, name string, size int64, w io.Writer) error {
	remote, err := s.HeadSize(ctx, name)
	if err != nil || remote != size || remote <= 0 {
		return errors.New("remote object HEAD size mismatch")
	}
	limited := &supplementWriter{w, size}
	if err := s.Download(ctx, name, limited); err != nil || limited.remaining != 0 {
		return errors.New("remote object full readback failed")
	}
	return nil
}

func verifyDashboardCiphertext(ctx context.Context, store backupauto.S3ObjectStore, name string, size int64, digest string) error {
	h := sha256.New()
	if err := readSupplementObject(ctx, store, name, size, h); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != digest {
		return errors.New("remote ciphertext SHA-256 mismatch")
	}
	return nil
}

func matchSupplementNative(ctx context.Context, store backupauto.S3ObjectStore, local, remote []byte, recipient string) error {
	l, err := backupauto.DecodeManifest(bytes.NewReader(local))
	if err != nil {
		return errors.New("invalid native local manifest")
	}
	r, err := backupauto.DecodeManifest(bytes.NewReader(remote))
	if err != nil || l.Scope != backupauto.ScopeComplete || !l.Consistent || r.Version != l.Version || r.Scope != l.Scope || !r.Consistent ||
		r.LayoutVersion != l.LayoutVersion || !reflect.DeepEqual(l.Slots, r.Slots) || !r.CreatedAt.Equal(l.CreatedAt) ||
		r.Encryption == nil || r.Encryption.Algorithm != backupauto.EncryptionAlgorithmAge || r.Encryption.Recipient != recipient {
		return errors.New("native remote manifest disagrees with the local generation or configured age recipient")
	}
	la, err := backupauto.ArtifactByName(l)
	if err != nil {
		return errors.New("invalid native local artifact index")
	}
	ra, err := backupauto.ArtifactByName(r)
	if err != nil || len(la) != 3 || len(la) != len(ra) {
		return errors.New("native remote artifact set mismatch")
	}
	for name, a := range la {
		b, ok := ra[name]
		if !ok || a.Kind != b.Kind || a.Size != b.Size || a.SHA256 != b.SHA256 || b.Algorithm != backupauto.EncryptionAlgorithmAge ||
			b.EncryptedName != backupauto.EncryptedName(name) || b.EncryptedSize <= 0 || !validSHA256(b.EncryptedSHA256) {
			return errors.New("native remote artifact identity mismatch")
		}
	}
	// The uploaded ledger row records an earlier verification. Re-read all
	// three current remote objects before admitting this backup for release.
	for _, a := range r.Artifacts {
		if err := verifyDashboardCiphertext(ctx, store, a.EncryptedName, a.EncryptedSize, a.EncryptedSHA256); err != nil {
			return errors.New("native remote ciphertext size or full SHA-256 readback failed")
		}
	}
	return nil
}

func inspectDashboardSupplement(ctx context.Context, backup dashboardBackupEvidence, since time.Time) (dashboardSupplementEvidence, supplementTarget, error) {
	var e dashboardSupplementEvidence
	var t supplementTarget
	stamp, err := manifestStamp(backup.ManifestName)
	if err != nil || backup.ManifestName != backupauto.ManifestName(stamp) {
		return e, t, errors.New("invalid backup manifest name")
	}
	spool := backupSpoolDir()
	for _, dir := range []string{spool, dashboardBackupStateDir} {
		if err := validatePrivateBackupDirectory(dir); err != nil {
			return e, t, err
		}
		info, err := os.Stat(dir)
		if err != nil || info.Mode().Perm()&0077 != 0 {
			return e, t, errors.New("backup state and spool directories must be private")
		}
	}
	state, err := supplementJSON(filepath.Join(dashboardBackupStateDir, stamp+".json"))
	if err != nil {
		return e, t, err
	}
	e, err = supplementState(state, spool, backup, since)
	if err != nil {
		return e, t, err
	}
	f, info, err := supplementFile(filepath.Join(spool, e.Name))
	if err != nil {
		return e, t, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil || n <= 0 || info.Size() != n || hex.EncodeToString(h.Sum(nil)) != e.SHA256 {
		return e, t, errors.New("supplement plaintext verification failed")
	}
	e.Bytes = n
	local, err := supplementJSON(filepath.Join(spool, backup.ManifestName))
	if err != nil || sha256Sum(local) != e.NativeManifestSHA256 {
		return e, t, errors.New("native manifest changed after backup preflight")
	}
	t, err = currentSupplementTarget(ctx, backup)
	if err != nil {
		return e, t, err
	}
	size, err := t.store.HeadSize(ctx, backup.ManifestName)
	if err != nil || size <= 0 || size > dashboardManifestLimit {
		return e, t, errors.New("native remote manifest HEAD verification failed")
	}
	var remote bytes.Buffer
	if err = readSupplementObject(ctx, t.store, backup.ManifestName, size, &remote); err != nil {
		return e, t, err
	}
	if err = matchSupplementNative(ctx, t.store, local, remote.Bytes(), t.recipient); err != nil {
		return e, t, err
	}
	e.OffsiteManifestSHA256 = sha256Sum(remote.Bytes())
	e.DestinationSHA256 = t.digest
	e.RecipientSHA256 = sha256Sum([]byte(t.recipient))
	return e, t, nil
}

func storeDashboardSupplement(ctx context.Context, backup dashboardBackupEvidence, since time.Time) (dashboardSupplementEvidence, error) {
	e, t, err := inspectDashboardSupplement(ctx, backup, since)
	if err != nil {
		return dashboardSupplementEvidence{}, err
	}
	return uploadDashboardSupplement(ctx, t, e, filepath.Join(backupSpoolDir(), e.Name))
}
func uploadDashboardSupplement(ctx context.Context, t supplementTarget, e dashboardSupplementEvidence, path string) (dashboardSupplementEvidence, error) {
	// age uses fresh randomness. Give each attempted upload its own object
	// so an interrupted attempt can never overwrite an already sealed copy.
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return dashboardSupplementEvidence{}, err
	}
	name := strings.TrimSuffix(e.Name, ".tar.gz") + "-" + hex.EncodeToString(id[:]) + ".tar.gz"
	a, err := backupauto.EncryptAndUpload(ctx, t.store, backupauto.LocalArtifact{Name: name, Path: path, Kind: "compose-topology", SHA256: e.SHA256, Size: e.Bytes}, t.recipient)
	if err != nil {
		return dashboardSupplementEvidence{}, errors.New("supplement age encryption or S3 upload failed")
	}
	e.CipherName, e.CipherBytes, e.CipherSHA256 = a.EncryptedName, a.EncryptedSize, a.EncryptedSHA256
	if err := verifySupplementCipher(ctx, t.store, e); err != nil {
		return dashboardSupplementEvidence{}, err
	}
	return e, nil
}

func verifySupplementCipher(ctx context.Context, s backupauto.S3ObjectStore, e dashboardSupplementEvidence) error {
	prefix := strings.TrimSuffix(e.Name, ".tar.gz") + "-"
	nonce := strings.TrimSuffix(strings.TrimPrefix(e.CipherName, prefix), ".tar.gz.age")
	if decoded, err := hex.DecodeString(nonce); err != nil || len(decoded) != 16 || e.CipherName != prefix+nonce+".tar.gz.age" || !validSHA256(e.CipherSHA256) || e.CipherBytes <= 0 {
		return errors.New("invalid signed supplement ciphertext identity")
	}
	return verifyDashboardCiphertext(ctx, s, e.CipherName, e.CipherBytes, e.CipherSHA256)
}

func verifyDashboardSupplement(ctx context.Context, backup dashboardBackupEvidence, since time.Time, want dashboardSupplementEvidence) error {
	e, t, err := inspectDashboardSupplement(ctx, backup, since)
	if err != nil {
		return err
	}
	e.CipherName, e.CipherBytes, e.CipherSHA256 = want.CipherName, want.CipherBytes, want.CipherSHA256
	if e != want {
		return errors.New("signed supplement differs from the current backup, state or destination")
	}
	return verifySupplementCipher(ctx, t.store, e)
}
