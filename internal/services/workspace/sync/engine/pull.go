package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	appcollab "github.com/bushixiucai/urmail/internal/collab"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

// obs 是一次对远端条目的观测。
type obs struct {
	Key      string
	ETag     string
	Content  []byte
	Modified *time.Time
	// ForceLocalChanged：把「本地已改动」强制计入（缺少基线的条目在推送前对账时使用）。
	ForceLocalChanged bool
}

// pullResult 汇总拉取阶段（供收尾与分级降级使用）。
type pullResult struct {
	fullListing bool // 本次看到了一个完整的全量列表
	// partial 只表示「列表级 / 预算级」的未完成（预算耗尽、取正文上限、游标不前进）：不推进游标、抑制删除推导。
	// 条目级错误（无法解析、超限、单条写失败）不再令运行 partial，而是隔离该条目（见 quarantine.go）。
	partial        bool
	incomplete     bool // 列表不完整（FullComplete=false）：禁止推出任何删除
	cursor         string
	missingPending int  // 仍带「缺失一次」标记、等待第二次观测的条目数
	retryFull      bool // 有条目首次写失败：下一轮做一次全量对账让它重试（二次失败即隔离，不再重试）
}

func (r *runCtx) principal() appcollab.Principal {
	return appcollab.Principal{TenantID: r.l.TenantID, MailboxID: r.l.MailboxID}
}

// pull 执行拉取阶段：变更检测 → 分类 → 应用（§6、§7）。
func (r *runCtx) pull(ctx context.Context) (pullResult, error) {
	var res pullResult
	l := r.l
	cursor := l.RemoteCursor
	// 初次基线 / 待确认的「缺失一次」标记 / 恢复对账：从全量列表开始。
	if l.State == StateInitialSync || l.statsBool("confirm_missing") || l.statsBool("force_full") {
		cursor = ""
	}
	observed := map[string]struct{}{}
	var removed []string
	sawFull, fullComplete, resetOnce := false, true, false
	pages := 0
	for {
		if err := r.checkBudget(ctx); err != nil {
			res.partial = true
			return res, nil
		}
		d, err := r.changes(ctx, cursor)
		if err != nil {
			return res, err
		}
		pages++
		if d.CursorReset {
			if resetOnce {
				return res, &synctypes.AdapterError{Code: synctypes.ErrCursorReset}
			}
			resetOnce = true
			// 游标失效：清游标，退回全量对账；对账期间不得由缺失推出删除（两次观测规则）。
			cursor = ""
			observed = map[string]struct{}{}
			removed = nil
			sawFull, fullComplete = false, true
			if err := r.e.persistCursor(ctx, l, "", false); err != nil {
				return res, err
			}
			continue
		}
		if d.Mode == "full" {
			sawFull = true
			if !d.HasMore && !d.FullComplete {
				fullComplete = false
			}
		}
		for _, it := range d.Items {
			if d.Mode == "full" || cursor == "" {
				observed[it.Key] = struct{}{}
			}
		}
		removed = append(removed, d.Removed...)
		if err := r.processItems(ctx, d.Items, &res); err != nil {
			return res, err
		}
		if !d.HasMore {
			res.cursor = d.NextCursor
			break
		}
		if d.NextCursor == cursor || d.NextCursor == "" || pages > 200 {
			// 游标不前进：适配器异常，按列表不完整处理。
			fullComplete = false
			res.partial = true
			break
		}
		cursor = d.NextCursor
	}
	if sawFull {
		res.fullListing = true
		res.incomplete = !fullComplete
	}
	// 删除判定：服务器通知（delta Removed）直接采信；全量列表只在「完整且连续两次观测缺失」时才算。
	var deletes []string
	deletes = append(deletes, removed...)
	if sawFull && fullComplete && !res.partial {
		missing, err := r.markMissing(ctx, observed, &res)
		if err != nil {
			return res, err
		}
		deletes = append(deletes, missing...)
	} else if sawFull && !fullComplete {
		r.log("incomplete listing, deletions suppressed")
	}
	if len(deletes) > 0 {
		if err := r.applyRemoteDeletes(ctx, deletes, sawFull && fullComplete); err != nil {
			return res, err
		}
	}
	return res, nil
}

