package catalog

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/platform/ssrf"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
)

const (
	maxIndexBytes           = 8 << 20  // 8 MiB
	maxSigBytes             = 16 << 10 // 16 KiB
	maxPackageDownloadBytes = 64 << 20 // 64 MiB
)

// Catalog service sentinel errors.
var (
	ErrSourceNotFound   = errors.New("catalog: source not found")
	ErrInvalidSource    = errors.New("catalog: invalid source")
	ErrDigestMismatch   = errors.New("catalog: package digest mismatch")
	ErrFetchFailed      = errors.New("catalog: fetch failed")
	ErrPublisherRevoked = errors.New("catalog: publisher is revoked")
)

// SourceRecord represents a row in integration.catalog_sources.
type SourceRecord struct {
	ID           int64           `json:"id"`
	Name         string          `json:"name"`
	IndexURL     string          `json:"index_url"`
	Publisher    string          `json:"publisher"`
	PublicKeyB64 string          `json:"public_key_b64"`
	Enabled      bool            `json:"enabled"`
	CachedIndex  json.RawMessage `json:"cached_index,omitempty"`
	LastSyncedAt *time.Time      `json:"last_synced_at,omitempty"`
	LastError    string          `json:"last_error,omitempty"`
	CreatedAt    time.Time       `json:"created_at"`
}

// InstalledSummary describes an installed plugin or theme for update resolution.
type InstalledSummary struct {
	ID           string                        `json:"id"`
	Kind         string                        `json:"kind"`
	Version      string                        `json:"version"`
	Incompatible bool                          `json:"incompatible"`
	Permissions  *contracts.PermissionSnapshot `json:"permissions,omitempty"`
}

// AvailableUpdate describes a compatible update found in a catalog source or bundled dir.
type AvailableUpdate struct {
	ID             string                    `json:"id"`
	Kind           string                    `json:"kind"`
	CurrentVersion string                    `json:"current_version"`
	Release        ReleaseEntry              `json:"release"`
	SourceName     string                    `json:"source_name"`
	PermissionDiff *contracts.PermissionDiff `json:"permission_diff,omitempty"`
}

// Store defines persistence operations for catalog sources.
type Store interface {
	AddSource(ctx context.Context, src SourceRecord) (SourceRecord, error)
	GetSource(ctx context.Context, id int64) (SourceRecord, error)
	ListSources(ctx context.Context) ([]SourceRecord, error)
	DeleteSource(ctx context.Context, id int64) error
	UpdateSourceSync(ctx context.Context, id int64, cachedIndex json.RawMessage, syncedAt *time.Time, lastError string) error
}

// PublisherRevocationChecker checks whether a publisher has been revoked.
type PublisherRevocationChecker interface {
	IsPublisherRevoked(ctx context.Context, publisher string) (bool, error)
}

// Service manages signed catalog sources, synchronization, package downloads, and update discovery.
type Service struct {
	store             Store
	httpClient        *http.Client
	revocationChecker PublisherRevocationChecker
	logger            *zap.Logger
	clock             func() time.Time
	// mem is the process-local ratchet used when the Store is not a RatchetStore.
	mem memRatchets
}

// SetPublisherRevocationChecker configures an optional checker used by SyncSource
// to reject catalog sources whose publisher has been revoked.
func (s *Service) SetPublisherRevocationChecker(checker PublisherRevocationChecker) {
	if s != nil {
		s.revocationChecker = checker
	}
}

// NewService creates a catalog Service. If httpClient is nil, an SSRF-guarded client
// that follows up to 5 validated redirects (e.g. GitHub Release 302s) is used.
func NewService(store Store, httpClient *http.Client) *Service {
	if httpClient == nil {
		guard := &ssrf.Guard{AllowHTTP: os.Getenv("URMAIL_EXTENSION_DEV_MODE") == "1"}
		httpClient = guard.NewHTTPClient(60 * time.Second)
		httpClient.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("catalog: stopped after 5 redirects")
			}
			return guard.ValidateURL(req.Context(), req.URL.String())
		}
	}
	return &Service{
		store:      store,
		httpClient: httpClient,
	}
}

