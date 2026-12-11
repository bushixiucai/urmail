package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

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

type fakeContactStore struct {
	books       []store.MailboxAddressbooks
	contacts    []store.MailboxContacts
	groups      []store.MailboxContactGroups
	members     map[int64]map[int64]bool // groupID -> contactID -> true
	recents     []store.MailboxRecentRecipients
	nextID      int64
	renameErr   error
	deleteErr   error
	upsertCalls int
}

func (f *fakeContactStore) PlatformEnsureAddressbook(_ context.Context, arg store.PlatformEnsureAddressbookParams) (store.MailboxAddressbooks, error) {
	for _, book := range f.books {
		if book.TenantID == arg.TenantID && book.MailboxID == arg.MailboxID && book.Name == arg.Name {
			return store.MailboxAddressbooks{}, pgx.ErrNoRows
		}
	}
	f.nextID++
	book := store.MailboxAddressbooks{ID: f.nextID, TenantID: arg.TenantID, MailboxID: arg.MailboxID, Name: arg.Name, Version: 1}
	f.books = append(f.books, book)
	return book, nil
}
func (f *fakeContactStore) PlatformGetAddressbookByName(_ context.Context, arg store.PlatformGetAddressbookByNameParams) (store.MailboxAddressbooks, error) {
	for _, book := range f.books {
		if book.TenantID == arg.TenantID && book.MailboxID == arg.MailboxID && book.Name == arg.Name {
			return book, nil
		}
	}
	return store.MailboxAddressbooks{}, pgx.ErrNoRows
}
func (f *fakeContactStore) PlatformInsertContact(_ context.Context, arg store.PlatformInsertContactParams) (store.PlatformInsertContactRow, error) {
	return f.insertRow(arg.TenantID, arg.MailboxID, arg.AddressbookID, arg.DisplayName, arg.GivenName, arg.FamilyName, arg.Emails, arg.Phones, arg.Note, "", "", "", []byte("[]"), "", "", []byte("{}"))
}
func (f *fakeContactStore) PlatformInsertContactEnhanced(_ context.Context, arg store.PlatformInsertContactEnhancedParams) (store.PlatformInsertContactEnhancedRow, error) {
	row, err := f.insertRow(arg.TenantID, arg.MailboxID, arg.AddressbookID, arg.DisplayName, arg.GivenName, arg.FamilyName, arg.Emails, arg.Phones, arg.Note, arg.Organization, arg.Department, arg.JobTitle, arg.Addresses, arg.Birthday, arg.Photo, arg.VcardExtra)
	return store.PlatformInsertContactEnhancedRow(row), err
}
func (f *fakeContactStore) insertRow(tenantID, mailboxID, bookID int64, display, given, family string, emails, phones []byte, note, org, dept, title string, addrs []byte, bday, photo string, extra []byte) (store.PlatformInsertContactRow, error) {
	f.nextID++
	now := time.Now().UTC().UnixMicro()
	c := store.MailboxContacts{
		ID: f.nextID, TenantID: tenantID, MailboxID: mailboxID, AddressbookID: bookID, Version: 1,
		DisplayName: display, GivenName: given, FamilyName: family, Emails: emails, Phones: phones, Note: note,
		Organization: org, Department: dept, JobTitle: title, Addresses: addrs, Birthday: bday, Photo: photo, VcardExtra: extra,
		CreatedAt: now, UpdatedAt: now,
	}
	f.contacts = append(f.contacts, c)
	return store.PlatformInsertContactRow(c), nil
}
func (f *fakeContactStore) PlatformUpdateContact(_ context.Context, arg store.PlatformUpdateContactParams) (store.PlatformUpdateContactRow, error) {
	for i, c := range f.contacts {
		if c.TenantID == arg.TenantID && c.MailboxID == arg.MailboxID && c.ID == arg.ID && c.Version == arg.ExpectedVersion && c.DeletedAt == 0 {
			c.DisplayName = arg.DisplayName
			c.GivenName = arg.GivenName
			c.FamilyName = arg.FamilyName
			c.Emails = arg.Emails
			c.Phones = arg.Phones
			c.Note = arg.Note
			c.Version++
			c.UpdatedAt = time.Now().UTC().UnixMicro()
			f.contacts[i] = c
			return store.PlatformUpdateContactRow(c), nil
		}
	}
	return store.PlatformUpdateContactRow{}, pgx.ErrNoRows
}
func (f *fakeContactStore) PlatformUpdateContactEnhanced(_ context.Context, arg store.PlatformUpdateContactEnhancedParams) (store.PlatformUpdateContactEnhancedRow, error) {
	for i, c := range f.contacts {
		if c.TenantID == arg.TenantID && c.MailboxID == arg.MailboxID && c.ID == arg.ID && c.Version == arg.ExpectedVersion && c.DeletedAt == 0 {
			c.DisplayName = arg.DisplayName
			c.GivenName = arg.GivenName
			c.FamilyName = arg.FamilyName
			c.Emails = arg.Emails
			c.Phones = arg.Phones
			c.Note = arg.Note
			c.Organization = arg.Organization
			c.Department = arg.Department
			c.JobTitle = arg.JobTitle
			c.Addresses = arg.Addresses
			c.Birthday = arg.Birthday
			c.Photo = arg.Photo
			c.VcardExtra = arg.VcardExtra
			c.Version++
			c.UpdatedAt = time.Now().UTC().UnixMicro()
			f.contacts[i] = c
			return store.PlatformUpdateContactEnhancedRow(c), nil
		}
	}
	return store.PlatformUpdateContactEnhancedRow{}, pgx.ErrNoRows
}
func (f *fakeContactStore) PlatformGetContact(_ context.Context, arg store.PlatformGetContactParams) (store.MailboxContacts, error) {
	for _, c := range f.contacts {
		if c.TenantID == arg.TenantID && c.MailboxID == arg.MailboxID && c.ID == arg.ID && c.DeletedAt == 0 {
			return c, nil
		}
	}
	return store.MailboxContacts{}, pgx.ErrNoRows
}
func (f *fakeContactStore) PlatformListContacts(_ context.Context, arg store.PlatformListContactsParams) ([]store.MailboxContacts, error) {
	var out []store.MailboxContacts
	for _, row := range f.contacts {
		if row.TenantID == arg.TenantID && row.MailboxID == arg.MailboxID && row.DeletedAt == 0 {
			out = append(out, row)
		}
	}
	return out, nil
}
func (f *fakeContactStore) PlatformListContactsOrdered(ctx context.Context, arg store.PlatformListContactsOrderedParams) ([]store.MailboxContacts, error) {
	all, err := f.PlatformListContacts(ctx, store.PlatformListContactsParams(arg))
	if err != nil {
		return nil, err
	}
	if int(arg.PageLimit) > 0 && len(all) > int(arg.PageLimit) {
		all = all[:arg.PageLimit]
	}
	return all, nil
}
func (f *fakeContactStore) PlatformListContactsPage(_ context.Context, arg store.PlatformListContactsPageParams) ([]store.MailboxContacts, error) {
	var out []store.MailboxContacts
	for _, row := range f.contacts {
		if row.TenantID == arg.TenantID && row.MailboxID == arg.MailboxID && row.DeletedAt == 0 && row.ID > arg.ID {
			out = append(out, row)
			if len(out) >= int(arg.Limit) {
				break
			}
		}
	}
	return out, nil
}
func (f *fakeContactStore) PlatformSearchContacts(context.Context, store.PlatformSearchContactsParams) ([]store.MailboxContacts, error) {
	return nil, nil
}
func (f *fakeContactStore) PlatformSearchContactsRich(_ context.Context, arg store.PlatformSearchContactsRichParams) ([]store.MailboxContacts, error) {
	q := strings.ToLower(arg.Query)
	var out []store.MailboxContacts
	for _, c := range f.contacts {
		if c.TenantID != arg.TenantID || c.MailboxID != arg.MailboxID || c.DeletedAt != 0 {
			continue
		}
		hay := strings.ToLower(c.DisplayName + " " + c.GivenName + " " + c.FamilyName + " " + string(c.Emails) + " " + string(c.Phones) + " " + c.Organization + " " + c.Department + " " + c.JobTitle)
		if strings.Contains(hay, q) {
			out = append(out, c)
		}
	}
	return out, nil
}
func (f *fakeContactStore) PlatformDeleteContact(_ context.Context, arg store.PlatformDeleteContactParams) (store.PlatformDeleteContactRow, error) {
	if f.deleteErr != nil {
		return store.PlatformDeleteContactRow{}, f.deleteErr
	}
	for i, c := range f.contacts {
		if c.TenantID == arg.TenantID && c.MailboxID == arg.MailboxID && c.ID == arg.ID && c.Version == arg.Version && c.DeletedAt == 0 {
			c.DeletedAt = time.Now().UTC().UnixMicro()
			c.Version++
			f.contacts[i] = c
			return store.PlatformDeleteContactRow(c), nil
		}
	}
	return store.PlatformDeleteContactRow{}, pgx.ErrNoRows
}
func (f *fakeContactStore) PlatformInsertContactGroup(_ context.Context, arg store.PlatformInsertContactGroupParams) (store.MailboxContactGroups, error) {
	f.nextID++
	g := store.MailboxContactGroups{ID: f.nextID, TenantID: arg.TenantID, MailboxID: arg.MailboxID, AddressbookID: arg.ID, Name: arg.Name}
	f.groups = append(f.groups, g)
	return g, nil
}
func (f *fakeContactStore) PlatformDeleteContactGroup(_ context.Context, arg store.PlatformDeleteContactGroupParams) (bool, error) {
	for i, g := range f.groups {
		if g.TenantID == arg.PTenant && g.MailboxID == arg.PMailbox && g.ID == arg.PGroup && g.DeletedAt == 0 {
			f.groups[i].DeletedAt = 1
			delete(f.members, g.ID)
			return true, nil
		}
	}
	return false, nil
}
func (f *fakeContactStore) PlatformListContactGroups(_ context.Context, arg store.PlatformListContactGroupsParams) ([]store.MailboxContactGroups, error) {
	var out []store.MailboxContactGroups
	for _, g := range f.groups {
		if g.TenantID == arg.TenantID && g.MailboxID == arg.MailboxID && g.DeletedAt == 0 {
			out = append(out, g)
		}
	}
	return out, nil
}
func (f *fakeContactStore) PlatformGetContactGroup(_ context.Context, arg store.PlatformGetContactGroupParams) (store.MailboxContactGroups, error) {
	for _, g := range f.groups {
		if g.TenantID == arg.TenantID && g.MailboxID == arg.MailboxID && g.ID == arg.ID && g.DeletedAt == 0 {
			return g, nil
		}
	}
	return store.MailboxContactGroups{}, pgx.ErrNoRows
}
func (f *fakeContactStore) PlatformRenameContactGroup(_ context.Context, arg store.PlatformRenameContactGroupParams) (store.MailboxContactGroups, error) {
	if f.renameErr != nil {
		return store.MailboxContactGroups{}, f.renameErr
	}
	for i, g := range f.groups {
		if g.TenantID == arg.TenantID && g.MailboxID == arg.MailboxID && g.ID == arg.ID && g.DeletedAt == 0 {
			g.Name = arg.Name
			f.groups[i] = g
			return g, nil
		}
	}
	return store.MailboxContactGroups{}, pgx.ErrNoRows
}
func (f *fakeContactStore) PlatformInsertContactGroupMember(_ context.Context, arg store.PlatformInsertContactGroupMemberParams) (int64, error) {
	if f.members == nil {
		f.members = map[int64]map[int64]bool{}
	}
	var groupFound *store.MailboxContactGroups
	for i := range f.groups {
		g := &f.groups[i]
		if g.TenantID == arg.TenantID && g.MailboxID == arg.MailboxID && g.ID == arg.ID && g.DeletedAt == 0 {
			groupFound = g
			break
		}
	}
	var contactFound *store.MailboxContacts
	for i := range f.contacts {
		c := &f.contacts[i]
		if c.TenantID == arg.TenantID && c.MailboxID == arg.MailboxID && c.ID == arg.ID_2 && c.DeletedAt == 0 {
			contactFound = c
			break
		}
	}
	if groupFound == nil || contactFound == nil || groupFound.AddressbookID != contactFound.AddressbookID {
		return 0, nil
	}
	if f.members[arg.ID] == nil {
		f.members[arg.ID] = map[int64]bool{}
	}
	if f.members[arg.ID][arg.ID_2] {
		return 0, &pgconn.PgError{Code: "23505"}
	}
	f.members[arg.ID][arg.ID_2] = true
	return 1, nil
}
func (f *fakeContactStore) PlatformRemoveContactGroupMember(_ context.Context, arg store.PlatformRemoveContactGroupMemberParams) (int64, error) {
	if f.members[arg.GroupID] != nil && f.members[arg.GroupID][arg.ContactID] {
		delete(f.members[arg.GroupID], arg.ContactID)
		return 1, nil
	}
	return 0, nil
}
func (f *fakeContactStore) PlatformListContactGroupMembers(_ context.Context, arg store.PlatformListContactGroupMembersParams) ([]store.MailboxContacts, error) {
	var out []store.MailboxContacts
	for _, c := range f.contacts {
		if c.TenantID == arg.TenantID && c.MailboxID == arg.MailboxID && c.DeletedAt == 0 && f.members[arg.ID][c.ID] {
			out = append(out, c)
		}
	}
	return out, nil
}
func (f *fakeContactStore) PlatformListContactMemberships(_ context.Context, arg store.PlatformListContactMembershipsParams) ([]store.PlatformListContactMembershipsRow, error) {
	var out []store.PlatformListContactMembershipsRow
	for _, g := range f.groups {
		if g.TenantID != arg.TenantID || g.MailboxID != arg.MailboxID || g.DeletedAt != 0 {
			continue
		}
		for cid, ok := range f.members[g.ID] {
			if ok {
				out = append(out, store.PlatformListContactMembershipsRow{GroupID: g.ID, ContactID: cid})
			}
		}
	}
	return out, nil
}
func (f *fakeContactStore) PlatformListRecentRecipients(_ context.Context, arg store.PlatformListRecentRecipientsParams) ([]store.MailboxRecentRecipients, error) {
	var out []store.MailboxRecentRecipients
	for _, r := range f.recents {
		if r.TenantID == arg.TenantID && r.MailboxID == arg.MailboxID {
			out = append(out, r)
			if len(out) >= int(arg.PageLimit) {
				break
			}
		}
	}
	return out, nil
}
func (f *fakeContactStore) PlatformDeleteRecentRecipient(_ context.Context, arg store.PlatformDeleteRecentRecipientParams) (int64, error) {
	for i, r := range f.recents {
		if r.TenantID == arg.TenantID && r.MailboxID == arg.MailboxID && r.ID == arg.ID {
			f.recents = append(f.recents[:i], f.recents[i+1:]...)
			return 1, nil
		}
	}
	return 0, nil
}
func (f *fakeContactStore) PlatformUpsertRecentRecipient(_ context.Context, arg store.PlatformUpsertRecentRecipientParams) error {
	f.upsertCalls++
	f.nextID++
	now := time.Now().UTC().UnixMicro()
	f.recents = append(f.recents, store.MailboxRecentRecipients{
		ID: f.nextID, TenantID: arg.TenantID, MailboxID: arg.MailboxID,
		Email: strings.ToLower(strings.TrimSpace(arg.Email)), DisplayName: arg.DisplayName,
		UseCount: 1, LastUsedAt: now, CreatedAt: now,
	})
	return nil
}
func (f *fakeContactStore) PlatformEnsureCalendar(context.Context, store.PlatformEnsureCalendarParams) (store.MailboxCalendars, error) {
	return store.MailboxCalendars{}, pgx.ErrNoRows
}
func (f *fakeContactStore) PlatformGetCalendarByName(context.Context, store.PlatformGetCalendarByNameParams) (store.MailboxCalendars, error) {
	return store.MailboxCalendars{}, pgx.ErrNoRows
}
func (f *fakeContactStore) PlatformInsertEvent(context.Context, store.PlatformInsertEventParams) (store.PlatformInsertEventRow, error) {
	return store.PlatformInsertEventRow{}, pgx.ErrNoRows
}
func (f *fakeContactStore) PlatformUpdateEvent(context.Context, store.PlatformUpdateEventParams) (store.PlatformUpdateEventRow, error) {
	return store.PlatformUpdateEventRow{}, pgx.ErrNoRows
}
func (f *fakeContactStore) PlatformGetEvent(context.Context, store.PlatformGetEventParams) (store.MailboxEvents, error) {
	return store.MailboxEvents{}, pgx.ErrNoRows
}
func (f *fakeContactStore) PlatformListEvents(context.Context, store.PlatformListEventsParams) ([]store.MailboxEvents, error) {
	return nil, nil
}
func (f *fakeContactStore) PlatformDeleteEvent(context.Context, store.PlatformDeleteEventParams) (store.PlatformDeleteEventRow, error) {
	return store.PlatformDeleteEventRow{}, pgx.ErrNoRows
}
func (f *fakeContactStore) PlatformListChanges(context.Context, store.PlatformListChangesParams) ([]store.MailboxChanges, error) {
	return nil, nil
}

