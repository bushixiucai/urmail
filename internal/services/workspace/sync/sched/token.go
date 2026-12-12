package sched

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"sort"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/domain/collab"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
	"github.com/bushixiucai/urmail/internal/store"
)

func itoa(v int64) string { return strconv.FormatInt(v, 10) }

// unit 是展开后的最小确认单位（一个令牌行对应一个 unit）。
type unit struct {
	spec ItemSpec
	uid  string // create 的预定 UID（由令牌派生）
	src  int    // 来源 spec 序号
	warn []string
}

// expand 把请求项展开成确认单位：thisandfuture 拆成「截断旧系列 + 新建新系列」两项；创建的 UID 由令牌派生。
func (s *Service) expand(ctx context.Context, tx pgx.Tx, sess Session, token string, specs []ItemSpec, lock bool) ([]unit, error) {
	var out []unit
	q := db.Queries(tx)
	for i, sp := range specs {
		scope, err := normScope(sp.Scope)
		if err != nil {
			return nil, err
		}
		sp.Scope = scope
		switch {
		case sp.Op == OpCreate:
			out = append(out, unit{spec: sp, uid: DeriveUID(token, i), src: i})
		case sp.Op == OpUpdate && scope == ScopeThisAndFuture:
			var row store.MailboxEvents
			var gerr error
			if lock {
				row, gerr = q.PlatformLockCalendarInvitationEvent(ctx, store.PlatformLockCalendarInvitationEventParams{TenantID: sess.TenantID, MailboxID: sess.MailboxID, ID: sp.EventID})
			} else {
				row, gerr = q.PlatformGetEvent(ctx, store.PlatformGetEventParams{TenantID: sess.TenantID, MailboxID: sess.MailboxID, ID: sp.EventID})
			}
			if errors.Is(gerr, pgx.ErrNoRows) {
				return nil, errWith("EVENT_NOT_FOUND")
			}
			if gerr != nil {
				return nil, wrapInternal(gerr)
			}
			if row.Version != sp.Version {
				return nil, errWith("EVENT_CONFLICT")
			}
			link, _, lerr := writableLinkForCalendar(ctx, tx, sess.TenantID, sess.MailboxID, row.CalendarID)
			if lerr != nil {
				return nil, wrapInternal(lerr)
			}
			if link == nil {
				out = append(out, unit{spec: sp, src: i})
				continue
			}
			master, merr := rowEvent(&row)
			if merr != nil {
				return nil, merr
			}
			edited, eerr := eventOf(sp)
			if eerr != nil {
				return nil, eerr
			}
			rid, rerr := parseRID(sp.RecurrenceID)
			if rerr != nil {
				return nil, rerr
			}
			var aliases []string
			if s.Aliases != nil {
				if aliases, err = s.Aliases(ctx, sess.TenantID, sess.MailboxID); err != nil {
					return nil, wrapInternal(err)
				}
			}
			self := selfSet(sess.Address, aliases, link)
			facts := s.rowFacts(&row, master)
			if cls := ClassifyRow(facts, self); cls.Class == ClassAttendee || cls.Class == ClassForeign {
				return nil, errWith(synctypes.CodeSyncScopeUnsupported)
			}
			if master.RRule == "" {
				return nil, errWith(synctypes.CodeSyncScopeUnsupported)
			}
			if rid.Equal(master.StartsAt.UTC()) {
				// 从第一个实例起的「此次及以后」就是整个系列。
				sp.Scope, sp.RecurrenceID = ScopeAll, ""
				out = append(out, unit{spec: sp, src: i})
				continue
			}
			res, serr := SplitSeries(master, rid, edited, DeriveUID(token, i))
			if serr != nil {
				return nil, errWith(synctypes.CodeSyncScopeUnsupported)
			}
			var warn []string
			if res.DroppedOverrides > 0 {
				warn = append(warn, "FUTURE_OVERRIDES_DROPPED")
			}
			if res.DroppedExceptions > 0 {
				warn = append(warn, "FUTURE_EXCEPTIONS_DROPPED")
			}
			trunc, created := res.Truncated, res.Created
			out = append(out,
				unit{spec: ItemSpec{Op: OpUpdate, EventID: sp.EventID, Version: sp.Version, Scope: ScopeThisAndFuture, RecurrenceID: fmtTime(rid), Event: &trunc}, src: i, warn: warn},
				unit{spec: ItemSpec{Op: OpCreate, CalendarID: row.CalendarID, Scope: ScopeThisAndFuture, RecurrenceID: fmtTime(rid), Event: &created}, uid: created.UID, src: i, warn: warn},
			)
		default:
			out = append(out, unit{spec: sp, src: i})
		}
	}
	return out, nil
}

