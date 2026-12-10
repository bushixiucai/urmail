package theme

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

// Theme service sentinel errors.
var (
	ErrNilStore              = errors.New("theme: nil store")
	ErrThemeNotFound         = errors.New("theme: theme not found")
	ErrPackageNotFound       = errors.New("theme: package version not found")
	ErrThemeIncompatible     = errors.New("theme: incompatible with core contracts")
	ErrBuiltinThemeImmutable = errors.New("theme: built-in theme cannot be deleted")
	ErrInvalidScope          = errors.New("theme: invalid assignment scope")
	ErrDowngradeNotAllowed   = errors.New("theme: target version is older than or equal to installed version")
	// ErrThemeCorrupt means the stored theme row cannot be decoded; the theme is never delivered.
	ErrThemeCorrupt = errors.New("theme: stored theme record is corrupt")
	// ErrPackageVersionConflict means a package with the same theme id and version but a
	// different digest is already stored; published versions are immutable.
	ErrPackageVersionConflict = errors.New("theme: version already published with a different digest; bump the version")
)

// CorruptThemeError reports a stored theme row whose JSON columns cannot be decoded.
// Record carries the identifying columns so callers can still disable the row.
type CorruptThemeError struct {
	ThemeID string
	Record  ThemeRecord
	Err     error
}

func (e *CorruptThemeError) Error() string {
	if e == nil {
		return ErrThemeCorrupt.Error()
	}
	return fmt.Sprintf("%s: theme %q: %v", ErrThemeCorrupt, e.ThemeID, e.Err)
}

func (e *CorruptThemeError) Unwrap() []error {
	if e == nil {
		return nil
	}
	return []error{ErrThemeCorrupt, e.Err}
}

// AsRecord returns a placeholder ThemeRecord flagged disabled_corrupt.
func (e *CorruptThemeError) AsRecord() ThemeRecord {
	rec := e.Record
	rec.ID = e.ThemeID
	rec.Status = StatusDisabledCorrupt
	rec.ESMAuthorized = false
	rec.ESMRenderMode = "none"
	if e.Err != nil {
		rec.CorruptReason = e.Err.Error()
	}
	return rec
}

// CorruptThemeMarker is an optional Store extension that persists the
// disabled_corrupt status without decoding the row's JSON columns.
type CorruptThemeMarker interface {
	MarkThemeCorrupt(ctx context.Context, themeID, reason string) error
}

// ThemeCompatibilityError is returned when a theme package or assignment is
// incompatible with core platform contracts.
type ThemeCompatibilityError struct { //nolint:revive // public API type name specified by theme contract
	ThemeID string                        `json:"theme_id"`
	Report  contracts.CompatibilityReport `json:"report"`
}

func (e *ThemeCompatibilityError) Error() string {
	if e == nil {
		return ErrThemeIncompatible.Error()
	}
	return fmt.Sprintf("%s: theme %q incompatible with core %s", ErrThemeIncompatible, e.ThemeID, e.Report.CheckedCoreVer)
}

func (e *ThemeCompatibilityError) Unwrap() error {
	return ErrThemeIncompatible
}

// ThemeRecord represents a row in integration.themes.
type ThemeRecord struct { //nolint:revive // public API type name specified by theme contract
	ID                      string                         `json:"id"`
	ActiveVersion           string                         `json:"active_version"`
	Publisher               string                         `json:"publisher,omitempty"`
	Manifest                ThemeManifest                  `json:"manifest"`
	IsBuiltin               bool                           `json:"is_builtin"`
	AutoUpdate              bool                           `json:"auto_update"`
	InstallSource           string                         `json:"install_source,omitempty"`
	Status                  string                         `json:"status"`
	IncompatibleReason      *contracts.CompatibilityReport `json:"incompatible_reason,omitempty"`
	CheckedCoreVersion      string                         `json:"checked_core_version,omitempty"`
	WasActiveBeforeIncompat bool                           `json:"was_active_before_incompat"`
	CorruptReason           string                         `json:"corrupt_reason,omitempty"`
	ConfigEncrypted         string                         `json:"-"`
	DefaultOptions          json.RawMessage                `json:"default_options,omitempty"`
	WarningUntested         bool                           `json:"warning_untested,omitempty"`
	ESMAuthorized           bool                           `json:"esm_authorized"`
	ESMAuthorizedPublisher  string                         `json:"esm_authorized_publisher,omitempty"`
	ESMRenderMode           string                         `json:"esm_render_mode,omitempty"`
	InstalledAt             time.Time                      `json:"installed_at"`
	UpdatedAt               time.Time                      `json:"updated_at"`
}

// ThemePackageRecord represents a row in integration.theme_packages.
type ThemePackageRecord struct { //nolint:revive // public API type name specified by theme contract
	ID                int64         `json:"id"`
	ThemeID           string        `json:"theme_id"`
	Version           string        `json:"version"`
	Digest            string        `json:"digest"`
	PackageBytes      []byte        `json:"-"`
	Signature         string        `json:"signature"`
	SignatureVerified bool          `json:"signature_verified"`
	Publisher         string        `json:"publisher"`
	Manifest          ThemeManifest `json:"manifest"`
	InstalledAt       time.Time     `json:"installed_at"`
	InstallSource     string        `json:"install_source,omitempty"`
}

// InstallPackageOptions controls compatibility and provenance during theme package installation.
type InstallPackageOptions struct {
	AllowUnsigned   bool
	InstallSource   string
	RejectDowngrade bool
}

// ThemeAssignmentRecord represents a row in integration.theme_assignments.
type ThemeAssignmentRecord struct { //nolint:revive // public API type name specified by theme contract
	Scope    string `json:"scope"`
	DomainID *int64 `json:"domain_id,omitempty"`
	ThemeID  string `json:"theme_id"`
}

