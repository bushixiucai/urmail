package sched

import (
	"context"
	"encoding/hex"
	"errors"
	"sort"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

// finishRecipients 去重、排序、计算哈希并标注外部 / 冷收件人；超过 20 人拒绝（令牌行 CHECK 上限）。
func (s *Service) finishRecipients(ctx context.Context, tx pgx.Tx, sess Session, ev *evaluation) error {
	seen := map[string]int{}
	out := make([]Recipient, 0, len(ev.recipients))
	me := toSet(ev.self)
	for _, r := range ev.recipients {
		r.Address = normAddr(r.Address)
		if r.Address == "" || me[r.Address] {
			continue
		}
		if i, ok := seen[r.Address]; ok {
			// 同一人既「被移除」又「新增」之类的重复：保留更强的方法（CANCEL > REQUEST > UPDATE > REPLY）。
			if methodRank(r.Method) < methodRank(out[i].Method) {
				out[i] = r
			}
			continue
		}
		seen[r.Address] = len(out)
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Address < out[j].Address })
	if len(out) > MaxRecipients {
		return errWith(synctypes.CodeSyncBatchTooLarge, "reason", "recipients", "max", MaxRecipients)
	}
	domains, err := tenantDomains(ctx, tx, sess.TenantID)
	if err != nil {
		return wrapInternal(err)
	}
	hashes := make([][]byte, 0, len(out))
	addrs := make([]string, 0, len(out))
	for i := range out {
		out[i].hash = s.hashT(sess.TenantID, out[i].Address)
		h := out[i].hash
		hashes = append(hashes, h[:])
		addrs = append(addrs, out[i].Address)
		out[i].External = !domains[domainOf(out[i].Address)]
		if out[i].External {
			ev.externalAny = true
		}
	}
	if len(out) > 0 {
		known, err := knownRecipients(ctx, tx, sess, hashes, addrs)
		if err != nil {
			return wrapInternal(err)
		}
		for i := range out {
			if out[i].External && !known[out[i].Address] {
				out[i].Cold = true
				ev.coldCount++
			}
		}
	}
	ev.recipients = out
	return nil
}

func methodRank(m string) int {
	switch m {
	case "CANCEL":
		return 0
	case "REQUEST":
		return 1
	case "UPDATE":
		return 2
	}
	return 3
}

func tenantDomains(ctx context.Context, tx pgx.Tx, tenantID int64) (map[string]bool, error) {
	rows, err := tx.Query(ctx, `SELECT lower(fqdn) FROM domains WHERE tenant_id = $1`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			return nil, err
		}
		out[d] = true
	}
	return out, rows.Err()
}

