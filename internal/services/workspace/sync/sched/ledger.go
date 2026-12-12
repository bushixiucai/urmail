package sched

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
	"github.com/bushixiucai/urmail/internal/store"
)

// Notification 是落地响应追加的 notification 块（§17.4）。
type Notification struct {
	Status         string     `json:"status"` // scheduled | none
	Mode           Mode       `json:"mode"`
	RecipientCount int        `json:"recipient_count"`
	OutboxID       int64      `json:"outbox_id,omitempty"`
	UndoUntil      *time.Time `json:"undo_until,omitempty"`
}

// RecordExtra 是 Record 的可选附加信息。
type RecordExtra struct {
	// SealedCredential 是 client 模式后台发信所需的已加密凭据（只存密文；绝不进日志 / 审计）。
	SealedCredential string
}

// planRecipient 是 notify_plan 里暂存的收件人（明文地址只在发送完成前暂存于出站项，完成后擦除）。
type planRecipient struct {
	Address string `json:"a"`
	Method  string `json:"m"`
	Hash    string `json:"h"`
}

// notifyPlan 是 sync_outbox.notify_plan 的形状（C.5 登记）。
type notifyPlan struct {
	V            int             `json:"v"`
	Mode         string          `json:"mode"`
	Sender       string          `json:"sender,omitempty"`
	Scope        string          `json:"scope,omitempty"`
	Digest       string          `json:"recipients_digest"`
	Participants []string        `json:"ph"`
	Significant  bool            `json:"significant"`
	Count        int             `json:"recipient_count"`
	Recipients   []planRecipient `json:"recipients,omitempty"`
	Cred         string          `json:"cred,omitempty"`
	PartStat     string          `json:"ps,omitempty"`  // REPLY：本人答复（rsvp / 删除 = declined）
	Rid          string          `json:"rid,omitempty"` // REPLY / 单实例：实例 RECURRENCE-ID
}

func uidHash(uid string) []byte {
	h := sha256.Sum256([]byte("urmail.sync.uid-hash.v1\x00" + uid))
	return h[:]
}

// Record 在写入事件之后、同一事务内登记账本（每位收件人一行）与出站项的通知计划，并写审计。
// written 是写入后的事件行（创建时用来拿到本地 ID）。
func (c *Consumed) Record(ctx context.Context, tx pgx.Tx, i int, written store.MailboxEvents, extra RecordExtra) (Notification, error) {
	s := c.svc
	e := c.Items[i].Eval
	if !e.required || e.link == nil {
		return Notification{Status: "none", Mode: ModeNone}, nil
	}
	status := "planned"
	if e.mode == ModeNone {
		status = "unknown"
	}
	confirm := c.Items[i].ConfirmID
	for _, r := range e.recipients {
		h := r.hash
		if _, err := tx.Exec(ctx, `INSERT INTO workspace.sync_notify_ledger(tenant_id, mailbox_id, source_id, local_id, event_uid_hash,
				confirm_id, recipient_hash, is_external, is_cold, method, sender_mode, status)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`,
			c.session.TenantID, c.session.MailboxID, e.link.ID, written.ID, uidHash(e.uid), confirm, h[:], r.External, r.Cold,
			r.Method, string(e.mode), status); err != nil {
			return Notification{}, wrapInternal(err)
		}
	}
	s.audit(ctx, tx, c.session.TenantID, "sync.notify.planned", "dav_source", e.link.ID,
		map[string]any{"mode": string(e.mode), "recipients": len(e.recipients), "op": string(e.op), "scope": e.scope, "significant": e.significant})

	n := Notification{Status: "scheduled", Mode: e.mode, RecipientCount: len(e.recipients)}
	if e.mode == ModeNone {
		n.Status = "none"
	}
	if err := c.writePlan(ctx, tx, i, extra); err != nil {
		return Notification{}, err
	}
	// 出站项由捕获触发器在同一次写入里入队；撤销窗口 = not_before。
	var outboxID int64
	var notBefore time.Time
	err := tx.QueryRow(ctx, `SELECT id, not_before FROM workspace.sync_outbox
		WHERE source_id = $1 AND kind = 'calendar' AND local_id = $2`, e.link.ID, written.ID).Scan(&outboxID, &notBefore)
	if errors.Is(err, pgx.ErrNoRows) {
		return n, nil
	}
	if err != nil {
		return Notification{}, wrapInternal(err)
	}
	n.OutboxID = outboxID
	nb := notBefore
	n.UndoUntil = &nb
	return n, nil
}

