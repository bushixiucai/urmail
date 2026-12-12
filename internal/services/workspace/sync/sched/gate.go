package sched

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"

	appcollab "github.com/bushixiucai/urmail/internal/collab"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/domain/collab"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
	"github.com/bushixiucai/urmail/internal/store"
)

// Gate 实现 synctypes.SchedulingGate：引擎在推送前后调用。
//
//   - PreparePush：复核令牌留下的通知计划（链路锁 / 总闸 / 模式变化 / 名单变化 / 发信许可），给出推送计划；
//   - AfterUpstream：上游成功之后，按「单一发送方」收尾——server 读回证据、client 在读回无调度证据时才经 iMIP 发送、
//     none 不发；账本、回执、链路证据计数与告警在这里落账。
type Gate struct{ S *Service }

// NewGate 返回绑定到 s 的调度闸。
func NewGate(s *Service) *Gate { return &Gate{S: s} }

var _ synctypes.SchedulingGate = (*Gate)(nil)

// CancelNotifications 供 T2 的撤销入口调用：在其事务内把 planned 账本行转为 cancelled。
func (g *Gate) CancelNotifications(ctx context.Context, tx pgx.Tx, owner synctypes.Owner, confirmIDs []int64) (int, error) {
	return g.S.CancelNotifications(ctx, tx, owner, confirmIDs)
}

func hold(reason string) synctypes.PushPlan { return synctypes.PushPlan{HoldReason: reason} }

type outboxState struct {
	plan       notifyPlan
	havePlan   bool
	confirmIDs []int64
}

// loadOutbox 读取一组确认令牌上的通知计划：模式 / 摘要 / 参与人哈希取最新一枚，收件人名单取并集（合并窗口内多次编辑）。
// 出站项在 AfterUpstream 之前已被引擎删除，所以计划只能来自令牌行。confirmIDs 为空时回退到出站项上的 confirm_ids。
func loadOutbox(ctx context.Context, tx pgx.Tx, o synctypes.Owner, linkID, localID int64, confirmIDs []int64) (outboxState, error) {
	var st outboxState
	st.confirmIDs = confirmIDs
	if len(st.confirmIDs) == 0 {
		err := tx.QueryRow(ctx, `SELECT confirm_ids FROM workspace.sync_outbox WHERE source_id = $1 AND kind = 'calendar' AND local_id = $2`,
			linkID, localID).Scan(&st.confirmIDs)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return st, err
		}
	}
	if len(st.confirmIDs) == 0 {
		return st, nil
	}
	rows, err := tx.Query(ctx, `SELECT notify_plan FROM workspace.sync_confirmations
		WHERE tenant_id = $1 AND mailbox_id = $2 AND id = ANY($3) AND notify_plan IS NOT NULL ORDER BY id`, o.TenantID, o.MailboxID, st.confirmIDs)
	if err != nil {
		return st, err
	}
	defer rows.Close()
	byAddr := map[string]planRecipient{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return st, err
		}
		var p notifyPlan
		if json.Unmarshal(raw, &p) != nil || p.V == 0 {
			continue
		}
		for _, r := range p.Recipients {
			byAddr[r.Address] = r
		}
		sig, cred, recs := st.plan.Significant, st.plan.Cred, st.plan.Recipients
		st.plan, st.havePlan = p, true
		st.plan.Significant = sig || p.Significant
		if p.Cred == "" {
			st.plan.Cred = cred
		}
		st.plan.Recipients = recs
	}
	if err := rows.Err(); err != nil {
		return st, err
	}
	st.plan.Recipients = st.plan.Recipients[:0]
	for _, r := range byAddr {
		st.plan.Recipients = append(st.plan.Recipients, r)
	}
	sort.Slice(st.plan.Recipients, func(a, b int) bool { return st.plan.Recipients[a].Address < st.plan.Recipients[b].Address })
	return st, nil
}

