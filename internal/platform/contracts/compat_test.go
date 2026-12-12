package contracts

import (
	"slices"
	"testing"
)

func TestEvaluatePlugin(t *testing.T) {
	core := CurrentCoreContracts("1.2.0")

	t.Run("compatible plugin", func(t *testing.T) {
		rep := EvaluatePlugin(core, PluginCompatInput{
			HostABI:       "^2.0.0",
			HostAPI:       "^1.0.0",
			CoreSDK:       "^2.0.0",
			UrmailVersion: ">=1.0.0 <2.0.0",
			TestedUpTo:    "1.2.0",
			UIContract:    CurrentUIContract,
			Hooks:         []HookCompatSpec{{Stage: "smtp.inbound@1", TimeoutMS: 500}},
			BackendHooks: []BackendHookSpec{
				{Hook: "mail.message.render_meta", Type: HookModeFilter, Priority: 20},
			},
			Provides:         []string{"ai.assistant@1"},
			Events:           []string{"message.received.v1"},
			HostCapabilities: []string{"core:api@1", "net:http@1"},
		})
		if !rep.Compatible {
			t.Fatalf("expected compatible, failed: %+v", rep.FailedContracts)
		}
		if rep.WarningUntested {
			t.Fatal("expected WarningUntested=false")
		}
		if rep.CheckedCoreVer != "1.2.0" || rep.CheckedAt.IsZero() {
			t.Fatalf("unexpected metadata: %+v", rep)
		}
	})

	t.Run("core_sdk is mandatory and there is no legacy fallback", func(t *testing.T) {
		rep := EvaluatePlugin(core, PluginCompatInput{
			HostABI:       "^2.0.0",
			HostAPI:       "^1.0.0",
			UrmailVersion: ">=1.0.0 <2.0.0",
		})
		if rep.Compatible {
			t.Fatal("a plugin without compatibility.core_sdk must be incompatible")
		}
		if len(rep.FailedContracts) != 1 || rep.FailedContracts[0].Kind != "core_sdk" {
			t.Fatalf("expected a single core_sdk failure, got %+v", rep.FailedContracts)
		}
	})

	t.Run("deprecated contract remains compatible and untested sets warning", func(t *testing.T) {
		depCore := CurrentCoreContracts("1.3.0")
		h := depCore.Hooks["auth.before_login@1"]
		h.State = StateDeprecated
		h.ReplacedBy = "auth.before_login@2"
		depCore.Hooks["auth.before_login@1"] = h

		rep := EvaluatePlugin(depCore, PluginCompatInput{
			CoreSDK:       "^2.0.0",
			UrmailVersion: ">=1.0.0 <2.0.0",
			TestedUpTo:    "1.2.0",
			Hooks:         []HookCompatSpec{{Stage: "auth.before_login@1"}},
		})
		if !rep.Compatible {
			t.Fatalf("expected compatible with deprecated hook, failed: %+v", rep.FailedContracts)
		}
		if !rep.WarningUntested {
			t.Fatal("expected WarningUntested=true when core > tested_up_to")
		}
	})

	t.Run("version and contract failures", func(t *testing.T) {
		remCore := CurrentCoreContracts("2.0.0")
		ev := remCore.Events["backup.failed.v1"]
		ev.State = StateRemoved
		remCore.Events["backup.failed.v1"] = ev

		rep := EvaluatePlugin(remCore, PluginCompatInput{
			ManifestSchema:   AppPlatformManifestVersion,
			HostABI:          "^1.0.0",
			HostAPI:          "^2.0.0",
			CoreSDK:          "^3.0.0",
			UrmailVersion:    "^1.0.0",
			Hooks:            []HookCompatSpec{{Stage: "missing.hook@1"}},
			Events:           []string{"backup.failed.v1"},
			HostCapabilities: []string{"missing:cap@1"},
		})
		if rep.Compatible {
			t.Fatal("expected incompatible")
		}
		if len(rep.FailedContracts) != 6 {
			t.Fatalf("expected 6 failed contracts, got %d: %+v", len(rep.FailedContracts), rep.FailedContracts)
		}
	})

	t.Run("core_sdk range mismatch", func(t *testing.T) {
		bad := EvaluatePlugin(core, PluginCompatInput{
			CoreSDK:       "^3.0.0",
			UrmailVersion: "*",
		})
		if bad.Compatible || len(bad.FailedContracts) != 1 || bad.FailedContracts[0].Kind != "core_sdk" {
			t.Fatalf("expected core_sdk failure, got %+v", bad)
		}
	})

	t.Run("provides must be a registered capability", func(t *testing.T) {
		rep := EvaluatePlugin(core, PluginCompatInput{
			CoreSDK:       "^2.0.0",
			UrmailVersion: ">=1.0.0",
			Provides:      []string{"custom.cap@1"},
		})
		if rep.Compatible || len(rep.FailedContracts) != 1 || rep.FailedContracts[0].Kind != "capability" {
			t.Fatalf("expected a capability failure for an unregistered capability, got %+v", rep)
		}
	})

	t.Run("ui_contract is evaluated", func(t *testing.T) {
		rep := EvaluatePlugin(core, PluginCompatInput{
			CoreSDK:       "^2.0.0",
			UrmailVersion: "*",
			UIContract:    CurrentUIContract + 1,
		})
		if rep.Compatible || len(rep.FailedContracts) != 1 || rep.FailedContracts[0].Kind != "ui_contract" {
			t.Fatalf("expected ui_contract failure, got %+v", rep)
		}
		neg := EvaluatePlugin(core, PluginCompatInput{CoreSDK: "^2.0.0", UrmailVersion: "*", UIContract: -1})
		if neg.Compatible {
			t.Fatal("negative ui_contract must be incompatible")
		}
		undeclared := EvaluatePlugin(core, PluginCompatInput{CoreSDK: "^2.0.0", UrmailVersion: "*"})
		if !undeclared.Compatible {
			t.Fatalf("undeclared ui_contract (== 1) must be compatible, got %+v", undeclared.FailedContracts)
		}
	})

	t.Run("backend hooks bind to registered hooks of the matching mode", func(t *testing.T) {
		cases := []struct {
			name string
			bh   BackendHookSpec
			want bool
		}{
			{"registered filter", BackendHookSpec{Hook: "mail.message.render_meta", Type: HookModeFilter}, true},
			{"explicit version", BackendHookSpec{Hook: "mail.message.render_meta@1", Type: HookModeFilter}, true},
			{"unknown hook", BackendHookSpec{Hook: "nope.nothing", Type: HookModeFilter}, false},
			{"mode mismatch (action vs filter hook)", BackendHookSpec{Hook: "mail.message.render_meta", Type: HookModeAction}, false},
			{"stage hook cannot be a backend hook", BackendHookSpec{Hook: "smtp.inbound", Type: HookModeFilter}, false},
		}
		for _, tc := range cases {
			rep := EvaluatePlugin(core, PluginCompatInput{
				CoreSDK:       "^2.0.0",
				UrmailVersion: "*",
				BackendHooks:  []BackendHookSpec{tc.bh},
			})
			if rep.Compatible != tc.want {
				t.Fatalf("%s: Compatible = %v, want %v (%+v)", tc.name, rep.Compatible, tc.want, rep.FailedContracts)
			}
		}
	})
}

