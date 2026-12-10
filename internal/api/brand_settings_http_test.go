package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/timeutil"

	"github.com/jackc/pgx/v5/pgtype"
	"go.uber.org/zap"

	"github.com/bushixiucai/urmail/internal/api"
	"github.com/bushixiucai/urmail/internal/api/middleware"
	domainSettings "github.com/bushixiucai/urmail/internal/domain/settings"
	"github.com/bushixiucai/urmail/internal/i18n"
	"github.com/bushixiucai/urmail/internal/store"
)

func TestBrandSettingsHTTPInheritanceAndIsolation(t *testing.T) {
	app, platform := remediationHTTPDatabase(t)
	ctx := context.Background()
	scalar := func(sql string, args ...any) int64 {
		t.Helper()
		var id int64
		if err := platform.QueryRow(ctx, sql, args...).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := platform.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	a := scalar("INSERT INTO brands(slug,name) VALUES('brand-settings-a','A') RETURNING id")
	b := scalar("INSERT INTO brands(slug,name) VALUES('brand-settings-b','B') RETURNING id")
	admin := scalar("INSERT INTO users(email,password_hash) VALUES('settings-admin@v3.test','x') RETURNING id")
	low := scalar("INSERT INTO users(email,password_hash) VALUES('settings-owner@v3.test','x') RETURNING id")
	ta := scalar("INSERT INTO tenants(brand_id,name,slug) VALUES($1,'A','settings-a') RETURNING id", a)
	tb := scalar("INSERT INTO tenants(brand_id,name,slug) VALUES($1,'B','settings-b') RETURNING id", b)
	exec("INSERT INTO identity.admin_profiles(user_id,role_preset,permissions) VALUES($1,'custom',ARRAY['domains:read'])", low)
	exec("INSERT INTO platform_admins(user_id) VALUES($1)", admin)
	exec("INSERT INTO user_tenant_roles(user_id,tenant_id,role) VALUES($1,$2,'owner'),($3,$4,'owner')", admin, ta, low, tb)
	q := store.New(platform.Pool)
	for _, v := range []struct {
		token    string
		uid, tid int64
	}{{"settings-admin", admin, ta}, {"settings-low", low, tb}} {
		verifiedUser, verifyErr := q.GetUserByID(ctx, v.uid)
		if verifyErr != nil {
			t.Fatal(verifyErr)
		}
		if _, err := q.CreateSession(ctx, store.CreateSessionParams{ExpectedHash: verifiedUser.PasswordHash, ExpectedVersion: verifiedUser.CredentialVersion, ID: middleware.HashSessionToken(v.token), UserID: v.uid, TenantID: pgtype.Int8{Int64: v.tid, Valid: true}, CsrfToken: "csrf", ExpiresAt: timeutil.Micro(time.Now().Add(time.Hour))}); err != nil {
			t.Fatal(err)
		}
	}
	messages, err := i18n.NewStore()
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(api.New(api.Options{Logger: zap.NewNop(), AppPool: app, PlatformPool: platform, Messages: messages, Audit: q}))
	defer server.Close()
	call := func(method, path, token string, body any, expected int) map[string]any {
		t.Helper()
		raw, _ := json.Marshal(body)
		req, err := http.NewRequestWithContext(ctx, method, server.URL+"/api/v1"+path, bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-CSRF-Token", "csrf")
		res, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		out := map[string]any{}
		if err = json.NewDecoder(res.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != expected {
			t.Fatalf("%s %s got %d want %d: %#v", method, path, res.StatusCode, expected, out)
		}
		return out
	}
	patch := func(path string, settings map[string]any) {
		t.Helper()
		call(http.MethodPatch, path, "settings-admin", map[string]any{"settings": settings}, 200)
	}
	brandA := fmt.Sprintf("/system/brands/%d/settings", a)
	brandB := fmt.Sprintf("/system/brands/%d/settings", b)
	patch("/system/settings", map[string]any{"locale": "en", "mailbox_default_quota_bytes": int64(1024)})
	patch(brandA, map[string]any{"locale": "zh-CN", "mailbox_default_quota_bytes": int64(2048)})
	own := call(http.MethodGet, brandA, "settings-admin", nil, 200)["settings"].(map[string]any)
	if own["locale"] != "zh-CN" {
		t.Fatal(own)
	}
	if len(call(http.MethodGet, brandB, "settings-admin", nil, 200)["settings"].(map[string]any)) != 0 {
		t.Fatal("brand A overwrote brand B")
	}
	// Keep verifying inherited values from stored tenant overrides after the public
	// tenant settings endpoint retired. System and brand writes still use HTTP.
	entries := func(brandID, tenantID int64) []domainSettings.SettingEntry {
		t.Helper()
		rows, err := q.ListSettingsByScopes(ctx, store.ListSettingsByScopesParams{ScopeID: brandID, ScopeID_2: tenantID})
		if err != nil {
			t.Fatal(err)
		}
		entries := make([]domainSettings.SettingEntry, 0, len(rows))
		for _, row := range rows {
			entries = append(entries, domainSettings.SettingEntry{Scope: domainSettings.Scope(row.Scope), ScopeID: row.ScopeID, Key: row.Key, Value: row.Value})
		}
		return entries
	}
	current := func(brandID, tenantID int64, key string) string {
		t.Helper()
		merged, err := domainSettings.Merge3Layers(entries(brandID, tenantID))
		if err != nil {
			t.Fatal(err)
		}
		return string(merged[key])
	}
	seedTenantOverride := func(key string, value any) {
		t.Helper()
		if value == nil {
			exec("DELETE FROM settings WHERE scope='tenant' AND scope_id=$1 AND key=$2", ta, key)
			return
		}
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		exec("INSERT INTO settings(scope,scope_id,key,value) VALUES('tenant',$1,$2,$3) ON CONFLICT(scope,scope_id,key) DO UPDATE SET value=EXCLUDED.value", ta, key, raw)
	}
	if current(a, ta, "locale") != `"zh-CN"` || current(b, tb, "locale") != `"en"` {
		t.Fatal("brand inheritance crossed tenant brand")
	}
	if current(a, ta, "mailbox_default_quota_bytes") != "2048" || current(b, tb, "mailbox_default_quota_bytes") != "1024" {
		t.Fatal("brand quota inheritance crossed brands")
	}
	seedTenantOverride("locale", "en")
	if current(a, ta, "locale") != `"en"` {
		t.Fatal("tenant did not override brand")
	}
	seedTenantOverride("locale", nil)
	if current(a, ta, "locale") != `"zh-CN"` {
		t.Fatal("tenant reset did not inherit brand")
	}
	patch(brandA, map[string]any{"locale": nil})
	if current(a, ta, "locale") != `"en"` {
		t.Fatal("brand reset did not inherit platform")
	}
	call(http.MethodPatch, brandA, "settings-admin", map[string]any{"settings": map[string]any{"locale": "zh-CN", "unapproved": nil}}, 400)
	if current(a, ta, "locale") != `"en"` {
		t.Fatal("invalid multi-key request partially wrote")
	}
	for _, method := range []string{http.MethodGet, http.MethodPatch} {
		for _, path := range []string{brandA, brandB} {
			call(method, path, "settings-low", map[string]any{"settings": map[string]any{"locale": "zh-CN"}}, 403)
		}
	}
	call(http.MethodGet, "/system/brands/9223372036854775807/settings", "settings-admin", nil, 404)
	call(http.MethodPatch, "/system/brands/9223372036854775807/settings", "settings-admin", map[string]any{"settings": map[string]any{"locale": "en"}}, 404)
	if n := scalar("SELECT count(*) FROM settings WHERE scope='brand' AND scope_id=$1", b); n != 0 {
		t.Fatal("cross-brand settings mutation")
	}
	// Public branding resolves only platform/brand theme; authenticated views
	// additionally resolve tenant overrides through the same domain helper.
	patch("/system/settings", map[string]any{"theme": map[string]any{"primary": "#112233"}})
	patch(brandA, map[string]any{"theme": map[string]any{"primary": "#445566"}})
	publicTheme := func() map[string]any {
		t.Helper()
		out := call(http.MethodGet, "/branding?brand=brand-settings-a", "", nil, 200)
		brand := out["brand"].(map[string]any)
		if len(brand) != 6 {
			t.Fatalf("unexpected public DTO: %#v", brand)
		}
		if _, ok := brand["settings"]; ok {
			t.Fatal("settings leaked publicly")
		}
		return brand
	}
	tenantTheme := func() map[string]any {
		t.Helper()
		raw := call(http.MethodGet, "/console/overview", "settings-admin", nil, 200)
		theme, ok := raw["theme"].(map[string]any)
		if !ok {
			t.Fatalf("missing authenticated console theme: %#v", raw["theme"])
		}
		return theme
	}
	assertPrimary := func(theme map[string]any, want string) {
		t.Helper()
		if theme["primary_color"] != want || theme["theme"].(map[string]any)["primary"] != want {
			t.Fatalf("resolved theme mismatch: %#v want %s", theme, want)
		}
	}
	assertPrimary(publicTheme(), "#445566")
	assertPrimary(tenantTheme(), "#445566")
	seedTenantOverride("theme", map[string]any{"primary": "#778899"})
	assertPrimary(tenantTheme(), "#778899")
	assertPrimary(publicTheme(), "#445566")
	patch(brandA, map[string]any{"theme": nil})
	assertPrimary(publicTheme(), "#112233")
	assertPrimary(tenantTheme(), "#778899")
	seedTenantOverride("theme", nil)
	assertPrimary(tenantTheme(), "#112233")

	// Saving row-level branding must beat the configured platform primary.
	call(http.MethodPost, "/system/brands", "settings-admin", map[string]any{"slug": "brand-settings-a", "name": "A saved", "primary_color": "#654321", "theme": map[string]string{"primary": "#abcdef"}, "status": "active"}, 200)
	assertPrimary(publicTheme(), "#abcdef")
	assertPrimary(tenantTheme(), "#abcdef")
	patch(brandA, map[string]any{"theme": map[string]any{"primary": "#102030"}})
	seedTenantOverride("theme", map[string]any{"primary": "#334455"})
	assertPrimary(publicTheme(), "#102030")
	assertPrimary(tenantTheme(), "#334455")
	// Null removes the settings override, retaining the explicit brand row base.
	patch(brandA, map[string]any{"theme": nil})
	assertPrimary(publicTheme(), "#abcdef")
	assertPrimary(tenantTheme(), "#334455")
	seedTenantOverride("theme", nil)
	assertPrimary(tenantTheme(), "#abcdef")
	call(http.MethodPost, "/system/brands", "settings-admin", map[string]any{"slug": "brand-settings-a", "name": "A saved", "primary_color": "#998877", "theme": map[string]string{}, "status": "active"}, 200)
	assertPrimary(publicTheme(), "#998877")
	assertPrimary(tenantTheme(), "#998877")
	call(http.MethodPost, fmt.Sprintf("/system/brands/%d/reset-theme", a), "settings-admin", map[string]any{}, 200)
	assertPrimary(publicTheme(), "#112233")
	assertPrimary(tenantTheme(), "#112233")

}
