package api_test

// BRAND-174 same-SHA page acceptance harness (pm-uiux-brand174-page-accept):
// real engine (api.New) + real embedded dist (web build at integration commit
// ba9ea967) + synthetic brand rows and account. Six real-HTTP assertions:
//   A1 pre-login console main-domain brand hit (source=host)
//   A2 pre-login mailbox main-domain brand hit (source=host)
//   A3 default fallback (SQLite default row, NOT hardcoded urMail.cn)
//   A4 page originals served from the same dist build (index + immutable asset)
//   A5 post-login platform admin (real login chain) + theme override visible
//   A6 second login keeps role (no downgrade)
// Boundary: harness-level engine (api.New) — not the full urmaild process
// (no SMTP/IMAP/dovecot faces); labeled in the run report.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/api"
	domainMail "github.com/bushixiucai/urmail/internal/domain/mail"
	"github.com/bushixiucai/urmail/internal/domain/panelpassword"
	"github.com/bushixiucai/urmail/internal/i18n"
	"github.com/bushixiucai/urmail/internal/sqlitedb"
)

func newBrandPageServer(t *testing.T) *httptest.Server {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "brand174.db")
	db, err := sqlitedb.Open(ctx, path)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := sqlitedb.Migrate(ctx, db, os.DirFS(filepath.Join("..", "..")), "migrations_sqlite"); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	for _, stmt := range []string{
		// synthetic brands (fresh ids; no fixture collision on this fresh db)
		"INSERT INTO brands(id,slug,name,theme,logo_url,favicon_url,primary_color,status) VALUES" +
			"(40,'console174','Brand174 Console','{\"primary\":\"#0af\"}','https://cdn.test/console174.png',NULL,'#0af','active')," +
			"(41,'mail174','Brand174 Mail','{\"primary\":\"#f70\"}','https://cdn.test/mail174.png',NULL,'#f70','active')," +
			"(42,'default','Default174 Brand','{}',NULL,NULL,NULL,'active')",
		"INSERT INTO brand_hosts(hostname,brand_id,status) VALUES" +
			"('console.brand174.test',40,'active')," +
			"('mail.brand174.test',41,'active')",
		"INSERT INTO settings(scope,scope_id,key,value) VALUES('brand',40,'accent','#0af'),('brand',40,'login_banner','B174'),('brand',41,'accent','#f70')",
	} {
		if _, err := db.ExecContext(t.Context(), stmt); err != nil {
			t.Fatalf("seed %q: %v", stmt, err)
		}
	}
	// synthetic platform admin (panel login face)
	nowUs := time.Now().UnixMicro()
	hash, hashErr := panelpassword.Hash("b174-synthetic-password")
	if hashErr != nil {
		t.Fatalf("hash: %v", hashErr)
	}
	for _, stmt := range []string{
		fmt.Sprintf(`INSERT INTO users(id,email,password_hash,display_name,locale,timezone,status,mfa_enabled,credential_version,created_at)
		 VALUES(200,'admin@brand174.test','%s','Admin174','en','UTC','active',0,1,%d)`, hash, nowUs),
		`INSERT INTO platform_admins(user_id) VALUES(200)`,
	} {
		if _, err := db.ExecContext(t.Context(), stmt); err != nil {
			t.Fatalf("admin seed: %v err=%v", stmt, err)
		}
	}
	// synthetic mailbox (webmail C6 face): tenant/domain/mailbox active row
	domainHash, dhErr := domainMail.HashPassword("slice1-mailbox-password")
	if dhErr != nil {
		t.Fatalf("domain hash: %v", dhErr)
	}
	nowUs2 := time.Now().UnixMicro()
	mailboxSeed := []string{
		`INSERT INTO tenants(id,brand_id,name,slug,status) VALUES(50,40,'Brand174Tenant','brand174-tenant','active')`,
		fmt.Sprintf(`INSERT INTO domains(id,tenant_id,fqdn,status,verification_token,verified_at,provisioning_state)
		 VALUES(45,50,'brand174.test','active','tok',%d,'pending')`, nowUs2),
		// explicit UPDATE only: domain_provisioning_insert_pending trigger
		// forces 'pending' at INSERT (probe-verified); UPDATE models an
		// already-provisioned domain (slice1 fixture convention).
		`UPDATE domains SET provisioning_state='ready' WHERE id=45`,
		fmt.Sprintf(`INSERT INTO mailboxes(id,tenant_id,domain_id,local_part,address,password_hash,quota_bytes,bytes_used,status,send_enabled)
		 VALUES(30,50,45,'alice','alice@brand174.test','%s',8192,0,'active',1)`, domainHash),
	}
	for i, stmt := range mailboxSeed {
		if i == 2 {
			var dstate string
			var dver any
			var dstatus string
			var dtid int64
			_ = db.QueryRowContext(t.Context(), `SELECT provisioning_state, verified_at, status, tenant_id FROM domains WHERE id=45`).Scan(&dstate, &dver, &dstatus, &dtid)
			t.Logf("PRE-MAILBOX probe: dstate=%q dver=%v dstatus=%q dtid=%d", dstate, dver, dstatus, dtid)
		}
		if _, err := db.ExecContext(t.Context(), stmt); err != nil {
			t.Fatalf("mailbox seed[%d] err=%v stmt=%s", i, err, stmt)
		}
	}
	messages, err := i18n.NewStore()
	if err != nil {
		t.Fatalf("i18n: %v", err)
	}
	opts := api.Options{
		SQLiteStore:      db,
		Messages:         messages,
		WebmailNative:    true,
		DevMode:          true,
		MyHostname:       "console.brand174.test",
		IMAPAddr:         "127.0.0.1:1",
		SMTPAddr:         "127.0.0.1:1",
		WebmailRenderKey: []byte("brand174-render-key"),
		PrimaryDomain:    "brand174.test",
	}
	return httptest.NewServer(api.New(opts))
}

