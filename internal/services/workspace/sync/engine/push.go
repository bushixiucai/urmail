package engine

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

// intent 是写入 sync_outbox.inflight_intent 的「推送意图」，用于超时后的读回对账（只含摘要 / key，不含内容）。
type intent struct {
	Op           string `json:"op"` // upsert | create | delete
	Key          string `json:"key"`
	BaseETag     string `json:"base_etag,omitempty"`
	Digest       string `json:"digest,omitempty"`        // 意图写入的本地模型摘要
	LocalVersion int64  `json:"local_version,omitempty"` // 推送时读取的本地版本
	ContentSHA   string `json:"content_sha,omitempty"`   // 原文摘要
}

// errAbortPush 表示推送阶段应整体中止（链路级问题，已处理链路状态）。
var errAbortPush = errors.New("abort push phase")

// push 执行推送阶段；返回是否至少成功推送了一条。
func (r *runCtx) push(ctx context.Context) (bool, error) {
	e, l := r.e, r.l
	if e.patcher == nil {
		return false, e.setState(ctx, l, StateDegraded, ReasonNoAdapter)
	}
	if err := r.repairOutbox(ctx); err != nil {
		return false, err
	}
	rows, err := r.dueOutbox(ctx)
	if err != nil {
		return false, err
	}
	if len(rows) == 0 {
		return false, r.refreshHeldAttention(ctx)
	}
	rows, err = r.applyDeleteBreaker(ctx, rows)
	if err != nil {
		return false, err
	}
	pushed := false
	consecutiveTemp := 0
	ops := e.opsWindow(l)
	for _, row := range rows {
		if r.pushes >= e.cfg.MaxPushPerRun {
			break
		}
		if r.handled[row.ID] {
			continue // thisandfuture：已作为步骤 2 在上一条出站项里处理
		}
		if err := r.heartbeat(ctx); err != nil {
			return pushed, err
		}
		if !ops.Allow(e.now()) {
			break // 每链路每分钟 120 次（SY-23）：余下留待下次运行
		}
		r.pushes++
		ok, temp, err := r.pushOne(ctx, row)
		switch {
		case errors.Is(err, errAbortPush):
			return pushed, nil
		case errors.Is(err, errItemFailed):
			// 单条条目在拉取分类（412 / 读基线）里落地失败：只算条目级错误（出站项保持原状，下轮重试），不中止整个推送阶段。
			r.counts["item_errors"]++
			temp = true
		case err != nil:
			return pushed, err
		}
		if ok {
			pushed = true
		}
		if temp {
			consecutiveTemp++
			if consecutiveTemp >= 3 {
				break // 上游连续失败：别继续放大
			}
		} else {
			consecutiveTemp = 0
		}
	}
	return pushed, r.refreshHeldAttention(ctx)
}

