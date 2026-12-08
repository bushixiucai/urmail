package pluginhost

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

func TestHTTPPluginSourceListCacheStatusAndSafeMode(t *testing.T) {
	var pkgFetches atomic.Int32
	var currentVersion atomic.Value
	currentVersion.Store("1.0.0")
	var currentDigest atomic.Value
	currentDigest.Store("sha256:111")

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
						"schema_version":      3,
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
			_, _ = w.Write([]byte("pkg-v1"))
		case "/api/plugin/v1/_host/plugins/external-mail/package/1.0.1":
			pkgFetches.Add(1)
			_, _ = w.Write([]byte("pkg-v2"))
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
	if len(specs) != 1 || string(specs[0].PackageBytes) != "pkg-v1" {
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
	if string(specs2[0].PackageBytes) != "pkg-v1" || pkgFetches.Load() != 1 {
		t.Fatalf("expected cached package without re-fetch, fetches=%d", pkgFetches.Load())
	}

	// Version bump triggers re-fetch.
	currentVersion.Store("1.0.1")
	currentDigest.Store("sha256:222")
	specs3, err := src.ListEnabledPlugins(context.Background())
	if err != nil {
		t.Fatalf("ListEnabledPlugins 3: %v", err)
	}
	if string(specs3[0].PackageBytes) != "pkg-v2" || pkgFetches.Load() != 2 {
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
