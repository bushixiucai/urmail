package plugin

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

// Plugin lifecycle status values in integration.plugins.status.
const (
	StatusStopped              = "stopped"
	StatusRunning              = "running"
	StatusDegraded             = "degraded"
	StatusDisabledIncompatible = "disabled_incompatible"
	StatusReadyToRestore       = "ready_to_restore"
	StatusPendingReapproval    = "pending_reapproval"
)

// Plugin service sentinel errors.
var (
	ErrNilStore          = errors.New("plugin: nil store")
	ErrNilClientBinder   = errors.New("plugin: nil client binder")
	ErrInvalidTenantID   = errors.New("plugin: invalid tenant id")
	ErrInvalidDigest     = errors.New("plugin: invalid image digest")
	ErrInvalidConfig     = errors.New("plugin: config must be a JSON object")
	ErrPluginNotFound    = errors.New("plugin: plugin not found")
	ErrPluginNotApproved = errors.New("plugin: plugin is not approved by operator")
	// ErrDeclarativeManaged 表示 local.* 声明式应用只能走独立安装轨道的专用接口（批准需摘要核对）。
	ErrDeclarativeManaged        = errors.New("plugin: declarative apps are managed through the declarative install track")
	ErrPluginNotEnabled          = errors.New("plugin: plugin is not enabled by operator")
	ErrTenantNotEnabled          = errors.New("plugin: plugin is not enabled for tenant")
	ErrPackageNotFound           = errors.New("plugin: package version not found")
	ErrBuiltinPublisherImmutable = errors.New("plugin: built-in publisher cannot be removed")
	ErrAccountLinkNotFound       = errors.New("plugin: account link not found")
	ErrBindTokenInvalid          = errors.New("plugin: bind token is invalid, expired, or already consumed")
	ErrKVNotFound                = errors.New("plugin: kv key not found")
	ErrApprovalChallengeInvalid  = errors.New("plugin: approval challenge is invalid, expired, or already responded")
	ErrInvalidApprovalDecision   = errors.New("plugin: approval decision must be approved or denied")
	ErrV2StoreUnsupported        = errors.New("plugin: store does not support v2 operations")
	ErrCompatStoreUnsupported    = errors.New("plugin: store does not support v3 compatibility operations")
	ErrPluginIncompatible        = errors.New("plugin: incompatible with core contracts")
	ErrSafeModeStageNotFound     = errors.New("plugin: hook safe mode stage not found")
	ErrInvalidDomainScope        = errors.New("plugin: domain scope must be all or selected")
	ErrDowngradeNotAllowed       = errors.New("plugin: target version is older than or equal to installed version")
	ErrPublisherMismatch         = errors.New("plugin: plugin id is already owned by a different publisher")
	ErrPackageDigestConflict     = errors.New("plugin: a different package with the same plugin id and version is already stored")

	digestPattern = regexp.MustCompile(`^(?:[A-Za-z0-9._:/-]+@)?sha256:[0-9a-f]{64}$`)
)

// CompatibilityError is returned when a plugin package is incompatible with core contracts.
type CompatibilityError struct {
	PluginID string                        `json:"plugin_id"`
	Report   contracts.CompatibilityReport `json:"report"`
}

func (e *CompatibilityError) Error() string {
	if e == nil {
		return ErrPluginIncompatible.Error()
	}
	msg := fmt.Sprintf("%s: plugin %q incompatible with core %s", ErrPluginIncompatible, e.PluginID, e.Report.CheckedCoreVer)
	if e.Report.LowerBound {
		// EX-29：仅内建契约的评估是下限，不含已安装应用声明的自定义事件/能力。
		msg += " (下限评估: 仅内建契约)"
	}
	return msg
}

func (e *CompatibilityError) Unwrap() error {
	return ErrPluginIncompatible
}

// stagedVersionOf returns the package version staged for approval, if any. Stores
// report it through StagedVersion; the fallback covers stores whose Version column
// still carries the staged version while ActiveVersion points at the running one.
func (p PluginRecord) stagedVersionOf() string {
	if v := strings.TrimSpace(p.StagedVersion); v != "" {
		return v
	}
	if p.Version != "" && p.ActiveVersion != "" && p.Version != p.ActiveVersion {
		return p.Version
	}
	return ""
}

// PluginRecord represents a row in integration.plugins.
type PluginRecord struct { //nolint:revive // public API type name kept for compatibility
	ID            string `json:"id"`
	Version       string `json:"version"`
	ActiveVersion string `json:"active_version,omitempty"`
	// StagedVersion is the stored package version waiting for operator approval
	// (a live upgrade that enlarged the permission envelope). The active version keeps
	// running until the operator approves it.
	StagedVersion string `json:"staged_version,omitempty"`
	// HookApprovalRecorded reports that approved_hooks / approved_backend_hooks hold an
	// explicit operator decision (possibly "approve none"), as opposed to never having
	// been recorded. An empty approved list is only trusted as "approved zero hooks"
	// when this is true.
	HookApprovalRecorded       bool                           `json:"-"`
	ImageDigest                string                         `json:"image_digest"`
	Manifest                   Manifest                       `json:"manifest"`
	Publisher                  string                         `json:"publisher,omitempty"`
	ApprovedByOperator         bool                           `json:"approved_by_operator"`
	Enabled                    bool                           `json:"enabled"`
	ApprovedScopes             []string                       `json:"approved_scopes,omitempty"`
	ApprovedHosts              []string                       `json:"approved_hosts,omitempty"`
	ApprovedHostCapabilities   []string                       `json:"approved_host_capabilities,omitempty"`
	ApprovedHooks              []HookManifest                 `json:"approved_hooks,omitempty"`
	ApprovedBackendHooks       []BackendHookManifest          `json:"approved_backend_hooks,omitempty"`
	OAuthClientID              string                         `json:"oauth_client_id,omitempty"`
	OAuthClientSecretEncrypted string                         `json:"-"`
	Status                     string                         `json:"status,omitempty"`
	LastError                  string                         `json:"last_error,omitempty"`
	IncompatibleReason         *contracts.CompatibilityReport `json:"incompatible_reason,omitempty"`
	CheckedCoreVersion         string                         `json:"checked_core_version,omitempty"`
	WasEnabledBeforeIncompat   bool                           `json:"was_enabled_before_incompat,omitempty"`
	DomainScope                string                         `json:"domain_scope,omitempty"`
	DomainIDs                  []int64                        `json:"domain_ids,omitempty"`
	AutoUpdate                 bool                           `json:"auto_update,omitempty"`
	InstallSource              string                         `json:"install_source,omitempty"`
	SafeModeAckAt              *time.Time                     `json:"safe_mode_ack_at,omitempty"`
	WarningUntested            bool                           `json:"warning_untested,omitempty"`
	PendingPermissionDiff      *contracts.PermissionDiff      `json:"permission_diff,omitempty"`
	InstalledAt                time.Time                      `json:"installed_at"`
	UpdatedAt                  time.Time                      `json:"updated_at,omitempty"`
}

// CapabilityProviderRecord represents a plugin capability provider joined with plugin metadata.
type CapabilityProviderRecord struct {
	PluginID    string `json:"plugin_id"`
	Version     string `json:"version"`
	Capability  string `json:"capability"`
	IsDefault   bool   `json:"is_default"`
	Priority    int    `json:"priority"`
	Enabled     bool   `json:"enabled"`
	DomainScope string `json:"domain_scope"`
}

// HookStageSafeModeRecord represents a row in integration.hook_stage_safe_mode.
type HookStageSafeModeRecord struct {
	Stage     string          `json:"stage"`
	Reason    json.RawMessage `json:"reason"`
	EnteredAt time.Time       `json:"entered_at"`
	AckedBy   *int64          `json:"acked_by,omitempty"`
	AckedAt   *time.Time      `json:"acked_at,omitempty"`
}

// UpgradePreflightItem describes compatibility impact on a single installed plugin or theme for a target core version.
type UpgradePreflightItem struct {
	Kind             string                        `json:"kind,omitempty"`
	PluginID         string                        `json:"plugin_id,omitempty"`
	ThemeID          string                        `json:"theme_id,omitempty"`
	Version          string                        `json:"version"`
	CurrentStatus    string                        `json:"current_status"`
	Report           contracts.CompatibilityReport `json:"report"`
	AvailableVersion string                        `json:"available_version,omitempty"`
}

// UpgradePreflightReport summarizes plugin and theme compatibility for a planned core upgrade.
type UpgradePreflightReport struct {
	TargetVersion string `json:"target_version"`
	// EvaluationBasis 标注评估口径（EvaluationBasisBuiltinLowerBound / EvaluationBasisWithSnapshot）。
	EvaluationBasis       string                 `json:"evaluation_basis,omitempty"`
	Compatible            []UpgradePreflightItem `json:"compatible,omitempty"`
	WillDisable           []UpgradePreflightItem `json:"will_disable,omitempty"`
	AvailableUpdates      []UpgradePreflightItem `json:"available_updates,omitempty"`
	ThemeCompatible       []UpgradePreflightItem `json:"theme_compatible,omitempty"`
	ThemeWillDisable      []UpgradePreflightItem `json:"theme_will_disable,omitempty"`
	ThemeAvailableUpdates []UpgradePreflightItem `json:"theme_available_updates,omitempty"`
}

// InstallPackageOptions controls compatibility enforcement during package installation.
type InstallPackageOptions struct {
	AllowUnsigned        bool
	ForceInstallDisabled bool
	InstallSource        string
	RejectDowngrade      bool
	// ForceReapproval 让运行中应用的任何新摘要都暂存等待批准（不论权限是否扩大）。
	// 仅声明式应用的独立安装轨道使用。
	ForceReapproval bool
}