func (r *runCtx) changes(ctx context.Context, cursor string) (synctypes.Delta, error) {
	var d synctypes.Delta
	err := r.call(ctx, func(ctx context.Context) error {
		var err error
		d, err = r.ad.Changes(ctx, cursor, r.e.cfg.PageLimit)
		return err
	})
	return d, err
}

// processItems 处理一页远端条目：只对「可能有变化」的条目取正文（etag 未变且已有基线则跳过）。
func (r *runCtx) processItems(ctx context.Context, items []synctypes.RemoteItem, res *pullResult) error {
	var need []string
	byKey := map[string]synctypes.RemoteItem{}
	for _, it := range items {
		if it.Key == "" {
			continue
		}
		if len(it.Content) > 0 {
			if err := r.applyObs(ctx, obs{Key: it.Key, ETag: it.ETag, Content: it.Content, Modified: it.ModifiedAt}, res); err != nil {
				return err
			}
			continue
		}
		skip, err := r.unchangedByETag(ctx, it)
		if err != nil {
			return err
		}
		if skip {
			continue
		}
		need = append(need, it.Key)
		byKey[it.Key] = it
	}
	batch := min(max(r.caps().MaxBatch, 1), 50)
	for len(need) > 0 {
		if r.fetches >= r.e.cfg.MaxFetchPerRun {
			res.partial = true
			return nil
		}
		n := min(batch, len(need), r.e.cfg.MaxFetchPerRun-r.fetches)
		keys := need[:n]
		need = need[n:]
		var got []synctypes.RemoteItem
		if err := r.call(ctx, func(ctx context.Context) error {
			var err error
			got, err = r.ad.Fetch(ctx, keys)
			return err
		}); err != nil {
			return err
		}
		r.fetches += n
		for _, g := range got {
			if _, ok := byKey[g.Key]; !ok || len(g.Content) == 0 {
				continue
			}
			etag := g.ETag
			if etag == "" {
				etag = byKey[g.Key].ETag
			}
			mod := g.ModifiedAt
			if mod == nil {
				mod = byKey[g.Key].ModifiedAt
			}
			if err := r.applyObs(ctx, obs{Key: g.Key, ETag: etag, Content: g.Content, Modified: mod}, res); err != nil {
				return err
			}
		}
		if err := r.heartbeat(ctx); err != nil {
			return err
		}
	}
	return nil
}

// unchangedByETag 报告某条只有 etag 的观测是否与已有基线一致（一致则无需取正文；同时清除「缺失一次」标记）。
func (r *runCtx) unchangedByETag(ctx context.Context, it synctypes.RemoteItem) (bool, error) {
	skip := false
	err := r.e.plainTx(ctx, r.l, func(tx pgx.Tx) error {
		m, _, err := getItemByKey(ctx, tx, r.l.ID, it.Key, true)
		if err != nil || m == nil {
			return err
		}
		if m.quarantined() {
			// 隔离项：「缺失一次」标记随条目重现而清除（还原稳定码）；ETag 未变（且非弱）则不重复取正文，ETag 变了才重新评估。
			if m.LastErrorCode == markMissingOnce {
				m.LastErrorCode = m.LockReason
				if err := updateItem(ctx, tx, m); err != nil {
					return err
				}
			}
			skip = it.ETag != "" && (len(it.ETag) < 2 || it.ETag[:2] != "W/") && m.RemoteETag == it.ETag
			return nil
		}
		if m.LastErrorCode == markMissingOnce {
			m.LastErrorCode = ""
			if err := updateItem(ctx, tx, m); err != nil {
				return err
			}
		}
		if m.State == ItemSuppressed || m.State == ItemBlocked {
			skip = true
			return nil
		}
		weak := len(it.ETag) >= 2 && it.ETag[:2] == "W/"
		if it.ETag != "" && !weak && m.RemoteETag == it.ETag && m.BaseModelDigest != "" && m.State != ItemRemoteGone && m.State != ItemDeleted {
			skip = true
		}
		return nil
	})
	return skip, err
}

