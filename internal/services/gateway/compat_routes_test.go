package gateway

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/platform/principal"
	"github.com/bushixiucai/urmail/internal/services/integration/catalog"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
)

type compatMemPluginStore struct {
	*memPluginStore
	packages         map[string][]plugin.PackageRecord
	safeModeStages   map[string]plugin.HookStageSafeModeRecord
	publishers       map[string]plugin.TrustedPublisherRecord
	capabilities     map[string][]plugin.CapabilityProviderRecord
	configsEncrypted map[string]string
}

var (
	_ plugin.Store       = (*compatMemPluginStore)(nil)
	_ plugin.V2Store     = (*compatMemPluginStore)(nil)
	_ plugin.CompatStore = (*compatMemPluginStore)(nil)
)

func (m *compatMemPluginStore) SavePackage(_ context.Context, pkg plugin.PackageRecord) (plugin.PackageRecord, error) {
	m.packages[pkg.PluginID] = append(m.packages[pkg.PluginID], pkg)
	pl, ok := m.plugins[pkg.PluginID]
	if !ok {
		pl = plugin.PluginRecord{
			ID:        pkg.PluginID,
			Publisher: pkg.Publisher,
		}
	}
	pl.Version = pkg.Version
	pl.ActiveVersion = pkg.Version
	pl.ImageDigest = pkg.Digest
	pl.Manifest = pkg.Manifest
	m.plugins[pkg.PluginID] = pl
	return pkg, nil
}
func (m *compatMemPluginStore) ListPackages(_ context.Context, pluginID string) ([]plugin.PackageRecord, error) {
	return m.packages[pluginID], nil
}
func (m *compatMemPluginStore) GetPackage(_ context.Context, pluginID, version string) (plugin.PackageRecord, error) {
	for _, pkg := range m.packages[pluginID] {
		if pkg.Version == version {
			return pkg, nil
		}
	}
	return plugin.PackageRecord{}, plugin.ErrPackageNotFound
}
func (m *compatMemPluginStore) RollbackPlugin(_ context.Context, pluginID, targetVersion string) (plugin.PluginRecord, error) {
	p, ok := m.plugins[pluginID]
	if !ok {
		return plugin.PluginRecord{}, plugin.ErrPluginNotFound
	}
	p.Version = targetVersion
	p.ActiveVersion = targetVersion
	m.plugins[pluginID] = p
	return p, nil
}
func (m *compatMemPluginStore) GetPluginV2(ctx context.Context, pluginID string) (plugin.PluginRecord, error) {
	return m.GetPlugin(ctx, pluginID)
}
func (m *compatMemPluginStore) SetPluginEnabledV2(_ context.Context, pluginID string, enabled bool, approvedScopes, approvedHosts []string, oauthClientID string) (plugin.PluginRecord, error) {
	p, ok := m.plugins[pluginID]
	if !ok {
		return plugin.PluginRecord{}, plugin.ErrPluginNotFound
	}
	p.Enabled = enabled
	p.ApprovedScopes = slices.Clone(approvedScopes)
	p.ApprovedHosts = slices.Clone(approvedHosts)
	if oauthClientID != "" {
		p.OAuthClientID = oauthClientID
	}
	if enabled {
		p.Status = plugin.StatusRunning
		p.ApprovedByOperator = true
	} else {
		p.Status = plugin.StatusStopped
	}
	m.plugins[pluginID] = p
	return p, nil
}
func (m *compatMemPluginStore) GetConfigEncryptedV2(_ context.Context, pluginID string) (string, error) {
	if m.configsEncrypted == nil {
		return "", nil
	}
	return m.configsEncrypted[pluginID], nil
}
func (m *compatMemPluginStore) SetConfigEncryptedV2(_ context.Context, pluginID, encrypted string) error {
	if m.configsEncrypted == nil {
		m.configsEncrypted = make(map[string]string)
	}
	m.configsEncrypted[pluginID] = encrypted
	return nil
}
func (m *compatMemPluginStore) UpsertTrustedPublisher(_ context.Context, rec plugin.TrustedPublisherRecord) (plugin.TrustedPublisherRecord, error) {
	if m.publishers == nil {
		m.publishers = make(map[string]plugin.TrustedPublisherRecord)
	}
	rec.RevokedAt = nil
	m.publishers[rec.Publisher] = rec
	return rec, nil
}
func (m *compatMemPluginStore) ListTrustedPublishers(_ context.Context) ([]plugin.TrustedPublisherRecord, error) {
	out := make([]plugin.TrustedPublisherRecord, 0, len(m.publishers))
	for _, p := range m.publishers {
		out = append(out, p)
	}
	return out, nil
}
func (m *compatMemPluginStore) GetTrustedPublisher(_ context.Context, publisher string) (plugin.TrustedPublisherRecord, error) {
	p, ok := m.publishers[publisher]
	if !ok {
		return plugin.TrustedPublisherRecord{}, plugin.ErrUntrustedPublisher
	}
	return p, nil
}
func (m *compatMemPluginStore) DeleteTrustedPublisher(_ context.Context, publisher string) error {
	if p, ok := m.publishers[publisher]; ok && p.Builtin {
		return plugin.ErrBuiltinPublisherImmutable
	}
	delete(m.publishers, publisher)
	return nil
}
func (m *compatMemPluginStore) RevokeTrustedPublisher(_ context.Context, publisher string) ([]string, error) {
	p, ok := m.publishers[publisher]
	if !ok {
		return nil, plugin.ErrUntrustedPublisher
	}
	if p.Builtin {
		return nil, plugin.ErrBuiltinPublisherImmutable
	}
	now := time.Now().UTC()
	p.RevokedAt = &now
	m.publishers[publisher] = p
	var disabled []string
	for id, pl := range m.plugins {
		if pl.Publisher == publisher && pl.Enabled {
			pl.Enabled = false
			pl.Status = plugin.StatusStopped
			m.plugins[id] = pl
			disabled = append(disabled, id)
		}
	}
	return disabled, nil
}
func (m *compatMemPluginStore) SetPluginAutoUpdate(_ context.Context, pluginID string, autoUpdate bool) (plugin.PluginRecord, error) {
	p, ok := m.plugins[pluginID]
	if !ok {
		return plugin.PluginRecord{}, plugin.ErrPluginNotFound
	}
	p.AutoUpdate = autoUpdate
	m.plugins[pluginID] = p
	return p, nil
}
func (m *compatMemPluginStore) UpsertAccountLink(_ context.Context, rec plugin.AccountLinkRecord) (plugin.AccountLinkRecord, error) {
	return rec, nil
}
func (m *compatMemPluginStore) GetAccountLink(_ context.Context, _, _ int64) (plugin.AccountLinkRecord, error) {
	return plugin.AccountLinkRecord{}, plugin.ErrAccountLinkNotFound
}
func (m *compatMemPluginStore) ListAccountLinks(_ context.Context, _ int64, _ plugin.AccountLinkFilter) ([]plugin.AccountLinkRecord, error) {
	return nil, nil
}
func (m *compatMemPluginStore) UpdateAccountLink(_ context.Context, _, _ int64, _ json.RawMessage, _ *bool) (plugin.AccountLinkRecord, error) {
	return plugin.AccountLinkRecord{}, nil
}
func (m *compatMemPluginStore) RevokeAccountLink(_ context.Context, _, _ int64) error {
	return nil
}
func (m *compatMemPluginStore) CreateBindToken(_ context.Context, rec plugin.BindTokenRecord) (plugin.BindTokenRecord, error) {
	return rec, nil
}
func (m *compatMemPluginStore) GetBindToken(_ context.Context, _ int64, _ string) (plugin.BindTokenRecord, error) {
	return plugin.BindTokenRecord{}, plugin.ErrBindTokenInvalid
}
func (m *compatMemPluginStore) ConsumeBindToken(_ context.Context, _ int64, _, _ string, _ *int64, _ json.RawMessage) (plugin.AccountLinkRecord, error) {
	return plugin.AccountLinkRecord{}, nil
}
func (m *compatMemPluginStore) CancelBindToken(_ context.Context, _ int64, _ string) error {
	return nil
}
func (m *compatMemPluginStore) KVGet(_ context.Context, _, _ string) (plugin.KVRecord, error) {
	return plugin.KVRecord{}, plugin.ErrKVNotFound
}
func (m *compatMemPluginStore) KVPut(_ context.Context, _, _ string, _ []byte, _ *time.Time) error {
	return nil
}
func (m *compatMemPluginStore) KVDelete(_ context.Context, _, _ string) error { return nil }
func (m *compatMemPluginStore) KVList(_ context.Context, _, _ string, _ int) ([]plugin.KVRecord, error) {
	return nil, nil
}
func (m *compatMemPluginStore) CreateApprovalChallenge(_ context.Context, rec plugin.ApprovalChallengeRecord) (plugin.ApprovalChallengeRecord, error) {
	return rec, nil
}
func (m *compatMemPluginStore) RespondApprovalChallenge(_ context.Context, _, _, _, _, _ string) (plugin.ApprovalChallengeRecord, error) {
	return plugin.ApprovalChallengeRecord{}, nil
}
func (m *compatMemPluginStore) SetPluginCompatState(_ context.Context, pluginID string, state plugin.CompatStateUpdate) (plugin.PluginRecord, error) {
	p, ok := m.plugins[pluginID]
	if !ok {
		return plugin.PluginRecord{}, plugin.ErrPluginNotFound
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
		p.ApprovedScopes = slices.Clone(state.ApprovedScopes)
		p.ApprovedHosts = slices.Clone(state.ApprovedHosts)
		p.ApprovedHostCapabilities = slices.Clone(state.ApprovedHostCapabilities)
		p.ApprovedHooks = slices.Clone(state.ApprovedHooks)
	}
	m.plugins[pluginID] = p
	return p, nil
}
func (m *compatMemPluginStore) SyncPluginHooksAndCapabilities(_ context.Context, _ string, _ plugin.Manifest, _ bool) error {
	return nil
}
func (m *compatMemPluginStore) UpsertHookStageSafeMode(_ context.Context, stage string, reason json.RawMessage) error {
	m.safeModeStages[stage] = plugin.HookStageSafeModeRecord{Stage: stage, Reason: reason, EnteredAt: time.Now().UTC()}
	return nil
}
func (m *compatMemPluginStore) DeleteHookStageSafeMode(_ context.Context, stage string) error {
	delete(m.safeModeStages, stage)
	return nil
}
func (m *compatMemPluginStore) ListHookStageSafeModes(_ context.Context) ([]plugin.HookStageSafeModeRecord, error) {
	out := make([]plugin.HookStageSafeModeRecord, 0, len(m.safeModeStages))
	for _, sm := range m.safeModeStages {
		out = append(out, sm)
	}
	return out, nil
}
func (m *compatMemPluginStore) AckHookStageSafeMode(_ context.Context, stage string, actorUserID int64) error {
	sm, ok := m.safeModeStages[stage]
	if !ok {
		return plugin.ErrSafeModeStageNotFound
	}
	now := time.Now().UTC()
	sm.AckedBy = &actorUserID
	sm.AckedAt = &now
	m.safeModeStages[stage] = sm
	return nil
}

func (m *compatMemPluginStore) SetPluginDomainScope(_ context.Context, pluginID, scope string, domainIDs []int64) (plugin.PluginRecord, error) {
	p, ok := m.plugins[pluginID]
	if !ok {
		return plugin.PluginRecord{}, plugin.ErrPluginNotFound
	}
	p.DomainScope = scope
	if scope == "selected" {
		p.DomainIDs = slices.Clone(domainIDs)
	} else {
		p.DomainIDs = nil
	}
	m.plugins[pluginID] = p
	return p, nil
}

func (m *compatMemPluginStore) GetPluginDomainScope(_ context.Context, pluginID string) (string, []int64, error) {
	p, ok := m.plugins[pluginID]
	if !ok {
		return "", nil, plugin.ErrPluginNotFound
	}
	scope := p.DomainScope
	if scope == "" {
		scope = "all"
	}
	return scope, slices.Clone(p.DomainIDs), nil
}

func (m *compatMemPluginStore) IsPluginAllowedForDomain(_ context.Context, pluginID string, domainID int64) (bool, error) {
	p, ok := m.plugins[pluginID]
	if !ok {
		return false, plugin.ErrPluginNotFound
	}
	if p.DomainScope != "selected" {
		return true, nil
	}
	return slices.Contains(p.DomainIDs, domainID), nil
}

func (m *compatMemPluginStore) ListCapabilityProviders(_ context.Context, capability string, domainID int64) ([]plugin.CapabilityProviderRecord, error) {
	var out []plugin.CapabilityProviderRecord
	for capName, list := range m.capabilities {
		if capability != "" && capName != capability {
			continue
		}
		for _, rec := range list {
			if !rec.Enabled {
				continue
			}
			if domainID > 0 {
				allowed, err := m.IsPluginAllowedForDomain(context.Background(), rec.PluginID, domainID)
				if err != nil || !allowed {
					continue
				}
			}
			out = append(out, rec)
		}
	}
	return out, nil
}

