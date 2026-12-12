package sched

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	appcollab "github.com/bushixiucai/urmail/internal/collab"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/domain/collab"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
	"github.com/bushixiucai/urmail/internal/store"
)

// ItemSpec 是一次被评估 / 确认的操作。Event 总是「落地后的完整系列事件」（this / all 的语义由调用方已经应用）；
// thisandfuture 时 Event 是「编辑后的未来系列」，由 expand 拆成截断 + 新建两项。
type ItemSpec struct {
	Op           Op
	EventID      int64
	Version      int64
	CalendarID   int64 // create
	Scope        string
	RecurrenceID string // RFC3339 UTC
	Event        *collab.Event
	PartStat     string
	LedgerID     int64
}

// Recipient 是一位将被通知的收件人。
type Recipient struct {
	Address  string `json:"address"`
	External bool   `json:"external"`
	Cold     bool   `json:"cold"`
	Origin   string `json:"origin"` // existing | added | removed
	Method   string `json:"method"` // REQUEST | UPDATE | CANCEL | REPLY
	hash     [32]byte
}

// Change 是字段级变更摘要。
type Change struct {
	Field string `json:"field"`
	From  string `json:"from,omitempty"`
	To    string `json:"to,omitempty"`
}

// SenderView 是确认框里的「发送方」。
type SenderView struct {
	Kind  string `json:"kind"` // source | mailbox | nobody
	Label string `json:"label,omitempty"`
}

// LimitsView 是限额剩余。
type LimitsView struct {
	DailyRemaining int `json:"daily_remaining"`
	ColdRemaining  int `json:"cold_remaining"`
}

// Plan 是预览给前端的计划（前端以 Required 为准，不自行判断）。
type Plan struct {
	EventID            int64       `json:"event_id,omitempty"`
	Op                 string      `json:"op"`
	Required           bool        `json:"required"`
	Class              string      `json:"class"`
	Mode               Mode        `json:"mode"`
	Sender             SenderView  `json:"sender"`
	Significant        bool        `json:"significant"`
	Scope              string      `json:"scope"`
	RecurrenceID       string      `json:"recurrence_id,omitempty"`
	AffectedInstances  int         `json:"affected_instances"`
	ExistingOverrides  int         `json:"existing_overrides"`
	MessagesPerRecip   int         `json:"messages_per_recipient"`
	Recipients         []Recipient `json:"recipients"`
	RecipientCount     int         `json:"recipient_count"`
	Changes            []Change    `json:"changes"`
	RequiredAck        []string    `json:"required_ack"`
	UndoWindowSeconds  int         `json:"undo_window_seconds"`
	Limits             LimitsView  `json:"limits"`
	Warnings           []string    `json:"warnings"`
	UnverifiedDelivery bool        `json:"-"`
}

// evaluation 是一次评估的内部结果（持有计算摘要所需的全部事实）。
type evaluation struct {
	spec        ItemSpec
	op          Op
	scope       string
	rid         string
	uid         string
	row         *store.MailboxEvents
	link        *Link
	policy      synctypes.Policy
	self        []string
	before      RowFacts
	after       RowFacts
	class       string // 当前行类别（create 取变更后的类别）
	mode        Mode
	senderAddr  string
	recipients  []Recipient
	changes     []Change
	significant bool
	required    bool
	messages    int
	acks        []string
	warnings    []string
	payload     []byte
	recipDigest []byte
	baseVersion int64
	instances   int
	overrides   int
	event       *collab.Event
	undoSeconds int
	coldCount   int
	externalAny bool
	limits      LimitsView
	aliases     []string
	// resend
	ledger *ledgerRow
}

