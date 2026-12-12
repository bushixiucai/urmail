package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/services/integration/appext"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/integration/webhook"
	"github.com/bushixiucai/urmail/internal/testdb"
)

// 自定义事件的投递授权走 appext.EventAuthorizer：每次投递（含重试）都按当前状态复核；
// 成员 / 邮箱被移出启用范围后不再收到事件，伪造他人命名空间的信封被拒绝。
func TestAuthorizeProviderEventCustomEvents(t *testing.T) {
	ctx := context.Background()
	platform, _ := testdb.OpenMigrated(t)
	pool := platform.Pool
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	var brand int64
	if err := pool.QueryRow(ctx, `INSERT INTO brands(slug,name) VALUES('ext','Ext') RETURNING id`).Scan(&brand); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO tenants(id,brand_id,name,slug,status) OVERRIDING SYSTEM VALUE VALUES($1,$2,'Ext','ext','active')`, plugin.BuiltinTenantID, brand)
	exec(`INSERT INTO domains(tenant_id,fqdn,status,verification_token,verified_at) VALUES($1,'ext.test','active','x',now())`, plugin.BuiltinTenantID)
	var mailbox int64
	if err := pool.QueryRow(ctx, `INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash)
		SELECT $1,id,'m1','m1@ext.test','x' FROM domains WHERE fqdn='ext.test' RETURNING id`, plugin.BuiltinTenantID).Scan(&mailbox); err != nil {
		t.Fatal(err)
	}

	publisher := plugin.Manifest{
		SchemaVersion: contracts.AppPlatformManifestVersion, ID: "crm", Version: "1.0.0",
		EventsPublished: []contracts.PublishedEvent{{Name: "deal.won", Version: 1, Subject: contracts.EventSubjectMailbox}},
	}
	subscriber := plugin.Manifest{
		SchemaVersion: contracts.AppPlatformManifestVersion, ID: "sink", Version: "1.0.0",
		Providers: &contracts.Providers{EventSubscriptions: []contracts.EventSubscription{{Event: "plugin.crm.deal.won.v1"}}},
	}
	for id, m := range map[string]plugin.Manifest{"crm": publisher, "sink": subscriber} {
		raw, _ := json.Marshal(m)
		exec(`INSERT INTO integration.plugins(id,version,image_digest,manifest,enabled,status,domain_scope,approved_by_operator)
			VALUES($1,'1.0.0','sha256:' || repeat('a',64),$2,true,'running','all',true)`, id, string(raw))
	}

	// 应用对邮箱的可见性默认是 custom（空名单 = 不可见）：由管理员显式开放后才会收到事件。
	access := plugin.NewPGWorkspaceAccessStore(pool)
	for _, id := range []string{"crm", "sink"} {
		if _, err := access.SetAppPolicy(ctx, plugin.AppPlugin, plugin.VisibilityPolicy{PluginID: id, VisibilityMode: plugin.VisibilityAll}); err != nil {
			t.Fatal(err)
		}
	}
	store := &pgPluginDeliveryStore{pool: pool}
	deliver := func(payload appext.EventEnvelope) bool {
		t.Helper()
		raw, _ := json.Marshal(payload)
		ok, err := store.authorizeProviderEvent(ctx, webhook.PluginDelivery{
			PluginID: "sink", TenantID: plugin.BuiltinTenantID, EventType: "plugin.crm.deal.won.v1", ProviderOnly: true, Payload: raw,
		})
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	env := appext.EventEnvelope{
		Event: "plugin.crm.deal.won.v1", Publisher: "crm", Depth: 1, Data: json.RawMessage(`{}`),
		Subject: appext.EventSubject{Kind: contracts.EventSubjectMailbox, MailboxID: mailbox},
	}
	if !deliver(env) {
		t.Fatal("subscriber enabled for the mailbox must receive the event")
	}
	// 发布者伪造：信封里的发布者与事件命名空间不符。
	forged := env
	forged.Publisher = "sink"
	if deliver(forged) {
		t.Fatal("forged publisher must be rejected")
	}
	// 订阅方撤销（owner 把应用对该邮箱的可见性收回）→ 之后（含重试）不再投递。
	if _, err := access.SetAppPolicy(ctx, plugin.AppPlugin, plugin.VisibilityPolicy{PluginID: "sink", VisibilityMode: plugin.VisibilityAll, DenyAll: true}); err != nil {
		t.Fatal(err)
	}
	if deliver(env) {
		t.Fatal("a mailbox removed from the subscriber's audience must receive no events")
	}
	if _, err := access.SetAppPolicy(ctx, plugin.AppPlugin, plugin.VisibilityPolicy{PluginID: "sink", VisibilityMode: plugin.VisibilityAll}); err != nil {
		t.Fatal(err)
	}
	if !deliver(env) {
		t.Fatal("delivery must resume once the audience is restored")
	}
	// 发布方被收回同理。
	if _, err := access.SetAppPolicy(ctx, plugin.AppPlugin, plugin.VisibilityPolicy{PluginID: "crm", VisibilityMode: plugin.VisibilityAll, DenyAll: true}); err != nil {
		t.Fatal(err)
	}
	if deliver(env) {
		t.Fatal("events from a publisher no longer enabled for the mailbox must not be delivered")
	}
	// 订阅方被停用。
	exec(`UPDATE integration.plugins SET enabled=false WHERE id='sink'`)
	if _, err := access.SetAppPolicy(ctx, plugin.AppPlugin, plugin.VisibilityPolicy{PluginID: "crm", VisibilityMode: plugin.VisibilityAll}); err != nil {
		t.Fatal(err)
	}
	if deliver(env) {
		t.Fatal("disabled subscriber must not receive events")
	}
}

// 自定义事件的每次投递尝试（成功 / 失败 / 授权拒绝）都写一条 event_deliver 运行记录：
// 发布方为 plugin_id、订阅方为 target_plugin_id，只含元数据（无载荷），内置事件不记录。
func TestCustomEventDeliveryRecordsActivityPG(t *testing.T) {
	ctx := context.Background()
	platform, _ := testdb.OpenMigrated(t)
	pool := platform.Pool
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	var brand int64
	if err := pool.QueryRow(ctx, `INSERT INTO brands(slug,name) VALUES('ext','Ext') RETURNING id`).Scan(&brand); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO tenants(id,brand_id,name,slug,status) OVERRIDING SYSTEM VALUE VALUES($1,$2,'Ext','ext','active')`, plugin.BuiltinTenantID, brand)
	exec(`INSERT INTO domains(tenant_id,fqdn,status,verification_token,verified_at) VALUES($1,'ext.test','active','x',now())`, plugin.BuiltinTenantID)
	var mailbox int64
	if err := pool.QueryRow(ctx, `INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash)
		SELECT $1,id,'m1','m1@ext.test','x' FROM domains WHERE fqdn='ext.test' RETURNING id`, plugin.BuiltinTenantID).Scan(&mailbox); err != nil {
		t.Fatal(err)
	}
	manifests := map[string]plugin.Manifest{
		"crm": {
			SchemaVersion: contracts.AppPlatformManifestVersion, ID: "crm", Version: "1.0.0",
			EventsPublished: []contracts.PublishedEvent{{Name: "deal.won", Version: 1, Subject: contracts.EventSubjectMailbox}},
		},
		"sink": {
			SchemaVersion: contracts.AppPlatformManifestVersion, ID: "sink", Version: "1.0.0",
			Providers: &contracts.Providers{EventSubscriptions: []contracts.EventSubscription{{Event: "plugin.crm.deal.won.v1"}}},
		},
	}
	for id, m := range manifests {
		raw, _ := json.Marshal(m)
		exec(`INSERT INTO integration.plugins(id,version,image_digest,manifest,enabled,status,domain_scope,approved_by_operator)
			VALUES($1,'1.0.0','sha256:' || repeat('a',64),$2,true,'running','all',true)`, id, string(raw))
	}
	access := plugin.NewPGWorkspaceAccessStore(pool)
	setAudience := func(id string, deny bool) {
		t.Helper()
		if _, err := access.SetAppPolicy(ctx, plugin.AppPlugin, plugin.VisibilityPolicy{PluginID: id, VisibilityMode: plugin.VisibilityAll, DenyAll: deny}); err != nil {
			t.Fatal(err)
		}
	}
	setAudience("crm", false)
	setAudience("sink", false)

	const eventType = "plugin.crm.deal.won.v1"
	const secretMarker = "never-in-activity-8d1f"
	payload, _ := json.Marshal(appext.EventEnvelope{
		Event: eventType, Publisher: "crm", Depth: 1,
		Data:    json.RawMessage(`{"note":"` + secretMarker + `"}`),
		Subject: appext.EventSubject{Kind: contracts.EventSubjectMailbox, MailboxID: mailbox},
	})

	store := &pgPluginDeliveryStore{pool: pool}
	status := http.StatusNoContent
	dispatcher, err := webhook.NewPluginDispatcher(store, webhook.PluginDeliveryConfig{
		HTTPClient: &http.Client{Transport: gatewayRoundTrip(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader("{}"))}, nil
		})},
		Authorize: store.authorizeProviderEvent,
		OnAttempt: store.recordEventDelivery,
	})
	if err != nil {
		t.Fatal(err)
	}
	sub := webhook.PluginSubscription{PluginID: "sink", EventType: eventType, Enabled: true, SigningSecret: []byte("secret-secret-secret")}
	attempt := func(eventID int64, eventType string, payload []byte) error {
		t.Helper()
		now := time.Now().UTC()
		lease := now.Add(time.Minute)
		del := webhook.PluginDelivery{
			TenantID: plugin.BuiltinTenantID, PluginID: "sink", EventID: eventID, EventType: eventType, ProviderOnly: true,
			Payload: payload, Attempt: 0, Status: webhook.PluginDeliveryStatusPending, CreatedAt: now, NextRetryAt: &now, LeaseUntil: &lease,
		}
		id, err := store.CreatePluginDelivery(ctx, del)
		if err != nil || id == 0 {
			t.Fatalf("create delivery: id=%d err=%v", id, err)
		}
		del.ID = id
		return dispatcher.DeliverAttempt(ctx, sub, del)
	}

	if err := attempt(1, eventType, payload); err != nil {
		t.Fatal(err)
	}
	status = http.StatusInternalServerError
	if err := attempt(2, eventType, payload); err == nil {
		t.Fatal("a 500 from the plugin host must fail the attempt")
	}
	status = http.StatusNoContent
	setAudience("sink", true) // 邮箱被移出订阅方的启用范围 → 授权拒绝，同样记录为失败
	if err := attempt(3, eventType, payload); err != nil {
		t.Fatal(err)
	}
	// 内置事件的投递不写 event_deliver。
	store.recordEventDelivery(ctx, webhook.PluginDelivery{TenantID: plugin.BuiltinTenantID, PluginID: "sink", EventType: "message.received.v1", Payload: payload},
		webhook.PluginDeliveryAttempt{Outcome: "ok"})

	rows, err := pool.Query(ctx, `SELECT plugin_id, target_plugin_id, subject, mailbox_id, depth, outcome, bytes
		FROM integration.plugin_broker_activity WHERE kind='event_deliver' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	type row struct {
		plugin, target, subject, outcome string
		mailbox                          int64
		depth, bytes                     int
	}
	var got []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.plugin, &r.target, &r.subject, &r.mailbox, &r.depth, &r.outcome, &r.bytes); err != nil {
			t.Fatal(err)
		}
		got = append(got, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	base := row{plugin: "crm", target: "sink", subject: eventType, mailbox: mailbox, depth: 1, bytes: len(payload)}
	want := []row{base, base, base}
	want[0].outcome, want[1].outcome, want[2].outcome = "ok", "http_500", "authorization_denied"
	if len(got) != len(want) {
		t.Fatalf("event_deliver rows = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("row %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	// 运行记录的任何文本列都不含载荷内容。
	var leaked bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM integration.plugin_broker_activity a WHERE a::text LIKE '%' || $1 || '%')`, secretMarker).Scan(&leaked); err != nil || leaked {
		t.Fatalf("activity must not contain payload content: leaked=%v err=%v", leaked, err)
	}
}

type gatewayRoundTrip func(*http.Request) (*http.Response, error)

func (f gatewayRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
