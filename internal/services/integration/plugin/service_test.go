package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

type preservedPluginConfig struct {
	configEncrypted string
	domainScope     string
	domainIDs       []int64
}

// memoryStore is a thread-safe in-memory Store + V2Store for unit tests.
type memoryStore struct {
	mu                sync.RWMutex
	plugins           map[string]PluginRecord
	platformConfigs   map[string]string
	configsEncrypted  map[string]string
	preservedConfigs  map[string]preservedPluginConfig
	packages          map[string][]PackageRecord
	trustedPublishers map[string]TrustedPublisherRecord
	accountLinks      map[int64]AccountLinkRecord
	bindTokens        map[string]BindTokenRecord
	kv                map[string]KVRecord
	challenges        map[string]ApprovalChallengeRecord
	safeModes         map[string]HookStageSafeModeRecord
	hookSyncEnabled   map[string]bool
	domainScopes      map[string][]int64
	capabilities      map[string]map[string]CapabilityProviderRecord
	notifications     []string
	nextID            int64
}

func newMemoryStore() *memoryStore {
	return &memoryStore{
		plugins:           make(map[string]PluginRecord),
		platformConfigs:   make(map[string]string),
		configsEncrypted:  make(map[string]string),
		preservedConfigs:  make(map[string]preservedPluginConfig),
		packages:          make(map[string][]PackageRecord),
		trustedPublishers: make(map[string]TrustedPublisherRecord),
		accountLinks:      make(map[int64]AccountLinkRecord),
		bindTokens:        make(map[string]BindTokenRecord),
		kv:                make(map[string]KVRecord),
		challenges:        make(map[string]ApprovalChallengeRecord),
		safeModes:         make(map[string]HookStageSafeModeRecord),
		hookSyncEnabled:   make(map[string]bool),
		domainScopes:      make(map[string][]int64),
		capabilities:      make(map[string]map[string]CapabilityProviderRecord),
		nextID:            1,
	}
}

func (m *memoryStore) UpsertPlugin(_ context.Context, rec PluginRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.plugins[rec.ID] = rec
	return nil
}

func (m *memoryStore) GetPlugin(_ context.Context, pluginID string) (PluginRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	p, ok := m.plugins[pluginID]
	if !ok {
		return PluginRecord{}, ErrPluginNotFound
	}
	return p, nil
}

func (m *memoryStore) ListPlugins(_ context.Context) ([]PluginRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]PluginRecord, 0, len(m.plugins))
	for _, p := range m.plugins {
		out = append(out, p)
	}
	return out, nil
}

func (m *memoryStore) ApprovePlugin(_ context.Context, pluginID string, approved, enabled bool) (PluginRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.plugins[pluginID]
	if !ok {
		return PluginRecord{}, ErrPluginNotFound
	}
	p.ApprovedByOperator = approved
	p.Enabled = enabled
	m.plugins[pluginID] = p
	return p, nil
}

func (m *memoryStore) DeletePlugin(ctx context.Context, pluginID string) error {
	return m.DeletePluginWithOptions(ctx, pluginID, UninstallOptions{PurgeData: false})
}

func (m *memoryStore) DeletePluginWithOptions(_ context.Context, pluginID string, opts UninstallOptions) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.plugins[pluginID]
	if !ok {
		return ErrPluginNotFound
	}
	if !opts.PurgeData {
		scope := p.DomainScope
		if scope == "" {
			scope = "all"
		}
		var ids []int64
		if len(m.domainScopes[pluginID]) > 0 {
			ids = append([]int64(nil), m.domainScopes[pluginID]...)
		}
		m.preservedConfigs[pluginID] = preservedPluginConfig{
			configEncrypted: m.configsEncrypted[pluginID],
			domainScope:     scope,
			domainIDs:       ids,
		}
	} else {
		delete(m.preservedConfigs, pluginID)
		prefix := pluginID + "\x00"
		for k := range m.kv {
			if strings.HasPrefix(k, prefix) {
				delete(m.kv, k)
			}
		}
	}
	delete(m.plugins, pluginID)
	delete(m.platformConfigs, pluginID)
	delete(m.configsEncrypted, pluginID)
	delete(m.domainScopes, pluginID)
	return nil
}

func (m *memoryStore) GetPlatformConfig(_ context.Context, pluginID string) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if _, ok := m.plugins[pluginID]; !ok {
		return "", ErrPluginNotFound
	}
	return m.platformConfigs[pluginID], nil
}

func (m *memoryStore) SetPlatformConfig(_ context.Context, pluginID, encrypted string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.plugins[pluginID]; !ok {
		return ErrPluginNotFound
	}
	m.platformConfigs[pluginID] = encrypted
	return nil
}

type fakeBinder struct {
	mu      sync.Mutex
	counter int
	calls   []string
}

func (b *fakeBinder) BindClient(_ context.Context, tenantID int64, pluginID string, _ []string) (string, string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.counter++
	clientID := fmt.Sprintf("oauth_%s_t%d_%d", pluginID, tenantID, b.counter)
	b.calls = append(b.calls, clientID)
	return clientID, "secret_" + clientID, nil
}

func validManifestJSON() []byte {
	return []byte(`{"schema_version": 4, "compatibility": {"core_sdk": "^2.0.0"}, 
		"id": "telegram-bot",
		"version": "2.1.0",
		"publisher": "urmail-official",
		"scopes": ["ops:read", "alerts:read"],
		"delegated_scopes": ["mail:read", "mail:send"],
		"events": ["message.received.v1"],
		"hooks": [],
		"config_schema": {
			"type": "object",
			"properties": {
				"bot_token": {"type": "string", "format": "password"}
			}
		}
	}`)
}

func TestManifestParseValid(t *testing.T) {
	m, err := ParseManifest(validManifestJSON())
	if err != nil {
		t.Fatalf("ParseManifest unexpected error: %v", err)
	}
	if m.ID != "telegram-bot" || m.Version != "2.1.0" {
		t.Fatalf("unexpected manifest identity: %+v", m)
	}
	if len(m.Hooks) != 0 {
		t.Fatalf("expected empty hooks")
	}
}

func TestManifestRejectsInvalidFields(t *testing.T) {
	cases := map[string]string{
		"uppercase id":       `{"schema_version": 4, "compatibility": {"core_sdk": "^2.0.0"}, "id":"TelegramBot","version":"1.0.0","scopes":[],"events":[],"config_schema":{}}`,
		"short id":           `{"schema_version": 4, "compatibility": {"core_sdk": "^2.0.0"}, "id":"a","version":"1.0.0","scopes":[],"events":[],"config_schema":{}}`,
		"bad version":        `{"schema_version": 4, "compatibility": {"core_sdk": "^2.0.0"}, "id":"valid-id","version":"1.0 0","scopes":[],"events":[],"config_schema":{}}`,
		"removed ui_slots":   `{"schema_version": 4, "compatibility": {"core_sdk": "^2.0.0"}, "id":"valid-id","version":"1.0.0","scopes":[],"events":[],"ui_slots":[{"slot":"nav_menu","label_key":"k","iframe_url":"/x"}],"config_schema":{}}`,
		"array configSchema": `{"schema_version": 4, "compatibility": {"core_sdk": "^2.0.0"}, "id":"valid-id","version":"1.0.0","scopes":[],"events":[],"config_schema":[]}`,
		"null configSchema":  `{"schema_version": 4, "compatibility": {"core_sdk": "^2.0.0"}, "id":"valid-id","version":"1.0.0","scopes":[],"events":[],"config_schema":null}`,
		"unknown field":      `{"schema_version": 4, "compatibility": {"core_sdk": "^2.0.0"}, "id":"valid-id","version":"1.0.0","scopes":[],"events":[],"config_schema":{},"extra":1}`,
	}

	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseManifest([]byte(raw)); !errors.Is(err, ErrInvalidManifest) {
				t.Fatalf("%s: expected ErrInvalidManifest, got %v", name, err)
			}
		})
	}
}

func repeatChar(ch byte, n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = ch
	}
	return string(b)
}

