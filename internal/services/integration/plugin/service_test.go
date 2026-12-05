package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

// memoryStore is a thread-safe in-memory Store for unit tests.
type memoryStore struct {
	mu              sync.RWMutex
	plugins         map[string]PluginRecord
	platformConfigs map[string]string
	tenantPlugins   map[string]TenantPluginRecord // key: "<tenantID>:<pluginID>"
	hooks           []HookRecord
	nextID          int64
}

func newMemoryStore() *memoryStore {
	return &memoryStore{
		plugins:         make(map[string]PluginRecord),
		platformConfigs: make(map[string]string),
		tenantPlugins:   make(map[string]TenantPluginRecord),
		nextID:          1,
	}
}

func tenantKey(tenantID int64, pluginID string) string {
	return fmt.Sprintf("%d:%s", tenantID, pluginID)
}

func (m *memoryStore) UpsertPlugin(_ context.Context, rec PluginRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.plugins[rec.ID] = rec
	// Replace hooks for this plugin.
	filtered := m.hooks[:0]
	for _, h := range m.hooks {
		if h.PluginID != rec.ID {
			filtered = append(filtered, h)
		}
	}
	for _, hm := range rec.Manifest.Hooks {
		filtered = append(filtered, HookRecord{
			ID:         m.nextID,
			PluginID:   rec.ID,
			Stage:      hm.Stage,
			Endpoint:   hm.Endpoint,
			TimeoutMS:  hm.TimeoutMS,
			FailPolicy: hm.FailPolicy,
			Enabled:    rec.Enabled,
		})
		m.nextID++
	}
	m.hooks = filtered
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
	for i := range m.hooks {
		if m.hooks[i].PluginID == pluginID {
			m.hooks[i].Enabled = enabled
		}
	}
	return p, nil
}

func (m *memoryStore) DeletePlugin(_ context.Context, pluginID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.plugins[pluginID]; !ok {
		return ErrPluginNotFound
	}
	delete(m.plugins, pluginID)
	delete(m.platformConfigs, pluginID)
	for k, tp := range m.tenantPlugins {
		if tp.PluginID == pluginID {
			delete(m.tenantPlugins, k)
		}
	}
	filtered := m.hooks[:0]
	for _, h := range m.hooks {
		if h.PluginID != pluginID {
			filtered = append(filtered, h)
		}
	}
	m.hooks = filtered
	return nil
}

func (m *memoryStore) UpsertTenantPlugin(_ context.Context, rec TenantPluginRecord) (TenantPluginRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := tenantKey(rec.TenantID, rec.PluginID)
	if existing, ok := m.tenantPlugins[k]; ok {
		rec.ID = existing.ID
	} else {
		rec.ID = m.nextID
		m.nextID++
	}
	m.tenantPlugins[k] = rec
	return rec, nil
}

func (m *memoryStore) GetTenantPlugin(_ context.Context, tenantID int64, pluginID string) (TenantPluginRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	tp, ok := m.tenantPlugins[tenantKey(tenantID, pluginID)]
	if !ok {
		return TenantPluginRecord{}, ErrTenantNotEnabled
	}
	return tp, nil
}

func (m *memoryStore) ListTenantPlugins(_ context.Context, tenantID int64) ([]TenantPluginRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []TenantPluginRecord
	for _, tp := range m.tenantPlugins {
		if tp.TenantID == tenantID {
			out = append(out, tp)
		}
	}
	return out, nil
}

func (m *memoryStore) SetTenantPluginEnabled(_ context.Context, tenantID int64, pluginID string, enabled bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := tenantKey(tenantID, pluginID)
	tp, ok := m.tenantPlugins[k]
	if !ok {
		return ErrTenantNotEnabled
	}
	tp.Enabled = enabled
	m.tenantPlugins[k] = tp
	return nil
}

