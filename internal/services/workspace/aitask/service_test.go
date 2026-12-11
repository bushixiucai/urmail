package aitask

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/testdb"
)

type testProvider struct {
	res       Resolution
	reply     Receipt
	onExecute func()
	calls     atomic.Int32
	fail      bool
}

func (p *testProvider) Resolve(context.Context, Owner, string, string, int) (Resolution, error) {
	return p.res, nil
}
func (p *testProvider) Execute(context.Context, Owner, string, string, string, Resolution, Input) (Receipt, error) {
	p.calls.Add(1)
	if p.onExecute != nil {
		p.onExecute()
	}
	if p.fail {
		return Receipt{}, errors.New("provider reply lost")
	}
	return p.reply, nil
}
func (p *testProvider) Reconcile(context.Context, Owner, string, string, string) (Receipt, error) {
	return p.reply, nil
}

func TestTaskLifecyclePG(t *testing.T) {
	ctx := context.Background()
	dsn := testdb.New(t)
	testdb.MigrateTo(t, dsn, 178)
	testdb.MigrateTo(t, dsn, 215)
	pool, err := db.OpenPlatform(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err = pool.Exec(ctx, `INSERT INTO brands(slug,name) VALUES('fixture','Fixture'); INSERT INTO tenants(brand_id,name,slug,status) VALUES(1,'Fixture','fixture','active')`); err != nil {
		t.Fatal(err)
	}
	var mailboxID int64
	err = pool.QueryRow(ctx, `WITH domain AS (INSERT INTO public.domains(tenant_id,fqdn,mode,status,verification_token,verified_at) VALUES(1,'ai.example','delegated','active','t',now()) RETURNING id)
	INSERT INTO public.mailboxes(tenant_id,domain_id,local_part,address,password_hash) SELECT 1,id,'member','member@ai.example','x' FROM domain RETURNING id`).Scan(&mailboxID)
	if err != nil {
		t.Fatal(err)
	}
	who := Owner{TenantID: 1, MailboxID: mailboxID}
	p := &testProvider{res: Resolution{Locality: Cloud, Payer: Company, ConfigRevision: "rev1", MaxTokens: 10, MaxCostMicros: 5, CostKnown: true}, reply: Receipt{Status: "completed", Result: json.RawMessage(`{"bullets":["first"]}`), Tokens: 4, CostMicros: 2}}
	s := New(pool, p, func(context.Context, Owner, string, string, *Message) (bool, error) { return true, nil })
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.SetDefaultProvider(ctx, Summary, "test-provider"))
	must(s.SetBudget(ctx, who, Budget{Calls: 1, Tokens: 10, CostMicros: 5}))
	msg := Message{Source: "imap", Account: "native", Folder: "INBOX", NativeID: "12", Version: "100"}
	req := RunRequest{Owner: who, Task: Summary, Message: &msg, Input: Input{Body: "mail body"}}
	if _, err = s.Run(ctx, req); !errors.Is(err, ErrConsent) {
		t.Fatalf("new cloud consent: %v", err)
	}
	must(s.SetCloudConsent(ctx, who, "test-provider", true))
	started, release := make(chan struct{}), make(chan struct{})
	p.onExecute = func() { close(started); <-release }
	type runResult struct {
		out Outcome
		err error
	}
	done := make(chan runResult, 1)
	go func() { o, e := s.Run(ctx, req); done <- runResult{o, e} }()
	select {
	case <-started:
	case e := <-done:
		t.Fatalf("execution failed %#v", e)
	case <-time.After(10 * time.Second):
		t.Fatal("provider not entered")
	}
	joined, err := s.Run(ctx, req)
	must(err)
	if joined.Status != "reserved" {
		t.Fatal(joined)
	}
	close(release)
	first := <-done
	must(first.err)
	p.onExecute = nil
	if p.calls.Load() != 1 || first.out.OperationID != joined.OperationID || first.out.Status != "completed" {
		t.Fatal(first, joined)
	}
	req.Regenerate = true
	req.RequestID = "second"
	req.Input.Instruction = "payment date"
	if _, err = s.Run(ctx, req); !errors.Is(err, ErrBudget) {
		t.Fatalf("company cap: %v", err)
	}
	p.res.Payer = Personal
	p.reply.Result = json.RawMessage(`{"bullets":["date"]}`)
	second, err := s.Run(ctx, req)
	must(err)
	retry, err := s.Run(ctx, req)
	must(err)
	if second.OperationID != retry.OperationID || p.calls.Load() != 2 {
		t.Fatal(retry)
	}
	req.Input.Instruction = "different prompt"
	if _, err = s.Run(ctx, req); !errors.Is(err, ErrConflict) {
		t.Fatalf("key reused: %v", err)
	}
	usage, err := s.Usage(ctx, who)
	must(err)
	if len(usage) != 2 || usage[0].Calls != 1 || usage[1].Calls != 1 || usage[0].HeldCalls != 0 {
		t.Fatal(usage)
	}
	req.Regenerate = false
	req.RequestID = ""
	req.Input.Instruction = ""
	must(s.SetCloudConsent(ctx, who, "test-provider", false))
	cache, err := s.Run(ctx, req)
	must(err)
	if cache.OperationID != first.out.OperationID {
		t.Fatal(cache)
	}
	req.Regenerate = true
	req.RequestID = "third"
	if _, err = s.Run(ctx, req); !errors.Is(err, ErrConsent) {
		t.Fatalf("revoked BYOK consent: %v", err)
	}
	must(s.SetDefaultSummary(ctx, who, msg, second.OperationID))
	req.Regenerate = false
	req.RequestID = ""
	cache, err = s.Run(ctx, req)
	must(err)
	if cache.OperationID != second.OperationID {
		t.Fatal(cache)
	}
	must(s.DeleteSummary(ctx, who, msg, second.OperationID))
	if _, err = s.Run(ctx, req); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("automatic regeneration: %v", err)
	}
	p.res.Locality = Local
	p.fail = true
	req.Regenerate = true
	req.RequestID = "fourth"
	lost, err := s.Run(ctx, req)
	if err == nil || lost.Status != "uncertain" {
		t.Fatalf("missing uncertain %#v %v", lost, err)
	}
	p.fail = false
	retry, err = s.Run(ctx, req)
	must(err)
	if retry.Status != "completed" || p.calls.Load() != 3 {
		t.Fatal(retry)
	}
	rec, err := s.Reconcile(ctx, who, lost.OperationID)
	must(err)
	if rec.Status != "completed" || p.calls.Load() != 3 {
		t.Fatal(rec)
	}
	// An external client can expunge the source without calling the web API.
	lookupFailed := errors.New("IMAP unavailable")
	if e := s.VerifyNativeMailbox(ctx, who, func(context.Context, string, uint32, uint32) (bool, error) { return false, lookupFailed }); !errors.Is(e, lookupFailed) {
		t.Fatal(e)
	}
	if rows, e := s.Summaries(ctx, who, msg); e != nil || len(rows) == 0 {
		t.Fatal(rows, e)
	}
	_, err = pool.Exec(ctx, `UPDATE workspace.ai_summary_messages SET verify_after=0 WHERE mailbox_id=$1`, who.MailboxID)
	must(err)
	must(s.VerifyNativeMailbox(ctx, who, func(_ context.Context, folder string, uid, validity uint32) (bool, error) {
		if folder != "INBOX" || uid != 12 || validity != 100 {
			t.Fatalf("wrong source %s %d %d", folder, uid, validity)
		}
		return false, nil
	}))
	results, err := s.Summaries(ctx, who, msg)
	must(err)
	if len(results) != 0 {
		t.Fatal(results)
	}
	if _, err = s.Run(ctx, req); !errors.Is(err, ErrDeleted) {
		t.Fatalf("resurrected purged message: %v", err)
	}
	var resultCount int
	err = pool.QueryRow(ctx, "SELECT count(*) FROM workspace.ai_task_results WHERE mailbox_id=$1", mailboxID).Scan(&resultCount)
	must(err)
	if resultCount != 0 {
		t.Fatal(resultCount)
	}
}

