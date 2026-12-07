// Package marketplace implements the integration marketplace catalog,
// Ed25519-signed remote index verification, and per-tenant unified catalog views.
package marketplace

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// EntryKind distinguishes operator-installed plugins from external OAuth apps.
type EntryKind string

// Marketplace entry kinds.
const (
	KindPlugin   EntryKind = "plugin"
	KindOAuthApp EntryKind = "oauth_app"
)

var (
	// ErrInvalidPublicKey is returned when the Ed25519 public key has an invalid length.
	ErrInvalidPublicKey = errors.New("marketplace: invalid ed25519 public key")
	// ErrEmptyIndex is returned when the remote index payload is empty.
	ErrEmptyIndex = errors.New("marketplace: empty remote index")
	// ErrInvalidSignature is returned when the base64 signature is malformed or fails Ed25519 verification.
	ErrInvalidSignature = errors.New("marketplace: invalid index signature")
	// ErrInvalidIndex is returned when the remote index JSON or metadata is malformed.
	ErrInvalidIndex = errors.New("marketplace: invalid remote index")
	// ErrIndexExpired is returned when the remote index has no expiration or is already expired.
	ErrIndexExpired = errors.New("marketplace: remote index is expired")
	// ErrInvalidTenantID is returned when ListCatalog is called with an empty tenant ID.
	ErrInvalidTenantID = errors.New("marketplace: tenant_id must not be empty")
	// ErrInvalidEntry is returned when a catalog entry fails validation.
	ErrInvalidEntry = errors.New("marketplace: invalid catalog entry")
)

// IndexEntry describes a single plugin or external OAuth application in a local or remote catalog.
type IndexEntry struct {
	ID          string    `json:"id"`
	Kind        EntryKind `json:"kind"`
	Name        string    `json:"name"`
	Description string    `json:"description,omitempty"`
	Version     string    `json:"version,omitempty"`
	Image       string    `json:"image,omitempty"`
	Digest      string    `json:"digest,omitempty"`
	Scopes      []string  `json:"scopes,omitempty"`
	HomepageURL string    `json:"homepage_url,omitempty"`
	ClientID    string    `json:"client_id,omitempty"`
	Source      string    `json:"source,omitempty"`
}

// RemoteIndex is the signed JSON payload distributed by a remote marketplace index.
type RemoteIndex struct {
	Version     string       `json:"version"`
	GeneratedAt time.Time    `json:"generated_at"`
	ExpiresAt   time.Time    `json:"expires_at"`
	Entries     []IndexEntry `json:"entries"`
}

// PluginInstallation represents a plugin installed at the platform/operator level.
type PluginInstallation struct {
	PluginID    string    `json:"plugin_id"`
	Name        string    `json:"name,omitempty"`
	Description string    `json:"description,omitempty"`
	Scopes      []string  `json:"scopes,omitempty"`
	Version     string    `json:"version"`
	Digest      string    `json:"digest"`
	InstalledAt time.Time `json:"installed_at"`
}

// TenantPluginState represents a tenant's enablement state for an installed plugin.
type TenantPluginState struct {
	TenantID  string    `json:"tenant_id"`
	PluginID  string    `json:"plugin_id"`
	Enabled   bool      `json:"enabled"`
	UpdatedAt time.Time `json:"updated_at"`
}

// OAuthAppAuthorization represents an external OAuth application authorized for a tenant.
type OAuthAppAuthorization struct {
	TenantID     string    `json:"tenant_id"`
	AppID        string    `json:"app_id"`
	ClientID     string    `json:"client_id"`
	Name         string    `json:"name"`
	Description  string    `json:"description,omitempty"`
	Scopes       []string  `json:"scopes,omitempty"`
	Authorized   bool      `json:"authorized"`
	AuthorizedAt time.Time `json:"authorized_at"`
}

