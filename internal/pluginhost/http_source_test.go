package pluginhost

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

// packControlPlaneArchive builds a signed .urplug archive with the control
// plane's own packer and returns it with the canonical digest the control
// plane would announce for it. marker makes distinct payloads.
func packControlPlaneArchive(t *testing.T, marker string) ([]byte, string) {
	t.Helper()
	_, priv, err := plugin.GeneratePublisherKeypair()
	if err != nil {
		t.Fatalf("GeneratePublisherKeypair: %v", err)
	}
	archive, digest, _, err := plugin.PackArchive(plugin.PackageArchive{
		ManifestRaw: []byte(`{"schema_version":4,"kind":"plugin","id":"external-mail","name":"External Mail","version":"1.0.0","publisher":"urmail-official","compatibility":{"core_sdk":"^2.0.0","urmail_version":">=1.0.0"},"scopes":[],"events":[],"config_schema":{"type":"object","properties":{}}}`),
		WasmBytes:   []byte("\x00asm\x01\x00\x00\x00" + marker),
		StaticFiles: map[string][]byte{"index.html": []byte("<h1>" + marker + "</h1>")},
	}, priv)
	if err != nil {
		t.Fatalf("PackArchive: %v", err)
	}
	return archive, digest
}

func TestHTTPPluginSourceListCacheStatusAndSafeMode(t *testing.T) {
	var pkgFetches atomic.Int32
	var currentVersion atomic.Value
	currentVersion.Store("1.0.0")
	var currentDigest atomic.Value
	pkgV1, digestV1 := packControlPlaneArchive(t, "v1")
	pkgV2, digestV2 := packControlPlaneArchive(t, "v2")
	currentDigest.Store(digestV1)

	var gotStatus, gotIncompat bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Urmail-Internal-Secret") != "sec-123" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/plugin/v1/_host/plugins":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"plugins": []map[string]any{
					{
						"id":                  "external-mail",
						"active_version":      currentVersion.Load().(string),
						"digest":              currentDigest.Load().(string),
						"schema_version":      4,
						"approved_hosts":      []string{"imap.example.com"},
						"oauth_client_id":     "urc_1",
						"oauth_client_secret": "urs_1",
						"config_json": map[string]any{
							"allow_private_endpoints": true,
							"accounts": []map[string]any{
								{"imap_host": "10.0.0.10", "imap_port": 993, "smtp_host": "10.0.0.11", "smtp_port": 465},
							},
						},
						"event_secret": "sec-123",
					},
				},
				"safe_mode_stages": map[string]string{
					"auth_login": `{"plugin_id":"bad"}`,
				},
			})
		case "/api/plugin/v1/_host/plugins/external-mail/package/1.0.0":
			pkgFetches.Add(1)
			_, _ = w.Write(pkgV1)
		case "/api/plugin/v1/_host/plugins/external-mail/package/1.0.1":
			pkgFetches.Add(1)
			_, _ = w.Write(pkgV2)
		case "/api/plugin/v1/_host/plugins/external-mail/status":
			gotStatus = true
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/api/plugin/v1/_host/plugins/external-mail/incompatible":
			gotIncompat = true
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	src := &HTTPPluginSource{
		GatewayURL:     srv.URL,
		InternalSecret: "sec-123",
		CoreVersion:    "1.0.0",
	}

	// First call fetches package.
	specs, err := src.ListEnabledPlugins(context.Background())
	if err != nil {
		t.Fatalf("ListEnabledPlugins 1: %v", err)
	}
	if len(specs) != 1 || !bytes.Equal(specs[0].PackageBytes, pkgV1) {
		t.Fatalf("unexpected specs: %+v", specs)
	}
	if pkgFetches.Load() != 1 {
		t.Fatalf("expected 1 package fetch, got %d", pkgFetches.Load())
	}
	if !slices.Contains(specs[0].ExplicitAllowedOrigins, "10.0.0.10:993") || !slices.Contains(specs[0].ExplicitAllowedOrigins, "10.0.0.11:465") {
		t.Fatalf("expected accounts hosts in ExplicitAllowedOrigins, got %v", specs[0].ExplicitAllowedOrigins)
	}

	// Second call with same (version, digest) uses cache.
	specs2, err := src.ListEnabledPlugins(context.Background())
	if err != nil {
		t.Fatalf("ListEnabledPlugins 2: %v", err)
	}
	if !bytes.Equal(specs2[0].PackageBytes, pkgV1) || pkgFetches.Load() != 1 {
		t.Fatalf("expected cached package without re-fetch, fetches=%d", pkgFetches.Load())
	}

	// Version bump triggers re-fetch.
	currentVersion.Store("1.0.1")
	currentDigest.Store(digestV2)
	specs3, err := src.ListEnabledPlugins(context.Background())
	if err != nil {
		t.Fatalf("ListEnabledPlugins 3: %v", err)
	}
	if !bytes.Equal(specs3[0].PackageBytes, pkgV2) || pkgFetches.Load() != 2 {
		t.Fatalf("expected re-fetch on version change, fetches=%d", pkgFetches.Load())
	}

	// SafeModeChecker
	active, reason, err := src.IsStageInSafeMode(context.Background(), "auth_login")
	if err != nil || !active || reason == "" {
		t.Fatalf("expected auth_login safe mode active, got active=%v reason=%q err=%v", active, reason, err)
	}

	// ReportStatus & ReportIncompatible
	if err := src.ReportStatus(context.Background(), "external-mail", StatusRunning, ""); err != nil || !gotStatus {
		t.Fatalf("ReportStatus failed: err=%v gotStatus=%v", err, gotStatus)
	}
	if err := src.ReportIncompatible(context.Background(), "external-mail", contracts.CompatibilityReport{Compatible: false}); err != nil || !gotIncompat {
		t.Fatalf("ReportIncompatible failed: err=%v gotIncompat=%v", err, gotIncompat)
	}
}