func TestMigrationPreservesLimitsAndConsent(t *testing.T) {
	ctx := context.Background()
	dsn := testdb.New(t)
	testdb.MigrateTo(t, dsn, 178)
	testdb.MigrateTo(t, dsn, 214)
	c, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(ctx)
	if _, err = c.Exec(ctx, `INSERT INTO brands(slug,name) VALUES('fixture','Fixture'); INSERT INTO tenants(brand_id,name,slug,status) VALUES(1,'Fixture','fixture','active')`); err != nil {
		t.Fatal(err)
	}
	var mailboxID int64
	if e := c.QueryRow(ctx, `WITH d AS (INSERT INTO public.domains(tenant_id,fqdn,mode,status,verification_token,verified_at) VALUES(1,'old.example','delegated','active','x',now()) RETURNING id)
	INSERT INTO public.mailboxes(tenant_id,domain_id,local_part,address,password_hash) SELECT 1,id,'x','x@old.example','x' FROM d RETURNING id`).Scan(&mailboxID); e != nil {
		t.Fatal(e)
	}
	if _, err = c.Exec(ctx, `INSERT INTO integration.plugin_kv(plugin_id,key,value)
	VALUES ('urmail-ai','consent:'||$1::bigint::text,convert_to('{"allow_cloud":true}','UTF8')),
	('urmail-ai','quota:'||$1::bigint::text||':'||to_char(now() AT TIME ZONE 'UTC','YYYY-MM-DD'),convert_to('{"calls":2,"tokens":14}','UTF8'))`, mailboxID); err != nil {
		t.Fatal(err)
	}
	if _, err = c.Exec(ctx, `INSERT INTO integration.plugin_kv(plugin_id,key,value,expires_at)
	SELECT app,'phishing:'||$1::bigint::text||':'||left(encode(sha256(convert_to('INBOX','UTF8')),'hex'),24)||':7:'||uid::text,
	convert_to('{"score":0.8,"risk_level":"high","reasons":[],"indicators":[]}','UTF8'),now()+interval '1 hour'
	FROM (VALUES('urmail-ai',10),('urmail-ai',11),('unrelated',12)) AS legacy(app,uid)`, mailboxID); err != nil {
		t.Fatal(err)
	}
	testdb.MigrateTo(t, dsn, 215)
	who := Owner{TenantID: 1, MailboxID: mailboxID}
	pool, err := db.OpenPlatform(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	s := New(pool, nil, nil)
	if r, e := s.RiskFinding(ctx, who, "INBOX", 10, 7); e != nil || r == nil || r.RiskLevel != "high" {
		t.Fatal("old risk absent", r, e)
	}
	if r, e := s.RiskFinding(ctx, who, "INBOX", 12, 7); e != nil || r != nil {
		t.Fatal("another application's data was imported", r, e)
	}
	if r, e := s.RiskFinding(ctx, who, "INBOX", 10, 8); e != nil || r != nil {
		t.Fatal("old validity leaked", r, e)
	}
	if e := s.PurgeMessage(ctx, who, NativeMessage("INBOX", 10, 7)); e != nil {
		t.Fatal(e)
	}
	if r, e := s.RiskFinding(ctx, who, "INBOX", 10, 7); e != nil || r != nil {
		t.Fatal("purged risk reappeared", r, e)
	}
	consent, err := s.GetCloudConsent(ctx, who, "urmail-ai")
	if err != nil || consent {
		t.Fatal(consent, err)
	}
	rows, err := s.Usage(ctx, who)
	if err != nil || len(rows) != 1 || rows[0].Calls != 2 || rows[0].Tokens != 14 {
		t.Fatal(rows, err)
	}
	if _, err = c.Exec(ctx, `INSERT INTO workspace.ai_summary_messages(tenant_id,mailbox_id,message_key,suppressed) VALUES (1,$1,'removed',true)`, mailboxID); err != nil {
		t.Fatal(err)
	}

	pool.Close()
	testdb.MigrateTo(t, dsn, 214)
	var liveRisk, deletedRisk bool
	if err = c.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM integration.plugin_kv WHERE plugin_id='urmail-ai' AND key LIKE 'phishing:%:7:11'),EXISTS(SELECT 1 FROM integration.plugin_kv WHERE plugin_id='urmail-ai' AND key LIKE 'phishing:%:7:10')`).Scan(&liveRisk, &deletedRisk); err != nil || !liveRisk || deletedRisk {
		t.Fatal("rollback risk records", liveRisk, deletedRisk, err)
	}
	var grant bool
	err = c.QueryRow(ctx, `SELECT (convert_from(value,'UTF8')::jsonb->>'allow_cloud')::boolean FROM integration.plugin_kv WHERE plugin_id='urmail-ai' AND key='consent:'||$1::bigint::text`, mailboxID).Scan(&grant)
	if err != nil || grant {
		t.Fatal(grant, err)
	}
	testdb.MigrateTo(t, dsn, 215)
	var suppressed bool
	if err = c.QueryRow(ctx, `SELECT suppressed FROM workspace.ai_summary_messages WHERE mailbox_id=$1 AND message_key='removed'`, mailboxID).Scan(&suppressed); err != nil || !suppressed {
		t.Fatal(suppressed, err)
	}
}

func TestValidCompletedReceiptCostCap(t *testing.T) {
	baseOp := store.WorkspaceAiOperations{
		TaskType:       Summary,
		Dispatched:     true,
		HeldTokens:     100,
		HeldCostMicros: 50,
	}
	validRes := json.RawMessage(`{"bullets":["ok"]}`)

	if !validCompletedReceipt(baseOp, Receipt{Status: "completed", Result: validRes, Tokens: 10, CostMicros: 50}) {
		t.Fatal("expected exact HeldCostMicros to be valid")
	}
	if validCompletedReceipt(baseOp, Receipt{Status: "completed", Result: validRes, Tokens: 10, CostMicros: 51}) {
		t.Fatal("expected CostMicros > HeldCostMicros to be rejected")
	}
	zeroCapOp := baseOp
	zeroCapOp.HeldCostMicros = 0
	if !validCompletedReceipt(zeroCapOp, Receipt{Status: "completed", Result: validRes, Tokens: 10, CostMicros: 25}) {
		t.Fatal("expected HeldCostMicros == 0 to allow reported CostMicros within maxAmount")
	}
}

func TestSummaryReleasedRecoveryAndCostCapPG(t *testing.T) {
	ctx := context.Background()
	dsn := testdb.New(t)
	testdb.MigrateTo(t, dsn, 178)
	testdb.MigrateTo(t, dsn, 215)
	pool, err := db.OpenPlatform(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err = pool.Exec(ctx, `INSERT INTO brands(slug,name) VALUES('fixture','Fixture'); INSERT INTO tenants(brand_id,name,slug,status) VALUES(1,'Fixture','fixture','active')`); err != nil {
		t.Fatal(err)
	}
	var mailboxID int64
	err = pool.QueryRow(ctx, `WITH domain AS (INSERT INTO public.domains(tenant_id,fqdn,mode,status,verification_token,verified_at) VALUES(1,'ai.example','delegated','active','t',now()) RETURNING id)
	INSERT INTO public.mailboxes(tenant_id,domain_id,local_part,address,password_hash) SELECT 1,id,'member','member@ai.example','x' FROM domain RETURNING id`).Scan(&mailboxID)
	if err != nil {
		t.Fatal(err)
	}
	who := Owner{TenantID: 1, MailboxID: mailboxID}
	p := &testProvider{
		res:   Resolution{Locality: Local, Payer: Company, ConfigRevision: "rev1", MaxTokens: 10, MaxCostMicros: 5, CostKnown: true},
		reply: Receipt{Status: "completed", Result: json.RawMessage(`{"bullets":["recovered"]}`), Tokens: 4, CostMicros: 3},
	}
	s := New(pool, p, func(context.Context, Owner, string, string, *Message) (bool, error) { return true, nil })
	if err = s.SetDefaultProvider(ctx, Summary, "test-provider"); err != nil {
		t.Fatal(err)
	}
	if err = s.SetBudget(ctx, who, Budget{Calls: 5, Tokens: 100, CostMicros: 50}); err != nil {
		t.Fatal(err)
	}

	// Case 1: default summary@1 recovers cleanly after a previous released operation.
	msg := Message{Source: "imap", Account: "native", Folder: "INBOX", NativeID: "77", Version: "100"}
	req := RunRequest{Owner: who, Task: Summary, Message: &msg, Input: Input{Body: "mail body"}}
	key, opID, hash, err := req.identity()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `INSERT INTO workspace.ai_summary_messages(tenant_id,mailbox_id,message_key,source_folder,source_uid,source_validity) VALUES(1,$1,$2,'INBOX','77','100');
		INSERT INTO workspace.ai_operations(tenant_id,mailbox_id,operation_id,request_hash,task_type,app_id,config_revision,locality,payer,usage_day,held_tokens,held_cost_micros,status,message_key,generation,result_kind)
		VALUES(1,$1,$3,$4,'summary@1','test-provider','rev1','local','company',(now() AT TIME ZONE 'UTC')::date,10,5,'released',$2,0,'default')`,
		mailboxID, key, opID, hash); err != nil {
		t.Fatal(err)
	}
	out, err := s.Run(ctx, req)
	if err != nil {
		t.Fatalf("expected recovery from released default summary, got err=%v", err)
	}
	if out.Status != "completed" || p.calls.Load() != 1 {
		t.Fatalf("unexpected outcome after released recovery: %+v calls=%d", out, p.calls.Load())
	}

	// Case 2: finish rejects receipt whose CostMicros exceeds HeldCostMicros.
	p.reply = Receipt{Status: "completed", Result: json.RawMessage(`{"bullets":["overcost"]}`), Tokens: 4, CostMicros: 6}
	req2 := RunRequest{Owner: who, Task: Summary, Message: &msg, Input: Input{Body: "mail body", Instruction: "short"}, Regenerate: true, RequestID: "over-cost-1"}
	out2, err := s.Run(ctx, req2)
	if !errors.Is(err, ErrProvider) || out2.Status != "uncertain" {
		t.Fatalf("expected ErrProvider + uncertain for CostMicros > HeldCostMicros, got out=%+v err=%v", out2, err)
	}
}
