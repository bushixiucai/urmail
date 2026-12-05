package plugin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"
)

var (
	ErrNilStore          = errors.New("plugin: nil store")
	ErrNilClientBinder   = errors.New("plugin: nil client binder")
	ErrInvalidTenantID   = errors.New("plugin: invalid tenant id")
	ErrInvalidDigest     = errors.New("plugin: invalid image digest")
	ErrInvalidConfig     = errors.New("plugin: config must be a JSON object")
	ErrPluginNotFound    = errors.New("plugin: plugin not found")
	ErrPluginNotApproved = errors.New("plugin: plugin is not approved by operator")
	ErrPluginNotEnabled  = errors.New("plugin: plugin is not enabled by operator")
	ErrTenantNotEnabled  = errors.New("plugin: plugin is not enabled for tenant")

	digestPattern = regexp.MustCompile(`^(?:[A-Za-z0-9._:/-]+@)?sha256:[0-9a-f]{64}$`)
)

// PluginRecord represents a row in integration.plugins.
type PluginRecord struct {
	ID                 string    `json:"id"`
	Version            string    `json:"version"`
	ImageDigest        string    `json:"image_digest"`
	Manifest           Manifest  `json:"manifest"`
	ApprovedByOperator bool      `json:"approved_by_operator"`
	Enabled            bool      `json:"enabled"`
	InstalledAt        time.Time `json:"installed_at"`
}

// TenantPluginRecord represents a row in integration.tenant_plugins.
type TenantPluginRecord struct {
	ID            int64           `json:"id"`
	TenantID      int64           `json:"tenant_id"`
	PluginID      string          `json:"plugin_id"`
	OAuthClientID string          `json:"oauth_client_id"`
	Config        json.RawMessage `json:"config"`
	Enabled       bool            `json:"enabled"`
	CreatedAt     time.Time       `json:"created_at"`
}

// HookRecord represents a row in integration.plugin_hooks.
type HookRecord struct {
	ID         int64  `json:"id"`
	PluginID   string `json:"plugin_id"`
	Stage      string `json:"stage"`
	Endpoint   string `json:"endpoint"`
	TimeoutMS  int    `json:"timeout_ms"`
	FailPolicy string `json:"fail_policy"`
	Enabled    bool   `json:"enabled"`
}

// UISlotRecord represents a row in integration.plugin_ui_slots.
type UISlotRecord struct {
	ID        int64  `json:"id"`
	PluginID  string `json:"plugin_id"`
	Slot      string `json:"slot"`
	LabelKey  string `json:"label_key"`
	IframeURL string `json:"iframe_url"`
}

// ClientBinder mints a dedicated (plugin x tenant) OAuth client_credentials binding.
type ClientBinder interface {
	BindClient(ctx context.Context, tenantID int64, pluginID string, scopes []string) (oauthClientID string, err error)
}

// Store abstracts persistence for plugins, tenant bindings, hooks, and UI slots.
type Store interface {
	UpsertPlugin(ctx context.Context, rec PluginRecord) error
	GetPlugin(ctx context.Context, pluginID string) (PluginRecord, error)
	ListPlugins(ctx context.Context) ([]PluginRecord, error)
	ApprovePlugin(ctx context.Context, pluginID string, approved, enabled bool) (PluginRecord, error)
	DeletePlugin(ctx context.Context, pluginID string) error

	UpsertTenantPlugin(ctx context.Context, rec TenantPluginRecord) (TenantPluginRecord, error)
	GetTenantPlugin(ctx context.Context, tenantID int64, pluginID string) (TenantPluginRecord, error)
	ListTenantPlugins(ctx context.Context, tenantID int64) ([]TenantPluginRecord, error)
	SetTenantPluginEnabled(ctx context.Context, tenantID int64, pluginID string, enabled bool) error
	UpdateTenantPluginConfig(ctx context.Context, tenantID int64, pluginID string, config json.RawMessage) (TenantPluginRecord, error)

	ListEnabledHooksByStage(ctx context.Context, stage string) ([]HookRecord, error)
}