func (m *compatMemPluginStore) SetDefaultCapabilityProvider(_ context.Context, capability, pluginID string) error {
	list, ok := m.capabilities[capability]
	if !ok {
		return plugin.ErrPluginNotFound
	}
	found := false
	for i := range list {
		if list[i].PluginID == pluginID {
			list[i].IsDefault = true
			found = true
		} else {
			list[i].IsDefault = false
		}
	}
	if !found {
		return plugin.ErrPluginNotFound
	}
	m.capabilities[capability] = list
	return nil
}

func buildCompatTestArchive(t *testing.T, manifest plugin.Manifest, wasmBytes []byte, priv ed25519.PrivateKey) []byte {
	t.Helper()
	manifestRaw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	b, _, _, err := plugin.PackArchive(plugin.PackageArchive{
		ManifestRaw: manifestRaw,
		WasmBytes:   wasmBytes,
	}, priv)
	if err != nil {
		t.Fatalf("PackArchive: %v", err)
	}
	return b
}

func TestNormalizeCoreVersion(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", "1.0.0"},
		{"dev", "1.0.0"},
		{"DEV", "1.0.0"},
		{"not-semver", "1.0.0"},
		{"1.2.3", "1.2.3"},
		{"v2.1.0", "2.1.0"},
	}
	for _, tc := range cases {
		if got := normalizeCoreVersion(tc.in); got != tc.want {
			t.Errorf("normalizeCoreVersion(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestRunBootCompatibilityCheck_NilSafe(t *testing.T) {
	svc, err := New(Options{CoreVersion: "dev"})
	if err != nil {
		t.Fatalf("gateway.New: %v", err)
	}
	if err := svc.RunBootCompatibilityCheck(context.Background(), nil); err != nil {
		t.Fatalf("expected nil error when plugins service is nil, got %v", err)
	}
}

func TestOpenAPIPluginCompatRoutes(t *testing.T) {
	store := &compatMemPluginStore{
		memPluginStore: &memPluginStore{
			tenants: make(map[string]plugin.TenantPluginRecord),
			plugins: map[string]plugin.PluginRecord{
				"ready-plugin": {
					ID:                       "ready-plugin",
					Version:                  "1.0.0",
					ActiveVersion:            "1.0.0",
					Status:                   plugin.StatusReadyToRestore,
					ApprovedByOperator:       true,
					WasEnabledBeforeIncompat: true,
					ApprovedScopes:           []string{"mail:read"},
					ApprovedHosts:            []string{"api.example.com"},
					ApprovedHostCapabilities: []string{"core:api@1"},
					DomainScope:              "all",
					AutoUpdate:               true,
					WarningUntested:          true,
					CheckedCoreVersion:       "1.0.0",
					Manifest: plugin.Manifest{
						SchemaVersion:    4,
						ID:               "ready-plugin",
						Version:          "1.0.0",
						Scopes:           []string{"mail:read"},
						AllowedHosts:     []string{"api.example.com"},
						HostCapabilities: []string{"core:api@1"},
						Compatibility: &plugin.CompatibilityManifest{
							CoreSDK:       "^2.0.0",
							HostABI:       ">=2.0.0 <3.0.0",
							HostAPI:       ">=1.0.0 <2.0.0",
							UrmailVersion: ">=1.0.0",
						},
					},
				},
				"reapprove-plugin": {
					ID:                       "reapprove-plugin",
					Version:                  "2.0.0",
					ActiveVersion:            "2.0.0",
					Status:                   plugin.StatusPendingReapproval,
					WasEnabledBeforeIncompat: true,
					ApprovedScopes:           []string{"mail:read"},
					Manifest: plugin.Manifest{
						SchemaVersion: 4,
						ID:            "reapprove-plugin",
						Version:       "2.0.0",
						Scopes:        []string{"mail:read", "mail:send"},
						AllowedHosts:  []string{"api.example.com"},
						Compatibility: &plugin.CompatibilityManifest{
							CoreSDK:       "^2.0.0",
							HostABI:       ">=2.0.0 <3.0.0",
							HostAPI:       ">=1.0.0 <2.0.0",
							UrmailVersion: ">=1.0.0",
						},
					},
				},
			},
		},
		packages:   make(map[string][]plugin.PackageRecord),
		publishers: make(map[string]plugin.TrustedPublisherRecord),
		safeModeStages: map[string]plugin.HookStageSafeModeRecord{
			"smtp.inbound@1": {
				Stage:  "smtp.inbound@1",
				Reason: json.RawMessage(`{"plugin_id":"broken"}`),
			},
		},
	}
	store.plugins["broken-incompat"] = plugin.PluginRecord{
		ID:     "broken-incompat",
		Status: plugin.StatusDisabledIncompatible,
		ApprovedHooks: []plugin.HookManifest{
			{Stage: "smtp.inbound@1", SecurityCritical: true, FailPolicy: plugin.FailPolicyClosed},
		},
	}
	pluginSvc, err := plugin.NewService(store, memPluginBinder{})
	if err != nil {
		t.Fatalf("plugin.NewService: %v", err)
	}

	svc, err := New(Options{
		CoreVersion: "1.0.0",
		OpenAPI: &OpenAPIDeps{
			Plugins: pluginSvc,
			SessionResolver: func(_ context.Context, _ *http.Request) (*principal.Principal, error) {
				return &principal.Principal{
					UserID:       1,
					TenantID:     1,
					Role:         "platform_admin",
					IsSuperAdmin: true,
					AuthType:     principal.AuthTypeSession,
					Scopes:       []string{"plugins:read", "plugins:write"},
				}, nil
			},
			StepUpVerifier: func(_ context.Context, _ *http.Request, tok string) (string, error) {
				if tok == "valid-step-up" {
					return "totp", nil
				}
				return "", errors.New("invalid step-up")
			},
		},
	})
	if err != nil {
		t.Fatalf("gateway.New: %v", err)
	}

	t.Run("GET /plugins includes v3 compat fields", func(t *testing.T) {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/open/v1/plugins", nil)
		req.Header.Set("Authorization", "Bearer session-tok")
		w := httptest.NewRecorder()
		svc.Router().ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
		}
		var body struct {
			Plugins []map[string]any `json:"plugins"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if len(body.Plugins) != 3 {
			t.Fatalf("expected 3 plugins, got %d", len(body.Plugins))
		}
		var foundReady bool
		for _, pl := range body.Plugins {
			if pl["id"] == "ready-plugin" {
				foundReady = true
				if pl["checked_core_version"] != "1.0.0" {
					t.Fatalf("expected checked_core_version 1.0.0, got %v", pl["checked_core_version"])
				}
				if pl["was_enabled_before_incompat"] != true {
					t.Fatalf("expected was_enabled_before_incompat=true, got %v", pl["was_enabled_before_incompat"])
				}
				if pl["domain_scope"] != "all" {
					t.Fatalf("expected domain_scope=all, got %v", pl["domain_scope"])
				}
				if pl["auto_update"] != true || pl["warning_untested"] != true {
					t.Fatalf("expected auto_update & warning_untested true, got %v / %v", pl["auto_update"], pl["warning_untested"])
				}
			}
		}
		if !foundReady {
			t.Fatal("ready-plugin missing from GET /plugins")
		}
	})

	t.Run("POST /plugins/:id/restore ready_to_restore without step-up", func(t *testing.T) {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/plugins/ready-plugin/restore", nil)
		req.Header.Set("Authorization", "Bearer session-tok")
		w := httptest.NewRecorder()
		svc.Router().ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
		}
	})

	t.Run("POST /plugins/:id/restore pending_reapproval requires step-up and approve_expanded", func(t *testing.T) {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/plugins/reapprove-plugin/restore", bytes.NewBufferString(`{"approve_expanded":true}`))
		req.Header.Set("Authorization", "Bearer session-tok")
		w := httptest.NewRecorder()
		svc.Router().ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 without step-up, got %d: %s", w.Code, w.Body.String())
		}

		req2 := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/plugins/reapprove-plugin/restore", bytes.NewBufferString(`{"approve_expanded":false}`))
		req2.Header.Set("Authorization", "Bearer session-tok")
		req2.Header.Set("X-UrMail-Step-Up", "valid-step-up")
		w2 := httptest.NewRecorder()
		svc.Router().ServeHTTP(w2, req2)
		if w2.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 without approve_expanded, got %d: %s", w2.Code, w2.Body.String())
		}

		req3 := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/plugins/reapprove-plugin/restore", bytes.NewBufferString(`{"approve_expanded":true}`))
		req3.Header.Set("Authorization", "Bearer session-tok")
		req3.Header.Set("X-UrMail-Step-Up", "valid-step-up")
		w3 := httptest.NewRecorder()
		svc.Router().ServeHTTP(w3, req3)
		if w3.Code != http.StatusOK {
			t.Fatalf("expected 200 with step-up and approve_expanded, got %d: %s", w3.Code, w3.Body.String())
		}
	})

	t.Run("GET /plugins/safe-mode and POST /plugins/safe-mode/:stage/ack", func(t *testing.T) {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/open/v1/plugins/safe-mode", nil)
		req.Header.Set("Authorization", "Bearer session-tok")
		w := httptest.NewRecorder()
		svc.Router().ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
		}
		var resp struct {
			Stages []plugin.HookStageSafeModeRecord `json:"stages"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if len(resp.Stages) != 1 || resp.Stages[0].Stage != "smtp.inbound@1" {
			t.Fatalf("unexpected stages: %+v", resp.Stages)
		}

		ackReq := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/plugins/safe-mode/smtp.inbound@1/ack", nil)
		ackReq.Header.Set("Authorization", "Bearer session-tok")
		ackReq.Header.Set("X-UrMail-Step-Up", "valid-step-up")
		ackW := httptest.NewRecorder()
		svc.Router().ServeHTTP(ackW, ackReq)
		if ackW.Code != http.StatusOK {
			t.Fatalf("expected 200 on ack, got %d: %s", ackW.Code, ackW.Body.String())
		}
	})

	t.Run("POST /plugins rejects allow_unsigned via web console", func(t *testing.T) {
		archive := buildCompatTestArchive(t, plugin.Manifest{
			SchemaVersion: 4,
			ID:            "unsigned-bot",
			Name:          "Unsigned Bot",
			Version:       "1.0.0",
			Publisher:     "acme",
			Compatibility: &plugin.CompatibilityManifest{
				CoreSDK:       "^2.0.0",
				HostABI:       ">=2.0.0 <3.0.0",
				HostAPI:       ">=1.0.0 <2.0.0",
				UrmailVersion: ">=1.0.0",
			},
			ConfigSchema: json.RawMessage(`{"type":"object"}`),
		}, []byte("\x00asm\x01\x00\x00\x00"), nil)
		payload, _ := json.Marshal(map[string]any{
			"package_b64":    base64.StdEncoding.EncodeToString(archive),
			"allow_unsigned": true,
		})
		req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/plugins", bytes.NewReader(payload))
		req.Header.Set("Authorization", "Bearer session-tok")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-UrMail-Step-Up", "valid-step-up")
		w := httptest.NewRecorder()
		svc.Router().ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for allow_unsigned via console, got %d: %s", w.Code, w.Body.String())
		}
	})

	t.Run("POST /plugins returns 422 PLUGIN_INCOMPATIBLE for incompatible signed archive", func(t *testing.T) {
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatalf("generate key: %v", err)
		}
		store.publishers["acme"] = plugin.TrustedPublisherRecord{
			Publisher:    "acme",
			PublicKeyB64: base64.StdEncoding.EncodeToString(pub),
		}
		archive := buildCompatTestArchive(t, plugin.Manifest{
			SchemaVersion: 4,
			ID:            "future-bot",
			Name:          "Future Bot",
			Version:       "1.0.0",
			Publisher:     "acme",
			Compatibility: &plugin.CompatibilityManifest{
				CoreSDK:       "^2.0.0",
				HostABI:       ">=99.0.0",
				HostAPI:       ">=1.0.0 <2.0.0",
				UrmailVersion: ">=1.0.0",
			},
			ConfigSchema: json.RawMessage(`{"type":"object"}`),
		}, []byte("\x00asm\x01\x00\x00\x00"), priv)
		payload, _ := json.Marshal(map[string]any{
			"package_b64": base64.StdEncoding.EncodeToString(archive),
		})
		req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/plugins", bytes.NewReader(payload))
		req.Header.Set("Authorization", "Bearer session-tok")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-UrMail-Step-Up", "valid-step-up")
		w := httptest.NewRecorder()
		svc.Router().ServeHTTP(w, req)
		if w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("expected 422, got %d: %s", w.Code, w.Body.String())
		}
		var prob map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &prob); err != nil {
			t.Fatalf("unmarshal problem: %v", err)
		}
		if prob["code"] != "PLUGIN_INCOMPATIBLE" {
			t.Fatalf("expected code PLUGIN_INCOMPATIBLE, got %v", prob["code"])
		}
		params, _ := prob["i18n_params"].(map[string]any)
		if params == nil || params["compatibility_report"] == nil {
			t.Fatalf("expected compatibility_report in i18n_params, got %v", prob["i18n_params"])
		}
	})
}

