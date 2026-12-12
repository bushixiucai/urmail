// Package plugin implements the plugin manifest parser, .urplug package verification,
// and plugin lifecycle service.
package plugin

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/bushixiucai/urmail/internal/domain/collections"
	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

// SupportedSchemaVersion is the pre-cutover schema kept during v5 integration.
const SupportedSchemaVersion = 4

// Plugin manifest constants for hook stages, fail policies, WASM limits, and routes.
const (
	StageSMTPInbound    = "smtp.inbound"
	StageSMTPSubmission = "smtp.submission"

	FailPolicyOpen   = "fail-open"
	FailPolicyClosed = "fail-closed"

	// MaxHookTimeoutMS bounds hooks[].timeout_ms and backend_hooks[].timeout_ms.
	MaxHookTimeoutMS = 1500

	DefaultWasmMemoryMaxMB   = 64
	MaxWasmMemoryMaxMB       = 256
	DefaultWasmCallTimeoutMS = 5000
	MaxWasmCallTimeoutMS     = 60000
	DefaultWasmTickTimeoutMS = 5000
	MaxWasmTickTimeoutMS     = 60000
	MaxWasmHookTimeoutMS     = 1500
	DefaultWasmMaxInstances  = 4
	MaxWasmMaxInstances      = 64

	RouteKindHTTP    = "http"
	RouteKindStatic  = "static"
	RouteKindSandbox = "sandbox"

	// RouteAuthPublic is the only supported route auth mode: plugin routes are
	// public and a plugin must authenticate its own callers.
	RouteAuthPublic = "public"

	// MaxRoutePathLen bounds routes[].path.
	MaxRoutePathLen = 128
	// MaxRouteScriptOrigins bounds routes[].allowed_script_origins.
	MaxRouteScriptOrigins = 5
)

// Plugin manifest validation sentinel errors and patterns.
var (
	ErrInvalidManifest = errors.New("plugin: invalid manifest")
	// ErrUnsupportedSchemaVersion indicates that a manifest cannot be installed on this core.
	ErrUnsupportedSchemaVersion = fmt.Errorf("%w: unsupported schema_version", ErrInvalidManifest)

	pluginIDPattern      = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,48}$`)
	publisherPattern     = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{1,63}$`)
	versionPattern       = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`)
	tokenPattern         = regexp.MustCompile(`^[A-Za-z0-9._:/-]+$`)
	iconTokenPattern     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)
	contractTokenPattern = regexp.MustCompile(`^[A-Za-z0-9._:/@-]+$`)
	hostPattern          = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*(:[0-9]{1,5})?$`)
	wildcardHostPattern  = regexp.MustCompile(`^\*\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*(:[0-9]{1,5})?$`)

	highRiskScopeSet = map[string]struct{}{
		"auth:challenge:respond": {},
		"mail:send":              {},
	}
)

// CompatibilityManifest declares the core platform contracts a v4 plugin requires.
// core_sdk is mandatory; host_abi and host_api are optional and checked when declared.
type CompatibilityManifest struct {
	HostABI       string `json:"host_abi,omitempty"`
	HostAPI       string `json:"host_api,omitempty"`
	CoreSDK       string `json:"core_sdk"`
	UrmailVersion string `json:"urmail_version,omitempty"`
	TestedUpTo    string `json:"tested_up_to,omitempty"`
	// UIContract is the minimum core UI contract version (data-um-* / --um-*
	// surface) the plugin frontend was built against. Zero means undeclared (== 1).
	UIContract int `json:"ui_contract,omitempty"`
	// DSL is the optional version range of the core declarative view DSL the
	// application requires (EX-04, §5.14). host_call needs no field of its own: it is
	// expressed through the host_abi floor. A manifest that declares any field newer
	// than the 2.6 core (dsl, providers.ext, events_published, cap: provides,
	// core:workspace/collections/jobs/broker host capabilities, custom-event
	// subscriptions) must also declare a urmail_version floor of at least
	// contracts.NewFieldsMinCoreVersion; ParseManifest enforces this.
	DSL string `json:"dsl,omitempty"`
}

// BackendHookManifest declares a legacy filter or action bound to a
// named core hook (backend_hooks[]). Only the hook names registered in
// contracts.CoreContracts.Hooks with a matching dispatch mode are accepted.
type BackendHookManifest struct {
	Hook             string `json:"hook"`
	Type             string `json:"type"` // "filter" | "action"
	Priority         int    `json:"priority,omitempty"`
	TimeoutMS        int    `json:"timeout_ms,omitempty"`
	FailPolicy       string `json:"fail_policy,omitempty"`
	SecurityCritical bool   `json:"security_critical,omitempty"`
}

// FrontendManifest decodes the retired frontend block of archived v4 packages.
type FrontendManifest struct {
	Entry       string   `json:"entry,omitempty"`
	Stylesheets []string `json:"stylesheets,omitempty"`
	RenderMode  string   `json:"render_mode,omitempty"` // "esm" | "sandboxed_iframe"
}

// I18nManifest declares textdomain and locales directory for a v4 plugin.
type I18nManifest struct {
	Textdomain string `json:"textdomain"`
	LocalesDir string `json:"locales_dir,omitempty"`
}

// WasmManifest declares resource quotas for a WASM plugin in urmail-plugin-host.
type WasmManifest struct {
	MemoryMaxMB   int `json:"memory_max_mb,omitempty"`
	CallTimeoutMS int `json:"call_timeout_ms,omitempty"`
	TickTimeoutMS int `json:"tick_timeout_ms,omitempty"`
	HookTimeoutMS int `json:"hook_timeout_ms,omitempty"`
	MaxInstances  int `json:"max_instances,omitempty"`
}