func newAuthedContactsTestRouter(st *fakeContactStore) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	h := MailboxContactsHandler{Service: appcollab.Service{Q: st}, GroupStore: st, Groups: st}
	g := r.Group("/api/v1/mailbox")
	g.Use(func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, webmail.Session{TenantID: 7, MailboxID: 9, Address: "alice@example.test"})
		c.Next()
	})
	g.GET("/contacts", h.ListContacts)
	g.POST("/contacts", h.CreateContact)
	g.PUT("/contacts/:id", h.UpdateContact)
	g.DELETE("/contacts/:id", h.DeleteContact)
	g.GET("/contacts/export.vcf", h.ExportContactsVCF)
	g.GET("/contacts/export.csv", h.ExportContactsCSV)
	g.POST("/contacts/import", h.ImportContact)
	g.POST("/contacts/import.csv", h.ImportContactsCSV)
	g.POST("/contacts/bulk", h.BulkContacts)
	g.GET("/contacts/recent", h.ListRecentRecipients)
	g.DELETE("/contacts/recent/:id", h.DeleteRecentRecipient)
	g.GET("/contacts/duplicates", h.ListDuplicates)
	g.POST("/contacts/merge", h.MergeContacts)
	g.GET("/contacts/groups", h.ListGroups)
	g.POST("/contacts/groups", h.CreateGroup)
	g.PUT("/contacts/groups/:id", h.RenameGroup)
	g.DELETE("/contacts/groups/:id", h.DeleteGroup)
	g.GET("/contacts/groups/:id/members", h.ListGroupMembers)
	return r
}

