package contracts

import (
	"slices"
	"testing"
)

func TestEvaluatePlugin(t *testing.T) {
	core := CurrentCoreContracts("1.2.0")

	t.Run("compatible plugin", func(t *testing.T) {
		rep := EvaluatePlugin(core, PluginCompatInput{
			HostABI:          "^2.0.0",
			HostAPI:          "^1.0.0",
			UrmailVersion:    ">=1.0.0 <2.0.0",
			TestedUpTo:       "1.2.0",
			Hooks:            []HookCompatSpec{{Stage: "smtp.inbound@1", TimeoutMS: 500}},
			Provides:         []string{"ai.assistant@1"},
			Events:           []string{"message.received.v1"},
			HostCapabilities: []string{"core:api@1", "net:http@1"},
			UISlots:          []string{"webmail.sidebar.nav@1"},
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

	t.Run("deprecated contract remains compatible and untested sets warning", func(t *testing.T) {
		depCore := CurrentCoreContracts("1.3.0")
		h := depCore.Hooks["auth.before_login@1"]
		h.State = StateDeprecated
		h.ReplacedBy = "auth.before_login@2"
		depCore.Hooks["auth.before_login@1"] = h

		rep := EvaluatePlugin(depCore, PluginCompatInput{
			HostABI:       "^2.0.0",
			HostAPI:       "^1.0.0",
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
			HostABI:          "^1.0.0",
			HostAPI:          "^2.0.0",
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

	t.Run("v2 plugin with core_sdk and dynamic regions", func(t *testing.T) {
		rep := EvaluatePlugin(core, PluginCompatInput{
			CoreSDK:       "^2.0.0",
			UrmailVersion: ">=1.0.0",
			Provides:      []string{"custom.cap@1"},
			Regions:       []string{"workspace.custom.region"},
		})
		if !rep.Compatible {
			t.Fatalf("expected v2 plugin compatible, failed: %+v", rep.FailedContracts)
		}

		bad := EvaluatePlugin(core, PluginCompatInput{
			CoreSDK:       "^3.0.0",
			UrmailVersion: "*",
		})
		if bad.Compatible || len(bad.FailedContracts) != 1 || bad.FailedContracts[0].Kind != "core_sdk" {
			t.Fatalf("expected core_sdk failure, got %+v", bad)
		}
	})
}

func TestEvaluateTheme(t *testing.T) {
	core := CurrentCoreContracts("1.1.0")

	t.Run("complete theme without theme_sdk is compatible", func(t *testing.T) {
		rep := EvaluateTheme(core, ThemeCompatInput{
			ThemeType:     "theme",
			WebmailAPI:    "^1.0.0",
			UrmailVersion: ">=1.0.0 <2.0.0",
			Regions:       []string{"workspace.sidebar"},
		})
		if !rep.Compatible {
			t.Fatalf("expected complete theme compatible, failed: %+v", rep.FailedContracts)
		}
	})

	t.Run("complete theme with incompatible theme_sdk fails", func(t *testing.T) {
		rep := EvaluateTheme(core, ThemeCompatInput{
			ThemeType:     "theme",
			WebmailAPI:    "^1.0.0",
			ThemeSDK:      "^99.0.0",
			UrmailVersion: ">=1.0.0 <2.0.0",
		})
		if rep.Compatible {
			t.Fatal("expected theme with incompatible theme_sdk to fail")
		}
		if len(rep.FailedContracts) != 1 || rep.FailedContracts[0].Kind != "theme_sdk" {
			t.Fatalf("expected theme_sdk failure, got %+v", rep.FailedContracts)
		}
	})

	t.Run("complete theme with valid theme_sdk and core_sdk", func(t *testing.T) {
		rep := EvaluateTheme(core, ThemeCompatInput{
			ThemeType:     "theme",
			WebmailAPI:    "^1.0.0",
			ThemeSDK:      "^1.0.0",
			CoreSDK:       "^2.0.0",
			UrmailVersion: "^1.0.0",
			TestedUpTo:    "1.0.0",
			Regions:       []string{"workspace.mail.toolbar", "custom.region"},
		})
		if !rep.Compatible {
			t.Fatalf("expected complete theme compatible, failed: %+v", rep.FailedContracts)
		}
		if !rep.WarningUntested {
			t.Fatal("expected WarningUntested=true")
		}
	})

	t.Run("theme with incompatible core_sdk fails", func(t *testing.T) {
		rep := EvaluateTheme(core, ThemeCompatInput{
			ThemeType:     "theme",
			CoreSDK:       "^99.0.0",
			UrmailVersion: "*",
		})
		if rep.Compatible || len(rep.FailedContracts) != 1 || rep.FailedContracts[0].Kind != "core_sdk" {
			t.Fatalf("expected core_sdk failure, got %+v", rep)
		}
	})

	t.Run("webmail_api 1.2.0 accepts ^1.0.0, ^1.1.0, and ^1.2.0 themes", func(t *testing.T) {
		if core.WebmailAPI != "1.2.0" {
			t.Fatalf("expected core.WebmailAPI = 1.2.0, got %q", core.WebmailAPI)
		}
		if core.CoreSDK != "2.0.0" {
			t.Fatalf("expected core.CoreSDK = 2.0.0, got %q", core.CoreSDK)
		}
		repVellum := EvaluateTheme(core, ThemeCompatInput{
			ThemeType:     "skin",
			WebmailAPI:    "^1.0.0",
			ThemeSDK:      "^1.0.0",
			UrmailVersion: "*",
		})
		if !repVellum.Compatible {
			t.Fatalf("expected ^1.0.0 theme compatible with webmail_api 1.2.0, failed: %+v", repVellum.FailedContracts)
		}
		repFrost := EvaluateTheme(core, ThemeCompatInput{
			ThemeType:     "skin",
			WebmailAPI:    "^1.1.0",
			ThemeSDK:      "^1.0.0",
			UrmailVersion: "*",
		})
		if !repFrost.Compatible {
			t.Fatalf("expected ^1.1.0 theme compatible with webmail_api 1.2.0, failed: %+v", repFrost.FailedContracts)
		}
		repFuture := EvaluateTheme(core, ThemeCompatInput{
			ThemeType:     "skin",
			WebmailAPI:    "^1.3.0",
			ThemeSDK:      "^1.0.0",
			UrmailVersion: "*",
		})
		if repFuture.Compatible {
			t.Fatal("expected ^1.3.0 theme to be incompatible with webmail_api 1.2.0")
		}
	})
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
