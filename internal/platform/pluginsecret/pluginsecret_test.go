package pluginsecret

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

func envMap(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestScopedSecretsAreIndependent(t *testing.T) {
	env := envMap(map[string]string{
		EnvInternal:    " internal-secret ",
		EnvHostControl: "control-secret",
		EnvHook:        "hook-secret",
	})
	if got := Internal(env); got != "internal-secret" {
		t.Fatalf("Internal = %q", got)
	}
	if got := HostControl(env, nil); got != "control-secret" {
		t.Fatalf("HostControl = %q", got)
	}
	if got := Hook(env, nil); got != "hook-secret" {
		t.Fatalf("Hook = %q", got)
	}
}

func TestHookAndControlFallBackToInternalOnce(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, nil))
	// Reset the once-per-process memo so the test is order independent.
	warnedFallback.Delete(EnvHook)
	warnedFallback.Delete(EnvHostControl)

	env := envMap(map[string]string{EnvInternal: "only-internal"})
	for i := 0; i < 3; i++ {
		if got := Hook(env, logger); got != "only-internal" {
			t.Fatalf("Hook fallback = %q", got)
		}
		if got := HostControl(env, logger); got != "only-internal" {
			t.Fatalf("HostControl fallback = %q", got)
		}
	}
	if n := strings.Count(buf.String(), EnvHook); n != 1 {
		t.Fatalf("expected exactly one HOOK fallback warning, got %d: %s", n, buf.String())
	}
	if n := strings.Count(buf.String(), EnvHostControl); n != 1 {
		t.Fatalf("expected exactly one CONTROL fallback warning, got %d: %s", n, buf.String())
	}
}

func TestNoFallbackWhenNothingSet(t *testing.T) {
	env := envMap(nil)
	if Internal(env) != "" || Hook(env, nil) != "" || HostControl(env, nil) != "" {
		t.Fatal("unset secrets must resolve to empty (callers fail closed)")
	}
	// A scoped secret must never fall back to a *different* scoped secret.
	env = envMap(map[string]string{EnvHook: "h"})
	if got := HostControl(env, nil); got != "" {
		t.Fatalf("HostControl must not fall back to the hook secret, got %q", got)
	}
	env = envMap(map[string]string{EnvHostControl: "c"})
	if got := Hook(env, nil); got != "" {
		t.Fatalf("Hook must not fall back to the control secret, got %q", got)
	}
}
