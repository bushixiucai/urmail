package handlers

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	appcollab "github.com/bushixiucai/urmail/internal/collab"
	"github.com/bushixiucai/urmail/internal/domain/collab"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/sched"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
	"github.com/bushixiucai/urmail/internal/store"
)

// 本文件是 MailboxCalendarHandler 的调度接管钩子：h.Sched 非空且目标日历被可写链路覆盖时，
// 原端点的写入改走 sched.Service.Apply（令牌消费 + 写入 + 账本同事务）；其余情况钩子返回 false，沿用既有逻辑。

// normalizeEventRequest 与 eventFrom 同一规则，但不写响应（预览与落地必须得到同一个规范化事件）。
func normalizeEventRequest(req eventRequest) (collab.Event, error) {
	start, err := time.Parse(time.RFC3339, req.StartsAt)
	if err != nil {
		return collab.Event{}, sched.NewError("INVALID_PARAMS")
	}
	end, err := time.Parse(time.RFC3339, req.EndsAt)
	if err != nil {
		return collab.Event{}, sched.NewError("INVALID_PARAMS")
	}
	event, err := collab.NormalizeEvent(collab.Event{
		Summary: req.Summary, Description: req.Description, Location: req.Location,
		StartsAt: start, EndsAt: end, AllDay: req.AllDay, Timezone: req.Timezone,
		ReminderMinutes: req.Reminders, RRule: req.RRule, Status: req.Status, RecurrenceID: req.RecurrenceID, Overrides: req.Overrides,
		Attendees: req.Attendees, AttendeeStatus: req.AttendeeStatus,
	})
	if err != nil {
		return collab.Event{}, sched.NewError("INVALID_PARAMS")
	}
	return event, nil
}

// requestFromEvent 把存量事件还原成请求形状，预览的 changes 在其上覆盖（只覆盖出现的键）。
func requestFromEvent(row store.MailboxEvents, ev collab.Event) eventRequest {
	return eventRequest{
		Reminders: ev.ReminderMinutes, Overrides: ev.Overrides, Version: row.Version,
		Summary: ev.Summary, Description: ev.Description, Location: ev.Location,
		StartsAt: ev.StartsAt.UTC().Format(time.RFC3339), EndsAt: ev.EndsAt.UTC().Format(time.RFC3339),
		AllDay: ev.AllDay, Timezone: ev.Timezone, RRule: ev.RRule, Status: ev.Status,
		Attendees: ev.Attendees, AttendeeStatus: ev.AttendeeStatus,
	}
}

// schedScope 规范化范围与实例标识：有 recurrence_id 且未指明范围 ⇒ this（沿用既有语义）；否则 all。
func schedScope(scope, rid string) (string, string, error) {
	scope = strings.ToLower(strings.TrimSpace(scope))
	rid = strings.TrimSpace(rid)
	if scope == "" {
		scope = sched.ScopeAll
		if rid != "" {
			scope = sched.ScopeThis
		}
	}
	switch scope {
	case sched.ScopeAll:
		return scope, "", nil
	case sched.ScopeThis, sched.ScopeThisAndFuture:
		stamp, err := time.Parse(time.RFC3339, rid)
		if err != nil {
			return "", "", sched.NewError("INVALID_PARAMS")
		}
		return scope, stamp.UTC().Format(time.RFC3339), nil
	}
	return "", "", sched.NewError("INVALID_PARAMS")
}

