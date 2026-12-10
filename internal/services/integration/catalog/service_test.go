package catalog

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
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
)

type memStore struct {
	mu      sync.Mutex
	nextID  int64
	sources map[int64]SourceRecord
}

func newMemStore() *memStore {
	return &memStore{
		nextID:  1,
		sources: make(map[int64]SourceRecord),
	}
}

func (m *memStore) AddSource(_ context.Context, src SourceRecord) (SourceRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	src.ID = m.nextID
	m.nextID++
	src.CreatedAt = time.Now().UTC()
	m.sources[src.ID] = src
	return src, nil
}

func (m *memStore) GetSource(_ context.Context, id int64) (SourceRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	src, ok := m.sources[id]
	if !ok {
		return SourceRecord{}, ErrSourceNotFound
	}
	return src, nil
}

func (m *memStore) ListSources(_ context.Context) ([]SourceRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]SourceRecord, 0, len(m.sources))
	for i := int64(1); i < m.nextID; i++ {
		if src, ok := m.sources[i]; ok {
			out = append(out, src)
		}
	}
	return out, nil
}

func (m *memStore) DeleteSource(_ context.Context, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.sources[id]; !ok {
		return ErrSourceNotFound
	}
	delete(m.sources, id)
	return nil
}

func (m *memStore) UpdateSourceSync(_ context.Context, id int64, cachedIndex json.RawMessage, syncedAt *time.Time, lastError string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	src, ok := m.sources[id]
	if !ok {
		return ErrSourceNotFound
	}
	if len(cachedIndex) > 0 {
		src.CachedIndex = cachedIndex
	}
	if syncedAt != nil {
		t := *syncedAt
		src.LastSyncedAt = &t
	}
	src.LastError = lastError
	m.sources[id] = src
	return nil
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestServiceSyncAndAvailableUpdates(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate keypair: %v", err)
	}
	pubB64 := base64.StdEncoding.EncodeToString(pub)

	idx := Index{
		SchemaVersion: 1,
		GeneratedAt:   time.Now().UTC(),
		Publisher:     "urmail-official",
		Plugins: []CatalogItem{
			{
				ID:        "telegram-bot",
				Name:      "Telegram Bot",
				Kind:      KindPlugin,
				Publisher: "urmail-official",
				Releases: []ReleaseEntry{
					{
						ManifestSchema: 5,
						Version:        "1.2.0",
						Digest:         "sha256:1234",
						DownloadURL:    "https://catalog.example.com/telegram-bot-1.2.0.urplug",
						Compatibility: &CatalogCompatibility{
							CoreSDK:       "^3.0.0",
							HostABI:       "^3.0.0",
							HostAPI:       "^1.0.0",
							UrmailVersion: ">=2.0.0",
						},
						Scopes: []string{"mail:read", "mail:send"},
					},
				},
			},
		},
	}
	rawIndex, err := json.Marshal(idx)
	if err != nil {
		t.Fatalf("marshal index: %v", err)
	}
	sigB64, err := SignIndex(rawIndex, priv)
	if err != nil {
		t.Fatalf("SignIndex: %v", err)
	}

	httpClient := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			var body []byte
			status := http.StatusOK
			switch req.URL.String() {
			case "https://catalog.example.com/index.json":
				body = rawIndex
			case "https://catalog.example.com/index.json.sig":
				body = []byte(sigB64)
			default:
				status = http.StatusNotFound
			}
			return &http.Response{
				StatusCode: status,
				Body:       io.NopCloser(bytes.NewReader(body)),
				Header:     make(http.Header),
			}, nil
		}),
	}

	store := newMemStore()
	svc := NewService(store, httpClient)
	svc.clock = func() time.Time { return freshnessNow } // legacy (unsequenced) test indexes are only accepted before the grace deadline

	ctx := context.Background()
	src, err := svc.AddSource(ctx, SourceRecord{
		Name:         "Official",
		IndexURL:     "https://catalog.example.com/index.json",
		Publisher:    "urmail-official",
		PublicKeyB64: pubB64,
		Enabled:      true,
	})
	if err != nil {
		t.Fatalf("AddSource: %v", err)
	}

	synced, err := svc.SyncSource(ctx, src.ID)
	if err != nil {
		t.Fatalf("SyncSource: %v", err)
	}
	if len(synced.Plugins) != 1 || synced.Plugins[0].ID != "telegram-bot" {
		t.Fatalf("unexpected synced index: %+v", synced)
	}

	// Verify stored record has cached index and cleared last_error.
	stored, err := store.GetSource(ctx, src.ID)
	if err != nil {
		t.Fatalf("GetSource: %v", err)
	}
	if stored.LastSyncedAt == nil || stored.LastError != "" || len(stored.CachedIndex) == 0 {
		t.Fatalf("unexpected stored source after sync: %+v", stored)
	}

	// Also place a newer bundled plugin in a local temp dir to test merging.
	bundledDir := t.TempDir()
	_, pkgPriv, err := plugin.GeneratePublisherKeypair()
	if err != nil {
		t.Fatalf("GeneratePublisherKeypair: %v", err)
	}
	pkgBytes, pkgDigest, _, err := plugin.PackArchive(plugin.PackageArchive{
		Manifest: plugin.Manifest{
			SchemaVersion: contracts.AppPlatformManifestVersion,
			Kind:          "plugin",
			ID:            "urmail-ai",
			Name:          "urMail AI",
			Version:       "2.0.0",
			Publisher:     plugin.OfficialPublisher,
			Compatibility: &plugin.CompatibilityManifest{CoreSDK: "^3.0.0",
				HostABI:       "^3.0.0",
				HostAPI:       "^1.0.0",
				UrmailVersion: ">=2.0.0",
			},
			Scopes:       []string{"mail:read"},
			ConfigSchema: json.RawMessage(`{"type":"object"}`),
		},
		WasmBytes: []byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00},
	}, pkgPriv)
	if err != nil {
		t.Fatalf("PackArchive: %v", err)
	}
	localPkgPath := filepath.Join(bundledDir, "urmail-ai.urplug")
	if err := os.WriteFile(localPkgPath, pkgBytes, 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	core := contracts.CurrentCoreContracts("2.1.0")
	installed := []InstalledSummary{
		{
			ID:      "telegram-bot",
			Kind:    KindPlugin,
			Version: "1.0.0",
			Permissions: &contracts.PermissionSnapshot{
				Scopes: []string{"mail:read"},
			},
		},
		{
			ID:      "urmail-ai",
			Kind:    KindPlugin,
			Version: "1.0.0",
		},
	}

	updates, err := svc.AvailableUpdates(ctx, installed, core, bundledDir)
	if err != nil {
		t.Fatalf("AvailableUpdates: %v", err)
	}
	if len(updates) != 2 {
		t.Fatalf("expected 2 updates, got %d: %+v", len(updates), updates)
	}

	if updates[0].ID != "telegram-bot" || updates[0].SourceName != "Official" || updates[0].Release.Version != "1.2.0" {
		t.Fatalf("unexpected first update: %+v", updates[0])
	}
	if updates[0].PermissionDiff == nil || len(updates[0].PermissionDiff.AddedScopes) != 1 || updates[0].PermissionDiff.AddedScopes[0] != "mail:send" {
		t.Fatalf("unexpected permission diff: %+v", updates[0].PermissionDiff)
	}

	if updates[1].ID != "urmail-ai" || updates[1].SourceName != "bundled" || updates[1].Release.Digest != pkgDigest {
		t.Fatalf("unexpected second update: %+v", updates[1])
	}
}