// repairOutbox 为处于 pending_* 状态却没有出站项的映射补一条（挂起 / 恢复后、捕获漏网时的自愈）。
func (r *runCtx) repairOutbox(ctx context.Context) error {
	l := r.l
	return r.e.plainTx(ctx, l, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO workspace.sync_outbox(tenant_id,mailbox_id,source_id,kind,local_id,op_hint,local_version)
			SELECT i.tenant_id,i.mailbox_id,i.source_id,$2,i.resource_id,
			       CASE i.item_state WHEN 'pending_delete' THEN 'delete' ELSE 'upsert' END, 1
			  FROM workspace.dav_source_items i
			 WHERE i.source_id=$1 AND i.item_state IN ('pending_create','pending_update','pending_delete')
			   AND NOT EXISTS (SELECT 1 FROM workspace.sync_outbox o WHERE o.source_id=i.source_id AND o.kind=$2 AND o.local_id=i.resource_id)
			ON CONFLICT (source_id,kind,local_id) DO NOTHING`, l.ID, string(l.Kind))
		return err
	})
}

func (r *runCtx) dueOutbox(ctx context.Context) ([]*OutboxRow, error) {
	var rows []*OutboxRow
	limit := r.e.cfg.MaxPushPerRun
	err := r.e.plainTx(ctx, r.l, func(tx pgx.Tx) error {
		rs, err := tx.Query(ctx, `SELECT `+outboxCols+` FROM workspace.sync_outbox WHERE source_id=$1
			AND (status='inflight' OR (status IN ('pending','retry') AND not_before <= now() AND next_attempt_at <= now()))
			ORDER BY (status='inflight') DESC, first_enqueued_at, id LIMIT $2`, r.l.ID, limit)
		if err != nil {
			return err
		}
		for rs.Next() {
			o, err := scanOutbox(rs)
			if err != nil {
				rs.Close()
				return err
			}
			rows = append(rows, o)
		}
		rs.Close()
		return rs.Err()
	})
	return rows, err
}

// applyDeleteBreaker 实现出站批量删除熔断（§9.2）与恢复期删除保留：超过阈值 / 日上限 / hold_deletes 时，
// 本次到期的全部删除转 held（MASS_DELETE / RESTORE），链路转 needs_attention。返回仍可推送的出站项。
func (r *runCtx) applyDeleteBreaker(ctx context.Context, rows []*OutboxRow) ([]*OutboxRow, error) {
	var dels []*OutboxRow
	for _, o := range rows {
		if o.OpHint == "delete" && o.Status != OutboxInflight {
			dels = append(dels, o)
		}
	}
	if len(dels) == 0 {
		return rows, nil
	}
	confirmed := r.l.statsBool("confirm_mass_delete")
	hold, reason := false, holdMassDelete
	if r.l.HoldDeletes && !confirmed {
		hold, reason = true, holdRestore
	} else if !confirmed {
		mapped, err := r.mappedCount(ctx)
		if err != nil {
			return nil, err
		}
		var last24h int
		if err := r.e.plainTx(ctx, r.l, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT coalesce(sum((counts->>'pushed_delete')::int),0) FROM workspace.sync_runs
				WHERE source_id=$1 AND started_at > now() - interval '24 hours'`, r.l.ID).Scan(&last24h)
		}); err != nil {
			return nil, err
		}
		md := MassDeleteOf(r.pol)
		if len(dels) > md.OutboundAllowed(mapped, 0, last24h) {
			hold = true
		}
	}
	if !hold {
		return rows, nil
	}
	ids := make(map[int64]bool, len(dels))
	err := r.e.plainTx(ctx, r.l, func(tx pgx.Tx) error {
		for _, o := range dels {
			ids[o.ID] = true
			if _, err := tx.Exec(ctx, `UPDATE workspace.sync_outbox SET status='held', hold_reason=$2 WHERE id=$1`, o.ID, reason); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE workspace.dav_source_items SET item_state='held_delete' WHERE source_id=$1 AND resource_id=$2
				AND item_state IN ('pending_delete','synced','pending_update')`, r.l.ID, o.LocalID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	r.counts["held_deletes"] += len(dels)
	r.e.metrics.BreakerTrip("mass_delete_outbound")
	r.e.audit.Record(ctx, AuditEvent{TenantID: r.l.TenantID, MailboxID: r.l.MailboxID, Action: "sync.mass_delete.held", TargetType: "sync_link",
		TargetID: itoa(r.l.ID), Detail: map[string]any{"direction": "outbound", "count": len(dels), "reason": reason}})
	r.e.notifier.Notify(ctx, Notification{TenantID: r.l.TenantID, MailboxID: r.l.MailboxID, Type: "sync.mass_delete_hold", SourceID: r.l.ID,
		Kind: string(r.l.Kind), Reason: ReasonMassDeleteHold, Count: len(dels)})
	r.attn = true
	stateReason := ReasonMassDeleteHold
	if reason == holdRestore {
		stateReason = ReasonRestoreReconcile
	}
	if err := r.e.setState(ctx, r.l, StateNeedsAttention, stateReason); err != nil {
		return nil, err
	}
	out := rows[:0:0]
	for _, o := range rows {
		if !ids[o.ID] {
			out = append(out, o)
		}
	}
	return out, nil
}

// refreshHeldAttention：仍有 MASS_DELETE / RESTORE 保留项时，保持 needs_attention（手动运行会先把状态拉回 degraded）。
func (r *runCtx) refreshHeldAttention(ctx context.Context) error {
	var n int
	var reason string
	err := r.e.plainTx(ctx, r.l, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*), coalesce(max(hold_reason),'') FROM workspace.sync_outbox
			WHERE source_id=$1 AND status='held' AND hold_reason IN ('MASS_DELETE','RESTORE')`, r.l.ID).Scan(&n, &reason)
	})
	if err != nil || n == 0 {
		return err
	}
	r.attn = true
	sr := ReasonMassDeleteHold
	if reason == holdRestore {
		sr = ReasonRestoreReconcile
	}
	return r.e.setState(ctx, r.l, StateNeedsAttention, sr)
}

// pushPrep 是 pushOne 在读取事务里得出的结论。
type pushPrep struct {
	local    *localItem
	item     *Item
	op       string // upsert | create | delete
	skip     bool   // 无需推送（已在事务里处理）
	needBase bool   // 需要先读取远端基线
	plan     synctypes.PushPlan
	raw      []byte
	digest   string
	version  int64
	diff     synctypes.Diff
	hold     string // 非空：保留

	// thisandfuture 两步写（split.go）。
	splitRole *splitRole
	split     *splitPlan // 步骤 1 成功后要接着做的步骤 2
	splitWait bool       // 新系列：旧系列的截断尚未在上游生效，等待
}

// pushOne 处理一条出站项。返回 (成功推送, 临时失败, 错误)。
func (r *runCtx) pushOne(ctx context.Context, row *OutboxRow) (bool, bool, error) {
	l := r.l
	// 超时后的 inflight：先读回对账，绝不盲目重放。
	if row.Status == OutboxInflight && len(row.Intent) > 0 {
		done, err := r.reconcileInflight(ctx, row)
		if err != nil || done {
			return done, false, err
		}
	}
	var prep pushPrep
	err := r.e.fencedTx(ctx, l, func(tx pgx.Tx) error {
		var err error
		prep, err = r.preparePush(ctx, tx, row)
		return err
	})
	if err != nil {
		return false, false, err
	}
	if prep.skip {
		return false, false, nil
	}
	if prep.needBase {
		// 缺少可靠基线（旧映射 / 未回填）：先取远端并走拉取分类（本地视为已改动），分类后下次再推。
		if err := r.refreshBase(ctx, prep.item); err != nil {
			return false, false, err
		}
		return false, false, nil
	}
	if prep.splitWait {
		return false, false, r.holdSplitWait(ctx, row)
	}
	if prep.hold != "" {
		return false, false, r.holdRow(ctx, row, prep)
	}
	ok, temp, err := r.send(ctx, row, prep)
	if err != nil || !ok || prep.split == nil {
		return ok, temp, err
	}
	// thisandfuture 步骤 1 已成功：紧接着做步骤 2（创建新系列）；失败不影响步骤 1 的结果，由出站项的正常重试 / 对账恢复。
	ok2, temp2, err2 := r.splitStep2(ctx, prep.split)
	return ok || ok2, temp || temp2, err2
}