// ResolvedTheme represents the effective theme resolved for a domain or platform,
// including design tokens, config, fallback indicator, and strict CSP header.
type ResolvedTheme struct {
	ID              string          `json:"id"`
	Version         string          `json:"version"`
	Tokens          json.RawMessage `json:"tokens,omitempty"`
	Stylesheets     []string        `json:"stylesheets,omitempty"`
	Config          json.RawMessage `json:"config,omitempty"`
	DefaultOptions  json.RawMessage `json:"default_options,omitempty"`
	Fallback        bool            `json:"fallback"`
	CSPHeader       string          `json:"csp_header"`
	WarningUntested bool            `json:"warning_untested,omitempty"`
}

// TrustedPublisherRecord represents a row in integration.plugin_trusted_publishers.
type TrustedPublisherRecord struct {
	Publisher    string     `json:"publisher"`
	PublicKeyB64 string     `json:"public_key_b64"`
	Builtin      bool       `json:"builtin"`
	AddedBy      *int64     `json:"added_by,omitempty"`
	AddedAt      time.Time  `json:"added_at"`
	RevokedAt    *time.Time `json:"revoked_at,omitempty"`
}

// CompatReconcileHooks provides optional callbacks for alerting and audit logging
// during theme boot compatibility reconciliation.
type CompatReconcileHooks interface {
	UpsertAlert(ctx context.Context, alertKey, severity, summary string, details any) error
	ResolveAlert(ctx context.Context, alertKey string) error
	WriteAuditLog(ctx context.Context, action, targetID string, details any) error
}

// CompatAutoUpdateHooks is an optional extension of CompatReconcileHooks that
// fetches compatible updates for themes with auto_update enabled during boot reconciliation.
type CompatAutoUpdateHooks interface {
	FindAndFetchCompatibleUpdate(ctx context.Context, t ThemeRecord, core contracts.CoreContracts) (archiveBytes []byte, newVersion string, found bool, err error)
}

// BootReconcileResult summarizes actions taken by ReconcileBootCompatibility / ReconcileThemes.
type BootReconcileResult struct {
	CheckedCount int      `json:"checked_count"`
	DisabledIDs  []string `json:"disabled_ids,omitempty"`
	RestoredIDs  []string `json:"restored_ids,omitempty"`
	AutoUpgraded []string `json:"auto_upgraded,omitempty"`
	// CorruptIDs lists themes whose stored rows could not be decoded and were disabled.
	CorruptIDs []string `json:"corrupt_ids,omitempty"`
	// Errors lists per-theme failures that were tolerated; they never abort start-up.
	Errors []string `json:"errors,omitempty"`
}

// Store abstracts persistence for themes, versioned packages, assignments, and trusted publishers.
type Store interface {
	EnsureBuiltinTheme(ctx context.Context, rec ThemeRecord) error
	SaveThemePackage(ctx context.Context, pkg ThemePackageRecord, checkedCoreVersion string) (ThemePackageRecord, error)
	GetThemePackage(ctx context.Context, themeID, version string) (ThemePackageRecord, error)
	ListThemePackages(ctx context.Context, themeID string) ([]ThemePackageRecord, error)
	GetTheme(ctx context.Context, themeID string) (ThemeRecord, error)
	ListThemes(ctx context.Context) ([]ThemeRecord, error)
	DeleteTheme(ctx context.Context, themeID string) error
	SetThemeCompatState(ctx context.Context, themeID, status string, incompatibleReason *contracts.CompatibilityReport, checkedCoreVersion string, wasActiveBeforeIncompat bool) (ThemeRecord, error)
	SetThemeAutoUpdate(ctx context.Context, themeID string, autoUpdate bool) (ThemeRecord, error)
	AssignTheme(ctx context.Context, scope string, domainID *int64, themeID string) error
	GetThemeAssignment(ctx context.Context, scope string, domainID *int64) (ThemeAssignmentRecord, error)
	ListThemeAssignments(ctx context.Context) ([]ThemeAssignmentRecord, error)
	GetTrustedPublisher(ctx context.Context, publisher string) (TrustedPublisherRecord, error)
}

// PreservedDeleteStore is an optional Store extension supporting purge_data on theme deletion.
type PreservedDeleteStore interface {
	DeleteThemeWithOptions(ctx context.Context, themeID string, purgeData bool) error
}

// RollbackStore is an optional Store extension supporting theme version rollback.
type RollbackStore interface {
	RollbackTheme(ctx context.Context, themeID, targetVersion string) (ThemeRecord, error)
}

// Service manages theme package installation, compatibility enforcement, assignment, and resolution.
type Service struct {
	store       Store
	coreVersion string
}

// NewService constructs a theme Service.
func NewService(store Store) *Service {
	return &Service{
		store:       store,
		coreVersion: "1.0.0",
	}
}

// SetCoreVersion sets the running urMail core version used for compatibility checks.
func (s *Service) SetCoreVersion(v string) {
	if s == nil {
		return
	}
	s.coreVersion = strings.TrimSpace(v)
}

// CoreContracts returns the core contract registry for the configured core version.
func (s *Service) CoreContracts() contracts.CoreContracts {
	ver := ""
	if s != nil {
		ver = s.coreVersion
	}
	return contracts.CurrentCoreContracts(contracts.NormalizeCoreVersion(ver))
}