func TestServiceSyncBadSignatureRecordsError(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate keypair: %v", err)
	}
	pubB64 := base64.StdEncoding.EncodeToString(pub)

	httpClient := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			body := []byte(`{"schema_version":1}`)
			if req.URL.String() == "https://catalog.example.com/index.json.sig" {
				body = []byte("invalid-signature")
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(bytes.NewReader(body)),
				Header:     make(http.Header),
			}, nil
		}),
	}

	store := newMemStore()
	svc := NewService(store, httpClient)
	svc.clock = func() time.Time { return freshnessNow } // legacy (unsequenced) test indexes are only accepted before the grace deadline
	ctx := context.Background()

	src, err := svc.AddSource(ctx, SourceRecord{
		Name:         "BadSig",
		IndexURL:     "https://catalog.example.com/index.json",
		Publisher:    "urmail-official",
		PublicKeyB64: pubB64,
		Enabled:      true,
	})
	if err != nil {
		t.Fatalf("AddSource: %v", err)
	}

	if _, err := svc.SyncSource(ctx, src.ID); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature, got %v", err)
	}

	stored, err := store.GetSource(ctx, src.ID)
	if err != nil {
		t.Fatalf("GetSource: %v", err)
	}
	if stored.LastError == "" {
		t.Fatal("expected LastError to be recorded on sync failure")
	}
}