// CompatStateUpdate holds v3 compatibility state fields persisted on integration.plugins.
type CompatStateUpdate struct {
	Status                    string
	Enabled                   bool
	ApprovedByOperator        *bool
	IncompatibleReason        *contracts.CompatibilityReport
	CheckedCoreVersion        string
	WasEnabledBeforeIncompat  bool
	ApprovedScopes            []string
	ApprovedHosts             []string
	ApprovedHostCapabilities  []string
	ApprovedHooks             []HookManifest
	ApprovedBackendHooks      []BackendHookManifest
	UpdateApprovedPermissions bool
	SyncSubscriptionsAndHooks bool
	ActivateStagedVersion     string
	ExpectedActiveVersion     string
}

// CompatStore is an optional Store extension for v3 compatibility, hook stage safe mode,
// and four-layer hook/capability registry synchronization.
type CompatStore interface {
	SetPluginCompatState(ctx context.Context, pluginID string, state CompatStateUpdate) (PluginRecord, error)
	SyncPluginHooksAndCapabilities(ctx context.Context, pluginID string, manifest Manifest, enabled bool) error
	UpsertHookStageSafeMode(ctx context.Context, stage string, reason json.RawMessage) error
	DeleteHookStageSafeMode(ctx context.Context, stage string) error
	ListHookStageSafeModes(ctx context.Context) ([]HookStageSafeModeRecord, error)
	AckHookStageSafeMode(ctx context.Context, stage string, actorUserID int64) error
	RevokeTrustedPublisher(ctx context.Context, publisher string) ([]string, error)
	SetPluginAutoUpdate(ctx context.Context, pluginID string, autoUpdate bool) (PluginRecord, error)
	SetPluginDomainScope(ctx context.Context, pluginID, scope string, domainIDs []int64) (PluginRecord, error)
	GetPluginDomainScope(ctx context.Context, pluginID string) (scope string, domainIDs []int64, err error)
	IsPluginAllowedForDomain(ctx context.Context, pluginID string, domainID int64) (bool, error)
	ListCapabilityProviders(ctx context.Context, capability string, domainID int64) ([]CapabilityProviderRecord, error)
	SetDefaultCapabilityProvider(ctx context.Context, capability, pluginID string) error
}

// PackageRecord represents a row in integration.plugin_packages.
type PackageRecord struct {
	ID            int64     `json:"id"`
	PluginID      string    `json:"plugin_id"`
	Version       string    `json:"version"`
	Digest        string    `json:"digest"`
	PackageBytes  []byte    `json:"-"`
	Signature     string    `json:"signature"`
	Publisher     string    `json:"publisher"`
	Manifest      Manifest  `json:"manifest"`
	InstalledAt   time.Time `json:"installed_at"`
	InstallSource string    `json:"install_source,omitempty"`
	StagedOnly    bool      `json:"-"`
	// ClaimLegacyOwner lets SavePackage assign the package publisher to an installed
	// plugin whose stored publisher is empty (legacy row). Only the service sets it, and
	// only after the package signature was verified against a trusted publisher key.
	ClaimLegacyOwner bool `json:"-"`
	// PublisherClaimed is reported by SavePackage when it performed such a claim.
	PublisherClaimed bool `json:"publisher_claimed,omitempty"`
}

// TrustedPublisherRecord represents a row in integration.plugin_trusted_publishers.
type TrustedPublisherRecord struct {
	Publisher    string     `json:"publisher"`
	PublicKeyB64 string     `json:"public_key_b64"`
	Builtin      bool       `json:"builtin"`
	AddedBy      *int64     `json:"added_by,omitempty"`
	AddedAt      time.Time  `json:"added_at"`
	RevokedAt    *time.Time `json:"revoked_at,omitempty"`
}

// BuiltinTenantID is the id of the single built-in tenant.
const BuiltinTenantID int64 = 1

// IsExtensionDevMode reports whether extension development mode is enabled via URMAIL_EXTENSION_DEV_MODE=1.
func IsExtensionDevMode() bool {
	return strings.TrimSpace(os.Getenv("URMAIL_EXTENSION_DEV_MODE")) == "1"
}

// AccountLinkRecord represents a row in integration.plugin_account_links.
type AccountLinkRecord struct {
	ID                int64           `json:"id"`
	TenantID          int64           `json:"tenant_id"`
	PluginID          string          `json:"plugin_id"`
	MailboxID         int64           `json:"mailbox_id"`
	UserID            *int64          `json:"user_id,omitempty"`
	ExternalSubject   string          `json:"external_subject"`
	ExternalChatID    *int64          `json:"external_chat_id,omitempty"`
	DelegatedScopes   []string        `json:"delegated_scopes"`
	IsActiveSelection bool            `json:"is_active_selection"`
	Preferences       json.RawMessage `json:"preferences"`
	CreatedAt         time.Time       `json:"created_at"`
	RevokedAt         *time.Time      `json:"revoked_at,omitempty"`
}

// AccountLinkFilter filters ListAccountLinks queries.
type AccountLinkFilter struct {
	PluginID        string
	MailboxID       int64
	ExternalSubject string
}

// BindTokenRecord represents a row in integration.plugin_bind_tokens.
type BindTokenRecord struct {
	TokenHash       string     `json:"token_hash"`
	TenantID        int64      `json:"tenant_id"`
	PluginID        string     `json:"plugin_id"`
	MailboxID       int64      `json:"mailbox_id"`
	UserID          *int64     `json:"user_id,omitempty"`
	DelegatedScopes []string   `json:"delegated_scopes"`
	ExpiresAt       time.Time  `json:"expires_at"`
	ConsumedAt      *time.Time `json:"consumed_at,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
}

// KVRecord represents a row in integration.plugin_kv.
type KVRecord struct {
	PluginID  string     `json:"plugin_id"`
	Key       string     `json:"key"`
	Value     []byte     `json:"value"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	UpdatedAt time.Time  `json:"updated_at"`
}

