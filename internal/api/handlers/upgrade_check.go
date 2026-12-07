package handlers

import (
	"context"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/platform/problem"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

// UpgradeCheckPluginLister abstracts installed plugin and package lookups for upgrade preflight checks.
type UpgradeCheckPluginLister interface {
	ListPlugins(ctx context.Context) ([]plugin.PluginRecord, error)
	ListPackages(ctx context.Context, pluginID string) ([]plugin.PackageRecord, error)
}

// UpgradeCheckHandler evaluates installed plugins against a target urMail core version.
type UpgradeCheckHandler struct {
	PlatformPool *db.Pool
	Plugins      UpgradeCheckPluginLister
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

	report, err := RunUpgradePreflight(c.Request.Context(), lister, targetCore)
	if err != nil {
		problem.Write(c, problem.InternalError("UPGRADE_CHECK_FAILED", "Internal Server Error", err.Error()))
		return
	}
	c.JSON(http.StatusOK, report)
}

// RunUpgradePreflight evaluates all installed plugins against targetCore and discovers
// compatible stored package updates for any plugins that would be disabled.
func RunUpgradePreflight(ctx context.Context, lister UpgradeCheckPluginLister, targetCore contracts.CoreContracts) (plugin.UpgradePreflightReport, error) {
	plugins, err := lister.ListPlugins(ctx)
	if err != nil {
		return plugin.UpgradePreflightReport{}, err
	}

	out := plugin.UpgradePreflightReport{
		TargetVersion: targetCore.UrmailVersion,
	}
	for _, p := range plugins {
		compatIn := p.Manifest.EffectiveCompatibility()
		if strings.TrimSpace(compatIn.UrmailVersion) == "" {
			compatIn.UrmailVersion = "*"
		}
		rep := contracts.EvaluatePlugin(targetCore, compatIn)
		item := plugin.UpgradePreflightItem{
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
		pkgs, err := lister.ListPackages(ctx, p.ID)
		if err != nil {
			continue
		}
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
				break
			}
		}
	}
	return out, nil
}