func TestMailboxContactsRequireSessionAndStayInMailbox(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)
	loginAttempts = newLoginLimiter()
	password := "correct-horse-battery"
	hash, err := domainMail.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	sessions := &fakeMailboxSessions{}
	st := &fakeContactStore{}
	native := &MailboxNativeHandler{Enabled: true, Auth: fakeMailboxAuth{tenantID: 7, mailboxID: 9, address: "alice@example.test", hash: hash}, Sessions: sessions, Vault: webmail.NewMemoryVault()}
	contacts := MailboxContactsHandler{Service: appcollab.Service{Q: st}}
	r := newNativeTestRouter(t, native, sessions)
	auth := r.Group("/api/v1/mailbox")
	auth.Use(middleware.RequireMailboxAuth(sessions))
	auth.GET("/contacts", contacts.ListContacts)
	auth.POST("/contacts", contacts.CreateContact)

	open := httptest.NewRecorder()
	r.ServeHTTP(open, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/mailbox/contacts", nil))
	if open.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous status=%d", open.Code)
	}
	token := loginNative(t, r, "alice@example.test", password)
	body := bytes.NewBufferString(`{"display_name":"Ada","emails":[{"address":"Ada@Example.Test"}]}`)
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/mailbox/contacts", body)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	created := httptest.NewRecorder()
	r.ServeHTTP(created, req)
	if created.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", created.Code, created.Body.String())
	}
	if len(st.contacts) != 1 || st.contacts[0].MailboxID != 9 || st.contacts[0].TenantID != 7 {
		t.Fatalf("stored=%+v", st.contacts)
	}
	listReq := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/mailbox/contacts", nil)
	listReq.Header.Set("Authorization", "Bearer "+token)
	listed := httptest.NewRecorder()
	r.ServeHTTP(listed, listReq)
	if listed.Code != http.StatusOK || !bytes.Contains(listed.Body.Bytes(), []byte("Ada")) {
		t.Fatalf("list status=%d body=%s", listed.Code, listed.Body.String())
	}
}