// applyOccurrence 在系列上写一条实例覆盖：child 为改后的实例；cancel 取消该实例；partstat 只改本人对该实例的应答。
func applyOccurrence(master collab.Event, stamp time.Time, child collab.Event, partstat string, cancel bool) (collab.Event, error) {
	if master.RRule == "" {
		return master, collab.ErrInvalidEvent
	}
	var prev *collab.OccurrenceOverride
	next := make([]collab.OccurrenceOverride, 0, len(master.Overrides)+1)
	for _, o := range master.Overrides {
		if o.RecurrenceID.Equal(stamp) {
			cp := o
			prev = &cp
			continue
		}
		next = append(next, o)
	}
	var ov collab.OccurrenceOverride
	switch {
	case prev != nil && partstat != "" && !cancel:
		ov = *prev
	default:
		base := child
		if cancel || base.Summary == "" {
			base = collab.InstanceAt(master, stamp)
			if cancel {
				base.Status = "cancelled" //nolint:misspell // RFC 5545 STATUS spelling.
			}
		}
		ov = collab.OccurrenceOverride{RecurrenceID: stamp, Summary: base.Summary, Description: base.Description, Location: base.Location,
			StartsAt: base.StartsAt, EndsAt: base.EndsAt, AllDay: base.AllDay, Status: base.Status}
		if prev != nil {
			ov.PartStat = prev.PartStat
		}
	}
	if partstat != "" {
		ov.PartStat = partstat
	}
	next = append(next, ov)
	master.Overrides = next
	return collab.NormalizeEvent(master)
}

func rowOf(c *gin.Context, h MailboxCalendarHandler, sess sched.Session, id int64) (store.MailboxEvents, error) {
	return h.Service.Q.PlatformGetEvent(platformCtx(c), store.PlatformGetEventParams{TenantID: sess.TenantID, MailboxID: sess.MailboxID, ID: id})
}

func schedEventNotFound(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return sched.NewError("EVENT_NOT_FOUND")
	}
	return sched.NewError("CALENDAR_UNAVAILABLE")
}

// schedUpdateSpec 构造更新单位：event 是按请求体规范化后的事件。
func schedUpdateSpec(row store.MailboxEvents, version int64, event collab.Event, scope, rid string) (sched.ItemSpec, error) {
	spec := sched.ItemSpec{Op: sched.OpUpdate, EventID: row.ID, Version: version, Scope: scope, RecurrenceID: rid}
	switch scope {
	case sched.ScopeThis:
		master, _, err := appcollab.EventFromRow(row)
		if err != nil {
			return spec, sched.NewError("CALENDAR_UNAVAILABLE")
		}
		stamp, _ := time.Parse(time.RFC3339, rid)
		full, err := applyOccurrence(master, stamp, event, "", false)
		if err != nil {
			return spec, sched.NewError("INVALID_PARAMS")
		}
		spec.Event = &full
	case sched.ScopeThisAndFuture:
		spec.Event = &event
	default:
		event = preserveAttendeeStatuses(event, row.Attendees)
		spec.Event = &event
	}
	return spec, nil
}

func schedDeleteSpec(row store.MailboxEvents, version int64, scope, rid string) (sched.ItemSpec, error) {
	spec := sched.ItemSpec{Op: sched.OpDelete, EventID: row.ID, Version: version, Scope: scope, RecurrenceID: rid}
	if scope == sched.ScopeThis {
		master, _, err := appcollab.EventFromRow(row)
		if err != nil {
			return spec, sched.NewError("CALENDAR_UNAVAILABLE")
		}
		stamp, _ := time.Parse(time.RFC3339, rid)
		full, err := applyOccurrence(master, stamp, collab.Event{}, "", true)
		if err != nil {
			return spec, sched.NewError("INVALID_PARAMS")
		}
		spec.Event = &full
	}
	return spec, nil
}

func schedRSVPSpec(row store.MailboxEvents, self, partstat, scope, rid string) (sched.ItemSpec, error) {
	ps := strings.ToLower(strings.TrimSpace(partstat))
	switch ps {
	case collab.PartStatAccepted, collab.PartStatTentative, collab.PartStatDeclined:
	default:
		return sched.ItemSpec{}, sched.NewError("INVALID_PARAMS")
	}
	spec := sched.ItemSpec{Op: sched.OpRSVP, EventID: row.ID, Version: row.Version, Scope: scope, RecurrenceID: rid, PartStat: ps}
	event, _, err := appcollab.EventFromRow(row)
	if err != nil {
		return spec, sched.NewError("CALENDAR_UNAVAILABLE")
	}
	if scope == sched.ScopeThis && event.RRule != "" {
		stamp, _ := time.Parse(time.RFC3339, rid)
		if event, err = applyOccurrence(event, stamp, collab.Event{}, ps, false); err != nil {
			return spec, sched.NewError("INVALID_PARAMS")
		}
	} else if scope != sched.ScopeThis {
		addr := strings.ToLower(strings.TrimSpace(self))
		if addr != "" {
			found := false
			for _, a := range event.Attendees {
				if strings.EqualFold(a, addr) {
					found = true
					break
				}
			}
			if !found {
				event.Attendees = append(event.Attendees, addr)
			}
			if event.AttendeeStatus == nil {
				event.AttendeeStatus = map[string]string{}
			}
			event.AttendeeStatus[addr] = ps
		}
	}
	spec.Event = &event
	return spec, nil
}