func (e *evaluation) plan() Plan {
	recips := append([]Recipient(nil), e.recipients...)
	p := Plan{
		Op: string(e.op), Required: e.required, Class: e.class, Mode: e.mode, Significant: e.significant, Scope: e.scope,
		RecurrenceID: e.rid, AffectedInstances: e.instances, ExistingOverrides: e.overrides, MessagesPerRecip: e.messages,
		Recipients: recips, RecipientCount: len(recips), Changes: append([]Change{}, e.changes...),
		RequiredAck: append([]string{}, e.acks...), UndoWindowSeconds: e.undoSeconds, Limits: e.limits,
		Warnings: append([]string{}, e.warnings...),
	}
	if e.row != nil {
		p.EventID = e.row.ID
	}
	switch e.mode {
	case ModeServer:
		label := ""
		if e.link != nil {
			label = e.link.Name
		}
		p.Sender = SenderView{Kind: "source", Label: label}
	case ModeClient:
		p.Sender = SenderView{Kind: "mailbox", Label: e.senderAddr}
	default:
		p.Sender = SenderView{Kind: "nobody"}
	}
	return p
}

func parseRID(v string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(v))
	if err != nil {
		return time.Time{}, errWith("INVALID_PARAMS")
	}
	return t.UTC(), nil
}

func normScope(scope string) (string, error) {
	switch scope {
	case "", ScopeAll:
		return ScopeAll, nil
	case ScopeThis, ScopeThisAndFuture:
		return scope, nil
	}
	return "", errWith("INVALID_PARAMS")
}

// domainOf 返回地址的小写域名。
func domainOf(addr string) string {
	if i := strings.LastIndexByte(addr, '@'); i >= 0 {
		return strings.ToLower(addr[i+1:])
	}
	return ""
}

func trunc(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n]) + "…"
}

