package plugin

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

func TestBackendHooksExpandedComparesEveryField(t *testing.T) {
	base := BackendHookManifest{Hook: "mail.message.render_meta", Type: "filter", Priority: 20, TimeoutMS: 300}
	cases := []struct {
		name string
		next BackendHookManifest
		want bool
	}{
		{"identical", base, false},
		{"lower timeout", BackendHookManifest{Hook: base.Hook, Type: "filter", Priority: 20, TimeoutMS: 100}, false},
		{"longer timeout", BackendHookManifest{Hook: base.Hook, Type: "filter", Priority: 20, TimeoutMS: 400}, true},
		{"priority changed", BackendHookManifest{Hook: base.Hook, Type: "filter", Priority: 5, TimeoutMS: 300}, true},
		{"became fail-closed", BackendHookManifest{Hook: base.Hook, Type: "filter", Priority: 20, TimeoutMS: 300, FailPolicy: FailPolicyClosed, SecurityCritical: true}, true},
		{"became security critical", BackendHookManifest{Hook: base.Hook, Type: "filter", Priority: 20, TimeoutMS: 300, SecurityCritical: true}, true},
		{"type changed", BackendHookManifest{Hook: base.Hook, Type: "action", Priority: 20, TimeoutMS: 300}, true},
		{"new hook", BackendHookManifest{Hook: "mail.compose.subject", Type: "filter", Priority: 20, TimeoutMS: 300}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := backendHooksExpanded([]BackendHookManifest{base}, []BackendHookManifest{tc.next}); got != tc.want {
				t.Fatalf("backendHooksExpanded = %v, want %v", got, tc.want)
			}
		})
	}
	if backendHooksExpanded(nil, nil) {
		t.Fatal("no hooks must never count as expansion")
	}
	// Default timeout (0) is normalized, so spelling the default out is not an expansion.
	if backendHooksExpanded(
		[]BackendHookManifest{{Hook: "h.x", Type: "filter"}},
		[]BackendHookManifest{{Hook: "h.x", Type: "filter", TimeoutMS: DefaultBackendHookTimeoutMS}},
	) {
		t.Fatal("explicit default timeout must not be an expansion")
	}
}

func TestPermissionSnapshotDiffFlagsBackendHookElevation(t *testing.T) {
	old := Manifest{BackendHooks: []BackendHookManifest{{Hook: "h.x", Type: "filter", Priority: 10, TimeoutMS: 200}}}
	for name, next := range map[string]BackendHookManifest{
		"priority":          {Hook: "h.x", Type: "filter", Priority: 1, TimeoutMS: 200},
		"timeout":           {Hook: "h.x", Type: "filter", Priority: 10, TimeoutMS: 900},
		"security_critical": {Hook: "h.x", Type: "filter", Priority: 10, TimeoutMS: 200, SecurityCritical: true},
		"fail_closed":       {Hook: "h.x", Type: "filter", Priority: 10, TimeoutMS: 200, FailPolicy: FailPolicyClosed, SecurityCritical: true},
	} {
		t.Run(name, func(t *testing.T) {
			diff := contracts.ComputePermissionDiff(old.PermissionSnapshot(), Manifest{BackendHooks: []BackendHookManifest{next}}.PermissionSnapshot())
			if !diff.HasExpansion() {
				t.Fatalf("expected snapshot diff to flag %s change", name)
			}
		})
	}
	same := contracts.ComputePermissionDiff(old.PermissionSnapshot(), old.PermissionSnapshot())
	if same.HasExpansion() {
		t.Fatalf("identical snapshots must not expand: %+v", same)
	}
}

const v4HookPluginManifest = `{"schema_version": 4, 
	"kind": "plugin",
	"id": "hook-plug",
	"name": "Hook Plug",
	"version": "%s",
	"publisher": "partner-pub",
	"compatibility": {"core_sdk": "^2.0.0", "host_abi": "^2.0.0", "host_api": "^1.0.0", "urmail_version": ">=1.0.0"},
	"scopes": ["ops:read"],
	"events": [],
	"hooks": [
		{"stage": "smtp.inbound@1", "priority": 10, "timeout_ms": 500, "fail_policy": "fail-closed", "security_critical": true}
	],
	"backend_hooks": [
		{"hook": "mail.message.render_meta", "type": "filter", "priority": 20, "timeout_ms": 300}
	],
	"config_schema": {"type": "object"}
}`

