package engine

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/domain/collab"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

// 本文件：thisandfuture（「此次及以后」）上游两步写的接线（设计 §15.2.7 / C.5「M5 引擎遗留修复」）。
//
// 本地侧（T2b sched.SplitSeries）已把一次编辑拆成两个单位，各带一枚 scope=thisandfuture 的确认令牌、同一 batch_id：
//
//	A（truncate）：旧系列 update —— 本地行被截断（UNTIL = 拆分点前一刻）；
//	B（create）  ：新系列 create —— 本地新行，UID 由令牌派生。
//
// 它们在 sync_outbox 里是两条独立出站项（A.confirm_ids 含 update 令牌，B.confirm_ids 含 create 令牌）。引擎把它们配成一对，
// 按 §15.2.7 的两步写顺序上推，并保证确定性恢复：
//
//	步骤 1（A）：把截断后的 ICS 写回旧资源（If-Match，原文由 Patcher.Split 产出 —— 属性级保真）。成功后在**同一次出站处理**里紧接着做步骤 2。
//	步骤 2（B）：以新随机 UID 创建新资源（If-None-Match:*；key 由本地 UID 确定性派生，重放不会产生第二个资源）。
//
// 恢复语义（全部由既有的出站机制 + 下面的「前置检查」得出，没有新增持久状态）：
//   - 步骤 1 失败（412 / 临时 / 被拒）→ B 不会被发送（前置检查：旧系列的上游基线尚未被截断 → B 等待 / 终止），无任何副作用；
//   - 步骤 1 成功、步骤 2 失败 / 响应丢失 / 进程崩溃 → 下一轮 B 单独重试：先读回对账（inflight），否则以同一 key + If-None-Match 重放，幂等；
//   - A 永久失败（死信 / 被拒 / 无出站项）→ B 终止（SPLIT_PREREQ / SPLIT_ORPHAN），本地版本进冲突区（push_rejected，可恢复），绝不留下重叠系列；
//   - 通知：每一步各走一次 Gate（PreparePush / AfterUpstream），各自带自己的令牌；Gate.AfterUpstream 对账本幂等（planned→sent），
//     重放不重复发送；通知发送者仍只有 Gate 一处（引擎不发信）。
//   - 仅组织者 / 个人类系列可用：Patcher.Split 对其它类一律 ErrUnpatchable("split-class")；引擎在此之前就以 SCOPE_UNSUPPORTED 终止（不上推）。
//   - 个人类（无参会人）同样依赖配对标记：T2b 在 Apply 时为 thisandfuture 单位落已消费的 sync_confirmations 行（空收件人、
//     sender_mode=none、无 notify_plan），经 GUC → 出站项 confirm_ids；Gate 对 personal / 无计划不带 Scheduling，无通知。

const (
	itemCodeSplitScope  = "SCOPE_UNSUPPORTED" // thisandfuture 只允许组织者 / 个人类系列
	itemCodeSplitPrereq = "SPLIT_PREREQ"      // 旧系列的截断写入永久失败 / 等待超时：新系列不得单独创建
	itemCodeSplitOrphan = "SPLIT_ORPHAN"      // 旧系列没有待推送的截断（被远端覆盖 / 被撤销）：新系列不得单独创建

	// splitWaitDelay 是新系列等待旧系列截断完成的轮询间隔；splitWaitMax 是等待上限（超过即终止）。
	splitWaitDelay = time.Minute
	splitWaitMax   = 24 * time.Hour

	splitTruncate = "truncate"
	splitCreate   = "create"
)

// splitRole 描述一条出站项在 thisandfuture 拆分里的角色。
type splitRole struct {
	Role   string
	Rid    time.Time
	Batch  string
	PairID int64 // truncate：新系列的本地事件 id（0 = 未找到）；create：旧系列的本地事件 id
}

// splitPlan 是步骤 1 产出的、交给步骤 2 的计划（仅运行内存；跨运行的重放由出站项 + 前置检查恢复）。
type splitPlan struct {
	pairID  int64
	created []byte // Patcher.Split 产出的新系列原文；与本地新行语义不一致时为空（改用 New）
	diff    synctypes.Diff
}

