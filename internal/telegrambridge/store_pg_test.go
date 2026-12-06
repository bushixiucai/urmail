package telegrambridge

import (
	"context"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/testdb"
)

// TestStoreGetOpsStatus verifies GetOpsStatus against a real migrated PostgreSQL
// schema, both on an empty database and with seeded operational data.
// Skipped automatically when URMAIL_TEST_DATABASE_URL is not set.
func TestStoreGetOpsStatus(t *testing.T) {
	platform, app := testdb.OpenMigrated(t)
	ctx := context.Background()
	fixedNow := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	store := &Store{
		AppPool:      app,
		PlatformPool: platform,
		Now:          func() time.Time { return fixedNow },
	}

	// 1. Freshly migrated DB (no backup_runs, tls_certificates, delivery_events, etc.)
	emptyStatus, err := store.GetOpsStatus(ctx)
	if err != nil {
		t.Fatalf("GetOpsStatus on empty db: %v", err)
	}
	if got := emptyStatus["last_backup_status"]; got != "none" {
		t.Fatalf("empty last_backup_status = %v, want none", got)
	}

	baseDomains := emptyStatus["domains"].(int64)
	baseMailboxes := emptyStatus["mailboxes"].(int64)
	baseAliases := emptyStatus["aliases"].(int64)
	baseAdmins := emptyStatus["admins"].(int64)
	baseBindings := emptyStatus["tg_bindings"].(int64)

	// 2. Seed representative rows across all queried tables.
	var brandID, tenantID, domainID, mailboxID1, mailboxID2, userID int64
	if err := platform.QueryRow(ctx, `INSERT INTO brands(slug, name) VALUES('tg-ops-test', 'TG Ops') RETURNING id`).Scan(&brandID); err != nil {
		t.Fatalf("insert brand: %v", err)
	}
	if err := platform.QueryRow(ctx, `INSERT INTO tenants(brand_id, name, slug, status) VALUES($1, 'TG Ops', 'tg-ops-test', 'active') RETURNING id`, brandID).Scan(&tenantID); err != nil {
		t.Fatalf("insert tenant: %v", err)
	}
	if err := platform.QueryRow(ctx, `INSERT INTO public.domains(tenant_id, fqdn, status, verification_token, verified_at) VALUES($1, 'ops.example.test', 'active', 'tok', now()) RETURNING id`, tenantID).Scan(&domainID); err != nil {
		t.Fatalf("insert domain: %v", err)
	}
	if err := platform.QueryRow(ctx, `INSERT INTO public.mailboxes(tenant_id, domain_id, local_part, address, password_hash, quota_bytes, bytes_used, status) VALUES($1, $2, 'alice', 'alice@ops.example.test', 'hash', -1, 1024, 'active') RETURNING id`, tenantID, domainID).Scan(&mailboxID1); err != nil {
		t.Fatalf("insert mailbox 1: %v", err)
	}
	if err := platform.QueryRow(ctx, `INSERT INTO public.mailboxes(tenant_id, domain_id, local_part, address, password_hash, quota_bytes, bytes_used, status) VALUES($1, $2, 'bob', 'bob@ops.example.test', 'hash', 2048, 512, 'active') RETURNING id`, tenantID, domainID).Scan(&mailboxID2); err != nil {
		t.Fatalf("insert mailbox 2: %v", err)
	}
	if _, err := platform.Exec(ctx, `INSERT INTO public.mailbox_aliases(tenant_id, domain_id, local_part, target, kind, active) VALUES($1, $2, 'info', 'alice@ops.example.test', 'alias', true)`, tenantID, domainID); err != nil {
		t.Fatalf("insert alias: %v", err)
	}
	if err := platform.QueryRow(ctx, `INSERT INTO public.users(email, password_hash, status) VALUES('ops-admin@ops.example.test', 'hash', 'active') RETURNING id`).Scan(&userID); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	if _, err := platform.Exec(ctx, `INSERT INTO integration.telegram_mailbox_bindings(tenant_id, mailbox_id, mailbox_address, telegram_chat_id, telegram_user_id) VALUES($1, $2, 'alice@ops.example.test', 10001, 10001)`, tenantID, mailboxID1); err != nil {
		t.Fatalf("insert telegram_mailbox_bindings: %v", err)
	}
	if _, err := platform.Exec(ctx, `INSERT INTO integration.outbox_events(tenant_id, event_type, payload, status) VALUES($1, 'test.pending', '{}'::jsonb, 'pending'), ($1, 'test.failed', '{}'::jsonb, 'failed')`, tenantID); err != nil {
		t.Fatalf("insert outbox_events: %v", err)
	}
	if _, err := platform.Exec(ctx, `INSERT INTO public.backup_runs(run_uid, state, offsite_state, finished_at, bytes, duration_ms) VALUES('run-ops-0001', 'success', 'uploaded', now(), 4096, 1500)`); err != nil {
		t.Fatalf("insert backup_runs: %v", err)
	}
	if _, err := platform.Exec(ctx, `
		INSERT INTO public.delivery_events(tenant_id, instance, queue_id, lifecycle_id, recipient, status, occurred_at)
		VALUES
			($1, 'postfix', 'Q1', 'L1', 'r1@example.net', 'sent', now() - interval '1 hour'),
			($1, 'postfix', 'Q2', 'L2', 'r2@example.net', 'deferred', now() - interval '2 hours'),
			($1, 'postfix', 'Q3', 'L3', 'r3@example.net', 'bounced', now() - interval '3 hours')
	`, tenantID); err != nil {
		t.Fatalf("insert delivery_events: %v", err)
	}
	if _, err := platform.Exec(ctx, `
		INSERT INTO public.tls_certificates(tenant_id, name, usage, primary_domain, status, not_after, last_error)
		VALUES
			($1, 'cert-ok', 'mail', 'mail.ops.example.test', 'active', now() + interval '5 days', ''),
			($1, 'cert-err', 'web', 'web.ops.example.test', 'error', now() + interval '60 days', 'acme failed')
	`, tenantID); err != nil {
		t.Fatalf("insert tls_certificates: %v", err)
	}

	status, err := store.GetOpsStatus(ctx)
	if err != nil {
		t.Fatalf("GetOpsStatus on seeded db: %v", err)
	}

	if got := status["domains"].(int64); got != baseDomains+1 {
		t.Errorf("domains = %d, want %d", got, baseDomains+1)
	}
	if got := status["mailboxes"].(int64); got != baseMailboxes+2 {
		t.Errorf("mailboxes = %d, want %d", got, baseMailboxes+2)
	}
	if got := status["aliases"].(int64); got != baseAliases+1 {
		t.Errorf("aliases = %d, want %d", got, baseAliases+1)
	}
	if got := status["admins"].(int64); got != baseAdmins+1 {
		t.Errorf("admins = %d, want %d", got, baseAdmins+1)
	}
	if got := status["tg_bindings"].(int64); got != baseBindings+1 {
		t.Errorf("tg_bindings = %d, want %d", got, baseBindings+1)
	}
	if got := status["mailbox_storage_bytes"].(int64); got < 1536 {
		t.Errorf("mailbox_storage_bytes = %d, want >= 1536", got)
	}
	// quota_bytes = -1 (unlimited) must not be summed as -1; only positive quotas (2048) count.
	if got := status["mailbox_quota_bytes"].(int64); got < 2048 {
		t.Errorf("mailbox_quota_bytes = %d, want >= 2048", got)
	}
	if got := status["outbox_pending"].(int64); got != 1 {
		t.Errorf("outbox_pending = %d, want 1", got)
	}
	if got := status["outbox_failed"].(int64); got != 1 {
		t.Errorf("outbox_failed = %d, want 1", got)
	}
	if got := status["last_backup_status"]; got != "success (uploaded)" {
		t.Errorf("last_backup_status = %v, want success (uploaded)", got)
	}
	if got := status["last_backup_bytes"].(int64); got != 4096 {
		t.Errorf("last_backup_bytes = %d, want 4096", got)
	}
	if got := status["last_backup_duration_ms"].(int64); got != 1500 {
		t.Errorf("last_backup_duration_ms = %d, want 1500", got)
	}

	delivery := status["delivery_24h"].(map[string]int64)
	if delivery["sent"] != 1 || delivery["deferred"] != 1 || delivery["bounced"] != 1 {
		t.Errorf("delivery_24h = %+v, want sent=1 deferred=1 bounced=1", delivery)
	}

	tls := status["tls_certs"].(map[string]any)
	if tls["total"].(int64) != 2 || tls["expiring_soon"].(int64) != 1 || tls["error_count"].(int64) != 1 {
		t.Errorf("tls_certs = %+v, want total=2 expiring_soon=1 error_count=1", tls)
	}
}