// CatalogItem is the unified per-tenant view of a marketplace entry.
type CatalogItem struct {
	ID          string    `json:"id"`
	Kind        EntryKind `json:"kind"`
	Name        string    `json:"name"`
	Description string    `json:"description,omitempty"`
	Version     string    `json:"version,omitempty"`
	Source      string    `json:"source"`
	Scopes      []string  `json:"scopes,omitempty"`
	Installed   bool      `json:"installed"`
	Enabled     bool      `json:"enabled"`
	Image       string    `json:"image,omitempty"`
	Digest      string    `json:"digest,omitempty"`
	ClientID    string    `json:"client_id,omitempty"`
}

// StateStore supplies platform plugin installations and per-tenant plugin/OAuth state.
type StateStore interface {
	ListInstalledPlugins(ctx context.Context) ([]PluginInstallation, error)
	ListTenantPluginStates(ctx context.Context, tenantID string) ([]TenantPluginState, error)
	ListTenantOAuthApps(ctx context.Context, tenantID string) ([]OAuthAppAuthorization, error)
}

// MemoryStore is an in-memory StateStore suitable for tests and single-node setups.
type MemoryStore struct {
	mu            sync.RWMutex
	installed     map[string]PluginInstallation
	tenantPlugins map[string]map[string]TenantPluginState
	tenantOAuth   map[string]map[string]OAuthAppAuthorization
}

// NewMemoryStore creates an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		installed:     make(map[string]PluginInstallation),
		tenantPlugins: make(map[string]map[string]TenantPluginState),
		tenantOAuth:   make(map[string]map[string]OAuthAppAuthorization),
	}
}

// SetInstalledPlugin records or updates an operator-installed plugin.
func (m *MemoryStore) SetInstalledPlugin(inst PluginInstallation) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.installed[inst.PluginID] = inst
}

// SetTenantPluginState records or updates a tenant's enablement state for a plugin.
func (m *MemoryStore) SetTenantPluginState(state TenantPluginState) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.tenantPlugins[state.TenantID] == nil {
		m.tenantPlugins[state.TenantID] = make(map[string]TenantPluginState)
	}
	m.tenantPlugins[state.TenantID][state.PluginID] = state
}

// SetTenantOAuthApp records or updates an external OAuth app authorization for a tenant.
func (m *MemoryStore) SetTenantOAuthApp(auth OAuthAppAuthorization) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.tenantOAuth[auth.TenantID] == nil {
		m.tenantOAuth[auth.TenantID] = make(map[string]OAuthAppAuthorization)
	}
	m.tenantOAuth[auth.TenantID][auth.AppID] = auth
}

// ListInstalledPlugins returns all operator-installed plugins.
func (m *MemoryStore) ListInstalledPlugins(ctx context.Context) ([]PluginInstallation, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]PluginInstallation, 0, len(m.installed))
	for _, inst := range m.installed {
		out = append(out, inst)
	}
	return out, nil
}

// ListTenantPluginStates returns plugin enablement states for tenantID.
func (m *MemoryStore) ListTenantPluginStates(ctx context.Context, tenantID string) ([]TenantPluginState, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	byPlugin := m.tenantPlugins[tenantID]
	out := make([]TenantPluginState, 0, len(byPlugin))
	for _, st := range byPlugin {
		out = append(out, st)
	}
	return out, nil
}

// ListTenantOAuthApps returns external OAuth app authorizations for tenantID.
func (m *MemoryStore) ListTenantOAuthApps(ctx context.Context, tenantID string) ([]OAuthAppAuthorization, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	byApp := m.tenantOAuth[tenantID]
	out := make([]OAuthAppAuthorization, 0, len(byApp))
	for _, app := range byApp {
		app.Scopes = cloneStrings(app.Scopes)
		out = append(out, app)
	}
	return out, nil
}

// Options configures a marketplace Service.
type Options struct {
	LocalCatalog []IndexEntry
	Store        StateStore
	Now          func() time.Time
}

// Service manages the local catalog, verified remote index, and unified per-tenant catalog.
type Service struct {
	mu           sync.RWMutex
	localCatalog map[string]IndexEntry
	remoteIndex  *RemoteIndex
	store        StateStore
	now          func() time.Time
}

