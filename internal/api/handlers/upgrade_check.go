package handlers

import (
	"context"
	"net/http"
	"os"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/platform/problem"
	"github.com/bushixiucai/urmail/internal/services/integration/catalog"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
)

// UpgradeCheckPluginLister abstracts installed plugin and package lookups for upgrade preflight checks.
type UpgradeCheckPluginLister interface {
	ListPlugins(ctx context.Context) ([]plugin.PluginRecord, error)
	ListPackages(ctx context.Context, pluginID string) ([]plugin.PackageRecord, error)
}

// UpgradeCheckThemeLister abstracts installed theme and package lookups for upgrade preflight checks.
type UpgradeCheckThemeLister interface {
	ListThemes(ctx context.Context) ([]theme.ThemeRecord, error)
	ListThemePackages(ctx context.Context, themeID string) ([]theme.ThemePackageRecord, error)
}

// UpgradeCheckCatalogUpdater abstracts signed catalog source and bundled directory update discovery.
type UpgradeCheckCatalogUpdater interface {
	AvailableUpdates(ctx context.Context, installed []catalog.InstalledSummary, core contracts.CoreContracts, bundledDir string) ([]catalog.AvailableUpdate, error)
}

// UpgradeCheckHandler evaluates installed plugins and themes against a target urMail core version.
type UpgradeCheckHandler struct {
	PlatformPool      *db.Pool
	Plugins           UpgradeCheckPluginLister
	Themes            UpgradeCheckThemeLister
	Catalog           UpgradeCheckCatalogUpdater
	CatalogBundledDir string
}

