package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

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

// BootReconcileError records a failure confined to a single plugin (or to one
// reconcile step) that did not stop the rest of the reconcile.
type BootReconcileError struct {
	PluginID string `json:"plugin_id,omitempty"`
	Step     string `json:"step"`
	Error    string `json:"error"`
}

// BootReconcileResult summarizes actions taken by ReconcileBootCompatibility.
type BootReconcileResult struct {
	CheckedCount   int      `json:"checked_count"`
	DisabledIDs    []string `json:"disabled_ids,omitempty"`
	RestoredIDs    []string `json:"restored_ids,omitempty"`
	AutoUpgraded   []string `json:"auto_upgraded,omitempty"`
	SafeModeStages []string `json:"safe_mode_stages,omitempty"`
	// QuarantinedIDs lists plugins whose stored row could not be decoded and that were
	// parked as disabled_incompatible so the rest of the system ignores them.
	QuarantinedIDs []string `json:"quarantined_ids,omitempty"`
	// AutoUpgradeCandidates lists incompatible plugins with auto_update enabled. They are
	// upgraded out of band by AutoUpgradeIncompatible (network access must never block boot).
	AutoUpgradeCandidates []string `json:"auto_upgrade_candidates,omitempty"`
	// Errors collects per-plugin failures that were tolerated.
	Errors []BootReconcileError `json:"errors,omitempty"`
}

// TolerantPluginLister is an optional Store extension that lists plugins while skipping
// (and reporting) rows that cannot be decoded.
type TolerantPluginLister interface {
	ListPluginsTolerant(ctx context.Context) ([]PluginRecord, []CorruptPluginRow, error)
}

