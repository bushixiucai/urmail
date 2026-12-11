package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/timeutil"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	appcollab "github.com/bushixiucai/urmail/internal/collab"
	"github.com/bushixiucai/urmail/internal/domain/collab"
	domainMail "github.com/bushixiucai/urmail/internal/domain/mail"
	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/webmail"
)

type fakeReminderItem struct {
	TenantID     int64
	MailboxID    int64
	ID           int64
	Payload      []byte
	CreatedAt    int64
	Acknowledged bool
}

type fakeCalendarStore struct {
	calendars []store.MailboxCalendars
	events    []store.PlatformInsertEventRow
	listed    []store.MailboxEvents
	nextID    int64
	stored    map[int64]store.MailboxEvents
	deleted   []store.PlatformDeleteEventParams
	reminders []fakeReminderItem
}

func (f *fakeCalendarStore) put(row store.MailboxEvents) {
	if f.stored == nil {
		f.stored = map[int64]store.MailboxEvents{}
	}
	f.stored[row.ID] = row
}

func (f *fakeCalendarStore) PlatformEnsureAddressbook(context.Context, store.PlatformEnsureAddressbookParams) (store.MailboxAddressbooks, error) {
	return store.MailboxAddressbooks{}, pgx.ErrNoRows
}
func (f *fakeCalendarStore) PlatformGetAddressbookByName(context.Context, store.PlatformGetAddressbookByNameParams) (store.MailboxAddressbooks, error) {
	return store.MailboxAddressbooks{}, pgx.ErrNoRows
}
func (f *fakeCalendarStore) PlatformInsertContact(context.Context, store.PlatformInsertContactParams) (store.PlatformInsertContactRow, error) {
	return store.PlatformInsertContactRow{}, pgx.ErrNoRows
}
func (f *fakeCalendarStore) PlatformUpdateContact(context.Context, store.PlatformUpdateContactParams) (store.PlatformUpdateContactRow, error) {
	return store.PlatformUpdateContactRow{}, pgx.ErrNoRows
}
func (f *fakeCalendarStore) PlatformGetContact(context.Context, store.PlatformGetContactParams) (store.MailboxContacts, error) {
	return store.MailboxContacts{}, pgx.ErrNoRows
}
func (f *fakeCalendarStore) PlatformListContacts(context.Context, store.PlatformListContactsParams) ([]store.MailboxContacts, error) {
	return nil, nil
}
func (f *fakeCalendarStore) PlatformSearchContacts(context.Context, store.PlatformSearchContactsParams) ([]store.MailboxContacts, error) {
	return nil, nil
}
func (f *fakeCalendarStore) PlatformDeleteContact(context.Context, store.PlatformDeleteContactParams) (store.PlatformDeleteContactRow, error) {
	return store.PlatformDeleteContactRow{}, pgx.ErrNoRows
}
func (f *fakeCalendarStore) PlatformEnsureCalendar(_ context.Context, arg store.PlatformEnsureCalendarParams) (store.MailboxCalendars, error) {
	for _, cal := range f.calendars {
		if cal.TenantID == arg.TenantID && cal.MailboxID == arg.MailboxID && cal.Name == arg.Name && cal.DeletedAt == 0 {
			return store.MailboxCalendars{}, pgx.ErrNoRows
		}
	}
	f.nextID++
	now := timeutil.Micro(time.Date(2026, 3, 1, 8, 0, 0, 0, time.UTC))
	cal := store.MailboxCalendars{
		ID: f.nextID, TenantID: arg.TenantID, MailboxID: arg.MailboxID,
		Name: arg.Name, Timezone: arg.Timezone, Color: collab.DefaultCalendarColor,
		Version: 1, CreatedAt: now, UpdatedAt: now,
	}
	f.calendars = append(f.calendars, cal)
	return cal, nil
}
func (f *fakeCalendarStore) PlatformGetCalendarByName(_ context.Context, arg store.PlatformGetCalendarByNameParams) (store.MailboxCalendars, error) {
	for _, cal := range f.calendars {
		if cal.TenantID == arg.TenantID && cal.MailboxID == arg.MailboxID && cal.Name == arg.Name && cal.DeletedAt == 0 {
			return cal, nil
		}
	}
	return store.MailboxCalendars{}, pgx.ErrNoRows
}
func (f *fakeCalendarStore) PlatformListCalendars(_ context.Context, arg store.PlatformListCalendarsParams) ([]store.MailboxCalendars, error) {
	out := make([]store.MailboxCalendars, 0, len(f.calendars))
	for _, cal := range f.calendars {
		if cal.TenantID == arg.TenantID && cal.MailboxID == arg.MailboxID && cal.DeletedAt == 0 {
			out = append(out, cal)
		}
	}
	return out, nil
}
func (f *fakeCalendarStore) PlatformGetCalendarByID(_ context.Context, arg store.PlatformGetCalendarByIDParams) (store.MailboxCalendars, error) {
	for _, cal := range f.calendars {
		if cal.TenantID == arg.TenantID && cal.MailboxID == arg.MailboxID && cal.ID == arg.ID && cal.DeletedAt == 0 {
			return cal, nil
		}
	}
	return store.MailboxCalendars{}, pgx.ErrNoRows
}
func (f *fakeCalendarStore) PlatformInsertCalendar(_ context.Context, arg store.PlatformInsertCalendarParams) (store.MailboxCalendars, error) {
	for _, cal := range f.calendars {
		if cal.TenantID == arg.TenantID && cal.MailboxID == arg.MailboxID && cal.Name == arg.Name && cal.DeletedAt == 0 {
			return store.MailboxCalendars{}, &pgconn.PgError{Code: "23505"}
		}
	}
	f.nextID++
	now := timeutil.Micro(time.Date(2026, 3, 1, 8, 0, 0, 0, time.UTC))
	cal := store.MailboxCalendars{
		ID: f.nextID, TenantID: arg.TenantID, MailboxID: arg.MailboxID,
		Name: arg.Name, Timezone: arg.Timezone, Color: arg.Color,
		Version: 1, CreatedAt: now, UpdatedAt: now,
	}
	f.calendars = append(f.calendars, cal)
	return cal, nil
}
func (f *fakeCalendarStore) PlatformUpdateCalendar(_ context.Context, arg store.PlatformUpdateCalendarParams) (store.MailboxCalendars, error) {
	idx := -1
	for i, cal := range f.calendars {
		if cal.TenantID == arg.TenantID && cal.MailboxID == arg.MailboxID && cal.DeletedAt == 0 {
			if cal.ID == arg.ID {
				idx = i
			} else if cal.Name == arg.Name {
				return store.MailboxCalendars{}, &pgconn.PgError{Code: "23505"}
			}
		}
	}
	if idx < 0 {
		return store.MailboxCalendars{}, pgx.ErrNoRows
	}
	if arg.ExpectedVersion > 0 && f.calendars[idx].Version != arg.ExpectedVersion {
		return store.MailboxCalendars{}, pgx.ErrNoRows
	}
	f.calendars[idx].Name = arg.Name
	f.calendars[idx].Timezone = arg.Timezone
	f.calendars[idx].Color = arg.Color
	f.calendars[idx].Version++
	f.calendars[idx].UpdatedAt = timeutil.Micro(time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC))
	return f.calendars[idx], nil
}
func (f *fakeCalendarStore) PlatformSoftDeleteCalendar(_ context.Context, arg store.PlatformSoftDeleteCalendarParams) (store.MailboxCalendars, error) {
	for i, cal := range f.calendars {
		if cal.TenantID == arg.TenantID && cal.MailboxID == arg.MailboxID && cal.ID == arg.ID && cal.DeletedAt == 0 {
			if arg.ExpectedVersion > 0 && cal.Version != arg.ExpectedVersion {
				return store.MailboxCalendars{}, pgx.ErrNoRows
			}
			now := timeutil.Micro(time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC))
			f.calendars[i].DeletedAt = now
			f.calendars[i].Version++
			f.calendars[i].UpdatedAt = now
			return f.calendars[i], nil
		}
	}
	return store.MailboxCalendars{}, pgx.ErrNoRows
}
func (f *fakeCalendarStore) PlatformSoftDeleteEventsByCalendar(_ context.Context, arg store.PlatformSoftDeleteEventsByCalendarParams) error {
	now := timeutil.Micro(time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC))
	for id, row := range f.stored {
		if row.TenantID == arg.TenantID && row.MailboxID == arg.MailboxID && row.CalendarID == arg.CalendarID && row.DeletedAt == 0 {
			row.DeletedAt = now
			row.Status = "cancelled" //nolint:misspell // RFC 5545 value
			row.Version++
			row.Sequence++
			f.stored[id] = row
		}
	}
	return nil
}
func (f *fakeCalendarStore) PlatformUpdateEventCalendar(_ context.Context, arg store.PlatformUpdateEventCalendarParams) (store.PlatformUpdateEventCalendarRow, error) {
	row, ok := f.stored[arg.ID]
	if !ok || row.TenantID != arg.TenantID || row.MailboxID != arg.MailboxID || row.Version != arg.Version || row.DeletedAt != 0 {
		return store.PlatformUpdateEventCalendarRow{}, pgx.ErrNoRows
	}
	calOK := false
	for _, cal := range f.calendars {
		if cal.TenantID == arg.TenantID && cal.MailboxID == arg.MailboxID && cal.ID == arg.CalendarID && cal.DeletedAt == 0 {
			calOK = true
			break
		}
	}
	if !calOK {
		return store.PlatformUpdateEventCalendarRow{}, pgx.ErrNoRows
	}
	row.CalendarID = arg.CalendarID
	row.Version++
	row.UpdatedAt = timeutil.Micro(time.Date(2026, 3, 1, 9, 30, 0, 0, time.UTC))
	f.put(row)
	return store.PlatformUpdateEventCalendarRow(row), nil
}
func (f *fakeCalendarStore) PlatformListCalendarReminders(_ context.Context, arg store.PlatformListCalendarRemindersParams) ([]store.PlatformListCalendarRemindersRow, error) {
	out := make([]store.PlatformListCalendarRemindersRow, 0, len(f.reminders))
	for _, r := range f.reminders {
		if r.TenantID == arg.TenantID && r.MailboxID == arg.MailboxID && !r.Acknowledged {
			out = append(out, store.PlatformListCalendarRemindersRow{ID: r.ID, Payload: r.Payload, CreatedAt: r.CreatedAt})
		}
	}
	return out, nil
}
func (f *fakeCalendarStore) PlatformAcknowledgeCalendarReminder(_ context.Context, arg store.PlatformAcknowledgeCalendarReminderParams) (int64, error) {
	for i, r := range f.reminders {
		if r.TenantID == arg.TenantID && r.MailboxID == arg.MailboxID && r.ID == arg.ID && !r.Acknowledged {
			f.reminders[i].Acknowledged = true
			return 1, nil
		}
	}
	return 0, nil
}
func (f *fakeCalendarStore) PlatformInsertEvent(_ context.Context, arg store.PlatformInsertEventParams) (store.PlatformInsertEventRow, error) {
	f.nextID++
	now := timeutil.Micro(time.Date(2026, 3, 1, 8, 0, 0, 0, time.UTC))
	row := store.PlatformInsertEventRow{
		ID: f.nextID, TenantID: arg.TenantID, MailboxID: arg.MailboxID, CalendarID: arg.CalendarID,
		Uid: arg.Uid, Version: 1, Summary: arg.Summary, Description: arg.Description, Location: arg.Location,
		StartsAt: arg.StartsAt, EndsAt: arg.EndsAt, AllDay: arg.AllDay, Timezone: arg.Timezone,
		Rrule: arg.Rrule, Status: arg.Status, CreatedAt: now, UpdatedAt: now,
		Attendees: arg.Attendees, RecurrenceOverrides: arg.RecurrenceOverrides, Reminders: arg.Reminders,
	}
	f.events = append(f.events, row)
	f.put(store.MailboxEvents(row))
	return row, nil
}
func (f *fakeCalendarStore) PlatformUpdateEvent(_ context.Context, arg store.PlatformUpdateEventParams) (store.PlatformUpdateEventRow, error) {
	row, ok := f.stored[arg.ID]
	if !ok || row.Version != arg.ExpectedVersion || row.DeletedAt != 0 {
		return store.PlatformUpdateEventRow{}, pgx.ErrNoRows
	}
	row.Summary = arg.Summary
	row.Description = arg.Description
	row.Location = arg.Location
	row.StartsAt = arg.StartsAt
	row.EndsAt = arg.EndsAt
	row.AllDay = arg.AllDay
	row.Timezone = arg.Timezone
	row.Rrule = arg.Rrule
	row.Status = arg.Status
	row.Attendees = arg.Attendees
	row.RecurrenceOverrides = arg.RecurrenceOverrides
	row.Reminders = arg.Reminders
	row.Version++
	row.Sequence++
	row.UpdatedAt = timeutil.Micro(time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC))
	f.put(row)
	return store.PlatformUpdateEventRow(row), nil
}
func (f *fakeCalendarStore) PlatformGetEvent(_ context.Context, arg store.PlatformGetEventParams) (store.MailboxEvents, error) {
	if row, ok := f.stored[arg.ID]; ok && row.TenantID == arg.TenantID && row.MailboxID == arg.MailboxID && row.DeletedAt == 0 {
		return row, nil
	}
	return store.MailboxEvents{}, pgx.ErrNoRows
}
func (f *fakeCalendarStore) PlatformListEvents(_ context.Context, arg store.PlatformListEventsParams) ([]store.MailboxEvents, error) {
	if len(f.listed) > 0 {
		return f.listed, nil
	}
	if len(f.stored) > 0 {
		out := make([]store.MailboxEvents, 0, len(f.stored))
		for _, row := range f.stored {
			if row.TenantID == arg.TenantID && row.MailboxID == arg.MailboxID && row.DeletedAt == 0 {
				out = append(out, row)
			}
		}
		return out, nil
	}
	out := make([]store.MailboxEvents, 0, len(f.events))
	for _, row := range f.events {
		out = append(out, store.MailboxEvents(row))
	}
	return out, nil
}
func (f *fakeCalendarStore) PlatformDeleteEvent(_ context.Context, arg store.PlatformDeleteEventParams) (store.PlatformDeleteEventRow, error) {
	row, ok := f.stored[arg.ID]
	if !ok || row.Version != arg.Version {
		return store.PlatformDeleteEventRow{}, pgx.ErrNoRows
	}
	f.deleted = append(f.deleted, arg)
	delete(f.stored, arg.ID)
	return store.PlatformDeleteEventRow{ID: row.ID, TenantID: row.TenantID, MailboxID: row.MailboxID, Uid: row.Uid, Version: row.Version, Status: row.Status, Attendees: row.Attendees}, nil
}
func (f *fakeCalendarStore) PlatformListChanges(context.Context, store.PlatformListChangesParams) ([]store.MailboxChanges, error) {
	return nil, nil
}

