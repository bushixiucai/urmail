package engine

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/platform/breaker"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

// 本文件：控制台「熔断 / 死信」只读诊断与死信重放（M5 §9.6 / C.0.4·E）。
//
// 脱敏边界（与 AdminLinks 一致）：
//   - 不含日程 / 联系人内容、本地条目 id、通知收件人（明文或哈希）、端点路径与任何凭据；
//   - 熔断维度只给「插件 ID」或「上游主机名」（主机名由租户的直连 DAV 白名单限定，管理员本就知晓）；
//   - 全部查询带租户谓词，且熔断器只展示本租户可写链路所对应的键（进程内熔断器按插件 / 主机全局共享）。

// DiagnosticsMaxDeadLetters 是单页死信条数上限。
const DiagnosticsMaxDeadLetters = 100

// BreakerView 是某个上游（插件 / 主机）熔断器的当前状态（进程内；多实例部署时只反映本实例所见）。
type BreakerView struct {
	Kind  string `json:"kind"`  // plugin | host
	Key   string `json:"key"`   // 插件 ID 或主机名
	State string `json:"state"` // closed | open | half_open
	Links int    `json:"links"` // 本租户经由该上游的可写链路数
}

// TrippedLink 是处于「熔断 / 保留 / 锁定 / 退避」任一状态的链路摘要（无端点、无内容）。
type TrippedLink struct {
	ID           int64      `json:"id"`
	MailboxID    int64      `json:"mailbox_id"`
	Kind         string     `json:"kind"`
	State        string     `json:"state"`
	StateReason  string     `json:"state_reason,omitempty"`
	FailureCount int        `json:"failure_count"`
	BackoffUntil *time.Time `json:"backoff_until,omitempty"`
	HoldDeletes  bool       `json:"hold_deletes"`
	SchedLock    string     `json:"sched_lock"`
	PluginID     string     `json:"plugin_id,omitempty"`
}

// DeadLetter 是一条死信（出站 dead）的摘要：只有标识 / 操作 / 次数 / 错误码 / 时间，不含条目内容或收件人。
type DeadLetter struct {
	ID              int64     `json:"id"`
	LinkID          int64     `json:"link_id"`
	MailboxID       int64     `json:"mailbox_id"`
	Kind            string    `json:"kind"`
	Op              string    `json:"op"`
	Attempts        int       `json:"attempts"`
	ErrorCode       string    `json:"error_code"`
	FirstEnqueuedAt time.Time `json:"first_enqueued_at"`
	LastEnqueuedAt  time.Time `json:"last_enqueued_at"`
	// Replayable 为 false 表示该条涉及调度通知（已消费确认令牌）：只能由成员重新编辑后重发，不能由管理员重放。
	Replayable bool `json:"replayable"`
}

// Diagnostics 是 GET /console/workspace-sync/diagnostics 的响应。
type Diagnostics struct {
	Breakers        []BreakerView `json:"breakers"`
	TrippedLinks    []TrippedLink `json:"tripped_links"`
	DeadLetters     []DeadLetter  `json:"dead_letters"`
	DeadLetterTotal int           `json:"dead_letter_total"`
	// NextCursor 非 0 时表示还有更多死信（下一页以 cursor=NextCursor 请求）。
	NextCursor int64 `json:"next_cursor,omitempty"`
}

// peek 返回键对应熔断器的状态而不创建条目；未见过的键视为闭合。
func (s *BreakerSet) peek(key string) breaker.State {
	if s == nil {
		return breaker.StateClosed
	}
	s.mu.Lock()
	b := s.m[key]
	s.mu.Unlock()
	return b.State()
}