// markMissing 对全量列表里缺失的映射做两次观测：首次缺失仅打标，已打标且再次缺失才返回为删除候选。
func (r *runCtx) markMissing(ctx context.Context, observed map[string]struct{}, res *pullResult) ([]string, error) {
	var confirmed []string
	err := r.e.plainTx(ctx, r.l, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT upstream_path, last_error_code FROM workspace.dav_source_items
			WHERE source_id=$1 AND item_state NOT IN ('pending_create','deleted','remote_gone','suppressed')`, r.l.ID)
		if err != nil {
			return err
		}
		type miss struct{ key, code string }
		var misses []miss
		for rows.Next() {
			var k, code string
			if err := rows.Scan(&k, &code); err != nil {
				rows.Close()
				return err
			}
			if _, ok := observed[k]; !ok {
				misses = append(misses, miss{k, code})
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, m := range misses {
			if m.code == markMissingOnce {
				confirmed = append(confirmed, m.key)
				continue
			}
			res.missingPending++
			if _, err := tx.Exec(ctx, `UPDATE workspace.dav_source_items SET last_error_code=$3 WHERE source_id=$1 AND upstream_path=$2`,
				r.l.ID, m.key, markMissingOnce); err != nil {
				return err
			}
		}
		return nil
	})
	return confirmed, err
}

// applyRemoteDeletes 应用远端删除（含熔断：入站批量删除 → needs_attention(REMOTE_MASS_DELETE)，保留本地）。
func (r *runCtx) applyRemoteDeletes(ctx context.Context, keys []string, listingComplete bool) error {
	keys = dedupe(keys)
	// 只统计「真的会删」的候选：有映射、未处于已删除类状态。
	live := make([]string, 0, len(keys))
	for _, k := range keys {
		var state string
		err := r.e.plainTx(ctx, r.l, func(tx pgx.Tx) error {
			it, _, err := getItemByKey(ctx, tx, r.l.ID, k, false)
			if it != nil {
				state = it.State
				if it.quarantined() {
					// 隔离项没有本地行：远端条目消失即清掉隔离记录，不计入批量删除熔断。
					state = ""
					_, err = tx.Exec(ctx, `DELETE FROM workspace.dav_source_items WHERE id=$1`, it.ID)
				}
			}
			return err
		})
		if err != nil {
			return err
		}
		if state != "" && state != ItemDeleted && state != ItemRemoteGone && state != ItemSuppressed {
			live = append(live, k)
		}
	}
	if len(live) == 0 {
		return nil
	}
	mapped, err := r.mappedCount(ctx)
	if err != nil {
		return err
	}
	confirmed := r.l.statsBool("confirm_mass_delete")
	md := MassDeleteOf(r.pol)
	if r.l.HoldDeletes && !confirmed {
		r.counts["held_inbound_deletes"] += len(live)
		return r.e.setState(ctx, r.l, StateNeedsAttention, ReasonRestoreReconcile)
	}
	if !confirmed && md.InboundMassDelete(len(live), mapped, listingComplete) {
		r.counts["held_inbound_deletes"] += len(live)
		r.e.metrics.BreakerTrip("mass_delete_inbound")
		r.e.audit.Record(ctx, AuditEvent{TenantID: r.l.TenantID, MailboxID: r.l.MailboxID, Action: "sync.mass_delete.held", TargetType: "sync_link",
			TargetID: itoa(r.l.ID), Detail: map[string]any{"direction": "inbound", "count": len(live), "mapped": mapped, "threshold": md.Threshold(mapped)}})
		r.e.notifier.Notify(ctx, Notification{TenantID: r.l.TenantID, MailboxID: r.l.MailboxID, Type: "sync.mass_delete_hold", SourceID: r.l.ID,
			Kind: string(r.l.Kind), Reason: ReasonRemoteMassDelete, Count: len(live)})
		if err := r.e.mergeStats(ctx, r.l, map[string]any{"remote_mass_delete_pending": len(live)}); err != nil {
			return err
		}
		return r.e.setState(ctx, r.l, StateNeedsAttention, ReasonRemoteMassDelete)
	}
	for _, k := range live {
		if err := r.applyOne(ctx, obsDeleted(k), nil); err != nil {
			return err
		}
	}
	return nil
}

func obsDeleted(key string) obs { return obs{Key: key} }

func (r *runCtx) mappedCount(ctx context.Context) (int, error) {
	var n int
	err := r.e.plainTx(ctx, r.l, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM workspace.dav_source_items WHERE source_id=$1 AND resource_id >= 0 AND item_state NOT IN ('deleted','remote_gone')`, r.l.ID).Scan(&n)
	})
	return n, err
}

