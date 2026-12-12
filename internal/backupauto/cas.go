package backupauto

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"filippo.io/age"
)

const (
	// CASIndexVersion is the schema version of MailIndex and CASLocalIndex.
	CASIndexVersion = 1
	// DefaultCASPackTargetBytes bounds each plaintext Maildir pack before gzip+age.
	DefaultCASPackTargetBytes int64 = 32 << 20
	// CASLocalIndexFilename is stored inside the private backup spool directory.
	CASLocalIndexFilename = ".cas-index.json"
	// CASPackPrefix is the flat object prefix for immutable CAS packs.
	CASPackPrefix = "urmail-pack-"
	// CASPackSuffix is the object suffix for age-encrypted gzip tar packs.
	CASPackSuffix = ".tar.gz.age"
)

var casPackNameRe = regexp.MustCompile(`^urmail-pack-([a-f0-9]{64})\.tar\.gz\.age$`)

// CASPackName returns the flat offsite object name for a pack with plaintext SHA-256 id.
func CASPackName(plainSHA256 string) string {
	return CASPackPrefix + plainSHA256 + CASPackSuffix
}

// IsCASPackName reports whether name is a valid CAS pack object name.
func IsCASPackName(name string) bool {
	return casPackNameRe.MatchString(name)
}

// MailIndexName returns the plaintext Maildir index artifact name for stamp.
func MailIndexName(stamp string) string {
	return "urmail-mail-index-" + stamp + ".json"
}

// MailIndex is the per-generation Maildir inventory encrypted with age.
// It maps every directory, symlink, and regular file to its content hash and pack.
type MailIndex struct {
	Version int              `json:"version"`
	Stamp   string           `json:"stamp"`
	Entries []MailIndexEntry `json:"entries"`
}

// MailIndexEntry describes one filesystem entry under the backed-up mail roots.
type MailIndexEntry struct {
	Path    string `json:"path"`
	Type    string `json:"type"` // "dir", "file", "symlink"
	Mode    uint32 `json:"mode"`
	UID     uint32 `json:"uid"`
	GID     uint32 `json:"gid"`
	ModTime int64  `json:"mtime_unix"`
	Size    int64  `json:"size,omitempty"`
	SHA256  string `json:"sha256,omitempty"`
	Pack    string `json:"pack,omitempty"`
	Target  string `json:"target,omitempty"`
}

// CASStatEntry caches the content SHA-256 of a Maildir file keyed by relative path
// so unchanged files do not need to be re-hashed on every incremental run.
type CASStatEntry struct {
	Size            int64  `json:"size"`
	ModTimeUnixNano int64  `json:"mtime_ns"`
	SHA256          string `json:"sha256"`
}

// CASLocalIndex is the host-local cache of known remote packs and file hashes.
// It contains no secrets; if lost or corrupted, the next backup self-heals by
// uploading fresh packs. Every reused pack is verified against Store.List()
// before being referenced.
type CASLocalIndex struct {
	Version   int                     `json:"version"`
	Packs     map[string]PackRef      `json:"packs"`
	Files     map[string]string       `json:"files"`
	StatCache map[string]CASStatEntry `json:"stat_cache"`
}

func newEmptyCASLocalIndex() *CASLocalIndex {
	return &CASLocalIndex{
		Version:   CASIndexVersion,
		Packs:     map[string]PackRef{},
		Files:     map[string]string{},
		StatCache: map[string]CASStatEntry{},
	}
}

// LoadCASIndex loads the local CAS cache from spoolDir. Missing or corrupted
// files safely return an empty index so backups self-heal.
func LoadCASIndex(spoolDir string) *CASLocalIndex {
	if spoolDir == "" {
		return newEmptyCASLocalIndex()
	}
	raw, err := os.ReadFile(filepath.Join(spoolDir, CASLocalIndexFilename)) // #nosec G304 -- fixed filename inside private backup spool.
	if err != nil {
		return newEmptyCASLocalIndex()
	}
	var idx CASLocalIndex
	if err := json.Unmarshal(raw, &idx); err != nil || idx.Version != CASIndexVersion {
		return newEmptyCASLocalIndex()
	}
	if idx.Packs == nil {
		idx.Packs = map[string]PackRef{}
	}
	if idx.Files == nil {
		idx.Files = map[string]string{}
	}
	if idx.StatCache == nil {
		idx.StatCache = map[string]CASStatEntry{}
	}
	return &idx
}

