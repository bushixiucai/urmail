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
	"strings"
	"sync"
	"testing"
	"time"

	"go.uber.org/zap/zaptest"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
)

var _ plugin.V2Store = (*schedulerPluginStore)(nil)

type schedulerPluginStore struct {
	mu         sync.Mutex
	plugins    map[string]plugin.PluginRecord
	packages   map[string]map[string]plugin.PackageRecord
	publishers map[string]plugin.TrustedPublisherRecord
}

func newSchedulerPluginStore() *schedulerPluginStore {
	return &schedulerPluginStore{
		plugins:    make(map[string]plugin.PluginRecord),
		packages:   make(map[string]map[string]plugin.PackageRecord),
		publishers: make(map[string]plugin.TrustedPublisherRecord),
	}
}

func (s *schedulerPluginStore) UpsertPlugin(_ context.Context, rec plugin.PluginRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.plugins[rec.ID] = rec
	return nil
}

func (s *schedulerPluginStore) GetPlugin(_ context.Context, pluginID string) (plugin.PluginRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.plugins[pluginID]
	if !ok {
		return plugin.PluginRecord{}, plugin.ErrPluginNotFound
	}
	return rec, nil
}

func (s *schedulerPluginStore) ListPlugins(_ context.Context) ([]plugin.PluginRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]plugin.PluginRecord, 0, len(s.plugins))
	for _, rec := range s.plugins {
		out = append(out, rec)
	}
	return out, nil
}

func (s *schedulerPluginStore) ApprovePlugin(_ context.Context, pluginID string, approved, enabled bool) (plugin.PluginRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.plugins[pluginID]
	if !ok {
		return plugin.PluginRecord{}, plugin.ErrPluginNotFound
	}
	rec.ApprovedByOperator = approved
	rec.Enabled = enabled
	s.plugins[pluginID] = rec
	return rec, nil
}

func (s *schedulerPluginStore) DeletePlugin(_ context.Context, pluginID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.plugins, pluginID)
	return nil
}

func (s *schedulerPluginStore) SavePackage(_ context.Context, pkg plugin.PackageRecord) (plugin.PackageRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.packages[pkg.PluginID] == nil {
		s.packages[pkg.PluginID] = make(map[string]plugin.PackageRecord)
	}
	s.packages[pkg.PluginID][pkg.Version] = pkg

	rec, exists := s.plugins[pkg.PluginID]
	if !exists {
		rec = plugin.PluginRecord{
			ID:         pkg.PluginID,
			AutoUpdate: pkg.Publisher == plugin.OfficialPublisher,
			Status:     "stopped",
		}
	}
	rec.Version = pkg.Version
	rec.ActiveVersion = pkg.Version
	rec.ImageDigest = pkg.Digest
	rec.Publisher = pkg.Publisher
	rec.Manifest = pkg.Manifest
	rec.InstallSource = pkg.InstallSource
	if rec.InstallSource == "" {
		rec.InstallSource = "unknown"
	}
	s.plugins[pkg.PluginID] = rec
	return pkg, nil
}

func (s *schedulerPluginStore) ListPackages(_ context.Context, pluginID string) ([]plugin.PackageRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]plugin.PackageRecord, 0, len(s.packages[pluginID]))
	for _, p := range s.packages[pluginID] {
		out = append(out, p)
	}
	return out, nil
}

func (s *schedulerPluginStore) GetPackage(_ context.Context, pluginID, version string) (plugin.PackageRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.packages[pluginID][version]
	if !ok {
		return plugin.PackageRecord{}, plugin.ErrPackageNotFound
	}
	return p, nil
}

func (s *schedulerPluginStore) GetPluginV2(ctx context.Context, pluginID string) (plugin.PluginRecord, error) {
	return s.GetPlugin(ctx, pluginID)
}

func (s *schedulerPluginStore) RollbackPlugin(_ context.Context, _ string, _ string) (plugin.PluginRecord, error) {
	return plugin.PluginRecord{}, errors.New("not implemented")
}