// RouteManifest declares an HTTP or static route exposed by a plugin.
//
// Path is relative to the plugin namespace: the externally visible URL is
// "/_plugin/<plugin_id>" + path. Route authentication is always "public" (the
// plugin authenticates its own callers), so Auth only accepts "" or "public".
type RouteManifest struct {
	Path       string `json:"path"`
	Kind       string `json:"kind"`
	Auth       string `json:"auth,omitempty"`
	BridgePath string `json:"bridge_path,omitempty"`
	// AllowedScriptOrigins extends the CSP script-src of static routes. Entries
	// must be https origins without wildcards; they are part of the approved
	// permission snapshot.
	AllowedScriptOrigins []string `json:"allowed_script_origins,omitempty"`
	// FromLegacyPathPrefix marks a route of an already stored manifest that was
	// declared with the removed "path_prefix" key and normalized into Path by the
	// lenient stored-manifest decode. Such a Path is only meaningful for permission
	// snapshot comparison and display; it is never used for route matching (the
	// plugin host decodes its own copy of the manifest).
	FromLegacyPathPrefix bool `json:"-"`
}

// TickManifest declares a periodic background tick handled by on_tick.
type TickManifest struct {
	Name     string `json:"name"`
	Interval string `json:"interval"`
}

// ActionManifest declares an admin console management action handled by on_action.
type ActionManifest struct {
	ID       string `json:"id"`
	LabelKey string `json:"label_key"`
	Kind     string `json:"kind,omitempty"`
}

// HookManifest declares an SMTP/auth/message lifecycle hook in manifest.json.
type HookManifest struct {
	Stage            string `json:"stage"`
	Endpoint         string `json:"endpoint,omitempty"`
	Priority         int    `json:"priority,omitempty"`
	TimeoutMS        int    `json:"timeout_ms,omitempty"`
	FailPolicy       string `json:"fail_policy,omitempty"`
	SecurityCritical bool   `json:"security_critical,omitempty"`
}

// ConsoleMenuManifest declares an admin console menu entry contributed by a plugin.
type ConsoleMenuManifest struct {
	ID         string `json:"id"`
	LabelKey   string `json:"label_key"`
	Icon       string `json:"icon,omitempty"`
	Path       string `json:"path"`
	Permission string `json:"permission,omitempty"`
	Order      int    `json:"order,omitempty"`
}

// Manifest describes a urMail plugin (Plugin Manifest v4, the only supported schema).
type Manifest struct {
	SchemaVersion int    `json:"schema_version"`
	Kind          string `json:"kind,omitempty"`
	// Runtime 仅纯声明式应用使用（"declarative"，EX-08）；.urplug 清单的 ParseManifest 一律拒绝它。
	Runtime          string                 `json:"runtime,omitempty"`
	ID               string                 `json:"id"`
	Name             string                 `json:"name,omitempty"`
	Version          string                 `json:"version"`
	Publisher        string                 `json:"publisher,omitempty"`
	Description      string                 `json:"description,omitempty"`
	Icon             string                 `json:"icon,omitempty"`
	I18nConfig       *I18nManifest          `json:"-"`
	Author           string                 `json:"author,omitempty"`
	License          string                 `json:"license,omitempty"`
	Compatibility    *CompatibilityManifest `json:"compatibility,omitempty"`
	Wasm             *WasmManifest          `json:"wasm,omitempty"`
	HostCapabilities []string               `json:"host_capabilities,omitempty"`
	Provides         []string               `json:"provides,omitempty"`
	// EventsPublished declares the custom events this application publishes
	// (EX-14, EX-28): plugin.<id>.<name>.v<N>. Optional, Manifest v5 only.
	EventsPublished []contracts.PublishedEvent `json:"events_published,omitempty"`
	// Requires declares the capabilities this application calls through core:broker@1
	// (EX-14): cap:<app_id>.<name>@N. Calls additionally need an admin-approved binding.
	// Optional, Manifest v5 only.
	Requires []string `json:"requires,omitempty"`
	// Collections declares the declarative collections served by core:collections@1
	// (EX-12, EX-13): schema, indexes, visibility, retention and quota. Optional,
	// Manifest v5 only; it also requires the core:collections@1 host capability.
	Collections          []collections.Declaration `json:"collections,omitempty"`
	Scopes               []string                  `json:"scopes"`
	AccountLinking       *bool                     `json:"account_linking,omitempty"`
	DelegatedScopes      []string                  `json:"delegated_scopes,omitempty"`
	Events               []string                  `json:"events,omitempty"`
	Routes               []RouteManifest           `json:"routes,omitempty"`
	AllowedHosts         []string                  `json:"allowed_hosts,omitempty"`
	Ticks                []TickManifest            `json:"ticks,omitempty"`
	Actions              []ActionManifest          `json:"actions,omitempty"`
	Hooks                []HookManifest            `json:"hooks,omitempty"`
	BackendHooks         []BackendHookManifest     `json:"backend_hooks,omitempty"` // 已退役，保留解析
	Providers            *contracts.Providers      `json:"providers,omitempty"`
	Frontend             *FrontendManifest         `json:"frontend,omitempty"` // 已退役，保留解析
	ConsoleMenus         []ConsoleMenuManifest     `json:"console_menus,omitempty"`
	UserSettingsSchema   json.RawMessage           `json:"user_settings_schema,omitempty"`
	PlatformConfigSchema json.RawMessage           `json:"platform_config_schema,omitempty"`
	ConfigSchema         json.RawMessage           `json:"config_schema"`

	// 以下字段只属于纯声明式应用（runtime:"declarative"，设计 §5.12），见 manifest_declarative.go。
	Views               []DeclarativeView               `json:"views,omitempty"`
	Forms               []DeclarativeForm               `json:"forms,omitempty"`
	Nav                 []DeclarativeNavItem            `json:"nav,omitempty"`
	DashboardWidgets    []DeclarativeWidget             `json:"dashboard_widgets,omitempty"`
	Search              *DeclarativeSearch              `json:"search,omitempty"`
	NotificationSources []DeclarativeNotificationSource `json:"notification_sources,omitempty"`
	Reminders           []DeclarativeReminder           `json:"reminders,omitempty"`
	Operations          []DeclarativeOperation          `json:"operations,omitempty"`
}

type manifestFields Manifest

