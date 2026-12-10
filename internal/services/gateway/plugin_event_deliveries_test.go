package gateway

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/platform/webhooks"
	"github.com/bushixiucai/urmail/internal/services/integration/approval"
	"github.com/bushixiucai/urmail/internal/services/integration/webhook"
	"github.com/bushixiucai/urmail/internal/testdb"
)

func TestPluginEventDeliveryQueuePG(t *testing.T) {
	ctx := t.Context()
	dsn := testdb.New(t)
	testdb.MigrateTo(t, dsn, 178)
	testdb.MigrateTo(t, dsn, 212)
	pool, err := db.OpenPlatform(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO brands(slug,name) VALUES('fixture','Fixture');
	INSERT INTO tenants(brand_id,name,slug,status) VALUES(1,'Fixture','fixture','active');
	INSERT INTO domains(tenant_id,fqdn,mode,status,verification_token,verified_at) VALUES(1,'events.example','delegated','active','t',now());
	INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash) VALUES(1,1,'a','a@events.example','x');
	INSERT INTO integration.plugins(id,version,image_digest,manifest,approved_by_operator,approved_scopes,enabled,status)
	VALUES('event-app','1.0.0','test','{"schema_version":5,"providers":{"event_subscriptions":[{"event":"message.received.v1"}]}}',true,ARRAY['mail:read'],true,'running');
	INSERT INTO integration.plugin_event_subscriptions(plugin_id,event_type) VALUES('event-app','message.received.v1');
	INSERT INTO integration.mailbox_plugin_grants(tenant_id,mailbox_id,plugin_id,granted_scopes) VALUES(1,1,'event-app',ARRAY['mail:read'])`)
	testdb.MigrateTo(t, dsn, 217)

	secret := []byte("test-key-for-plugin-events")
	store := &pgPluginDeliveryStore{pool: pool.Pool, internalSecret: secret}
	now := time.Now().UTC().Truncate(time.Second)
	payload := []byte(`{"mailbox_id":1,"subject":"seed"}`)
	var mu sync.Mutex
	var sent []string
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		timestamp, parseErr := strconv.ParseInt(r.Header.Get("webhook-timestamp"), 10, 64)
		if err != nil || parseErr != nil {
			t.Errorf("event body or timestamp unreadable: %v %v", err, parseErr)
		}
		id := r.Header.Get("webhook-id")
		signature, _ := webhooks.Sign(secret, id, time.Unix(timestamp, 0), body)
		if !bytes.Equal(body, payload) || signature != r.Header.Get("webhook-signature") || r.URL.Path != "/_internal/events/event-app" {
			t.Error("event or signing headers changed")
		}
		mu.Lock()
		defer mu.Unlock()
		sent = append(sent, id)
		if len(sent) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer host.Close()
	cfg := webhook.PluginDeliveryConfig{PluginHostBaseURL: host.URL, HTTPClient: host.Client(), Now: func() time.Time { return now }, Authorize: store.authorizeProviderEvent}
	dispatcher, err := webhook.NewPluginDispatcher(store, cfg)
	if err != nil {
		t.Fatal(err)
	}
	enqueue := func(id int64) error { return dispatcher.EnqueueEvent(ctx, 1, id, "message.received.v1", payload) }
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if err := enqueue(10); err != nil {
				t.Errorf("concurrent enqueue: %v", err)
			}
		})
	}
	wg.Wait()
	var count int
	var id int64
	if err := pool.QueryRow(ctx, `SELECT count(*),min(id) FROM integration.plugin_event_deliveries WHERE event_id=10`).Scan(&count, &id); err != nil || count != 1 {
		t.Fatalf("migrated effective visibility and deduplication: count=%d err=%v", count, err)
	}
	read := func(id int64) webhook.PluginDelivery {
		t.Helper()
		row, err := store.GetPluginDelivery(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return row
	}
	run := func(want int) {
		t.Helper()
		n, err := dispatcher.ProcessDueRetries(ctx, 1)
		if err != nil || n != want {
			t.Fatalf("processed %d, want %d: %v", n, want, err)
		}
	}
	exec("SELECT urmail_begin_restore_quarantine()")
	run(0)
	exec("SELECT urmail_release_restore_quarantine()")
	run(1)
	row := read(id)
	if row.Attempt != 0 || row.HTTPStatus == nil || *row.HTTPStatus != 503 || row.NextRetryAt == nil || row.LeaseUntil != nil {
		t.Fatalf("durable backoff: %#v", row)
	}
	run(0)
	now = *row.NextRetryAt
	// A new dispatcher instance after restart sees the old row and its stable webhook ID.
	dispatcher, err = webhook.NewPluginDispatcher(store, cfg)
	if err != nil {
		t.Fatal(err)
	}
	run(1)
	row = read(id)
	if row.Status != "delivered" || row.Attempt != 1 || row.HTTPStatus == nil || *row.HTTPStatus != 204 {
		t.Fatalf("after restart: %#v", row)
	}
	mu.Lock()
	if len(sent) != 2 || sent[0] != sent[1] {
		t.Errorf("webhook IDs changed: %v", sent)
	}
	mu.Unlock()
	if err = dispatcher.AckDelivery(ctx, id, "different"); !errors.Is(err, webhook.ErrPluginDeliveryNotFound) {
		t.Fatalf("cross-plugin ack: %v", err)
	}
	for range 2 {
		if err = dispatcher.AckDelivery(ctx, id, "event-app"); err != nil {
			t.Fatal(err)
		}
	}
	if read(id).Status != "acked" {
		t.Fatal("ack not saved")
	}

	if err := enqueue(11); err != nil {
		t.Fatal(err)
	}
	claim := func(want int) webhook.PluginDelivery {
		t.Helper()
		rows, err := store.ClaimDuePluginDeliveries(ctx, now, now.Add(time.Second), 1)
		if err != nil || len(rows) != want {
			t.Fatalf("claim count=%d wanted=%d err=%v", len(rows), want, err)
		}
		if want == 0 {
			return webhook.PluginDelivery{}
		}
		return rows[0]
	}
	old := claim(1)
	claim(0)
	now = now.Add(2 * time.Second)
	current := claim(1)
	if old.ID != current.ID || old.Attempt+1 != current.Attempt {
		t.Fatal("expired lease not recovered")
	}
	if err := store.MarkPluginDeliverySucceeded(ctx, old.ID, old.PluginID, old.Attempt, 200, now); err != nil {
		t.Fatal(err)
	}
	if read(old.ID).Status != "pending" {
		t.Fatal("expired worker overwrote new lease")
	}
	if err := store.MarkPluginDeliveryFailed(ctx, current.ID, current.PluginID, current.Attempt, nil, "retry", &now, now, false, ""); err != nil {
		t.Fatal(err)
	}
	exec("UPDATE integration.app_access_policies SET deny_all=true WHERE app_kind='plugin' AND app_id='event-app'")
	run(1)
	if row := read(old.ID); row.Status != "dead_letter" || row.Error == nil || *row.Error != "event authorization denied" {
		t.Fatalf("effective scope revoked during retry: %#v", row)
	}
	if err := enqueue(12); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM integration.plugin_event_deliveries WHERE event_id=12").Scan(&count); err != nil || count != 0 {
		t.Fatalf("unauthorized enqueue: %d %v", count, err)
	}
	exec("UPDATE integration.app_access_policies SET deny_all=false WHERE app_kind='plugin' AND app_id='event-app'")
	if err := enqueue(13); err != nil {
		t.Fatal(err)
	}
	exec("UPDATE integration.plugins SET enabled=false WHERE id='event-app'")
	run(1)
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM integration.plugin_event_deliveries WHERE event_id=13 AND dead_letter_reason='subscription revoked'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("disabled app: %d %v", count, err)
	}
	exec("UPDATE integration.plugins SET enabled=true WHERE id='event-app'")
	exec(`INSERT INTO integration.plugins(id,version,image_digest,manifest,approved_by_operator,enabled,status)
		VALUES('legacy-app','1.0.0','test','{"schema_version":4,"events":["message.received.v1"]}',true,true,'running');
		INSERT INTO integration.plugin_event_subscriptions(plugin_id,event_type) VALUES('legacy-app','message.received.v1')`)
	if err := dispatcher.EnqueueProviderEvent(ctx, 1, 14, "message.received.v1", payload); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM integration.plugin_event_deliveries WHERE event_id=14`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("private member event fanout: %d %v", count, err)
	}
	exec(`UPDATE integration.plugins SET manifest='{"schema_version":4,"events":["message.received.v1"]}' WHERE id='event-app'`)
	run(1)
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM integration.plugin_event_deliveries WHERE event_id=14 AND provider_only AND status='dead_letter'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("provider downgrade received private event: %d %v", count, err)
	}
	exec(`UPDATE integration.plugins SET manifest='{"schema_version":5,"provides":["approval.channel@1"],"providers":{"event_subscriptions":[{"event":"auth.login_challenge.v1"}]}}',
		approved_scopes=ARRAY['auth:challenge:respond'] WHERE id='event-app';
		INSERT INTO integration.plugin_event_subscriptions(plugin_id,event_type) VALUES('event-app','auth.login_challenge.v1');
		INSERT INTO integration.plugin_account_links(tenant_id,mailbox_id,user_id,plugin_id,external_subject,delegated_scopes)
		VALUES(1,1,9,'event-app','subject',ARRAY['auth:challenge:respond'])`)
	approvals := approval.Store{PlatformPool: pool}
	challenge, _, err := approvals.CreateChallenge(ctx, "login_mfa", 9, "existing-flow", "example.test", "", "")
	if err != nil {
		t.Fatal(err)
	}
	token, err := approvals.IssuePluginChallengeToken(ctx, challenge.ID, "event-app")
	if err != nil {
		t.Fatal(err)
	}
	notice, err := json.Marshal(map[string]any{"target_plugin_id": "event-app", "user_id": 9, "challenge_id": challenge.ID, "challenge_token": token, "expires_at": challenge.ExpiresAt})
	if err != nil {
		t.Fatal(err)
	}
	if err = dispatcher.EnqueueEvent(ctx, 0, 15, "auth.login_challenge.v1", notice); err != nil {
		t.Fatal(err)
	}
	if err = pool.QueryRow(ctx, `SELECT count(*) FROM integration.plugin_event_deliveries WHERE event_id=15 AND plugin_id='event-app'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("existing approval binding: %d %v", count, err)
	}
	exec("UPDATE integration.plugin_account_links SET revoked_at=now() WHERE user_id=9")
	run(1)
	if err = pool.QueryRow(ctx, `SELECT count(*) FROM integration.plugin_event_deliveries WHERE event_id=15 AND status='dead_letter'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("revoked approval binding: %d %v", count, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(sent) != 2 {
		t.Errorf("revoked event reached the host: %v", sent)
	}
}