// AdminDiagnostics 返回租户的熔断 / 死信诊断。pluginID 非空时只看该插件的链路与死信；cursor 为死信 id 游标（降序翻页）。
func (e *Engine) AdminDiagnostics(ctx context.Context, tenantID int64, pluginID string, cursor int64, limit int) (*Diagnostics, error) {
	if limit <= 0 || limit > DiagnosticsMaxDeadLetters {
		limit = 50
	}
	pluginID = strings.TrimSpace(pluginID)
	if pluginID != "" && strings.ContainsAny(pluginID, "/%_") {
		return nil, ErrInvalidArgument
	}
	pat := "%"
	if pluginID != "" {
		pat = "provider://" + pluginID + "/%"
	}
	rows, err := e.pool.Query(ctx, `SELECT `+linkCols+` FROM workspace.dav_sources
		WHERE tenant_id=$1 AND revoked_at IS NULL AND direction <> 'pull' AND endpoint LIKE $2 ORDER BY id LIMIT 500`, tenantID, pat)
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

	out := &Diagnostics{Breakers: []BreakerView{}, TrippedLinks: []TrippedLink{}, DeadLetters: []DeadLetter{}}
	byKey := map[string]*BreakerView{}
	for _, l := range links {
		key := l.breakerKey()
		v := byKey[key]
		if v == nil {
			kind, name, _ := strings.Cut(key, ":")
			if strings.Contains(name, "@") { // 防御：端点异常带 userinfo 时不外泄
				name = name[strings.LastIndex(name, "@")+1:]
			}
			v = &BreakerView{Kind: kind, Key: name, State: e.breakers.peek(key).String()}
			byKey[key] = v
		}
		v.Links++
		tripped := l.State == StateNeedsAttention || l.State == StateSuspended || l.HoldDeletes || l.SchedLock != "" ||
			l.BackoffUntil != nil || l.FailureCount > 0 || l.StateReason == ReasonBreakerOpen
		if tripped {
			t := TrippedLink{ID: l.ID, MailboxID: l.MailboxID, Kind: string(l.Kind), State: l.State, StateReason: l.StateReason,
				FailureCount: l.FailureCount, BackoffUntil: l.BackoffUntil, HoldDeletes: l.HoldDeletes, SchedLock: l.SchedLock}
			if l.IsProvider() {
				t.PluginID = l.pluginID()
			}
			out.TrippedLinks = append(out.TrippedLinks, t)
		}
	}
	for _, v := range byKey {
		out.Breakers = append(out.Breakers, *v)
	}
	sort.Slice(out.Breakers, func(i, j int) bool {
		if out.Breakers[i].Kind != out.Breakers[j].Kind {
			return out.Breakers[i].Kind < out.Breakers[j].Kind
		}
		return out.Breakers[i].Key < out.Breakers[j].Key
	})

	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM workspace.sync_outbox o JOIN workspace.dav_sources s ON s.id=o.source_id AND s.tenant_id=o.tenant_id
		WHERE o.tenant_id=$1 AND o.status='dead' AND s.revoked_at IS NULL AND s.endpoint LIKE $2`, tenantID, pat).Scan(&out.DeadLetterTotal); err != nil {
		return nil, err
	}
	q, err := e.pool.Query(ctx, `SELECT o.id,o.source_id,o.mailbox_id,o.kind,o.op_hint,o.attempts,o.last_error_code,o.first_enqueued_at,o.last_enqueued_at,
			cardinality(o.confirm_ids)=0
		FROM workspace.sync_outbox o JOIN workspace.dav_sources s ON s.id=o.source_id AND s.tenant_id=o.tenant_id
		WHERE o.tenant_id=$1 AND o.status='dead' AND s.revoked_at IS NULL AND s.endpoint LIKE $2 AND ($3::bigint = 0 OR o.id < $3)
		ORDER BY o.id DESC LIMIT $4`, tenantID, pat, cursor, limit+1)
	if err != nil {
		return nil, err
	}
	defer q.Close()
	for q.Next() {
		var d DeadLetter
		if err := q.Scan(&d.ID, &d.LinkID, &d.MailboxID, &d.Kind, &d.Op, &d.Attempts, &d.ErrorCode, &d.FirstEnqueuedAt, &d.LastEnqueuedAt, &d.Replayable); err != nil {
			return nil, err
		}
		out.DeadLetters = append(out.DeadLetters, d)
	}
	if err := q.Err(); err != nil {
		return nil, err
	}
	if len(out.DeadLetters) > limit {
		out.DeadLetters = out.DeadLetters[:limit]
		out.NextCursor = out.DeadLetters[limit-1].ID
	}
	return out, nil
}

// AdminReplayDeadLetter 由管理员重放一条死信（出站 dead → pending，尝试次数清零、换新的幂等键）。
//
// 限制：涉及调度通知的死信（confirm_ids 非空）不可重放——其确认令牌已被消费，重放会在没有成员确认的情况下
// 再次触发外发通知；此类条目返回 ErrInvalidState（409），只能由成员重新编辑后重发。写审计 sync.dead_letter.replayed
// （只含 outbox / 链路 / 邮箱 id）。
func (e *Engine) AdminReplayDeadLetter(ctx context.Context, tenantID, outboxID int64, actorUserID int64) error {
	var mailboxID, linkID int64
	var status string
	var confirms int
	err := e.pool.QueryRow(ctx, `SELECT mailbox_id, source_id, status, cardinality(confirm_ids) FROM workspace.sync_outbox WHERE id=$1 AND tenant_id=$2`,
		outboxID, tenantID).Scan(&mailboxID, &linkID, &status, &confirms)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if status != OutboxDead || confirms > 0 {
		return ErrInvalidState
	}
	if err := e.outboxIssueAction(ctx, synctypes.Owner{TenantID: tenantID, MailboxID: mailboxID}, outboxID, "retry"); err != nil {
		return err
	}
	e.audit.Record(ctx, AuditEvent{TenantID: tenantID, MailboxID: mailboxID, Action: "sync.dead_letter.replayed", TargetType: "sync_outbox", TargetID: itoa(outboxID),
		Detail: map[string]any{"link_id": linkID, "actor_user_id": actorUserID}})
	return nil
}