func TestMailboxCalendarRequireSessionAndStayInMailbox(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)
	loginAttempts = newLoginLimiter()
	password := "correct-horse-battery"
	hash, err := domainMail.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	sessions := &fakeMailboxSessions{}
	store := &fakeCalendarStore{}
	native := &MailboxNativeHandler{Enabled: true, Auth: fakeMailboxAuth{tenantID: 7, mailboxID: 9, address: "alice@example.test", hash: hash}, Sessions: sessions, Vault: webmail.NewMemoryVault()}
	calendar := MailboxCalendarHandler{Service: appcollab.Service{Q: store}}
	r := newNativeTestRouter(t, native, sessions)
	auth := r.Group("/api/v1/mailbox")
	auth.Use(middleware.RequireMailboxAuth(sessions))
	auth.GET("/calendars/events", calendar.ListEvents)
	auth.POST("/calendars/events", calendar.CreateEvent)

	open := httptest.NewRecorder()
	r.ServeHTTP(open, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/mailbox/calendars/events", nil))
	if open.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous status=%d", open.Code)
	}
	token := loginNative(t, r, "alice@example.test", password)
	body := bytes.NewBufferString(`{"summary":"Standup","starts_at":"2026-03-02T09:00:00Z","ends_at":"2026-03-02T10:00:00Z","timezone":"UTC"}`)
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/mailbox/calendars/events", body)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	created := httptest.NewRecorder()
	r.ServeHTTP(created, req)
	if created.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", created.Code, created.Body.String())
	}
	if len(store.events) != 1 || store.events[0].MailboxID != 9 || store.events[0].TenantID != 7 {
		t.Fatalf("stored=%+v", store.events)
	}
	listReq := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/mailbox/calendars/events?start=2026-03-01T00:00:00Z&end=2026-03-04T00:00:00Z", nil)
	listReq.Header.Set("Authorization", "Bearer "+token)
	listed := httptest.NewRecorder()
	r.ServeHTTP(listed, listReq)
	if listed.Code != http.StatusOK || !bytes.Contains(listed.Body.Bytes(), []byte("Standup")) || !bytes.Contains(listed.Body.Bytes(), []byte("2026-03-02T09:00:00Z")) {
		t.Fatalf("list status=%d body=%s", listed.Code, listed.Body.String())
	}
}

