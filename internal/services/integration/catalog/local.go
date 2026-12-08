package catalog

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
)

// ScanLocalBundledDir scans dir for bundled *.urplug and *.urtheme packages,
// unpacks their manifests and digests without mutating the database, and builds
// an offline catalog Index with LocalPath populated on each ReleaseEntry.
// If dir does not exist, an empty Index and nil error are returned.
func ScanLocalBundledDir(dir string) (*Index, error) {
	out := &Index{
		SchemaVersion: 1,
	}
	cleanDir := filepath.Clean(dir)
	if cleanDir == "" || cleanDir == "." && dir == "" {
		return out, nil
	}

	entries, err := os.ReadDir(cleanDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return out, nil
		}
		return nil, fmt.Errorf("catalog: read bundled dir %q: %w", cleanDir, err)
	}

	pluginIdx := make(map[string]int)
	themeIdx := make(map[string]int)

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		isPlug := strings.HasSuffix(name, ".urplug")
		isTheme := strings.HasSuffix(name, ".urtheme")
		if !isPlug && !isTheme {
			continue
		}
		if filepath.Base(name) != name {
			continue
		}

		fullPath := filepath.Join(cleanDir, name)
		raw, err := os.ReadFile(fullPath) // #nosec G304 -- path is constructed from validated os.ReadDir entry name
		if err != nil {
			return nil, fmt.Errorf("catalog: read bundled package %q: %w", fullPath, err)
		}

		if isTheme {
			tpkg, err := theme.UnpackThemeArchive(raw)
			if err != nil {
				return nil, fmt.Errorf("catalog: unpack bundled theme %q: %w", fullPath, err)
			}
			itemName := tpkg.Manifest.Name
			if itemName == "" {
				itemName = tpkg.Manifest.ID
			}
			eff := tpkg.Manifest.EffectiveCompatibility()
			rel := ReleaseEntry{
				Version:   tpkg.Manifest.Version,
				Digest:    tpkg.Digest,
				LocalPath: fullPath,
				Signature: tpkg.Signature,
				Compatibility: &CatalogCompatibility{
					WebmailAPI:    eff.WebmailAPI,
					ThemeSDK:      eff.ThemeSDK,
					UrmailVersion: eff.UrmailVersion,
					TestedUpTo:    eff.TestedUpTo,
				},
			}
			if idx, ok := themeIdx[tpkg.Manifest.ID]; ok {
				out.Themes[idx].Releases = append(out.Themes[idx].Releases, rel)
			} else {
				themeIdx[tpkg.Manifest.ID] = len(out.Themes)
				out.Themes = append(out.Themes, CatalogItem{
					ID:          tpkg.Manifest.ID,
					Name:        itemName,
					Kind:        KindTheme,
					ThemeType:   tpkg.Manifest.ThemeType,
					Publisher:   tpkg.Manifest.Publisher,
					Description: tpkg.Manifest.Description,
					Releases:    []ReleaseEntry{rel},
				})
			}
			continue
		}

		pkg, err := plugin.UnpackArchive(raw)
		if err != nil {
			return nil, fmt.Errorf("catalog: unpack bundled package %q: %w", fullPath, err)
		}

		kind := pkg.Manifest.Kind
		if kind == "" {
			if isTheme {
				kind = KindTheme
			} else {
				kind = KindPlugin
			}
		}

		itemName := pkg.Manifest.Name
		if itemName == "" {
			itemName = pkg.Manifest.ID
		}

		eff := pkg.Manifest.EffectiveCompatibility()
		perms := pkg.Manifest.PermissionSnapshot()
		rel := ReleaseEntry{
			Version:   pkg.Manifest.Version,
			Digest:    pkg.Digest,
			LocalPath: fullPath,
			Signature: pkg.Signature,
			Compatibility: &CatalogCompatibility{
				HostABI:       eff.HostABI,
				HostAPI:       eff.HostAPI,
				UrmailVersion: eff.UrmailVersion,
				TestedUpTo:    eff.TestedUpTo,
			},
			HostCapabilities: perms.HostCapabilities,
			Scopes:           perms.Scopes,
			DelegatedScopes:  perms.DelegatedScopes,
			AllowedHosts:     perms.AllowedHosts,
			Hooks:            perms.Hooks,
			Routes:           perms.Routes,
		}

		if kind == KindTheme {
			if idx, ok := themeIdx[pkg.Manifest.ID]; ok {
				out.Themes[idx].Releases = append(out.Themes[idx].Releases, rel)
			} else {
				themeIdx[pkg.Manifest.ID] = len(out.Themes)
				out.Themes = append(out.Themes, CatalogItem{
					ID:          pkg.Manifest.ID,
					Name:        itemName,
					Kind:        KindTheme,
					Publisher:   pkg.Manifest.Publisher,
					Description: pkg.Manifest.Description,
					Releases:    []ReleaseEntry{rel},
				})
			}
		} else {
			if idx, ok := pluginIdx[pkg.Manifest.ID]; ok {
				out.Plugins[idx].Releases = append(out.Plugins[idx].Releases, rel)
			} else {
				pluginIdx[pkg.Manifest.ID] = len(out.Plugins)
				out.Plugins = append(out.Plugins, CatalogItem{
					ID:          pkg.Manifest.ID,
					Name:        itemName,
					Kind:        KindPlugin,
					Publisher:   pkg.Manifest.Publisher,
					Description: pkg.Manifest.Description,
					Releases:    []ReleaseEntry{rel},
				})
			}
		}
	}

	return out, nil
}
