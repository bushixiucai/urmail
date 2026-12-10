package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/workspace/aitask"
	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/testdb"
)

type upgradeBudgetProvider struct {
	aitask.Provider
	dest string
}

func (p upgradeBudgetProvider) Resolve(context.Context, aitask.Owner, string, string, int) (aitask.Resolution, error) {
	return aitask.Resolution{Locality: p.dest, Payer: aitask.Company, ConfigRevision: "fixture", MaxTokens: 10}, nil
}

func TestAIBudgetUpgradeUsesOriginalEncryptedConfig(t *testing.T) {
	ctx := context.Background()
	dsn := testdb.New(t)
	testdb.MigrateTo(t, dsn, 178)
	testdb.MigrateTo(t, dsn, 214)
	pool, err := db.OpenPlatform(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	const pepper = "test-upgrade-pepper"
	enc, err := plugin.EncryptPluginConfig(pepper, json.RawMessage(`{"daily_call_limit_per_mailbox":2,"daily_token_limit_per_mailbox":100}`))
	if err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(ctx, `INSERT INTO brands(slug,name) VALUES('fixture','Fixture'); INSERT INTO tenants(brand_id,name,slug,status) VALUES(1,'Fixture','fixture','active');
	INSERT INTO domains(tenant_id,fqdn,mode,status,verification_token,verified_at) VALUES(1,'fixture.test','delegated','active','fixture',now());
	INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash) SELECT 1,id,'member','member@fixture.test','x' FROM domains;`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(ctx, `INSERT INTO integration.plugins(id,version,image_digest,manifest,config_encrypted,enabled) VALUES('urmail-ai','3.1.0','old','{"id":"urmail-ai","version":"3.1.0"}',$1,true)`, enc)
	if err != nil {
		t.Fatal(err)
	}
	who := aitask.Owner{TenantID: 1}
	if err = pool.QueryRow(ctx, "SELECT id FROM mailboxes").Scan(&who.MailboxID); err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(ctx, `INSERT INTO integration.plugin_kv(plugin_id,key,value) VALUES
	('urmail-ai','quota:'||$1::bigint::text||':'||to_char(now() AT TIME ZONE 'UTC','YYYY-MM-DD'),convert_to('{"calls":2,"tokens":20}','UTF8')),
	('urmail-ai','consent:'||$1::bigint::text,convert_to('{"allow_cloud":false}','UTF8'))`, who.MailboxID)
	if err != nil {
		t.Fatal(err)
	}
	testdb.MigrateTo(t, dsn, 219)
	plugins, err := plugin.NewService(plugin.NewPGStore(pool.Pool), &pgPluginClientBinder{})
	if err != nil {
		t.Fatal(err)
	}
	cfg := &pgPluginHostStore{plugins: plugins, pool: pool.Pool, pepper: pepper}
	q := store.New(pool)
	access := func(context.Context, aitask.Owner, string, string, *aitask.Message) (bool, error) { return true, nil }
	s := aitask.New(pool, upgradeBudgetProvider{dest: aitask.Local}, access)
	req := aitask.RunRequest{Owner: who, Task: aitask.Draft, RequestID: "upgrade-budget", Input: aitask.Input{Instruction: "send a reminder"}}
	if err = s.SetDefaultProvider(ctx, aitask.Draft, "second-ai"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Run(ctx, req); !errors.Is(err, aitask.ErrBudgetImport) {
		t.Fatal("another local provider initialized the old policy", err)
	}
	if err = importAIBudgets(ctx, q, cfg); err != nil {
		t.Fatal(err)
	}
	if b, e := s.GetBudget(ctx, who); e != nil || !b.Initialized || b.Calls != 2 || b.Tokens != 100 {
		t.Fatal(b, e)
	}
	if _, err = s.Run(ctx, req); !errors.Is(err, aitask.ErrBudget) {
		t.Fatal("spent company budget was reset", err)
	}
	if err = s.SetDefaultProvider(ctx, aitask.Draft, "urmail-ai"); err != nil {
		t.Fatal(err)
	}
	s = aitask.New(pool, upgradeBudgetProvider{dest: aitask.Cloud}, access)
	if _, err = s.Run(ctx, req); !errors.Is(err, aitask.ErrConsent) {
		t.Fatal("revoked cloud consent was reactivated", err)
	}
	if err = s.SetCloudConsent(ctx, who, "urmail-ai", true); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Run(ctx, req); !errors.Is(err, aitask.ErrBudget) {
		t.Fatal("spent budget was reset for original provider", err)
	}
	if err = s.SetDefaultProvider(ctx, aitask.Draft, "second-ai"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Run(ctx, req); !errors.Is(err, aitask.ErrConsent) {
		t.Fatal("second app inherited disclosure", err)
	}
	if err = s.SetBudget(ctx, aitask.Owner{TenantID: 1}, aitask.Budget{Calls: 5, Tokens: 1000}); err != nil {
		t.Fatal(err)
	}
	if err = importAIBudgets(ctx, q, cfg); err != nil {
		t.Fatal(err)
	}
	if b, e := s.GetBudget(ctx, who); e != nil || b.Calls != 5 {
		t.Fatal("restarting overwrote explicitly managed policy", b, e)
	}
}
