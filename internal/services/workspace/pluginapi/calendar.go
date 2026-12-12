package pluginapi

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	appcollab "github.com/bushixiucai/urmail/internal/collab"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/domain/collab"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/timeutil"
)

const defaultCalendarName = "Default"

// withMailboxTx 在绑定租户 + 主体邮箱的事务里运行 fn。联系人 / 日程表的 RLS 要求
// urmail.mailbox_id，因此即便连接角色旁路 RLS，读写也都带着邮箱上下文（SET LOCAL）。
func (a *API) withMailboxTx(ctx context.Context, s *subject, fn func(q *store.Queries, p appcollab.Principal) error) error {
	if a.d.Scoper == nil {
		return ErrUnavailable
	}
	tx, err := a.d.Scoper.MailboxTx(ctx, s.caller.TenantID, s.viewer)
	if err != nil {
		return ErrUnavailable
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := db.Queries(tx)
	if err := fn(q, appcollab.Principal{TenantID: s.caller.TenantID, MailboxID: s.viewer}); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return ErrUnavailable
	}
	return nil
}

type eventView struct {
	ID          int64                  `json:"id"`
	CalendarID  int64                  `json:"calendar_id"`
	UID         string                 `json:"uid"`
	Version     int64                  `json:"version"`
	Summary     string                 `json:"summary"`
	Description string                 `json:"description"`
	Location    string                 `json:"location"`
	StartsAt    string                 `json:"starts_at"`
	EndsAt      string                 `json:"ends_at"`
	AllDay      bool                   `json:"all_day"`
	Timezone    string                 `json:"timezone"`
	RRule       string                 `json:"rrule"`
	Status      string                 `json:"status"`
	Attendees   []collab.AttendeeState `json:"attendees"`
	Reminders   []int                  `json:"reminders"`
	Organizer   string                 `json:"organizer"`
	CreatedAt   string                 `json:"created_at"`
	UpdatedAt   string                 `json:"updated_at"`
}

func micro(v int64) string { return timeutil.FromMicro(v).UTC().Format(time.RFC3339) }

func toEventView(row store.MailboxEvents) (eventView, error) {
	ev, _, err := appcollab.EventFromRow(row)
	if err != nil {
		return eventView{}, ErrUnavailable
	}
	reminders := ev.ReminderMinutes
	if reminders == nil {
		reminders = []int{}
	}
	return eventView{
		ID: row.ID, CalendarID: row.CalendarID, UID: row.Uid, Version: row.Version,
		Summary: row.Summary, Description: row.Description, Location: row.Location,
		StartsAt: micro(row.StartsAt), EndsAt: micro(row.EndsAt), AllDay: row.AllDay,
		Timezone: row.Timezone, RRule: row.Rrule, Status: row.Status,
		Attendees: collab.AttendeeStates(ev), Reminders: reminders, Organizer: row.Organizer,
		CreatedAt: micro(row.CreatedAt), UpdatedAt: micro(row.UpdatedAt),
	}, nil
}

type eventListIn struct {
	target
	Start      string `json:"start"`
	End        string `json:"end"`
	CalendarID int64  `json:"calendar_id"`
	Cursor     int64  `json:"cursor"`
	Limit      int    `json:"limit"`
}

type eventIDIn struct {
	target
	ID int64 `json:"id"`
}

type eventDeleteIn struct {
	target
	ID      int64 `json:"id"`
	Version int64 `json:"version"`
}

type eventFields struct {
	Summary     *string   `json:"summary"`
	Description *string   `json:"description"`
	Location    *string   `json:"location"`
	StartsAt    *string   `json:"starts_at"`
	EndsAt      *string   `json:"ends_at"`
	AllDay      *bool     `json:"all_day"`
	Timezone    *string   `json:"timezone"`
	RRule       *string   `json:"rrule"`
	Status      *string   `json:"status"`
	Reminders   *[]int    `json:"reminders"`
	Attendees   *[]string `json:"attendees"`
}

type eventCreateIn struct {
	target
	eventFields
	CalendarID int64  `json:"calendar_id"`
	UID        string `json:"uid"`
}

type eventUpdateIn struct {
	target
	eventFields
	ID      int64 `json:"id"`
	Version int64 `json:"version"`
}

func init() {
	register(&OpDef{Name: "calendar.events.list", Resource: plugin.WorkspaceResourceCalendar, Scope: "workspace.calendar:read", ReadOnly: true, TargetsMailbox: true, exec: execEventsList})
	register(&OpDef{Name: "calendar.events.get", Resource: plugin.WorkspaceResourceCalendar, Scope: "workspace.calendar:read", ReadOnly: true, TargetsMailbox: true, exec: execEventsGet})
	register(&OpDef{Name: "calendar.events.create", Resource: plugin.WorkspaceResourceCalendar, Scope: "workspace.calendar:write", exec: execEventsCreate, replay: replayEvent})
	register(&OpDef{Name: "calendar.events.update", Resource: plugin.WorkspaceResourceCalendar, Scope: "workspace.calendar:write", exec: execEventsUpdate, replay: replayEvent})
	register(&OpDef{Name: "calendar.events.delete", Resource: plugin.WorkspaceResourceCalendar, Scope: "workspace.calendar:delete", HighRisk: true, exec: execEventsDelete})
}

