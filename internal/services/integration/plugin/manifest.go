// Package plugin implements the v2 WASM plugin manifest parser,
// .urplug package archive/signature verification, and plugin lifecycle service.
package plugin

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

// Plugin manifest constants for hook stages, fail policies, UI slots, WASM limits, and routes.
const (
	StageSMTPInbound    = "smtp.inbound"
	StageSMTPSubmission = "smtp.submission"

	FailPolicyOpen   = "fail-open"
	FailPolicyClosed = "fail-closed"

	MaxHookTimeoutMS   = 3000
	MaxV3HookTimeoutMS = 1500

	SlotNavMenu        = "nav_menu"
	SlotTenantSettings = "tenant_settings"
	SlotUserSettings   = "user_settings"
	SlotMailSidebar    = "mail_sidebar"
	SlotToolbarButton  = "toolbar_button"

	DefaultWasmMemoryMaxMB   = 64
	MaxWasmMemoryMaxMB       = 256
	DefaultWasmCallTimeoutMS = 5000
	MaxWasmCallTimeoutMS     = 60000
	DefaultWasmTickTimeoutMS = 5000
	MaxWasmTickTimeoutMS     = 60000
	MaxWasmHookTimeoutMS     = 1500
	DefaultWasmMaxInstances  = 4
	MaxWasmMaxInstances      = 64

	RouteKindHTTP   = "http"
	RouteKindStatic = "static"

	RouteAuthPublic        = "public"
	RouteAuthPluginSession = "plugin_session"
)

// NavPlacementValid lists the allowed values for Manifest.NavPlacement.
var NavPlacementValid = []string{"rail", "more", "settings_only"}

// Plugin manifest validation sentinel errors and patterns.
var (
	ErrInvalidManifest       = errors.New("plugin: invalid manifest")
	ErrReservedFieldNonEmpty = fmt.Errorf("%w: reserved field must be empty", ErrInvalidManifest)

	pluginIDPattern      = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,48}$`)
	publisherPattern     = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{1,63}$`)
	versionPattern       = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`)
	tokenPattern         = regexp.MustCompile(`^[A-Za-z0-9._:/-]+$`)
	contractTokenPattern = regexp.MustCompile(`^[A-Za-z0-9._:/@-]+$`)
	hostPattern          = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*(:[0-9]{1,5})?$`)
	wildcardHostPattern  = regexp.MustCompile(`^\*\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*(:[0-9]{1,5})?$`)

	highRiskScopeSet = map[string]struct{}{
		"auth:challenge:respond": {},
		"mail:send":              {},
	}
)

// RuntimeManifest declares how a legacy out-of-process plugin container runs.
// Retained for compatibility with builtin.go until Wave 3 cleanup.
type RuntimeManifest struct {
	Type       string `json:"type"`
	Port       int    `json:"port,omitempty"`
	HealthPath string `json:"health_path,omitempty"`
	EventsPath string `json:"events_path,omitempty"`
}

// CompatibilityManifest declares the core platform version ranges required by a v3/v4 plugin.
type CompatibilityManifest struct {
	HostABI       string `json:"host_abi,omitempty"`
	HostAPI       string `json:"host_api,omitempty"`
	CoreSDK       string `json:"core_sdk,omitempty"`
	UrmailVersion string `json:"urmail_version,omitempty"`
	TestedUpTo    string `json:"tested_up_to,omitempty"`
}

// BackendHookManifest declares a WordPress-style filter or action hook in manifest v4.
type BackendHookManifest struct {
	Hook             string `json:"hook"`
	Type             string `json:"type"` // "filter" | "action"
	Priority         int    `json:"priority,omitempty"`
	TimeoutMS        int    `json:"timeout_ms,omitempty"`
	FailPolicy       string `json:"fail_policy,omitempty"`
	SecurityCritical bool   `json:"security_critical,omitempty"`
}

// FrontendManifest declares frontend rendering and asset configuration for a v4 plugin.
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