func (s *schedulerPluginStore) SetPluginEnabledV2(_ context.Context, _ string, _ bool, _, _ []string, _ string) (plugin.PluginRecord, error) {
	return plugin.PluginRecord{}, errors.New("not implemented")
}

func (s *schedulerPluginStore) GetConfigEncryptedV2(_ context.Context, _ string) (string, error) {
	return "", nil
}

func (s *schedulerPluginStore) SetConfigEncryptedV2(_ context.Context, _, _ string) error {
	return nil
}

func (s *schedulerPluginStore) UpsertTrustedPublisher(_ context.Context, rec plugin.TrustedPublisherRecord) (plugin.TrustedPublisherRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.publishers[rec.Publisher] = rec
	return rec, nil
}

func (s *schedulerPluginStore) GetTrustedPublisher(_ context.Context, publisher string) (plugin.TrustedPublisherRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tp, ok := s.publishers[publisher]
	if !ok {
		return plugin.TrustedPublisherRecord{}, plugin.ErrUntrustedPublisher
	}
	return tp, nil
}

func (s *schedulerPluginStore) ListTrustedPublishers(_ context.Context) ([]plugin.TrustedPublisherRecord, error) {
	return nil, nil
}
func (s *schedulerPluginStore) DeleteTrustedPublisher(_ context.Context, _ string) error { return nil }
func (s *schedulerPluginStore) UpsertAccountLink(_ context.Context, r plugin.AccountLinkRecord) (plugin.AccountLinkRecord, error) {
	return r, nil
}
func (s *schedulerPluginStore) GetAccountLink(_ context.Context, _, _ int64) (plugin.AccountLinkRecord, error) {
	return plugin.AccountLinkRecord{}, nil
}
func (s *schedulerPluginStore) ListAccountLinks(_ context.Context, _ int64, _ plugin.AccountLinkFilter) ([]plugin.AccountLinkRecord, error) {
	return nil, nil
}
func (s *schedulerPluginStore) UpdateAccountLink(_ context.Context, _, _ int64, _ json.RawMessage, _ *bool) (plugin.AccountLinkRecord, error) {
	return plugin.AccountLinkRecord{}, nil
}
func (s *schedulerPluginStore) RevokeAccountLink(_ context.Context, _, _ int64) error { return nil }
func (s *schedulerPluginStore) CreateBindToken(_ context.Context, r plugin.BindTokenRecord) (plugin.BindTokenRecord, error) {
	return r, nil
}
func (s *schedulerPluginStore) GetBindToken(_ context.Context, _ int64, _ string) (plugin.BindTokenRecord, error) {
	return plugin.BindTokenRecord{}, nil
}
func (s *schedulerPluginStore) ConsumeBindToken(_ context.Context, _ int64, _, _ string, _ *int64, _ json.RawMessage) (plugin.AccountLinkRecord, error) {
	return plugin.AccountLinkRecord{}, nil
}
func (s *schedulerPluginStore) CancelBindToken(_ context.Context, _ int64, _ string) error {
	return nil
}
func (s *schedulerPluginStore) KVGet(_ context.Context, _, _ string) (plugin.KVRecord, error) {
	return plugin.KVRecord{}, nil
}
func (s *schedulerPluginStore) KVPut(_ context.Context, _, _ string, _ []byte, _ *time.Time) error {
	return nil
}
func (s *schedulerPluginStore) KVDelete(_ context.Context, _, _ string) error { return nil }
func (s *schedulerPluginStore) KVList(_ context.Context, _, _ string, _ int) ([]plugin.KVRecord, error) {
	return nil, nil
}
func (s *schedulerPluginStore) CreateApprovalChallenge(_ context.Context, r plugin.ApprovalChallengeRecord) (plugin.ApprovalChallengeRecord, error) {
	return r, nil
}
func (s *schedulerPluginStore) GetApprovalChallenge(_ context.Context, _ int64, _ string) (plugin.ApprovalChallengeRecord, error) {
	return plugin.ApprovalChallengeRecord{}, nil
}
func (s *schedulerPluginStore) RespondApprovalChallenge(_ context.Context, _, _, _, _, _ string) (plugin.ApprovalChallengeRecord, error) {
	return plugin.ApprovalChallengeRecord{}, nil
}
func (s *schedulerPluginStore) ListPendingApprovalChallenges(_ context.Context, _ int64, _ string, _ int) ([]plugin.ApprovalChallengeRecord, error) {
	return nil, nil
}
func (s *schedulerPluginStore) DeleteAccountLinksByPlugin(_ context.Context, _ string) error {
	return nil
}