type memCatalogStore struct {
	nextID  int64
	sources map[int64]catalog.SourceRecord
}

func newMemCatalogStore() *memCatalogStore {
	return &memCatalogStore{nextID: 1, sources: make(map[int64]catalog.SourceRecord)}
}

func (m *memCatalogStore) AddSource(_ context.Context, src catalog.SourceRecord) (catalog.SourceRecord, error) {
	id := m.nextID
	m.nextID++
	src.ID = id
	src.CreatedAt = time.Now().UTC()
	m.sources[id] = src
	return src, nil
}

func (m *memCatalogStore) GetSource(_ context.Context, id int64) (catalog.SourceRecord, error) {
	src, ok := m.sources[id]
	if !ok {
		return catalog.SourceRecord{}, catalog.ErrSourceNotFound
	}
	return src, nil
}

func (m *memCatalogStore) ListSources(_ context.Context) ([]catalog.SourceRecord, error) {
	out := make([]catalog.SourceRecord, 0, len(m.sources))
	for _, src := range m.sources {
		out = append(out, src)
	}
	return out, nil
}

func (m *memCatalogStore) DeleteSource(_ context.Context, id int64) error {
	if _, ok := m.sources[id]; !ok {
		return catalog.ErrSourceNotFound
	}
	delete(m.sources, id)
	return nil
}

func (m *memCatalogStore) UpdateSourceSync(_ context.Context, id int64, cachedIndex json.RawMessage, syncedAt *time.Time, lastError string) error {
	src, ok := m.sources[id]
	if !ok {
		return catalog.ErrSourceNotFound
	}
	if cachedIndex != nil {
		src.CachedIndex = cachedIndex
	}
	src.LastSyncedAt = syncedAt
	src.LastError = lastError
	m.sources[id] = src
	return nil
}

// hardenedIndexExpiry returns the expires_at for catalog indexes served by these tests.
//
// The catalog only accepts unsequenced (legacy) indexes before its grace deadline
// (legacyIndexGraceEnd, 2027-04-01 UTC), judged against the real clock, and the clock is
// not injectable from this package. These tests are about the gateway routes, not the
// legacy-index grace window (covered in the catalog package with an injected clock), so
// they publish hardened indexes (sequence >= 1 + expires_at relative to "now"), which
// stay valid no matter what the calendar says.
func hardenedIndexExpiry() *time.Time {
	exp := time.Now().UTC().Add(24 * time.Hour)
	return &exp
}

func TestTrustedPublisherAndCatalogRoutes(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	pubB64 := base64.StdEncoding.EncodeToString(pub)

	archiveV2 := buildCompatTestArchive(t, plugin.Manifest{
		SchemaVersion: 4,
		ID:            "sample-bot",
		Name:          "Sample Bot",
		Version:       "2.0.0",
		Publisher:     "partner-pub",
		Compatibility: &plugin.CompatibilityManifest{
			CoreSDK:       "^2.0.0",
			HostABI:       ">=2.0.0 <3.0.0",
			HostAPI:       ">=1.0.0 <2.0.0",
			UrmailVersion: ">=1.0.0",
		},
		ConfigSchema: json.RawMessage(`{"type":"object"}`),
	}, []byte("\x00asm\x01\x00\x00\x00"), priv)
	sum := sha256.Sum256(archiveV2)
	archiveDigest := "sha256:" + hex.EncodeToString(sum[:])

	srvURL := "https://catalog.example.test"
	indexBytes, _ := json.Marshal(catalog.Index{
		SchemaVersion: 2,
		Sequence:      1,
		GeneratedAt:   time.Now().UTC(),
		ExpiresAt:     hardenedIndexExpiry(),
		Publisher:     "partner-pub",
		Plugins: []catalog.CatalogItem{{
			ID:        "sample-bot",
			Name:      "Sample Bot",
			Kind:      catalog.KindPlugin,
			Publisher: "partner-pub",
			Releases: []catalog.ReleaseEntry{{
				Version:     "2.0.0",
				Digest:      archiveDigest,
				DownloadURL: srvURL + "/sample-bot-2.0.0.urplug",
				PublishedAt: time.Now().UTC(),
				Compatibility: &catalog.CatalogCompatibility{
					CoreSDK:       "^2.0.0",
					HostABI:       ">=2.0.0 <3.0.0",
					HostAPI:       ">=1.0.0 <2.0.0",
					UrmailVersion: ">=1.0.0",
				},
			}},
		}},
	})
	indexSig, err := catalog.SignIndex(indexBytes, priv)
	if err != nil {
		t.Fatalf("SignIndex: %v", err)
	}
	httpClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			switch r.URL.Path {
			case "/index.json":
				rec.Header().Set("Content-Type", "application/json")
				_, _ = rec.Write(indexBytes)
			case "/index.json.sig":
				_, _ = rec.WriteString(indexSig)
			case "/sample-bot-2.0.0.urplug":
				_, _ = rec.Write(archiveV2)
			default:
				rec.WriteHeader(http.StatusNotFound)
			}
			return rec.Result(), nil
		}),
	}

	store := &compatMemPluginStore{
		memPluginStore: &memPluginStore{
			tenants: make(map[string]plugin.TenantPluginRecord),
			plugins: map[string]plugin.PluginRecord{
				"sample-bot": {
					ID:            "sample-bot",
					Version:       "1.0.0",
					ActiveVersion: "1.0.0",
					Publisher:     "partner-pub",
					Enabled:       true,
					Status:        plugin.StatusRunning,
				},
			},
		},
		packages:       make(map[string][]plugin.PackageRecord),
		publishers:     make(map[string]plugin.TrustedPublisherRecord),
		safeModeStages: make(map[string]plugin.HookStageSafeModeRecord),
	}
	pluginSvc, err := plugin.NewService(store, memPluginBinder{})
	if err != nil {
		t.Fatalf("plugin.NewService: %v", err)
	}
	catalogSvc := catalog.NewService(newMemCatalogStore(), httpClient)

	svc, err := New(Options{
		CoreVersion:       "1.0.0",
		BundledPluginsDir: t.TempDir(),
		OpenAPI: &OpenAPIDeps{
			Plugins:           pluginSvc,
			Catalog:           catalogSvc,
			BundledPluginsDir: t.TempDir(),
			SessionResolver: func(_ context.Context, _ *http.Request) (*principal.Principal, error) {
				return &principal.Principal{
					UserID:       1,
					TenantID:     1,
					Role:         "platform_admin",
					IsSuperAdmin: true,
					AuthType:     principal.AuthTypeSession,
					Scopes:       []string{"plugins:read", "plugins:write"},
				}, nil
			},
			StepUpVerifier: func(_ context.Context, _ *http.Request, tok string) (string, error) {
				if tok == "valid-step-up" {
					return "totp", nil
				}
				return "", errors.New("invalid step-up")
			},
		},
	})
	if err != nil {
		t.Fatalf("gateway.New: %v", err)
	}

	// 1. Add trusted publisher (requires step-up).
	addPubBody, _ := json.Marshal(map[string]any{
		"publisher":      "partner-pub",
		"public_key_b64": pubB64,
	})
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/plugins/trusted-publishers", bytes.NewReader(addPubBody))
	req.Header.Set("Authorization", "Bearer session-tok")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-UrMail-Step-Up", "valid-step-up")
	w := httptest.NewRecorder()
	svc.Router().ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("POST /trusted-publishers expected 201, got %d: %s", w.Code, w.Body.String())
	}

	// 2. List trusted publishers.
	req = httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/open/v1/plugins/trusted-publishers", nil)
	req.Header.Set("Authorization", "Bearer session-tok")
	w = httptest.NewRecorder()
	svc.Router().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /trusted-publishers expected 200, got %d: %s", w.Code, w.Body.String())
	}

	// 3. Add catalog source (requires step-up).
	addSrcBody, _ := json.Marshal(map[string]any{
		"name":           "partner-catalog",
		"index_url":      srvURL + "/index.json",
		"publisher":      "partner-pub",
		"public_key_b64": pubB64,
	})
	req = httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/plugins/catalog-sources", bytes.NewReader(addSrcBody))
	req.Header.Set("Authorization", "Bearer session-tok")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-UrMail-Step-Up", "valid-step-up")
	w = httptest.NewRecorder()
	svc.Router().ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("POST /catalog-sources expected 201, got %d: %s", w.Code, w.Body.String())
	}

	// 4. Sync catalog source.
	req = httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/plugins/catalog-sources/1/sync", nil)
	req.Header.Set("Authorization", "Bearer session-tok")
	w = httptest.NewRecorder()
	svc.Router().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("POST /catalog-sources/1/sync expected 200, got %d: %s", w.Code, w.Body.String())
	}

	// 5. List catalog updates.
	req = httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/open/v1/plugins/catalog-updates", nil)
	req.Header.Set("Authorization", "Bearer session-tok")
	w = httptest.NewRecorder()
	svc.Router().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /catalog-updates expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var updResp struct {
		Updates []catalog.AvailableUpdate `json:"updates"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &updResp); err != nil {
		t.Fatalf("unmarshal updates: %v", err)
	}
	if len(updResp.Updates) != 1 || updResp.Updates[0].Release.Version != "2.0.0" {
		t.Fatalf("expected 2.0.0 update, got %+v", updResp.Updates)
	}

	// 6. Toggle auto-update.
	req = httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/plugins/sample-bot/auto-update", bytes.NewBufferString(`{"auto_update":true}`))
	req.Header.Set("Authorization", "Bearer session-tok")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-UrMail-Step-Up", "valid-step-up")
	w = httptest.NewRecorder()
	svc.Router().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("POST /auto-update expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if !store.plugins["sample-bot"].AutoUpdate {
		t.Fatal("expected AutoUpdate=true after toggle")
	}

	// 7. Upgrade from catalog.
	req = httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/plugins/sample-bot/upgrade-from-catalog", nil)
	req.Header.Set("Authorization", "Bearer session-tok")
	req.Header.Set("X-UrMail-Step-Up", "valid-step-up")
	w = httptest.NewRecorder()
	svc.Router().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("POST /upgrade-from-catalog expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if store.plugins["sample-bot"].Version != "2.0.0" {
		t.Fatalf("expected upgraded version 2.0.0, got %s", store.plugins["sample-bot"].Version)
	}

	// 8. Revoke trusted publisher disables its plugin.
	req = httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/plugins/trusted-publishers/partner-pub/revoke", nil)
	req.Header.Set("Authorization", "Bearer session-tok")
	req.Header.Set("X-UrMail-Step-Up", "valid-step-up")
	w = httptest.NewRecorder()
	svc.Router().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("POST /revoke expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if store.plugins["sample-bot"].Enabled {
		t.Fatal("expected sample-bot to be disabled after publisher revocation")
	}

	// 9. Delete catalog source.
	req = httptest.NewRequestWithContext(context.Background(), http.MethodDelete, "/api/open/v1/plugins/catalog-sources/1", nil)
	req.Header.Set("Authorization", "Bearer session-tok")
	req.Header.Set("X-UrMail-Step-Up", "valid-step-up")
	w = httptest.NewRecorder()
	svc.Router().ServeHTTP(w, req)
	if w.Code != http.StatusNoContent {
		t.Fatalf("DELETE /catalog-sources/1 expected 204, got %d: %s", w.Code, w.Body.String())
	}
}

func TestDomainScopeAndCapabilityRoutes(t *testing.T) {
	store := &compatMemPluginStore{
		memPluginStore: &memPluginStore{
			plugins: map[string]plugin.PluginRecord{
				"ai-alpha": {ID: "ai-alpha", Version: "1.0.0", Enabled: true, Status: plugin.StatusRunning, DomainScope: "all"},
				"ai-beta":  {ID: "ai-beta", Version: "1.0.0", Enabled: true, Status: plugin.StatusRunning, DomainScope: "all"},
			},
			tenants: make(map[string]plugin.TenantPluginRecord),
		},
		packages:       make(map[string][]plugin.PackageRecord),
		safeModeStages: make(map[string]plugin.HookStageSafeModeRecord),
		publishers:     make(map[string]plugin.TrustedPublisherRecord),
		capabilities: map[string][]plugin.CapabilityProviderRecord{
			"ai.assistant@1": {
				{PluginID: "ai-alpha", Version: "1.0.0", Capability: "ai.assistant@1", IsDefault: true, Priority: 1, Enabled: true, DomainScope: "all"},
				{PluginID: "ai-beta", Version: "1.0.0", Capability: "ai.assistant@1", IsDefault: false, Priority: 2, Enabled: true, DomainScope: "all"},
			},
		},
	}
	pluginSvc, err := plugin.NewService(store, memPluginBinder{})
	if err != nil {
		t.Fatalf("plugin.NewService: %v", err)
	}

	var capCalledURL string
	respBytes, _ := json.Marshal(plugingo.HTTPResponse{
		Status:  http.StatusOK,
		BodyB64: base64.StdEncoding.EncodeToString([]byte(`{"summary":"ok"}`)),
	})

	svc, err := New(Options{
		OpenAPI: &OpenAPIDeps{
			Plugins: pluginSvc,
			SessionResolver: func(_ context.Context, r *http.Request) (*principal.Principal, error) {
				if r.Header.Get("Authorization") != "Bearer admin-tok" {
					return nil, errors.New("unauthorized")
				}
				return &principal.Principal{
					UserID:       1,
					TenantID:     1,
					Role:         "platform_admin",
					IsSuperAdmin: true, // domain-scope is a super-admin-only mutation
					Scopes:       []string{"plugins:read", "plugins:write"},
				}, nil
			},
			PluginHost: &PluginHostDeps{
				Authenticator: &stubPluginAuth{tokens: map[string]PluginIdentity{
					"plug-tok": {PluginID: "telegram-bot", ApprovedScopes: []string{"capability:ai.assistant@1"}},
				}},
				Capabilities:      pluginSvc,
				PluginHostBaseURL: "http://plugin-host.invalid",
				HTTPClient: &http.Client{
					Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
						capCalledURL = r.URL.String()
						return &http.Response{
							StatusCode: http.StatusOK,
							Body:       io.NopCloser(bytes.NewReader(respBytes)),
							Header:     make(http.Header),
						}, nil
					}),
				},
				SiteBaseURL:   "https://mail.example.com",
				PrimaryDomain: "example.com",
				MyHostname:    "mail.example.com",
			},
			StepUpVerifier: func(_ context.Context, _ *http.Request, tok string) (string, error) {
				if tok == "valid-step-up" {
					return "totp", nil
				}
				return "", errors.New("invalid step-up")
			},
		},
	})
	if err != nil {
		t.Fatalf("gateway.New: %v", err)
	}

	// 1. PUT /plugins/:id/domain-scope
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPut, "/api/open/v1/plugins/ai-alpha/domain-scope",
		bytes.NewBufferString(`{"domain_scope":"selected","domain_ids":[10,20]}`))
	req.Header.Set("Authorization", "Bearer admin-tok")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-UrMail-Step-Up", "valid-step-up")
	w := httptest.NewRecorder()
	svc.Router().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT domain-scope expected 200, got %d: %s", w.Code, w.Body.String())
	}

	// 2. GET /plugins/capabilities?domain_id=30 filters out ai-alpha (only allowed on 10,20)
	req = httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/open/v1/plugins/capabilities?capability=ai.assistant@1&domain_id=30", nil)
	req.Header.Set("Authorization", "Bearer admin-tok")
	w = httptest.NewRecorder()
	svc.Router().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET capabilities expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var capList struct {
		Providers []plugin.CapabilityProviderRecord `json:"providers"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &capList); err != nil {
		t.Fatalf("unmarshal capabilities: %v", err)
	}
	if len(capList.Providers) != 1 || capList.Providers[0].PluginID != "ai-beta" {
		t.Fatalf("expected only ai-beta for domain 30, got %+v", capList.Providers)
	}

	// 3. PUT /plugins/capabilities/:capability/default
	req = httptest.NewRequestWithContext(context.Background(), http.MethodPut, "/api/open/v1/plugins/capabilities/ai.assistant@1/default",
		bytes.NewBufferString(`{"plugin_id":"ai-beta"}`))
	req.Header.Set("Authorization", "Bearer admin-tok")
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	svc.Router().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT default provider expected 200, got %d: %s", w.Code, w.Body.String())
	}

	// 4. GET /api/plugin/v1/self/site
	req = httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/plugin/v1/self/site", nil)
	req.Header.Set("Authorization", "Bearer plug-tok")
	w = httptest.NewRecorder()
	svc.Router().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /self/site expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var site map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &site); err != nil {
		t.Fatalf("unmarshal /self/site: %v", err)
	}
	if site["base_url"] != "https://mail.example.com" || site["primary_domain"] != "example.com" || site["my_hostname"] != "mail.example.com" {
		t.Fatalf("unexpected /self/site payload: %+v", site)
	}

	// 5. ANY /api/plugin/v1/capabilities/:capability/*path routes to new default ai-beta
	req = httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/plugin/v1/capabilities/ai.assistant@1/summarize",
		bytes.NewBufferString(`{"text":"hello"}`))
	req.Header.Set("Authorization", "Bearer plug-tok")
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	svc.Router().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("POST /capabilities/ai.assistant@1/summarize expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if capCalledURL != "http://plugin-host.invalid/_internal/call/ai-beta" {
		t.Fatalf("expected default provider ai-beta to be called, got %q", capCalledURL)
	}
}