// New constructs a marketplace Service.
func New(opts Options) (*Service, error) {
	store := opts.Store
	if store == nil {
		store = NewMemoryStore()
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}

	svc := &Service{
		localCatalog: make(map[string]IndexEntry, len(opts.LocalCatalog)),
		store:        store,
		now:          nowFn,
	}
	for _, entry := range opts.LocalCatalog {
		if err := svc.RegisterLocal(entry); err != nil {
			return nil, err
		}
	}
	return svc, nil
}

// RegisterLocal validates and adds or updates an entry in the local catalog.
func (s *Service) RegisterLocal(entry IndexEntry) error {
	normalized, err := validateEntry(entry)
	if err != nil {
		return err
	}
	normalized.Source = "local"

	s.mu.Lock()
	defer s.mu.Unlock()
	s.localCatalog[normalized.ID] = normalized
	return nil
}

// VerifyAndLoadIndex verifies the Ed25519 signature of indexJSON against pubKey,
// checks that the index is well-formed and unexpired, and loads it into the service.
// It fails closed on any invalid key, malformed signature, tampered payload, or expiration.
func (s *Service) VerifyAndLoadIndex(indexJSON []byte, sigBase64 string, pubKey ed25519.PublicKey) (*RemoteIndex, error) {
	if len(pubKey) != ed25519.PublicKeySize {
		return nil, ErrInvalidPublicKey
	}
	if len(indexJSON) == 0 {
		return nil, ErrEmptyIndex
	}

	sigText := strings.TrimSpace(sigBase64)
	if sigText == "" {
		return nil, ErrInvalidSignature
	}
	sig, err := base64.StdEncoding.DecodeString(sigText)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return nil, ErrInvalidSignature
	}

	// Verify signature against the exact raw JSON bytes before parsing.
	if !ed25519.Verify(pubKey, indexJSON, sig) {
		return nil, ErrInvalidSignature
	}

	var idx RemoteIndex
	if err := json.Unmarshal(indexJSON, &idx); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidIndex, err)
	}
	if strings.TrimSpace(idx.Version) == "" {
		return nil, fmt.Errorf("%w: missing version", ErrInvalidIndex)
	}

	now := s.now()
	if idx.ExpiresAt.IsZero() || !idx.ExpiresAt.After(now) {
		return nil, ErrIndexExpired
	}

	seen := make(map[string]struct{}, len(idx.Entries))
	validatedEntries := make([]IndexEntry, 0, len(idx.Entries))
	for _, rawEntry := range idx.Entries {
		entry, err := validateEntry(rawEntry)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalidIndex, err)
		}
		if _, dup := seen[entry.ID]; dup {
			return nil, fmt.Errorf("%w: duplicate entry id %q", ErrInvalidIndex, entry.ID)
		}
		seen[entry.ID] = struct{}{}
		entry.Source = "remote"
		validatedEntries = append(validatedEntries, entry)
	}
	idx.Entries = validatedEntries

	s.mu.Lock()
	s.remoteIndex = cloneRemoteIndex(&idx)
	s.mu.Unlock()

	return cloneRemoteIndex(&idx), nil
}