func (m *memoryStore) UpdateTenantPluginConfig(_ context.Context, tenantID int64, pluginID string, config json.RawMessage) (TenantPluginRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := tenantKey(tenantID, pluginID)
	tp, ok := m.tenantPlugins[k]
	if !ok {
		return TenantPluginRecord{}, ErrTenantNotEnabled
	}
	tp.Config = config
	m.tenantPlugins[k] = tp
	return tp, nil
}

func (m *memoryStore) ListEnabledHooksByStage(_ context.Context, stage string) ([]HookRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []HookRecord
	for _, h := range m.hooks {
		if h.Stage == stage && h.Enabled {
			out = append(out, h)
		}
	}
	return out, nil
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

func (b *fakeBinder) BindClient(_ context.Context, tenantID int64, pluginID string, _ []string) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.counter++
	clientID := fmt.Sprintf("oauth_%s_t%d_%d", pluginID, tenantID, b.counter)
	b.calls = append(b.calls, clientID)
	return clientID, nil
}

type funcHookInvoker func(ctx context.Context, hook HookRecord, req HookRequest) (HookResponse, error)

func (f funcHookInvoker) Invoke(ctx context.Context, hook HookRecord, req HookRequest) (HookResponse, error) {
	return f(ctx, hook, req)
}

func validManifestJSON() []byte {
	return []byte(`{
		"id": "telegram-bot",
		"version": "1.2.0",
		"scopes": ["mail:read", "mail:send"],
		"events": ["message.received"],
		"hooks": [
			{
				"stage": "smtp.inbound",
				"endpoint": "grpc://telegram-bot:9090",
				"timeout_ms": 1500,
				"fail_policy": "fail-open"
			}
		],
		"ui_slots": [
			{
				"slot": "mail_sidebar",
				"label_key": "plugin.telegram.sidebar",
				"iframe_url": "https://plugins.example.com/telegram/sidebar"
			},
			{
				"slot": "tenant_settings",
				"label_key": "plugin.telegram.settings",
				"iframe_url": "/plugins/telegram/settings"
			}
		],
		"config_schema": {
			"type": "object",
			"properties": {
				"bot_token": {"type": "string"}
			}
		}
	}`)
}

func TestManifestParseValid(t *testing.T) {
	m, err := ParseManifest(validManifestJSON())
	if err != nil {
		t.Fatalf("ParseManifest unexpected error: %v", err)
	}
	if m.ID != "telegram-bot" || m.Version != "1.2.0" {
		t.Fatalf("unexpected manifest identity: %+v", m)
	}
	if len(m.Hooks) != 1 || m.Hooks[0].TimeoutMS != 1500 || m.Hooks[0].FailPolicy != FailPolicyOpen {
		t.Fatalf("unexpected hooks: %+v", m.Hooks)
	}
	if len(m.UISlots) != 2 {
		t.Fatalf("expected 2 UI slots, got %d", len(m.UISlots))
	}
}