type memThemeCompatStore struct {
	themes      map[string]theme.ThemeRecord
	packages    map[string][]theme.ThemePackageRecord
	assignments map[string]theme.ThemeAssignmentRecord
	publishers  map[string]theme.TrustedPublisherRecord
	nextPkgID   int64
}

func newMemThemeCompatStore() *memThemeCompatStore {
	return &memThemeCompatStore{
		themes:      make(map[string]theme.ThemeRecord),
		packages:    make(map[string][]theme.ThemePackageRecord),
		assignments: make(map[string]theme.ThemeAssignmentRecord),
		publishers:  make(map[string]theme.TrustedPublisherRecord),
		nextPkgID:   1,
	}
}

func (m *memThemeCompatStore) EnsureBuiltinTheme(_ context.Context, rec theme.ThemeRecord) error {
	now := time.Now().UTC()
	rec.IsBuiltin = true
	rec.Status = theme.StatusRunning
	if rec.InstalledAt.IsZero() {
		rec.InstalledAt = now
	}
	rec.UpdatedAt = now
	m.themes[rec.ID] = rec
	return nil
}

func (m *memThemeCompatStore) SaveThemePackage(_ context.Context, pkg theme.ThemePackageRecord, checkedCoreVersion string) (theme.ThemePackageRecord, error) {
	now := time.Now().UTC()
	if pkg.InstalledAt.IsZero() {
		pkg.InstalledAt = now
	}
	pkg.ID = m.nextPkgID
	m.nextPkgID++
	m.packages[pkg.ThemeID] = append([]theme.ThemePackageRecord{pkg}, m.packages[pkg.ThemeID]...)
	m.themes[pkg.ThemeID] = theme.ThemeRecord{
		ID:                 pkg.ThemeID,
		ActiveVersion:      pkg.Version,
		Publisher:          pkg.Publisher,
		Manifest:           pkg.Manifest,
		Status:             theme.StatusStopped,
		CheckedCoreVersion: checkedCoreVersion,
		InstalledAt:        now,
		UpdatedAt:          now,
	}
	return pkg, nil
}

func (m *memThemeCompatStore) GetThemePackage(_ context.Context, themeID, version string) (theme.ThemePackageRecord, error) {
	for _, pkg := range m.packages[themeID] {
		if pkg.Version == version {
			return pkg, nil
		}
	}
	return theme.ThemePackageRecord{}, theme.ErrPackageNotFound
}

func (m *memThemeCompatStore) ListThemePackages(_ context.Context, themeID string) ([]theme.ThemePackageRecord, error) {
	return slices.Clone(m.packages[themeID]), nil
}

func (m *memThemeCompatStore) GetTheme(_ context.Context, themeID string) (theme.ThemeRecord, error) {
	rec, ok := m.themes[themeID]
	if !ok {
		return theme.ThemeRecord{}, theme.ErrThemeNotFound
	}
	return rec, nil
}

func (m *memThemeCompatStore) ListThemes(_ context.Context) ([]theme.ThemeRecord, error) {
	out := make([]theme.ThemeRecord, 0, len(m.themes))
	for _, rec := range m.themes {
		out = append(out, rec)
	}
	return out, nil
}

func (m *memThemeCompatStore) DeleteTheme(_ context.Context, themeID string) error {
	if themeID == theme.BuiltinDefaultID {
		return theme.ErrBuiltinThemeImmutable
	}
	if _, ok := m.themes[themeID]; !ok {
		return theme.ErrThemeNotFound
	}
	delete(m.themes, themeID)
	delete(m.packages, themeID)
	for k, a := range m.assignments {
		if a.ThemeID == themeID {
			delete(m.assignments, k)
		}
	}
	return nil
}

func (m *memThemeCompatStore) RollbackTheme(_ context.Context, themeID, targetVersion string) (theme.ThemeRecord, error) {
	rec, ok := m.themes[themeID]
	if !ok {
		return theme.ThemeRecord{}, theme.ErrThemeNotFound
	}
	for _, pkg := range m.packages[themeID] {
		if pkg.Version == targetVersion {
			rec.ActiveVersion = pkg.Version
			rec.Publisher = pkg.Publisher
			rec.Manifest = pkg.Manifest
			m.themes[themeID] = rec
			return rec, nil
		}
	}
	return theme.ThemeRecord{}, theme.ErrPackageNotFound
}

func (m *memThemeCompatStore) SetThemeCompatState(_ context.Context, themeID, status string, incompatibleReason *contracts.CompatibilityReport, checkedCoreVersion string, wasActiveBeforeIncompat bool) (theme.ThemeRecord, error) {
	rec, ok := m.themes[themeID]
	if !ok {
		return theme.ThemeRecord{}, theme.ErrThemeNotFound
	}
	rec.Status = status
	rec.IncompatibleReason = incompatibleReason
	rec.CheckedCoreVersion = checkedCoreVersion
	rec.WasActiveBeforeIncompat = wasActiveBeforeIncompat
	m.themes[themeID] = rec
	return rec, nil
}

func (m *memThemeCompatStore) SetThemeAutoUpdate(_ context.Context, themeID string, autoUpdate bool) (theme.ThemeRecord, error) {
	rec, ok := m.themes[themeID]
	if !ok {
		return theme.ThemeRecord{}, theme.ErrThemeNotFound
	}
	rec.AutoUpdate = autoUpdate
	m.themes[themeID] = rec
	return rec, nil
}

func themeAssignKey(scope string, domainID *int64) string {
	if scope == theme.ScopePlatform || domainID == nil {
		return theme.ScopePlatform
	}
	return fmt.Sprintf("%s:%d", theme.ScopeDomain, *domainID)
}

func (m *memThemeCompatStore) AssignTheme(_ context.Context, scope string, domainID *int64, themeID string) error {
	if _, ok := m.themes[themeID]; !ok {
		return theme.ErrThemeNotFound
	}
	m.assignments[themeAssignKey(scope, domainID)] = theme.ThemeAssignmentRecord{
		Scope:    scope,
		DomainID: domainID,
		ThemeID:  themeID,
	}
	rec := m.themes[themeID]
	if rec.Status == theme.StatusStopped {
		rec.Status = theme.StatusRunning
		m.themes[themeID] = rec
	}
	return nil
}

func (m *memThemeCompatStore) GetThemeAssignment(_ context.Context, scope string, domainID *int64) (theme.ThemeAssignmentRecord, error) {
	rec, ok := m.assignments[themeAssignKey(scope, domainID)]
	if !ok {
		return theme.ThemeAssignmentRecord{}, theme.ErrThemeNotFound
	}
	return rec, nil
}

func (m *memThemeCompatStore) ListThemeAssignments(_ context.Context) ([]theme.ThemeAssignmentRecord, error) {
	out := make([]theme.ThemeAssignmentRecord, 0, len(m.assignments))
	for _, rec := range m.assignments {
		out = append(out, rec)
	}
	return out, nil
}

func (m *memThemeCompatStore) GetTrustedPublisher(_ context.Context, publisher string) (theme.TrustedPublisherRecord, error) {
	rec, ok := m.publishers[publisher]
	if !ok || rec.RevokedAt != nil {
		return theme.TrustedPublisherRecord{}, theme.ErrUntrustedPublisher
	}
	return rec, nil
}

func buildCompatThemeArchive(t *testing.T, manifest theme.ThemeManifest, priv ed25519.PrivateKey) []byte {
	t.Helper()
	b, _, _, err := theme.PackThemeArchive(theme.ThemeArchive{
		Manifest:   manifest,
		TokensJSON: []byte(`{"light":{"--vellum-ground":"#123456"}}`),
		DistFiles: map[string][]byte{
			"theme.css": []byte(`[data-urmail-skin="active"] { --vellum-ground: #123456; }`),
		},
	}, priv)
	if err != nil {
		t.Fatalf("PackThemeArchive: %v", err)
	}
	return b
}