func TestPlatformConfigStorage(t *testing.T) {
	store := newMemoryStore()
	svc, err := NewService(store, &fakeBinder{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	if _, err := svc.GetPlatformConfig(context.Background(), "telegram-bot"); !errors.Is(err, ErrPluginNotFound) {
		t.Fatalf("expected ErrPluginNotFound, got %v", err)
	}
	if err := svc.SavePlatformConfig(context.Background(), "telegram-bot", "enc-1"); !errors.Is(err, ErrPluginNotFound) {
		t.Fatalf("expected ErrPluginNotFound on save, got %v", err)
	}

	m, err := ParseManifest(validManifestJSON())
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	if _, err := svc.InstallPlugin(context.Background(), m, "sha256:"+repeatChar('c', 64)); err != nil {
		t.Fatalf("InstallPlugin: %v", err)
	}
	if err := svc.SavePlatformConfig(context.Background(), "telegram-bot", "enc-payload"); err != nil {
		t.Fatalf("SavePlatformConfig: %v", err)
	}
	got, err := svc.GetPlatformConfig(context.Background(), "telegram-bot")
	if err != nil {
		t.Fatalf("GetPlatformConfig: %v", err)
	}
	if got != "enc-payload" {
		t.Fatalf("GetPlatformConfig = %q, want enc-payload", got)
	}
}

// --- V2Store implementation on memoryStore ---

func (m *memoryStore) SavePackage(_ context.Context, pkg PackageRecord) (PackageRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	pkg.ID = m.nextID
	m.nextID++
	list := m.packages[pkg.PluginID]
	replaced := false
	for i := range list {
		if list[i].Version == pkg.Version {
			list[i] = pkg
			replaced = true
			break
		}
	}
	if !replaced {
		list = append([]PackageRecord{pkg}, list...)
	}
	m.packages[pkg.PluginID] = list

	existing, ok := m.plugins[pkg.PluginID]
	if !ok {
		existing = PluginRecord{
			ID:          pkg.PluginID,
			InstalledAt: pkg.InstalledAt,
			Status:      "stopped",
			AutoUpdate:  pkg.Publisher == OfficialPublisher,
		}
		if preserved, hasPreserved := m.preservedConfigs[pkg.PluginID]; hasPreserved {
			m.configsEncrypted[pkg.PluginID] = preserved.configEncrypted
			existing.DomainScope = preserved.domainScope
			if preserved.domainScope == "selected" && len(preserved.domainIDs) > 0 {
				m.domainScopes[pkg.PluginID] = append([]int64(nil), preserved.domainIDs...)
			}
			delete(m.preservedConfigs, pkg.PluginID)
		}
	}
	existing.Version = pkg.Version
	installSource := strings.TrimSpace(pkg.InstallSource)
	if installSource == "" {
		installSource = "unknown"
	}
	existing.InstallSource = installSource
	if !pkg.StagedOnly {
		existing.ActiveVersion = pkg.Version
		existing.ImageDigest = pkg.Digest
		existing.Manifest = pkg.Manifest
		existing.Publisher = pkg.Publisher
	}
	existing.UpdatedAt = pkg.InstalledAt
	m.plugins[pkg.PluginID] = existing
	m.notifications = append(m.notifications, pkg.PluginID)
	return pkg, nil
}

func (m *memoryStore) ListPackages(_ context.Context, pluginID string) ([]PackageRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	src := m.packages[pluginID]
	out := make([]PackageRecord, len(src))
	copy(out, src)
	return out, nil
}

func (m *memoryStore) GetPackage(_ context.Context, pluginID, version string) (PackageRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, p := range m.packages[pluginID] {
		if p.Version == version {
			return p, nil
		}
	}
	return PackageRecord{}, ErrPackageNotFound
}

func (m *memoryStore) GetPluginV2(_ context.Context, pluginID string) (PluginRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	p, ok := m.plugins[pluginID]
	if !ok {
		return PluginRecord{}, ErrPluginNotFound
	}
	return p, nil
}

func (m *memoryStore) RollbackPlugin(_ context.Context, pluginID, targetVersion string) (PluginRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.plugins[pluginID]
	if !ok {
		return PluginRecord{}, ErrPluginNotFound
	}
	var target *PackageRecord
	for i := range m.packages[pluginID] {
		if m.packages[pluginID][i].Version == targetVersion {
			target = &m.packages[pluginID][i]
			break
		}
	}
	if target == nil {
		return PluginRecord{}, ErrPackageNotFound
	}
	p.Version = target.Version
	p.ActiveVersion = target.Version
	p.ImageDigest = target.Digest
	p.Publisher = target.Publisher
	p.Manifest = target.Manifest
	p.UpdatedAt = time.Now().UTC()
	m.plugins[pluginID] = p
	m.notifications = append(m.notifications, pluginID)
	return p, nil
}

func (m *memoryStore) SetPluginEnabledV2(ctx context.Context, pluginID string, enabled bool, approvedScopes, approvedHosts []string, oauthClientID string) (PluginRecord, error) {
	return m.SetPluginEnabledWithApprovals(ctx, pluginID, enabled, approvedScopes, approvedHosts, nil, nil, nil, oauthClientID)
}

func (m *memoryStore) SetPluginEnabledWithApprovals(_ context.Context, pluginID string, enabled bool, approvedScopes, approvedHosts, approvedHostCaps []string, approvedHooks []HookManifest, approvedBackendHooks []BackendHookManifest, oauthClientID string) (PluginRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.plugins[pluginID]
	if !ok {
		return PluginRecord{}, ErrPluginNotFound
	}
	if enabled {
		p.ApprovedByOperator = true
		p.Enabled = true
		p.ApprovedScopes = approvedScopes
		p.ApprovedHosts = approvedHosts
		if approvedHostCaps != nil {
			p.ApprovedHostCapabilities = append([]string(nil), approvedHostCaps...)
		} else {
			p.ApprovedHostCapabilities = p.Manifest.HostCapabilities
		}
		if approvedHooks != nil {
			p.ApprovedHooks = append([]HookManifest(nil), approvedHooks...)
		} else {
			p.ApprovedHooks = append([]HookManifest(nil), p.Manifest.Hooks...)
		}
		if approvedBackendHooks != nil {
			p.ApprovedBackendHooks = append([]BackendHookManifest(nil), approvedBackendHooks...)
		} else {
			p.ApprovedBackendHooks = append([]BackendHookManifest(nil), p.Manifest.BackendHooks...)
		}
		p.HookApprovalRecorded = true
		if oauthClientID != "" {
			p.OAuthClientID = oauthClientID
		}
		p.Status = StatusRunning
		p.LastError = ""
		p.IncompatibleReason = nil
		p.WasEnabledBeforeIncompat = false
	} else {
		p.Enabled = false
		p.Status = StatusStopped
		p.WasEnabledBeforeIncompat = false
	}
	m.hookSyncEnabled[pluginID] = enabled
	m.syncCapabilitiesLocked(pluginID, p.Manifest.Provides, enabled)
	p.UpdatedAt = time.Now().UTC()
	m.plugins[pluginID] = p
	m.notifications = append(m.notifications, pluginID)
	return p, nil
}

func (m *memoryStore) GetConfigEncryptedV2(_ context.Context, pluginID string) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if _, ok := m.plugins[pluginID]; !ok {
		return "", ErrPluginNotFound
	}
	return m.configsEncrypted[pluginID], nil
}

func (m *memoryStore) SetConfigEncryptedV2(_ context.Context, pluginID, encrypted string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.plugins[pluginID]; !ok {
		return ErrPluginNotFound
	}
	m.configsEncrypted[pluginID] = encrypted
	m.notifications = append(m.notifications, pluginID)
	return nil
}

func (m *memoryStore) UpsertTrustedPublisher(_ context.Context, rec TrustedPublisherRecord) (TrustedPublisherRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if existing, ok := m.trustedPublishers[rec.Publisher]; ok {
		rec.Builtin = existing.Builtin
		if rec.AddedBy == nil {
			rec.AddedBy = existing.AddedBy
		}
	}
	rec.RevokedAt = nil
	m.trustedPublishers[rec.Publisher] = rec
	return rec, nil
}

func (m *memoryStore) GetTrustedPublisher(_ context.Context, publisher string) (TrustedPublisherRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rec, ok := m.trustedPublishers[publisher]
	if !ok {
		return TrustedPublisherRecord{}, ErrUntrustedPublisher
	}
	return rec, nil
}

func (m *memoryStore) ListTrustedPublishers(_ context.Context) ([]TrustedPublisherRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]TrustedPublisherRecord, 0, len(m.trustedPublishers))
	for _, rec := range m.trustedPublishers {
		out = append(out, rec)
	}
	return out, nil
}

func (m *memoryStore) DeleteTrustedPublisher(_ context.Context, publisher string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.trustedPublishers[publisher]
	if !ok {
		return ErrUntrustedPublisher
	}
	if rec.Builtin {
		return ErrBuiltinPublisherImmutable
	}
	delete(m.trustedPublishers, publisher)
	return nil
}

func (m *memoryStore) UpsertAccountLink(_ context.Context, rec AccountLinkRecord) (AccountLinkRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, existing := range m.accountLinks {
		if existing.RevokedAt == nil && existing.TenantID == rec.TenantID && existing.PluginID == rec.PluginID && existing.MailboxID == rec.MailboxID && existing.ExternalSubject == rec.ExternalSubject {
			rec.ID = id
			rec.CreatedAt = existing.CreatedAt
			m.accountLinks[id] = rec
			return rec, nil
		}
	}
	rec.ID = m.nextID
	m.nextID++
	rec.CreatedAt = time.Now().UTC()
	m.accountLinks[rec.ID] = rec
	return rec, nil
}

func (m *memoryStore) GetAccountLink(_ context.Context, tenantID, linkID int64) (AccountLinkRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rec, ok := m.accountLinks[linkID]
	if !ok || rec.TenantID != tenantID || rec.RevokedAt != nil {
		return AccountLinkRecord{}, ErrAccountLinkNotFound
	}
	return rec, nil
}

func (m *memoryStore) ListAccountLinks(_ context.Context, tenantID int64, filter AccountLinkFilter) ([]AccountLinkRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []AccountLinkRecord
	for _, rec := range m.accountLinks {
		if rec.TenantID != tenantID || rec.RevokedAt != nil {
			continue
		}
		if filter.PluginID != "" && rec.PluginID != filter.PluginID {
			continue
		}
		if filter.MailboxID != 0 && rec.MailboxID != filter.MailboxID {
			continue
		}
		if filter.ExternalSubject != "" && rec.ExternalSubject != filter.ExternalSubject {
			continue
		}
		out = append(out, rec)
	}
	return out, nil
}

func (m *memoryStore) UpdateAccountLink(ctx context.Context, tenantID, linkID int64, preferences json.RawMessage, isActiveSelection *bool) (AccountLinkRecord, error) {
	return m.updateAccountLinkScoped(ctx, tenantID, "", linkID, preferences, isActiveSelection)
}

func (m *memoryStore) UpdateAccountLinkForPlugin(ctx context.Context, tenantID int64, pluginID string, linkID int64, preferences json.RawMessage, isActiveSelection *bool) (AccountLinkRecord, error) {
	if pluginID == "" {
		return AccountLinkRecord{}, ErrAccountLinkNotFound
	}
	return m.updateAccountLinkScoped(ctx, tenantID, pluginID, linkID, preferences, isActiveSelection)
}

func (m *memoryStore) updateAccountLinkScoped(_ context.Context, tenantID int64, pluginID string, linkID int64, preferences json.RawMessage, isActiveSelection *bool) (AccountLinkRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.accountLinks[linkID]
	if !ok || rec.TenantID != tenantID || rec.RevokedAt != nil || (pluginID != "" && rec.PluginID != pluginID) {
		return AccountLinkRecord{}, ErrAccountLinkNotFound
	}
	if len(preferences) > 0 {
		rec.Preferences = preferences
	}
	if isActiveSelection != nil {
		rec.IsActiveSelection = *isActiveSelection
	}
	m.accountLinks[linkID] = rec
	return rec, nil
}

func (m *memoryStore) RevokeAccountLink(ctx context.Context, tenantID, linkID int64) error {
	return m.revokeAccountLinkScoped(ctx, tenantID, "", linkID)
}

func (m *memoryStore) RevokeAccountLinkForPlugin(ctx context.Context, tenantID int64, pluginID string, linkID int64) error {
	if pluginID == "" {
		return ErrAccountLinkNotFound
	}
	return m.revokeAccountLinkScoped(ctx, tenantID, pluginID, linkID)
}

func (m *memoryStore) revokeAccountLinkScoped(_ context.Context, tenantID int64, pluginID string, linkID int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.accountLinks[linkID]
	if !ok || rec.TenantID != tenantID || rec.RevokedAt != nil || (pluginID != "" && rec.PluginID != pluginID) {
		return ErrAccountLinkNotFound
	}
	now := time.Now().UTC()
	rec.RevokedAt = &now
	wasActive := rec.IsActiveSelection
	m.accountLinks[linkID] = rec
	if wasActive {
		var bestID int64
		for id, candidate := range m.accountLinks {
			if candidate.TenantID == tenantID && candidate.PluginID == rec.PluginID &&
				candidate.ExternalSubject == rec.ExternalSubject && candidate.RevokedAt == nil {
				if bestID == 0 || id < bestID {
					bestID = id
				}
			}
		}
		if bestID > 0 {
			promoted := m.accountLinks[bestID]
			promoted.IsActiveSelection = true
			m.accountLinks[bestID] = promoted
		}
	}
	return nil
}

func (m *memoryStore) CreateBindToken(_ context.Context, rec BindTokenRecord) (BindTokenRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec.CreatedAt = time.Now().UTC()
	m.bindTokens[rec.TokenHash] = rec
	return rec, nil
}

func (m *memoryStore) GetBindToken(_ context.Context, tenantID int64, tokenHash string) (BindTokenRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	tok, ok := m.bindTokens[tokenHash]
	if !ok || tok.TenantID != tenantID {
		return BindTokenRecord{}, ErrBindTokenInvalid
	}
	return tok, nil
}

func (m *memoryStore) ConsumeBindToken(_ context.Context, tenantID int64, tokenHash, externalSubject string, externalChatID *int64, preferences json.RawMessage) (AccountLinkRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	tok, ok := m.bindTokens[tokenHash]
	if !ok || tok.TenantID != tenantID || tok.ConsumedAt != nil || !tok.ExpiresAt.After(time.Now().UTC()) {
		return AccountLinkRecord{}, ErrBindTokenInvalid
	}
	now := time.Now().UTC()
	tok.ConsumedAt = &now
	m.bindTokens[tokenHash] = tok

	hasDefault := false
	for _, existing := range m.accountLinks {
		if existing.TenantID == tok.TenantID && existing.PluginID == tok.PluginID &&
			existing.ExternalSubject == externalSubject && existing.IsActiveSelection && existing.RevokedAt == nil {
			hasDefault = true
			break
		}
	}

	link := AccountLinkRecord{
		ID:                m.nextID,
		TenantID:          tok.TenantID,
		PluginID:          tok.PluginID,
		MailboxID:         tok.MailboxID,
		UserID:            tok.UserID,
		ExternalSubject:   externalSubject,
		ExternalChatID:    externalChatID,
		DelegatedScopes:   tok.DelegatedScopes,
		IsActiveSelection: !hasDefault,
		Preferences:       preferences,
		CreatedAt:         now,
	}
	m.nextID++
	m.accountLinks[link.ID] = link
	return link, nil
}

func (m *memoryStore) CancelBindToken(ctx context.Context, tenantID int64, tokenHash string) error {
	return m.cancelBindTokenScoped(ctx, tenantID, "", tokenHash)
}

func (m *memoryStore) CancelBindTokenForPlugin(ctx context.Context, tenantID int64, pluginID, tokenHash string) error {
	if pluginID == "" {
		return ErrBindTokenInvalid
	}
	return m.cancelBindTokenScoped(ctx, tenantID, pluginID, tokenHash)
}