func execEventsList(ctx context.Context, a *API, s *subject, raw json.RawMessage) (any, resourceRef, error) {
	var in eventListIn
	if err := decodePayload(raw, &in); err != nil {
		return nil, resourceRef{}, err
	}
	limit, err := a.pageSize(in.Limit)
	if err != nil || in.Cursor < 0 || in.CalendarID < 0 {
		return nil, resourceRef{}, ErrInvalidParams
	}
	now := a.now().UTC()
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 1, 0)
	if in.Start != "" {
		if start, err = time.Parse(time.RFC3339, in.Start); err != nil {
			return nil, resourceRef{}, ErrInvalidParams
		}
	}
	if in.End != "" {
		if end, err = time.Parse(time.RFC3339, in.End); err != nil {
			return nil, resourceRef{}, ErrInvalidParams
		}
	}
	if !end.After(start) {
		return nil, resourceRef{}, ErrInvalidParams
	}
	var items []eventView
	var next int64
	err = a.withMailboxTx(ctx, s, func(q *store.Queries, p appcollab.Principal) error {
		rows, err := q.PlatformListCalendarEventsPage(ctx, store.PlatformListCalendarEventsPageParams{
			TenantID: p.TenantID, MailboxID: p.MailboxID, ID: in.Cursor,
			RangeStart: timeutil.Micro(start.UTC()), RangeEnd: timeutil.Micro(end.UTC()), PageLimit: clampInt32(limit + 1),
		})
		if err != nil {
			return err
		}
		if len(rows) > limit {
			rows = rows[:limit]
			next = rows[len(rows)-1].ID
		}
		items = make([]eventView, 0, len(rows))
		for _, row := range rows {
			if in.CalendarID > 0 && row.CalendarID != in.CalendarID {
				continue
			}
			v, err := toEventView(row)
			if err != nil {
				return err
			}
			items = append(items, v)
		}
		return nil
	})
	if err != nil {
		return nil, resourceRef{}, err
	}
	return map[string]any{"items": items, "next_cursor": next}, resourceRef{}, nil
}

func execEventsGet(ctx context.Context, a *API, s *subject, raw json.RawMessage) (any, resourceRef, error) {
	var in eventIDIn
	if err := decodePayload(raw, &in); err != nil {
		return nil, resourceRef{}, err
	}
	v, err := a.loadEventView(ctx, s, in.ID)
	return v, resourceRef{}, err
}

func (a *API) loadEventView(ctx context.Context, s *subject, id int64) (eventView, error) {
	var out eventView
	err := a.withMailboxTx(ctx, s, func(q *store.Queries, p appcollab.Principal) error {
		row, err := q.PlatformGetEvent(ctx, store.PlatformGetEventParams{TenantID: p.TenantID, MailboxID: p.MailboxID, ID: id})
		if err != nil {
			return err
		}
		out, err = toEventView(row)
		return err
	})
	return out, err
}

// resolveCalendar 复用 UI 的默认日历规则：显式 calendar_id 必须属于该邮箱；否则取 id 最小的日历，
// 没有则创建 Default。
func resolveCalendar(ctx context.Context, q *store.Queries, p appcollab.Principal, calendarID int64, tz string) (int64, error) {
	if calendarID > 0 {
		cal, err := q.PlatformGetCalendarByID(ctx, store.PlatformGetCalendarByIDParams{TenantID: p.TenantID, MailboxID: p.MailboxID, ID: calendarID})
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, ErrNotFound
		}
		if err != nil {
			return 0, err
		}
		return cal.ID, nil
	}
	cals, err := q.PlatformListCalendars(ctx, store.PlatformListCalendarsParams{TenantID: p.TenantID, MailboxID: p.MailboxID})
	if err != nil {
		return 0, err
	}
	if len(cals) > 0 {
		best := cals[0].ID
		for _, c := range cals {
			best = min(best, c.ID)
		}
		return best, nil
	}
	cal, err := (appcollab.Service{Q: q}).EnsureCalendar(ctx, p, defaultCalendarName, tz)
	if err != nil {
		return 0, err
	}
	return cal.ID, nil
}