// RouteManifest declares an HTTP or static route exposed via Caddy.
type RouteManifest struct {
	PathPrefix string `json:"path_prefix"`
	Kind       string `json:"kind"`
	Auth       string `json:"auth"`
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

// UISlotManifest declares a UI slot contribution in manifest.json.
type UISlotManifest struct {
	ID          string          `json:"id,omitempty"`
	Slot        string          `json:"slot"`
	Kind        string          `json:"kind,omitempty"`
	LabelKey    string          `json:"label_key,omitempty"`
	TitleKey    string          `json:"title_key,omitempty"`
	Icon        string          `json:"icon,omitempty"`
	IframeURL   string          `json:"iframe_url,omitempty"`
	Path        string          `json:"path,omitempty"`
	Sandbox     []string        `json:"sandbox,omitempty"`
	Action      json.RawMessage `json:"action,omitempty"`
	VisibleWhen json.RawMessage `json:"visible_when,omitempty"`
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

// CommandActionManifest declares a workspace command palette action contributed by a plugin.
type CommandActionManifest struct {
	ID        string   `json:"id"`
	LabelKey  string   `json:"label_key"`
	Keywords  []string `json:"keywords,omitempty"`
	Icon      string   `json:"icon,omitempty"`
	Shortcut  string   `json:"shortcut,omitempty"`
	Action    string   `json:"action,omitempty"`
	Route     string   `json:"route,omitempty"`
	RPCMethod string   `json:"rpc_method,omitempty"`
	RPCPath   string   `json:"rpc_path,omitempty"`
}

// HomeWidgetManifest declares a workspace home widget contributed by a plugin.
type HomeWidgetManifest struct {
	ID             string          `json:"id"`
	TitleKey       string          `json:"title_key"`
	Icon           string          `json:"icon,omitempty"`
	Slot           string          `json:"slot,omitempty"`
	Size           string          `json:"size,omitempty"`
	Kind           string          `json:"kind,omitempty"`
	Frameless      bool            `json:"frameless,omitempty"`
	Height         int             `json:"height,omitempty"`
	RPCPath        string          `json:"rpc_path,omitempty"`
	IframeURL      string          `json:"iframe_url,omitempty"`
	Path           string          `json:"path,omitempty"`
	DefaultEnabled *bool           `json:"default_enabled,omitempty"`
	ConfigSchema   json.RawMessage `json:"config_schema,omitempty"`
}

// LocalizedMeta declares locale-specific metadata overrides for a plugin manifest.
type LocalizedMeta struct {
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	Readme      string `json:"readme,omitempty"`
}

// Manifest describes a urMail plugin (Manifest v2, v3, or v4).
type Manifest struct {
	SchemaVersion        int                      `json:"schema_version,omitempty"`
	Kind                 string                   `json:"kind,omitempty"`
	ID                   string                   `json:"id"`
	Name                 string                   `json:"name,omitempty"`
	Version              string                   `json:"version"`
	Publisher            string                   `json:"publisher,omitempty"`
	Description          string                   `json:"description,omitempty"`
	I18n                 map[string]LocalizedMeta `json:"i18n,omitempty"`
	I18nConfig           *I18nManifest            `json:"-"`
	Author               string                   `json:"author,omitempty"`
	License              string                   `json:"license,omitempty"`
	MinHostVersion       string                   `json:"min_host_version,omitempty"`
	Compatibility        *CompatibilityManifest   `json:"compatibility,omitempty"`
	Runtime              *RuntimeManifest         `json:"runtime,omitempty"`
	Wasm                 *WasmManifest            `json:"wasm,omitempty"`
	HostCapabilities     []string                 `json:"host_capabilities,omitempty"`
	Provides             []string                 `json:"provides,omitempty"`
	Scopes               []string                 `json:"scopes"`
	AccountLinking       *bool                    `json:"account_linking,omitempty"`
	DelegatedScopes      []string                 `json:"delegated_scopes,omitempty"`
	Events               []string                 `json:"events"`
	Routes               []RouteManifest          `json:"routes,omitempty"`
	AllowedHosts         []string                 `json:"allowed_hosts,omitempty"`
	Ticks                []TickManifest           `json:"ticks,omitempty"`
	Actions              []ActionManifest         `json:"actions,omitempty"`
	Hooks                []HookManifest           `json:"hooks,omitempty"`
	BackendHooks         []BackendHookManifest    `json:"backend_hooks,omitempty"`
	Frontend             *FrontendManifest        `json:"frontend,omitempty"`
	UISlots              []UISlotManifest         `json:"ui_slots,omitempty"`
	NavPlacement         string                   `json:"nav_placement,omitempty"`
	ConsoleMenus         []ConsoleMenuManifest    `json:"console_menus,omitempty"`
	CommandActions       []CommandActionManifest  `json:"command_actions,omitempty"`
	HomeWidgets          []HomeWidgetManifest     `json:"home_widgets,omitempty"`
	UserSettingsSchema   json.RawMessage          `json:"user_settings_schema,omitempty"`
	PlatformConfigSchema json.RawMessage          `json:"platform_config_schema,omitempty"`
	ConfigSchema         json.RawMessage          `json:"config_schema"`
}

type manifestFields Manifest

// UnmarshalJSON decodes Manifest while supporting both legacy localized-meta maps
// and v4 I18nManifest objects under the "i18n" key.
func (m *Manifest) UnmarshalJSON(data []byte) error {
	var rawDec struct {
		manifestFields
		RawI18n json.RawMessage `json:"i18n,omitempty"`
	}
	if err := json.Unmarshal(data, &rawDec); err != nil {
		return err
	}
	*m = Manifest(rawDec.manifestFields)
	return decodePluginI18n(m, rawDec.RawI18n)
}

// MarshalJSON encodes Manifest while preserving v4 I18nConfig under the "i18n" key.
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

// ParseManifest decodes and strictly validates a plugin manifest.json payload.
func ParseManifest(raw []byte) (Manifest, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return Manifest{}, fmt.Errorf("%w: empty manifest", ErrInvalidManifest)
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
	if m.MinHostVersion != "" && !versionPattern.MatchString(m.MinHostVersion) {
		return Manifest{}, fmt.Errorf("%w: invalid min_host_version %q", ErrInvalidManifest, m.MinHostVersion)
	}

	if m.SchemaVersion != 0 && m.SchemaVersion != 2 && m.SchemaVersion != 3 && m.SchemaVersion != 4 {
		return Manifest{}, fmt.Errorf("%w: unsupported schema_version %d", ErrInvalidManifest, m.SchemaVersion)
	}

	if err := decodePluginI18n(&m, rawDec.RawI18n); err != nil {
		return Manifest{}, err
	}

	switch {
	case m.SchemaVersion < 3:
		// Reserved fields must remain empty in legacy v2 manifests.
		if len(m.Hooks) > 0 {
			return Manifest{}, fmt.Errorf("%w: hooks must be empty", ErrReservedFieldNonEmpty)
		}
		if len(m.UISlots) > 0 {
			return Manifest{}, fmt.Errorf("%w: ui_slots must be empty", ErrReservedFieldNonEmpty)
		}
		if len(m.BackendHooks) > 0 {
			return Manifest{}, fmt.Errorf("%w: backend_hooks must be empty", ErrReservedFieldNonEmpty)
		}
		if m.Frontend != nil {
			return Manifest{}, fmt.Errorf("%w: frontend must be empty", ErrReservedFieldNonEmpty)
		}
	case m.SchemaVersion == 3:
		if len(m.BackendHooks) > 0 {
			return Manifest{}, fmt.Errorf("%w: backend_hooks must be empty in schema_version 3", ErrReservedFieldNonEmpty)
		}
		if m.Frontend != nil {
			return Manifest{}, fmt.Errorf("%w: frontend must be empty in schema_version 3", ErrReservedFieldNonEmpty)
		}
		if err := validateManifestV3(&m); err != nil {
			return Manifest{}, err
		}
	default:
		if err := validateManifestV4(&m); err != nil {
			return Manifest{}, err
		}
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
		if err := normalizeAndValidateRoute(i, &m.Routes[i]); err != nil {
			return Manifest{}, err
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

	if m.NavPlacement != "" && !slices.Contains(NavPlacementValid, m.NavPlacement) {
		return Manifest{}, fmt.Errorf("%w: invalid nav_placement %q", ErrInvalidManifest, m.NavPlacement)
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
	for i, ca := range m.CommandActions {
		if !tokenPattern.MatchString(ca.ID) {
			return Manifest{}, fmt.Errorf("%w: command_actions[%d] invalid id %q", ErrInvalidManifest, i, ca.ID)
		}
		if strings.TrimSpace(ca.LabelKey) == "" {
			return Manifest{}, fmt.Errorf("%w: command_actions[%d] label_key is required", ErrInvalidManifest, i)
		}
	}
	for i, hw := range m.HomeWidgets {
		if !tokenPattern.MatchString(hw.ID) {
			return Manifest{}, fmt.Errorf("%w: home_widgets[%d] invalid id %q", ErrInvalidManifest, i, hw.ID)
		}
		if strings.TrimSpace(hw.TitleKey) == "" {
			return Manifest{}, fmt.Errorf("%w: home_widgets[%d] title_key is required", ErrInvalidManifest, i)
		}
		switch hw.Slot {
		case "", "overview", "kpi":
		default:
			return Manifest{}, fmt.Errorf("%w: home_widgets[%d] invalid slot %q", ErrInvalidManifest, i, hw.Slot)
		}
		if hw.Height != 0 && (hw.Height < 80 || hw.Height > 1200) {
			return Manifest{}, fmt.Errorf("%w: home_widgets[%d] height %d must be between 80 and 1200", ErrInvalidManifest, i, hw.Height)
		}
		switch hw.Kind {
		case "", "declarative", "iframe":
		default:
			return Manifest{}, fmt.Errorf("%w: home_widgets[%d] invalid kind %q", ErrInvalidManifest, i, hw.Kind)
		}
		switch hw.Size {
		case "", "1x1", "2x1":
		default:
			return Manifest{}, fmt.Errorf("%w: home_widgets[%d] invalid size %q", ErrInvalidManifest, i, hw.Size)
		}
		if len(bytes.TrimSpace(hw.ConfigSchema)) > 0 {
			trimmedSchema := bytes.TrimSpace(hw.ConfigSchema)
			var schemaObj map[string]any
			if err := json.Unmarshal(trimmedSchema, &schemaObj); err != nil || schemaObj == nil {
				return Manifest{}, fmt.Errorf("%w: home_widgets[%d] config_schema must be a valid JSON object", ErrInvalidManifest, i)
			}
			m.HomeWidgets[i].ConfigSchema = trimmedSchema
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

var reservedRoutePrefixes = []string{
	"/api",
	"/console",
	"/workspace",
	"/login",
	"/_internal",
	"/_plugin-ui",
	"/_ext",
	"/healthz",
}

func normalizeAndValidateRoute(idx int, r *RouteManifest) error {
	p := strings.TrimSpace(r.PathPrefix)
	if p == "" || !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || strings.ContainsAny(p, " \t\r\n") || strings.Contains(p, "..") {
		return fmt.Errorf("%w: routes[%d] invalid path_prefix %q", ErrInvalidManifest, idx, r.PathPrefix)
	}
	if _, err := url.ParseRequestURI(p); err != nil {
		return fmt.Errorf("%w: routes[%d] invalid path_prefix %q: %w", ErrInvalidManifest, idx, r.PathPrefix, err)
	}
	trimmed := strings.TrimRight(p, "/")
	if trimmed == "" {
		return fmt.Errorf("%w: routes[%d] path_prefix %q is reserved", ErrInvalidManifest, idx, r.PathPrefix)
	}
	for _, reserved := range reservedRoutePrefixes {
		if trimmed == reserved || strings.HasPrefix(trimmed, reserved+"/") {
			return fmt.Errorf("%w: routes[%d] path_prefix %q uses reserved prefix %q", ErrInvalidManifest, idx, r.PathPrefix, reserved)
		}
	}
	r.PathPrefix = p

	switch r.Kind {
	case RouteKindHTTP, RouteKindStatic:
	default:
		return fmt.Errorf("%w: routes[%d] kind %q must be http or static", ErrInvalidManifest, idx, r.Kind)
	}

	if r.Auth == "" {
		r.Auth = RouteAuthPublic
	}
	switch r.Auth {
	case RouteAuthPublic, RouteAuthPluginSession:
	default:
		return fmt.Errorf("%w: routes[%d] auth %q must be public or plugin_session", ErrInvalidManifest, idx, r.Auth)
	}
	return nil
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

func validateManifestV3(m *Manifest) error {
	if m.Kind != "" && m.Kind != "plugin" {
		return fmt.Errorf("%w: kind %q must be \"plugin\" or empty", ErrInvalidManifest, m.Kind)
	}
	if m.Compatibility == nil {
		return fmt.Errorf("%w: compatibility block is required for schema_version 3", ErrInvalidManifest)
	}
	if err := contracts.ValidateRange(m.Compatibility.HostABI); err != nil {
		return fmt.Errorf("%w: compatibility.host_abi %q: %w", ErrInvalidManifest, m.Compatibility.HostABI, err)
	}
	if err := contracts.ValidateRange(m.Compatibility.HostAPI); err != nil {
		return fmt.Errorf("%w: compatibility.host_api %q: %w", ErrInvalidManifest, m.Compatibility.HostAPI, err)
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
		if h.TimeoutMS < 0 || h.TimeoutMS > MaxV3HookTimeoutMS {
			return fmt.Errorf("%w: hooks[%d] timeout_ms %d must be in [0, %d]", ErrInvalidManifest, i, h.TimeoutMS, MaxV3HookTimeoutMS)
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

	for i, slot := range m.UISlots {
		if strings.TrimSpace(slot.Slot) == "" || !contractTokenPattern.MatchString(slot.Slot) {
			return fmt.Errorf("%w: ui_slots[%d] invalid slot %q", ErrInvalidManifest, i, slot.Slot)
		}
	}
	return nil
}

func decodePluginI18n(m *Manifest, raw json.RawMessage) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if m.SchemaVersion >= 4 {
		var cfg I18nManifest
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&cfg); err == nil && (cfg.Textdomain != "" || cfg.LocalesDir != "") {
			m.I18nConfig = &cfg
			return nil
		}
	}
	var localized map[string]LocalizedMeta
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&localized); err != nil {
		return fmt.Errorf("%w: i18n: %w", ErrInvalidManifest, err)
	}
	m.I18n = localized
	return nil
}

func validateManifestV4(m *Manifest) error {
	if m.Kind != "" && m.Kind != "plugin" {
		return fmt.Errorf("%w: kind %q must be \"plugin\" or empty", ErrInvalidManifest, m.Kind)
	}
	if m.Compatibility == nil {
		return fmt.Errorf("%w: compatibility block is required for schema_version 4", ErrInvalidManifest)
	}
	hasCoreSDK := strings.TrimSpace(m.Compatibility.CoreSDK) != ""
	hasHostABI := strings.TrimSpace(m.Compatibility.HostABI) != ""
	hasHostAPI := strings.TrimSpace(m.Compatibility.HostAPI) != ""
	if !hasCoreSDK && (!hasHostABI || !hasHostAPI) {
		return fmt.Errorf("%w: compatibility requires core_sdk or both host_abi and host_api", ErrInvalidManifest)
	}
	if hasCoreSDK {
		if err := contracts.ValidateRange(m.Compatibility.CoreSDK); err != nil {
			return fmt.Errorf("%w: compatibility.core_sdk %q: %w", ErrInvalidManifest, m.Compatibility.CoreSDK, err)
		}
	}
	if hasHostABI {
		if err := contracts.ValidateRange(m.Compatibility.HostABI); err != nil {
			return fmt.Errorf("%w: compatibility.host_abi %q: %w", ErrInvalidManifest, m.Compatibility.HostABI, err)
		}
	}
	if hasHostAPI {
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
		if h.TimeoutMS < 0 || h.TimeoutMS > MaxV3HookTimeoutMS {
			return fmt.Errorf("%w: hooks[%d] timeout_ms %d must be in [0, %d]", ErrInvalidManifest, i, h.TimeoutMS, MaxV3HookTimeoutMS)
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
		if bh.TimeoutMS < 0 || bh.TimeoutMS > MaxV3HookTimeoutMS {
			return fmt.Errorf("%w: backend_hooks[%d] timeout_ms %d must be in [0, %d]", ErrInvalidManifest, i, bh.TimeoutMS, MaxV3HookTimeoutMS)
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

	for i, slot := range m.UISlots {
		if strings.TrimSpace(slot.Slot) == "" || !contractTokenPattern.MatchString(slot.Slot) {
			return fmt.Errorf("%w: ui_slots[%d] invalid slot %q", ErrInvalidManifest, i, slot.Slot)
		}
	}
	return nil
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

// EffectiveHostCapabilities returns the host capabilities declared by the manifest,
// or the safe legacy v2 default subset (excluding net:imap_smtp@1) for v2 manifests
// that do not declare host_capabilities.
func (m Manifest) EffectiveHostCapabilities() []string {
	if len(m.HostCapabilities) > 0 || m.SchemaVersion >= 3 {
		return slices.Clone(m.HostCapabilities)
	}
	return []string{"core:api@1", "core:kv@1", "net:http@1"}
}

// EffectiveCompatibility converts a v2 or v3 Manifest into contracts.PluginCompatInput.
func (m Manifest) EffectiveCompatibility() contracts.PluginCompatInput {
	if m.SchemaVersion >= 3 {
		var hostABI, hostAPI, urmailVer, testedUpTo string
		if m.Compatibility != nil {
			hostABI = m.Compatibility.HostABI
			hostAPI = m.Compatibility.HostAPI
			urmailVer = m.Compatibility.UrmailVersion
			testedUpTo = m.Compatibility.TestedUpTo
		}
		uiSlots := make([]string, 0, len(m.UISlots))
		for _, s := range m.UISlots {
			uiSlots = append(uiSlots, s.Slot)
		}
		return contracts.PluginCompatInput{
			HostABI:          hostABI,
			HostAPI:          hostAPI,
			UrmailVersion:    urmailVer,
			TestedUpTo:       testedUpTo,
			Hooks:            toHookCompatSpecs(m.Hooks),
			Provides:         slices.Clone(m.Provides),
			Events:           slices.Clone(m.Events),
			HostCapabilities: m.EffectiveHostCapabilities(),
			UISlots:          uiSlots,
		}
	}

	var urmailVer string
	if mh := strings.TrimSpace(m.MinHostVersion); mh != "" {
		if _, err := contracts.ParseSemVer(mh); err == nil {
			urmailVer = ">=" + mh
		}
	}
	return contracts.PluginCompatInput{
		HostABI:          ">=1.0.0",
		HostAPI:          ">=1.0.0",
		UrmailVersion:    urmailVer,
		Hooks:            nil,
		Provides:         nil,
		Events:           slices.Clone(m.Events),
		HostCapabilities: m.EffectiveHostCapabilities(),
		UISlots:          nil,
	}
}

// PermissionSnapshot returns the security-sensitive permissions declared by this manifest
// for upgrade permission diffing.
func (m Manifest) PermissionSnapshot() contracts.PermissionSnapshot {
	routes := make([]string, 0, len(m.Routes))
	for _, r := range m.Routes {
		routes = append(routes, r.PathPrefix)
	}
	return contracts.PermissionSnapshot{
		Scopes:           slices.Clone(m.Scopes),
		DelegatedScopes:  slices.Clone(m.DelegatedScopes),
		HostCapabilities: m.EffectiveHostCapabilities(),
		AllowedHosts:     slices.Clone(m.AllowedHosts),
		Routes:           routes,
		Hooks:            toHookCompatSpecs(m.Hooks),
	}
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
			TimeoutMS:        h.TimeoutMS,
			FailPolicy:       fp,
			SecurityCritical: h.SecurityCritical,
		})
	}
	return out
}