// schedSpecFor 把一个预览 / 批量条目转成确认单位（预览与落地共用同一套构造逻辑，保证摘要一致）。
func (h MailboxCalendarHandler) schedSpecFor(c *gin.Context, sess sched.Session, id int64, body syncPreviewRequest) (sched.ItemSpec, error) {
	op := strings.ToLower(strings.TrimSpace(body.Op))
	if op == "create" {
		var req eventRequest
		if len(body.Event) == 0 || json.Unmarshal(body.Event, &req) != nil {
			return sched.ItemSpec{}, sched.NewError("INVALID_PARAMS")
		}
		event, err := normalizeEventRequest(req)
		if err != nil {
			return sched.ItemSpec{}, err
		}
		calID := body.CalendarID
		if calID == 0 {
			calID = req.CalendarID
		}
		p := appcollab.Principal{TenantID: sess.TenantID, MailboxID: sess.MailboxID}
		cal, status, code := h.resolveTargetCalendar(platformCtx(c), p, calID, event.Timezone)
		if code != "" {
			if status == http.StatusNotFound {
				return sched.ItemSpec{}, sched.NewError("CALENDAR_NOT_FOUND")
			}
			return sched.ItemSpec{}, sched.NewError("CALENDAR_UNAVAILABLE")
		}
		return sched.ItemSpec{Op: sched.OpCreate, CalendarID: cal.ID, Event: &event}, nil
	}
	if id <= 0 {
		return sched.ItemSpec{}, sched.NewError("INVALID_PARAMS")
	}
	if op == "resend" {
		spec, err := h.Sched.ResendSpec(platformCtx(c), sess, body.LedgerID)
		if err != nil {
			return sched.ItemSpec{}, err
		}
		if spec.EventID != id {
			return sched.ItemSpec{}, sched.NewError("EVENT_NOT_FOUND")
		}
		return spec, nil
	}
	row, err := rowOf(c, h, sess, id)
	if err != nil {
		return sched.ItemSpec{}, schedEventNotFound(err)
	}
	scope, rid, err := schedScope(body.Scope, body.RecurrenceID)
	if err != nil {
		return sched.ItemSpec{}, err
	}
	switch op {
	case "update":
		if body.Version <= 0 {
			return sched.ItemSpec{}, sched.NewError("INVALID_PARAMS")
		}
		current, _, derr := appcollab.EventFromRow(row)
		if derr != nil {
			return sched.ItemSpec{}, sched.NewError("CALENDAR_UNAVAILABLE")
		}
		req := requestFromEvent(row, current)
		if len(body.Changes) > 0 && json.Unmarshal(body.Changes, &req) != nil {
			return sched.ItemSpec{}, sched.NewError("INVALID_PARAMS")
		}
		if scope == sched.ScopeThisAndFuture {
			// 拆分后的新系列由服务端按原覆盖 / 例外迁移；编辑结果本身不带覆盖。
			req.Overrides = nil
		}
		event, nerr := normalizeEventRequest(req)
		if nerr != nil {
			return sched.ItemSpec{}, nerr
		}
		return schedUpdateSpec(row, body.Version, event, scope, rid)
	case "delete":
		if body.Version <= 0 {
			return sched.ItemSpec{}, sched.NewError("INVALID_PARAMS")
		}
		return schedDeleteSpec(row, body.Version, scope, rid)
	case "rsvp":
		return schedRSVPSpec(row, sess.Address, body.PartStat, scope, rid)
	}
	return sched.ItemSpec{}, sched.NewError("INVALID_PARAMS")
}