func TestThemeOpenAPIRoutesAndBootCompat(t *testing.T) {
	pubB64, priv, err := theme.GeneratePublisherKeypair()
	if err != nil {
		t.Fatalf("GeneratePublisherKeypair: %v", err)
	}

	tStore := newMemThemeCompatStore()
	tStore.publishers["acme-themes"] = theme.TrustedPublisherRecord{
		Publisher:    "acme-themes",
		PublicKeyB64: pubB64,
	}
	themeSvc := theme.NewService(tStore)
	if err := themeSvc.EnsureBuiltinDefault(context.Background()); err != nil {
		t.Fatalf("EnsureBuiltinDefault: %v", err)
	}

	svc, err := New(Options{
		CoreVersion: "1.0.0",
		OpenAPI: &OpenAPIDeps{
			Themes:     themeSvc,
			ThemeStore: tStore,
			SessionResolver: func(_ context.Context, _ *http.Request) (*principal.Principal, error) {
				return &principal.Principal{
					UserID:       1,
					TenantID:     1,
					Role:         "platform_admin",
					IsSuperAdmin: true,
					AuthType:     principal.AuthTypeSession,
					Scopes:       []string{"plugins:read", "appearance:read", "appearance:write"},
				}, nil
			},
			StepUpVerifier: func(_ context.Context, _ *http.Request, tok string) (string, error) {
				if tok == "valid-step-up" {
					return "totp", nil
				}
				return "", errors.New("invalid step-up")
			},
		},
	})
	if err != nil {
		t.Fatalf("gateway.New: %v", err)
	}

	t.Run("GET /themes lists installed themes", func(t *testing.T) {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/open/v1/themes", nil)
		req.Header.Set("Authorization", "Bearer session-tok")
		w := httptest.NewRecorder()
		svc.Router().ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
		}
		var body struct {
			Themes []theme.ThemeRecord `json:"themes"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if len(body.Themes) != 1 || body.Themes[0].ID != theme.BuiltinDefaultID {
			t.Fatalf("expected only builtin-vellum in list, got %+v", body.Themes)
		}
	})

	t.Run("POST /themes rejects allow_unsigned with 403", func(t *testing.T) {
		archive := buildCompatThemeArchive(t, theme.ThemeManifest{
			SchemaVersion: 2,
			Kind:          "theme",
			ID:            "unsigned-skin",
			Version:       "1.0.0",
			Publisher:     "acme-themes",
			Compatibility: &theme.ThemeCompatibilityManifest{
				WebmailAPI: "^1.0.0",
			},
		}, nil)
		payload, _ := json.Marshal(map[string]any{
			"package_b64":    base64.StdEncoding.EncodeToString(archive),
			"allow_unsigned": true,
		})
		req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/themes", bytes.NewReader(payload))
		req.Header.Set("Authorization", "Bearer session-tok")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-UrMail-Step-Up", "valid-step-up")
		w := httptest.NewRecorder()
		svc.Router().ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for allow_unsigned, got %d: %s", w.Code, w.Body.String())
		}
	})

	t.Run("POST /themes returns 422 THEME_INCOMPATIBLE for incompatible signed archive", func(t *testing.T) {
		archive := buildCompatThemeArchive(t, theme.ThemeManifest{
			SchemaVersion: 2,
			Kind:          "theme",
			ID:            "future-skin",
			Version:       "1.0.0",
			Publisher:     "acme-themes",
			Compatibility: &theme.ThemeCompatibilityManifest{
				WebmailAPI:    ">=99.0.0",
				UrmailVersion: "^1.0.0",
			},
		}, priv)
		payload, _ := json.Marshal(map[string]any{
			"package_b64": base64.StdEncoding.EncodeToString(archive),
		})
		req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/themes", bytes.NewReader(payload))
		req.Header.Set("Authorization", "Bearer session-tok")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-UrMail-Step-Up", "valid-step-up")
		w := httptest.NewRecorder()
		svc.Router().ServeHTTP(w, req)
		if w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("expected 422, got %d: %s", w.Code, w.Body.String())
		}
		var prob map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &prob); err != nil {
			t.Fatalf("unmarshal problem: %v", err)
		}
		if prob["code"] != "THEME_INCOMPATIBLE" {
			t.Fatalf("expected code THEME_INCOMPATIBLE, got %v", prob["code"])
		}
	})

	t.Run("POST /themes install, assign, assignments, auto-update, and delete protection", func(t *testing.T) {
		archive := buildCompatThemeArchive(t, theme.ThemeManifest{
			SchemaVersion: 2,
			Kind:          "theme",
			ID:            "nordic-skin",
			Version:       "1.0.0",
			Publisher:     "acme-themes",
			Compatibility: &theme.ThemeCompatibilityManifest{
				WebmailAPI:    "^1.0.0",
				UrmailVersion: "^1.0.0",
			},
		}, priv)
		payload, _ := json.Marshal(map[string]any{
			"package_b64": base64.StdEncoding.EncodeToString(archive),
		})
		req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/themes", bytes.NewReader(payload))
		req.Header.Set("Authorization", "Bearer session-tok")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-UrMail-Step-Up", "valid-step-up")
		w := httptest.NewRecorder()
		svc.Router().ServeHTTP(w, req)
		if w.Code != http.StatusCreated {
			t.Fatalf("expected 201, got %d: %s", w.Code, w.Body.String())
		}

		// Assign to domain 7.
		reqAssign := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/themes/nordic-skin/assign",
			bytes.NewBufferString(`{"scope":"domain","domain_id":7}`))
		reqAssign.Header.Set("Authorization", "Bearer session-tok")
		reqAssign.Header.Set("Content-Type", "application/json")
		reqAssign.Header.Set("X-UrMail-Step-Up", "valid-step-up")
		wAssign := httptest.NewRecorder()
		svc.Router().ServeHTTP(wAssign, reqAssign)
		if wAssign.Code != http.StatusOK {
			t.Fatalf("expected 200 on assign, got %d: %s", wAssign.Code, wAssign.Body.String())
		}

		// List assignments.
		reqList := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/open/v1/themes/assignments", nil)
		reqList.Header.Set("Authorization", "Bearer session-tok")
		wList := httptest.NewRecorder()
		svc.Router().ServeHTTP(wList, reqList)
		if wList.Code != http.StatusOK {
			t.Fatalf("expected 200 on assignments, got %d: %s", wList.Code, wList.Body.String())
		}
		var assignResp struct {
			Assignments []theme.ThemeAssignmentRecord `json:"assignments"`
		}
		if err := json.Unmarshal(wList.Body.Bytes(), &assignResp); err != nil {
			t.Fatalf("unmarshal assignments: %v", err)
		}
		if len(assignResp.Assignments) != 1 || assignResp.Assignments[0].ThemeID != "nordic-skin" {
			t.Fatalf("unexpected assignments: %+v", assignResp.Assignments)
		}

		// Toggle auto-update.
		reqAuto := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/themes/nordic-skin/auto-update",
			bytes.NewBufferString(`{"auto_update":true}`))
		reqAuto.Header.Set("Authorization", "Bearer session-tok")
		reqAuto.Header.Set("Content-Type", "application/json")
		reqAuto.Header.Set("X-UrMail-Step-Up", "valid-step-up")
		wAuto := httptest.NewRecorder()
		svc.Router().ServeHTTP(wAuto, reqAuto)
		if wAuto.Code != http.StatusOK {
			t.Fatalf("expected 200 on auto-update, got %d: %s", wAuto.Code, wAuto.Body.String())
		}
		if !tStore.themes["nordic-skin"].AutoUpdate {
			t.Fatal("expected AutoUpdate=true after toggle")
		}

		// Forbid deleting builtin-vellum.
		reqDelBuiltin := httptest.NewRequestWithContext(context.Background(), http.MethodDelete, "/api/open/v1/themes/builtin-default", nil)
		reqDelBuiltin.Header.Set("Authorization", "Bearer session-tok")
		reqDelBuiltin.Header.Set("X-UrMail-Step-Up", "valid-step-up")
		wDelBuiltin := httptest.NewRecorder()
		svc.Router().ServeHTTP(wDelBuiltin, reqDelBuiltin)
		if wDelBuiltin.Code != http.StatusForbidden {
			t.Fatalf("expected 403 deleting builtin-vellum, got %d: %s", wDelBuiltin.Code, wDelBuiltin.Body.String())
		}

		// Delete non-builtin theme succeeds.
		reqDel := httptest.NewRequestWithContext(context.Background(), http.MethodDelete, "/api/open/v1/themes/nordic-skin", nil)
		reqDel.Header.Set("Authorization", "Bearer session-tok")
		reqDel.Header.Set("X-UrMail-Step-Up", "valid-step-up")
		wDel := httptest.NewRecorder()
		svc.Router().ServeHTTP(wDel, reqDel)
		if wDel.Code != http.StatusNoContent {
			t.Fatalf("expected 204 deleting nordic-skin, got %d: %s", wDel.Code, wDel.Body.String())
		}
	})

	t.Run("RunBootCompatibilityCheck reconciles incompatible themes", func(t *testing.T) {
		dom9 := int64(9)
		tStore.themes["legacy-skin"] = theme.ThemeRecord{
			ID:     "legacy-skin",
			Status: theme.StatusRunning,
			Manifest: theme.ThemeManifest{
				SchemaVersion: 2,
				Kind:          "theme",
				ID:            "legacy-skin",
				Version:       "1.0.0",
				Compatibility: &theme.ThemeCompatibilityManifest{
					WebmailAPI:    "<1.0.0",
					UrmailVersion: "^1.0.0",
				},
			},
		}
		tStore.assignments[themeAssignKey(theme.ScopeDomain, &dom9)] = theme.ThemeAssignmentRecord{
			Scope:    theme.ScopeDomain,
			DomainID: &dom9,
			ThemeID:  "legacy-skin",
		}

		if err := svc.RunBootCompatibilityCheck(context.Background(), nil); err != nil {
			t.Fatalf("RunBootCompatibilityCheck: %v", err)
		}
		if tStore.themes["legacy-skin"].Status != theme.StatusDisabledIncompatible {
			t.Fatalf("expected legacy-skin disabled_incompatible, got %q", tStore.themes["legacy-skin"].Status)
		}
		if tStore.assignments[themeAssignKey(theme.ScopeDomain, &dom9)].ThemeID != theme.BuiltinDefaultID {
			t.Fatalf("expected domain 9 fallback to builtin-vellum, got %+v", tStore.assignments[themeAssignKey(theme.ScopeDomain, &dom9)])
		}
	})
}

func TestThemeOpenAPIRBACAndDomainScope(t *testing.T) {
	tStore := newMemThemeCompatStore()
	themeSvc := theme.NewService(tStore)
	if err := themeSvc.EnsureBuiltinDefault(context.Background()); err != nil {
		t.Fatalf("EnsureBuiltinDefault: %v", err)
	}

	var activePrincipal *principal.Principal
	svc, err := New(Options{
		CoreVersion: "1.0.0",
		OpenAPI: &OpenAPIDeps{
			Themes:     themeSvc,
			ThemeStore: tStore,
			SessionResolver: func(_ context.Context, _ *http.Request) (*principal.Principal, error) {
				return activePrincipal, nil
			},
			StepUpVerifier: func(_ context.Context, _ *http.Request, tok string) (string, error) {
				if tok == "valid-step-up" {
					return "totp", nil
				}
				return "", errors.New("invalid step-up")
			},
		},
	})
	if err != nil {
		t.Fatalf("gateway.New: %v", err)
	}

	// 1. Principal with only plugins:read/write is rejected on appearance-scoped theme routes.
	activePrincipal = &principal.Principal{
		UserID:       1,
		TenantID:     1,
		Role:         "platform_admin",
		IsSuperAdmin: true,
		AuthType:     principal.AuthTypeSession,
		Scopes:       []string{"plugins:read", "plugins:write"},
	}
	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/api/open/v1/themes", `{"package_b64":"e30="}`},
		{http.MethodDelete, "/api/open/v1/themes/builtin-default", ""},
		{http.MethodGet, "/api/open/v1/themes/assignments", ""},
		{http.MethodPost, "/api/open/v1/themes/builtin-default/assign", `{"scope":"platform"}`},
		{http.MethodPost, "/api/open/v1/themes/builtin-default/auto-update", `{"auto_update":true}`},
	} {
		req := httptest.NewRequestWithContext(context.Background(), tc.method, tc.path, bytes.NewBufferString(tc.body))
		req.Header.Set("Authorization", "Bearer tok")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-UrMail-Step-Up", "valid-step-up")
		w := httptest.NewRecorder()
		svc.Router().ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Fatalf("%s %s with plugins:* expected 403, got %d: %s", tc.method, tc.path, w.Code, w.Body.String())
		}
	}

	// 2. Selected-domain admin with appearance:write can assign only to allowed domains.
	activePrincipal = &principal.Principal{
		UserID:           2,
		TenantID:         1,
		Role:             "platform_admin",
		IsSuperAdmin:     false,
		DomainScope:      "selected",
		AllowedDomainIDs: []int64{10},
		AuthType:         principal.AuthTypeSession,
		Scopes:           []string{"appearance:read", "appearance:write"},
	}

	for _, tc := range []struct {
		name     string
		body     string
		wantCode int
	}{
		{"platform scope forbidden", `{"scope":"platform"}`, http.StatusForbidden},
		{"unowned domain forbidden", `{"scope":"domain","domain_id":99}`, http.StatusForbidden},
		{"allowed domain succeeds", `{"scope":"domain","domain_id":10}`, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/themes/builtin-default/assign", bytes.NewBufferString(tc.body))
			req.Header.Set("Authorization", "Bearer tok")
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-UrMail-Step-Up", "valid-step-up")
			w := httptest.NewRecorder()
			svc.Router().ServeHTTP(w, req)
			if w.Code != tc.wantCode {
				t.Fatalf("%s: expected %d, got %d: %s", tc.name, tc.wantCode, w.Code, w.Body.String())
			}
		})
	}
}

func TestCatalogBrowseAndVerifiedInstallRoutes(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	pubB64 := base64.StdEncoding.EncodeToString(pub)

	plugBytes := buildCompatTestArchive(t, plugin.Manifest{
		SchemaVersion: 4,
		ID:            "catalog-bot",
		Name:          "Catalog Bot",
		Version:       "1.2.0",
		Publisher:     "partner-pub",
		Compatibility: &plugin.CompatibilityManifest{
			CoreSDK:       "^2.0.0",
			HostABI:       ">=2.0.0 <3.0.0",
			HostAPI:       ">=1.0.0 <2.0.0",
			UrmailVersion: ">=1.0.0",
		},
		ConfigSchema: json.RawMessage(`{"type":"object"}`),
	}, []byte("\x00asm\x01\x00\x00\x00"), priv)
	plugSum := sha256.Sum256(plugBytes)
	plugDigest := "sha256:" + hex.EncodeToString(plugSum[:])

	themeBytes := buildCompatThemeArchive(t, theme.ThemeManifest{
		SchemaVersion: 2,
		Kind:          "theme",
		ID:            "catalog-frost",
		Name:          "Catalog Frost",
		Version:       "1.1.0",
		Publisher:     "partner-pub",
		Compatibility: &theme.ThemeCompatibilityManifest{
			WebmailAPI:    ">=1.0.0 <2.0.0",
			ThemeSDK:      ">=1.0.0 <2.0.0",
			UrmailVersion: ">=1.0.0",
		},
	}, priv)
	themeSum := sha256.Sum256(themeBytes)
	themeDigest := "sha256:" + hex.EncodeToString(themeSum[:])

	srvURL := "https://catalog.example.test"
	indexBytes, _ := json.Marshal(catalog.Index{
		SchemaVersion: 2,
		Sequence:      1,
		GeneratedAt:   time.Now().UTC(),
		ExpiresAt:     hardenedIndexExpiry(),
		Publisher:     "partner-pub",
		Plugins: []catalog.CatalogItem{{
			ID:          "catalog-bot",
			Name:        "Catalog Bot",
			Kind:        catalog.KindPlugin,
			Publisher:   "partner-pub",
			Description: "Official bot plugin",
			Releases: []catalog.ReleaseEntry{{
				Version:     "1.2.0",
				Digest:      plugDigest,
				DownloadURL: srvURL + "/catalog-bot-1.2.0.urplug",
				PublishedAt: time.Now().UTC(),
				Compatibility: &catalog.CatalogCompatibility{
					CoreSDK:       "^2.0.0",
					HostABI:       ">=2.0.0 <3.0.0",
					HostAPI:       ">=1.0.0 <2.0.0",
					UrmailVersion: ">=1.0.0",
				},
			}},
		}},
		Themes: []catalog.CatalogItem{{
			ID:          "catalog-frost",
			Name:        "Catalog Frost",
			Kind:        catalog.KindTheme,
			Publisher:   "partner-pub",
			Description: "Official frost theme",
			Releases: []catalog.ReleaseEntry{{
				Version:     "1.1.0",
				Digest:      themeDigest,
				DownloadURL: srvURL + "/catalog-frost-1.1.0.urtheme",
				PublishedAt: time.Now().UTC(),
				Compatibility: &catalog.CatalogCompatibility{
					WebmailAPI:    ">=1.0.0 <2.0.0",
					ThemeSDK:      ">=1.0.0 <2.0.0",
					UrmailVersion: ">=1.0.0",
				},
			}},
		}},
	})
	indexSig, err := catalog.SignIndex(indexBytes, priv)
	if err != nil {
		t.Fatalf("SignIndex: %v", err)
	}
	httpClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			switch r.URL.Path {
			case "/index.json":
				rec.Header().Set("Content-Type", "application/json")
				_, _ = rec.Write(indexBytes)
			case "/index.json.sig":
				_, _ = rec.WriteString(indexSig)
			case "/catalog-bot-1.2.0.urplug":
				_, _ = rec.Write(plugBytes)
			case "/catalog-frost-1.1.0.urtheme":
				_, _ = rec.Write(themeBytes)
			default:
				rec.WriteHeader(http.StatusNotFound)
			}
			return rec.Result(), nil
		}),
	}

	pStore := &compatMemPluginStore{
		memPluginStore: &memPluginStore{
			tenants: make(map[string]plugin.TenantPluginRecord),
			plugins: make(map[string]plugin.PluginRecord),
		},
		packages: make(map[string][]plugin.PackageRecord),
		publishers: map[string]plugin.TrustedPublisherRecord{
			"partner-pub": {Publisher: "partner-pub", PublicKeyB64: pubB64},
		},
		safeModeStages: make(map[string]plugin.HookStageSafeModeRecord),
	}
	pluginSvc, err := plugin.NewService(pStore, memPluginBinder{})
	if err != nil {
		t.Fatalf("plugin.NewService: %v", err)
	}

	tStore := newMemThemeCompatStore()
	tStore.publishers["partner-pub"] = theme.TrustedPublisherRecord{
		Publisher:    "partner-pub",
		PublicKeyB64: pubB64,
	}
	themeSvc := theme.NewService(tStore)

	catStore := newMemCatalogStore()
	catalogSvc := catalog.NewService(catStore, httpClient)
	src, err := catalogSvc.AddSource(context.Background(), catalog.SourceRecord{
		Name:         "official",
		IndexURL:     srvURL + "/index.json",
		Publisher:    "partner-pub",
		PublicKeyB64: pubB64,
		Enabled:      true,
	})
	if err != nil {
		t.Fatalf("AddSource: %v", err)
	}

	svc, err := New(Options{
		CoreVersion: "1.0.0",
		OpenAPI: &OpenAPIDeps{
			Plugins: pluginSvc,
			Themes:  themeSvc,
			Catalog: catalogSvc,
			SessionResolver: func(_ context.Context, _ *http.Request) (*principal.Principal, error) {
				return &principal.Principal{
					UserID:       1,
					TenantID:     1,
					Role:         "platform_admin",
					IsSuperAdmin: true,
					AuthType:     principal.AuthTypeSession,
					Scopes:       []string{"plugins:read", "plugins:write", "appearance:read", "appearance:write"},
				}, nil
			},
			StepUpVerifier: func(_ context.Context, _ *http.Request, tok string) (string, error) {
				if tok == "valid-step-up" {
					return "totp", nil
				}
				return "", errors.New("invalid step-up")
			},
		},
	})
	if err != nil {
		t.Fatalf("gateway.New: %v", err)
	}

	// 1. Browse all catalog entries (auto-syncs empty cached_index).
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/open/v1/catalog/entries?kind=all", nil)
	req.Header.Set("Authorization", "Bearer session-tok")
	w := httptest.NewRecorder()
	svc.Router().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /catalog/entries expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var browseResp struct {
		Entries []struct {
			ID               string `json:"id"`
			Kind             string `json:"kind"`
			SourceID         int64  `json:"source_id"`
			SourceName       string `json:"source_name"`
			Installed        bool   `json:"installed"`
			InstalledVersion string `json:"installed_version"`
			UpdateAvailable  bool   `json:"update_available"`
			Compatible       bool   `json:"compatible"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &browseResp); err != nil {
		t.Fatalf("unmarshal browseResp: %v", err)
	}
	if len(browseResp.Entries) != 2 {
		t.Fatalf("expected 2 entries, got %d: %+v", len(browseResp.Entries), browseResp.Entries)
	}
	if browseResp.Entries[0].SourceID != src.ID || browseResp.Entries[0].SourceName != "official" || !browseResp.Entries[0].Compatible || browseResp.Entries[0].Installed {
		t.Fatalf("unexpected first entry: %+v", browseResp.Entries[0])
	}

	// 2. Install plugin from catalog.
	plugInstallBody, _ := json.Marshal(map[string]any{
		"source_id": src.ID,
		"id":        "catalog-bot",
		"version":   "1.2.0",
	})
	req = httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/plugins/install-from-catalog", bytes.NewReader(plugInstallBody))
	req.Header.Set("Authorization", "Bearer session-tok")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-UrMail-Step-Up", "valid-step-up")
	w = httptest.NewRecorder()
	svc.Router().ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("POST /plugins/install-from-catalog expected 201, got %d: %s", w.Code, w.Body.String())
	}
	if pStore.plugins["catalog-bot"].Version != "1.2.0" {
		t.Fatalf("expected catalog-bot v1.2.0 installed, got %+v", pStore.plugins["catalog-bot"])
	}

	// 3. Install theme from catalog.
	themeInstallBody, _ := json.Marshal(map[string]any{
		"source_id": src.ID,
		"id":        "catalog-frost",
		"version":   "1.1.0",
	})
	req = httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/themes/install-from-catalog", bytes.NewReader(themeInstallBody))
	req.Header.Set("Authorization", "Bearer session-tok")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-UrMail-Step-Up", "valid-step-up")
	w = httptest.NewRecorder()
	svc.Router().ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("POST /themes/install-from-catalog expected 201, got %d: %s", w.Code, w.Body.String())
	}
	if tStore.themes["catalog-frost"].ActiveVersion != "1.1.0" {
		t.Fatalf("expected catalog-frost v1.1.0 installed, got %+v", tStore.themes["catalog-frost"])
	}

	// 4. Browse themes only reflects installed state.
	req = httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/open/v1/catalog/entries?kind=theme", nil)
	req.Header.Set("Authorization", "Bearer session-tok")
	w = httptest.NewRecorder()
	svc.Router().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /catalog/entries?kind=theme expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &browseResp); err != nil {
		t.Fatalf("unmarshal theme browseResp: %v", err)
	}
	if len(browseResp.Entries) != 1 || !browseResp.Entries[0].Installed || browseResp.Entries[0].InstalledVersion != "1.1.0" || browseResp.Entries[0].UpdateAvailable {
		t.Fatalf("unexpected theme entry after install: %+v", browseResp.Entries)
	}
}