// preparePush 在事务里读取本地 / 映射，决定操作类型、构造载荷。
func (r *runCtx) preparePush(ctx context.Context, tx pgx.Tx, row *OutboxRow) (pushPrep, error) {
	l, e := r.l, r.e
	var prep pushPrep
	drop := func() (pushPrep, error) {
		prep.skip = true
		return prep, deleteOutbox(ctx, tx, l.ID, l.Kind, row.LocalID)
	}
	local, err := loadLocal(ctx, tx, l.Kind, l.TenantID, l.MailboxID, row.LocalID, true)
	if errors.Is(err, pgx.ErrNoRows) {
		if it, _, _ := getItemByResource(ctx, tx, l.ID, row.LocalID, true); it != nil && it.State != ItemPendingCreate {
			// 行被硬删除（回收站清理）：映射保持，上游删除由清理流程决定；这里不再推送。
			return drop()
		}
		return drop()
	}
	if err != nil {
		return prep, err
	}
	prep.local = local
	it, _, err := getItemByResource(ctx, tx, l.ID, local.ID, true)
	if err != nil {
		return prep, err
	}
	if it == nil {
		// 兼容：映射可能是已转 deleted 的旧终态（本地恢复后重建）。
		it, _, err = r.revivableItem(ctx, tx, local.ID)
		if err != nil {
			return prep, err
		}
	}
	prep.item = it
	movedOut := local.CollectionID != l.CollectionID
	localGone := local.Deleted || movedOut

	switch {
	case it == nil && localGone:
		return drop() // 从未上推过的新条目被删除 / 移走
	case it == nil:
		key, ruid := newKey(l.Kind, local.UID)
		it = &Item{Key: key, ResourceID: local.ID, RemoteUID: ruid, State: ItemPendingCreate, Origin: "local"}
		if err := insertItem(ctx, tx, l, it); err != nil {
			return prep, err
		}
		prep.item = it
		prep.op = "create"
	case it.State == ItemPendingCreate && localGone:
		if _, err := tx.Exec(ctx, `DELETE FROM workspace.dav_source_items WHERE id=$1`, it.ID); err != nil {
			return prep, err
		}
		return drop()
	case it.State == ItemPendingCreate || it.State == ItemDeleted:
		if it.State == ItemDeleted {
			if localGone {
				return drop()
			}
			// 删除已传播后本地恢复：以新建重新上推（沿用 key / uid）。
			it.State, it.RemoteETag, it.RemoteRaw, it.BaseModelDigest, it.BaseVersion = ItemPendingCreate, "", nil, "", 0
			if err := updateItem(ctx, tx, it); err != nil {
				return prep, err
			}
		}
		prep.op = "create"
	case it.State == ItemReadonly || it.State == ItemSuppressed || it.State == ItemBlocked:
		return drop()
	case it.State == ItemRemoteGone && !localGone:
		return drop() // 不应出现：回收站恢复由 T4 / 撤销流程把状态改回 pending_create
	case localGone:
		if it.State == ItemRemoteGone {
			return drop()
		}
		if r.l.DeletePolicy == "local_only" {
			// 本地删除不传播：映射转 suppressed，远端后续变化被忽略。
			it.State = ItemSuppressed
			if err := updateItem(ctx, tx, it); err != nil {
				return prep, err
			}
			return drop()
		}
		prep.op = "delete"
	default:
		prep.op = "upsert"
	}
	prep.version = local.Version
	prep.digest = local.Digest

	if prep.op != "create" && ((it.RemoteETag == "" && r.hasFeature("etag")) || it.BaseModelDigest == "" || (prep.op == "upsert" && len(it.RemoteRaw) == 0)) {
		prep.needBase = true
		return prep, nil
	}
	// thisandfuture 两步写：判定角色；新系列等旧系列的截断在上游生效（split.go）。
	if l.Kind == synctypes.KindCalendar && (prep.op == "create" || prep.op == "upsert") {
		role, _, err := r.splitRoleOf(ctx, tx, row, local)
		if err != nil {
			return prep, err
		}
		prep.splitRole = role
		if role != nil && role.Role == splitCreate && prep.op == "create" {
			wait, dead, err := r.splitPrereq(ctx, tx, row, role)
			if err != nil {
				return prep, err
			}
			if wait {
				prep.splitWait = true
				return prep, nil
			}
			if dead != "" {
				prep.hold = dead
				return prep, nil
			}
		}
	}
	// 调度闸（仅日历）。
	class := it.SchedClass
	if l.Kind == synctypes.KindCalendar && local.Event != nil && len(local.Event.Attendees) > 0 && !isSchedClass(class) {
		// 本地事件带有出席者：按调度类（组织者）处理，由调度闸裁决；映射随成功推送记录该类别。
		class = "organizer"
		it.SchedClass = class
	}
	if l.Kind == synctypes.KindCalendar {
		plan, err := e.gate.PreparePush(ctx, synctypes.PushRequest{Link: l.Ref(), LocalID: local.ID, LocalVersion: local.Version, Op: gateOp(prep.op),
			Class: class, ConfirmIDs: row.ConfirmIDs, UpstreamScheduling: l.Capabilities.Scheduling.Upstream})
		if err != nil {
			return prep, err
		}
		prep.plan = plan
		if plan.HoldReason != "" {
			prep.hold = plan.HoldReason
			return prep, nil
		}
	}
	if prep.op == "delete" {
		return prep, nil
	}
	// 构造载荷。
	self := r.self
	switch prep.op {
	case "create":
		if sp := r.splitRaw[local.ID]; sp != nil && len(sp.created) > 0 {
			prep.raw, prep.diff = sp.created, sp.diff // thisandfuture 步骤 2：Patcher.Split 产出的新系列原文
			break
		}
		out, err := e.patcher.New(synctypes.NewInput{Kind: l.Kind, Event: local.Event, Contact: local.Contact, UID: it.RemoteUID, Self: self,
			Now: e.now(), VCardVer: nonEmpty(l.VCardVersion, l.Capabilities.VCardVersion)})
		if err != nil {
			prep.hold = itemCodeUnpatchableLocal
			return prep, nil
		}
		prep.raw, prep.diff = out.Raw, out.Diff
	default:
		if done, err := r.prepareSplitTruncate(ctx, tx, &prep, class); err != nil {
			return prep, err
		} else if done {
			break
		}
		in := synctypes.PatchInput{Kind: l.Kind, BaseRaw: it.RemoteRaw, Class: class, Self: self, Now: e.now(),
			LocalEvent: local.Event, LocalContact: local.Contact}
		base, berr := parseRemote(l.Kind, it.RemoteRaw)
		if berr != nil {
			prep.hold = itemCodeUnpatchableLocal
			return prep, nil
		}
		in.BaseEvent, in.BaseContact = base.Event, base.Contact
		out, err := e.patcher.Patch(in)
		if err != nil {
			prep.hold = itemCodeUnpatchableLocal
			return prep, nil
		}
		prep.raw, prep.diff = out.Raw, out.Diff
		if out.Diff.NoChange {
			// 与基线语义相同：无需上推，只把基线对齐到当前本地版本。
			it.BaseVersion, it.BaseModelDigest, it.State = local.Version, local.Digest, ItemSynced
			if err := updateItem(ctx, tx, it); err != nil {
				return prep, err
			}
			prep.skip = true
			return prep, deleteOutbox(ctx, tx, l.ID, l.Kind, local.ID)
		}
	}
	limit := nonZero(l.Capabilities.MaxItemBytes, MaxItemBytes)
	if len(prep.raw) > limit {
		prep.hold = itemCodeTooLarge
	}
	return prep, nil
}

