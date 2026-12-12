package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bushixiucai/urmail/internal/timeutil"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	appcollab "github.com/bushixiucai/urmail/internal/collab"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/domain/collab"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/sched"
	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/webmail"
)

const (
	defaultCalendarName    = "Calendar"
	newDefaultCalendarName = "Default"
)

type calendarStore interface {
	PlatformListCalendars(ctx context.Context, arg store.PlatformListCalendarsParams) ([]store.MailboxCalendars, error)
	PlatformGetCalendarByID(ctx context.Context, arg store.PlatformGetCalendarByIDParams) (store.MailboxCalendars, error)
	PlatformInsertCalendar(ctx context.Context, arg store.PlatformInsertCalendarParams) (store.MailboxCalendars, error)
	PlatformUpdateCalendar(ctx context.Context, arg store.PlatformUpdateCalendarParams) (store.MailboxCalendars, error)
	PlatformSoftDeleteCalendar(ctx context.Context, arg store.PlatformSoftDeleteCalendarParams) (store.MailboxCalendars, error)
	PlatformSoftDeleteEventsByCalendar(ctx context.Context, arg store.PlatformSoftDeleteEventsByCalendarParams) error
	PlatformUpdateEventCalendar(ctx context.Context, arg store.PlatformUpdateEventCalendarParams) (store.PlatformUpdateEventCalendarRow, error)
}

// MailboxCalendarHandler serves events for the authenticated mailbox only.
// Attendees and their PARTSTAT answers are stored on the event. Real mail
// only leaves when a submission path and organizer confirmation are all
// present; otherwise the invitations endpoint refuses.
type MailboxCalendarHandler struct {
	Native            *MailboxNativeHandler
	SchedulingTXT     appcollab.TXTLookup
	invitationJournal func(context.Context, appcollab.Principal, store.MailboxEvents, string, bool) (func(context.Context) error, error)
	Pool              *db.Pool
	Service           appcollab.Service
	MaySend           func(context.Context, int64, int64) (bool, error)
	// InviteSender delivers one invitation; nil keeps invitations refused.
	InviteSender collab.InviteSender
	// Submitter and Vault send real invitation mail on confirmed sends when
	// InviteSender is not pre-wired.
	Submitter      webmail.Submitter
	Vault          webmail.CredentialVault
	EventPublisher WorkspaceEventPublisher
	// Sched（M5 T2b）非空时，被可写链路覆盖的日历上的写入改走「调度确认 + 单一发送方」；nil 保持既有行为。
	Sched *sched.Service
}

// invitationSender resolves the confirmed-send InviteSender for this request:
// the organizer's vaulted submission password is bound to the authenticated
// session token hash, so it can only be resolved here, not at construction.
// Pre-wired InviteSender (tests, custom routing) always wins.
func (h MailboxCalendarHandler) calendarSecrets() SecretsBox {
	if h.Native != nil {
		return h.Native.Secrets
	}
	return nil
}

func (h MailboxCalendarHandler) invitationSender(c *gin.Context) (collab.InviteSender, bool) {
	if h.InviteSender != nil {
		return h.InviteSender, true
	}
	if h.Submitter == nil || h.Vault == nil {
		return nil, false
	}
	password, ok := recoverSessionPassword(c, h.Vault, h.calendarSecrets())
	if !ok {
		return nil, false
	}
	return SendInvitationsAsWithPassword(h.Submitter, func(context.Context, string) (string, error) {
		return password, nil
	}), true
}

type eventRequest struct {
	CalendarID     int64                       `json:"calendar_id"`
	Reminders      []int                       `json:"reminders"`
	Overrides      []collab.OccurrenceOverride `json:"recurrence_overrides"`
	Version        int64                       `json:"version"`
	UID            string                      `json:"uid"`
	Summary        string                      `json:"summary"`
	Description    string                      `json:"description"`
	Location       string                      `json:"location"`
	StartsAt       string                      `json:"starts_at"`
	EndsAt         string                      `json:"ends_at"`
	AllDay         bool                        `json:"all_day"`
	Timezone       string                      `json:"timezone"`
	RRule          string                      `json:"rrule"`
	Status         string                      `json:"status"`
	RecurrenceID   string                      `json:"recurrence_id"`
	Attendees      []string                    `json:"attendees"`
	AttendeeStatus map[string]string           `json:"attendee_status"`
	// Scope 与 SyncAck 是 M5 T2b 的可选追加字段：重复事件编辑范围（this|all|thisandfuture）与落地时的显式确认项。
	Scope   string       `json:"scope"`
	SyncAck *syncAckBody `json:"sync_ack"`
}

type calendarRequest struct {
	Name     string `json:"name"`
	Timezone string `json:"timezone"`
	Color    string `json:"color"`
	Version  int64  `json:"version"`
}