func TestOpenAPIStepUpFailClosedAndPluginMutationsRequireStepUp(t *testing.T) {
	pluginSvc, err := plugin.NewService(&memPluginStore{
		plugins: make(map[string]plugin.PluginRecord),
	}, memPluginBinder{})
	if err != nil {
		t.Fatalf("plugin.NewService: %v", err)
	}
	themeSvc := theme.NewService(newMemThemeCompatStore())

	t.Run("nil StepUpVerifier fails closed with 503", func(t *testing.T) {
		svc, err := New(Options{
			PrincipalSecret: "test-principal-secret-32-bytes-ok",
			OpenAPI: &OpenAPIDeps{
				Plugins: pluginSvc,
				Themes:  themeSvc,
				SessionResolver: func(_ context.Context, _ *http.Request) (*principal.Principal, error) {
					return &principal.Principal{
						TenantID:     1,
						UserID:       1,
						Role:         "platform_admin",
						IsSuperAdmin: true,
						AuthType:     principal.AuthTypeSession,
						Scopes:       []string{"plugins:write", "appearance:write"},
					}, nil
				},
			},
		})
		if err != nil {
			t.Fatalf("gateway.New: %v", err)
		}
		req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/plugins/install-from-catalog", bytes.NewBufferString(`{}`))
		req.Header.Set("Authorization", "Bearer session-tok")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-UrMail-Step-Up", "valid-step-up")
		w := httptest.NewRecorder()
		svc.Router().ServeHTTP(w, req)
		if w.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503 when StepUpVerifier is nil, got %d: %s", w.Code, w.Body.String())
		}
	})

	t.Run("catalog and plugin scope mutations require step-up header", func(t *testing.T) {
		svc, err := New(Options{
			PrincipalSecret: "test-principal-secret-32-bytes-ok",
			OpenAPI: &OpenAPIDeps{
				Plugins: pluginSvc,
				Themes:  themeSvc,
				SessionResolver: func(_ context.Context, _ *http.Request) (*principal.Principal, error) {
					return &principal.Principal{
						TenantID:     1,
						UserID:       1,
						Role:         "platform_admin",
						IsSuperAdmin: true,
						AuthType:     principal.AuthTypeSession,
						Scopes:       []string{"plugins:write", "appearance:write"},
					}, nil
				},
				StepUpVerifier: func(_ context.Context, _ *http.Request, tok string) (string, error) {
					if tok == "valid-step-up" {
						return "totp", nil
					}
					return "", errors.New("invalid step-up")
				},
			},
		})
		if err != nil {
			t.Fatalf("gateway.New: %v", err)
		}
		cases := []struct {
			method string
			path   string
		}{
			{http.MethodPost, "/api/open/v1/plugins/install-from-catalog"},
			{http.MethodPost, "/api/open/v1/themes/install-from-catalog"},
			{http.MethodPost, "/api/open/v1/plugins/demo/auto-update"},
			{http.MethodPost, "/api/open/v1/plugins/demo/upgrade-from-catalog"},
			{http.MethodPut, "/api/open/v1/plugins/demo/domain-scope"},
		}
		for _, tc := range cases {
			req := httptest.NewRequestWithContext(context.Background(), tc.method, tc.path, bytes.NewBufferString(`{}`))
			req.Header.Set("Authorization", "Bearer session-tok")
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			svc.Router().ServeHTTP(w, req)
			if w.Code != http.StatusUnauthorized {
				t.Fatalf("%s %s without step-up = %d, want 401: %s", tc.method, tc.path, w.Code, w.Body.String())
			}
		}
	})
}