// BuiltinDefaultManifest returns the built-in manifest for builtin-default.
func BuiltinDefaultManifest() ThemeManifest {
	return ThemeManifest{
		SchemaVersion: SupportedSchemaVersion,
		Kind:          "theme",
		ID:            BuiltinDefaultID,
		Name:          "Default",
		Version:       "1.0.0",
		Publisher:     OfficialPublisher,
		Description:   "Built-in urMail default webmail theme",
		License:       "AGPL-3.0",
		Compatibility: &ThemeCompatibilityManifest{
			CoreSDK:       "^2.0.0",
			UrmailVersion: "*",
		},
		Regions: []ThemeRegionManifest{
			{ID: "workspace.shell.nav"},
			{ID: "workspace.home.widgets"},
			{ID: "workspace.mail.reading.sidebar"},
			{ID: "workspace.mail.message.banner"},
			{ID: "workspace.mail.compose.toolbar"},
			{ID: "workspace.settings.nav"},
		},
		DefaultOptions: map[string]any{
			"style_variation": "warm-paper",
		},
		StyleVariations: []ThemeStyleVariation{
			{
				ID:          "warm-paper",
				Name:        "Warm Paper",
				NameI18n:    map[string]string{"zh-CN": "暖纸墨韵", "en": "Warm Paper"},
				Description: "Classic warm vellum paper with crisp ink contrast",
				Tokens: ThemeTokens{
					Light: map[string]string{
						"--um-ground":        "#faf9f5",
						"--um-surface":       "#ffffff",
						"--um-surface-muted": "#f6f4ee",
						"--um-border":        "#ebe8e0",
						"--um-ink":           "#18181b",
						"--um-ink-secondary": "#52525b",
						"--brand-primary":    "#2563eb",
					},
					Dark: map[string]string{
						"--um-ground":        "#141413",
						"--um-surface":       "#1c1c1a",
						"--um-surface-muted": "#252420",
						"--um-border":        "#2e2d28",
						"--um-ink":           "#f4f4f5",
						"--um-ink-secondary": "#a1a1aa",
						"--brand-primary":    "#60a5fa",
					},
				},
				Swatches: []string{"#faf9f5", "#18181b", "#2563eb"},
			},
			{
				ID:          "inkstone",
				Name:        "Inkstone",
				NameI18n:    map[string]string{"zh-CN": "砚台玄青", "en": "Inkstone"},
				Description: "Cool graphite neutrals paired with indigo accent",
				Tokens: ThemeTokens{
					Light: map[string]string{
						"--um-ground":        "#f5f6f8",
						"--um-surface":       "#ffffff",
						"--um-surface-muted": "#eceef2",
						"--um-border":        "#dfe3ea",
						"--um-ink":           "#111827",
						"--um-ink-secondary": "#4b5563",
						"--brand-primary":    "#4f46e5",
					},
					Dark: map[string]string{
						"--um-ground":        "#0f1117",
						"--um-surface":       "#161922",
						"--um-surface-muted": "#1e222e",
						"--um-border":        "#2a2f3d",
						"--um-ink":           "#f3f4f6",
						"--um-ink-secondary": "#9ca3af",
						"--brand-primary":    "#818cf8",
					},
				},
				Swatches: []string{"#f5f6f8", "#111827", "#4f46e5"},
			},
			{
				ID:          "mist-blue",
				Name:        "Mist Blue",
				NameI18n:    map[string]string{"zh-CN": "雾蓝晴岚", "en": "Mist Blue"},
				Description: "Soft slate-blue atmosphere for calm focus",
				Tokens: ThemeTokens{
					Light: map[string]string{
						"--um-ground":        "#f3f7fa",
						"--um-surface":       "#ffffff",
						"--um-surface-muted": "#e8f0f6",
						"--um-border":        "#d6e3ee",
						"--um-ink":           "#0f172a",
						"--um-ink-secondary": "#475569",
						"--brand-primary":    "#0284c7",
					},
					Dark: map[string]string{
						"--um-ground":        "#0b1219",
						"--um-surface":       "#111b26",
						"--um-surface-muted": "#182534",
						"--um-border":        "#233548",
						"--um-ink":           "#f1f5f9",
						"--um-ink-secondary": "#94a3b8",
						"--brand-primary":    "#38bdf8",
					},
				},
				Swatches: []string{"#f3f7fa", "#0f172a", "#0284c7"},
			},
		},
	}
}

type staleBuiltinDeleter interface {
	DeleteStaleBuiltinTheme(ctx context.Context, themeID string) error
}

// EnsureBuiltinThemes ensures all registered built-in theme records exist in storage
// and prunes any stale built-in theme records no longer in builtinThemeRegistry.
func (s *Service) EnsureBuiltinThemes(ctx context.Context) error {
	if s == nil || s.store == nil {
		return ErrNilStore
	}
	for _, b := range BuiltinThemes() {
		if err := s.store.EnsureBuiltinTheme(ctx, ThemeRecord{
			ID:            b.ID,
			ActiveVersion: b.Manifest.Version,
			Publisher:     b.Manifest.Publisher,
			Manifest:      b.Manifest,
			IsBuiltin:     true,
			AutoUpdate:    false,
			Status:        StatusRunning,
		}); err != nil {
			return err
		}
	}

	deleter, ok := s.store.(staleBuiltinDeleter)
	if !ok {
		return nil
	}
	themes, err := s.store.ListThemes(ctx)
	if err != nil {
		return err
	}
	staleSet := make(map[string]bool)
	var staleIDs []string
	fallbackID := BuiltinDefaultID
	for _, rec := range themes {
		if rec.IsBuiltin && !IsBuiltinThemeID(rec.ID) {
			staleSet[rec.ID] = true
			staleIDs = append(staleIDs, rec.ID)
		}
	}
	if len(staleIDs) == 0 {
		return nil
	}

	assignments, err := s.store.ListThemeAssignments(ctx)
	if err != nil {
		return err
	}
	for _, a := range assignments {
		if staleSet[a.ThemeID] {
			if err := s.store.AssignTheme(ctx, a.Scope, a.DomainID, fallbackID); err != nil {
				return err
			}
		}
	}
	for _, staleID := range staleIDs {
		if err := deleter.DeleteStaleBuiltinTheme(ctx, staleID); err != nil {
			return err
		}
	}
	return nil
}

// EnsureBuiltinDefault ensures the built-in theme records exist in storage.
func (s *Service) EnsureBuiltinDefault(ctx context.Context) error {
	return s.EnsureBuiltinThemes(ctx)
}

// InspectResult holds the pre-install inspection summary of a .urtheme archive.
type InspectResult struct {
	Manifest         ThemeManifest                 `json:"manifest"`
	Digest           string                        `json:"digest"`
	SignatureValid   bool                          `json:"signature_valid"`
	PublisherTrusted bool                          `json:"publisher_trusted"`
	Compatibility    contracts.CompatibilityReport `json:"compatibility"`
	ExistingVersion  string                        `json:"existing_version"`
	Error            string                        `json:"error,omitempty"`
}