func TestComputePermissionDiffBackendHooks(t *testing.T) {
	base := PermissionSnapshot{
		BackendHooks: []BackendHookSpec{
			{Hook: "mail.message.render_meta", Type: HookModeFilter, Priority: 20, TimeoutMS: 500},
		},
	}
	same := PermissionSnapshot{BackendHooks: slices.Clone(base.BackendHooks)}
	if ComputePermissionDiff(base, same).HasExpansion() {
		t.Fatal("identical backend hooks must not be an expansion")
	}

	cases := map[string]BackendHookSpec{
		"longer timeout":       {Hook: "mail.message.render_meta", Type: HookModeFilter, Priority: 20, TimeoutMS: 900},
		"fail closed":          {Hook: "mail.message.render_meta", Type: HookModeFilter, Priority: 20, TimeoutMS: 500, FailPolicy: "fail_closed"},
		"security critical":    {Hook: "mail.message.render_meta", Type: HookModeFilter, Priority: 20, TimeoutMS: 500, SecurityCritical: true},
		"different priority":   {Hook: "mail.message.render_meta", Type: HookModeFilter, Priority: 10, TimeoutMS: 500},
		"new backend hook":     {Hook: "mail.compose.before_send", Type: HookModeFilter, Priority: 20, TimeoutMS: 500},
		"same hook other type": {Hook: "mail.message.render_meta", Type: HookModeAction, Priority: 20, TimeoutMS: 500},
	}
	for name, bh := range cases {
		next := PermissionSnapshot{BackendHooks: []BackendHookSpec{bh}}
		if !ComputePermissionDiff(base, next).HasExpansion() {
			t.Fatalf("%s: expected an expansion", name)
		}
	}

	narrowed := PermissionSnapshot{BackendHooks: []BackendHookSpec{
		{Hook: "mail.message.render_meta", Type: HookModeFilter, Priority: 20, TimeoutMS: 100},
	}}
	if ComputePermissionDiff(base, narrowed).HasExpansion() {
		t.Fatal("a shorter timeout must not be an expansion")
	}
}