func TestPluginAndThemeSuperAdminOnlyAndRestoreDelegatedScopes(t *testing.T) {
	store := &compatMemPluginStore{
		memPluginStore: &memPluginStore{
			tenants: make(map[string]plugin.TenantPluginRecord),
			plugins: make(map[string]plugin.PluginRecord),
		},
	}
	pluginSvc, err := plugin.NewService(store, memPluginBinder{})
	if err != nil {
		t.Fatalf("plugin.NewService: %v", err)
	}
	store.plugins["tg-bot"] = plugin.PluginRecord{
		ID:                 "tg-bot",
		Version:            "1.0.0",
		ActiveVersion:      "1.0.0",
		Status:             plugin.StatusReadyToRestore,
		ApprovedByOperator: true,
		ApprovedScopes:     []string{"mail:read", "mail:send"},
		Manifest: plugin.Manifest{
			SchemaVersion:   4,
			ID:              "tg-bot",
			Version:         "1.0.0",
			Scopes:          []string{"mail:read"},
			DelegatedScopes: []string{"mail:read", "mail:send"},
			Compatibility:   &plugin.CompatibilityManifest{CoreSDK: "^2.0.0", HostABI: "^2.0.0", HostAPI: "^1.0.0", UrmailVersion: "^1.0.0"},
		},
	}

	isSuper := false
	svc, err := New(Options{
		CoreVersion: "1.0.0",
		OpenAPI: &OpenAPIDeps{
			Plugins: pluginSvc,
			SessionResolver: func(_ context.Context, _ *http.Request) (*principal.Principal, error) {
				return &principal.Principal{
					UserID:       1,
					TenantID:     1,
					Role:         "platform_admin",
					IsSuperAdmin: isSuper,
					AuthType:     principal.AuthTypeSession,
					Scopes:       []string{"plugins:read", "plugins:write", "appearance:write"},
				}, nil
			},
			StepUpVerifier: func(_ context.Context, _ *http.Request, _ string) (string, error) {
				return "totp", nil
			},
		},
	})
	if err != nil {
		t.Fatalf("gateway.New: %v", err)
	}

	// Non-super_admin gets 403 on super_admin-only plugin/theme/publisher endpoints.
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/api/open/v1/plugins"},
		{http.MethodPost, "/api/open/v1/themes"},
		{http.MethodPost, "/api/open/v1/plugins/install-from-catalog"},
		{http.MethodPost, "/api/open/v1/themes/install-from-catalog"},
		{http.MethodPost, "/api/open/v1/plugins/tg-bot/upgrade-from-catalog"},
		{http.MethodPost, "/api/open/v1/plugins/trusted-publishers"},
		{http.MethodPost, "/api/open/v1/plugins/trusted-publishers/acme/revoke"},
		{http.MethodPost, "/api/open/v1/plugins/tg-bot/restore"},
	} {
		req := httptest.NewRequestWithContext(context.Background(), tc.method, tc.path, bytes.NewBufferString(`{}`))
		req.Header.Set("Authorization", "Bearer session-tok")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-UrMail-Step-Up", "valid")
		w := httptest.NewRecorder()
		svc.Router().ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Fatalf("non-super_admin %s %s = %d, want 403", tc.method, tc.path, w.Code)
		}
	}

	// Restore with omitted approved_scopes preserves deduplicated union of Scopes and DelegatedScopes.
	isSuper = true
	reqRestore := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/plugins/tg-bot/restore", bytes.NewBufferString(`{}`))
	reqRestore.Header.Set("Authorization", "Bearer session-tok")
	reqRestore.Header.Set("Content-Type", "application/json")
	wRestore := httptest.NewRecorder()
	svc.Router().ServeHTTP(wRestore, reqRestore)
	if wRestore.Code != http.StatusOK {
		t.Fatalf("POST /plugins/tg-bot/restore = %d: %s", wRestore.Code, wRestore.Body.String())
	}
	got := store.plugins["tg-bot"].ApprovedScopes
	if len(got) != 2 || got[0] != "mail:read" || got[1] != "mail:send" {
		t.Fatalf("expected deduplicated [mail:read mail:send], got %v", got)
	}
}

func TestCatalogSyncAllAndDowngradeGuard(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	pubB64 := base64.StdEncoding.EncodeToString(pub)

	pStore := &compatMemPluginStore{
		memPluginStore: &memPluginStore{
			tenants: make(map[string]plugin.TenantPluginRecord),
			plugins: make(map[string]plugin.PluginRecord),
		},
		packages: make(map[string][]plugin.PackageRecord),
		publishers: map[string]plugin.TrustedPublisherRecord{
			"partner-pub": {Publisher: "partner-pub", PublicKeyB64: pubB64},
		},
		safeModeStages: make(map[string]plugin.HookStageSafeModeRecord),
	}
	pluginSvc, err := plugin.NewService(pStore, memPluginBinder{})
	if err != nil {
		t.Fatalf("plugin.NewService: %v", err)
	}

	tStore := newMemThemeCompatStore()
	tStore.publishers["partner-pub"] = theme.TrustedPublisherRecord{
		Publisher:    "partner-pub",
		PublicKeyB64: pubB64,
	}
	themeSvc := theme.NewService(tStore)

	plugBytesV1 := buildCompatTestArchive(t, plugin.Manifest{
		SchemaVersion: 4, ID: "cat-plug", Name: "Cat Plug", Version: "1.0.0", Publisher: "partner-pub",
		Compatibility: &plugin.CompatibilityManifest{CoreSDK: "^2.0.0", HostABI: ">=2.0.0 <3.0.0", HostAPI: ">=1.0.0 <2.0.0", UrmailVersion: ">=1.0.0"},
		ConfigSchema:  json.RawMessage(`{"type":"object"}`),
	}, []byte("\x00asm\x01\x00\x00\x00"), priv)
	plugSumV1 := sha256.Sum256(plugBytesV1)
	plugDigestV1 := "sha256:" + hex.EncodeToString(plugSumV1[:])

	plugBytesV2 := buildCompatTestArchive(t, plugin.Manifest{
		SchemaVersion: 4, ID: "cat-plug", Name: "Cat Plug", Version: "2.0.0", Publisher: "partner-pub",
		Compatibility: &plugin.CompatibilityManifest{CoreSDK: "^2.0.0", HostABI: ">=2.0.0 <3.0.0", HostAPI: ">=1.0.0 <2.0.0", UrmailVersion: ">=1.0.0"},
		ConfigSchema:  json.RawMessage(`{"type":"object"}`),
	}, []byte("\x00asm\x01\x00\x00\x00"), priv)
	plugSumV2 := sha256.Sum256(plugBytesV2)
	plugDigestV2 := "sha256:" + hex.EncodeToString(plugSumV2[:])

	themeBytesV1 := buildCompatThemeArchive(t, theme.ThemeManifest{
		SchemaVersion: 2, Kind: "theme", ID: "cat-theme", Name: "Cat Theme", Version: "1.0.0", Publisher: "partner-pub",
		Compatibility: &theme.ThemeCompatibilityManifest{WebmailAPI: ">=1.0.0 <2.0.0", ThemeSDK: ">=1.0.0 <2.0.0", UrmailVersion: ">=1.0.0"},
	}, priv)
	themeSumV1 := sha256.Sum256(themeBytesV1)
	themeDigestV1 := "sha256:" + hex.EncodeToString(themeSumV1[:])

	srvURL := "https://catalog-sync-test.example"
	idx := catalog.Index{
		SchemaVersion: 2,
		Sequence:      1,
		GeneratedAt:   time.Now().UTC(),
		ExpiresAt:     hardenedIndexExpiry(),
		Publisher:     "partner-pub",
		Plugins: []catalog.CatalogItem{{
			ID: "cat-plug", Name: "Cat Plug", Kind: catalog.KindPlugin, Publisher: "partner-pub",
			Releases: []catalog.ReleaseEntry{
				{Version: "1.0.0", Digest: plugDigestV1, DownloadURL: srvURL + "/cat-plug-1.0.0.urplug", Compatibility: &catalog.CatalogCompatibility{CoreSDK: "^2.0.0", HostABI: ">=2.0.0 <3.0.0", UrmailVersion: ">=1.0.0"}},
				{Version: "2.0.0", Digest: plugDigestV2, DownloadURL: srvURL + "/cat-plug-2.0.0.urplug", Compatibility: &catalog.CatalogCompatibility{CoreSDK: "^2.0.0", HostABI: ">=2.0.0 <3.0.0", UrmailVersion: ">=1.0.0"}},
			},
		}},
		Themes: []catalog.CatalogItem{{
			ID: "cat-theme", Name: "Cat Theme", Kind: catalog.KindTheme, Publisher: "partner-pub",
			Releases: []catalog.ReleaseEntry{
				{Version: "1.0.0", Digest: themeDigestV1, DownloadURL: srvURL + "/cat-theme-1.0.0.urtheme", Compatibility: &catalog.CatalogCompatibility{ThemeSDK: ">=1.0.0 <2.0.0", UrmailVersion: ">=1.0.0"}},
			},
		}},
	}
	idxBytes, _ := json.Marshal(idx)
	idxSig, _ := catalog.SignIndex(idxBytes, priv)

	httpClient := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			switch req.URL.Path {
			case "/index.json":
				_, _ = rec.Write(idxBytes)
			case "/index.json.sig":
				_, _ = rec.WriteString(idxSig)
			case "/cat-plug-1.0.0.urplug":
				_, _ = rec.Write(plugBytesV1)
			case "/cat-plug-2.0.0.urplug":
				_, _ = rec.Write(plugBytesV2)
			case "/cat-theme-1.0.0.urtheme":
				_, _ = rec.Write(themeBytesV1)
			default:
				rec.WriteHeader(http.StatusNotFound)
			}
			return rec.Result(), nil
		}),
	}

	catStore := newMemCatalogStore()
	catalogSvc := catalog.NewService(catStore, httpClient)
	srcOK, err := catalogSvc.AddSource(context.Background(), catalog.SourceRecord{
		Name: "ok-source", IndexURL: srvURL + "/index.json", Publisher: "partner-pub", PublicKeyB64: pubB64, Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddSource ok: %v", err)
	}
	if _, err := catalogSvc.AddSource(context.Background(), catalog.SourceRecord{
		Name: "broken-source", IndexURL: srvURL + "/missing/index.json", Publisher: "partner-pub", PublicKeyB64: pubB64, Enabled: true,
	}); err != nil {
		t.Fatalf("AddSource broken: %v", err)
	}
	if _, err := catalogSvc.AddSource(context.Background(), catalog.SourceRecord{
		Name: "disabled-source", IndexURL: srvURL + "/disabled/index.json", Publisher: "partner-pub", PublicKeyB64: pubB64, Enabled: false,
	}); err != nil {
		t.Fatalf("AddSource disabled: %v", err)
	}

	svc, err := New(Options{
		CoreVersion: "1.0.0",
		OpenAPI: &OpenAPIDeps{
			Plugins: pluginSvc,
			Themes:  themeSvc,
			Catalog: catalogSvc,
			SessionResolver: func(_ context.Context, _ *http.Request) (*principal.Principal, error) {
				return &principal.Principal{
					UserID: 1, TenantID: 1, Role: "platform_admin", IsSuperAdmin: true, AuthType: principal.AuthTypeSession,
					Scopes: []string{"plugins:read", "plugins:write", "appearance:read", "appearance:write"},
				}, nil
			},
			StepUpVerifier: func(_ context.Context, _ *http.Request, _ string) (string, error) {
				return "totp", nil
			},
		},
	})
	if err != nil {
		t.Fatalf("gateway.New: %v", err)
	}

	// 1. POST /catalog/sync-all syncs enabled sources (1 ok, 1 failed, disabled skipped).
	syncReq := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/catalog/sync-all", nil)
	syncReq.Header.Set("Authorization", "Bearer tok")
	wSync := httptest.NewRecorder()
	svc.Router().ServeHTTP(wSync, syncReq)
	if wSync.Code != http.StatusOK {
		t.Fatalf("POST /catalog/sync-all = %d: %s", wSync.Code, wSync.Body.String())
	}
	var syncResp struct {
		Synced       int    `json:"synced"`
		Failed       int    `json:"failed"`
		Errors       []any  `json:"errors"`
		LastSyncedAt string `json:"last_synced_at"`
	}
	if err := json.Unmarshal(wSync.Body.Bytes(), &syncResp); err != nil {
		t.Fatalf("unmarshal syncResp: %v", err)
	}
	if syncResp.Synced != 1 || syncResp.Failed != 1 || len(syncResp.Errors) != 1 || syncResp.LastSyncedAt == "" {
		t.Fatalf("unexpected syncResp: %+v", syncResp)
	}

	// 2. GET /catalog/entries includes last_synced_at.
	entriesReq := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/open/v1/catalog/entries?kind=all", nil)
	entriesReq.Header.Set("Authorization", "Bearer tok")
	wEntries := httptest.NewRecorder()
	svc.Router().ServeHTTP(wEntries, entriesReq)
	if wEntries.Code != http.StatusOK {
		t.Fatalf("GET /catalog/entries = %d: %s", wEntries.Code, wEntries.Body.String())
	}
	var entriesResp struct {
		LastSyncedAt string `json:"last_synced_at"`
	}
	if err := json.Unmarshal(wEntries.Body.Bytes(), &entriesResp); err != nil || entriesResp.LastSyncedAt == "" {
		t.Fatalf("expected non-empty last_synced_at in GET /catalog/entries, got %s (err=%v)", wEntries.Body.String(), err)
	}

	// 3. Install 2.0.0 then try installing 1.0.0 from catalog -> 409 DOWNGRADE_NOT_ALLOWED.
	bodyV2, _ := json.Marshal(map[string]any{"source_id": srcOK.ID, "id": "cat-plug", "version": "2.0.0"})
	reqV2 := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/plugins/install-from-catalog", bytes.NewReader(bodyV2))
	reqV2.Header.Set("Authorization", "Bearer tok")
	reqV2.Header.Set("Content-Type", "application/json")
	reqV2.Header.Set("X-UrMail-Step-Up", "valid")
	wV2 := httptest.NewRecorder()
	svc.Router().ServeHTTP(wV2, reqV2)
	if wV2.Code != http.StatusCreated {
		t.Fatalf("install v2 = %d: %s", wV2.Code, wV2.Body.String())
	}

	bodyV1, _ := json.Marshal(map[string]any{"source_id": srcOK.ID, "id": "cat-plug", "version": "1.0.0"})
	reqV1 := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/open/v1/plugins/install-from-catalog", bytes.NewReader(bodyV1))
	reqV1.Header.Set("Authorization", "Bearer tok")
	reqV1.Header.Set("Content-Type", "application/json")
	reqV1.Header.Set("X-UrMail-Step-Up", "valid")
	wV1 := httptest.NewRecorder()
	svc.Router().ServeHTTP(wV1, reqV1)
	if wV1.Code != http.StatusConflict {
		t.Fatalf("downgrade install v1 = %d, want 409: %s", wV1.Code, wV1.Body.String())
	}
	if !bytes.Contains(wV1.Body.Bytes(), []byte("DOWNGRADE_NOT_ALLOWED")) {
		t.Fatalf("expected DOWNGRADE_NOT_ALLOWED in body, got %s", wV1.Body.String())
	}
}

