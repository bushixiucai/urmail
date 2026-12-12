package plugin

// 旧核心 → 新核心升级演练（M0「回归基线」）。
//
// 做法：把一个库迁移到「旧核心」状态（迁移 0222，即 v2.6.0 的最后一个迁移），按真实 v5 清单
// 安装三个官方应用（含包、启用状态、批准范围、KV 配置、账号绑定、成员授权、可见范围策略、
// hooks / capabilities / 事件订阅派生表），然后：
//
//  1. 用生产迁移器（db.Migrator.Up）升级到当前仓库的最新迁移；
//  2. 断言所有插件相关表的数据与启用状态逐行不变（仅比较 0222 时已存在的列，新迁移新增的列
//     与 updated_at 忽略）；
//  3. 用 PGStore 的真实读取路径重新读出三个应用，核对启用状态并确认清单仍可被评估为兼容；
//  4. 若最新迁移高于 0222（M1 起会出现 0223+），再回退到 0222 并重新升级，同样断言数据不变
//     （验证 down/up 对既有插件数据无损）。当前仓库最新迁移就是 0222 时，第 1、4 步是空操作，
//     但演练框架已就位，后续新增迁移时自动生效。
//
// 无 PG（未设置 URMAIL_TEST_DATABASE_URL）时由 testdb.New 自动跳过。

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"net/url"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/testdb"
)

const oldCoreMigration uint = 222

// drillTables 是演练快照覆盖的插件相关表。
var drillTables = []string{
	"plugins", "plugin_packages", "plugin_kv", "plugin_hooks", "plugin_capabilities",
	"plugin_event_subscriptions", "plugin_account_links", "plugin_domain_scopes",
	"plugin_trusted_publishers", "plugin_preserved_configs", "mailbox_plugin_grants", "app_access_policies",
}

func latestMigrationVersion(t *testing.T) uint {
	t.Helper()
	entries, err := fs.ReadDir(db.FS(), ".")
	if err != nil {
		t.Fatal(err)
	}
	var latest uint
	for _, e := range entries {
		var n uint
		name := e.Name()
		if len(name) > 5 && name[4] == '_' {
			if _, scanErr := fmt.Sscanf(name, "%d", &n); scanErr == nil && n > latest {
				latest = n
			}
		}
	}
	if latest == 0 {
		t.Fatal("no migrations found")
	}
	return latest
}

type drillSnapshot map[string][]string // table -> 排序后的行 JSON

// tableColumns 返回表当前的列名（按序）。
func tableColumns(ctx context.Context, t *testing.T, conn *pgx.Conn, table string) []string {
	t.Helper()
	rows, err := conn.Query(ctx, `SELECT column_name FROM information_schema.columns
		WHERE table_schema='integration' AND table_name=$1 ORDER BY ordinal_position`, table)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var cols []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			t.Fatal(err)
		}
		cols = append(cols, c)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return cols
}

// takeSnapshot 只取 baseCols 中的列（排除 updated_at）。
func takeSnapshot(ctx context.Context, t *testing.T, conn *pgx.Conn, baseCols map[string][]string) drillSnapshot {
	t.Helper()
	out := make(drillSnapshot, len(drillTables))
	for _, table := range drillTables {
		var exprs []string
		for _, c := range baseCols[table] {
			if c == "updated_at" {
				continue
			}
			exprs = append(exprs, fmt.Sprintf("%s, to_jsonb(t.%s)", quoteLit(c), pgx.Identifier{c}.Sanitize()))
		}
		sql := fmt.Sprintf(`SELECT jsonb_build_object(%s)::text FROM integration.%s t`, strings.Join(exprs, ", "), pgx.Identifier{table}.Sanitize())
		rows, err := conn.Query(ctx, sql)
		if err != nil {
			t.Fatalf("snapshot %s: %v", table, err)
		}
		var lines []string
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			lines = append(lines, s)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		sort.Strings(lines)
		out[table] = lines
	}
	return out
}

