package api

import (
	"testing"

	"github.com/bushixiucai/urmail/internal/platform/pluginsecret"
)

func TestPluginHostSecretPrefersScopedHookSecret(t *testing.T) {
	t.Setenv(pluginsecret.EnvHook, "")
	t.Setenv(pluginsecret.EnvInternal, "")

	// Explicit option wins over env.
	t.Setenv(pluginsecret.EnvHook, "env-hook")
	if got := pluginHostSecret(Options{PluginHookSecret: "opt-hook", PluginInternalSecret: "opt-internal"}); got != "opt-hook" {
		t.Fatalf("opts.PluginHookSecret must win, got %q", got)
	}
	// Env HOOK beats the internal option: the INTERNAL secret must not be the
	// one presented to the plugin host when a dedicated hook secret exists.
	if got := pluginHostSecret(Options{PluginInternalSecret: "opt-internal"}); got != "env-hook" {
		t.Fatalf("env hook secret must beat internal option, got %q", got)
	}
}

func TestPluginHostSecretFallsBackToInternalOnly(t *testing.T) {
	t.Setenv(pluginsecret.EnvHook, "")
	t.Setenv(pluginsecret.EnvInternal, "")
	if got := pluginHostSecret(Options{PluginInternalSecret: " opt-internal "}); got != "opt-internal" {
		t.Fatalf("INTERNAL-only deployments must keep working, got %q", got)
	}
	// The control secret must never be presented as a hook secret.
	t.Setenv(pluginsecret.EnvHostControl, "control")
	if got := pluginHostSecret(Options{}); got != "" {
		t.Fatalf("control secret must not leak into hook calls, got %q", got)
	}
}

func TestNewSuperAdminCheckerNilPoolIsExplicitNil(t *testing.T) {
	if got := newSuperAdminChecker(nil); got != nil {
		t.Fatalf("nil pool must yield an untyped nil checker (no typed-nil interface), got %#v", got)
	}
}

// H1: core callers of the plugin host's control endpoints (/_internal/call,
// /_internal/actions, ...) present the CONTROL secret, never the milter-shared
// HOOK secret, and it resolves with the same INTERNAL fallback as the host.
func TestPluginHostControlSecretIsSeparateFromHookSecret(t *testing.T) {
	t.Setenv(pluginsecret.EnvHook, "env-hook")
	t.Setenv(pluginsecret.EnvHostControl, "env-control")
	t.Setenv(pluginsecret.EnvInternal, "env-internal")

	if got := pluginHostControlSecret(Options{PluginHostControlSecret: " opt-control "}); got != "opt-control" {
		t.Fatalf("explicit option must win, got %q", got)
	}
	if got := pluginHostControlSecret(Options{PluginHookSecret: "opt-hook"}); got != "env-control" {
		t.Fatalf("control secret must come from its own variable, never the hook secret, got %q", got)
	}
	if got := pluginHostSecret(Options{}); got != "env-hook" {
		t.Fatalf("hook secret must stay on the HOOK variable, got %q", got)
	}
}

func TestPluginHostControlSecretFallsBackToInternalOnly(t *testing.T) {
	t.Setenv(pluginsecret.EnvHook, "env-hook")
	t.Setenv(pluginsecret.EnvHostControl, "")
	t.Setenv(pluginsecret.EnvInternal, "")
	if got := pluginHostControlSecret(Options{PluginInternalSecret: " opt-internal "}); got != "opt-internal" {
		t.Fatalf("INTERNAL-only deployments must keep working, got %q", got)
	}
	// The HOOK secret is never a substitute for the control secret.
	if got := pluginHostControlSecret(Options{}); got != "" {
		t.Fatalf("hook secret must not leak into control calls, got %q", got)
	}
	t.Setenv(pluginsecret.EnvInternal, "env-internal")
	if got := pluginHostControlSecret(Options{}); got != "env-internal" {
		t.Fatalf("env INTERNAL fallback expected, got %q", got)
	}
}