func TestExtensionInspectAutoEnableRollbackAndPurgeRoutes(t *testing.T) {
	ctx := context.Background()
	pubB64, privKey, err := plugin.GeneratePublisherKeypair()
	if err != nil {
		t.Fatalf("GeneratePublisherKeypair: %v", err)
	}

	pStore := &compatMemPluginStore{
		memPluginStore: &memPluginStore{
			tenants: make(map[string]plugin.TenantPluginRecord),
			plugins: make(map[string]plugin.PluginRecord),
		},
		packages: make(map[string][]plugin.PackageRecord),
		publishers: map[string]plugin.TrustedPublisherRecord{
			"acme": {Publisher: "acme", PublicKeyB64: pubB64},
		},
		safeModeStages: make(map[string]plugin.HookStageSafeModeRecord),
	}
	pSvc, err := plugin.NewService(pStore, memPluginBinder{})
	if err != nil {
		t.Fatalf("plugin.NewService: %v", err)
	}
	pSvc.SetCoreVersion("1.0.0")

	tStore := newMemThemeCompatStore()
	tStore.publishers["acme"] = theme.TrustedPublisherRecord{Publisher: "acme", PublicKeyB64: pubB64}
	tSvc := theme.NewService(tStore)
	tSvc.SetCoreVersion("1.0.0")

	plugBytes, _, _, err := plugin.PackArchive(plugin.PackageArchive{
		Manifest: plugin.Manifest{
			SchemaVersion: 4,
			ID:            "inspect-plug",
			Name:          "Inspect Plug",
			Version:       "1.0.0",
			Publisher:     "acme",
			Scopes:        []string{"mail:read", "mail:send"},
			AllowedHosts:  []string{"api.example.com"},
			Compatibility: &plugin.CompatibilityManifest{
				CoreSDK:       "^2.0.0",
				HostABI:       "^2.0.0",
				HostAPI:       "^1.0.0",
				UrmailVersion: "^1.0.0",
			},
			ConfigSchema: json.RawMessage(`{"type":"object"}`),
		},
		WasmBytes: []byte("\x00asm\x01\x00\x00\x00"),
	}, privKey)
	if err != nil {
		t.Fatalf("PackArchive plugin: %v", err)
	}

	themeV1 := buildCompatThemeArchive(t, theme.ThemeManifest{
		SchemaVersion: 2,
		Kind:          "theme",
		ID:            "inspect-theme",
		Name:          "Inspect Theme",
		Version:       "1.0.0",
		Publisher:     "acme",
		Stylesheets:   []string{"theme.css"},
		Compatibility: &theme.ThemeCompatibilityManifest{
			UrmailVersion: "^1.0.0",
			WebmailAPI:    "^1.0.0",
			ThemeSDK:      "^1.0.0",
		},
	}, privKey)
	themeV2 := buildCompatThemeArchive(t, theme.ThemeManifest{
		SchemaVersion: 2,
		Kind:          "theme",
		ID:            "inspect-theme",
		Name:          "Inspect Theme",
		Version:       "2.0.0",
		Publisher:     "acme",
		Stylesheets:   []string{"theme.css"},
		Compatibility: &theme.ThemeCompatibilityManifest{
			UrmailVersion: "^1.0.0",
			WebmailAPI:    "^1.0.0",
			ThemeSDK:      "^1.0.0",
		},
	}, privKey)

	svc, err := New(Options{
		CoreVersion: "1.0.0",
		OpenAPI: &OpenAPIDeps{
			SessionResolver: func(_ context.Context, _ *http.Request) (*principal.Principal, error) {
				return &principal.Principal{
					UserID:       1,
					TenantID:     1,
					Role:         "platform_admin",
					IsSuperAdmin: true,
					AuthType:     principal.AuthTypeSession,
					Scopes:       []string{"plugins:read", "plugins:write", "appearance:read", "appearance:write"},
				}, nil
			},
			StepUpVerifier: func(_ context.Context, _ *http.Request, tok string) (string, error) {
				if tok == "valid" {
					return "totp", nil
				}
				return "", errors.New("invalid step-up")
			},
			Plugins:    pSvc,
			Themes:     tSvc,
			ThemeStore: tStore,
		},
	})
	if err != nil {
		t.Fatalf("gateway.New: %v", err)
	}

	// 1. POST /plugins/inspect (no Step-Up required)
	inspBody, _ := json.Marshal(map[string]any{"package_b64": base64.StdEncoding.EncodeToString(plugBytes)})
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/open/v1/plugins/inspect", bytes.NewReader(inspBody))
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	svc.Router().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("POST /plugins/inspect = %d: %s", w.Code, w.Body.String())
	}
	var pInsp plugin.InspectResult
	if err := json.Unmarshal(w.Body.Bytes(), &pInsp); err != nil {
		t.Fatalf("unmarshal plugin inspect: %v", err)
	}
	if !pInsp.SignatureValid || !pInsp.PublisherTrusted || !pInsp.Compatibility.Compatible || pInsp.Manifest.ID != "inspect-plug" {
		t.Fatalf("unexpected plugin inspect result: %+v", pInsp)
	}
	if len(pInsp.HighRiskScopes) == 0 {
		t.Fatalf("expected high_risk_scopes populated, got %+v", pInsp.HighRiskScopes)
	}

	// 2. POST /themes/inspect (no Step-Up required)
	tInspBody, _ := json.Marshal(map[string]any{"package_b64": base64.StdEncoding.EncodeToString(themeV1)})
	req = httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/open/v1/themes/inspect", bytes.NewReader(tInspBody))
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	svc.Router().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("POST /themes/inspect = %d: %s", w.Code, w.Body.String())
	}
	var tInsp theme.InspectResult
	if err := json.Unmarshal(w.Body.Bytes(), &tInsp); err != nil {
		t.Fatalf("unmarshal theme inspect: %v", err)
	}
	if !tInsp.SignatureValid || !tInsp.PublisherTrusted || !tInsp.Compatibility.Compatible || tInsp.Manifest.ID != "inspect-theme" {
		t.Fatalf("unexpected theme inspect result: %+v", tInsp)
	}

	// 3. POST /plugins with auto_enable: true (single Step-Up)
	uploadAutoBody, _ := json.Marshal(map[string]any{
		"package_b64":     base64.StdEncoding.EncodeToString(plugBytes),
		"auto_enable":     true,
		"approved_scopes": []string{"mail:read"},
		"approved_hosts":  []string{"api.example.com"},
	})
	req = httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/open/v1/plugins", bytes.NewReader(uploadAutoBody))
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-UrMail-Step-Up", "valid")
	w = httptest.NewRecorder()
	svc.Router().ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("POST /plugins auto_enable = %d: %s", w.Code, w.Body.String())
	}
	var uploadResp struct {
		Plugin  plugin.PluginRecord `json:"plugin"`
		Enabled bool                `json:"enabled"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &uploadResp); err != nil {
		t.Fatalf("unmarshal uploadResp: %v", err)
	}
	if !uploadResp.Enabled || !uploadResp.Plugin.Enabled {
		t.Fatalf("expected plugin auto-enabled, got %+v", uploadResp)
	}

	// 4. Upload two theme versions, list packages, and rollback
	for _, b := range [][]byte{themeV1, themeV2} {
		tb, _ := json.Marshal(map[string]any{"package_b64": base64.StdEncoding.EncodeToString(b)})
		req = httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/open/v1/themes", bytes.NewReader(tb))
		req.Header.Set("Authorization", "Bearer tok")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-UrMail-Step-Up", "valid")
		w = httptest.NewRecorder()
		svc.Router().ServeHTTP(w, req)
		if w.Code != http.StatusCreated {
			t.Fatalf("POST /themes = %d: %s", w.Code, w.Body.String())
		}
	}
	req = httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/open/v1/themes/inspect-theme/packages", nil)
	req.Header.Set("Authorization", "Bearer tok")
	w = httptest.NewRecorder()
	svc.Router().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /themes/inspect-theme/packages = %d: %s", w.Code, w.Body.String())
	}

	rbBody, _ := json.Marshal(map[string]any{"version": "1.0.0"})
	req = httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/open/v1/themes/inspect-theme/rollback", bytes.NewReader(rbBody))
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-UrMail-Step-Up", "valid")
	w = httptest.NewRecorder()
	svc.Router().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("POST /themes/inspect-theme/rollback = %d: %s", w.Code, w.Body.String())
	}
	if tStore.themes["inspect-theme"].ActiveVersion != "1.0.0" {
		t.Fatalf("expected rolled back version 1.0.0, got %s", tStore.themes["inspect-theme"].ActiveVersion)
	}

	// 5. DELETE with purge_data=true
	req = httptest.NewRequestWithContext(ctx, http.MethodDelete, "/api/open/v1/plugins/inspect-plug?purge_data=true", nil)
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("X-UrMail-Step-Up", "valid")
	w = httptest.NewRecorder()
	svc.Router().ServeHTTP(w, req)
	if w.Code != http.StatusNoContent {
		t.Fatalf("DELETE /plugins/inspect-plug?purge_data=true = %d: %s", w.Code, w.Body.String())
	}

	req = httptest.NewRequestWithContext(ctx, http.MethodDelete, "/api/open/v1/themes/inspect-theme?purge_data=true", nil)
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("X-UrMail-Step-Up", "valid")
	w = httptest.NewRecorder()
	svc.Router().ServeHTTP(w, req)
	if w.Code != http.StatusNoContent {
		t.Fatalf("DELETE /themes/inspect-theme?purge_data=true = %d: %s", w.Code, w.Body.String())
	}
}
