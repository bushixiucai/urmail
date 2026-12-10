package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

// CompatReconcileHooks provides optional callbacks for alerting, audit logging,
// and runtime reload notifications during boot compatibility reconciliation.
type CompatReconcileHooks interface {
	UpsertAlert(ctx context.Context, alertKey, severity, summary string, details any) error
	ResolveAlert(ctx context.Context, alertKey string) error
	WriteAuditLog(ctx context.Context, action, targetID string, details any) error
	OnPluginsChanged(ctx context.Context, pluginIDs []string) error
}

// CompatAutoUpdateHooks is an optional extension of CompatReconcileHooks that
// fetches compatible updates for plugins with auto_update enabled during boot reconciliation (D-E14).
type CompatAutoUpdateHooks interface {
	FindAndFetchCompatibleUpdate(ctx context.Context, pl PluginRecord, core contracts.CoreContracts) (archiveBytes []byte, newVersion string, found bool, err error)
}

// BootReconcileResult summarizes actions taken by ReconcileBootCompatibility.
type BootReconcileResult struct {
	CheckedCount   int      `json:"checked_count"`
	DisabledIDs    []string `json:"disabled_ids,omitempty"`
	RestoredIDs    []string `json:"restored_ids,omitempty"`
	AutoUpgraded   []string `json:"auto_upgraded,omitempty"`
	SafeModeStages []string `json:"safe_mode_stages,omitempty"`
}