type schedulerThemeStore struct {
	mu         sync.Mutex
	themes     map[string]theme.ThemeRecord
	packages   map[string]map[string]theme.ThemePackageRecord
	publishers map[string]theme.TrustedPublisherRecord
}

func newSchedulerThemeStore() *schedulerThemeStore {
	return &schedulerThemeStore{
		themes:     make(map[string]theme.ThemeRecord),
		packages:   make(map[string]map[string]theme.ThemePackageRecord),
		publishers: make(map[string]theme.TrustedPublisherRecord),
	}
}

func (s *schedulerThemeStore) EnsureBuiltinTheme(_ context.Context, rec theme.ThemeRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec.IsBuiltin = true
	rec.InstallSource = "builtin"
	s.themes[rec.ID] = rec
	return nil
}

func (s *schedulerThemeStore) SaveThemePackage(_ context.Context, pkg theme.ThemePackageRecord, checkedCoreVersion string) (theme.ThemePackageRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.packages[pkg.ThemeID] == nil {
		s.packages[pkg.ThemeID] = make(map[string]theme.ThemePackageRecord)
	}
	s.packages[pkg.ThemeID][pkg.Version] = pkg

	rec, exists := s.themes[pkg.ThemeID]
	if !exists {
		rec = theme.ThemeRecord{
			ID:         pkg.ThemeID,
			AutoUpdate: pkg.Publisher == theme.OfficialPublisher,
			Status:     theme.StatusStopped,
		}
	}
	rec.ActiveVersion = pkg.Version
	rec.Publisher = pkg.Publisher
	rec.Manifest = pkg.Manifest
	rec.CheckedCoreVersion = checkedCoreVersion
	rec.InstallSource = pkg.InstallSource
	if rec.InstallSource == "" {
		rec.InstallSource = "unknown"
	}
	s.themes[pkg.ThemeID] = rec
	return pkg, nil
}

func (s *schedulerThemeStore) GetThemePackage(_ context.Context, themeID, version string) (theme.ThemePackageRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.packages[themeID][version]
	if !ok {
		return theme.ThemePackageRecord{}, theme.ErrPackageNotFound
	}
	return p, nil
}

func (s *schedulerThemeStore) ListThemePackages(_ context.Context, themeID string) ([]theme.ThemePackageRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]theme.ThemePackageRecord, 0, len(s.packages[themeID]))
	for _, p := range s.packages[themeID] {
		out = append(out, p)
	}
	return out, nil
}

func (s *schedulerThemeStore) GetTheme(_ context.Context, themeID string) (theme.ThemeRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.themes[themeID]
	if !ok {
		return theme.ThemeRecord{}, theme.ErrThemeNotFound
	}
	return rec, nil
}

func (s *schedulerThemeStore) ListThemes(_ context.Context) ([]theme.ThemeRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]theme.ThemeRecord, 0, len(s.themes))
	for _, rec := range s.themes {
		out = append(out, rec)
	}
	return out, nil
}

func (s *schedulerThemeStore) DeleteTheme(_ context.Context, themeID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.themes, themeID)
	return nil
}

func (s *schedulerThemeStore) SetThemeCompatState(_ context.Context, themeID, status string, incompatibleReason *contracts.CompatibilityReport, checkedCoreVersion string, wasActiveBeforeIncompat bool) (theme.ThemeRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.themes[themeID]
	if !ok {
		return theme.ThemeRecord{}, theme.ErrThemeNotFound
	}
	rec.Status = status
	rec.IncompatibleReason = incompatibleReason
	rec.CheckedCoreVersion = checkedCoreVersion
	rec.WasActiveBeforeIncompat = wasActiveBeforeIncompat
	s.themes[themeID] = rec
	return rec, nil
}