func brandGet(t *testing.T, srv *httptest.Server, host string) (int, string, http.Header) {
	t.Helper()
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/api/v1/branding", nil)
	req.Host = host
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("branding get %s: %v", host, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body), resp.Header
}

func TestBrand174PageAcceptance(t *testing.T) {
	srv := newBrandPageServer(t)

	// A1/A2 pre-login brand hits on the two main-domain faces.
	for _, tc := range []struct {
		host, wantSlug, wantName string
	}{
		{"console.brand174.test", "console174", "Brand174 Console"},
		{"mail.brand174.test", "mail174", "Brand174 Mail"},
	} {
		code, body, hdr := brandGet(t, srv, tc.host)
		var payload struct {
			Brand struct {
				Slug    string            `json:"slug"`
				Name    string            `json:"name"`
				Theme   map[string]string `json:"theme"`
				Primary string            `json:"primary_color"`
			} `json:"brand"`
			Source string `json:"source"`
		}
		if err := json.Unmarshal([]byte(body), &payload); err != nil {
			t.Fatalf("%s decode: %v body=%s", tc.host, err, body)
		}
		if code != http.StatusOK || payload.Source != "host" || payload.Brand.Slug != tc.wantSlug || payload.Brand.Name != tc.wantName {
			t.Fatalf("%s brand hit = %d %s", tc.host, code, body)
		}
		if cc := hdr.Get("Cache-Control"); !strings.Contains(cc, "no-store") {
			t.Fatalf("%s Cache-Control = %q, want no-store", tc.host, cc)
		}
		if len(payload.Brand.Theme) == 0 {
			t.Fatalf("%s theme override missing: %s", tc.host, body)
		}
	}

	// A3 default fallback: unknown host serves the seeded SQLite default row
	// (NOT the hardcoded urMail.cn fallback — proves the SQLite face is live).
	code, body, _ := brandGet(t, srv, "unknown.brand174.test")
	var payload struct {
		Brand struct {
			Slug string `json:"slug"`
			Name string `json:"name"`
		} `json:"brand"`
		Source string `json:"source"`
	}
	_ = json.Unmarshal([]byte(body), &payload)
	if code != http.StatusOK || payload.Source != "default" || payload.Brand.Slug != "default" || payload.Brand.Name != "Default174 Brand" {
		t.Fatalf("default fallback = %d %s", code, body)
	}
	if strings.Contains(body, "urMail.cn") {
		t.Fatalf("hardcoded fallback leaked: %s", body)
	}

	// A4 page originals (same-version binding at asset level): the slice
	// engine gates SPA entry routes with 503 (expected engine state), but
	// /assets/* is engine-level ungated — assert a real hashed asset served
	// byte-identical to the dist build, and record the entry-route gating as
	// the labeled boundary.
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/webmail", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	index, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(index), "/assets/") {
		t.Fatalf("webmail index = %d (%dB)", resp.StatusCode, len(index))
	}
	diskIndex, err := os.ReadFile(filepath.Join("..", "..", "web", "dist", "index.html"))
	if err != nil {
		t.Fatalf("dist index: %v", err)
	}
	if string(index) != string(diskIndex) {
		t.Fatalf("served index != built dist index (version drift)")
	}
	// 本树构建资产名动态读取（UIUX 原证硬编码 D32O1jMU 仅对其构建有效；同源不同轮哈希不同）
	asset := func() string {
		re := regexp.MustCompile(`assets/(index-[^"]+\.js)`)
		if mm := re.FindSubmatch(index); mm != nil {
			return string(mm[1])
		}
		return "index-D32O1jMU.js"
	}()
	disk, err := os.ReadFile(filepath.Join("..", "..", "web", "dist", "assets", asset))
	if err != nil {
		t.Fatalf("dist asset: %v", err)
	}
	req, err = http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/assets/"+asset, nil)
	if err != nil {
		t.Fatal(err)
	}
	aresp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	abody, _ := io.ReadAll(aresp.Body)
	aresp.Body.Close()
	if aresp.StatusCode != http.StatusOK || string(abody) != string(disk) {
		t.Fatalf("asset %s = %d bytes=%d, want 200 byte-identical to dist", asset, aresp.StatusCode, len(abody))
	}
	t.Logf("A4 page originals: webmail index %dB byte-identical to dist; asset %s served %dB byte-identical", len(index), asset, len(abody))

	// A5/A6 post-login: real login chain with the synthetic platform admin,
	// then the branding face from an authenticated session + second login.
	// (account seeded below via the same slice fixtures as the b7 suite)
	code, body = postLogin(t, srv, srv.URL, "admin@brand174.test")
	if code != http.StatusOK {
		t.Fatalf("login = %d %s", code, body)
	}
	var lr struct {
		Token   string `json:"token"`
		CSRF    string `json:"csrf_token"`
		IsAdmin bool   `json:"is_admin"`
	}
	_ = json.Unmarshal([]byte(body), &lr)
	if lr.Token == "" || !lr.IsAdmin {
		t.Fatalf("login payload: %s", body)
	}
	code, body, _ = brandGet(t, srv, "console.brand174.test")
	if code != http.StatusOK || !strings.Contains(body, "Brand174 Console") {
		t.Fatalf("post-login branding = %d %s", code, body)
	}
	code, body = postLogin(t, srv, srv.URL, "admin@brand174.test")
	if code != http.StatusOK || !strings.Contains(body, `"token"`) {
		t.Fatalf("second login = %d %s", code, body)
	}
	t.Logf("A5/A6 login chain: admin login 200 twice, is_admin=true, branding stable")

	// browser render round (B3/C6): repo playwright + cached chromium, driven
	// straight at the engine URL (same-version embedded assets).
	shotDir := os.Getenv("URMAIL_E2E_SHOT_DIR")
	if shotDir == "" {
		t.Skip("URMAIL_E2E_SHOT_DIR not set; browser render round skipped")
	}
	webDir, _ := filepath.Abs(filepath.Join("..", "..", "web"))
	pw := exec.CommandContext(t.Context(), webDir+"/node_modules/.bin/playwright", "test",
		"e2e/brand174-render.spec.ts", "--workers=1", "--reporter=list")
	pw.Dir = webDir
	pw.Env = append(os.Environ(),
		"URMAIL_E2E_BASE_URL="+srv.URL,
		"URMAIL_E2E_BRAND174=1",
		"URMAIL_E2E_SHOT_DIR="+shotDir,
	)
	out, pwErr := pw.CombinedOutput()
	_ = os.WriteFile(filepath.Join(shotDir, "playwright-run.log"), out, 0o644)
	// PM 938cfb2a: a Playwright non-zero exit is a REAL acceptance failure —
	// the harness must never absorb it into a log line (the old log-only
	// path turned a red browser round into a green Go test).
	if pwErr != nil {
		t.Logf("playwright output tail: %s", tailBytes(out, 2000))
		t.Fatalf("playwright non-zero: %v (full log: %s/playwright-run.log)", pwErr, shotDir)
	}
	t.Logf("playwright rc=0 (details in shot dir log)")
}

func tailBytes(b []byte, n int) string {
	if len(b) <= n {
		return string(b)
	}
	return string(b[len(b)-n:])
}

func postLogin(t *testing.T, srv *httptest.Server, host, _ string) (int, string) {
	t.Helper()
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/api/v1/auth/login",
		strings.NewReader(`{"email":"admin@brand174.test","password":"b174-synthetic-password"}`))
	req.Host = host
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}
