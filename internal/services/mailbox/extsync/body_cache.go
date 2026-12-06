// Package extsync implements external mail incremental synchronization,
// AEAD-encrypted temporary disk body caching, and cross-account unified inbox
// aggregation with strict AccountProfileID and compliance isolation.
package extsync

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/hkdf"
)

const (
	// DefaultBodyCacheDir is the default directory for encrypted external body cache files.
	DefaultBodyCacheDir = "/srv/urmail/data/cache/extmail"

	// DefaultBodyCacheTTL is the default time-to-live for cached external message bodies.
	DefaultBodyCacheTTL = 14 * 24 * time.Hour

	// DefaultBodyCacheMaxBytes is the default total disk capacity for the body cache (512 MiB).
	DefaultBodyCacheMaxBytes int64 = 512 * 1024 * 1024

	bodyCacheHKDFInfo = "urmail-extmail-body-cache"
	bodyCacheMagic    = "UMEC\x01"
	bodyCacheHdrLen   = len(bodyCacheMagic) + 8 // magic (5) + expiresAt int64 unix nano (8)
)

var (
	// ErrCacheMiss is returned when a requested body is not cached or has expired.
	ErrCacheMiss = errors.New("extsync: body cache miss")

	// ErrInvalidCacheConfig is returned when BodyCache configuration is invalid.
	ErrInvalidCacheConfig = errors.New("extsync: invalid body cache configuration")

	// ErrCorruptCacheEntry is returned when a cached file fails integrity or format checks.
	ErrCorruptCacheEntry = errors.New("extsync: corrupt body cache entry")
)

// BodyCacheConfig configures an AEAD-encrypted disk cache for external mail bodies.
type BodyCacheConfig struct {
	// BaseDir is the cache root directory. Defaults to DefaultBodyCacheDir.
	BaseDir string
	// MasterKey is raw or PEM-encoded master key material used to derive the
	// AES-256-GCM key via HKDF-SHA256 with info "urmail-extmail-body-cache".
	MasterKey []byte
	// MasterKeyPath is an optional path to master.key if MasterKey is not provided.
	MasterKeyPath string
	// TTL is the maximum lifetime of a cached body. Defaults to DefaultBodyCacheTTL (14 days).
	TTL time.Duration
	// MaxBytes is the maximum total size of encrypted cache files on disk.
	// Defaults to DefaultBodyCacheMaxBytes when <= 0.
	MaxBytes int64
	// Now returns the current time. Defaults to time.Now.
	Now func() time.Time
}

// BodyCache stores temporary external email bodies encrypted at rest with
// AES-256-GCM derived from master.key via HKDF-SHA256.
type BodyCache struct {
	baseDir  string
	aead     cipher.AEAD
	ttl      time.Duration
	maxBytes int64
	now      func() time.Time
	mu       sync.Mutex
}

// NewBodyCache constructs a BodyCache and ensures BaseDir exists.
func NewBodyCache(cfg BodyCacheConfig) (*BodyCache, error) {
	baseDir := strings.TrimSpace(cfg.BaseDir)
	if baseDir == "" {
		baseDir = DefaultBodyCacheDir
	}
	ttl := cfg.TTL
	if ttl <= 0 {
		ttl = DefaultBodyCacheTTL
	}
	maxBytes := cfg.MaxBytes
	if maxBytes <= 0 {
		maxBytes = DefaultBodyCacheMaxBytes
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	ikm, err := resolveMasterKeyMaterial(cfg.MasterKey, cfg.MasterKeyPath)
	if err != nil {
		return nil, err
	}

	derivedKey := make([]byte, 32)
	kdf := hkdf.New(sha256.New, ikm, nil, []byte(bodyCacheHKDFInfo))
	if _, err := io.ReadFull(kdf, derivedKey); err != nil {
		return nil, fmt.Errorf("%w: hkdf derive: %w", ErrInvalidCacheConfig, err)
	}

	block, err := aes.NewCipher(derivedKey)
	if err != nil {
		return nil, fmt.Errorf("%w: aes cipher: %w", ErrInvalidCacheConfig, err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("%w: gcm: %w", ErrInvalidCacheConfig, err)
	}

	if err := os.MkdirAll(baseDir, 0o700); err != nil {
		return nil, fmt.Errorf("create body cache dir: %w", err)
	}

	return &BodyCache{
		baseDir:  baseDir,
		aead:     aead,
		ttl:      ttl,
		maxBytes: maxBytes,
		now:      nowFn,
	}, nil
}

func resolveMasterKeyMaterial(raw []byte, path string) ([]byte, error) {
	if len(raw) == 0 {
		path = strings.TrimSpace(path)
		if path == "" {
			return nil, fmt.Errorf("%w: master key or master key path required", ErrInvalidCacheConfig)
		}
		var err error
		raw, err = os.ReadFile(path) //nolint:gosec // Trusted operator configuration path.
		if err != nil {
			return nil, fmt.Errorf("%w: read master key: %w", ErrInvalidCacheConfig, err)
		}
	}
	if len(raw) == 0 {
		return nil, fmt.Errorf("%w: empty master key", ErrInvalidCacheConfig)
	}

	if block, _ := pem.Decode(raw); block != nil {
		if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
			return x509.MarshalPKCS1PrivateKey(key), nil
		}
		if parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
			rsaKey, ok := parsed.(*rsa.PrivateKey)
			if !ok {
				return nil, fmt.Errorf("%w: PEM master key is not RSA", ErrInvalidCacheConfig)
			}
			return x509.MarshalPKCS1PrivateKey(rsaKey), nil
		}
		return nil, fmt.Errorf("%w: invalid PEM master key", ErrInvalidCacheConfig)
	}

	out := make([]byte, len(raw))
	copy(out, raw)
	return out, nil
}