// evalUnits 评估所有单位；锁定读取按事件 ID 升序以避免死锁。
func (s *Service) evalUnits(ctx context.Context, tx pgx.Tx, sess Session, units []unit, lock bool) ([]*evaluation, error) {
	order := make([]int, len(units))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool { return units[order[a]].spec.EventID < units[order[b]].spec.EventID })
	evs := make([]*evaluation, len(units))
	for _, i := range order {
		ev, err := s.evaluate(ctx, tx, sess, units[i].spec, units[i].uid, lock)
		if err != nil {
			return nil, err
		}
		if units[i].spec.Scope == ScopeThisAndFuture {
			ev.messages = 2
		}
		ev.warnings = append(ev.warnings, units[i].warn...)
		evs[i] = ev
	}
	return evs, nil
}

// batchAcks 叠加批量级的确认项并校验批量上限。
func (s *Service) batchAcks(evs []*evaluation, warnLine bool) (acks []string, distinct int, err error) {
	set := map[string]bool{}
	people := map[string]bool{}
	required := 0
	srcs := map[int64]bool{}
	for _, e := range evs {
		if !e.required {
			continue
		}
		required++
		for _, a := range e.acks {
			set[a] = true
		}
		for _, r := range e.recipients {
			people[r.Address] = true
		}
		srcs[e.spec.EventID] = true
		if e.spec.Scope == ScopeThisAndFuture {
			set[AckRetypedCount] = true
		}
	}
	if required == 0 {
		return nil, 0, nil
	}
	pol := evs[0].policy
	if len(srcs) > 1 || (required > 1 && !splitOnly(evs)) {
		set[AckRetypedCount] = true
	}
	maxEvents := pol.NotifyBatchMaxEvents
	if maxEvents <= 0 {
		maxEvents = 20
	}
	if required > maxEvents {
		return nil, 0, errWith(synctypes.CodeSyncBatchTooLarge, "reason", "events", "max", maxEvents)
	}
	if len(people) > MaxBatchPeople {
		return nil, 0, errWith(synctypes.CodeSyncBatchTooLarge, "reason", "recipients", "max", MaxBatchPeople)
	}
	if len(people) >= ReauthRecipients || warnLine {
		set[AckReauth] = true
	}
	order := []string{AckNoNotification, AckUnverified, AckExternal, AckRetypedCount, AckReauth}
	for _, a := range order {
		if set[a] {
			acks = append(acks, a)
		}
	}
	return acks, len(people), nil
}

// splitOnly 报告这批评估是否只来自一次 thisandfuture 拆分（两个确认行，一次点击）。
func splitOnly(evs []*evaluation) bool {
	n := 0
	for _, e := range evs {
		if e.required {
			n++
			if e.spec.Scope != ScopeThisAndFuture {
				return false
			}
		}
	}
	return n == 2
}

// ConfirmInfo 是预览响应里的令牌信息（令牌只在这里出现一次）。
type ConfirmInfo struct {
	Token             string    `json:"token"`
	BatchID           string    `json:"batch_id"`
	ExpiresAt         time.Time `json:"expires_at"`
	EarliestConsumeAt time.Time `json:"earliest_consume_at"`
}

// PreviewResult 是预览结果；没有任何事件需要确认时 Confirm 为 nil。
type PreviewResult struct {
	Plans           []Plan       `json:"plans"`
	TotalRecipients int          `json:"total_recipients"`
	Confirm         *ConfirmInfo `json:"confirm,omitempty"`
}

