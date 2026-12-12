package sched

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Link 是日历集合上的可写链路快照（只含调度决策需要的列，不含凭据与完整 URL）。
type Link struct {
	ID                  int64
	TenantID, MailboxID int64
	CollectionID        int64
	Name                string
	Direction           string
	SyncState           string
	Upstream            string // server | none
	SelfAddresses       []string
	SchedLock           string
	SchedUnverified     bool
	SchedEvidenceMisses int
	IsProvider          bool
}

type linkCaps struct {
	Scheduling struct {
		Upstream      string   `json:"upstream"`
		SelfAddresses []string `json:"self_addresses"`
	} `json:"scheduling"`
}

const linkColumns = `s.id, s.tenant_id, s.mailbox_id, coalesce(s.collection_id, 0), s.name, s.direction, s.sync_state,
	s.capabilities, s.sched_lock, s.sched_unverified, s.sched_evidence_misses, s.endpoint LIKE 'provider://%'`

func scanLink(row pgx.Row) (*Link, error) {
	var l Link
	var caps []byte
	var misses int16
	if err := row.Scan(&l.ID, &l.TenantID, &l.MailboxID, &l.CollectionID, &l.Name, &l.Direction, &l.SyncState,
		&caps, &l.SchedLock, &l.SchedUnverified, &misses, &l.IsProvider); err != nil {
		return nil, err
	}
	l.SchedEvidenceMisses = int(misses)
	var c linkCaps
	if len(caps) > 0 {
		_ = json.Unmarshal(caps, &c)
	}
	l.Upstream = "none"
	if strings.EqualFold(strings.TrimSpace(c.Scheduling.Upstream), "server") {
		l.Upstream = "server"
	}
	seen := map[string]bool{}
	for _, a := range c.Scheduling.SelfAddresses {
		if n := normAddr(a); n != "" && !seen[n] {
			seen[n] = true
			l.SelfAddresses = append(l.SelfAddresses, n)
		}
	}
	sort.Strings(l.SelfAddresses)
	return &l, nil
}

// writableLinkForCalendar 返回覆盖该日历集合的可写链路；没有则 (nil, false, nil)——普通日历不受调度确认约束。
func writableLinkForCalendar(ctx context.Context, tx pgx.Tx, tenantID, mailboxID, calendarID int64) (*Link, bool, error) {
	l, err := scanLink(tx.QueryRow(ctx, `SELECT `+linkColumns+` FROM workspace.dav_sources s
		WHERE s.kind = 'calendar' AND s.collection_id = $1 AND s.tenant_id = $2 AND s.mailbox_id = $3
		  AND s.direction <> 'pull' AND s.revoked_at IS NULL`, calendarID, tenantID, mailboxID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return l, true, nil
}

// linkByID 读取一条链路（限定归属邮箱）。
func linkByID(ctx context.Context, tx pgx.Tx, tenantID, mailboxID, id int64) (*Link, bool, error) {
	l, err := scanLink(tx.QueryRow(ctx, `SELECT `+linkColumns+` FROM workspace.dav_sources s
		WHERE s.id = $1 AND s.tenant_id = $2 AND s.mailbox_id = $3 AND s.kind = 'calendar' AND s.revoked_at IS NULL`,
		id, tenantID, mailboxID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return l, true, nil
}

// selfSet 是本邮箱的 self 集合：邮箱主地址 ∪ 来源声明的 self_addresses ∪ 本邮箱别名。
func selfSet(mailboxAddr string, aliases []string, l *Link) []string {
	set := map[string]bool{}
	if n := normAddr(mailboxAddr); n != "" {
		set[n] = true
	}
	for _, a := range aliases {
		if n := normAddr(a); n != "" {
			set[n] = true
		}
	}
	if l != nil {
		for _, a := range l.SelfAddresses {
			set[a] = true
		}
	}
	out := make([]string, 0, len(set))
	for a := range set {
		out = append(out, a)
	}
	sort.Strings(out)
	return out
}

// mappingLock 读取映射行上的锁因（引擎在拉取时记账；DELEGATED / RESOURCE_ATTENDEE 等仅原文可见的锁因）。
func mappingLock(ctx context.Context, tx pgx.Tx, sourceID, eventID int64) (string, error) {
	var lock string
	err := tx.QueryRow(ctx, `SELECT lock_reason FROM workspace.dav_source_items
		WHERE source_id = $1 AND resource_id = $2 AND item_state <> 'deleted' LIMIT 1`, sourceID, eventID).Scan(&lock)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return lock, err
}

// Governed 报告日历是否被可写链路覆盖：只有被覆盖的日历才受调度确认约束，普通日历沿用既有路径。
func (s *Service) Governed(ctx context.Context, tenantID, mailboxID, calendarID int64) (bool, error) {
	if s == nil || s.Pool == nil || calendarID <= 0 {
		return false, nil
	}
	ctx = platformScope(ctx)
	tx, err := s.Pool.MailboxTx(ctx, tenantID, mailboxID)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	l, _, err := writableLinkForCalendar(ctx, tx, tenantID, mailboxID, calendarID)
	if err != nil {
		return false, err
	}
	return l != nil, nil
}