// ListCatalog returns the unified catalog view for tenantID, merging local catalog,
// active verified remote index, operator-installed plugins, and tenant OAuth apps.
func (s *Service) ListCatalog(ctx context.Context, tenantID string) ([]CatalogItem, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		return nil, ErrInvalidTenantID
	}

	items := make(map[string]CatalogItem)

	if ris, ok := s.store.(remoteIndexStore); ok {
		subs, err := ris.ListRemoteIndexes(ctx)
		if err == nil {
			for _, sub := range subs {
				if !sub.Enabled {
					continue
				}
				for _, entry := range sub.CachedEntries {
					items[entry.ID] = catalogItemFromEntry(entry, "remote:"+sub.Name)
				}
			}
		}
	}

	s.mu.RLock()
	if s.remoteIndex != nil && s.remoteIndex.ExpiresAt.After(s.now()) {
		for _, entry := range s.remoteIndex.Entries {
			items[entry.ID] = catalogItemFromEntry(entry, "remote")
		}
	}
	for _, entry := range s.localCatalog {
		items[entry.ID] = catalogItemFromEntry(entry, "local")
	}
	s.mu.RUnlock()

	installedPlugins, err := s.store.ListInstalledPlugins(ctx)
	if err != nil {
		return nil, err
	}
	for _, inst := range installedPlugins {
		id := strings.TrimSpace(inst.PluginID)
		if id == "" {
			continue
		}
		if item, ok := items[id]; ok {
			if item.Kind == KindPlugin {
				item.Installed = true
				if inst.Name != "" && item.Name == "" {
					item.Name = inst.Name
				}
				if inst.Description != "" && item.Description == "" {
					item.Description = inst.Description
				}
				if len(inst.Scopes) > 0 && len(item.Scopes) == 0 {
					item.Scopes = cloneStrings(inst.Scopes)
				}
				if inst.Version != "" {
					item.Version = inst.Version
				}
				if inst.Digest != "" {
					item.Digest = inst.Digest
				}
				items[id] = item
			}
			continue
		}
		name := strings.TrimSpace(inst.Name)
		if name == "" {
			name = id
		}
		items[id] = CatalogItem{
			ID:          id,
			Kind:        KindPlugin,
			Name:        name,
			Description: inst.Description,
			Version:     inst.Version,
			Source:      "local",
			Scopes:      cloneStrings(inst.Scopes),
			Installed:   true,
			Digest:      inst.Digest,
		}
	}

	if tenantID != "0" {
		tenantStates, err := s.store.ListTenantPluginStates(ctx, tenantID)
		if err != nil {
			return nil, err
		}
		for _, st := range tenantStates {
			id := strings.TrimSpace(st.PluginID)
			item, ok := items[id]
			if !ok || item.Kind != KindPlugin || !item.Installed {
				continue
			}
			item.Enabled = st.Enabled
			items[id] = item
		}

		oauthApps, err := s.store.ListTenantOAuthApps(ctx, tenantID)
		if err != nil {
			return nil, err
		}
		for _, app := range oauthApps {
			if strings.HasPrefix(strings.TrimSpace(app.Name), "plugin:") {
				continue
			}
			id := strings.TrimSpace(app.AppID)
			if id == "" {
				continue
			}
			if item, ok := items[id]; ok {
				if item.Kind == KindOAuthApp {
					item.Installed = true
					item.Enabled = app.Authorized
					if item.ClientID == "" {
						item.ClientID = app.ClientID
					}
					items[id] = item
				}
				continue
			}
			name := strings.TrimSpace(app.Name)
			if name == "" {
				name = id
			}
			items[id] = CatalogItem{
				ID:          id,
				Kind:        KindOAuthApp,
				Name:        name,
				Description: app.Description,
				Source:      "tenant_oauth",
				Scopes:      cloneStrings(app.Scopes),
				Installed:   true,
				Enabled:     app.Authorized,
				ClientID:    app.ClientID,
			}
		}
	}

	result := make([]CatalogItem, 0, len(items))
	for _, item := range items {
		result = append(result, item)
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].ID < result[j].ID
	})
	return result, nil
}

func validateEntry(entry IndexEntry) (IndexEntry, error) {
	entry.ID = strings.TrimSpace(entry.ID)
	entry.Name = strings.TrimSpace(entry.Name)
	if entry.ID == "" {
		return IndexEntry{}, fmt.Errorf("%w: empty id", ErrInvalidEntry)
	}
	if entry.Name == "" {
		return IndexEntry{}, fmt.Errorf("%w: empty name for %q", ErrInvalidEntry, entry.ID)
	}
	switch entry.Kind {
	case KindPlugin, KindOAuthApp:
	default:
		return IndexEntry{}, fmt.Errorf("%w: unsupported kind %q", ErrInvalidEntry, entry.Kind)
	}
	entry.Scopes = cloneStrings(entry.Scopes)
	return entry, nil
}