func dedupe(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

// applyObs 应用一条带正文的远端观测：先解析，再在栅栏事务里分类并执行。
// 条目级失败（无法解析 / 超限 / 单条写失败）只隔离该条目并计 item_errors，**不**使整次运行 partial，
// 其余条目照常同步、链路可进入 active；只有列表级失败才令运行 partial（见 pullResult.partial）。
func (r *runCtx) applyObs(ctx context.Context, o obs, res *pullResult) error {
	m, perr := parseRemote(r.l.Kind, o.Content)
	if perr != nil {
		code := itemCodeUnparseable
		if errors.Is(perr, errTooLarge) {
			code = itemCodeTooLarge
		}
		return r.quarantine(ctx, o, code, res)
	}
	r.counts["pulled_items"]++
	if err := r.applyOne(ctx, o, &m); err != nil {
		if errors.Is(err, errItemFailed) {
			return r.quarantine(ctx, o, itemCodeApplyFailed, res)
		}
		return err
	}
	return nil
}

var errItemFailed = errors.New("item failed")

// markItemError 在已有映射上记录条目级错误码（不改动内容基线）。
func (r *runCtx) markItemError(ctx context.Context, key, code string) error {
	return r.e.plainTx(ctx, r.l, func(tx pgx.Tx) error {
		it, _, err := getItemByKey(ctx, tx, r.l.ID, key, true)
		if err != nil || it == nil {
			return err
		}
		if it.LastErrorCode == code {
			return nil
		}
		it.LastErrorCode = code
		return updateItem(ctx, tx, it)
	})
}

func keyHash(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// classifyRemote 用补丁器给远端原文分类（无补丁器 → personal）。
func (r *runCtx) classifyRemote(raw []byte) synctypes.Classification {
	if r.e.patcher == nil || len(raw) == 0 {
		return synctypes.Classification{Class: "personal"}
	}
	c, err := r.e.patcher.Classify(r.l.Kind, raw, r.self)
	if err != nil {
		return synctypes.Classification{Class: "personal", LockReason: itemCodeUnpatchable}
	}
	if c.Class == "" {
		c.Class = "personal"
	}
	return c
}

// applyOne 在一个栅栏事务里处理单条观测（删除通知时 m 为 nil）。
func (r *runCtx) applyOne(ctx context.Context, o obs, m *remoteModel) error {
	observedAt := r.e.now()
	var cls synctypes.Classification
	if m != nil {
		cls = r.classifyRemote(o.Content)
	}
	err := r.e.fencedTx(ctx, r.l, func(tx pgx.Tx) error {
		return r.applyTx(ctx, tx, o, m, cls, observedAt)
	})
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrSuperseded), ctx.Err() != nil:
		return err
	case errors.Is(err, errSkipItem):
		return nil
	}
	r.log("item apply failed", "code", errCode(err))
	return errItemFailed
}

var errSkipItem = errors.New("skip item")

func errCode(err error) string {
	var pg interface{ SQLState() string }
	if errors.As(err, &pg) {
		return "SQL_" + pg.SQLState()
	}
	return "ERROR"
}