// ReconcileBootCompatibility implements Check 2:
//  1. Evaluates all enabled plugins against core; disables incompatible ones,
//     records incompatible_reason and was_enabled_before_incompat=true, and
//     activates hook_stage_safe_mode (D-E11) for any security_critical + fail-closed
//     approved hooks.
//  2. Reverse check on core downgrade/rollback: re-evaluates plugins in
//     disabled_incompatible with was_enabled_before_incompat=true; if compatible
//     and no permission expansion occurred vs approved permissions, auto-restores them
//     and clears unused hook_stage_safe_mode entries.
func (s *Service) ReconcileBootCompatibility(ctx context.Context, core contracts.CoreContracts, hooks CompatReconcileHooks) (BootReconcileResult, error) {
	if s == nil || s.store == nil {
		return BootReconcileResult{}, ErrNilStore
	}
	cs, err := s.compat()
	if err != nil {
		return BootReconcileResult{}, err
	}

	plugins, err := s.store.ListPlugins(ctx)
	if err != nil {
		return BootReconcileResult{}, err
	}

	var res BootReconcileResult
	res.CheckedCount = len(plugins)
	var changedIDs []string
	safeModeStageSet := make(map[string]struct{})

	for _, p := range plugins {
		report := evaluateManifestCompat(core, p.Manifest)

		if p.Enabled && !report.Compatible {
			repCopy := report
			if _, err := cs.SetPluginCompatState(ctx, p.ID, CompatStateUpdate{
				Status:                    StatusDisabledIncompatible,
				Enabled:                   false,
				IncompatibleReason:        &repCopy,
				CheckedCoreVersion:        core.UrmailVersion,
				WasEnabledBeforeIncompat:  true,
				SyncSubscriptionsAndHooks: true,
			}); err != nil {
				return res, err
			}

			if p.AutoUpdate && hooks != nil {
				if auHooks, ok := hooks.(CompatAutoUpdateHooks); ok {
					archiveBytes, newVersion, found, fetchErr := auHooks.FindAndFetchCompatibleUpdate(ctx, p, core)
					if fetchErr == nil && found && len(archiveBytes) > 0 {
						if _, instErr := s.installPackageWithCore(ctx, archiveBytes, InstallPackageOptions{AllowUnsigned: false}, core); instErr == nil {
							if updated, getErr := s.store.GetPlugin(ctx, p.ID); getErr == nil {
								switch updated.Status {
								case StatusReadyToRestore:
									if _, restErr := s.restorePluginWithCore(ctx, p.ID, false, nil, nil, nil, core); restErr == nil {
										res.AutoUpgraded = append(res.AutoUpgraded, p.ID)
										changedIDs = append(changedIDs, p.ID)
										_ = hooks.ResolveAlert(ctx, "plugin_incompatible:"+p.ID)
										_ = hooks.WriteAuditLog(ctx, "plugin.auto_upgraded", p.ID, map[string]any{
											"from_version": p.Version,
											"to_version":   newVersion,
											"core_version": core.UrmailVersion,
										})
										continue
									}
								case StatusPendingReapproval:
									changedIDs = append(changedIDs, p.ID)
									_ = hooks.UpsertAlert(ctx, "plugin_pending_reapproval:"+p.ID, "warning",
										fmt.Sprintf("Plugin %s (%s -> %s) requires re-approval after auto-upgrade due to expanded permissions", p.ID, p.Version, newVersion),
										map[string]any{"plugin_id": p.ID, "from_version": p.Version, "to_version": newVersion, "core_version": core.UrmailVersion},
									)
									_ = hooks.WriteAuditLog(ctx, "plugin.auto_upgrade_pending_reapproval", p.ID, map[string]any{
										"from_version": p.Version,
										"to_version":   newVersion,
										"core_version": core.UrmailVersion,
									})
									continue
								}
							}
						}
					}
				}
			}

			res.DisabledIDs = append(res.DisabledIDs, p.ID)
			changedIDs = append(changedIDs, p.ID)

			for _, h := range p.ApprovedHooks {
				if h.SecurityCritical && h.FailPolicy == FailPolicyClosed {
					reasonBytes, _ := json.Marshal(map[string]any{
						"plugin_id":        p.ID,
						"plugin_version":   p.Version,
						"core_version":     core.UrmailVersion,
						"failed_contracts": report.FailedContracts,
					})
					if err := cs.UpsertHookStageSafeMode(ctx, h.Stage, reasonBytes); err != nil {
						return res, err
					}
					if _, seen := safeModeStageSet[h.Stage]; !seen {
						safeModeStageSet[h.Stage] = struct{}{}
						res.SafeModeStages = append(res.SafeModeStages, h.Stage)
					}
					if hooks != nil {
						_ = hooks.UpsertAlert(ctx, "hook_stage_safe_mode:"+h.Stage, "critical",
							fmt.Sprintf("Hook stage %s entered safe mode after %s was disabled", h.Stage, p.ID),
							map[string]any{"stage": h.Stage, "plugin_id": p.ID, "core_version": core.UrmailVersion},
						)
					}
				}
			}

			if hooks != nil {
				_ = hooks.UpsertAlert(ctx, "plugin_incompatible:"+p.ID, "warning",
					fmt.Sprintf("Plugin %s (%s) disabled: incompatible with core %s", p.ID, p.Version, core.UrmailVersion),
					report,
				)
				_ = hooks.WriteAuditLog(ctx, "plugin.auto_disabled_incompatible", p.ID, map[string]any{
					"version":          p.Version,
					"core_version":     core.UrmailVersion,
					"failed_contracts": report.FailedContracts,
				})
			}
			continue
		}

		if p.Status == StatusDisabledIncompatible && p.WasEnabledBeforeIncompat && report.Compatible {
			diff := contracts.ComputePermissionDiff(ApprovedPermissionSnapshot(p), p.Manifest.PermissionSnapshot())
			if !diff.HasExpansion() {
				if _, err := cs.SetPluginCompatState(ctx, p.ID, CompatStateUpdate{
					Status:                    StatusRunning,
					Enabled:                   true,
					IncompatibleReason:        nil,
					CheckedCoreVersion:        core.UrmailVersion,
					WasEnabledBeforeIncompat:  false,
					SyncSubscriptionsAndHooks: true,
				}); err != nil {
					return res, err
				}
				res.RestoredIDs = append(res.RestoredIDs, p.ID)
				changedIDs = append(changedIDs, p.ID)

				if hooks != nil {
					_ = hooks.ResolveAlert(ctx, "plugin_incompatible:"+p.ID)
					_ = hooks.WriteAuditLog(ctx, "plugin.auto_restored_compatible", p.ID, map[string]any{
						"version":      p.Version,
						"core_version": core.UrmailVersion,
					})
				}
			}
		}
	}

	if err := clearUnusedSafeModes(ctx, s.store, cs, hooks); err != nil {
		return res, err
	}

	// Backfill per-plugin OAuth client_credentials for any enabled plugin missing
	// oauth_client_id or oauth_client_secret_encrypted.
	if refreshed, listErr := s.store.ListPlugins(ctx); listErr == nil {
		for _, p := range refreshed {
			if !p.Enabled {
				continue
			}
			if p.OAuthClientID != "" && p.OAuthClientSecretEncrypted != "" {
				continue
			}
			scopes := slices.Clone(p.ApprovedScopes)
			if len(scopes) == 0 {
				scopes = make([]string, 0, len(p.Manifest.Scopes)+len(p.Manifest.DelegatedScopes))
				scopes = append(scopes, p.Manifest.Scopes...)
				scopes = append(scopes, p.Manifest.DelegatedScopes...)
			}
			if _, minted, bindErr := s.ensureOAuthCredentials(ctx, p, scopes); bindErr == nil && minted {
				if !slices.Contains(changedIDs, p.ID) {
					changedIDs = append(changedIDs, p.ID)
				}
			}
		}
	}

	slices.Sort(res.DisabledIDs)
	slices.Sort(res.RestoredIDs)
	slices.Sort(res.AutoUpgraded)
	slices.Sort(res.SafeModeStages)

	if len(changedIDs) > 0 && hooks != nil {
		_ = hooks.OnPluginsChanged(ctx, changedIDs)
	}
	return res, nil
}

