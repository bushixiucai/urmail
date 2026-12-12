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
)

// UpgradeCheckPluginLister abstracts installed plugin and package lookups for upgrade preflight checks.
type UpgradeCheckPluginLister interface {
	ListPlugins(ctx context.Context) ([]plugin.PluginRecord, error)
	ListPackages(ctx context.Context, pluginID string) ([]plugin.PackageRecord, error)
}

// UpgradeCheckCatalogUpdater abstracts signed catalog source and bundled directory update discovery.
type UpgradeCheckCatalogUpdater interface {
	AvailableUpdates(ctx context.Context, installed []catalog.InstalledSummary, core contracts.CoreContracts, bundledDir string) ([]catalog.AvailableUpdate, error)
}

// UpgradeCheckHandler evaluates installed plugins against a target urMail core version.
type UpgradeCheckHandler struct {
	PlatformPool      *db.Pool
	Plugins           UpgradeCheckPluginLister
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
	if req.ContractsOverride == nil {
		// EX-29：服务端预检叠加已安装应用声明的快照；取不到时保持仅内建（报告标注下限评估）。
		if records, err := lister.ListPlugins(c.Request.Context()); err == nil {
			targetCore = contracts.CurrentContracts(targetVer, plugin.SnapshotFromRecords(records))
		}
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

	report, err := RunUpgradePreflightWithCatalog(c.Request.Context(), lister, cat, bundledDir, targetCore)
	if err != nil {
		problem.Write(c, problem.InternalError("UPGRADE_CHECK_FAILED", "Internal Server Error", err.Error()))
		return
	}
	c.JSON(http.StatusOK, report)
}

// RunUpgradePreflight evaluates all installed plugins against targetCore and discovers
// compatible stored package updates for any plugins that would be disabled.
func RunUpgradePreflight(ctx context.Context, lister UpgradeCheckPluginLister, targetCore contracts.CoreContracts) (plugin.UpgradePreflightReport, error) {
	return RunUpgradePreflightWithCatalog(ctx, lister, nil, "", targetCore)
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
	plugins, err := lister.ListPlugins(ctx)
	if err != nil {
		return plugin.UpgradePreflightReport{}, err
	}

	out := plugin.UpgradePreflightReport{
		TargetVersion:   targetCore.UrmailVersion,
		EvaluationBasis: plugin.EvaluationBasisFor(targetCore),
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
				out.AvailableUpdates = append(out.AvailableUpdates, item)
				foundUpdateIDs[key] = true
			}
		}
	}
	return out, nil
}
