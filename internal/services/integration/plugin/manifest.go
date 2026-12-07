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
	"sort"
	"strings"
	"time"
)

// Plugin manifest constants for hook stages, fail policies, UI slots, WASM limits, and routes.
const (
	StageSMTPInbound    = "smtp.inbound"
	StageSMTPSubmission = "smtp.submission"

	FailPolicyOpen   = "fail-open"
	FailPolicyClosed = "fail-closed"

	MaxHookTimeoutMS = 3000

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
	DefaultWasmMaxInstances  = 4
	MaxWasmMaxInstances      = 64

	RouteKindHTTP   = "http"
	RouteKindStatic = "static"

	RouteAuthPublic        = "public"
	RouteAuthPluginSession = "plugin_session"
)

// Plugin manifest validation sentinel errors and patterns.
var (
	ErrInvalidManifest       = errors.New("plugin: invalid manifest")
	ErrReservedFieldNonEmpty = fmt.Errorf("%w: reserved field must be empty", ErrInvalidManifest)

	pluginIDPattern     = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,48}$`)
	publisherPattern    = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{1,63}$`)
	versionPattern      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`)
	tokenPattern        = regexp.MustCompile(`^[A-Za-z0-9._:/-]+$`)
	hostPattern         = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*(:[0-9]{1,5})?$`)
	wildcardHostPattern = regexp.MustCompile(`^\*\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*(:[0-9]{1,5})?$`)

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

// WasmManifest declares resource quotas for a WASM plugin in urmail-plugin-host.
type WasmManifest struct {
	MemoryMaxMB   int `json:"memory_max_mb,omitempty"`
	CallTimeoutMS int `json:"call_timeout_ms,omitempty"`
	TickTimeoutMS int `json:"tick_timeout_ms,omitempty"`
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

// HookManifest declares a reserved SMTP synchronous hook in manifest.json.
type HookManifest struct {
	Stage      string `json:"stage"`
	Endpoint   string `json:"endpoint"`
	TimeoutMS  int    `json:"timeout_ms,omitempty"`
	FailPolicy string `json:"fail_policy,omitempty"`
}

// UISlotManifest declares a reserved sandboxed iframe UI slot in manifest.json.
type UISlotManifest struct {
	ID        string   `json:"id,omitempty"`
	Slot      string   `json:"slot"`
	LabelKey  string   `json:"label_key,omitempty"`
	TitleKey  string   `json:"title_key,omitempty"`
	IframeURL string   `json:"iframe_url,omitempty"`
	Path      string   `json:"path,omitempty"`
	Sandbox   []string `json:"sandbox,omitempty"`
}

// Manifest describes a urMail.cn plugin (Manifest v2).
type Manifest struct {
	ID                   string           `json:"id"`
	Name                 string           `json:"name,omitempty"`
	Version              string           `json:"version"`
	Publisher            string           `json:"publisher,omitempty"`
	Description          string           `json:"description,omitempty"`
	Author               string           `json:"author,omitempty"`
	License              string           `json:"license,omitempty"`
	MinHostVersion       string           `json:"min_host_version,omitempty"`
	Runtime              *RuntimeManifest `json:"runtime,omitempty"`
	Wasm                 *WasmManifest    `json:"wasm,omitempty"`
	Scopes               []string         `json:"scopes"`
	AccountLinking       *bool            `json:"account_linking,omitempty"`
	DelegatedScopes      []string         `json:"delegated_scopes,omitempty"`
	Events               []string         `json:"events"`
	Routes               []RouteManifest  `json:"routes,omitempty"`
	AllowedHosts         []string         `json:"allowed_hosts,omitempty"`
	Ticks                []TickManifest   `json:"ticks,omitempty"`
	Actions              []ActionManifest `json:"actions,omitempty"`
	Hooks                []HookManifest   `json:"hooks,omitempty"`
	UISlots              []UISlotManifest `json:"ui_slots,omitempty"`
	PlatformConfigSchema json.RawMessage  `json:"platform_config_schema,omitempty"`
	ConfigSchema         json.RawMessage  `json:"config_schema"`
}

// ParseManifest decodes and strictly validates a plugin manifest.json payload.
func ParseManifest(raw []byte) (Manifest, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return Manifest{}, fmt.Errorf("%w: empty manifest", ErrInvalidManifest)
	}

	var m Manifest
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return Manifest{}, fmt.Errorf("%w: decode: %w", ErrInvalidManifest, err)
	}
	if dec.More() {
		return Manifest{}, fmt.Errorf("%w: trailing JSON data", ErrInvalidManifest)
	}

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

	// Reserved fields must remain empty in this release.
	if len(m.Hooks) > 0 {
		return Manifest{}, fmt.Errorf("%w: hooks must be empty", ErrReservedFieldNonEmpty)
	}
	if len(m.UISlots) > 0 {
		return Manifest{}, fmt.Errorf("%w: ui_slots must be empty", ErrReservedFieldNonEmpty)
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

	for i, tick := range m.Ticks {
		if !tokenPattern.MatchString(tick.Name) {
			return Manifest{}, fmt.Errorf("%w: ticks[%d] invalid name %q", ErrInvalidManifest, i, tick.Name)
		}
		d, err := time.ParseDuration(tick.Interval)
		if err != nil || d <= 0 {
			return Manifest{}, fmt.Errorf("%w: ticks[%d] invalid interval %q", ErrInvalidManifest, i, tick.Interval)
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
	if w.MaxInstances == 0 {
		w.MaxInstances = DefaultWasmMaxInstances
	} else if w.MaxInstances < 0 || w.MaxInstances > MaxWasmMaxInstances {
		return fmt.Errorf("%w: wasm.max_instances %d must be in (0, %d]", ErrInvalidManifest, w.MaxInstances, MaxWasmMaxInstances)
	}
	return nil
}

func normalizeAndValidateRoute(idx int, r *RouteManifest) error {
	p := strings.TrimSpace(r.PathPrefix)
	if p == "" || !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || strings.ContainsAny(p, " \t\r\n") || strings.Contains(p, "..") {
		return fmt.Errorf("%w: routes[%d] invalid path_prefix %q", ErrInvalidManifest, idx, r.PathPrefix)
	}
	if _, err := url.ParseRequestURI(p); err != nil {
		return fmt.Errorf("%w: routes[%d] invalid path_prefix %q: %w", ErrInvalidManifest, idx, r.PathPrefix, err)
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
	return len(m.DelegatedScopes) > 0 && m.ID != "urmail-ai"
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