// UnmarshalJSON decodes a stored Manifest (for example a row of integration.plugins).
// It is deliberately lenient: unknown keys left over from removed contracts are
// ignored and an unrecognized "i18n" shape is dropped, so a stored legacy row can
// still be listed, evaluated (and reported incompatible) instead of failing to
// load. Input from outside the core must go through ParseManifest.
func (m *Manifest) UnmarshalJSON(data []byte) error {
	var rawDec struct {
		manifestFields
		RawI18n json.RawMessage `json:"i18n,omitempty"`
		// RawRoutes shadows the embedded Routes field so stored routes can be decoded
		// with the legacy path_prefix key folded into Path.
		RawRoutes json.RawMessage `json:"routes,omitempty"`
	}
	if err := json.Unmarshal(data, &rawDec); err != nil {
		return err
	}
	*m = Manifest(rawDec.manifestFields)
	routes, err := decodeStoredRoutes(rawDec.RawRoutes)
	if err != nil {
		return err
	}
	m.Routes = routes
	if cfg, err := decodePluginI18n(rawDec.RawI18n); err == nil {
		m.I18nConfig = cfg
	}
	return nil
}

// decodeStoredRoutes decodes routes[] of a stored manifest. Manifests stored by
// releases that predate Plugin Manifest v4 routes (for example the installed official
// telegram-bot 3.0.x) declare routes with "path_prefix"; the value is mapped to Path
// (read-side normalization only) so permission snapshots of stored rows compare
// against new manifests on the same key. A route that declares both keys keeps path.
func decodeStoredRoutes(raw json.RawMessage) ([]RouteManifest, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil //nolint:nilnil // An omitted optional i18n declaration decodes to a nil manifest.
	}
	var stored []struct {
		RouteManifest
		LegacyPathPrefix string `json:"path_prefix,omitempty"`
	}
	if err := json.Unmarshal(trimmed, &stored); err != nil {
		return nil, err
	}
	out := make([]RouteManifest, 0, len(stored))
	for _, r := range stored {
		route := r.RouteManifest
		if strings.TrimSpace(route.Path) == "" && strings.TrimSpace(r.LegacyPathPrefix) != "" {
			route.Path = strings.TrimSpace(r.LegacyPathPrefix)
			route.FromLegacyPathPrefix = true
		}
		out = append(out, route)
	}
	return out, nil
}

// MarshalJSON encodes Manifest while preserving I18nConfig under the "i18n" key.
func (m Manifest) MarshalJSON() ([]byte, error) {
	if m.I18nConfig != nil {
		return json.Marshal(struct {
			manifestFields
			I18n *I18nManifest `json:"i18n,omitempty"`
		}{
			manifestFields: manifestFields(m),
			I18n:           m.I18nConfig,
		})
	}
	return json.Marshal(manifestFields(m))
}

// checkSchemaVersion returns upgrade guidance before validating version-specific fields.
func checkSchemaVersion(raw []byte) error {
	var probe struct {
		SchemaVersion *int `json:"schema_version"`
	}
	// A decode error is reported by the strict decoder afterwards.
	_ = json.Unmarshal(raw, &probe)
	switch {
	case probe.SchemaVersion == nil:
		return fmt.Errorf("%w: schema_version is required; upgrade to Plugin Manifest v%d for the current App Platform (see sdk/DEVELOPER_GUIDE.md)",
			ErrUnsupportedSchemaVersion, contracts.AppPlatformManifestVersion)
	case *probe.SchemaVersion != SupportedSchemaVersion && *probe.SchemaVersion != contracts.AppPlatformManifestVersion:
		return fmt.Errorf("%w: schema_version %d is unsupported; upgrade to a release built for schema_version %d or %d",
			ErrUnsupportedSchemaVersion, *probe.SchemaVersion, SupportedSchemaVersion, contracts.AppPlatformManifestVersion)
	}
	return nil
}

// removedManifestKeys lists top-level manifest keys of removed contracts and the
// hint reported when a v4 manifest still declares one.
var removedManifestKeys = map[string]string{
	"ui_slots":         "declare supported extension points in providers.ui_actions",
	"nav_placement":    "declare navigation in providers.nav",
	"command_actions":  "declare commands in providers.ui_actions",
	"home_widgets":     "declare home widgets in providers.dashboard_widgets",
	"runtime":          "the container runtime block was removed; plugins are WASM packages (wasm)",
	"min_host_version": "min_host_version was removed; use compatibility.urmail_version",
}

// checkRemovedKeys rejects removed contract keys with an actionable message:
// top-level keys, routes[].path_prefix (use routes[].path) and
// routes[].auth "plugin_session" (routes are always public).
func checkRemovedKeys(raw []byte) error {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return nil // reported by the strict decoder
	}
	keys := make([]string, 0, len(removedManifestKeys))
	for k := range removedManifestKeys {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if _, ok := top[k]; ok {
			return fmt.Errorf("%w: field %q was removed: %s", ErrInvalidManifest, k, removedManifestKeys[k])
		}
	}
	var version int
	_ = json.Unmarshal(top["schema_version"], &version)
	if version == contracts.AppPlatformManifestVersion {
		for _, key := range []string{"frontend", "backend_hooks", "events"} {
			if _, exists := top[key]; exists {
				return fmt.Errorf("%w: %s must use a v5 Provider declaration", ErrInvalidManifest, key)
			}
		}
	}
	var routes []map[string]json.RawMessage
	if json.Unmarshal(top["routes"], &routes) == nil {
		for i, r := range routes {
			if _, ok := r["path_prefix"]; ok {
				return fmt.Errorf("%w: routes[%d].path_prefix was removed: use routes[].path (relative to /_plugin/<id>)", ErrInvalidManifest, i)
			}
		}
	}
	return nil
}

// ParseManifest decodes and strictly validates a plugin manifest.json payload.
// During the release preparation, both v4 and v5 packages can be parsed.
// The production cutover will retire v4 installation and loading.
func ParseManifest(raw []byte) (Manifest, error) {
	return ParseManifestWith(raw, contracts.BuiltinDescriptors())
}

