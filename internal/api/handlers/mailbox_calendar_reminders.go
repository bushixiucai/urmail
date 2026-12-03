package handlers

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/timeutil"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/store"
)

type calendarReminderStore interface {
	PlatformListCalendarReminders(ctx context.Context, arg store.PlatformListCalendarRemindersParams) ([]store.PlatformListCalendarRemindersRow, error)
	PlatformAcknowledgeCalendarReminder(ctx context.Context, arg store.PlatformAcknowledgeCalendarReminderParams) (int64, error)
}

type calendarReminderView struct {
	ID        int64           `json:"id"`
	Payload   json.RawMessage `json:"payload"`
	CreatedAt string          `json:"created_at"`
}

func (h MailboxCalendarHandler) reminderStore() (calendarReminderStore, bool) {
	if h.Pool != nil {
		return db.Queries(h.Pool), true
	}
	if rs, ok := h.Service.Q.(calendarReminderStore); ok && rs != nil {
		return rs, true
	}
	return nil, false
}

// RegisterCalendarReminderRoutes exposes only the authenticated mailbox's
// persisted DISPLAY notifications and explicit acknowledgment.
func RegisterCalendarReminderRoutes(group *gin.RouterGroup, h MailboxCalendarHandler) {
	group.GET("/calendars/reminders", h.listReminders)
	group.POST("/calendars/reminders/:reminder_id/ack", h.acknowledgeReminder)
}

func (h MailboxCalendarHandler) listReminders(c *gin.Context) {
	p, ok := h.principal(c)
	if !ok {
		return
	}
	rs, ok := h.reminderStore()
	if !ok {
		authError(c, 503, "CALENDAR_UNAVAILABLE")
		return
	}
	pctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	rows, err := rs.PlatformListCalendarReminders(pctx, store.PlatformListCalendarRemindersParams{TenantID: p.TenantID, MailboxID: p.MailboxID})
	if err != nil {
		authError(c, 503, "CALENDAR_UNAVAILABLE")
		return
	}
	out := make([]calendarReminderView, 0, len(rows))
	for _, row := range rows {
		payload := json.RawMessage(row.Payload)
		if len(payload) == 0 {
			payload = json.RawMessage("{}")
		}
		out = append(out, calendarReminderView{
			ID:        row.ID,
			Payload:   payload,
			CreatedAt: timeutil.FromMicro(row.CreatedAt).UTC().Format(time.RFC3339),
		})
	}
	c.JSON(200, gin.H{"reminders": out})
}

func (h MailboxCalendarHandler) acknowledgeReminder(c *gin.Context) {
	p, ok := h.principal(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("reminder_id"), 10, 64)
	if err != nil || id <= 0 {
		authError(c, 400, "INVALID_PARAMS")
		return
	}
	rs, ok := h.reminderStore()
	if !ok {
		authError(c, 503, "CALENDAR_UNAVAILABLE")
		return
	}
	pctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	n, err := rs.PlatformAcknowledgeCalendarReminder(pctx, store.PlatformAcknowledgeCalendarReminderParams{TenantID: p.TenantID, MailboxID: p.MailboxID, ID: id})
	if err != nil {
		authError(c, 503, "CALENDAR_UNAVAILABLE")
		return
	}
	if n == 0 {
		authError(c, 404, "EVENT_NOT_FOUND")
		return
	}
	c.JSON(200, gin.H{"acknowledged": true})
}