// schedGoverned 报告日历是否受调度确认约束；出错时已写响应并返回 ok=false。
func (h MailboxCalendarHandler) schedGoverned(c *gin.Context, sess sched.Session, calendarID int64) (governed, ok bool) {
	if !h.schedEnabled() {
		return false, true
	}
	g, err := h.Sched.Governed(platformCtx(c), sess.TenantID, sess.MailboxID, calendarID)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "CALENDAR_UNAVAILABLE")
		return false, false
	}
	return g, true
}

func (h MailboxCalendarHandler) schedViewOf(c *gin.Context, row store.MailboxEvents) (calendarEventView, bool) {
	view, err := formatEventRow(row)
	if err != nil {
		authError(c, http.StatusBadGateway, "CALENDAR_UNAVAILABLE")
		return calendarEventView{}, false
	}
	one := []calendarEventView{view}
	h.attachEventSync(c, one)
	return one[0], true
}

// attachEventSync 给被可写链路覆盖的日历上的事件附上 sync{class, lock_reason, link_id, writable}。
// 尽力而为：调度服务未启用、会话缺失或查询失败时一律不附（响应与旧版本一致），不影响读取本身。
func (h MailboxCalendarHandler) attachEventSync(c *gin.Context, views []calendarEventView) {
	if !h.schedEnabled() || len(views) == 0 {
		return
	}
	s, ok := middleware.GetMailboxSession(c)
	if !ok || s.TenantID <= 0 || s.MailboxID <= 0 {
		return
	}
	sess := sched.Session{TenantID: s.TenantID, MailboxID: s.MailboxID, Address: s.Address, TokenHash: s.TokenHash}
	facts := make([]sched.EventFact, 0, len(views))
	for _, v := range views {
		emails := make([]string, 0, len(v.Attendees))
		for _, a := range v.Attendees {
			emails = append(emails, a.Email)
		}
		facts = append(facts, sched.EventFact{ID: v.ID, CalendarID: v.CalendarID,
			Facts: sched.FactsOf(v.Organizer, emails, len(v.RecurrenceOverrides))})
	}
	blocks, err := h.Sched.EventSyncBlocks(platformCtx(c), sess, facts)
	if err != nil || len(blocks) == 0 {
		return
	}
	for i := range views {
		if b, found := blocks[views[i].ID]; found {
			views[i].Sync = &b
		}
	}
}

func (h MailboxCalendarHandler) schedPublish(c *gin.Context, name string, row store.MailboxEvents) {
	publishBestEffortWorkspaceEvent(c.Request.Context(), h.EventPublisher, h.Pool, row.TenantID, name, map[string]any{
		"tenant_id": row.TenantID, "mailbox_id": row.MailboxID, "calendar_id": row.CalendarID,
		"event_id": row.ID, "uid": row.Uid, "summary": row.Summary, "version": row.Version,
	})
}

// schedCreate 接管被可写链路覆盖的日历上的创建；返回 true 表示已处理（响应已写）。
func (h MailboxCalendarHandler) schedCreate(c *gin.Context, _ appcollab.Principal, calendarID int64, req eventRequest, event collab.Event) bool {
	if !h.schedEnabled() {
		return false
	}
	sess, ok := schedSessionOf(c)
	if !ok {
		return true
	}
	governed, ok := h.schedGoverned(c, sess, calendarID)
	if !ok {
		return true
	}
	if !governed {
		return false
	}
	res, ok := h.schedLand(c, sess, req.SyncAck, []sched.ItemSpec{{Op: sched.OpCreate, CalendarID: calendarID, Event: &event}})
	if !ok {
		return true
	}
	row := res.Units[0].Row
	view, ok := h.schedViewOf(c, row)
	if !ok {
		return true
	}
	h.schedPublish(c, "calendar.event.created.v1", row)
	first, _ := schedNotifications(res)
	c.JSON(http.StatusCreated, schedEventResponse{calendarEventView: view, Notification: first})
	return true
}