func TestManifestRejectsInvalidFields(t *testing.T) {
	cases := map[string]string{
		"uppercase id":       `{"id":"TelegramBot","version":"1.0.0","scopes":[],"events":[],"config_schema":{}}`,
		"short id":           `{"id":"a","version":"1.0.0","scopes":[],"events":[],"config_schema":{}}`,
		"bad version":        `{"id":"valid-id","version":"1.0 0","scopes":[],"events":[],"config_schema":{}}`,
		"bad hook stage":     `{"id":"valid-id","version":"1.0.0","scopes":[],"events":[],"hooks":[{"stage":"imap.fetch","endpoint":"grpc://p:9000"}],"config_schema":{}}`,
		"hook timeout > 3s":  `{"id":"valid-id","version":"1.0.0","scopes":[],"events":[],"hooks":[{"stage":"smtp.inbound","endpoint":"grpc://p:9000","timeout_ms":3001}],"config_schema":{}}`,
		"hook timeout <= 0":  `{"id":"valid-id","version":"1.0.0","scopes":[],"events":[],"hooks":[{"stage":"smtp.inbound","endpoint":"grpc://p:9000","timeout_ms":-5}],"config_schema":{}}`,
		"bad fail policy":    `{"id":"valid-id","version":"1.0.0","scopes":[],"events":[],"hooks":[{"stage":"smtp.inbound","endpoint":"grpc://p:9000","fail_policy":"ignore"}],"config_schema":{}}`,
		"bad ui slot":        `{"id":"valid-id","version":"1.0.0","scopes":[],"events":[],"ui_slots":[{"slot":"admin_root","label_key":"k","iframe_url":"/x"}],"config_schema":{}}`,
		"http iframe url":    `{"id":"valid-id","version":"1.0.0","scopes":[],"events":[],"ui_slots":[{"slot":"nav_menu","label_key":"k","iframe_url":"http://evil.example/x"}],"config_schema":{}}`,
		"js iframe url":      `{"id":"valid-id","version":"1.0.0","scopes":[],"events":[],"ui_slots":[{"slot":"nav_menu","label_key":"k","iframe_url":"javascript:alert(1)"}],"config_schema":{}}`,
		"array configSchema": `{"id":"valid-id","version":"1.0.0","scopes":[],"events":[],"config_schema":[]}`,
		"null configSchema":  `{"id":"valid-id","version":"1.0.0","scopes":[],"events":[],"config_schema":null}`,
		"unknown field":      `{"id":"valid-id","version":"1.0.0","scopes":[],"events":[],"config_schema":{},"extra":1}`,
	}

	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseManifest([]byte(raw)); !errors.Is(err, ErrInvalidManifest) {
				t.Fatalf("%s: expected ErrInvalidManifest, got %v", name, err)
			}
		})
	}
}

func TestHookGatewayTimeoutFailOpenAndFailClosed(t *testing.T) {
	store := newMemoryStore()
	store.hooks = []HookRecord{
		{
			ID:         1,
			PluginID:   "slow-open-plugin",
			Stage:      StageSMTPInbound,
			Endpoint:   "grpc://slow-open:9000",
			TimeoutMS:  25,
			FailPolicy: FailPolicyOpen,
			Enabled:    true,
		},
	}

	gw, err := NewHookGateway(store, funcHookInvoker(func(ctx context.Context, _ HookRecord, _ HookRequest) (HookResponse, error) {
		<-ctx.Done()
		return HookResponse{}, ctx.Err()
	}))
	if err != nil {
		t.Fatalf("NewHookGateway: %v", err)
	}

	verdict, err := gw.Evaluate(context.Background(), StageSMTPInbound, HookRequest{
		TenantID: 1,
		Stage:    StageSMTPInbound,
		Sender:   "alice@example.com",
	})
	if err != nil {
		t.Fatalf("fail-open hook must not return error: %v", err)
	}
	if verdict.Action != ActionAccept {
		t.Fatalf("expected accept verdict on fail-open timeout, got %q", verdict.Action)
	}
	if len(verdict.AddedHeaders) != 1 || verdict.AddedHeaders[0].Name != BypassedHeaderName {
		t.Fatalf("expected %s header, got %+v", BypassedHeaderName, verdict.AddedHeaders)
	}

	// Now switch to fail-closed and verify error + reject verdict.
	store.hooks[0].FailPolicy = FailPolicyClosed
	verdict, err = gw.Evaluate(context.Background(), StageSMTPInbound, HookRequest{
		TenantID: 1,
		Stage:    StageSMTPInbound,
		Sender:   "alice@example.com",
	})
	if !errors.Is(err, ErrHookFailedClosed) {
		t.Fatalf("expected ErrHookFailedClosed, got %v", err)
	}
	if verdict.Action != ActionReject {
		t.Fatalf("expected reject verdict on fail-closed timeout, got %q", verdict.Action)
	}
}