// ParseManifestWith is ParseManifest with an explicit contract descriptor set used to
// validate providers.ext. ParseManifest uses the built-in set, in which no contract
// accepts ext declarations until a core release registers one (contract packs are
// deferred, EX-26); the explicit set is the overlay point for them.
func ParseManifestWith(raw []byte, descriptors contracts.DescriptorSet) (Manifest, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return Manifest{}, fmt.Errorf("%w: empty manifest", ErrInvalidManifest)
	}
	if err := checkSchemaVersion(raw); err != nil {
		return Manifest{}, err
	}
	if err := checkRemovedKeys(raw); err != nil {
		return Manifest{}, err
	}
	if err := rejectDeclarativeOnlyKeys(raw); err != nil {
		return Manifest{}, err
	}

	type manifestDecode struct {
		manifestFields
		RawI18n json.RawMessage `json:"i18n,omitempty"`
	}

	var rawDec manifestDecode
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rawDec); err != nil {
		return Manifest{}, fmt.Errorf("%w: decode: %w", ErrInvalidManifest, err)
	}
	if dec.More() {
		return Manifest{}, fmt.Errorf("%w: trailing JSON data", ErrInvalidManifest)
	}
	m := Manifest(rawDec.manifestFields)

	if !pluginIDPattern.MatchString(m.ID) {
		return Manifest{}, fmt.Errorf("%w: id %q must be a lowercase slug (2-49 chars, [a-z0-9-])", ErrInvalidManifest, m.ID)
	}
	if !versionPattern.MatchString(m.Version) {
		return Manifest{}, fmt.Errorf("%w: invalid version %q", ErrInvalidManifest, m.Version)
	}
	if m.Publisher != "" && !publisherPattern.MatchString(m.Publisher) {
		return Manifest{}, fmt.Errorf("%w: invalid publisher %q", ErrInvalidManifest, m.Publisher)
	}

	cfg, err := decodePluginI18n(rawDec.RawI18n)
	if err != nil {
		return Manifest{}, err
	}
	m.I18nConfig = cfg

	if err := validateManifestV4(&m); err != nil {
		return Manifest{}, err
	}
	if m.SchemaVersion == contracts.AppPlatformManifestVersion {
		if err := validateProviderManifest(&m, descriptors); err != nil {
			return Manifest{}, err
		}
		if err := validateExtensionDeclarations(&m); err != nil {
			return Manifest{}, err
		}
	} else if m.Providers != nil {
		return Manifest{}, fmt.Errorf("%w: providers requires manifest v5", ErrInvalidManifest)
	} else if err := rejectV5OnlyExtensions(&m); err != nil {
		return Manifest{}, err
	}

	for _, scope := range m.Scopes {
		if !tokenPattern.MatchString(scope) {
			return Manifest{}, fmt.Errorf("%w: invalid scope %q", ErrInvalidManifest, scope)
		}
	}
	for _, scope := range m.DelegatedScopes {
		if !tokenPattern.MatchString(scope) {
			return Manifest{}, fmt.Errorf("%w: invalid delegated_scope %q", ErrInvalidManifest, scope)
		}
	}
	if err := validateWorkspaceScopes(m.Scopes, m.DelegatedScopes); err != nil {
		return Manifest{}, err
	}
	for _, ev := range m.Events {
		if !tokenPattern.MatchString(ev) {
			return Manifest{}, fmt.Errorf("%w: invalid event %q", ErrInvalidManifest, ev)
		}
	}

	if m.Wasm != nil {
		if err := normalizeAndValidateWasm(m.Wasm); err != nil {
			return Manifest{}, err
		}
	}

	for i := range m.Routes {
		if m.SchemaVersion == contracts.AppPlatformManifestVersion &&
			m.Routes[i].Kind == RouteKindStatic && len(m.Routes[i].AllowedScriptOrigins) > 0 {
			return Manifest{}, fmt.Errorf("%w: static routes cannot declare script origins", ErrInvalidManifest)
		}
		if err := normalizeAndValidateRoute(i, &m.Routes[i]); err != nil {
			return Manifest{}, err
		}
	}
	for _, route := range m.Routes {
		if route.Kind != RouteKindSandbox {
			continue
		}
		if m.SchemaVersion != contracts.AppPlatformManifestVersion {
			return Manifest{}, fmt.Errorf("%w: sandbox routes require manifest v5", ErrInvalidManifest)
		}
		if route.BridgePath != "" && !slices.ContainsFunc(m.Routes, func(target RouteManifest) bool {
			return target.Kind == RouteKindHTTP && target.Path == route.BridgePath
		}) {
			return Manifest{}, fmt.Errorf("%w: bridge path %q requires a matching HTTP route", ErrInvalidManifest, route.BridgePath)
		}
	}

	for i, host := range m.AllowedHosts {
		h := strings.TrimSpace(host)
		if !IsValidAllowedHostPattern(h) {
			return Manifest{}, fmt.Errorf("%w: allowed_hosts[%d] invalid host %q", ErrInvalidManifest, i, host)
		}
		m.AllowedHosts[i] = strings.ToLower(h)
	}

	if len(m.Ticks) > maxManifestTicks {
		return Manifest{}, fmt.Errorf("%w: ticks count %d exceeds max %d", ErrInvalidManifest, len(m.Ticks), maxManifestTicks)
	}
	for i, tick := range m.Ticks {
		if !tokenPattern.MatchString(tick.Name) {
			return Manifest{}, fmt.Errorf("%w: ticks[%d] invalid name %q", ErrInvalidManifest, i, tick.Name)
		}
		d, err := time.ParseDuration(tick.Interval)
		if err != nil || d < minManifestTickInterval {
			return Manifest{}, fmt.Errorf("%w: ticks[%d] invalid interval %q (must be >= 1s)", ErrInvalidManifest, i, tick.Interval)
		}
	}

	for i, act := range m.Actions {
		if !tokenPattern.MatchString(act.ID) {
			return Manifest{}, fmt.Errorf("%w: actions[%d] invalid id %q", ErrInvalidManifest, i, act.ID)
		}
		if strings.TrimSpace(act.LabelKey) == "" {
			return Manifest{}, fmt.Errorf("%w: actions[%d] label_key is required", ErrInvalidManifest, i)
		}
	}

	for i, cm := range m.ConsoleMenus {
		if !tokenPattern.MatchString(cm.ID) {
			return Manifest{}, fmt.Errorf("%w: console_menus[%d] invalid id %q", ErrInvalidManifest, i, cm.ID)
		}
		if strings.TrimSpace(cm.LabelKey) == "" {
			return Manifest{}, fmt.Errorf("%w: console_menus[%d] label_key is required", ErrInvalidManifest, i)
		}
		p := strings.TrimSpace(cm.Path)
		if p == "" || !strings.HasPrefix(p, "/") || strings.Contains(p, "..") {
			return Manifest{}, fmt.Errorf("%w: console_menus[%d] invalid path %q", ErrInvalidManifest, i, cm.Path)
		}
	}
	if len(bytes.TrimSpace(m.UserSettingsSchema)) > 0 {
		trimmedUser := bytes.TrimSpace(m.UserSettingsSchema)
		var userObj map[string]any
		if err := json.Unmarshal(trimmedUser, &userObj); err != nil || userObj == nil {
			return Manifest{}, fmt.Errorf("%w: user_settings_schema must be a valid JSON object", ErrInvalidManifest)
		}
		m.UserSettingsSchema = trimmedUser
	}

	if len(bytes.TrimSpace(m.PlatformConfigSchema)) > 0 {
		trimmedPlat := bytes.TrimSpace(m.PlatformConfigSchema)
		var platObj map[string]any
		if err := json.Unmarshal(trimmedPlat, &platObj); err != nil || platObj == nil {
			return Manifest{}, fmt.Errorf("%w: platform_config_schema must be a valid JSON object", ErrInvalidManifest)
		}
		m.PlatformConfigSchema = trimmedPlat
	}

	schemaTrimmed := bytes.TrimSpace(m.ConfigSchema)
	if len(schemaTrimmed) == 0 {
		return Manifest{}, fmt.Errorf("%w: config_schema is required and must be a JSON object", ErrInvalidManifest)
	}
	var schemaObj map[string]any
	if err := json.Unmarshal(schemaTrimmed, &schemaObj); err != nil || schemaObj == nil {
		return Manifest{}, fmt.Errorf("%w: config_schema must be a valid JSON object", ErrInvalidManifest)
	}
	m.ConfigSchema = schemaTrimmed

	return m, nil
}