// schedUpdate 接管被可写链路覆盖的日历上的更新（含 this / all / thisandfuture）。
func (h MailboxCalendarHandler) schedUpdate(c *gin.Context, _ appcollab.Principal, id int64, req eventRequest, event collab.Event) bool {
	if !h.schedEnabled() {
		return false
	}
	sess, ok := schedSessionOf(c)
	if !ok {
		return true
	}
	row, err := rowOf(c, h, sess, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false // 既有逻辑返回 409 EVENT_CONFLICT
	}
	if err != nil {
		authError(c, http.StatusBadGateway, "CALENDAR_UNAVAILABLE")
		return true
	}
	if req.CalendarID > 0 && req.CalendarID != row.CalendarID {
		return false // 跨日历移动沿用既有路径（数据库守卫仍然兜底）
	}
	governed, ok := h.schedGoverned(c, sess, row.CalendarID)
	if !ok {
		return true
	}
	if !governed {
		return false
	}
	scope, rid, err := schedScope(req.Scope, req.RecurrenceID)
	if err != nil {
		writeSchedError(c, err)
		return true
	}
	spec, err := schedUpdateSpec(row, req.Version, event, scope, rid)
	if err != nil {
		writeSchedError(c, err)
		return true
	}
	res, ok := h.schedLand(c, sess, req.SyncAck, []sched.ItemSpec{spec})
	if !ok {
		return true
	}
	out := res.Units[0].Row
	view, ok := h.schedViewOf(c, out)
	if !ok {
		return true
	}
	h.schedPublish(c, "calendar.event.updated.v1", out)
	resp := schedEventResponse{calendarEventView: view}
	resp.Notification, resp.Notifications = schedNotifications(res)
	if len(res.Units) > 1 {
		if nv, vok := h.schedViewOf(c, res.Units[1].Row); vok {
			resp.NewEvent = &nv
		} else {
			return true
		}
	}
	c.JSON(http.StatusOK, resp)
	return true
}

// schedDelete 接管被可写链路覆盖的日历上的删除（this / all；thisandfuture 由服务端返回 SYNC_SCOPE_UNSUPPORTED）。
func (h MailboxCalendarHandler) schedDelete(c *gin.Context, _ appcollab.Principal, id, version int64) bool {
	if !h.schedEnabled() {
		return false
	}
	sess, ok := schedSessionOf(c)
	if !ok {
		return true
	}
	row, err := rowOf(c, h, sess, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false
	}
	if err != nil {
		authError(c, http.StatusBadGateway, "CALENDAR_UNAVAILABLE")
		return true
	}
	governed, ok := h.schedGoverned(c, sess, row.CalendarID)
	if !ok {
		return true
	}
	if !governed {
		return false
	}
	var body struct {
		SyncAck *syncAckBody `json:"sync_ack"`
		Scope   string       `json:"scope"`
	}
	if c.Request.ContentLength != 0 {
		raw, rerr := io.ReadAll(io.LimitReader(c.Request.Body, maxSyncAckBodyBytes+1))
		if rerr != nil || len(raw) > maxSyncAckBodyBytes || (len(raw) > 0 && json.Unmarshal(raw, &body) != nil) {
			authError(c, http.StatusBadRequest, "INVALID_PARAMS")
			return true
		}
	}
	scopeIn := c.Query("scope")
	if scopeIn == "" {
		scopeIn = body.Scope
	}
	scope, rid, err := schedScope(scopeIn, c.Query("recurrence_id"))
	if err != nil {
		writeSchedError(c, err)
		return true
	}
	spec, err := schedDeleteSpec(row, version, scope, rid)
	if err != nil {
		writeSchedError(c, err)
		return true
	}
	res, ok := h.schedLand(c, sess, body.SyncAck, []sched.ItemSpec{spec})
	if !ok {
		return true
	}
	out := gin.H{"deleted": true}
	if scope == sched.ScopeThis {
		out["series_preserved"] = true
	}
	if n, _ := schedNotifications(res); n != nil {
		out["notification"] = n
	}
	// 撤销入口（成员 10 分钟内可撤销删除）：整条删除才有出站「删除」项；「仅此一次」是系列更新，无独立撤销。
	if scope != sched.ScopeThis {
		if u, uerr := h.Sched.DeleteUndo(platformCtx(c), sess.TenantID, sess.MailboxID, id); uerr == nil && u != nil {
			out["outbox_id"] = u.OutboxID
			if u.UndoUntil != nil {
				out["undo_until"] = u.UndoUntil
			}
		}
	}
	c.JSON(http.StatusOK, out)
	return true
}

