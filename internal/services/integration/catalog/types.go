// Package catalog implements signed plugin and theme catalog index parsing,
// Ed25519 signature verification, local bundled directory scanning, SemVer
// compatibility matching, and catalog source synchronization.
package catalog

import (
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
type Index struct {
	SchemaVersion int           `json:"schema_version"`
	GeneratedAt   time.Time     `json:"generated_at"`
	Publisher     string        `json:"publisher"`
	Plugins       []CatalogItem `json:"plugins,omitempty"`
	Themes        []CatalogItem `json:"themes,omitempty"`
}

// LocalizedMeta declares locale-specific metadata overrides for a catalog item.
type LocalizedMeta struct {
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	Readme      string `json:"readme,omitempty"`
}

// CatalogItem describes a plugin or theme entry in a catalog index.
type CatalogItem struct { //nolint:revive // exported name required by catalog contract
	ID          string                   `json:"id"`
	Name        string                   `json:"name"`
	Kind        string                   `json:"kind"`
	ThemeType   string                   `json:"theme_type,omitempty"`
	Publisher   string                   `json:"publisher"`
	Description string                   `json:"description,omitempty"`
	I18n        map[string]LocalizedMeta `json:"i18n,omitempty"`
	Releases    []ReleaseEntry           `json:"releases,omitempty"`
}

// ReleaseEntry describes a single versioned release of a catalog item.
type ReleaseEntry struct {
	Version          string                     `json:"version"`
	Digest           string                     `json:"digest"`
	DownloadURL      string                     `json:"download_url,omitempty"`
	LocalPath        string                     `json:"-"`
	Signature        string                     `json:"signature,omitempty"`
	PublishedAt      time.Time                  `json:"published_at"`
	Compatibility    *CatalogCompatibility      `json:"compatibility,omitempty"`
	HostCapabilities []string                   `json:"host_capabilities,omitempty"`
	Scopes           []string                   `json:"scopes,omitempty"`
	DelegatedScopes  []string                   `json:"delegated_scopes,omitempty"`
	AllowedHosts     []string                   `json:"allowed_hosts,omitempty"`
	Hooks            []contracts.HookCompatSpec `json:"hooks,omitempty"`
	Routes           []string                   `json:"routes,omitempty"`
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
	}
}

// CatalogCompatibility declares the core platform compatibility requirements for a release.
type CatalogCompatibility struct { //nolint:revive // exported name required by catalog contract
	HostABI       string `json:"host_abi,omitempty"`
	HostAPI       string `json:"host_api,omitempty"`
	WebmailAPI    string `json:"webmail_api,omitempty"`
	ThemeSDK      string `json:"theme_sdk,omitempty"`
	UrmailVersion string `json:"urmail_version,omitempty"`
	TestedUpTo    string `json:"tested_up_to,omitempty"`
}