func v4HookArchive(t *testing.T, version string) []byte {
	t.Helper()
	return packV3TestArchive(t, fmt.Sprintf(v4HookPluginManifest, version))
}

func newHookTestService(t *testing.T) (*Service, *memoryStore) {
	t.Helper()
	store := newMemoryStore()
	svc, err := NewService(store, &fakeBinder{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	svc.SetCoreVersion("2.0.0")
	return svc, store
}

func TestEnableApprovesOnlyOperatorSelectedHooks(t *testing.T) {
	ctx := context.Background()
	svc, _ := newHookTestService(t)
	if _, err := svc.InstallPackage(ctx, v4HookArchive(t, "1.0.0"), true); err != nil {
		t.Fatalf("InstallPackage: %v", err)
	}

	// The operator approves the stage hook and the backend filter explicitly.
	rec, err := svc.EnablePluginWithOptions(ctx, "hook-plug", EnablePluginOptions{
		ApprovedScopes: []string{"ops:read"},
		ApprovedHooks:  []HookManifest{{Stage: "smtp.inbound@1"}},
		ApprovedBackendHooks: []BackendHookManifest{
			{Hook: "mail.message.render_meta", Type: "filter"},
		},
	})
	if err != nil {
		t.Fatalf("EnablePluginWithOptions: %v", err)
	}
	if len(rec.ApprovedHooks) != 1 || rec.ApprovedHooks[0].Stage != "smtp.inbound@1" {
		t.Fatalf("approved stage hooks = %+v", rec.ApprovedHooks)
	}
	if len(rec.ApprovedBackendHooks) != 1 || rec.ApprovedBackendHooks[0].Hook != "mail.message.render_meta" {
		t.Fatalf("approved backend hooks must be the operator selection only, got %+v", rec.ApprovedBackendHooks)
	}

	// Disable and re-enable without an explicit list: the previous narrowing is kept.
	if _, err := svc.DisablePlugin(ctx, "hook-plug"); err != nil {
		t.Fatalf("DisablePlugin: %v", err)
	}
	again, err := svc.EnablePlugin(ctx, "hook-plug", []string{"ops:read"}, nil)
	if err != nil {
		t.Fatalf("re-enable: %v", err)
	}
	if len(again.ApprovedBackendHooks) != 1 || again.ApprovedBackendHooks[0].Hook != "mail.message.render_meta" {
		t.Fatalf("re-enable must not widen backend hook approval, got %+v", again.ApprovedBackendHooks)
	}

	// An explicit empty list approves nothing.
	if _, err := svc.DisablePlugin(ctx, "hook-plug"); err != nil {
		t.Fatalf("DisablePlugin: %v", err)
	}
	none, err := svc.EnablePluginWithOptions(ctx, "hook-plug", EnablePluginOptions{
		ApprovedScopes:       []string{"ops:read"},
		ApprovedHooks:        []HookManifest{},
		ApprovedBackendHooks: []BackendHookManifest{},
	})
	if err != nil {
		t.Fatalf("enable with empty approvals: %v", err)
	}
	if len(none.ApprovedHooks) != 0 || len(none.ApprovedBackendHooks) != 0 {
		t.Fatalf("explicit empty lists must approve nothing, got hooks=%+v backend=%+v", none.ApprovedHooks, none.ApprovedBackendHooks)
	}
}

func TestLiveUpgradeWithEnlargedBackendHookRequiresReapproval(t *testing.T) {
	ctx := context.Background()
	svc, _ := newHookTestService(t)
	if _, err := svc.InstallPackage(ctx, v4HookArchive(t, "1.0.0"), true); err != nil {
		t.Fatalf("InstallPackage v1: %v", err)
	}
	if _, err := svc.EnablePlugin(ctx, "hook-plug", []string{"ops:read"}, nil); err != nil {
		t.Fatalf("EnablePlugin: %v", err)
	}

	// Same hooks, same fields: seamless live upgrade.
	if _, err := svc.InstallPackage(ctx, v4HookArchive(t, "1.1.0"), true); err != nil {
		t.Fatalf("InstallPackage v1.1: %v", err)
	}
	p, _ := svc.GetPlugin(ctx, "hook-plug")
	if !p.Enabled || p.Status != StatusRunning {
		t.Fatalf("identical hooks must upgrade in place, got %+v", p)
	}

	// Raising a backend hook timeout enlarges the approved envelope.
	enlarged := packV3TestArchive(t, `{"schema_version": 4, 
		"kind": "plugin", "id": "hook-plug", "name": "Hook Plug", "version": "1.2.0",
		"publisher": "partner-pub",
		"compatibility": {"core_sdk": "^2.0.0", "host_abi": "^2.0.0", "host_api": "^1.0.0", "urmail_version": ">=1.0.0"},
		"scopes": ["ops:read"], "events": [],
		"hooks": [{"stage": "smtp.inbound@1", "priority": 10, "timeout_ms": 500, "fail_policy": "fail-closed", "security_critical": true}],
		"backend_hooks": [
			{"hook": "mail.message.render_meta", "type": "filter", "priority": 20, "timeout_ms": 900}
		],
		"config_schema": {"type": "object"}
	}`)
	if _, err := svc.InstallPackage(ctx, enlarged, true); err != nil {
		t.Fatalf("InstallPackage enlarged: %v", err)
	}
	p, _ = svc.GetPlugin(ctx, "hook-plug")
	// The previously approved version keeps running while the upgrade waits for approval.
	if !p.Enabled || p.Status != StatusPendingReapproval {
		t.Fatalf("enlarged backend hook must require re-approval and keep the old version enabled, got enabled=%v status=%s", p.Enabled, p.Status)
	}
}

func TestEffectiveApprovedHooksDropsElevatedAndUnapproved(t *testing.T) {
	approved := []HookManifest{{Stage: "smtp.inbound@1", Priority: 10, TimeoutMS: 500}}
	declared := []HookManifest{
		{Stage: "smtp.inbound@1", Priority: 10, TimeoutMS: 500},
		{Stage: "smtp.submission@1", Priority: 10, TimeoutMS: 500},
	}
	got := effectiveApprovedHooks(declared, approved)
	if len(got) != 1 || got[0].Stage != "smtp.inbound@1" {
		t.Fatalf("unapproved stage must be dropped, got %+v", got)
	}
	elevated := []HookManifest{{Stage: "smtp.inbound@1", Priority: 10, TimeoutMS: 500, FailPolicy: FailPolicyClosed, SecurityCritical: true}}
	if got := effectiveApprovedHooks(elevated, approved); len(got) != 0 {
		t.Fatalf("elevated hook must not be activated without re-approval, got %+v", got)
	}
}

// revokingBinder records OAuth client revocations.
type revokingBinder struct {
	fakeBinder
	rmu     sync.Mutex
	revoked []string
	failFor map[string]error
}

func (b *revokingBinder) RevokeClient(_ context.Context, clientID string) error {
	b.rmu.Lock()
	defer b.rmu.Unlock()
	if err := b.failFor[clientID]; err != nil {
		return err
	}
	b.revoked = append(b.revoked, clientID)
	return nil
}

func TestDisableAndUninstallRevokeOAuthClient(t *testing.T) {
	ctx := context.Background()
	store := newMemoryStore()
	binder := &revokingBinder{}
	svc, err := NewService(store, binder)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	svc.SetCoreVersion("2.0.0")
	if _, err := svc.InstallPackage(ctx, v4HookArchive(t, "1.0.0"), true); err != nil {
		t.Fatalf("InstallPackage: %v", err)
	}
	enabled, err := svc.EnablePlugin(ctx, "hook-plug", []string{"ops:read"}, nil)
	if err != nil {
		t.Fatalf("EnablePlugin: %v", err)
	}
	firstClient := enabled.OAuthClientID
	if firstClient == "" {
		t.Fatal("expected an oauth client to be minted on enable")
	}

	disabled, err := svc.DisablePlugin(ctx, "hook-plug")
	if err != nil {
		t.Fatalf("DisablePlugin: %v", err)
	}
	if !slices.Equal(binder.revoked, []string{firstClient}) {
		t.Fatalf("disable must revoke the oauth client, revoked=%v", binder.revoked)
	}
	if disabled.OAuthClientID != "" {
		t.Fatalf("stored oauth client must be forgotten after disable, got %q", disabled.OAuthClientID)
	}

	// Re-enable mints a brand-new client instead of resurrecting the revoked one.
	reEnabled, err := svc.EnablePlugin(ctx, "hook-plug", []string{"ops:read"}, nil)
	if err != nil {
		t.Fatalf("re-enable: %v", err)
	}
	if reEnabled.OAuthClientID == "" || reEnabled.OAuthClientID == firstClient {
		t.Fatalf("re-enable must mint a fresh client, got %q (old %q)", reEnabled.OAuthClientID, firstClient)
	}

	if err := svc.UninstallPluginWithOptions(ctx, "hook-plug", UninstallOptions{}); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	if !slices.Equal(binder.revoked, []string{firstClient, reEnabled.OAuthClientID}) {
		t.Fatalf("uninstall must revoke the oauth client, revoked=%v", binder.revoked)
	}
}

func TestDisableReportsRevocationFailure(t *testing.T) {
	ctx := context.Background()
	store := newMemoryStore()
	binder := &revokingBinder{failFor: map[string]error{}}
	svc, _ := NewService(store, binder)
	svc.SetCoreVersion("2.0.0")
	if _, err := svc.InstallPackage(ctx, v4HookArchive(t, "1.0.0"), true); err != nil {
		t.Fatalf("InstallPackage: %v", err)
	}
	enabled, err := svc.EnablePlugin(ctx, "hook-plug", []string{"ops:read"}, nil)
	if err != nil {
		t.Fatalf("EnablePlugin: %v", err)
	}
	binder.failFor[enabled.OAuthClientID] = errors.New("boom")
	rec, err := svc.DisablePlugin(ctx, "hook-plug")
	if err == nil {
		t.Fatal("a failed token revocation must be reported, not swallowed")
	}
	if rec.Enabled {
		t.Fatal("plugin must still be disabled even when revocation failed")
	}
}

func TestPublisherMismatchRejectedAndRevokedPublisherCannotEnable(t *testing.T) {
	ctx := context.Background()
	svc, store := newHookTestService(t)
	if _, err := svc.InstallPackage(ctx, v4HookArchive(t, "1.0.0"), true); err != nil {
		t.Fatalf("InstallPackage: %v", err)
	}

	hijack := packV3TestArchive(t, fmt.Sprintf(`{"schema_version": 4, 
		"kind": "plugin", "id": "hook-plug", "name": "Hook Plug", "version": "%s",
		"publisher": "evil-pub",
		"compatibility": {"core_sdk": "^2.0.0", "host_abi": "^2.0.0", "host_api": "^1.0.0", "urmail_version": ">=1.0.0"},
		"scopes": ["ops:read"], "events": [], "config_schema": {"type": "object"}
	}`, "9.9.9"))
	if _, err := svc.InstallPackage(ctx, hijack, true); !errors.Is(err, ErrPublisherMismatch) {
		t.Fatalf("expected ErrPublisherMismatch, got %v", err)
	}

	// Revoking the owning publisher blocks enable and rollback.
	now := time.Now().UTC()
	store.mu.Lock()
	store.trustedPublishers["partner-pub"] = TrustedPublisherRecord{Publisher: "partner-pub", PublicKeyB64: "x", RevokedAt: &now}
	store.mu.Unlock()
	if _, err := svc.EnablePlugin(ctx, "hook-plug", []string{"ops:read"}, nil); !errors.Is(err, ErrUntrustedPublisher) {
		t.Fatalf("enable of a revoked publisher must fail, got %v", err)
	}
	if _, err := svc.RollbackPlugin(ctx, "hook-plug", "1.0.0"); !errors.Is(err, ErrUntrustedPublisher) {
		t.Fatalf("rollback to a revoked publisher's package must fail, got %v", err)
	}
}

// An explicit "approve zero hooks" decision must survive a later enable that carries
// no list: nil means "keep what was recorded", an empty list means "nothing", and a
// recorded empty approval must never be widened to approve-all.
func TestExplicitEmptyHookApprovalIsNotWidenedOnReEnable(t *testing.T) {
	ctx := context.Background()
	svc, _ := newHookTestService(t)
	if _, err := svc.InstallPackage(ctx, v4HookArchive(t, "1.0.0"), true); err != nil {
		t.Fatalf("InstallPackage: %v", err)
	}
	none, err := svc.EnablePluginWithOptions(ctx, "hook-plug", EnablePluginOptions{
		ApprovedScopes:       []string{"ops:read"},
		ApprovedHooks:        []HookManifest{},
		ApprovedBackendHooks: []BackendHookManifest{},
	})
	if err != nil {
		t.Fatalf("enable with empty approvals: %v", err)
	}
	if len(none.ApprovedHooks) != 0 || len(none.ApprovedBackendHooks) != 0 {
		t.Fatalf("explicit empty lists must approve nothing, got %+v / %+v", none.ApprovedHooks, none.ApprovedBackendHooks)
	}
	if _, err := svc.DisablePlugin(ctx, "hook-plug"); err != nil {
		t.Fatalf("DisablePlugin: %v", err)
	}
	again, err := svc.EnablePlugin(ctx, "hook-plug", []string{"ops:read"}, nil)
	if err != nil {
		t.Fatalf("re-enable: %v", err)
	}
	if len(again.ApprovedHooks) != 0 || len(again.ApprovedBackendHooks) != 0 {
		t.Fatalf("re-enable without a list must keep approve-zero, got hooks=%+v backend=%+v",
			again.ApprovedHooks, again.ApprovedBackendHooks)
	}
}

func TestResolveApprovedHooksDistinguishesNilFromEmpty(t *testing.T) {
	declared := Manifest{
		Hooks:        []HookManifest{{Stage: "smtp.inbound@1"}},
		BackendHooks: []BackendHookManifest{{Hook: "mail.message.render_meta", Type: "filter"}},
	}
	cases := []struct {
		name       string
		rec        PluginRecord
		wantStages int
		wantBack   int
	}{
		{"never approved: approve all declared", PluginRecord{Manifest: declared}, 1, 1},
		{"approved before the marker existed with empty lists: approve all declared", PluginRecord{Manifest: declared, ApprovedByOperator: true}, 1, 1},
		{"recorded approval of zero stays zero", PluginRecord{Manifest: declared, ApprovedByOperator: true, HookApprovalRecorded: true}, 0, 0},
		{"recorded approval is reused, not widened", PluginRecord{
			Manifest: declared, ApprovedByOperator: true, HookApprovalRecorded: true,
			ApprovedHooks: []HookManifest{{Stage: "smtp.inbound@1"}},
		}, 1, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolveApprovedStageHooks(tc.rec, nil); len(got) != tc.wantStages {
				t.Fatalf("stage hooks = %+v, want %d", got, tc.wantStages)
			}
			if got := resolveApprovedBackendHooks(tc.rec, nil); len(got) != tc.wantBack {
				t.Fatalf("backend hooks = %+v, want %d", got, tc.wantBack)
			}
		})
	}
	// An explicit empty (non-nil) list always wins over everything recorded.
	rec := PluginRecord{Manifest: declared, ApprovedByOperator: true, HookApprovalRecorded: true,
		ApprovedHooks: []HookManifest{{Stage: "smtp.inbound@1"}}}
	if got := resolveApprovedStageHooks(rec, []HookManifest{}); len(got) != 0 {
		t.Fatalf("explicit empty must approve zero stage hooks, got %+v", got)
	}
	if got := resolveApprovedBackendHooks(rec, []BackendHookManifest{}); len(got) != 0 {
		t.Fatalf("explicit empty must approve zero backend hooks, got %+v", got)
	}
}
