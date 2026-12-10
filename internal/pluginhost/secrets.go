package pluginhost

import (
	"log/slog"

	"github.com/bushixiucai/urmail/internal/platform/pluginsecret"
)

// Environment variables carrying the plugin-plane shared secrets. The
// resolution rules live in internal/platform/pluginsecret so that every caller
// (core, gateway, milters, this host) shares one implementation; see that
// package for the meaning of each secret.
const (
	EnvPluginInternalSecret    = pluginsecret.EnvInternal
	EnvPluginHostControlSecret = pluginsecret.EnvHostControl
	EnvPluginHookSecret        = pluginsecret.EnvHook
)

// ResolveScopedSecret returns the trimmed value of the primary environment
// variable, falling back to the legacy variable (with a one-time warning) so
// deployments whose .env predates the secret split keep working.
func ResolveScopedSecret(getenv func(string) string, primary, legacy string, logger *slog.Logger) (value string, fellBack bool) {
	return pluginsecret.Resolve(getenv, primary, legacy, logger)
}