func TestExportCalendarICSMergesAllEvents(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)
	loginAttempts = newLoginLimiter()
	password := "correct-horse-battery"
	hash, err := domainMail.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	sessions := &fakeMailboxSessions{}
	starts := timeutil.Micro(time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC))
	ends := timeutil.Micro(time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC))
	seed := &fakeCalendarStore{listed: []store.MailboxEvents{
		{ID: 1, TenantID: 7, MailboxID: 9, Uid: "uid-1", Version: 1, Summary: "One", StartsAt: starts, EndsAt: ends, Timezone: "UTC", Status: "confirmed"},
		{ID: 2, TenantID: 7, MailboxID: 9, Uid: "uid-2", Version: 1, Summary: "Two", StartsAt: starts, EndsAt: ends, Timezone: "UTC", Status: "confirmed"},
	}}
	native := &MailboxNativeHandler{Enabled: true, Auth: fakeMailboxAuth{tenantID: 7, mailboxID: 9, address: "alice@example.test", hash: hash}, Sessions: sessions, Vault: webmail.NewMemoryVault()}
	calendar := MailboxCalendarHandler{Service: appcollab.Service{Q: seed}}
	r := newNativeTestRouter(t, native, sessions)
	auth := r.Group("/api/v1/mailbox")
	auth.Use(middleware.RequireMailboxAuth(sessions))
	auth.GET("/calendars/export.ics", calendar.ExportCalendarICS)
	token := loginNative(t, r, "alice@example.test", password)
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/mailbox/calendars/export.ics", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if strings.Count(body, "BEGIN:VEVENT") != 2 || strings.Count(body, "BEGIN:VCALENDAR") != 1 || !strings.Contains(body, "One") || !strings.Contains(body, "Two") {
		t.Fatalf("unexpected ics body: %q", body)
	}
}