func (r *runCtx) applyTx(ctx context.Context, tx pgx.Tx, o obs, m *remoteModel, cls synctypes.Classification, observedAt time.Time) error {
	l := r.l
	kind := l.Kind
	p := r.principal()
	it, _, err := getItemByKey(ctx, tx, l.ID, o.Key, true)
	if err != nil {
		return err
	}
	remoteDeleted := m == nil
	if remoteDeleted && it == nil {
		return nil
	}
	if it != nil && (it.State == ItemSuppressed || it.State == ItemBlocked) {
		return nil
	}
	var local *localItem
	if it != nil {
		local, err = loadLocal(ctx, tx, kind, l.TenantID, l.MailboxID, it.ResourceID, true)
		if errors.Is(err, pgx.ErrNoRows) {
			// 本地行已被清理：映射作废，按无映射处理。
			if _, err := tx.Exec(ctx, `DELETE FROM workspace.dav_source_items WHERE id=$1`, it.ID); err != nil {
				return err
			}
			it, local = nil, nil
		} else if err != nil {
			return err
		}
	}
	if remoteDeleted && it == nil {
		return nil
	}
	if it != nil && remoteDeleted && (it.State == ItemRemoteGone || it.State == ItemDeleted) {
		return nil
	}

	// 重复 UID 防护：同一链路里另一个 key 已占用该远端 UID → 跳过（不重复镜像）。
	if it == nil && m != nil && kind == synctypes.KindCalendar && m.UID != "" {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM workspace.dav_source_items WHERE source_id=$1 AND remote_uid=$2 AND item_state<>'deleted'`,
			l.ID, m.UID).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			r.counts["skipped_duplicate_uid"]++
			return errSkipItem
		}
	}

	in := PullInput{HasMapping: it != nil, LocalExists: local != nil, RemoteDeleted: remoteDeleted, Policy: l.ConflictPolicy}
	var tRemote time.Time
	anomaly := false
	if m != nil {
		var base time.Time
		if it != nil && it.LastSyncedAt != nil {
			base = *it.LastSyncedAt
		}
		tRemote, anomaly = ClampRemoteTime(o.Modified, base, observedAt)
	} else {
		tRemote = observedAt
	}
	if anomaly {
		r.counts["clock_anomalies"]++
		r.e.metrics.ClockAnomaly(l.AdapterLabel())
	}
	in.TRemote = tRemote
	if it != nil && local != nil {
		in.LocalDeleted = local.Deleted
		baseline := it.BaseModelDigest != ""
		if baseline {
			in.LocalChanged = local.Deleted || (local.Version != it.BaseVersion && local.Digest != it.BaseModelDigest)
		} else if o.ForceLocalChanged {
			in.LocalChanged = true
		}
		tl := local.UpdatedAt
		if local.Deleted && !local.DeletedAt.IsZero() {
			tl = local.DeletedAt
		}
		in.TLocal = SanitizeLocalTime(tl, r.e.now(), observedAt)
		in.SchedClass = it.SchedClass
		if m != nil {
			in.RemoteEqualsLocal = m.Digest == local.Digest
			switch {
			case !baseline:
				in.RemoteChanged = !in.RemoteEqualsLocal
			case RawDigest(o.Content) == it.ContentDigest && it.State != ItemRemoteGone && it.State != ItemDeleted:
				in.RemoteChanged = false
			default:
				in.RemoteChanged = m.Digest != it.BaseModelDigest
			}
			if !isSchedClass(in.SchedClass) && isSchedClass(cls.Class) {
				in.SchedClass = cls.Class
			}
		}
	}

	var act PullAction
	switch {
	case it != nil && local != nil && m != nil && (it.State == ItemRemoteGone || it.State == ItemDeleted) && local.Deleted:
		// 远端条目「复活」（来源恢复 / 其他客户端重建）：恢复本地并应用远端内容。
		act = PullAction{Kind: ActRestoreApply}
	default:
		act = ClassifyPull(in)
	}

	// 乒乓：远端应用会翻转 origin；窗口内累计过多 → 阻断该条目（§8）。
	if (act.Kind == ActApplyRemote || act.Kind == ActRestoreApply) && it != nil && it.State != ItemRemoteGone && it.State != ItemDeleted {
		cnt, ws, tripped := NextFlip(it.Origin, "remote", it.FlipCount, it.FlipWindowStart, observedAt)
		it.FlipCount, it.FlipWindowStart = cnt, ws
		if tripped {
			return r.blockPingPong(ctx, tx, it, local, o)
		}
	}
	return r.execPull(ctx, tx, p, it, local, m, o, cls, act, in, observedAt, anomaly)
}

// blockPingPong 把条目转为 blocked(PING_PONG)，保留本地版本到冲突区，出站项转 dead。
func (r *runCtx) blockPingPong(ctx context.Context, tx pgx.Tx, it *Item, local *localItem, o obs) error {
	l := r.l
	if local != nil {
		if err := r.writeConflict(ctx, tx, it, local.ID, &ConflictSpec{Reason: "ping_pong", Loser: "local"}, snapshotOf(local), time.Time{}, time.Time{}, false); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE workspace.sync_outbox SET status='dead', last_error_code=$4 WHERE source_id=$1 AND kind=$2 AND local_id=$3`,
			l.ID, string(l.Kind), local.ID, itemCodePingPong); err != nil {
			return err
		}
	}
	it.State, it.LastErrorCode = ItemBlocked, itemCodePingPong
	it.RemoteETag = o.ETag
	if err := updateItem(ctx, tx, it); err != nil {
		return err
	}
	r.counts["ping_pong"]++
	r.e.metrics.PingPong()
	r.e.audit.Record(ctx, AuditEvent{TenantID: l.TenantID, MailboxID: l.MailboxID, Action: "sync.item.blocked", TargetType: "sync_link",
		TargetID: itoa(l.ID), Detail: map[string]any{"code": itemCodePingPong}})
	return nil
}