func normalizeAndValidateWasm(w *WasmManifest) error {
	if w.MemoryMaxMB == 0 {
		w.MemoryMaxMB = DefaultWasmMemoryMaxMB
	} else if w.MemoryMaxMB < 0 || w.MemoryMaxMB > MaxWasmMemoryMaxMB {
		return fmt.Errorf("%w: wasm.memory_max_mb %d must be in (0, %d]", ErrInvalidManifest, w.MemoryMaxMB, MaxWasmMemoryMaxMB)
	}
	if w.CallTimeoutMS == 0 {
		w.CallTimeoutMS = DefaultWasmCallTimeoutMS
	} else if w.CallTimeoutMS < 0 || w.CallTimeoutMS > MaxWasmCallTimeoutMS {
		return fmt.Errorf("%w: wasm.call_timeout_ms %d must be in (0, %d]", ErrInvalidManifest, w.CallTimeoutMS, MaxWasmCallTimeoutMS)
	}
	if w.TickTimeoutMS == 0 {
		w.TickTimeoutMS = DefaultWasmTickTimeoutMS
	} else if w.TickTimeoutMS < 0 || w.TickTimeoutMS > MaxWasmTickTimeoutMS {
		return fmt.Errorf("%w: wasm.tick_timeout_ms %d must be in (0, %d]", ErrInvalidManifest, w.TickTimeoutMS, MaxWasmTickTimeoutMS)
	}
	if w.HookTimeoutMS < 0 || w.HookTimeoutMS > MaxWasmHookTimeoutMS {
		return fmt.Errorf("%w: wasm.hook_timeout_ms %d must be in [0, %d]", ErrInvalidManifest, w.HookTimeoutMS, MaxWasmHookTimeoutMS)
	}
	if w.MaxInstances == 0 {
		w.MaxInstances = DefaultWasmMaxInstances
	} else if w.MaxInstances < 0 || w.MaxInstances > MaxWasmMaxInstances {
		return fmt.Errorf("%w: wasm.max_instances %d must be in (0, %d]", ErrInvalidManifest, w.MaxInstances, MaxWasmMaxInstances)
	}
	return nil
}

const (
	maxManifestTicks        = 8
	minManifestTickInterval = time.Second
)

// routePathPattern is the allowed charset for plugin-relative route paths.
var routePathPattern = regexp.MustCompile(`^/[A-Za-z0-9._~/-]*$`)

func normalizeAndValidateRoute(idx int, r *RouteManifest) error {
	p := strings.TrimSpace(r.Path)
	// The path is relative to the plugin namespace (/_plugin/<id>), so it only
	// needs to be a well-formed relative path; there is no reserved-prefix list.
	if p == "" || len(p) > MaxRoutePathLen || !routePathPattern.MatchString(p) ||
		strings.Contains(p, "..") || strings.Contains(p, "//") {
		return fmt.Errorf("%w: routes[%d] invalid path %q (must start with /, use [A-Za-z0-9._~/-], no \"..\" or \"//\", max %d chars)",
			ErrInvalidManifest, idx, p, MaxRoutePathLen)
	}
	r.Path = p

	switch r.Kind {
	case RouteKindHTTP, RouteKindStatic, RouteKindSandbox:
	default:
		return fmt.Errorf("%w: routes[%d] invalid kind %q", ErrInvalidManifest, idx, r.Kind)
	}
	if r.Kind == RouteKindSandbox && (p == "/" || strings.HasSuffix(p, "/")) {
		return fmt.Errorf("%w: sandbox route must have a non-root path without a trailing slash", ErrInvalidManifest)
	}
	if r.BridgePath != "" && (r.Kind != RouteKindSandbox || !strings.HasPrefix(r.BridgePath, p+"/")) {
		return fmt.Errorf("%w: bridge_path must be a route below the sandbox", ErrInvalidManifest)
	}

	switch r.Auth {
	case "", RouteAuthPublic:
		r.Auth = RouteAuthPublic
	default:
		return fmt.Errorf("%w: routes[%d] auth %q must be public", ErrInvalidManifest, idx, r.Auth)
	}

	origins, err := normalizeScriptOrigins(r.AllowedScriptOrigins)
	if err != nil {
		return fmt.Errorf("%w: routes[%d] allowed_script_origins: %w", ErrInvalidManifest, idx, err)
	}
	if len(origins) > 0 && r.Kind != RouteKindStatic && r.Kind != RouteKindSandbox {
		return fmt.Errorf("%w: routes[%d] allowed_script_origins is only valid for static routes", ErrInvalidManifest, idx)
	}
	r.AllowedScriptOrigins = origins
	return nil
}