// Put encrypts payload with AES-256-GCM and writes it to disk under the
// profile/linked-account namespace, enforcing TTL and MaxBytes eviction.
func (c *BodyCache) Put(ctx context.Context, profileID, linkedAccountID int64, msgID string, payload []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validateCacheKey(profileID, linkedAccountID, msgID); err != nil {
		return err
	}

	now := c.now().UTC()
	expiresAt := now.Add(c.ttl).UnixNano()

	nonce := make([]byte, c.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return fmt.Errorf("generate nonce: %w", err)
	}

	aad := buildCacheAAD(profileID, linkedAccountID, msgID, expiresAt)
	ciphertext := c.aead.Seal(nil, nonce, payload, aad)

	buf := make([]byte, 0, bodyCacheHdrLen+len(nonce)+len(ciphertext))
	buf = append(buf, bodyCacheMagic...)
	var expBuf [8]byte
	binary.BigEndian.PutUint64(expBuf[:], uint64(expiresAt))
	buf = append(buf, expBuf[:]...)
	buf = append(buf, nonce...)
	buf = append(buf, ciphertext...)

	entryPath := c.entryPath(profileID, linkedAccountID, msgID)
	entryDir := filepath.Dir(entryPath)

	c.mu.Lock()
	defer c.mu.Unlock()

	if err := os.MkdirAll(entryDir, 0o700); err != nil {
		return fmt.Errorf("create cache entry dir: %w", err)
	}

	tmp, err := os.CreateTemp(entryDir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("create temp cache file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp cache file: %w", err)
	}
	if _, err := tmp.Write(buf); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp cache file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp cache file: %w", err)
	}
	if err := os.Rename(tmpPath, entryPath); err != nil {
		return fmt.Errorf("commit cache file: %w", err)
	}
	cleanupTmp = false
	_ = os.Chtimes(entryPath, now, now)

	return c.enforceMaxBytesLocked(ctx, now, entryPath)
}

// Get decrypts and returns a cached body if present and unexpired, updating its
// LRU timestamp. Expired or missing entries return ErrCacheMiss.
func (c *BodyCache) Get(ctx context.Context, profileID, linkedAccountID int64, msgID string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateCacheKey(profileID, linkedAccountID, msgID); err != nil {
		return nil, err
	}

	entryPath := c.entryPath(profileID, linkedAccountID, msgID)

	c.mu.Lock()
	defer c.mu.Unlock()

	raw, err := os.ReadFile(entryPath) //nolint:gosec // Path is derived from validated IDs and SHA-256 hash.
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrCacheMiss
		}
		return nil, fmt.Errorf("read cache file: %w", err)
	}

	expiresAt, nonce, ciphertext, err := parseCacheFile(raw, c.aead.NonceSize())
	if err != nil {
		return nil, err
	}

	now := c.now().UTC()
	if now.UnixNano() > expiresAt {
		_ = os.Remove(entryPath)
		return nil, ErrCacheMiss
	}

	aad := buildCacheAAD(profileID, linkedAccountID, msgID, expiresAt)
	plain, err := c.aead.Open(nil, nonce, ciphertext, aad)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCorruptCacheEntry, err)
	}

	_ = os.Chtimes(entryPath, now, now)
	return plain, nil
}