func gateOp(op string) string {
	if op == "delete" {
		return "delete"
	}
	return "upsert"
}

func nonZero(v, def int) int {
	if v > 0 {
		return v
	}
	return def
}

// revivableItem 取回指向该本地行的「deleted」终态映射（用于本地恢复后重建）。
func (r *runCtx) revivableItem(ctx context.Context, tx pgx.Tx, localID int64) (*Item, bool, error) {
	it, err := scanItem(tx.QueryRow(ctx, `SELECT `+itemCols+` FROM workspace.dav_source_items WHERE source_id=$1 AND resource_id=$2 AND item_state='deleted'
		ORDER BY id DESC LIMIT 1 FOR UPDATE`, r.l.ID, localID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return it, true, nil
}

// holdRow 处理「不得推送」的结论：held(调度原因) / blocked(无法补丁 / 过大)。
func (r *runCtx) holdRow(ctx context.Context, row *OutboxRow, prep pushPrep) error {
	l := r.l
	switch prep.hold {
	case itemCodeUnpatchableLocal, itemCodeTooLarge, itemCodeSplitScope, itemCodeSplitPrereq, itemCodeSplitOrphan:
		code := prep.hold
		return r.e.fencedTx(ctx, l, func(tx pgx.Tx) error {
			spec := &ConflictSpec{Reason: "push_rejected", Loser: "local"}
			if err := r.writeConflict(ctx, tx, prep.item, prep.local.ID, spec, snapshotOf(prep.local), time.Time{}, time.Time{}, false); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE workspace.sync_outbox SET status='dead', last_error_code=$2 WHERE id=$1`, row.ID, code); err != nil {
				return err
			}
			prep.item.State, prep.item.LastErrorCode = ItemBlocked, code
			r.counts["blocked"]++
			return updateItem(ctx, tx, prep.item)
		})
	}
	return r.e.plainTx(ctx, l, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE workspace.sync_outbox SET status='held', hold_reason=$2 WHERE id=$1`, row.ID, prep.hold); err != nil {
			return err
		}
		if prep.item != nil && prep.item.State != ItemPendingCreate {
			prep.item.State = ItemHeldSched
			if err := updateItem(ctx, tx, prep.item); err != nil {
				return err
			}
		}
		r.counts["held"]++
		return nil
	})
}

// markInflight 把出站项转为 inflight 并写入推送意图（网络调用之前，事务内）。
func (r *runCtx) markInflight(ctx context.Context, row *OutboxRow, in intent) error {
	raw, _ := json.Marshal(in)
	return r.e.plainTx(ctx, r.l, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE workspace.sync_outbox SET status='inflight', attempts=attempts+1, inflight_intent=$2::jsonb,
			local_version=$3 WHERE id=$1 AND status IN ('pending','retry','inflight')`, row.ID, string(raw), in.LocalVersion)
		if err == nil && tag.RowsAffected() == 0 {
			return errOutboxGone
		}
		return err
	})
}

// errOutboxGone 表示出站项在准备推送期间被撤销 / 改状态（如删除被撤销）：放弃本次推送。
var errOutboxGone = errors.New("outbox row changed")

func (r *runCtx) hasFeature(f string) bool {
	for _, x := range r.l.Capabilities.Features {
		if x == f {
			return true
		}
	}
	return false
}

// send 执行网络写入并处理结果。
func (r *runCtx) send(ctx context.Context, row *OutboxRow, prep pushPrep) (bool, bool, error) {
	it := prep.item
	in := intent{Op: prep.op, Key: it.Key, BaseETag: it.RemoteETag, Digest: prep.digest, LocalVersion: prep.version, ContentSHA: RawDigest(prep.raw)}
	if err := r.markInflight(ctx, row, in); err != nil {
		if errors.Is(err, errOutboxGone) {
			return false, false, nil
		}
		return false, false, err
	}
	row.Attempts++
	row.Status = OutboxInflight
	var sched *synctypes.SchedulingIntent
	if prep.plan.Scheduling != nil {
		sched = prep.plan.Scheduling
	}
	var upRes synctypes.UpsertResult
	var callErr error
	switch prep.op {
	case "delete":
		var dr synctypes.DeleteResult
		callErr = r.call(ctx, func(ctx context.Context) error {
			var err error
			dr, err = r.ad.Delete(ctx, synctypes.DeleteOp{Key: it.Key, IfMatch: it.RemoteETag, RequestID: row.IdemKey, Scheduling: sched})
			return err
		})
		_ = dr
	default:
		op := synctypes.UpsertOp{Key: it.Key, Content: prep.raw, RequestID: row.IdemKey, Scheduling: sched}
		if prep.op == "create" {
			op.IfNoneMatch = true
		} else {
			op.IfMatch = it.RemoteETag
		}
		callErr = r.call(ctx, func(ctx context.Context) error {
			var err error
			upRes, err = r.ad.Upsert(ctx, op)
			return err
		})
	}
	if callErr != nil {
		return r.handlePushError(ctx, row, prep, callErr)
	}
	if prep.op == "delete" {
		return true, false, r.finishDelete(ctx, row, prep)
	}
	readback, etag := upRes.Content, upRes.ETag
	if len(readback) == 0 || etag == "" {
		var got []synctypes.RemoteItem
		key := nonEmpty(upRes.Key, it.Key)
		if err := r.call(ctx, func(ctx context.Context) error {
			var err error
			got, err = r.ad.Fetch(ctx, []string{key})
			return err
		}); err == nil {
			for _, g := range got {
				if g.Key == key || len(got) == 1 {
					if len(readback) == 0 {
						readback = g.Content
					}
					if etag == "" {
						etag = g.ETag
					}
				}
			}
		}
	}
	if len(readback) == 0 {
		readback = prep.raw // 读回不可用：以我们写入的原文为基线（下一轮拉取会校正）
	}
	if upRes.Key != "" && upRes.Key != it.Key {
		it.Key = upRes.Key
	}
	if err := r.finishUpsert(ctx, row, prep, etag, readback, upRes.ScheduleResults); err != nil {
		return false, false, err
	}
	return true, false, nil
}

// finishUpsert 提交成功的上推：以「意图写入的模型」为新基线，用读回走正常拉取路径（回环抑制 / 语义改写落地）。
func (r *runCtx) finishUpsert(ctx context.Context, row *OutboxRow, prep pushPrep, etag string, readback []byte, sr []synctypes.ScheduleResult) error {
	l, e := r.l, r.e
	err := e.fencedTx(ctx, l, func(tx pgx.Tx) error {
		it, _, err := getItemByKey(ctx, tx, l.ID, prep.item.Key, true)
		if err != nil {
			return err
		}
		if it == nil {
			it = prep.item
			it.ID = 0
			if err := insertItem(ctx, tx, l, it); err != nil {
				return err
			}
		}
		now := e.now()
		// 乒乓计数：local 翻转。
		cnt, ws, tripped := NextFlip(it.Origin, "local", it.FlipCount, it.FlipWindowStart, now)
		it.FlipCount, it.FlipWindowStart = cnt, ws
		it.Origin = "local"
		it.RemoteETag = etag
		it.RemoteRaw = prep.raw
		it.ContentDigest = RawDigest(prep.raw)
		it.BaseVersion, it.BaseModelDigest = prep.version, prep.digest
		it.LastSyncedAt, it.LastErrorCode = &now, ""
		it.State = ItemSynced
		if prep.item.SchedClass != "" {
			it.SchedClass = prep.item.SchedClass
		}
		// CAS：推送期间本地又被修改（dirty_gen 变化）→ 出站项继续待推，不得丢。
		cur, _, err := getOutbox(ctx, tx, l.ID, l.Kind, prep.local.ID, true)
		if err != nil {
			return err
		}
		if cur != nil && cur.DirtyGen == row.DirtyGen {
			if err := deleteOutbox(ctx, tx, l.ID, l.Kind, prep.local.ID); err != nil {
				return err
			}
		} else if cur != nil {
			it.State = ItemPendingUpdate
			if _, err := tx.Exec(ctx, `UPDATE workspace.sync_outbox SET status='pending', attempts=0, next_attempt_at=now(), inflight_intent=NULL,
				last_error_code='', idempotency_key=gen_random_uuid() WHERE id=$1`, cur.ID); err != nil {
				return err
			}
		}
		if err := updateItem(ctx, tx, it); err != nil {
			return err
		}
		r.counts["pushed_upsert"]++
		if prep.op == "create" {
			r.counts["pushed_create"]++
		}
		if tripped {
			return r.blockPingPong(ctx, tx, it, prep.local, obs{Key: it.Key, ETag: etag})
		}
		// 读回走正常拉取路径：语义等价 → 仅基线；服务器语义改写 → 落地到本地（origin=remote）。
		if m, perr := parseRemote(l.Kind, readback); perr == nil {
			if m.Digest == prep.digest && RawDigest(readback) != it.ContentDigest {
				e.metrics.EchoSuppressed()
				r.counts["echo_suppressed"]++
			}
			cls := r.classifyRemote(readback)
			return r.applyTx(ctx, tx, obs{Key: it.Key, ETag: etag, Content: readback}, &m, cls, now)
		}
		return nil
	})
	if err != nil {
		return err
	}
	r.afterUpstream(ctx, row, prep, true, readback, sr)
	return nil
}

func (r *runCtx) afterUpstream(ctx context.Context, row *OutboxRow, prep pushPrep, ok bool, readback []byte, sr []synctypes.ScheduleResult) {
	if r.l.Kind != synctypes.KindCalendar || prep.local == nil {
		return
	}
	status := map[[32]byte]string{}
	for _, s := range sr {
		status[s.AddressHash] = s.Status
	}
	if len(status) == 0 && r.e.patcher != nil && len(readback) > 0 {
		status = r.e.patcher.ParseScheduleStatus(readback)
	}
	push := synctypes.PushRequest{Link: r.l.Ref(), LocalID: prep.local.ID, LocalVersion: prep.version, Op: gateOp(prep.op), Class: prep.item.SchedClass,
		ConfirmIDs: row.ConfirmIDs, UpstreamScheduling: r.l.Capabilities.Scheduling.Upstream}
	out, err := r.e.gate.AfterUpstream(ctx, synctypes.AfterRequest{Push: push, Plan: prep.plan, ReadBackRaw: readback, ScheduleStatus: status, UpstreamOK: ok})
	if err != nil {
		r.log("gate after-upstream failed", "code", errCode(err))
		return
	}
	if out.LockLink != "" {
		_ = r.e.plainTx(ctx, r.l, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE workspace.dav_sources SET sched_lock=$2 WHERE id=$1 AND generation=$3`, r.l.ID, out.LockLink, r.l.Generation)
			return err
		})
	}
	if out.MarkUnverified {
		_ = r.e.plainTx(ctx, r.l, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE workspace.dav_sources SET sched_unverified=true WHERE id=$1 AND generation=$2`, r.l.ID, r.l.Generation)
			return err
		})
	}
}

// finishDelete 提交成功的上游删除：映射转 deleted（清原文，保留 remote_uid 直到回收站清理）。
func (r *runCtx) finishDelete(ctx context.Context, row *OutboxRow, prep pushPrep) error {
	l, e := r.l, r.e
	err := e.fencedTx(ctx, l, func(tx pgx.Tx) error {
		it, _, err := getItemByKey(ctx, tx, l.ID, prep.item.Key, true)
		if err != nil || it == nil {
			return err
		}
		now := e.now()
		it.State, it.RemoteRaw, it.RemoteETag, it.LastErrorCode, it.LastSyncedAt = ItemDeleted, nil, "", "", &now
		it.BaseVersion = prep.version
		if err := updateItem(ctx, tx, it); err != nil {
			return err
		}
		cur, _, err := getOutbox(ctx, tx, l.ID, l.Kind, prep.local.ID, true)
		if err != nil {
			return err
		}
		if cur != nil && cur.DirtyGen == row.DirtyGen {
			if err := deleteOutbox(ctx, tx, l.ID, l.Kind, prep.local.ID); err != nil {
				return err
			}
		} else if cur != nil {
			// 删除推送期间本地又变化（恢复）：保留出站项，下次以新建重新上推。
			if _, err := tx.Exec(ctx, `UPDATE workspace.sync_outbox SET status='pending', attempts=0, next_attempt_at=now(), inflight_intent=NULL,
				idempotency_key=gen_random_uuid() WHERE id=$1`, cur.ID); err != nil {
				return err
			}
		}
		r.counts["pushed_delete"]++
		return nil
	})
	if err == nil {
		r.afterUpstream(ctx, row, prep, true, nil, nil)
	}
	return err
}

// handlePushError 把适配器错误折算成出站项 / 条目 / 链路层面的处置。返回 (成功, 临时失败, 错误)。
func (r *runCtx) handlePushError(ctx context.Context, row *OutboxRow, prep pushPrep, callErr error) (bool, bool, error) {
	l, e := r.l, r.e
	var ae *synctypes.AdapterError
	if !errors.As(callErr, &ae) {
		if errors.Is(callErr, errBreakerOpen) || errors.Is(callErr, context.Canceled) || errors.Is(callErr, context.DeadlineExceeded) {
			// 未发出请求 / 本地取消：回到 retry，不计失败。
			_ = r.requeue(ctx, row, OutboxRetry, 0, "")
			return false, false, callErr
		}
		ae = &synctypes.AdapterError{Code: synctypes.ErrTemporary, Cause: callErr}
	}
	e.metrics.Items(pushOpLabel(prep.op), strings.ToLower(string(ae.Code)), 1)
	switch ae.Code {
	case synctypes.ErrAuthFailed:
		_ = r.requeue(ctx, row, OutboxRetry, 0, "")
		return false, false, callErr
	case synctypes.ErrSourceForbidden, synctypes.ErrRedirect:
		_ = r.requeue(ctx, row, OutboxRetry, 0, "")
		return false, false, callErr
	case synctypes.ErrWriteForbidden:
		if prep.op == "create" {
			_ = r.requeue(ctx, row, OutboxRetry, 0, "")
			return false, false, callErr // 链路级：集合不可写
		}
		return false, false, r.blockItem(ctx, row, prep, ItemReadonly, itemCodeItemACL, true)
	case synctypes.ErrRejected, synctypes.ErrUnsupported:
		return false, false, r.blockItem(ctx, row, prep, ItemBlocked, nonEmpty(string(ae.Code), itemCodeRejected), false)
	case synctypes.ErrTooLarge:
		return false, false, r.blockItem(ctx, row, prep, ItemBlocked, itemCodeTooLarge, false)
	case synctypes.ErrPreconditionFailed:
		return false, false, r.resolvePrecondition(ctx, row, prep)
	case synctypes.ErrRateLimited:
		d := CapRetryAfter(firstPositive(ae.RetryAfter, ItemRetryDelay(row.Attempts, e.rnd)))
		_ = r.requeue(ctx, row, OutboxRetry, d, string(ae.Code))
		return false, true, errAbortPush
	case synctypes.ErrTimeout:
		// 写请求可能已被应用：保持 inflight，下次先读回对账。
		_ = r.requeue(ctx, row, OutboxInflight, ItemRetryDelay(row.Attempts, e.rnd), string(ae.Code))
		return false, true, nil
	}
	// 临时类失败：退避重试；到达上限进死信。
	if row.Attempts >= MaxPushAttempts {
		_ = r.e.plainTx(ctx, l, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE workspace.sync_outbox SET status='dead', last_error_code=$2 WHERE id=$1`, row.ID, string(ae.Code))
			return err
		})
		r.counts["dead"]++
		e.notifier.Notify(ctx, Notification{TenantID: l.TenantID, MailboxID: l.MailboxID, Type: "sync.attention", SourceID: l.ID, Kind: string(l.Kind), Reason: "PUSH_DEAD"})
		return false, true, nil
	}
	d := CapRetryAfter(firstPositive(ae.RetryAfter, ItemRetryDelay(row.Attempts, e.rnd)))
	status := OutboxRetry
	if ae.Uncertain {
		status = OutboxInflight
	}
	_ = r.requeue(ctx, row, status, d, string(ae.Code))
	r.counts["retried"]++
	return false, true, nil
}