func TestHookGatewayRejectsBodyAndAttachmentMutation(t *testing.T) {
	store := newMemoryStore()
	store.hooks = []HookRecord{
		{
			ID:         1,
			PluginID:   "mutator-plugin",
			Stage:      StageSMTPSubmission,
			Endpoint:   "grpc://mutator:9000",
			TimeoutMS:  500,
			FailPolicy: FailPolicyOpen,
			Enabled:    true,
		},
	}

	bodyText := "tampered body"
	cases := map[string]HookResponse{
		"body field":        {Action: ActionAccept, Body: &bodyText},
		"raw_body field":    {Action: ActionAccept, RawBody: &bodyText},
		"mutate_body field": {Action: ActionAccept, MutateBody: &bodyText},
		"attachments field": {Action: ActionAccept, Attachments: json.RawMessage(`[{"name":"evil.exe"}]`)},
		"body action":       {Action: "modify_body"},
		"attachment action": {Action: "strip_attachment"},
	}

	for name, resp := range cases {
		t.Run(name, func(t *testing.T) {
			gw, err := NewHookGateway(store, funcHookInvoker(func(_ context.Context, _ HookRecord, _ HookRequest) (HookResponse, error) {
				return resp, nil
			}))
			if err != nil {
				t.Fatalf("NewHookGateway: %v", err)
			}
			_, evalErr := gw.Evaluate(context.Background(), StageSMTPSubmission, HookRequest{
				TenantID: 1,
				Stage:    StageSMTPSubmission,
			})
			if !errors.Is(evalErr, ErrBodyMutationForbidden) {
				t.Fatalf("%s: expected ErrBodyMutationForbidden, got %v", name, evalErr)
			}
		})
	}
}

func TestHookGatewayWhitelistActions(t *testing.T) {
	store := newMemoryStore()
	store.hooks = []HookRecord{
		{ID: 1, PluginID: "header-plugin", Stage: StageSMTPInbound, Endpoint: "grpc://h:9000", TimeoutMS: 500, FailPolicy: FailPolicyOpen, Enabled: true},
		{ID: 2, PluginID: "route-plugin", Stage: StageSMTPInbound, Endpoint: "grpc://r:9000", TimeoutMS: 500, FailPolicy: FailPolicyOpen, Enabled: true},
	}

	gw, err := NewHookGateway(store, funcHookInvoker(func(_ context.Context, hook HookRecord, _ HookRequest) (HookResponse, error) {
		switch hook.PluginID {
		case "header-plugin":
			return HookResponse{
				Action:     ActionAddHeader,
				AddHeaders: []HookHeader{{Name: "X-Plugin-Tag", Value: "scanned"}},
			}, nil
		case "route-plugin":
			return HookResponse{
				Action:            ActionRewriteRecipientRoute,
				RewriteRecipients: []string{"archive+bob@example.com"},
			}, nil
		default:
			return HookResponse{Action: ActionAccept}, nil
		}
	}))
	if err != nil {
		t.Fatalf("NewHookGateway: %v", err)
	}

	verdict, err := gw.Evaluate(context.Background(), StageSMTPInbound, HookRequest{
		TenantID:   1,
		Stage:      StageSMTPInbound,
		Sender:     "alice@example.com",
		Recipients: []string{"bob@example.com"},
	})
	if err != nil {
		t.Fatalf("Evaluate unexpected error: %v", err)
	}
	if verdict.Action != ActionAccept {
		t.Fatalf("expected accept, got %q", verdict.Action)
	}
	if len(verdict.AddedHeaders) != 1 || verdict.AddedHeaders[0].Name != "X-Plugin-Tag" {
		t.Fatalf("unexpected added headers: %+v", verdict.AddedHeaders)
	}
	if len(verdict.RewrittenRecipients) != 1 || verdict.RewrittenRecipients[0] != "archive+bob@example.com" {
		t.Fatalf("unexpected rewritten recipients: %+v", verdict.RewrittenRecipients)
	}
}