func (m *memoryStore) cancelBindTokenScoped(_ context.Context, tenantID int64, pluginID, tokenHash string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	tok, ok := m.bindTokens[tokenHash]
	if !ok || tok.TenantID != tenantID || tok.ConsumedAt != nil || (pluginID != "" && tok.PluginID != pluginID) {
		return ErrBindTokenInvalid
	}
	delete(m.bindTokens, tokenHash)
	return nil
}

func kvCompositeKey(pluginID, key string) string {
	return pluginID + "\x00" + key
}

func (m *memoryStore) KVGet(_ context.Context, pluginID, key string) (KVRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rec, ok := m.kv[kvCompositeKey(pluginID, key)]
	if !ok {
		return KVRecord{}, ErrKVNotFound
	}
	if rec.ExpiresAt != nil && !rec.ExpiresAt.After(time.Now().UTC()) {
		return KVRecord{}, ErrKVNotFound
	}
	return rec, nil
}

func (m *memoryStore) KVPut(_ context.Context, pluginID, key string, value []byte, expiresAt *time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.kv[kvCompositeKey(pluginID, key)] = KVRecord{
		PluginID:  pluginID,
		Key:       key,
		Value:     value,
		ExpiresAt: expiresAt,
		UpdatedAt: time.Now().UTC(),
	}
	return nil
}

func (m *memoryStore) KVDelete(_ context.Context, pluginID, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.kv, kvCompositeKey(pluginID, key))
	return nil
}