// Preview 计算计划，必要时签发一枚（批量）确认令牌。服务端强制：令牌只存 sha256、绑定会话 / 事件 / 版本 /
// 载荷摘要 / 收件人名单摘要，10 分钟有效、一次性。
func (s *Service) Preview(ctx context.Context, sess Session, specs []ItemSpec) (*PreviewResult, error) {
	if len(specs) == 0 || sess.TenantID <= 0 || sess.MailboxID <= 0 {
		return nil, errWith("INVALID_PARAMS")
	}
	tx, err := s.Pool.MailboxTx(ctx, sess.TenantID, sess.MailboxID)
	if err != nil {
		return nil, wrapInternal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	token, err := s.newToken()
	if err != nil {
		return nil, wrapInternal(err)
	}
	units, err := s.expand(ctx, tx, sess, token, specs, false)
	if err != nil {
		s.obs().Preview(opLabel(specs), "error")
		return nil, err
	}
	evs, err := s.evalUnits(ctx, tx, sess, units, false)
	if err != nil {
		s.obs().Preview(opLabel(specs), "error")
		return nil, err
	}
	res := &PreviewResult{}
	var required []*evaluation
	var link *Link
	for _, e := range evs {
		if e.required {
			required = append(required, e)
			link = e.link
		}
	}
	if len(required) == 0 {
		for _, e := range evs {
			res.Plans = append(res.Plans, e.plan())
		}
		s.obs().Preview(opLabel(specs), "not_required")
		return res, nil
	}
	for _, e := range required {
		if err := s.gateLink(e); err != nil {
			s.obs().Preview(opLabel(specs), "locked")
			return nil, err
		}
	}
	if err := s.previewRate(ctx, tx, sess); err != nil {
		return nil, err
	}
	limits, warnLine, err := s.limitsCheck(ctx, tx, sess, link, required, false)
	if err != nil {
		s.obs().Preview(opLabel(specs), "limited")
		return nil, err
	}
	acks, distinct, err := s.batchAcks(evs, warnLine)
	if err != nil {
		s.obs().Preview(opLabel(specs), "too_large")
		return nil, err
	}
	batch := uuid.New()
	var earliest, expires time.Time
	for _, e := range evs {
		if !e.required {
			continue
		}
		e.acks = acks
		e.limits = limits
		var eventID *int64
		if e.row != nil {
			id := e.row.ID
			eventID = &id
		}
		rid := e.rid
		err = tx.QueryRow(ctx, `INSERT INTO workspace.sync_confirmations(tenant_id, mailbox_id, source_id, batch_id, token_hash, session_hash,
				op, scope, recurrence_id, event_id, event_uid, base_version, payload_digest, recipients_digest, recipient_count,
				sender_mode, significant, ack_flags, earliest_consume_at, expires_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18,
				now() + make_interval(secs => $19), now() + make_interval(secs => $20))
			RETURNING earliest_consume_at, expires_at`,
			sess.TenantID, sess.MailboxID, e.link.ID, batch, rowTokenHash(token, e.uid, rid, e.op), sess.hash(),
			string(e.op), e.scope, rid, eventID, e.uid, e.baseVersion, e.payload, e.recipDigest, len(e.recipients),
			string(e.mode), e.significant, nonNil(acks), TokenMinDwell.Seconds(), TokenTTL.Seconds()).Scan(&earliest, &expires)
		if err != nil {
			return nil, wrapInternal(err)
		}
	}
	s.audit(ctx, tx, sess.TenantID, "sync.scheduling.previewed", "mailbox", sess.MailboxID,
		map[string]any{"events": len(required), "recipients": distinct, "mode": string(required[0].mode)})
	if err := tx.Commit(ctx); err != nil {
		return nil, wrapInternal(err)
	}
	for _, e := range evs {
		res.Plans = append(res.Plans, e.plan())
	}
	res.TotalRecipients = distinct
	res.Confirm = &ConfirmInfo{Token: token, BatchID: batch.String(), ExpiresAt: expires, EarliestConsumeAt: earliest}
	s.obs().Preview(opLabel(specs), "required")
	return res, nil
}

func opLabel(specs []ItemSpec) string {
	if len(specs) == 1 {
		return string(specs[0].Op)
	}
	return "batch"
}

// gateLink 在调度类编辑前检查租户总闸与链路调度锁（DB 守卫的同一组条件，提前给出带原因的 423）。
func (s *Service) gateLink(e *evaluation) error {
	if !e.policy.SchedulingEditEnabled {
		return errWith(synctypes.CodeSyncSchedulingLocked, "reason", "DISABLED")
	}
	if e.link != nil && e.link.SchedLock != "" {
		return errWith(synctypes.CodeSyncSchedulingLocked, "reason", e.link.SchedLock)
	}
	return nil
}

// Ack 是请求体 sync_ack 的服务端视图。ReauthOK 由处理器在校验邮箱密码后置位。
type Ack struct {
	Flags      []string
	TypedCount int
	ReauthOK   bool
}

// ConsumedItem 是已消费令牌的一个单位。
type ConsumedItem struct {
	ConfirmID int64 // 0 = 该单位无需令牌
	UID       string
	Eval      *evaluation
}

// Consumed 是 Consume 的结果；写入必须在同一事务里进行。
type Consumed struct {
	svc     *Service
	Items   []*ConsumedItem
	ToDo    []unit
	Token   string
	Total   int
	Mode    Mode
	session Session
}

// Consume 在调用方事务内消费令牌：锁行 → 复核（会话 / 过期 / 未消费 / 最短停留 / 事件版本 / 载荷摘要 /
// 收件人摘要 / 发送方模式）→ 复核限额 → 标记消费（consumed_txid = txid_current()）。
// 任一失败返回错误，调用方回滚，令牌不被烧掉。
func (s *Service) Consume(ctx context.Context, tx pgx.Tx, sess Session, token string, ack Ack, specs []ItemSpec) (*Consumed, error) {
	if len(specs) == 0 {
		return nil, errWith("INVALID_PARAMS")
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1::text, 0))`,
		"urmail.sched."+itoa(sess.TenantID)+"."+itoa(sess.MailboxID)); err != nil {
		return nil, wrapInternal(err)
	}
	// 令牌即便格式不对也只当作「没有令牌」：428，且不泄露任何信息。
	tokenOK := len(token) == 43
	if tokenOK {
		if _, err := base64.RawURLEncoding.DecodeString(token); err != nil {
			tokenOK = false
		}
	}
	// 无有效令牌时（个人事件 / 仅提醒的写入不需要令牌），新事件 UID 取一枚一次性随机种子，避免不同请求派生出同一个 UID。
	seed := token
	if !tokenOK {
		var serr error
		if seed, serr = s.newToken(); serr != nil {
			return nil, wrapInternal(serr)
		}
	}
	units, err := s.expand(ctx, tx, sess, seed, specs, true)
	if err != nil {
		return nil, err
	}
	evs, err := s.evalUnits(ctx, tx, sess, units, true)
	if err != nil {
		return nil, err
	}
	c := &Consumed{svc: s, Token: token, session: sess, ToDo: units}
	var required []*evaluation
	var link *Link
	for _, e := range evs {
		c.Items = append(c.Items, &ConsumedItem{UID: e.uid, Eval: e})
		if e.required {
			required = append(required, e)
			link = e.link
		}
	}
	if len(required) == 0 {
		// 个人类 thisandfuture：无通知、无二次确认，但仍落配对标记，让引擎保证「先截断、后创建」。
		if err := s.attachSplitPairings(ctx, tx, sess, c); err != nil {
			return nil, err
		}
		return c, nil
	}
	for _, e := range required {
		if err := s.gateLink(e); err != nil {
			s.obs().Confirm("locked")
			return nil, err
		}
	}
	if !tokenOK {
		s.obs().Confirm("missing")
		return nil, errWith(synctypes.CodeSyncConfirmRequired)
	}
	if err := s.cooldown(ctx, tx, sess); err != nil {
		return nil, err
	}
	limits, warnLine, err := s.limitsCheck(ctx, tx, sess, link, required, true)
	if err != nil {
		s.obs().Confirm("limited")
		return nil, err
	}
	acks, distinct, err := s.batchAcks(evs, warnLine)
	if err != nil {
		return nil, err
	}
	c.Total = distinct
	c.Mode = required[0].mode

	type stored struct {
		id                         int64
		sessionHash, payload, reci []byte
		sourceID                   int64
		baseVersion                int64
		eventID                    *int64
		mode                       string
		consumedAt                 *time.Time
		expiresAt, earliest        time.Time
		now                        time.Time
		acks                       []string
	}
	var storedAcks []string
	for i, e := range evs {
		if !e.required {
			continue
		}
		var st stored
		rid := e.rid
		err = tx.QueryRow(ctx, `SELECT id, session_hash, payload_digest, recipients_digest, source_id, base_version, event_id, sender_mode,
				consumed_at, expires_at, earliest_consume_at, now(), ack_flags
			FROM workspace.sync_confirmations
			WHERE token_hash = $1 AND tenant_id = $2 AND mailbox_id = $3 FOR UPDATE`,
			rowTokenHash(token, e.uid, rid, e.op), sess.TenantID, sess.MailboxID).
			Scan(&st.id, &st.sessionHash, &st.payload, &st.reci, &st.sourceID, &st.baseVersion, &st.eventID, &st.mode,
				&st.consumedAt, &st.expiresAt, &st.earliest, &st.now, &st.acks)
		if errors.Is(err, pgx.ErrNoRows) {
			s.obs().Confirm("missing")
			return nil, errWith(synctypes.CodeSyncConfirmRequired)
		}
		if err != nil {
			return nil, wrapInternal(err)
		}
		switch {
		case !bytes.Equal(st.sessionHash, sess.hash()):
			s.obs().Confirm("stale")
			return nil, errWith(synctypes.CodeSyncConfirmStale, "reason", "session")
		case st.consumedAt != nil:
			s.obs().Confirm("used")
			return nil, errWith(synctypes.CodeSyncConfirmUsed)
		case !st.expiresAt.After(st.now):
			s.obs().Confirm("expired")
			return nil, errWith(synctypes.CodeSyncConfirmExpired)
		case st.now.Before(st.earliest):
			s.obs().Confirm("too_early")
			ne := errWith(synctypes.CodeSyncConfirmTooEarly)
			ne.RetryAfter = st.earliest.Sub(st.now)
			return nil, ne
		case st.sourceID != e.link.ID, st.baseVersion != e.baseVersion,
			!bytes.Equal(st.payload, e.payload), !bytes.Equal(st.reci, e.recipDigest), st.mode != string(e.mode):
			s.obs().Confirm("stale")
			return nil, errWith(synctypes.CodeSyncConfirmStale)
		case e.row != nil && (st.eventID == nil || *st.eventID != e.row.ID):
			s.obs().Confirm("stale")
			return nil, errWith(synctypes.CodeSyncConfirmStale)
		}
		c.Items[i].ConfirmID = st.id
		storedAcks = append(storedAcks, st.acks...)
		e.limits = limits
	}
	// 显式确认项：预览时规定的 ∪ 此刻重新计算的。
	need := map[string]bool{}
	for _, a := range storedAcks {
		need[a] = true
	}
	for _, a := range acks {
		need[a] = true
	}
	have := toSet(ack.Flags)
	var missing []string
	for _, a := range []string{AckNoNotification, AckUnverified, AckExternal, AckRetypedCount, AckReauth} {
		if !need[a] {
			continue
		}
		switch a {
		case AckRetypedCount:
			if !have[a] || ack.TypedCount != distinct {
				missing = append(missing, a)
			}
		case AckReauth:
			if !have[a] || !ack.ReauthOK {
				missing = append(missing, a)
			}
		default:
			if !have[a] {
				missing = append(missing, a)
			}
		}
	}
	if len(missing) > 0 {
		s.obs().Confirm("ack_required")
		return nil, errWith(synctypes.CodeSyncConfirmAckNeeded, "required_ack", missing)
	}
	for _, it := range c.Items {
		if it.ConfirmID == 0 {
			continue
		}
		tag, err := tx.Exec(ctx, `UPDATE workspace.sync_confirmations SET consumed_at = now(), consumed_txid = txid_current(),
				ack_flags = $2 WHERE id = $1 AND consumed_at IS NULL`, it.ConfirmID, sortedAcks(need))
		if err != nil {
			return nil, wrapInternal(err)
		}
		if tag.RowsAffected() != 1 {
			s.obs().Confirm("used")
			return nil, errWith(synctypes.CodeSyncConfirmUsed)
		}
	}
	s.obs().Confirm("consumed")
	return c, nil
}

// attachSplitPairings 为个人类（无参会人、无需二次确认）的 thisandfuture 拆分写入配对标记。
//
// 引擎（engine/split.go）靠 sync_confirmations（同 batch_id、scope=thisandfuture、op=update|create）把
// 「旧系列截断」与「新系列创建」两条出站项配对；组织者路径由 Preview 签发的确认令牌承担这一角色，
// 个人类原先不签发令牌，导致两次独立上推、没有顺序保证。这里落的是**已消费**的标记行：
// 空收件人、sender_mode=none、无 notify_plan、无账本——Gate 对 personal / 无计划一律不带 Scheduling，
// 不会发通知；Activate 仍把标记 id 写入 GUC，捕获触发器把它放进出站项 confirm_ids。
func (s *Service) attachSplitPairings(ctx context.Context, tx pgx.Tx, sess Session, c *Consumed) error {
	var need bool
	for _, it := range c.Items {
		if it.Eval != nil && it.Eval.scope == ScopeThisAndFuture && it.Eval.link != nil && !it.Eval.required {
			need = true
			break
		}
	}
	if !need {
		return nil
	}
	batch := uuid.New()
	for i, it := range c.Items {
		e := it.Eval
		if e == nil || e.scope != ScopeThisAndFuture || e.link == nil || e.required {
			continue
		}
		var eventID *int64
		if e.row != nil {
			id := e.row.ID
			eventID = &id
		}
		var id int64
		err := tx.QueryRow(ctx, `INSERT INTO workspace.sync_confirmations(tenant_id, mailbox_id, source_id, batch_id, token_hash, session_hash,
				op, scope, recurrence_id, event_id, event_uid, base_version, payload_digest, recipients_digest, recipient_count,
				sender_mode, significant, ack_flags, earliest_consume_at, expires_at, consumed_at, consumed_txid)
			VALUES ($1, $2, $3, $4, sha256(gen_random_uuid()::text::bytea), $5, $6, $7, $8, $9, $10, $11, '\x00', '\x00', 0,
				'none', false, '{}', now(), now() + interval '10 minutes', now(), txid_current())
			RETURNING id`,
			sess.TenantID, sess.MailboxID, e.link.ID, batch, sess.hash(),
			string(e.op), e.scope, e.rid, eventID, e.uid, e.baseVersion).Scan(&id)
		if err != nil {
			return wrapInternal(err)
		}
		c.Items[i].ConfirmID = id
	}
	return nil
}

func nonNil(l []string) []string {
	if l == nil {
		return []string{}
	}
	return l
}

func sortedAcks(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for _, a := range []string{AckNoNotification, AckUnverified, AckExternal, AckRetypedCount, AckReauth} {
		if set[a] {
			out = append(out, a)
		}
	}
	return out
}

// Activate 在写入某一单位之前把其令牌 ID 放进事务级 GUC（urmail.sync_confirm_id）；无需令牌的单位清空 GUC。
func (c *Consumed) Activate(ctx context.Context, tx pgx.Tx, i int) error {
	v := ""
	if it := c.Items[i]; it.ConfirmID > 0 {
		v = itoa(it.ConfirmID)
	}
	_, err := tx.Exec(ctx, `SELECT set_config($1, $2, true)`, synctypes.GUCSyncConfirm, v)
	return err
}

// Clear 在批量写完之后清空 GUC。
func (c *Consumed) Clear(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `SELECT set_config($1, '', true)`, synctypes.GUCSyncConfirm)
	return err
}

// Required 报告第 i 个单位是否需要令牌。
func (c *Consumed) Required(i int) bool { return c.Items[i].Eval.required }

// UID 返回第 i 个单位的事件 UID（create 为令牌派生的 UID）。
func (c *Consumed) UID(i int) string { return c.Items[i].Eval.uid }

// Units 返回展开后的单位序列（thisandfuture 会展开成两项），供处理器按序写入。
func (c *Consumed) Units() []UnitView {
	out := make([]UnitView, len(c.Items))
	for i, it := range c.Items {
		e := it.Eval
		v := UnitView{Index: i, Op: e.op, Scope: e.scope, RecurrenceID: e.rid, UID: e.uid, Required: e.required, Governed: e.link != nil, Spec: e.spec}
		if e.event != nil {
			ev := *e.event
			v.Event = &ev
		}
		out[i] = v
	}
	return out
}

// UnitView 是写路径需要的只读视图。
type UnitView struct {
	Index        int
	Op           Op
	Scope        string
	RecurrenceID string
	UID          string
	Required     bool
	Governed     bool // 事件落在可写链路上
	Spec         ItemSpec
	Event        *collab.Event
}