func TestOAuthTokenManagerUnixSocket(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "urmail-sock-*")
	if err != nil {
		t.Fatalf("mkdirtemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sockPath := filepath.Join(dir, "gw.sock")
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	defer func() { _ = ln.Close() }()

	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/open/v1/oauth/token" {
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "tok_unix_123",
				"expires_in":   3600,
			})
		}),
	}
	go func() { _ = srv.Serve(ln) }()
	defer func() { _ = srv.Shutdown(context.Background()) }()

	gwURL := "unix://" + sockPath
	mgr := &OAuthTokenManager{
		TokenURL:     "http://unix/api/open/v1/oauth/token",
		ClientID:     "urc_test",
		ClientSecret: "urs_test",
		HTTPClient:   newGatewayHTTPClient(gwURL, 5*time.Second),
	}
	tok, err := mgr.Token(context.Background())
	if err != nil {
		t.Fatalf("OAuthTokenManager.Token: %v", err)
	}
	if tok != "tok_unix_123" {
		t.Fatalf("expected tok_unix_123, got %q", tok)
	}
}

func TestExtractExplicitAllowedOriginsPluralAndAccounts(t *testing.T) {
	cfg := json.RawMessage(`{
		"allow_private_endpoints": true,
		"endpoint": "http://127.0.0.1:11434",
		"accounts": [
			{"imap_host": "mail.internal", "imap_port": 1993, "smtp_host": "smtp.internal", "smtp_port": 1465}
		]
	}`)
	origins := extractExplicitAllowedOrigins(cfg)
	for _, want := range []string{"http://127.0.0.1:11434", "mail.internal:1993", "smtp.internal:1465"} {
		if !slices.Contains(origins, want) {
			t.Fatalf("expected %q in %v", want, origins)
		}
	}
}

func TestHTTPPluginSourceRejectsPackageDigestMismatch(t *testing.T) {
	goodPkg, goodDigest := packControlPlaneArchive(t, "good")
	evilPkg, _ := packControlPlaneArchive(t, "evil")

	// serve decides which bytes the "control plane" returns for the package.
	var serve atomic.Value
	serve.Store(evilPkg)
	var announce atomic.Value
	announce.Store(goodDigest)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/plugin/v1/_host/plugins":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"plugins": []map[string]any{{
					"id": "external-mail", "active_version": "1.0.0",
					"digest": announce.Load().(string), "schema_version": 4,
				}},
			})
		case "/api/plugin/v1/_host/plugins/external-mail/package/1.0.0":
			_, _ = w.Write(serve.Load().([]byte))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	src := &HTTPPluginSource{GatewayURL: srv.URL, CoreVersion: "1.0.0"}

	// Bytes that do not hash to the announced digest are refused and never cached.
	specs, err := src.ListEnabledPlugins(context.Background())
	if err != nil {
		t.Fatalf("ListEnabledPlugins: %v", err)
	}
	if len(specs) != 0 {
		t.Fatalf("tampered package must not produce a spec, got %d", len(specs))
	}
	src.cacheMu.Lock()
	cached := len(src.cache)
	src.cacheMu.Unlock()
	if cached != 0 {
		t.Fatalf("rejected package must not be cached, cache has %d entries", cached)
	}

	// The matching package loads once the control plane serves it.
	serve.Store(goodPkg)
	specs, err = src.ListEnabledPlugins(context.Background())
	if err != nil || len(specs) != 1 || !bytes.Equal(specs[0].PackageBytes, goodPkg) {
		t.Fatalf("expected verified package to load, specs=%d err=%v", len(specs), err)
	}

	// An announced digest is mandatory.
	announce.Store("")
	src2 := &HTTPPluginSource{GatewayURL: srv.URL, CoreVersion: "1.0.0"}
	specs, err = src2.ListEnabledPlugins(context.Background())
	if err != nil || len(specs) != 0 {
		t.Fatalf("empty digest must be rejected, specs=%d err=%v", len(specs), err)
	}
}

func TestVerifyPackageDigest(t *testing.T) {
	pkg, digest := packControlPlaneArchive(t, "x")
	if err := verifyPackageDigest(pkg, digest); err != nil {
		t.Fatalf("matching digest rejected: %v", err)
	}
	// Digest announced without the sha256: prefix and in upper case is normalized.
	bare := strings.ToUpper(strings.TrimPrefix(digest, "sha256:"))
	if err := verifyPackageDigest(pkg, bare); err != nil {
		t.Fatalf("normalized digest rejected: %v", err)
	}
	if err := verifyPackageDigest(pkg, "sha256:"+strings.Repeat("0", 64)); err == nil {
		t.Fatal("expected mismatch error")
	}
	if err := verifyPackageDigest([]byte("not a gzip archive"), digest); err == nil {
		t.Fatal("expected error for non-archive bytes")
	}
}