func fmtTime(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func sortedLower(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, a := range in {
		if n := normAddr(a); n != "" && !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

// canonEvent 把「通知相关列」规范化成稳定字符串（用于摘要与变更比较）。reminders 不属于通知相关列。
func canonEvent(ev collab.Event) string {
	statuses := make([]string, 0, len(ev.AttendeeStatus))
	for a, st := range ev.AttendeeStatus {
		if st == "" || st == collab.PartStatNeedsAction {
			continue
		}
		statuses = append(statuses, normAddr(a)+"="+st)
	}
	sort.Strings(statuses)
	ovs := make([]string, 0, len(ev.Overrides))
	for _, o := range ev.Overrides {
		ovs = append(ovs, fmt.Sprintf("%s|%s|%s|%s|%s|%s|%t|%s|%s", o.RecurrenceID.UTC().Format(time.RFC3339), o.Summary, o.Description,
			o.Location, o.StartsAt.UTC().Format(time.RFC3339), o.EndsAt.UTC().Format(time.RFC3339), o.AllDay, o.Status, o.PartStat))
	}
	sort.Strings(ovs)
	raw, _ := json.Marshal([]any{ev.Summary, ev.Description, ev.Location, fmtTime(ev.StartsAt), fmtTime(ev.EndsAt),
		ev.AllDay, ev.Timezone, ev.RRule, ev.Status, sortedLower(ev.Attendees), statuses, ovs})
	return string(raw)
}

// diffEvents 返回字段级变更与「重要变更」标记（时间 / 地点 / 重复 / 状态 / 实例改期；RFC 5546 §2.1.4）。
func diffEvents(a, b collab.Event) (changes []Change, significant, content bool) {
	add := func(field, from, to string, sig bool) {
		changes = append(changes, Change{Field: field, From: trunc(from, 200), To: trunc(to, 200)})
		if sig {
			significant = true
		}
		if field != "attendees" && field != "partstat" {
			content = true
		}
	}
	if a.Summary != b.Summary {
		add("summary", a.Summary, b.Summary, false)
	}
	if a.Description != b.Description {
		add("description", a.Description, b.Description, false)
	}
	if a.Location != b.Location {
		add("location", a.Location, b.Location, true)
	}
	if !a.StartsAt.Equal(b.StartsAt) {
		add("starts_at", fmtTime(a.StartsAt), fmtTime(b.StartsAt), true)
	}
	if !a.EndsAt.Equal(b.EndsAt) {
		add("ends_at", fmtTime(a.EndsAt), fmtTime(b.EndsAt), true)
	}
	if a.AllDay != b.AllDay {
		add("all_day", fmt.Sprint(a.AllDay), fmt.Sprint(b.AllDay), true)
	}
	if a.Timezone != b.Timezone {
		add("timezone", a.Timezone, b.Timezone, true)
	}
	if a.RRule != b.RRule {
		add("rrule", a.RRule, b.RRule, true)
	}
	if a.Status != b.Status {
		add("status", a.Status, b.Status, true)
	}
	ae, be := sortedLower(a.Attendees), sortedLower(b.Attendees)
	if strings.Join(ae, ",") != strings.Join(be, ",") {
		add("attendees", fmt.Sprint(len(ae)), fmt.Sprint(len(be)), false)
	}
	if overridesCanon(a) != overridesCanon(b) {
		sig := false
		for _, o := range diffOverrides(a, b) {
			if o {
				sig = true
			}
		}
		field := "overrides"
		if onlyPartStatOverrides(a, b) {
			field = "partstat"
		}
		add(field, fmt.Sprint(len(a.Overrides)), fmt.Sprint(len(b.Overrides)), sig && field != "partstat")
	}
	if statusCanon(a) != statusCanon(b) {
		changes = append(changes, Change{Field: "partstat"})
	}
	return
}

func statusCanon(ev collab.Event) string {
	out := make([]string, 0, len(ev.AttendeeStatus))
	for a, st := range ev.AttendeeStatus {
		if st == "" || st == collab.PartStatNeedsAction {
			continue
		}
		out = append(out, normAddr(a)+"="+st)
	}
	sort.Strings(out)
	return strings.Join(out, ",")
}

func overridesCanon(ev collab.Event) string {
	ovs := make([]string, 0, len(ev.Overrides))
	for _, o := range ev.Overrides {
		ovs = append(ovs, fmt.Sprintf("%s|%s|%s|%s|%s|%s|%t|%s|%s", o.RecurrenceID.UTC().Format(time.RFC3339), o.Summary, o.Description,
			o.Location, o.StartsAt.UTC().Format(time.RFC3339), o.EndsAt.UTC().Format(time.RFC3339), o.AllDay, o.Status, o.PartStat))
	}
	sort.Strings(ovs)
	return strings.Join(ovs, "\n")
}

// diffOverrides 对每个发生变化 / 新增 / 消失的覆盖实例返回「是否为重要变更」。
func diffOverrides(a, b collab.Event) []bool {
	am := map[int64]collab.OccurrenceOverride{}
	for _, o := range a.Overrides {
		am[o.RecurrenceID.UnixNano()] = o
	}
	bm := map[int64]collab.OccurrenceOverride{}
	for _, o := range b.Overrides {
		bm[o.RecurrenceID.UnixNano()] = o
	}
	var out []bool
	for k, bo := range bm {
		ao, ok := am[k]
		if !ok {
			out = append(out, bo.Status == "cancelled" || !bo.StartsAt.Equal(bo.RecurrenceID) || bo.Location != "")
			continue
		}
		if ao != bo {
			out = append(out, !ao.StartsAt.Equal(bo.StartsAt) || !ao.EndsAt.Equal(bo.EndsAt) || ao.Location != bo.Location || ao.Status != bo.Status)
		}
	}
	for k := range am {
		if _, ok := bm[k]; !ok {
			out = append(out, true)
		}
	}
	return out
}

func onlyPartStatOverrides(a, b collab.Event) bool {
	strip := func(ev collab.Event) string {
		c := ev
		c.Overrides = nil
		for _, o := range ev.Overrides {
			o.PartStat = ""
			c.Overrides = append(c.Overrides, o)
		}
		return overridesCanon(c)
	}
	return strip(a) == strip(b)
}

// ledgerRow 是 resend 需要的账本行。
type ledgerRow struct {
	ID          int64
	LocalID     int64
	Method      string
	SenderMode  string
	Status      string
	Recipient   [32]byte
	SourceID    int64
	PlannedAt   time.Time
	ConfirmedBy int64
}

// evaluate 读取事件当前行并计算计划。lock=true 时用 FOR UPDATE 读取行（消费路径）。
func (s *Service) evaluate(ctx context.Context, tx pgx.Tx, sess Session, spec ItemSpec, uid string, lock bool) (*evaluation, error) {
	scope, err := normScope(spec.Scope)
	if err != nil {
		return nil, err
	}
	ev := &evaluation{spec: spec, op: spec.Op, scope: scope, uid: uid, messages: 1}
	if scope == ScopeThis || scope == ScopeThisAndFuture {
		rid, rerr := parseRID(spec.RecurrenceID)
		if rerr != nil {
			return nil, rerr
		}
		ev.rid = fmtTime(rid)
	}
	pol, err := s.policy(ctx, tx, sess.TenantID)
	if err != nil {
		return nil, wrapInternal(err)
	}
	ev.policy = pol
	q := db.Queries(tx)

	calID := spec.CalendarID
	if spec.Op != OpCreate {
		var row store.MailboxEvents
		var gerr error
		if lock {
			row, gerr = q.PlatformLockCalendarInvitationEvent(ctx, store.PlatformLockCalendarInvitationEventParams{TenantID: sess.TenantID, MailboxID: sess.MailboxID, ID: spec.EventID})
		} else {
			row, gerr = q.PlatformGetEvent(ctx, store.PlatformGetEventParams{TenantID: sess.TenantID, MailboxID: sess.MailboxID, ID: spec.EventID})
		}
		if errors.Is(gerr, pgx.ErrNoRows) {
			return nil, errWith("EVENT_NOT_FOUND")
		}
		if gerr != nil {
			return nil, wrapInternal(gerr)
		}
		if spec.Op != OpResend && spec.Version != row.Version {
			return nil, errWith("EVENT_CONFLICT")
		}
		ev.row = &row
		ev.uid = row.Uid
		ev.baseVersion = row.Version
		calID = row.CalendarID
	} else {
		ev.baseVersion = 0
		if uid == "" {
			return nil, errWith("INVALID_PARAMS")
		}
	}
	link, _, err := writableLinkForCalendar(ctx, tx, sess.TenantID, sess.MailboxID, calID)
	if err != nil {
		return nil, wrapInternal(err)
	}
	ev.link = link
	if link == nil {
		return ev, nil // 普通集合：不受调度确认约束
	}

	var aliases []string
	if s.Aliases != nil {
		if aliases, err = s.Aliases(ctx, sess.TenantID, sess.MailboxID); err != nil {
			return nil, wrapInternal(err)
		}
	}
	ev.aliases = aliases
	ev.self = selfSet(sess.Address, aliases, link)

	switch spec.Op {
	case OpCreate:
		err = s.evalCreate(ev)
	case OpUpdate:
		err = s.evalUpdate(ctx, tx, ev)
	case OpDelete:
		err = s.evalDelete(ctx, tx, ev)
	case OpRSVP:
		err = s.evalRSVP(ctx, tx, ev)
	case OpResend:
		err = s.evalResend(ctx, tx, sess, ev)
	default:
		err = errWith("INVALID_PARAMS")
	}
	if err != nil {
		return nil, err
	}
	if !ev.required {
		ev.acks = nil
		return ev, nil
	}
	if err := s.finishRecipients(ctx, tx, sess, ev); err != nil {
		return nil, err
	}
	if err := s.decideMode(ctx, sess, ev); err != nil {
		return nil, err
	}
	s.computeAcks(ev)
	ev.payload, ev.recipDigest = s.digests(ev)
	return ev, nil
}

func eventOf(spec ItemSpec) (collab.Event, error) {
	if spec.Event == nil {
		return collab.Event{}, errWith("INVALID_PARAMS")
	}
	norm, err := collab.NormalizeEvent(*spec.Event)
	if err != nil {
		return collab.Event{}, errWith("INVALID_PARAMS")
	}
	return norm, nil
}

func rowEvent(row *store.MailboxEvents) (collab.Event, error) {
	before, _, err := appcollab.EventFromRow(*row)
	if err != nil {
		return collab.Event{}, errWith("CALENDAR_UNAVAILABLE")
	}
	return before, nil
}

func (s *Service) rowFacts(row *store.MailboxEvents, ev collab.Event) RowFacts {
	return RowFacts{Organizer: row.Organizer, Attendees: sortedLower(ev.Attendees), Overrides: len(ev.Overrides)}
}

// lockFor 在「会触达他人的内容变更」时返回应拒绝的锁因（映射锁 / 行锁 / 变更后的行锁）。
func lockError(reason string) *Error {
	return errWith(synctypes.CodeSyncItemLocked, "lock_reason", reason)
}

func (s *Service) evalCreate(ev *evaluation) error {
	after, err := eventOf(ev.spec)
	if err != nil {
		return err
	}
	ev.event = &after
	ev.after = RowFacts{Attendees: sortedLower(after.Attendees), Overrides: len(after.Overrides)}
	cls := ClassifyRow(ev.after, ev.self)
	ev.class = cls.Class
	if cls.OthersCount == 0 {
		return nil // 个人事件
	}
	if cls.LockReason != "" && cls.LockReason != LockForeign {
		return lockError(cls.LockReason)
	}
	ev.required = true
	ev.significant = true
	ev.changes = []Change{{Field: "create"}}
	ev.undoSeconds = ev.policy.NotifyGraceSeconds
	for _, a := range Participants(ev.after, ev.self) {
		ev.recipients = append(ev.recipients, Recipient{Address: a, Origin: "added", Method: "REQUEST"})
	}
	ev.baseVersion = 0
	return nil
}

func (s *Service) evalUpdate(ctx context.Context, tx pgx.Tx, ev *evaluation) error {
	before, err := rowEvent(ev.row)
	if err != nil {
		return err
	}
	after, err := eventOf(ev.spec)
	if err != nil {
		return err
	}
	ev.event = &after
	ev.before = s.rowFacts(ev.row, before)
	ev.after = RowFacts{Organizer: ev.row.Organizer, Attendees: sortedLower(after.Attendees), Overrides: len(after.Overrides)}
	bcls := ClassifyRow(ev.before, ev.self)
	acls := ClassifyRow(ev.after, ev.self)
	ev.class = bcls.Class
	ev.overrides = len(before.Overrides)
	if before.RRule != "" {
		ev.instances = countInstances(before)
	}
	changes, significant, content := diffEvents(before, after)
	ev.changes, ev.significant = changes, significant
	if bcls.OthersCount == 0 {
		ev.class = acls.Class
	}
	// 相关变更 = 会影响调度的变化（提醒不算；本人 PARTSTAT 之外的任何内容变化都算）
	notifChanged := canonEvent(before) != canonEvent(after)
	hasParticipants := bcls.OthersCount > 0 || acls.OthersCount > 0
	if !hasParticipants || !notifChanged {
		return nil
	}
	mapLock, err := mappingLock(ctx, tx, ev.link.ID, ev.row.ID)
	if err != nil {
		return wrapInternal(err)
	}
	lock := firstLock(mapLock, bcls.LockReason, acls.LockReason)
	if bcls.Class == ClassForeign {
		lock = firstLock(lock, LockForeign)
	}
	if bcls.Class == ClassAttendee {
		// 参会人类事件除本人 PARTSTAT（走 rsvp）与提醒外只读。
		return lockError("ATTENDEE")
	}
	if lock != "" {
		return lockError(lock)
	}
	ev.required = true
	ev.undoSeconds = ev.policy.NotifyGraceSeconds
	cancelledNow := after.Status == "cancelled" && before.Status != "cancelled"
	bp, ap := Participants(ev.before, ev.self), Participants(ev.after, ev.self)
	bset, aset := toSet(bp), toSet(ap)
	switch {
	case cancelledNow:
		for _, a := range union(bp, ap) {
			ev.recipients = append(ev.recipients, Recipient{Address: a, Origin: originOf(a, bset, aset), Method: "CANCEL"})
		}
	default:
		for _, a := range ap {
			switch {
			case !bset[a]:
				ev.recipients = append(ev.recipients, Recipient{Address: a, Origin: "added", Method: "REQUEST"})
			case content:
				ev.recipients = append(ev.recipients, Recipient{Address: a, Origin: "existing", Method: "UPDATE"})
			}
		}
		for _, a := range bp {
			if !aset[a] {
				ev.recipients = append(ev.recipients, Recipient{Address: a, Origin: "removed", Method: "CANCEL"})
			}
		}
	}
	if ev.scope == ScopeThis && ev.rid == "" {
		return errWith("INVALID_PARAMS")
	}
	return nil
}

func (s *Service) evalDelete(ctx context.Context, tx pgx.Tx, ev *evaluation) error {
	before, err := rowEvent(ev.row)
	if err != nil {
		return err
	}
	ev.before = s.rowFacts(ev.row, before)
	ev.after = ev.before
	bcls := ClassifyRow(ev.before, ev.self)
	ev.class = bcls.Class
	ev.overrides = len(before.Overrides)
	if before.RRule != "" {
		ev.instances = countInstances(before)
	}
	if ev.scope == ScopeThisAndFuture {
		return errWith(synctypes.CodeSyncScopeUnsupported)
	}
	if ev.scope == ScopeThis {
		// 单个实例删除 = 写覆盖（取消）；落地事件由调用方给出
		after, aerr := eventOf(ev.spec)
		if aerr != nil {
			return aerr
		}
		ev.event = &after
		ev.changes, ev.significant, _ = diffEvents(before, after)
		ev.significant = true
	} else {
		ev.changes = []Change{{Field: "delete"}}
		ev.significant = true
	}
	if bcls.OthersCount == 0 {
		return nil
	}
	mapLock, err := mappingLock(ctx, tx, ev.link.ID, ev.row.ID)
	if err != nil {
		return wrapInternal(err)
	}
	ev.undoSeconds = ev.policy.DeleteGraceSeconds
	if ev.scope == ScopeThis {
		ev.undoSeconds = ev.policy.NotifyGraceSeconds
	}
	switch bcls.Class {
	case ClassForeign:
		return lockError(LockForeign)
	case ClassAttendee:
		if ev.scope == ScopeThis {
			return errWith(synctypes.CodeSyncScopeUnsupported) // 参会人单实例只支持 PARTSTAT（走 rsvp）
		}
		if l := firstLock(mapLock, bcls.LockReason); l != "" {
			return lockError(l)
		}
		ev.required = true
		ev.recipients = []Recipient{{Address: normAddr(ev.row.Organizer), Origin: "existing", Method: "REPLY"}}
		return nil
	}
	if l := firstLock(mapLock, bcls.LockReason); l != "" {
		return lockError(l)
	}
	ev.required = true
	method := "CANCEL"
	if ev.scope == ScopeThis {
		method = "UPDATE"
	}
	for _, a := range Participants(ev.before, ev.self) {
		ev.recipients = append(ev.recipients, Recipient{Address: a, Origin: "existing", Method: method})
	}
	return nil
}

func (s *Service) evalRSVP(ctx context.Context, tx pgx.Tx, ev *evaluation) error {
	before, err := rowEvent(ev.row)
	if err != nil {
		return err
	}
	ev.before = s.rowFacts(ev.row, before)
	ev.after = ev.before
	cls := ClassifyRow(ev.before, ev.self)
	ev.class = cls.Class
	ps := strings.ToLower(strings.TrimSpace(ev.spec.PartStat))
	if !collab.ValidPartStat(ps) || ps == collab.PartStatNeedsAction {
		return errWith("INVALID_PARAMS")
	}
	if ev.scope == ScopeThisAndFuture {
		return errWith(synctypes.CodeSyncScopeUnsupported)
	}
	if ev.scope == ScopeThis && before.RRule == "" {
		return errWith(synctypes.CodeSyncScopeUnsupported)
	}
	ev.overrides = len(before.Overrides)
	if before.RRule != "" {
		ev.instances = countInstances(before)
	}
	switch cls.Class {
	case ClassAttendee:
	case ClassForeign:
		return lockError(LockForeign)
	default:
		return errWith(synctypes.CodeSyncScopeUnsupported)
	}
	mapLock, err := mappingLock(ctx, tx, ev.link.ID, ev.row.ID)
	if err != nil {
		return wrapInternal(err)
	}
	if l := firstLock(mapLock, cls.LockReason); l != "" {
		return lockError(l)
	}
	after, err := eventOf(ev.spec)
	if err != nil {
		return err
	}
	ev.event = &after
	ev.changes = []Change{{Field: "partstat", To: ps}}
	ev.significant = false
	ev.required = true
	ev.undoSeconds = ev.policy.NotifyGraceSeconds
	org := normAddr(ev.row.Organizer)
	if org == "" {
		return errWith(synctypes.CodeSyncScopeUnsupported)
	}
	ev.recipients = []Recipient{{Address: org, Origin: "existing", Method: "REPLY"}}
	return nil
}

func (s *Service) evalResend(ctx context.Context, tx pgx.Tx, sess Session, ev *evaluation) error {
	lr, _, err := loadLedger(ctx, tx, sess, ev.spec.LedgerID)
	if err != nil {
		return err
	}
	if lr == nil || lr.LocalID != ev.row.ID {
		return errWith("EVENT_NOT_FOUND")
	}
	if lr.SenderMode == string(ModeServer) {
		return errWith(synctypes.CodeSyncSchedulingManaged) // 上游服务器负责发送，urMail 不重发
	}
	if lr.SenderMode != string(ModeClient) || (lr.Status != "failed" && lr.Status != "uncertain") {
		return errWith(synctypes.CodeSyncScopeUnsupported)
	}
	ev.ledger = lr
	before, err := rowEvent(ev.row)
	if err != nil {
		return err
	}
	ev.before = s.rowFacts(ev.row, before)
	ev.after = ev.before
	cls := ClassifyRow(ev.before, ev.self)
	ev.class = cls.Class
	// 收件人只从账本哈希反推到当前名单里的一个地址；找不到 ⇒ 名单已变，不可重发。
	var candidates []string
	switch lr.Method {
	case "REPLY":
		candidates = []string{normAddr(ev.row.Organizer)}
	default:
		candidates = Participants(ev.before, ev.self)
		if before.Status == "cancelled" || ev.row.DeletedAt != 0 {
			candidates = Participants(ev.before, ev.self)
		}
	}
	var addr string
	for _, c := range candidates {
		if c != "" && s.hashT(sess.TenantID, c) == lr.Recipient {
			addr = c
		}
	}
	if addr == "" {
		return errWith(synctypes.CodeSyncConfirmStale)
	}
	ev.required = true
	ev.significant = false
	ev.undoSeconds = 0
	ev.changes = []Change{{Field: "resend"}}
	method := lr.Method
	ev.recipients = []Recipient{{Address: addr, Origin: "existing", Method: method}}
	return nil
}

func countInstances(ev collab.Event) int {
	end := ev.StartsAt.AddDate(2, 0, 0)
	list, err := collab.ExpandInstances(ev, ev.StartsAt, end)
	if err != nil {
		return 0
	}
	return len(list)
}

func toSet(in []string) map[string]bool {
	m := make(map[string]bool, len(in))
	for _, a := range in {
		m[a] = true
	}
	return m
}

func union(a, b []string) []string {
	m := toSet(a)
	for _, x := range b {
		m[x] = true
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func originOf(a string, before, after map[string]bool) string {
	switch {
	case before[a] && after[a]:
		return "existing"
	case after[a]:
		return "added"
	default:
		return "removed"
	}
}
