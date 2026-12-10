package handlers

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/pquerna/otp/totp"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/domain/mail"
	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/testdb"
)

// Each invocation owns one newly created, cluster-bootstrapped database.
func authIntegrationDatabase(t *testing.T) (*db.Pool, *db.Pool) {
	t.Helper()
	dsn := testdb.New(t)
	target, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	migrationURL := *target
	params := migrationURL.Query()
	params.Set("role", "urmail_migrate")
	migrationURL.RawQuery = params.Encode()
	migrator, err := db.NewMigrator(migrationURL.String())
	if err != nil {
		t.Fatal(err)
	}
	err = migrator.Up(context.Background())
	closeErr := migrator.Close()
	if err != nil {
		t.Fatal(err)
	}
	if closeErr != nil {
		t.Fatal(closeErr)
	}
	platform, err := db.OpenPlatform(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(platform.Close)
	app, err := db.OpenApp(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	var role string
	if err = platform.QueryRow(context.Background(), "SELECT current_user").Scan(&role); err != nil || role != "urmail_platform" || !platform.IsPlatform() {
		t.Fatal("integration platform role is not active")
	}
	if err = app.QueryRow(context.Background(), "SELECT current_user").Scan(&role); err != nil || role != "urmail_app" || app.IsPlatform() {
		t.Fatal("integration app role is not active")
	}
	return platform, app
}

func TestAuthCredentialsAndBrandingWithRealRoles(t *testing.T) {
	resetMFAState()
	gin.SetMode(gin.TestMode)
	platform, app := authIntegrationDatabase(t)
	ctx := context.Background()
	q := store.New(platform.Pool)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := platform.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	scalar := func(sql string, args ...any) int64 {
		t.Helper()
		var value int64
		if err := platform.QueryRow(ctx, sql, args...).Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	secret := "JBSWY3DPEHPK3PXP"
	password := "correct-horse-battery-staple"
	hash, err := mail.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	encryptedSeed, encryptErr := authFixtureSecrets().EncryptString(secret)
	if encryptErr != nil {
		t.Fatal(encryptErr)
	}
	uid := scalar("INSERT INTO users(email,password_hash,mfa_enabled,mfa_secret) VALUES('admin@example.test',$1,true,$2) RETURNING id", hash, encryptedSeed)
	exec("INSERT INTO platform_admins(user_id) VALUES($1)", uid)
	defaultBrand := scalar("INSERT INTO brands(slug,name) VALUES('default','Default') RETURNING id")
	tenant := scalar("INSERT INTO tenants(brand_id,name,slug,status,owner_user_id) VALUES($1,'Tenant','tenant','active',$2) RETURNING id", defaultBrand, uid)
	exec("INSERT INTO user_tenant_roles(user_id,tenant_id,role) VALUES($1,$2,'owner')", uid, tenant)
	auth := NewAuthHandler(q)
	auth.Secrets = authFixtureSecrets()
	branding := NewBrandingHandler(q)
	r := gin.New()
	r.POST("/login", auth.Login)
	r.POST("/verify", auth.MFAVerify)
	r.GET("/branding", branding.Public)
	managed := r.Group("/system")
	managed.Use(middleware.RequireAuth(q), middleware.RequirePlatformAdmin(q), middleware.RequireCSRF())
	managed.POST("/brands", branding.Save)
	managed.DELETE("/brands/:id", branding.Delete)
	managed.PATCH("/brands/:id/status", branding.SetStatus)
	managed.GET("/brand-hosts", branding.Hosts)
	managed.POST("/brand-hosts", branding.BindHost)
	request := func(method, path string, body any, token, csrf, basic string) (int, map[string]any, string) {
		t.Helper()
		var encoded string
		if body != nil {
			raw, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			encoded = string(raw)
		}
		req := httptest.NewRequestWithContext(context.Background(), method, "https://panel.example.test"+path, strings.NewReader(encoded))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if csrf != "" {
			req.Header.Set("X-CSRF-Token", csrf)
		}
		if basic != "" {
			req.SetBasicAuth("admin@example.test", basic)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		out := map[string]any{}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out, w.Body.String()
	}
	code := func() string {
		v, err := totp.GenerateCode(secret, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	status, challenge, _ := request("POST", "/login", map[string]any{"email": "admin@example.test", "password": password}, "", "", "")
	if status != 200 || challenge["mfa_required"] != true {
		t.Fatal("first leg must require MFA")
	}
	status, session, _ := request("POST", "/verify", map[string]any{"mfa_token": challenge["mfa_token"], "code": code()}, "", "", "")
	if status != 200 {
		t.Fatalf("second leg status=%d", status)
	}
	token := session["token"].(string)
	csrf := session["csrf_token"].(string)
	// The v2 platform retired the MIAB endpoints and application credentials in
	// migration 0165. Panel operations require the MFA-verified session.
	if scalar("SELECT count(*) FROM pg_tables WHERE schemaname='public' AND tablename='application_credentials'") != 0 {
		t.Fatal("retired application credential store is present")
	}
	if status, _, _ := request("GET", "/system/brand-hosts", nil, "", "", password); status != 401 {
		t.Fatalf("password authorized a protected panel operation: %d", status)
	}
	if status, _, body := request("GET", "/system/brand-hosts", nil, token, "", ""); status != 200 {
		t.Fatalf("MFA session failed to read protected brand hosts: %d %s", status, body)
	}
	if _, err := app.Exec(ctx, "SELECT * FROM brand_hosts"); err == nil {
		t.Fatal("app role may not enumerate brand bindings")
	}

	t.Run("public brand selection never grants authority", func(t *testing.T) {
		hosted := scalar("INSERT INTO brands(slug,name,theme) VALUES('hosted','Hosted','{\"primary\":\"#123456\",\"database_url\":\"secret-value\"}') RETURNING id")
		linked := scalar("INSERT INTO brands(slug,name) VALUES('linked','Linked') RETURNING id")
		exec("INSERT INTO brand_hosts(hostname,brand_id) VALUES('panel.example.test',$1)", hosted)
		public := func(host, path string) (string, string) {
			req := httptest.NewRequestWithContext(context.Background(), "GET", "https://"+host+path, nil)
			req.Header.Set("X-Forwarded-Host", "panel.example.test")
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != 200 {
				t.Fatalf("public branding %d %s", w.Code, w.Body.String())
			}
			var out struct {
				Brand  PublicBrand `json:"brand"`
				Source string      `json:"source"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(w.Body.String(), "secret-value") || strings.Contains(w.Body.String(), "database_url") {
				t.Fatal("public branding leaked raw theme")
			}
			return out.Brand.Slug, out.Source
		}
		// OPS-101 lifecycle: a host row is born pending-verify and must not
		// win host-based branding authority — the explicit brand link still
		// applies, which proves the request did not take the host path.
		if slug, source := public("panel.example.test:443", "/branding?brand=linked"); slug != "linked" || source != "link" {
			t.Fatalf("pending-verify host granted branding authority: slug=%s source=%s", slug, source)
		}
		exec("UPDATE brand_hosts SET status='active' WHERE hostname='panel.example.test'")
		if slug, source := public("panel.example.test:443", "/branding?brand=linked"); slug != "hosted" || source != "host" {
			t.Fatal("authorized host did not win")
		}
		if slug, source := public("unbound.example.test", "/branding?brand=linked"); slug != "linked" || source != "link" {
			t.Fatal("brand link fallback failed")
		}
		if slug, _ := public("unbound.example.test", "/branding?brand=missing"); slug != "default" {
			t.Fatal("unknown brand did not fall back")
		}
		exec("UPDATE brands SET status='disabled' WHERE id=$1", linked)
		if slug, _ := public("unbound.example.test", "/branding?brand=linked"); slug != "default" {
			t.Fatal("disabled link remained public")
		}
		if status, _, _ := request("POST", "/system/brand-hosts", map[string]any{"hostname": "new.example.test", "brand_id": hosted}, "", "", ""); status != 401 {
			t.Fatal("public brand selection bypassed admin authentication")
		}
		// Referenced brands cannot be destroyed to satisfy a cosmetic CRUD check.
		if status, _, _ := request("DELETE", "/system/brands/"+strconv.FormatInt(defaultBrand, 10), nil, token, csrf, ""); status != 404 && status != 409 {
			t.Fatal("default brand deleted")
		}
		exec("INSERT INTO tenants(brand_id,name,slug,status) VALUES($1,'Referenced','ref','active')", hosted)
		if status, _, _ := request("DELETE", "/system/brands/"+strconv.FormatInt(hosted, 10), nil, token, csrf, ""); status != 409 {
			t.Fatal("referenced brand deletion did not conflict")
		}
	})
	if _, err := platform.Exec(ctx, "UPDATE sessions SET expires_at=now()-interval '1 minute' WHERE id=$1", middleware.HashSessionToken(token)); err != nil {
		t.Fatal(err)
	}
	if status, _, _ := request("GET", "/system/brand-hosts", nil, token, "", ""); status != 401 {
		t.Fatalf("expired panel session retained access: %d", status)
	}
}
