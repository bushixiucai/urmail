// Package plugin implements the v2 out-of-process plugin manifest parser,
// operator/tenant lifecycle service, and SMTP synchronous hook gateway.
package plugin

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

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
)

var (
	ErrInvalidManifest = errors.New("plugin: invalid manifest")

	pluginIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,48}$`)
	versionPattern  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`)
	tokenPattern    = regexp.MustCompile(`^[A-Za-z0-9._:/-]+$`)

	validHookStages = map[string]struct{}{
		StageSMTPInbound:    {},
		StageSMTPSubmission: {},
	}

	validFailPolicies = map[string]struct{}{
		FailPolicyOpen:   {},
		FailPolicyClosed: {},
	}

	validUISlots = map[string]struct{}{
		SlotNavMenu:        {},
		SlotTenantSettings: {},
		SlotUserSettings:   {},
		SlotMailSidebar:    {},
		SlotToolbarButton:  {},
	}
)

// RuntimeManifest declares how an out-of-process plugin container runs.
type RuntimeManifest struct {
	Type       string `json:"type"`
	Port       int    `json:"port,omitempty"`
	HealthPath string `json:"health_path,omitempty"`
	EventsPath string `json:"events_path,omitempty"`
}

// HookManifest declares an SMTP synchronous hook in manifest.json.
type HookManifest struct {
	Stage      string `json:"stage"`
	Endpoint   string `json:"endpoint"`
	TimeoutMS  int    `json:"timeout_ms,omitempty"`
	FailPolicy string `json:"fail_policy,omitempty"`
}

// UISlotManifest declares a sandboxed iframe UI slot in manifest.json.
type UISlotManifest struct {
	ID        string   `json:"id,omitempty"`
	Slot      string   `json:"slot"`
	LabelKey  string   `json:"label_key,omitempty"`
	TitleKey  string   `json:"title_key,omitempty"`
	IframeURL string   `json:"iframe_url,omitempty"`
	Path      string   `json:"path,omitempty"`
	Sandbox   []string `json:"sandbox,omitempty"`
}

// Manifest describes an out-of-process urMail.cn plugin.
type Manifest struct {
	ID                   string           `json:"id"`
	Name                 string           `json:"name,omitempty"`
	Version              string           `json:"version"`
	Description          string           `json:"description,omitempty"`
	Author               string           `json:"author,omitempty"`
	License              string           `json:"license,omitempty"`
	Runtime              *RuntimeManifest `json:"runtime,omitempty"`
	Scopes               []string         `json:"scopes"`
	Events               []string         `json:"events"`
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

	for _, scope := range m.Scopes {
		if !tokenPattern.MatchString(scope) {
			return Manifest{}, fmt.Errorf("%w: invalid scope %q", ErrInvalidManifest, scope)
		}
	}
	for _, ev := range m.Events {
		if !tokenPattern.MatchString(ev) {
			return Manifest{}, fmt.Errorf("%w: invalid event %q", ErrInvalidManifest, ev)
		}
	}

	for i := range m.Hooks {
		h := &m.Hooks[i]
		if _, ok := validHookStages[h.Stage]; !ok {
			return Manifest{}, fmt.Errorf("%w: hook[%d] stage %q must be smtp.inbound or smtp.submission", ErrInvalidManifest, i, h.Stage)
		}
		if err := validateHookEndpoint(h.Endpoint); err != nil {
			return Manifest{}, fmt.Errorf("%w: hook[%d]: %w", ErrInvalidManifest, i, err)
		}
		if h.TimeoutMS == 0 {
			h.TimeoutMS = MaxHookTimeoutMS
		} else if h.TimeoutMS < 0 || h.TimeoutMS > MaxHookTimeoutMS {
			return Manifest{}, fmt.Errorf("%w: hook[%d] timeout_ms %d must be in (0, %d]", ErrInvalidManifest, i, h.TimeoutMS, MaxHookTimeoutMS)
		}
		if h.FailPolicy == "" {
			h.FailPolicy = FailPolicyOpen
		} else if _, ok := validFailPolicies[h.FailPolicy]; !ok {
			return Manifest{}, fmt.Errorf("%w: hook[%d] fail_policy %q must be fail-open or fail-closed", ErrInvalidManifest, i, h.FailPolicy)
		}
	}

	for i := range m.UISlots {
		slot := &m.UISlots[i]
		if _, ok := validUISlots[slot.Slot]; !ok {
			return Manifest{}, fmt.Errorf("%w: ui_slots[%d] invalid slot %q", ErrInvalidManifest, i, slot.Slot)
		}
		if strings.TrimSpace(slot.LabelKey) == "" && strings.TrimSpace(slot.TitleKey) != "" {
			slot.LabelKey = strings.TrimSpace(slot.TitleKey)
		}
		if strings.TrimSpace(slot.LabelKey) == "" {
			return Manifest{}, fmt.Errorf("%w: ui_slots[%d] label_key is required", ErrInvalidManifest, i)
		}
		if strings.TrimSpace(slot.IframeURL) == "" && strings.TrimSpace(slot.Path) != "" {
			slot.IframeURL = strings.TrimSpace(slot.Path)
		}
		if err := validateIframeURL(slot.IframeURL); err != nil {
			return Manifest{}, fmt.Errorf("%w: ui_slots[%d]: %w", ErrInvalidManifest, i, err)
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

func validateHookEndpoint(endpoint string) error {
	ep := strings.TrimSpace(endpoint)
	if ep == "" || strings.ContainsAny(ep, " \t\r\n") {
		return fmt.Errorf("invalid endpoint %q", endpoint)
	}
	u, err := url.Parse(ep)
	if err != nil {
		return fmt.Errorf("parse endpoint %q: %w", endpoint, err)
	}
	switch u.Scheme {
	case "grpc", "grpcs", "http", "https":
		if u.Host == "" {
			return fmt.Errorf("endpoint %q missing host", endpoint)
		}
	default:
		return fmt.Errorf("endpoint %q must use grpc, grpcs, http, or https scheme", endpoint)
	}
	return nil
}

func validateIframeURL(rawURL string) error {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" || strings.ContainsAny(trimmed, " \t\r\n") {
		return fmt.Errorf("invalid iframe_url %q", rawURL)
	}
	if strings.HasPrefix(trimmed, "//") {
		return fmt.Errorf("iframe_url %q must not be protocol-relative", rawURL)
	}
	if strings.HasPrefix(trimmed, "/") {
		return nil
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return fmt.Errorf("parse iframe_url %q: %w", rawURL, err)
	}
	if u.Scheme != "https" || u.Host == "" {
		return fmt.Errorf("iframe_url %q must be an https URL or relative path starting with /", rawURL)
	}
	return nil
}
