package db_test

import (
	"testing"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/testdb"
)

// Exercise the migrations as one ordered stack with confirmed writes on both sides.
func TestAppPlatformUpgradeRollbackReupgradePG(t *testing.T) {
	ctx := t.Context()
	dsn := testdb.New(t)
	testdb.MigrateTo(t, dsn, 178)
	testdb.MigrateTo(t, dsn, 212)
	pool, err := db.OpenPlatform(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, e := pool.Exec(ctx, sql, args...); e != nil {
			t.Fatal(e)
		}
	}
	check := func(label, sql string, args ...any) {
		t.Helper()
		var ok bool
		if e := pool.QueryRow(ctx, sql, args...).Scan(&ok); e != nil || !ok {
			t.Fatalf("%s: matched=%v err=%v", label, ok, e)
		}
	}
	mail := func(subject string) {
		exec("INSERT INTO mailbox.openmail_messages(tenant_id,mailbox_id,sender,subject,text_body) VALUES(1,1,'fixture@example.test',$1,'durable body')", subject)
	}
	exec(`INSERT INTO brands(slug,name) VALUES('fixture','Fixture');
	INSERT INTO tenants(brand_id,name,slug,status) VALUES(1,'Fixture','fixture','active');
	INSERT INTO domains(tenant_id,fqdn,status,verification_token,verified_at) VALUES(1,'roundtrip.example','active','t',now());
	INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash) VALUES(1,1,'a','a@roundtrip.example','x'),(1,1,'b','b@roundtrip.example','x');
	INSERT INTO integration.plugins(id,version,active_version,image_digest,manifest,publisher,approved_by_operator,enabled,status)
	SELECT id, CASE WHEN id LIKE 'stage-%' THEN '2' ELSE '1' END,'1','old-'||id,'{"schema_version":4}','studio',true,true,
		CASE WHEN id LIKE 'stage-%' THEN 'pending_reapproval' ELSE 'running' END
	FROM unnest(ARRAY['telegram-bot','urmail-ai','stage-approve','stage-hold']) id;
	INSERT INTO integration.plugin_packages(plugin_id,version,digest,package_bytes,signature,publisher,manifest)
	SELECT id,v,v||'-'||id,convert_to('archive-'||v||'-'||id,'UTF8'),'signed-'||v,'studio',
		jsonb_build_object('schema_version', CASE WHEN v='1' THEN 4 ELSE 5 END,'version',v)
	FROM integration.plugins CROSS JOIN unnest(ARRAY['1','2']) v WHERE id IN ('stage-approve','stage-hold');
	INSERT INTO integration.plugin_account_links(tenant_id,mailbox_id,plugin_id,external_subject,delegated_scopes)
	VALUES(1,1,'telegram-bot','existing-binding',ARRAY['mail:read']),(1,2,'telegram-bot','existing-binding-b',ARRAY['mail:read']);
	INSERT INTO integration.mailbox_plugin_grants(tenant_id,mailbox_id,plugin_id,granted_scopes) VALUES(1,1,'telegram-bot',ARRAY['mail:read']),(1,2,'telegram-bot',ARRAY['mail:read']);
	INSERT INTO integration.plugin_kv(plugin_id,key,value) VALUES
		('telegram-bot','prefs:mailbox:1','{"notify_new_mail":true,"notify_login_alerts":false}'),
		('telegram-bot','prefs:mailbox:2','{"notify_new_mail":true}'),
		('urmail-ai','consent:1','{"allow_cloud":true}'),
		('urmail-ai','quota:1:'||to_char(now() AT TIME ZONE 'UTC','YYYY-MM-DD'),'{"calls":3,"tokens":40}');`)
	mail("before window")
	testdb.MigrateTo(t, dsn, 219)
	check("legacy notification and company usage", `SELECT EXISTS(SELECT 1 FROM workspace.notification_preferences WHERE mailbox_id=1 AND channel='plugin:telegram-bot/telegram' AND enabled)
		AND EXISTS(SELECT 1 FROM workspace.ai_daily_usage WHERE mailbox_id=1 AND payer='company' AND calls=3 AND tokens=40)
		AND EXISTS(SELECT 1 FROM workspace.ai_cloud_consents WHERE mailbox_id=1 AND NOT granted)`)
	exec(`UPDATE workspace.notification_preferences SET enabled=false WHERE mailbox_id=1 AND channel='plugin:telegram-bot/telegram';
	INSERT INTO workspace.notifications(tenant_id,mailbox_id,source_app,type_id,event_key,title_key,inapp,read_at)
	VALUES(1,1,'core:mail','mail.received','confirmed-note','subject',true,now());
	INSERT INTO integration.outbox_events(tenant_id,event_type,payload,next_attempt_at) VALUES(1,'workspace.notification.task_due','{"mailbox_id":1}',now()+interval '1 hour');
	INSERT INTO integration.plugin_event_deliveries(tenant_id,plugin_id,event_id,event_type,payload,next_retry_at)
	VALUES(1,'telegram-bot',444,'message.received.v1','{"mailbox_id":1}',now());
	UPDATE workspace.ai_daily_usage SET calls=4,tokens=55 WHERE mailbox_id=1 AND payer='company';
	INSERT INTO workspace.ai_daily_usage(tenant_id,mailbox_id,usage_day,payer,calls,tokens) VALUES(1,1,(now() AT TIME ZONE 'UTC')::date,'personal',2,20);
	UPDATE workspace.ai_cloud_consents SET granted=false WHERE mailbox_id=1;
	INSERT INTO workspace.ai_summary_messages(tenant_id,mailbox_id,message_key,suppressed) VALUES(1,1,'removed-summary',true);
	UPDATE integration.app_access_policies SET deny_all=true WHERE app_kind='plugin' AND app_id='stage-hold';
		INSERT INTO integration.app_access_policies(app_kind,app_id,visibility_mode,deny_all)
		VALUES('builtin','tasks','all',true),('ai_task','summary@1','all',true);
		INSERT INTO workspace.tasks(tenant_id,creator_mailbox_id,title) VALUES(1,1,'scope-protected-task');
	INSERT INTO mailbox.inbound_watermarks(tenant_id,mailbox_id,folder,last_uid,uid_validity) VALUES(1,1,'INBOX',17,99)`)
	mail("accepted on v5")
	ok := true
	state := plugin.CompatStateUpdate{Status: plugin.StatusRunning, Enabled: true, ApprovedByOperator: &ok, ApprovedScopes: []string{"mail:read"}, UpdateApprovedPermissions: true,
		ExpectedActiveVersion: "1", ActivateStagedVersion: "2", CheckedCoreVersion: "2.0.0"}
	if _, e := plugin.NewPGStore(pool.Pool).SetPluginCompatState(ctx, "stage-approve", state); e != nil {
		t.Fatalf("explicit staged approval: %v", e)
	}
	shared := func() {
		check("old archives and two independent staged decisions", `SELECT
		(SELECT count(*)=4 FROM integration.plugin_packages WHERE plugin_id IN ('stage-approve','stage-hold') AND convert_from(package_bytes,'UTF8')='archive-'||version||'-'||plugin_id AND signature='signed-'||version)
		AND EXISTS(SELECT 1 FROM integration.plugins WHERE id='stage-approve' AND active_version='2' AND image_digest='2-stage-approve' AND enabled AND approved_scopes=ARRAY['mail:read'])
		AND EXISTS(SELECT 1 FROM integration.plugins WHERE id='stage-hold' AND active_version='1' AND version='2' AND status='pending_reapproval')`)
	}
	shared()
	testdb.MigrateTo(t, dsn, 212)
	shared()
	check("v4 revocations, unaffected preferences and spent quota", `SELECT
		(SELECT convert_from(value,'UTF8')::jsonb='{"notify_new_mail":false,"notify_login_alerts":false}' FROM integration.plugin_kv WHERE plugin_id='telegram-bot' AND key='prefs:mailbox:1')
		AND (SELECT (convert_from(value,'UTF8')::jsonb->>'allow_cloud')::boolean=false FROM integration.plugin_kv WHERE plugin_id='urmail-ai' AND key='consent:1')
		AND (SELECT convert_from(value,'UTF8')::jsonb='{"calls":4,"tokens":55}' FROM integration.plugin_kv WHERE plugin_id='urmail-ai' AND key LIKE 'quota:1:%')
		AND NOT (SELECT enabled FROM integration.plugins WHERE id='urmail-ai')
		AND (SELECT visibility_mode='custom' AND cardinality(domain_ids)+cardinality(department_ids)+cardinality(group_ids)=0 FROM integration.plugin_visibility_policies WHERE plugin_id='stage-hold')
		AND NOT EXISTS(SELECT 1 FROM integration.outbox_events WHERE event_type LIKE 'workspace.notification.%')`)
	check("v4 cannot read restricted built-in data", `SELECT count(*)=0 FROM workspace.tasks WHERE title='scope-protected-task'`)
	check("archived delivery state inaccessible to tenant apps", `SELECT NOT has_schema_privilege('urmail_app','urmail_notifications_0214_rollback','USAGE') AND NOT has_schema_privilege('urmail_app','urmail_plugin_events_0217_rollback','USAGE')`)
	check("unchanged member remains opted in on old core", `SELECT (convert_from(value,'UTF8')::jsonb->>'notify_new_mail')::boolean FROM integration.plugin_kv WHERE plugin_id='telegram-bot' AND key='prefs:mailbox:2'`)
	exec(`UPDATE integration.plugin_kv SET value='{"notify_new_mail":false}' WHERE plugin_id='telegram-bot' AND key='prefs:mailbox:2'`)
	mail("accepted after rollback")
	exec(`UPDATE integration.plugin_kv SET value='{"calls":6,"tokens":70}' WHERE plugin_id='urmail-ai' AND key LIKE 'quota:1:%'`)
	testdb.MigrateTo(t, dsn, 219)
	shared()
	check("mail accepted before, during and after the window", `SELECT count(*)=3 FROM mailbox.openmail_messages WHERE mailbox_id=1 AND text_body='durable body'`)
	check("restricted built-in data retained", `SELECT count(*)=1 FROM workspace.tasks WHERE title='scope-protected-task'`)
	for _, app := range []struct{ kind, id string }{{plugin.AppBuiltin, "tasks"}, {plugin.AppAITask, "summary@1"}} {
		visible, err := plugin.NewPGWorkspaceAccessStore(pool.Pool).IsEnabled(ctx, app.kind, app.id, 1, 1)
		if err != nil || visible {
			t.Fatalf("revoked %s/%s became visible: %v %v", app.kind, app.id, visible, err)
		}
	}
	check("notification read history", `SELECT read_at IS NOT NULL FROM workspace.notifications WHERE event_key='confirmed-note'`)
	check("disabled member notification", `SELECT EXISTS(SELECT 1 FROM workspace.notification_preferences WHERE mailbox_id=1 AND NOT enabled AND channel='plugin:telegram-bot/telegram')`)
	check("notification revocation on the old core wins", `SELECT EXISTS(SELECT 1 FROM workspace.notification_preferences WHERE mailbox_id=2 AND NOT enabled AND channel='plugin:telegram-bot/telegram')`)
	check("pending private outbox", `SELECT EXISTS(SELECT 1 FROM integration.outbox_events WHERE event_type='workspace.notification.task_due')`)
	check("pending plugin delivery", `SELECT EXISTS(SELECT 1 FROM integration.plugin_event_deliveries WHERE event_id=444 AND status='pending')`)
	check("inbound IMAP generation", `SELECT EXISTS(SELECT 1 FROM mailbox.inbound_watermarks WHERE mailbox_id=1 AND last_uid=17 AND uid_validity=99)`)
	check("current consent, spent usage and manual deletion survive both transitions", `SELECT
		EXISTS(SELECT 1 FROM workspace.ai_cloud_consents WHERE mailbox_id=1 AND NOT granted)
		AND EXISTS(SELECT 1 FROM workspace.ai_daily_usage WHERE mailbox_id=1 AND payer='company' AND calls=6 AND tokens=70)
		AND EXISTS(SELECT 1 FROM workspace.ai_daily_usage WHERE mailbox_id=1 AND payer='personal' AND calls=2 AND tokens=20)
		AND EXISTS(SELECT 1 FROM workspace.ai_summary_messages WHERE mailbox_id=1 AND message_key='removed-summary' AND suppressed)
		AND (SELECT visibility_mode='custom' AND cardinality(domain_ids)+cardinality(department_ids)+cardinality(group_ids)=0 FROM integration.app_access_policies WHERE app_id='stage-hold' AND app_kind='plugin')`)
}
