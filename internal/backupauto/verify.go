package backupauto

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"filippo.io/age"
)

// VerifyOffsite streams every artifact (and v4 CAS packs) of one manifest from
// the offsite destination and checks both ciphertext and plaintext integrity
// WITHOUT writing any local state (OPS-001 restore bar: restorable independently).
// Plaintext integrity proves the age envelope decrypts to exactly the bytes
// the manifest recorded at backup time.
func VerifyOffsite(ctx context.Context, store OffsiteStore, manifest *Manifest, identities []age.Identity) ([]VerifyResult, error) {
	results := make([]VerifyResult, 0, len(manifest.Artifacts)+len(manifest.Packs))
	for _, artifact := range manifest.Artifacts {
		result := VerifyResult{Name: artifact.Name}
		cipherHash, err := checksumRemote(ctx, store, artifact.EncryptedName)
		if err != nil {
			result.Error = err
			results = append(results, result)
			continue
		}
		result.EncryptedOK = cipherHash == artifact.EncryptedSHA256
		if !result.EncryptedOK {
			result.Error = fmt.Errorf("ciphertext checksum mismatch: remote %s manifest %s", cipherHash, artifact.EncryptedSHA256)
			results = append(results, result)
			continue
		}
		plainHash, size, err := decryptChecksum(ctx, store, artifact, identities)
		if err != nil {
			result.Error = fmt.Errorf("decrypt check: %w", err)
			results = append(results, result)
			continue
		}
		result.PlaintextOK = plainHash == artifact.SHA256 && size == artifact.Size
		if !result.PlaintextOK {
			result.Error = fmt.Errorf("plaintext checksum/size mismatch: remote %s (%d bytes) manifest %s (%d bytes)", plainHash, size, artifact.SHA256, artifact.Size)
		}
		results = append(results, result)
	}
	for _, pack := range manifest.Packs {
		result := VerifyResult{Name: pack.Name}
		cipherHash, err := checksumRemote(ctx, store, pack.Name)
		if err != nil {
			result.Error = err
			results = append(results, result)
			continue
		}
		result.EncryptedOK = cipherHash == pack.EncryptedSHA256
		if !result.EncryptedOK {
			result.Error = fmt.Errorf("pack ciphertext checksum mismatch: remote %s manifest %s", cipherHash, pack.EncryptedSHA256)
			results = append(results, result)
			continue
		}
		packArtifact := Artifact{
			Name:          pack.Name,
			EncryptedName: pack.Name,
			SHA256:        pack.PlainSHA256,
			Size:          pack.PlainSize,
		}
		plainHash, size, err := decryptChecksum(ctx, store, packArtifact, identities)
		if err != nil {
			result.Error = fmt.Errorf("decrypt pack check: %w", err)
			results = append(results, result)
			continue
		}
		result.PlaintextOK = plainHash == pack.PlainSHA256 && size == pack.PlainSize
		if !result.PlaintextOK {
			result.Error = fmt.Errorf("pack plaintext checksum/size mismatch: remote %s (%d bytes) manifest %s (%d bytes)", plainHash, size, pack.PlainSHA256, pack.PlainSize)
		}
		results = append(results, result)
	}
	return results, nil
}

// VerifyResult reports one artifact's remote integrity.
type VerifyResult struct {
	Name        string
	EncryptedOK bool
	PlaintextOK bool
	Error       error
}

// OK reports full integrity.
func (r VerifyResult) OK() bool { return r.Error == nil && r.EncryptedOK && r.PlaintextOK }

func checksumRemote(ctx context.Context, store OffsiteStore, name string) (string, error) {
	pr, pw := io.Pipe()
	hashDone := make(chan string, 1)
	go func() {
		defer func() { _ = pr.Close() }()
		h := sha256.New()
		_, err := io.Copy(h, pr)
		if err != nil {
			hashDone <- ""
			return
		}
		hashDone <- hex.EncodeToString(h.Sum(nil))
	}()
	err := store.Download(ctx, name, pw)
	_ = pw.CloseWithError(err)
	if err != nil {
		return "", err
	}
	return <-hashDone, nil
}

// LocalArtifact is one plaintext artifact produced by the backup step.
type LocalArtifact struct {
	Path   string
	Name   string
	Kind   string
	Size   int64
	SHA256 string
}