// SaveCASIndex atomically writes the local CAS cache with mode 0600.
func SaveCASIndex(spoolDir string, idx *CASLocalIndex) error {
	if spoolDir == "" || idx == nil {
		return nil
	}
	idx.Version = CASIndexVersion
	raw, err := json.Marshal(idx)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(spoolDir, ".cas-index-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		_ = tmp.Close()
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(raw); err != nil {
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, filepath.Join(spoolDir, CASLocalIndexFilename)); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// CASBackupOptions configures one incremental CAS Maildir backup pass.
type CASBackupOptions struct {
	Stamp           string
	RootDir         string
	MailPaths       []string
	SpoolDir        string
	Store           OffsiteStore
	Recipient       string
	TargetPackBytes int64
	AllowVanished   bool
}

// CASBackupResult summarizes the packs and index produced by BuildAndUploadMailCAS.
type CASBackupResult struct {
	IndexArtifact LocalArtifact
	Packs         []PackRef
	NewPacks      []PackRef
	ReusedPacks   int
	NewFiles      int
	ReusedFiles   int
	UpdatedCache  *CASLocalIndex
}

type pendingCASFile struct {
	sha256  string
	absPath string
	size    int64
}

// BuildAndUploadMailCAS scans MailPaths under RootDir, reuses verified remote
// packs for unchanged file content, packs & age-encrypts only new unique files,
// uploads new packs to Store, and writes the plaintext MailIndex artifact to
// SpoolDir for encryption & upload by the caller.
func BuildAndUploadMailCAS(ctx context.Context, opts CASBackupOptions) (*CASBackupResult, error) {
	if opts.Stamp == "" || opts.SpoolDir == "" || opts.Store == nil || opts.Recipient == "" {
		return nil, errors.New("CAS mail backup requires stamp, spool dir, offsite store, and age recipient")
	}
	if len(opts.MailPaths) == 0 {
		return nil, errors.New("CAS mail backup requires at least one mail path")
	}
	parsedRecipient, err := ParseRecipient(opts.Recipient)
	if err != nil {
		return nil, err
	}
	rootDir := opts.RootDir
	if rootDir == "" {
		rootDir = "/"
	}
	targetPackBytes := opts.TargetPackBytes
	if targetPackBytes <= 0 {
		targetPackBytes = DefaultCASPackTargetBytes
	}

	// Verify cached packs against live offsite inventory so missing/corrupt
	// remote packs are never referenced and automatically re-uploaded.
	remoteObjects, err := opts.Store.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("list offsite packs: %w", err)
	}
	remoteSizes := make(map[string]int64, len(remoteObjects))
	for _, obj := range remoteObjects {
		remoteSizes[obj.Name] = obj.Size
	}

	cache := LoadCASIndex(opts.SpoolDir)
	validPacks := make(map[string]PackRef, len(cache.Packs))
	for name, ref := range cache.Packs {
		if sz, ok := remoteSizes[name]; ok && sz == ref.EncryptedSize && IsCASPackName(name) && ref.ID != "" {
			validPacks[name] = ref
		}
	}
	validFiles := make(map[string]string, len(cache.Files))
	for hash, packName := range cache.Files {
		if _, ok := validPacks[packName]; ok {
			validFiles[hash] = packName
		}
	}

	sortedRoots := append([]string(nil), opts.MailPaths...)
	sort.Strings(sortedRoots)

	var entries []MailIndexEntry
	usedPacks := map[string]PackRef{}
	pendingByHash := map[string]pendingCASFile{}
	newStatCache := make(map[string]CASStatEntry, len(cache.StatCache))
	reusedFiles := 0

	for _, relRoot := range sortedRoots {
		cleanRel := strings.TrimPrefix(filepath.Clean(relRoot), "/")
		absRoot := filepath.Join(rootDir, cleanRel)
		if _, err := os.Lstat(absRoot); err != nil {
			return nil, fmt.Errorf("required mail input %s: %w", cleanRel, err)
		}
		walkErr := filepath.WalkDir(absRoot, func(currentAbs string, _ fs.DirEntry, walkInErr error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if walkInErr != nil {
				if opts.AllowVanished && os.IsNotExist(walkInErr) {
					return nil
				}
				return walkInErr
			}
			relFromRoot, err := filepath.Rel(rootDir, currentAbs)
			if err != nil {
				return err
			}
			relSlash := filepath.ToSlash(relFromRoot)
			info, err := os.Lstat(currentAbs)
			if err != nil {
				if opts.AllowVanished && os.IsNotExist(err) {
					return nil
				}
				return err
			}
			var uid, gid uint32
			if st, ok := info.Sys().(*syscall.Stat_t); ok {
				uid = st.Uid
				gid = st.Gid
			}
			mode := uint32(info.Mode().Perm())
			mtime := info.ModTime().UTC().Unix()

			switch {
			case info.Mode()&os.ModeSymlink != 0:
				target, err := os.Readlink(currentAbs)
				if err != nil {
					if opts.AllowVanished && os.IsNotExist(err) {
						return nil
					}
					return err
				}
				entries = append(entries, MailIndexEntry{
					Path:    relSlash,
					Type:    "symlink",
					Mode:    mode,
					UID:     uid,
					GID:     gid,
					ModTime: mtime,
					Target:  target,
				})
			case info.IsDir():
				entries = append(entries, MailIndexEntry{
					Path:    relSlash,
					Type:    "dir",
					Mode:    mode,
					UID:     uid,
					GID:     gid,
					ModTime: mtime,
				})
			case info.Mode().IsRegular():
				size := info.Size()
				if size == 0 {
					entries = append(entries, MailIndexEntry{
						Path:    relSlash,
						Type:    "file",
						Mode:    mode,
						UID:     uid,
						GID:     gid,
						ModTime: mtime,
						Size:    0,
					})
					return nil
				}
				mtimeNano := info.ModTime().UnixNano()
				var hash string
				if cached, ok := cache.StatCache[relSlash]; ok && cached.Size == size && cached.ModTimeUnixNano == mtimeNano && retentionHash.MatchString(cached.SHA256) {
					hash = cached.SHA256
				} else {
					hashed, actualSize, hashErr := hashFileSHA256(currentAbs)
					if hashErr != nil {
						if opts.AllowVanished && os.IsNotExist(hashErr) {
							return nil
						}
						return hashErr
					}
					size = actualSize
					hash = hashed
					if size == 0 {
						entries = append(entries, MailIndexEntry{
							Path:    relSlash,
							Type:    "file",
							Mode:    mode,
							UID:     uid,
							GID:     gid,
							ModTime: mtime,
							Size:    0,
						})
						return nil
					}
				}
				newStatCache[relSlash] = CASStatEntry{
					Size:            size,
					ModTimeUnixNano: mtimeNano,
					SHA256:          hash,
				}
				entry := MailIndexEntry{
					Path:    relSlash,
					Type:    "file",
					Mode:    mode,
					UID:     uid,
					GID:     gid,
					ModTime: mtime,
					Size:    size,
					SHA256:  hash,
				}
				if packName, ok := validFiles[hash]; ok {
					entry.Pack = packName
					usedPacks[packName] = validPacks[packName]
					reusedFiles++
				} else if _, alreadyQueued := pendingByHash[hash]; !alreadyQueued {
					pendingByHash[hash] = pendingCASFile{
						sha256:  hash,
						absPath: currentAbs,
						size:    size,
					}
				}
				entries = append(entries, entry)
			}
			return nil
		})
		if walkErr != nil {
			return nil, fmt.Errorf("scan mail path %s: %w", cleanRel, walkErr)
		}
	}

	// Pack & upload new unique files in deterministic SHA-256 order.
	pendingHashes := make([]string, 0, len(pendingByHash))
	for h := range pendingByHash {
		pendingHashes = append(pendingHashes, h)
	}
	sort.Strings(pendingHashes)

	var newPacks []PackRef
	newFileToPack := make(map[string]string, len(pendingHashes))
	batch := make([]pendingCASFile, 0, 256)
	var batchBytes int64

	flushBatch := func() error {
		if len(batch) == 0 {
			return nil
		}
		packRef, packedHashes, err := buildAndUploadOnePack(ctx, opts.SpoolDir, opts.Store, parsedRecipient, batch, opts.AllowVanished)
		if err != nil {
			return err
		}
		if packRef != nil {
			newPacks = append(newPacks, *packRef)
			usedPacks[packRef.Name] = *packRef
			validPacks[packRef.Name] = *packRef
			for _, h := range packedHashes {
				newFileToPack[h] = packRef.Name
				validFiles[h] = packRef.Name
			}
		}
		batch = batch[:0]
		batchBytes = 0
		return nil
	}

	for _, h := range pendingHashes {
		item := pendingByHash[h]
		if len(batch) > 0 && batchBytes+item.size > targetPackBytes {
			if err := flushBatch(); err != nil {
				return nil, err
			}
		}
		batch = append(batch, item)
		batchBytes += item.size
	}
	if err := flushBatch(); err != nil {
		return nil, err
	}

	// Populate Pack on newly packed entries (and drop any entry whose file vanished during packing).
	finalEntries := make([]MailIndexEntry, 0, len(entries))
	for _, entry := range entries {
		if entry.Type == "file" && entry.Size > 0 && entry.Pack == "" {
			packName, ok := newFileToPack[entry.SHA256]
			if !ok {
				if opts.AllowVanished {
					continue
				}
				return nil, fmt.Errorf("missing packed content for %s (%s)", entry.Path, entry.SHA256)
			}
			entry.Pack = packName
		}
		finalEntries = append(finalEntries, entry)
	}

	// Write plaintext mail index artifact into SpoolDir.
	mailIdx := MailIndex{
		Version: CASIndexVersion,
		Stamp:   opts.Stamp,
		Entries: finalEntries,
	}
	indexRaw, err := json.Marshal(mailIdx)
	if err != nil {
		return nil, fmt.Errorf("encode mail index: %w", err)
	}
	indexName := MailIndexName(opts.Stamp)
	indexPath := filepath.Join(opts.SpoolDir, indexName)
	if err := os.WriteFile(indexPath, indexRaw, 0o600); err != nil { // #nosec G304 -- private backup spool.
		return nil, fmt.Errorf("write mail index: %w", err)
	}
	indexArtifact := LocalArtifact{
		Path:   indexPath,
		Name:   indexName,
		Kind:   KindMailIndex,
		Size:   int64(len(indexRaw)),
		SHA256: sha256Hex(indexRaw),
	}

	packList := make([]PackRef, 0, len(usedPacks))
	for _, ref := range usedPacks {
		packList = append(packList, ref)
	}
	sort.Slice(packList, func(i, j int) bool { return packList[i].Name < packList[j].Name })

	updatedCache := &CASLocalIndex{
		Version:   CASIndexVersion,
		Packs:     validPacks,
		Files:     validFiles,
		StatCache: newStatCache,
	}
	return &CASBackupResult{
		IndexArtifact: indexArtifact,
		Packs:         packList,
		NewPacks:      newPacks,
		ReusedPacks:   len(packList) - len(newPacks),
		NewFiles:      len(newFileToPack),
		ReusedFiles:   reusedFiles,
		UpdatedCache:  updatedCache,
	}, nil
}

func buildAndUploadOnePack(ctx context.Context, spoolDir string, store OffsiteStore, recipient age.Recipient, batch []pendingCASFile, allowVanished bool) (*PackRef, []string, error) {
	plainFile, err := os.CreateTemp(spoolDir, ".cas-pack-plain-*.tar.gz")
	if err != nil {
		return nil, nil, fmt.Errorf("create temp pack: %w", err)
	}
	plainPath := plainFile.Name()
	defer func() {
		_ = plainFile.Close()
		_ = os.Remove(plainPath)
	}()

	plainHash := sha256.New()
	plainCount := &countingWriter{inner: io.MultiWriter(plainFile, plainHash)}
	gz := gzip.NewWriter(plainCount)
	tw := tar.NewWriter(gz)

	packedHashes := make([]string, 0, len(batch))
	for _, item := range batch {
		f, err := os.Open(item.absPath) // #nosec G304 -- file discovered under configured Maildir root.
		if err != nil {
			if allowVanished && os.IsNotExist(err) {
				continue
			}
			_ = tw.Close()
			_ = gz.Close()
			return nil, nil, fmt.Errorf("open mail file %s: %w", item.absPath, err)
		}
		data, err := io.ReadAll(f)
		_ = f.Close()
		if err != nil {
			_ = tw.Close()
			_ = gz.Close()
			return nil, nil, fmt.Errorf("read mail file %s: %w", item.absPath, err)
		}
		if len(data) == 0 {
			continue
		}
		actualHash := sha256Hex(data)
		if actualHash != item.sha256 {
			// File mutated between scan and pack in online mode; skip or fail.
			if allowVanished {
				continue
			}
			_ = tw.Close()
			_ = gz.Close()
			return nil, nil, fmt.Errorf("mail file %s changed during packing", item.absPath)
		}
		hdr := &tar.Header{
			Name:     item.sha256,
			Mode:     0o600,
			Size:     int64(len(data)),
			Typeflag: tar.TypeReg,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			_ = tw.Close()
			_ = gz.Close()
			return nil, nil, err
		}
		if _, err := tw.Write(data); err != nil {
			_ = tw.Close()
			_ = gz.Close()
			return nil, nil, err
		}
		packedHashes = append(packedHashes, item.sha256)
	}
	if err := tw.Close(); err != nil {
		_ = gz.Close()
		return nil, nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, nil, err
	}
	if err := plainFile.Close(); err != nil {
		return nil, nil, err
	}
	if len(packedHashes) == 0 {
		return nil, nil, nil
	}

	plainID := hex.EncodeToString(plainHash.Sum(nil))
	plainSize := plainCount.n
	packName := CASPackName(plainID)

	if err := requireCipherSpoolSpace(plainPath, plainSize); err != nil {
		return nil, nil, fmt.Errorf("spool ciphertext for pack %s: %w", packName, err)
	}
	cipherFile, err := os.CreateTemp(spoolDir, ".cas-pack-cipher-*.age")
	if err != nil {
		return nil, nil, fmt.Errorf("create temp cipher pack: %w", err)
	}
	cipherPath := cipherFile.Name()
	defer func() {
		_ = cipherFile.Close()
		_ = os.Remove(cipherPath)
	}()

	src, err := os.Open(plainPath) // #nosec G304 -- temp file just created in private spool.
	if err != nil {
		return nil, nil, err
	}
	cipherHash := sha256.New()
	cipherCount := &countingWriter{inner: io.MultiWriter(cipherFile, cipherHash)}
	if err := EncryptTo(cipherCount, src, recipient); err != nil {
		_ = src.Close()
		return nil, nil, fmt.Errorf("encrypt pack %s: %w", packName, err)
	}
	_ = src.Close()
	if err := cipherFile.Close(); err != nil {
		return nil, nil, err
	}

	uploadBody, err := os.Open(cipherPath) // #nosec G304 -- temp file just created in private spool.
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = uploadBody.Close() }()
	if err := store.Upload(ctx, packName, uploadBody, cipherCount.n); err != nil {
		return nil, nil, fmt.Errorf("upload pack %s: %w", packName, err)
	}

	ref := &PackRef{
		ID:              plainID,
		Name:            packName,
		PlainSHA256:     plainID,
		PlainSize:       plainSize,
		EncryptedSHA256: hex.EncodeToString(cipherHash.Sum(nil)),
		EncryptedSize:   cipherCount.n,
		EntryCount:      len(packedHashes),
	}
	return ref, packedHashes, nil
}

