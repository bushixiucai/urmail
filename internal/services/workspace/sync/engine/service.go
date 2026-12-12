package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	appcollab "github.com/bushixiucai/urmail/internal/collab"
	"github.com/bushixiucai/urmail/internal/domain/collab"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
	"github.com/bushixiucai/urmail/internal/store"
)

// 本文件：HTTP / CLI 面向的查询与动作（成员链路视图、PATCH、issues、管理员链路与策略）。
// 所有 SQL 都带显式 tenant_id / mailbox_id 谓词（平台池绕过 RLS，谓词即边界）。

// ErrConsentRequired 表示开启回写缺少同意（SYNC_NOT_CONSENTED）。
var ErrConsentRequired = errors.New("consent is required to enable writable sync")

// ErrInvalidArgument 表示参数非法。
var ErrInvalidArgument = errors.New("invalid argument")

// SyncCounts 是链路的待处理计数。
type SyncCounts struct {
	Pending   int `json:"pending"`
	Failed    int `json:"failed"`
	Held      int `json:"held"`
	Conflicts int `json:"conflicts"`
}

// SyncSchedulingView 是能力里与调度有关的部分。
type SyncSchedulingView struct {
	Upstream   string `json:"upstream"`
	Locked     bool   `json:"locked"`
	Unverified bool   `json:"unverified"`
}

// SyncCapabilitiesView 是 sync 块里的能力视图。
type SyncCapabilitiesView struct {
	CanWrite   bool               `json:"can_write"`
	Scheduling SyncSchedulingView `json:"scheduling"`
}

// SyncView 是 GET /workspace/dav-sources 每个来源追加的 sync 块（C.0.4·A）。
type SyncView struct {
	Direction             string               `json:"direction"`
	ConflictPolicy        string               `json:"conflict_policy"`
	DeletePolicy          string               `json:"delete_policy"`
	State                 string               `json:"state"`
	StateReason           string               `json:"state_reason"`
	Topology              string               `json:"topology"`
	LastPullAt            *time.Time           `json:"last_pull_at,omitempty"`
	LastPushAt            *time.Time           `json:"last_push_at,omitempty"`
	Counts                SyncCounts           `json:"counts"`
	Capabilities          SyncCapabilitiesView `json:"capabilities"`
	WritableBlockedReason string               `json:"writable_blocked_reason"`
}

// blockedReasonOf 把授权层原因码折算成 API 的 writable_blocked_reason。
func blockedReasonOf(reason string) string {
	switch reason {
	case ReasonInstanceDisabled:
		return "INSTANCE"
	case ReasonPolicyDisabled:
		return "TENANT"
	case ReasonWriteScopeRevoked, ReasonGrantRevoked:
		return "SCOPE"
	case ReasonConsentMissing:
		return "CONSENT"
	case ReasonHostNotAllowed:
		return "HOST_NOT_ALLOWED"
	case ReasonContactsDisabled:
		return "CONTACTS_DISABLED"
	case ReasonSourceReadOnly:
		return "SOURCE_READ_ONLY"
	}
	return ""
}