// normalizeScriptOrigins validates and canonicalizes a list of https origins.
func normalizeScriptOrigins(in []string) ([]string, error) {
	if len(in) == 0 {
		return nil, nil
	}
	if len(in) > MaxRouteScriptOrigins {
		return nil, fmt.Errorf("at most %d origins are allowed", MaxRouteScriptOrigins)
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		o := strings.TrimSpace(raw)
		if o == "" || strings.Contains(o, "*") {
			return nil, fmt.Errorf("origin %q must not be empty or contain wildcards", raw)
		}
		u, err := url.Parse(o)
		if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Host == "" || u.User != nil ||
			u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
			return nil, fmt.Errorf("origin %q must be a bare https origin (https://host[:port])", raw)
		}
		if !hostPattern.MatchString(u.Host) {
			return nil, fmt.Errorf("origin %q has an invalid host", raw)
		}
		canonical := "https://" + strings.ToLower(u.Host)
		if _, dup := seen[canonical]; dup {
			continue
		}
		seen[canonical] = struct{}{}
		out = append(out, canonical)
	}
	return out, nil
}

// IsValidAllowedHostPattern reports whether pattern is a valid manifest/approved
// outbound host entry (exact host, *.domain.tld wildcard, or "*" for any public HTTPS host).
func IsValidAllowedHostPattern(pattern string) bool {
	p := strings.TrimSpace(pattern)
	if p == "" {
		return false
	}
	if p == "*" {
		return true
	}
	return hostPattern.MatchString(p) || wildcardHostPattern.MatchString(p)
}

// SupportsAccountLinking reports whether this plugin supports user-level
// external account linking (bind tokens and account links).
func (m Manifest) SupportsAccountLinking() bool {
	if m.AccountLinking != nil {
		return *m.AccountLinking
	}
	return len(m.DelegatedScopes) > 0
}

// HighRiskScopes derives the high-risk subset of scopes and delegated_scopes
// using the core platform's sensitive-permission registry (never trusting
// plugin-supplied flags).
func (m Manifest) HighRiskScopes() []string {
	seen := make(map[string]struct{})
	var out []string
	for _, s := range m.Scopes {
		if _, high := highRiskScopeSet[s]; high {
			if _, ok := seen[s]; !ok {
				seen[s] = struct{}{}
				out = append(out, s)
			}
		}
	}
	for _, s := range m.DelegatedScopes {
		if _, high := highRiskScopeSet[s]; high {
			if _, ok := seen[s]; !ok {
				seen[s] = struct{}{}
				out = append(out, s)
			}
		}
	}
	sort.Strings(out)
	return out
}

// ExtractPasswordFields returns sorted dot-separated property paths from a JSON
// Schema that declare `"format": "password"`.
func ExtractPasswordFields(schema json.RawMessage) []string {
	trimmed := bytes.TrimSpace(schema)
	if len(trimmed) == 0 {
		return nil
	}
	var root map[string]any
	if err := json.Unmarshal(trimmed, &root); err != nil || root == nil {
		return nil
	}
	var paths []string
	collectPasswordFields("", root, &paths)
	sort.Strings(paths)
	return paths
}

func collectPasswordFields(prefix string, node map[string]any, out *[]string) {
	props, ok := node["properties"].(map[string]any)
	if !ok {
		return
	}
	for k, v := range props {
		propMap, ok := v.(map[string]any)
		if !ok {
			continue
		}
		fullPath := k
		if prefix != "" {
			fullPath = prefix + "." + k
		}
		if fmtStr, ok := propMap["format"].(string); ok && fmtStr == "password" {
			*out = append(*out, fullPath)
		}
		if _, hasSubProps := propMap["properties"].(map[string]any); hasSubProps {
			collectPasswordFields(fullPath, propMap, out)
		}
	}
}

// decodePluginI18n decodes the manifest "i18n" key, which must be an object
// {"textdomain": "...", "locales_dir": "..."}. Absent or null yields (nil, nil).
func decodePluginI18n(raw json.RawMessage) (*I18nManifest, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil //nolint:nilnil // An omitted optional i18n declaration decodes to a nil manifest.
	}
	var cfg I18nManifest
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("%w: i18n must be an object {textdomain, locales_dir}: %w", ErrInvalidManifest, err)
	}
	if strings.TrimSpace(cfg.Textdomain) == "" {
		return nil, fmt.Errorf("%w: i18n.textdomain is required", ErrInvalidManifest)
	}
	return &cfg, nil
}

