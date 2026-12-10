package catalog

import (
	"slices"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

type namedIndex struct {
	sourceName string
	index      *Index
}

// FindBestCompatibleUpdate selects the highest SemVer release across indexes for the
// given kind and id that is strictly greater than currentVersion (or any compatible
// version when currentlyIncompatible is true) and passes core compatibility checks.
func FindBestCompatibleUpdate(
	indexes []*Index,
	kind, id, currentVersion string,
	currentlyIncompatible bool,
	core contracts.CoreContracts,
) *ReleaseEntry {
	named := make([]namedIndex, 0, len(indexes))
	for _, idx := range indexes {
		named = append(named, namedIndex{index: idx})
	}
	rel, _ := findBestCompatibleUpdateWithSource(named, kind, id, currentVersion, currentlyIncompatible, core)
	return rel
}

func findBestCompatibleUpdateWithSource(
	indexes []namedIndex,
	kind, id, currentVersion string,
	currentlyIncompatible bool,
	core contracts.CoreContracts,
) (*ReleaseEntry, string) {
	if kind == "" {
		kind = KindPlugin
	}

	curVer, curErr := contracts.ParseSemVer(currentVersion)
	hasValidCurrent := curErr == nil

	var bestRel *ReleaseEntry
	var bestVer contracts.SemVer
	var bestSource string

	for _, ni := range indexes {
		if ni.index == nil {
			continue
		}
		items := ni.index.Plugins
		if kind == KindTheme {
			items = ni.index.Themes
		}

		for _, item := range items {
			if item.ID != id {
				continue
			}
			if item.Kind != "" && item.Kind != kind {
				continue
			}

			for _, rel := range item.Releases {
				relVer, err := contracts.ParseSemVer(rel.Version)
				if err != nil {
					continue
				}

				if !currentlyIncompatible {
					if !hasValidCurrent || contracts.CompareSemVer(relVer, curVer) <= 0 {
						continue
					}
				}

				if !IsReleaseCompatible(kind, rel, core) {
					continue
				}

				if bestRel == nil || contracts.CompareSemVer(relVer, bestVer) > 0 {
					relCopy := rel
					bestRel = &relCopy
					bestVer = relVer
					bestSource = ni.sourceName
				}
			}
		}
	}

	return bestRel, bestSource
}

// IsReleaseCompatible reports whether a catalog release satisfies the given core contracts.
func IsReleaseCompatible(kind string, rel ReleaseEntry, core contracts.CoreContracts) bool {
	var compat CatalogCompatibility
	if rel.Compatibility != nil {
		compat = *rel.Compatibility
	}

	if kind == KindTheme {
		in := contracts.ThemeCompatInput{
			ManifestSchema: rel.ManifestSchema,
			CoreSDK:        compat.CoreSDK,
			WebmailAPI:     compat.WebmailAPI,
			ThemeSDK:       compat.ThemeSDK,
			UrmailVersion:  compat.UrmailVersion,
			TestedUpTo:     compat.TestedUpTo,
			UIContract:     compat.UIContract,
		}
		return contracts.EvaluateTheme(core, in).Compatible
	}

	in := contracts.PluginCompatInput{
		ManifestSchema:   rel.ManifestSchema,
		HostABI:          compat.HostABI,
		HostAPI:          compat.HostAPI,
		CoreSDK:          compat.CoreSDK,
		UrmailVersion:    compat.UrmailVersion,
		TestedUpTo:       compat.TestedUpTo,
		UIContract:       compat.UIContract,
		Hooks:            slices.Clone(rel.Hooks),
		BackendHooks:     slices.Clone(rel.BackendHooks),
		Events:           rel.declaredEvents(),
		HostCapabilities: slices.Clone(rel.HostCapabilities),
	}
	return contracts.EvaluatePlugin(core, in).Compatible
}