// CorruptPluginQuarantiner is an optional Store extension that parks an undecodable
// plugin row as disabled so nothing depends on it.
type CorruptPluginQuarantiner interface {
	QuarantineCorruptPlugin(ctx context.Context, pluginID, reason string) (bool, error)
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
//
// The reconcile is fault tolerant: a failure (or panic) while handling one plugin is
// recorded in BootReconcileResult.Errors and the remaining plugins are still processed.
// It never touches the network; auto-upgrades are deferred to AutoUpgradeIncompatible.
// A non-nil error is returned only when the plugin list itself cannot be read.
func (s *Service) ReconcileBootCompatibility(ctx context.Context, core contracts.CoreContracts, hooks CompatReconcileHooks) (BootReconcileResult, error) {
	if s == nil || s.store == nil {
		return BootReconcileResult{}, ErrNilStore
	}
	cs, err := s.compat()
	if err != nil {
		return BootReconcileResult{}, err
	}

	var res BootReconcileResult
	plugins, corrupt, err := s.listPluginsTolerant(ctx)
	if err != nil {
		return BootReconcileResult{}, err
	}
	res.CheckedCount = len(plugins)
	var changedIDs []string
	for _, c := range corrupt {
		res.Errors = append(res.Errors, BootReconcileError{PluginID: c.PluginID, Step: "decode", Error: errString(c.Err)})
		if q, ok := s.store.(CorruptPluginQuarantiner); ok && c.PluginID != "" {
			moved, qErr := q.QuarantineCorruptPlugin(ctx, c.PluginID, "corrupt_record: "+errString(c.Err))
			if qErr != nil {
				res.Errors = append(res.Errors, BootReconcileError{PluginID: c.PluginID, Step: "quarantine", Error: qErr.Error()})
				continue
			}
			if moved {
				changedIDs = append(changedIDs, c.PluginID)
			}
			res.QuarantinedIDs = append(res.QuarantinedIDs, c.PluginID)
		}
	}

	safeModeStageSet := make(map[string]struct{})
	for _, p := range plugins {
		pluginErr := s.runIsolated(func() error {
			return s.reconcileOnePlugin(ctx, cs, core, hooks, p, &res, &changedIDs, safeModeStageSet)
		})
		if pluginErr != nil {
			res.Errors = append(res.Errors, BootReconcileError{PluginID: p.ID, Step: "reconcile", Error: pluginErr.Error()})
		}
	}

	if err := s.runIsolated(func() error { return clearUnusedSafeModes(ctx, s.store, cs, hooks) }); err != nil {
		res.Errors = append(res.Errors, BootReconcileError{Step: "clear_safe_modes", Error: err.Error()})
	}

	// Backfill per-plugin OAuth client_credentials for any enabled plugin missing
	// oauth_client_id or oauth_client_secret_encrypted.
	refreshed, _, listErr := s.listPluginsTolerant(ctx)
	if listErr == nil {
		for _, p := range refreshed {
			if !p.Enabled || IsLocalAppID(p.ID) {
				// 声明式应用没有进程也不调用 API，不需要 OAuth 客户端。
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
			var minted bool
			bindErr := s.runIsolated(func() error {
				var e error
				_, minted, e = s.ensureOAuthCredentials(ctx, p, scopes)
				return e
			})
			if bindErr != nil {
				res.Errors = append(res.Errors, BootReconcileError{PluginID: p.ID, Step: "oauth_backfill", Error: bindErr.Error()})
				continue
			}
			if minted && !slices.Contains(changedIDs, p.ID) {
				changedIDs = append(changedIDs, p.ID)
			}
		}
	}

	slices.Sort(res.DisabledIDs)
	slices.Sort(res.RestoredIDs)
	slices.Sort(res.AutoUpgraded)
	slices.Sort(res.SafeModeStages)
	slices.Sort(res.QuarantinedIDs)
	slices.Sort(res.AutoUpgradeCandidates)

	if len(changedIDs) > 0 && hooks != nil {
		_ = s.runIsolated(func() error { return hooks.OnPluginsChanged(ctx, changedIDs) })
	}
	return res, nil
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// runIsolated runs fn and converts a panic into an error so one misbehaving plugin
// (or hook callback) cannot abort the whole reconcile.
func (s *Service) runIsolated(fn func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("plugin: panic during reconcile: %v", r)
		}
	}()
	return fn()
}

// listPluginsTolerant lists plugins, skipping undecodable rows when the store supports it.
func (s *Service) listPluginsTolerant(ctx context.Context) ([]PluginRecord, []CorruptPluginRow, error) {
	return listPluginsTolerant(ctx, s.store)
}

// listPluginsTolerant lists plugins through store, skipping (and reporting) rows that
// cannot be decoded when the store supports it.
func listPluginsTolerant(ctx context.Context, store Store) ([]PluginRecord, []CorruptPluginRow, error) {
	if tl, ok := store.(TolerantPluginLister); ok {
		return tl.ListPluginsTolerant(ctx)
	}
	plugins, err := store.ListPlugins(ctx)
	return plugins, nil, err
}

func (s *Service) reconcileOnePlugin(ctx context.Context, cs CompatStore, core contracts.CoreContracts, hooks CompatReconcileHooks, p PluginRecord, res *BootReconcileResult, changedIDs *[]string, safeModeStageSet map[string]struct{}) error {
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
			return err
		}

		res.DisabledIDs = append(res.DisabledIDs, p.ID)
		*changedIDs = append(*changedIDs, p.ID)
		if p.AutoUpdate {
			res.AutoUpgradeCandidates = append(res.AutoUpgradeCandidates, p.ID)
		}

		var firstErr error
		for _, h := range p.ApprovedHooks {
			if h.SecurityCritical && h.FailPolicy == FailPolicyClosed {
				reasonBytes, _ := json.Marshal(map[string]any{
					"plugin_id":        p.ID,
					"plugin_version":   p.Version,
					"core_version":     core.UrmailVersion,
					"failed_contracts": report.FailedContracts,
				})
				if err := cs.UpsertHookStageSafeMode(ctx, h.Stage, reasonBytes); err != nil {
					if firstErr == nil {
						firstErr = err
					}
					continue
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
		return firstErr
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
				return err
			}
			res.RestoredIDs = append(res.RestoredIDs, p.ID)
			*changedIDs = append(*changedIDs, p.ID)

			if hooks != nil {
				_ = hooks.ResolveAlert(ctx, "plugin_incompatible:"+p.ID)
				_ = hooks.WriteAuditLog(ctx, "plugin.auto_restored_compatible", p.ID, map[string]any{
					"version":      p.Version,
					"core_version": core.UrmailVersion,
				})
			}
		}
	}
	return nil
}