// PlatformConfigStore is an optional Store extension for persisting
// encrypted platform-wide plugin configuration.
type PlatformConfigStore interface {
	GetPlatformConfig(ctx context.Context, pluginID string) (string, error)
	SetPlatformConfig(ctx context.Context, pluginID, encrypted string) error
}

// Service manages operator plugin lifecycle and tenant enablement/configuration.
type Service struct {
	store  Store
	binder ClientBinder
}

// NewService constructs a plugin Service.
func NewService(store Store, binder ClientBinder) (*Service, error) {
	if store == nil {
		return nil, ErrNilStore
	}
	if binder == nil {
		return nil, ErrNilClientBinder
	}
	return &Service{
		store:  store,
		binder: binder,
	}, nil
}

// InstallPlugin registers an operator-installed plugin. New installations start
// unapproved and disabled until the operator explicitly approves the manifest.
func (s *Service) InstallPlugin(ctx context.Context, manifest Manifest, imageDigest string) (PluginRecord, error) {
	if !pluginIDPattern.MatchString(manifest.ID) {
		return PluginRecord{}, fmt.Errorf("%w: invalid plugin id %q", ErrInvalidManifest, manifest.ID)
	}
	if !digestPattern.MatchString(imageDigest) {
		return PluginRecord{}, fmt.Errorf("%w: %q", ErrInvalidDigest, imageDigest)
	}
	rec := PluginRecord{
		ID:                 manifest.ID,
		Version:            manifest.Version,
		ImageDigest:        imageDigest,
		Manifest:           manifest,
		ApprovedByOperator: false,
		Enabled:            false,
		InstalledAt:        time.Now().UTC(),
	}
	if err := s.store.UpsertPlugin(ctx, rec); err != nil {
		return PluginRecord{}, err
	}
	return s.store.GetPlugin(ctx, manifest.ID)
}

// ApprovePlugin records operator approval of a plugin's manifest and optionally enables it.
func (s *Service) ApprovePlugin(ctx context.Context, pluginID string, enable bool) (PluginRecord, error) {
	if !pluginIDPattern.MatchString(pluginID) {
		return PluginRecord{}, fmt.Errorf("%w: invalid plugin id %q", ErrInvalidManifest, pluginID)
	}
	return s.store.ApprovePlugin(ctx, pluginID, true, enable)
}

// UninstallPlugin removes a plugin and cascades to its hooks, UI slots, and tenant bindings.
func (s *Service) UninstallPlugin(ctx context.Context, pluginID string) error {
	if !pluginIDPattern.MatchString(pluginID) {
		return fmt.Errorf("%w: invalid plugin id %q", ErrInvalidManifest, pluginID)
	}
	return s.store.DeletePlugin(ctx, pluginID)
}

// GetPlugin returns a single installed plugin.
func (s *Service) GetPlugin(ctx context.Context, pluginID string) (PluginRecord, error) {
	return s.store.GetPlugin(ctx, pluginID)
}

// ListPlugins returns all installed plugins.
func (s *Service) ListPlugins(ctx context.Context) ([]PluginRecord, error) {
	return s.store.ListPlugins(ctx)
}

// GetPlatformConfig returns the encrypted platform-wide configuration for a plugin.
func (s *Service) GetPlatformConfig(ctx context.Context, pluginID string) (string, error) {
	if s == nil || s.store == nil {
		return "", ErrNilStore
	}
	if !pluginIDPattern.MatchString(pluginID) {
		return "", fmt.Errorf("%w: invalid plugin id %q", ErrInvalidManifest, pluginID)
	}
	ps, ok := s.store.(PlatformConfigStore)
	if !ok {
		return "", errors.New("plugin: store does not support platform config")
	}
	return ps.GetPlatformConfig(ctx, pluginID)
}

// SavePlatformConfig persists the encrypted platform-wide configuration for a plugin.
func (s *Service) SavePlatformConfig(ctx context.Context, pluginID, encrypted string) error {
	if s == nil || s.store == nil {
		return ErrNilStore
	}
	if !pluginIDPattern.MatchString(pluginID) {
		return fmt.Errorf("%w: invalid plugin id %q", ErrInvalidManifest, pluginID)
	}
	ps, ok := s.store.(PlatformConfigStore)
	if !ok {
		return errors.New("plugin: store does not support platform config")
	}
	return ps.SetPlatformConfig(ctx, pluginID, encrypted)
}

