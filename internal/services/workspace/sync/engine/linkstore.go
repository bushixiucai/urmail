package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

// Link 是一条链路（workspace.dav_sources 一行）的引擎视图。凭据列不读取：凭据只在适配器里使用。
type Link struct {
	ID, TenantID, MailboxID int64
	Kind                    synctypes.Kind
	Name, Endpoint          string
	CollectionID            int64
	Generation              int64
	Direction               string
	ConflictPolicy          string
	DeletePolicy            string
	State, StateReason      string
	CursorKind              string
	RemoteCursor            string
	CursorEpoch             int64
	Capabilities            LinkCaps
	WritableConsent         string
	WritableEnabledAt       *time.Time
	LastPullAt, LastPushAt  *time.Time
	LastFullScanAt          *time.Time
	LastSyncedAt            *time.Time
	NextSyncAt              time.Time
	FailureCount            int
	BackoffUntil            *time.Time
	HoldDeletes             bool
	Stats                   map[string]any
	VCardVersion            string
	SchedLock               string
	SchedUnverified         bool
	SchedEvidenceMisses     int
	LeaseOwner              string
	LeaseUntil              *time.Time
}

// LinkCaps 是 capabilities 列里缓存的探测结果（describe 快照）。
type LinkCaps struct {
	CanWrite        bool     `json:"can_write"`
	Features        []string `json:"features,omitempty"`
	MaxItemBytes    int      `json:"max_item_bytes,omitempty"`
	MaxBatch        int      `json:"max_batch,omitempty"`
	MaxOpsPerMinute int      `json:"max_ops_per_minute,omitempty"`
	CursorKind      string   `json:"cursor_kind,omitempty"`
	AccountHint     string   `json:"account_hint,omitempty"`
	VCardVersion    string   `json:"vcard_version,omitempty"`
	DescribedAt     int64    `json:"described_at,omitempty"` // unix 秒
	Scheduling      struct {
		Upstream                string   `json:"upstream,omitempty"`
		SelfAddresses           []string `json:"self_addresses,omitempty"`
		ScheduleStatusInContent bool     `json:"schedule_status_in_content,omitempty"`
		SuppressNotifications   bool     `json:"suppress_notifications,omitempty"`
	} `json:"scheduling"`
}

// Ref 返回传给 AdapterFactory 的链路快照。
func (l *Link) Ref() synctypes.LinkRef {
	return synctypes.LinkRef{
		SourceID: l.ID, CollectionID: l.CollectionID, Generation: l.Generation, CursorEpoch: l.CursorEpoch,
		Owner: synctypes.Owner{TenantID: l.TenantID, MailboxID: l.MailboxID}, Kind: l.Kind,
		Endpoint: l.Endpoint, Direction: l.Direction, CursorKind: l.CursorKind, RemoteCursor: l.RemoteCursor,
	}
}

// Writable 报告链路方向是否允许推送。
func (l *Link) Writable() bool { return l.Direction == "both" || l.Direction == "push" }

// IsProvider 报告来源是否为 provider:// 端点（插件 / 远程）。
func (l *Link) IsProvider() bool { return strings.HasPrefix(l.Endpoint, "provider://") }

// AdapterLabel 是指标里的 adapter 标签（低基数：dav | provider）。
func (l *Link) AdapterLabel() string {
	if l.IsProvider() {
		return "provider"
	}
	return "dav"
}

// breakerKey 是熔断器 / 主机限流的维度：插件 ID（provider://<plugin_id>/…）或上游主机；解析失败回落到固定值。
func (l *Link) breakerKey() string {
	rest, ok := strings.CutPrefix(l.Endpoint, "provider://")
	if ok {
		id, _, _ := strings.Cut(rest, "/")
		return "plugin:" + id
	}
	rest = strings.TrimPrefix(strings.TrimPrefix(l.Endpoint, "https://"), "http://")
	host, _, _ := strings.Cut(rest, "/")
	host, _, _ = strings.Cut(host, "?")
	return "host:" + strings.ToLower(host)
}

// pluginID 返回 provider:// 端点的插件 ID（非 provider 为空）。
func (l *Link) pluginID() string {
	rest, ok := strings.CutPrefix(l.Endpoint, "provider://")
	if !ok {
		return ""
	}
	id, _, _ := strings.Cut(rest, "/")
	return id
}

const linkCols = `id,tenant_id,mailbox_id,kind,name,endpoint,coalesce(collection_id,0),generation,direction,conflict_policy,delete_policy,
 sync_state,state_reason,cursor_kind,remote_cursor,cursor_epoch,capabilities,writable_consent,writable_enabled_at,
 last_pull_at,last_push_at,last_full_scan_at,last_synced_at,next_sync_at,failure_count,backoff_until,hold_deletes,stats,vcard_version,
 sched_lock,sched_unverified,sched_evidence_misses,coalesce(lease_owner,''),lease_until`

