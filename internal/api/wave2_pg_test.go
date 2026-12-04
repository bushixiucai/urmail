package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgtype"
	"go.uber.org/zap"

	"github.com/bushixiucai/urmail/internal/agentd"
	"github.com/bushixiucai/urmail/internal/api/handlers"
	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/testdb"
	"github.com/bushixiucai/urmail/internal/webmail"
)

type fakeBackupAgent struct {
	op   string
	resp *agentd.Response
	err  error
}

func (f *fakeBackupAgent) Do(_ context.Context, op string, _ any) (*agentd.Response, error) {
	f.op = op
	return f.resp, f.err
}

func openWave2TestPools(t *testing.T) (*db.Pool, *db.Pool) {
	t.Helper()
	dsn := os.Getenv("URMAIL_TEST_DATABASE_URL")
	if dsn == "" {
		return testdb.OpenMigrated(t)
	}
	ctx := context.Background()
	appPool, err := db.OpenApp(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(appPool.Close)
	platformPool, err := db.OpenPlatform(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(platformPool.Close)
	return appPool, platformPool
}

func createWave2Session(t *testing.T, platform *db.Pool, userID int64, tenantID pgtype.Int8, token, csrf string) {
	t.Helper()
	ctx := isolation.WithScope(context.Background(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	_, err := platform.Exec(ctx, `
		INSERT INTO sessions (id, user_id, tenant_id, csrf_token, expires_at, credential_version, origin_host)
		SELECT $1, u.id, $2, $3, now() + interval '1 hour', u.credential_version, ''
		FROM users u WHERE u.id = $4`,
		middleware.HashSessionToken(token), tenantID, csrf, userID,
	)
	if err != nil {
		t.Fatalf("insert session: %v", err)
	}
}

func TestPlatformImpersonationAndBackupPG(t *testing.T) {
	appPool, platformPool := openWave2TestPools(t)
	ctx := context.Background()
	sfx := fmt.Sprintf("%d", time.Now().UnixNano())

	var brandID, adminID, regularID, homeTenantID, targetTenantID, domainID int64
	if err := platformPool.QueryRow(ctx, `INSERT INTO brands(slug, name) VALUES($1, 'Wave2') RETURNING id`, "wave2-"+sfx).Scan(&brandID); err != nil {
		t.Fatal(err)
	}
	if err := platformPool.QueryRow(ctx, `INSERT INTO users(email, password_hash) VALUES($1, 'unused') RETURNING id`, "admin-"+sfx+"@wave2.test").Scan(&adminID); err != nil {
		t.Fatal(err)
	}
	if err := platformPool.QueryRow(ctx, `INSERT INTO users(email, password_hash) VALUES($1, 'unused') RETURNING id`, "user-"+sfx+"@wave2.test").Scan(&regularID); err != nil {
		t.Fatal(err)
	}
	if _, err := platformPool.Exec(ctx, `INSERT INTO platform_admins(user_id) VALUES($1)`, adminID); err != nil {
		t.Fatal(err)
	}
	if err := platformPool.QueryRow(ctx, `INSERT INTO tenants(brand_id, name, slug, status) VALUES($1, 'Home Co', $2, 'active') RETURNING id`, brandID, "home-"+sfx).Scan(&homeTenantID); err != nil {
		t.Fatal(err)
	}
	if err := platformPool.QueryRow(ctx, `INSERT INTO tenants(brand_id, name, slug, status) VALUES($1, 'Target Co', $2, 'active') RETURNING id`, brandID, "target-"+sfx).Scan(&targetTenantID); err != nil {
		t.Fatal(err)
	}
	if _, err := platformPool.Exec(ctx, `INSERT INTO user_tenant_roles(user_id, tenant_id, role) VALUES($1, $2, 'owner')`, adminID, homeTenantID); err != nil {
		t.Fatal(err)
	}
	if _, err := platformPool.Exec(ctx, `INSERT INTO user_tenant_roles(user_id, tenant_id, role) VALUES($1, $2, 'owner')`, regularID, homeTenantID); err != nil {
		t.Fatal(err)
	}
	targetDomain := "target-" + sfx + ".example"
	if err := platformPool.QueryRow(ctx, `INSERT INTO domains(tenant_id, fqdn, status) VALUES($1, $2, 'active') RETURNING id`, targetTenantID, targetDomain).Scan(&domainID); err != nil {
		t.Fatal(err)
	}
	runUID := "run-w2-" + sfx
	if _, err := platformPool.Exec(ctx, `INSERT INTO backup_runs(run_uid, state, scope, bytes, duration_ms, manifest_name, offsite_uri, offsite_state) VALUES($1, 'success', 'complete', 4096, 1200, 'm1.json', 's3://b/m1', 'uploaded')`, runUID); err != nil {
		t.Fatal(err)
	}

	adminToken := "admin-wave2-token-" + sfx
	adminCSRF := "admin-wave2-csrf-" + sfx
	createWave2Session(t, platformPool, adminID, pgtype.Int8{Int64: homeTenantID, Valid: true}, adminToken, adminCSRF)

	userToken := "user-wave2-token-" + sfx
	userCSRF := "user-wave2-csrf-" + sfx
	createWave2Session(t, platformPool, regularID, pgtype.Int8{Int64: homeTenantID, Valid: true}, userToken, userCSRF)

	agent := &fakeBackupAgent{resp: &agentd.Response{OK: true, Stdout: "backup queued in internal scheduler"}}
	engine := New(Options{
		DevMode:           true,
		AppPool:           appPool,
		PlatformPool:      platformPool,
		Audit:             db.Querier(platformPool),
		Logger:            zap.NewNop(),
		DNSAuthorityAgent: agent,
	})

	doReq := func(method, path, token, csrf string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequestWithContext(context.Background(), method, path, &buf)
		req.Header.Set("Authorization", "Bearer "+token)
		if csrf != "" {
			req.Header.Set("X-CSRF-Token", csrf)
			req.AddCookie(&http.Cookie{Name: "urmail_csrf", Value: csrf})
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		return w
	}

	// Non-admin is rejected with 403.
	if w := doReq(http.MethodPost, fmt.Sprintf("/api/v1/platform/tenants/%d/assume", targetTenantID), userToken, userCSRF, map[string]string{"reason": "nope"}); w.Code != http.StatusForbidden {
		t.Fatalf("non-admin assume expected 403, got %d: %s", w.Code, w.Body.String())
	}
	if w := doReq(http.MethodGet, "/api/v1/platform/backup/runs", userToken, "", nil); w.Code != http.StatusForbidden {
		t.Fatalf("non-admin backup runs expected 403, got %d: %s", w.Code, w.Body.String())
	}

	// Missing tenant returns 404.
	if w := doReq(http.MethodPost, "/api/v1/platform/tenants/999999/assume", adminToken, adminCSRF, nil); w.Code != http.StatusNotFound {
		t.Fatalf("missing tenant expected 404, got %d: %s", w.Code, w.Body.String())
	}

	// Admin assumes unrelated target tenant.
	w := doReq(http.MethodPost, fmt.Sprintf("/api/v1/platform/tenants/%d/assume", targetTenantID), adminToken, adminCSRF, map[string]string{"reason": "investigate ticket"})
	if w.Code != http.StatusOK {
		t.Fatalf("assume expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var assumeResp struct {
		Status     string `json:"status"`
		TenantID   int64  `json:"tenant_id"`
		TenantName string `json:"tenant_name"`
		TenantSlug string `json:"tenant_slug"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &assumeResp); err != nil {
		t.Fatal(err)
	}
	if assumeResp.TenantID != targetTenantID || assumeResp.TenantSlug != "target-"+sfx {
		t.Fatalf("unexpected assume response: %+v", assumeResp)
	}

	// Subsequent TenantTx request sees target tenant's domain under RLS!
	w = doReq(http.MethodGet, "/api/v1/domains", adminToken, "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("assumed GET /domains expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if !bytes.Contains(w.Body.Bytes(), []byte(targetDomain)) {
		t.Fatalf("expected target tenant domain in response, got %s", w.Body.String())
	}

	// Exit assume restores home tenant.
	w = doReq(http.MethodPost, "/api/v1/platform/tenants/assume/exit", adminToken, adminCSRF, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("assume exit expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var exitResp struct {
		Status   string `json:"status"`
		TenantID *int64 `json:"tenant_id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &exitResp); err != nil {
		t.Fatal(err)
	}
	if exitResp.TenantID == nil || *exitResp.TenantID != homeTenantID {
		t.Fatalf("expected restored tenant %d, got %+v", homeTenantID, exitResp)
	}

	// Verify immutable audit logs were written.
	var assumeCount, exitCount int
	if err := platformPool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action='platform.tenant.assume' AND actor_user_id=$1 AND tenant_id=$2`, adminID, targetTenantID).Scan(&assumeCount); err != nil {
		t.Fatal(err)
	}
	if err := platformPool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action='platform.tenant.assume_exit' AND actor_user_id=$1`, adminID).Scan(&exitCount); err != nil {
		t.Fatal(err)
	}
	if assumeCount != 1 || exitCount != 1 {
		t.Fatalf("expected assume=1 exit=1 audit logs, got assume=%d exit=%d", assumeCount, exitCount)
	}

	// Backup runs history & trigger.
	w = doReq(http.MethodGet, "/api/v1/platform/backup/runs", adminToken, "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("backup runs expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if !bytes.Contains(w.Body.Bytes(), []byte(runUID)) {
		t.Fatalf("expected %s in backup runs, got %s", runUID, w.Body.String())
	}
	w = doReq(http.MethodPost, "/api/v1/platform/backup/trigger", adminToken, adminCSRF, nil)
	if w.Code != http.StatusAccepted || agent.op != agentd.OpBackupLocalCreate {
		t.Fatalf("backup trigger expected 202 + %s, got %d (%s): %s", agentd.OpBackupLocalCreate, w.Code, agent.op, w.Body.String())
	}
}

func TestMailboxSnoozeScheduleAndLabelsEnrichmentPG(t *testing.T) {
	_, platformPool := openWave2TestPools(t)
	ctx := context.Background()
	sfx := fmt.Sprintf("%d", time.Now().UnixNano())

	var brandID, tenantID, domainID, mailboxID int64
	if err := platformPool.QueryRow(ctx, `INSERT INTO brands(slug, name) VALUES($1, 'MBWave2') RETURNING id`, "mbw2-"+sfx).Scan(&brandID); err != nil {
		t.Fatal(err)
	}
	if err := platformPool.QueryRow(ctx, `INSERT INTO tenants(brand_id, name, slug, status) VALUES($1, 'MB Co', $2, 'active') RETURNING id`, brandID, "mbco-"+sfx).Scan(&tenantID); err != nil {
		t.Fatal(err)
	}
	if err := platformPool.QueryRow(ctx, `INSERT INTO domains(tenant_id, fqdn, status) VALUES($1, $2, 'active') RETURNING id`, tenantID, "mb-"+sfx+".example").Scan(&domainID); err != nil {
		t.Fatal(err)
	}
	if err := platformPool.QueryRow(ctx, `INSERT INTO mailboxes(tenant_id, domain_id, local_part, address, password_hash, status) VALUES($1, $2, 'alice', $3, 'hash', 'active') RETURNING id`, tenantID, domainID, "alice@mb-"+sfx+".example").Scan(&mailboxID); err != nil {
		t.Fatal(err)
	}

	// Seed conversation index + snooze + scheduled send + label.
	if _, err := platformPool.Exec(ctx, `INSERT INTO mailbox_conversation_folders(tenant_id, mailbox_id, folder, uid_validity) VALUES($1, $2, 'Snoozed', 100), ($1, $2, 'Drafts', 200)`, tenantID, mailboxID); err != nil {
		t.Fatal(err)
	}
	if _, err := platformPool.Exec(ctx, `INSERT INTO mailbox_conversation_messages(tenant_id, mailbox_id, folder, uid_validity, uid, conversation_id, arrival_date, subject, sender, size_bytes, flags, message_id, reply_ids) VALUES($1, $2, 'Snoozed', 100, 10, 'c1', now(), 'Quarterly Report', 'Bob <bob@example.com>', 100, '{}', '<m1>', '{}'), ($1, $2, 'Drafts', 200, 20, 'c2', now(), 'Scheduled Hello', 'alice@mb-wave2.example', 100, '{}', '<m2>', '{}')`, tenantID, mailboxID); err != nil {
		t.Fatal(err)
	}
	if _, err := platformPool.Exec(ctx, `INSERT INTO snoozes(tenant_id, mailbox_id, folder, uid, uid_validity, snooze_until, status) VALUES($1, $2, 'Snoozed', 10, 100, now() + interval '1 day', 'pending'), ($1, $2, 'Snoozed', 11, 100, now() + interval '2 days', 'pending')`, tenantID, mailboxID); err != nil {
		t.Fatal(err)
	}
	var schedID int64
	if err := platformPool.QueryRow(ctx, `INSERT INTO mailbox_scheduled_sends(tenant_id, mailbox_id, draft_folder, draft_uid, draft_uidvalidity, send_at, next_attempt_at, status, smtp_secret, idempotency_key, request_hash) VALUES($1, $2, 'Drafts', 20, 200, now() + interval '2 hours', now() + interval '2 hours', 'pending', 'sec', 'idem-wave2-12345678', 'hash') RETURNING id`, tenantID, mailboxID).Scan(&schedID); err != nil {
		t.Fatal(err)
	}
	var labelID int64
	if err := platformPool.QueryRow(ctx, `INSERT INTO labels(tenant_id, mailbox_id, name, color_idx, sort) VALUES($1, $2, 'VIP', 1, 0) RETURNING id`, tenantID, mailboxID).Scan(&labelID); err != nil {
		t.Fatal(err)
	}

	h := &handlers.MailboxNativeHandler{Enabled: true, Pool: platformPool}
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, webmail.Session{TenantID: tenantID, MailboxID: mailboxID, Address: "alice@mb-wave2.example"})
		c.Next()
	})
	r.GET("/snoozes", h.ListMailboxSnoozes)
	r.GET("/scheduled-sends", h.ListScheduledSends)
	r.PATCH("/scheduled-sends/:id", h.RescheduleScheduledSend)
	r.PATCH("/labels/:id", h.UpdateMailboxLabel)

	// 1. ListMailboxSnoozes enriched + fallback.
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(ctx, http.MethodGet, "/snoozes", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("snoozes expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var snoozeResp struct {
		Snoozes []struct {
			UID       int64  `json:"uid"`
			Subject   string `json:"subject"`
			FromName  string `json:"from_name"`
			FromEmail string `json:"from_email"`
		} `json:"snoozes"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &snoozeResp); err != nil || len(snoozeResp.Snoozes) != 2 {
		t.Fatalf("unexpected snooze resp: %v %s", err, w.Body.String())
	}
	if snoozeResp.Snoozes[0].Subject != "Quarterly Report" || snoozeResp.Snoozes[0].FromName != "Bob" || snoozeResp.Snoozes[0].FromEmail != "bob@example.com" {
		t.Fatalf("expected enriched snooze[0], got %+v", snoozeResp.Snoozes[0])
	}
	if snoozeResp.Snoozes[1].Subject != "" || snoozeResp.Snoozes[1].FromEmail != "" {
		t.Fatalf("expected empty fallback for snooze[1], got %+v", snoozeResp.Snoozes[1])
	}

	// 2. ListScheduledSends enriched + PATCH reschedule.
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(ctx, http.MethodGet, "/scheduled-sends", nil))
	if w.Code != http.StatusOK || !bytes.Contains(w.Body.Bytes(), []byte("Scheduled Hello")) || !bytes.Contains(w.Body.Bytes(), []byte(`"to_addrs":[]`)) {
		t.Fatalf("unexpected scheduled-sends list: %d %s", w.Code, w.Body.String())
	}
	// Past timestamp rejected with 400.
	pastBody := bytes.NewBufferString(`{"send_at":"2020-01-01T00:00:00Z"}`)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(ctx, http.MethodPatch, fmt.Sprintf("/scheduled-sends/%d", schedID), pastBody))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("past reschedule expected 400, got %d: %s", w.Code, w.Body.String())
	}
	// Future timestamp succeeds.
	future := time.Now().UTC().Add(5 * time.Hour).Format(time.RFC3339)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(ctx, http.MethodPatch, fmt.Sprintf("/scheduled-sends/%d", schedID), bytes.NewBufferString(fmt.Sprintf(`{"send_at":%q}`, future))))
	if w.Code != http.StatusOK {
		t.Fatalf("future reschedule expected 200, got %d: %s", w.Code, w.Body.String())
	}

	// 3. Partial PATCH /labels/:id (recolor only, then rename only).
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(ctx, http.MethodPatch, fmt.Sprintf("/labels/%d", labelID), bytes.NewBufferString(`{"color_idx":5}`)))
	if w.Code != http.StatusOK || !bytes.Contains(w.Body.Bytes(), []byte(`"name":"VIP"`)) || !bytes.Contains(w.Body.Bytes(), []byte(`"color_idx":5`)) {
		t.Fatalf("recolor-only label patch failed: %d %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(ctx, http.MethodPatch, fmt.Sprintf("/labels/%d", labelID), bytes.NewBufferString(`{"name":"Important"}`)))
	if w.Code != http.StatusOK || !bytes.Contains(w.Body.Bytes(), []byte(`"name":"Important"`)) || !bytes.Contains(w.Body.Bytes(), []byte(`"color_idx":5`)) {
		t.Fatalf("rename-only label patch failed: %d %s", w.Code, w.Body.String())
	}

	// Keep store import used.
	_ = store.New(platformPool.Pool)
}
