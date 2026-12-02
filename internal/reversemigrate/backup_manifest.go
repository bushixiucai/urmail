package reversemigrate

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bushixiucai/urmail/internal/backupauto"
)

// BackupManifestReport records the verified same-generation backup manifest
// and artifact integrity checks required before production reverse-migration.
type BackupManifestReport struct {
	ManifestPath          string `json:"manifest_path"`
	Generation            string `json:"generation"`
	ConsistentMaintenance bool   `json:"consistent_maintenance"`
	SQLiteSHA256          string `json:"sqlite_sha256"`
	QueueArchiveName      string `json:"queue_archive_name"`
	ArtifactsVerified     int    `json:"artifacts_verified"`
	Verified              bool   `json:"verified"`
}

// VerifyBackupManifest validates a same-generation complete backup manifest,
// verifies every listed artifact's file type (regular, non-symlink), size, and
// SHA-256 on disk, and confirms the frozen SQLite source matches the manifest's
// sqlite-snapshot artifact.
func VerifyBackupManifest(manifestPath, sqlitePath, expectedGeneration string) (BackupManifestReport, error) {
	var rep BackupManifestReport
	cleanManifest := filepath.Clean(strings.TrimSpace(manifestPath))
	if cleanManifest == "" || cleanManifest == "." {
		return rep, errors.New("backup manifest path is required")
	}
	base := filepath.Base(cleanManifest)
	if !strings.HasPrefix(base, "urmail-") || !strings.HasSuffix(base, ".manifest.json") {
		return rep, fmt.Errorf("backup manifest filename %q must match urmail-<STAMP>.manifest.json", base)
	}
	stamp := strings.TrimSuffix(strings.TrimPrefix(base, "urmail-"), ".manifest.json")
	if _, err := time.Parse("20060102T150405Z", stamp); err != nil {
		return rep, fmt.Errorf("backup manifest timestamp %q is invalid: %w", stamp, err)
	}
	if expectedGeneration != "" && expectedGeneration != stamp {
		return rep, fmt.Errorf("backup manifest generation %q does not match expected generation %q", stamp, expectedGeneration)
	}

	manifestInfo, err := os.Lstat(cleanManifest)
	if err != nil {
		return rep, fmt.Errorf("stat backup manifest %s: %w", cleanManifest, err)
	}
	if !manifestInfo.Mode().IsRegular() {
		return rep, fmt.Errorf("backup manifest %s must be a regular file", cleanManifest)
	}
	f, err := os.Open(cleanManifest) // #nosec G304 -- operator-supplied manifest path validated above
	if err != nil {
		return rep, fmt.Errorf("open backup manifest %s: %w", cleanManifest, err)
	}
	defer func() { _ = f.Close() }()

	manifest, err := backupauto.DecodeManifest(f)
	if err != nil {
		return rep, fmt.Errorf("decode backup manifest %s: %w", cleanManifest, err)
	}
	if !manifest.Consistent {
		return rep, errors.New("backup manifest must have consistent_maintenance=true")
	}

	required := map[string]string{
		backupauto.KindSqliteSnapshot:  "urmail-" + stamp + ".sqlite",
		backupauto.KindConfigTar:       "urmail-config-" + stamp + ".tar.gz",
		backupauto.KindMailTar:         "urmail-mail-" + stamp + ".tar.gz",
		backupauto.KindPostfixQueueTar: "urmail-postfix-queue-" + stamp + ".tar.gz",
	}
	seenRequired := make(map[string]bool, len(required))
	seenNames := make(map[string]bool, len(manifest.Artifacts))
	manifestDir := filepath.Dir(cleanManifest)

	var sqliteSHA string
	var queueName string

	for _, a := range manifest.Artifacts {
		if a.Name == "" || filepath.Base(a.Name) != a.Name || strings.Contains(a.Name, "..") || strings.ContainsAny(a.Name, `/\`) {
			return rep, fmt.Errorf("backup manifest contains unsafe artifact name %q", a.Name)
		}
		if seenNames[a.Name] {
			return rep, fmt.Errorf("backup manifest contains duplicate artifact %q", a.Name)
		}
		seenNames[a.Name] = true
		if a.Size <= 0 || len(a.SHA256) != 64 {
			return rep, fmt.Errorf("backup artifact %q has invalid size or sha256", a.Name)
		}
		if wantName, ok := required[a.Kind]; ok {
			if a.Name != wantName {
				return rep, fmt.Errorf("backup artifact kind %q has name %q, want %q", a.Kind, a.Name, wantName)
			}
			seenRequired[a.Kind] = true
		}

		artifactPath := filepath.Join(manifestDir, a.Name)
		info, statErr := os.Lstat(artifactPath)
		if statErr != nil {
			return rep, fmt.Errorf("stat backup artifact %s: %w", artifactPath, statErr)
		}
		if !info.Mode().IsRegular() {
			return rep, fmt.Errorf("backup artifact %s must be a regular file (symlinks rejected)", artifactPath)
		}
		if info.Size() != a.Size {
			return rep, fmt.Errorf("backup artifact %s size=%d does not match manifest size=%d", artifactPath, info.Size(), a.Size)
		}
		actualSHA, hashErr := fileSHA256Hex(artifactPath)
		if hashErr != nil {
			return rep, fmt.Errorf("hash backup artifact %s: %w", artifactPath, hashErr)
		}
		if actualSHA != strings.ToLower(a.SHA256) {
			return rep, fmt.Errorf("backup artifact %s sha256 mismatch", artifactPath)
		}
		if a.Kind == backupauto.KindSqliteSnapshot {
			sqliteSHA = actualSHA
		}
		if a.Kind == backupauto.KindPostfixQueueTar {
			queueName = a.Name
		}
	}

	for kind, name := range required {
		if !seenRequired[kind] {
			return rep, fmt.Errorf("backup manifest missing required same-generation artifact %s (%s)", kind, name)
		}
	}

	if manifest.Version == backupauto.ManifestVersion3 {
		slot, ok := manifest.Slots[backupauto.SlotMailPostfixQueue]
		if !ok || slot.Artifact != required[backupauto.KindPostfixQueueTar] {
			return rep, fmt.Errorf("backup manifest v3 missing valid %s slot for %s", backupauto.SlotMailPostfixQueue, required[backupauto.KindPostfixQueueTar])
		}
	}

	if strings.TrimSpace(sqlitePath) != "" {
		info, statErr := os.Stat(sqlitePath)
		if statErr != nil {
			return rep, fmt.Errorf("stat frozen sqlite %s: %w", sqlitePath, statErr)
		}
		if !info.Mode().IsRegular() {
			return rep, fmt.Errorf("frozen sqlite %s must be a regular file", sqlitePath)
		}
		actualSQLiteSHA, hashErr := fileSHA256Hex(sqlitePath)
		if hashErr != nil {
			return rep, fmt.Errorf("hash frozen sqlite %s: %w", sqlitePath, hashErr)
		}
		if actualSQLiteSHA != sqliteSHA {
			return rep, fmt.Errorf("frozen sqlite %s sha256 does not match manifest sqlite-snapshot", sqlitePath)
		}
	}

	rep = BackupManifestReport{
		ManifestPath:          cleanManifest,
		Generation:            stamp,
		ConsistentMaintenance: manifest.Consistent,
		SQLiteSHA256:          sqliteSHA,
		QueueArchiveName:      queueName,
		ArtifactsVerified:     len(manifest.Artifacts),
		Verified:              true,
	}
	return rep, nil
}

func fileSHA256Hex(path string) (string, error) {
	f, err := os.Open(path) // #nosec G304 -- validated regular file path
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