// splitRoleOf 在事务里读取出站项所引用的确认令牌，判定是否为 thisandfuture 拆分的一员。
func (r *runCtx) splitRoleOf(ctx context.Context, tx pgx.Tx, row *OutboxRow, local *localItem) (*splitRole, bool, error) {
	if r.l.Kind != synctypes.KindCalendar || len(row.ConfirmIDs) == 0 || local.Event == nil {
		return nil, false, nil
	}
	l := r.l
	var id, eventID int64
	var batch, op, rid, uid string
	err := tx.QueryRow(ctx, `SELECT id, batch_id::text, op, recurrence_id, coalesce(event_id,0), event_uid FROM workspace.sync_confirmations
		WHERE tenant_id=$1 AND mailbox_id=$2 AND source_id=$3 AND id = ANY($4) AND scope='thisandfuture' AND op IN ('update','create')
		  AND ((op='update' AND event_id=$5) OR (op='create' AND event_uid=$6))
		ORDER BY id DESC LIMIT 1`, l.TenantID, l.MailboxID, l.ID, row.ConfirmIDs, local.ID, local.UID).Scan(&id, &batch, &op, &rid, &eventID, &uid)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	stamp, perr := time.Parse(time.RFC3339, strings.TrimSpace(rid))
	if perr != nil {
		return nil, false, nil
	}
	role := &splitRole{Rid: stamp.UTC(), Batch: batch}
	// 同批次里按令牌签发顺序配对：update 之后的第一枚 create ↔ 它；create 之前的最后一枚 update ↔ 它。
	rows, err := tx.Query(ctx, `SELECT id, op, coalesce(event_id,0), event_uid FROM workspace.sync_confirmations
		WHERE tenant_id=$1 AND mailbox_id=$2 AND source_id=$3 AND batch_id=$4::uuid AND scope='thisandfuture' AND recurrence_id=$5 AND op IN ('update','create')
		ORDER BY id`, l.TenantID, l.MailboxID, l.ID, batch, rid)
	if err != nil {
		return nil, false, err
	}
	type sib struct {
		id, event int64
		op, uid   string
	}
	var sibs []sib
	for rows.Next() {
		var s sib
		if err := rows.Scan(&s.id, &s.op, &s.event, &s.uid); err != nil {
			rows.Close()
			return nil, false, err
		}
		sibs = append(sibs, s)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	switch op {
	case "update":
		role.Role = splitTruncate
		for _, s := range sibs {
			if s.op == "create" && s.id > id {
				if perr := tx.QueryRow(ctx, `SELECT id FROM public.mailbox_events WHERE tenant_id=$1 AND mailbox_id=$2 AND uid=$3 AND calendar_id=$4
					ORDER BY id DESC LIMIT 1`, l.TenantID, l.MailboxID, s.uid, l.CollectionID).Scan(&role.PairID); perr != nil && !errors.Is(perr, pgx.ErrNoRows) {
					return nil, false, perr
				}
				break
			}
		}
	default:
		role.Role = splitCreate
		for _, s := range sibs {
			if s.op == "update" && s.id < id {
				role.PairID = s.event
			}
		}
	}
	return role, true, nil
}

// seriesEndedBefore 报告上游基线是否已在 rid 之前结束（截断已生效）：非重复事件视为已结束；无法确定（解析失败 / 实例过多）视为未结束。
func seriesEndedBefore(raw []byte, rid time.Time) bool {
	m, err := parseRemote(synctypes.KindCalendar, raw)
	if err != nil || m.Event == nil {
		return false
	}
	if m.Event.RRule == "" {
		return m.Event.StartsAt.UTC().Before(rid)
	}
	hits, err := collab.ExpandInstances(*m.Event, rid, rid.AddDate(5, 0, 0))
	if err != nil {
		return false
	}
	for _, h := range hits {
		if !h.Before(rid) {
			return false
		}
	}
	return true
}

// splitPrereq 是新系列（create 角色）推送前的前置检查：旧系列的上游基线必须已被截断。
// 返回 (等待, 终止码)：都为零值表示可以创建。
func (r *runCtx) splitPrereq(ctx context.Context, tx pgx.Tx, row *OutboxRow, role *splitRole) (wait bool, dead string, err error) {
	l := r.l
	if role.PairID == 0 {
		return false, itemCodeSplitOrphan, nil
	}
	if a, _, aerr := getItemByResource(ctx, tx, l.ID, role.PairID, false); aerr != nil {
		return false, "", aerr
	} else if a != nil && len(a.RemoteRaw) > 0 && a.State != ItemPendingCreate && seriesEndedBefore(a.RemoteRaw, role.Rid) {
		return false, "", nil
	}
	ao, _, err := getOutbox(ctx, tx, l.ID, l.Kind, role.PairID, false)
	if err != nil {
		return false, "", err
	}
	switch {
	case ao == nil:
		return false, itemCodeSplitOrphan, nil
	case ao.Status == OutboxDead:
		return false, itemCodeSplitPrereq, nil
	case r.e.now().Sub(row.FirstEnqueued) > splitWaitMax:
		return false, itemCodeSplitPrereq, nil
	}
	return true, "", nil
}

// prepareSplitTruncate 在 A（旧系列）的推送准备里，用 Patcher.Split 产出截断后的原文，替代普通 Patch。
// 返回 true 表示已处理（prep.raw / prep.split 或 prep.hold 已设置）；false 表示走普通补丁路径（语义由本地行决定，结果等价）。
func (r *runCtx) prepareSplitTruncate(ctx context.Context, tx pgx.Tx, prep *pushPrep, class string) (bool, error) {
	role := prep.splitRole
	if role == nil || role.Role != splitTruncate || prep.item == nil || len(prep.item.RemoteRaw) == 0 {
		return false, nil
	}
	if class != "" && class != "organizer" && class != "personal" {
		prep.hold = itemCodeSplitScope // 非组织者 / 非个人类：不得拆分，也不得退化成普通补丁
		return true, nil
	}
	if role.PairID == 0 {
		return false, nil
	}
	l, e := r.l, r.e
	b, err := loadLocal(ctx, tx, l.Kind, l.TenantID, l.MailboxID, role.PairID, false)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (b.Deleted || b.Event == nil || b.CollectionID != l.CollectionID)) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	edited := *b.Event
	if edited.Overrides == nil {
		edited.Overrides = []collab.OccurrenceOverride{} // 以新系列本地行的覆盖为准，不让 Patcher 再按偏移迁移
	}
	_, ruid := newKey(l.Kind, b.UID)
	out, err := e.patcher.Split(synctypes.SplitInput{BaseRaw: prep.item.RemoteRaw, Edited: edited, FromInstance: role.Rid.Format(time.RFC3339),
		NewUID: ruid, Self: r.self, Now: e.now()})
	if err != nil {
		if errors.Is(err, synctypes.ErrUnpatchable) && strings.Contains(err.Error(), "split-class") {
			prep.hold = itemCodeSplitScope
			return true, nil
		}
		return false, nil // 无法无损拆分：退回普通补丁（本地行才是真相）；新系列仍由前置检查保证在截断之后创建
	}
	tm, terr := parseRemote(l.Kind, out.TruncatedRaw)
	if terr != nil || tm.Digest != prep.local.Digest {
		return false, nil // 截断结果与本地行不一致（本地又被编辑过）：以本地行为准，走普通补丁
	}
	sp := &splitPlan{pairID: b.ID}
	if cm, cerr := parseRemote(l.Kind, out.CreatedRaw); cerr == nil && cm.Digest == b.Digest {
		sp.created, sp.diff = out.CreatedRaw, out.CreatedDiff
	}
	prep.raw, prep.diff, prep.split = out.TruncatedRaw, out.TruncatedDiff, sp
	return true, nil
}