func scanLink(row pgx.Row) (*Link, error) {
	var l Link
	var kind string
	var caps, stats []byte
	err := row.Scan(&l.ID, &l.TenantID, &l.MailboxID, &kind, &l.Name, &l.Endpoint, &l.CollectionID, &l.Generation, &l.Direction,
		&l.ConflictPolicy, &l.DeletePolicy, &l.State, &l.StateReason, &l.CursorKind, &l.RemoteCursor, &l.CursorEpoch, &caps,
		&l.WritableConsent, &l.WritableEnabledAt, &l.LastPullAt, &l.LastPushAt, &l.LastFullScanAt, &l.LastSyncedAt, &l.NextSyncAt,
		&l.FailureCount, &l.BackoffUntil, &l.HoldDeletes, &stats, &l.VCardVersion, &l.SchedLock, &l.SchedUnverified,
		&l.SchedEvidenceMisses, &l.LeaseOwner, &l.LeaseUntil)
	if err != nil {
		return nil, err
	}
	l.Kind = synctypes.Kind(kind)
	if len(caps) > 0 {
		_ = json.Unmarshal(caps, &l.Capabilities)
	}
	l.Stats = map[string]any{}
	if len(stats) > 0 {
		_ = json.Unmarshal(stats, &l.Stats)
	}
	return &l, nil
}