// InspectPackage unpacks a .urtheme archive and verifies its signature, publisher trust,
// and core compatibility without persisting or installing it.
func (s *Service) InspectPackage(ctx context.Context, archiveBytes []byte) (InspectResult, error) {
	if s == nil || s.store == nil {
		return InspectResult{}, ErrNilStore
	}
	pkg, err := UnpackThemeArchive(archiveBytes)
	if err != nil {
		return InspectResult{}, err
	}
	report := evaluateThemeCompat(s.CoreContracts(), pkg.Manifest)
	res := InspectResult{
		Manifest:      pkg.Manifest,
		Digest:        pkg.Digest,
		Compatibility: report,
	}

	publisher := strings.TrimSpace(pkg.Manifest.Publisher)
	switch {
	case strings.TrimSpace(pkg.Signature) == "":
		res.Error = ErrPackageUnsigned.Error()
	case publisher == "":
		res.Error = ErrUntrustedPublisher.Error()
	default:
		pubKeyB64, err := s.resolvePublisherKey(ctx, publisher)
		if err != nil {
			res.Error = err.Error()
		} else {
			res.PublisherTrusted = true
			if err := VerifyThemeSignature(pkg, pubKeyB64); err != nil {
				res.Error = err.Error()
			} else {
				res.SignatureValid = true
			}
		}
	}

	if prev, err := s.store.GetTheme(ctx, pkg.Manifest.ID); err == nil {
		res.ExistingVersion = strings.TrimSpace(prev.ActiveVersion)
	}
	return res, nil
}

// InstallPackage unpacks a .urtheme archive, verifies its Ed25519 signature
// (unless allowUnsigned is true), evaluates Check 1 compatibility against core
// contracts, and persists the theme and versioned package.
func (s *Service) InstallPackage(ctx context.Context, archiveBytes []byte, allowUnsigned bool) (ThemePackageRecord, error) {
	return s.InstallPackageWithOptions(ctx, archiveBytes, InstallPackageOptions{
		AllowUnsigned: allowUnsigned,
	})
}

// InstallPackageWithOptions unpacks a .urtheme archive, verifies its Ed25519 signature,
// evaluates Check 1 compatibility against core contracts, and persists the theme and versioned package.
func (s *Service) InstallPackageWithOptions(ctx context.Context, archiveBytes []byte, opts InstallPackageOptions) (ThemePackageRecord, error) {
	if s == nil || s.store == nil {
		return ThemePackageRecord{}, ErrNilStore
	}
	return s.installPackageWithCore(ctx, archiveBytes, opts, s.CoreContracts())
}

func (s *Service) installPackageWithCore(ctx context.Context, archiveBytes []byte, opts InstallPackageOptions, core contracts.CoreContracts) (ThemePackageRecord, error) {
	pkg, err := UnpackThemeArchive(archiveBytes)
	if err != nil {
		return ThemePackageRecord{}, err
	}

	publisher := strings.TrimSpace(pkg.Manifest.Publisher)
	sigVerified := false
	if opts.AllowUnsigned {
		pkg.Signature = ""
	} else {
		if strings.TrimSpace(pkg.Signature) == "" {
			return ThemePackageRecord{}, ErrPackageUnsigned
		}
		if publisher == "" {
			return ThemePackageRecord{}, ErrUntrustedPublisher
		}
		pubKeyB64, err := s.resolvePublisherKey(ctx, publisher)
		if err != nil {
			return ThemePackageRecord{}, err
		}
		if err := VerifyThemeSignature(pkg, pubKeyB64); err != nil {
			return ThemePackageRecord{}, err
		}
		sigVerified = true
	}

	report := evaluateThemeCompat(core, pkg.Manifest)
	if !report.Compatible {
		return ThemePackageRecord{}, &ThemeCompatibilityError{
			ThemeID: pkg.Manifest.ID,
			Report:  report,
		}
	}

	if opts.RejectDowngrade {
		prev, prevErr := s.store.GetTheme(ctx, pkg.Manifest.ID)
		if prevErr != nil && !errors.Is(prevErr, ErrThemeNotFound) {
			return ThemePackageRecord{}, prevErr
		}
		if prevErr == nil && strings.TrimSpace(prev.ActiveVersion) != "" {
			incomingSV, errIn := contracts.ParseSemVer(pkg.Manifest.Version)
			existingSV, errEx := contracts.ParseSemVer(prev.ActiveVersion)
			if errIn == nil && errEx == nil && contracts.CompareSemVer(incomingSV, existingSV) <= 0 {
				return ThemePackageRecord{}, ErrDowngradeNotAllowed
			}
		}
	}

	// Published (theme, version) pairs are immutable: the same version with a
	// different digest is refused, the same digest is an idempotent re-install.
	if existing, getErr := s.store.GetThemePackage(ctx, pkg.Manifest.ID, pkg.Manifest.Version); getErr == nil {
		if existing.Digest != pkg.Digest {
			return ThemePackageRecord{}, fmt.Errorf("%w: %s@%s", ErrPackageVersionConflict, pkg.Manifest.ID, pkg.Manifest.Version)
		}
	} else if !errors.Is(getErr, ErrPackageNotFound) {
		return ThemePackageRecord{}, getErr
	}

	return s.store.SaveThemePackage(ctx, ThemePackageRecord{
		ThemeID:           pkg.Manifest.ID,
		Version:           pkg.Manifest.Version,
		Digest:            pkg.Digest,
		PackageBytes:      archiveBytes,
		Signature:         pkg.Signature,
		SignatureVerified: sigVerified,
		Publisher:         publisher,
		Manifest:          pkg.Manifest,
		InstalledAt:       time.Now().UTC(),
		InstallSource:     opts.InstallSource,
	}, core.UrmailVersion)
}

func (s *Service) resolvePublisherKey(ctx context.Context, publisher string) (string, error) {
	tp, err := s.store.GetTrustedPublisher(ctx, publisher)
	if err == nil {
		if tp.RevokedAt != nil {
			return "", ErrUntrustedPublisher
		}
		return tp.PublicKeyB64, nil
	}
	if !errors.Is(err, ErrUntrustedPublisher) {
		return "", err
	}
	if publisher == OfficialPublisher {
		return OfficialPublicKeyB64, nil
	}
	return "", ErrUntrustedPublisher
}