// ApprovalChallengeRecord represents a row in identity.approval_challenges.
type ApprovalChallengeRecord struct {
	ID              string          `json:"id"`
	TenantID        int64           `json:"tenant_id"`
	UserID          *int64          `json:"user_id,omitempty"`
	MailboxID       *int64          `json:"mailbox_id,omitempty"`
	PluginID        string          `json:"plugin_id"`
	ExternalSubject string          `json:"external_subject"`
	TokenHash       string          `json:"-"`
	Status          string          `json:"status"`
	Metadata        json.RawMessage `json:"metadata"`
	ExpiresAt       time.Time       `json:"expires_at"`
	RespondedAt     *time.Time      `json:"responded_at,omitempty"`
	CreatedAt       time.Time       `json:"created_at"`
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

// ClientBinder mints a dedicated (plugin x tenant) OAuth client_credentials binding.
type ClientBinder interface {
	BindClient(ctx context.Context, tenantID int64, pluginID string, scopes []string) (oauthClientID string, oauthClientSecret string, err error)
}

// ClientRevoker is an optional ClientBinder extension that revokes a plugin's OAuth
// client together with every access token issued to it.
type ClientRevoker interface {
	RevokeClient(ctx context.Context, oauthClientID string) error
}

// ClientIDLookupStore is an optional Store extension resolving a plugin by its OAuth
// client id with a single-row lookup (used by plugin API authentication).
type ClientIDLookupStore interface {
	GetPluginByClientID(ctx context.Context, clientID string) (PluginRecord, error)
}

// OAuthSecretStore is an optional Store extension for persisting encrypted per-plugin OAuth client secrets.
type OAuthSecretStore interface {
	SetPluginOAuthCredentials(ctx context.Context, pluginID, oauthClientID, oauthClientSecretEncrypted string) error
}

// UninstallOptions controls how a plugin is uninstalled.
type UninstallOptions struct {
	PurgeData bool `json:"purge_data"`
}

// PreservedUninstallStore is an optional Store extension supporting purge_data on uninstall.
type PreservedUninstallStore interface {
	DeletePluginWithOptions(ctx context.Context, pluginID string, opts UninstallOptions) error
}

// Store abstracts persistence for plugins.
type Store interface {
	UpsertPlugin(ctx context.Context, rec PluginRecord) error
	GetPlugin(ctx context.Context, pluginID string) (PluginRecord, error)
	ListPlugins(ctx context.Context) ([]PluginRecord, error)
	ApprovePlugin(ctx context.Context, pluginID string, approved, enabled bool) (PluginRecord, error)
	DeletePlugin(ctx context.Context, pluginID string) error
}

// PlatformConfigStore is an optional Store extension for persisting
// encrypted platform-wide plugin configuration.
type PlatformConfigStore interface {
	GetPlatformConfig(ctx context.Context, pluginID string) (string, error)
	SetPlatformConfig(ctx context.Context, pluginID, encrypted string) error
}

// V2Store is an optional Store extension for WASM v2 plugin packages,
// trusted publishers, account links, bind tokens, KV, and approval challenges.
type V2Store interface {
	SavePackage(ctx context.Context, pkg PackageRecord) (PackageRecord, error)
	ListPackages(ctx context.Context, pluginID string) ([]PackageRecord, error)
	GetPackage(ctx context.Context, pluginID, version string) (PackageRecord, error)
	GetPluginV2(ctx context.Context, pluginID string) (PluginRecord, error)
	RollbackPlugin(ctx context.Context, pluginID, targetVersion string) (PluginRecord, error)
	SetPluginEnabledV2(ctx context.Context, pluginID string, enabled bool, approvedScopes, approvedHosts []string, oauthClientID string) (PluginRecord, error)
	GetConfigEncryptedV2(ctx context.Context, pluginID string) (string, error)
	SetConfigEncryptedV2(ctx context.Context, pluginID, encrypted string) error

	UpsertTrustedPublisher(ctx context.Context, rec TrustedPublisherRecord) (TrustedPublisherRecord, error)
	GetTrustedPublisher(ctx context.Context, publisher string) (TrustedPublisherRecord, error)
	ListTrustedPublishers(ctx context.Context) ([]TrustedPublisherRecord, error)
	DeleteTrustedPublisher(ctx context.Context, publisher string) error

	UpsertAccountLink(ctx context.Context, rec AccountLinkRecord) (AccountLinkRecord, error)
	GetAccountLink(ctx context.Context, tenantID, linkID int64) (AccountLinkRecord, error)
	ListAccountLinks(ctx context.Context, tenantID int64, filter AccountLinkFilter) ([]AccountLinkRecord, error)
	UpdateAccountLink(ctx context.Context, tenantID, linkID int64, preferences json.RawMessage, isActiveSelection *bool) (AccountLinkRecord, error)
	RevokeAccountLink(ctx context.Context, tenantID, linkID int64) error

	CreateBindToken(ctx context.Context, rec BindTokenRecord) (BindTokenRecord, error)
	GetBindToken(ctx context.Context, tenantID int64, tokenHash string) (BindTokenRecord, error)
	ConsumeBindToken(ctx context.Context, tenantID int64, tokenHash, externalSubject string, externalChatID *int64, preferences json.RawMessage) (AccountLinkRecord, error)
	CancelBindToken(ctx context.Context, tenantID int64, tokenHash string) error

	KVGet(ctx context.Context, pluginID, key string) (KVRecord, error)
	KVPut(ctx context.Context, pluginID, key string, value []byte, expiresAt *time.Time) error
	KVDelete(ctx context.Context, pluginID, key string) error
	KVList(ctx context.Context, pluginID, prefix string, limit int) ([]KVRecord, error)

	CreateApprovalChallenge(ctx context.Context, rec ApprovalChallengeRecord) (ApprovalChallengeRecord, error)
	RespondApprovalChallenge(ctx context.Context, pluginID, externalSubject, challengeID, tokenHash, decision string) (ApprovalChallengeRecord, error)
}

// PluginScopedLinkStore enforces plugin_id ownership on account link and bind token mutations.
type PluginScopedLinkStore interface { //nolint:revive // exported interface name preserved for store implementations
	UpdateAccountLinkForPlugin(ctx context.Context, tenantID int64, pluginID string, linkID int64, preferences json.RawMessage, isActiveSelection *bool) (AccountLinkRecord, error)
	RevokeAccountLinkForPlugin(ctx context.Context, tenantID int64, pluginID string, linkID int64) error
	CancelBindTokenForPlugin(ctx context.Context, tenantID int64, pluginID, tokenHash string) error
}

// ApprovalAwareEnableStore persists explicit approved_host_capabilities, approved_hooks and
// approved_backend_hooks on enable. Only the approved lists are ever activated.
type ApprovalAwareEnableStore interface {
	SetPluginEnabledWithApprovals(ctx context.Context, pluginID string, enabled bool, approvedScopes, approvedHosts, approvedHostCaps []string, approvedHooks []HookManifest, approvedBackendHooks []BackendHookManifest, oauthClientID string) (PluginRecord, error)
}

// EnablePluginOptions configures explicit operator approvals when enabling a plugin.
type EnablePluginOptions struct {
	ApprovedScopes           []string
	ApprovedHosts            []string
	ApprovedHostCapabilities []string
	ApprovedHooks            []HookManifest
	// ApprovedBackendHooks lists the backend (filter/action) hooks the operator
	// approves. nil keeps the previously approved set (or all declared hooks on the
	// first approval); an empty non-nil slice approves none.
	ApprovedBackendHooks []BackendHookManifest
}

// LifecycleHook is an optional best-effort callback invoked for plugin lifecycle events (e.g. on_uninstall).
type LifecycleHook func(ctx context.Context, pluginID, event string, purgeData bool) error

// Service manages operator plugin lifecycle and tenant enablement/configuration.
type Service struct {
	store         Store
	binder        ClientBinder
	coreVersion   string
	configPepper  string
	lifecycleHook LifecycleHook
	// collectionReconciler 把清单 collections[] 与存储对账（M1-A）；nil 表示不对账。
	collectionReconciler CollectionReconciler
	// appIDConflictChecker 报告声明式应用 ID 是否被 Catalog 占用（EX-30）；nil 表示不检查。
	appIDConflictChecker AppIDConflictChecker

	pluginMu    sync.Mutex
	pluginLocks map[string]*sync.Mutex
}

// lockPlugin serializes install/enable/rollback/reconcile mutations for the same
// plugin ID so concurrent activations cannot interleave collection reconciliation
// with package persistence.
func (s *Service) lockPlugin(id string) func() {
	s.pluginMu.Lock()
	if s.pluginLocks == nil {
		s.pluginLocks = make(map[string]*sync.Mutex)
	}
	m, ok := s.pluginLocks[id]
	if !ok {
		m = &sync.Mutex{}
		s.pluginLocks[id] = m
	}
	s.pluginMu.Unlock()
	m.Lock()
	return m.Unlock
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
		store:       store,
		binder:      binder,
		coreVersion: contracts.CoreVersion(),
	}, nil
}

// SetCoreVersion sets the running urMail core version used for compatibility evaluation.
func (s *Service) SetCoreVersion(v string) {
	if s == nil {
		return
	}
	s.coreVersion = strings.TrimSpace(v)
}

// SetConfigPepper sets the server pepper used to encrypt/decrypt per-plugin OAuth secrets.
func (s *Service) SetConfigPepper(pepper string) {
	if s == nil {
		return
	}
	s.configPepper = strings.TrimSpace(pepper)
}

// SetLifecycleHook registers an optional best-effort host lifecycle hook (e.g. to invoke on_uninstall).
func (s *Service) SetLifecycleHook(hook LifecycleHook) {
	if s == nil {
		return
	}
	s.lifecycleHook = hook
}

// CoreContracts returns the built-in core contract registry for the configured core
// version (defaulting to "1.0.0"). It carries no registry snapshot, so evaluations
// against it are lower bounds (CompatibilityReport.LowerBound); install, enable,
// rollback and restore paths use CoreContractsCtx, which overlays the snapshot of
// installed applications (EX-29).
func (s *Service) CoreContracts() contracts.CoreContracts {
	ver := ""
	if s != nil {
		ver = s.coreVersion
	}
	return contracts.CurrentCoreContracts(contracts.NormalizeCoreVersion(ver))
}

func (s *Service) compat() (CompatStore, error) {
	if s == nil || s.store == nil {
		return nil, ErrNilStore
	}
	cs, ok := s.store.(CompatStore)
	if !ok {
		return nil, ErrCompatStoreUnsupported
	}
	return cs, nil
}

func (s *Service) v2() (V2Store, error) {
	if s == nil || s.store == nil {
		return nil, ErrNilStore
	}
	vs, ok := s.store.(V2Store)
	if !ok {
		return nil, ErrV2StoreUnsupported
	}
	return vs, nil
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
	if IsLocalAppID(pluginID) {
		return PluginRecord{}, ErrDeclarativeManaged
	}
	if !IsValidAppID(pluginID) {
		return PluginRecord{}, fmt.Errorf("%w: invalid plugin id %q", ErrInvalidManifest, pluginID)
	}
	return s.store.ApprovePlugin(ctx, pluginID, true, enable)
}

// UninstallPlugin removes a plugin while preserving its config and KV data for reinstall.
func (s *Service) UninstallPlugin(ctx context.Context, pluginID string) error {
	return s.UninstallPluginWithOptions(ctx, pluginID, UninstallOptions{PurgeData: false})
}

// UninstallPluginWithOptions removes a plugin, optionally purging its KV data and preserved config.
func (s *Service) UninstallPluginWithOptions(ctx context.Context, pluginID string, opts UninstallOptions) error {
	if !IsValidAppID(pluginID) {
		return fmt.Errorf("%w: invalid plugin id %q", ErrInvalidManifest, pluginID)
	}
	if IsLocalAppID(pluginID) {
		// 自建应用卸载恒保留集合数据：物理清除只走 collections.Service.PurgeApp（超管 + Step-Up），
		// 通用入口的 purge_data 不得越过这道门。
		opts.PurgeData = false
	}
	// Remember the OAuth client before the row disappears so it can be revoked.
	clientID := ""
	if pl, err := s.store.GetPlugin(ctx, pluginID); err == nil {
		clientID = pl.OAuthClientID
	}
	if s.lifecycleHook != nil {
		hookCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		_ = s.lifecycleHook(hookCtx, pluginID, "on_uninstall", opts.PurgeData)
		cancel()
	}
	var delErr error
	if ps, ok := s.store.(PreservedUninstallStore); ok {
		delErr = ps.DeletePluginWithOptions(ctx, pluginID, opts)
	} else {
		delErr = s.store.DeletePlugin(ctx, pluginID)
	}
	if delErr != nil {
		return delErr
	}
	return s.revokePluginOAuth(ctx, pluginID, clientID, false)
}

// GetPlugin returns a single installed plugin.
func (s *Service) GetPlugin(ctx context.Context, pluginID string) (PluginRecord, error) {
	p, err := s.store.GetPlugin(ctx, pluginID)
	if err != nil {
		return p, err
	}
	s.attachStagedPermissionDiff(ctx, &p)
	return p, nil
}

// StagedManifest returns the manifest of the version staged for approval, when the
// plugin has one and the store can read it. The stored manifest of a plugin with a
// staged upgrade still describes the running (active) version.
func (s *Service) StagedManifest(ctx context.Context, p PluginRecord) (Manifest, bool) {
	staged := p.stagedVersionOf()
	if staged == "" {
		return Manifest{}, false
	}
	vs, err := s.v2()
	if err != nil {
		return Manifest{}, false
	}
	pkg, err := vs.GetPackage(ctx, p.ID, staged)
	if err != nil {
		return Manifest{}, false
	}
	return pkg.Manifest, true
}