// AddSource validates and persists a new catalog source.
func (s *Service) AddSource(ctx context.Context, src SourceRecord) (SourceRecord, error) {
	src.Name = strings.TrimSpace(src.Name)
	src.IndexURL = strings.TrimSpace(src.IndexURL)
	src.Publisher = strings.TrimSpace(src.Publisher)
	src.PublicKeyB64 = strings.TrimSpace(src.PublicKeyB64)

	if src.Name == "" {
		return SourceRecord{}, fmt.Errorf("%w: name is required", ErrInvalidSource)
	}
	if src.Publisher == "" {
		return SourceRecord{}, fmt.Errorf("%w: publisher is required", ErrInvalidSource)
	}
	u, err := url.Parse(src.IndexURL)
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && (u.Scheme != "http" || os.Getenv("URMAIL_EXTENSION_DEV_MODE") != "1")) {
		return SourceRecord{}, fmt.Errorf("%w: invalid index_url %q", ErrInvalidSource, src.IndexURL)
	}
	pubBytes, err := base64.StdEncoding.DecodeString(src.PublicKeyB64)
	if err != nil || len(pubBytes) != ed25519.PublicKeySize {
		return SourceRecord{}, fmt.Errorf("%w: invalid public_key_b64", ErrInvalidSource)
	}

	return s.store.AddSource(ctx, src)
}

// ListSources returns all configured catalog sources.
func (s *Service) ListSources(ctx context.Context) ([]SourceRecord, error) {
	return s.store.ListSources(ctx)
}

// GetSource returns a single catalog source by ID.
func (s *Service) GetSource(ctx context.Context, id int64) (SourceRecord, error) {
	return s.store.GetSource(ctx, id)
}

// DeleteSource removes a catalog source by ID.
func (s *Service) DeleteSource(ctx context.Context, id int64) error {
	return s.store.DeleteSource(ctx, id)
}

// SyncSource fetches the source's index and ".sig" file, verifies the Ed25519 signature,
// parses the Index, and updates the cached index and sync status in the store.
func (s *Service) SyncSource(ctx context.Context, id int64) (*Index, error) {
	src, err := s.store.GetSource(ctx, id)
	if err != nil {
		return nil, err
	}

	recordErr := func(syncErr error) (*Index, error) {
		_ = s.store.UpdateSourceSync(ctx, id, nil, nil, syncErr.Error())
		return nil, syncErr
	}

	if s.revocationChecker != nil {
		revoked, revErr := s.revocationChecker.IsPublisherRevoked(ctx, src.Publisher)
		if revErr != nil {
			return recordErr(revErr)
		}
		if revoked {
			return recordErr(fmt.Errorf("%w: %s", ErrPublisherRevoked, src.Publisher))
		}
	}

	rawIndex, err := s.fetchBounded(ctx, src.IndexURL, maxIndexBytes)
	if err != nil {
		return recordErr(fmt.Errorf("%w: index: %w", ErrFetchFailed, err))
	}

	rawSig, err := s.fetchBounded(ctx, src.IndexURL+".sig", maxSigBytes)
	if err != nil {
		return recordErr(fmt.Errorf("%w: signature: %w", ErrFetchFailed, err))
	}

	if err := VerifyIndex(rawIndex, string(rawSig), src.PublicKeyB64); err != nil {
		return recordErr(err)
	}

	var idx Index
	if err := json.Unmarshal(rawIndex, &idx); err != nil {
		return recordErr(fmt.Errorf("catalog: decode index: %w", err))
	}

	// The signature is verified; now enforce anti-rollback / expiry / digest requirements
	// BEFORE the index replaces the cached copy. The highest-seen sequence is kept in a
	// dedicated ratchet (see RatchetStore), independent of the cached copy and of the
	// source row.
	if err := s.validateSyncedIndex(ctx, src, &idx, rawIndex); err != nil {
		return recordErr(err)
	}
	// Raise the persisted ratchet BEFORE caching: if caching fails afterwards the
	// ratchet is still at least as high as anything that was accepted.
	if err := s.recordAcceptedIndex(ctx, src, &idx, rawIndex); err != nil {
		return recordErr(err)
	}

	now := s.now()
	if err := s.store.UpdateSourceSync(ctx, id, rawIndex, &now, ""); err != nil {
		return nil, err
	}
	return &idx, nil
}