func TestComputePermissionDiff(t *testing.T) {
	t.Run("no expansion when identical or narrowed", func(t *testing.T) {
		oldSnap := PermissionSnapshot{
			Scopes:           []string{"mail:read", "mail:send"},
			DelegatedScopes:  []string{"user:profile"},
			HostCapabilities: []string{"core:api@1"},
			AllowedHosts:     []string{"api.example.com"},
			Routes:           []string{"/ext/a"},
			Hooks: []HookCompatSpec{
				{Stage: "smtp.inbound@1", TimeoutMS: 500, FailPolicy: "fail_open", SecurityCritical: false},
			},
		}
		newSnap := PermissionSnapshot{
			Scopes:           []string{"mail:read"},
			HostCapabilities: []string{"core:api@1"},
			Hooks: []HookCompatSpec{
				{Stage: "smtp.inbound@1", TimeoutMS: 300, FailPolicy: "fail_open", SecurityCritical: false},
			},
		}

		diff := ComputePermissionDiff(oldSnap, newSnap)
		if diff.HasExpansion() {
			t.Fatalf("expected HasExpansion=false, got %+v", diff)
		}
	})

	t.Run("detects all added permissions and elevated hooks", func(t *testing.T) {
		oldSnap := PermissionSnapshot{
			Scopes: []string{"mail:read"},
			Hooks: []HookCompatSpec{
				{Stage: "smtp.inbound@1", TimeoutMS: 500, FailPolicy: "fail_open", SecurityCritical: false},
				{Stage: "smtp.submission@1", TimeoutMS: 500, FailPolicy: "fail_open", SecurityCritical: false},
				{Stage: "message.before_store@1", TimeoutMS: 500, FailPolicy: "fail_closed", SecurityCritical: true},
			},
		}
		newSnap := PermissionSnapshot{
			Scopes:           []string{"mail:read", "mail:write"},
			DelegatedScopes:  []string{"user:send"},
			HostCapabilities: []string{"net:http@1"},
			AllowedHosts:     []string{"hooks.example.com"},
			Routes:           []string{"/ext/webhook"},
			Hooks: []HookCompatSpec{
				{Stage: "smtp.inbound@1", TimeoutMS: 500, FailPolicy: "fail_closed", SecurityCritical: false},
				{Stage: "smtp.submission@1", TimeoutMS: 1000, FailPolicy: "fail_open", SecurityCritical: false},
				{Stage: "message.before_store@1", TimeoutMS: 500, FailPolicy: "fail_closed", SecurityCritical: true},
				{Stage: "auth.before_login@1", TimeoutMS: 200, FailPolicy: "fail_open", SecurityCritical: true},
			},
		}

		diff := ComputePermissionDiff(oldSnap, newSnap)
		if !diff.HasExpansion() {
			t.Fatal("expected HasExpansion=true")
		}
		if !slices.Equal(diff.AddedScopes, []string{"mail:write"}) {
			t.Fatalf("AddedScopes = %v", diff.AddedScopes)
		}
		if !slices.Equal(diff.AddedDelegatedScopes, []string{"user:send"}) {
			t.Fatalf("AddedDelegatedScopes = %v", diff.AddedDelegatedScopes)
		}
		if !slices.Equal(diff.AddedHostCapabilities, []string{"net:http@1"}) {
			t.Fatalf("AddedHostCapabilities = %v", diff.AddedHostCapabilities)
		}
		if !slices.Equal(diff.AddedAllowedHosts, []string{"hooks.example.com"}) {
			t.Fatalf("AddedAllowedHosts = %v", diff.AddedAllowedHosts)
		}
		if !slices.Equal(diff.AddedRoutes, []string{"/ext/webhook"}) {
			t.Fatalf("AddedRoutes = %v", diff.AddedRoutes)
		}
		wantElevated := []string{"auth.before_login@1", "smtp.inbound@1", "smtp.submission@1"}
		if !slices.Equal(diff.ElevatedHooks, wantElevated) {
			t.Fatalf("ElevatedHooks = %v, want %v", diff.ElevatedHooks, wantElevated)
		}
	})

	t.Run("normalizes fail-closed and fail_closed identically", func(t *testing.T) {
		oldSnap := PermissionSnapshot{
			Hooks: []HookCompatSpec{
				{Stage: "smtp.inbound@1", TimeoutMS: 500, FailPolicy: "fail-closed"},
				{Stage: "smtp.submission@1", TimeoutMS: 500, FailPolicy: "fail_open"},
			},
		}
		newSnap := PermissionSnapshot{
			Hooks: []HookCompatSpec{
				{Stage: "smtp.inbound@1", TimeoutMS: 500, FailPolicy: "fail_closed"},
				{Stage: "smtp.submission@1", TimeoutMS: 500, FailPolicy: "fail-closed"},
			},
		}

		diff := ComputePermissionDiff(oldSnap, newSnap)
		if !slices.Equal(diff.ElevatedHooks, []string{"smtp.submission@1"}) {
			t.Fatalf("ElevatedHooks = %v, want [smtp.submission@1]", diff.ElevatedHooks)
		}
	})
}