func TestExportContactsVCFStreamsAllContacts(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)
	loginAttempts = newLoginLimiter()
	password := "correct-horse-battery"
	hash, err := domainMail.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	sessions := &fakeMailboxSessions{}
	emails, _ := json.Marshal([]collab.Email{{Address: "ada@example.test"}})
	seed := &fakeContactStore{}
	seed.nextID = 1
	seed.contacts = []store.MailboxContacts{
		{ID: 1, TenantID: 7, MailboxID: 9, AddressbookID: 1, Version: 1, DisplayName: "Ada", Emails: emails},
		{ID: 2, TenantID: 7, MailboxID: 9, AddressbookID: 1, Version: 1, DisplayName: "Bob"},
	}
	native := &MailboxNativeHandler{Enabled: true, Auth: fakeMailboxAuth{tenantID: 7, mailboxID: 9, address: "alice@example.test", hash: hash}, Sessions: sessions, Vault: webmail.NewMemoryVault()}
	contacts := MailboxContactsHandler{Service: appcollab.Service{Q: seed}}
	r := newNativeTestRouter(t, native, sessions)
	auth := r.Group("/api/v1/mailbox")
	auth.Use(middleware.RequireMailboxAuth(sessions))
	auth.GET("/contacts/export.vcf", contacts.ExportContactsVCF)
	token := loginNative(t, r, "alice@example.test", password)
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/mailbox/contacts/export.vcf", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if strings.Count(body, "BEGIN:VCARD") != 2 || !strings.Contains(body, "Ada") || !strings.Contains(body, "ada@example.test") {
		t.Fatalf("unexpected vcard body: %q", body)
	}
}