func TestServiceDownloadRelease(t *testing.T) {
	payload := []byte("fake-archive-bytes")
	sum := sha256.Sum256(payload)
	rawDigest := "sha256:" + hex.EncodeToString(sum[:])

	httpClient := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(bytes.NewReader(payload)),
				Header:     make(http.Header),
			}, nil
		}),
	}
	svc := NewService(newMemStore(), httpClient)
	ctx := context.Background()

	got, err := svc.DownloadRelease(ctx, ReleaseEntry{
		Version:     "1.0.0",
		DownloadURL: "https://catalog.example.com/pkg.urplug",
		Digest:      rawDigest,
	})
	if err != nil {
		t.Fatalf("DownloadRelease remote: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("payload mismatch")
	}

	// Digest mismatch must fail.
	if _, err := svc.DownloadRelease(ctx, ReleaseEntry{
		Version:     "1.0.0",
		DownloadURL: "https://catalog.example.com/pkg.urplug",
		Digest:      "sha256:deadbeef",
	}); !errors.Is(err, ErrDigestMismatch) {
		t.Fatalf("expected ErrDigestMismatch, got %v", err)
	}

	// LocalPath with canonical archive digest must succeed.
	_, priv, err := plugin.GeneratePublisherKeypair()
	if err != nil {
		t.Fatalf("GeneratePublisherKeypair: %v", err)
	}
	pkgBytes, canonicalDigest, _, err := plugin.PackArchive(plugin.PackageArchive{
		Manifest: plugin.Manifest{
			SchemaVersion: plugin.SupportedSchemaVersion,
			ID:            "local-test",
			Version:       "1.0.0",
			Compatibility: &plugin.CompatibilityManifest{CoreSDK: "^2.0.0",
				HostABI: "^2.0.0",
				HostAPI: "^1.0.0",
			},
			Scopes:       []string{},
			Events:       []string{},
			ConfigSchema: json.RawMessage(`{"type":"object"}`),
		},
		WasmBytes: []byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00},
	}, priv)
	if err != nil {
		t.Fatalf("PackArchive: %v", err)
	}
	localPath := filepath.Join(t.TempDir(), "local-test.urplug")
	if err := os.WriteFile(localPath, pkgBytes, 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	gotLocal, err := svc.DownloadRelease(ctx, ReleaseEntry{
		Version:   "1.0.0",
		LocalPath: localPath,
		Digest:    canonicalDigest,
	})
	if err != nil {
		t.Fatalf("DownloadRelease local: %v", err)
	}
	if !bytes.Equal(gotLocal, pkgBytes) {
		t.Fatalf("local payload mismatch")
	}
}

func TestReleaseEntryLocalPathIgnoredInUnmarshal(t *testing.T) {
	raw := `{"version":"1.0.0","digest":"sha256:abc","download_url":"https://example.com/a.urplug","local_path":"/etc/passwd"}`
	var rel ReleaseEntry
	if err := json.Unmarshal([]byte(raw), &rel); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if rel.LocalPath != "" {
		t.Fatalf("expected LocalPath to be ignored during json.Unmarshal, got %q", rel.LocalPath)
	}
}