// An omitted timeout_ms and an explicit value equal to the effective default are the
// same policy: neither direction may be reported as an elevation.
func TestPermissionDiffNormalizesHookTimeoutDefaults(t *testing.T) {
	snap := func(stageTimeout, backendTimeout int) PermissionSnapshot {
		return PermissionSnapshot{
			Hooks:        []HookCompatSpec{{Stage: "smtp.inbound@1", TimeoutMS: stageTimeout}},
			BackendHooks: []BackendHookSpec{{Hook: "mail.message.render_meta", Type: "filter", Priority: 20, TimeoutMS: backendTimeout}},
		}
	}
	omitted := snap(0, 0)
	explicit := snap(DefaultStageHookTimeoutMS, DefaultBackendHookTimeoutMS)
	if d := ComputePermissionDiff(omitted, explicit); len(d.ElevatedHooks) != 0 {
		t.Fatalf("omitted -> explicit default must not elevate, got %v", d.ElevatedHooks)
	}
	if d := ComputePermissionDiff(explicit, omitted); len(d.ElevatedHooks) != 0 {
		t.Fatalf("explicit default -> omitted must not elevate, got %v", d.ElevatedHooks)
	}
	// Stage and backend defaults differ: the stage default (1000) must not be applied to a backend hook.
	if d := ComputePermissionDiff(snap(0, 0), snap(0, DefaultStageHookTimeoutMS)); len(d.ElevatedHooks) != 1 || d.ElevatedHooks[0] != "backend:filter:mail.message.render_meta#p20" {
		t.Fatalf("raising a backend timeout above its own default must elevate only the backend hook, got %v", d.ElevatedHooks)
	}
	if d := ComputePermissionDiff(snap(0, 0), snap(DefaultStageHookTimeoutMS+1, 0)); len(d.ElevatedHooks) != 1 || d.ElevatedHooks[0] != "smtp.inbound@1" {
		t.Fatalf("raising a stage timeout above the default must elevate, got %v", d.ElevatedHooks)
	}
	if NormalizeStageHookTimeoutMS(-5) != DefaultStageHookTimeoutMS || NormalizeBackendHookTimeoutMS(0) != DefaultBackendHookTimeoutMS {
		t.Fatal("non-positive timeouts must normalize to the effective defaults")
	}
}

// M1-C：新增的事件发布 / 能力提供 / 能力依赖都属于权限扩张，必须重新批准。
func TestComputePermissionDiffExtensionDeclarations(t *testing.T) {
	base := PermissionSnapshot{
		PublishedEvents: []string{"plugin.crm.deal.won.v1:mailbox"},
		Provides:        []string{"cap:crm.audit@1"},
		Requires:        []string{"cap:billing.quote@1"},
	}
	if ComputePermissionDiff(base, base).HasExpansion() {
		t.Fatal("identical snapshots must not expand")
	}
	cases := map[string]func(*PermissionSnapshot){
		"new published event": func(s *PermissionSnapshot) {
			s.PublishedEvents = append(s.PublishedEvents, "plugin.crm.deal.lost.v1:admin")
		},
		"changed event subject":   func(s *PermissionSnapshot) { s.PublishedEvents = []string{"plugin.crm.deal.won.v1:admin"} },
		"new provided capability": func(s *PermissionSnapshot) { s.Provides = append(s.Provides, "cap:crm.export@1") },
		"new required capability": func(s *PermissionSnapshot) { s.Requires = append(s.Requires, "cap:billing.refund@1") },
	}
	for name, mutate := range cases {
		next := base
		next.PublishedEvents = append([]string(nil), base.PublishedEvents...)
		next.Provides = append([]string(nil), base.Provides...)
		next.Requires = append([]string(nil), base.Requires...)
		mutate(&next)
		diff := ComputePermissionDiff(base, next)
		if !diff.HasExpansion() {
			t.Errorf("%s: must count as a permission expansion: %+v", name, diff)
		}
	}
	// 移除声明只会收窄权限。
	shrunk := PermissionSnapshot{}
	if ComputePermissionDiff(base, shrunk).HasExpansion() {
		t.Fatal("removing declarations must not require re-approval")
	}
}
