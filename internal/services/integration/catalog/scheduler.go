package catalog

import (
	"context"
	"os"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
)

const (
	// DefaultInitialDelay is the default delay before the first scheduled catalog sync.
	DefaultInitialDelay = 30 * time.Second
	// DefaultSyncInterval is the default interval between periodic catalog syncs.
	DefaultSyncInterval = 6 * time.Hour
	// EnvCatalogSyncInterval overrides the periodic catalog sync interval when set to a positive duration.
	EnvCatalogSyncInterval = "URMAIL_CATALOG_SYNC_INTERVAL"
)

// ActionAuditor records audit events for automated catalog updates.
type ActionAuditor interface {
	LogPluginAction(ctx context.Context, actorUserID, tenantID int64, action, pluginID, digest, authMethod, detail string)
}

// SchedulerConfig configures a periodic catalog sync and safe auto-update Scheduler.
type SchedulerConfig struct {
	InitialDelay time.Duration
	Interval     time.Duration
	Catalog      *Service
	Plugins      *plugin.Service
	Themes       *theme.Service
	Auditor      ActionAuditor
	CoreVersion  string
	BundledDir   string
	Logger       *zap.Logger
}

// Scheduler periodically syncs enabled catalog sources and applies safe auto-updates
// for installed plugins and themes with AutoUpdate enabled.
type Scheduler struct {
	InitialDelay time.Duration
	Interval     time.Duration
	Catalog      *Service
	Plugins      *plugin.Service
	Themes       *theme.Service
	Auditor      ActionAuditor
	CoreVersion  string
	BundledDir   string
	Logger       *zap.Logger
}

// NewScheduler creates a Scheduler with default InitialDelay (30s) and Interval (6h or URMAIL_CATALOG_SYNC_INTERVAL).
func NewScheduler(cfg SchedulerConfig) *Scheduler {
	initialDelay := cfg.InitialDelay
	if initialDelay <= 0 {
		initialDelay = DefaultInitialDelay
	}
	interval := cfg.Interval
	if interval <= 0 {
		interval = parseIntervalFromEnv(DefaultSyncInterval)
	}
	bundledDir := strings.TrimSpace(cfg.BundledDir)
	if bundledDir == "" {
		bundledDir = DefaultBundledDir
	}
	logger := cfg.Logger
	if logger == nil {
		logger = zap.NewNop()
	}
	return &Scheduler{
		InitialDelay: initialDelay,
		Interval:     interval,
		Catalog:      cfg.Catalog,
		Plugins:      cfg.Plugins,
		Themes:       cfg.Themes,
		Auditor:      cfg.Auditor,
		CoreVersion:  cfg.CoreVersion,
		BundledDir:   bundledDir,
		Logger:       logger,
	}
}

func parseIntervalFromEnv(fallback time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(EnvCatalogSyncInterval))
	if raw == "" {
		return fallback
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return fallback
	}
	return d
}

// Run starts the periodic sync and auto-update loop until ctx is canceled.
func (s *Scheduler) Run(ctx context.Context) {
	if s == nil || s.Catalog == nil {
		return
	}
	logger := s.logger()

	if s.InitialDelay > 0 {
		timer := time.NewTimer(s.InitialDelay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}

	if err := s.SyncAndAutoUpdate(ctx); err != nil && ctx.Err() == nil {
		logger.Warn("catalog sync and auto-update pass failed", zap.Error(err))
	}

	interval := s.Interval
	if interval <= 0 {
		interval = DefaultSyncInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := s.SyncAndAutoUpdate(ctx); err != nil && ctx.Err() == nil {
				logger.Warn("catalog sync and auto-update pass failed", zap.Error(err))
			}
		}
	}
}

// SyncAndAutoUpdate syncs all enabled catalog sources and applies eligible same-major,
// zero-permission-expansion auto-updates for plugins and themes with AutoUpdate enabled.
func (s *Scheduler) SyncAndAutoUpdate(ctx context.Context) error {
	if s == nil || s.Catalog == nil {
		return nil
	}
	logger := s.logger()

	sources, err := s.Catalog.ListSources(ctx)
	if err != nil {
		return err
	}
	for _, src := range sources {
		if !src.Enabled {
			continue
		}
		if _, syncErr := s.Catalog.SyncSource(ctx, src.ID); syncErr != nil {
			logger.Warn("catalog source sync failed",
				zap.Int64("source_id", src.ID),
				zap.String("source_name", src.Name),
				zap.Error(syncErr),
			)
		}
	}

	installed, pluginSnaps, err := s.collectAutoUpdateCandidates(ctx)
	if err != nil {
		return err
	}
	if len(installed) == 0 {
		return nil
	}

	core := contracts.CurrentCoreContracts(s.normalizedCoreVersion())
	bundledDir := strings.TrimSpace(s.BundledDir)
	if bundledDir == "" {
		bundledDir = DefaultBundledDir
	}
	updates, err := s.Catalog.AvailableUpdates(ctx, installed, core, bundledDir)
	if err != nil {
		return err
	}

	for _, upd := range updates {
		if !isSafeAutoUpdateVersion(upd.CurrentVersion, upd.Release.Version) {
			continue
		}
		switch upd.Kind {
		case KindPlugin:
			if s.Plugins == nil {
				continue
			}
			approvedSnap, ok := pluginSnaps[upd.ID]
			if !ok {
				continue
			}
			diff := upd.PermissionDiff
			if diff == nil {
				d := contracts.ComputePermissionDiff(approvedSnap, upd.Release.PermissionSnapshot())
				diff = &d
			}
			if diff.HasExpansion() {
				logger.Info("skipping plugin auto-update due to permission expansion",
					zap.String("plugin_id", upd.ID),
					zap.String("current_version", upd.CurrentVersion),
					zap.String("candidate_version", upd.Release.Version),
				)
				continue
			}
			s.applyPluginAutoUpdate(ctx, upd, logger)
		case KindTheme:
			if s.Themes == nil {
				continue
			}
			s.applyThemeAutoUpdate(ctx, upd, logger)
		}
	}
	return nil
}

