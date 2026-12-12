package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

// 本文件：urmailctl sync 的运维入口（实例级、跨租户；使用平台池）。输出只含聚合计数，不含日历 / 联系人内容。

// CtlStatus 是 `urmailctl sync status` 的聚合输出。
type CtlStatus struct {
	WritableEnabled         bool           `json:"writable_enabled"`
	ContactsWritableEnabled bool           `json:"contacts_writable_enabled"`
	LinksByState            map[string]int `json:"links_by_state"`
	LinksByDirection        map[string]int `json:"links_by_direction"`
	OutboxByStatus          map[string]int `json:"outbox_by_status"`
	DeadLetters             int            `json:"dead_letters"`
	UnresolvedConflicts     int            `json:"unresolved_conflicts"`
	SchedulingLocks         map[string]int `json:"scheduling_locks"`
	OldestPendingSeconds    int64          `json:"oldest_pending_seconds"`
}

// CtlStatus 汇总实例上的同步状态。
func (e *Engine) CtlStatus(ctx context.Context) (CtlStatus, error) {
	sw := e.switches()
	st := CtlStatus{WritableEnabled: sw.Writable, ContactsWritableEnabled: sw.ContactsWritable,
		LinksByState: map[string]int{}, LinksByDirection: map[string]int{}, OutboxByStatus: map[string]int{}, SchedulingLocks: map[string]int{}}
	groups := []struct {
		q   string
		dst map[string]int
	}{
		{`SELECT sync_state, count(*) FROM workspace.dav_sources WHERE revoked_at IS NULL AND direction <> 'pull' GROUP BY 1`, st.LinksByState},
		{`SELECT direction, count(*) FROM workspace.dav_sources WHERE revoked_at IS NULL GROUP BY 1`, st.LinksByDirection},
		{`SELECT status, count(*) FROM workspace.sync_outbox GROUP BY 1`, st.OutboxByStatus},
		{`SELECT sched_lock, count(*) FROM workspace.dav_sources WHERE revoked_at IS NULL AND sched_lock <> '' GROUP BY 1`, st.SchedulingLocks},
	}
	for _, g := range groups {
		rows, err := e.pool.Query(ctx, g.q)
		if err != nil {
			return st, err
		}
		for rows.Next() {
			var k string
			var n int
			if err := rows.Scan(&k, &n); err != nil {
				rows.Close()
				return st, err
			}
			g.dst[k] = n
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return st, err
		}
	}
	st.DeadLetters = st.OutboxByStatus[OutboxDead]
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM workspace.sync_conflicts WHERE resolved_at IS NULL AND expires_at > now()`).Scan(&st.UnresolvedConflicts); err != nil {
		return st, err
	}
	if err := e.pool.QueryRow(ctx, `SELECT coalesce(extract(epoch FROM now() - min(first_enqueued_at)), 0)::bigint
		FROM workspace.sync_outbox WHERE status IN ('pending','retry','inflight')`).Scan(&st.OldestPendingSeconds); err != nil {
		return st, err
	}
	return st, nil
}

// CtlScope 是 pause / resume 的范围，四选一。
type CtlScope struct {
	All        bool
	Plugin     string
	Mailbox    string // 邮箱地址
	Scheduling bool
}

// ErrCtlScope 表示范围参数非法或没有匹配项。
var ErrCtlScope = errors.New("sync scope is invalid or matches nothing")

// CtlPause 暂停（pause=true）或恢复（pause=false）范围内的链路，返回受影响数。
// --scheduling 不停止同步，只对调度类编辑加 / 解管理员锁（sched_lock='ADMIN'）；其余范围按链路暂停 / 恢复（管理员原因）。
func (e *Engine) CtlPause(ctx context.Context, scope CtlScope, pause bool, reason string) (int, error) {
	if scope.Scheduling {
		var tag int64
		var err error
		if pause {
			t, e2 := e.pool.Exec(ctx, `UPDATE workspace.dav_sources SET sched_lock='ADMIN' WHERE revoked_at IS NULL AND direction <> 'pull' AND sched_lock=''`)
			tag, err = t.RowsAffected(), e2
		} else {
			t, e2 := e.pool.Exec(ctx, `UPDATE workspace.dav_sources SET sched_lock='' WHERE revoked_at IS NULL AND sched_lock='ADMIN'`)
			tag, err = t.RowsAffected(), e2
		}
		if err != nil {
			return 0, err
		}
		e.audit.Record(ctx, AuditEvent{Action: "sync.scheduling.admin_lock", TargetType: "sync_instance", TargetID: "scheduling",
			Detail: map[string]any{"locked": pause, "links": tag, "reason": truncateReason(reason)}})
		return int(tag), nil
	}
	where, args := `revoked_at IS NULL AND direction <> 'pull'`, []any{}
	switch {
	case scope.All:
	case scope.Plugin != "":
		if strings.ContainsAny(scope.Plugin, "/%_") {
			return 0, ErrCtlScope
		}
		where += ` AND endpoint LIKE $1`
		args = append(args, "provider://"+scope.Plugin+"/%")
	case scope.Mailbox != "":
		where += ` AND mailbox_id IN (SELECT id FROM public.mailboxes WHERE lower(address)=lower($1))`
		args = append(args, strings.TrimSpace(scope.Mailbox))
	default:
		return 0, ErrCtlScope
	}
	if pause {
		where += ` AND sync_state NOT IN ('paused','suspended')`
	} else {
		where += ` AND sync_state = 'paused' AND state_reason = '` + ReasonAdminPause + `'`
	}
	rows, err := e.pool.Query(ctx, `SELECT id, tenant_id, mailbox_id FROM workspace.dav_sources WHERE `+where+` ORDER BY id`, args...)
	if err != nil {
		return 0, err
	}
	type target struct{ id, tenant, mailbox int64 }
	var ts []target
	for rows.Next() {
		var t target
		if err := rows.Scan(&t.id, &t.tenant, &t.mailbox); err != nil {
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
		owner := synctypes.Owner{TenantID: t.tenant, MailboxID: t.mailbox}
		if pause {
			err = e.Pause(ctx, owner, t.id, true)
		} else {
			err = e.Resume(ctx, owner, t.id)
		}
		if err != nil && !errors.Is(err, ErrInvalidState) && !errors.Is(err, ErrNotFound) {
			return n, err
		}
		if err == nil {
			n++
		}
	}
	e.audit.Record(ctx, AuditEvent{Action: "sync.admin.scope_changed", TargetType: "sync_instance", TargetID: "links",
		Detail: map[string]any{"paused": pause, "links": n, "reason": truncateReason(reason)}})
	return n, nil
}

func truncateReason(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

// CtlDisableWritable 回滚准备：把所有可写链路切回 direction=pull（保留映射与基线），导出出站队列与冲突区的聚合 / 规范化数据到
// exportDir（可选，目录须为 0700 私有），随后实例可降级到只读二进制。返回处理的链路数。
// 导出文件只含标识、状态与规范化快照（成员自己的数据），不含凭据；仍按私有文件（0600）写入。
func (e *Engine) CtlDisableWritable(ctx context.Context, exportDir string) (int, error) {
	if exportDir != "" {
		if err := os.MkdirAll(exportDir, 0o700); err != nil {
			return 0, fmt.Errorf("create export dir: %w", err)
		}
		if err := os.Chmod(exportDir, 0o700); err != nil {
			return 0, err
		}
		if err := e.exportSyncState(ctx, exportDir); err != nil {
			return 0, err
		}
	}
	rows, err := e.pool.Query(ctx, `SELECT id, tenant_id, mailbox_id FROM workspace.dav_sources WHERE revoked_at IS NULL AND direction <> 'pull' ORDER BY id`)
	if err != nil {
		return 0, err
	}
	type target struct{ id, tenant, mailbox int64 }
	var ts []target
	for rows.Next() {
		var t target
		if err := rows.Scan(&t.id, &t.tenant, &t.mailbox); err != nil {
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
		err := e.DisableWritable(ctx, synctypes.Owner{TenantID: t.tenant, MailboxID: t.mailbox}, t.id)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return n, err
		}
		if err == nil {
			n++
		}
	}
	e.audit.Record(ctx, AuditEvent{Action: "sync.writable.disabled_all", TargetType: "sync_instance", TargetID: "links", Detail: map[string]any{"links": n, "exported": exportDir != ""}})
	return n, nil
}

func (e *Engine) exportSyncState(ctx context.Context, dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	write := func(name, query string) (retErr error) {
		rows, err := e.pool.Query(ctx, query)
		if err != nil {
			return err
		}
		defer rows.Close()
		f, err := root.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			return err
		}
		defer func() {
			if cerr := f.Close(); cerr != nil && retErr == nil {
				retErr = cerr
			}
		}()
		enc := json.NewEncoder(f)
		for rows.Next() {
			var raw []byte
			if err := rows.Scan(&raw); err != nil {
				return err
			}
			if err := enc.Encode(json.RawMessage(raw)); err != nil {
				return err
			}
		}
		return rows.Err()
	}
	if err := write("sync_outbox.jsonl", `SELECT to_jsonb(o) - 'inflight_intent' - 'notify_plan' FROM workspace.sync_outbox o ORDER BY id`); err != nil {
		return err
	}
	return write("sync_conflicts.jsonl", `SELECT to_jsonb(c) FROM workspace.sync_conflicts c WHERE resolved_at IS NULL AND expires_at > now() ORDER BY id`)
}
