package trash

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
	"github.com/bushixiucai/urmail/internal/telemetry"
)

// PurgeBatch 是每分钟清理的行数预算（事件与联系人共享，存量墓碑与普通到期墓碑共享，设计 §4.7 / §9.3.1）。
const PurgeBatch = 500

// writeAudit 在事务内写一条审计事实（只含标识与数量，绝不含日程 / 联系人内容）。
func writeAudit(ctx context.Context, tx pgx.Tx, tenantID int64, action, targetType, targetID string, detail map[string]any) error {
	raw, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	var tenant any
	if tenantID > 0 {
		tenant = tenantID
	}
	_, err = tx.Exec(ctx, `INSERT INTO audit_logs(tenant_id, action, target_type, target_id, detail) VALUES($1, $2, $3, $4, $5::jsonb)`,
		tenant, action, targetType, targetID, string(raw))
	return err
}

// hardDelete 在 tx 内永久删除一邮箱的若干墓碑，并按 §4.7 同事务清理映射 / 出站残留 / change 行、提升 sync floor。
// 它不产生任何上游操作（捕获触发器只捕获 INSERT / UPDATE）。
//
//   - viaWriter=true（成员的「永久删除 / 清空」）：以条目所在链路的身份写入，通过只读镜像 / 初始化中 / 只读条目的守卫，
//     删除一条墓碑本来就不是可推送的变更；
//   - viaWriter=false（清理器）：依赖迁移 0262 放行规则的 urmail.trash_purge，只允许已过期的墓碑。
//
// 返回实际删除的行数。
func hardDelete(ctx context.Context, tx pgx.Tx, owner Owner, spec kindSpec, ids []int64, viaWriter bool) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	groups := map[int64][]int64{0: ids}
	if viaWriter {
		groups = map[int64][]int64{}
		rows, err := tx.Query(ctx, fmt.Sprintf(`SELECT t.id, coalesce(s.id, 0) FROM %[1]s t
			LEFT JOIN workspace.dav_sources s ON s.tenant_id = t.tenant_id AND s.mailbox_id = t.mailbox_id
			       AND s.kind = '%[2]s' AND s.collection_id = t.%[3]s
			WHERE t.tenant_id = $1 AND t.mailbox_id = $2 AND t.id = ANY($3)`, spec.table, spec.linkKind, spec.collectionCol),
			owner.TenantID, owner.MailboxID, ids)
		if err != nil {
			return 0, err
		}
		for rows.Next() {
			var id, link int64
			if err = rows.Scan(&id, &link); err != nil {
				rows.Close()
				return 0, err
			}
			groups[link] = append(groups[link], id)
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			return 0, err
		}
	} else if err := setLocal(ctx, tx, synctypes.GUCTrashPurge, "on"); err != nil {
		return 0, err
	}

	var total, maxChange int64
	for link, group := range groups {
		if viaWriter {
			writer := ""
			if link > 0 {
				writer = strconv.FormatInt(link, 10)
			}
			if err := setLocal(ctx, tx, synctypes.GUCDAVSourceID, writer); err != nil {
				return 0, err
			}
		}
		if spec.resource == "contact" {
			if _, err := tx.Exec(ctx, `DELETE FROM mailbox_contact_group_members WHERE tenant_id = $1 AND mailbox_id = $2 AND contact_id = ANY($3)`,
				owner.TenantID, owner.MailboxID, group); err != nil {
				return 0, err
			}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM workspace.dav_source_items i
			USING workspace.dav_sources s
			WHERE i.tenant_id = $1 AND i.mailbox_id = $2 AND i.resource_id = ANY($3)
			  AND s.id = i.source_id AND s.tenant_id = i.tenant_id AND s.mailbox_id = i.mailbox_id AND s.kind = $4`,
			owner.TenantID, owner.MailboxID, group, spec.linkKind); err != nil {
			return 0, err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM workspace.sync_outbox WHERE tenant_id = $1 AND mailbox_id = $2 AND kind = $3 AND local_id = ANY($4)`,
			owner.TenantID, owner.MailboxID, spec.linkKind, group); err != nil {
			return 0, err
		}
		var groupMax *int64
		if err := tx.QueryRow(ctx, `WITH d AS (DELETE FROM mailbox_changes WHERE tenant_id = $1 AND mailbox_id = $2
				AND resource_type = $3 AND resource_id = ANY($4) RETURNING id) SELECT max(id) FROM d`,
			owner.TenantID, owner.MailboxID, spec.resource, group).Scan(&groupMax); err != nil {
			return 0, err
		}
		if groupMax != nil && *groupMax > maxChange {
			maxChange = *groupMax
		}
		extra := ""
		if !viaWriter {
			extra = " AND purge_after < now()"
		}
		tag, err := tx.Exec(ctx, fmt.Sprintf(`DELETE FROM %s WHERE tenant_id = $1 AND mailbox_id = $2 AND id = ANY($3) AND deleted_at IS NOT NULL%s`, spec.table, extra),
			owner.TenantID, owner.MailboxID, group)
		if err != nil {
			return 0, err
		}
		total += tag.RowsAffected()
	}
	if viaWriter {
		if err := setLocal(ctx, tx, synctypes.GUCDAVSourceID, ""); err != nil {
			return 0, err
		}
	}
	if maxChange > 0 {
		if err := bumpFloor(ctx, tx, owner, spec.resource, maxChange); err != nil {
			return 0, err
		}
	}
	return total, nil
}

