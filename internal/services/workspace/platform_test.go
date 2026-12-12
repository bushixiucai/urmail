package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/services/integration/outbox"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/testdb"
)

type platformAccess struct{ disabled map[string]bool }

func (a platformAccess) IsEnabled(_ context.Context, _, app string, _, _ int64) (bool, error) {
	return !a.disabled[app], nil
}
func (a platformAccess) HasDelegatedScopes(context.Context, int64, int64, string, []string) (bool, error) {
	return true, nil
}

func TestWorkspaceMemberNotificationsPG(t *testing.T) {
	ctx := t.Context()
	dsn := testdb.New(t)
	testdb.MigrateTo(t, dsn, 178)
	testdb.MigrateTo(t, dsn, 221)
	pool, err := db.OpenPlatform(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	_, err = pool.Exec(ctx, `INSERT INTO brands(slug,name) VALUES('fixture','Fixture');
	INSERT INTO tenants(brand_id,name,slug,status) VALUES(1,'Fixture','fixture','active');
	INSERT INTO domains(tenant_id,fqdn,mode,status,verification_token,verified_at) VALUES(1,'notify.example','delegated','active','t',now());
	INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash) VALUES(1,1,'a','a@notify.example','x'), (1,1,'b','b@notify.example','x')`)
	if err != nil {
		t.Fatal(err)
	}
	access := platformAccess{disabled: map[string]bool{}}
	s := Notifications{Pool: pool, Access: access}
	event := NewNotification{SourceApp: "core:tasks", TypeID: "task.assigned", EventKey: "assignment-1", TitleKey: "notify.task", Link: "/workspace/tasks?task=1"}
	id, err := s.Create(ctx, 1, 1, event)
	if err != nil || id == 0 {
		t.Fatalf("create: %d, %v", id, err)
	}
	again, err := s.Create(ctx, 1, 1, event)
	if err != nil || again != id {
		t.Fatalf("retry: %d, %v", again, err)
	}
	rows, err := s.List(ctx, 1, 2, 0, 10, false)
	if err != nil || len(rows) != 0 {
		t.Fatalf("other mailbox: %v, %v", rows, err)
	}
	if err = s.MarkRead(ctx, 1, 2, id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other mailbox mark: %v", err)
	}
	if err = s.MarkRead(ctx, 1, 1, id); err != nil {
		t.Fatal(err)
	}
	rows, err = s.List(ctx, 1, 1, 0, 10, true)
	if err != nil || len(rows) != 0 {
		t.Fatalf("unread: %v, %v", rows, err)
	}
	if err = s.SetPreference(ctx, 1, 1, "core:tasks", "task.assigned", "inapp", false); err != nil {
		t.Fatal(err)
	}
	event.EventKey = "assignment-2"
	if _, err = s.Create(ctx, 1, 1, event); err != nil {
		t.Fatal(err)
	}
	rows, err = s.List(ctx, 1, 1, 0, 10, false)
	if err != nil || len(rows) != 1 || rows[0].ID != id {
		t.Fatalf("preference: %v, %v", rows, err)
	}
	access.disabled["tasks"] = true
	rows, err = s.List(ctx, 1, 1, 0, 10, false)
	if err != nil || len(rows) != 0 {
		t.Fatalf("revoked: %v, %v", rows, err)
	}
	if err = s.SetTypePolicy(ctx, "core:tasks", "task.assigned", true, true); !errors.Is(err, ErrForbidden) {
		t.Fatalf("force ordinary: %v", err)
	}
	if err = s.SetTypePolicy(ctx, "core:security", "security.alert", true, true); err != nil {
		t.Fatal(err)
	}
	if err = s.SetPreference(ctx, 1, 1, "core:security", "security.alert", "inapp", false); !errors.Is(err, ErrForbidden) {
		t.Fatalf("mute mandatory: %v", err)
	}
	access.disabled["tasks"] = false
	exerciseNotificationQueue(t, s)
	exerciseCoreNotificationEvents(t, s)

}

func TestWorkspaceSearchPartialResults(t *testing.T) {
	item := SearchItem{ID: "1", Type: "note", Title: "Example", Link: "/workspace/notes?note=1"}
	sources := []SearchSource{
		{ID: "notes", Run: func(context.Context, SearchQuery) ([]SearchItem, error) {
			bad := item
			bad.Link = "//example.com"
			return []SearchItem{bad, item}, nil
		}},
		{ID: "denied", Run: func(context.Context, SearchQuery) ([]SearchItem, error) { return nil, ErrForbidden }},
		{ID: "slow", Run: func(ctx context.Context, _ SearchQuery) ([]SearchItem, error) { <-ctx.Done(); return nil, ctx.Err() }},
	}
	var groups []SearchGroup
	err := Search(t.Context(), SearchQuery{Query: "needle", Types: []string{"note"}}, sources, func(g SearchGroup) error { groups = append(groups, g); return nil })
	if err != nil || len(groups) != 2 || groups[0].Source != "notes" || len(groups[0].Items) != 1 || groups[1].Status != "timeout" {
		t.Fatalf("partial results: %+v, %v", groups, err)
	}
}

type recordingChannel struct {
	calls []plugingo.ProviderRequest
	fail  bool
}

func (c *recordingChannel) Call(_ context.Context, _ string, in plugingo.ProviderRequest) (plugingo.ProviderResponse, error) {
	c.calls = append(c.calls, in)
	return plugingo.ProviderResponse{OK: !c.fail}, nil
}

func exerciseNotificationQueue(t *testing.T, s Notifications) {
	t.Helper()
	ctx := t.Context()
	ch := "plugin:channel/chat"
	if err := s.SetPreference(ctx, 1, 1, "core:mail", "mail.received", ch, true); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("plugin channels are controlled by the plugin: %v", err)
	}
	_, err := s.Pool.Exec(ctx, `INSERT INTO integration.plugins(id,version,image_digest,manifest,approved_by_operator,enabled,status)
	VALUES ('channel','1.0.0','test','{"schema_version":5,"name":"Chat Bridge","providers":{"notification_channels":[{"id":"chat","label_key":"chat","binding_schema":{}}],"notification_sources":[{"type":"custom","label_key":"new","default_channels":["inapp"]}]}}',true,true,'running');
	INSERT INTO integration.mailbox_plugin_grants(tenant_id,mailbox_id,plugin_id,granted_scopes) VALUES(1,1,'channel',ARRAY['mail:read']);
	INSERT INTO integration.plugin_account_links(tenant_id,mailbox_id,plugin_id,external_subject,delegated_scopes) VALUES(1,1,'channel','subject',ARRAY['mail:read'])`)
	if err != nil {
		t.Fatal(err)
	}
	prefs, err := s.Preferences(ctx, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range prefs {
		if p.SourceApp == "core:mail" || p.TypeID == "mail.received" {
			t.Fatalf("core:mail should be excluded from preferences: %+v", p)
		}
		if p.Channel != "inapp" {
			t.Fatalf("external channels must not be member preferences: %+v", p)
		}
	}
	custom := NewNotification{TypeID: "custom", TitleKey: "new", EventKey: "test"}
	if _, err = s.CreateFromPlugin(ctx, "channel", 1, custom); err != nil {
		t.Fatal(err)
	}
	custom.TypeID = "security.alert"
	if _, err = s.CreateFromPlugin(ctx, "channel", 1, custom); !errors.Is(err, ErrForbidden) {
		t.Fatalf("undeclared type: %v", err)
	}
	event := NewNotification{SourceApp: "core:mail", TypeID: "mail.received", EventKey: "1", TitleKey: "new"}
	enq := func(key string) {
		t.Helper()
		event.EventKey = key
		if _, err := s.Create(ctx, 1, 1, event); err != nil {
			t.Fatal(err)
		}
	}
	channel := &recordingChannel{fail: true}
	dispatch := func(wantErr bool) {
		t.Helper()
		found, err := s.DispatchNotification(ctx, channel)
		if !found || (err != nil) != wantErr {
			t.Fatalf("dispatch: found=%v err=%v", found, err)
		}
	}
	exec := func(sql string) {
		t.Helper()
		if _, err := s.Pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	enq("one")
	enq("one")
	dispatch(true)
	if len(channel.calls) != 1 {
		t.Fatalf("provider calls = %d", len(channel.calls))
	}
	exec("UPDATE workspace.notification_deliveries SET next_attempt_at=now()")
	channel.fail = false
	dispatch(false)
	if len(channel.calls) != 2 || channel.calls[0].RequestID != channel.calls[1].RequestID {
		t.Fatalf("different retry identities: %+v", channel.calls)
	}
	// No member preference is needed: the plugin decides what to forward.
	enq("two")
	dispatch(false)
	if len(channel.calls) != 3 {
		t.Fatalf("provider calls after plugin-controlled fan-out = %d", len(channel.calls))
	}
	enq("three")
	exec("UPDATE integration.plugin_account_links SET revoked_at=now()")
	exec("INSERT INTO integration.plugin_account_links(tenant_id,mailbox_id,plugin_id,external_subject) VALUES(1,1,'channel','new-subject')")
	dispatch(false)
	enq("four")
	exec("UPDATE integration.mailbox_plugin_grants SET revoked_at=now()")
	dispatch(false)
	if len(channel.calls) != 3 {
		t.Fatalf("delivery after revocation: %v", channel.calls)
	}
}

func exerciseCoreNotificationEvents(t *testing.T, s Notifications) {
	t.Helper()
	ctx := t.Context()
	_, err := s.Pool.Exec(ctx, `INSERT INTO workspace.tasks(tenant_id,creator_mailbox_id,assignee_mailbox_id,title,scope_type,due_at)
	VALUES (1,1,2,'private','personal',NULL),(1,1,2,'shared','team',now());
	INSERT INTO workspace.note_spaces(tenant_id,name,visibility,owner_mailbox_id) VALUES(1,'space','team',1);
	INSERT INTO workspace.notes(tenant_id,space_id,title,author_mailbox_id) VALUES(1,1,'note',1);
	INSERT INTO workspace.note_comments(note_id,author_mailbox_id,body) VALUES(1,2,'reply')`)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := s.Pool.Query(ctx, `SELECT id,event_type,payload FROM integration.outbox_events WHERE event_type LIKE 'workspace.notification.%' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	var jobs []outbox.Event
	for rows.Next() {
		var ev outbox.Event
		ev.TenantID = 1
		if err := rows.Scan(&ev.ID, &ev.EventType, &ev.Payload); err != nil {
			t.Fatal(err)
		}
		jobs = append(jobs, ev)
	}
	rows.Close()
	if len(jobs) != 4 {
		t.Fatalf("want 4 notification events, got %d", len(jobs))
	}
	for _, ev := range jobs {
		if err = s.ConsumeEvent(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
	var count int
	err = s.Pool.QueryRow(ctx, `SELECT count(*) FROM workspace.notifications WHERE mailbox_id=2 AND source_app='core:tasks'`).Scan(&count)
	if err != nil || count != 2 {
		t.Fatalf("authorized assignment and reminder: %d, %v", count, err)
	}
	err = s.Pool.QueryRow(ctx, `SELECT count(*) FROM workspace.notifications WHERE mailbox_id=1 AND type_id='note.comment'`).Scan(&count)
	if err != nil || count != 1 {
		t.Fatalf("note comment: %d, %v", count, err)
	}
	private, err := SearchDatabase(ctx, s.Pool, 1, 2, "tasks", SearchQuery{Query: "private", Limit: 10})
	if err != nil || len(private) != 0 {
		t.Fatalf("foreign personal task: %+v %v", private, err)
	}
	public, err := SearchDatabase(ctx, s.Pool, 1, 2, "tasks", SearchQuery{Query: "shared", Limit: 10})
	if err != nil || len(public) != 1 {
		t.Fatalf("shared task: %+v %v", public, err)
	}
	mail := outbox.Event{ID: 67, TenantID: 1, EventType: "workspace.notification.mail_received", Payload: json.RawMessage(`{"mailbox_id":2,"folder":"INBOX","uid":7,"uid_validity":10}`)}
	if err = s.ConsumeEvent(ctx, mail); err != nil {
		t.Fatal(err)
	}
	var mailInApp bool
	err = s.Pool.QueryRow(ctx, `SELECT inapp FROM workspace.notifications WHERE mailbox_id=2 AND source_app='core:mail' AND type_id='mail.received'`).Scan(&mailInApp)
	if err != nil || mailInApp {
		t.Fatalf("mail.received should be stored with inapp=false: inapp=%v err=%v", mailInApp, err)
	}
	listed, err := s.List(ctx, 1, 2, 0, 20, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range listed {
		if item.SourceApp == "core:mail" || item.TypeID == "mail.received" {
			t.Fatalf("mail.received must not appear in in-app list: %+v", item)
		}
	}
	var eventID int64
	err = s.Pool.QueryRow(ctx, `WITH cal AS (INSERT INTO mailbox_calendars(tenant_id,mailbox_id,name)
		VALUES(1,2,'Invited') RETURNING id)
		INSERT INTO mailbox_events(tenant_id,mailbox_id,calendar_id,uid,organizer,starts_at,ends_at)
		SELECT 1,2,id,'invited','organizer@notify.example','2026-12-10T09:00:00Z','2026-12-10T10:00:00Z' FROM cal RETURNING id`).Scan(&eventID)
	if err != nil {
		t.Fatal(err)
	}
	invite := outbox.Event{ID: 68, TenantID: 1, EventType: "workspace.notification.calendar_invitation", Payload: json.RawMessage(`{"attendees":["b@notify.example","a@notify.example"],"calendar_uid":"invited","organizer":"organizer@notify.example"}`)}
	if err := s.ConsumeEvent(ctx, invite); err != nil {
		t.Fatal(err)
	}
	for mailbox, want := range map[int]string{1: "/workspace/calendar", 2: fmt.Sprintf("/workspace/calendar?event=%d&date=2026-12-10", eventID)} {
		var link string
		err := s.Pool.QueryRow(ctx, `SELECT link FROM workspace.notifications WHERE mailbox_id=$1 AND type_id='calendar.invitation'`, mailbox).Scan(&link)
		if err != nil || link != want {
			t.Fatalf("mailbox %d invitation target: %q, %v", mailbox, link, err)
		}
	}
	// M5 T2b：调度闸告警事件 → 成员通知；去重键为事件 id，重放不重复，载荷不含地址。
	locked := outbox.Event{ID: 69, TenantID: 1, EventType: "workspace.notification.sync.scheduling_locked", Payload: json.RawMessage(`{"tenant_id":1,"mailbox_id":2,"source_id":9,"reason":"BREAKER"}`)}
	// 本测试只迁移到 221；类型登记由迁移 0269 提供，这里补登记同一行。
	if _, err = s.Pool.Exec(ctx, `INSERT INTO workspace.notification_types (source_app, type_id) VALUES ('core:calendar','sync.scheduling_locked') ON CONFLICT DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.ConsumeEvent(ctx, locked); err != nil {
			t.Fatal(err)
		}
	}
	var titleKey, params string
	var n int
	err = s.Pool.QueryRow(ctx, `SELECT count(*), max(title_key), max(params::text) FROM workspace.notifications WHERE mailbox_id=2 AND source_app='core:calendar' AND type_id='sync.scheduling_locked'`).Scan(&n, &titleKey, &params)
	if err != nil || n != 1 || titleKey != "workspace.notification.sync.scheduling_locked" || !strings.Contains(params, `"BREAKER"`) {
		t.Fatalf("sync scheduling notification: n=%d key=%q params=%s err=%v", n, titleKey, params, err)
	}
}

func TestWorkspaceTelegramExplicitPreferenceMigrationPG(t *testing.T) {
	ctx := t.Context()
	dsn := testdb.New(t)
	testdb.MigrateTo(t, dsn, 178)
	testdb.MigrateTo(t, dsn, 213)
	pool, err := db.OpenPlatform(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	_, err = pool.Exec(ctx, `INSERT INTO brands(slug,name) VALUES('fixture','Fixture');
	INSERT INTO tenants(brand_id,name,slug,status) VALUES(1,'Fixture','fixture','active');
	INSERT INTO domains(tenant_id,fqdn,status,verification_token,verified_at) VALUES(1,'old.example','active','t',now());
	INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash) SELECT 1,1,i::text,i::text||'@old.example','x' FROM generate_series(1,6) i;
	INSERT INTO integration.plugins(id,version,image_digest,manifest,approved_by_operator,enabled,status)
	VALUES ('telegram-bot','3.1.0','test','{"schema_version":4}',true,true,'running');
	INSERT INTO integration.plugin_account_links(tenant_id,mailbox_id,plugin_id,external_subject,delegated_scopes,preferences)
	SELECT 1,id,'telegram-bot','chat-' || id,ARRAY['mail:read'],'{"notify_enabled":true}' FROM mailboxes;
	INSERT INTO integration.mailbox_plugin_grants(tenant_id,mailbox_id,plugin_id,granted_scopes)
	SELECT 1,id,'telegram-bot',ARRAY['mail:read'] FROM mailboxes;
	UPDATE integration.mailbox_plugin_grants SET revoked_at=now() WHERE mailbox_id=4;
	UPDATE integration.plugin_account_links SET revoked_at=now() WHERE mailbox_id=5;
	INSERT INTO integration.plugin_kv(plugin_id,key,value)
	SELECT 'telegram-bot','prefs:mailbox:'||i,convert_to('{"notify_new_mail":true}','UTF8') FROM unnest(ARRAY[1,4,5]) i;
	INSERT INTO integration.plugin_kv(plugin_id,key,value) VALUES('telegram-bot','prefs:mailbox:3','{"notify_new_mail":false}'),
	('telegram-bot','prefs:mailbox:6',decode('ff','hex'));`)
	if err != nil {
		t.Fatal(err)
	}
	testdb.MigrateTo(t, dsn, 214)
	var count int
	var mailbox int64
	err = pool.QueryRow(ctx, `SELECT count(*),coalesce(max(mailbox_id),0) FROM workspace.notification_preferences WHERE source_app='core:mail' AND type_id='mail.received' AND channel='plugin:telegram-bot/telegram' AND enabled`).Scan(&count, &mailbox)
	if err != nil || count != 1 || mailbox != 1 {
		t.Fatalf("explicit retained preference: %d/%d %v", count, mailbox, err)
	}
	testdb.MigrateTo(t, dsn, 213)
	err = pool.QueryRow(ctx, `SELECT count(*) FROM integration.plugin_kv`).Scan(&count)
	if err != nil || count != 6 {
		t.Fatalf("rollback v4 data: %d %v", count, err)
	}
}