// attachStagedPermissionDiff fills PendingPermissionDiff for a plugin whose staged
// upgrade enlarges the approved permission envelope, so the console can show what
// the operator is being asked to approve.
func (s *Service) attachStagedPermissionDiff(ctx context.Context, p *PluginRecord) {
	m, ok := s.StagedManifest(ctx, *p)
	if !ok {
		return
	}
	diff := contracts.ComputePermissionDiff(ApprovedPermissionSnapshot(*p), m.PermissionSnapshot())
	if diff.HasExpansion() {
		p.PendingPermissionDiff = &diff
	}
}

// ListPlugins returns all installed plugins.
func (s *Service) ListPlugins(ctx context.Context) ([]PluginRecord, error) {
	return s.store.ListPlugins(ctx)
}

// GetPluginByClientID resolves the plugin that owns an OAuth client id. Stores that
// support it answer with one indexed lookup; others fall back to a scan.
func (s *Service) GetPluginByClientID(ctx context.Context, clientID string) (PluginRecord, error) {
	if s == nil || s.store == nil {
		return PluginRecord{}, ErrNilStore
	}
	clientID = strings.TrimSpace(clientID)
	if clientID == "" {
		return PluginRecord{}, ErrPluginNotFound
	}
	if lk, ok := s.store.(ClientIDLookupStore); ok {
		return lk.GetPluginByClientID(ctx, clientID)
	}
	all, err := s.store.ListPlugins(ctx)
	if err != nil {
		return PluginRecord{}, err
	}
	for _, pl := range all {
		if pl.OAuthClientID == clientID {
			return pl, nil
		}
	}
	return PluginRecord{}, ErrPluginNotFound
}

// revokePluginOAuth revokes the plugin's OAuth client (invalidating every issued
// token) and forgets the stored credentials so a later enable mints a fresh client.
func (s *Service) revokePluginOAuth(ctx context.Context, pluginID, clientID string, clearStored bool) error {
	clientID = strings.TrimSpace(clientID)
	if clientID == "" {
		return nil
	}
	if rv, ok := s.binder.(ClientRevoker); ok {
		if err := rv.RevokeClient(ctx, clientID); err != nil {
			return fmt.Errorf("plugin: revoke oauth client: %w", err)
		}
	}
	if clearStored {
		if os, ok := s.store.(OAuthSecretStore); ok {
			if err := os.SetPluginOAuthCredentials(ctx, pluginID, "", ""); err != nil && !errors.Is(err, ErrPluginNotFound) {
				return fmt.Errorf("plugin: clear oauth credentials: %w", err)
			}
		}
	}
	return nil
}

// ensurePublisherNotRevoked rejects activation of code from a publisher whose trust was revoked.
func (s *Service) ensurePublisherNotRevoked(ctx context.Context, vs V2Store, publisher string) error {
	publisher = strings.TrimSpace(publisher)
	if publisher == "" {
		return nil
	}
	tp, err := vs.GetTrustedPublisher(ctx, publisher)
	switch {
	case err == nil:
		if tp.RevokedAt != nil {
			return fmt.Errorf("%w: publisher %q was revoked", ErrUntrustedPublisher, publisher)
		}
		return nil
	case errors.Is(err, ErrUntrustedPublisher):
		// Unknown publisher (e.g. an unsigned development install): nothing to revoke.
		return nil
	default:
		return err
	}
}