// AutoUpgradeIncompatible tries to replace the given incompatible plugins (typically
// BootReconcileResult.AutoUpgradeCandidates) with a compatible catalog release (D-E14).
// It may use the network through hooks (CompatAutoUpdateHooks) and is therefore meant to
// run in the background, never on the startup critical path. Each plugin is handled in
// isolation with its own timeout; failures are collected in the result.
func (s *Service) AutoUpgradeIncompatible(ctx context.Context, core contracts.CoreContracts, hooks CompatReconcileHooks, pluginIDs []string, perPluginTimeout time.Duration) BootReconcileResult {
	var res BootReconcileResult
	if s == nil || s.store == nil || hooks == nil {
		return res
	}
	auHooks, ok := hooks.(CompatAutoUpdateHooks)
	if !ok {
		return res
	}
	if perPluginTimeout <= 0 {
		perPluginTimeout = 30 * time.Second
	}
	var changedIDs []string
	for _, id := range pluginIDs {
		if ctx.Err() != nil {
			res.Errors = append(res.Errors, BootReconcileError{PluginID: id, Step: "auto_upgrade", Error: ctx.Err().Error()})
			break
		}
		pluginCtx, cancel := context.WithTimeout(ctx, perPluginTimeout)
		err := s.runIsolated(func() error {
			return s.autoUpgradeOne(pluginCtx, core, hooks, auHooks, id, &res, &changedIDs)
		})
		cancel()
		if err != nil {
			res.Errors = append(res.Errors, BootReconcileError{PluginID: id, Step: "auto_upgrade", Error: err.Error()})
		}
	}
	slices.Sort(res.AutoUpgraded)
	if len(changedIDs) > 0 {
		_ = s.runIsolated(func() error { return hooks.OnPluginsChanged(ctx, changedIDs) })
	}
	return res
}

func (s *Service) autoUpgradeOne(ctx context.Context, core contracts.CoreContracts, hooks CompatReconcileHooks, auHooks CompatAutoUpdateHooks, id string, res *BootReconcileResult, changedIDs *[]string) error {
	p, err := s.store.GetPlugin(ctx, id)
	if err != nil {
		return err
	}
	if !p.AutoUpdate || p.Status != StatusDisabledIncompatible || !p.WasEnabledBeforeIncompat {
		return nil
	}
	archiveBytes, newVersion, found, fetchErr := auHooks.FindAndFetchCompatibleUpdate(ctx, p, core)
	if fetchErr != nil {
		return fetchErr
	}
	if !found || len(archiveBytes) == 0 {
		return nil
	}
	if _, err := s.installPackageWithCore(ctx, archiveBytes, InstallPackageOptions{AllowUnsigned: false}, core); err != nil {
		return err
	}
	updated, err := s.store.GetPlugin(ctx, p.ID)
	if err != nil {
		return err
	}
	switch updated.Status {
	case StatusReadyToRestore:
		if _, err := s.restorePluginWithCore(ctx, p.ID, false, nil, nil, nil, core); err != nil {
			return err
		}
		res.AutoUpgraded = append(res.AutoUpgraded, p.ID)
		*changedIDs = append(*changedIDs, p.ID)
		_ = hooks.ResolveAlert(ctx, "plugin_incompatible:"+p.ID)
		_ = hooks.WriteAuditLog(ctx, "plugin.auto_upgraded", p.ID, map[string]any{
			"from_version": p.Version,
			"to_version":   newVersion,
			"core_version": core.UrmailVersion,
		})
	case StatusPendingReapproval:
		*changedIDs = append(*changedIDs, p.ID)
		_ = hooks.UpsertAlert(ctx, "plugin_pending_reapproval:"+p.ID, "warning",
			fmt.Sprintf("Plugin %s (%s -> %s) requires re-approval after auto-upgrade due to expanded permissions", p.ID, p.Version, newVersion),
			map[string]any{"plugin_id": p.ID, "from_version": p.Version, "to_version": newVersion, "core_version": core.UrmailVersion},
		)
		_ = hooks.WriteAuditLog(ctx, "plugin.auto_upgrade_pending_reapproval", p.ID, map[string]any{
			"from_version": p.Version,
			"to_version":   newVersion,
			"core_version": core.UrmailVersion,
		})
	}
	return nil
}