func catalogItemFromEntry(entry IndexEntry, source string) CatalogItem {
	return CatalogItem{
		ID:          entry.ID,
		Kind:        entry.Kind,
		Name:        entry.Name,
		Description: entry.Description,
		Version:     entry.Version,
		Source:      source,
		Scopes:      cloneStrings(entry.Scopes),
		Image:       entry.Image,
		Digest:      entry.Digest,
		ClientID:    entry.ClientID,
	}
}

func cloneRemoteIndex(idx *RemoteIndex) *RemoteIndex {
	if idx == nil {
		return nil
	}
	cp := *idx
	cp.Entries = make([]IndexEntry, len(idx.Entries))
	for i, e := range idx.Entries {
		e.Scopes = cloneStrings(e.Scopes)
		cp.Entries[i] = e
	}
	return &cp
}

func cloneStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

// RemoteIndexSubscription represents a persisted Ed25519-verified remote marketplace index.
type RemoteIndexSubscription struct {
	ID            int64        `json:"id"`
	Name          string       `json:"name"`
	IndexURL      string       `json:"index_url"`
	PublicKeyB64  string       `json:"public_key_b64"`
	Enabled       bool         `json:"enabled"`
	LastSyncedAt  *time.Time   `json:"last_synced_at,omitempty"`
	LastError     string       `json:"last_error,omitempty"`
	CachedEntries []IndexEntry `json:"cached_entries,omitempty"`
	CreatedAt     time.Time    `json:"created_at"`
	UpdatedAt     time.Time    `json:"updated_at"`
}

type remoteIndexStore interface {
	ListRemoteIndexes(ctx context.Context) ([]RemoteIndexSubscription, error)
	AddRemoteIndex(ctx context.Context, name, indexURL, publicKeyB64 string, entries []IndexEntry) (RemoteIndexSubscription, error)
	GetRemoteIndex(ctx context.Context, id int64) (RemoteIndexSubscription, error)
	UpdateRemoteIndexSync(ctx context.Context, id int64, entries []IndexEntry, syncErr string, syncedAt time.Time) (RemoteIndexSubscription, error)
	DeleteRemoteIndex(ctx context.Context, id int64) error
}

// ListRemoteIndexes returns all subscribed remote marketplace indexes.
func (s *Service) ListRemoteIndexes(ctx context.Context) ([]RemoteIndexSubscription, error) {
	ris, ok := s.store.(remoteIndexStore)
	if !ok {
		return nil, nil
	}
	return ris.ListRemoteIndexes(ctx)
}

// AddRemoteIndex validates the Ed25519 public key and persists a remote marketplace index subscription.
func (s *Service) AddRemoteIndex(ctx context.Context, name, indexURL, publicKeyB64 string) (RemoteIndexSubscription, error) {
	ris, ok := s.store.(remoteIndexStore)
	if !ok {
		return RemoteIndexSubscription{}, errors.New("marketplace: remote index storage unsupported")
	}
	name = strings.TrimSpace(name)
	indexURL = strings.TrimSpace(indexURL)
	publicKeyB64 = strings.TrimSpace(publicKeyB64)
	if name == "" || indexURL == "" {
		return RemoteIndexSubscription{}, fmt.Errorf("%w: name and index_url are required", ErrInvalidIndex)
	}
	pubRaw, err := base64.StdEncoding.DecodeString(publicKeyB64)
	if err != nil || len(pubRaw) != ed25519.PublicKeySize {
		return RemoteIndexSubscription{}, ErrInvalidPublicKey
	}
	return ris.AddRemoteIndex(ctx, name, indexURL, publicKeyB64, nil)
}

// DeleteRemoteIndex removes a remote marketplace index subscription.
func (s *Service) DeleteRemoteIndex(ctx context.Context, id int64) error {
	ris, ok := s.store.(remoteIndexStore)
	if !ok {
		return errors.New("marketplace: remote index storage unsupported")
	}
	return ris.DeleteRemoteIndex(ctx, id)
}