func validateManifestV4(m *Manifest) error {
	if m.Kind != "" && m.Kind != "plugin" {
		return fmt.Errorf("%w: kind %q must be \"plugin\" or empty", ErrInvalidManifest, m.Kind)
	}
	if m.Compatibility == nil {
		return fmt.Errorf("%w: compatibility block is required", ErrInvalidManifest)
	}
	if strings.TrimSpace(m.Compatibility.CoreSDK) == "" {
		return fmt.Errorf("%w: compatibility.core_sdk is required (for example \"^%s\")", ErrInvalidManifest, contracts.CurrentCoreSDK)
	}
	if err := contracts.ValidateRange(m.Compatibility.CoreSDK); err != nil {
		return fmt.Errorf("%w: compatibility.core_sdk %q: %w", ErrInvalidManifest, m.Compatibility.CoreSDK, err)
	}
	if err := contracts.ValidateUIContract(m.Compatibility.UIContract); err != nil {
		return fmt.Errorf("%w: compatibility.ui_contract: %w", ErrInvalidManifest, err)
	}
	if strings.TrimSpace(m.Compatibility.HostABI) != "" {
		if err := contracts.ValidateRange(m.Compatibility.HostABI); err != nil {
			return fmt.Errorf("%w: compatibility.host_abi %q: %w", ErrInvalidManifest, m.Compatibility.HostABI, err)
		}
	}
	if strings.TrimSpace(m.Compatibility.HostAPI) != "" {
		if err := contracts.ValidateRange(m.Compatibility.HostAPI); err != nil {
			return fmt.Errorf("%w: compatibility.host_api %q: %w", ErrInvalidManifest, m.Compatibility.HostAPI, err)
		}
	}
	if strings.TrimSpace(m.Compatibility.UrmailVersion) != "" {
		if err := contracts.ValidateRange(m.Compatibility.UrmailVersion); err != nil {
			return fmt.Errorf("%w: compatibility.urmail_version %q: %w", ErrInvalidManifest, m.Compatibility.UrmailVersion, err)
		}
	}
	if strings.TrimSpace(m.Compatibility.TestedUpTo) != "" {
		if _, err := contracts.ParseSemVer(m.Compatibility.TestedUpTo); err != nil {
			return fmt.Errorf("%w: compatibility.tested_up_to %q: %w", ErrInvalidManifest, m.Compatibility.TestedUpTo, err)
		}
	}

	for i, capID := range m.HostCapabilities {
		if !contractTokenPattern.MatchString(capID) {
			return fmt.Errorf("%w: host_capabilities[%d] invalid %q", ErrInvalidManifest, i, capID)
		}
	}
	for i, prov := range m.Provides {
		if !contractTokenPattern.MatchString(prov) {
			return fmt.Errorf("%w: provides[%d] invalid %q", ErrInvalidManifest, i, prov)
		}
	}

	for i, h := range m.Hooks {
		if strings.TrimSpace(h.Stage) == "" || !contractTokenPattern.MatchString(h.Stage) {
			return fmt.Errorf("%w: hooks[%d] invalid stage %q", ErrInvalidManifest, i, h.Stage)
		}
		if h.TimeoutMS < 0 || h.TimeoutMS > MaxHookTimeoutMS {
			return fmt.Errorf("%w: hooks[%d] timeout_ms %d must be in [0, %d]", ErrInvalidManifest, i, h.TimeoutMS, MaxHookTimeoutMS)
		}
		switch h.FailPolicy {
		case "", FailPolicyOpen:
		case FailPolicyClosed:
			if !h.SecurityCritical {
				return fmt.Errorf("%w: hooks[%d] fail-closed requires security_critical: true", ErrInvalidManifest, i)
			}
		default:
			return fmt.Errorf("%w: hooks[%d] invalid fail_policy %q", ErrInvalidManifest, i, h.FailPolicy)
		}
	}

	for i, bh := range m.BackendHooks {
		if strings.TrimSpace(bh.Hook) == "" || !contractTokenPattern.MatchString(bh.Hook) {
			return fmt.Errorf("%w: backend_hooks[%d] invalid hook %q", ErrInvalidManifest, i, bh.Hook)
		}
		switch bh.Type {
		case "filter", "action":
		default:
			return fmt.Errorf("%w: backend_hooks[%d] type %q must be \"filter\" or \"action\"", ErrInvalidManifest, i, bh.Type)
		}
		if bh.TimeoutMS < 0 || bh.TimeoutMS > MaxHookTimeoutMS {
			return fmt.Errorf("%w: backend_hooks[%d] timeout_ms %d must be in [0, %d]", ErrInvalidManifest, i, bh.TimeoutMS, MaxHookTimeoutMS)
		}
		switch bh.FailPolicy {
		case "", FailPolicyOpen:
		case FailPolicyClosed:
			if !bh.SecurityCritical {
				return fmt.Errorf("%w: backend_hooks[%d] fail-closed requires security_critical: true", ErrInvalidManifest, i)
			}
		default:
			return fmt.Errorf("%w: backend_hooks[%d] invalid fail_policy %q", ErrInvalidManifest, i, bh.FailPolicy)
		}
	}

	if m.Frontend != nil {
		switch m.Frontend.RenderMode {
		case "", "esm", "sandboxed_iframe":
		default:
			return fmt.Errorf("%w: frontend.render_mode %q must be \"esm\" or \"sandboxed_iframe\"", ErrInvalidManifest, m.Frontend.RenderMode)
		}
		if strings.TrimSpace(m.Frontend.Entry) != "" {
			cleaned, err := sanitizePluginRelPath(m.Frontend.Entry)
			if err != nil {
				return fmt.Errorf("%w: frontend.entry %q: %w", ErrInvalidManifest, m.Frontend.Entry, err)
			}
			m.Frontend.Entry = cleaned
		}
		for i, css := range m.Frontend.Stylesheets {
			cleaned, err := sanitizePluginRelPath(css)
			if err != nil {
				return fmt.Errorf("%w: frontend.stylesheets[%d] %q: %w", ErrInvalidManifest, i, css, err)
			}
			if !strings.HasSuffix(strings.ToLower(cleaned), ".css") {
				return fmt.Errorf("%w: frontend.stylesheets[%d] %q must be a .css file", ErrInvalidManifest, i, css)
			}
			m.Frontend.Stylesheets[i] = cleaned
		}
	}

	if m.I18nConfig != nil {
		if !tokenPattern.MatchString(m.I18nConfig.Textdomain) {
			return fmt.Errorf("%w: i18n.textdomain %q is invalid", ErrInvalidManifest, m.I18nConfig.Textdomain)
		}
		if strings.TrimSpace(m.I18nConfig.LocalesDir) != "" {
			cleaned, err := sanitizePluginRelPath(m.I18nConfig.LocalesDir)
			if err != nil {
				return fmt.Errorf("%w: i18n.locales_dir %q: %w", ErrInvalidManifest, m.I18nConfig.LocalesDir, err)
			}
			m.I18nConfig.LocalesDir = cleaned
		}
	}

	if strings.TrimSpace(m.Icon) != "" {
		normalized, err := validatePluginIcon(m.Icon)
		if err != nil {
			return fmt.Errorf("%w: icon %q: %w", ErrInvalidManifest, m.Icon, err)
		}
		m.Icon = normalized
	}

	return nil
}

