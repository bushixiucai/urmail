package pipeline

import (
	"encoding/json"
	"testing"

	"github.com/jackc/pgx/v5"
	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/webmail"
)

func TestDeliveryIdempotencyByMailboxFolderUIDValidityUID(t *testing.T) {
	f := newFixture(t)
	f.installApp("afterapp", []string{"mail:read"}, map[string][]string{
		plugingo.ProviderAfterStore: {`{"id":"cb","label_key":"after.cb"}`},
	})
	f.enableStages("afterapp", nil, StageAfterStore)
	f.access.grant("afterapp", f.m1, "mail:read")
	f.installRuleApp("rules")
	f.installScanner(FailOpen, false)
	if _, err := f.saveRule(f.m1, bigRule()); err != nil {
		t.Fatal(err)
	}

	const sharedMsgID = "<same-id@spoofed.example>"
	enqueue := func(folder string, uidValidity, uid uint32) {
		t.Helper()
		arr := Arrival{
			TenantID:    testTenant,
			MailboxID:   f.m1,
			Email:       "m1@pipe.test",
			Folder:      folder,
			UIDValidity: uidValidity,
			Message: webmail.MessageSummary{
				UID:            uid,
				MessageID:      sharedMsgID,
				Subject:        "hello",
				HasAttachments: true,
			},
		}
		if err := tenantTx(f.ctx, f.platform, testTenant, func(tx pgx.Tx) error {
			return f.svc.Enqueuer().EnqueueArrival(f.ctx, tx, arr)
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Same delivery enqueued twice -> deduplicated (exact same mailbox, folder, uidValidity, uid).
	enqueue("INBOX", 7, 101)
	enqueue("INBOX", 7, 101)
	// Different UID with identical Message-ID -> must NOT be deduplicated.
	enqueue("INBOX", 7, 102)
	// Different UIDVALIDITY with identical Message-ID & UID -> must NOT be deduplicated.
	enqueue("INBOX", 8, 101)
	// Different folder with identical Message-ID, UIDVALIDITY, UID -> must NOT be deduplicated.
	enqueue("Archive", 7, 101)

	var afterCount, ruleCount, scanCount int
	if err := f.platform.QueryRow(f.ctx, `SELECT count(*) FROM integration.pipeline_tasks WHERE kind=$1`, KindAfterStore).Scan(&afterCount); err != nil {
		t.Fatal(err)
	}
	if err := f.platform.QueryRow(f.ctx, `SELECT count(*) FROM integration.pipeline_tasks WHERE kind=$1`, KindRuleEval).Scan(&ruleCount); err != nil {
		t.Fatal(err)
	}
	if err := f.platform.QueryRow(f.ctx, `SELECT count(*) FROM integration.pipeline_tasks WHERE kind=$1`, KindAttachmentScan).Scan(&scanCount); err != nil {
		t.Fatal(err)
	}
	if afterCount != 4 || ruleCount != 4 || scanCount != 4 {
		t.Fatalf("expected 4 distinct deliveries for each stage (after=%d rule=%d scan=%d)", afterCount, ruleCount, scanCount)
	}

	// Verify original RFC Message-ID is preserved in the payload delivered to apps.
	var raw json.RawMessage
	if err := f.platform.QueryRow(f.ctx, `SELECT payload FROM integration.pipeline_tasks WHERE kind=$1 LIMIT 1`, KindAfterStore).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var tm TaskMessage
	if err := json.Unmarshal(raw, &tm); err != nil {
		t.Fatal(err)
	}
	if tm.MessageID != sharedMsgID {
		t.Fatalf("app payload MessageID = %q, want %q", tm.MessageID, sharedMsgID)
	}
	_ = plugingo.ProviderAfterStore
}