// requeue 把出站项放回队列（不改 attempts / 幂等键）。
func (r *runCtx) requeue(ctx context.Context, row *OutboxRow, status string, delay time.Duration, code string) error {
	return r.e.plainTx(context.WithoutCancel(ctx), r.l, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE workspace.sync_outbox SET status=$2, next_attempt_at=now()+make_interval(secs=>$3), last_error_code=$4 WHERE id=$1`,
			row.ID, status, delay.Seconds(), code)
		return err
	})
}

// blockItem 把条目转为终止态（blocked / readonly_item），出站项进死信，本地版本进冲突区（push_rejected）。
func (r *runCtx) blockItem(ctx context.Context, row *OutboxRow, prep pushPrep, state, code string, lock bool) error {
	l := r.l
	return r.e.fencedTx(ctx, l, func(tx pgx.Tx) error {
		it, _, err := getItemByKey(ctx, tx, l.ID, prep.item.Key, true)
		if err != nil {
			return err
		}
		if it == nil {
			it = prep.item
		}
		if prep.local != nil {
			spec := &ConflictSpec{Reason: "push_rejected", Loser: "local"}
			if err := r.writeConflict(ctx, tx, it, prep.local.ID, spec, snapshotOf(prep.local), time.Time{}, time.Time{}, false); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE workspace.sync_outbox SET status='dead', last_error_code=$2 WHERE id=$1`, row.ID, code); err != nil {
			return err
		}
		it.State, it.LastErrorCode = state, code
		if lock {
			it.LockReason = code
		}
		r.counts["blocked"]++
		if it.ID == 0 {
			return nil // 从未建立映射（新建被拒）：记账即可
		}
		return updateItem(ctx, tx, it)
	})
}