// EncryptAndUpload encrypts one plaintext artifact with the age recipient,
// spools the ciphertext to a private (0600) temporary file inside the backup
// spool, and uploads it with the EXACT byte length. It returns the v2
// manifest entry (plaintext + ciphertext hashes).
//
// The spool step is a contract, not an optimization: S3-compatible endpoints
// (MinIO included) answer a PUT without a Content-Length header with HTTP
// 411, so an unknown-length stream must never reach Upload (size < 0).
func EncryptAndUpload(ctx context.Context, store OffsiteStore, artifact LocalArtifact, recipient string) (Artifact, error) {
	parsed, err := ParseRecipient(recipient)
	if err != nil {
		return Artifact{}, err
	}
	f, err := os.Open(artifact.Path) // #nosec G304 -- caller-built artifact path inside the private spool.
	if err != nil {
		return Artifact{}, fmt.Errorf("open artifact %s: %w", artifact.Name, err)
	}
	defer func() { _ = f.Close() }()

	// A1 (v0.6.25): fail fast when the spool directory cannot hold the
	// ciphertext alongside the plaintext (transient ~2x of one artifact).
	// Unknown free space skips the check; the write surfaces a real ENOSPC.
	if err := requireCipherSpoolSpace(artifact.Path, artifact.Size); err != nil {
		return Artifact{}, fmt.Errorf("spool ciphertext for %s: %w", artifact.Name, err)
	}

	cipherFile, err := createCipherSpool(artifact.Path)
	if err != nil {
		return Artifact{}, fmt.Errorf("spool ciphertext for %s: %w", artifact.Name, err)
	}
	cipherPath := cipherFile.Name()
	defer func() { _ = os.Remove(cipherPath) }() // best-effort; Close below is the authority

	// The MultiWriter mirrors every ciphertext byte into the digest so the
	// manifest records the hash of the exact bytes that reached the spool,
	// which is what the upload then delivers byte for byte.
	digest := sha256.New()
	plainDigest := sha256.New()
	plainCounter := &countingWriter{inner: plainDigest}
	if err := EncryptTo(io.MultiWriter(cipherFile, digest), io.TeeReader(f, plainCounter), parsed); err != nil {
		_ = cipherFile.Close()
		return Artifact{}, fmt.Errorf("encrypt %s: %w", artifact.Name, err)
	}
	if err := cipherFile.Close(); err != nil {
		return Artifact{}, fmt.Errorf("seal ciphertext for %s: %w", artifact.Name, err)
	}
	if plainCounter.n != artifact.Size || hex.EncodeToString(plainDigest.Sum(nil)) != artifact.SHA256 {
		return Artifact{}, fmt.Errorf("plaintext artifact changed during encryption: %s", artifact.Name)
	}
	info, err := os.Stat(cipherPath)
	if err != nil {
		return Artifact{}, fmt.Errorf("stat spooled ciphertext for %s: %w", artifact.Name, err)
	}

	// Upload the sealed spool with its exact length so the S3 PUT carries a
	// Content-Length header; re-open the file instead of reusing the handle.
	body, err := os.Open(cipherPath) // #nosec G304 -- temp path this function just created in the private spool.
	if err != nil {
		return Artifact{}, fmt.Errorf("reopen spooled ciphertext for %s: %w", artifact.Name, err)
	}
	defer func() { _ = body.Close() }()
	if err := store.Upload(ctx, EncryptedName(artifact.Name), body, info.Size()); err != nil {
		return Artifact{}, fmt.Errorf("upload %s: %w", artifact.Name, err)
	}
	return Artifact{
		Name:            artifact.Name,
		SHA256:          artifact.SHA256,
		Size:            artifact.Size,
		EncryptedName:   EncryptedName(artifact.Name),
		EncryptedSHA256: hex.EncodeToString(digest.Sum(nil)),
		EncryptedSize:   info.Size(),
		Algorithm:       EncryptionAlgorithmAge,
		Kind:            artifact.Kind,
	}, nil
}

// createCipherSpool creates a private (0600) temp file for one artifact's
// ciphertext, preferring the directory of the plaintext artifact (the
// private backup spool already holds the equally large plaintext) and
// falling back to the system temp dir when that directory is not writable.
func createCipherSpool(artifactPath string) (*os.File, error) {
	if f, err := os.CreateTemp(filepath.Dir(artifactPath), ".cipher-"+filepath.Base(artifactPath)+"-"); err == nil {
		return f, nil
	}
	return os.CreateTemp("", "urmail-cipher-")
}