// bumpFloor 把邮箱某类资源的设备游标下限提升到不低于 floor（GREATEST，单调不减）。
func bumpFloor(ctx context.Context, tx pgx.Tx, owner Owner, resourceType string, floor int64) error {
	_, err := tx.Exec(ctx, `INSERT INTO mailbox_sync_floors(tenant_id, mailbox_id, resource_type, floor_change_id, updated_at)
		VALUES($1, $2, $3, $4, now())
		ON CONFLICT (tenant_id, mailbox_id, resource_type) DO UPDATE
		   SET floor_change_id = GREATEST(mailbox_sync_floors.floor_change_id, EXCLUDED.floor_change_id), updated_at = now()`,
		owner.TenantID, owner.MailboxID, resourceType, floor)
	return err
}

// PurgeResult 是一次清理的统计。
type PurgeResult struct {
	Events, Contacts int64
	LegacyExpired    int64
	Mailboxes        int
}

// Purger 是回收站清理 worker（设计 §4.7，每分钟一次、批 500）。Pool 必须是平台池（跨邮箱）。
type Purger struct {
	Pool  *db.Pool
	Batch int
	// Now 注入时钟（门控判断 armed_at）；为空取 time.Now。
	Now func() time.Time

	tick       atomic.Uint64
	lastSample atomic.Int64
}

// NewPurger 构造清理器。
func NewPurger(pool *db.Pool) *Purger { return &Purger{Pool: pool, Batch: PurgeBatch} }

func (p *Purger) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

// Tick 执行一次清理：先读取存量墓碑门控（stage ∈ {purge,done} 且未暂停且已上膛），
// 再在预算内（事件与联系人轮流优先）永久删除已过期的墓碑。清理不产生任何上游操作。
func (p *Purger) Tick(ctx context.Context) (PurgeResult, error) {
	var res PurgeResult
	if p == nil || p.Pool == nil {
		return res, ErrInvalid
	}
	budget := p.Batch
	if budget <= 0 {
		budget = PurgeBatch
	}
	order := []kindSpec{}
	events, _ := specFor(KindEvent)
	contacts, _ := specFor(KindContact)
	if p.tick.Add(1)%2 == 1 {
		order = append(order, events, contacts)
	} else {
		order = append(order, contacts, events)
	}
	mailboxes := map[Owner]struct{}{}
	for _, spec := range order {
		if budget <= 0 {
			break
		}
		n, legacy, err := p.purgeKind(ctx, spec, budget, mailboxes)
		if err != nil {
			return res, err
		}
		budget -= int(n)
		if spec.resource == "event" {
			res.Events += n
		} else {
			res.Contacts += n
		}
		res.LegacyExpired += legacy
	}
	res.Mailboxes = len(mailboxes)
	telemetry.TrashPurged("event", res.Events)
	telemetry.TrashPurged("contact", res.Contacts)
	p.sampleItems(ctx)
	return res, nil
}

// sampleInterval 是 urmail_trash_items 的采样间隔；采样失败只影响指标，不影响清理。
const sampleInterval = 10 * time.Minute

func (p *Purger) sampleItems(ctx context.Context) {
	now := p.now()
	last := p.lastSample.Load()
	if last != 0 && now.Sub(time.Unix(0, last)) < sampleInterval {
		return
	}
	if !p.lastSample.CompareAndSwap(last, now.UnixNano()) {
		return
	}
	for _, spec := range []kindSpec{{table: "mailbox_events", resource: "event"}, {table: "mailbox_contacts", resource: "contact"}} {
		var n int64
		// 只统计成员可见的条目（存量墓碑在打标为 legacy 前不可见）。
		if err := p.Pool.QueryRow(ctx, fmt.Sprintf(`SELECT count(*) FROM %s WHERE deleted_at IS NOT NULL AND purge_after IS NOT NULL AND trashed_by <> 'legacy_expired'`, spec.table)).Scan(&n); err != nil {
			return
		}
		telemetry.TrashItems(spec.resource, n)
	}
}