func (s *schedulerThemeStore) SetThemeAutoUpdate(_ context.Context, themeID string, autoUpdate bool) (theme.ThemeRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.themes[themeID]
	if !ok {
		return theme.ThemeRecord{}, theme.ErrThemeNotFound
	}
	rec.AutoUpdate = autoUpdate
	s.themes[themeID] = rec
	return rec, nil
}

func (s *schedulerThemeStore) AssignTheme(_ context.Context, _ string, _ *int64, _ string) error {
	return nil
}
func (s *schedulerThemeStore) GetThemeAssignment(_ context.Context, _ string, _ *int64) (theme.ThemeAssignmentRecord, error) {
	return theme.ThemeAssignmentRecord{}, nil
}
func (s *schedulerThemeStore) ListThemeAssignments(_ context.Context) ([]theme.ThemeAssignmentRecord, error) {
	return nil, nil
}
func (s *schedulerThemeStore) GetTrustedPublisher(_ context.Context, publisher string) (theme.TrustedPublisherRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tp, ok := s.publishers[publisher]
	if !ok {
		return theme.TrustedPublisherRecord{}, theme.ErrUntrustedPublisher
	}
	return tp, nil
}

type recordedAudit struct {
	action string
	target string
	detail string
}

type schedulerClientBinder struct{}

func (schedulerClientBinder) BindClient(_ context.Context, _ int64, pluginID string, _ []string) (string, string, error) {
	return "client-" + pluginID, "secret", nil
}

type memAuditor struct {
	mu      sync.Mutex
	entries []recordedAudit
}

func (a *memAuditor) LogPluginAction(_ context.Context, _, _ int64, action, pluginID, _, _, detail string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.entries = append(a.entries, recordedAudit{action: action, target: pluginID, detail: detail})
}

func buildSignedPluginZip(t *testing.T, priv ed25519.PrivateKey, id, version, publisher string, scopes []string) ([]byte, string) {
	t.Helper()
	m := plugin.Manifest{
		SchemaVersion: plugin.SupportedSchemaVersion,
		ID:            id,
		Name:          id,
		Version:       version,
		Publisher:     publisher,
		Scopes:        scopes,
		ConfigSchema:  json.RawMessage(`{"type":"object"}`),
		Compatibility: &plugin.CompatibilityManifest{CoreSDK: "^2.0.0",
			HostABI:       ">=1.0.0",
			HostAPI:       ">=1.0.0",
			UrmailVersion: ">=1.0.0",
		},
	}
	manifestRaw, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal plugin manifest: %v", err)
	}
	archiveBytes, _, _, err := plugin.PackArchive(plugin.PackageArchive{
		ManifestRaw: manifestRaw,
		WasmBytes:   []byte("\x00asm\x01\x00\x00\x00"),
	}, priv)
	if err != nil {
		t.Fatalf("pack plugin archive: %v", err)
	}
	sum := sha256.Sum256(archiveBytes)
	return archiveBytes, "sha256:" + hex.EncodeToString(sum[:])
}

func buildSignedThemeZip(t *testing.T, priv ed25519.PrivateKey, id, version, publisher string) ([]byte, string) {
	t.Helper()
	m := theme.ThemeManifest{
		SchemaVersion: theme.SupportedSchemaVersion,
		Kind:          "theme",
		ID:            id,
		Name:          id,
		Version:       version,
		Publisher:     publisher,
		Compatibility: &theme.ThemeCompatibilityManifest{
			WebmailAPI:    ">=1.0.0",
			ThemeSDK:      ">=1.0.0",
			UrmailVersion: ">=1.0.0",
		},
	}
	manifestRaw, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal theme manifest: %v", err)
	}
	archiveBytes, _, _, err := theme.PackThemeArchive(theme.ThemeArchive{
		ManifestRaw: manifestRaw,
		TokensJSON:  []byte(`{"light":{"--um-ground":"#111111"},"dark":{}}`),
	}, priv)
	if err != nil {
		t.Fatalf("pack theme archive: %v", err)
	}
	sum := sha256.Sum256(archiveBytes)
	return archiveBytes, "sha256:" + hex.EncodeToString(sum[:])
}