func hashFileSHA256(filePath string) (string, int64, error) {
	f, err := os.Open(filePath) // #nosec G304 -- file under configured Maildir root.
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// CASRestoreOptions configures restoration of a v4 CAS Maildir generation.
type CASRestoreOptions struct {
	Manifest   *Manifest
	Index      *MailIndex
	Store      OffsiteStore
	Identities []age.Identity
	// TargetRoot is the filesystem root to restore into (default "/").
	TargetRoot string
	// PathRemap optionally remaps a prefix (e.g. "srv/urmail/data/mail" -> "custom/mail").
	PathRemap map[string]string
	// RestoreOwnership attempts os.Lchown when running as root.
	RestoreOwnership bool
}

// RestoreMailCAS restores all directories, symlinks, and files described by
// opts.Index by streaming and decrypting each referenced pack from opts.Store.
// Every pack's ciphertext & plaintext SHA-256 and every restored file's SHA-256
// are verified before finishing.
func RestoreMailCAS(ctx context.Context, opts CASRestoreOptions) error {
	if opts.Manifest == nil || opts.Index == nil || opts.Store == nil || len(opts.Identities) == 0 {
		return errors.New("CAS mail restore requires manifest, mail index, offsite store, and age identities")
	}
	targetRoot := opts.TargetRoot
	if targetRoot == "" {
		targetRoot = "/"
	}
	packRefs := make(map[string]PackRef, len(opts.Manifest.Packs))
	for _, p := range opts.Manifest.Packs {
		packRefs[p.Name] = p
	}

	// Group file entries by pack so each remote pack is downloaded exactly once.
	byPack := map[string][]MailIndexEntry{}
	var dirs []MailIndexEntry
	var symlinks []MailIndexEntry
	var emptyFiles []MailIndexEntry

	for _, entry := range opts.Index.Entries {
		clean := path.Clean(strings.TrimPrefix(entry.Path, "/"))
		if clean == "" || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
			return fmt.Errorf("invalid mail index entry path %q", entry.Path)
		}
		entry.Path = clean
		switch entry.Type {
		case "dir":
			dirs = append(dirs, entry)
		case "symlink":
			symlinks = append(symlinks, entry)
		case "file":
			if entry.Size == 0 {
				emptyFiles = append(emptyFiles, entry)
			} else {
				if _, ok := packRefs[entry.Pack]; !ok {
					return fmt.Errorf("mail index references unknown pack %q for %s", entry.Pack, entry.Path)
				}
				byPack[entry.Pack] = append(byPack[entry.Pack], entry)
			}
		default:
			return fmt.Errorf("unsupported mail index entry type %q", entry.Type)
		}
	}

	resolveTarget := func(relPath string) (string, error) {
		mapped := relPath
		for srcPrefix, dstPrefix := range opts.PathRemap {
			cleanSrc := path.Clean(strings.TrimPrefix(srcPrefix, "/"))
			cleanDst := path.Clean(strings.TrimPrefix(dstPrefix, "/"))
			if mapped == cleanSrc {
				mapped = cleanDst
				break
			}
			if strings.HasPrefix(mapped, cleanSrc+"/") {
				mapped = cleanDst + strings.TrimPrefix(mapped, cleanSrc)
				break
			}
		}
		joined := filepath.Join(targetRoot, filepath.FromSlash(mapped))
		absRoot, err := filepath.Abs(targetRoot)
		if err != nil {
			return "", err
		}
		absJoined, err := filepath.Abs(joined)
		if err != nil {
			return "", err
		}
		if absRoot != "/" && absJoined != absRoot && !strings.HasPrefix(absJoined, absRoot+string(filepath.Separator)) {
			return "", fmt.Errorf("restore path escapes target root: %s", relPath)
		}
		return absJoined, nil
	}

	// 1. Create directories first.
	sort.Slice(dirs, func(i, j int) bool { return dirs[i].Path < dirs[j].Path })
	for _, d := range dirs {
		dst, err := resolveTarget(d.Path)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(dst, fs.FileMode(d.Mode)&0o777); err != nil {
			return fmt.Errorf("create dir %s: %w", dst, err)
		}
	}

	// 2. Create empty files.
	for _, ef := range emptyFiles {
		dst, err := resolveTarget(ef.Path)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(dst, nil, fs.FileMode(ef.Mode)&0o777); err != nil {
			return err
		}
		_ = os.Chtimes(dst, time.Unix(ef.ModTime, 0), time.Unix(ef.ModTime, 0))
		if opts.RestoreOwnership {
			_ = os.Lchown(dst, int(ef.UID), int(ef.GID))
		}
	}

	// 3. Stream each required pack once, verify ciphertext + plaintext SHA-256, and materialize files.
	packNames := make([]string, 0, len(byPack))
	for name := range byPack {
		packNames = append(packNames, name)
	}
	sort.Strings(packNames)

	for _, packName := range packNames {
		ref := packRefs[packName]
		wantByHash := map[string][]MailIndexEntry{}
		for _, entry := range byPack[packName] {
			wantByHash[entry.SHA256] = append(wantByHash[entry.SHA256], entry)
		}
		if err := restoreFromOnePack(ctx, opts.Store, ref, opts.Identities, wantByHash, resolveTarget, opts.RestoreOwnership); err != nil {
			return fmt.Errorf("restore pack %s: %w", packName, err)
		}
	}

	// 4. Create symlinks.
	for _, sl := range symlinks {
		dst, err := resolveTarget(sl.Path)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return err
		}
		_ = os.Remove(dst)
		if err := os.Symlink(sl.Target, dst); err != nil {
			return fmt.Errorf("create symlink %s: %w", dst, err)
		}
		if opts.RestoreOwnership {
			_ = os.Lchown(dst, int(sl.UID), int(sl.GID))
		}
	}

	// 5. Apply directory permissions/ownership/mtime bottom-up so restrictive modes don't block writes.
	for i := len(dirs) - 1; i >= 0; i-- {
		d := dirs[i]
		dst, err := resolveTarget(d.Path)
		if err != nil {
			return err
		}
		_ = os.Chmod(dst, fs.FileMode(d.Mode)&0o777)
		_ = os.Chtimes(dst, time.Unix(d.ModTime, 0), time.Unix(d.ModTime, 0))
		if opts.RestoreOwnership {
			_ = os.Lchown(dst, int(d.UID), int(d.GID))
		}
	}
	return nil
}