// Delete removes a cached body entry if it exists.
func (c *BodyCache) Delete(ctx context.Context, profileID, linkedAccountID int64, msgID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validateCacheKey(profileID, linkedAccountID, msgID); err != nil {
		return err
	}

	entryPath := c.entryPath(profileID, linkedAccountID, msgID)

	c.mu.Lock()
	defer c.mu.Unlock()

	err := os.Remove(entryPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// PurgeExpired removes all expired cache files from disk and returns the
// number of deleted entries.
func (c *BodyCache) PurgeExpired(ctx context.Context) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.now().UTC()
	entries, err := c.scanEntriesLocked(ctx)
	if err != nil {
		return 0, err
	}

	purged := 0
	for _, ent := range entries {
		if err := ctx.Err(); err != nil {
			return purged, err
		}
		if ent.expired || now.UnixNano() > ent.expiresAt {
			if err := os.Remove(ent.path); err == nil || errors.Is(err, os.ErrNotExist) {
				purged++
			}
		}
	}
	return purged, nil
}

type cacheDiskEntry struct {
	path      string
	size      int64
	modTime   time.Time
	expiresAt int64
	expired   bool
}

func (c *BodyCache) enforceMaxBytesLocked(ctx context.Context, now time.Time, protectPath string) error {
	entries, err := c.scanEntriesLocked(ctx)
	if err != nil {
		return err
	}

	var totalBytes int64
	kept := make([]cacheDiskEntry, 0, len(entries))
	for _, ent := range entries {
		if ent.expired || now.UnixNano() > ent.expiresAt {
			_ = os.Remove(ent.path)
			continue
		}
		totalBytes += ent.size
		kept = append(kept, ent)
	}

	if totalBytes <= c.maxBytes {
		return nil
	}

	// Evict least-recently-used (oldest modTime) first; keep protectPath last.
	sort.Slice(kept, func(i, j int) bool {
		if kept[i].path == protectPath && kept[j].path != protectPath {
			return false
		}
		if kept[j].path == protectPath && kept[i].path != protectPath {
			return true
		}
		if !kept[i].modTime.Equal(kept[j].modTime) {
			return kept[i].modTime.Before(kept[j].modTime)
		}
		return kept[i].path < kept[j].path
	})

	for _, ent := range kept {
		if totalBytes <= c.maxBytes {
			break
		}
		if err := os.Remove(ent.path); err == nil || errors.Is(err, os.ErrNotExist) {
			totalBytes -= ent.size
		}
	}
	return nil
}

func (c *BodyCache) scanEntriesLocked(ctx context.Context) ([]cacheDiskEntry, error) {
	var entries []cacheDiskEntry
	err := filepath.WalkDir(c.baseDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".enc") {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		exp, expired := readCacheExpiry(path)
		entries = append(entries, cacheDiskEntry{
			path:      path,
			size:      info.Size(),
			modTime:   info.ModTime(),
			expiresAt: exp,
			expired:   expired,
		})
		return nil
	})
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return entries, err
}

func readCacheExpiry(path string) (int64, bool) {
	f, err := os.Open(path) //nolint:gosec // Path is under BodyCache.baseDir.
	if err != nil {
		return 0, true
	}
	defer func() { _ = f.Close() }()

	var hdr [bodyCacheHdrLen]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil {
		return 0, true
	}
	if !bytes.Equal(hdr[:len(bodyCacheMagic)], []byte(bodyCacheMagic)) {
		return 0, true
	}
	rawExp := binary.BigEndian.Uint64(hdr[len(bodyCacheMagic):])
	if rawExp > math.MaxInt64 {
		return 0, true
	}
	return int64(rawExp), false
}

func parseCacheFile(raw []byte, nonceSize int) (int64, []byte, []byte, error) {
	if len(raw) < bodyCacheHdrLen+nonceSize {
		return 0, nil, nil, ErrCorruptCacheEntry
	}
	if !bytes.Equal(raw[:len(bodyCacheMagic)], []byte(bodyCacheMagic)) {
		return 0, nil, nil, ErrCorruptCacheEntry
	}
	rawExp := binary.BigEndian.Uint64(raw[len(bodyCacheMagic):bodyCacheHdrLen])
	if rawExp > math.MaxInt64 {
		return 0, nil, nil, ErrCorruptCacheEntry
	}
	expiresAt := int64(rawExp)
	nonce := raw[bodyCacheHdrLen : bodyCacheHdrLen+nonceSize]
	ciphertext := raw[bodyCacheHdrLen+nonceSize:]
	return expiresAt, nonce, ciphertext, nil
}

func validateCacheKey(profileID, linkedAccountID int64, msgID string) error {
	if profileID <= 0 || linkedAccountID <= 0 || strings.TrimSpace(msgID) == "" {
		return fmt.Errorf("%w: invalid cache key", ErrInvalidCacheConfig)
	}
	return nil
}

func buildCacheAAD(profileID, linkedAccountID int64, msgID string, expiresAt int64) []byte {
	return []byte(fmt.Sprintf("p:%d:a:%d:m:%s:e:%d", profileID, linkedAccountID, msgID, expiresAt))
}

func (c *BodyCache) entryPath(profileID, linkedAccountID int64, msgID string) string {
	sum := sha256.Sum256([]byte(msgID))
	name := hex.EncodeToString(sum[:]) + ".enc"
	return filepath.Join(
		c.baseDir,
		strconv.FormatInt(profileID, 10),
		strconv.FormatInt(linkedAccountID, 10),
		name,
	)
}