// NormalizeThemeID trims surrounding whitespace from an inbound theme ID.
func NormalizeThemeID(id string) string {
	return strings.TrimSpace(id)
}

func normalizeBuiltinThemeID(id string) string { return NormalizeThemeID(id) }

// GetTheme returns a theme record by ID.
func (s *Service) GetTheme(ctx context.Context, themeID string) (ThemeRecord, error) {
	if s == nil || s.store == nil {
		return ThemeRecord{}, ErrNilStore
	}
	rec, err := s.store.GetTheme(ctx, normalizeBuiltinThemeID(themeID))
	if err != nil {
		return ThemeRecord{}, err
	}
	s.annotateWarningUntested(&rec)
	return rec, nil
}

// ListThemes returns all installed themes.
func (s *Service) ListThemes(ctx context.Context) ([]ThemeRecord, error) {
	if s == nil || s.store == nil {
		return nil, ErrNilStore
	}
	recs, err := s.store.ListThemes(ctx)
	if err != nil {
		return nil, err
	}
	for i := range recs {
		s.annotateWarningUntested(&recs[i])
	}
	return recs, nil
}

// DeleteTheme removes a non-builtin theme while preserving its platform options for reinstall.
func (s *Service) DeleteTheme(ctx context.Context, themeID string) error {
	return s.DeleteThemeWithOptions(ctx, themeID, false)
}

// DeleteThemeWithOptions removes a non-builtin theme, optionally purging preserved options.
func (s *Service) DeleteThemeWithOptions(ctx context.Context, themeID string, purgeData bool) error {
	if s == nil || s.store == nil {
		return ErrNilStore
	}
	if IsBuiltinThemeID(themeID) {
		return ErrBuiltinThemeImmutable
	}
	if ps, ok := s.store.(PreservedDeleteStore); ok {
		return ps.DeleteThemeWithOptions(ctx, themeID, purgeData)
	}
	return s.store.DeleteTheme(ctx, themeID)
}

// ListThemePackages returns all stored .urtheme versions for themeID, newest first.
func (s *Service) ListThemePackages(ctx context.Context, themeID string) ([]ThemePackageRecord, error) {
	if s == nil || s.store == nil {
		return nil, ErrNilStore
	}
	if strings.TrimSpace(themeID) == "" {
		return nil, fmt.Errorf("%w: empty theme id", ErrInvalidManifest)
	}
	return s.store.ListThemePackages(ctx, themeID)
}

// RollbackTheme switches a theme's active version back to targetVersion from stored packages.
func (s *Service) RollbackTheme(ctx context.Context, themeID, targetVersion string) (ThemeRecord, error) {
	if s == nil || s.store == nil {
		return ThemeRecord{}, ErrNilStore
	}
	themeID = strings.TrimSpace(themeID)
	targetVersion = strings.TrimSpace(targetVersion)
	if themeID == "" || targetVersion == "" {
		return ThemeRecord{}, fmt.Errorf("%w: theme id and version are required", ErrInvalidManifest)
	}
	if IsBuiltinThemeID(themeID) {
		return ThemeRecord{}, ErrBuiltinThemeImmutable
	}
	if pkg, pkgErr := s.store.GetThemePackage(ctx, themeID, targetVersion); pkgErr == nil {
		report := evaluateThemeCompat(s.CoreContracts(), pkg.Manifest)
		if !report.Compatible {
			return ThemeRecord{}, &ThemeCompatibilityError{
				ThemeID: themeID,
				Report:  report,
			}
		}
	} else if !errors.Is(pkgErr, ErrPackageNotFound) {
		return ThemeRecord{}, pkgErr
	}
	rs, ok := s.store.(RollbackStore)
	if !ok {
		return ThemeRecord{}, fmt.Errorf("theme: rollback is not supported by store")
	}
	rec, err := rs.RollbackTheme(ctx, themeID, targetVersion)
	if err != nil {
		return ThemeRecord{}, err
	}
	s.annotateWarningUntested(&rec)
	return rec, nil
}

// SetThemeAutoUpdate updates a theme's auto_update preference.
func (s *Service) SetThemeAutoUpdate(ctx context.Context, themeID string, autoUpdate bool) (ThemeRecord, error) {
	if s == nil || s.store == nil {
		return ThemeRecord{}, ErrNilStore
	}
	if strings.TrimSpace(themeID) == "" {
		return ThemeRecord{}, fmt.Errorf("%w: empty theme id", ErrInvalidManifest)
	}
	rec, err := s.store.SetThemeAutoUpdate(ctx, themeID, autoUpdate)
	if err != nil {
		return ThemeRecord{}, err
	}
	s.annotateWarningUntested(&rec)
	return rec, nil
}

// AssignTheme validates that themeID exists and is compatible, then assigns it
// to either ScopePlatform (domainID == nil) or ScopeDomain (domainID > 0).
func (s *Service) AssignTheme(ctx context.Context, scope string, domainID *int64, themeID string) error {
	if s == nil || s.store == nil {
		return ErrNilStore
	}
	switch scope {
	case ScopePlatform:
		if domainID != nil {
			return fmt.Errorf("%w: platform assignment must not specify domain_id", ErrInvalidScope)
		}
	case ScopeDomain:
		if domainID == nil || *domainID <= 0 {
			return fmt.Errorf("%w: domain assignment requires positive domain_id", ErrInvalidScope)
		}
	default:
		return fmt.Errorf("%w: %q", ErrInvalidScope, scope)
	}

	if IsBuiltinThemeID(themeID) {
		if err := s.EnsureBuiltinThemes(ctx); err != nil {
			return err
		}
		return s.store.AssignTheme(ctx, scope, domainID, normalizeBuiltinThemeID(themeID))
	}

	rec, err := s.store.GetTheme(ctx, themeID)
	if err != nil {
		return err
	}
	core := s.CoreContracts()
	if rec.Status == StatusDisabledCorrupt {
		return fmt.Errorf("%w: theme %q", ErrThemeCorrupt, themeID)
	}
	if rec.Status == StatusDisabledIncompatible {
		if rec.IncompatibleReason != nil {
			return &ThemeCompatibilityError{ThemeID: themeID, Report: *rec.IncompatibleReason}
		}
		return &ThemeCompatibilityError{
			ThemeID: themeID,
			Report:  evaluateThemeCompat(core, rec.Manifest),
		}
	}
	if !rec.IsBuiltin {
		report := evaluateThemeCompat(core, rec.Manifest)
		if !report.Compatible {
			return &ThemeCompatibilityError{
				ThemeID: themeID,
				Report:  report,
			}
		}
	}
	return s.store.AssignTheme(ctx, scope, domainID, themeID)
}