func applyEventFields(ev *collab.Event, f eventFields) error {
	if f.Summary != nil {
		ev.Summary = *f.Summary
	}
	if f.Description != nil {
		if err := checkText(*f.Description, maxBodyBytes); err != nil {
			return err
		}
		ev.Description = *f.Description
	}
	if f.Location != nil {
		ev.Location = *f.Location
	}
	if f.StartsAt != nil {
		t, err := time.Parse(time.RFC3339, *f.StartsAt)
		if err != nil {
			return ErrInvalidParams
		}
		ev.StartsAt = t
	}
	if f.EndsAt != nil {
		t, err := time.Parse(time.RFC3339, *f.EndsAt)
		if err != nil {
			return ErrInvalidParams
		}
		ev.EndsAt = t
	}
	if f.AllDay != nil {
		ev.AllDay = *f.AllDay
	}
	if f.Timezone != nil {
		ev.Timezone = *f.Timezone
	}
	if f.RRule != nil {
		ev.RRule = *f.RRule
	}
	if f.Status != nil {
		ev.Status = *f.Status
	}
	if f.Reminders != nil {
		ev.ReminderMinutes = *f.Reminders
	}
	if f.Attendees != nil {
		ev.Attendees = *f.Attendees
		// 保留仍在名单内的应答状态，丢弃已移除者。
		kept := map[string]string{}
		for _, email := range ev.Attendees {
			if st, ok := ev.AttendeeStatus[strings.ToLower(strings.TrimSpace(email))]; ok {
				kept[strings.ToLower(strings.TrimSpace(email))] = st
			}
		}
		ev.AttendeeStatus = kept
	}
	return nil
}

func execEventsCreate(ctx context.Context, a *API, s *subject, raw json.RawMessage) (any, resourceRef, error) {
	var in eventCreateIn
	if err := decodePayload(raw, &in); err != nil {
		return nil, resourceRef{}, err
	}
	if in.CalendarID < 0 || in.StartsAt == nil || in.EndsAt == nil {
		return nil, resourceRef{}, ErrInvalidParams
	}
	var ev collab.Event
	if err := applyEventFields(&ev, in.eventFields); err != nil {
		return nil, resourceRef{}, err
	}
	var view eventView
	err := a.withMailboxTx(ctx, s, func(q *store.Queries, p appcollab.Principal) error {
		calID, err := resolveCalendar(ctx, q, p, in.CalendarID, ev.Timezone)
		if err != nil {
			return err
		}
		row, err := (appcollab.Service{Q: q}).CreateEvent(ctx, p, calID, in.UID, ev)
		if err != nil {
			return err
		}
		view, err = toEventView(store.MailboxEvents(row))
		return err
	})
	if err != nil {
		return nil, resourceRef{}, err
	}
	return view, resourceRef{Type: "event", ID: int64ID(view.ID)}, nil
}

func execEventsUpdate(ctx context.Context, a *API, s *subject, raw json.RawMessage) (any, resourceRef, error) {
	var in eventUpdateIn
	if err := decodePayload(raw, &in); err != nil {
		return nil, resourceRef{}, err
	}
	if in.ID <= 0 || in.Version <= 0 {
		return nil, resourceRef{}, ErrInvalidParams
	}
	var view eventView
	err := a.withMailboxTx(ctx, s, func(q *store.Queries, p appcollab.Principal) error {
		row, err := q.PlatformGetEvent(ctx, store.PlatformGetEventParams{TenantID: p.TenantID, MailboxID: p.MailboxID, ID: in.ID})
		if err != nil {
			return err
		}
		ev, _, err := appcollab.EventFromRow(row)
		if err != nil {
			return ErrUnavailable
		}
		if err := applyEventFields(&ev, in.eventFields); err != nil {
			return err
		}
		updated, err := (appcollab.Service{Q: q}).UpdateEvent(ctx, p, in.ID, in.Version, ev)
		if err != nil {
			return err
		}
		view, err = toEventView(store.MailboxEvents(updated))
		return err
	})
	if err != nil {
		return nil, resourceRef{}, err
	}
	return view, resourceRef{Type: "event", ID: int64ID(view.ID)}, nil
}

func execEventsDelete(ctx context.Context, a *API, s *subject, raw json.RawMessage) (any, resourceRef, error) {
	var in eventDeleteIn
	if err := decodePayload(raw, &in); err != nil {
		return nil, resourceRef{}, err
	}
	if in.ID <= 0 || in.Version <= 0 {
		return nil, resourceRef{}, ErrInvalidParams
	}
	err := a.withMailboxTx(ctx, s, func(q *store.Queries, p appcollab.Principal) error {
		if _, err := q.PlatformGetEvent(ctx, store.PlatformGetEventParams{TenantID: p.TenantID, MailboxID: p.MailboxID, ID: in.ID}); err != nil {
			return err
		}
		if _, err := q.PlatformDeleteEvent(ctx, store.PlatformDeleteEventParams{TenantID: p.TenantID, MailboxID: p.MailboxID, ID: in.ID, Version: in.Version}); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrConflict
			}
			return err
		}
		return nil
	})
	if err != nil {
		return nil, resourceRef{}, err
	}
	return map[string]any{"deleted": true, "id": in.ID}, resourceRef{Type: "event", ID: int64ID(in.ID)}, nil
}

func replayEvent(ctx context.Context, a *API, s *subject, ref resourceRef) (any, error) {
	id, err := strconv.ParseInt(ref.ID, 10, 64)
	if err != nil {
		return nil, ErrNotFound
	}
	return a.loadEventView(ctx, s, id)
}