func setupCalendarTestEnv(t *testing.T) (*gin.Engine, *fakeCalendarStore, string) {
	t.Helper()
	gin.SetMode(gin.ReleaseMode)
	loginAttempts = newLoginLimiter()
	password := "correct-horse-battery"
	hash, err := domainMail.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	sessions := &fakeMailboxSessions{}
	calStore := &fakeCalendarStore{}
	native := &MailboxNativeHandler{
		Enabled:  true,
		Auth:     fakeMailboxAuth{tenantID: 7, mailboxID: 9, address: "alice@example.test", hash: hash},
		Sessions: sessions,
		Vault:    webmail.NewMemoryVault(),
	}
	h := MailboxCalendarHandler{Service: appcollab.Service{Q: calStore}}
	r := newNativeTestRouter(t, native, sessions)
	auth := r.Group("/api/v1/mailbox")
	auth.Use(middleware.RequireMailboxAuth(sessions))
	auth.GET("/calendars", h.ListCalendars)
	auth.POST("/calendars", h.CreateCalendar)
	auth.PUT("/calendars/:id", h.UpdateCalendar)
	auth.DELETE("/calendars/:id", h.DeleteCalendar)
	auth.GET("/calendars/events", h.ListEvents)
	auth.POST("/calendars/events", h.CreateEvent)
	auth.POST("/calendars/events/:id/rsvp", h.RSVPEvent)
	auth.PUT("/calendars/events/:id", h.UpdateEvent)
	auth.DELETE("/calendars/events/:id", h.DeleteEvent)
	auth.GET("/calendars/export.ics", h.ExportCalendarICS)
	auth.POST("/calendars/import", h.ImportEvent)
	RegisterCalendarReminderRoutes(auth, h)
	token := loginNative(t, r, "alice@example.test", password)
	return r, calStore, token
}