// resolvePrecondition 处理 412：远端在我们读取之后变化。读取当前远端，走拉取分类（LWW / 删除优先 / 调度类 SCHED_REBASE），
// 出站项是否仍需推送由分类结果决定。
func (r *runCtx) resolvePrecondition(ctx context.Context, row *OutboxRow, prep pushPrep) error {
	l := r.l
	if prep.op == "create" {
		// 新建的 key 已被占用：换一个 key 重试（同一出站项，新幂等键）。
		return r.e.plainTx(ctx, l, func(tx pgx.Tx) error {
			key, _ := newKey(l.Kind, newUUID())
			if _, err := tx.Exec(ctx, `UPDATE workspace.dav_source_items SET upstream_path=$2 WHERE id=$1`, prep.item.ID, key); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `UPDATE workspace.sync_outbox SET status='retry', next_attempt_at=now(), idempotency_key=gen_random_uuid() WHERE id=$1`, row.ID)
			return err
		})
	}
	var got []synctypes.RemoteItem
	if err := r.call(ctx, func(ctx context.Context) error {
		var err error
		got, err = r.ad.Fetch(ctx, []string{prep.item.Key})
		return err
	}); err != nil {
		_ = r.requeue(ctx, row, OutboxRetry, ItemRetryDelay(row.Attempts, r.e.rnd), "PRECONDITION_FAILED")
		return nil
	}
	if err := r.requeue(ctx, row, OutboxRetry, 0, ""); err != nil {
		return err
	}
	if len(got) == 0 || len(got[0].Content) == 0 {
		// 远端已不存在：删除优先（§7.3）。
		return r.applyOne(ctx, obsDeleted(prep.item.Key), nil)
	}
	g := got[0]
	m, perr := parseRemote(l.Kind, g.Content)
	if perr != nil {
		return r.markItemError(ctx, prep.item.Key, itemCodeUnparseable)
	}
	return r.applyOne(ctx, obs{Key: g.Key, ETag: g.ETag, Content: g.Content, Modified: g.ModifiedAt}, &m)
}