// Post handles POST /api/v1/console/system/upgrade-check.
func (h *UpgradeCheckHandler) Post(c *gin.Context) {
	var req struct {
		TargetVersion     string                   `json:"target_version" binding:"required"`
		ContractsOverride *contracts.CoreContracts `json:"contracts_override,omitempty"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
		return
	}

	targetVer := strings.TrimPrefix(strings.TrimSpace(req.TargetVersion), "v")
	if _, err := contracts.ParseSemVer(targetVer); err != nil {
		problem.Write(c, problem.BadRequest("INVALID_VERSION", "Bad Request", "target_version must be a valid SemVer string"))
		return
	}

	var targetCore contracts.CoreContracts
	if req.ContractsOverride != nil {
		targetCore = *req.ContractsOverride
		if strings.TrimSpace(targetCore.UrmailVersion) == "" {
			targetCore.UrmailVersion = targetVer
		}
	} else {
		targetCore = contracts.CurrentCoreContracts(targetVer)
	}

	lister := h.Plugins
	if lister == nil && h.PlatformPool != nil && h.PlatformPool.Pool != nil {
		lister = plugin.NewPGStore(h.PlatformPool.Pool)
	}
	if lister == nil {
		problem.Write(c, problem.New(http.StatusServiceUnavailable, "PLUGIN_STORE_UNAVAILABLE", "Service Unavailable", "plugin store is not configured"))
		return
	}

	themeLister := h.Themes
	if themeLister == nil && h.PlatformPool != nil && h.PlatformPool.Pool != nil {
		themeLister = theme.NewPGStore(h.PlatformPool.Pool)
	}

	cat := h.Catalog
	if cat == nil && h.PlatformPool != nil && h.PlatformPool.Pool != nil {
		cat = catalog.NewService(catalog.NewPGStore(h.PlatformPool.Pool), nil)
	}
	bundledDir := strings.TrimSpace(h.CatalogBundledDir)
	if bundledDir == "" {
		bundledDir = strings.TrimSpace(os.Getenv("URMAIL_BUILTIN_PLUGINS_DIR"))
	}
	if bundledDir == "" {
		bundledDir = catalog.DefaultBundledDir
	}

	report, err := RunUpgradePreflightWithCatalogAndThemes(c.Request.Context(), lister, themeLister, cat, bundledDir, targetCore)
	if err != nil {
		problem.Write(c, problem.InternalError("UPGRADE_CHECK_FAILED", "Internal Server Error", err.Error()))
		return
	}
	c.JSON(http.StatusOK, report)
}

// RunUpgradePreflight evaluates all installed plugins against targetCore and discovers
// compatible stored package updates for any plugins that would be disabled.
func RunUpgradePreflight(ctx context.Context, lister UpgradeCheckPluginLister, targetCore contracts.CoreContracts) (plugin.UpgradePreflightReport, error) {
	return RunUpgradePreflightWithCatalogAndThemes(ctx, lister, nil, nil, "", targetCore)
}

// RunUpgradePreflightWithCatalog evaluates all installed plugins against targetCore and
// discovers compatible updates from stored packages, signed catalog sources, and bundledDir.
func RunUpgradePreflightWithCatalog(
	ctx context.Context,
	lister UpgradeCheckPluginLister,
	cat UpgradeCheckCatalogUpdater,
	bundledDir string,
	targetCore contracts.CoreContracts,
) (plugin.UpgradePreflightReport, error) {
	return RunUpgradePreflightWithCatalogAndThemes(ctx, lister, nil, cat, bundledDir, targetCore)
}

// RunUpgradePreflightWithCatalogAndThemes evaluates all installed plugins and themes against
// targetCore and discovers compatible updates from stored packages, signed catalog sources, and bundledDir.
func RunUpgradePreflightWithCatalogAndThemes(
	ctx context.Context,
	lister UpgradeCheckPluginLister,
	themeLister UpgradeCheckThemeLister,
	cat UpgradeCheckCatalogUpdater,
	bundledDir string,
	targetCore contracts.CoreContracts,
) (plugin.UpgradePreflightReport, error) {
	plugins, err := lister.ListPlugins(ctx)
	if err != nil {
		return plugin.UpgradePreflightReport{}, err
	}

	out := plugin.UpgradePreflightReport{
		TargetVersion: targetCore.UrmailVersion,
	}
	foundUpdateIDs := make(map[string]bool)
	willDisableItems := make(map[string]plugin.UpgradePreflightItem)
	var catalogQueries []catalog.InstalledSummary

	for _, p := range plugins {
		compatIn := p.Manifest.EffectiveCompatibility()
		if strings.TrimSpace(compatIn.UrmailVersion) == "" {
			compatIn.UrmailVersion = "*"
		}
		rep := contracts.EvaluatePlugin(targetCore, compatIn)
		item := plugin.UpgradePreflightItem{
			Kind:          catalog.KindPlugin,
			PluginID:      p.ID,
			Version:       p.Version,
			CurrentStatus: p.Status,
			Report:        rep,
		}
		if rep.Compatible {
			out.Compatible = append(out.Compatible, item)
			continue
		}

		out.WillDisable = append(out.WillDisable, item)
		willDisableItems[catalog.KindPlugin+":"+p.ID] = item

		var foundLocal bool
		pkgs, err := lister.ListPackages(ctx, p.ID)
		if err == nil {
			for _, pkg := range pkgs {
				if pkg.Version == p.Version {
					continue
				}
				pkgIn := pkg.Manifest.EffectiveCompatibility()
				if strings.TrimSpace(pkgIn.UrmailVersion) == "" {
					pkgIn.UrmailVersion = "*"
				}
				if contracts.EvaluatePlugin(targetCore, pkgIn).Compatible {
					item.AvailableVersion = pkg.Version
					out.AvailableUpdates = append(out.AvailableUpdates, item)
					foundUpdateIDs[catalog.KindPlugin+":"+p.ID] = true
					foundLocal = true
					break
				}
			}
		}
		if !foundLocal && cat != nil {
			catalogQueries = append(catalogQueries, catalog.InstalledSummary{
				ID:           p.ID,
				Kind:         catalog.KindPlugin,
				Version:      p.Version,
				Incompatible: true,
			})
		}
	}

	if themeLister != nil {
		themes, err := themeLister.ListThemes(ctx)
		if err != nil {
			return plugin.UpgradePreflightReport{}, err
		}
		for _, t := range themes {
			if t.IsBuiltin || theme.IsBuiltinThemeID(t.ID) {
				continue
			}
			compatIn := t.Manifest.EffectiveCompatibility()
			rep := contracts.EvaluateTheme(targetCore, compatIn)
			item := plugin.UpgradePreflightItem{
				Kind:          catalog.KindTheme,
				ThemeID:       t.ID,
				Version:       t.ActiveVersion,
				CurrentStatus: t.Status,
				Report:        rep,
			}
			if rep.Compatible {
				out.ThemeCompatible = append(out.ThemeCompatible, item)
				continue
			}

			out.ThemeWillDisable = append(out.ThemeWillDisable, item)
			willDisableItems[catalog.KindTheme+":"+t.ID] = item

			var foundLocal bool
			pkgs, err := themeLister.ListThemePackages(ctx, t.ID)
			if err == nil {
				for _, pkg := range pkgs {
					if pkg.Version == t.ActiveVersion {
						continue
					}
					if contracts.EvaluateTheme(targetCore, pkg.Manifest.EffectiveCompatibility()).Compatible {
						item.AvailableVersion = pkg.Version
						out.ThemeAvailableUpdates = append(out.ThemeAvailableUpdates, item)
						foundUpdateIDs[catalog.KindTheme+":"+t.ID] = true
						foundLocal = true
						break
					}
				}
			}
			if !foundLocal && cat != nil {
				catalogQueries = append(catalogQueries, catalog.InstalledSummary{
					ID:           t.ID,
					Kind:         catalog.KindTheme,
					Version:      t.ActiveVersion,
					Incompatible: true,
				})
			}
		}
	}

	if cat != nil && len(catalogQueries) > 0 {
		updates, err := cat.AvailableUpdates(ctx, catalogQueries, targetCore, bundledDir)
		if err == nil {
			for _, upd := range updates {
				kind := upd.Kind
				if kind == "" {
					kind = catalog.KindPlugin
				}
				key := kind + ":" + upd.ID
				if foundUpdateIDs[key] {
					continue
				}
				item, ok := willDisableItems[key]
				if !ok {
					continue
				}
				item.AvailableVersion = upd.Release.Version
				if kind == catalog.KindTheme {
					out.ThemeAvailableUpdates = append(out.ThemeAvailableUpdates, item)
				} else {
					out.AvailableUpdates = append(out.AvailableUpdates, item)
				}
				foundUpdateIDs[key] = true
			}
		}
	}
	return out, nil
}
