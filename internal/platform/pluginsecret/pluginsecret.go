// Package pluginsecret resolves the plugin-plane shared secrets.
//
// The single historical secret has been split by blast radius (D10):
//
//   - Internal (URMAIL_PLUGIN_INTERNAL_SECRET): signs urp_host. tokens and is
//     the KV/config encryption fallback key. Held by urmaild and plugin-host
//     only; also used for non-host-facing purposes such as theme preview
//     signing and the plugin config pepper fallback.
//   - HostControl (URMAIL_PLUGIN_HOST_CONTROL_SECRET): authenticates plugin-host
//     to the gateway control plane (/api/plugin/v1/_host/*). Held by urmaild
//     and plugin-host.
//   - Hook (URMAIL_PLUGIN_HOOK_SECRET): authenticates core/milter/signer callers
//     to the plugin-host /_internal/* endpoints (hooks, filters, calls,
//     actions). The only secret handed to the milters, which parse untrusted
//     internet mail.
//
// Hook and HostControl fall back to Internal (with a one-time warning) so a
// deployment whose .env predates the split keeps working. Every process that
// needs one of these secrets MUST resolve it through this package so callers
// and the plugin host can never disagree about the fallback rules.
package pluginsecret

import (
	"log/slog"
	"os"
	"strings"
	"sync"
)

// Environment variable names of the plugin-plane secrets.
const (
	EnvInternal    = "URMAIL_PLUGIN_INTERNAL_SECRET"
	EnvHostControl = "URMAIL_PLUGIN_HOST_CONTROL_SECRET"
	EnvHook        = "URMAIL_PLUGIN_HOOK_SECRET"
)

var warnedFallback sync.Map

// Resolve returns the trimmed value of the primary environment variable. When
// it is unset the legacy variable is used instead and a warning is logged once
// per primary variable. fellBack reports whether the fallback was used.
func Resolve(getenv func(string) string, primary, legacy string, logger *slog.Logger) (value string, fellBack bool) {
	if getenv == nil {
		getenv = os.Getenv
	}
	if v := strings.TrimSpace(getenv(primary)); v != "" {
		return v, false
	}
	v := strings.TrimSpace(getenv(legacy))
	if v == "" {
		return "", false
	}
	if _, loaded := warnedFallback.LoadOrStore(primary, struct{}{}); !loaded {
		if logger == nil {
			logger = slog.Default()
		}
		logger.Warn("scoped plugin secret not set; falling back to legacy secret (set the dedicated variable to complete the secret split)",
			"missing", primary, "fallback", legacy)
	}
	return v, true
}

// Internal returns URMAIL_PLUGIN_INTERNAL_SECRET (token signing / KV fallback /
// non-host-facing signing). It never falls back to anything.
func Internal(getenv func(string) string) string {
	if getenv == nil {
		getenv = os.Getenv
	}
	return strings.TrimSpace(getenv(EnvInternal))
}

// Hook returns the secret presented to plugin-host /_internal/* endpoints:
// URMAIL_PLUGIN_HOOK_SECRET, falling back to URMAIL_PLUGIN_INTERNAL_SECRET.
func Hook(getenv func(string) string, logger *slog.Logger) string {
	v, _ := Resolve(getenv, EnvHook, EnvInternal, logger)
	return v
}

// HostControl returns the secret guarding the gateway control plane:
// URMAIL_PLUGIN_HOST_CONTROL_SECRET, falling back to URMAIL_PLUGIN_INTERNAL_SECRET.
func HostControl(getenv func(string) string, logger *slog.Logger) string {
	v, _ := Resolve(getenv, EnvHostControl, EnvInternal, logger)
	return v
}