// ResolveThemeForDomain resolves the effective theme in precedence order:
// domain assignment -> platform assignment -> builtin-default fallback.
// If forceFallback is true or the assigned theme is disabled_incompatible,
// it falls back to builtin-default with Fallback=true.
func (s *Service) ResolveThemeForDomain(ctx context.Context, domainID int64, forceFallback bool) (ResolvedTheme, error) {
	if s == nil || s.store == nil {
		return ResolvedTheme{}, ErrNilStore
	}
	if forceFallback {
		return s.resolveBuiltinFallback(ctx, true)
	}

	core := s.CoreContracts()
	if domainID > 0 {
		assign, err := s.store.GetThemeAssignment(ctx, ScopeDomain, &domainID)
		if err == nil {
			rec, themeErr := s.store.GetTheme(ctx, assign.ThemeID)
			if themeErr == nil {
				if !themeDeliverable(core, rec) {
					return s.resolveBuiltinFallback(ctx, true)
				}
				return s.buildResolvedTheme(ctx, rec, false), nil
			}
			if !errors.Is(themeErr, ErrThemeNotFound) && !errors.Is(themeErr, ErrThemeCorrupt) {
				return ResolvedTheme{}, themeErr
			}
			return s.resolveBuiltinFallback(ctx, true)
		}
		if !errors.Is(err, ErrThemeNotFound) {
			return ResolvedTheme{}, err
		}
	}

	assign, err := s.store.GetThemeAssignment(ctx, ScopePlatform, nil)
	if err == nil {
		rec, themeErr := s.store.GetTheme(ctx, assign.ThemeID)
		if themeErr == nil {
			if !themeDeliverable(core, rec) {
				return s.resolveBuiltinFallback(ctx, true)
			}
			return s.buildResolvedTheme(ctx, rec, false), nil
		}
		if !errors.Is(themeErr, ErrThemeNotFound) && !errors.Is(themeErr, ErrThemeCorrupt) {
			return ResolvedTheme{}, themeErr
		}
		return s.resolveBuiltinFallback(ctx, true)
	}
	if !errors.Is(err, ErrThemeNotFound) {
		return ResolvedTheme{}, err
	}

	return s.resolveBuiltinFallback(ctx, true)
}

// themeDeliverable reports whether a stored theme may be delivered to clients:
// it must be neither disabled (incompatible/corrupt) nor incompatible with the
// running core contracts. Built-in themes are always deliverable.
func themeDeliverable(core contracts.CoreContracts, rec ThemeRecord) bool {
	if rec.IsBuiltin || IsBuiltinThemeID(rec.ID) {
		return true
	}
	if rec.Status == StatusDisabledIncompatible || rec.Status == StatusDisabledCorrupt {
		return false
	}
	return evaluateThemeCompat(core, rec.Manifest).Compatible
}

// ThemeDeliverable is the exported form of themeDeliverable for handlers that
// serve theme resources outside ResolveThemeForDomain.
func (s *Service) ThemeDeliverable(rec ThemeRecord) bool {
	if s == nil {
		return false
	}
	return themeDeliverable(s.CoreContracts(), rec)
}

func (s *Service) resolveBuiltinFallback(ctx context.Context, fallback bool) (ResolvedTheme, error) {
	rec, err := s.store.GetTheme(ctx, BuiltinDefaultID)
	if err == nil {
		return s.buildResolvedTheme(ctx, rec, fallback), nil
	}
	manifest := BuiltinDefaultManifest()
	return ResolvedTheme{
		ID:        BuiltinDefaultID,
		Version:   manifest.Version,
		Tokens:    NormalizeThemeTokensJSON(nil),
		Config:    json.RawMessage(`{}`),
		Fallback:  fallback,
		CSPHeader: BuildThemeCSP(manifest),
	}, nil
}

func (s *Service) buildResolvedTheme(ctx context.Context, rec ThemeRecord, fallback bool) ResolvedTheme {
	version := rec.ActiveVersion
	if version == "" {
		version = rec.Manifest.Version
	}
	if version == "" {
		version = "1.0.0"
	}

	var (
		tokens         json.RawMessage
		stylesheets    []string
		defaultOptions json.RawMessage
	)
	if b, ok := GetBuiltinTheme(rec.ID); ok {
		tokens = NormalizeThemeTokensJSON(b.TokensJSON)
		if len(b.DefaultOptions) > 0 {
			defaultOptions = slices.Clone(b.DefaultOptions)
		}
	} else if rec.IsBuiltin {
		tokens = NormalizeThemeTokensJSON(nil)
	} else {
		tokens = NormalizeThemeTokensJSON(nil)
		if rec.ActiveVersion != "" {
			if rawTokens, tokErr := s.LoadThemeTokensJSON(ctx, rec.ID, rec.ActiveVersion); tokErr == nil && len(bytes.TrimSpace(rawTokens)) > 0 {
				tokens = NormalizeThemeTokensJSON(rawTokens)
			}
			if sheets, ssErr := s.ListThemeStylesheets(ctx, rec.ID, rec.ActiveVersion); ssErr == nil && len(sheets) > 0 {
				stylesheets = sheets
			}
		}
	}
	if len(defaultOptions) == 0 && len(rec.Manifest.DefaultOptions) > 0 {
		if raw, err := json.Marshal(rec.Manifest.DefaultOptions); err == nil {
			defaultOptions = raw
		}
	}

	cfg := json.RawMessage(`{}`)
	if trimmed := bytes.TrimSpace([]byte(rec.ConfigEncrypted)); len(trimmed) > 0 {
		var obj map[string]any
		if json.Unmarshal(trimmed, &obj) == nil && obj != nil {
			cfg = trimmed
		}
	}

	warningUntested := false
	if rec.Manifest.Compatibility != nil {
		warningUntested = evaluateThemeCompat(s.CoreContracts(), rec.Manifest).WarningUntested
	}

	return ResolvedTheme{
		ID:              rec.ID,
		Version:         version,
		Tokens:          tokens,
		Stylesheets:     stylesheets,
		Config:          cfg,
		DefaultOptions:  defaultOptions,
		Fallback:        fallback,
		CSPHeader:       BuildThemeCSP(rec.Manifest),
		WarningUntested: warningUntested,
	}
}