// EnableForTenant enables an operator-approved plugin for a specific tenant and
// mints a dedicated (plugin x tenant) OAuth client_credentials binding.
func (s *Service) EnableForTenant(ctx context.Context, tenantID int64, pluginID string, config json.RawMessage) (TenantPluginRecord, error) {
	if tenantID <= 0 {
		return TenantPluginRecord{}, ErrInvalidTenantID
	}
	p, err := s.store.GetPlugin(ctx, pluginID)
	if err != nil {
		return TenantPluginRecord{}, err
	}
	if !p.ApprovedByOperator {
		return TenantPluginRecord{}, ErrPluginNotApproved
	}
	if !p.Enabled {
		return TenantPluginRecord{}, ErrPluginNotEnabled
	}

	normalizedCfg, err := normalizeConfigObject(config)
	if err != nil {
		return TenantPluginRecord{}, err
	}

	clientID, err := s.binder.BindClient(ctx, tenantID, pluginID, p.Manifest.Scopes)
	if err != nil {
		return TenantPluginRecord{}, fmt.Errorf("plugin: bind oauth client: %w", err)
	}
	if clientID == "" {
		return TenantPluginRecord{}, errors.New("plugin: client binder returned empty oauth client id")
	}

	return s.store.UpsertTenantPlugin(ctx, TenantPluginRecord{
		TenantID:      tenantID,
		PluginID:      pluginID,
		OAuthClientID: clientID,
		Config:        normalizedCfg,
		Enabled:       true,
		CreatedAt:     time.Now().UTC(),
	})
}

// ConfigureForTenant updates a tenant's configuration for a plugin,
// automatically creating the binding if the plugin is already approved and
// enabled but not yet bound to the workspace.
func (s *Service) ConfigureForTenant(ctx context.Context, tenantID int64, pluginID string, config json.RawMessage) (TenantPluginRecord, error) {
	if tenantID <= 0 {
		return TenantPluginRecord{}, ErrInvalidTenantID
	}
	normalizedCfg, err := normalizeConfigObject(config)
	if err != nil {
		return TenantPluginRecord{}, err
	}
	rec, err := s.store.UpdateTenantPluginConfig(ctx, tenantID, pluginID, normalizedCfg)
	if errors.Is(err, ErrTenantNotEnabled) {
		return s.EnableForTenant(ctx, tenantID, pluginID, normalizedCfg)
	}
	return rec, err
}

// DisableForTenant disables a plugin for a single tenant without affecting other tenants.
func (s *Service) DisableForTenant(ctx context.Context, tenantID int64, pluginID string) error {
	if tenantID <= 0 {
		return ErrInvalidTenantID
	}
	return s.store.SetTenantPluginEnabled(ctx, tenantID, pluginID, false)
}

// GetTenantPlugin returns the tenant-scoped plugin binding.
func (s *Service) GetTenantPlugin(ctx context.Context, tenantID int64, pluginID string) (TenantPluginRecord, error) {
	if tenantID <= 0 {
		return TenantPluginRecord{}, ErrInvalidTenantID
	}
	return s.store.GetTenantPlugin(ctx, tenantID, pluginID)
}

// ListTenantPlugins returns all plugin bindings belonging to tenantID.
func (s *Service) ListTenantPlugins(ctx context.Context, tenantID int64) ([]TenantPluginRecord, error) {
	if tenantID <= 0 {
		return nil, ErrInvalidTenantID
	}
	return s.store.ListTenantPlugins(ctx, tenantID)
}

func normalizeConfigObject(raw json.RawMessage) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return json.RawMessage(`{}`), nil
	}
	var obj map[string]any
	if err := json.Unmarshal(trimmed, &obj); err != nil || obj == nil {
		return nil, ErrInvalidConfig
	}
	return trimmed, nil
}