func TestPluginOperatorApprovalGate(t *testing.T) {
	store := newMemoryStore()
	binder := &fakeBinder{}
	svc, err := NewService(store, binder)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	m, err := ParseManifest(validManifestJSON())
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}

	digest := "ghcr.io/urmail/telegram-bot@sha256:" + repeatChar('a', 64)
	rec, err := svc.InstallPlugin(context.Background(), m, digest)
	if err != nil {
		t.Fatalf("InstallPlugin: %v", err)
	}
	if rec.ApprovedByOperator || rec.Enabled {
		t.Fatalf("newly installed plugin must start unapproved and disabled: %+v", rec)
	}

	// Tenant cannot enable before operator approval.
	if _, err := svc.EnableForTenant(context.Background(), 10, m.ID, nil); !errors.Is(err, ErrPluginNotApproved) {
		t.Fatalf("expected ErrPluginNotApproved, got %v", err)
	}

	// Approved but not yet enabled by operator.
	if _, err := svc.ApprovePlugin(context.Background(), m.ID, false); err != nil {
		t.Fatalf("ApprovePlugin(enable=false): %v", err)
	}
	if _, err := svc.EnableForTenant(context.Background(), 10, m.ID, nil); !errors.Is(err, ErrPluginNotEnabled) {
		t.Fatalf("expected ErrPluginNotEnabled, got %v", err)
	}

	// Approved and enabled -> tenant enablement succeeds and mints OAuth binding.
	if _, err := svc.ApprovePlugin(context.Background(), m.ID, true); err != nil {
		t.Fatalf("ApprovePlugin(enable=true): %v", err)
	}
	tp, err := svc.EnableForTenant(context.Background(), 10, m.ID, json.RawMessage(`{"bot_token":"tok-10"}`))
	if err != nil {
		t.Fatalf("EnableForTenant: %v", err)
	}
	if tp.OAuthClientID == "" || !tp.Enabled {
		t.Fatalf("expected minted oauth client and enabled binding, got %+v", tp)
	}
}

func TestPluginCrossTenantIsolation(t *testing.T) {
	store := newMemoryStore()
	binder := &fakeBinder{}
	svc, err := NewService(store, binder)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	m, err := ParseManifest(validManifestJSON())
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	digest := "sha256:" + repeatChar('b', 64)
	if _, err := svc.InstallPlugin(context.Background(), m, digest); err != nil {
		t.Fatalf("InstallPlugin: %v", err)
	}
	if _, err := svc.ApprovePlugin(context.Background(), m.ID, true); err != nil {
		t.Fatalf("ApprovePlugin: %v", err)
	}

	// Invalid tenant ID must fail closed.
	if _, err := svc.EnableForTenant(context.Background(), 0, m.ID, nil); !errors.Is(err, ErrInvalidTenantID) {
		t.Fatalf("expected ErrInvalidTenantID, got %v", err)
	}

	tp1, err := svc.EnableForTenant(context.Background(), 1, m.ID, json.RawMessage(`{"channel":"t1"}`))
	if err != nil {
		t.Fatalf("EnableForTenant(1): %v", err)
	}
	tp2, err := svc.EnableForTenant(context.Background(), 2, m.ID, json.RawMessage(`{"channel":"t2"}`))
	if err != nil {
		t.Fatalf("EnableForTenant(2): %v", err)
	}

	if tp1.OAuthClientID == tp2.OAuthClientID {
		t.Fatalf("each (plugin x tenant) must receive a distinct OAuth client_id, got %q", tp1.OAuthClientID)
	}

	// Disabling for tenant 1 must not affect tenant 2.
	if err := svc.DisableForTenant(context.Background(), 1, m.ID); err != nil {
		t.Fatalf("DisableForTenant(1): %v", err)
	}
	got1, err := svc.GetTenantPlugin(context.Background(), 1, m.ID)
	if err != nil || got1.Enabled {
		t.Fatalf("tenant 1 should be disabled, got %+v err=%v", got1, err)
	}
	got2, err := svc.GetTenantPlugin(context.Background(), 2, m.ID)
	if err != nil || !got2.Enabled {
		t.Fatalf("tenant 2 must remain enabled, got %+v err=%v", got2, err)
	}
	list1, err := svc.ListTenantPlugins(context.Background(), 1)
	if err != nil || len(list1) != 1 || list1[0].TenantID != 1 {
		t.Fatalf("tenant 1 list leaked or mismatched: %+v err=%v", list1, err)
	}

	// Uninstall cascades.
	if err := svc.UninstallPlugin(context.Background(), m.ID); err != nil {
		t.Fatalf("UninstallPlugin: %v", err)
	}
	if _, err := svc.GetTenantPlugin(context.Background(), 2, m.ID); !errors.Is(err, ErrTenantNotEnabled) {
		t.Fatalf("expected cascaded deletion for tenant 2, got %v", err)
	}
}