func validatePluginIcon(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	if strings.Contains(s, "://") || strings.ContainsRune(s, '\\') || strings.HasPrefix(s, "/") || strings.Contains(s, "..") {
		return "", errors.New("icon must be an icon name or safe relative asset path")
	}
	if strings.Contains(s, "/") || strings.Contains(s, ".") {
		cleaned, err := sanitizePluginRelPath(s)
		if err != nil {
			return "", err
		}
		switch strings.ToLower(path.Ext(cleaned)) {
		case ".svg", ".png", ".webp", ".jpg", ".jpeg":
			return cleaned, nil
		default:
			return "", errors.New("icon asset must be .svg, .png, .webp, .jpg, or .jpeg")
		}
	}
	if !iconTokenPattern.MatchString(s) {
		return "", errors.New("invalid icon name")
	}
	return s, nil
}

func sanitizePluginRelPath(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsRune(s, '\\') || strings.HasPrefix(s, "/") {
		return "", errors.New("path must be relative")
	}
	for _, seg := range strings.Split(s, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", errors.New("invalid path segment")
		}
	}
	return s, nil
}

// EffectiveCompatibility converts the manifest into contracts.PluginCompatInput.
// A manifest without a compatibility block yields an input without core_sdk,
// which contracts.EvaluatePlugin reports as incompatible.
func (m Manifest) EffectiveCompatibility() contracts.PluginCompatInput {
	in := contracts.PluginCompatInput{
		ManifestSchema:   m.SchemaVersion,
		Hooks:            toHookCompatSpecs(m.Hooks),
		BackendHooks:     toBackendHookSpecs(m.BackendHooks),
		Provides:         slices.Clone(m.Provides),
		Events:           m.DeclaredEvents(),
		HostCapabilities: slices.Clone(m.HostCapabilities),
		AppID:            m.ID,
		PublishedEvents:  slices.Clone(m.EventsPublished),
	}
	if m.Compatibility != nil {
		in.DSL = m.Compatibility.DSL
		in.HostABI = m.Compatibility.HostABI
		in.HostAPI = m.Compatibility.HostAPI
		in.CoreSDK = m.Compatibility.CoreSDK
		in.UrmailVersion = m.Compatibility.UrmailVersion
		in.TestedUpTo = m.Compatibility.TestedUpTo
		in.UIContract = m.Compatibility.UIContract
	}
	return in
}

// DefaultBackendHookTimeoutMS is the effective timeout of a backend hook that
// does not declare timeout_ms (mirrors the plugin host default).
const DefaultBackendHookTimeoutMS = contracts.DefaultBackendHookTimeoutMS

// PermissionSnapshot returns the security-sensitive permissions declared by this manifest
// for upgrade permission diffing. Backend hooks and route script origins are part of the
// snapshot so that any enlargement requires operator re-approval.
func (m Manifest) PermissionSnapshot() contracts.PermissionSnapshot {
	return contracts.PermissionSnapshot{
		Scopes:           slices.Clone(m.Scopes),
		DelegatedScopes:  slices.Clone(m.DelegatedScopes),
		HostCapabilities: slices.Clone(m.HostCapabilities),
		AllowedHosts:     slices.Clone(m.AllowedHosts),
		Routes:           routeSnapshotEntries(m.Routes),
		ProviderAccess:   m.Providers.AccessEntries(m.DeclaredEvents()),
		Hooks:            toHookCompatSpecs(m.Hooks),
		BackendHooks:     toBackendHookSpecs(m.BackendHooks),
		PublishedEvents:  publishedEventSnapshotEntries(m),
		Provides:         extensionProvides(m),
		Requires:         slices.Clone(m.Requires),
		Collections:      declarativeCollections(m),
		DeclarativeOps:   declarativeOps(m),
	}
}

// declarativeCollections / declarativeOps 只对纯声明式应用填充：它没有可审查的代码，
// 批准内容就是它会创建的集合与能做的白名单操作 / 提醒。wasm 应用的行为不变。
func declarativeCollections(m Manifest) []string {
	if !m.IsDeclarative() {
		return nil
	}
	colls, _ := declarativeSnapshotEntries(m)
	return colls
}

func declarativeOps(m Manifest) []string {
	if !m.IsDeclarative() {
		return nil
	}
	_, ops := declarativeSnapshotEntries(m)
	return ops
}

// routeSnapshotEntries renders route paths plus per-route script origins as the
// string entries compared by contracts.ComputePermissionDiff.
func routeSnapshotEntries(routes []RouteManifest) []string {
	out := make([]string, 0, len(routes))
	for _, r := range routes {
		out = append(out, r.Path)
		if r.BridgePath != "" {
			out = append(out, r.Path+" bridge "+r.BridgePath)
		}
		for _, o := range r.AllowedScriptOrigins {
			out = append(out, r.Path+" script-src "+o)
		}
	}
	return out
}

func normalizedBackendHookTimeout(ms int) int {
	return contracts.NormalizeBackendHookTimeoutMS(ms)
}

// toBackendHookSpecs maps backend_hooks[] to their snapshot form. The timeout is
// normalized to the effective host default so an omitted timeout_ms compares equal
// to an explicit one with the same value.
func toBackendHookSpecs(hooks []BackendHookManifest) []contracts.BackendHookSpec {
	if len(hooks) == 0 {
		return nil
	}
	out := make([]contracts.BackendHookSpec, 0, len(hooks))
	for _, h := range hooks {
		fp := h.FailPolicy
		if fp == FailPolicyClosed {
			fp = "fail_closed"
		}
		out = append(out, contracts.BackendHookSpec{
			Hook:             h.Hook,
			Type:             h.Type,
			Priority:         h.Priority,
			TimeoutMS:        normalizedBackendHookTimeout(h.TimeoutMS),
			FailPolicy:       fp,
			SecurityCritical: h.SecurityCritical,
		})
	}
	return out
}

func toHookCompatSpecs(hooks []HookManifest) []contracts.HookCompatSpec {
	if len(hooks) == 0 {
		return nil
	}
	out := make([]contracts.HookCompatSpec, 0, len(hooks))
	for _, h := range hooks {
		fp := h.FailPolicy
		if fp == FailPolicyClosed {
			fp = "fail_closed"
		}
		out = append(out, contracts.HookCompatSpec{
			Stage:            h.Stage,
			TimeoutMS:        normalizedStageHookTimeout(h.TimeoutMS),
			FailPolicy:       fp,
			SecurityCritical: h.SecurityCritical,
		})
	}
	return out
}