func quoteLit(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

func compareSnapshots(t *testing.T, stage string, before, after drillSnapshot) {
	t.Helper()
	for _, table := range drillTables {
		if !reflect.DeepEqual(before[table], after[table]) {
			t.Errorf("%s: integration.%s changed (rows before=%d after=%d)\n--- before ---\n%s\n--- after ---\n%s",
				stage, table, len(before[table]), len(after[table]),
				strings.Join(before[table], "\n"), strings.Join(after[table], "\n"))
		}
	}
}

func upgradeWithMigrator(ctx context.Context, t *testing.T, dsn string) {
	t.Helper()
	target, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	params := target.Query()
	params.Set("role", "urmail_migrate")
	target.RawQuery = params.Encode()
	migrator, err := db.NewMigrator(target.String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := migrator.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err := migrator.Up(ctx); err != nil {
		t.Fatalf("production Migrator.Up from the old-core state: %v", err)
	}
}

func TestOfficialAppsOldCoreToNewCoreUpgradeDrillPG(t *testing.T) {
	ctx := context.Background()
	dsn := testdb.New(t)
	// 迁移 0179 仍引用已退役角色：历史链分两步应用（同 migration_0211_pg_test）。
	testdb.MigrateTo(t, dsn, 178)
	testdb.MigrateTo(t, dsn, oldCoreMigration)

	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	mustExec := func(sql string, args ...any) {
		t.Helper()
		if _, err := conn.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("exec %q: %v", sql, err)
		}
	}

	// 租户 / 域名 / 邮箱：账号绑定与成员授权需要的外键。
	mustExec(`INSERT INTO brands(slug,name) VALUES('fixture','Fixture');
		INSERT INTO tenants(brand_id,name,slug,status) VALUES(1,'Fixture','fixture','active');
		INSERT INTO domains(tenant_id,fqdn,status,verification_token,verified_at) VALUES(1,'drill.example','active','t',now());
		INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash)
		VALUES(1,1,'a','a@drill.example','x'),(1,1,'b','b@drill.example','x')`)

	type installed struct {
		enabled       bool
		status        string
		scopes        []string
		hostCaps      []string
		approvedHosts []string
	}
	want := map[string]installed{}
	for _, id := range officialAppIDs {
		m, raw := loadOfficialAppManifest(t, id)
		sum := sha256.Sum256([]byte("fixture-archive-" + id))
		digest := "sha256:" + hex.EncodeToString(sum[:])

		// 启用状态按现实的混合形态安排：邮件源与 Telegram 已启用，AI 已安装但未启用（默认关闭）。
		inst := installed{enabled: id != "urmail-ai", status: "running"}
		if !inst.enabled {
			inst.status = "installed"
		}
		if inst.enabled {
			inst.scopes = slices.Clone(m.DelegatedScopes)
			inst.hostCaps = slices.Clone(m.HostCapabilities)
			inst.approvedHosts = slices.Clone(m.AllowedHosts)
		}
		want[id] = inst

		mustExec(`INSERT INTO integration.plugins
			(id, version, active_version, image_digest, manifest, publisher, approved_by_operator, enabled, status,
			 approved_scopes, approved_hosts, approved_host_capabilities, hook_approval_recorded, auto_update, install_source, checked_core_version)
			VALUES ($1,$2,$2,$3,$4::jsonb,$5,$6,$7,$8,$9,$10,$11,true,true,'catalog','2.6.0')`,
			id, m.Version, digest, string(raw), m.Publisher, inst.enabled, inst.enabled, inst.status,
			nonNil(inst.scopes), nonNil(inst.approvedHosts), nonNil(inst.hostCaps))
		mustExec(`INSERT INTO integration.plugin_packages(plugin_id, version, digest, package_bytes, signature, publisher, manifest)
			VALUES ($1,$2,$3,$4,$5,$6,$7::jsonb)`,
			id, m.Version, digest, []byte("fixture-archive-"+id), "sig-"+id, m.Publisher, string(raw))

		// 与安装流程一致的派生表（hooks / capabilities / 事件订阅）。
		for _, h := range m.Hooks {
			mustExec(`INSERT INTO integration.plugin_hooks(plugin_id, stage, priority, timeout_ms, fail_policy, security_critical, enabled)
				VALUES ($1,$2,$3,$4,$5,$6,$7)`, id, h.Stage, h.Priority, h.TimeoutMS, h.FailPolicy, h.SecurityCritical, inst.enabled)
		}
		for _, c := range m.Provides {
			mustExec(`INSERT INTO integration.plugin_capabilities(plugin_id, capability, enabled) VALUES ($1,$2,$3)`, id, c, inst.enabled)
		}
		for _, ev := range m.DeclaredEvents() {
			mustExec(`INSERT INTO integration.plugin_event_subscriptions(plugin_id, event_type, enabled) VALUES ($1,$2,$3)`, id, ev, inst.enabled)
		}
	}

	// 运行态数据：配置 KV、账号绑定、成员授权、应用可见范围策略、可信发布者、保留配置。
	mustExec(`INSERT INTO integration.plugin_kv(plugin_id, key, value) VALUES
		('telegram-bot','prefs:mailbox:1', convert_to('{"notify_new_mail":true}','UTF8')),
		('external-mail','cursor:acct1', convert_to('{"uid":42}','UTF8')),
		('urmail-ai','consent:1', convert_to('{"allow_cloud":false}','UTF8'))`)
	mustExec(`INSERT INTO integration.plugin_account_links(tenant_id, plugin_id, mailbox_id, external_subject, delegated_scopes)
		VALUES (1,'telegram-bot',1,'tg-1',ARRAY['mail:read']),(1,'telegram-bot',2,'tg-2',ARRAY['mail:read'])`)
	mustExec(`INSERT INTO integration.mailbox_plugin_grants(tenant_id, mailbox_id, plugin_id, granted_scopes)
		VALUES (1,1,'telegram-bot',ARRAY['mail:read']),(1,1,'external-mail',ARRAY['source.mail:read'])`)
	mustExec(`INSERT INTO integration.plugin_domain_scopes(plugin_id, domain_id) VALUES ('external-mail',1)`)
	mustExec(`INSERT INTO integration.plugin_preserved_configs(plugin_id, config_encrypted, publisher)
		VALUES ('retired-app','enc:blob','urmail-official')`)
	mustExec(`INSERT INTO integration.app_access_policies(app_kind, app_id, visibility_mode, deny_all)
		VALUES ('plugin','external-mail','all',false),('plugin','urmail-ai','custom',false),('builtin','tasks','all',false)
		ON CONFLICT DO NOTHING`)
	mustExec(`INSERT INTO integration.plugin_trusted_publishers(publisher, public_key_b64, builtin)
		VALUES ('drill-publisher','AAAA',false) ON CONFLICT DO NOTHING`)

	// 基线快照：列集合取自 0222 的实际表结构。
	baseCols := make(map[string][]string, len(drillTables))
	for _, table := range drillTables {
		cols := tableColumns(ctx, t, conn, table)
		if len(cols) == 0 {
			t.Fatalf("integration.%s does not exist at migration %d", table, oldCoreMigration)
		}
		baseCols[table] = cols
	}
	before := takeSnapshot(ctx, t, conn, baseCols)
	if n := len(before["plugins"]); n != len(officialAppIDs) {
		t.Fatalf("expected %d installed official apps, snapshot has %d", len(officialAppIDs), n)
	}
	if len(before["plugin_packages"]) != len(officialAppIDs) || len(before["plugin_kv"]) != 3 {
		t.Fatalf("fixture not installed as expected: packages=%d kv=%d", len(before["plugin_packages"]), len(before["plugin_kv"]))
	}

	// 1) 旧核心 → 新核心：生产迁移器升级到最新迁移。
	latest := latestMigrationVersion(t)
	upgradeWithMigrator(ctx, t, dsn)
	// 迁移后连接可能因 DDL 失效，重新建立。
	_ = conn.Close(ctx)
	conn, err = pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	afterUp := takeSnapshot(ctx, t, conn, baseCols)
	compareSnapshots(t, fmt.Sprintf("after upgrade %d->%d", oldCoreMigration, latest), before, afterUp)

	// 2) 用真实读取路径确认启用状态、清单与兼容性。
	pool, err := db.OpenPlatform(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	store := NewPGStore(pool.Pool)
	core := contracts.CurrentCoreContracts(regressionCoreVersion)
	for _, id := range officialAppIDs {
		rec, err := store.GetPlugin(ctx, id)
		if err != nil {
			t.Fatalf("GetPlugin(%s) after upgrade: %v", id, err)
		}
		w := want[id]
		if rec.Enabled != w.enabled || rec.ApprovedByOperator != w.enabled || rec.Status != w.status {
			t.Errorf("%s: enabled/approved/status = %v/%v/%q, want %v/%v/%q",
				id, rec.Enabled, rec.ApprovedByOperator, rec.Status, w.enabled, w.enabled, w.status)
		}
		if !slices.Equal(rec.ApprovedScopes, w.scopes) || !slices.Equal(rec.ApprovedHostCapabilities, w.hostCaps) {
			t.Errorf("%s: approvals changed: scopes=%v caps=%v", id, rec.ApprovedScopes, rec.ApprovedHostCapabilities)
		}
		if report := evaluateManifestCompat(core, rec.Manifest); !report.Compatible {
			t.Errorf("%s: stored manifest incompatible after upgrade: %+v", id, report.FailedContracts)
		}
		if got := rec.Manifest.PermissionSnapshot(); !reflect.DeepEqual(got, mustManifest(t, id).PermissionSnapshot()) {
			t.Errorf("%s: stored manifest permission snapshot differs from the fixture", id)
		}
	}
	if recs, corrupt, err := store.ListPluginsTolerant(ctx); err != nil || len(corrupt) != 0 || len(recs) != len(officialAppIDs) {
		t.Errorf("ListPluginsTolerant: recs=%d corrupt=%v err=%v", len(recs), corrupt, err)
	}

	// 3) 若存在高于 0222 的迁移：回退到旧核心再升级，插件数据仍不变（down/up 无损）。
	if latest > oldCoreMigration {
		testdb.MigrateTo(t, dsn, oldCoreMigration)
		_ = conn.Close(ctx)
		conn, err = pgx.Connect(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		afterDown := takeSnapshot(ctx, t, conn, baseCols)
		compareSnapshots(t, "after rollback to old core", before, afterDown)

		upgradeWithMigrator(ctx, t, dsn)
		_ = conn.Close(ctx)
		conn, err = pgx.Connect(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		afterReup := takeSnapshot(ctx, t, conn, baseCols)
		compareSnapshots(t, "after re-upgrade", before, afterReup)
	} else {
		t.Logf("latest migration is %d (== old core): upgrade/rollback legs are no-ops until 0223+ lands", latest)
	}
}

func mustManifest(t *testing.T, id string) Manifest {
	t.Helper()
	m, _ := loadOfficialAppManifest(t, id)
	return m
}
