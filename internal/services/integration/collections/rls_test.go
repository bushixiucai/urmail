package collections_test

import (
	"testing"

	"github.com/jackc/pgx/v5"

	dc "github.com/bushixiucai/urmail/internal/domain/collections"
)

// 受限角色（urmail_app）绕过服务层直接写 SQL 的拒绝路径：
// 可见性、所有者、不可变列、配额、定义 / 用量表、物理删除都由数据库自己强制。
func TestRestrictedRoleDirectSQLIsDenied(t *testing.T) {
	h := newHarness(t)
	h.mustDeclare(appA, 1, func(d *dc.Declaration) { d.Quota = &dc.Quota{MaxRecords: 4, MaxBytes: 1 << 20} })
	h.mustInsert(appA, h.m1, "r1", taskOpen, dc.VisibilityOwner, nil)
	shared := h.mustInsert(appA, h.m1, "r2", `{"title":"共享","status":"open"}`, dc.VisibilityApp, nil)

	// 1. SELECT：m2 只看得到 app 记录；没有邮箱上下文什么都看不到；其它租户什么都看不到。
	count := func(tenant, mailbox int64) int {
		var n int
		h.asMember(tenant, mailbox, func(tx pgx.Tx) {
			if err := tx.QueryRow(h.ctx, `SELECT count(*) FROM integration.collection_records`).Scan(&n); err != nil {
				t.Fatal(err)
			}
		})
		return n
	}
	if n := count(h.tenant, h.m1); n != 2 {
		t.Fatalf("m1 sees %d", n)
	}
	if n := count(h.tenant, h.m2); n != 1 {
		t.Fatalf("m2 sees %d, want only the app-visible record", n)
	}
	if n := count(h.tenant, 0); n != 0 {
		t.Fatalf("no mailbox context must see nothing, saw %d", n)
	}
	if n := count(h.tenant2, h.other); n != 0 {
		t.Fatalf("other tenant sees %d", n)
	}
	if n := count(h.tenant2, h.m2); n != 0 {
		t.Fatalf("forged tenant/mailbox pairing sees %d", n)
	}

	deny := func(name, sql string, args ...any) {
		t.Helper()
		h.asMember(h.tenant, h.m2, func(tx pgx.Tx) {
			_, err := tx.Exec(h.ctx, sql, args...)
			if err == nil {
				t.Fatalf("%s: expected the statement to be rejected", name)
			}
			t.Logf("%s -> %v", name, pgCode(err))
		})
	}
	// 2. 物理删除、TRUNCATE、改定义 / 用量：无权限。
	deny("delete record", `DELETE FROM integration.collection_records`)
	deny("truncate", `TRUNCATE integration.collection_records`)
	deny("insert def", `INSERT INTO integration.collection_defs(tenant_id,app_id,name,schema_version,declaration,visibility_modes) VALUES($1,'x-app','x',1,'{}',ARRAY['owner'])`, h.tenant)
	deny("update def", `UPDATE integration.collection_defs SET read_only=false`)
	deny("update usage", `UPDATE integration.collection_usage SET max_records = 1000000`)
	deny("delete usage", `DELETE FROM integration.collection_usage`)
	deny("delete defs", `DELETE FROM integration.collection_defs`)
	deny("update ledger", `UPDATE integration.collection_requests SET op='x'`)
	// 3. 伪造所有者 / 越权插入。
	deny("insert as another owner", `INSERT INTO integration.collection_records(tenant_id,app_id,collection,owner_mailbox_id,visibility,data,schema_version,size_bytes)
		VALUES($1,$2,'tasks',$3,'app','{"title":"x","status":"open"}',1,10)`, h.tenant, appA, h.m1)
	deny("insert into another tenant", `INSERT INTO integration.collection_records(tenant_id,app_id,collection,owner_mailbox_id,visibility,data,schema_version,size_bytes)
		VALUES($1,$2,'tasks',$3,'app','{"title":"x","status":"open"}',1,10)`, h.tenant2, appA, h.m2)
	deny("insert into a disabled app", `INSERT INTO integration.collection_records(tenant_id,app_id,collection,owner_mailbox_id,visibility,data,schema_version,size_bytes)
		VALUES($1,$2,'tasks',$3,'app','{"title":"x","status":"open"}',1,10)`, h.tenant, appOff, h.m2)
	deny("scoped insert outside own scope", `INSERT INTO integration.collection_records(tenant_id,app_id,collection,owner_mailbox_id,visibility,scope_kind,scope_ref,data,schema_version,size_bytes)
		VALUES($1,$2,'tasks',$3,'scoped','domain',$4,'{"title":"x","status":"open"}',1,10)`, h.tenant, appA, h.m2, h.d2)

	// 4. 触发器守卫：未声明的集合、不可变列、改他人记录的可见性、字节 / 记录配额。
	expect := func(name, state, sql string, args ...any) {
		t.Helper()
		h.asMember(h.tenant, h.m2, func(tx pgx.Tx) {
			_, err := tx.Exec(h.ctx, sql, args...)
			if got := pgCode(err); got != state {
				t.Fatalf("%s: SQLSTATE %q (%v), want %s", name, got, err, state)
			}
		})
	}
	insertSQL := `INSERT INTO integration.collection_records(tenant_id,app_id,collection,owner_mailbox_id,visibility,data,schema_version,size_bytes)
		VALUES($1,$2,$3,$4,'app','{"title":"x","status":"open"}',1,$5)`
	expect("undeclared collection", "UR003", insertSQL, h.tenant, appA, "ghost", h.m2, 10)
	expect("immutable owner", "UR007", `UPDATE integration.collection_records SET owner_mailbox_id = $1 WHERE id = $2::uuid`, h.m2, shared.ID)
	expect("immutable collection", "UR007", `UPDATE integration.collection_records SET collection = 'other' WHERE id = $1::uuid`, shared.ID)
	expect("visibility of someone else's record", "UR008", `UPDATE integration.collection_records SET visibility = 'owner' WHERE id = $1::uuid`, shared.ID)
	expect("byte quota", "UR002", insertSQL, h.tenant, appA, "tasks", h.m2, 1<<30)
	// 记录配额：配额 4，已有 2 条；再插 2 条后第 5 条被拒。
	h.asMember(h.tenant, h.m2, func(tx pgx.Tx) {
		for i := 0; i < 2; i++ {
			if _, err := tx.Exec(h.ctx, insertSQL, h.tenant, appA, "tasks", h.m2, 10); err != nil {
				t.Fatalf("insert %d: %v", i, err)
			}
		}
		_, err := tx.Exec(h.ctx, insertSQL, h.tenant, appA, "tasks", h.m2, 10)
		if pgCode(err) != "UR001" {
			t.Fatalf("record quota: %v", err)
		}
	})
	// 5. 越权更新 / 软删除 owner 记录：行不可见，影响 0 行。
	h.asMember(h.tenant, h.m2, func(tx pgx.Tx) {
		tag, err := tx.Exec(h.ctx, `UPDATE integration.collection_records SET deleted_at = now() WHERE visibility = 'owner'`)
		if err != nil || tag.RowsAffected() != 0 {
			t.Fatalf("m2 must not touch owner records: rows=%d err=%v", tag.RowsAffected(), err)
		}
	})
	// 6. 唯一键表同样受可见性约束：m2 看不到 m1 的 owner 记录对应的键。
	h.asMember(h.tenant, h.m2, func(tx pgx.Tx) {
		var n int
		if err := tx.QueryRow(h.ctx, `SELECT count(*) FROM integration.collection_unique_keys`).Scan(&n); err != nil || n != 0 {
			t.Fatalf("unique keys visible: %d %v", n, err)
		}
		// 7. 幂等账本只属于自己的邮箱。
		if err := tx.QueryRow(h.ctx, `SELECT count(*) FROM integration.collection_requests`).Scan(&n); err != nil || n != 0 {
			t.Fatalf("ledger of other mailboxes visible: %d %v", n, err)
		}
	})
	// 8. 可见性函数只回答「当前邮箱」。
	h.asMember(h.tenant, h.m3, func(tx pgx.Tx) {
		var scopes int
		if err := tx.QueryRow(h.ctx, `SELECT count(*) FROM public.urmail_collection_member_scopes() WHERE kind = 'department'`).Scan(&scopes); err != nil || scopes != 0 {
			t.Fatalf("m3 has no department, got %d %v", scopes, err)
		}
	})
}