// RestorePlugin restores a plugin from disabled_incompatible, ready_to_restore, or
// pending_reapproval after verifying compatibility and permission approval.
func (s *Service) RestorePlugin(ctx context.Context, pluginID string, approveExpanded bool, approvedScopes, approvedHosts, approvedHostCaps []string) (PluginRecord, error) {
	return s.restorePluginWithCore(ctx, pluginID, approveExpanded, approvedScopes, approvedHosts, approvedHostCaps, s.CoreContracts())
}

func (s *Service) restorePluginWithCore(ctx context.Context, pluginID string, approveExpanded bool, approvedScopes, approvedHosts, approvedHostCaps []string, core contracts.CoreContracts) (PluginRecord, error) {
	vs, err := s.v2()
	if err != nil {
		return PluginRecord{}, err
	}
	cs, err := s.compat()
	if err != nil {
		return PluginRecord{}, err
	}
	if !pluginIDPattern.MatchString(pluginID) {
		return PluginRecord{}, fmt.Errorf("%w: invalid plugin id %q", ErrInvalidManifest, pluginID)
	}

	p, err := vs.GetPluginV2(ctx, pluginID)
	if err != nil {
		return PluginRecord{}, err
	}

	targetManifest := p.Manifest
	hasStagedVersion := p.Version != "" && p.Version != p.ActiveVersion
	if hasStagedVersion {
		if stagedPkg, pkgErr := vs.GetPackage(ctx, pluginID, p.Version); pkgErr == nil {
			targetManifest = stagedPkg.Manifest
		}
	}

	report := evaluateManifestCompat(core, targetManifest)
	if !report.Compatible {
		return PluginRecord{}, &CompatibilityError{
			PluginID: pluginID,
			Report:   report,
		}
	}

	diff := contracts.ComputePermissionDiff(ApprovedPermissionSnapshot(p), targetManifest.PermissionSnapshot())
	if (p.Status == StatusPendingReapproval || diff.HasExpansion()) && !approveExpanded {
		return PluginRecord{}, fmt.Errorf("%w: permission expansion requires approveExpanded=true", ErrPluginNotApproved)
	}

	if hasStagedVersion {
		promoted, rollErr := vs.RollbackPlugin(ctx, pluginID, p.Version)
		if rollErr != nil {
			return PluginRecord{}, rollErr
		}
		p = promoted
	}

	allDeclaredScopes := make([]string, 0, len(p.Manifest.Scopes)+len(p.Manifest.DelegatedScopes))
	allDeclaredScopes = append(allDeclaredScopes, p.Manifest.Scopes...)
	allDeclaredScopes = append(allDeclaredScopes, p.Manifest.DelegatedScopes...)

	var effScopes []string
	switch {
	case len(approvedScopes) > 0:
		effScopes = intersectStringSlice(allDeclaredScopes, approvedScopes)
	case approveExpanded:
		effScopes = slices.Clone(allDeclaredScopes)
	default:
		effScopes = intersectStringSlice(allDeclaredScopes, p.ApprovedScopes)
	}

	var effHosts []string
	switch {
	case len(approvedHosts) > 0:
		if containsString(p.Manifest.AllowedHosts, "*") {
			effHosts = filterValidHostPatterns(approvedHosts)
		} else {
			effHosts = intersectStringSlice(p.Manifest.AllowedHosts, approvedHosts)
		}
	case approveExpanded:
		effHosts = slices.Clone(p.Manifest.AllowedHosts)
	default:
		effHosts = slices.Clone(p.ApprovedHosts)
	}

	declaredHostCaps := p.Manifest.EffectiveHostCapabilities()
	var effHostCaps []string
	if len(approvedHostCaps) > 0 {
		effHostCaps = intersectStringSlice(declaredHostCaps, approvedHostCaps)
	} else {
		effHostCaps = slices.Clone(declaredHostCaps)
	}

	approved := true
	updated, err := cs.SetPluginCompatState(ctx, pluginID, CompatStateUpdate{
		Status:                    StatusRunning,
		Enabled:                   true,
		ApprovedByOperator:        &approved,
		IncompatibleReason:        nil,
		CheckedCoreVersion:        core.UrmailVersion,
		WasEnabledBeforeIncompat:  false,
		ApprovedScopes:            effScopes,
		ApprovedHosts:             effHosts,
		ApprovedHostCapabilities:  effHostCaps,
		ApprovedHooks:             slices.Clone(p.Manifest.Hooks),
		ApprovedBackendHooks:      slices.Clone(p.Manifest.BackendHooks),
		UpdateApprovedPermissions: true,
		SyncSubscriptionsAndHooks: true,
	})
	if err != nil {
		return PluginRecord{}, err
	}

	_ = clearUnusedSafeModes(ctx, s.store, cs, nil)
	return updated, nil
}