// getLink 读取一条未吊销的链路（不加锁，不认领）。
func (e *Engine) getLink(ctx context.Context, owner synctypes.Owner, id int64) (*Link, error) {
	tx, err := e.pool.MailboxTx(ctx, owner.TenantID, owner.MailboxID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	l, err := scanLink(tx.QueryRow(ctx, `SELECT `+linkCols+` FROM workspace.dav_sources
		WHERE id=$1 AND tenant_id=$2 AND mailbox_id=$3 AND revoked_at IS NULL`, id, owner.TenantID, owner.MailboxID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return l, err
}

// claim 认领链路租约并把 generation +1（栅栏）。due 为真时还要求 next_sync_at 已到。
// 返回 ErrBusy（租约被占用）或 ErrNotFound（不存在 / 已吊销）。
func (e *Engine) claim(ctx context.Context, owner synctypes.Owner, id int64, due bool) (*Link, error) {
	tx, err := e.pool.MailboxTx(ctx, owner.TenantID, owner.MailboxID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	l, err := scanLink(tx.QueryRow(ctx, `UPDATE workspace.dav_sources SET generation=generation+1, lease_owner=$4,
		lease_until=now()+make_interval(secs=>$5)
		WHERE id=$1 AND tenant_id=$2 AND mailbox_id=$3 AND revoked_at IS NULL AND collection_id IS NOT NULL
		  AND (lease_until IS NULL OR lease_until < now())
		  AND (NOT $6::bool OR next_sync_at <= now() OR EXISTS (SELECT 1 FROM workspace.sync_outbox o WHERE o.source_id=dav_sources.id
		        AND o.status IN ('pending','retry') AND o.not_before <= now() AND o.next_attempt_at <= now()))
		  AND EXISTS (SELECT 1 FROM public.mailboxes m WHERE m.tenant_id=$2 AND m.id=$3 AND m.status='active')
		RETURNING `+linkCols, id, owner.TenantID, owner.MailboxID, e.instance, e.cfg.LeaseTTL.Seconds(), due))
	if errors.Is(err, pgx.ErrNoRows) {
		// 区分「不存在」与「被占用」。
		var busy bool
		qerr := tx.QueryRow(ctx, `SELECT lease_until IS NOT NULL AND lease_until >= now() FROM workspace.dav_sources
			WHERE id=$1 AND tenant_id=$2 AND mailbox_id=$3 AND revoked_at IS NULL`, id, owner.TenantID, owner.MailboxID).Scan(&busy)
		if errors.Is(qerr, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		if qerr == nil && busy {
			return nil, ErrBusy
		}
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return l, nil
}

// renew 续租（心跳）。generation 失配 / 已吊销 → ErrSuperseded。
func (e *Engine) renew(ctx context.Context, l *Link) error {
	tag, err := e.pool.Exec(ctx, `UPDATE workspace.dav_sources SET lease_until=now()+make_interval(secs=>$3)
		WHERE id=$1 AND generation=$2 AND revoked_at IS NULL AND lease_owner=$4`, l.ID, l.Generation, e.cfg.LeaseTTL.Seconds(), e.instance)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrSuperseded
	}
	return nil
}

// fencedTx 在邮箱事务里执行 fn，并先对链路行做栅栏检查（generation 与吊销）：
// 失配返回 ErrSuperseded。链路行以 FOR NO KEY UPDATE 加锁，使撤销与单条目事务串行，同时不阻塞捕获触发器的外键检查。
// 事务内设置写者 GUC（urmail.dav_source_id）与回收站主体（urmail.trash_actor='source'），均为事务级。
func (e *Engine) fencedTx(ctx context.Context, l *Link, fn func(tx pgx.Tx) error) error {
	tx, err := e.pool.MailboxTx(ctx, l.TenantID, l.MailboxID)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var gen int64
	var revoked bool
	err = tx.QueryRow(ctx, `SELECT generation, revoked_at IS NOT NULL FROM workspace.dav_sources
		WHERE id=$1 AND tenant_id=$2 AND mailbox_id=$3 FOR NO KEY UPDATE`, l.ID, l.TenantID, l.MailboxID).Scan(&gen, &revoked)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrSuperseded
	}
	if err != nil {
		return err
	}
	if revoked || gen != l.Generation {
		return ErrSuperseded
	}
	if _, err := tx.Exec(ctx, `SELECT set_config($1,$2,true), set_config($3,'source',true)`,
		synctypes.GUCDAVSourceID, fmt.Sprint(l.ID), synctypes.GUCTrashActor); err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// plainTx 是不设写者 GUC 的栅栏事务（只写队列 / 映射 / 链路行，不写本地数据）。
func (e *Engine) plainTx(ctx context.Context, l *Link, fn func(tx pgx.Tx) error) error {
	tx, err := e.pool.MailboxTx(ctx, l.TenantID, l.MailboxID)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var gen int64
	var revoked bool
	err = tx.QueryRow(ctx, `SELECT generation, revoked_at IS NOT NULL FROM workspace.dav_sources
		WHERE id=$1 AND tenant_id=$2 AND mailbox_id=$3 FOR NO KEY UPDATE`, l.ID, l.TenantID, l.MailboxID).Scan(&gen, &revoked)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrSuperseded
	}
	if err != nil {
		return err
	}
	if revoked || gen != l.Generation {
		return ErrSuperseded
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// setState 在栅栏内更新链路状态与原因码，写审计 / 指标 / 通知。状态未变化时只在原因变化时更新。
func (e *Engine) setState(ctx context.Context, l *Link, state, reason string) error {
	if l.State == state && l.StateReason == reason {
		return nil
	}
	old, oldReason := l.State, l.StateReason
	err := e.plainTx(ctx, l, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE workspace.dav_sources SET sync_state=$2, state_reason=$3 WHERE id=$1 AND generation=$4`,
			l.ID, state, reason, l.Generation)
		return err
	})
	if err != nil {
		return err
	}
	l.State, l.StateReason = state, reason
	e.audit.Record(ctx, AuditEvent{TenantID: l.TenantID, MailboxID: l.MailboxID, Action: "sync.link.state_changed",
		TargetType: "sync_link", TargetID: fmt.Sprint(l.ID),
		Detail: map[string]any{"from": old, "to": state, "reason": reason, "previous_reason": oldReason}})
	if state == StateNeedsAttention || state == StateSuspended {
		e.notifier.Notify(ctx, Notification{TenantID: l.TenantID, MailboxID: l.MailboxID, Type: "sync.attention", SourceID: l.ID, Kind: string(l.Kind), Reason: reason})
	}
	if state == StateSuspended {
		e.audit.Record(ctx, AuditEvent{TenantID: l.TenantID, MailboxID: l.MailboxID, Action: "sync.link.suspended",
			TargetType: "sync_link", TargetID: fmt.Sprint(l.ID), Detail: map[string]any{"reason": reason, "layer": layerOf(reason)}})
	}
	return nil
}

func layerOf(reason string) string {
	switch reason {
	case ReasonInstanceDisabled, ReasonContactsDisabled:
		return "L0"
	case ReasonPolicyDisabled, ReasonHostNotAllowed:
		return "L1"
	case ReasonWriteScopeRevoked, ReasonGrantRevoked:
		return "L2"
	case ReasonConsentMissing:
		return "L3"
	}
	return ""
}

// saveCapabilities 缓存 describe 结果并同步 cursor_kind / vcard_version。
func (e *Engine) saveCapabilities(ctx context.Context, l *Link, caps LinkCaps) error {
	raw, err := json.Marshal(caps)
	if err != nil {
		return err
	}
	cursorKind := caps.CursorKind
	switch cursorKind {
	case "none", "ctag", "sync_token", "provider":
	default:
		cursorKind = l.CursorKind
	}
	err = e.plainTx(ctx, l, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE workspace.dav_sources SET capabilities=$2::jsonb, cursor_kind=$3,
			vcard_version=CASE WHEN $4 IN ('','3.0','4.0') THEN $4 ELSE vcard_version END WHERE id=$1 AND generation=$5`,
			l.ID, string(raw), cursorKind, caps.VCardVersion, l.Generation)
		return err
	})
	if err != nil {
		return err
	}
	l.Capabilities, l.CursorKind = caps, cursorKind
	return nil
}

// persistCursor 保存游标；cursor 为空表示「无游标，下次全量」。
func (e *Engine) persistCursor(ctx context.Context, l *Link, cursor string, fullScan bool) error {
	if len(cursor) > 2048 {
		cursor = ""
	}
	return e.plainTx(ctx, l, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE workspace.dav_sources SET remote_cursor=$2, last_pull_at=now(),
			last_full_scan_at=CASE WHEN $3 THEN now() ELSE last_full_scan_at END WHERE id=$1 AND generation=$4`,
			l.ID, cursor, fullScan, l.Generation)
		return err
	})
}

// mergeStats 对 stats 做浅合并（值为 nil 的键被删除）。
func (e *Engine) mergeStats(ctx context.Context, l *Link, patch map[string]any) error {
	raw, err := json.Marshal(patch)
	if err != nil {
		return err
	}
	return e.plainTx(ctx, l, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE workspace.dav_sources SET stats=(
			SELECT coalesce(jsonb_object_agg(k,v),'{}'::jsonb) FROM (
			  SELECT key AS k, value AS v FROM jsonb_each(stats) WHERE NOT ($2::jsonb ? key)
			  UNION ALL SELECT key, value FROM jsonb_each($2::jsonb) WHERE value <> 'null'::jsonb) merged)
			WHERE id=$1 AND generation=$3`, l.ID, string(raw), l.Generation)
		if err != nil {
			return err
		}
		for k, v := range patch {
			if v == nil {
				delete(l.Stats, k)
			} else {
				l.Stats[k] = v
			}
		}
		return nil
	})
}

// recordRun 写一条 sync_runs（每链路保留最近 200 条，超出的在同事务内滚动清理）。
func (e *Engine) recordRun(ctx context.Context, l *Link, trigger, result, code string, started time.Time, counts map[string]any) {
	raw, _ := json.Marshal(counts)
	tx, err := e.pool.MailboxTx(ctx, l.TenantID, l.MailboxID)
	if err != nil {
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err = tx.Exec(ctx, `INSERT INTO workspace.sync_runs(tenant_id,mailbox_id,source_id,started_at,finished_at,trigger,result,error_code,counts)
		VALUES($1,$2,$3,$4,now(),$5,$6,$7,$8::jsonb)`, l.TenantID, l.MailboxID, l.ID, started, trigger, result, code, string(raw)); err != nil {
		return
	}
	_, _ = tx.Exec(ctx, `DELETE FROM workspace.sync_runs WHERE source_id=$1 AND (started_at < now()-interval '14 days' OR id IN (
		SELECT id FROM workspace.sync_runs WHERE source_id=$1 ORDER BY started_at DESC, id DESC OFFSET 200))`, l.ID)
	_ = tx.Commit(ctx)
}

// finishLease 在栅栏内收尾：释放租约、写下次运行时间 / 失败计数 / 退避。
func (e *Engine) finishLease(ctx context.Context, l *Link, next time.Time, failures int, backoffUntil *time.Time, lastPush, lastPull bool) error {
	_, err := e.pool.Exec(ctx, `UPDATE workspace.dav_sources SET lease_owner=NULL, lease_until=NULL, next_sync_at=$2,
		failure_count=$3, backoff_until=$4,
		last_push_at=CASE WHEN $5 THEN now() ELSE last_push_at END,
		last_synced_at=CASE WHEN $6 THEN now() ELSE last_synced_at END
		WHERE id=$1 AND generation=$7`, l.ID, next, failures, backoffUntil, lastPush, lastPull, l.Generation)
	return err
}

// releaseOnly 仅释放租约（被取代 / 失败的兜底）。
func (e *Engine) releaseOnly(l *Link) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(context.Background()), 5*time.Second)
	defer cancel()
	_, _ = e.pool.Exec(ctx, `UPDATE workspace.dav_sources SET lease_owner=NULL, lease_until=NULL
		WHERE id=$1 AND generation=$2 AND lease_owner=$3`, l.ID, l.Generation, e.instance)
}

func (l *Link) statsBool(key string) bool {
	v, _ := l.Stats[key].(bool)
	return v
}