// SyncViews 返回一批来源的 sync 块。未知 id 不出现在结果里。
func (e *Engine) SyncViews(ctx context.Context, owner synctypes.Owner, ids []int64) (map[int64]SyncView, error) {
	out := make(map[int64]SyncView, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	pol, err := e.policy.Get(ctx, owner.TenantID)
	if err != nil {
		return nil, err
	}
	rows, err := e.pool.Query(ctx, `SELECT `+linkCols+` FROM workspace.dav_sources
		WHERE tenant_id=$1 AND mailbox_id=$2 AND revoked_at IS NULL AND id = ANY($3)`, owner.TenantID, owner.MailboxID, ids)
	if err != nil {
		return nil, err
	}
	var links []*Link
	for rows.Next() {
		l, err := scanLink(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		links = append(links, l)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	counts, err := e.syncCounts(ctx, owner, ids)
	if err != nil {
		return nil, err
	}
	topo, err := e.topologies(ctx, owner, ids)
	if err != nil {
		return nil, err
	}
	for _, l := range links {
		v := SyncView{Direction: l.Direction, ConflictPolicy: l.ConflictPolicy, DeletePolicy: l.DeletePolicy, State: l.State, StateReason: l.StateReason,
			Topology: topo[l.ID], LastPullAt: l.LastPullAt, LastPushAt: l.LastPushAt, Counts: counts[l.ID]}
		v.Capabilities.CanWrite = l.Capabilities.CanWrite
		v.Capabilities.Scheduling.Upstream = l.Capabilities.Scheduling.Upstream
		v.Capabilities.Scheduling.Locked = l.SchedLock != ""
		v.Capabilities.Scheduling.Unverified = l.Capabilities.Scheduling.Upstream != "" && l.Capabilities.Scheduling.Upstream != "none" && !l.Capabilities.Scheduling.ScheduleStatusInContent
		// 阻塞原因：以「假设已同意、方向为 both」的探针复核四层授权。
		probe := *l
		now := e.now()
		probe.Direction, probe.WritableConsent, probe.WritableEnabledAt = "both", "probe", &now
		if dec, aerr := e.auth.Authorize(ctx, &probe, pol, e.switches()); aerr == nil && !dec.OK {
			v.WritableBlockedReason = blockedReasonOf(dec.Reason)
		} else if aerr == nil && l.Capabilities.DescribedAt > 0 && !l.Capabilities.CanWrite {
			v.WritableBlockedReason = blockedReasonOf(ReasonSourceReadOnly)
		}
		out[l.ID] = v
	}
	return out, nil
}

func (e *Engine) topologies(ctx context.Context, owner synctypes.Owner, ids []int64) (map[int64]string, error) {
	out := map[int64]string{}
	rows, err := e.pool.Query(ctx, `SELECT id, coalesce(topology,'dedicated') FROM workspace.dav_sources WHERE tenant_id=$1 AND mailbox_id=$2 AND id = ANY($3)`,
		owner.TenantID, owner.MailboxID, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var t string
		if err := rows.Scan(&id, &t); err != nil {
			return nil, err
		}
		out[id] = t
	}
	return out, rows.Err()
}

func (e *Engine) syncCounts(ctx context.Context, owner synctypes.Owner, ids []int64) (map[int64]SyncCounts, error) {
	out := map[int64]SyncCounts{}
	rows, err := e.pool.Query(ctx, `SELECT source_id,
			count(*) FILTER (WHERE status IN ('pending','retry','inflight')),
			count(*) FILTER (WHERE status='dead'),
			count(*) FILTER (WHERE status='held')
		FROM workspace.sync_outbox WHERE tenant_id=$1 AND mailbox_id=$2 AND source_id = ANY($3) GROUP BY 1`, owner.TenantID, owner.MailboxID, ids)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		var c SyncCounts
		if err := rows.Scan(&id, &c.Pending, &c.Failed, &c.Held); err != nil {
			rows.Close()
			return nil, err
		}
		out[id] = c
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// 外发通知失败 / 不确定的账本行也算「失败」问题（与问题列表一致）。
	rows, err = e.pool.Query(ctx, `SELECT source_id, count(*) FROM workspace.sync_notify_ledger
		WHERE tenant_id=$1 AND mailbox_id=$2 AND source_id = ANY($3) AND status IN ('failed','uncertain')
		  AND planned_at > now() - interval '`+ledgerIssueWindow+`' GROUP BY 1`, owner.TenantID, owner.MailboxID, ids)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			rows.Close()
			return nil, err
		}
		c := out[id]
		c.Failed += n
		out[id] = c
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// 被隔离的远端条目同样算「失败」问题。
	rows, err = e.pool.Query(ctx, `SELECT source_id, count(*) FROM workspace.dav_source_items
		WHERE tenant_id=$1 AND mailbox_id=$2 AND source_id = ANY($3) AND resource_id < 0 AND item_state='readonly_item'
		  AND base_model_digest <> '`+dismissedMark+`' GROUP BY 1`, owner.TenantID, owner.MailboxID, ids)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			rows.Close()
			return nil, err
		}
		c := out[id]
		c.Failed += n
		out[id] = c
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = e.pool.Query(ctx, `SELECT source_id, count(*) FROM workspace.sync_conflicts
		WHERE tenant_id=$1 AND mailbox_id=$2 AND source_id = ANY($3) AND resolved_at IS NULL AND expires_at > now() GROUP BY 1`, owner.TenantID, owner.MailboxID, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		c := out[id]
		c.Conflicts = n
		out[id] = c
	}
	return out, rows.Err()
}

// PatchSyncParams 是 PATCH /workspace/dav-sources/{id}/sync 的参数（nil = 不改）。
type PatchSyncParams struct {
	Direction      *string
	ConflictPolicy *string
	DeletePolicy   *string
	Consent        string // "<version>:<sha256>"，开启回写必填
}

func validEnum(v string, allowed ...string) bool {
	for _, a := range allowed {
		if v == a {
			return true
		}
	}
	return false
}

// PatchSync 修改链路的同步配置：开启 / 关闭回写、方向、冲突策略、删除策略。
func (e *Engine) PatchSync(ctx context.Context, owner synctypes.Owner, id int64, p PatchSyncParams) error {
	cur, err := e.getLink(ctx, owner, id)
	if err != nil {
		return err
	}
	// SY-05: 2.7.0 API only allows "pull" and "both"; "push" is reserved.
	if p.Direction != nil && !validEnum(*p.Direction, "pull", "both") ||
		p.ConflictPolicy != nil && !validEnum(*p.ConflictPolicy, "lww", "remote_wins", "local_wins") ||
		p.DeletePolicy != nil && !validEnum(*p.DeletePolicy, "propagate", "local_only") {
		return ErrInvalidArgument
	}
	if t, terr := e.topologies(ctx, owner, []int64{id}); terr != nil {
		return terr
	} else if t[id] != "dedicated" {
		return ErrTopologyUnsupported
	}
	conflict, del := cur.ConflictPolicy, cur.DeletePolicy
	if p.ConflictPolicy != nil {
		conflict = *p.ConflictPolicy
	}
	if p.DeletePolicy != nil {
		del = *p.DeletePolicy
	}
	switch {
	case p.Direction != nil && *p.Direction == "pull":
		if cur.Writable() {
			return e.DisableWritable(ctx, owner, id)
		}
	case p.Direction != nil && !cur.Writable():
		if strings.TrimSpace(p.Consent) == "" {
			return ErrConsentRequired
		}
		return e.EnableWritable(ctx, owner, id, EnableParams{Direction: *p.Direction, ConflictPolicy: conflict, DeletePolicy: del, Consent: p.Consent})
	}
	dir := cur.Direction
	if p.Direction != nil {
		dir = *p.Direction
	}
	if dir == cur.Direction && conflict == cur.ConflictPolicy && del == cur.DeletePolicy {
		return nil
	}
	if !cur.Writable() && (conflict != cur.ConflictPolicy || del != cur.DeletePolicy) {
		// 只读镜像上配置策略：仅保存，不改变同步行为。
		_, err := e.pool.Exec(ctx, `UPDATE workspace.dav_sources SET conflict_policy=$4, delete_policy=$5 WHERE id=$1 AND tenant_id=$2 AND mailbox_id=$3 AND revoked_at IS NULL`,
			id, owner.TenantID, owner.MailboxID, conflict, del)
		return err
	}
	_, err = e.external(ctx, owner, id, func(tx pgx.Tx, _ *Link) error {
		_, err := tx.Exec(ctx, `UPDATE workspace.dav_sources SET direction=$2, conflict_policy=$3, delete_policy=$4 WHERE id=$1`, id, dir, conflict, del)
		return err
	})
	return err
}

// ErrTopologyUnsupported 表示链路拓扑不受支持（SYNC_TOPOLOGY_UNSUPPORTED）。
var ErrTopologyUnsupported = errors.New("link topology is not supported")

// ---- issues ----

// Issue 是「需要处理的同步问题」：失败 / 被保留 / 冲突。
type Issue struct {
	ID         string     `json:"id"`
	Kind       string     `json:"kind"`
	SourceID   int64      `json:"source_id"`
	LocalID    *int64     `json:"local_id,omitempty"`
	Title      string     `json:"title,omitempty"`
	Reason     string     `json:"reason"`
	DetectedAt time.Time  `json:"detected_at"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	// 以下字段只对相应来源的问题出现（A2）：冲突带 Loser / Snapshot；外发通知失败带 LedgerID / NotifyMode。
	Loser      string         `json:"loser,omitempty"`       // local | remote：败方（冲突）
	Snapshot   map[string]any `json:"snapshot,omitempty"`    // 败方版本的字段白名单视图（只含当前成员自己邮箱的条目）
	LedgerID   *int64         `json:"ledger_id,omitempty"`   // 外发账本行（通知失败 / 不确定）
	NotifyMode string         `json:"notify_mode,omitempty"` // server | client | none：该通知的发送方模式
}

// snapshotFields 是败方版本对外展示的字段白名单：JSON 键（前端使用）→ 规范化模型里的 Go 字段名。
// 不含描述、参会人、组织者、电话 / 邮箱 / 备注等；值一律按短文本截断。
var snapshotFields = []struct{ out, model string }{
	{"summary", "Summary"}, {"starts_at", "StartsAt"}, {"ends_at", "EndsAt"}, {"location", "Location"}, {"display_name", "DisplayName"},
}

const snapshotValueMax = 500

// snapshotView 从 loser_snapshot（规范化模型 JSON；collab 模型无 json 标签，键为 Go 字段名）里抽取白名单字段；
// 只保留非空字符串值（零值时间也丢弃），其余一律不外泄。
func snapshotView(raw []byte) map[string]any {
	if len(raw) == 0 {
		return nil
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	out := map[string]any{}
	for _, f := range snapshotFields {
		v, ok := m[f.model]
		if !ok {
			v, ok = m[f.out]
		}
		str, isStr := v.(string)
		if !ok || !isStr || str == "" || strings.HasPrefix(str, "0001-01-01") {
			continue
		}
		if r := []rune(str); len(r) > snapshotValueMax {
			str = string(r[:snapshotValueMax])
		}
		out[f.out] = str
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ledgerIssueWindow 是外发通知失败 / 不确定账本行留在「需处理」列表里的时长。
const ledgerIssueWindow = "30 days"

func issueTitleSQL(a string) string {
	return strings.ReplaceAll(`coalesce(CASE WHEN @.kind='calendar'
	THEN (SELECT ev.summary FROM public.mailbox_events ev WHERE ev.id=@.local_id AND ev.tenant_id=@.tenant_id AND ev.mailbox_id=@.mailbox_id)
	ELSE (SELECT ct.display_name FROM public.mailbox_contacts ct WHERE ct.id=@.local_id AND ct.tenant_id=@.tenant_id AND ct.mailbox_id=@.mailbox_id) END, '')`, "@", a)
}

// Issues 列出成员的同步问题。kind ∈ failed|conflict|held（空 = 全部）；cursor 为偏移量字符串。
func (e *Engine) Issues(ctx context.Context, owner synctypes.Owner, kind string, sourceID int64, cursor string, limit int) ([]Issue, string, error) {
	if kind != "" && !validEnum(kind, "failed", "conflict", "held") {
		return nil, "", ErrInvalidArgument
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	offset := 0
	if cursor != "" {
		n, err := strconv.Atoi(cursor)
		if err != nil || n < 0 {
			return nil, "", ErrInvalidArgument
		}
		offset = n
	}
	q := `SELECT id,kind,source_id,local_id,title,reason,detected_at,expires_at,loser,loser_snapshot,ledger_id,notify_mode FROM (
		SELECT 'o'||o.id AS id, CASE WHEN o.status='held' THEN 'held' ELSE 'failed' END AS kind, o.source_id, o.local_id, ` + issueTitleSQL("o") + ` AS title,
			CASE WHEN o.status='held' THEN coalesce(nullif(o.hold_reason,''),'HELD') ELSE coalesce(nullif(o.last_error_code,''),'PUSH_FAILED') END AS reason,
			o.last_enqueued_at AS detected_at, NULL::timestamptz AS expires_at, o.tenant_id, o.mailbox_id,
			''::text AS loser, NULL::jsonb AS loser_snapshot, NULL::bigint AS ledger_id, ''::text AS notify_mode
		FROM workspace.sync_outbox o WHERE o.status IN ('held','dead')
		UNION ALL
		SELECT 'c'||c.id, 'conflict', c.source_id, c.local_id, ` + issueTitleSQL("c") + `, c.reason, c.detected_at, c.expires_at, c.tenant_id, c.mailbox_id,
			c.loser, c.loser_snapshot, NULL::bigint, ''::text
		FROM workspace.sync_conflicts c WHERE c.resolved_at IS NULL AND c.expires_at > now()
		UNION ALL
		-- 外发通知失败 / 不确定（账本行，每位收件人一行；只有哈希，不含地址）：client 模式可「重新发送」。
		SELECT 'l'||l.id, 'failed', l.source_id, l.local_id,
			coalesce((SELECT ev.summary FROM public.mailbox_events ev WHERE ev.id=l.local_id AND ev.tenant_id=l.tenant_id AND ev.mailbox_id=l.mailbox_id), ''),
			CASE WHEN l.status='uncertain' THEN 'NOTIFY_UNCERTAIN' ELSE 'NOTIFY_FAILED' END,
			coalesce(l.resolved_at, l.planned_at), NULL::timestamptz, l.tenant_id, l.mailbox_id,
			''::text, NULL::jsonb, l.id, l.sender_mode
		FROM workspace.sync_notify_ledger l WHERE l.status IN ('failed','uncertain') AND l.planned_at > now() - interval '` + ledgerIssueWindow + `'
		UNION ALL
		-- 被隔离的远端条目（无法解析 / 超限 / 单条写失败）：没有本地行，原因码 = lock_reason（UNPARSEABLE / TOO_LARGE / APPLY_FAILED）。
		SELECT 'q'||i.id, 'failed', i.source_id, NULL::bigint, ''::text, i.lock_reason, coalesce(i.last_synced_at, now()), NULL::timestamptz,
			i.tenant_id, i.mailbox_id, ''::text, NULL::jsonb, NULL::bigint, ''::text
		FROM workspace.dav_source_items i WHERE i.resource_id < 0 AND i.item_state = 'readonly_item' AND i.base_model_digest <> '` + dismissedMark + `'
		  AND EXISTS (SELECT 1 FROM workspace.dav_sources s WHERE s.id = i.source_id AND s.revoked_at IS NULL)
	) x WHERE tenant_id=$1 AND mailbox_id=$2 AND ($3='' OR kind=$3) AND ($4=0 OR source_id=$4)
	ORDER BY detected_at DESC, id LIMIT $5 OFFSET $6`
	rows, err := e.pool.Query(ctx, q, owner.TenantID, owner.MailboxID, kind, sourceID, limit+1, offset)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	var out []Issue
	for rows.Next() {
		var is Issue
		var snap []byte
		if err := rows.Scan(&is.ID, &is.Kind, &is.SourceID, &is.LocalID, &is.Title, &is.Reason, &is.DetectedAt, &is.ExpiresAt, &is.Loser, &snap, &is.LedgerID, &is.NotifyMode); err != nil {
			return nil, "", err
		}
		if is.Kind == "conflict" {
			is.Snapshot = snapshotView(snap)
		}
		out = append(out, is)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	next := ""
	if len(out) > limit {
		out = out[:limit]
		next = strconv.Itoa(offset + limit)
	}
	return out, next, nil
}

// IssueAction 对一个问题执行动作：retry | discard | restore | confirm | dismiss。
func (e *Engine) IssueAction(ctx context.Context, owner synctypes.Owner, issueID, action string) error {
	if !validEnum(action, "retry", "discard", "restore", "confirm", "dismiss") || len(issueID) < 2 {
		return ErrInvalidArgument
	}
	n, err := strconv.ParseInt(issueID[1:], 10, 64)
	if err != nil || n <= 0 {
		return ErrNotFound
	}
	switch issueID[0] {
	case 'o':
		return e.outboxIssueAction(ctx, owner, n, action)
	case 'c':
		return e.conflictIssueAction(ctx, owner, n, action)
	case 'l':
		return e.ledgerIssueAction(ctx, owner, n, action)
	case 'q':
		return e.quarantineIssueAction(ctx, owner, n, action)
	}
	return ErrNotFound
}

// ledgerIssueAction 处理外发通知问题：只支持 discard / dismiss（成员确认已知晓，账本行转 unknown 并停止出现在列表里）。
// 重新发送不在此处：它必须先经 sync-preview(op=resend) 取得确认令牌，再走 /workspace/sync/notifications/{id}/resend。
func (e *Engine) ledgerIssueAction(ctx context.Context, owner synctypes.Owner, id int64, action string) error {
	if action != "discard" && action != "dismiss" {
		return ErrInvalidState
	}
	tag, err := e.pool.Exec(ctx, `UPDATE workspace.sync_notify_ledger SET status='unknown', resolved_at=now()
		WHERE id=$1 AND tenant_id=$2 AND mailbox_id=$3 AND status IN ('failed','uncertain')`, id, owner.TenantID, owner.MailboxID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// MassDeleteReauthThreshold 是批量删除确认要求重新输入账号密码的项数下限（设计 §9.2：确认 >200 项时）。
const MassDeleteReauthThreshold = 200

// ConfirmNeedsReauth 报告确认某个问题是否必须重新验证密码：被熔断保留的批量删除（MASS_DELETE / RESTORE）
// 一次确认会放行同一链路的全部保留项，超过 MassDeleteReauthThreshold 项时必须重新输入密码。
// 非批量删除保留项、不存在的问题返回 false（动作本身会返回对应的错误）。
func (e *Engine) ConfirmNeedsReauth(ctx context.Context, owner synctypes.Owner, issueID string) (bool, error) {
	if len(issueID) < 2 || issueID[0] != 'o' {
		return false, nil
	}
	n, err := strconv.ParseInt(issueID[1:], 10, 64)
	if err != nil || n <= 0 {
		return false, nil
	}
	var count int
	err = e.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM workspace.sync_outbox x
			WHERE x.source_id=o.source_id AND x.tenant_id=o.tenant_id AND x.mailbox_id=o.mailbox_id AND x.status='held' AND x.hold_reason IN ($4,$5))
		FROM workspace.sync_outbox o WHERE o.id=$1 AND o.tenant_id=$2 AND o.mailbox_id=$3 AND o.status='held' AND o.hold_reason IN ($4,$5)`,
		n, owner.TenantID, owner.MailboxID, holdMassDelete, holdRestore).Scan(&count)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return count > MassDeleteReauthThreshold, nil
}