func TestAddSourceEnforcesHTTPSUnlessDevMode(t *testing.T) {
	pubB64, _, err := plugin.GeneratePublisherKeypair()
	if err != nil {
		t.Fatalf("GeneratePublisherKeypair: %v", err)
	}
	svc := NewService(newMemStore(), nil)
	ctx := context.Background()

	t.Setenv("URMAIL_EXTENSION_DEV_MODE", "")
	if _, err := svc.AddSource(ctx, SourceRecord{
		Name:         "insecure",
		IndexURL:     "http://catalog.example.com/index.json",
		Publisher:    "acme",
		PublicKeyB64: pubB64,
	}); !errors.Is(err, ErrInvalidSource) {
		t.Fatalf("expected ErrInvalidSource for http:// outside dev mode, got %v", err)
	}

	if _, err := svc.AddSource(ctx, SourceRecord{
		Name:         "secure",
		IndexURL:     "https://catalog.example.com/index.json",
		Publisher:    "acme",
		PublicKeyB64: pubB64,
	}); err != nil {
		t.Fatalf("AddSource https:// failed: %v", err)
	}

	t.Setenv("URMAIL_EXTENSION_DEV_MODE", "1")
	if _, err := svc.AddSource(ctx, SourceRecord{
		Name:         "dev-http",
		IndexURL:     "http://127.0.0.1:8080/index.json",
		Publisher:    "acme",
		PublicKeyB64: pubB64,
	}); err != nil {
		t.Fatalf("AddSource http:// in dev mode failed: %v", err)
	}
}

type stubRevocationChecker struct {
	revoked map[string]bool
}

func (s *stubRevocationChecker) IsPublisherRevoked(_ context.Context, publisher string) (bool, error) {
	return s.revoked[publisher], nil
}

func TestSyncSourceRejectsRevokedPublisher(t *testing.T) {
	pubB64, _, err := plugin.GeneratePublisherKeypair()
	if err != nil {
		t.Fatalf("GeneratePublisherKeypair: %v", err)
	}
	svc := NewService(newMemStore(), nil)
	svc.SetPublisherRevocationChecker(&stubRevocationChecker{
		revoked: map[string]bool{"revoked-pub": true},
	})
	ctx := context.Background()
	src, err := svc.AddSource(ctx, SourceRecord{
		Name:         "revoked-src",
		IndexURL:     "https://catalog.example.com/index.json",
		Publisher:    "revoked-pub",
		PublicKeyB64: pubB64,
	})
	if err != nil {
		t.Fatalf("AddSource: %v", err)
	}
	if _, err := svc.SyncSource(ctx, src.ID); !errors.Is(err, ErrPublisherRevoked) {
		t.Fatalf("expected ErrPublisherRevoked, got %v", err)
	}
}

func TestDownloadReleaseThemeDigestAndBundledDir(t *testing.T) {
	_, priv, err := theme.GeneratePublisherKeypair()
	if err != nil {
		t.Fatalf("GeneratePublisherKeypair: %v", err)
	}
	themeBytes, themeDigest, _, err := theme.PackThemeArchive(theme.ThemeArchive{
		Manifest: theme.ThemeManifest{
			SchemaVersion: theme.SupportedSchemaVersion,
			Kind:          "theme",
			ID:            "bundled-skin",
			Name:          "Bundled Skin",
			Version:       "1.0.0",
			Publisher:     "acme-themes",
			Compatibility: &theme.ThemeCompatibilityManifest{
				WebmailAPI: "^1.0.0",
			},
		},
		DistFiles: map[string][]byte{
			"theme.css": []byte(`:root[data-urmail-skin="active"] { --bg: #fff; }`),
		},
	}, priv)
	if err != nil {
		t.Fatalf("PackThemeArchive: %v", err)
	}

	dir := t.TempDir()
	themePath := filepath.Join(dir, "bundled-skin.urtheme")
	if err := os.WriteFile(themePath, themeBytes, 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	idx, err := ScanLocalBundledDir(dir)
	if err != nil {
		t.Fatalf("ScanLocalBundledDir: %v", err)
	}
	if len(idx.Themes) != 1 || idx.Themes[0].ID != "bundled-skin" || len(idx.Themes[0].Releases) != 1 {
		t.Fatalf("unexpected bundled themes: %+v", idx.Themes)
	}

	svc := NewService(newMemStore(), nil)
	got, err := svc.DownloadRelease(context.Background(), idx.Themes[0].Releases[0])
	if err != nil {
		t.Fatalf("DownloadRelease bundled theme: %v", err)
	}
	if !bytes.Equal(got, themeBytes) || idx.Themes[0].Releases[0].Digest != themeDigest {
		t.Fatalf("bundled theme digest/bytes mismatch")
	}
}

func TestService_NewServiceCheckRedirect(t *testing.T) {
	t.Setenv("URMAIL_EXTENSION_DEV_MODE", "")
	svc := NewService(newMemStore(), nil)
	if svc.httpClient == nil || svc.httpClient.CheckRedirect == nil {
		t.Fatalf("expected default httpClient with CheckRedirect")
	}

	// 1. Valid HTTPS redirect to a public IP is allowed without network DNS.
	okReq, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://93.184.216.34/some/asset", nil)
	if err := svc.httpClient.CheckRedirect(okReq, make([]*http.Request, 1)); err != nil {
		t.Fatalf("expected valid HTTPS redirect allowed, got %v", err)
	}

	// 2. Too many redirects (>= 5) is rejected.
	if err := svc.httpClient.CheckRedirect(okReq, make([]*http.Request, 5)); err == nil {
		t.Fatalf("expected error after 5 redirects")
	}

	// 3. Redirect to loopback / metadata IP / plain HTTP is blocked by SSRF guard.
	for _, blocked := range []string{
		"http://example.com/file.urplug",
		"https://127.0.0.1/file.urplug",
		"https://169.254.169.254/latest/meta-data/",
	} {
		badReq, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, blocked, nil)
		if err := svc.httpClient.CheckRedirect(badReq, make([]*http.Request, 1)); err == nil {
			t.Fatalf("expected SSRF-blocked redirect target %q to be rejected", blocked)
		}
	}
}