// knownRecipients 返回「不算冷」的收件人：近 90 天账本里出现过（不含已取消 / 失败 / 无人发送），或在成员联系人中。
func knownRecipients(ctx context.Context, tx pgx.Tx, sess Session, hashes [][]byte, addrs []string) (map[string]bool, error) {
	known := map[string]bool{}
	byHash := map[string]string{}
	for i, h := range hashes {
		byHash[hex.EncodeToString(h)] = addrs[i]
	}
	rows, err := tx.Query(ctx, `SELECT DISTINCT recipient_hash FROM workspace.sync_notify_ledger
		WHERE tenant_id = $1 AND mailbox_id = $2 AND recipient_hash = ANY($3)
		  AND planned_at > now() - make_interval(days => $4)
		  AND status IN ('planned', 'sent_server', 'sent_client', 'uncertain')`,
		sess.TenantID, sess.MailboxID, hashes, coldLookbackDays)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var h []byte
		if err := rows.Scan(&h); err != nil {
			rows.Close()
			return nil, err
		}
		if a, ok := byHash[hex.EncodeToString(h)]; ok {
			known[a] = true
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	crows, err := tx.Query(ctx, `SELECT DISTINCT lower(e->>'address') FROM mailbox_contacts c, jsonb_array_elements(c.emails) e
		WHERE c.tenant_id = $1 AND c.mailbox_id = $2 AND c.deleted_at IS NULL AND lower(e->>'address') = ANY($3)`,
		sess.TenantID, sess.MailboxID, addrs)
	if err != nil {
		return nil, err
	}
	defer crows.Close()
	for crows.Next() {
		var a string
		if err := crows.Scan(&a); err != nil {
			return nil, err
		}
		known[a] = true
	}
	return known, crows.Err()
}

// decideMode 决定单一发送方（§15.2.3）。
func (s *Service) decideMode(ctx context.Context, sess Session, ev *evaluation) error {
	ev.mode = ModeNone
	if ev.link.Upstream == "server" {
		ev.mode = ModeServer
	} else if s.Sender != nil {
		addr := normAddr(sess.Address)
		switch {
		case ev.class == ClassAttendee:
			for _, a := range ev.after.Attendees {
				if toSet(ev.self)[normAddr(a)] {
					addr = normAddr(a)
					break
				}
			}
		case ev.row != nil && normAddr(ev.row.Organizer) != "":
			addr = normAddr(ev.row.Organizer)
		}
		identities := toSet(selfSet(sess.Address, ev.aliases, nil))
		may := true
		if s.MaySend != nil {
			var err error
			if may, err = s.MaySend(ctx, sess.TenantID, sess.MailboxID); err != nil {
				return wrapInternal(err)
			}
		}
		if identities[addr] && may {
			ev.mode = ModeClient
			ev.senderAddr = addr
		} else if !may {
			ev.warnings = append(ev.warnings, "SEND_NOT_ALLOWED")
		}
	}
	if ev.op == OpResend && ev.mode != ModeClient {
		return errWith(synctypes.CodeSyncSchedulingManaged)
	}
	if ev.mode == ModeNone && len(ev.recipients) > 0 {
		ev.warnings = append(ev.warnings, "NO_NOTIFICATION")
	}
	if ev.link.SchedUnverified && ev.mode == ModeServer {
		ev.warnings = append(ev.warnings, "SCHEDULING_UNVERIFIED")
	}
	return nil
}

// computeAcks 给出该事件自身要求的显式确认项（批量级的要求在 batchAcks 里叠加）。
func (s *Service) computeAcks(ev *evaluation) {
	var acks []string
	r := len(ev.recipients)
	if r > 0 {
		if ev.mode == ModeNone {
			acks = append(acks, AckNoNotification)
		}
		if ev.link.SchedUnverified && ev.mode == ModeServer {
			acks = append(acks, AckUnverified)
		}
		if ev.externalAny || ev.coldCount > 0 {
			acks = append(acks, AckExternal)
		}
		if r >= RetypeRecipients || ev.coldCount > 0 {
			acks = append(acks, AckRetypedCount)
		}
	}
	ev.acks = acks
}

// digests 计算载荷摘要与收件人名单摘要。
func (s *Service) digests(ev *evaluation) (payload, recips []byte) {
	d := newDigester("urmail.sync.payload.v1").str(string(ev.op)).str(ev.scope).str(ev.rid).str(ev.uid).i64(ev.baseVersion)
	if ev.row != nil {
		d.i64(ev.row.CalendarID)
	} else {
		d.i64(ev.spec.CalendarID)
	}
	if ev.event != nil {
		d.str(canonEvent(*ev.event))
	} else {
		d.str("-")
	}
	d.str(ev.spec.PartStat).i64(ev.spec.LedgerID)
	payload = d.sum()

	rd := newDigester("urmail.sync.recipients.v1").str(string(ev.mode))
	type entry struct{ h, m string }
	list := make([]entry, 0, len(ev.recipients))
	for _, r := range ev.recipients {
		list = append(list, entry{hex.EncodeToString(r.hash[:]), r.Method})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].h < list[j].h })
	for _, e := range list {
		rd.str(e.h).str(e.m)
	}
	return payload, rd.sum()
}

func loadLedger(ctx context.Context, tx pgx.Tx, sess Session, id int64) (*ledgerRow, bool, error) {
	if id <= 0 {
		return nil, false, errWith("INVALID_PARAMS")
	}
	var l ledgerRow
	var rh []byte
	var local *int64
	err := tx.QueryRow(ctx, `SELECT id, local_id, method, sender_mode, status, recipient_hash, source_id, planned_at
		FROM workspace.sync_notify_ledger WHERE id = $1 AND tenant_id = $2 AND mailbox_id = $3`, id, sess.TenantID, sess.MailboxID).
		Scan(&l.ID, &local, &l.Method, &l.SenderMode, &l.Status, &rh, &l.SourceID, &l.PlannedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if local != nil {
		l.LocalID = *local
	}
	copy(l.Recipient[:], rh)
	return &l, true, nil
}
