package marketplace

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func signIndex(t *testing.T, priv ed25519.PrivateKey, idx RemoteIndex) ([]byte, string) {
	t.Helper()
	raw, err := json.Marshal(idx)
	if err != nil {
		t.Fatalf("json.Marshal(idx) failed: %v", err)
	}
	sig := ed25519.Sign(priv, raw)
	return raw, base64.StdEncoding.EncodeToString(sig)
}

func TestVerifyAndLoadIndex_ValidSignature(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey failed: %v", err)
	}

	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	svc, err := New(Options{
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	idx := RemoteIndex{
		Version:     "2026.12.05",
		GeneratedAt: now.Add(-1 * time.Hour),
		ExpiresAt:   now.Add(24 * time.Hour),
		Entries: []IndexEntry{
			{
				ID:          "telegram-bot",
				Kind:        KindPlugin,
				Name:        "Telegram Bot",
				Description: "Mail notifications and triage via Telegram",
				Version:     "1.2.0",
				Image:       "ghcr.io/urmail/plugin-telegram",
				Digest:      "sha256:abcdef",
				Scopes:      []string{"mail:read", "webhook:receive"},
			},
		},
	}

	raw, sigB64 := signIndex(t, priv, idx)
	loaded, err := svc.VerifyAndLoadIndex(raw, sigB64, pub)
	if err != nil {
		t.Fatalf("VerifyAndLoadIndex failed: %v", err)
	}
	if loaded.Version != idx.Version || len(loaded.Entries) != 1 || loaded.Entries[0].ID != "telegram-bot" {
		t.Fatalf("unexpected loaded index: %+v", loaded)
	}
	if loaded.Entries[0].Source != "remote" {
		t.Fatalf("entry source = %q, want %q", loaded.Entries[0].Source, "remote")
	}
}

func TestVerifyAndLoadIndex_RejectsTamperedWrongKeyExpired(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey failed: %v", err)
	}
	otherPub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey (other) failed: %v", err)
	}

	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	svc, err := New(Options{
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	validIdx := RemoteIndex{
		Version:     "2026.12.05",
		GeneratedAt: now,
		ExpiresAt:   now.Add(12 * time.Hour),
		Entries: []IndexEntry{
			{ID: "spam-hook", Kind: KindPlugin, Name: "Spam Hook", Version: "1.0.0"},
		},
	}
	raw, sigB64 := signIndex(t, priv, validIdx)

	// Tamper with payload.
	tampered := append([]byte(nil), raw...)
	tampered[len(tampered)-2] = 'X'
	if _, err := svc.VerifyAndLoadIndex(tampered, sigB64, pub); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("tampered payload error = %v, want ErrInvalidSignature", err)
	}

	// Wrong public key.
	if _, err := svc.VerifyAndLoadIndex(raw, sigB64, otherPub); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("wrong key error = %v, want ErrInvalidSignature", err)
	}

	// Invalid public key size.
	if _, err := svc.VerifyAndLoadIndex(raw, sigB64, ed25519.PublicKey([]byte("short"))); !errors.Is(err, ErrInvalidPublicKey) {
		t.Fatalf("short key error = %v, want ErrInvalidPublicKey", err)
	}

	// Empty payload.
	if _, err := svc.VerifyAndLoadIndex(nil, sigB64, pub); !errors.Is(err, ErrEmptyIndex) {
		t.Fatalf("empty payload error = %v, want ErrEmptyIndex", err)
	}

	// Malformed base64 signature.
	if _, err := svc.VerifyAndLoadIndex(raw, "not-valid-base64!!!", pub); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("malformed signature error = %v, want ErrInvalidSignature", err)
	}

	// Expired index (signed validly, but ExpiresAt is in the past).
	expiredIdx := validIdx
	expiredIdx.ExpiresAt = now.Add(-1 * time.Minute)
	expRaw, expSig := signIndex(t, priv, expiredIdx)
	if _, err := svc.VerifyAndLoadIndex(expRaw, expSig, pub); !errors.Is(err, ErrIndexExpired) {
		t.Fatalf("expired index error = %v, want ErrIndexExpired", err)
	}

	// Missing ExpiresAt must also fail-closed.
	noExpIdx := validIdx
	noExpIdx.ExpiresAt = time.Time{}
	noExpRaw, noExpSig := signIndex(t, priv, noExpIdx)
	if _, err := svc.VerifyAndLoadIndex(noExpRaw, noExpSig, pub); !errors.Is(err, ErrIndexExpired) {
		t.Fatalf("zero expires_at error = %v, want ErrIndexExpired", err)
	}
}