func TestIndexDecodeSupportsTextdomainAndLocalizedMeta(t *testing.T) {
	raw := []byte(`{
		"schema_version": 1,
		"generated_at": "2026-12-09T15:00:00Z",
		"publisher": "urmail-official",
		"plugins": [
			{
				"id": "external-mail",
				"name": "External Mail",
				"kind": "plugin",
				"publisher": "urmail-official",
				"i18n": {
					"textdomain": "plugin:external-mail",
					"locales_dir": "i18n"
				},
				"releases": [
					{
						"version": "3.0.0",
						"digest": "sha256:abc",
						"published_at": "2026-12-09T15:00:00Z",
						"compatibility": {
							"host_abi": "^2.0.0",
							"host_api": "^1.0.0",
							"core_sdk": "^2.0.0"
						}
					}
				]
			},
			{
				"id": "legacy-plugin",
				"name": "Legacy",
				"kind": "plugin",
				"publisher": "urmail-official",
				"i18n": {
					"zh-CN": {"name": "旧插件", "description": "描述"}
				}
			}
		],
		"themes": [
			{
				"id": "frost",
				"name": "Frost",
				"kind": "theme",
				"publisher": "urmail-official",
				"i18n": {
					"textdomain": "theme:frost",
					"locales_dir": "i18n"
				},
				"releases": [
					{
						"version": "3.0.0",
						"digest": "sha256:def",
						"published_at": "2026-12-09T15:00:00Z",
						"compatibility": {
							"core_sdk": "^2.0.0",
							"urmail_version": "*"
						}
					}
				]
			}
		]
	}`)

	var idx Index
	if err := json.Unmarshal(raw, &idx); err != nil {
		t.Fatalf("unmarshal catalog index: %v", err)
	}
	if len(idx.Plugins) != 2 || len(idx.Themes) != 1 {
		t.Fatalf("unexpected counts: plugins=%d themes=%d", len(idx.Plugins), len(idx.Themes))
	}
	if idx.Plugins[0].I18nConfig == nil || idx.Plugins[0].I18nConfig.Textdomain != "plugin:external-mail" || idx.Plugins[0].I18nConfig.LocalesDir != "i18n" {
		t.Fatalf("unexpected v4 plugin i18n config: %+v", idx.Plugins[0].I18nConfig)
	}
	if idx.Plugins[1].I18n["zh-CN"].Name != "旧插件" {
		t.Fatalf("unexpected legacy localized meta: %+v", idx.Plugins[1].I18n)
	}
	if idx.Themes[0].I18nConfig == nil || idx.Themes[0].I18nConfig.Textdomain != "theme:frost" {
		t.Fatalf("unexpected v2 theme i18n config: %+v", idx.Themes[0].I18nConfig)
	}
	if idx.Plugins[0].Releases[0].Compatibility == nil || idx.Plugins[0].Releases[0].Compatibility.CoreSDK != "^2.0.0" {
		t.Fatalf("expected core_sdk preserved on release compatibility: %+v", idx.Plugins[0].Releases[0].Compatibility)
	}
}