// requireCipherSpoolSpace refuses to start a spool when the artifact's
// directory visibly lacks room for the ciphertext next to the plaintext
// (A1). The estimate needs only the plaintext size plus a small age
// envelope; free space is advisory, so an unknown value never blocks.
func requireCipherSpoolSpace(artifactPath string, plaintextSize int64) error {
	free, err := dirFreeBytes(filepath.Dir(artifactPath))
	if err != nil || free == 0 {
		return nil
	}
	need := plaintextSize + 64*1024 // age header, per-chunk MACs, headroom
	if need <= 0 {
		// Nonsensical size: skip the advisory check; the write surfaces
		// whatever the filesystem actually reports.
		return nil
	}
	if free < uint64(need) {
		return fmt.Errorf("only %d bytes free in %s but the ciphertext spool needs about %d", free, filepath.Dir(artifactPath), need)
	}
	return nil
}

// VerifyUploadedGeneration re-downloads and checksums every ciphertext
// object plus the manifest of one just-uploaded generation (cipher-only:
// neither the scheduled worker nor the manual CLI holds the age private
// key). A run may only be recorded success after this passes, so a success
// row in backup_runs always means "bytes whole at the destination".
func VerifyUploadedGeneration(ctx context.Context, store OffsiteStore, manifest *Manifest, manifestName, manifestRaw string) error {
	return VerifyUploadedGenerationWithPacks(ctx, store, manifest, manifestName, manifestRaw, nil)
}

// VerifyUploadedGenerationWithPacks verifies every per-generation artifact,
// every newly uploaded CAS pack in newPacks, and the manifest itself.
func VerifyUploadedGenerationWithPacks(ctx context.Context, store OffsiteStore, manifest *Manifest, manifestName, manifestRaw string, newPacks []PackRef) error {
	for _, artifact := range manifest.Artifacts {
		remote, err := checksumRemote(ctx, store, artifact.EncryptedName)
		if err != nil {
			return fmt.Errorf("verify %s: %w", artifact.EncryptedName, err)
		}
		if remote != artifact.EncryptedSHA256 {
			return fmt.Errorf("verify %s: ciphertext checksum mismatch (remote %s manifest %s)", artifact.EncryptedName, remote, artifact.EncryptedSHA256)
		}
	}
	for _, pack := range newPacks {
		remote, err := checksumRemote(ctx, store, pack.Name)
		if err != nil {
			return fmt.Errorf("verify pack %s: %w", pack.Name, err)
		}
		if remote != pack.EncryptedSHA256 {
			return fmt.Errorf("verify pack %s: ciphertext checksum mismatch (remote %s manifest %s)", pack.Name, remote, pack.EncryptedSHA256)
		}
	}
	remoteManifest, err := checksumRemote(ctx, store, manifestName)
	if err != nil {
		return fmt.Errorf("verify manifest: %w", err)
	}
	if remoteManifest != sha256Hex([]byte(manifestRaw)) {
		return fmt.Errorf("verify manifest: checksum mismatch for %s", manifestName)
	}
	return nil
}

// decryptChecksum streams one remote ciphertext into the age decryptor and
// returns the plaintext SHA-256 and size. Nothing is written to disk.
func decryptChecksum(ctx context.Context, store OffsiteStore, artifact Artifact, identities []age.Identity) (string, int64, error) {
	if len(identities) == 0 {
		return "", 0, fmt.Errorf("decryption requires an age identity")
	}
	pr, pw := io.Pipe()
	digest := sha256.New()
	counter := &countingWriter{inner: digest}
	decryptErr := make(chan error, 1)
	go func() {
		err := DecryptFrom(counter, pr, identities...)
		_ = pr.CloseWithError(err)
		decryptErr <- err
	}()
	err := store.Download(ctx, artifact.EncryptedName, pw)
	if err != nil {
		_ = pw.CloseWithError(err)
		if derr := <-decryptErr; derr != nil {
			return "", 0, fmt.Errorf("download %s: %w (decryptor: %w)", artifact.EncryptedName, err, derr)
		}
		return "", 0, fmt.Errorf("download %s: %w", artifact.EncryptedName, err)
	}
	_ = pw.Close()
	if err := <-decryptErr; err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(digest.Sum(nil)), counter.n, nil
}

// countingWriter counts plaintext bytes while hashing.
type countingWriter struct {
	inner io.Writer
	n     int64
}

func (w *countingWriter) Write(p []byte) (int, error) {
	n, err := w.inner.Write(p)
	w.n += int64(n)
	return n, err
}