func TestListCatalog_UnifiedMergingAndPerTenantStatus(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey failed: %v", err)
	}

	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	currentTime := now
	store := NewMemoryStore()

	svc, err := New(Options{
		Store: store,
		Now:   func() time.Time { return currentTime },
		LocalCatalog: []IndexEntry{
			{
				ID:          "telegram-bot",
				Kind:        KindPlugin,
				Name:        "Telegram Bot (Local Override)",
				Description: "Operator-curated local entry",
				Version:     "1.2.1",
			},
			{
				ID:       "notion-sync",
				Kind:     KindOAuthApp,
				Name:     "Notion Sync",
				ClientID: "oauth-notion-1",
				Scopes:   []string{"mail:read"},
			},
		},
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	remoteIdx := RemoteIndex{
		Version:     "2026.12.05",
		GeneratedAt: now,
		ExpiresAt:   now.Add(2 * time.Hour),
		Entries: []IndexEntry{
			{
				ID:      "telegram-bot",
				Kind:    KindPlugin,
				Name:    "Telegram Bot (Remote)",
				Version: "1.2.0",
			},
			{
				ID:      "dlp-milter",
				Kind:    KindPlugin,
				Name:    "DLP Milter",
				Version: "0.9.0",
			},
		},
	}
	raw, sig := signIndex(t, priv, remoteIdx)
	if _, err := svc.VerifyAndLoadIndex(raw, sig, pub); err != nil {
		t.Fatalf("VerifyAndLoadIndex failed: %v", err)
	}

	// Operator installs telegram-bot and a custom CLI plugin not in any catalog.
	store.SetInstalledPlugin(PluginInstallation{
		PluginID: "telegram-bot",
		Version:  "1.2.1",
		Digest:   "sha256:1111",
	})
	store.SetInstalledPlugin(PluginInstallation{
		PluginID: "custom-cli-hook",
		Version:  "0.1.0",
		Digest:   "sha256:2222",
	})

	// Tenant A enables telegram-bot and tries to enable uninstalled dlp-milter (must stay disabled).
	store.SetTenantPluginState(TenantPluginState{TenantID: "tenant-a", PluginID: "telegram-bot", Enabled: true})
	store.SetTenantPluginState(TenantPluginState{TenantID: "tenant-a", PluginID: "dlp-milter", Enabled: true})
	// Tenant A authorizes notion-sync and a dynamically registered external OAuth app.
	store.SetTenantOAuthApp(OAuthAppAuthorization{
		TenantID:   "tenant-a",
		AppID:      "notion-sync",
		ClientID:   "oauth-notion-1",
		Authorized: true,
	})
	store.SetTenantOAuthApp(OAuthAppAuthorization{
		TenantID:   "tenant-a",
		AppID:      "crm-connector",
		ClientID:   "dyn-crm-99",
		Name:       "CRM Connector",
		Scopes:     []string{"contacts:read"},
		Authorized: true,
	})

	// Tenant B has nothing enabled/authorized.
	ctx := context.Background()
	if _, err := svc.ListCatalog(ctx, "  "); !errors.Is(err, ErrInvalidTenantID) {
		t.Fatalf("empty tenantID error = %v, want ErrInvalidTenantID", err)
	}

	itemsA, err := svc.ListCatalog(ctx, "tenant-a")
	if err != nil {
		t.Fatalf("ListCatalog(tenant-a) failed: %v", err)
	}

	byID := make(map[string]CatalogItem, len(itemsA))
	for _, it := range itemsA {
		byID[it.ID] = it
	}
	if len(byID) != 5 {
		t.Fatalf("tenant-a catalog len = %d, want 5; items=%+v", len(itemsA), itemsA)
	}

	// Local overrides remote on telegram-bot; installed & enabled for tenant-a.
	tg := byID["telegram-bot"]
	if tg.Source != "local" || tg.Name != "Telegram Bot (Local Override)" || !tg.Installed || !tg.Enabled {
		t.Fatalf("unexpected telegram-bot item for tenant-a: %+v", tg)
	}

	// dlp-milter is from remote index, not installed by operator -> Installed=false, Enabled=false.
	dlp := byID["dlp-milter"]
	if dlp.Source != "remote" || dlp.Installed || dlp.Enabled {
		t.Fatalf("unexpected dlp-milter item for tenant-a: %+v", dlp)
	}

	// custom-cli-hook is operator-installed outside catalog -> Installed=true, Enabled=false.
	custom := byID["custom-cli-hook"]
	if custom.Kind != KindPlugin || !custom.Installed || custom.Enabled || custom.Digest != "sha256:2222" {
		t.Fatalf("unexpected custom-cli-hook item: %+v", custom)
	}

	// notion-sync OAuth app is authorized for tenant-a.
	notion := byID["notion-sync"]
	if notion.Kind != KindOAuthApp || !notion.Installed || !notion.Enabled {
		t.Fatalf("unexpected notion-sync item for tenant-a: %+v", notion)
	}

	// crm-connector dynamic OAuth app is merged for tenant-a.
	crm := byID["crm-connector"]
	if crm.Kind != KindOAuthApp || crm.Source != "tenant_oauth" || !crm.Installed || !crm.Enabled {
		t.Fatalf("unexpected crm-connector item for tenant-a: %+v", crm)
	}

	// Tenant B should see telegram-bot installed but not enabled, and no crm-connector.
	itemsB, err := svc.ListCatalog(ctx, "tenant-b")
	if err != nil {
		t.Fatalf("ListCatalog(tenant-b) failed: %v", err)
	}
	byIDB := make(map[string]CatalogItem, len(itemsB))
	for _, it := range itemsB {
		byIDB[it.ID] = it
	}
	if byIDB["telegram-bot"].Enabled || !byIDB["telegram-bot"].Installed {
		t.Fatalf("expected telegram-bot installed=true enabled=false for tenant-b, got %+v", byIDB["telegram-bot"])
	}
	if byIDB["notion-sync"].Installed || byIDB["notion-sync"].Enabled {
		t.Fatalf("expected notion-sync uninstalled/disabled for tenant-b, got %+v", byIDB["notion-sync"])
	}
	if _, ok := byIDB["crm-connector"]; ok {
		t.Fatalf("did not expect tenant-a dynamic oauth app in tenant-b catalog")
	}

	// Advance clock past remote index expiration: remote-only entries must disappear (fail-closed).
	currentTime = now.Add(3 * time.Hour)
	itemsExpired, err := svc.ListCatalog(ctx, "tenant-a")
	if err != nil {
		t.Fatalf("ListCatalog after expiry failed: %v", err)
	}
	for _, it := range itemsExpired {
		if it.ID == "dlp-milter" {
			t.Fatalf("expired remote index entry dlp-milter should not be returned after expiration")
		}
	}
}

func TestListCatalogPropagatesInstalledMetadata(t *testing.T) {
	store := NewMemoryStore()
	store.SetInstalledPlugin(PluginInstallation{
		PluginID:    "urmail-ai",
		Name:        "AI Mail Assistant",
		Description: "Privacy-first AI assistant",
		Scopes:      []string{"ai:summarize"},
		Version:     "1.0.0",
		Digest:      "sha256:abcd",
	})
	svc, err := New(Options{Store: store})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	items, err := svc.ListCatalog(context.Background(), "0")
	if err != nil {
		t.Fatalf("ListCatalog: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("expected 1 item, got %d", len(items))
	}
	if items[0].Name != "AI Mail Assistant" || items[0].Description != "Privacy-first AI assistant" {
		t.Fatalf("expected metadata from PluginInstallation, got %+v", items[0])
	}
	if len(items[0].Scopes) != 1 || items[0].Scopes[0] != "ai:summarize" {
		t.Fatalf("expected scopes [ai:summarize], got %v", items[0].Scopes)
	}
}

func TestListCatalogExcludesInternalPluginOAuthClients(t *testing.T) {
	store := NewMemoryStore()
	store.SetTenantOAuthApp(OAuthAppAuthorization{
		TenantID:   "1",
		AppID:      "urc_internal_plugin",
		ClientID:   "urc_internal_plugin",
		Name:       "plugin:external-mail",
		Authorized: true,
	})
	store.SetTenantOAuthApp(OAuthAppAuthorization{
		TenantID:   "1",
		AppID:      "crm-sync",
		ClientID:   "urc_external_crm",
		Name:       "CRM Sync",
		Authorized: true,
	})
	svc, err := New(Options{Store: store})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	items, err := svc.ListCatalog(context.Background(), "1")
	if err != nil {
		t.Fatalf("ListCatalog: %v", err)
	}
	if len(items) != 1 || items[0].ID != "crm-sync" {
		t.Fatalf("expected only crm-sync in catalog, got %+v", items)
	}
}