// snapshotOf 返回败方的规范化模型（JSON，已封顶）。
func snapshotOf(local *localItem) any {
	switch {
	case local == nil:
		return map[string]any{}
	case local.Event != nil:
		return local.Event
	case local.Contact != nil:
		return local.Contact
	}
	return map[string]any{}
}

func snapshotOfRemote(m *remoteModel) any {
	switch {
	case m == nil:
		return map[string]any{"deleted": true}
	case m.Event != nil:
		return m.Event
	case m.Contact != nil:
		return m.Contact
	}
	return map[string]any{}
}

// writeConflict 写入 sync_conflicts（败方规范化快照，不含原文）并记账。
func (r *runCtx) writeConflict(ctx context.Context, tx pgx.Tx, it *Item, localID int64, spec *ConflictSpec, snapshot any, tLocal, tRemote time.Time, anomaly bool) error {
	info := map[string]any{"policy": r.l.ConflictPolicy, "near_simultaneous": spec.Near, "sched_rebase": spec.SchedRebase, "clock_anomaly": anomaly}
	if !tLocal.IsZero() {
		info["t_local"] = tLocal.Unix()
	}
	if !tRemote.IsZero() {
		info["t_remote"] = tRemote.Unix()
	}
	key := ""
	if it != nil {
		key = it.Key
	}
	if err := insertConflict(ctx, tx, r.l, key, localID, spec, snapshot, info); err != nil {
		return err
	}
	r.counts["conflicts"]++
	winner := "remote"
	if spec.Loser == "remote" {
		winner = "local"
	}
	r.e.metrics.Conflict(r.l.ConflictPolicy, winner)
	return nil
}

