package theme

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
)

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
	ThemeType               string                         `json:"theme_type"`
	ActiveVersion           string                         `json:"active_version"`
	Publisher               string                         `json:"publisher,omitempty"`
	Manifest                ThemeManifest                  `json:"manifest"`
	IsBuiltin               bool                           `json:"is_builtin"`
	AutoUpdate              bool                           `json:"auto_update"`
	Status                  string                         `json:"status"`
	IncompatibleReason      *contracts.CompatibilityReport `json:"incompatible_reason,omitempty"`
	CheckedCoreVersion      string                         `json:"checked_core_version,omitempty"`
	WasActiveBeforeIncompat bool                           `json:"was_active_before_incompat"`
	ConfigEncrypted         string                         `json:"-"`
	DefaultOptions          json.RawMessage                `json:"default_options,omitempty"`
	WarningUntested         bool                           `json:"warning_untested,omitempty"`
	InstalledAt             time.Time                      `json:"installed_at"`
	UpdatedAt               time.Time                      `json:"updated_at"`
}

// ThemePackageRecord represents a row in integration.theme_packages.
type ThemePackageRecord struct { //nolint:revive // public API type name specified by theme contract
	ID           int64         `json:"id"`
	ThemeID      string        `json:"theme_id"`
	Version      string        `json:"version"`
	Digest       string        `json:"digest"`
	PackageBytes []byte        `json:"-"`
	Signature    string        `json:"signature"`
	Publisher    string        `json:"publisher"`
	Manifest     ThemeManifest `json:"manifest"`
	InstalledAt  time.Time     `json:"installed_at"`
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
	ThemeType       string          `json:"theme_type"`
	Version         string          `json:"version"`
	Tokens          json.RawMessage `json:"tokens,omitempty"`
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

// BootReconcileResult summarizes actions taken by ReconcileBootCompatibility.
type BootReconcileResult struct {
	CheckedCount int      `json:"checked_count"`
	DisabledIDs  []string `json:"disabled_ids,omitempty"`
	RestoredIDs  []string `json:"restored_ids,omitempty"`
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

// BuiltinVellumManifest returns the built-in manifest for builtin-vellum.
func BuiltinVellumManifest() ThemeManifest {
	return ThemeManifest{
		SchemaVersion: 1,
		Kind:          "theme",
		ThemeType:     ThemeTypeSkin,
		ID:            BuiltinVellumID,
		Name:          "Vellum",
		Version:       "1.0.0",
		Publisher:     OfficialPublisher,
		Description:   "Built-in urMail Vellum webmail theme",
		License:       "AGPL-3.0",
		Compatibility: &ThemeCompatibilityManifest{
			WebmailAPI:    "^1.0.0",
			ThemeSDK:      "^1.0.0",
			UrmailVersion: "*",
		},
		SupportedUISlots: []string{
			"webmail.sidebar.nav@1",
			"webmail.message.toolbar@1",
			"webmail.message.banner@1",
			"webmail.compose.toolbar@1",
			"webmail.settings.nav@1",
		},
		SupportedCapabilities: []string{
			"ai.assistant@1",
			"mail.source@1",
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
		themeType := b.Manifest.ThemeType
		if themeType == "" {
			themeType = ThemeTypeSkin
		}
		if err := s.store.EnsureBuiltinTheme(ctx, ThemeRecord{
			ID:            b.ID,
			ThemeType:     themeType,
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
	fallbackID := BuiltinVellumID
	for _, rec := range themes {
		if rec.ID == "frost" && rec.Status == StatusRunning {
			fallbackID = "frost"
		}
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

// EnsureBuiltinVellum ensures the built-in theme records exist in storage.
func (s *Service) EnsureBuiltinVellum(ctx context.Context) error {
	return s.EnsureBuiltinThemes(ctx)
}

// InstallPackage unpacks a .urtheme archive, verifies its Ed25519 signature
// (unless allowUnsigned is true), evaluates Check 1 compatibility against core
// contracts, and persists the theme and versioned package.
func (s *Service) InstallPackage(ctx context.Context, archiveBytes []byte, allowUnsigned bool) (ThemePackageRecord, error) {
	if s == nil || s.store == nil {
		return ThemePackageRecord{}, ErrNilStore
	}
	pkg, err := UnpackThemeArchive(archiveBytes)
	if err != nil {
		return ThemePackageRecord{}, err
	}

	publisher := strings.TrimSpace(pkg.Manifest.Publisher)
	if !allowUnsigned {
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
	}

	core := s.CoreContracts()
	report := evaluateThemeCompat(core, pkg.Manifest)
	if !report.Compatible {
		return ThemePackageRecord{}, &ThemeCompatibilityError{
			ThemeID: pkg.Manifest.ID,
			Report:  report,
		}
	}

	return s.store.SaveThemePackage(ctx, ThemePackageRecord{
		ThemeID:      pkg.Manifest.ID,
		Version:      pkg.Manifest.Version,
		Digest:       pkg.Digest,
		PackageBytes: archiveBytes,
		Signature:    pkg.Signature,
		Publisher:    publisher,
		Manifest:     pkg.Manifest,
		InstalledAt:  time.Now().UTC(),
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

// GetTheme returns a single theme by ID.
func (s *Service) GetTheme(ctx context.Context, themeID string) (ThemeRecord, error) {
	if s == nil || s.store == nil {
		return ThemeRecord{}, ErrNilStore
	}
	rec, err := s.store.GetTheme(ctx, themeID)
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

// DeleteTheme removes a non-builtin theme and its packages/assignments.
func (s *Service) DeleteTheme(ctx context.Context, themeID string) error {
	if s == nil || s.store == nil {
		return ErrNilStore
	}
	if IsBuiltinThemeID(themeID) {
		return ErrBuiltinThemeImmutable
	}
	return s.store.DeleteTheme(ctx, themeID)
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
		return s.store.AssignTheme(ctx, scope, domainID, strings.TrimSpace(themeID))
	}

	rec, err := s.store.GetTheme(ctx, themeID)
	if err != nil {
		return err
	}
	core := s.CoreContracts()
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
// domain assignment -> platform assignment -> builtin-vellum fallback.
// If forceFallback is true or the assigned theme is disabled_incompatible,
// it falls back to builtin-vellum with Fallback=true.
func (s *Service) ResolveThemeForDomain(ctx context.Context, domainID int64, forceFallback bool) (ResolvedTheme, error) {
	if s == nil || s.store == nil {
		return ResolvedTheme{}, ErrNilStore
	}
	if forceFallback {
		return s.resolveBuiltinFallback(ctx, true)
	}

	if domainID > 0 {
		assign, err := s.store.GetThemeAssignment(ctx, ScopeDomain, &domainID)
		if err == nil {
			rec, themeErr := s.store.GetTheme(ctx, assign.ThemeID)
			if themeErr == nil {
				if rec.Status == StatusDisabledIncompatible {
					return s.resolveBuiltinFallback(ctx, true)
				}
				return s.buildResolvedTheme(ctx, rec, false), nil
			}
			if !errors.Is(themeErr, ErrThemeNotFound) {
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
			if rec.Status == StatusDisabledIncompatible {
				return s.resolveBuiltinFallback(ctx, true)
			}
			return s.buildResolvedTheme(ctx, rec, false), nil
		}
		if !errors.Is(themeErr, ErrThemeNotFound) {
			return ResolvedTheme{}, themeErr
		}
		return s.resolveBuiltinFallback(ctx, true)
	}
	if !errors.Is(err, ErrThemeNotFound) {
		return ResolvedTheme{}, err
	}

	return s.resolveBuiltinFallback(ctx, true)
}

func (s *Service) resolveBuiltinFallback(ctx context.Context, fallback bool) (ResolvedTheme, error) {
	rec, err := s.store.GetTheme(ctx, BuiltinVellumID)
	if err == nil {
		return s.buildResolvedTheme(ctx, rec, fallback), nil
	}
	manifest := BuiltinVellumManifest()
	return ResolvedTheme{
		ID:        BuiltinVellumID,
		ThemeType: ThemeTypeSkin,
		Version:   manifest.Version,
		Tokens:    NormalizeThemeTokensJSON(nil),
		Config:    json.RawMessage(`{}`),
		Fallback:  fallback,
		CSPHeader: BuildThemeCSP(manifest),
	}, nil
}

func (s *Service) buildResolvedTheme(ctx context.Context, rec ThemeRecord, fallback bool) ResolvedTheme {
	themeType := rec.ThemeType
	if themeType == "" {
		themeType = ThemeTypeSkin
	}
	version := rec.ActiveVersion
	if version == "" {
		version = rec.Manifest.Version
	}
	if version == "" {
		version = "1.0.0"
	}

	var (
		tokens         json.RawMessage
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
			if pkg, err := s.store.GetThemePackage(ctx, rec.ID, rec.ActiveVersion); err == nil && len(pkg.PackageBytes) > 0 {
				if unpacked, unpackErr := UnpackThemeArchive(pkg.PackageBytes); unpackErr == nil && len(bytes.TrimSpace(unpacked.TokensJSON)) > 0 {
					tokens = NormalizeThemeTokensJSON(unpacked.TokensJSON)
				}
			}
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
		ThemeType:       themeType,
		Version:         version,
		Tokens:          tokens,
		Config:          cfg,
		DefaultOptions:  defaultOptions,
		Fallback:        fallback,
		CSPHeader:       BuildThemeCSP(rec.Manifest),
		WarningUntested: warningUntested,
	}
}

// ReconcileBootCompatibility implements Check 2 for themes:
//   - Evaluates active/assigned themes against core; incompatible ones are marked
//     status='disabled_incompatible', was_active_before_incompat=true, and
//     incompatible_reason=<json>, while any assignments pointing to them fall
//     back to builtin-vellum.
//   - On core downgrade/rollback, themes with status='disabled_incompatible' and
//     was_active_before_incompat=true that become compatible again are restored
//     to status='running' with was_active_before_incompat=false.
func (s *Service) ReconcileBootCompatibility(ctx context.Context, core contracts.CoreContracts) (BootReconcileResult, error) {
	if s == nil || s.store == nil {
		return BootReconcileResult{}, ErrNilStore
	}
	if err := s.EnsureBuiltinThemes(ctx); err != nil {
		return BootReconcileResult{}, err
	}

	themes, err := s.store.ListThemes(ctx)
	if err != nil {
		return BootReconcileResult{}, err
	}
	assignments, err := s.store.ListThemeAssignments(ctx)
	if err != nil {
		return BootReconcileResult{}, err
	}

	assignmentsByTheme := make(map[string][]ThemeAssignmentRecord)
	for _, a := range assignments {
		assignmentsByTheme[a.ThemeID] = append(assignmentsByTheme[a.ThemeID], a)
	}

	var res BootReconcileResult
	for _, t := range themes {
		if t.IsBuiltin || IsBuiltinThemeID(t.ID) {
			continue
		}
		res.CheckedCount++

		assignedList := assignmentsByTheme[t.ID]
		isActiveOrAssigned := t.Status == StatusRunning || len(assignedList) > 0
		report := evaluateThemeCompat(core, t.Manifest)

		if isActiveOrAssigned && !report.Compatible {
			repCopy := report
			if _, err := s.store.SetThemeCompatState(
				ctx,
				t.ID,
				StatusDisabledIncompatible,
				&repCopy,
				core.UrmailVersion,
				true,
			); err != nil {
				return res, err
			}
			for _, a := range assignedList {
				if err := s.store.AssignTheme(ctx, a.Scope, a.DomainID, BuiltinVellumID); err != nil {
					return res, err
				}
			}
			res.DisabledIDs = append(res.DisabledIDs, t.ID)
			continue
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
				return res, err
			}
			res.RestoredIDs = append(res.RestoredIDs, t.ID)
			continue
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
				return res, err
			}
		}
	}

	slices.Sort(res.DisabledIDs)
	slices.Sort(res.RestoredIDs)
	return res, nil
}

func (s *Service) annotateWarningUntested(rec *ThemeRecord) {
	if rec == nil {
		return
	}
	if b, ok := GetBuiltinTheme(rec.ID); ok && len(b.DefaultOptions) > 0 {
		rec.DefaultOptions = slices.Clone(b.DefaultOptions)
	}
	if rec.Manifest.Compatibility == nil {
		return
	}
	rec.WarningUntested = evaluateThemeCompat(s.CoreContracts(), rec.Manifest).WarningUntested
}

func evaluateThemeCompat(core contracts.CoreContracts, m ThemeManifest) contracts.CompatibilityReport {
	in := m.EffectiveCompatibility()
	if strings.TrimSpace(in.UrmailVersion) == "" {
		in.UrmailVersion = "*"
	}
	return contracts.EvaluateTheme(core, in)
}