// writePlan 把通知计划写到确认令牌行上（引擎在 AfterUpstream 之前就会删掉出站项，所以不能放在出站项里）。
func (c *Consumed) writePlan(ctx context.Context, tx pgx.Tx, i int, extra RecordExtra) error {
	s := c.svc
	e := c.Items[i].Eval
	confirm := c.Items[i].ConfirmID
	plan := notifyPlan{V: 1, Mode: string(e.mode), Sender: e.senderAddr, Scope: e.scope, Significant: e.significant}
	switch {
	case e.op == OpRSVP:
		plan.PartStat, plan.Rid = e.spec.PartStat, e.rid
	case e.op == OpDelete && e.class == ClassAttendee:
		plan.PartStat = "declined"
	}
	plan.Digest = hex.EncodeToString(e.recipDigest)
	pf := e.after
	if e.op == OpDelete || e.op == OpRSVP {
		pf = e.before
	}
	participants := Participants(pf, e.self)
	parts := make([]string, 0, len(participants))
	for _, a := range participants {
		h := s.hashT(c.session.TenantID, a)
		parts = append(parts, hex.EncodeToString(h[:]))
	}
	sort.Strings(parts)
	plan.Participants = parts
	for _, r := range e.recipients {
		h := r.hash
		plan.Recipients = append(plan.Recipients, planRecipient{Address: r.Address, Method: r.Method, Hash: hex.EncodeToString(h[:])})
	}
	sort.Slice(plan.Recipients, func(a, b int) bool { return plan.Recipients[a].Address < plan.Recipients[b].Address })
	plan.Count = len(plan.Recipients)
	if e.mode == ModeClient { // 只有 urMail 自己发信才需要后台凭据；server / none 模式绝不暂存口令
		plan.Cred = extra.SealedCredential
	}
	enc, _ := json.Marshal(plan) //nolint:gosec // G117: Cred holds an already-sealed ciphertext stored transiently in DB notify_plan.
	if _, err := tx.Exec(ctx, `UPDATE workspace.sync_confirmations SET notify_plan = $2::jsonb WHERE id = $1`, confirm, string(enc)); err != nil {
		return wrapInternal(err)
	}
	return nil
}

// CancelNotifications 把仍处于 planned 的账本行转为 cancelled（撤销窗口内撤销；T2 的 UndoService 调用）。
// 同时擦除出站项里暂存的收件人 / 凭据。返回取消的行数。
func (s *Service) CancelNotifications(ctx context.Context, tx pgx.Tx, owner synctypes.Owner, confirmIDs []int64) (int, error) {
	if len(confirmIDs) == 0 {
		return 0, nil
	}
	tag, err := tx.Exec(ctx, `UPDATE workspace.sync_notify_ledger SET status = 'cancelled', resolved_at = now()
		WHERE tenant_id = $1 AND mailbox_id = $2 AND confirm_id = ANY($3) AND status = 'planned'`, owner.TenantID, owner.MailboxID, confirmIDs)
	if err != nil {
		return 0, wrapInternal(err)
	}
	if _, err = tx.Exec(ctx, `UPDATE workspace.sync_confirmations SET notify_plan = notify_plan - 'recipients' - 'cred'
		WHERE tenant_id = $1 AND mailbox_id = $2 AND id = ANY($3) AND notify_plan IS NOT NULL`, owner.TenantID, owner.MailboxID, confirmIDs); err != nil {
		return 0, wrapInternal(err)
	}
	if n := int(tag.RowsAffected()); n > 0 {
		s.audit(ctx, tx, owner.TenantID, "sync.notify.cancelled", "mailbox", owner.MailboxID, map[string]any{"recipients": n})
		s.obs().Notify("any", "cancelled", n)
		return n, nil
	}
	return 0, nil
}

// LedgerStatuses 返回某组令牌对应账本行的状态计数（供测试与诊断；不含地址）。
func (s *Service) LedgerStatuses(ctx context.Context, tenantID, mailboxID int64, confirmIDs []int64) (map[string]int, error) {
	tx, err := s.Pool.MailboxTx(ctx, tenantID, mailboxID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	rows, err := tx.Query(ctx, `SELECT status, count(*) FROM workspace.sync_notify_ledger
		WHERE tenant_id = $1 AND mailbox_id = $2 AND confirm_id = ANY($3) GROUP BY status`, tenantID, mailboxID, confirmIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var st string
		var n int
		if err := rows.Scan(&st, &n); err != nil {
			return nil, err
		}
		out[st] = n
	}
	return out, rows.Err()
}