// ReconcileBootCompatibility implements Check 2 for themes without external hooks.
func (s *Service) ReconcileBootCompatibility(ctx context.Context, core contracts.CoreContracts) (BootReconcileResult, error) {
	return s.ReconcileThemes(ctx, core, nil)
}

// ReconcileThemes implements Check 2 for themes with optional alert/audit/auto-update hooks:
//   - Evaluates active/assigned themes against core; if auto_update is enabled and a
//     compatible update without permission/capability expansion is available, upgrades in place.
//   - Otherwise incompatible active/assigned themes are marked status='disabled_incompatible',
//     was_active_before_incompat=true, and incompatible_reason=<json>, while assignments
//     fall back to builtin-default, emitting an operational alert and audit log.
//   - Rows whose stored JSON cannot be decoded are marked 'disabled_corrupt', their
//     assignments fall back to builtin-default, and an alert plus audit entry is emitted.
//   - On core downgrade/rollback, themes with status='disabled_incompatible' and
//     was_active_before_incompat=true that become compatible again are restored
//     to status='running' with was_active_before_incompat=false.
//
// A bad theme must never keep core from starting: failures are tolerated per
// theme and reported in BootReconcileResult.Errors; the returned error is only
// non-nil for a nil store.
func (s *Service) ReconcileThemes(ctx context.Context, core contracts.CoreContracts, hooks CompatReconcileHooks) (BootReconcileResult, error) {
	if s == nil || s.store == nil {
		return BootReconcileResult{}, ErrNilStore
	}
	var res BootReconcileResult
	noteErr := func(themeID string, err error) {
		if err == nil {
			return
		}
		msg := fmt.Sprintf("theme %q: %v", themeID, err)
		res.Errors = append(res.Errors, msg)
		slog.Default().Error("theme reconcile: tolerated error", "theme_id", themeID, "error", err)
	}

	if err := s.EnsureBuiltinThemes(ctx); err != nil {
		noteErr("(builtin)", err)
	}

	themes, err := s.store.ListThemes(ctx)
	if err != nil {
		noteErr("(list)", err)
		return res, nil
	}
	assignments, err := s.store.ListThemeAssignments(ctx)
	if err != nil {
		noteErr("(assignments)", err)
		return res, nil
	}

	assignmentsByTheme := make(map[string][]ThemeAssignmentRecord)
	for _, a := range assignments {
		assignmentsByTheme[a.ThemeID] = append(assignmentsByTheme[a.ThemeID], a)
	}

	for _, t := range themes {
		if t.IsBuiltin || IsBuiltinThemeID(t.ID) {
			continue
		}
		res.CheckedCount++
		func() {
			defer func() {
				if r := recover(); r != nil {
					noteErr(t.ID, fmt.Errorf("panic during reconcile: %v", r))
				}
			}()
			if err := s.reconcileOneTheme(ctx, core, hooks, t, assignmentsByTheme[t.ID], &res); err != nil {
				noteErr(t.ID, err)
			}
		}()
	}

	slices.Sort(res.DisabledIDs)
	slices.Sort(res.RestoredIDs)
	slices.Sort(res.AutoUpgraded)
	slices.Sort(res.CorruptIDs)
	return res, nil
}