// execPull 执行分类动作并维护映射。
func (r *runCtx) execPull(ctx context.Context, tx pgx.Tx, p appcollab.Principal, it *Item, local *localItem, m *remoteModel, o obs,
	cls synctypes.Classification, act PullAction, in PullInput, observedAt time.Time, anomaly bool) error {
	l := r.l
	kind := l.Kind
	now := observedAt
	refreshRemote := func(target *Item) {
		if m == nil {
			return
		}
		target.RemoteETag = o.ETag
		target.RemoteRaw = o.Content
		target.ContentDigest = RawDigest(o.Content)
		target.RemoteModifiedAt = o.Modified
		target.VCardVersion = ""
		if m.Contact != nil {
			target.VCardVersion = vcardVersionOf(o.Content)
		}
		if target.LastErrorCode == markMissingOnce || target.LastErrorCode == itemCodeUnparseable || target.LastErrorCode == itemCodeTooLarge ||
			target.LastErrorCode == itemCodeApplyFailed {
			target.LastErrorCode = ""
		}
	}
	applyClass := func(target *Item) {
		if m == nil {
			return
		}
		target.SchedClass, target.LockReason, target.AttendeeCount = cls.Class, cls.LockReason, cls.OthersCount
	}
	conflict := func(snapshot any) error {
		if act.Conflict == nil {
			return nil
		}
		lid := int64(0)
		if local != nil {
			lid = local.ID
		}
		return r.writeConflict(ctx, tx, it, lid, act.Conflict, snapshot, in.TLocal, in.TRemote, anomaly)
	}
	settleState := func(target *Item, def string) {
		target.State = def
		if target.LockReason != "" && def == ItemSynced {
			target.State = ItemReadonly
		}
	}

	switch act.Kind {
	case ActNone:
		if it == nil {
			return nil
		}
		changed := false
		if it.LastErrorCode == markMissingOnce {
			it.LastErrorCode, changed = "", true
		}
		if m != nil && (it.RemoteETag != o.ETag || it.ContentDigest != RawDigest(o.Content) || len(it.RemoteRaw) == 0) {
			refreshRemote(it)
			applyClass(it)
			if it.State == ItemReadonly && it.LockReason == "" {
				it.State = ItemSynced
			} else if it.State == ItemSynced && it.LockReason != "" {
				it.State = ItemReadonly
			}
			changed = true
		}
		if m != nil && it.RemoteUID == "" && m.UID != "" {
			it.RemoteUID, changed = m.UID, true
		}
		if !changed {
			return nil
		}
		return updateItem(ctx, tx, it)

	case ActBaselineOnly:
		if it.BaseModelDigest != "" {
			r.e.metrics.EchoSuppressed()
			r.counts["echo_suppressed"]++
		}
		refreshRemote(it)
		applyClass(it)
		it.BaseVersion, it.BaseModelDigest = local.Version, local.Digest
		it.LastSyncedAt = &now
		if m.UID != "" {
			it.RemoteUID = m.UID
		}
		if it.State == ItemPendingUpdate || it.State == ItemPendingDelete || it.State == ItemHeldDelete || it.State == ItemHeldSched {
			if err := deleteOutbox(ctx, tx, l.ID, kind, local.ID); err != nil {
				return err
			}
		}
		settleState(it, ItemSynced)
		r.counts["baseline_only"]++
		return updateItem(ctx, tx, it)

	case ActCreateLocal:
		uid := ""
		if m.Event != nil {
			uid = LocalUID(l.ID, m.UID)
		}
		id, ver, err := writeLocalCreate(ctx, tx, p, kind, l.CollectionID, uid, *m)
		if err != nil {
			return err
		}
		created, err := loadLocal(ctx, tx, kind, l.TenantID, l.MailboxID, id, false)
		if err != nil {
			return err
		}
		remoteUID := m.UID
		if remoteUID == "" {
			remoteUID = keyBase(o.Key)
		}
		item := &Item{Key: o.Key, ResourceID: id, RemoteUID: remoteUID, BaseVersion: ver, BaseModelDigest: created.Digest,
			State: ItemSynced, Origin: "remote", LastSyncedAt: &now}
		refreshRemote(item)
		applyClass(item)
		settleState(item, ItemSynced)
		if it != nil {
			// 同 key 的旧映射（deleted 终态）被新条目取代。
			if _, err := tx.Exec(ctx, `DELETE FROM workspace.dav_source_items WHERE id=$1`, it.ID); err != nil {
				return err
			}
		}
		r.counts["created"]++
		return insertItem(ctx, tx, l, item)

	case ActApplyRemote, ActRestoreApply:
		if err := conflict(snapshotOf(local)); err != nil {
			return err
		}
		cur := local
		if act.Kind == ActRestoreApply {
			if _, err := writeLocalRestore(ctx, tx, p, local); err != nil {
				return err
			}
			var err error
			if cur, err = loadLocal(ctx, tx, kind, l.TenantID, l.MailboxID, local.ID, true); err != nil {
				return err
			}
		}
		if _, err := writeLocalUpdate(ctx, tx, p, cur, *m); err != nil {
			return err
		}
		after, err := loadLocal(ctx, tx, kind, l.TenantID, l.MailboxID, local.ID, false)
		if err != nil {
			return err
		}
		refreshRemote(it)
		applyClass(it)
		it.BaseVersion, it.BaseModelDigest = after.Version, after.Digest
		it.Origin, it.LastSyncedAt = "remote", &now
		if m.UID != "" {
			it.RemoteUID = m.UID
		}
		if act.Conflict != nil && act.Conflict.SchedRebase {
			if err := holdOutbox(ctx, tx, l.ID, kind, local.ID, holdSchedRebase); err != nil {
				return err
			}
			it.State = ItemHeldSched
		} else {
			if err := deleteOutbox(ctx, tx, l.ID, kind, local.ID); err != nil {
				return err
			}
			settleState(it, ItemSynced)
		}
		r.counts["updated"]++
		return updateItem(ctx, tx, it)

	case ActKeepLocal:
		if err := conflict(snapshotOfRemote(m)); err != nil {
			return err
		}
		refreshRemote(it)
		applyClass(it)
		switch it.State {
		case ItemHeldDelete, ItemHeldSched, ItemBlocked, ItemReadonly:
		default:
			if local.Deleted {
				it.State = ItemPendingDelete
			} else {
				it.State = ItemPendingUpdate
			}
		}
		if it.State == ItemPendingDelete || it.State == ItemPendingUpdate {
			hint := "upsert"
			if local.Deleted {
				hint = "delete"
			}
			if err := ensureOutbox(ctx, tx, l, kind, local.ID, hint, local.Version); err != nil {
				return err
			}
		}
		return updateItem(ctx, tx, it)

	case ActDeleteLocal:
		if err := conflict(snapshotOf(local)); err != nil {
			return err
		}
		ver := local.Version
		if !local.Deleted {
			var err error
			if ver, err = writeLocalDelete(ctx, tx, p, local); err != nil {
				return err
			}
		}
		if err := deleteOutbox(ctx, tx, l.ID, kind, local.ID); err != nil {
			return err
		}
		it.State, it.BaseVersion, it.Origin, it.LastSyncedAt = ItemRemoteGone, ver, "remote", &now
		it.RemoteRaw, it.RemoteETag, it.LastErrorCode = nil, "", ""
		r.counts["deleted_local"]++
		return updateItem(ctx, tx, it)

	case ActMarkDeleted:
		if err := deleteOutbox(ctx, tx, l.ID, kind, local.ID); err != nil {
			return err
		}
		it.State, it.RemoteRaw, it.RemoteETag, it.LastErrorCode, it.LastSyncedAt = ItemDeleted, nil, "", "", &now
		return updateItem(ctx, tx, it)
	}
	return nil
}

func vcardVersionOf(raw []byte) string {
	up := bytes.ToUpper(raw)
	for _, v := range []string{"4.0", "3.0", "2.1"} {
		if bytes.Contains(up, []byte("VERSION:"+v)) {
			return v
		}
	}
	return ""
}

func keyBase(key string) string {
	for i := len(key) - 1; i >= 0; i-- {
		if key[i] == '/' {
			return key[i+1:]
		}
	}
	return key
}