func doCalendarReq(t *testing.T, r *gin.Engine, token, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(context.Background(), method, "/api/v1/mailbox"+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func assertRFC3339(t *testing.T, v any, field string) {
	t.Helper()
	s, ok := v.(string)
	if !ok || s == "" {
		t.Fatalf("%s expected RFC3339 string, got %T (%v)", field, v, v)
	}
	if _, err := time.Parse(time.RFC3339, s); err != nil {
		t.Fatalf("%s=%q not RFC3339: %v", field, s, err)
	}
}

func TestCalendarEventSerializationCreateUpdateImportList(t *testing.T) {
	r, _, token := setupCalendarTestEnv(t)

	createBody := `{
		"summary": "Planning",
		"description": "Q2 roadmap",
		"location": "Room 101",
		"starts_at": "2026-03-02T09:00:00Z",
		"ends_at": "2026-03-02T10:00:00Z",
		"timezone": "UTC",
		"rrule": "FREQ=DAILY;COUNT=2",
		"reminders": [15, 60],
		"attendees": ["ada@example.test", "bob@example.test"],
		"recurrence_overrides": [{
			"recurrence_id": "2026-03-03T09:00:00Z",
			"summary": "Planning shifted",
			"starts_at": "2026-03-03T11:00:00Z",
			"ends_at": "2026-03-03T12:00:00Z",
			"status": "confirmed"
		}]
	}`
	w := doCalendarReq(t, r, token, http.MethodPost, "/calendars/events", createBody)
	if w.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", w.Code, w.Body.String())
	}
	var created map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if calID, ok := created["calendar_id"].(float64); !ok || calID <= 0 {
		t.Fatalf("calendar_id missing: %+v", created["calendar_id"])
	}
	assertRFC3339(t, created["starts_at"], "starts_at")
	assertRFC3339(t, created["ends_at"], "ends_at")
	assertRFC3339(t, created["created_at"], "created_at")
	assertRFC3339(t, created["updated_at"], "updated_at")
	for _, hidden := range []string{"deleted_at", "invitation_stamp", "reminder_scanned_at"} {
		if _, leaked := created[hidden]; leaked {
			t.Fatalf("internal timestamp field %q leaked in JSON response: %+v", hidden, created)
		}
	}

	attendees, ok := created["attendees"].([]any)
	if !ok || len(attendees) != 2 {
		t.Fatalf("attendees should be JSON array of 2 objects, got %T %+v", created["attendees"], created["attendees"])
	}
	firstAtt := attendees[0].(map[string]any)
	if firstAtt["email"] != "ada@example.test" || firstAtt["partstat"] != "needs-action" {
		t.Fatalf("unexpected attendee=%+v", firstAtt)
	}
	reminders, ok := created["reminders"].([]any)
	if !ok || len(reminders) != 2 || reminders[0].(float64) != 15 || reminders[1].(float64) != 60 {
		t.Fatalf("reminders should be [15,60], got %T %+v", created["reminders"], created["reminders"])
	}
	overrides, ok := created["recurrence_overrides"].([]any)
	if !ok || len(overrides) != 1 {
		t.Fatalf("recurrence_overrides should be JSON array of 1 object, got %T %+v", created["recurrence_overrides"], created["recurrence_overrides"])
	}

	icsBody := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Test//EN\r\nBEGIN:VEVENT\r\nUID:imp-1@urmail\r\nDTSTART:20260304T100000Z\r\nDTEND:20260304T110000Z\r\nSUMMARY:Imported\r\nATTENDEE;PARTSTAT=ACCEPTED:mailto:ada@example.test\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
	iw := doCalendarReq(t, r, token, http.MethodPost, "/calendars/import", icsBody)
	if iw.Code != http.StatusCreated {
		t.Fatalf("import status=%d body=%s", iw.Code, iw.Body.String())
	}
	var imported map[string]any
	if err := json.Unmarshal(iw.Body.Bytes(), &imported); err != nil {
		t.Fatal(err)
	}
	assertRFC3339(t, imported["created_at"], "import.created_at")
	impAtt, ok := imported["attendees"].([]any)
	if !ok || len(impAtt) != 1 || impAtt[0].(map[string]any)["partstat"] != "accepted" {
		t.Fatalf("imported attendees=%+v", imported["attendees"])
	}
}

func TestUpdateEventPreservesAttendeeRSVPAndMovesCalendar(t *testing.T) {
	r, calStore, token := setupCalendarTestEnv(t)

	// Create two calendars: default (id=1) and Work (id=2).
	if w := doCalendarReq(t, r, token, http.MethodGet, "/calendars", ""); w.Code != http.StatusOK {
		t.Fatalf("list cals=%d body=%s", w.Code, w.Body.String())
	}
	w2 := doCalendarReq(t, r, token, http.MethodPost, "/calendars", `{"name":"Work","timezone":"UTC","color":"#226688"}`)
	if w2.Code != http.StatusCreated {
		t.Fatalf("create cal2=%d body=%s", w2.Code, w2.Body.String())
	}
	var cal2 map[string]any
	_ = json.Unmarshal(w2.Body.Bytes(), &cal2)
	cal2ID := int64(cal2["id"].(float64))

	// Create event with ada (mixed-case stored key, accepted) and bob (declined) stored.
	attendeesRaw, _ := json.Marshal([]map[string]string{
		{"email": "  Ada@Example.Test ", "partstat": "accepted"},
		{"email": "bob@example.test", "partstat": "declined"},
	})
	starts := timeutil.Micro(time.Date(2026, 3, 5, 9, 0, 0, 0, time.UTC))
	ends := timeutil.Micro(time.Date(2026, 3, 5, 10, 0, 0, 0, time.UTC))
	calStore.put(store.MailboxEvents{
		ID: 50, TenantID: 7, MailboxID: 9, CalendarID: 1, Uid: "ev-50@urmail",
		Version: 1, Summary: "Sync", StartsAt: starts, EndsAt: ends,
		Timezone: "UTC", Status: "confirmed", Attendees: attendeesRaw,
	})

	// Update keeping ada, dropping bob, adding carol, and moving to cal2.
	updateBody, _ := json.Marshal(map[string]any{
		"version":     1,
		"calendar_id": cal2ID,
		"summary":     "Sync Updated",
		"starts_at":   "2026-03-05T09:00:00Z",
		"ends_at":     "2026-03-05T10:00:00Z",
		"timezone":    "UTC",
		"attendees":   []string{"ada@example.test", "carol@example.test"},
	})
	uw := doCalendarReq(t, r, token, http.MethodPut, "/calendars/events/50", string(updateBody))
	if uw.Code != http.StatusOK {
		t.Fatalf("update=%d body=%s", uw.Code, uw.Body.String())
	}
	var updated map[string]any
	if err := json.Unmarshal(uw.Body.Bytes(), &updated); err != nil {
		t.Fatal(err)
	}
	if int64(updated["calendar_id"].(float64)) != cal2ID {
		t.Fatalf("expected calendar_id=%d got %v", cal2ID, updated["calendar_id"])
	}
	if int64(updated["version"].(float64)) != 3 {
		t.Fatalf("expected version=3 (update + move), got %v", updated["version"])
	}
	attList := updated["attendees"].([]any)
	if len(attList) != 2 {
		t.Fatalf("expected 2 attendees, got %+v", attList)
	}
	gotStatus := map[string]string{}
	for _, item := range attList {
		m := item.(map[string]any)
		gotStatus[m["email"].(string)] = m["partstat"].(string)
	}
	if gotStatus["ada@example.test"] != "accepted" {
		t.Fatalf("ada RSVP should be preserved as accepted, got %+v", gotStatus)
	}
	if gotStatus["carol@example.test"] != "needs-action" {
		t.Fatalf("carol RSVP should be needs-action, got %+v", gotStatus)
	}
	if _, hasBob := gotStatus["bob@example.test"]; hasBob {
		t.Fatalf("removed attendee bob still present: %+v", gotStatus)
	}

	// Moving to missing calendar returns 404 CALENDAR_NOT_FOUND.
	badMove := doCalendarReq(t, r, token, http.MethodPut, "/calendars/events/50", `{"version":3,"calendar_id":999,"summary":"Sync","starts_at":"2026-03-05T09:00:00Z","ends_at":"2026-03-05T10:00:00Z","timezone":"UTC"}`)
	if badMove.Code != http.StatusNotFound || !strings.Contains(badMove.Body.String(), "CALENDAR_NOT_FOUND") {
		t.Fatalf("expected 404 CALENDAR_NOT_FOUND, got %d %s", badMove.Code, badMove.Body.String())
	}
}

func TestListEventsOrderingSearchAndCalendarFilterAndExport(t *testing.T) {
	r, calStore, token := setupCalendarTestEnv(t)

	_, _ = calStore.PlatformInsertCalendar(context.Background(), store.PlatformInsertCalendarParams{TenantID: 7, MailboxID: 9, Name: "Default", Timezone: "UTC", Color: "#C4704F"})
	cal2, _ := calStore.PlatformInsertCalendar(context.Background(), store.PlatformInsertCalendarParams{TenantID: 7, MailboxID: 9, Name: "Work", Timezone: "UTC", Color: "#112233"})

	t1 := timeutil.Micro(time.Date(2026, 3, 10, 9, 0, 0, 0, time.UTC))
	t2 := timeutil.Micro(time.Date(2026, 3, 12, 9, 0, 0, 0, time.UTC))
	calStore.put(store.MailboxEvents{ID: 30, TenantID: 7, MailboxID: 9, CalendarID: 1, Uid: "u30", Version: 1, Summary: "Late Default", StartsAt: t2, EndsAt: t2 + 3600_000_000, Timezone: "UTC", Status: "confirmed"})
	calStore.put(store.MailboxEvents{ID: 20, TenantID: 7, MailboxID: 9, CalendarID: cal2.ID, Uid: "u20", Version: 1, Summary: "Tie Second", Description: "Budget review", StartsAt: t1, EndsAt: t1 + 3600_000_000, Timezone: "UTC", Status: "confirmed"})
	calStore.put(store.MailboxEvents{ID: 10, TenantID: 7, MailboxID: 9, CalendarID: 1, Uid: "u10", Version: 1, Summary: "Tie First", StartsAt: t1, EndsAt: t1 + 3600_000_000, Timezone: "UTC", Status: "confirmed"})

	// Unfiltered: ordered by (starts_at, id) ascending -> 10, 20, 30.
	w := doCalendarReq(t, r, token, http.MethodGet, "/calendars/events?start=2026-03-01T00:00:00Z&end=2026-03-31T00:00:00Z", "")
	if w.Code != http.StatusOK {
		t.Fatalf("list=%d body=%s", w.Code, w.Body.String())
	}
	var res struct {
		Events []map[string]any `json:"events"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &res)
	if len(res.Events) != 3 || int64(res.Events[0]["id"].(float64)) != 10 || int64(res.Events[1]["id"].(float64)) != 20 || int64(res.Events[2]["id"].(float64)) != 30 {
		t.Fatalf("unexpected ordering: %+v", res.Events)
	}

	// Filter by calendar_id.
	wCal := doCalendarReq(t, r, token, http.MethodGet, "/calendars/events?start=2026-03-01T00:00:00Z&end=2026-03-31T00:00:00Z&calendar_id=2", "")
	if wCal.Code != http.StatusOK {
		t.Fatalf("list cal2=%d body=%s", wCal.Code, wCal.Body.String())
	}
	res.Events = nil
	_ = json.Unmarshal(wCal.Body.Bytes(), &res)
	if len(res.Events) != 1 || int64(res.Events[0]["id"].(float64)) != 20 {
		t.Fatalf("calendar filter failed: %+v", res.Events)
	}

	// Search by ?q=budget (matches description).
	wQ := doCalendarReq(t, r, token, http.MethodGet, "/calendars/events?start=2026-03-01T00:00:00Z&end=2026-03-31T00:00:00Z&q=BUDGET", "")
	if wQ.Code != http.StatusOK {
		t.Fatalf("search=%d body=%s", wQ.Code, wQ.Body.String())
	}
	res.Events = nil
	_ = json.Unmarshal(wQ.Body.Bytes(), &res)
	if len(res.Events) != 1 || int64(res.Events[0]["id"].(float64)) != 20 {
		t.Fatalf("search filter failed: %+v", res.Events)
	}

	// Export single calendar ICS.
	wExp := doCalendarReq(t, r, token, http.MethodGet, "/calendars/export.ics?calendar_id=2", "")
	if wExp.Code != http.StatusOK {
		t.Fatalf("export cal2=%d body=%s", wExp.Code, wExp.Body.String())
	}
	ics := wExp.Body.String()
	if strings.Count(ics, "BEGIN:VEVENT") != 1 || !strings.Contains(ics, "Tie Second") || strings.Contains(ics, "Tie First") {
		t.Fatalf("unexpected filtered ics: %q", ics)
	}
	// Missing calendar on export -> 404 CALENDAR_NOT_FOUND.
	wExpMissing := doCalendarReq(t, r, token, http.MethodGet, "/calendars/export.ics?calendar_id=999", "")
	if wExpMissing.Code != http.StatusNotFound || !strings.Contains(wExpMissing.Body.String(), "CALENDAR_NOT_FOUND") {
		t.Fatalf("expected 404 CALENDAR_NOT_FOUND, got %d %s", wExpMissing.Code, wExpMissing.Body.String())
	}
}

func TestMultiCalendarCRUDAndValidation(t *testing.T) {
	r, calStore, token := setupCalendarTestEnv(t)

	// Initial GET /calendars creates Default calendar.
	w := doCalendarReq(t, r, token, http.MethodGet, "/calendars", "")
	if w.Code != http.StatusOK {
		t.Fatalf("list=%d body=%s", w.Code, w.Body.String())
	}
	var listRes struct {
		Calendars []calendarView `json:"calendars"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listRes); err != nil {
		t.Fatal(err)
	}
	if len(listRes.Calendars) != 1 || listRes.Calendars[0].Name != "Default" || listRes.Calendars[0].Timezone != "UTC" || listRes.Calendars[0].Color != "#C4704F" || !listRes.Calendars[0].IsDefault {
		t.Fatalf("unexpected default calendar: %+v", listRes.Calendars)
	}
	defaultID := listRes.Calendars[0].ID

	// Cannot delete last calendar.
	delLast := doCalendarReq(t, r, token, http.MethodDelete, "/calendars/1", "")
	if delLast.Code != http.StatusBadRequest || !strings.Contains(delLast.Body.String(), "CANNOT_DELETE_LAST_CALENDAR") {
		t.Fatalf("expected 400 CANNOT_DELETE_LAST_CALENDAR, got %d %s", delLast.Code, delLast.Body.String())
	}

	// Validation rejections on POST /calendars.
	for _, bad := range []string{
		`{"name":"   "}`,
		`{"name":"Work","timezone":"Mars/Olympus"}`,
		`{"name":"Work","color":"blue"}`,
	} {
		bw := doCalendarReq(t, r, token, http.MethodPost, "/calendars", bad)
		if bw.Code != http.StatusBadRequest || !strings.Contains(bw.Body.String(), "INVALID_REQUEST") {
			t.Fatalf("expected 400 INVALID_REQUEST for %s, got %d %s", bad, bw.Code, bw.Body.String())
		}
	}

	// Duplicate name -> 409 CALENDAR_CONFLICT.
	dup := doCalendarReq(t, r, token, http.MethodPost, "/calendars", `{"name":"Default"}`)
	if dup.Code != http.StatusConflict || !strings.Contains(dup.Body.String(), "CALENDAR_CONFLICT") {
		t.Fatalf("expected 409 CALENDAR_CONFLICT, got %d %s", dup.Code, dup.Body.String())
	}

	// Create second calendar with defaults and then update it.
	cw := doCalendarReq(t, r, token, http.MethodPost, "/calendars", `{"name":"  Personal  "}`)
	if cw.Code != http.StatusCreated {
		t.Fatalf("create=%d body=%s", cw.Code, cw.Body.String())
	}
	var cal2 calendarView
	_ = json.Unmarshal(cw.Body.Bytes(), &cal2)
	if cal2.Name != "Personal" || cal2.Timezone != "UTC" || cal2.Color != "#C4704F" || cal2.IsDefault {
		t.Fatalf("unexpected cal2=%+v", cal2)
	}
	assertRFC3339(t, cal2.CreatedAt, "cal2.created_at")

	uw := doCalendarReq(t, r, token, http.MethodPut, "/calendars/"+strconv.FormatInt(cal2.ID, 10), `{"name":"Work","timezone":"Asia/Shanghai","color":"#3B82F6","version":1}`)
	if uw.Code != http.StatusOK {
		t.Fatalf("update=%d body=%s", uw.Code, uw.Body.String())
	}
	var updatedCal calendarView
	_ = json.Unmarshal(uw.Body.Bytes(), &updatedCal)
	if updatedCal.Name != "Work" || updatedCal.Timezone != "Asia/Shanghai" || updatedCal.Color != "#3B82F6" || updatedCal.IsDefault || updatedCal.Version != 2 {
		t.Fatalf("unexpected updatedCal=%+v", updatedCal)
	}
	// Stale version on PUT /calendars/:id -> 409 CALENDAR_CONFLICT.
	staleUp := doCalendarReq(t, r, token, http.MethodPut, "/calendars/"+strconv.FormatInt(cal2.ID, 10), `{"name":"Work2","timezone":"UTC","color":"#3B82F6","version":1}`)
	if staleUp.Code != http.StatusConflict || !strings.Contains(staleUp.Body.String(), "CALENDAR_CONFLICT") {
		t.Fatalf("expected 409 CALENDAR_CONFLICT on stale update, got %d %s", staleUp.Code, staleUp.Body.String())
	}

	// Create event in cal2, then delete cal2 and verify its event is soft-deleted while default calendar remains.
	evResp := doCalendarReq(t, r, token, http.MethodPost, "/calendars/events", `{"calendar_id":`+strconv.FormatInt(cal2.ID, 10)+`,"summary":"Work Item","starts_at":"2026-03-10T09:00:00Z","ends_at":"2026-03-10T10:00:00Z"}`)
	if evResp.Code != http.StatusCreated {
		t.Fatalf("create event=%d body=%s", evResp.Code, evResp.Body.String())
	}
	var createdEv map[string]any
	_ = json.Unmarshal(evResp.Body.Bytes(), &createdEv)
	evID := int64(createdEv["id"].(float64))

	// Stale version on DELETE /calendars/:id -> 409 CALENDAR_CONFLICT.
	staleDel := doCalendarReq(t, r, token, http.MethodDelete, "/calendars/"+strconv.FormatInt(cal2.ID, 10)+"?version=1", "")
	if staleDel.Code != http.StatusConflict || !strings.Contains(staleDel.Body.String(), "CALENDAR_CONFLICT") {
		t.Fatalf("expected 409 CALENDAR_CONFLICT on stale delete, got %d %s", staleDel.Code, staleDel.Body.String())
	}

	dw := doCalendarReq(t, r, token, http.MethodDelete, "/calendars/"+strconv.FormatInt(cal2.ID, 10)+"?version=2", "")
	if dw.Code != http.StatusOK || !strings.Contains(dw.Body.String(), `"deleted":true`) {
		t.Fatalf("delete cal2=%d body=%s", dw.Code, dw.Body.String())
	}
	if calStore.stored[evID].DeletedAt == 0 {
		t.Fatalf("expected event %d in deleted calendar to be soft-deleted", evID)
	}
	// Deleting missing calendar -> 404 CALENDAR_NOT_FOUND (after ensuring >1 or before? Wait: now 1 calendar left -> CANNOT_DELETE_LAST_CALENDAR; check missing when 2 calendars exist).
	_, _ = calStore.PlatformInsertCalendar(context.Background(), store.PlatformInsertCalendarParams{TenantID: 7, MailboxID: 9, Name: "Extra", Timezone: "UTC", Color: "#000000"})
	missingDel := doCalendarReq(t, r, token, http.MethodDelete, "/calendars/9999", "")
	if missingDel.Code != http.StatusNotFound || !strings.Contains(missingDel.Body.String(), "CALENDAR_NOT_FOUND") {
		t.Fatalf("expected 404 CALENDAR_NOT_FOUND, got %d %s", missingDel.Code, missingDel.Body.String())
	}
	_ = defaultID
}

func TestCalendarRemindersSerializationAndAck(t *testing.T) {
	r, calStore, token := setupCalendarTestEnv(t)

	payload, _ := json.Marshal(map[string]any{
		"event_id":       101,
		"summary":        "Dentist",
		"starts_at":      "2026-03-15T10:00:00Z",
		"ends_at":        "2026-03-15T11:00:00Z",
		"timezone":       "UTC",
		"recurrence_id":  "2026-03-15T10:00:00Z",
		"minutes_before": 15,
		"fire_at":        "2026-03-15T09:45:00Z",
		"acknowledged":   false,
	})
	calStore.reminders = []fakeReminderItem{
		{
			TenantID:  7,
			MailboxID: 9,
			ID:        12,
			Payload:   payload,
			CreatedAt: timeutil.Micro(time.Date(2026, 3, 15, 9, 45, 5, 0, time.UTC)),
		},
	}

	w := doCalendarReq(t, r, token, http.MethodGet, "/calendars/reminders", "")
	if w.Code != http.StatusOK {
		t.Fatalf("reminders=%d body=%s", w.Code, w.Body.String())
	}
	var res struct {
		Reminders []map[string]any `json:"reminders"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Reminders) != 1 {
		t.Fatalf("expected 1 reminder, got %+v", res.Reminders)
	}
	item := res.Reminders[0]
	if item["created_at"] != "2026-03-15T09:45:05Z" {
		t.Fatalf("expected RFC3339 created_at, got %T (%v)", item["created_at"], item["created_at"])
	}
	pMap, ok := item["payload"].(map[string]any)
	if !ok || pMap["summary"] != "Dentist" || int64(pMap["event_id"].(float64)) != 101 {
		t.Fatalf("unexpected reminder payload=%+v", item["payload"])
	}

	ack := doCalendarReq(t, r, token, http.MethodPost, "/calendars/reminders/12/ack", "{}")
	if ack.Code != http.StatusOK || !strings.Contains(ack.Body.String(), `"acknowledged":true`) {
		t.Fatalf("ack=%d body=%s", ack.Code, ack.Body.String())
	}

	wAfter := doCalendarReq(t, r, token, http.MethodGet, "/calendars/reminders", "")
	if wAfter.Code != http.StatusOK || !strings.Contains(wAfter.Body.String(), `"reminders":[]`) {
		t.Fatalf("after ack=%d body=%s", wAfter.Code, wAfter.Body.String())
	}
}

func TestCalendarRSVPEvent(t *testing.T) {
	r, calStore, token := setupCalendarTestEnv(t)

	createBody := `{
		"summary": "Design Review",
		"starts_at": "2026-03-05T14:00:00Z",
		"ends_at": "2026-03-05T15:00:00Z",
		"timezone": "UTC",
		"attendees": ["alice@example.test", "bob@example.test"]
	}`
	wCreate := doCalendarReq(t, r, token, http.MethodPost, "/calendars/events", createBody)
	if wCreate.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", wCreate.Code, wCreate.Body.String())
	}
	var created struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(wCreate.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}

	// Case-insensitive ACCEPTED
	wRSVP := doCalendarReq(t, r, token, http.MethodPost, fmt.Sprintf("/calendars/events/%d/rsvp", created.ID), `{"partstat":"ACCEPTED"}`)
	if wRSVP.Code != http.StatusOK {
		t.Fatalf("rsvp accepted status=%d body=%s", wRSVP.Code, wRSVP.Body.String())
	}
	var rsvpResp struct {
		OK       bool   `json:"ok"`
		PartStat string `json:"partstat"`
	}
	if err := json.Unmarshal(wRSVP.Body.Bytes(), &rsvpResp); err != nil {
		t.Fatal(err)
	}
	if !rsvpResp.OK || rsvpResp.PartStat != collab.PartStatAccepted {
		t.Fatalf("unexpected rsvp response: %+v", rsvpResp)
	}

	// Verify stored attendee status updated for alice@example.test while bob@example.test kept needs-action
	row, err := calStore.PlatformGetEvent(context.Background(), store.PlatformGetEventParams{TenantID: 7, MailboxID: 9, ID: created.ID})
	if err != nil {
		t.Fatal(err)
	}
	ev, _, err := appcollab.EventFromRow(row)
	if err != nil {
		t.Fatal(err)
	}
	if ev.AttendeeStatus["alice@example.test"] != collab.PartStatAccepted {
		t.Fatalf("expected alice accepted, got %+v", ev.AttendeeStatus)
	}
	if ev.AttendeeStatus["bob@example.test"] != collab.PartStatNeedsAction {
		t.Fatalf("expected bob needs-action, got %+v", ev.AttendeeStatus)
	}

	// Update to tentative
	wTent := doCalendarReq(t, r, token, http.MethodPost, fmt.Sprintf("/calendars/events/%d/rsvp", created.ID), `{"partstat":"tentative"}`)
	if wTent.Code != http.StatusOK || !strings.Contains(wTent.Body.String(), `"partstat":"tentative"`) {
		t.Fatalf("rsvp tentative status=%d body=%s", wTent.Code, wTent.Body.String())
	}

	// Update to declined
	wDecl := doCalendarReq(t, r, token, http.MethodPost, fmt.Sprintf("/calendars/events/%d/rsvp", created.ID), `{"partstat":"declined"}`)
	if wDecl.Code != http.StatusOK || !strings.Contains(wDecl.Body.String(), `"partstat":"declined"`) {
		t.Fatalf("rsvp declined status=%d body=%s", wDecl.Code, wDecl.Body.String())
	}

	// Invalid partstat
	wBad := doCalendarReq(t, r, token, http.MethodPost, fmt.Sprintf("/calendars/events/%d/rsvp", created.ID), `{"partstat":"maybe"}`)
	if wBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid partstat, got %d", wBad.Code)
	}

	// Non-existent event
	wMissing := doCalendarReq(t, r, token, http.MethodPost, "/calendars/events/999999/rsvp", `{"partstat":"accepted"}`)
	if wMissing.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for missing event, got %d", wMissing.Code)
	}
}

type readOnlyCalendarStore struct {
	*fakeCalendarStore
}

func readOnlySourceErr() error {
	return &pgconn.PgError{Code: "42501", ConstraintName: "dav_sources_readonly"}
}

func (s *readOnlyCalendarStore) PlatformUpdateCalendar(context.Context, store.PlatformUpdateCalendarParams) (store.MailboxCalendars, error) {
	return store.MailboxCalendars{}, readOnlySourceErr()
}
func (s *readOnlyCalendarStore) PlatformSoftDeleteEventsByCalendar(context.Context, store.PlatformSoftDeleteEventsByCalendarParams) error {
	return readOnlySourceErr()
}
func (s *readOnlyCalendarStore) PlatformInsertEvent(context.Context, store.PlatformInsertEventParams) (store.PlatformInsertEventRow, error) {
	return store.PlatformInsertEventRow{}, readOnlySourceErr()
}
func (s *readOnlyCalendarStore) PlatformUpdateEvent(context.Context, store.PlatformUpdateEventParams) (store.PlatformUpdateEventRow, error) {
	return store.PlatformUpdateEventRow{}, readOnlySourceErr()
}
func (s *readOnlyCalendarStore) PlatformDeleteEvent(context.Context, store.PlatformDeleteEventParams) (store.PlatformDeleteEventRow, error) {
	return store.PlatformDeleteEventRow{}, readOnlySourceErr()
}

func TestCalendarReadOnlySourceReturns403(t *testing.T) {
	base := &fakeCalendarStore{}
	cal1, _ := base.PlatformInsertCalendar(context.Background(), store.PlatformInsertCalendarParams{TenantID: 7, MailboxID: 9, Name: "Default", Timezone: "UTC", Color: "#3b82f6"})
	cal2, _ := base.PlatformInsertCalendar(context.Background(), store.PlatformInsertCalendarParams{TenantID: 7, MailboxID: 9, Name: "Mirrored", Timezone: "UTC", Color: "#10b981"})
	ev, _ := base.PlatformInsertEvent(context.Background(), store.PlatformInsertEventParams{
		TenantID: 7, MailboxID: 9, CalendarID: cal2.ID, Uid: "ro-1", Summary: "Synced",
		StartsAt: timeutil.Micro(time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)),
		EndsAt:   timeutil.Micro(time.Date(2026, 6, 1, 11, 0, 0, 0, time.UTC)),
		Timezone: "UTC", Status: "confirmed", Attendees: []byte("[]"), RecurrenceOverrides: []byte("[]"),
	})

	ro := &readOnlyCalendarStore{fakeCalendarStore: base}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	h := MailboxCalendarHandler{Service: appcollab.Service{Q: ro}}
	r.Use(func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, webmail.Session{TenantID: 7, MailboxID: 9, Address: "owner@example.test"})
		c.Next()
	})
	r.PUT("/calendars/:id", h.UpdateCalendar)
	r.DELETE("/calendars/:id", h.DeleteCalendar)
	r.POST("/calendars/events", h.CreateEvent)
	r.PUT("/calendars/events/:id", h.UpdateEvent)
	r.DELETE("/calendars/events/:id", h.DeleteEvent)
	r.POST("/calendars/events/:id/rsvp", h.RSVPEvent)
	r.POST("/calendars/events/import", h.ImportEvent)
	r.POST("/calendars/events/import.csv", h.ImportEventsCSV)
	_ = cal1

	cases := []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{"UpdateCalendar", http.MethodPut, fmt.Sprintf("/calendars/%d", cal2.ID), `{"name":"Renamed","timezone":"UTC","color":"#10b981","version":1}`},
		{"DeleteCalendar", http.MethodDelete, fmt.Sprintf("/calendars/%d?version=1", cal2.ID), ""},
		{"CreateEvent", http.MethodPost, "/calendars/events", fmt.Sprintf(`{"calendar_id":%d,"summary":"New","starts_at":"2026-06-01T10:00:00Z","ends_at":"2026-06-01T11:00:00Z","timezone":"UTC"}`, cal2.ID)},
		{"UpdateEvent", http.MethodPut, fmt.Sprintf("/calendars/events/%d", ev.ID), `{"version":1,"summary":"Edit","starts_at":"2026-06-01T10:00:00Z","ends_at":"2026-06-01T11:00:00Z","timezone":"UTC"}`},
		{"DeleteEvent", http.MethodDelete, fmt.Sprintf("/calendars/events/%d?version=1", ev.ID), ""},
		{"RSVPEvent", http.MethodPost, fmt.Sprintf("/calendars/events/%d/rsvp", ev.ID), `{"partstat":"accepted"}`},
		{"ImportEvent", http.MethodPost, "/calendars/events/import", "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VEVENT\r\nUID:imp-1\r\nDTSTART:20260601T100000Z\r\nDTEND:20260601T110000Z\r\nSUMMARY:Imp\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"},
		{"ImportEventsCSV", http.MethodPost, "/calendars/events/import.csv", "summary,starts_at,ends_at\nImp,2026-06-01T10:00:00Z,2026-06-01T11:00:00Z\n"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(context.Background(), tc.method, tc.path, strings.NewReader(tc.body))
			if strings.HasPrefix(tc.body, "{") {
				req.Header.Set("Content-Type", "application/json")
			}
			r.ServeHTTP(w, req)
			if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "READ_ONLY_SOURCE") {
				t.Fatalf("%s: expected 403 READ_ONLY_SOURCE, got %d body=%s", tc.name, w.Code, w.Body.String())
			}
		})
	}
}