func (s *Scheduler) collectAutoUpdateCandidates(ctx context.Context) ([]InstalledSummary, map[string]contracts.PermissionSnapshot, error) {
	var installed []InstalledSummary
	pluginSnaps := make(map[string]contracts.PermissionSnapshot)

	if s.Plugins != nil {
		plugins, err := s.Plugins.ListPlugins(ctx)
		if err != nil {
			return nil, nil, err
		}
		for _, pl := range plugins {
			if !pl.AutoUpdate {
				continue
			}
			ver := strings.TrimSpace(pl.ActiveVersion)
			if ver == "" {
				ver = strings.TrimSpace(pl.Version)
			}
			snap := plugin.ApprovedPermissionSnapshot(pl)
			pluginSnaps[pl.ID] = snap
			installed = append(installed, InstalledSummary{
				ID:           pl.ID,
				Kind:         KindPlugin,
				Version:      ver,
				Incompatible: pl.Status == plugin.StatusDisabledIncompatible,
				Permissions:  &snap,
			})
		}
	}

	if s.Themes != nil {
		themes, err := s.Themes.ListThemes(ctx)
		if err != nil {
			return nil, nil, err
		}
		for _, th := range themes {
			if !th.AutoUpdate || th.IsBuiltin {
				continue
			}
			installed = append(installed, InstalledSummary{
				ID:           th.ID,
				Kind:         KindTheme,
				Version:      th.ActiveVersion,
				Incompatible: th.Status == theme.StatusDisabledIncompatible,
			})
		}
	}

	return installed, pluginSnaps, nil
}

func (s *Scheduler) applyPluginAutoUpdate(ctx context.Context, upd AvailableUpdate, logger *zap.Logger) {
	archiveBytes, err := s.Catalog.DownloadRelease(ctx, upd.Release)
	if err != nil {
		logger.Warn("failed to download plugin auto-update",
			zap.String("plugin_id", upd.ID),
			zap.String("version", upd.Release.Version),
			zap.Error(err),
		)
		return
	}
	pkg, err := s.Plugins.InstallPackageWithOptions(ctx, archiveBytes, plugin.InstallPackageOptions{
		AllowUnsigned:   false,
		InstallSource:   "catalog",
		RejectDowngrade: true,
	})
	if err != nil {
		logger.Warn("failed to install plugin auto-update",
			zap.String("plugin_id", upd.ID),
			zap.String("version", upd.Release.Version),
			zap.Error(err),
		)
		return
	}
	if s.Auditor != nil {
		s.Auditor.LogPluginAction(ctx, 0, 1, "plugin_auto_update", pkg.PluginID, pkg.Digest, "system:catalog-scheduler", pkg.Version)
	}
}

func (s *Scheduler) applyThemeAutoUpdate(ctx context.Context, upd AvailableUpdate, logger *zap.Logger) {
	archiveBytes, err := s.Catalog.DownloadRelease(ctx, upd.Release)
	if err != nil {
		logger.Warn("failed to download theme auto-update",
			zap.String("theme_id", upd.ID),
			zap.String("version", upd.Release.Version),
			zap.Error(err),
		)
		return
	}
	pkg, err := s.Themes.InstallPackageWithOptions(ctx, archiveBytes, theme.InstallPackageOptions{
		AllowUnsigned:   false,
		InstallSource:   "catalog",
		RejectDowngrade: true,
	})
	if err != nil {
		logger.Warn("failed to install theme auto-update",
			zap.String("theme_id", upd.ID),
			zap.String("version", upd.Release.Version),
			zap.Error(err),
		)
		return
	}
	if s.Auditor != nil {
		s.Auditor.LogPluginAction(ctx, 0, 1, "theme_auto_update", pkg.ThemeID, pkg.Digest, "system:catalog-scheduler", pkg.Version)
	}
}

func isSafeAutoUpdateVersion(currentVer, candidateVer string) bool {
	curSV, err := contracts.ParseSemVer(currentVer)
	if err != nil {
		return false
	}
	candSV, err := contracts.ParseSemVer(candidateVer)
	if err != nil {
		return false
	}
	return contracts.CompareSemVer(candSV, curSV) > 0 && candSV.Major == curSV.Major
}

func (s *Scheduler) normalizedCoreVersion() string {
	v := strings.TrimSpace(strings.TrimPrefix(s.CoreVersion, "v"))
	if v == "" || v == "dev" {
		return "1.0.0"
	}
	if _, err := contracts.ParseSemVer(v); err != nil {
		return "1.0.0"
	}
	return v
}

func (s *Scheduler) logger() *zap.Logger {
	if s != nil && s.Logger != nil {
		return s.Logger
	}
	return zap.NewNop()
}