func TestEnhancedContactJSONSerializationAndGroupSync(t *testing.T) {
	st := &fakeContactStore{}
	r := newAuthedContactsTestRouter(st)

	// Create group first
	gw := httptest.NewRecorder()
	gReq := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/mailbox/contacts/groups", strings.NewReader(`{"name":"Engineering"}`))
	gReq.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(gw, gReq)
	if gw.Code != http.StatusCreated {
		t.Fatalf("create group status=%d body=%s", gw.Code, gw.Body.String())
	}
	var gResp struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(gw.Body.Bytes(), &gResp); err != nil {
		t.Fatal(err)
	}
	gidStr := strconv.FormatInt(gResp.ID, 10)

	// Create enhanced contact assigned to group
	cw := httptest.NewRecorder()
	cReq := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/mailbox/contacts", strings.NewReader(`{
		"display_name":"Ada Lovelace",
		"emails":[{"address":"ada@example.test","label":"work"}],
		"phones":[{"number":"+15550100","label":"cell"}],
		"organization":"Analytical Co",
		"department":"Math",
		"job_title":"Architect",
		"addresses":[{"street":"1 Main","city":"London","country":"UK","label":"work"}],
		"birthday":"1815-12-10",
		"vcard_extra":{"X-ROLE":"founder"},
		"group_ids":[`+gidStr+`]
	}`))
	cReq.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(cw, cReq)
	if cw.Code != http.StatusCreated {
		t.Fatalf("create contact status=%d body=%s", cw.Code, cw.Body.String())
	}

	var view struct {
		ID         int64            `json:"id"`
		Department string           `json:"department"`
		Addresses  []collab.Address `json:"addresses"`
		VcardExtra map[string]any   `json:"vcard_extra"`
		GroupIDs   []int64          `json:"group_ids"`
		CreatedAt  string           `json:"created_at"`
		UpdatedAt  string           `json:"updated_at"`
	}
	if err := json.Unmarshal(cw.Body.Bytes(), &view); err != nil {
		t.Fatalf("decode view failed: %v body=%s", err, cw.Body.String())
	}
	if view.Department != "Math" || len(view.Addresses) != 1 || view.VcardExtra["X-ROLE"] != "founder" || len(view.GroupIDs) != 1 || view.GroupIDs[0] != gResp.ID {
		t.Fatalf("unexpected view=%+v", view)
	}
	if _, err := time.Parse(time.RFC3339, view.CreatedAt); err != nil {
		t.Fatalf("created_at not RFC3339: %q (%v)", view.CreatedAt, err)
	}

	// Search by department and group_id
	sw := httptest.NewRecorder()
	r.ServeHTTP(sw, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/mailbox/contacts?q=Math&group_id="+gidStr, nil))
	if sw.Code != http.StatusOK || !strings.Contains(sw.Body.String(), "Ada Lovelace") {
		t.Fatalf("search status=%d body=%s", sw.Code, sw.Body.String())
	}

	// List groups includes count=1
	lgw := httptest.NewRecorder()
	r.ServeHTTP(lgw, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/mailbox/contacts/groups", nil))
	if lgw.Code != http.StatusOK || !strings.Contains(lgw.Body.String(), `"count":1`) {
		t.Fatalf("list groups status=%d body=%s", lgw.Code, lgw.Body.String())
	}

	// Rename group
	rw := httptest.NewRecorder()
	rReq := httptest.NewRequestWithContext(context.Background(), http.MethodPut, "/api/v1/mailbox/contacts/groups/"+gidStr, strings.NewReader(`{"name":"R&D"}`))
	rReq.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(rw, rReq)
	var renamed struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	if rw.Code != http.StatusOK || json.Unmarshal(rw.Body.Bytes(), &renamed) != nil || renamed.Name != "R&D" {
		t.Fatalf("rename group status=%d body=%s", rw.Code, rw.Body.String())
	}

	// Export CSV includes department and formula guard
	csvW := httptest.NewRecorder()
	r.ServeHTTP(csvW, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/mailbox/contacts/export.csv", nil))
	if csvW.Code != http.StatusOK || !strings.Contains(csvW.Body.String(), "department") || !strings.Contains(csvW.Body.String(), "Math") || !strings.Contains(csvW.Body.String(), "'+15550100") {
		t.Fatalf("export csv status=%d body=%s", csvW.Code, csvW.Body.String())
	}
}

func TestBulkContactsRecentDuplicatesAndMerge(t *testing.T) {
	st := &fakeContactStore{}
	r := newAuthedContactsTestRouter(st)

	// Seed addressbook, group, 3 contacts, and 1 recent recipient
	book, _ := st.PlatformEnsureAddressbook(context.Background(), store.PlatformEnsureAddressbookParams{TenantID: 7, MailboxID: 9, Name: "Contacts"})
	grp, _ := st.PlatformInsertContactGroup(context.Background(), store.PlatformInsertContactGroupParams{TenantID: 7, MailboxID: 9, ID: book.ID, Name: "VIP"})
	emailsA, _ := json.Marshal([]collab.Email{{Address: "same@example.test"}})
	emailsB, _ := json.Marshal([]collab.Email{{Address: "same@example.test"}, {Address: "extra@example.test"}})
	phonesB, _ := json.Marshal([]collab.Phone{{Number: "+15550199"}})
	c1, _ := st.insertRow(7, 9, book.ID, "Alice", "", "", emailsA, []byte("[]"), "", "", "", "", []byte("[]"), "", "", []byte("{}"))
	c2, _ := st.insertRow(7, 9, book.ID, "Alice B", "", "", emailsB, phonesB, "", "Acme", "Ops", "", []byte("[]"), "", "", []byte("{}"))
	c3, _ := st.insertRow(7, 9, book.ID, "Bob", "", "", []byte("[]"), []byte("[]"), "", "", "", "", []byte("[]"), "", "", []byte("{}"))
	_ = st.PlatformUpsertRecentRecipient(context.Background(), store.PlatformUpsertRecentRecipientParams{TenantID: 7, MailboxID: 9, Email: "recent@example.test", DisplayName: "Recent"})

	// Bulk add_group (including c2 and c3)
	bw := httptest.NewRecorder()
	bReq := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/mailbox/contacts/bulk", strings.NewReader(`{"action":"add_group","group_id":`+strconv.FormatInt(grp.ID, 10)+`,"contact_ids":[`+strconv.FormatInt(c2.ID, 10)+`,`+strconv.FormatInt(c3.ID, 10)+`]}`))
	bReq.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(bw, bReq)
	if bw.Code != http.StatusOK || !strings.Contains(bw.Body.String(), `"affected":2`) {
		t.Fatalf("bulk add_group status=%d body=%s", bw.Code, bw.Body.String())
	}

	// List duplicates finds {c1, c2}
	dw := httptest.NewRecorder()
	r.ServeHTTP(dw, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/mailbox/contacts/duplicates", nil))
	if dw.Code != http.StatusOK || !strings.Contains(dw.Body.String(), `"reason":"email"`) {
		t.Fatalf("duplicates status=%d body=%s", dw.Code, dw.Body.String())
	}

	// Merge c2 into c1
	mw := httptest.NewRecorder()
	mReq := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/mailbox/contacts/merge", strings.NewReader(`{"primary_id":`+strconv.FormatInt(c1.ID, 10)+`,"secondary_ids":[`+strconv.FormatInt(c2.ID, 10)+`]}`))
	mReq.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(mw, mReq)
	if mw.Code != http.StatusOK || !strings.Contains(mw.Body.String(), `"merged_count":1`) || !strings.Contains(mw.Body.String(), "extra@example.test") || !strings.Contains(mw.Body.String(), `"Ops"`) {
		t.Fatalf("merge status=%d body=%s", mw.Code, mw.Body.String())
	}

	// Primary c1 inherited group membership from c2
	if !st.members[grp.ID][c1.ID] {
		t.Fatalf("expected primary contact to inherit group membership")
	}

	// Bulk delete c3
	bdw := httptest.NewRecorder()
	bdReq := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/mailbox/contacts/bulk", strings.NewReader(`{"action":"delete","contact_ids":[`+strconv.FormatInt(c3.ID, 10)+`]}`))
	bdReq.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(bdw, bdReq)
	if bdw.Code != http.StatusOK || !strings.Contains(bdw.Body.String(), `"affected":1`) {
		t.Fatalf("bulk delete status=%d body=%s", bdw.Code, bdw.Body.String())
	}

	// Recent recipients list + delete
	rrw := httptest.NewRecorder()
	r.ServeHTTP(rrw, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/mailbox/contacts/recent?limit=10", nil))
	if rrw.Code != http.StatusOK || !strings.Contains(rrw.Body.String(), "recent@example.test") {
		t.Fatalf("list recent status=%d body=%s", rrw.Code, rrw.Body.String())
	}
	drw := httptest.NewRecorder()
	r.ServeHTTP(drw, httptest.NewRequestWithContext(context.Background(), http.MethodDelete, "/api/v1/mailbox/contacts/recent/"+strconv.FormatInt(st.recents[0].ID, 10), nil))
	if drw.Code != http.StatusOK || !strings.Contains(drw.Body.String(), `"deleted":true`) {
		t.Fatalf("delete recent status=%d body=%s", drw.Code, drw.Body.String())
	}
}

func TestRecordRecentRecipientsBestEffort(t *testing.T) {
	st := &fakeContactStore{}
	names := extractRecipientDisplayNames([]string{"Alice Lovelace <Alice@Example.Test>"})
	recordRecentRecipients(context.Background(), st, 7, 9, names, []string{"Alice@Example.Test", "alice@example.test", "invalid", "bob@example.test"})
	if st.upsertCalls != 2 || len(st.recents) != 2 {
		t.Fatalf("expected 2 unique recent recipients, got calls=%d recents=%+v", st.upsertCalls, st.recents)
	}
	if st.recents[0].Email != "alice@example.test" || st.recents[0].DisplayName != "Alice Lovelace" {
		t.Fatalf("expected display name preserved, got %+v", st.recents[0])
	}
}

type errRecentRecorder struct{}

func (errRecentRecorder) PlatformUpsertRecentRecipient(context.Context, store.PlatformUpsertRecentRecipientParams) error {
	return errors.New("db down")
}

func TestRecordRecentRecipientsIgnoresErrors(t *testing.T) {
	recordRecentRecipients(context.Background(), errRecentRecorder{}, 7, 9, nil, []string{"alice@example.test"})
}

func TestContactsReviewFixes(t *testing.T) {
	st := &fakeContactStore{}
	r := newAuthedContactsTestRouter(st)

	book, _ := st.PlatformEnsureAddressbook(context.Background(), store.PlatformEnsureAddressbookParams{TenantID: 7, MailboxID: 9, Name: "Contacts"})
	grp, _ := st.PlatformInsertContactGroup(context.Background(), store.PlatformInsertContactGroupParams{TenantID: 7, MailboxID: 9, ID: book.ID, Name: "Team"})
	c1, _ := st.insertRow(7, 9, book.ID, "研发张三", "", "", []byte(`[{"address":"zhang@example.test"}]`), []byte("[]"), "", "", "技术部", "", []byte("[]"), "", "", []byte("{}"))
	_, _ = st.PlatformInsertContactGroupMember(context.Background(), store.PlatformInsertContactGroupMemberParams{TenantID: 7, MailboxID: 9, ID: grp.ID, ID_2: c1.ID})

	// CJK query up to 100 runes is accepted, >100 runes is rejected
	cjk50 := strings.Repeat("张", 50)
	cw := httptest.NewRecorder()
	r.ServeHTTP(cw, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/mailbox/contacts?q="+cjk50+"&group_id="+strconv.FormatInt(grp.ID, 10), nil))
	if cw.Code != http.StatusOK {
		t.Fatalf("expected 200 for 50 CJK runes, got %d body=%s", cw.Code, cw.Body.String())
	}
	cjk101 := strings.Repeat("张", 101)
	cwTooLong := httptest.NewRecorder()
	r.ServeHTTP(cwTooLong, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/mailbox/contacts?q="+cjk101, nil))
	if cwTooLong.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for 101 runes, got %d", cwTooLong.Code)
	}

	// Group + query filters group members cleanly
	gmw := httptest.NewRecorder()
	r.ServeHTTP(gmw, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/mailbox/contacts?q=技术部&group_id="+strconv.FormatInt(grp.ID, 10), nil))
	if gmw.Code != http.StatusOK || !strings.Contains(gmw.Body.String(), "zhang@example.test") {
		t.Fatalf("expected group member match, got %d body=%s", gmw.Code, gmw.Body.String())
	}

	// RenameGroup rejects >100 runes (matches DB constraint)
	rw := httptest.NewRecorder()
	rReq := httptest.NewRequestWithContext(context.Background(), http.MethodPut, "/api/v1/mailbox/contacts/groups/"+strconv.FormatInt(grp.ID, 10), strings.NewReader(`{"name":"`+strings.Repeat("a", 101)+`"}`))
	rReq.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(rw, rReq)
	if rw.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for 101-rune group name, got %d body=%s", rw.Code, rw.Body.String())
	}

	// Bulk delete with stale explicit version returns 409 CONTACT_CONFLICT
	bw := httptest.NewRecorder()
	bReq := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/mailbox/contacts/bulk", strings.NewReader(`{"action":"delete","contact_ids":[`+strconv.FormatInt(c1.ID, 10)+`],"versions":{"`+strconv.FormatInt(c1.ID, 10)+`":999}}`))
	bReq.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(bw, bReq)
	if bw.Code != http.StatusConflict || !strings.Contains(bw.Body.String(), "CONTACT_CONFLICT") {
		t.Fatalf("expected 409 CONTACT_CONFLICT on stale bulk delete, got %d body=%s", bw.Code, bw.Body.String())
	}

	// DecodeAttendees normalizes uppercase/whitespace email keys
	emails, status := appcollab.DecodeAttendees([]byte(`[{"email":" Ada@Example.Test ","partstat":"accepted"}]`))
	if len(emails) != 1 || emails[0] != "ada@example.test" || status["ada@example.test"] != "accepted" {
		t.Fatalf("unexpected decoded attendees: emails=%v status=%v", emails, status)
	}
}

type readOnlyContactStore struct {
	*fakeContactStore
}

func (s *readOnlyContactStore) PlatformInsertContact(context.Context, store.PlatformInsertContactParams) (store.PlatformInsertContactRow, error) {
	return store.PlatformInsertContactRow{}, &pgconn.PgError{Code: "42501", ConstraintName: "dav_sources_readonly"}
}
func (s *readOnlyContactStore) PlatformInsertContactEnhanced(context.Context, store.PlatformInsertContactEnhancedParams) (store.PlatformInsertContactEnhancedRow, error) {
	return store.PlatformInsertContactEnhancedRow{}, &pgconn.PgError{Code: "42501", ConstraintName: "dav_sources_readonly"}
}
func (s *readOnlyContactStore) PlatformUpdateContact(context.Context, store.PlatformUpdateContactParams) (store.PlatformUpdateContactRow, error) {
	return store.PlatformUpdateContactRow{}, &pgconn.PgError{Code: "42501", ConstraintName: "dav_sources_readonly"}
}
func (s *readOnlyContactStore) PlatformUpdateContactEnhanced(context.Context, store.PlatformUpdateContactEnhancedParams) (store.PlatformUpdateContactEnhancedRow, error) {
	return store.PlatformUpdateContactEnhancedRow{}, &pgconn.PgError{Code: "42501", ConstraintName: "dav_sources_readonly"}
}
func (s *readOnlyContactStore) PlatformDeleteContact(context.Context, store.PlatformDeleteContactParams) (store.PlatformDeleteContactRow, error) {
	return store.PlatformDeleteContactRow{}, &pgconn.PgError{Code: "42501", ConstraintName: "dav_sources_readonly"}
}

func TestContactsReadOnlySourceReturns403(t *testing.T) {
	base := &fakeContactStore{}
	book, _ := base.PlatformEnsureAddressbook(context.Background(), store.PlatformEnsureAddressbookParams{TenantID: 7, MailboxID: 9, Name: "Contacts"})
	c1, _ := base.insertRow(7, 9, book.ID, "Alice", "", "", []byte(`[{"address":"alice@example.test"}]`), []byte("[]"), "", "", "", "", []byte("[]"), "", "", []byte("{}"))
	c2, _ := base.insertRow(7, 9, book.ID, "Bob", "", "", []byte(`[{"address":"bob@example.test"}]`), []byte("[]"), "", "", "", "", []byte("[]"), "", "", []byte("{}"))

	ro := &readOnlyContactStore{fakeContactStore: base}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	h := MailboxContactsHandler{Service: appcollab.Service{Q: ro}, GroupStore: ro, Groups: ro}
	r.Use(func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, webmail.Session{TenantID: 7, MailboxID: 9, Address: "owner@example.test"})
		c.Next()
	})
	r.POST("/contacts", h.CreateContact)
	r.PUT("/contacts/:id", h.UpdateContact)
	r.DELETE("/contacts/:id", h.DeleteContact)
	r.POST("/contacts/import", h.ImportContact)
	r.POST("/contacts/import.csv", h.ImportContactsCSV)
	r.POST("/contacts/bulk", h.BulkContacts)
	r.POST("/contacts/merge", h.MergeContacts)

	cases := []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{"CreateContact", http.MethodPost, "/contacts", `{"display_name":"Carol","emails":[{"address":"carol@example.test"}]}`},
		{"UpdateContact", http.MethodPut, "/contacts/" + strconv.FormatInt(c1.ID, 10), `{"version":1,"display_name":"Alice2","emails":[{"address":"alice@example.test"}]}`},
		{"DeleteContact", http.MethodDelete, "/contacts/" + strconv.FormatInt(c1.ID, 10) + "?version=1", ""},
		{"ImportContact", http.MethodPost, "/contacts/import", "BEGIN:VCARD\r\nVERSION:3.0\r\nFN:Carol\r\nEMAIL:carol@example.test\r\nEND:VCARD\r\n"},
		{"ImportContactsCSV", http.MethodPost, "/contacts/import.csv", "display_name,email\nCarol,carol@example.test\n"},
		{"BulkContacts", http.MethodPost, "/contacts/bulk", `{"action":"delete","contact_ids":[` + strconv.FormatInt(c1.ID, 10) + `]}`},
		{"MergeContacts", http.MethodPost, "/contacts/merge", `{"primary_id":` + strconv.FormatInt(c1.ID, 10) + `,"secondary_ids":[` + strconv.FormatInt(c2.ID, 10) + `]}`},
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
