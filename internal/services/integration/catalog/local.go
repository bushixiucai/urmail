package catalog

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
)

// ExtractLocalizedMeta merges manifest-level i18n metadata with any
// plugin.<id>.{name,description,readme} or theme.<id>.{name,description,readme}
// keys found in i18n/<locale>.json files inside a .urplug or .urtheme archive.
func ExtractLocalizedMeta(kind, id string, manifestI18n map[string]LocalizedMeta, i18nFiles map[string][]byte) map[string]LocalizedMeta {
	out := make(map[string]LocalizedMeta)

	if id != "" && len(i18nFiles) > 0 {
		prefix := "plugin." + id + "."
		if kind == KindTheme {
			prefix = "theme." + id + "."
		}
		for filename, data := range i18nFiles {
			locale := strings.TrimSuffix(filepath.Base(filename), ".json")
			if locale == "" || locale == "." {
				continue
			}
			var dict map[string]any
			if err := json.Unmarshal(data, &dict); err != nil || len(dict) == 0 {
				continue
			}
			meta := out[locale]
			if v, ok := dict[prefix+"name"].(string); ok && v != "" {
				meta.Name = v
			}
			if v, ok := dict[prefix+"description"].(string); ok && v != "" {
				meta.Description = v
			}
			if v, ok := dict[prefix+"readme"].(string); ok && v != "" {
				meta.Readme = v
			}
			if meta.Name != "" || meta.Description != "" || meta.Readme != "" {
				out[locale] = meta
			}
		}
	}

	for locale, m := range manifestI18n {
		if locale == "" {
			continue
		}
		meta := out[locale]
		if m.Name != "" {
			meta.Name = m.Name
		}
		if m.Description != "" {
			meta.Description = m.Description
		}
		if m.Readme != "" {
			meta.Readme = m.Readme
		}
		if meta.Name != "" || meta.Description != "" || meta.Readme != "" {
			out[locale] = meta
		}
	}

	if len(out) == 0 {
		return nil
	}
	return out
}

func fromPluginLocalizedMeta(src map[string]plugin.LocalizedMeta) map[string]LocalizedMeta {
	if len(src) == 0 {
		return nil
	}
	out := make(map[string]LocalizedMeta, len(src))
	for k, v := range src {
		out[k] = LocalizedMeta{
			Name:        v.Name,
			Description: v.Description,
			Readme:      v.Readme,
		}
	}
	return out
}

func fromThemeLocalizedMeta(src map[string]theme.LocalizedMeta) map[string]LocalizedMeta {
	if len(src) == 0 {
		return nil
	}
	out := make(map[string]LocalizedMeta, len(src))
	for k, v := range src {
		out[k] = LocalizedMeta{
			Name:        v.Name,
			Description: v.Description,
			Readme:      v.Readme,
		}
	}
	return out
}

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
			itemI18n := ExtractLocalizedMeta(KindTheme, tpkg.Manifest.ID, fromThemeLocalizedMeta(tpkg.Manifest.I18n), tpkg.I18nFiles)
			if idx, ok := themeIdx[tpkg.Manifest.ID]; ok {
				out.Themes[idx].Releases = append(out.Themes[idx].Releases, rel)
				if len(out.Themes[idx].I18n) == 0 && len(itemI18n) > 0 {
					out.Themes[idx].I18n = itemI18n
				}
			} else {
				themeIdx[tpkg.Manifest.ID] = len(out.Themes)
				out.Themes = append(out.Themes, CatalogItem{
					ID:          tpkg.Manifest.ID,
					Name:        itemName,
					Kind:        KindTheme,
					ThemeType:   tpkg.Manifest.ThemeType,
					Publisher:   tpkg.Manifest.Publisher,
					Description: tpkg.Manifest.Description,
					I18n:        itemI18n,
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

		itemI18n := ExtractLocalizedMeta(kind, pkg.Manifest.ID, fromPluginLocalizedMeta(pkg.Manifest.I18n), pkg.I18nFiles)
		if kind == KindTheme {
			if idx, ok := themeIdx[pkg.Manifest.ID]; ok {
				out.Themes[idx].Releases = append(out.Themes[idx].Releases, rel)
				if len(out.Themes[idx].I18n) == 0 && len(itemI18n) > 0 {
					out.Themes[idx].I18n = itemI18n
				}
			} else {
				themeIdx[pkg.Manifest.ID] = len(out.Themes)
				out.Themes = append(out.Themes, CatalogItem{
					ID:          pkg.Manifest.ID,
					Name:        itemName,
					Kind:        KindTheme,
					Publisher:   pkg.Manifest.Publisher,
					Description: pkg.Manifest.Description,
					I18n:        itemI18n,
					Releases:    []ReleaseEntry{rel},
				})
			}
		} else {
			if idx, ok := pluginIdx[pkg.Manifest.ID]; ok {
				out.Plugins[idx].Releases = append(out.Plugins[idx].Releases, rel)
				if len(out.Plugins[idx].I18n) == 0 && len(itemI18n) > 0 {
					out.Plugins[idx].I18n = itemI18n
				}
			} else {
				pluginIdx[pkg.Manifest.ID] = len(out.Plugins)
				out.Plugins = append(out.Plugins, CatalogItem{
					ID:          pkg.Manifest.ID,
					Name:        itemName,
					Kind:        KindPlugin,
					Publisher:   pkg.Manifest.Publisher,
					Description: pkg.Manifest.Description,
					I18n:        itemI18n,
					Releases:    []ReleaseEntry{rel},
				})
			}
		}
	}

	return out, nil
}
