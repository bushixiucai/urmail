// Package catalog implements signed plugin and theme catalog index parsing,
// Ed25519 signature verification, local bundled directory scanning, SemVer
// compatibility matching, and catalog source synchronization.
package catalog

import (
	"bytes"
	"encoding/json"
	"slices"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

// Item kinds supported in a catalog index.
const (
	KindPlugin = "plugin"
	KindTheme  = "theme"
)

// DefaultBundledDir is the default on-disk directory scanned for offline bundled packages.
const DefaultBundledDir = "/usr/share/urmail/plugins"

// Index represents a signed catalog index of available plugins and themes.
//
// Sequence and ExpiresAt are covered by the index signature and protect clients against
// rollback / replay of stale (but validly signed) indexes. Legacy indexes published before
// the hardening omit both fields; see checkIndexFreshness for the compatibility rules.
type Index struct {
	SchemaVersion int `json:"schema_version"`
	// Sequence is a strictly increasing publication counter (>= 1 for hardened indexes,
	// 0 / absent for legacy indexes).
	Sequence    int64         `json:"sequence,omitempty"`
	GeneratedAt time.Time     `json:"generated_at"`
	ExpiresAt   *time.Time    `json:"expires_at,omitempty"`
	Publisher   string        `json:"publisher"`
	Plugins     []CatalogItem `json:"plugins,omitempty"`
	Themes      []CatalogItem `json:"themes,omitempty"`
}

// LocalizedMeta declares locale-specific metadata overrides for a catalog item.
type LocalizedMeta struct {
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	Readme      string `json:"readme,omitempty"`
}

// CatalogI18nConfig declares textdomain i18n metadata for v4/v2 extensions in catalog indexes.
type CatalogI18nConfig struct { //nolint:revive // exported name matches catalog contract
	Textdomain string `json:"textdomain,omitempty"`
	LocalesDir string `json:"locales_dir,omitempty"`
}

// CatalogItem describes a plugin or theme entry in a catalog index.
type CatalogItem struct { //nolint:revive // exported name required by catalog contract
	ID          string                   `json:"id"`
	Name        string                   `json:"name"`
	Kind        string                   `json:"kind"`
	Publisher   string                   `json:"publisher"`
	Description string                   `json:"description,omitempty"`
	I18n        map[string]LocalizedMeta `json:"i18n,omitempty"`
	I18nConfig  *CatalogI18nConfig       `json:"-"`
	Releases    []ReleaseEntry           `json:"releases,omitempty"`
}

// UnmarshalJSON decodes a CatalogItem, supporting both locale->LocalizedMeta maps and
// v4/v2 {"textdomain": "...", "locales_dir": "..."} i18n objects (or mixed fields).
func (c *CatalogItem) UnmarshalJSON(data []byte) error {
	type alias struct {
		ID          string          `json:"id"`
		Name        string          `json:"name"`
		Kind        string          `json:"kind"`
		Publisher   string          `json:"publisher"`
		Description string          `json:"description,omitempty"`
		I18n        json.RawMessage `json:"i18n,omitempty"`
		Releases    []ReleaseEntry  `json:"releases,omitempty"`
	}
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	c.ID = a.ID
	c.Name = a.Name
	c.Kind = a.Kind
	c.Publisher = a.Publisher
	c.Description = a.Description
	c.Releases = a.Releases
	c.I18n = nil
	c.I18nConfig = nil

	trimmed := bytes.TrimSpace(a.I18n)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}

	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &rawMap); err != nil {
		return err
	}
	for k, v := range rawMap {
		vt := bytes.TrimSpace(v)
		if len(vt) == 0 || bytes.Equal(vt, []byte("null")) {
			continue
		}
		if vt[0] == '"' {
			var s string
			if err := json.Unmarshal(vt, &s); err != nil {
				return err
			}
			if c.I18nConfig == nil {
				c.I18nConfig = &CatalogI18nConfig{}
			}
			switch k {
			case "textdomain":
				c.I18nConfig.Textdomain = s
			case "locales_dir":
				c.I18nConfig.LocalesDir = s
			}
			continue
		}
		var meta LocalizedMeta
		if err := json.Unmarshal(vt, &meta); err != nil {
			return err
		}
		if c.I18n == nil {
			c.I18n = make(map[string]LocalizedMeta)
		}
		c.I18n[k] = meta
	}
	return nil
}

// ReleaseEntry describes a single versioned release of a catalog item.
type ReleaseEntry struct {
	Version          string                      `json:"version"`
	ManifestSchema   int                         `json:"manifest_schema,omitempty"`
	Digest           string                      `json:"digest"`
	DownloadURL      string                      `json:"download_url,omitempty"`
	LocalPath        string                      `json:"-"`
	Signature        string                      `json:"signature,omitempty"`
	PublishedAt      time.Time                   `json:"published_at"`
	Compatibility    *CatalogCompatibility       `json:"compatibility,omitempty"`
	HostCapabilities []string                    `json:"host_capabilities,omitempty"`
	Scopes           []string                    `json:"scopes,omitempty"`
	DelegatedScopes  []string                    `json:"delegated_scopes,omitempty"`
	AllowedHosts     []string                    `json:"allowed_hosts,omitempty"`
	Hooks            []contracts.HookCompatSpec  `json:"hooks,omitempty"`
	BackendHooks     []contracts.BackendHookSpec `json:"backend_hooks,omitempty"`
	Routes           []string                    `json:"routes,omitempty"`
	Events           []string                    `json:"events,omitempty"`
	Providers        *contracts.Providers        `json:"providers,omitempty"`
}

// PermissionSnapshot returns the security-sensitive permissions declared by this release
// for upgrade permission diffing.
func (r ReleaseEntry) PermissionSnapshot() contracts.PermissionSnapshot {
	return contracts.PermissionSnapshot{
		Scopes:           slices.Clone(r.Scopes),
		DelegatedScopes:  slices.Clone(r.DelegatedScopes),
		HostCapabilities: slices.Clone(r.HostCapabilities),
		AllowedHosts:     slices.Clone(r.AllowedHosts),
		Routes:           slices.Clone(r.Routes),
		Hooks:            slices.Clone(r.Hooks),
		BackendHooks:     slices.Clone(r.BackendHooks),
		ProviderAccess:   r.Providers.AccessEntries(r.declaredEvents()),
	}
}

func (r ReleaseEntry) declaredEvents() []string {
	if r.ManifestSchema != contracts.AppPlatformManifestVersion || r.Providers == nil {
		return r.Events
	}
	events := make([]string, 0, len(r.Providers.EventSubscriptions))
	for _, item := range r.Providers.EventSubscriptions {
		events = append(events, item.Event)
	}
	return events
}

// CatalogCompatibility declares the core platform compatibility requirements for a release.
type CatalogCompatibility struct { //nolint:revive // exported name required by catalog contract
	HostABI       string `json:"host_abi,omitempty"`
	HostAPI       string `json:"host_api,omitempty"`
	CoreSDK       string `json:"core_sdk,omitempty"`
	WebmailAPI    string `json:"webmail_api,omitempty"`
	ThemeSDK      string `json:"theme_sdk,omitempty"`
	UrmailVersion string `json:"urmail_version,omitempty"`
	TestedUpTo    string `json:"tested_up_to,omitempty"`
	// UIContract is the minimum core UI contract version (compatibility.ui_contract).
	UIContract int `json:"ui_contract,omitempty"`
	// DSL is the core declarative view DSL version range (compatibility.dsl, optional).
	DSL string `json:"dsl,omitempty"`
}