type purgeCandidate struct {
	id      int64
	tenant  int64
	mailbox int64
	legacy  bool
}

// purgeKind 在一个事务内清理至多 limit 行。门控状态行以 FOR UPDATE 读取：清理与 pause / abort 互斥，
// pause 在当前批提交之后生效。
func (p *Purger) purgeKind(ctx context.Context, spec kindSpec, limit int, mailboxes map[Owner]struct{}) (int64, int64, error) {
	tx, err := p.Pool.PlatformTx(ctx)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	state, found, err := lockState(ctx, tx)
	if err != nil {
		return 0, 0, err
	}
	allowLegacy := found && state.allowsPurge(p.now())

	rows, err := tx.Query(ctx, fmt.Sprintf(`SELECT id, tenant_id, mailbox_id, trashed_by = 'legacy_expired' FROM %s
		WHERE deleted_at IS NOT NULL AND purge_after IS NOT NULL AND purge_after < now()
		  AND (trashed_by <> 'legacy_expired' OR $1::boolean)
		ORDER BY purge_after, id LIMIT $2 FOR UPDATE SKIP LOCKED`, spec.table), allowLegacy, limit)
	if err != nil {
		return 0, 0, err
	}
	byOwner := map[Owner][]int64{}
	var order []Owner
	legacyIDs := map[int64]bool{}
	for rows.Next() {
		var c purgeCandidate
		if err = rows.Scan(&c.id, &c.tenant, &c.mailbox, &c.legacy); err != nil {
			rows.Close()
			return 0, 0, err
		}
		o := Owner{TenantID: c.tenant, MailboxID: c.mailbox}
		if _, ok := byOwner[o]; !ok {
			order = append(order, o)
		}
		byOwner[o] = append(byOwner[o], c.id)
		if c.legacy {
			legacyIDs[c.id] = true
		}
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return 0, 0, err
	}
	if len(order) == 0 {
		return 0, 0, nil
	}
	type tenantAgg struct {
		count, legacy int64
		mailboxes     int
		sample        []int64
	}
	perTenant := map[int64]*tenantAgg{}
	var tenants []int64
	var total, legacy int64
	for _, o := range order {
		n, derr := hardDelete(ctx, tx, o, spec, byOwner[o], false)
		if derr != nil {
			return 0, 0, derr
		}
		agg := perTenant[o.TenantID]
		if agg == nil {
			agg = &tenantAgg{}
			perTenant[o.TenantID] = agg
			tenants = append(tenants, o.TenantID)
		}
		agg.count += n
		agg.mailboxes++
		total += n
		for _, id := range byOwner[o] {
			if len(agg.sample) < 50 {
				agg.sample = append(agg.sample, id)
			}
			if legacyIDs[id] {
				agg.legacy++
				legacy++
			}
		}
		mailboxes[o] = struct{}{}
	}
	if legacy > 0 && found {
		state.Counts.Purged += legacy
		if err = saveState(ctx, tx, state); err != nil {
			return 0, 0, err
		}
		telemetry.TrashBackfillRows("purged", spec.resource, legacy)
	}
	for _, tenant := range tenants {
		agg := perTenant[tenant]
		if err = writeAudit(ctx, tx, tenant, "sync.trash.purged", "trash", spec.resource, map[string]any{
			"kind": spec.resource, "count": agg.count, "ids": agg.sample, "legacy_expired": agg.legacy, "mailboxes": agg.mailboxes, "by": "system",
		}); err != nil {
			return 0, 0, err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return 0, 0, err
	}
	return total, legacy, nil
}

// PurgeInTx 在调用方事务内按清理器的规则永久删除已过期的墓碑（只删 purge_after 已到期的行）。
// 生产路径是 Purger（后台）与 Service.Purge / Empty（成员）；该函数供单事务夹具（协议测试）模拟一次清理使用。
func PurgeInTx(ctx context.Context, tx pgx.Tx, owner Owner, kind Kind, ids []int64) (int64, error) {
	spec, err := specFor(kind)
	if err != nil {
		return 0, err
	}
	n, err := hardDelete(ctx, tx, owner, spec, ids, false)
	if err != nil {
		return 0, err
	}
	// GUC 是事务级的：夹具事务会继续执行别的语句，不能让清理豁免泄漏出去。
	return n, setLocal(ctx, tx, synctypes.GUCTrashPurge, "")
}