func (s *Service) reconcileOneTheme(
	ctx context.Context,
	core contracts.CoreContracts,
	hooks CompatReconcileHooks,
	t ThemeRecord,
	assignedList []ThemeAssignmentRecord,
	res *BootReconcileResult,
) error {
	if t.Status == StatusDisabledCorrupt {
		return s.disableCorruptTheme(ctx, hooks, t, assignedList, res)
	}

	isActiveOrAssigned := t.Status == StatusRunning || len(assignedList) > 0
	report := evaluateThemeCompat(core, t.Manifest)

	if isActiveOrAssigned && !report.Compatible {
		if t.AutoUpdate && hooks != nil {
			if auHooks, ok := hooks.(CompatAutoUpdateHooks); ok {
				archiveBytes, newVersion, found, fetchErr := auHooks.FindAndFetchCompatibleUpdate(ctx, t, core)
				if fetchErr == nil && found && len(archiveBytes) > 0 {
					if unpacked, unpackErr := UnpackThemeArchive(archiveBytes); unpackErr == nil &&
						!themeHasCapabilityOrPermissionExpansion(t.Manifest, unpacked.Manifest) {
						if _, instErr := s.installPackageWithCore(ctx, archiveBytes, InstallPackageOptions{
							AllowUnsigned:   false,
							InstallSource:   "catalog",
							RejectDowngrade: true,
						}, core); instErr == nil {
							if _, stateErr := s.store.SetThemeCompatState(
								ctx, t.ID, StatusRunning, nil, core.UrmailVersion, false,
							); stateErr == nil {
								res.AutoUpgraded = append(res.AutoUpgraded, t.ID)
								_ = hooks.ResolveAlert(ctx, "theme_incompatible:"+t.ID)
								_ = hooks.WriteAuditLog(ctx, "theme.auto_upgraded", t.ID, map[string]any{
									"from_version": t.ActiveVersion,
									"to_version":   newVersion,
									"core_version": core.UrmailVersion,
								})
								return nil
							}
						}
					}
				}
			}
		}

		repCopy := report
		if _, err := s.store.SetThemeCompatState(
			ctx,
			t.ID,
			StatusDisabledIncompatible,
			&repCopy,
			core.UrmailVersion,
			true,
		); err != nil {
			return err
		}
		var firstErr error
		for _, a := range assignedList {
			if err := s.store.AssignTheme(ctx, a.Scope, a.DomainID, BuiltinDefaultID); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		res.DisabledIDs = append(res.DisabledIDs, t.ID)
		if hooks != nil {
			_ = hooks.UpsertAlert(ctx, "theme_incompatible:"+t.ID, "warning",
				fmt.Sprintf("Theme %s (%s) disabled: incompatible with core %s", t.ID, t.ActiveVersion, core.UrmailVersion),
				report,
			)
			_ = hooks.WriteAuditLog(ctx, "theme.auto_disabled_incompatible", t.ID, map[string]any{
				"version":          t.ActiveVersion,
				"core_version":     core.UrmailVersion,
				"failed_contracts": report.FailedContracts,
			})
		}
		return firstErr
	}

	if t.Status == StatusDisabledIncompatible && t.WasActiveBeforeIncompat && report.Compatible {
		if _, err := s.store.SetThemeCompatState(
			ctx,
			t.ID,
			StatusRunning,
			nil,
			core.UrmailVersion,
			false,
		); err != nil {
			return err
		}
		res.RestoredIDs = append(res.RestoredIDs, t.ID)
		if hooks != nil {
			_ = hooks.ResolveAlert(ctx, "theme_incompatible:"+t.ID)
			_ = hooks.WriteAuditLog(ctx, "theme.auto_restored_compatible", t.ID, map[string]any{
				"version":      t.ActiveVersion,
				"core_version": core.UrmailVersion,
			})
		}
		return nil
	}

	if !report.Compatible && t.Status == StatusStopped {
		repCopy := report
		if _, err := s.store.SetThemeCompatState(
			ctx,
			t.ID,
			StatusDisabledIncompatible,
			&repCopy,
			core.UrmailVersion,
			false,
		); err != nil {
			return err
		}
	}
	return nil
}

// disableCorruptTheme persists the disabled_corrupt marker, moves assignments
// back to builtin-default, and raises an alert plus audit entry.
func (s *Service) disableCorruptTheme(
	ctx context.Context,
	hooks CompatReconcileHooks,
	t ThemeRecord,
	assignedList []ThemeAssignmentRecord,
	res *BootReconcileResult,
) error {
	reason := strings.TrimSpace(t.CorruptReason)
	if reason == "" {
		reason = "stored theme record is corrupt"
	}
	var firstErr error
	if marker, ok := s.store.(CorruptThemeMarker); ok {
		if err := marker.MarkThemeCorrupt(ctx, t.ID, reason); err != nil {
			firstErr = err
		}
	}
	for _, a := range assignedList {
		if err := s.store.AssignTheme(ctx, a.Scope, a.DomainID, BuiltinDefaultID); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	res.CorruptIDs = append(res.CorruptIDs, t.ID)
	res.DisabledIDs = append(res.DisabledIDs, t.ID)
	if hooks != nil {
		_ = hooks.UpsertAlert(ctx, "theme_corrupt:"+t.ID, "warning",
			fmt.Sprintf("Theme %s disabled: stored record is corrupt (%s)", t.ID, reason),
			map[string]any{"theme_id": t.ID, "reason": reason},
		)
		_ = hooks.WriteAuditLog(ctx, "theme.auto_disabled_corrupt", t.ID, map[string]any{
			"reason": reason,
		})
	}
	return firstErr
}

func themeHasCapabilityOrPermissionExpansion(prev, next ThemeManifest) bool {
	prevCSP := make(map[string]struct{}, len(prev.CSPConnectSrc))
	for _, s := range prev.CSPConnectSrc {
		prevCSP[s] = struct{}{}
	}
	for _, s := range next.CSPConnectSrc {
		if _, ok := prevCSP[s]; !ok {
			return true
		}
	}
	return false
}

func (s *Service) annotateWarningUntested(rec *ThemeRecord) {
	if rec == nil {
		return
	}
	if b, ok := GetBuiltinTheme(rec.ID); ok && len(b.DefaultOptions) > 0 {
		rec.DefaultOptions = slices.Clone(b.DefaultOptions)
	} else if len(rec.DefaultOptions) == 0 && len(rec.Manifest.DefaultOptions) > 0 {
		if raw, err := json.Marshal(rec.Manifest.DefaultOptions); err == nil {
			rec.DefaultOptions = raw
		}
	}
	if rec.Manifest.Compatibility == nil {
		return
	}
	rec.WarningUntested = evaluateThemeCompat(s.CoreContracts(), rec.Manifest).WarningUntested
}

// evaluateThemeCompat evaluates a stored or freshly parsed manifest against core.
// A manifest whose schema_version is not 2 (a row stored before Theme Manifest v1
// was removed) is reported incompatible with a dedicated failed contract, so the
// boot reconciler disables it with an actionable reason.
func evaluateThemeCompat(core contracts.CoreContracts, m ThemeManifest) contracts.CompatibilityReport {
	in := m.EffectiveCompatibility()
	if strings.TrimSpace(in.UrmailVersion) == "" {
		in.UrmailVersion = "*"
	}
	report := contracts.EvaluateTheme(core, in)
	if m.SchemaVersion != SupportedSchemaVersion {
		report.Compatible = false
		report.FailedContracts = append(report.FailedContracts, contracts.FailedContract{
			Kind:     "manifest_schema",
			ID:       "schema_version",
			Required: fmt.Sprintf("%d", SupportedSchemaVersion),
			Actual:   fmt.Sprintf("%d", m.SchemaVersion),
		})
	}
	return report
}