// schedRSVP 接管被可写链路覆盖的日历上的 RSVP（参会人类事件的本人应答 / 单实例应答）。
func (h MailboxCalendarHandler) schedRSVP(c *gin.Context, _ appcollab.Principal, id int64, partstat, scopeIn, ridIn string, ack *syncAckBody) bool {
	if !h.schedEnabled() {
		return false
	}
	sess, ok := schedSessionOf(c)
	if !ok {
		return true
	}
	row, err := rowOf(c, h, sess, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false
	}
	if err != nil {
		authError(c, http.StatusBadGateway, "CALENDAR_UNAVAILABLE")
		return true
	}
	governed, ok := h.schedGoverned(c, sess, row.CalendarID)
	if !ok {
		return true
	}
	if !governed {
		return false
	}
	scope, rid, err := schedScope(scopeIn, ridIn)
	if err != nil {
		writeSchedError(c, err)
		return true
	}
	spec, err := schedRSVPSpec(row, sess.Address, partstat, scope, rid)
	if err != nil {
		writeSchedError(c, err)
		return true
	}
	res, ok := h.schedLand(c, sess, ack, []sched.ItemSpec{spec})
	if !ok {
		return true
	}
	out := gin.H{"ok": true, "partstat": spec.PartStat}
	if n, _ := schedNotifications(res); n != nil {
		out["notification"] = n
	}
	c.JSON(http.StatusOK, out)
	return true
}

// schedManaged 在既有 iMIP 入口（手动发邀请 / 邮件里的接受拒绝 / 应用回复）触达受链路覆盖的日历时收敛：
// 调度由确认流程与单一发送方负责，旧入口一律 409 SYNC_SCHEDULING_MANAGED。返回 true 表示已写响应。
func (h MailboxCalendarHandler) schedManaged(c *gin.Context, calendarID int64) bool {
	if !h.schedEnabled() {
		return false
	}
	sess, ok := middleware.GetMailboxSession(c)
	if !ok {
		return false
	}
	governed, err := h.Sched.Governed(platformCtx(c), sess.TenantID, sess.MailboxID, calendarID)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "CALENDAR_UNAVAILABLE")
		return true
	}
	if !governed {
		return false
	}
	authError(c, synctypes.APIErrorStatus[synctypes.CodeSyncSchedulingManaged], synctypes.CodeSyncSchedulingManaged)
	return true
}

// schedStripImport 导入进被可写链路覆盖的日历时剥离 ORGANIZER / ATTENDEE：导入的条目永远是个人事件，
// 不会借导入向任何人发邀请。返回被剥离的字段个数（只计数，不记内容）。
func (h MailboxCalendarHandler) schedStripImport(c *gin.Context, tenantID, mailboxID, calendarID int64, events []collab.Event) (stripped int, ok bool) {
	if !h.schedEnabled() {
		return 0, true
	}
	governed, err := h.Sched.Governed(platformCtx(c), tenantID, mailboxID, calendarID)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "CALENDAR_UNAVAILABLE")
		return 0, false
	}
	if !governed {
		return 0, true
	}
	for i := range events {
		stripped += len(events[i].Attendees)
		if events[i].Organizer != "" {
			stripped++
		}
		events[i].Organizer = ""
		events[i].Attendees = nil
		events[i].AttendeeStatus = nil
	}
	return stripped, true
}