func (m *memoryStore) KVList(_ context.Context, pluginID, prefix string, limit int) ([]KVRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	now := time.Now().UTC()
	var out []KVRecord
	for _, rec := range m.kv {
		if rec.PluginID != pluginID {
			continue
		}
		if prefix != "" && !strings.HasPrefix(rec.Key, prefix) {
			continue
		}
		if rec.ExpiresAt != nil && !rec.ExpiresAt.After(now) {
			continue
		}
		out = append(out, rec)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (m *memoryStore) CreateApprovalChallenge(_ context.Context, rec ApprovalChallengeRecord) (ApprovalChallengeRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec.Status = "pending"
	rec.CreatedAt = time.Now().UTC()
	m.challenges[rec.ID] = rec
	return rec, nil
}

func (m *memoryStore) RespondApprovalChallenge(_ context.Context, pluginID, externalSubject, challengeID, tokenHash, decision string) (ApprovalChallengeRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.challenges[challengeID]
	if !ok || rec.TokenHash != tokenHash || rec.Status != "pending" || !rec.ExpiresAt.After(time.Now().UTC()) {
		return ApprovalChallengeRecord{}, ErrApprovalChallengeInvalid
	}
	if rec.PluginID != "" && pluginID != "" && rec.PluginID != pluginID {
		return ApprovalChallengeRecord{}, ErrApprovalChallengeInvalid
	}
	if rec.ExternalSubject != "" && externalSubject != "" && rec.ExternalSubject != externalSubject {
		return ApprovalChallengeRecord{}, ErrApprovalChallengeInvalid
	}
	now := time.Now().UTC()
	rec.Status = decision
	rec.RespondedAt = &now
	m.challenges[challengeID] = rec
	return rec, nil
}

// --- V2 Unit Tests ---

func TestV2PackageInstallRollbackEnableDisable(t *testing.T) {
	ctx := context.Background()
	store := newMemoryStore()
	svc, err := NewService(store, &fakeBinder{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	pubB64, privKey, err := GeneratePublisherKeypair()
	if err != nil {
		t.Fatalf("GeneratePublisherKeypair: %v", err)
	}
	if _, err := svc.AddTrustedPublisher(ctx, "partner-pub", pubB64, false); err != nil {
		t.Fatalf("AddTrustedPublisher: %v", err)
	}

	buildPkg := func(version string, sign bool) []byte {
		mRaw := []byte(fmt.Sprintf(`{"schema_version": 4, "compatibility": {"core_sdk": "^2.0.0"}, 
			"id": "demo-wasm",
			"name": "Demo",
			"version": %q,
			"publisher": "partner-pub",
			"scopes": ["ops:read", "alerts:read"],
			"delegated_scopes": ["mail:read"],
			"allowed_hosts": ["api.example.com"],
			"events": ["message.received.v1"],
			"config_schema": {
				"type": "object",
				"properties": {
					"api_key": {"type": "string", "format": "password"},
					"mode": {"type": "string"}
				}
			}
		}`, version))
		var key = privKey
		if !sign {
			key = nil
		}
		b, _, _, err := PackArchive(PackageArchive{
			ManifestRaw: mRaw,
			WasmBytes:   []byte("\x00asm\x01\x00\x00\x00"),
		}, key)
		if err != nil {
			t.Fatalf("PackArchive %s: %v", version, err)
		}
		return b
	}

	// Unsigned rejected unless allowUnsigned=true.
	if _, err := svc.InstallPackage(ctx, buildPkg("1.0.0", false), false); !errors.Is(err, ErrPackageUnsigned) {
		t.Fatalf("expected ErrPackageUnsigned, got %v", err)
	}

	// Signed v1.0.0 succeeds.
	pkg1, err := svc.InstallPackage(ctx, buildPkg("1.0.0", true), false)
	if err != nil {
		t.Fatalf("InstallPackage v1.0.0: %v", err)
	}
	if pkg1.Version != "1.0.0" {
		t.Fatalf("expected version 1.0.0, got %s", pkg1.Version)
	}

	// Signed v1.1.0 upgrades active version.
	if _, err := svc.InstallPackage(ctx, buildPkg("1.1.0", true), false); err != nil {
		t.Fatalf("InstallPackage v1.1.0: %v", err)
	}
	pkgs, err := svc.ListPackages(ctx, "demo-wasm")
	if err != nil || len(pkgs) != 2 {
		t.Fatalf("expected 2 package versions, got %d (err=%v)", len(pkgs), err)
	}

	// EnablePlugin intersects scopes/hosts and mints OAuth client.
	enabledRec, err := svc.EnablePlugin(ctx, "demo-wasm", []string{"ops:read", "evil:scope"}, []string{"api.example.com", "evil.local"})
	if err != nil {
		t.Fatalf("EnablePlugin: %v", err)
	}
	if !enabledRec.Enabled || enabledRec.OAuthClientID == "" {
		t.Fatalf("expected enabled with oauth_client_id, got %+v", enabledRec)
	}
	if len(enabledRec.ApprovedScopes) != 1 || enabledRec.ApprovedScopes[0] != "ops:read" {
		t.Fatalf("unexpected approved_scopes: %v", enabledRec.ApprovedScopes)
	}
	if len(enabledRec.ApprovedHosts) != 1 || enabledRec.ApprovedHosts[0] != "api.example.com" {
		t.Fatalf("unexpected approved_hosts: %v", enabledRec.ApprovedHosts)
	}

	// Rollback to v1.0.0.
	rolled, err := svc.RollbackPlugin(ctx, "demo-wasm", "1.0.0")
	if err != nil {
		t.Fatalf("RollbackPlugin: %v", err)
	}
	if rolled.ActiveVersion != "1.0.0" {
		t.Fatalf("expected active_version 1.0.0, got %s", rolled.ActiveVersion)
	}

	// DisablePlugin.
	disabled, err := svc.DisablePlugin(ctx, "demo-wasm")
	if err != nil {
		t.Fatalf("DisablePlugin: %v", err)
	}
	if disabled.Enabled || disabled.Status != "stopped" {
		t.Fatalf("expected stopped disabled plugin, got %+v", disabled)
	}
}

func TestV2ConfigMaskingAndEncryption(t *testing.T) {
	ctx := context.Background()
	store := newMemoryStore()
	svc, err := NewService(store, &fakeBinder{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	mRaw := []byte(`{"schema_version": 4, "compatibility": {"core_sdk": "^2.0.0"}, 
		"id": "cfg-plugin",
		"version": "1.0.0",
		"scopes": [],
		"events": [],
		"config_schema": {
			"type": "object",
			"properties": {
				"api_key": {"type": "string", "format": "password"},
				"mode": {"type": "string"}
			}
		}
	}`)
	archive, _, _, err := PackArchive(PackageArchive{
		ManifestRaw: mRaw,
		WasmBytes:   []byte("\x00asm\x01\x00\x00\x00"),
	}, nil)
	if err != nil {
		t.Fatalf("PackArchive: %v", err)
	}
	if _, err := svc.InstallPackage(ctx, archive, true); err != nil {
		t.Fatalf("InstallPackage: %v", err)
	}

	pepper := "test-pepper-123"
	masked1, configured1, err := svc.UpdatePluginConfig(ctx, "cfg-plugin", pepper, json.RawMessage(`{"api_key":"secret-xyz","mode":"webhook"}`))
	if err != nil {
		t.Fatalf("UpdatePluginConfig 1: %v", err)
	}
	if !configured1["api_key"] {
		t.Fatalf("expected api_key configured=true")
	}
	if !strings.Contains(string(masked1), MaskedPasswordValue) {
		t.Fatalf("expected masked password in %s", masked1)
	}

	// Second update sends masked placeholder; secret must be preserved!
	if _, _, err := svc.UpdatePluginConfig(ctx, "cfg-plugin", pepper, json.RawMessage(`{"api_key":"********","mode":"polling"}`)); err != nil {
		t.Fatalf("UpdatePluginConfig 2: %v", err)
	}
	plain, err := svc.GetPluginConfigDecrypted(ctx, "cfg-plugin", pepper)
	if err != nil {
		t.Fatalf("GetPluginConfigDecrypted: %v", err)
	}
	var got map[string]any
	_ = json.Unmarshal(plain, &got)
	if got["api_key"] != "secret-xyz" || got["mode"] != "polling" {
		t.Fatalf("unexpected decrypted config: %v", got)
	}
}

func TestUpdatePluginConfigLegacyCiphertextFallback(t *testing.T) {
	ctx := context.Background()
	store := newMemoryStore()
	svc, err := NewService(store, &fakeBinder{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	mRaw := []byte(`{"schema_version": 4, "compatibility": {"core_sdk": "^2.0.0"}, 
		"id": "legacy-cfg-plugin",
		"version": "1.0.0",
		"scopes": [],
		"events": [],
		"config_schema": {
			"type": "object",
			"properties": {
				"api_key": {"type": "string", "format": "password"},
				"mode": {"type": "string"}
			}
		}
	}`)
	archive, _, _, err := PackArchive(PackageArchive{
		ManifestRaw: mRaw,
		WasmBytes:   []byte("\x00asm\x01\x00\x00\x00"),
	}, nil)
	if err != nil {
		t.Fatalf("PackArchive: %v", err)
	}
	if _, err := svc.InstallPackage(ctx, archive, true); err != nil {
		t.Fatalf("InstallPackage: %v", err)
	}

	// Simulate legacy ciphertext encrypted with an old pepper or corrupted envelope.
	if err := store.SetConfigEncryptedV2(ctx, "legacy-cfg-plugin", "v1:legacy-unreadable-ciphertext"); err != nil {
		t.Fatalf("SetConfigEncryptedV2: %v", err)
	}

	pepper := "new-pepper-456"
	masked, configured, err := svc.UpdatePluginConfig(ctx, "legacy-cfg-plugin", pepper, json.RawMessage(`{"api_key":"fresh-secret","mode":"webhook"}`))
	if err != nil {
		t.Fatalf("UpdatePluginConfig on legacy ciphertext failed: %v", err)
	}
	if !configured["api_key"] {
		t.Fatalf("expected api_key configured=true")
	}
	if !strings.Contains(string(masked), MaskedPasswordValue) {
		t.Fatalf("expected masked password in %s", masked)
	}
	plain, err := svc.GetPluginConfigDecrypted(ctx, "legacy-cfg-plugin", pepper)
	if err != nil {
		t.Fatalf("GetPluginConfigDecrypted after re-seal: %v", err)
	}
	var got map[string]any
	_ = json.Unmarshal(plain, &got)
	if got["api_key"] != "fresh-secret" || got["mode"] != "webhook" {
		t.Fatalf("unexpected re-sealed config: %v", got)
	}
}

func TestV2AccountLinksBindTokensKVAndChallenges(t *testing.T) {
	ctx := context.Background()
	store := newMemoryStore()
	svc, err := NewService(store, &fakeBinder{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	// Built-in publisher cannot be removed.
	if _, err := svc.AddTrustedPublisher(ctx, OfficialPublisher, OfficialPublicKeyB64, true); err != nil {
		t.Fatalf("AddTrustedPublisher builtin: %v", err)
	}
	if err := svc.RemoveTrustedPublisher(ctx, OfficialPublisher); !errors.Is(err, ErrBuiltinPublisherImmutable) {
		t.Fatalf("expected ErrBuiltinPublisherImmutable, got %v", err)
	}

	// Bind token lifecycle: create -> preview -> consume -> link created -> revoke.
	if _, err := svc.CreateBindToken(ctx, BindTokenRecord{
		TokenHash:       "hash-1",
		TenantID:        1,
		PluginID:        "telegram-bot",
		MailboxID:       42,
		DelegatedScopes: []string{"mail:read"},
		ExpiresAt:       time.Now().UTC().Add(5 * time.Minute),
	}); err != nil {
		t.Fatalf("CreateBindToken: %v", err)
	}
	preview, err := svc.PreviewBindToken(ctx, 1, "hash-1")
	if err != nil || preview.MailboxID != 42 {
		t.Fatalf("PreviewBindToken: %+v, err=%v", preview, err)
	}
	chatID := int64(999001)
	link, err := svc.ConsumeBindToken(ctx, 1, "hash-1", "tg:999001", &chatID, json.RawMessage(`{"notify":true}`))
	if err != nil {
		t.Fatalf("ConsumeBindToken: %v", err)
	}
	if link.MailboxID != 42 || link.ExternalSubject != "tg:999001" || !link.IsActiveSelection {
		t.Fatalf("unexpected link: %+v", link)
	}
	// Second mailbox bound to same subject preserves first as default.
	if _, err := svc.CreateBindToken(ctx, BindTokenRecord{
		TokenHash:       "hash-2",
		TenantID:        1,
		PluginID:        "telegram-bot",
		MailboxID:       43,
		DelegatedScopes: []string{"mail:read"},
		ExpiresAt:       time.Now().UTC().Add(5 * time.Minute),
	}); err != nil {
		t.Fatalf("CreateBindToken 2: %v", err)
	}
	link2, err := svc.ConsumeBindToken(ctx, 1, "hash-2", "tg:999001", &chatID, nil)
	if err != nil {
		t.Fatalf("ConsumeBindToken 2: %v", err)
	}
	if link2.IsActiveSelection {
		t.Fatalf("expected second bound mailbox not to steal default, got %+v", link2)
	}
	// Re-consuming same token fails.
	if _, err := svc.ConsumeBindToken(ctx, 1, "hash-1", "tg:999001", nil, nil); !errors.Is(err, ErrBindTokenInvalid) {
		t.Fatalf("expected ErrBindTokenInvalid on replay, got %v", err)
	}
	if err := svc.RevokeAccountLink(ctx, 1, link.ID); err != nil {
		t.Fatalf("RevokeAccountLink: %v", err)
	}
	// Revoking default promotes link2.
	promoted, err := svc.GetAccountLink(ctx, 1, link2.ID)
	if err != nil || !promoted.IsActiveSelection {
		t.Fatalf("expected link2 promoted to default after link1 revoked, got %+v err=%v", promoted, err)
	}
	if err := svc.RevokeAccountLink(ctx, 1, link2.ID); err != nil {
		t.Fatalf("RevokeAccountLink 2: %v", err)
	}
	if _, err := svc.GetAccountLink(ctx, 1, link.ID); !errors.Is(err, ErrAccountLinkNotFound) {
		t.Fatalf("expected ErrAccountLinkNotFound after revoke, got %v", err)
	}

	// KV with TTL.
	if err := svc.KVPut(ctx, "telegram-bot", "cursor", []byte("12345"), 60); err != nil {
		t.Fatalf("KVPut: %v", err)
	}
	kvRec, err := svc.KVGet(ctx, "telegram-bot", "cursor")
	if err != nil || string(kvRec.Value) != "12345" {
		t.Fatalf("KVGet: %+v, err=%v", kvRec, err)
	}
	if err := store.KVPut(ctx, "telegram-bot", "expired-key", []byte("old"), ptrTime(time.Now().UTC().Add(-1*time.Second))); err != nil {
		t.Fatalf("store.KVPut expired: %v", err)
	}
	if _, err := svc.KVGet(ctx, "telegram-bot", "expired-key"); !errors.Is(err, ErrKVNotFound) {
		t.Fatalf("expected ErrKVNotFound for expired key, got %v", err)
	}

	// Approval challenge.
	if _, err := svc.CreateApprovalChallenge(ctx, ApprovalChallengeRecord{
		ID:              "chg-1",
		TenantID:        1,
		PluginID:        "telegram-bot",
		ExternalSubject: "tg:999001",
		TokenHash:       "tok-hash",
		ExpiresAt:       time.Now().UTC().Add(2 * time.Minute),
	}); err != nil {
		t.Fatalf("CreateApprovalChallenge: %v", err)
	}
	if _, err := svc.RespondApprovalChallenge(ctx, "telegram-bot", "tg:999001", "chg-1", "tok-hash", "invalid"); !errors.Is(err, ErrInvalidApprovalDecision) {
		t.Fatalf("expected ErrInvalidApprovalDecision, got %v", err)
	}
	respChg, err := svc.RespondApprovalChallenge(ctx, "telegram-bot", "tg:999001", "chg-1", "tok-hash", "approved")
	if err != nil || respChg.Status != "approved" {
		t.Fatalf("RespondApprovalChallenge: %+v, err=%v", respChg, err)
	}
}

func ptrTime(t time.Time) *time.Time { return &t }

func TestManifestSupportsAccountLinking(t *testing.T) {
	yes := true
	no := false
	cases := []struct {
		name string
		m    Manifest
		want bool
	}{
		{"explicit true", Manifest{ID: "custom", AccountLinking: &yes}, true},
		{"explicit false overrides delegated_scopes", Manifest{ID: "custom", AccountLinking: &no, DelegatedScopes: []string{"mail:read"}}, false},
		{"nil fallback with delegated_scopes returns true", Manifest{ID: "any-plugin", DelegatedScopes: []string{"mail:read"}}, true},
		{"nil fallback empty delegated_scopes", Manifest{ID: "other"}, false},
	}
	for _, tc := range cases {
		if got := tc.m.SupportsAccountLinking(); got != tc.want {
			t.Errorf("%s: SupportsAccountLinking() = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestEnablePluginPreservesDelegatedScopesAndExistingApprovals(t *testing.T) {
	ctx := context.Background()
	store := newMemoryStore()
	svc, err := NewService(store, &fakeBinder{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	_, err = svc.InstallPlugin(ctx, Manifest{
		SchemaVersion:   SupportedSchemaVersion,
		Compatibility:   &CompatibilityManifest{CoreSDK: "^2.0.0"},
		ID:              "telegram-bot",
		Name:            "Telegram Bot",
		Version:         "2.1.0",
		Scopes:          []string{"ops:read"},
		DelegatedScopes: []string{"mail:read", "mail:send"},
		AllowedHosts:    []string{"api.telegram.org"},
		ConfigSchema:    json.RawMessage(`{"type":"object"}`),
	}, "sha256:"+strings.Repeat("b", 64))
	if err != nil {
		t.Fatalf("InstallPlugin: %v", err)
	}

	// First enable: both scopes and delegated_scopes are intersected and saved.
	rec, err := svc.EnablePlugin(ctx, "telegram-bot", []string{"ops:read", "mail:read", "mail:send"}, []string{"api.telegram.org"})
	if err != nil {
		t.Fatalf("EnablePlugin first: %v", err)
	}
	if len(rec.ApprovedScopes) != 3 {
		t.Fatalf("expected 3 approved_scopes (including delegated_scopes), got %v", rec.ApprovedScopes)
	}
	if len(rec.ApprovedHosts) != 1 || rec.ApprovedHosts[0] != "api.telegram.org" {
		t.Fatalf("expected approved_hosts [api.telegram.org], got %v", rec.ApprovedHosts)
	}

	// Disable and re-enable with empty slices -> preserves previously approved scopes & hosts.
	if _, err := svc.DisablePlugin(ctx, "telegram-bot"); err != nil {
		t.Fatalf("DisablePlugin: %v", err)
	}
	reEnabled, err := svc.EnablePlugin(ctx, "telegram-bot", nil, nil)
	if err != nil {
		t.Fatalf("EnablePlugin re-enable: %v", err)
	}
	if len(reEnabled.ApprovedScopes) != 3 || len(reEnabled.ApprovedHosts) != 1 {
		t.Fatalf("expected preserved scopes/hosts on re-enable, got scopes=%v hosts=%v", reEnabled.ApprovedScopes, reEnabled.ApprovedHosts)
	}
}

// --- CompatStore implementation on memoryStore ---

func (m *memoryStore) SetPluginCompatState(_ context.Context, pluginID string, state CompatStateUpdate) (PluginRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.plugins[pluginID]
	if !ok {
		return PluginRecord{}, ErrPluginNotFound
	}
	if state.ActivateStagedVersion != "" {
		if p.ActiveVersion != state.ExpectedActiveVersion || p.stagedVersionOf() != state.ActivateStagedVersion ||
			p.Status != StatusPendingReapproval {
			return PluginRecord{}, ErrPluginNotApproved
		}
		var selected *PackageRecord
		for _, pkg := range m.packages[pluginID] {
			if pkg.Version == state.ActivateStagedVersion {
				selected = &pkg
				break
			}
		}
		if selected == nil {
			return PluginRecord{}, ErrPackageNotFound
		}
		p.ActiveVersion = selected.Version
		p.StagedVersion = ""
		p.ImageDigest = selected.Digest
		p.Manifest = selected.Manifest
	}
	p.Status = state.Status
	p.Enabled = state.Enabled
	if state.ApprovedByOperator != nil {
		p.ApprovedByOperator = *state.ApprovedByOperator
	}
	p.IncompatibleReason = state.IncompatibleReason
	p.CheckedCoreVersion = state.CheckedCoreVersion
	p.WasEnabledBeforeIncompat = state.WasEnabledBeforeIncompat
	if state.UpdateApprovedPermissions {
		p.ApprovedScopes = append([]string(nil), state.ApprovedScopes...)
		p.ApprovedHosts = append([]string(nil), state.ApprovedHosts...)
		p.ApprovedHostCapabilities = append([]string(nil), state.ApprovedHostCapabilities...)
		p.ApprovedHooks = append([]HookManifest(nil), state.ApprovedHooks...)
		p.ApprovedBackendHooks = append([]BackendHookManifest(nil), state.ApprovedBackendHooks...)
		p.HookApprovalRecorded = true
	}
	if state.SyncSubscriptionsAndHooks {
		m.hookSyncEnabled[pluginID] = state.Enabled
		m.syncCapabilitiesLocked(pluginID, p.Manifest.Provides, state.Enabled)
	}
	p.UpdatedAt = time.Now().UTC()
	m.plugins[pluginID] = p
	m.notifications = append(m.notifications, pluginID)
	return p, nil
}

func (m *memoryStore) SetPluginOAuthCredentials(_ context.Context, pluginID, oauthClientID, oauthClientSecretEncrypted string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.plugins[pluginID]
	if !ok {
		return ErrPluginNotFound
	}
	p.OAuthClientID = oauthClientID
	p.OAuthClientSecretEncrypted = oauthClientSecretEncrypted
	m.plugins[pluginID] = p
	return nil
}

func (m *memoryStore) SyncPluginHooksAndCapabilities(_ context.Context, pluginID string, manifest Manifest, enabled bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.plugins[pluginID]; !ok {
		return ErrPluginNotFound
	}
	m.hookSyncEnabled[pluginID] = enabled
	m.syncCapabilitiesLocked(pluginID, manifest.Provides, enabled)
	m.notifications = append(m.notifications, pluginID)
	return nil
}

func (m *memoryStore) UpsertHookStageSafeMode(_ context.Context, stage string, reason json.RawMessage) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.safeModes[stage] = HookStageSafeModeRecord{
		Stage:     stage,
		Reason:    reason,
		EnteredAt: time.Now().UTC(),
	}
	return nil
}

func (m *memoryStore) DeleteHookStageSafeMode(_ context.Context, stage string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.safeModes, stage)
	return nil
}

func (m *memoryStore) ListHookStageSafeModes(_ context.Context) ([]HookStageSafeModeRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]HookStageSafeModeRecord, 0, len(m.safeModes))
	for _, rec := range m.safeModes {
		out = append(out, rec)
	}
	return out, nil
}

func (m *memoryStore) AckHookStageSafeMode(_ context.Context, stage string, actorUserID int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.safeModes[stage]
	if !ok {
		return ErrSafeModeStageNotFound
	}
	now := time.Now().UTC()
	rec.AckedBy = &actorUserID
	rec.AckedAt = &now
	m.safeModes[stage] = rec
	return nil
}

func (m *memoryStore) RevokeTrustedPublisher(_ context.Context, publisher string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if publisher == OfficialPublisher {
		return nil, ErrBuiltinPublisherImmutable
	}
	rec, ok := m.trustedPublishers[publisher]
	if !ok {
		return nil, ErrUntrustedPublisher
	}
	if rec.Builtin {
		return nil, ErrBuiltinPublisherImmutable
	}
	now := time.Now().UTC()
	rec.RevokedAt = &now
	m.trustedPublishers[publisher] = rec

	var disabledIDs []string
	for id, p := range m.plugins {
		if p.Publisher == publisher && p.Enabled {
			p.Enabled = false
			p.Status = StatusDisabledIncompatible
			p.LastError = "trusted publisher revoked"
			p.UpdatedAt = now
			m.plugins[id] = p
			m.hookSyncEnabled[id] = false
			m.syncCapabilitiesLocked(id, p.Manifest.Provides, false)
			m.notifications = append(m.notifications, id)
			disabledIDs = append(disabledIDs, id)
		}
	}
	slices.Sort(disabledIDs)
	return disabledIDs, nil
}

func (m *memoryStore) SetPluginAutoUpdate(_ context.Context, pluginID string, autoUpdate bool) (PluginRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.plugins[pluginID]
	if !ok {
		return PluginRecord{}, ErrPluginNotFound
	}
	p.AutoUpdate = autoUpdate
	p.UpdatedAt = time.Now().UTC()
	m.plugins[pluginID] = p
	return p, nil
}

func (m *memoryStore) syncCapabilitiesLocked(pluginID string, provides []string, enabled bool) {
	existing := m.capabilities[pluginID]
	next := make(map[string]CapabilityProviderRecord, len(provides))
	for _, capID := range provides {
		rec := CapabilityProviderRecord{
			PluginID:   pluginID,
			Capability: capID,
			Priority:   100,
			Enabled:    enabled,
		}
		if prev, ok := existing[capID]; ok {
			rec.IsDefault = prev.IsDefault
			rec.Priority = prev.Priority
		}
		next[capID] = rec
	}
	m.capabilities[pluginID] = next
}

func (m *memoryStore) SetPluginDomainScope(_ context.Context, pluginID, scope string, domainIDs []int64) (PluginRecord, error) {
	if scope != "all" && scope != "selected" {
		return PluginRecord{}, ErrInvalidDomainScope
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.plugins[pluginID]
	if !ok {
		return PluginRecord{}, ErrPluginNotFound
	}
	p.DomainScope = scope
	if scope == "selected" {
		clean := normalizeDomainIDs(domainIDs)
		m.domainScopes[pluginID] = clean
		p.DomainIDs = append([]int64(nil), clean...)
	} else {
		delete(m.domainScopes, pluginID)
		p.DomainIDs = nil
	}
	p.UpdatedAt = time.Now().UTC()
	m.plugins[pluginID] = p
	m.notifications = append(m.notifications, pluginID)
	return p, nil
}

func (m *memoryStore) GetPluginDomainScope(_ context.Context, pluginID string) (string, []int64, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	p, ok := m.plugins[pluginID]
	if !ok {
		return "", nil, ErrPluginNotFound
	}
	scope := p.DomainScope
	if scope == "" {
		scope = "all"
	}
	if scope != "selected" {
		return scope, nil, nil
	}
	ids := append([]int64(nil), m.domainScopes[pluginID]...)
	return scope, ids, nil
}

func (m *memoryStore) IsPluginAllowedForDomain(_ context.Context, pluginID string, domainID int64) (bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	p, ok := m.plugins[pluginID]
	if !ok {
		return false, ErrPluginNotFound
	}
	if p.DomainScope == "" || p.DomainScope == "all" {
		return true, nil
	}
	if domainID <= 0 {
		return false, nil
	}
	return slices.Contains(m.domainScopes[pluginID], domainID), nil
}

func (m *memoryStore) ListCapabilityProviders(_ context.Context, capability string, domainID int64) ([]CapabilityProviderRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []CapabilityProviderRecord
	for pluginID, caps := range m.capabilities {
		p, ok := m.plugins[pluginID]
		if !ok || !p.Enabled || (p.Status != StatusRunning && p.Status != StatusDegraded) {
			continue
		}
		scope := p.DomainScope
		if scope == "" {
			scope = "all"
		}
		if domainID > 0 && scope != "all" && !slices.Contains(m.domainScopes[pluginID], domainID) {
			continue
		}
		version := p.ActiveVersion
		if version == "" {
			version = p.Version
		}
		for _, rec := range caps {
			if !rec.Enabled {
				continue
			}
			if capability != "" && rec.Capability != capability {
				continue
			}
			rec.Version = version
			rec.DomainScope = scope
			out = append(out, rec)
		}
	}
	slices.SortFunc(out, func(a, b CapabilityProviderRecord) int {
		if a.IsDefault != b.IsDefault {
			if a.IsDefault {
				return -1
			}
			return 1
		}
		if a.Priority != b.Priority {
			return a.Priority - b.Priority
		}
		return strings.Compare(a.PluginID, b.PluginID)
	})
	return out, nil
}

func (m *memoryStore) SetDefaultCapabilityProvider(_ context.Context, capability, pluginID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	caps, ok := m.capabilities[pluginID]
	if !ok {
		return ErrPluginNotFound
	}
	if _, ok := caps[capability]; !ok {
		return ErrPluginNotFound
	}
	for pid, pcaps := range m.capabilities {
		if rec, exists := pcaps[capability]; exists {
			rec.IsDefault = (pid == pluginID)
			pcaps[capability] = rec
		}
	}
	m.notifications = append(m.notifications, pluginID)
	return nil
}

func TestInstallPackageWithOptionsCheck1(t *testing.T) {
	ctx := context.Background()
	store := newMemoryStore()
	svc, err := NewService(store, &fakeBinder{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	svc.SetCoreVersion("1.2.0")

	buildArchive := func(manifestJSON string) []byte {
		b, _, _, err := PackArchive(PackageArchive{
			ManifestRaw: []byte(manifestJSON),
			WasmBytes:   []byte("\x00asm\x01\x00\x00\x00"),
		}, nil)
		if err != nil {
			t.Fatalf("PackArchive: %v", err)
		}
		return b
	}

	incompatArchive := buildArchive(`{"schema_version": 4, 
		"id": "compat-test",
		"version": "1.0.0",
		"compatibility": {"core_sdk": "^2.0.0", 
			"host_abi": "^2.0.0",
			"host_api": "^1.0.0",
			"urmail_version": ">=2.0.0"
		},
		"scopes": ["ops:read"],
		"events": ["message.received.v1"],
		"config_schema": {"type": "object"}
	}`)

	// 1. Default InstallPackage rejects incompatible package with CompatibilityError.
	_, err = svc.InstallPackage(ctx, incompatArchive, true)
	if !errors.Is(err, ErrPluginIncompatible) {
		t.Fatalf("expected ErrPluginIncompatible, got %v", err)
	}
	var compatErr *CompatibilityError
	if !errors.As(err, &compatErr) || compatErr.PluginID != "compat-test" || compatErr.Report.Compatible {
		t.Fatalf("unexpected CompatibilityError: %+v", err)
	}

	// 2. ForceInstallDisabled persists package with status = disabled_incompatible.
	if _, err := svc.InstallPackageWithOptions(ctx, incompatArchive, InstallPackageOptions{
		AllowUnsigned:        true,
		ForceInstallDisabled: true,
	}); err != nil {
		t.Fatalf("ForceInstallDisabled: %v", err)
	}
	p, err := svc.GetPlugin(ctx, "compat-test")
	if err != nil {
		t.Fatalf("GetPlugin: %v", err)
	}
	if p.Status != StatusDisabledIncompatible || p.Enabled || p.IncompatibleReason == nil || p.CheckedCoreVersion != "1.2.0" {
		t.Fatalf("unexpected disabled_incompatible record: %+v", p)
	}

	// Simulate that plugin was previously enabled before becoming incompatible,
	// and has saved config + KV.
	if err := store.SetConfigEncryptedV2(ctx, "compat-test", "sealed-secret"); err != nil {
		t.Fatalf("SetConfigEncryptedV2: %v", err)
	}
	if err := svc.KVPut(ctx, "compat-test", "k1", []byte("v1"), 0); err != nil {
		t.Fatalf("KVPut: %v", err)
	}
	if _, err := store.SetPluginCompatState(ctx, "compat-test", CompatStateUpdate{
		Status:                   StatusDisabledIncompatible,
		Enabled:                  false,
		IncompatibleReason:       p.IncompatibleReason,
		CheckedCoreVersion:       "1.2.0",
		WasEnabledBeforeIncompat: true,
	}); err != nil {
		t.Fatalf("SetPluginCompatState: %v", err)
	}

	// 3. Upgrade with compatible package and NO permission expansion -> ready_to_restore.
	compatSamePerms := buildArchive(`{"schema_version": 4, 
		"id": "compat-test",
		"version": "1.1.0",
		"compatibility": {"core_sdk": "^2.0.0", 
			"host_abi": "^2.0.0",
			"host_api": "^1.0.0",
			"urmail_version": ">=1.0.0"
		},
		"scopes": ["ops:read"],
		"events": ["message.received.v1"],
		"config_schema": {"type": "object"}
	}`)
	if _, err := svc.InstallPackage(ctx, compatSamePerms, true); err != nil {
		t.Fatalf("InstallPackage compatSamePerms: %v", err)
	}
	p, err = svc.GetPlugin(ctx, "compat-test")
	if err != nil {
		t.Fatalf("GetPlugin after compatSamePerms: %v", err)
	}
	if p.Status != StatusReadyToRestore || p.Enabled || p.IncompatibleReason != nil || !p.WasEnabledBeforeIncompat {
		t.Fatalf("expected ready_to_restore, got %+v", p)
	}
	if cfg, err := store.GetConfigEncryptedV2(ctx, "compat-test"); err != nil || cfg != "sealed-secret" {
		t.Fatalf("expected preserved config, got %q err=%v", cfg, err)
	}
	if kv, err := svc.KVGet(ctx, "compat-test", "k1"); err != nil || string(kv.Value) != "v1" {
		t.Fatalf("expected preserved kv, got %+v err=%v", kv, err)
	}

	// 4. Upgrade with compatible package and expanded permissions -> pending_reapproval.
	compatExpandedPerms := buildArchive(`{"schema_version": 4, 
		"id": "compat-test",
		"version": "1.2.0",
		"compatibility": {"core_sdk": "^2.0.0", 
			"host_abi": "^2.0.0",
			"host_api": "^1.0.0",
			"urmail_version": ">=1.0.0"
		},
		"scopes": ["ops:read", "mail:send"],
		"events": ["message.received.v1"],
		"config_schema": {"type": "object"}
	}`)
	if _, err := svc.InstallPackage(ctx, compatExpandedPerms, true); err != nil {
		t.Fatalf("InstallPackage compatExpandedPerms: %v", err)
	}
	p, err = svc.GetPlugin(ctx, "compat-test")
	if err != nil {
		t.Fatalf("GetPlugin after compatExpandedPerms: %v", err)
	}
	if p.Status != StatusPendingReapproval || p.Enabled {
		t.Fatalf("expected pending_reapproval, got %+v", p)
	}
}

func TestTrustedPublisherRevocationAndDevMode(t *testing.T) {
	t.Setenv("URMAIL_EXTENSION_DEV_MODE", "")
	if IsExtensionDevMode() {
		t.Fatal("expected IsExtensionDevMode() == false when unset")
	}
	t.Setenv("URMAIL_EXTENSION_DEV_MODE", "1")
	if !IsExtensionDevMode() {
		t.Fatal("expected IsExtensionDevMode() == true when URMAIL_EXTENSION_DEV_MODE=1")
	}

	ctx := context.Background()
	store := newMemoryStore()
	svc, err := NewService(store, &fakeBinder{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	pubB64, privKey, err := GeneratePublisherKeypair()
	if err != nil {
		t.Fatalf("GeneratePublisherKeypair: %v", err)
	}
	actorID := int64(99)
	tp, err := svc.AddTrustedPublisherWithActor(ctx, "partner-pub", pubB64, false, &actorID)
	if err != nil {
		t.Fatalf("AddTrustedPublisherWithActor: %v", err)
	}
	if tp.AddedBy == nil || *tp.AddedBy != actorID || tp.RevokedAt != nil {
		t.Fatalf("unexpected trusted publisher record: %+v", tp)
	}

	// Built-in official publisher cannot be revoked.
	if _, err := svc.RevokeTrustedPublisher(ctx, OfficialPublisher); !errors.Is(err, ErrBuiltinPublisherImmutable) {
		t.Fatalf("expected ErrBuiltinPublisherImmutable, got %v", err)
	}

	buildSignedPkg := func(version string) []byte {
		mRaw := []byte(fmt.Sprintf(`{"schema_version": 4, "compatibility": {"core_sdk": "^2.0.0"}, 
			"id": "revokable-plugin",
			"version": %q,
			"publisher": "partner-pub",
			"scopes": ["ops:read"],
			"events": [],
			"config_schema": {"type": "object"}
		}`, version))
		b, _, _, err := PackArchive(PackageArchive{
			ManifestRaw: mRaw,
			WasmBytes:   []byte("\x00asm\x01\x00\x00\x00"),
		}, privKey)
		if err != nil {
			t.Fatalf("PackArchive: %v", err)
		}
		return b
	}

	if _, err := svc.InstallPackage(ctx, buildSignedPkg("1.0.0"), false); err != nil {
		t.Fatalf("InstallPackage 1.0.0: %v", err)
	}
	if _, err := svc.EnablePlugin(ctx, "revokable-plugin", []string{"ops:read"}, nil); err != nil {
		t.Fatalf("EnablePlugin: %v", err)
	}

	disabledIDs, err := svc.RevokeTrustedPublisher(ctx, "partner-pub")
	if err != nil {
		t.Fatalf("RevokeTrustedPublisher: %v", err)
	}
	if !slices.Equal(disabledIDs, []string{"revokable-plugin"}) {
		t.Fatalf("disabledIDs = %v, want [revokable-plugin]", disabledIDs)
	}

	gotTP, err := svc.GetTrustedPublisher(ctx, "partner-pub")
	if err != nil || gotTP.RevokedAt == nil {
		t.Fatalf("expected RevokedAt set, got %+v err=%v", gotTP, err)
	}

	p, err := svc.GetPlugin(ctx, "revokable-plugin")
	if err != nil {
		t.Fatalf("GetPlugin: %v", err)
	}
	if p.Enabled || p.Status != StatusDisabledIncompatible || p.LastError != "trusted publisher revoked" {
		t.Fatalf("expected disabled plugin after publisher revocation, got %+v", p)
	}
	if store.hookSyncEnabled["revokable-plugin"] {
		t.Fatal("expected hookSyncEnabled=false after publisher revocation")
	}

	// New installs from revoked publisher must be rejected.
	if _, err := svc.InstallPackage(ctx, buildSignedPkg("1.1.0"), false); !errors.Is(err, ErrUntrustedPublisher) {
		t.Fatalf("expected ErrUntrustedPublisher for revoked publisher, got %v", err)
	}
}

func TestPluginAutoUpdateDefaultsAndToggle(t *testing.T) {
	ctx := context.Background()
	store := newMemoryStore()
	svc, err := NewService(store, &fakeBinder{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	buildArchive := func(id, version, publisher string) []byte {
		mRaw := []byte(fmt.Sprintf(`{"schema_version": 4, "compatibility": {"core_sdk": "^2.0.0"}, 
			"id": %q,
			"version": %q,
			"publisher": %q,
			"scopes": [],
			"events": [],
			"config_schema": {"type": "object"}
		}`, id, version, publisher))
		b, _, _, err := PackArchive(PackageArchive{
			ManifestRaw: mRaw,
			WasmBytes:   []byte("\x00asm\x01\x00\x00\x00"),
		}, nil)
		if err != nil {
			t.Fatalf("PackArchive: %v", err)
		}
		return b
	}

	// Official plugin defaults to auto_update = true.
	if _, err := svc.InstallPackage(ctx, buildArchive("official-ext", "1.0.0", OfficialPublisher), true); err != nil {
		t.Fatalf("InstallPackage official: %v", err)
	}
	offRec, err := svc.GetPlugin(ctx, "official-ext")
	if err != nil || !offRec.AutoUpdate {
		t.Fatalf("expected official plugin AutoUpdate=true, got %+v err=%v", offRec, err)
	}

	// Third-party plugin defaults to auto_update = false.
	if _, err := svc.InstallPackage(ctx, buildArchive("third-party-ext", "1.0.0", "partner-pub"), true); err != nil {
		t.Fatalf("InstallPackage third-party: %v", err)
	}
	tpRec, err := svc.GetPlugin(ctx, "third-party-ext")
	if err != nil || tpRec.AutoUpdate {
		t.Fatalf("expected third-party plugin AutoUpdate=false, got %+v err=%v", tpRec, err)
	}

	// Toggle third-party to true and verify upgrade preserves it.
	toggled, err := svc.SetPluginAutoUpdate(ctx, "third-party-ext", true)
	if err != nil || !toggled.AutoUpdate {
		t.Fatalf("SetPluginAutoUpdate(true): %+v err=%v", toggled, err)
	}
	if _, err := svc.InstallPackage(ctx, buildArchive("third-party-ext", "1.1.0", "partner-pub"), true); err != nil {
		t.Fatalf("InstallPackage upgrade: %v", err)
	}
	afterUpgrade, err := svc.GetPlugin(ctx, "third-party-ext")
	if err != nil || !afterUpgrade.AutoUpdate {
		t.Fatalf("expected AutoUpdate=true preserved across upgrade, got %+v err=%v", afterUpgrade, err)
	}

	// Toggle official to false and verify upgrade preserves it.
	if _, err := svc.SetPluginAutoUpdate(ctx, "official-ext", false); err != nil {
		t.Fatalf("SetPluginAutoUpdate(false): %v", err)
	}
	if _, err := svc.InstallPackage(ctx, buildArchive("official-ext", "1.1.0", OfficialPublisher), true); err != nil {
		t.Fatalf("InstallPackage official upgrade: %v", err)
	}
	afterOffUpgrade, err := svc.GetPlugin(ctx, "official-ext")
	if err != nil || afterOffUpgrade.AutoUpdate {
		t.Fatalf("expected AutoUpdate=false preserved across upgrade, got %+v err=%v", afterOffUpgrade, err)
	}
}

func TestPluginDomainScopeAndAllowance(t *testing.T) {
	ctx := context.Background()
	store := newMemoryStore()
	svc, err := NewService(store, &fakeBinder{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	mRaw := []byte(`{"schema_version": 4, 
		"id": "scoped-plugin",
		"version": "1.0.0",
		"compatibility": {"core_sdk": "^2.0.0", 
			"host_abi": "^2.0.0",
			"host_api": "^1.0.0",
			"urmail_version": ">=1.0.0"
		},
		"scopes": ["ops:read"],
		"events": [],
		"config_schema": {"type": "object"}
	}`)
	archive, _, _, err := PackArchive(PackageArchive{
		ManifestRaw: mRaw,
		WasmBytes:   []byte("\x00asm\x01\x00\x00\x00"),
	}, nil)
	if err != nil {
		t.Fatalf("PackArchive: %v", err)
	}
	if _, err := svc.InstallPackage(ctx, archive, true); err != nil {
		t.Fatalf("InstallPackage: %v", err)
	}

	// Default scope is "all".
	scope, ids, err := svc.GetPluginDomainScope(ctx, "scoped-plugin")
	if err != nil || scope != "all" || len(ids) != 0 {
		t.Fatalf("GetPluginDomainScope default = (%q, %v, %v), want (all, [], nil)", scope, ids, err)
	}
	if allowed, err := svc.IsPluginAllowedForDomain(ctx, "scoped-plugin", 42); err != nil || !allowed {
		t.Fatalf("IsPluginAllowedForDomain default = (%v, %v), want (true, nil)", allowed, err)
	}

	// Invalid scope and missing plugin errors.
	if _, err := svc.SetPluginDomainScope(ctx, "scoped-plugin", "invalid", nil); !errors.Is(err, ErrInvalidDomainScope) {
		t.Fatalf("expected ErrInvalidDomainScope, got %v", err)
	}
	if _, err := svc.SetPluginDomainScope(ctx, "missing-plugin", "all", nil); !errors.Is(err, ErrPluginNotFound) {
		t.Fatalf("expected ErrPluginNotFound, got %v", err)
	}

	// Restrict to selected domains (deduplicates and sorts).
	updated, err := svc.SetPluginDomainScope(ctx, "scoped-plugin", "selected", []int64{30, 10, 30, 0})
	if err != nil {
		t.Fatalf("SetPluginDomainScope(selected): %v", err)
	}
	if updated.DomainScope != "selected" || !slices.Equal(updated.DomainIDs, []int64{10, 30}) {
		t.Fatalf("unexpected updated PluginRecord: scope=%q domain_ids=%v", updated.DomainScope, updated.DomainIDs)
	}

	scope, ids, err = svc.GetPluginDomainScope(ctx, "scoped-plugin")
	if err != nil || scope != "selected" || !slices.Equal(ids, []int64{10, 30}) {
		t.Fatalf("GetPluginDomainScope selected = (%q, %v, %v)", scope, ids, err)
	}

	for _, tc := range []struct {
		domainID int64
		want     bool
	}{
		{10, true},
		{30, true},
		{20, false},
		{0, false},
		{-5, false},
	} {
		allowed, err := svc.IsPluginAllowedForDomain(ctx, "scoped-plugin", tc.domainID)
		if err != nil || allowed != tc.want {
			t.Fatalf("IsPluginAllowedForDomain(%d) = (%v, %v), want (%v, nil)", tc.domainID, allowed, err, tc.want)
		}
	}

	// Switch back to "all" clears domain allowlist.
	reset, err := svc.SetPluginDomainScope(ctx, "scoped-plugin", "all", []int64{10})
	if err != nil {
		t.Fatalf("SetPluginDomainScope(all): %v", err)
	}
	if reset.DomainScope != "all" || len(reset.DomainIDs) != 0 {
		t.Fatalf("expected cleared DomainIDs for all scope, got %+v", reset)
	}
	if allowed, err := svc.IsPluginAllowedForDomain(ctx, "scoped-plugin", 20); err != nil || !allowed {
		t.Fatalf("IsPluginAllowedForDomain after reset = (%v, %v), want (true, nil)", allowed, err)
	}
}

func TestCapabilityProvidersAndDefault(t *testing.T) {
	ctx := context.Background()
	store := newMemoryStore()
	svc, err := NewService(store, &fakeBinder{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	install := func(id, provides string, enable bool) {
		mRaw := []byte(fmt.Sprintf(`{"schema_version": 4, 
			"id": %q,
			"version": "1.0.0",
			"compatibility": {"core_sdk": "^2.0.0", 
				"host_abi": "^2.0.0",
				"host_api": "^1.0.0",
				"urmail_version": ">=1.0.0"
			},
			"provides": [%q],
			"scopes": [],
			"events": [],
			"config_schema": {"type": "object"}
		}`, id, provides))
		archive, _, _, err := PackArchive(PackageArchive{
			ManifestRaw: mRaw,
			WasmBytes:   []byte("\x00asm\x01\x00\x00\x00"),
		}, nil)
		if err != nil {
			t.Fatalf("PackArchive %s: %v", id, err)
		}
		if _, err := svc.InstallPackage(ctx, archive, true); err != nil {
			t.Fatalf("InstallPackage %s: %v", id, err)
		}
		if enable {
			if _, err := svc.EnablePlugin(ctx, id, nil, nil); err != nil {
				t.Fatalf("EnablePlugin %s: %v", id, err)
			}
		}
	}

	install("alpha-ai", "ai.assistant@1", true)
	install("beta-ai", "ai.assistant@1", true)
	install("disabled-ai", "ai.assistant@1", false)
	install("gamma-spam", "mail.source@1", true)

	providers, err := svc.ListCapabilityProviders(ctx, "ai.assistant@1", 0)
	if err != nil {
		t.Fatalf("ListCapabilityProviders(ai.assistant@1, 0): %v", err)
	}
	if len(providers) != 2 || providers[0].PluginID != "alpha-ai" || providers[1].PluginID != "beta-ai" {
		t.Fatalf("unexpected ai.assistant@1 providers: %+v", providers)
	}

	allProviders, err := svc.ListCapabilityProviders(ctx, "", 0)
	if err != nil {
		t.Fatalf("ListCapabilityProviders('', 0): %v", err)
	}
	if len(allProviders) != 3 {
		t.Fatalf("expected 3 enabled providers across all capabilities, got %d: %+v", len(allProviders), allProviders)
	}

	// Set default provider to beta-ai -> beta-ai sorts first.
	if err := svc.SetDefaultCapabilityProvider(ctx, "ai.assistant@1", "beta-ai"); err != nil {
		t.Fatalf("SetDefaultCapabilityProvider(beta-ai): %v", err)
	}
	providers, err = svc.ListCapabilityProviders(ctx, "ai.assistant@1", 0)
	if err != nil {
		t.Fatalf("ListCapabilityProviders after default: %v", err)
	}
	if providers[0].PluginID != "beta-ai" || !providers[0].IsDefault || providers[1].IsDefault {
		t.Fatalf("expected beta-ai as sole default, got %+v", providers)
	}

	// Switch default to alpha-ai -> beta-ai default is cleared.
	if err := svc.SetDefaultCapabilityProvider(ctx, "ai.assistant@1", "alpha-ai"); err != nil {
		t.Fatalf("SetDefaultCapabilityProvider(alpha-ai): %v", err)
	}
	providers, err = svc.ListCapabilityProviders(ctx, "ai.assistant@1", 0)
	if err != nil {
		t.Fatalf("ListCapabilityProviders after switch: %v", err)
	}
	if providers[0].PluginID != "alpha-ai" || !providers[0].IsDefault || providers[1].IsDefault {
		t.Fatalf("expected alpha-ai as sole default, got %+v", providers)
	}

	// Non-existent capability/plugin mapping returns ErrPluginNotFound.
	if err := svc.SetDefaultCapabilityProvider(ctx, "ai.assistant@1", "gamma-spam"); !errors.Is(err, ErrPluginNotFound) {
		t.Fatalf("expected ErrPluginNotFound for unprovided capability, got %v", err)
	}

	// Domain scope filtering on ListCapabilityProviders.
	if _, err := svc.SetPluginDomainScope(ctx, "alpha-ai", "selected", []int64{100}); err != nil {
		t.Fatalf("SetPluginDomainScope(alpha-ai): %v", err)
	}
	dom100, err := svc.ListCapabilityProviders(ctx, "ai.assistant@1", 100)
	if err != nil {
		t.Fatalf("ListCapabilityProviders(100): %v", err)
	}
	if len(dom100) != 2 {
		t.Fatalf("expected 2 providers for domain 100, got %+v", dom100)
	}
	dom200, err := svc.ListCapabilityProviders(ctx, "ai.assistant@1", 200)
	if err != nil {
		t.Fatalf("ListCapabilityProviders(200): %v", err)
	}
	if len(dom200) != 1 || dom200[0].PluginID != "beta-ai" {
		t.Fatalf("expected only beta-ai for domain 200, got %+v", dom200)
	}
}

func TestCrossPluginIDORRejectedByScopedMethods(t *testing.T) {
	store := newMemoryStore()
	svc, err := NewService(store, &fakeBinder{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	ctx := context.Background()

	if _, err := svc.CreateBindToken(ctx, BindTokenRecord{
		TokenHash: "tok-a",
		TenantID:  1,
		PluginID:  "plugin-a",
		MailboxID: 10,
		ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatalf("CreateBindToken: %v", err)
	}
	if err := svc.CancelBindTokenForPlugin(ctx, 1, "plugin-b", "tok-a"); !errors.Is(err, ErrBindTokenInvalid) {
		t.Fatalf("expected ErrBindTokenInvalid when plugin-b cancels plugin-a token, got %v", err)
	}

	linkA, err := svc.ConsumeBindToken(ctx, 1, "tok-a", "ext-a", nil, nil)
	if err != nil {
		t.Fatalf("ConsumeBindToken: %v", err)
	}
	if _, err := svc.UpdateAccountLinkForPlugin(ctx, 1, "plugin-b", linkA.ID, json.RawMessage(`{"k":"v"}`), nil); !errors.Is(err, ErrAccountLinkNotFound) {
		t.Fatalf("expected ErrAccountLinkNotFound when plugin-b updates plugin-a link, got %v", err)
	}
	if err := svc.RevokeAccountLinkForPlugin(ctx, 1, "plugin-b", linkA.ID); !errors.Is(err, ErrAccountLinkNotFound) {
		t.Fatalf("expected ErrAccountLinkNotFound when plugin-b revokes plugin-a link, got %v", err)
	}
}

func TestLiveUpgradeWithExpansionMovesToPendingReapprovalAndPreservesActive(t *testing.T) {
	store := newMemoryStore()
	pubB64, priv, err := GeneratePublisherKeypair()
	if err != nil {
		t.Fatalf("GeneratePublisherKeypair: %v", err)
	}
	store.trustedPublishers["acme"] = TrustedPublisherRecord{
		Publisher:    "acme",
		PublicKeyB64: pubB64,
	}
	svc, err := NewService(store, &fakeBinder{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	svc.SetCoreVersion("1.0.0")
	ctx := context.Background()

	v1Archive, _, _, err := PackArchive(PackageArchive{
		Manifest: Manifest{
			SchemaVersion:    SupportedSchemaVersion,
			ID:               "live-up",
			Version:          "1.0.0",
			Publisher:        "acme",
			Scopes:           []string{"mail:read"},
			HostCapabilities: []string{"core:kv@1"},
			Compatibility:    &CompatibilityManifest{CoreSDK: "^2.0.0", HostABI: "^2.0.0", HostAPI: "^1.0.0", UrmailVersion: "^1.0.0"},
			ConfigSchema:     json.RawMessage(`{"type":"object"}`),
		},
		WasmBytes: []byte("\x00asm\x01\x00\x00\x00"),
	}, priv)
	if err != nil {
		t.Fatalf("PackArchive v1: %v", err)
	}
	if _, err := svc.InstallPackage(ctx, v1Archive, false); err != nil {
		t.Fatalf("InstallPackage v1: %v", err)
	}
	if _, err := svc.EnablePlugin(ctx, "live-up", []string{"mail:read"}, nil); err != nil {
		t.Fatalf("EnablePlugin v1: %v", err)
	}

	v2Archive, _, _, err := PackArchive(PackageArchive{
		Manifest: Manifest{
			SchemaVersion:    SupportedSchemaVersion,
			ID:               "live-up",
			Version:          "2.0.0",
			Publisher:        "acme",
			Scopes:           []string{"mail:read", "mail:send"},
			HostCapabilities: []string{"core:kv@1", "net:http@1"},
			Compatibility:    &CompatibilityManifest{CoreSDK: "^2.0.0", HostABI: "^2.0.0", HostAPI: "^1.0.0", UrmailVersion: "^1.0.0"},
			ConfigSchema:     json.RawMessage(`{"type":"object"}`),
		},
		WasmBytes: []byte("\x00asm\x01\x00\x00\x00"),
	}, priv)
	if err != nil {
		t.Fatalf("PackArchive v2: %v", err)
	}
	if _, err := svc.InstallPackage(ctx, v2Archive, false); err != nil {
		t.Fatalf("InstallPackage v2: %v", err)
	}

	rec, err := svc.GetPlugin(ctx, "live-up")
	if err != nil {
		t.Fatalf("GetPlugin: %v", err)
	}
	// The staged upgrade waits for approval while the old, approved version stays enabled.
	if rec.Status != StatusPendingReapproval || !rec.Enabled {
		t.Fatalf("expected pending_reapproval & still enabled, got status=%s enabled=%v", rec.Status, rec.Enabled)
	}
	if rec.ActiveVersion != "1.0.0" || rec.Manifest.Version != "1.0.0" {
		t.Fatalf("expected active_version/manifest preserved at 1.0.0, got active=%s manifest=%s", rec.ActiveVersion, rec.Manifest.Version)
	}

	// The console needs to show what is being approved: the staged upgrade's added
	// permissions are exposed as a pending diff and its manifest is readable.
	if rec.PendingPermissionDiff == nil || !rec.PendingPermissionDiff.HasExpansion() {
		t.Fatalf("expected a pending permission diff for the staged upgrade, got %+v", rec.PendingPermissionDiff)
	}
	if got := rec.PendingPermissionDiff.AddedHostCapabilities; len(got) != 1 || got[0] != "net:http@1" {
		t.Fatalf("expected net:http@1 as the added host capability, got %v", got)
	}
	if sm, ok := svc.StagedManifest(ctx, rec); !ok || sm.Version != "2.0.0" {
		t.Fatalf("expected staged manifest 2.0.0, got ok=%v version=%s", ok, sm.Version)
	}

	// Operator approves expanded permissions via RestorePlugin.
	restored, err := svc.RestorePlugin(ctx, "live-up", true, []string{"mail:read", "mail:send"}, nil, []string{"core:kv@1", "net:http@1"})
	if err != nil {
		t.Fatalf("RestorePlugin: %v", err)
	}
	if !restored.Enabled || restored.ActiveVersion != "2.0.0" || restored.Manifest.Version != "2.0.0" {
		t.Fatalf("expected promoted 2.0.0 running, got %+v", restored)
	}
}

func TestEnablePluginWithOptionsChecksCompatAndPersistsExplicitHostCaps(t *testing.T) {
	store := newMemoryStore()
	pubB64, priv, err := GeneratePublisherKeypair()
	if err != nil {
		t.Fatalf("GeneratePublisherKeypair: %v", err)
	}
	store.trustedPublishers["acme"] = TrustedPublisherRecord{
		Publisher:    "acme",
		PublicKeyB64: pubB64,
	}
	svc, err := NewService(store, &fakeBinder{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	svc.SetCoreVersion("1.0.0")
	ctx := context.Background()

	// Explicit empty approved_host_capabilities persists [] instead of granting all manifest capabilities.
	compatArchive, _, _, err := PackArchive(PackageArchive{
		Manifest: Manifest{
			SchemaVersion:    SupportedSchemaVersion,
			ID:               "cap-check",
			Version:          "1.0.0",
			Publisher:        "acme",
			Scopes:           []string{"mail:read"},
			HostCapabilities: []string{"core:kv@1", "net:http@1"},
			Compatibility:    &CompatibilityManifest{CoreSDK: "^2.0.0", HostABI: "^2.0.0", HostAPI: "^1.0.0", UrmailVersion: "^1.0.0"},
			ConfigSchema:     json.RawMessage(`{"type":"object"}`),
		},
		WasmBytes: []byte("\x00asm\x01\x00\x00\x00"),
	}, priv)
	if err != nil {
		t.Fatalf("PackArchive: %v", err)
	}
	if _, err := svc.InstallPackage(ctx, compatArchive, false); err != nil {
		t.Fatalf("InstallPackage: %v", err)
	}
	enabled, err := svc.EnablePluginWithOptions(ctx, "cap-check", EnablePluginOptions{
		ApprovedScopes:           []string{"mail:read"},
		ApprovedHostCapabilities: []string{},
	})
	if err != nil {
		t.Fatalf("EnablePluginWithOptions: %v", err)
	}
	if len(enabled.ApprovedHostCapabilities) != 0 {
		t.Fatalf("expected empty ApprovedHostCapabilities, got %v", enabled.ApprovedHostCapabilities)
	}

	// Incompatible plugin cannot be enabled or rolled back to.
	incompatArchive, _, _, err := PackArchive(PackageArchive{
		Manifest: Manifest{
			SchemaVersion: SupportedSchemaVersion,
			ID:            "incompat-plug",
			Version:       "1.0.0",
			Publisher:     "acme",
			Compatibility: &CompatibilityManifest{CoreSDK: "^2.0.0", HostABI: ">=99.0.0", HostAPI: "^1.0.0", UrmailVersion: "^1.0.0"},
			ConfigSchema:  json.RawMessage(`{"type":"object"}`),
		},
		WasmBytes: []byte("\x00asm\x01\x00\x00\x00"),
	}, priv)
	if err != nil {
		t.Fatalf("PackArchive incompat: %v", err)
	}
	if _, err := svc.InstallPackageWithOptions(ctx, incompatArchive, InstallPackageOptions{ForceInstallDisabled: true}); err != nil {
		t.Fatalf("InstallPackageWithOptions: %v", err)
	}
	if _, err := svc.EnablePlugin(ctx, "incompat-plug", nil, nil); err == nil {
		t.Fatal("expected CompatibilityError on EnablePlugin for incompatible plugin")
	}
	if _, err := svc.RollbackPlugin(ctx, "incompat-plug", "1.0.0"); err == nil {
		t.Fatal("expected CompatibilityError on RollbackPlugin for incompatible version")
	}
}

func TestInstallPackageInstallSourceAndRejectDowngrade(t *testing.T) {
	ctx := context.Background()
	store := newMemoryStore()
	svc, err := NewService(store, &fakeBinder{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	svc.SetCoreVersion("1.2.0")

	pubB64, priv, err := GeneratePublisherKeypair()
	if err != nil {
		t.Fatalf("GeneratePublisherKeypair: %v", err)
	}
	if _, err := store.UpsertTrustedPublisher(ctx, TrustedPublisherRecord{
		Publisher:    "acme",
		PublicKeyB64: pubB64,
	}); err != nil {
		t.Fatalf("UpsertTrustedPublisher: %v", err)
	}

	packVer := func(ver string) []byte {
		manifestJSON, _ := json.Marshal(Manifest{
			SchemaVersion: SupportedSchemaVersion,
			ID:            "downgrade-plug",
			Version:       ver,
			Publisher:     "acme",
			Compatibility: &CompatibilityManifest{CoreSDK: "^2.0.0", HostABI: ">=2.0.0 <3.0.0", HostAPI: "^1.0.0", UrmailVersion: "^1.0.0"},
			ConfigSchema:  json.RawMessage(`{"type":"object"}`),
		})
		raw, _, _, err := PackArchive(PackageArchive{
			ManifestRaw: manifestJSON,
			WasmBytes:   []byte("\x00asm\x01\x00\x00\x00"),
		}, priv)
		if err != nil {
			t.Fatalf("PackArchive %s: %v", ver, err)
		}
		return raw
	}

	v2 := packVer("2.0.0")
	v1 := packVer("1.0.0")

	if _, err := svc.InstallPackageWithOptions(ctx, v2, InstallPackageOptions{
		InstallSource:   "catalog",
		RejectDowngrade: true,
	}); err != nil {
		t.Fatalf("install v2: %v", err)
	}

	rec, err := svc.GetPlugin(ctx, "downgrade-plug")
	if err != nil {
		t.Fatalf("GetPlugin: %v", err)
	}
	if rec.InstallSource != "catalog" {
		t.Fatalf("InstallSource = %q, want catalog", rec.InstallSource)
	}

	// Equal version rejected when RejectDowngrade is true.
	if _, err := svc.InstallPackageWithOptions(ctx, v2, InstallPackageOptions{
		InstallSource:   "catalog",
		RejectDowngrade: true,
	}); !errors.Is(err, ErrDowngradeNotAllowed) {
		t.Fatalf("expected ErrDowngradeNotAllowed for equal version, got %v", err)
	}

	// Older version rejected when RejectDowngrade is true.
	if _, err := svc.InstallPackageWithOptions(ctx, v1, InstallPackageOptions{
		InstallSource:   "catalog",
		RejectDowngrade: true,
	}); !errors.Is(err, ErrDowngradeNotAllowed) {
		t.Fatalf("expected ErrDowngradeNotAllowed for older version, got %v", err)
	}

	// Allowed when RejectDowngrade is false (e.g. upload).
	if _, err := svc.InstallPackageWithOptions(ctx, v1, InstallPackageOptions{
		InstallSource: "upload",
	}); err != nil {
		t.Fatalf("expected v1 install without RejectDowngrade to succeed, got %v", err)
	}
	rec, _ = svc.GetPlugin(ctx, "downgrade-plug")
	if rec.InstallSource != "upload" {
		t.Fatalf("InstallSource = %q, want upload", rec.InstallSource)
	}
}

func TestUninstallPluginWithOptionsPreservedAndPurge(t *testing.T) {
	store := newMemoryStore()
	svc, err := NewService(store, &fakeBinder{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	ctx := context.Background()

	pub, priv, err := GeneratePublisherKeypair()
	if err != nil {
		t.Fatalf("GeneratePublisherKeypair: %v", err)
	}
	store.trustedPublishers["acme"] = TrustedPublisherRecord{Publisher: "acme", PublicKeyB64: pub}

	archive, _, _, err := PackArchive(PackageArchive{
		Manifest: Manifest{
			SchemaVersion: SupportedSchemaVersion,
			Compatibility: &CompatibilityManifest{CoreSDK: "^2.0.0"},
			ID:            "preserve-plug",
			Version:       "1.0.0",
			Name:          "Preserve Plug",
			Publisher:     "acme",
			ConfigSchema:  json.RawMessage(`{"type":"object"}`),
		},
		WasmBytes: []byte("\x00asm\x01\x00\x00\x00"),
	}, priv)
	if err != nil {
		t.Fatalf("PackArchive: %v", err)
	}
	if _, err := svc.InstallPackageWithOptions(ctx, archive, InstallPackageOptions{AllowUnsigned: true}); err != nil {
		t.Fatalf("InstallPackageWithOptions: %v", err)
	}
	if err := store.SetConfigEncryptedV2(ctx, "preserve-plug", "enc-secret"); err != nil {
		t.Fatalf("SetConfigEncryptedV2: %v", err)
	}
	if err := store.KVPut(ctx, "preserve-plug", "k1", []byte("v1"), nil); err != nil {
		t.Fatalf("KVPut: %v", err)
	}
	if _, err := store.SetPluginDomainScope(ctx, "preserve-plug", "selected", []int64{10, 20}); err != nil {
		t.Fatalf("SetPluginDomainScope: %v", err)
	}

	// Uninstall with PurgeData=false preserves config, domain scope, and KV.
	if err := svc.UninstallPluginWithOptions(ctx, "preserve-plug", UninstallOptions{PurgeData: false}); err != nil {
		t.Fatalf("UninstallPluginWithOptions(false): %v", err)
	}
	if _, err := svc.GetPlugin(ctx, "preserve-plug"); !errors.Is(err, ErrPluginNotFound) {
		t.Fatalf("expected ErrPluginNotFound after uninstall, got %v", err)
	}
	if kvRec, err := store.KVGet(ctx, "preserve-plug", "k1"); err != nil || string(kvRec.Value) != "v1" {
		t.Fatalf("expected KV preserved, got %+v, err=%v", kvRec, err)
	}

	// Reinstall restores config and domain scope.
	if _, err := svc.InstallPackageWithOptions(ctx, archive, InstallPackageOptions{AllowUnsigned: true}); err != nil {
		t.Fatalf("reinstall: %v", err)
	}
	enc, err := store.GetConfigEncryptedV2(ctx, "preserve-plug")
	if err != nil || enc != "enc-secret" {
		t.Fatalf("expected restored config 'enc-secret', got %q, err=%v", enc, err)
	}
	scope, ids, err := store.GetPluginDomainScope(ctx, "preserve-plug")
	if err != nil || scope != "selected" || len(ids) != 2 || ids[0] != 10 || ids[1] != 20 {
		t.Fatalf("expected restored domain scope selected [10,20], got %q %v err=%v", scope, ids, err)
	}

	// Uninstall with PurgeData=true deletes KV and preserved config.
	if err := svc.UninstallPluginWithOptions(ctx, "preserve-plug", UninstallOptions{PurgeData: true}); err != nil {
		t.Fatalf("UninstallPluginWithOptions(true): %v", err)
	}
	if _, err := store.KVGet(ctx, "preserve-plug", "k1"); !errors.Is(err, ErrKVNotFound) {
		t.Fatalf("expected ErrKVNotFound after purge, got %v", err)
	}
	if _, err := svc.InstallPackageWithOptions(ctx, archive, InstallPackageOptions{AllowUnsigned: true}); err != nil {
		t.Fatalf("reinstall after purge: %v", err)
	}
	enc, _ = store.GetConfigEncryptedV2(ctx, "preserve-plug")
	if enc != "" {
		t.Fatalf("expected empty config after purge, got %q", enc)
	}
}

func TestUninstallPluginCallsLifecycleHookBestEffort(t *testing.T) {
	ctx := context.Background()
	store := newMemoryStore()
	binder := &fakeBinder{}
	svc, err := NewService(store, binder)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	var calledPlugin, calledEvent string
	var calledPurge bool
	svc.SetLifecycleHook(func(_ context.Context, pluginID, event string, purgeData bool) error {
		calledPlugin = pluginID
		calledEvent = event
		calledPurge = purgeData
		return errors.New("simulated host unreachable")
	})

	_, priv, err := GeneratePublisherKeypair()
	if err != nil {
		t.Fatalf("GeneratePublisherKeypair: %v", err)
	}
	archive, _, _, err := PackArchive(PackageArchive{
		Manifest: Manifest{
			SchemaVersion: SupportedSchemaVersion,
			Compatibility: &CompatibilityManifest{CoreSDK: "^2.0.0"},
			ID:            "hook-plug",
			Version:       "1.0.0",
			Name:          "Hook Plug",
			Publisher:     "acme",
			ConfigSchema:  json.RawMessage(`{"type":"object"}`),
		},
		WasmBytes: []byte("\x00asm\x01\x00\x00\x00"),
	}, priv)
	if err != nil {
		t.Fatalf("PackArchive: %v", err)
	}
	if _, err := svc.InstallPackageWithOptions(ctx, archive, InstallPackageOptions{AllowUnsigned: true}); err != nil {
		t.Fatalf("InstallPackageWithOptions: %v", err)
	}

	if err := svc.UninstallPluginWithOptions(ctx, "hook-plug", UninstallOptions{PurgeData: true}); err != nil {
		t.Fatalf("expected uninstall to succeed even when lifecycle hook fails, got: %v", err)
	}
	if calledPlugin != "hook-plug" || calledEvent != "on_uninstall" || !calledPurge {
		t.Fatalf("unexpected hook args: plugin=%q event=%q purge=%v", calledPlugin, calledEvent, calledPurge)
	}
}