func (e *Engine) outboxIssueAction(ctx context.Context, owner synctypes.Owner, id int64, action string) error {
	var linkID, localID int64
	var status, op, hold, kind string
	err := e.pool.QueryRow(ctx, `SELECT source_id,local_id,status,op_hint,hold_reason,kind FROM workspace.sync_outbox WHERE id=$1 AND tenant_id=$2 AND mailbox_id=$3`,
		id, owner.TenantID, owner.MailboxID).Scan(&linkID, &localID, &status, &op, &hold, &kind)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if status != OutboxDead && status != OutboxHeld {
		return ErrInvalidState
	}
	switch action {
	case "retry":
		if status != OutboxDead {
			return ErrInvalidState
		}
		return e.pgxTx(ctx, owner, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `UPDATE workspace.sync_outbox SET status='pending', attempts=0, next_attempt_at=now(), not_before=now(), last_error_code='',
				inflight_intent=NULL, idempotency_key=gen_random_uuid() WHERE id=$1 AND status='dead'`, id); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `UPDATE workspace.dav_source_items SET item_state=CASE WHEN op_pending_delete THEN 'pending_delete'
				WHEN remote_etag='' AND base_model_digest='' THEN 'pending_create' ELSE 'pending_update' END, last_error_code=''
				FROM (SELECT $3::text='delete' AS op_pending_delete) q
				WHERE source_id=$1 AND resource_id=$2 AND item_state IN ('blocked','readonly_item','held_sched','held_delete')`, linkID, localID, op)
			return err
		})
	case "confirm":
		if status == OutboxHeld && (hold == holdMassDelete || hold == holdRestore) {
			return e.ConfirmMassDelete(ctx, owner, linkID)
		}
		return ErrInvalidState
	case "discard", "dismiss":
		if op == "delete" && status == OutboxHeld {
			return e.Undo(ctx, owner, id) // 取消被保留的删除 = 恢复本地条目
		}
		return e.pgxTx(ctx, owner, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `DELETE FROM workspace.sync_outbox WHERE id=$1`, id); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `UPDATE workspace.dav_source_items SET item_state='synced', last_error_code=''
				WHERE source_id=$1 AND resource_id=$2 AND item_state IN ('blocked','readonly_item','held_sched','held_delete','pending_update','pending_delete')`, linkID, localID)
			return err
		})
	}
	return ErrInvalidState
}