func restoreFromOnePack(
	ctx context.Context,
	store OffsiteStore,
	ref PackRef,
	identities []age.Identity,
	wantByHash map[string][]MailIndexEntry,
	resolveTarget func(string) (string, error),
	restoreOwnership bool,
) error {
	pr, pw := io.Pipe()
	cipherHash := sha256.New()
	cipherCount := &countingWriter{inner: cipherHash}
	downloadErrCh := make(chan error, 1)
	go func() {
		err := store.Download(ctx, ref.Name, io.MultiWriter(pw, cipherCount))
		_ = pw.CloseWithError(err)
		downloadErrCh <- err
	}()

	decPR, decPW := io.Pipe()
	plainHash := sha256.New()
	plainCount := &countingWriter{inner: plainHash}
	decryptErrCh := make(chan error, 1)
	go func() {
		err := DecryptFrom(io.MultiWriter(decPW, plainCount), pr, identities...)
		_ = decPW.CloseWithError(err)
		_ = pr.Close()
		decryptErrCh <- err
	}()

	drainErrs := func() {
		if err := <-decryptErrCh; err != nil {
			_ = err
		}
		if err := <-downloadErrCh; err != nil {
			_ = err
		}
	}
	gz, err := gzip.NewReader(decPR)
	if err != nil {
		_ = decPR.Close()
		drainErrs()
		return fmt.Errorf("open gzip pack: %w", err)
	}
	tr := tar.NewReader(gz)
	satisfied := map[string]bool{}
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			_ = gz.Close()
			_ = decPR.Close()
			drainErrs()
			return fmt.Errorf("read tar entry: %w", err)
		}
		targets, needed := wantByHash[hdr.Name]
		if !needed {
			continue
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			_ = gz.Close()
			_ = decPR.Close()
			drainErrs()
			return err
		}
		if sha256Hex(data) != hdr.Name {
			_ = gz.Close()
			_ = decPR.Close()
			drainErrs()
			return fmt.Errorf("pack entry %s content checksum mismatch", hdr.Name)
		}
		for _, entry := range targets {
			dst, err := resolveTarget(entry.Path)
			if err != nil {
				_ = gz.Close()
				_ = decPR.Close()
				drainErrs()
				return err
			}
			if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
				_ = gz.Close()
				_ = decPR.Close()
				drainErrs()
				return err
			}
			if err := os.WriteFile(dst, data, fs.FileMode(entry.Mode)&0o777); err != nil {
				_ = gz.Close()
				_ = decPR.Close()
				drainErrs()
				return err
			}
			_ = os.Chtimes(dst, time.Unix(entry.ModTime, 0), time.Unix(entry.ModTime, 0))
			if restoreOwnership {
				_ = os.Lchown(dst, int(entry.UID), int(entry.GID))
			}
		}
		satisfied[hdr.Name] = true
	}
	_ = gz.Close()
	_, _ = io.Copy(io.Discard, decPR)
	_ = decPR.Close()

	if err := <-decryptErrCh; err != nil {
		if dlErr := <-downloadErrCh; dlErr != nil {
			_ = dlErr
		}
		return fmt.Errorf("decrypt pack: %w", err)
	}
	if err := <-downloadErrCh; err != nil {
		return fmt.Errorf("download pack: %w", err)
	}
	if cipherCount.n != ref.EncryptedSize || hex.EncodeToString(cipherHash.Sum(nil)) != ref.EncryptedSHA256 {
		return fmt.Errorf("pack ciphertext integrity mismatch")
	}
	if plainCount.n != ref.PlainSize || hex.EncodeToString(plainHash.Sum(nil)) != ref.PlainSHA256 {
		return fmt.Errorf("pack plaintext integrity mismatch")
	}
	for hash := range wantByHash {
		if !satisfied[hash] {
			return fmt.Errorf("pack missing expected file hash %s", hash)
		}
	}
	return nil
}