// refreshBase 读取远端并走拉取分类，把「本地已改动」强制计入（用于缺少可靠基线的条目）。
func (r *runCtx) refreshBase(ctx context.Context, it *Item) error {
	var got []synctypes.RemoteItem
	if err := r.call(ctx, func(ctx context.Context) error {
		var err error
		got, err = r.ad.Fetch(ctx, []string{it.Key})
		return err
	}); err != nil {
		return err
	}
	if len(got) == 0 || len(got[0].Content) == 0 {
		return r.applyOne(ctx, obsDeleted(it.Key), nil)
	}
	m, perr := parseRemote(r.l.Kind, got[0].Content)
	if perr != nil {
		return r.markItemError(ctx, it.Key, itemCodeUnparseable)
	}
	return r.applyOne(ctx, obs{Key: got[0].Key, ETag: got[0].ETag, Content: got[0].Content, Modified: got[0].ModifiedAt, ForceLocalChanged: true}, &m)
}

// reconcileInflight 对账一条 inflight 出站项（上次运行中断 / 写超时）：读回远端，已按意图生效则收尾，否则回到待推。
// 返回 done=true 表示该项已处理完毕。
func (r *runCtx) reconcileInflight(ctx context.Context, row *OutboxRow) (bool, error) {
	var in intent
	if err := json.Unmarshal(row.Intent, &in); err != nil || in.Key == "" {
		return false, r.requeue(ctx, row, OutboxRetry, 0, "")
	}
	var got []synctypes.RemoteItem
	if err := r.call(ctx, func(ctx context.Context) error {
		var err error
		got, err = r.ad.Fetch(ctx, []string{in.Key})
		return err
	}); err != nil {
		return false, err
	}
	present := len(got) > 0 && len(got[0].Content) > 0
	l := r.l
	switch in.Op {
	case "delete":
		if present {
			return false, r.requeue(ctx, row, OutboxRetry, 0, "") // 远端仍在：安全重放（同一幂等键）
		}
		prep := pushPrep{op: "delete", version: in.LocalVersion}
		it, local, err := r.loadForFinish(ctx, row, in.Key)
		if err != nil || it == nil {
			return err == nil, err
		}
		prep.item, prep.local = it, local
		return true, r.finishDelete(ctx, row, prep)
	default:
		if !present {
			return false, r.requeue(ctx, row, OutboxRetry, 0, "") // 远端没有：写入未生效，安全重放
		}
		m, perr := parseRemote(l.Kind, got[0].Content)
		if perr != nil || m.Digest != in.Digest {
			if got[0].ETag == in.BaseETag || perr != nil {
				return false, r.requeue(ctx, row, OutboxRetry, 0, "") // 远端未变化：写入未生效
			}
			// 远端被他人改动：走正常拉取分类。
			if err := r.requeue(ctx, row, OutboxRetry, 0, ""); err != nil {
				return false, err
			}
			return true, r.applyOne(ctx, obs{Key: got[0].Key, ETag: got[0].ETag, Content: got[0].Content, Modified: got[0].ModifiedAt}, &m)
		}
		it, local, err := r.loadForFinish(ctx, row, in.Key)
		if err != nil || it == nil {
			return err == nil, err
		}
		prep := pushPrep{op: in.Op, item: it, local: local, version: in.LocalVersion, digest: in.Digest, raw: got[0].Content}
		return true, r.finishUpsert(ctx, row, prep, got[0].ETag, got[0].Content, nil)
	}
}

// loadForFinish 读取对账收尾所需的映射与本地行（不存在则丢弃出站项）。
func (r *runCtx) loadForFinish(ctx context.Context, row *OutboxRow, key string) (*Item, *localItem, error) {
	var it *Item
	var local *localItem
	err := r.e.plainTx(ctx, r.l, func(tx pgx.Tx) error {
		var err error
		it, _, err = getItemByKey(ctx, tx, r.l.ID, key, false)
		if err != nil {
			return err
		}
		if it == nil {
			return deleteOutbox(ctx, tx, r.l.ID, r.l.Kind, row.LocalID)
		}
		local, err = loadLocal(ctx, tx, r.l.Kind, r.l.TenantID, r.l.MailboxID, row.LocalID, false)
		if errors.Is(err, pgx.ErrNoRows) {
			it = nil
			return deleteOutbox(ctx, tx, r.l.ID, r.l.Kind, row.LocalID)
		}
		return err
	})
	return it, local, err
}

func pushOpLabel(op string) string {
	switch op {
	case "create":
		return "push_create"
	case "delete":
		return "push_delete"
	}
	return "push_update"
}
