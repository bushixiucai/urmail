package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/handlers"
	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/testdb"
	"github.com/bushixiucai/urmail/internal/webmail"
)

func TestMailboxSnoozeScheduleAndLabelsEnrichmentPG(t *testing.T) {
	platformPool, _ := testdb.OpenMigrated(t)
	ctx := context.Background()
	sfx := fmt.Sprintf("%d", time.Now().UnixNano())

	var brandID, tenantID, domainID, mailboxID int64
	if err := platformPool.QueryRow(ctx, `INSERT INTO brands(slug, name) VALUES($1, 'MBWave2') RETURNING id`, "mbw2-"+sfx).Scan(&brandID); err != nil {
		t.Fatal(err)
	}
	if err := platformPool.QueryRow(ctx, `INSERT INTO tenants(brand_id, name, slug, status) VALUES($1, 'MB Co', $2, 'active') RETURNING id`, brandID, "mbco-"+sfx).Scan(&tenantID); err != nil {
		t.Fatal(err)
	}
	if err := platformPool.QueryRow(ctx, `INSERT INTO domains(tenant_id, fqdn, verification_token, status, verified_at) VALUES($1, $2, $3, 'active', now()) RETURNING id`, tenantID, "mb-"+sfx+".example", "tok-mb-"+sfx).Scan(&domainID); err != nil {
		t.Fatal(err)
	}
	if err := platformPool.QueryRow(ctx, `INSERT INTO mailboxes(tenant_id, domain_id, local_part, address, password_hash, quota_bytes, status) VALUES($1, $2, 'alice', $3, 'hash', 1048576, 'active') RETURNING id`, tenantID, domainID, "alice@mb-"+sfx+".example").Scan(&mailboxID); err != nil {
		t.Fatal(err)
	}

	// Seed mailbox-owned rows in the same scope used by the reader.
	tx, err := platformPool.MailboxTx(ctx, tenantID, mailboxID)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `INSERT INTO mailbox_conversation_folders(tenant_id, mailbox_id, folder, uid_validity, guid, uid_next, message_count, highest_modseq, revision, indexed_at, enabled)
		VALUES($1, $2, 'Snoozed', 100, 'snooze-fixture', 12, 1, 1, 1, now(), true), ($1, $2, 'Drafts', 200, 'draft-fixture', 21, 1, 1, 1, now(), true)`, tenantID, mailboxID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO mailbox_conversation_messages(tenant_id, mailbox_id, folder, uid_validity, uid, conversation_id, arrival_date, subject, sender, size_bytes, flags, message_id, reply_ids) VALUES($1, $2, 'Snoozed', 100, 10, 'c1', now(), 'Quarterly Report', 'Bob <bob@example.com>', 100, '{}', '<m1>', '{}'), ($1, $2, 'Drafts', 200, 20, 'c2', now(), 'Scheduled Hello', 'alice@mb-wave2.example', 100, '{}', '<m2>', '{}')`, tenantID, mailboxID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO snoozes(tenant_id, mailbox_id, folder, uid, uid_validity, snooze_until, status) VALUES($1, $2, 'Snoozed', 10, 100, now() + interval '1 day', 'pending'), ($1, $2, 'Snoozed', 11, 100, now() + interval '2 days', 'pending')`, tenantID, mailboxID); err != nil {
		t.Fatal(err)
	}
	var schedID int64
	if err := tx.QueryRow(ctx, `INSERT INTO mailbox_scheduled_sends(tenant_id, mailbox_id, draft_folder, draft_uid, draft_uidvalidity, send_at, next_attempt_at, status, smtp_secret, idempotency_key, request_hash) VALUES($1, $2, 'Drafts', 20, 200, now() + interval '2 hours', now() + interval '2 hours', 'pending', 'sec', 'idem-wave2-12345678', 'hash') RETURNING id`, tenantID, mailboxID).Scan(&schedID); err != nil {
		t.Fatal(err)
	}
	var labelID int64
	if err := tx.QueryRow(ctx, `INSERT INTO labels(tenant_id, mailbox_id, name, color_idx, sort) VALUES($1, $2, 'VIP', 1, 0) RETURNING id`, tenantID, mailboxID).Scan(&labelID); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	nativeStore := handlers.StoreMailboxNative{Q: store.New(platformPool.Pool)}
	h := &handlers.MailboxNativeHandler{Enabled: true, Pool: platformPool, Auth: nativeStore, Sessions: nativeStore}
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

}