func repeatChar(ch byte, n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = ch
	}
	return string(b)
}

func TestHookGatewayClampsExcessiveTimeout(t *testing.T) {
	store := newMemoryStore()
	store.hooks = []HookRecord{
		{
			ID:         1,
			PluginID:   "oversized-timeout",
			Stage:      StageSMTPInbound,
			Endpoint:   "grpc://p:9000",
			TimeoutMS:  30000, // exceeds 3s cap
			FailPolicy: FailPolicyOpen,
			Enabled:    true,
		},
	}

	var deadlineDelta time.Duration
	gw, err := NewHookGateway(store, funcHookInvoker(func(ctx context.Context, _ HookRecord, _ HookRequest) (HookResponse, error) {
		dl, ok := ctx.Deadline()
		if !ok {
			t.Fatal("expected context deadline to be set")
		}
		deadlineDelta = time.Until(dl)
		return HookResponse{Action: ActionAccept}, nil
	}))
	if err != nil {
		t.Fatalf("NewHookGateway: %v", err)
	}
	if _, err := gw.Evaluate(context.Background(), StageSMTPInbound, HookRequest{TenantID: 1, Stage: StageSMTPInbound}); err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if deadlineDelta > MaxHookTimeout || deadlineDelta <= 0 {
		t.Fatalf("expected clamped deadline in (0, %v], got %v", MaxHookTimeout, deadlineDelta)
	}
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

	m, ok := BuiltInManifest("telegram-bot")
	if !ok {
		t.Fatal("expected built-in telegram-bot manifest")
	}
	if _, err := svc.InstallPlugin(context.Background(), m, OfficialTelegramBotDigest); err != nil {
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

func TestConfigureForTenantAutoEnablesApprovedPlugin(t *testing.T) {
	store := newMemoryStore()
	svc, err := NewService(store, &fakeBinder{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	m, ok := BuiltInManifest("telegram-bot")
	if !ok {
		t.Fatal("expected built-in telegram-bot manifest")
	}
	if _, err := svc.InstallPlugin(context.Background(), m, OfficialTelegramBotDigest); err != nil {
		t.Fatalf("InstallPlugin: %v", err)
	}

	// Unapproved plugin cannot be configured.
	if _, err := svc.ConfigureForTenant(context.Background(), 1, "telegram-bot", json.RawMessage(`{"admin_chat_ids":[5131924767]}`)); !errors.Is(err, ErrPluginNotApproved) {
		t.Fatalf("expected ErrPluginNotApproved, got %v", err)
	}

	// Approve & enable plugin globally, then configure without prior EnableForTenant.
	if _, err := svc.ApprovePlugin(context.Background(), "telegram-bot", true); err != nil {
		t.Fatalf("ApprovePlugin: %v", err)
	}
	rec, err := svc.ConfigureForTenant(context.Background(), 1, "telegram-bot", json.RawMessage(`{"admin_chat_ids":[5131924767],"content_policy":"summary"}`))
	if err != nil {
		t.Fatalf("ConfigureForTenant auto-enable: %v", err)
	}
	if !rec.Enabled || rec.OAuthClientID == "" {
		t.Fatalf("expected enabled binding with oauth client id, got %+v", rec)
	}
	if string(rec.Config) != `{"admin_chat_ids":[5131924767],"content_policy":"summary"}` {
		t.Fatalf("unexpected config: %s", rec.Config)
	}
}