// ListHookStageSafeModes returns all hook stages currently in safe mode.
func (s *Service) ListHookStageSafeModes(ctx context.Context) ([]HookStageSafeModeRecord, error) {
	cs, err := s.compat()
	if err != nil {
		return nil, err
	}
	return cs.ListHookStageSafeModes(ctx)
}

// AckHookStageSafeMode records operator acknowledgement of a hook stage safe mode.
func (s *Service) AckHookStageSafeMode(ctx context.Context, stage string, actorUserID int64) error {
	cs, err := s.compat()
	if err != nil {
		return err
	}
	if strings.TrimSpace(stage) == "" {
		return fmt.Errorf("%w: stage is required", ErrInvalidManifest)
	}
	return cs.AckHookStageSafeMode(ctx, stage, actorUserID)
}

// UpgradePreflightCheck evaluates all installed plugins against a planned targetCore
// version and reports compatible plugins, plugins that will be disabled, and any
// stored package versions that are compatible with targetCore.
func (s *Service) UpgradePreflightCheck(ctx context.Context, targetCore contracts.CoreContracts) (UpgradePreflightReport, error) {
	if s == nil || s.store == nil {
		return UpgradePreflightReport{}, ErrNilStore
	}
	plugins, err := s.store.ListPlugins(ctx)
	if err != nil {
		return UpgradePreflightReport{}, err
	}

	out := UpgradePreflightReport{
		TargetVersion: targetCore.UrmailVersion,
	}
	vs, hasV2 := s.v2()

	for _, p := range plugins {
		rep := evaluateManifestCompat(targetCore, p.Manifest)
		item := UpgradePreflightItem{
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
		if hasV2 == nil {
			pkgs, err := vs.ListPackages(ctx, p.ID)
			if err == nil {
				for _, pkg := range pkgs {
					if pkg.Version == p.Version {
						continue
					}
					pkgRep := evaluateManifestCompat(targetCore, pkg.Manifest)
					if pkgRep.Compatible {
						item.AvailableVersion = pkg.Version
						out.AvailableUpdates = append(out.AvailableUpdates, item)
						break
					}
				}
			}
		}
	}
	return out, nil
}

// ApprovedPermissionSnapshot returns the currently approved permission snapshot for p.
func ApprovedPermissionSnapshot(p PluginRecord) contracts.PermissionSnapshot {
	hostCaps := p.ApprovedHostCapabilities
	if len(hostCaps) == 0 && p.ApprovedByOperator {
		hostCaps = p.Manifest.EffectiveHostCapabilities()
	}
	routes := make([]string, 0, len(p.Manifest.Routes))
	for _, r := range p.Manifest.Routes {
		routes = append(routes, r.PathPrefix)
	}
	return contracts.PermissionSnapshot{
		Scopes:           intersectStringSlice(p.Manifest.Scopes, p.ApprovedScopes),
		DelegatedScopes:  intersectStringSlice(p.Manifest.DelegatedScopes, p.ApprovedScopes),
		HostCapabilities: slices.Clone(hostCaps),
		AllowedHosts:     slices.Clone(p.ApprovedHosts),
		Routes:           routes,
		Hooks:            toHookCompatSpecs(p.ApprovedHooks),
	}
}

func clearUnusedSafeModes(ctx context.Context, store Store, cs CompatStore, hooks CompatReconcileHooks) error {
	stages, err := cs.ListHookStageSafeModes(ctx)
	if err != nil || len(stages) == 0 {
		return err
	}
	plugins, err := store.ListPlugins(ctx)
	if err != nil {
		return err
	}
	blockedStages := make(map[string]struct{})
	for _, p := range plugins {
		if p.Status != StatusDisabledIncompatible {
			continue
		}
		for _, h := range p.ApprovedHooks {
			if h.SecurityCritical && h.FailPolicy == FailPolicyClosed {
				blockedStages[h.Stage] = struct{}{}
			}
		}
	}
	for _, sm := range stages {
		if _, stillBlocked := blockedStages[sm.Stage]; !stillBlocked {
			if err := cs.DeleteHookStageSafeMode(ctx, sm.Stage); err != nil {
				return err
			}
			if hooks != nil {
				_ = hooks.ResolveAlert(ctx, "hook_stage_safe_mode:"+sm.Stage)
			}
		}
	}
	return nil
}
