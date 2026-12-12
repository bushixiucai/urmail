package sched

import "context"

// EventSync 是成员日历读取响应里 event.sync 块（仅被可写链路覆盖的日历上的事件才有）：
// class ∈ personal | organizer | attendee | foreign；lock_reason 非空表示该条被锁定（只读 / 仅可删除等，见 §15.2.1）；
// link_id 是覆盖该日历的链路；writable 表示在不考虑确认流程的前提下，成员当前能否编辑这条（方向可写且未被锁）。
type EventSync struct {
	Class      string `json:"class"`
	LockReason string `json:"lock_reason"`
	LinkID     int64  `json:"link_id"`
	Writable   bool   `json:"writable"`
}

// EventFact 是一条事件的分类投影；调用方从已格式化的事件视图直接取，不需要再读库行。
type EventFact struct {
	ID         int64
	CalendarID int64
	Facts      RowFacts
}

// EventSyncBlocks 批量计算 event.sync：分类与 Apply 同一实现（ClassifyRow + 映射行锁因 firstLock），
// 只读，一次 MailboxTx；没有被可写链路覆盖的日历上的事件不出现在结果里。
// 返回的 map 以事件 id 为键。
func (s *Service) EventSyncBlocks(ctx context.Context, sess Session, facts []EventFact) (map[int64]EventSync, error) {
	out := map[int64]EventSync{}
	if s == nil || s.Pool == nil || len(facts) == 0 {
		return out, nil
	}
	ctx = platformScope(ctx)
	tx, err := s.Pool.MailboxTx(ctx, sess.TenantID, sess.MailboxID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	var aliases []string
	links := map[int64]*Link{} // 日历 id → 链路（nil = 未被覆盖）
	byLink := map[int64][]int64{}
	for _, f := range facts {
		l, seen := links[f.CalendarID]
		if !seen {
			if l, _, err = writableLinkForCalendar(ctx, tx, sess.TenantID, sess.MailboxID, f.CalendarID); err != nil {
				return nil, err
			}
			links[f.CalendarID] = l
		}
		if l != nil {
			byLink[l.ID] = append(byLink[l.ID], f.ID)
		}
	}
	if len(byLink) == 0 {
		return out, nil
	}
	if s.Aliases != nil {
		if aliases, err = s.Aliases(ctx, sess.TenantID, sess.MailboxID); err != nil {
			return nil, err
		}
	}

	// 映射行上的锁因（DELEGATED / RESOURCE_ATTENDEE 等只有原文可见的锁因）按链路批量读取。
	locks := map[int64]string{} // 事件 id → 锁因
	for linkID, ids := range byLink {
		rows, qerr := tx.Query(ctx, `SELECT resource_id, lock_reason FROM workspace.dav_source_items
			WHERE source_id = $1 AND resource_id = ANY($2) AND item_state <> 'deleted' AND lock_reason <> ''`, linkID, ids)
		if qerr != nil {
			return nil, qerr
		}
		for rows.Next() {
			var id int64
			var lock string
			if serr := rows.Scan(&id, &lock); serr != nil {
				rows.Close()
				return nil, serr
			}
			locks[id] = lock
		}
		rows.Close()
		if rerr := rows.Err(); rerr != nil {
			return nil, rerr
		}
	}

	for _, f := range facts {
		l := links[f.CalendarID]
		if l == nil {
			continue
		}
		cls := ClassifyRow(f.Facts, selfSet(sess.Address, aliases, l))
		lock := firstLock(locks[f.ID], cls.LockReason)
		out[f.ID] = EventSync{
			Class: cls.Class, LockReason: lock, LinkID: l.ID,
			Writable: lock == "" && (l.Direction == "both" || l.Direction == "push"),
		}
	}
	return out, nil
}

// FactsOf 把事件的 organizer / 参会人邮箱 / 覆盖个数转成 RowFacts（与 rowFacts 同一规则：参会人小写去重排序）。
func FactsOf(organizer string, attendeeEmails []string, overrides int) RowFacts {
	return RowFacts{Organizer: organizer, Attendees: sortedLower(attendeeEmails), Overrides: overrides}
}