func TestNewSchedulerDefaultsAndEnvOverride(t *testing.T) {
	s1 := NewScheduler(SchedulerConfig{})
	if s1.InitialDelay != DefaultInitialDelay {
		t.Fatalf("InitialDelay = %v, want %v", s1.InitialDelay, DefaultInitialDelay)
	}
	if s1.Interval != DefaultSyncInterval {
		t.Fatalf("Interval = %v, want %v", s1.Interval, DefaultSyncInterval)
	}

	t.Setenv(EnvCatalogSyncInterval, "15m")
	s2 := NewScheduler(SchedulerConfig{})
	if s2.Interval != 15*time.Minute {
		t.Fatalf("Interval with env override = %v, want 15m", s2.Interval)
	}
}

func TestSchedulerSyncAndAutoUpdate(t *testing.T) {
	t.Setenv("URMAIL_EXTENSION_DEV_MODE", "1")
	ctx := context.Background()

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate keypair: %v", err)
	}
	pubB64 := base64.StdEncoding.EncodeToString(pub)
	publisher := "acme-publisher"

	// Build packages:
	// 1. safe-plugin: 1.0.0 -> 1.1.0 (same scopes, same major -> SHOULD auto-update)
	safeArchive, safeDigest := buildSignedPluginZip(t, priv, "safe-plugin", "1.1.0", publisher, []string{"mail:read"})
	// 2. perm-plugin: 1.0.0 -> 1.1.0 (adds mail:write -> MUST NOT auto-update)
	permArchive, permDigest := buildSignedPluginZip(t, priv, "perm-plugin", "1.1.0", publisher, []string{"mail:read", "mail:write"})
	// 3. major-plugin: 1.0.0 -> 2.0.0 (major bump -> MUST NOT auto-update)
	majorArchive, majorDigest := buildSignedPluginZip(t, priv, "major-plugin", "2.0.0", publisher, []string{"mail:read"})
	// 4. manual-plugin: 1.0.0 -> 1.1.0 (AutoUpdate=false -> MUST NOT auto-update)
	manualArchive, manualDigest := buildSignedPluginZip(t, priv, "manual-plugin", "1.1.0", publisher, []string{"mail:read"})
	// 5. safe-theme: 1.0.0 -> 1.0.1 (same major -> SHOULD auto-update)
	themeArchive, themeDigest := buildSignedThemeZip(t, priv, "safe-theme", "1.0.1", publisher)
	// 6. major-theme: 1.0.0 -> 2.0.0 (major bump -> MUST NOT auto-update)
	majorThemeArchive, majorThemeDigest := buildSignedThemeZip(t, priv, "major-theme", "2.0.0", publisher)

	idx := Index{
		SchemaVersion: 1,
		GeneratedAt:   time.Now().UTC(),
		Publisher:     publisher,
		Plugins: []CatalogItem{
			{
				ID: "safe-plugin", Name: "Safe Plugin", Kind: KindPlugin, Publisher: publisher,
				Releases: []ReleaseEntry{{
					Version: "1.1.0", Digest: safeDigest, DownloadURL: "http://catalog.local/safe-1.1.0.urplug",
					Scopes:        []string{"mail:read"},
					Compatibility: &CatalogCompatibility{CoreSDK: "^2.0.0", HostABI: ">=1.0.0", HostAPI: ">=1.0.0", UrmailVersion: ">=1.0.0"},
				}},
			},
			{
				ID: "perm-plugin", Name: "Perm Plugin", Kind: KindPlugin, Publisher: publisher,
				Releases: []ReleaseEntry{{
					Version: "1.1.0", Digest: permDigest, DownloadURL: "http://catalog.local/perm-1.1.0.urplug",
					Scopes:        []string{"mail:read", "mail:write"},
					Compatibility: &CatalogCompatibility{CoreSDK: "^2.0.0", HostABI: ">=1.0.0", HostAPI: ">=1.0.0", UrmailVersion: ">=1.0.0"},
				}},
			},
			{
				ID: "major-plugin", Name: "Major Plugin", Kind: KindPlugin, Publisher: publisher,
				Releases: []ReleaseEntry{{
					Version: "2.0.0", Digest: majorDigest, DownloadURL: "http://catalog.local/major-2.0.0.urplug",
					Scopes:        []string{"mail:read"},
					Compatibility: &CatalogCompatibility{CoreSDK: "^2.0.0", HostABI: ">=1.0.0", HostAPI: ">=1.0.0", UrmailVersion: ">=1.0.0"},
				}},
			},
			{
				ID: "manual-plugin", Name: "Manual Plugin", Kind: KindPlugin, Publisher: publisher,
				Releases: []ReleaseEntry{{
					Version: "1.1.0", Digest: manualDigest, DownloadURL: "http://catalog.local/manual-1.1.0.urplug",
					Scopes:        []string{"mail:read"},
					Compatibility: &CatalogCompatibility{CoreSDK: "^2.0.0", HostABI: ">=1.0.0", HostAPI: ">=1.0.0", UrmailVersion: ">=1.0.0"},
				}},
			},
		},
		Themes: []CatalogItem{
			{
				ID: "safe-theme", Name: "Safe Theme", Kind: KindTheme, Publisher: publisher,
				Releases: []ReleaseEntry{{
					Version: "1.0.1", Digest: themeDigest, DownloadURL: "http://catalog.local/safe-theme-1.0.1.urtheme",
					Compatibility: &CatalogCompatibility{WebmailAPI: ">=1.0.0", ThemeSDK: ">=1.0.0", UrmailVersion: ">=1.0.0"},
				}},
			},
			{
				ID: "major-theme", Name: "Major Theme", Kind: KindTheme, Publisher: publisher,
				Releases: []ReleaseEntry{{
					Version: "2.0.0", Digest: majorThemeDigest, DownloadURL: "http://catalog.local/major-theme-2.0.0.urtheme",
					Compatibility: &CatalogCompatibility{WebmailAPI: ">=1.0.0", ThemeSDK: ">=1.0.0", UrmailVersion: ">=1.0.0"},
				}},
			},
		},
	}
	idxBytes, err := json.Marshal(idx)
	if err != nil {
		t.Fatalf("marshal index: %v", err)
	}
	idxSig, err := SignIndex(idxBytes, priv)
	if err != nil {
		t.Fatalf("sign index: %v", err)
	}

	httpClient := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			var body []byte
			switch req.URL.String() {
			case "http://catalog.local/index.json":
				body = idxBytes
			case "http://catalog.local/index.json.sig":
				body = []byte(idxSig)
			case "http://catalog.local/safe-1.1.0.urplug":
				body = safeArchive
			case "http://catalog.local/perm-1.1.0.urplug":
				body = permArchive
			case "http://catalog.local/major-2.0.0.urplug":
				body = majorArchive
			case "http://catalog.local/manual-1.1.0.urplug":
				body = manualArchive
			case "http://catalog.local/safe-theme-1.0.1.urtheme":
				body = themeArchive
			case "http://catalog.local/major-theme-2.0.0.urtheme":
				body = majorThemeArchive
			default:
				return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader("not found"))}, nil
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(body))}, nil
		}),
	}

	catStore := newMemStore()
	catSvc := NewService(catStore, httpClient)
	catSvc.clock = func() time.Time { return freshnessNow } // legacy (unsequenced) test indexes are only accepted before the grace deadline
	if _, err := catSvc.AddSource(ctx, SourceRecord{
		Name: "test-source", IndexURL: "http://catalog.local/index.json",
		Publisher: publisher, PublicKeyB64: pubB64, Enabled: true,
	}); err != nil {
		t.Fatalf("add source: %v", err)
	}

	plugStore := newSchedulerPluginStore()
	plugStore.publishers[publisher] = plugin.TrustedPublisherRecord{Publisher: publisher, PublicKeyB64: pubB64}
	for _, tc := range []struct {
		id         string
		autoUpdate bool
	}{
		{"safe-plugin", true},
		{"perm-plugin", true},
		{"major-plugin", true},
		{"manual-plugin", false},
	} {
		plugStore.plugins[tc.id] = plugin.PluginRecord{
			ID:                 tc.id,
			Version:            "1.0.0",
			ActiveVersion:      "1.0.0",
			Publisher:          publisher,
			ApprovedByOperator: true,
			Enabled:            true,
			ApprovedScopes:     []string{"mail:read"},
			AutoUpdate:         tc.autoUpdate,
			Manifest: plugin.Manifest{
				ID:      tc.id,
				Version: "1.0.0",
				Scopes:  []string{"mail:read"},
			},
		}
	}
	plugSvc, err := plugin.NewService(plugStore, schedulerClientBinder{})
	if err != nil {
		t.Fatalf("plugin.NewService: %v", err)
	}

	thStore := newSchedulerThemeStore()
	thStore.publishers[publisher] = theme.TrustedPublisherRecord{Publisher: publisher, PublicKeyB64: pubB64}
	thStore.themes["safe-theme"] = theme.ThemeRecord{
		ID: "safe-theme", ActiveVersion: "1.0.0", Publisher: publisher, AutoUpdate: true,
	}
	thStore.themes["major-theme"] = theme.ThemeRecord{
		ID: "major-theme", ActiveVersion: "1.0.0", Publisher: publisher, AutoUpdate: true,
	}
	thSvc := theme.NewService(thStore)

	auditor := &memAuditor{}
	sched := NewScheduler(SchedulerConfig{
		Catalog:     catSvc,
		Plugins:     plugSvc,
		Themes:      thSvc,
		Auditor:     auditor,
		CoreVersion: "1.0.0",
		BundledDir:  t.TempDir(),
		Logger:      zaptest.NewLogger(t),
	})

	if err := sched.SyncAndAutoUpdate(ctx); err != nil {
		t.Fatalf("SyncAndAutoUpdate: %v", err)
	}

	// Verify safe-plugin updated to 1.1.0 with InstallSource=catalog
	safePl, _ := plugStore.GetPlugin(ctx, "safe-plugin")
	if safePl.Version != "1.1.0" || safePl.InstallSource != "catalog" {
		t.Fatalf("safe-plugin = %+v, want version 1.1.0 and install_source=catalog", safePl)
	}
	// Verify perm-plugin, major-plugin, manual-plugin stayed at 1.0.0
	for _, id := range []string{"perm-plugin", "major-plugin", "manual-plugin"} {
		pl, _ := plugStore.GetPlugin(ctx, id)
		if pl.Version != "1.0.0" {
			t.Fatalf("%s version = %q, want 1.0.0 (should not auto-update)", id, pl.Version)
		}
	}
	// Verify safe-theme updated to 1.0.1 with InstallSource=catalog
	safeTh, _ := thStore.GetTheme(ctx, "safe-theme")
	if safeTh.ActiveVersion != "1.0.1" || safeTh.InstallSource != "catalog" {
		t.Fatalf("safe-theme = %+v, want version 1.0.1 and install_source=catalog", safeTh)
	}
	// Verify major-theme stayed at 1.0.0
	majorTh, _ := thStore.GetTheme(ctx, "major-theme")
	if majorTh.ActiveVersion != "1.0.0" {
		t.Fatalf("major-theme version = %q, want 1.0.0", majorTh.ActiveVersion)
	}
	// Verify audit logs
	if len(auditor.entries) != 2 {
		t.Fatalf("expected 2 audit entries, got %+v", auditor.entries)
	}
}