// splitStep2 在步骤 1 成功后立即执行步骤 2（新系列的创建）。新系列的出站项不处于 pending / retry（已在飞 / 被保留 / 死信 / 不存在）
// 或尚在失败退避中时不抢跑（只是在等旧系列的新系列出站项不受退避限制）：它会在后续运行里经正常路径（含前置检查）上推。返回值语义同 pushOne。
func (r *runCtx) splitStep2(ctx context.Context, sp *splitPlan) (bool, bool, error) {
	l := r.l
	if sp == nil || r.pushes >= r.e.cfg.MaxPushPerRun {
		return false, false, nil
	}
	var brow *OutboxRow
	if err := r.e.plainTx(ctx, l, func(tx pgx.Tx) error {
		var err error
		brow, _, err = getOutbox(ctx, tx, l.ID, l.Kind, sp.pairID, false)
		return err
	}); err != nil {
		return false, false, err
	}
	now := r.e.now()
	if brow == nil || (brow.Status != OutboxPending && brow.Status != OutboxRetry) || brow.NotBefore.After(now) || (brow.Attempts > 0 && brow.NextAttemptAt.After(now)) || r.handled[brow.ID] {
		return false, false, nil
	}
	if len(sp.created) > 0 {
		r.splitRaw[sp.pairID] = sp
	}
	r.handled[brow.ID] = true
	r.pushes++
	r.counts["split_step2"]++
	return r.pushOne(ctx, brow)
}

// holdSplitWait 把新系列的出站项放回队列等待旧系列截断（不计失败、不动 attempts）。
func (r *runCtx) holdSplitWait(ctx context.Context, row *OutboxRow) error {
	r.counts["split_waiting"]++
	return r.requeue(ctx, row, OutboxRetry, splitWaitDelay, "")
}