// GetPlatformConfig returns the encrypted platform-wide configuration for a plugin.
func (s *Service) GetPlatformConfig(ctx context.Context, pluginID string) (string, error) {
	if s == nil || s.store == nil {
		return "", ErrNilStore
	}
	if !IsValidAppID(pluginID) {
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
	if !IsValidAppID(pluginID) {
		return fmt.Errorf("%w: invalid plugin id %q", ErrInvalidManifest, pluginID)
	}
	ps, ok := s.store.(PlatformConfigStore)
	if !ok {
		return errors.New("plugin: store does not support platform config")
	}
	return ps.SetPlatformConfig(ctx, pluginID, encrypted)
}

// --- V2 WASM Plugin Lifecycle ---

// InstallPackage unpacks a .urplug archive, verifies its Ed25519 signature
// against trusted publishers (unless allowUnsigned is true), checks compatibility
// against core contracts, and stores the versioned package.
func (s *Service) InstallPackage(ctx context.Context, archiveBytes []byte, allowUnsigned bool) (PackageRecord, error) {
	return s.InstallPackageWithOptions(ctx, archiveBytes, InstallPackageOptions{
		AllowUnsigned: allowUnsigned,
	})
}

// InspectResult holds the pre-install inspection summary of a .urplug archive.
type InspectResult struct {
	Manifest         Manifest                      `json:"manifest"`
	Digest           string                        `json:"digest"`
	SignatureValid   bool                          `json:"signature_valid"`
	PublisherTrusted bool                          `json:"publisher_trusted"`
	Compatibility    contracts.CompatibilityReport `json:"compatibility"`
	ExistingVersion  string                        `json:"existing_version"`
	HighRiskScopes   []string                      `json:"high_risk_scopes"`
	Error            string                        `json:"error,omitempty"`
}

// InspectPackage unpacks a .urplug archive and verifies its signature, publisher trust,
// and core compatibility without persisting or installing it.
func (s *Service) InspectPackage(ctx context.Context, archiveBytes []byte) (InspectResult, error) {
	pkg, err := UnpackArchive(archiveBytes)
	if err != nil {
		return InspectResult{}, err
	}
	report := evaluateManifestCompat(s.CoreContractsCtx(ctx), pkg.Manifest)
	highRisk := pkg.Manifest.HighRiskScopes()
	if highRisk == nil {
		highRisk = []string{}
	}

	res := InspectResult{
		Manifest:       pkg.Manifest,
		Digest:         pkg.Digest,
		Compatibility:  report,
		HighRiskScopes: highRisk,
	}

	publisher := strings.TrimSpace(pkg.Manifest.Publisher)
	vs, vsErr := s.v2()
	switch {
	case strings.TrimSpace(pkg.Signature) == "":
		res.Error = ErrPackageUnsigned.Error()
	case publisher == "":
		res.Error = ErrUntrustedPublisher.Error()
	case vsErr != nil:
		res.Error = vsErr.Error()
	default:
		pubKeyB64, err := s.resolvePublisherKey(ctx, vs, publisher)
		if err != nil {
			res.Error = err.Error()
		} else {
			res.PublisherTrusted = true
			if err := VerifyArchiveSignature(pkg, pubKeyB64); err != nil {
				res.Error = err.Error()
			} else {
				res.SignatureValid = true
			}
		}
	}

	if vsErr == nil {
		if prev, err := vs.GetPluginV2(ctx, pkg.Manifest.ID); err == nil {
			res.ExistingVersion = strings.TrimSpace(prev.ActiveVersion)
			if res.ExistingVersion == "" {
				res.ExistingVersion = strings.TrimSpace(prev.Version)
			}
		}
	}
	return res, nil
}

// InstallPackageWithOptions unpacks a .urplug archive, verifies its signature,
// evaluates Check 1 compatibility against CoreContracts, and persists the package.
func (s *Service) InstallPackageWithOptions(ctx context.Context, archiveBytes []byte, opts InstallPackageOptions) (PackageRecord, error) {
	return s.installPackageWithCore(ctx, archiveBytes, opts, s.CoreContractsCtx(ctx))
}

func (s *Service) installPackageWithCore(ctx context.Context, archiveBytes []byte, opts InstallPackageOptions, core contracts.CoreContracts) (PackageRecord, error) {
	vs, err := s.v2()
	if err != nil {
		return PackageRecord{}, err
	}
	pkg, err := UnpackArchive(archiveBytes)
	if err != nil {
		return PackageRecord{}, err
	}

	publisher := strings.TrimSpace(pkg.Manifest.Publisher)
	if !opts.AllowUnsigned {
		if strings.TrimSpace(pkg.Signature) == "" {
			return PackageRecord{}, ErrPackageUnsigned
		}
		if publisher == "" {
			return PackageRecord{}, ErrUntrustedPublisher
		}
		pubKeyB64, err := s.resolvePublisherKey(ctx, vs, publisher)
		if err != nil {
			return PackageRecord{}, err
		}
		if err := VerifyArchiveSignature(pkg, pubKeyB64); err != nil {
			return PackageRecord{}, err
		}
	}

	return s.persistVerifiedPackage(ctx, vs, core, verifiedPackage{
		Manifest:  pkg.Manifest,
		Digest:    pkg.Digest,
		Signature: pkg.Signature,
		Publisher: publisher,
		Archive:   archiveBytes,
	}, opts)
}

// verifiedPackage 是已通过来源校验的待落库包：.urplug 包经签名校验，声明式清单经严格解析与
// 独立安装轨道的命名空间校验。persistVerifiedPackage 只关心「落库 + 兼容 / 再批准状态机」，
// 不再关心来源，因此两条轨道共用同一套升级、暂存与回滚语义。
type verifiedPackage struct {
	Manifest  Manifest
	Digest    string
	Signature string
	Publisher string
	Archive   []byte
}

func (s *Service) persistVerifiedPackage(ctx context.Context, vs V2Store, core contracts.CoreContracts, pkg verifiedPackage, opts InstallPackageOptions) (PackageRecord, error) {
	unlock := s.lockPlugin(pkg.Manifest.ID)
	defer unlock()
	publisher := pkg.Publisher
	// 远程 Provider 会把成员数据送出核心：只有经官方密钥验签通过的清单才能声明远程服务（M3）。
	if pkg.Manifest.UsesRemoteServices() && (opts.AllowUnsigned || publisher != OfficialPublisher) {
		return PackageRecord{}, ErrRemoteOfficialOnly
	}
	archiveBytes := pkg.Archive
	report := evaluateManifestCompat(core, pkg.Manifest)
	if !report.Compatible && !opts.ForceInstallDisabled {
		return PackageRecord{}, &CompatibilityError{
			PluginID: pkg.Manifest.ID,
			Report:   report,
		}
	}

	prev, prevErr := vs.GetPluginV2(ctx, pkg.Manifest.ID)
	hasPrev := prevErr == nil
	if prevErr != nil && !errors.Is(prevErr, ErrPluginNotFound) {
		return PackageRecord{}, prevErr
	}
	if opts.RejectDowngrade && hasPrev {
		existingVer := strings.TrimSpace(prev.ActiveVersion)
		if existingVer == "" {
			existingVer = strings.TrimSpace(prev.Version)
		}
		if existingVer != "" {
			incomingSV, errIn := contracts.ParseSemVer(pkg.Manifest.Version)
			existingSV, errEx := contracts.ParseSemVer(existingVer)
			if errIn == nil && errEx == nil && contracts.CompareSemVer(incomingSV, existingSV) <= 0 {
				return PackageRecord{}, ErrDowngradeNotAllowed
			}
		}
	}

	// A legacy plugin row without a recorded publisher may be claimed exactly once, by
	// the publisher whose signature on this package was verified above. A non-empty
	// publisher can never change.
	claimLegacyOwner := hasPrev && strings.TrimSpace(prev.Publisher) == "" && publisher != "" && !opts.AllowUnsigned
	if hasPrev && !claimLegacyOwner && !IsExtensionDevMode() && strings.TrimSpace(prev.Publisher) != publisher {
		return PackageRecord{}, fmt.Errorf("%w: %q is owned by publisher %q, got %q",
			ErrPublisherMismatch, pkg.Manifest.ID, prev.Publisher, publisher)
	}

	var liveUpgradeDiff contracts.PermissionDiff
	liveUpgradeNeedsReapproval := false
	if report.Compatible && hasPrev && (prev.Enabled || prev.WasEnabledBeforeIncompat) {
		liveUpgradeDiff = contracts.ComputePermissionDiff(prev.Manifest.PermissionSnapshot(), pkg.Manifest.PermissionSnapshot())
		liveUpgradeNeedsReapproval = liveUpgradeDiff.HasExpansion() || backendHooksExpanded(prev.Manifest.BackendHooks, pkg.Manifest.BackendHooks)
		// 声明式应用（独立安装轨道）：同 ID 不同摘要即新版本，无论权限是否扩大都必须重新批准。
		if opts.ForceReapproval && prev.ImageDigest != pkg.Digest {
			liveUpgradeNeedsReapproval = true
		}
	}

	// 原地升级一个运行中的应用：支持 dry-run 的对账器先做只读校验（不落库），SavePackage
	// 成功后再提交对账，避免同版本摘要冲突、激活竞争或其他失败污染旧应用的集合定义与可写状态。
	needsLiveCollectionReconcile := report.Compatible && hasPrev && prev.Enabled && !liveUpgradeNeedsReapproval
	var collectionsReconciled bool
	if needsLiveCollectionReconcile {
		done, cerr := s.validateOrReconcileCollections(ctx, pkg.Manifest)
		if cerr != nil {
			return PackageRecord{}, cerr
		}
		collectionsReconciled = done
	}

	savedPkg, err := vs.SavePackage(ctx, PackageRecord{
		PluginID:      pkg.Manifest.ID,
		Version:       pkg.Manifest.Version,
		Digest:        pkg.Digest,
		PackageBytes:  archiveBytes,
		Signature:     pkg.Signature,
		Publisher:     publisher,
		Manifest:      pkg.Manifest,
		InstalledAt:   time.Now().UTC(),
		InstallSource: opts.InstallSource,
		StagedOnly:    liveUpgradeNeedsReapproval,

		ClaimLegacyOwner: claimLegacyOwner,
	})
	if err != nil {
		return PackageRecord{}, err
	}
	if needsLiveCollectionReconcile && !collectionsReconciled {
		if err := s.reconcileCollections(ctx, pkg.Manifest); err != nil {
			return savedPkg, err
		}
	}

	cs, compatErr := s.compat()
	hasCompatStore := compatErr == nil
	if !report.Compatible {
		if hasCompatStore {
			wasEnabled := hasPrev && (prev.Enabled || prev.WasEnabledBeforeIncompat)
			repCopy := report
			if _, err := cs.SetPluginCompatState(ctx, pkg.Manifest.ID, CompatStateUpdate{
				Status:                    StatusDisabledIncompatible,
				Enabled:                   false,
				IncompatibleReason:        &repCopy,
				CheckedCoreVersion:        core.UrmailVersion,
				WasEnabledBeforeIncompat:  wasEnabled,
				SyncSubscriptionsAndHooks: true,
			}); err != nil {
				return PackageRecord{}, err
			}
		}
		return savedPkg, nil
	}

	if liveUpgradeNeedsReapproval {
		// The new version is staged only (SavePackage left active_version, the stored
		// manifest and the approved lists untouched). A running, compatible
		// version keeps serving while the operator reviews the staged package.
		// A version disabled by the core upgrade stays disabled.
		if hasCompatStore {
			if _, err := cs.SetPluginCompatState(ctx, pkg.Manifest.ID, CompatStateUpdate{
				Status:                    StatusPendingReapproval,
				Enabled:                   prev.Enabled,
				IncompatibleReason:        nil,
				CheckedCoreVersion:        core.UrmailVersion,
				WasEnabledBeforeIncompat:  prev.WasEnabledBeforeIncompat,
				SyncSubscriptionsAndHooks: false,
			}); err != nil {
				return PackageRecord{}, err
			}
		}
		return savedPkg, nil
	}

	if hasPrev && prev.WasEnabledBeforeIncompat &&
		(prev.Status == StatusDisabledIncompatible || prev.Status == StatusReadyToRestore || prev.Status == StatusPendingReapproval) {
		if hasCompatStore {
			diff := contracts.ComputePermissionDiff(prev.Manifest.PermissionSnapshot(), pkg.Manifest.PermissionSnapshot())
			nextStatus := StatusReadyToRestore
			if diff.HasExpansion() {
				nextStatus = StatusPendingReapproval
			}
			if _, err := cs.SetPluginCompatState(ctx, pkg.Manifest.ID, CompatStateUpdate{
				Status:                    nextStatus,
				Enabled:                   false,
				IncompatibleReason:        nil,
				CheckedCoreVersion:        core.UrmailVersion,
				WasEnabledBeforeIncompat:  true,
				SyncSubscriptionsAndHooks: true,
			}); err != nil {
				return PackageRecord{}, err
			}
		}
	} else if hasPrev && prev.Enabled && hasCompatStore {
		if prev.Status == StatusPendingReapproval {
			// A previously staged upgrade was superseded by a version that fits inside the
			// approved envelope: it was promoted by SavePackage, so the flag is stale.
			if _, err := cs.SetPluginCompatState(ctx, pkg.Manifest.ID, CompatStateUpdate{
				Status:                    StatusRunning,
				Enabled:                   true,
				IncompatibleReason:        nil,
				CheckedCoreVersion:        core.UrmailVersion,
				WasEnabledBeforeIncompat:  false,
				SyncSubscriptionsAndHooks: false,
			}); err != nil {
				return PackageRecord{}, err
			}
		}
		if err := cs.SyncPluginHooksAndCapabilities(ctx, pkg.Manifest.ID, pkg.Manifest, true); err != nil {
			return PackageRecord{}, err
		}
	}

	return savedPkg, nil
}

// evaluateManifestCompat evaluates a stored or freshly parsed manifest against core.
// Report the schema mismatch separately so the boot reconciler can retain
// the installed archive and show the operator how to restore compatibility.
func evaluateManifestCompat(core contracts.CoreContracts, m Manifest) contracts.CompatibilityReport {
	in := m.EffectiveCompatibility()
	if strings.TrimSpace(in.UrmailVersion) == "" {
		in.UrmailVersion = "*"
	}
	report := contracts.EvaluatePlugin(core, in)
	if !contracts.RequiresAppPlatform(core.UrmailVersion) &&
		m.SchemaVersion != SupportedSchemaVersion && m.SchemaVersion != contracts.AppPlatformManifestVersion {
		report.Compatible = false
		report.FailedContracts = append(report.FailedContracts, contracts.FailedContract{
			Kind:     "manifest_schema",
			ID:       "schema_version",
			Required: fmt.Sprint(contracts.AppPlatformManifestVersion),
			Actual:   fmt.Sprintf("%d", m.SchemaVersion),
		})
	}
	return report
}

func (s *Service) resolvePublisherKey(ctx context.Context, vs V2Store, publisher string) (string, error) {
	tp, err := vs.GetTrustedPublisher(ctx, publisher)
	if err == nil {
		if tp.RevokedAt != nil {
			return "", ErrUntrustedPublisher
		}
		return tp.PublicKeyB64, nil
	}
	if !errors.Is(err, ErrUntrustedPublisher) {
		return "", err
	}
	if publisher == OfficialPublisher {
		return OfficialPublicKeyB64, nil
	}
	return "", ErrUntrustedPublisher
}

// ListPackages lists all stored .urplug versions for a plugin.
func (s *Service) ListPackages(ctx context.Context, pluginID string) ([]PackageRecord, error) {
	vs, err := s.v2()
	if err != nil {
		return nil, err
	}
	return vs.ListPackages(ctx, pluginID)
}

// GetPackage fetches a specific stored .urplug package version.
func (s *Service) GetPackage(ctx context.Context, pluginID, version string) (PackageRecord, error) {
	vs, err := s.v2()
	if err != nil {
		return PackageRecord{}, err
	}
	return vs.GetPackage(ctx, pluginID, version)
}

// RollbackPlugin switches a plugin's active version back to a previously stored package.
func (s *Service) RollbackPlugin(ctx context.Context, pluginID, targetVersion string) (PluginRecord, error) {
	if IsLocalAppID(pluginID) {
		return PluginRecord{}, ErrDeclarativeManaged
	}
	return s.rollbackPlugin(ctx, pluginID, targetVersion)
}

func (s *Service) rollbackPlugin(ctx context.Context, pluginID, targetVersion string) (PluginRecord, error) {
	vs, err := s.v2()
	if err != nil {
		return PluginRecord{}, err
	}
	if !IsValidAppID(pluginID) {
		return PluginRecord{}, fmt.Errorf("%w: invalid plugin id %q", ErrInvalidManifest, pluginID)
	}
	if !versionPattern.MatchString(targetVersion) {
		return PluginRecord{}, fmt.Errorf("%w: invalid version %q", ErrInvalidManifest, targetVersion)
	}
	pkg, err := vs.GetPackage(ctx, pluginID, targetVersion)
	if err != nil {
		return PluginRecord{}, err
	}
	if err := s.ensurePublisherNotRevoked(ctx, vs, pkg.Publisher); err != nil {
		return PluginRecord{}, err
	}
	// A package stored under this id by a different publisher can never be rolled into.
	cur, err := vs.GetPluginV2(ctx, pluginID)
	if err != nil {
		return PluginRecord{}, err
	}
	if !IsExtensionDevMode() && strings.TrimSpace(cur.Publisher) != strings.TrimSpace(pkg.Publisher) {
		return PluginRecord{}, fmt.Errorf("%w: %q is owned by publisher %q, package %s is from %q",
			ErrPublisherMismatch, pluginID, cur.Publisher, targetVersion, pkg.Publisher)
	}
	report := evaluateManifestCompat(s.CoreContractsCtx(ctx), pkg.Manifest)
	if !report.Compatible {
		return PluginRecord{}, &CompatibilityError{
			PluginID: pluginID,
			Report:   report,
		}
	}
	unlock := s.lockPlugin(pluginID)
	defer unlock()
	// 回滚到旧版本：支持 dry-run 的对账器先只读校验、回滚落库后再提交对账（降级保护）；
	// 否则保持先对账再回滚，对账失败即拒绝。
	reconciled, err := s.validateOrReconcileCollections(ctx, pkg.Manifest)
	if err != nil {
		return PluginRecord{}, err
	}
	var rec PluginRecord
	rec, err = vs.RollbackPlugin(ctx, pluginID, targetVersion)
	if err != nil {
		return PluginRecord{}, err
	}
	if !reconciled {
		if err := s.reconcileCollections(ctx, pkg.Manifest); err != nil {
			return rec, err
		}
	}
	return rec, nil
}

// EnablePlugin approves and enables a plugin with the given approved scopes and
// allowed hosts, minting a dedicated per-plugin OAuth client_credentials client.
func (s *Service) EnablePlugin(ctx context.Context, pluginID string, approvedScopes, approvedHosts []string) (PluginRecord, error) {
	return s.EnablePluginWithOptions(ctx, pluginID, EnablePluginOptions{
		ApprovedScopes: approvedScopes,
		ApprovedHosts:  approvedHosts,
	})
}

// EnablePluginWithOptions approves and enables a plugin with explicit scope, host,
// host capability, and hook approvals after verifying Check 1 compatibility.
func (s *Service) EnablePluginWithOptions(ctx context.Context, pluginID string, opts EnablePluginOptions) (PluginRecord, error) {
	if IsLocalAppID(pluginID) {
		return PluginRecord{}, ErrDeclarativeManaged
	}
	vs, err := s.v2()
	if err != nil {
		return PluginRecord{}, err
	}
	if !IsValidAppID(pluginID) {
		return PluginRecord{}, fmt.Errorf("%w: invalid plugin id %q", ErrInvalidManifest, pluginID)
	}
	unlock := s.lockPlugin(pluginID)
	defer unlock()
	p, err := vs.GetPluginV2(ctx, pluginID)
	if err != nil {
		return PluginRecord{}, err
	}

	if err := s.ensurePublisherNotRevoked(ctx, vs, p.Publisher); err != nil {
		return PluginRecord{}, err
	}

	report := evaluateManifestCompat(s.CoreContractsCtx(ctx), p.Manifest)
	if !report.Compatible {
		return PluginRecord{}, &CompatibilityError{
			PluginID: pluginID,
			Report:   report,
		}
	}

	// 集合声明：支持 dry-run 的对账器先只读校验，启用落库后再提交对账；
	// 否则先对账，对账失败即拒绝启用。
	reconciled, err := s.validateOrReconcileCollections(ctx, p.Manifest)
	if err != nil {
		return PluginRecord{}, err
	}

	allDeclaredScopes := make([]string, 0, len(p.Manifest.Scopes)+len(p.Manifest.DelegatedScopes))
	allDeclaredScopes = append(allDeclaredScopes, p.Manifest.Scopes...)
	allDeclaredScopes = append(allDeclaredScopes, p.Manifest.DelegatedScopes...)

	effectiveRequestedScopes := opts.ApprovedScopes
	if len(effectiveRequestedScopes) == 0 && p.ApprovedByOperator && len(p.ApprovedScopes) > 0 {
		effectiveRequestedScopes = p.ApprovedScopes
	}
	scopes := intersectStringSlice(allDeclaredScopes, effectiveRequestedScopes)

	effectiveRequestedHosts := opts.ApprovedHosts
	if len(effectiveRequestedHosts) == 0 && p.ApprovedByOperator && len(p.ApprovedHosts) > 0 {
		effectiveRequestedHosts = p.ApprovedHosts
	}
	var hosts []string
	if containsString(p.Manifest.AllowedHosts, "*") {
		hosts = filterValidHostPatterns(effectiveRequestedHosts)
	} else {
		hosts = intersectStringSlice(p.Manifest.AllowedHosts, effectiveRequestedHosts)
	}

	declaredHostCaps := slices.Clone(p.Manifest.HostCapabilities)
	var effHostCaps []string
	switch {
	case opts.ApprovedHostCapabilities != nil:
		effHostCaps = intersectStringSlice(declaredHostCaps, opts.ApprovedHostCapabilities)
	case p.ApprovedByOperator && len(p.ApprovedHostCapabilities) > 0:
		effHostCaps = intersectStringSlice(declaredHostCaps, p.ApprovedHostCapabilities)
	default:
		effHostCaps = slices.Clone(declaredHostCaps)
	}
	if effHostCaps == nil {
		effHostCaps = []string{}
	}

	effHooks := resolveApprovedStageHooks(p, opts.ApprovedHooks)
	effBackendHooks := resolveApprovedBackendHooks(p, opts.ApprovedBackendHooks)

	clientID, _, err := s.ensureOAuthCredentials(ctx, p, scopes)
	if err != nil {
		return PluginRecord{}, err
	}

	var enabledRec PluginRecord
	if aw, ok := vs.(ApprovalAwareEnableStore); ok {
		enabledRec, err = aw.SetPluginEnabledWithApprovals(ctx, pluginID, true, scopes, hosts, effHostCaps, effHooks, effBackendHooks, clientID)
	} else {
		enabledRec, err = vs.SetPluginEnabledV2(ctx, pluginID, true, scopes, hosts, clientID)
	}
	if err != nil {
		return PluginRecord{}, err
	}
	if !reconciled {
		if err := s.reconcileCollections(ctx, enabledRec.Manifest); err != nil {
			return enabledRec, err
		}
	}
	return enabledRec, nil
}

func (s *Service) ensureOAuthCredentials(ctx context.Context, p PluginRecord, scopes []string) (string, bool, error) {
	if p.OAuthClientID != "" && p.OAuthClientSecretEncrypted != "" {
		return p.OAuthClientID, false, nil
	}
	// If OAuthClientID is already set and no configPepper is configured (e.g. unit tests without pepper),
	// keep the existing clientID without re-minting unnecessarily unless secret is required.
	if p.OAuthClientID != "" && strings.TrimSpace(s.configPepper) == "" {
		return p.OAuthClientID, false, nil
	}
	clientID, clientSecret, err := s.binder.BindClient(ctx, 1, p.ID, scopes)
	if err != nil {
		return "", false, fmt.Errorf("plugin: bind oauth client: %w", err)
	}
	if clientID == "" {
		return "", false, errors.New("plugin: client binder returned empty oauth client id")
	}
	var encryptedSecret string
	if strings.TrimSpace(clientSecret) != "" && strings.TrimSpace(s.configPepper) != "" {
		encryptedSecret, err = EncryptOAuthClientSecret(s.configPepper, clientSecret)
		if err != nil {
			return "", false, fmt.Errorf("plugin: encrypt oauth client secret: %w", err)
		}
	}
	if os, ok := s.store.(OAuthSecretStore); ok {
		if err := os.SetPluginOAuthCredentials(ctx, p.ID, clientID, encryptedSecret); err != nil {
			return "", false, fmt.Errorf("plugin: persist oauth credentials: %w", err)
		}
	}
	return clientID, true, nil
}

// DisablePlugin disables a plugin, pauses its event subscriptions, and notifies the host.
func (s *Service) DisablePlugin(ctx context.Context, pluginID string) (PluginRecord, error) {
	vs, err := s.v2()
	if err != nil {
		return PluginRecord{}, err
	}
	if !IsValidAppID(pluginID) {
		return PluginRecord{}, fmt.Errorf("%w: invalid plugin id %q", ErrInvalidManifest, pluginID)
	}
	prev, getErr := vs.GetPluginV2(ctx, pluginID)
	rec, err := vs.SetPluginEnabledV2(ctx, pluginID, false, nil, nil, "")
	if err != nil {
		return PluginRecord{}, err
	}
	if getErr == nil {
		if rvErr := s.revokePluginOAuth(ctx, pluginID, prev.OAuthClientID, true); rvErr != nil {
			return rec, fmt.Errorf("plugin %q disabled, but its credentials could not be revoked: %w", pluginID, rvErr)
		}
		rec.OAuthClientID = ""
		rec.OAuthClientSecretEncrypted = ""
	}
	return rec, nil
}

// UpdatePluginConfig merges incoming config updates with existing encrypted
// secrets (preserving masked/omitted password fields), encrypts and stores the
// result, and returns the masked config + configured-field map for UI display.
func (s *Service) UpdatePluginConfig(ctx context.Context, pluginID, pepper string, incomingJSON json.RawMessage) (json.RawMessage, map[string]bool, error) {
	if IsLocalAppID(pluginID) {
		return nil, nil, ErrDeclarativeManaged // 声明式应用没有插件配置（清单禁止 config_schema）
	}
	vs, err := s.v2()
	if err != nil {
		return nil, nil, err
	}
	p, err := vs.GetPluginV2(ctx, pluginID)
	if err != nil {
		return nil, nil, err
	}
	existingEnc, err := vs.GetConfigEncryptedV2(ctx, pluginID)
	if err != nil {
		return nil, nil, err
	}
	existingPlain, err := DecryptPluginConfig(pepper, existingEnc)
	if err != nil {
		// Legacy ciphertext encrypted with a rotated/mismatched pepper should not block re-saving.
		existingPlain = json.RawMessage(`{}`)
	}
	merged, err := MergeConfigSecrets(p.Manifest.ConfigSchema, existingPlain, incomingJSON)
	if err != nil {
		return nil, nil, err
	}
	sealed, err := EncryptPluginConfig(pepper, merged)
	if err != nil {
		return nil, nil, err
	}
	if err := vs.SetConfigEncryptedV2(ctx, pluginID, sealed); err != nil {
		return nil, nil, err
	}
	return MaskConfigSecrets(p.Manifest.ConfigSchema, merged)
}

// GetPluginConfigDecrypted returns the decrypted plaintext config JSON for internal host use.
func (s *Service) GetPluginConfigDecrypted(ctx context.Context, pluginID, pepper string) (json.RawMessage, error) {
	vs, err := s.v2()
	if err != nil {
		return nil, err
	}
	enc, err := vs.GetConfigEncryptedV2(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	return DecryptPluginConfig(pepper, enc)
}

// SetPluginAutoUpdate updates a plugin's per-extension auto_update preference.
func (s *Service) SetPluginAutoUpdate(ctx context.Context, pluginID string, autoUpdate bool) (PluginRecord, error) {
	if IsLocalAppID(pluginID) {
		return PluginRecord{}, ErrDeclarativeManaged // 自建应用没有目录来源，不存在自动更新
	}
	cs, err := s.compat()
	if err != nil {
		return PluginRecord{}, err
	}
	if !IsValidAppID(pluginID) {
		return PluginRecord{}, fmt.Errorf("%w: invalid plugin id %q", ErrInvalidManifest, pluginID)
	}
	return cs.SetPluginAutoUpdate(ctx, pluginID, autoUpdate)
}

// SetPluginDomainScope updates a plugin's domain_scope ("all" or "selected") and domain allowlist.
func (s *Service) SetPluginDomainScope(ctx context.Context, pluginID, scope string, domainIDs []int64) (PluginRecord, error) {
	cs, err := s.compat()
	if err != nil {
		return PluginRecord{}, err
	}
	if !IsValidAppID(pluginID) {
		return PluginRecord{}, fmt.Errorf("%w: invalid plugin id %q", ErrInvalidManifest, pluginID)
	}
	if scope != "all" && scope != "selected" {
		return PluginRecord{}, ErrInvalidDomainScope
	}
	return cs.SetPluginDomainScope(ctx, pluginID, scope, domainIDs)
}

// GetPluginDomainScope returns a plugin's domain_scope and allowed domain IDs.
func (s *Service) GetPluginDomainScope(ctx context.Context, pluginID string) (string, []int64, error) {
	cs, err := s.compat()
	if err != nil {
		return "", nil, err
	}
	if !IsValidAppID(pluginID) {
		return "", nil, fmt.Errorf("%w: invalid plugin id %q", ErrInvalidManifest, pluginID)
	}
	return cs.GetPluginDomainScope(ctx, pluginID)
}

// IsPluginAllowedForDomain reports whether pluginID is permitted for domainID.
func (s *Service) IsPluginAllowedForDomain(ctx context.Context, pluginID string, domainID int64) (bool, error) {
	cs, err := s.compat()
	if err != nil {
		return false, err
	}
	if !IsValidAppID(pluginID) {
		return false, fmt.Errorf("%w: invalid plugin id %q", ErrInvalidManifest, pluginID)
	}
	return cs.IsPluginAllowedForDomain(ctx, pluginID, domainID)
}

// ListCapabilityProviders returns active capability providers filtered by optional capability and domainID.
func (s *Service) ListCapabilityProviders(ctx context.Context, capability string, domainID int64) ([]CapabilityProviderRecord, error) {
	cs, err := s.compat()
	if err != nil {
		return nil, err
	}
	return cs.ListCapabilityProviders(ctx, strings.TrimSpace(capability), domainID)
}

// SetDefaultCapabilityProvider sets pluginID as the default provider for capability.
func (s *Service) SetDefaultCapabilityProvider(ctx context.Context, capability, pluginID string) error {
	cs, err := s.compat()
	if err != nil {
		return err
	}
	capability = strings.TrimSpace(capability)
	if capability == "" {
		return fmt.Errorf("%w: capability is required", ErrInvalidManifest)
	}
	if !IsValidAppID(pluginID) {
		return fmt.Errorf("%w: invalid plugin id %q", ErrInvalidManifest, pluginID)
	}
	return cs.SetDefaultCapabilityProvider(ctx, capability, pluginID)
}

// --- Trusted Publishers ---

// AddTrustedPublisher registers or updates a trusted plugin publisher.
func (s *Service) AddTrustedPublisher(ctx context.Context, publisher, pubKeyB64 string, builtin bool) (TrustedPublisherRecord, error) {
	return s.AddTrustedPublisherWithActor(ctx, publisher, pubKeyB64, builtin, nil)
}

// AddTrustedPublisherWithActor registers or updates a trusted plugin publisher with an optional actor user ID.
func (s *Service) AddTrustedPublisherWithActor(ctx context.Context, publisher, pubKeyB64 string, builtin bool, addedBy *int64) (TrustedPublisherRecord, error) {
	vs, err := s.v2()
	if err != nil {
		return TrustedPublisherRecord{}, err
	}
	if !publisherPattern.MatchString(publisher) {
		return TrustedPublisherRecord{}, fmt.Errorf("%w: invalid publisher %q", ErrInvalidManifest, publisher)
	}
	rawKey, err := base64.StdEncoding.DecodeString(strings.TrimSpace(pubKeyB64))
	if err != nil || len(rawKey) != ed25519.PublicKeySize {
		return TrustedPublisherRecord{}, fmt.Errorf("%w: invalid ed25519 public key", ErrPackageSignatureInvalid)
	}
	return vs.UpsertTrustedPublisher(ctx, TrustedPublisherRecord{
		Publisher:    publisher,
		PublicKeyB64: strings.TrimSpace(pubKeyB64),
		Builtin:      builtin,
		AddedBy:      addedBy,
		AddedAt:      time.Now().UTC(),
	})
}

// RevokeTrustedPublisher marks a non-builtin trusted publisher as revoked and immediately
// disables all active plugins from that publisher.
func (s *Service) RevokeTrustedPublisher(ctx context.Context, publisher string) ([]string, error) {
	cs, err := s.compat()
	if err != nil {
		return nil, err
	}
	var clientIDs map[string]string
	if plugins, listErr := s.store.ListPlugins(ctx); listErr == nil {
		clientIDs = make(map[string]string)
		for _, p := range plugins {
			if p.Publisher == publisher && p.OAuthClientID != "" {
				clientIDs[p.ID] = p.OAuthClientID
			}
		}
	}
	disabled, err := cs.RevokeTrustedPublisher(ctx, publisher)
	if err != nil {
		return nil, err
	}
	var firstErr error
	for _, id := range disabled {
		if cid := clientIDs[id]; cid != "" {
			if rvErr := s.revokePluginOAuth(ctx, id, cid, true); rvErr != nil && firstErr == nil {
				firstErr = rvErr
			}
		}
	}
	return disabled, firstErr
}

// RemoveTrustedPublisher removes a non-builtin trusted plugin publisher.
func (s *Service) RemoveTrustedPublisher(ctx context.Context, publisher string) error {
	vs, err := s.v2()
	if err != nil {
		return err
	}
	return vs.DeleteTrustedPublisher(ctx, publisher)
}

// GetTrustedPublisher fetches a trusted publisher by name.
func (s *Service) GetTrustedPublisher(ctx context.Context, publisher string) (TrustedPublisherRecord, error) {
	vs, err := s.v2()
	if err != nil {
		return TrustedPublisherRecord{}, err
	}
	return vs.GetTrustedPublisher(ctx, publisher)
}

// ListTrustedPublishers returns all trusted plugin publishers.
func (s *Service) ListTrustedPublishers(ctx context.Context) ([]TrustedPublisherRecord, error) {
	vs, err := s.v2()
	if err != nil {
		return nil, err
	}
	return vs.ListTrustedPublishers(ctx)
}

// --- Account Links & Bind Tokens ---

// UpsertAccountLink creates or updates a tenant's external account link.
func (s *Service) UpsertAccountLink(ctx context.Context, rec AccountLinkRecord) (AccountLinkRecord, error) {
	vs, err := s.v2()
	if err != nil {
		return AccountLinkRecord{}, err
	}
	if rec.TenantID <= 0 {
		return AccountLinkRecord{}, ErrInvalidTenantID
	}
	return vs.UpsertAccountLink(ctx, rec)
}

// GetAccountLink fetches an external account link by tenantID and linkID.
func (s *Service) GetAccountLink(ctx context.Context, tenantID, linkID int64) (AccountLinkRecord, error) {
	vs, err := s.v2()
	if err != nil {
		return AccountLinkRecord{}, err
	}
	if tenantID <= 0 {
		return AccountLinkRecord{}, ErrInvalidTenantID
	}
	return vs.GetAccountLink(ctx, tenantID, linkID)
}

// ListAccountLinks returns external account links matching filter for tenantID.
func (s *Service) ListAccountLinks(ctx context.Context, tenantID int64, filter AccountLinkFilter) ([]AccountLinkRecord, error) {
	vs, err := s.v2()
	if err != nil {
		return nil, err
	}
	if tenantID <= 0 {
		return nil, ErrInvalidTenantID
	}
	return vs.ListAccountLinks(ctx, tenantID, filter)
}

// UpdateAccountLink updates preferences and active selection for an account link.
func (s *Service) UpdateAccountLink(ctx context.Context, tenantID, linkID int64, preferences json.RawMessage, isActiveSelection *bool) (AccountLinkRecord, error) {
	vs, err := s.v2()
	if err != nil {
		return AccountLinkRecord{}, err
	}
	if tenantID <= 0 {
		return AccountLinkRecord{}, ErrInvalidTenantID
	}
	if len(preferences) > 0 {
		var err error
		preferences, err = normalizeConfigObject(preferences)
		if err != nil {
			return AccountLinkRecord{}, err
		}
	}
	return vs.UpdateAccountLink(ctx, tenantID, linkID, preferences, isActiveSelection)
}

// UpdateAccountLinkForPlugin updates preferences and active selection for an account link
// only when the link belongs to pluginID.
func (s *Service) UpdateAccountLinkForPlugin(ctx context.Context, tenantID int64, pluginID string, linkID int64, preferences json.RawMessage, isActiveSelection *bool) (AccountLinkRecord, error) {
	vs, err := s.v2()
	if err != nil {
		return AccountLinkRecord{}, err
	}
	if tenantID <= 0 {
		return AccountLinkRecord{}, ErrInvalidTenantID
	}
	if strings.TrimSpace(pluginID) == "" {
		return AccountLinkRecord{}, ErrAccountLinkNotFound
	}
	if len(preferences) > 0 {
		var err error
		preferences, err = normalizeConfigObject(preferences)
		if err != nil {
			return AccountLinkRecord{}, err
		}
	}
	if scoped, ok := vs.(PluginScopedLinkStore); ok {
		return scoped.UpdateAccountLinkForPlugin(ctx, tenantID, pluginID, linkID, preferences, isActiveSelection)
	}
	return vs.UpdateAccountLink(ctx, tenantID, linkID, preferences, isActiveSelection)
}

// RevokeAccountLink revokes an external account link for tenantID.
func (s *Service) RevokeAccountLink(ctx context.Context, tenantID, linkID int64) error {
	vs, err := s.v2()
	if err != nil {
		return err
	}
	if tenantID <= 0 {
		return ErrInvalidTenantID
	}
	return vs.RevokeAccountLink(ctx, tenantID, linkID)
}

// RevokeAccountLinkForPlugin revokes an external account link for tenantID only when owned by pluginID.
func (s *Service) RevokeAccountLinkForPlugin(ctx context.Context, tenantID int64, pluginID string, linkID int64) error {
	vs, err := s.v2()
	if err != nil {
		return err
	}
	if tenantID <= 0 {
		return ErrInvalidTenantID
	}
	if strings.TrimSpace(pluginID) == "" {
		return ErrAccountLinkNotFound
	}
	if scoped, ok := vs.(PluginScopedLinkStore); ok {
		return scoped.RevokeAccountLinkForPlugin(ctx, tenantID, pluginID, linkID)
	}
	return vs.RevokeAccountLink(ctx, tenantID, linkID)
}

// CreateBindToken creates a short-lived account bind token.
func (s *Service) CreateBindToken(ctx context.Context, rec BindTokenRecord) (BindTokenRecord, error) {
	vs, err := s.v2()
	if err != nil {
		return BindTokenRecord{}, err
	}
	if rec.TenantID <= 0 {
		return BindTokenRecord{}, ErrInvalidTenantID
	}
	return vs.CreateBindToken(ctx, rec)
}

// PreviewBindToken returns bind token metadata without consuming it.
func (s *Service) PreviewBindToken(ctx context.Context, tenantID int64, tokenHash string) (BindTokenRecord, error) {
	vs, err := s.v2()
	if err != nil {
		return BindTokenRecord{}, err
	}
	if tenantID <= 0 {
		return BindTokenRecord{}, ErrInvalidTenantID
	}
	tok, err := vs.GetBindToken(ctx, tenantID, tokenHash)
	if err != nil {
		return BindTokenRecord{}, err
	}
	if tok.ConsumedAt != nil || !tok.ExpiresAt.After(time.Now().UTC()) {
		return BindTokenRecord{}, ErrBindTokenInvalid
	}
	return tok, nil
}

// ConsumeBindToken consumes a bind token and links the external account.
func (s *Service) ConsumeBindToken(ctx context.Context, tenantID int64, tokenHash, externalSubject string, externalChatID *int64, preferences json.RawMessage) (AccountLinkRecord, error) {
	vs, err := s.v2()
	if err != nil {
		return AccountLinkRecord{}, err
	}
	if tenantID <= 0 {
		return AccountLinkRecord{}, ErrInvalidTenantID
	}
	if strings.TrimSpace(externalSubject) == "" {
		return AccountLinkRecord{}, errors.New("plugin: external_subject is required")
	}
	return vs.ConsumeBindToken(ctx, tenantID, tokenHash, externalSubject, externalChatID, preferences)
}

// CancelBindToken cancels an unconsumed bind token.
func (s *Service) CancelBindToken(ctx context.Context, tenantID int64, tokenHash string) error {
	vs, err := s.v2()
	if err != nil {
		return err
	}
	if tenantID <= 0 {
		return ErrInvalidTenantID
	}
	return vs.CancelBindToken(ctx, tenantID, tokenHash)
}

// CancelBindTokenForPlugin cancels an unconsumed bind token only when owned by pluginID.
func (s *Service) CancelBindTokenForPlugin(ctx context.Context, tenantID int64, pluginID, tokenHash string) error {
	vs, err := s.v2()
	if err != nil {
		return err
	}
	if tenantID <= 0 {
		return ErrInvalidTenantID
	}
	if strings.TrimSpace(pluginID) == "" {
		return ErrBindTokenInvalid
	}
	if scoped, ok := vs.(PluginScopedLinkStore); ok {
		return scoped.CancelBindTokenForPlugin(ctx, tenantID, pluginID, tokenHash)
	}
	return vs.CancelBindToken(ctx, tenantID, tokenHash)
}

// --- Plugin KV ---

// KVGet fetches a plugin KV value by pluginID and key.
func (s *Service) KVGet(ctx context.Context, pluginID, key string) (KVRecord, error) {
	vs, err := s.v2()
	if err != nil {
		return KVRecord{}, err
	}
	return vs.KVGet(ctx, pluginID, key)
}

// KVPut stores a plugin KV value with an optional TTL in seconds.
func (s *Service) KVPut(ctx context.Context, pluginID, key string, value []byte, ttlSeconds int64) error {
	vs, err := s.v2()
	if err != nil {
		return err
	}
	var expiresAt *time.Time
	if ttlSeconds > 0 {
		t := time.Now().UTC().Add(time.Duration(ttlSeconds) * time.Second)
		expiresAt = &t
	}
	return vs.KVPut(ctx, pluginID, key, value, expiresAt)
}

// KVDelete deletes a plugin KV entry.
func (s *Service) KVDelete(ctx context.Context, pluginID, key string) error {
	vs, err := s.v2()
	if err != nil {
		return err
	}
	return vs.KVDelete(ctx, pluginID, key)
}

// KVList lists plugin KV entries matching prefix up to limit.
func (s *Service) KVList(ctx context.Context, pluginID, prefix string, limit int) ([]KVRecord, error) {
	vs, err := s.v2()
	if err != nil {
		return nil, err
	}
	return vs.KVList(ctx, pluginID, prefix, limit)
}

// --- Approval Challenges ---

// CreateApprovalChallenge creates a new approval challenge for a plugin action.
func (s *Service) CreateApprovalChallenge(ctx context.Context, rec ApprovalChallengeRecord) (ApprovalChallengeRecord, error) {
	vs, err := s.v2()
	if err != nil {
		return ApprovalChallengeRecord{}, err
	}
	return vs.CreateApprovalChallenge(ctx, rec)
}

// RespondApprovalChallenge records an approval or denial decision for a challenge.
func (s *Service) RespondApprovalChallenge(ctx context.Context, pluginID, externalSubject, challengeID, tokenHash, decision string) (ApprovalChallengeRecord, error) {
	vs, err := s.v2()
	if err != nil {
		return ApprovalChallengeRecord{}, err
	}
	if decision != "approved" && decision != "denied" {
		return ApprovalChallengeRecord{}, ErrInvalidApprovalDecision
	}
	return vs.RespondApprovalChallenge(ctx, pluginID, externalSubject, challengeID, tokenHash, decision)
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

func intersectStringSlice(allowed, requested []string) []string {
	if len(requested) == 0 {
		return []string{}
	}
	set := make(map[string]struct{}, len(allowed))
	for _, item := range allowed {
		set[item] = struct{}{}
	}
	seen := make(map[string]struct{}, len(requested))
	var out []string
	for _, item := range requested {
		if _, ok := set[item]; ok {
			if _, dup := seen[item]; !dup {
				seen[item] = struct{}{}
				out = append(out, item)
			}
		}
	}
	return out
}

func containsString(items []string, target string) bool {
	for _, item := range items {
		if item == target {
			return true
		}
	}
	return false
}

func filterValidHostPatterns(requested []string) []string {
	if len(requested) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(requested))
	out := make([]string, 0, len(requested))
	for _, item := range requested {
		p := strings.ToLower(strings.TrimSpace(item))
		if !IsValidAllowedHostPattern(p) {
			continue
		}
		if _, dup := seen[p]; !dup {
			seen[p] = struct{}{}
			out = append(out, p)
		}
	}
	return out
}
