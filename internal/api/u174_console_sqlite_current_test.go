package api_test

// u174 Console (brand174-l3w1-takeover F1): /api/v1/tenants/current on the
// REAL daemon SQLite assembly (Options.SQLiteStore only). Evidence-only
// verification for the router fix; mirrors the assertion form of the frozen
// u178 formal policy test. Sessions are seeded as the post-login artifact
// (the login ISSUE chain already PASSes in brand174-l3w1 W1/L3 and is not
// re-run here); expiry/revocation states cannot be produced through login
// and are seeded directly on the sessions row, as recorded in the report.

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"

	"github.com/bushixiucai/urmail/internal/api"
	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/i18n"
	"github.com/bushixiucai/urmail/internal/sqlitedb"
)

func u174TokenID(t *testing.T, token string) string {
	t.Helper()
	return middleware.HashSessionToken(token)
}

func TestU174ConsoleSQLiteCurrentRead(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "u174-console.db")
	sqliteDB, err := sqlitedb.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer sqliteDB.Close()
	if err := sqlitedb.Migrate(ctx, sqliteDB, os.DirFS(filepath.Join("..", "..")), "migrations_sqlite"); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	now := time.Now().UTC().UnixMicro()
	seed := []string{
		`INSERT INTO brands(id,slug,name,status,theme,logo_url,favicon_url,primary_color) VALUES
		 (50,'brand174-synth','Brand174 Synth','active','{"accent":"#f70"}','/branding/pixel-logo.svg','/branding/pixel-favicon.ico','#f70'),
		 (51,'fallback-synth','Fallback Synth','active','{}',NULL,NULL,NULL)`,
		`INSERT INTO tenants(id,brand_id,name,slug,status) VALUES
		 (50,50,'Brand174 Tenant','brand174-tenant','active'),
		 (51,51,'Fallback Tenant','fallback-tenant','active')`,
		`INSERT INTO users(id,email,password_hash,display_name,status) VALUES(200,'owner174@example.invalid','synthetic-not-used','Owner 174','active')`,
		`INSERT INTO users(id,email,password_hash,display_name,status) VALUES(201,'nomember174@example.invalid','synthetic-not-used','No Member 174','active')`,
		`INSERT INTO user_tenant_roles(user_id,tenant_id,role) VALUES(200,50,'owner'),(200,51,'owner')`,
		// Sessions (kind='panel', post-login artifact). origin_host='' keeps the
		// legacy loopback allowance so the request host needs no branding.
		fmt.Sprintf(`INSERT INTO sessions(id,user_id,tenant_id,csrf_token,user_agent,ip,expires_at,created_at,kind,credential_version,origin_host) VALUES
		 ('%s',200,50,'csrf-owner','u174-test','127.0.0.1',%d,%d,'panel',1,''),
		 ('%s',201,NULL,'csrf-none','u174-test','127.0.0.1',%d,%d,'panel',0,''),
		 ('%s',200,50,'csrf-exp','u174-test','127.0.0.1',%d,%d,'panel',1,''),
		 ('%s',200,50,'csrf-rev','u174-test','127.0.0.1',%d,%d,'panel',0,''),
		 ('%s',200,51,'csrf-fallback','u174-test','127.0.0.1',%d,%d,'panel',1,'')`,
			u174TokenID(t, "tok-owner-valid"), now+3600*1000000, now,
			u174TokenID(t, "tok-nomember"), now+3600*1000000, now,
			u174TokenID(t, "tok-expired"), now-3600*1000000, now,
			u174TokenID(t, "tok-revoked"), now+3600*1000000, now,
			u174TokenID(t, "tok-fallback"), now+3600*1000000, now),
		// Credential revocation: user 200's credential_version bumped ABOVE the
		// seeded session value → GetSessionByID mismatch → 401.
		`UPDATE users SET credential_version=1 WHERE id=200`,
	}
	for _, s := range seed {
		if _, err := sqliteDB.ExecContext(ctx, s); err != nil {
			t.Fatalf("seed %q: %v", s, err)
		}
	}
	messages, err := i18n.NewStore()
	if err != nil {
		t.Fatalf("i18n: %v", err)
	}
	engine := api.New(api.Options{
		SQLiteStore:      sqliteDB,
		Logger:           zap.NewNop(),
		Messages:         messages,
		MyHostname:       "localhost",
		DevMode:          true,
		IMAPAddr:         "127.0.0.1:1",
		SMTPAddr:         "127.0.0.1:1",
		WebmailRenderKey: []byte("u174-console-render-key"),
	})
	server := httptest.NewServer(engine)
	defer server.Close()
	get := func(token string) (int, string) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/api/v1/tenants/current", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		r, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = r.Body.Close() }()
		buf := make([]byte, 65536)
		n, _ := io.ReadFull(r.Body, buf)
		if n == len(buf) {
			more, _ := io.ReadAll(r.Body)
			return r.StatusCode, string(buf) + string(more)
		}
		return r.StatusCode, string(buf[:n])
	}
	patch := func(token string) (int, string) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPatch, server.URL+"/api/v1/tenants/current", strings.NewReader(`{"name":"x"}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		r, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = r.Body.Close() }()
		buf := make([]byte, 65536)
		n, _ := io.ReadFull(r.Body, buf)
		return r.StatusCode, string(buf[:n])
	}

	// A1: valid member session → 200 with the SESSION's own tenant (Console logo face).
	status, b := get("tok-owner-valid")
	if status != http.StatusOK {
		t.Fatalf("A1 status=%d body=%s want 200", status, b)
	}
	if !strings.Contains(b, `"id":50`) || !strings.Contains(b, "brand174-tenant") {
		t.Fatalf("A1 body missing session tenant 50/brand174-tenant: %s", b)
	}
	if !strings.Contains(b, `"logo_url":"/branding/pixel-logo.svg"`) || !strings.Contains(b, `"primary_color":"#f70"`) {
		t.Fatalf("A1 Console Logo/theme missing on branded tenant: %s", b)
	}
	fmt.Printf("U174 A1 OWNER_CURRENT_200=YES LOGO_THEME=YES body_len=%d\n", len(b))

	// A2: member-less session (tenant NULL) → NO_TENANT_CONTEXT rejection (existing contract code path).
	status, b = get("tok-nomember")
	if status != http.StatusUnauthorized || !strings.Contains(b, "NO_TENANT_CONTEXT") {
		t.Fatalf("A2 status=%d body=%s want 401 NO_TENANT_CONTEXT", status, b)
	}
	fmt.Println("U174 A2 NOMEMBER_NO_TENANT_CONTEXT=YES")

	// A3: expired session → 401 SESSION_EXPIRED.
	if dbg, e := sqliteDB.QueryContext(ctx, "SELECT id,expires_at,credential_version,kind FROM sessions WHERE id IN ('"+u174TokenID(t, "tok-expired")+"','"+u174TokenID(t, "tok-revoked")+"')"); e == nil {
		for dbg.Next() {
			var id string
			var exp, cv int64
			var kind string
			_ = dbg.Scan(&id, &exp, &cv, &kind)
			fmt.Printf("U174 DEBUG session id=%s.. expires=%d cv=%d kind=%s now=%d\n", id[:8], exp, cv, kind, time.Now().UTC().UnixMicro())
		}
		dbg.Close()
	}
	status, b = get("tok-expired")
	if status != http.StatusUnauthorized || !strings.Contains(b, "SESSION_EXPIRED") {
		t.Fatalf("A3 status=%d body=%s want 401 SESSION_EXPIRED", status, b)
	}
	fmt.Println("U174 A3 EXPIRED_SESSION_EXPIRED=YES")

	// A4: revoked (credential_version mismatch) → 401 SESSION_EXPIRED.
	status, b = get("tok-revoked")
	if status != http.StatusUnauthorized || !strings.Contains(b, "SESSION_EXPIRED") {
		t.Fatalf("A4 status=%d body=%s want 401 SESSION_EXPIRED", status, b)
	}
	fmt.Println("U174 A4 REVOKED_SESSION_EXPIRED=YES")

	// A5: cross-tenant isolation: the read returns ONLY the session's tenant id.
	_, b = get("tok-owner-valid")
	if strings.Contains(b, `"id":51`) || strings.Contains(b, "tenant-51") {
		t.Fatalf("A5 cross-tenant leakage: %s", b)
	}
	fmt.Println("U174 A5 NO_CROSS_TENANT=YES")

	// A7: fallback brand (no logo/theme) → 200 with no leaked pixel branding.
	status, b = get("tok-fallback")
	if status != http.StatusOK || !strings.Contains(b, `"id":51`) {
		t.Fatalf("A7 status=%d body=%s want 200 fallback tenant 51", status, b)
	}
	if strings.Contains(b, "pixel-logo") || strings.Contains(b, "#f70") {
		t.Fatalf("A7 cross-brand logo leakage: %s", b)
	}
	fmt.Println("U174 A7 FALLBACK_NO_BRAND_LEAK=YES")

	// A6: un-migrated write face stays safely rejected (protected group untouched → nil PG store → 401).
	status, _ = patch("tok-owner-valid")
	if status != http.StatusUnauthorized {
		t.Fatalf("A6 PATCH status=%d want 401 (un-migrated face stays closed)", status)
	}
	fmt.Println("U174 A6 PATCH_STILL_401=YES")
}