type calendarView struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Timezone  string `json:"timezone"`
	Color     string `json:"color"`
	Version   int64  `json:"version"`
	IsDefault bool   `json:"is_default"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

func formatRFC3339(micro int64) string {
	return timeutil.FromMicro(micro).UTC().Format(time.RFC3339)
}

func formatCalendarView(row store.MailboxCalendars, isDefault bool) calendarView {
	return calendarView{
		ID:        row.ID,
		Name:      row.Name,
		Timezone:  row.Timezone,
		Color:     row.Color,
		Version:   row.Version,
		IsDefault: isDefault,
		CreatedAt: formatRFC3339(row.CreatedAt),
		UpdatedAt: formatRFC3339(row.UpdatedAt),
	}
}

func formatCalendarViews(rows []store.MailboxCalendars) []calendarView {
	out := make([]calendarView, 0, len(rows))
	if len(rows) == 0 {
		return out
	}
	minID := lowestCalendarID(rows)
	for _, row := range rows {
		out = append(out, formatCalendarView(row, row.ID == minID))
	}
	return out
}

func lowestCalendarID(rows []store.MailboxCalendars) int64 {
	if len(rows) == 0 {
		return 0
	}
	minID := rows[0].ID
	for _, row := range rows[1:] {
		if row.ID < minID {
			minID = row.ID
		}
	}
	return minID
}

func (h MailboxCalendarHandler) principal(c *gin.Context) (appcollab.Principal, bool) {
	bindPlatformScope(c)
	session, ok := middleware.GetMailboxSession(c)
	if !ok || session.TenantID <= 0 || session.MailboxID <= 0 {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return appcollab.Principal{}, false
	}
	return appcollab.Principal{TenantID: session.TenantID, MailboxID: session.MailboxID}, true
}

type calendarEventView struct {
	ID                  int64                       `json:"id"`
	TenantID            int64                       `json:"tenant_id"`
	MailboxID           int64                       `json:"mailbox_id"`
	CalendarID          int64                       `json:"calendar_id"`
	UID                 string                      `json:"uid"`
	Version             int64                       `json:"version"`
	Sequence            int32                       `json:"sequence"`
	Summary             string                      `json:"summary"`
	Description         string                      `json:"description"`
	Location            string                      `json:"location"`
	StartsAt            string                      `json:"starts_at"`
	EndsAt              string                      `json:"ends_at"`
	AllDay              bool                        `json:"all_day"`
	Timezone            string                      `json:"timezone"`
	Rrule               string                      `json:"rrule"`
	Status              string                      `json:"status"`
	CreatedAt           string                      `json:"created_at"`
	UpdatedAt           string                      `json:"updated_at"`
	Attendees           []collab.AttendeeState      `json:"attendees"`
	RecurrenceOverrides []collab.OccurrenceOverride `json:"recurrence_overrides"`
	Organizer           string                      `json:"organizer"`
	InvitationSequence  int32                       `json:"invitation_sequence"`
	InvitationDigest    string                      `json:"invitation_digest"`
	InvitationResponse  string                      `json:"invitation_response"`
	Reminders           []int                       `json:"reminders"`
	Instances           []collab.OccurrenceOverride `json:"instances"`
	Occurrences         []string                    `json:"occurrences"`
	// Sync 仅出现在被可写链路覆盖的日历上的事件：调度分类 / 锁因 / 链路 id / 是否可编辑（M5 C.0.4·A）。
	Sync        *sched.EventSync `json:"sync,omitempty"`
	rawStartsAt int64
}

func formatEventView(row store.MailboxEvents, event collab.Event, instances []collab.OccurrenceOverride, occurrences []time.Time) calendarEventView {
	overrides := event.Overrides
	if overrides == nil {
		overrides = []collab.OccurrenceOverride{}
	}
	reminders := event.ReminderMinutes
	if reminders == nil {
		reminders = []int{}
	}
	if instances == nil {
		instances = []collab.OccurrenceOverride{}
	}
	occ := make([]string, 0, len(occurrences))
	for _, stamp := range occurrences {
		occ = append(occ, stamp.UTC().Format(time.RFC3339))
	}
	return calendarEventView{
		ID:                  row.ID,
		TenantID:            row.TenantID,
		MailboxID:           row.MailboxID,
		CalendarID:          row.CalendarID,
		UID:                 row.Uid,
		Version:             row.Version,
		Sequence:            row.Sequence,
		Summary:             row.Summary,
		Description:         row.Description,
		Location:            row.Location,
		StartsAt:            formatRFC3339(row.StartsAt),
		EndsAt:              formatRFC3339(row.EndsAt),
		AllDay:              row.AllDay,
		Timezone:            row.Timezone,
		Rrule:               row.Rrule,
		Status:              row.Status,
		CreatedAt:           formatRFC3339(row.CreatedAt),
		UpdatedAt:           formatRFC3339(row.UpdatedAt),
		Attendees:           collab.AttendeeStates(event),
		RecurrenceOverrides: overrides,
		Organizer:           row.Organizer,
		InvitationSequence:  row.InvitationSequence,
		InvitationDigest:    row.InvitationDigest,
		InvitationResponse:  row.InvitationResponse,
		Reminders:           reminders,
		Instances:           instances,
		Occurrences:         occ,
		rawStartsAt:         row.StartsAt,
	}
}

func formatEventRow(row store.MailboxEvents) (calendarEventView, error) {
	event, _, err := appcollab.EventFromRow(row)
	if err != nil {
		return calendarEventView{}, err
	}
	return formatEventView(row, event, nil, nil), nil
}

// ListCalendars returns all active calendars for the authenticated mailbox,
// ensuring a default calendar exists on first read.
func (h MailboxCalendarHandler) ListCalendars(c *gin.Context) {
	p, ok := h.principal(c)
	if !ok {
		return
	}
	cs, ok := h.Service.Q.(calendarStore)
	if !ok {
		authError(c, http.StatusServiceUnavailable, "CALENDAR_UNAVAILABLE")
		return
	}
	ctx := platformCtx(c)
	cals, err := cs.PlatformListCalendars(ctx, store.PlatformListCalendarsParams{TenantID: p.TenantID, MailboxID: p.MailboxID})
	if err != nil {
		authError(c, http.StatusBadGateway, "CALENDAR_UNAVAILABLE")
		return
	}
	if len(cals) == 0 {
		if _, err = h.Service.EnsureCalendar(ctx, p, newDefaultCalendarName, "UTC"); err != nil {
			authError(c, http.StatusBadGateway, "CALENDAR_UNAVAILABLE")
			return
		}
		cals, err = cs.PlatformListCalendars(ctx, store.PlatformListCalendarsParams{TenantID: p.TenantID, MailboxID: p.MailboxID})
		if err != nil {
			authError(c, http.StatusBadGateway, "CALENDAR_UNAVAILABLE")
			return
		}
	}
	c.JSON(http.StatusOK, gin.H{"calendars": formatCalendarViews(cals)})
}

// CreateCalendar creates an additional calendar for the authenticated mailbox.
func (h MailboxCalendarHandler) CreateCalendar(c *gin.Context) {
	p, ok := h.principal(c)
	if !ok {
		return
	}
	cs, ok := h.Service.Q.(calendarStore)
	if !ok {
		authError(c, http.StatusServiceUnavailable, "CALENDAR_UNAVAILABLE")
		return
	}
	var req calendarRequest
	if !bindMailboxMessage(c, &req) {
		return
	}
	name, tz, color, err := collab.NormalizeCalendar(req.Name, req.Timezone, req.Color)
	if err != nil {
		authError(c, http.StatusBadRequest, "INVALID_REQUEST")
		return
	}
	ctx := platformCtx(c)
	row, err := cs.PlatformInsertCalendar(ctx, store.PlatformInsertCalendarParams{
		TenantID:  p.TenantID,
		MailboxID: p.MailboxID,
		Name:      name,
		Timezone:  tz,
		Color:     color,
	})
	if appcollab.IsReadOnlySource(err) {
		authError(c, http.StatusForbidden, "READ_ONLY_SOURCE")
		return
	}
	if appcollab.IsConflict(err) {
		authError(c, http.StatusConflict, "CALENDAR_CONFLICT")
		return
	}
	if err != nil {
		authError(c, http.StatusBadGateway, "CALENDAR_UNAVAILABLE")
		return
	}
	isDefault := false
	if cals, listErr := cs.PlatformListCalendars(ctx, store.PlatformListCalendarsParams{TenantID: p.TenantID, MailboxID: p.MailboxID}); listErr == nil {
		isDefault = row.ID == lowestCalendarID(cals)
	}
	c.JSON(http.StatusCreated, formatCalendarView(row, isDefault))
}

// UpdateCalendar updates one calendar owned by the authenticated mailbox.
func (h MailboxCalendarHandler) UpdateCalendar(c *gin.Context) {
	p, ok := h.principal(c)
	if !ok {
		return
	}
	cs, ok := h.Service.Q.(calendarStore)
	if !ok {
		authError(c, http.StatusServiceUnavailable, "CALENDAR_UNAVAILABLE")
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	var req calendarRequest
	if !bindMailboxMessage(c, &req) {
		return
	}
	if req.Version < 0 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	name, tz, color, err := collab.NormalizeCalendar(req.Name, req.Timezone, req.Color)
	if err != nil {
		authError(c, http.StatusBadRequest, "INVALID_REQUEST")
		return
	}
	ctx := platformCtx(c)
	row, err := cs.PlatformUpdateCalendar(ctx, store.PlatformUpdateCalendarParams{
		TenantID:        p.TenantID,
		MailboxID:       p.MailboxID,
		ID:              id,
		Name:            name,
		Timezone:        tz,
		Color:           color,
		ExpectedVersion: req.Version,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		if req.Version > 0 {
			if _, getErr := cs.PlatformGetCalendarByID(ctx, store.PlatformGetCalendarByIDParams{TenantID: p.TenantID, MailboxID: p.MailboxID, ID: id}); getErr == nil {
				authError(c, http.StatusConflict, "CALENDAR_CONFLICT")
				return
			} else if !errors.Is(getErr, pgx.ErrNoRows) {
				authError(c, http.StatusBadGateway, "CALENDAR_UNAVAILABLE")
				return
			}
		}
		authError(c, http.StatusNotFound, "CALENDAR_NOT_FOUND")
		return
	}
	if appcollab.IsReadOnlySource(err) {
		authError(c, http.StatusForbidden, "READ_ONLY_SOURCE")
		return
	}
	if appcollab.IsConflict(err) {
		authError(c, http.StatusConflict, "CALENDAR_CONFLICT")
		return
	}
	if err != nil {
		authError(c, http.StatusBadGateway, "CALENDAR_UNAVAILABLE")
		return
	}
	isDefault := false
	if cals, listErr := cs.PlatformListCalendars(ctx, store.PlatformListCalendarsParams{TenantID: p.TenantID, MailboxID: p.MailboxID}); listErr == nil {
		isDefault = row.ID == lowestCalendarID(cals)
	}
	c.JSON(http.StatusOK, formatCalendarView(row, isDefault))
}

func optionalDeleteCalendarVersion(c *gin.Context) (int64, bool) {
	if raw := strings.TrimSpace(c.Query("version")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			authError(c, http.StatusBadRequest, "INVALID_PARAMS")
			return 0, false
		}
		return v, true
	}
	if c.Request.Body == nil {
		return 0, true
	}
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, 4096))
	if err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return 0, false
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return 0, true
	}
	var body struct {
		Version int64 `json:"version"`
	}
	if err := json.Unmarshal(raw, &body); err != nil || body.Version < 0 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return 0, false
	}
	return body.Version, true
}

func deleteCalendarWithStore(ctx context.Context, cs calendarStore, p appcollab.Principal, id, version int64) (int, string) {
	cals, err := cs.PlatformListCalendars(ctx, store.PlatformListCalendarsParams{TenantID: p.TenantID, MailboxID: p.MailboxID})
	if err != nil {
		return http.StatusBadGateway, "CALENDAR_UNAVAILABLE"
	}
	if len(cals) <= 1 {
		return http.StatusBadRequest, "CANNOT_DELETE_LAST_CALENDAR"
	}
	found := false
	for _, cal := range cals {
		if cal.ID == id {
			found = true
			break
		}
	}
	if !found {
		return http.StatusNotFound, "CALENDAR_NOT_FOUND"
	}
	if err = cs.PlatformSoftDeleteEventsByCalendar(ctx, store.PlatformSoftDeleteEventsByCalendarParams{TenantID: p.TenantID, MailboxID: p.MailboxID, CalendarID: id}); err != nil {
		if appcollab.IsReadOnlySource(err) {
			return http.StatusForbidden, "READ_ONLY_SOURCE"
		}
		return http.StatusBadGateway, "CALENDAR_UNAVAILABLE"
	}
	if _, err = cs.PlatformSoftDeleteCalendar(ctx, store.PlatformSoftDeleteCalendarParams{TenantID: p.TenantID, MailboxID: p.MailboxID, ID: id, ExpectedVersion: version}); err != nil {
		if appcollab.IsReadOnlySource(err) {
			return http.StatusForbidden, "READ_ONLY_SOURCE"
		}
		if errors.Is(err, pgx.ErrNoRows) {
			if version > 0 {
				if _, getErr := cs.PlatformGetCalendarByID(ctx, store.PlatformGetCalendarByIDParams{TenantID: p.TenantID, MailboxID: p.MailboxID, ID: id}); getErr == nil {
					return http.StatusConflict, "CALENDAR_CONFLICT"
				} else if !errors.Is(getErr, pgx.ErrNoRows) {
					return http.StatusBadGateway, "CALENDAR_UNAVAILABLE"
				}
			}
			return http.StatusNotFound, "CALENDAR_NOT_FOUND"
		}
		return http.StatusBadGateway, "CALENDAR_UNAVAILABLE"
	}
	return 0, ""
}

// DeleteCalendar soft-deletes a non-final calendar and its events.
func (h MailboxCalendarHandler) DeleteCalendar(c *gin.Context) {
	p, ok := h.principal(c)
	if !ok {
		return
	}
	cs, ok := h.Service.Q.(calendarStore)
	if !ok {
		authError(c, http.StatusServiceUnavailable, "CALENDAR_UNAVAILABLE")
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	version, ok := optionalDeleteCalendarVersion(c)
	if !ok {
		return
	}
	ctx := platformCtx(c)
	if h.Pool != nil {
		tx, txErr := h.Pool.MailboxTx(c.Request.Context(), p.TenantID, p.MailboxID)
		if txErr != nil {
			authError(c, http.StatusBadGateway, "CALENDAR_UNAVAILABLE")
			return
		}
		defer func() { _ = tx.Rollback(context.Background()) }()
		if status, code := deleteCalendarWithStore(ctx, db.Queries(tx), p, id, version); code != "" {
			authError(c, status, code)
			return
		}
		if err = tx.Commit(c.Request.Context()); err != nil {
			authError(c, http.StatusBadGateway, "CALENDAR_UNAVAILABLE")
			return
		}
	} else if status, code := deleteCalendarWithStore(ctx, cs, p, id, version); code != "" {
		authError(c, status, code)
		return
	}
	c.JSON(http.StatusOK, gin.H{"deleted": true})
}

func eventMatchesSearch(event collab.Event, query string) bool {
	if query == "" {
		return true
	}
	if strings.Contains(strings.ToLower(event.Summary), query) ||
		strings.Contains(strings.ToLower(event.Description), query) ||
		strings.Contains(strings.ToLower(event.Location), query) {
		return true
	}
	for _, attendee := range event.Attendees {
		if strings.Contains(strings.ToLower(attendee), query) {
			return true
		}
	}
	for _, override := range event.Overrides {
		if strings.Contains(strings.ToLower(override.Summary), query) ||
			strings.Contains(strings.ToLower(override.Description), query) ||
			strings.Contains(strings.ToLower(override.Location), query) {
			return true
		}
	}
	return false
}

func buildListedEventView(row store.MailboxEvents, start, end time.Time, searchQ string) (calendarEventView, bool, error) {
	event, _, normErr := appcollab.EventFromRow(row)
	if normErr != nil {
		return calendarEventView{}, false, normErr
	}
	if !eventMatchesSearch(event, searchQ) {
		return calendarEventView{}, false, nil
	}
	times, expandErr := collab.ExpandInstances(event, start, end)
	if expandErr != nil {
		return calendarEventView{}, false, expandErr
	}
	if len(times) == 0 && (!event.StartsAt.Before(end) || !event.EndsAt.After(start)) {
		visibleException := false
		for _, exception := range event.Overrides {
			if exception.StartsAt.Before(end) && exception.EndsAt.After(start) {
				visibleException = true
				break
			}
		}
		if !visibleException {
			return calendarEventView{}, false, nil
		}
	}
	instances := make([]collab.OccurrenceOverride, 0, len(times))
	for _, occStart := range times {
		one := collab.InstanceAt(event, occStart)
		original := occStart
		if one.RecurrenceID != "" {
			original, _ = time.Parse(time.RFC3339, one.RecurrenceID)
		}
		instances = append(instances, collab.OccurrenceOverride{
			RecurrenceID: original,
			Summary:      one.Summary,
			Description:  one.Description,
			Location:     one.Location,
			StartsAt:     one.StartsAt,
			EndsAt:       one.EndsAt,
			AllDay:       one.AllDay,
			Status:       one.Status,
		})
	}
	return formatEventView(row, event, instances, times), true, nil
}

// ListEvents returns events overlapping the requested window.
// Missing bounds default to the current month in UTC.
func (h MailboxCalendarHandler) ListEvents(c *gin.Context) {
	p, ok := h.principal(c)
	if !ok {
		return
	}
	start, end, ok := eventWindow(c)
	if !ok {
		return
	}
	cursor, err := strconv.ParseInt(c.DefaultQuery("cursor", "0"), 10, 64)
	if err != nil || cursor < 0 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	var filterCalID int64
	if raw := strings.TrimSpace(c.Query("calendar_id")); raw != "" {
		parsed, parseErr := strconv.ParseInt(raw, 10, 64)
		if parseErr != nil || parsed <= 0 {
			authError(c, http.StatusBadRequest, "INVALID_PARAMS")
			return
		}
		filterCalID = parsed
	}
	searchQ := strings.ToLower(strings.TrimSpace(c.Query("q")))
	ctx := platformCtx(c)
	const pageLimit = 200
	out := make([]calendarEventView, 0)
	next := int64(0)

	if q, isPG := h.Service.Q.(*store.Queries); isPG {
		if filterCalID == 0 && searchQ == "" {
			rows, listErr := q.PlatformListCalendarEventsPage(ctx, store.PlatformListCalendarEventsPageParams{
				TenantID: p.TenantID, MailboxID: p.MailboxID, ID: cursor,
				RangeStart: timestamptz(start), RangeEnd: timestamptz(end), PageLimit: pageLimit + 1,
			})
			if listErr != nil {
				authError(c, http.StatusBadGateway, "CALENDAR_UNAVAILABLE")
				return
			}
			if len(rows) > pageLimit {
				rows = rows[:pageLimit]
				next = rows[len(rows)-1].ID
			}
			for _, row := range rows {
				view, keep, buildErr := buildListedEventView(row, start, end, "")
				if buildErr != nil {
					authError(c, http.StatusBadGateway, "CALENDAR_UNAVAILABLE")
					return
				}
				if keep {
					out = append(out, view)
				}
			}
		} else {
			pageCursor := cursor
			const maxScanPages = 25
			for range maxScanPages {
				page, listErr := q.PlatformListCalendarEventsPage(ctx, store.PlatformListCalendarEventsPageParams{
					TenantID: p.TenantID, MailboxID: p.MailboxID, ID: pageCursor,
					RangeStart: timestamptz(start), RangeEnd: timestamptz(end), PageLimit: pageLimit + 1,
				})
				if listErr != nil {
					authError(c, http.StatusBadGateway, "CALENDAR_UNAVAILABLE")
					return
				}
				hasMore := len(page) > pageLimit
				if hasMore {
					page = page[:pageLimit]
				}
				if len(page) == 0 {
					next = 0
					break
				}
				lastExamined := pageCursor
				hitLimit := false
				for _, row := range page {
					if filterCalID > 0 && row.CalendarID != filterCalID {
						lastExamined = row.ID
						continue
					}
					view, keep, buildErr := buildListedEventView(row, start, end, searchQ)
					if buildErr != nil {
						authError(c, http.StatusBadGateway, "CALENDAR_UNAVAILABLE")
						return
					}
					if keep {
						if len(out) >= pageLimit {
							next = lastExamined
							hitLimit = true
							break
						}
						out = append(out, view)
					}
					lastExamined = row.ID
				}
				if hitLimit {
					break
				}
				if !hasMore {
					next = 0
					break
				}
				pageCursor = page[len(page)-1].ID
				next = pageCursor
			}
		}
	} else {
		rows, listErr := h.Service.Q.PlatformListEvents(ctx, store.PlatformListEventsParams{
			TenantID: p.TenantID, MailboxID: p.MailboxID,
			RangeStart: timestamptz(start), RangeEnd: timestamptz(end), PageLimit: pageLimit,
		})
		if listErr != nil {
			authError(c, http.StatusBadGateway, "CALENDAR_UNAVAILABLE")
			return
		}
		for _, row := range rows {
			if cursor > 0 && row.ID <= cursor {
				continue
			}
			if filterCalID > 0 && row.CalendarID != filterCalID {
				continue
			}
			view, keep, buildErr := buildListedEventView(row, start, end, searchQ)
			if buildErr != nil {
				authError(c, http.StatusBadGateway, "CALENDAR_UNAVAILABLE")
				return
			}
			if keep {
				out = append(out, view)
			}
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].rawStartsAt != out[j].rawStartsAt {
			return out[i].rawStartsAt < out[j].rawStartsAt
		}
		return out[i].ID < out[j].ID
	})
	h.attachEventSync(c, out)
	c.JSON(http.StatusOK, gin.H{"events": out, "next_cursor": next})
}

func (h MailboxCalendarHandler) resolveTargetCalendar(ctx context.Context, p appcollab.Principal, calID int64, timezone string) (store.MailboxCalendars, int, string) {
	if calID < 0 {
		return store.MailboxCalendars{}, http.StatusBadRequest, "INVALID_PARAMS"
	}
	if calID > 0 {
		cs, ok := h.Service.Q.(calendarStore)
		if !ok {
			return store.MailboxCalendars{}, http.StatusServiceUnavailable, "CALENDAR_UNAVAILABLE"
		}
		cal, err := cs.PlatformGetCalendarByID(ctx, store.PlatformGetCalendarByIDParams{TenantID: p.TenantID, MailboxID: p.MailboxID, ID: calID})
		if errors.Is(err, pgx.ErrNoRows) {
			return store.MailboxCalendars{}, http.StatusNotFound, "CALENDAR_NOT_FOUND"
		}
		if err != nil {
			return store.MailboxCalendars{}, http.StatusBadGateway, "CALENDAR_UNAVAILABLE"
		}
		return cal, 0, ""
	}
	if cs, ok := h.Service.Q.(calendarStore); ok {
		cals, err := cs.PlatformListCalendars(ctx, store.PlatformListCalendarsParams{TenantID: p.TenantID, MailboxID: p.MailboxID})
		if err != nil {
			return store.MailboxCalendars{}, http.StatusBadGateway, "CALENDAR_UNAVAILABLE"
		}
		if len(cals) > 0 {
			minID := lowestCalendarID(cals)
			for _, cal := range cals {
				if cal.ID == minID {
					return cal, 0, ""
				}
			}
			return cals[0], 0, ""
		}
	}
	cal, err := h.Service.EnsureCalendar(ctx, p, newDefaultCalendarName, timezone)
	if errors.Is(err, collab.ErrInvalidEvent) {
		return store.MailboxCalendars{}, http.StatusBadRequest, "INVALID_PARAMS"
	}
	if err != nil {
		return store.MailboxCalendars{}, http.StatusBadGateway, "CALENDAR_UNAVAILABLE"
	}
	return cal, 0, ""
}

// CreateEvent stores one normalized event on the target or default calendar.
func (h MailboxCalendarHandler) CreateEvent(c *gin.Context) {
	p, ok := h.principal(c)
	if !ok {
		return
	}
	var req eventRequest
	if !bindMailboxMessage(c, &req) {
		return
	}
	event, ok := eventFrom(c, req)
	if !ok {
		return
	}
	ctx := platformCtx(c)
	cal, status, errCode := h.resolveTargetCalendar(ctx, p, req.CalendarID, event.Timezone)
	if errCode != "" {
		authError(c, status, errCode)
		return
	}
	if h.schedCreate(c, p, cal.ID, req, event) {
		return
	}
	row, err := h.Service.CreateEvent(ctx, p, cal.ID, req.UID, event)
	if appcollab.IsReadOnlySource(err) {
		authError(c, http.StatusForbidden, "READ_ONLY_SOURCE")
		return
	}
	if appcollab.IsSyncGuardRejection(err) {
		writeSchedError(c, err)
		return
	}
	if errors.Is(err, collab.ErrInvalidEvent) {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	if errors.Is(err, appcollab.ErrConflict) {
		authError(c, http.StatusConflict, "EVENT_CONFLICT")
		return
	}
	if err != nil {
		authError(c, http.StatusBadGateway, "CALENDAR_UNAVAILABLE")
		return
	}
	view, err := formatEventRow(store.MailboxEvents(row))
	if err != nil {
		authError(c, http.StatusBadGateway, "CALENDAR_UNAVAILABLE")
		return
	}
	publishBestEffortWorkspaceEvent(c.Request.Context(), h.EventPublisher, h.Pool, p.TenantID, "calendar.event.created.v1", map[string]any{
		"tenant_id":   p.TenantID,
		"mailbox_id":  p.MailboxID,
		"calendar_id": cal.ID,
		"event_id":    row.ID,
		"uid":         row.Uid,
		"summary":     row.Summary,
	})
	c.JSON(http.StatusCreated, view)
}

func preserveAttendeeStatuses(event collab.Event, rawAttendees []byte) collab.Event {
	if len(event.Attendees) == 0 {
		return event
	}
	_, rawStatus := appcollab.DecodeAttendees(rawAttendees)
	if len(rawStatus) == 0 {
		return event
	}
	existingStatus := make(map[string]string, len(rawStatus))
	for k, v := range rawStatus {
		normKey := strings.ToLower(strings.TrimSpace(k))
		if normKey != "" && collab.ValidPartStat(v) {
			existingStatus[normKey] = v
		}
	}
	if len(existingStatus) == 0 {
		return event
	}
	merged := make(map[string]string, len(event.Attendees))
	for _, email := range event.Attendees {
		if explicit, ok := event.AttendeeStatus[email]; ok && collab.ValidPartStat(explicit) {
			merged[email] = explicit
			continue
		}
		if stored, ok := existingStatus[email]; ok {
			merged[email] = stored
		}
	}
	if len(merged) > 0 {
		event.AttendeeStatus = merged
	}
	return event
}

func (h MailboxCalendarHandler) writeMoveEventCalendarError(ctx context.Context, c *gin.Context, cs calendarStore, p appcollab.Principal, calID int64, err error) {
	if errors.Is(err, pgx.ErrNoRows) {
		if _, calErr := cs.PlatformGetCalendarByID(ctx, store.PlatformGetCalendarByIDParams{TenantID: p.TenantID, MailboxID: p.MailboxID, ID: calID}); errors.Is(calErr, pgx.ErrNoRows) {
			authError(c, http.StatusNotFound, "CALENDAR_NOT_FOUND")
			return
		} else if calErr != nil {
			authError(c, http.StatusBadGateway, "CALENDAR_UNAVAILABLE")
			return
		}
		authError(c, http.StatusConflict, "EVENT_CONFLICT")
		return
	}
	h.writeUpdateEventError(c, err)
}

// UpdateEvent requires the version the user last read.
func (h MailboxCalendarHandler) UpdateEvent(c *gin.Context) {
	p, ok := h.principal(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	var req eventRequest
	if !bindMailboxMessage(c, &req) || req.Version <= 0 || req.CalendarID < 0 {
		if !c.IsAborted() {
			authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		}
		return
	}
	event, ok := eventFrom(c, req)
	if !ok {
		return
	}
	if h.schedUpdate(c, p, id, req, event) {
		return
	}
	ctx := platformCtx(c)
	var currentCalID int64
	if req.RecurrenceID != "" {
		var good bool
		event, good = h.occurrenceEdit(c, p, id, req.Version, req.RecurrenceID, event)
		if !good {
			return
		}
		if req.CalendarID > 0 {
			existingRow, getErr := h.Service.Q.PlatformGetEvent(ctx, store.PlatformGetEventParams{TenantID: p.TenantID, MailboxID: p.MailboxID, ID: id})
			if errors.Is(getErr, pgx.ErrNoRows) {
				authError(c, http.StatusConflict, "EVENT_CONFLICT")
				return
			}
			if getErr != nil {
				authError(c, http.StatusBadGateway, "CALENDAR_UNAVAILABLE")
				return
			}
			currentCalID = existingRow.CalendarID
		}
	} else {
		existingRow, getErr := h.Service.Q.PlatformGetEvent(ctx, store.PlatformGetEventParams{TenantID: p.TenantID, MailboxID: p.MailboxID, ID: id})
		if errors.Is(getErr, pgx.ErrNoRows) {
			authError(c, http.StatusConflict, "EVENT_CONFLICT")
			return
		}
		if getErr != nil {
			authError(c, http.StatusBadGateway, "CALENDAR_UNAVAILABLE")
			return
		}
		currentCalID = existingRow.CalendarID
		event = preserveAttendeeStatuses(event, existingRow.Attendees)
	}

	moveCalendar := req.CalendarID > 0 && req.CalendarID != currentCalID
	var cs calendarStore
	if moveCalendar {
		var csOK bool
		cs, csOK = h.Service.Q.(calendarStore)
		if !csOK {
			authError(c, http.StatusServiceUnavailable, "CALENDAR_UNAVAILABLE")
			return
		}
	}

	var resultRow store.MailboxEvents
	if moveCalendar && h.Pool != nil {
		tx, txErr := h.Pool.MailboxTx(c.Request.Context(), p.TenantID, p.MailboxID)
		if txErr != nil {
			authError(c, http.StatusBadGateway, "CALENDAR_UNAVAILABLE")
			return
		}
		defer func() { _ = tx.Rollback(context.Background()) }()
		q := db.Queries(tx)
		if _, calErr := q.PlatformGetCalendarByID(ctx, store.PlatformGetCalendarByIDParams{TenantID: p.TenantID, MailboxID: p.MailboxID, ID: req.CalendarID}); calErr != nil {
			if errors.Is(calErr, pgx.ErrNoRows) {
				authError(c, http.StatusNotFound, "CALENDAR_NOT_FOUND")
				return
			}
			authError(c, http.StatusBadGateway, "CALENDAR_UNAVAILABLE")
			return
		}
		updated, upErr := (appcollab.Service{Q: q}).UpdateEvent(ctx, p, id, req.Version, event)
		if upErr != nil {
			h.writeUpdateEventError(c, upErr)
			return
		}
		moved, moveErr := q.PlatformUpdateEventCalendar(ctx, store.PlatformUpdateEventCalendarParams{
			TenantID: p.TenantID, MailboxID: p.MailboxID, ID: id, CalendarID: req.CalendarID, Version: updated.Version,
		})
		if moveErr != nil {
			h.writeMoveEventCalendarError(ctx, c, q, p, req.CalendarID, moveErr)
			return
		}
		if commitErr := tx.Commit(c.Request.Context()); commitErr != nil {
			authError(c, http.StatusBadGateway, "CALENDAR_UNAVAILABLE")
			return
		}
		resultRow = store.MailboxEvents(moved)
	} else {
		if moveCalendar {
			if _, calErr := cs.PlatformGetCalendarByID(ctx, store.PlatformGetCalendarByIDParams{TenantID: p.TenantID, MailboxID: p.MailboxID, ID: req.CalendarID}); calErr != nil {
				if errors.Is(calErr, pgx.ErrNoRows) {
					authError(c, http.StatusNotFound, "CALENDAR_NOT_FOUND")
					return
				}
				authError(c, http.StatusBadGateway, "CALENDAR_UNAVAILABLE")
				return
			}
		}
		updated, upErr := h.Service.UpdateEvent(ctx, p, id, req.Version, event)
		if upErr != nil {
			h.writeUpdateEventError(c, upErr)
			return
		}
		resultRow = store.MailboxEvents(updated)
		if moveCalendar {
			moved, moveErr := cs.PlatformUpdateEventCalendar(ctx, store.PlatformUpdateEventCalendarParams{
				TenantID: p.TenantID, MailboxID: p.MailboxID, ID: id, CalendarID: req.CalendarID, Version: updated.Version,
			})
			if moveErr != nil {
				h.writeMoveEventCalendarError(ctx, c, cs, p, req.CalendarID, moveErr)
				return
			}
			resultRow = store.MailboxEvents(moved)
		}
	}

	view, err := formatEventRow(resultRow)
	if err != nil {
		authError(c, http.StatusBadGateway, "CALENDAR_UNAVAILABLE")
		return
	}
	publishBestEffortWorkspaceEvent(c.Request.Context(), h.EventPublisher, h.Pool, p.TenantID, "calendar.event.updated.v1", map[string]any{
		"tenant_id":   p.TenantID,
		"mailbox_id":  p.MailboxID,
		"calendar_id": resultRow.CalendarID,
		"event_id":    resultRow.ID,
		"uid":         resultRow.Uid,
		"summary":     resultRow.Summary,
		"version":     resultRow.Version,
	})
	c.JSON(http.StatusOK, view)
}

func (h MailboxCalendarHandler) writeUpdateEventError(c *gin.Context, err error) {
	if appcollab.IsReadOnlySource(err) {
		authError(c, http.StatusForbidden, "READ_ONLY_SOURCE")
		return
	}
	if appcollab.IsSyncGuardRejection(err) {
		writeSchedError(c, err)
		return
	}
	if errors.Is(err, collab.ErrInvalidEvent) {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	if errors.Is(err, appcollab.ErrConflict) || errors.Is(err, pgx.ErrNoRows) {
		authError(c, http.StatusConflict, "EVENT_CONFLICT")
		return
	}
	authError(c, http.StatusBadGateway, "CALENDAR_UNAVAILABLE")
}

// DeleteEvent tombstones one event at the expected version.
func (h MailboxCalendarHandler) DeleteEvent(c *gin.Context) {
	p, ok := h.principal(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	version, verr := strconv.ParseInt(c.Query("version"), 10, 64)
	if err != nil || verr != nil || id <= 0 || version <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	if h.schedDelete(c, p, id, version) {
		return
	}
	if c.Query("recurrence_id") != "" {
		h.deleteOccurrence(c, p, id, version)
		return
	}
	session, _ := middleware.GetMailboxSession(c)
	if c.Query("notify") == "attendees" {
		h.cancelWithNotice(c, session, p, id, version)
		return
	}
	if _, err = h.Service.Q.PlatformDeleteEvent(platformCtx(c), store.PlatformDeleteEventParams{TenantID: p.TenantID, MailboxID: p.MailboxID, ID: id, Version: version}); err != nil {
		if appcollab.IsReadOnlySource(err) {
			authError(c, http.StatusForbidden, "READ_ONLY_SOURCE")
			return
		}
		if appcollab.IsSyncGuardRejection(err) {
			writeSchedError(c, err)
			return
		}
		if errors.Is(err, pgx.ErrNoRows) {
			authError(c, http.StatusConflict, "EVENT_CONFLICT")
			return
		}
		authError(c, http.StatusBadGateway, "CALENDAR_UNAVAILABLE")
		return
	}
	c.JSON(http.StatusOK, gin.H{"deleted": true})
}

// ExportCalendarICS streams every event in the requested calendar (or all active
// calendars when calendar_id is omitted) as a single iCalendar (RFC 5545) document.
// Optional from/to bound the stored window; the default covers a wide
// historical/future range so a full export is the default behavior.
// GET /mailbox/calendars/export.ics
func (h MailboxCalendarHandler) ExportCalendarICS(c *gin.Context) {
	p, ok := h.principal(c)
	if !ok {
		return
	}
	start := time.Now().AddDate(-10, 0, 0)
	end := time.Now().AddDate(10, 0, 0)
	if raw := c.Query("from"); raw != "" {
		parsed, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			authError(c, http.StatusBadRequest, "INVALID_PARAMS")
			return
		}
		start = parsed
	}
	if raw := c.Query("to"); raw != "" {
		parsed, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			authError(c, http.StatusBadRequest, "INVALID_PARAMS")
			return
		}
		end = parsed
	}
	var filterCalID int64
	if raw := strings.TrimSpace(c.Query("calendar_id")); raw != "" {
		parsed, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || parsed <= 0 {
			authError(c, http.StatusBadRequest, "INVALID_PARAMS")
			return
		}
		filterCalID = parsed
	}
	ctx := platformCtx(c)
	if filterCalID > 0 {
		if cs, ok := h.Service.Q.(calendarStore); ok {
			if _, err := cs.PlatformGetCalendarByID(ctx, store.PlatformGetCalendarByIDParams{TenantID: p.TenantID, MailboxID: p.MailboxID, ID: filterCalID}); err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					authError(c, http.StatusNotFound, "CALENDAR_NOT_FOUND")
					return
				}
				authError(c, http.StatusBadGateway, "CALENDAR_UNAVAILABLE")
				return
			}
		}
	}

	var rows []store.MailboxEvents
	if filterCalID > 0 {
		if q, isPG := h.Service.Q.(*store.Queries); isPG {
			pageCursor := int64(0)
			const maxExportScanPages = 50
			for range maxExportScanPages {
				page, err := q.PlatformListCalendarEventsPage(ctx, store.PlatformListCalendarEventsPageParams{
					TenantID: p.TenantID, MailboxID: p.MailboxID, ID: pageCursor,
					RangeStart: timestamptz(start), RangeEnd: timestamptz(end), PageLimit: 201,
				})
				if err != nil {
					authError(c, http.StatusBadGateway, "CALENDAR_UNAVAILABLE")
					return
				}
				hasMore := len(page) > 200
				if hasMore {
					page = page[:200]
				}
				for _, row := range page {
					if row.CalendarID == filterCalID {
						rows = append(rows, row)
						if len(rows) > 1000 {
							authError(c, 413, "DATA_EXPORT_TOO_LARGE")
							return
						}
					}
				}
				if !hasMore || len(page) == 0 {
					break
				}
				pageCursor = page[len(page)-1].ID
			}
		} else {
			allRows, err := h.Service.Q.PlatformListEvents(ctx, store.PlatformListEventsParams{
				TenantID: p.TenantID, MailboxID: p.MailboxID,
				RangeStart: timestamptz(start), RangeEnd: timestamptz(end), PageLimit: 1001,
			})
			if err != nil {
				authError(c, http.StatusBadGateway, "CALENDAR_UNAVAILABLE")
				return
			}
			for _, row := range allRows {
				if row.CalendarID == filterCalID {
					rows = append(rows, row)
				}
			}
		}
	} else {
		var err error
		rows, err = h.Service.Q.PlatformListEvents(ctx, store.PlatformListEventsParams{
			TenantID: p.TenantID, MailboxID: p.MailboxID,
			RangeStart: timestamptz(start), RangeEnd: timestamptz(end), PageLimit: 1001,
		})
		if err != nil {
			authError(c, http.StatusBadGateway, "CALENDAR_UNAVAILABLE")
			return
		}
	}
	if len(rows) > 1000 {
		authError(c, 413, "DATA_EXPORT_TOO_LARGE")
		return
	}
	events := make([]collab.Event, 0, len(rows))
	for _, row := range rows {
		event, _, err := appcollab.EventFromRow(row)
		if err != nil {
			authError(c, 503, "CALENDAR_UNAVAILABLE")
			return
		}
		events = append(events, event)
	}
	body, err := collab.Calendar(events)
	if err != nil {
		authError(c, http.StatusBadGateway, "CALENDAR_UNAVAILABLE")
		return
	}
	c.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": "calendar.ics"}))
	c.Data(http.StatusOK, "text/calendar; charset=utf-8", []byte(body))
}

// ExportEvent returns a single stored event as an attached text/calendar body.
func (h MailboxCalendarHandler) ExportEvent(c *gin.Context) {
	p, ok := h.principal(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	row, err := h.Service.Q.PlatformGetEvent(platformCtx(c), store.PlatformGetEventParams{TenantID: p.TenantID, MailboxID: p.MailboxID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		authError(c, http.StatusNotFound, "EVENT_NOT_FOUND")
		return
	}
	if err != nil {
		authError(c, http.StatusBadGateway, "CALENDAR_UNAVAILABLE")
		return
	}
	event, _, err := appcollab.EventFromRow(row)
	if err != nil {
		authError(c, 503, "CALENDAR_UNAVAILABLE")
		return
	}
	body, err := collab.ICalendar(event)
	if err != nil {
		authError(c, http.StatusBadGateway, "CALENDAR_UNAVAILABLE")
		return
	}
	c.Data(http.StatusOK, "text/calendar; charset=utf-8", []byte(body))
}

// ImportEvent parses one uploaded iCalendar body and stores the event it
// describes for the authenticated mailbox.
func (h MailboxCalendarHandler) ImportEvent(c *gin.Context) {
	p, ok := h.principal(c)
	if !ok {
		return
	}
	raw, err := c.GetRawData()
	if err != nil || len(raw) == 0 || len(raw) > 200000 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	event, err := collab.ParseICalendar(string(raw))
	if err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	ctx := platformCtx(c)
	cal, status, errCode := h.resolveTargetCalendar(ctx, p, 0, event.Timezone)
	if errCode != "" {
		authError(c, status, errCode)
		return
	}
	// M5 T2b：导入进可写链路覆盖的日历时剥离 ORGANIZER / ATTENDEE（导入永远不会向任何人发邀请）。
	imported := []collab.Event{event}
	stripped, sok := h.schedStripImport(c, p.TenantID, p.MailboxID, cal.ID, imported)
	if !sok {
		return
	}
	event = imported[0]
	row, err := h.Service.CreateEvent(ctx, p, cal.ID, "", event)
	if appcollab.IsReadOnlySource(err) {
		authError(c, http.StatusForbidden, "READ_ONLY_SOURCE")
		return
	}
	if appcollab.IsSyncGuardRejection(err) {
		writeSchedError(c, err)
		return
	}
	if err != nil {
		authError(c, http.StatusBadGateway, "CALENDAR_UNAVAILABLE")
		return
	}
	view, err := formatEventRow(store.MailboxEvents(row))
	if err != nil {
		authError(c, http.StatusBadGateway, "CALENDAR_UNAVAILABLE")
		return
	}
	publishBestEffortWorkspaceEvent(c.Request.Context(), h.EventPublisher, h.Pool, p.TenantID, "calendar.event.created.v1", map[string]any{
		"tenant_id":   p.TenantID,
		"mailbox_id":  p.MailboxID,
		"calendar_id": cal.ID,
		"event_id":    row.ID,
		"uid":         row.Uid,
		"summary":     row.Summary,
	})
	if stripped > 0 {
		c.JSON(http.StatusCreated, struct {
			calendarEventView
			Stripped int `json:"stripped_scheduling_fields"`
		}{view, stripped})
		return
	}
	c.JSON(http.StatusCreated, view)
}

func eventFrom(c *gin.Context, req eventRequest) (collab.Event, bool) {
	start, err := time.Parse(time.RFC3339, req.StartsAt)
	if err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return collab.Event{}, false
	}
	end, err := time.Parse(time.RFC3339, req.EndsAt)
	if err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return collab.Event{}, false
	}
	event, err := collab.NormalizeEvent(collab.Event{
		Summary: req.Summary, Description: req.Description, Location: req.Location,
		StartsAt: start, EndsAt: end, AllDay: req.AllDay, Timezone: req.Timezone,
		ReminderMinutes: req.Reminders, RRule: req.RRule, Status: req.Status, RecurrenceID: req.RecurrenceID, Overrides: req.Overrides,
		Attendees: req.Attendees, AttendeeStatus: req.AttendeeStatus,
	})
	if err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return collab.Event{}, false
	}
	return event, true
}

func eventWindow(c *gin.Context) (time.Time, time.Time, bool) {
	now := time.Now().UTC()
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 1, 0)
	if raw := c.Query("start"); raw != "" {
		parsed, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			authError(c, http.StatusBadRequest, "INVALID_PARAMS")
			return time.Time{}, time.Time{}, false
		}
		start = parsed.UTC()
	}
	if raw := c.Query("end"); raw != "" {
		parsed, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			authError(c, http.StatusBadRequest, "INVALID_PARAMS")
			return time.Time{}, time.Time{}, false
		}
		end = parsed.UTC()
	}
	if !end.After(start) {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return time.Time{}, time.Time{}, false
	}
	return start, end, true
}

func timestamptz(t time.Time) int64 {
	return timeutil.Micro(t.UTC())
}

// ImportEventsCSV parses an uploaded CSV of events and stores the rows it
// describes for the authenticated mailbox.
func (h MailboxCalendarHandler) ImportEventsCSV(c *gin.Context) {
	p, ok := h.principal(c)
	if !ok {
		return
	}
	raw, err := c.GetRawData()
	if err != nil || len(raw) == 0 || len(raw) > 1000000 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	events, err := collab.ParseEventsCSV(string(raw))
	if err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	ctx := platformCtx(c)
	cal, status, errCode := h.resolveTargetCalendar(ctx, p, 0, "UTC")
	if errCode != "" {
		authError(c, status, errCode)
		return
	}
	// M5 T2b：导入进可写链路覆盖的日历时剥离 ORGANIZER / ATTENDEE，并把剥离个数告知调用方。
	stripped, sok := h.schedStripImport(c, p.TenantID, p.MailboxID, cal.ID, events)
	if !sok {
		return
	}
	for _, event := range events {
		if _, err = h.Service.CreateEvent(ctx, p, cal.ID, "", event); err != nil {
			if appcollab.IsReadOnlySource(err) {
				authError(c, http.StatusForbidden, "READ_ONLY_SOURCE")
				return
			}
			if appcollab.IsSyncGuardRejection(err) {
				writeSchedError(c, err)
				return
			}
			authError(c, http.StatusBadGateway, "CALENDAR_UNAVAILABLE")
			return
		}
	}
	if stripped > 0 {
		c.JSON(http.StatusCreated, gin.H{"imported": len(events), "stripped_scheduling_fields": stripped})
		return
	}
	c.JSON(http.StatusCreated, gin.H{"imported": len(events)})
}

type inviteRequest struct {
	// Confirm is the explicit out-of-band confirmation: no mail leaves
	// without it, regardless of the rest of the payload.
	Confirm bool   `json:"confirm"`
	Method  string `json:"method"` // "request" (default) or "cancel"
}

// SendInvitations emails the stored event's attendees. The invitation is
// built from the stored row (UID and SEQUENCE come from storage, never from
// the request body) and rate limited to one burst per event version.
// POST /mailbox/calendars/events/:id/invitations
func (h MailboxCalendarHandler) SendInvitations(c *gin.Context) {
	if !h.allowInvitation(c) {
		return
	}
	p, ok := h.principal(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	var req inviteRequest
	if !bindMailboxMessage(c, &req) {
		return
	}
	method := collab.MethodRequest
	if req.Method != "" {
		switch strings.ToUpper(req.Method) {
		case collab.MethodRequest:
			method = collab.MethodRequest
		case collab.MethodCancel:
			method = collab.MethodCancel
		default:
			authError(c, http.StatusBadRequest, "INVALID_PARAMS")
			return
		}
	}
	if !req.Confirm {
		authError(c, 400, "INVALID_PARAMS")
		return
	}
	session, ok := middleware.GetMailboxSession(c)
	if !ok || session.Address == "" {
		authError(c, 401, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}
	sender, senderOK := h.invitationSender(c)
	if !senderOK {
		authError(c, 503, "WEBMAIL_DISABLED")
		return
	}
	row, err := h.Service.Q.PlatformGetEvent(platformCtx(c), store.PlatformGetEventParams{TenantID: p.TenantID, MailboxID: p.MailboxID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		authError(c, 404, "EVENT_NOT_FOUND")
		return
	}
	if err != nil {
		authError(c, 503, "CALENDAR_UNAVAILABLE")
		return
	}
	if h.schedManaged(c, row.CalendarID) {
		return
	}
	if row.Organizer != "" && !strings.EqualFold(row.Organizer, session.Address) {
		authError(c, 403, "INVITATION_ORGANIZER_REQUIRED")
		return
	}
	event, _, err := appcollab.EventFromRow(row)
	if err != nil {
		authError(c, 503, "CALENDAR_UNAVAILABLE")
		return
	}
	sequence := int(row.Sequence)
	if sequence < 0 {
		authError(c, 400, "INVALID_PARAMS")
		return
	}
	inv := collab.Invitation{UID: row.Uid, Sequence: sequence, Method: method, Organizer: session.Address, Event: event}
	if _, err = collab.InvitationICS(inv); err != nil {
		authError(c, 400, "INVALID_PARAMS")
		return
	}
	finish, err := h.claimCalendarInvitation(c, p, row, method, false)
	if !invitationClaimError(c, err) {
		return
	}
	if err = collab.SendInvitations(c, inv, true, sender); err != nil {
		authError(c, 409, "MAILBOX_SEND_UNCERTAIN")
		return
	}
	if err = finishCalendarInvitation(finish); err != nil {
		authError(c, 409, "MAILBOX_SEND_UNCERTAIN")
		return
	}

	c.JSON(http.StatusAccepted, gin.H{"queued": len(event.Attendees), "sequence": sequence, "method": method})
}

type schedulingResponseBinder interface {
	PlatformBindSchedulingEvent(ctx context.Context, arg store.PlatformBindSchedulingEventParams) (int64, error)
}

// RSVPEvent handles POST /calendars/events/:id/rsvp, updating the current
// mailbox's attendee PARTSTAT (and invitation_response) on the stored event,
// and optionally sending an iTIP REPLY to an external organizer when wired.
func (h MailboxCalendarHandler) RSVPEvent(c *gin.Context) {
	p, ok := h.principal(c)
	if !ok {
		return
	}
	session, _ := middleware.GetMailboxSession(c)
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	var req struct {
		PartStat string `json:"partstat"`
		// Scope / RecurrenceID / SyncAck 是 M5 T2b 的可选追加字段（单实例应答与落地确认项）。
		Scope        string       `json:"scope"`
		RecurrenceID string       `json:"recurrence_id"`
		SyncAck      *syncAckBody `json:"sync_ack"`
	}
	if !bindMailboxMessage(c, &req) {
		return
	}
	partstat := strings.ToLower(strings.TrimSpace(req.PartStat))
	switch partstat {
	case collab.PartStatAccepted, collab.PartStatTentative, collab.PartStatDeclined:
	default:
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	if h.schedRSVP(c, p, id, partstat, req.Scope, req.RecurrenceID, req.SyncAck) {
		return
	}

	ctx := platformCtx(c)
	row, err := h.Service.Q.PlatformGetEvent(ctx, store.PlatformGetEventParams{TenantID: p.TenantID, MailboxID: p.MailboxID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		authError(c, http.StatusNotFound, "EVENT_NOT_FOUND")
		return
	}
	if err != nil {
		authError(c, http.StatusBadGateway, "CALENDAR_UNAVAILABLE")
		return
	}
	event, _, err := appcollab.EventFromRow(row)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "CALENDAR_UNAVAILABLE")
		return
	}

	addr := strings.ToLower(strings.TrimSpace(session.Address))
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
		event.AttendeeStatus[addr] = partstat
	}

	if _, upErr := h.Service.UpdateEvent(ctx, p, id, row.Version, event); upErr != nil {
		h.writeUpdateEventError(c, upErr)
		return
	}

	if row.Organizer != "" {
		if binder, canBind := h.Service.Q.(schedulingResponseBinder); canBind {
			_, _ = binder.PlatformBindSchedulingEvent(ctx, store.PlatformBindSchedulingEventParams{
				TenantID:           p.TenantID,
				MailboxID:          p.MailboxID,
				ID:                 id,
				Organizer:          row.Organizer,
				InvitationSequence: row.InvitationSequence,
				InvitationStamp:    row.InvitationStamp,
				InvitationDigest:   row.InvitationDigest,
				InvitationResponse: partstat,
			})
		}
	}

	// Best-effort iTIP REPLY to external organizer when Submitter is wired.
	if h.Submitter != nil && row.Organizer != "" && addr != "" && !strings.EqualFold(row.Organizer, addr) {
		allowed := true
		if h.MaySend != nil {
			allowed, _ = h.MaySend(c, p.TenantID, p.MailboxID)
		}
		if allowed {
			password, hasPass := "", true
			if h.Vault != nil {
				password, hasPass = recoverSessionPassword(c, h.Vault, h.calendarSecrets())
			}
			if hasPass {
				replyEvent := event
				replyEvent.UID = row.Uid
				if ics, icsErr := collab.ResponseICS(replyEvent, row.Organizer, addr, partstat, int(row.InvitationSequence), time.Now().UTC()); icsErr == nil {
					sendCtx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
					defer cancel()
					_, _ = h.Submitter.Send(sendCtx, session.Address, password, webmail.Outgoing{
						From:    addr,
						To:      []string{row.Organizer},
						Subject: "Re: " + event.Summary,
						Text:    fmt.Sprintf("%s: %s", partstat, event.Summary),
						Attachments: []webmail.OutgoingAttachment{{
							Filename:    "response.ics",
							ContentType: "text/calendar; charset=utf-8; method=REPLY",
							Content:     []byte(ics),
						}},
					})
				}
			}
		}
	}

	c.JSON(http.StatusOK, gin.H{"ok": true, "partstat": partstat})
}