// PreparePush 实现推送前复核（§15.2.4 引擎推送前复核 / §15.2.3 模式变化）。
func (g *Gate) PreparePush(ctx context.Context, req synctypes.PushRequest) (synctypes.PushPlan, error) {
	s := g.S
	o := req.Link.Owner
	tx, err := s.Pool.MailboxTx(ctx, o.TenantID, o.MailboxID)
	if err != nil {
		return synctypes.PushPlan{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	link, _, err := linkByID(ctx, tx, o.TenantID, o.MailboxID, req.Link.SourceID)
	if err != nil {
		return synctypes.PushPlan{}, err
	}
	if link == nil {
		return hold("SCHED_LOCKED"), nil
	}
	upstream := req.UpstreamScheduling
	if upstream == "" {
		upstream = link.Upstream
	}
	st, err := loadOutbox(ctx, tx, o, link.ID, req.LocalID, req.ConfirmIDs)
	if err != nil {
		return synctypes.PushPlan{}, err
	}
	confirmIDs := st.confirmIDs
	if req.Class == ClassPersonal || req.Class == ClassForeign || !st.havePlan || len(confirmIDs) == 0 {
		// 没有调度意图（个人事件 / 只改提醒）：不带 Scheduling，模式仅供引擎记录。
		mode := string(ModeNone)
		if upstream == "server" {
			mode = string(ModeServer)
		}
		return synctypes.PushPlan{Mode: mode}, nil
	}
	pol, err := s.policy(ctx, tx, o.TenantID)
	if err != nil {
		return synctypes.PushPlan{}, err
	}
	if !pol.SchedulingEditEnabled {
		return hold("SCHED_DISABLED"), nil
	}
	if link.SchedLock != "" {
		return hold("SCHED_LOCKED"), nil
	}
	if (upstream == "server") != (st.plan.Mode == string(ModeServer)) {
		return hold("MODE_CHANGED"), nil
	}
	if st.plan.Mode == string(ModeClient) {
		if s.Sender == nil {
			return hold("MODE_CHANGED"), nil
		}
		if s.MaySend != nil {
			ok, merr := s.MaySend(ctx, o.TenantID, o.MailboxID)
			if merr != nil {
				return synctypes.PushPlan{}, merr
			}
			if !ok {
				return hold("NOTIFY_RATE"), nil
			}
		}
	}
	// 名单复核：确认之后若参会人集合被其他路径（如上游拉取）改动，不得按旧名单推送。
	row, err := db.Queries(tx).PlatformGetEventAny(ctx, store.PlatformGetEventAnyParams{TenantID: o.TenantID, MailboxID: o.MailboxID, ID: req.LocalID})
	if err != nil {
		return synctypes.PushPlan{}, err
	}
	var addr string
	if err := tx.QueryRow(ctx, `SELECT address FROM public.mailboxes WHERE tenant_id = $1 AND id = $2`, o.TenantID, o.MailboxID).Scan(&addr); err != nil {
		return synctypes.PushPlan{}, err
	}
	var aliases []string
	if s.Aliases != nil {
		if aliases, err = s.Aliases(ctx, o.TenantID, o.MailboxID); err != nil {
			return synctypes.PushPlan{}, err
		}
	}
	cur, err := rowEvent(&row)
	if err != nil {
		return synctypes.PushPlan{}, err
	}
	self := selfSet(addr, aliases, link)
	var ph []string
	for _, a := range Participants(s.rowFacts(&row, cur), self) {
		h := s.hashT(o.TenantID, a)
		ph = append(ph, hex.EncodeToString(h[:]))
	}
	sort.Strings(ph)
	want := append([]string(nil), st.plan.Participants...)
	sort.Strings(want)
	if strings.Join(ph, ",") != strings.Join(want, ",") {
		return hold("SCHED_REBASE"), nil
	}
	digest, _ := hex.DecodeString(st.plan.Digest)
	scope := st.plan.Scope
	if scope != ScopeThis {
		scope = ScopeAll
	}
	return synctypes.PushPlan{
		Mode:             st.plan.Mode,
		Scheduling:       &synctypes.SchedulingIntent{Notify: "default", Scope: scope, ConfirmID: confirmIDs[len(confirmIDs)-1]},
		RecipientsDigest: digest, RecipientCount: st.plan.Count, Significant: st.plan.Significant,
	}, nil
}

type planned struct {
	id     int64
	hash   [32]byte
	method string
}

func plannedRows(ctx context.Context, tx pgx.Tx, o synctypes.Owner, ids []int64) ([]planned, error) {
	rows, err := tx.Query(ctx, `SELECT id, recipient_hash, method FROM workspace.sync_notify_ledger
		WHERE tenant_id = $1 AND mailbox_id = $2 AND confirm_id = ANY($3) AND status = 'planned' ORDER BY id FOR UPDATE`, o.TenantID, o.MailboxID, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []planned
	for rows.Next() {
		var p planned
		var h []byte
		if err := rows.Scan(&p.id, &h, &p.method); err != nil {
			return nil, err
		}
		copy(p.hash[:], h)
		out = append(out, p)
	}
	return out, rows.Err()
}

// setLedger 把某位收件人在这组令牌下仍为 planned 的账本行落成 status。
func setLedger(ctx context.Context, tx pgx.Tx, o synctypes.Owner, ids []int64, hash [32]byte, status, code string) error {
	if len(code) > 16 {
		code = code[:16]
	}
	_, err := tx.Exec(ctx, `UPDATE workspace.sync_notify_ledger SET status = $5, schedule_status = $6, resolved_at = now()
		WHERE tenant_id = $1 AND mailbox_id = $2 AND confirm_id = ANY($3) AND recipient_hash = $4 AND status = 'planned'`,
		o.TenantID, o.MailboxID, ids, hash[:], status, code)
	return err
}

func scheduleOK(code string) bool {
	return strings.HasPrefix(code, "1.") || strings.HasPrefix(code, "2.")
}

// summarize 把账本行状态合并成一个结果。
func summarize(counts map[string]int) synctypes.NotifyOutcome {
	var out synctypes.NotifyOutcome
	out.Sent = counts["sent_server"] + counts["sent_client"]
	out.Failed = counts["failed"]
	switch {
	case counts["uncertain"] > 0:
		out.Status = "uncertain"
	case counts["failed"] > 0:
		out.Status = "failed"
	case counts["sent_client"] > 0:
		out.Status = "sent_client"
	case counts["sent_server"] > 0:
		out.Status = "sent_server"
	case counts["cancelled"] > 0 && counts["unknown"] == 0:
		out.Status = "cancelled"
	default:
		out.Status = "unknown"
	}
	out.EvidenceServer = counts["sent_server"] > 0
	return out
}

// AfterUpstream 在上游写入完成后收尾单一发送方。幂等：已落账的行不再处理。
func (g *Gate) AfterUpstream(ctx context.Context, req synctypes.AfterRequest) (synctypes.NotifyOutcome, error) {
	s := g.S
	o := req.Push.Link.Owner
	ids := req.Push.ConfirmIDs
	if len(ids) == 0 || req.Plan.Scheduling == nil {
		return synctypes.NotifyOutcome{Status: "unknown"}, nil
	}
	if !req.UpstreamOK {
		return synctypes.NotifyOutcome{Status: "unknown"}, nil
	}
	tx, err := s.Pool.MailboxTx(ctx, o.TenantID, o.MailboxID)
	if err != nil {
		return synctypes.NotifyOutcome{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	linkID := req.Push.Link.SourceID
	st, err := loadOutbox(ctx, tx, o, linkID, req.Push.LocalID, ids)
	if err != nil {
		return synctypes.NotifyOutcome{}, err
	}
	rows, err := plannedRows(ctx, tx, o, ids)
	if err != nil {
		return synctypes.NotifyOutcome{}, err
	}
	if len(rows) == 0 {
		counts, cerr := ledgerCounts(ctx, tx, o, ids)
		return summarize(counts), cerr
	}
	hashes := map[[32]byte]bool{}
	for _, r := range rows {
		hashes[r.hash] = true
	}
	mode := Mode(req.Plan.Mode)
	var outcome synctypes.NotifyOutcome
	switch mode {
	case ModeServer:
		outcome, err = s.afterServer(ctx, tx, o, linkID, ids, hashes, req.ScheduleStatus)
	case ModeClient:
		if len(req.ScheduleStatus) > 0 {
			outcome, err = s.afterDoubleSend(ctx, tx, o, linkID, ids, hashes, req.ScheduleStatus)
		} else {
			// 提交当前事务（账本行锁），再逐位发送。
			if err = tx.Commit(ctx); err != nil {
				return synctypes.NotifyOutcome{}, err
			}
			return s.sendClient(ctx, req, st, rows)
		}
	default:
		for h := range hashes {
			if err = setLedger(ctx, tx, o, ids, h, "unknown", ""); err != nil {
				return synctypes.NotifyOutcome{}, err
			}
		}
		outcome = synctypes.NotifyOutcome{Status: "unknown"}
	}
	if err != nil {
		return synctypes.NotifyOutcome{}, err
	}
	if err := wipePlan(ctx, tx, o, ids); err != nil {
		return synctypes.NotifyOutcome{}, err
	}
	s.finishOutcome(ctx, tx, o, linkID, mode, outcome)
	if err := tx.Commit(ctx); err != nil {
		return synctypes.NotifyOutcome{}, err
	}
	if outcome.LockLink != "" {
		_ = s.lockLink(ctx, o.TenantID, o.MailboxID, linkID, outcome.LockLink)
	}
	return outcome, nil
}

func ledgerCounts(ctx context.Context, tx pgx.Tx, o synctypes.Owner, ids []int64) (map[string]int, error) {
	rows, err := tx.Query(ctx, `SELECT status, count(*) FROM workspace.sync_notify_ledger
		WHERE tenant_id = $1 AND mailbox_id = $2 AND confirm_id = ANY($3) GROUP BY status`, o.TenantID, o.MailboxID, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var s string
		var n int
		if err := rows.Scan(&s, &n); err != nil {
			return nil, err
		}
		out[s] = n
	}
	return out, rows.Err()
}

// wipePlan 擦除令牌行里暂存的明文收件人与凭据（保留模式 / 摘要等不含地址的信息）。
func wipePlan(ctx context.Context, tx pgx.Tx, o synctypes.Owner, ids []int64) error {
	_, err := tx.Exec(ctx, `UPDATE workspace.sync_confirmations SET notify_plan = notify_plan - 'recipients' - 'cred'
		WHERE tenant_id = $1 AND mailbox_id = $2 AND id = ANY($3) AND notify_plan IS NOT NULL`, o.TenantID, o.MailboxID, ids)
	return err
}

func (s *Service) afterServer(ctx context.Context, tx pgx.Tx, o synctypes.Owner, linkID int64, ids []int64, hashes map[[32]byte]bool, status map[[32]byte]string) (synctypes.NotifyOutcome, error) {
	evidence := false
	for h := range hashes {
		code := status[h]
		switch {
		case code == "":
			if err := setLedger(ctx, tx, o, ids, h, "unknown", ""); err != nil {
				return synctypes.NotifyOutcome{}, err
			}
		case scheduleOK(code):
			evidence = true
			if err := setLedger(ctx, tx, o, ids, h, "sent_server", code); err != nil {
				return synctypes.NotifyOutcome{}, err
			}
		default:
			evidence = true
			if err := setLedger(ctx, tx, o, ids, h, "failed", code); err != nil {
				return synctypes.NotifyOutcome{}, err
			}
		}
	}
	counts, err := ledgerCounts(ctx, tx, o, ids)
	if err != nil {
		return synctypes.NotifyOutcome{}, err
	}
	out := summarize(counts)
	out.EvidenceServer = evidence
	if evidence {
		if _, err = tx.Exec(ctx, `UPDATE workspace.dav_sources SET sched_evidence_misses = 0, sched_unverified = false
			WHERE id = $1 AND (sched_evidence_misses <> 0 OR sched_unverified)`, linkID); err != nil {
			return synctypes.NotifyOutcome{}, err
		}
		return out, nil
	}
	s.obs().EvidenceMiss()
	var misses int
	var unverified bool
	if err = tx.QueryRow(ctx, `UPDATE workspace.dav_sources SET sched_evidence_misses = LEAST(sched_evidence_misses + 1, 100),
			sched_unverified = sched_unverified OR sched_evidence_misses + 1 >= 3
		WHERE id = $1 RETURNING sched_evidence_misses, sched_unverified`, linkID).Scan(&misses, &unverified); err != nil {
		return synctypes.NotifyOutcome{}, err
	}
	if unverified && misses == 3 {
		out.MarkUnverified = true
		s.notifyMember(ctx, tx, o.TenantID, o.MailboxID, "workspace.notification.sync.scheduling_unverified", map[string]any{"source_id": linkID})
		s.audit(ctx, tx, o.TenantID, "sync.scheduling.unverified", "dav_source", linkID, map[string]any{"misses": misses})
	}
	return out, nil
}

// afterDoubleSend：client 模式读回里出现了 SCHEDULE-STATUS ⇒ 上游其实在调度：不发 iMIP、记 sent_server、锁链路。
func (s *Service) afterDoubleSend(ctx context.Context, tx pgx.Tx, o synctypes.Owner, linkID int64, ids []int64, hashes map[[32]byte]bool, status map[[32]byte]string) (synctypes.NotifyOutcome, error) {
	for h := range hashes {
		if err := setLedger(ctx, tx, o, ids, h, "sent_server", status[h]); err != nil {
			return synctypes.NotifyOutcome{}, err
		}
	}
	s.audit(ctx, tx, o.TenantID, "sync.scheduling.double_send_suspected", "dav_source", linkID, map[string]any{"recipients": len(hashes)})
	return synctypes.NotifyOutcome{Status: "sent_server", Sent: len(hashes), EvidenceServer: true, LockLink: SchedLockDouble}, nil
}

func (s *Service) finishOutcome(ctx context.Context, tx pgx.Tx, o synctypes.Owner, linkID int64, mode Mode, out synctypes.NotifyOutcome) {
	s.obs().Notify(string(mode), out.Status, max1(out.Sent+out.Failed))
	s.audit(ctx, tx, o.TenantID, "sync.notify."+out.Status, "dav_source", linkID,
		map[string]any{"mode": string(mode), "sent": out.Sent, "failed": out.Failed})
	switch out.Status {
	case "failed":
		s.notifyMember(ctx, tx, o.TenantID, o.MailboxID, "workspace.notification.sync.notify_failed", map[string]any{"source_id": linkID, "failed": out.Failed})
	case "uncertain":
		s.notifyMember(ctx, tx, o.TenantID, o.MailboxID, "workspace.notification.sync.notify_uncertain", map[string]any{"source_id": linkID})
	}
}

func max1(n int) int {
	if n < 1 {
		return 1
	}
	return n
}

// receiptKey 是回执键：sha256(事件 ID | UID | 版本 | 方法)，与既有邀请回执同一键空间。
func receiptKey(eventID int64, uid string, version int64, method string) string {
	h := sha256.Sum256(fmt.Appendf(nil, "%d|%s|%d|%s", eventID, uid, version, method))
	return hex.EncodeToString(h[:])
}

type receiptPayload struct {
	Done      []string `json:"done,omitempty"`
	Failed    []string `json:"failed,omitempty"`
	Uncertain []string `json:"uncertain,omitempty"`
}

func (p receiptPayload) seen(h string) bool {
	for _, l := range [][]string{p.Done, p.Failed, p.Uncertain} {
		for _, x := range l {
			if x == h {
				return true
			}
		}
	}
	return false
}

// sendClient 经既有 iMIP 管道逐位发送；回执保证同一（事件、版本、方法、收件人）至多发送一次。
func (s *Service) sendClient(ctx context.Context, req synctypes.AfterRequest, st outboxState, rows []planned) (synctypes.NotifyOutcome, error) {
	o := req.Push.Link.Owner
	if s.Sender == nil {
		return s.finishClient(ctx, req, rows, map[[32]byte]string{}, "failed")
	}
	// 读事件当前行（构造 iTIP 需要）。
	rtx, err := s.Pool.MailboxTx(ctx, o.TenantID, o.MailboxID)
	if err != nil {
		return synctypes.NotifyOutcome{}, err
	}
	row, gerr := db.Queries(rtx).PlatformGetEventAny(ctx, store.PlatformGetEventAnyParams{TenantID: o.TenantID, MailboxID: o.MailboxID, ID: req.Push.LocalID})
	_ = rtx.Rollback(context.WithoutCancel(ctx))
	if gerr != nil {
		return synctypes.NotifyOutcome{}, gerr
	}
	event, _, eerr := appcollab.EventFromRow(row)
	if eerr != nil {
		return synctypes.NotifyOutcome{}, eerr
	}
	byHash := map[[32]byte]planRecipient{}
	for _, r := range st.plan.Recipients {
		raw, _ := hex.DecodeString(r.Hash)
		var h [32]byte
		copy(h[:], raw)
		byHash[h] = r
	}
	result := map[[32]byte]string{}
	seenHash := map[[32]byte]bool{}
	for _, r := range rows {
		if seenHash[r.hash] {
			continue
		}
		seenHash[r.hash] = true
		rec, ok := byHash[r.hash]
		if !ok {
			result[r.hash] = "failed"
			continue
		}
		result[r.hash] = s.sendOne(ctx, req, st, row, event, rec)
	}
	return s.finishClient(ctx, req, rows, result, "")
}

func methodOf(m string) (itip string, kind string) {
	switch m {
	case "CANCEL":
		return collab.MethodCancel, "calendar_invitation"
	case "REPLY":
		return collab.MethodReply, "calendar_response"
	}
	return collab.MethodRequest, "calendar_invitation"
}

// sendOne 发送给一位收件人并维护回执。返回账本状态：sent_client | failed | uncertain。
func (s *Service) sendOne(ctx context.Context, req synctypes.AfterRequest, st outboxState, row store.MailboxEvents, event collab.Event, rec planRecipient) string {
	o := req.Push.Link.Owner
	itip, kind := methodOf(rec.Method)
	key := receiptKey(row.ID, row.Uid, req.Push.LocalVersion, itip)
	return s.sendReceipted(ctx, o, kind, key, rec.Hash, func() (Message, error) { return s.buildMessage(st, row, event, rec, itip) })
}

// sendReceipted 领取回执（mailbox_jobs，键 = sha256(事件|UID|版本|方法)）后发送；回执 payload 记录各收件人哈希的结论，
// 同一回执下同一收件人至多发送一次（崩溃后重入不会重复）。
func (s *Service) sendReceipted(ctx context.Context, o synctypes.Owner, kind, key, recHash string, build func() (Message, error)) string {
	tx, err := s.Pool.MailboxTx(ctx, o.TenantID, o.MailboxID)
	if err != nil {
		return "failed"
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err = tx.Exec(ctx, `INSERT INTO mailbox_jobs(tenant_id, mailbox_id, kind, idempotency_key, payload, status)
		VALUES ($1, $2, $3, $4, '{}'::jsonb, 'uncertain') ON CONFLICT (tenant_id, mailbox_id, kind, idempotency_key) DO NOTHING`,
		o.TenantID, o.MailboxID, kind, key); err != nil {
		return "failed"
	}
	var raw []byte
	if err = tx.QueryRow(ctx, `SELECT payload FROM mailbox_jobs WHERE tenant_id = $1 AND mailbox_id = $2 AND kind = $3 AND idempotency_key = $4 FOR UPDATE`,
		o.TenantID, o.MailboxID, kind, key).Scan(&raw); err != nil {
		return "failed"
	}
	var rp receiptPayload
	_ = json.Unmarshal(raw, &rp)
	if rp.seen(recHash) {
		// 同一回执下已处理过这位收件人：不重发，沿用先前结论。
		switch {
		case contains(rp.Done, recHash):
			return "sent_client"
		case contains(rp.Uncertain, recHash):
			return "uncertain"
		}
		return "failed"
	}
	// 先把「已尝试」落库（崩溃后不会重发），再发送。
	rp.Uncertain = append(rp.Uncertain, recHash)
	pre, _ := json.Marshal(rp)
	if _, err = tx.Exec(ctx, `UPDATE mailbox_jobs SET payload = $5::jsonb, updated_at = now()
		WHERE tenant_id = $1 AND mailbox_id = $2 AND kind = $3 AND idempotency_key = $4`, o.TenantID, o.MailboxID, kind, key, string(pre)); err != nil {
		return "failed"
	}
	if err = tx.Commit(ctx); err != nil {
		return "failed"
	}
	rp.Uncertain = rp.Uncertain[:len(rp.Uncertain)-1]
	msg, merr := build()
	var sendErr error
	if merr != nil {
		sendErr = merr
	} else {
		sendErr = s.Sender.Send(ctx, o, msg)
	}
	outcome := "sent_client"
	switch {
	case sendErr == nil:
		rp.Done = append(rp.Done, recHash)
	case errors.Is(sendErr, ErrUncertain):
		outcome = "uncertain"
		rp.Uncertain = append(rp.Uncertain, recHash)
	default:
		outcome = "failed"
		rp.Failed = append(rp.Failed, recHash)
	}
	enc, _ := json.Marshal(rp)
	if ftx, ferr := s.Pool.MailboxTx(ctx, o.TenantID, o.MailboxID); ferr == nil {
		_, _ = ftx.Exec(ctx, `UPDATE mailbox_jobs SET payload = $5::jsonb, updated_at = now(), status = CASE WHEN $6 THEN 'done' ELSE status END
			WHERE tenant_id = $1 AND mailbox_id = $2 AND kind = $3 AND idempotency_key = $4`,
			o.TenantID, o.MailboxID, kind, key, string(enc), outcome == "sent_client")
		_ = ftx.Commit(ctx)
	}
	return outcome
}

func contains(l []string, v string) bool {
	for _, x := range l {
		if x == v {
			return true
		}
	}
	return false
}

func (s *Service) buildMessage(st outboxState, row store.MailboxEvents, event collab.Event, rec planRecipient, itip string) (Message, error) {
	from := st.plan.Sender
	if from == "" {
		return Message{}, errors.New("sched: missing sender")
	}
	m := Message{Method: itip, UID: row.Uid, Sequence: int(row.Sequence), From: from, To: rec.Address, Cred: st.plan.Cred}
	ev := event
	switch itip {
	case collab.MethodRequest:
		ev.Attendees = sortedLower(event.Attendees)
		m.Event = ev
	case collab.MethodCancel:
		ev.Status = "cancelled"
		ev.Attendees = []string{rec.Address}
		ev.AttendeeStatus = nil
		m.Event = ev
	case collab.MethodReply:
		m.Event = ev
		m.Organizer = rec.Address
		m.PartStat = st.plan.PartStat
		m.RecurrenceID = st.plan.Rid
		if m.PartStat == "" {
			return Message{}, errors.New("sched: missing partstat")
		}
	}
	return m, nil
}

// finishClient 把发送结果落账并擦除暂存的明文。
func (s *Service) finishClient(ctx context.Context, req synctypes.AfterRequest, rows []planned, result map[[32]byte]string, force string) (synctypes.NotifyOutcome, error) {
	o := req.Push.Link.Owner
	ids := req.Push.ConfirmIDs
	linkID := req.Push.Link.SourceID
	tx, err := s.Pool.MailboxTx(ctx, o.TenantID, o.MailboxID)
	if err != nil {
		return synctypes.NotifyOutcome{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	done := map[[32]byte]bool{}
	for _, r := range rows {
		if done[r.hash] {
			continue
		}
		done[r.hash] = true
		status := result[r.hash]
		if force != "" {
			status = force
		}
		if status == "" {
			status = "failed"
		}
		if err := setLedger(ctx, tx, o, ids, r.hash, status, ""); err != nil {
			return synctypes.NotifyOutcome{}, err
		}
	}
	counts, err := ledgerCounts(ctx, tx, o, ids)
	if err != nil {
		return synctypes.NotifyOutcome{}, err
	}
	out := summarize(counts)
	if err := wipePlan(ctx, tx, o, ids); err != nil {
		return synctypes.NotifyOutcome{}, err
	}
	s.finishOutcome(ctx, tx, o, linkID, ModeClient, out)
	if err := tx.Commit(ctx); err != nil {
		return synctypes.NotifyOutcome{}, err
	}
	return out, nil
}