func (e *Engine) conflictIssueAction(ctx context.Context, owner synctypes.Owner, id int64, action string) error {
	switch action {
	case "discard", "dismiss":
		tag, err := e.pool.Exec(ctx, `UPDATE workspace.sync_conflicts SET resolved_at=now(), resolution='dismissed'
			WHERE id=$1 AND tenant_id=$2 AND mailbox_id=$3 AND resolved_at IS NULL`, id, owner.TenantID, owner.MailboxID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	case "restore":
		return e.restoreConflict(ctx, owner, id)
	}
	return ErrInvalidState
}

// restoreConflict 把败方快照作为一次新的本地编辑写回（本地行存在 → 更新；已不存在 → 在链路集合里新建）。
// 恢复走成员写路径（触发捕获 / 调度守卫），因此会在下一轮胜出并推送。
func (e *Engine) restoreConflict(ctx context.Context, owner synctypes.Owner, id int64) error {
	return e.pgxTx(ctx, owner, func(tx pgx.Tx) error {
		var kind, snap string
		var localID *int64
		var sourceID int64
		err := tx.QueryRow(ctx, `SELECT kind, local_id, source_id, loser_snapshot::text FROM workspace.sync_conflicts
			WHERE id=$1 AND tenant_id=$2 AND mailbox_id=$3 AND resolved_at IS NULL AND expires_at > now() FOR UPDATE`, id, owner.TenantID, owner.MailboxID).
			Scan(&kind, &localID, &sourceID, &snap)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		svc := appcollab.Service{Q: store.New(tx)}
		p := appcollab.Principal{TenantID: owner.TenantID, MailboxID: owner.MailboxID}
		var live *localItem
		if localID != nil {
			if cur, lerr := loadLocal(ctx, tx, synctypes.Kind(kind), owner.TenantID, owner.MailboxID, *localID, true); lerr == nil && !cur.Deleted {
				live = cur
			}
		}
		var collectionID int64
		if live == nil {
			if err := tx.QueryRow(ctx, `SELECT collection_id FROM workspace.dav_sources WHERE id=$1 AND tenant_id=$2 AND mailbox_id=$3 AND revoked_at IS NULL`,
				sourceID, owner.TenantID, owner.MailboxID).Scan(&collectionID); err != nil {
				return ErrNotFound
			}
		}
		if synctypes.Kind(kind) == synctypes.KindCalendar {
			var ev collab.Event
			if json.Unmarshal([]byte(snap), &ev) != nil || ev.Summary == "" && ev.StartsAt.IsZero() {
				return ErrInvalidState
			}
			if live != nil {
				ev.UID = live.Event.UID
				_, err = svc.UpdateEvent(ctx, p, live.ID, live.Version, ev)
			} else {
				ev.UID = "restored-" + newUUID() + "@urmail"
				_, err = svc.CreateEvent(ctx, p, collectionID, ev.UID, ev)
			}
		} else {
			var c collab.Contact
			if json.Unmarshal([]byte(snap), &c) != nil || c.DisplayName == "" && len(c.Emails) == 0 {
				return ErrInvalidState
			}
			if live != nil {
				_, err = svc.UpdateContact(ctx, p, live.ID, live.Version, c)
			} else {
				_, err = svc.CreateContact(ctx, p, collectionID, c)
			}
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE workspace.sync_conflicts SET resolved_at=now(), resolution='restored' WHERE id=$1`, id)
		return err
	})
}

// pgxTx 在成员邮箱事务里执行 fn。
func (e *Engine) pgxTx(ctx context.Context, owner synctypes.Owner, fn func(tx pgx.Tx) error) error {
	tx, err := e.pool.MailboxTx(ctx, owner.TenantID, owner.MailboxID)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ---- 管理员：链路与策略 ----

// AdminLink 是控制台里的链路视图（脱敏：不含端点 / 凭据 / 条目内容）。
type AdminLink struct {
	ID          int64      `json:"id"`
	MailboxID   int64      `json:"mailbox_id"`
	Kind        string     `json:"kind"`
	Adapter     string     `json:"adapter"`
	PluginID    string     `json:"plugin_id,omitempty"`
	Direction   string     `json:"direction"`
	State       string     `json:"state"`
	StateReason string     `json:"state_reason"`
	LastPullAt  *time.Time `json:"last_pull_at,omitempty"`
	LastPushAt  *time.Time `json:"last_push_at,omitempty"`
	Counts      SyncCounts `json:"counts"`
	// SchedLock 是链路的调度锁（'' | NOTIFY_BREAKER | DOUBLE_SEND_SUSPECTED | ADMIN）；非空时控制台显示「解锁调度」。
	SchedLock string `json:"sched_lock"`
}

// AdminLinks 列出租户内所有可写链路（direction<>'pull'）。
func (e *Engine) AdminLinks(ctx context.Context, tenantID int64) ([]AdminLink, error) {
	rows, err := e.pool.Query(ctx, `SELECT `+linkCols+` FROM workspace.dav_sources WHERE tenant_id=$1 AND revoked_at IS NULL AND direction <> 'pull' ORDER BY id LIMIT 500`, tenantID)
	if err != nil {
		return nil, err
	}
	var links []*Link
	for rows.Next() {
		l, err := scanLink(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		links = append(links, l)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]AdminLink, 0, len(links))
	for _, l := range links {
		a := AdminLink{ID: l.ID, MailboxID: l.MailboxID, Kind: string(l.Kind), Adapter: l.AdapterLabel(), Direction: l.Direction, State: l.State,
			StateReason: l.StateReason, LastPullAt: l.LastPullAt, LastPushAt: l.LastPushAt, SchedLock: l.SchedLock}
		if l.IsProvider() {
			a.PluginID = strings.TrimPrefix(l.breakerKey(), "plugin:")
		}
		c, err := e.syncCounts(ctx, synctypes.Owner{TenantID: l.TenantID, MailboxID: l.MailboxID}, []int64{l.ID})
		if err != nil {
			return nil, err
		}
		a.Counts = c[l.ID]
		out = append(out, a)
	}
	return out, nil
}

// AdminSuspend 由管理员挂起链路：保存未同步编辑到冲突区、清出站队列、停止运行（原因 ADMIN_PAUSE，不会自动续跑）。
func (e *Engine) AdminSuspend(ctx context.Context, tenantID, id int64) error {
	var mailboxID int64
	if err := e.pool.QueryRow(ctx, `SELECT mailbox_id FROM workspace.dav_sources WHERE id=$1 AND tenant_id=$2 AND revoked_at IS NULL`, id, tenantID).Scan(&mailboxID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	owner := synctypes.Owner{TenantID: tenantID, MailboxID: mailboxID}
	if _, err := e.external(ctx, owner, id, func(pgx.Tx, *Link) error { return nil }); err != nil {
		return err
	}
	l, err := e.getLink(ctx, owner, id)
	if err != nil {
		return err
	}
	if l.State == StateSuspended {
		return nil
	}
	return e.suspend(ctx, l, ReasonAdminPause)
}

// AdminPausePlugin 暂停某插件在租户内的全部可写链路（插件级紧急刹车）。返回暂停的链路数。
func (e *Engine) AdminPausePlugin(ctx context.Context, tenantID int64, pluginID string) (int, error) {
	if strings.TrimSpace(pluginID) == "" || strings.ContainsAny(pluginID, "/%_") {
		return 0, ErrInvalidArgument
	}
	rows, err := e.pool.Query(ctx, `SELECT id, mailbox_id FROM workspace.dav_sources
		WHERE tenant_id=$1 AND revoked_at IS NULL AND direction <> 'pull' AND endpoint LIKE $2 AND sync_state NOT IN ('paused','suspended')`, tenantID, "provider://"+pluginID+"/%")
	if err != nil {
		return 0, err
	}
	type target struct{ id, mailbox int64 }
	var ts []target
	for rows.Next() {
		var t target
		if err := rows.Scan(&t.id, &t.mailbox); err != nil {
			rows.Close()
			return 0, err
		}
		ts = append(ts, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	n := 0
	for _, t := range ts {
		if err := e.Pause(ctx, synctypes.Owner{TenantID: tenantID, MailboxID: t.mailbox}, t.id, true); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// policyColumns 是管理员可写的策略列（白名单；类型决定校验）。
var policyColumns = map[string]string{
	"writable_enabled": "bool", "direct_dav_writable": "text", "direct_dav_hosts": "texts",
	"max_items_per_link": "int", "max_pending_per_link": "int", "mass_delete_percent": "int", "mass_delete_floor": "int", "daily_delete_cap": "int",
	"delete_grace_seconds": "int", "poll_interval_seconds": "int", "scheduling_edit_enabled": "bool",
	"notify_grace_seconds": "int", "notify_daily_recipients_mailbox": "int", "notify_daily_recipients_tenant": "int",
	"notify_cold_recipients_daily": "int", "notify_burst_recipients_10m": "int", "notify_breaker_recipients_1h": "int", "notify_batch_max_events": "int",
}

// ErrPolicyBounds 表示策略值超出硬上限（DB CHECK）。
var ErrPolicyBounds = errors.New("policy value out of bounds")

// SavePolicy 局部更新租户策略（字段为 snake_case 列名；未知字段 → ErrInvalidArgument；越界 → ErrPolicyBounds）。
func (e *Engine) SavePolicy(ctx context.Context, tenantID, userID int64, patch map[string]any) error {
	cols := []string{"tenant_id"}
	args := []any{tenantID}
	sets := []string{}
	for k, v := range patch {
		typ, ok := policyColumns[k]
		if !ok {
			return ErrInvalidArgument
		}
		var val any
		switch typ {
		case "bool":
			b, ok := v.(bool)
			if !ok {
				return ErrInvalidArgument
			}
			val = b
		case "int":
			f, ok := v.(float64)
			if !ok || f != float64(int(f)) {
				return ErrInvalidArgument
			}
			val = int(f)
		case "text":
			s, ok := v.(string)
			if !ok || (k == "direct_dav_writable" && !validEnum(s, "off", "allowlist")) {
				return ErrInvalidArgument
			}
			val = s
		case "texts":
			arr, ok := v.([]any)
			if !ok || len(arr) > 200 {
				return ErrInvalidArgument
			}
			hosts := make([]string, 0, len(arr))
			for _, x := range arr {
				s, ok := x.(string)
				s = strings.ToLower(strings.TrimSpace(s))
				if !ok || s == "" || len(s) > 255 || strings.ContainsAny(s, "/ \t\r\n") {
					return ErrInvalidArgument
				}
				hosts = append(hosts, s)
			}
			val = hosts
		}
		cols = append(cols, k)
		args = append(args, val)
		sets = append(sets, fmt.Sprintf("%s=EXCLUDED.%s", k, k))
	}
	if len(sets) == 0 {
		return nil
	}
	ph := make([]string, len(cols), len(cols)+1)
	for i := range cols {
		ph[i] = "$" + strconv.Itoa(i+1)
	}
	var by any
	if userID > 0 {
		by = userID
	}
	args = append(args, by)
	cols = append(cols, "updated_by")
	ph = append(ph, "$"+strconv.Itoa(len(args)))
	sets = append(sets, "updated_by=EXCLUDED.updated_by", "updated_at=now()")
	q := fmt.Sprintf(`INSERT INTO workspace.sync_policy(%s) VALUES (%s) ON CONFLICT (tenant_id) DO UPDATE SET %s`,
		strings.Join(cols, ","), strings.Join(ph, ","), strings.Join(sets, ","))
	if _, err := e.pool.Exec(ctx, q, args...); err != nil {
		if strings.Contains(err.Error(), "SQLSTATE 23514") {
			return ErrPolicyBounds
		}
		return err
	}
	e.audit.Record(ctx, AuditEvent{TenantID: tenantID, Action: "sync.policy.updated", TargetType: "sync_policy", TargetID: itoa(tenantID),
		Detail: map[string]any{"fields": sortedKeys(patch), "updated_by": userID}})
	return nil
}

// Policy 返回租户策略。
func (e *Engine) Policy(ctx context.Context, tenantID int64) (synctypes.Policy, error) {
	return e.policy.Get(ctx, tenantID)
}

func sortedKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