// DownloadRelease reads a release from LocalPath or downloads it from DownloadURL,
// verifying that either its raw SHA-256 or its unpacked archive canonical digest matches rel.Digest.
func (s *Service) DownloadRelease(ctx context.Context, rel ReleaseEntry) ([]byte, error) {
	var data []byte
	var err error

	if strings.TrimSpace(rel.LocalPath) != "" {
		data, err = os.ReadFile(rel.LocalPath) // #nosec G304 -- LocalPath originates from trusted local bundled directory scan
		if err != nil {
			return nil, fmt.Errorf("catalog: read local release %q: %w", rel.LocalPath, err)
		}
	} else {
		if strings.TrimSpace(rel.DownloadURL) == "" {
			return nil, fmt.Errorf("%w: release %s has neither local_path nor download_url", ErrFetchFailed, rel.Version)
		}
		data, err = s.fetchBounded(ctx, rel.DownloadURL, maxPackageDownloadBytes)
		if err != nil {
			return nil, fmt.Errorf("%w: release %s: %w", ErrFetchFailed, rel.Version, err)
		}
	}

	if strings.TrimSpace(rel.Digest) == "" {
		return nil, fmt.Errorf("%w: %w: release %s", ErrDigestMissing, ErrDigestMismatch, rel.Version)
	}
	isTheme := strings.HasSuffix(strings.ToLower(rel.LocalPath), ".urtheme") ||
		strings.HasSuffix(strings.ToLower(rel.DownloadURL), ".urtheme")
	if err := verifyReleaseDigest(data, rel.Digest, isTheme); err != nil {
		return nil, err
	}
	return data, nil
}

// AvailableUpdates combines enabled cached catalog sources with any packages found in
// bundledDir and resolves the best compatible update for each installed item.
func (s *Service) AvailableUpdates(
	ctx context.Context,
	installed []InstalledSummary,
	core contracts.CoreContracts,
	bundledDir string,
) ([]AvailableUpdate, error) {
	sources, err := s.store.ListSources(ctx)
	if err != nil {
		return nil, err
	}

	named := make([]namedIndex, 0, len(sources)+1)
	for _, src := range sources {
		if !src.Enabled || len(bytes.TrimSpace(src.CachedIndex)) == 0 {
			continue
		}
		var idx Index
		if err := json.Unmarshal(src.CachedIndex, &idx); err != nil {
			continue
		}
		if !s.cachedIndexUsable(src, &idx) {
			continue
		}
		named = append(named, namedIndex{
			sourceName: src.Name,
			index:      &idx,
		})
	}

	if strings.TrimSpace(bundledDir) != "" {
		localIdx, err := ScanLocalBundledDir(bundledDir)
		if err != nil {
			return nil, err
		}
		if len(localIdx.Plugins) > 0 || len(localIdx.Themes) > 0 {
			named = append(named, namedIndex{
				sourceName: "bundled",
				index:      localIdx,
			})
		}
	}

	var updates []AvailableUpdate
	for _, inst := range installed {
		kind := inst.Kind
		if kind == "" {
			kind = KindPlugin
		}
		best, srcName := findBestCompatibleUpdateWithSource(named, kind, inst.ID, inst.Version, inst.Incompatible, core)
		if best == nil {
			continue
		}
		var permDiff *contracts.PermissionDiff
		if inst.Permissions != nil {
			d := contracts.ComputePermissionDiff(*inst.Permissions, best.PermissionSnapshot())
			permDiff = &d
		}
		updates = append(updates, AvailableUpdate{
			ID:             inst.ID,
			Kind:           kind,
			CurrentVersion: inst.Version,
			Release:        *best,
			SourceName:     srcName,
			PermissionDiff: permDiff,
		})
	}
	return updates, nil
}

func (s *Service) fetchBounded(ctx context.Context, targetURL string, maxBytes int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Cache-Control", "no-cache")
	req.Header.Set("Pragma", "no-cache")
	resp, err := s.httpClient.Do(req) // #nosec G704 -- httpClient is SSRF-guarded by default
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("unexpected HTTP status %d", resp.StatusCode)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("response exceeds max allowed size of %d bytes", maxBytes)
	}
	return data, nil
}

func verifyReleaseDigest(data []byte, expected string, isTheme bool) error {
	sum := sha256.Sum256(data)
	rawDigest := "sha256:" + hex.EncodeToString(sum[:])
	if rawDigest == expected {
		return nil
	}
	if isTheme {
		if tpkg, err := theme.UnpackThemeArchive(data); err == nil && tpkg.Digest == expected {
			return nil
		}
		if pkg, err := plugin.UnpackArchive(data); err == nil && pkg.Digest == expected {
			return nil
		}
	} else {
		if pkg, err := plugin.UnpackArchive(data); err == nil && pkg.Digest == expected {
			return nil
		}
		if tpkg, err := theme.UnpackThemeArchive(data); err == nil && tpkg.Digest == expected {
			return nil
		}
	}
	return fmt.Errorf("%w: expected %s, got %s", ErrDigestMismatch, expected, rawDigest)
}