// RefreshRemoteIndex fetches <index_url> and <index_url>.sig, verifies Ed25519 signature, and caches entries.
func (s *Service) RefreshRemoteIndex(ctx context.Context, id int64) (RemoteIndexSubscription, error) {
	ris, ok := s.store.(remoteIndexStore)
	if !ok {
		return RemoteIndexSubscription{}, errors.New("marketplace: remote index storage unsupported")
	}
	sub, err := ris.GetRemoteIndex(ctx, id)
	if err != nil {
		return RemoteIndexSubscription{}, err
	}
	pubRaw, err := base64.StdEncoding.DecodeString(sub.PublicKeyB64)
	if err != nil || len(pubRaw) != ed25519.PublicKeySize {
		_, _ = ris.UpdateRemoteIndexSync(ctx, id, sub.CachedEntries, ErrInvalidPublicKey.Error(), s.now())
		return RemoteIndexSubscription{}, ErrInvalidPublicKey
	}

	client := &http.Client{Timeout: 15 * time.Second}
	payloadReq, err := http.NewRequestWithContext(ctx, http.MethodGet, sub.IndexURL, nil)
	if err != nil {
		return RemoteIndexSubscription{}, err
	}
	payloadResp, err := client.Do(payloadReq)
	if err != nil {
		_, _ = ris.UpdateRemoteIndexSync(ctx, id, sub.CachedEntries, err.Error(), s.now())
		return RemoteIndexSubscription{}, err
	}
	defer func() { _ = payloadResp.Body.Close() }()
	if payloadResp.StatusCode != http.StatusOK {
		syncErr := fmt.Sprintf("index fetch status %d", payloadResp.StatusCode)
		_, _ = ris.UpdateRemoteIndexSync(ctx, id, sub.CachedEntries, syncErr, s.now())
		return RemoteIndexSubscription{}, errors.New(syncErr)
	}
	payloadBytes, err := io.ReadAll(io.LimitReader(payloadResp.Body, 4<<20))
	if err != nil {
		return RemoteIndexSubscription{}, err
	}

	sigURL := strings.TrimSuffix(sub.IndexURL, "/") + ".sig"
	sigReq, err := http.NewRequestWithContext(ctx, http.MethodGet, sigURL, nil)
	if err != nil {
		return RemoteIndexSubscription{}, err
	}
	sigResp, err := client.Do(sigReq)
	if err != nil {
		_, _ = ris.UpdateRemoteIndexSync(ctx, id, sub.CachedEntries, err.Error(), s.now())
		return RemoteIndexSubscription{}, err
	}
	defer func() { _ = sigResp.Body.Close() }()
	if sigResp.StatusCode != http.StatusOK {
		syncErr := fmt.Sprintf("signature fetch status %d", sigResp.StatusCode)
		_, _ = ris.UpdateRemoteIndexSync(ctx, id, sub.CachedEntries, syncErr, s.now())
		return RemoteIndexSubscription{}, errors.New(syncErr)
	}
	sigBytes, err := io.ReadAll(io.LimitReader(sigResp.Body, 4096))
	if err != nil {
		return RemoteIndexSubscription{}, err
	}
	sigB64 := strings.TrimSpace(string(sigBytes))

	idx, err := s.VerifyAndLoadIndex(payloadBytes, sigB64, ed25519.PublicKey(pubRaw))
	if err != nil {
		_, _ = ris.UpdateRemoteIndexSync(ctx, id, sub.CachedEntries, err.Error(), s.now())
		return RemoteIndexSubscription{}, err
	}
	return ris.UpdateRemoteIndexSync(ctx, id, idx.Entries, "", s.now())
}

// FindVerifiedEntry searches local and verified remote entries for pluginID.
func (s *Service) FindVerifiedEntry(ctx context.Context, pluginID string) (IndexEntry, bool) {
	items, err := s.ListCatalog(ctx, "0")
	if err != nil {
		return IndexEntry{}, false
	}
	for _, it := range items {
		if it.ID == pluginID {
			return IndexEntry{
				ID:          it.ID,
				Kind:        it.Kind,
				Name:        it.Name,
				Description: it.Description,
				Version:     it.Version,
				Image:       it.Image,
				Digest:      it.Digest,
				Scopes:      it.Scopes,
				ClientID:    it.ClientID,
				Source:      it.Source,
			}, true
		}
	}
	return IndexEntry{}, false
}