// RestorePlugin restores a plugin from disabled_incompatible, ready_to_restore, or
// pending_reapproval after verifying compatibility and permission approval.
func (s *Service) RestorePlugin(ctx context.Context, pluginID string, approveExpanded bool, approvedScopes, approvedHosts, approvedHostCaps []string) (PluginRecord, error) {
	if IsLocalAppID(pluginID) {
		return PluginRecord{}, ErrDeclarativeManaged
	}
	return s.restorePluginWithCore(ctx, pluginID, approveExpanded, approvedScopes, approvedHosts, approvedHostCaps, s.CoreContractsCtx(ctx))
}

func (s *Service) restorePluginWithCore(ctx context.Context, pluginID string, approveExpanded bool, approvedScopes, approvedHosts, approvedHostCaps []string, core contracts.CoreContracts) (PluginRecord, error) {
	return s.restorePluginPinned(ctx, pluginID, "", approveExpanded, approvedScopes, approvedHosts, approvedHostCaps, core)
}

// restorePluginPinned 与 restorePluginWithCore 相同；pinVersion 非空时，目标版本（暂存版本，没有暂存则当前版本）
// 必须恰为 pinVersion，否则拒绝。声明式批准用它把「管理员核对过摘要的那一版」与「实际被批准启用的那一版」
// 钉在一起：核对摘要与激活之间如果有人暂存了另一个版本，批准不会落到未经核对的版本上。
func (s *Service) restorePluginPinned(ctx context.Context, pluginID, pinVersion string, approveExpanded bool, approvedScopes, approvedHosts, approvedHostCaps []string, core contracts.CoreContracts) (PluginRecord, error) {
	vs, err := s.v2()
	if err != nil {
		return PluginRecord{}, err
	}
	cs, err := s.compat()
	if err != nil {
		return PluginRecord{}, err
	}
	if !IsValidAppID(pluginID) {
		return PluginRecord{}, fmt.Errorf("%w: invalid plugin id %q", ErrInvalidManifest, pluginID)
	}

	p, err := vs.GetPluginV2(ctx, pluginID)
	if err != nil {
		return PluginRecord{}, err
	}

	if err := s.ensurePublisherNotRevoked(ctx, vs, p.Publisher); err != nil {
		return PluginRecord{}, err
	}

	targetManifest := p.Manifest
	stagedVersion := p.stagedVersionOf()
	hasStagedVersion := stagedVersion != ""
	if pinVersion != "" {
		target := p.Version
		if hasStagedVersion {
			target = stagedVersion
		}
		if target != pinVersion {
			return PluginRecord{}, fmt.Errorf("%w: the pending version changed from %s to %s since the digest was checked", ErrDeclarativeDigestMismatch, pinVersion, target)
		}
	}
	if hasStagedVersion {
		stagedPkg, pkgErr := vs.GetPackage(ctx, pluginID, stagedVersion)
		if pkgErr != nil {
			return PluginRecord{}, fmt.Errorf("plugin: staged version %s of %q: %w", stagedVersion, pluginID, pkgErr)
		}
		if err := s.ensurePublisherNotRevoked(ctx, vs, stagedPkg.Publisher); err != nil {
			return PluginRecord{}, err
		}
		targetManifest = stagedPkg.Manifest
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

	allDeclaredScopes := make([]string, 0, len(targetManifest.Scopes)+len(targetManifest.DelegatedScopes))
	allDeclaredScopes = append(allDeclaredScopes, targetManifest.Scopes...)
	allDeclaredScopes = append(allDeclaredScopes, targetManifest.DelegatedScopes...)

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
		if containsString(targetManifest.AllowedHosts, "*") {
			effHosts = filterValidHostPatterns(approvedHosts)
		} else {
			effHosts = intersectStringSlice(targetManifest.AllowedHosts, approvedHosts)
		}
	case approveExpanded:
		effHosts = slices.Clone(targetManifest.AllowedHosts)
	default:
		effHosts = slices.Clone(p.ApprovedHosts)
	}

	declaredHostCaps := slices.Clone(targetManifest.HostCapabilities)
	var effHostCaps []string
	if len(approvedHostCaps) > 0 {
		effHostCaps = intersectStringSlice(declaredHostCaps, approvedHostCaps)
	} else {
		effHostCaps = slices.Clone(declaredHostCaps)
	}

	// Hook approval is never widened implicitly: an explicit approveExpanded approves
	// everything the (new) manifest declares, otherwise only hooks that still fit inside
	// the previously approved set are re-activated.
	var effHooks []HookManifest
	var effBackendHooks []BackendHookManifest
	if approveExpanded {
		effHooks = slices.Clone(targetManifest.Hooks)
		effBackendHooks = slices.Clone(targetManifest.BackendHooks)
	} else {
		effHooks = effectiveApprovedHooks(targetManifest.Hooks, p.ApprovedHooks)
		effBackendHooks = effectiveApprovedBackendHooks(targetManifest.BackendHooks, p.ApprovedBackendHooks)
	}

	unlock := s.lockPlugin(pluginID)
	defer unlock()
	// 支持 dry-run 的对账器先只读校验、激活落库后再提交对账（激活竞争失败时集合定义不变）；
	// 否则保持先对账再激活，对账失败即拒绝。
	reconciled, err := s.validateOrReconcileCollections(ctx, targetManifest)
	if err != nil {
		return PluginRecord{}, err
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
		ApprovedHooks:             effHooks,
		ApprovedBackendHooks:      effBackendHooks,
		UpdateApprovedPermissions: true,
		SyncSubscriptionsAndHooks: true,
		ActivateStagedVersion:     stagedVersion,
		ExpectedActiveVersion:     p.ActiveVersion,
	})
	if err != nil {
		return PluginRecord{}, err
	}
	if !reconciled {
		if err := s.reconcileCollections(ctx, targetManifest); err != nil {
			return updated, err
		}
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
	return contracts.PermissionSnapshot{
		Scopes:           intersectStringSlice(p.Manifest.Scopes, p.ApprovedScopes),
		DelegatedScopes:  intersectStringSlice(p.Manifest.DelegatedScopes, p.ApprovedScopes),
		HostCapabilities: slices.Clone(p.ApprovedHostCapabilities),
		AllowedHosts:     slices.Clone(p.ApprovedHosts),
		Routes:           routeSnapshotEntries(p.Manifest.Routes),
		ProviderAccess:   p.Manifest.Providers.AccessEntries(p.Manifest.DeclaredEvents()),
		Hooks:            toHookCompatSpecs(p.ApprovedHooks),
		BackendHooks:     toBackendHookSpecs(p.ApprovedBackendHooks),
		PublishedEvents:  publishedEventSnapshotEntries(p.Manifest),
		Provides:         extensionProvides(p.Manifest),
		Requires:         slices.Clone(p.Manifest.Requires),
		Collections:      declarativeCollections(p.Manifest),
		DeclarativeOps:   declarativeOps(p.Manifest),
	}
}

func clearUnusedSafeModes(ctx context.Context, store Store, cs CompatStore, hooks CompatReconcileHooks) error {
	stages, err := cs.ListHookStageSafeModes(ctx)
	if err != nil || len(stages) == 0 {
		return err
	}
	// A corrupt row must not abort the cleanup: it is skipped (it was quarantined as
	// disabled by the boot reconcile and its hooks cannot be evaluated anyway).
	plugins, _, err := listPluginsTolerant(ctx, store)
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
