package openmail

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/principal"
	"github.com/bushixiucai/urmail/internal/services/compliance/grants"
)

type stubStore struct {
	mu          sync.Mutex
	folders     []Folder
	threads     map[int64]Thread
	messages    map[int64]Message
	attachments map[int64]Attachment
	contacts    []Contact
	events      []CalendarEvent
	nextID      int64
}

func newStubStore() *stubStore {
	return &stubStore{
		folders: []Folder{{ID: 1, TenantID: 1, MailboxID: 10, Name: "INBOX", SpecialUse: "\\Inbox"}},
		threads: map[int64]Thread{100: {ID: 100, TenantID: 1, MailboxID: 10, Subject: "Welcome"}},
		messages: map[int64]Message{
			200: {ID: 200, TenantID: 1, MailboxID: 10, ThreadID: 100, FolderID: 1, Subject: "Welcome"},
			201: {ID: 201, TenantID: 1, MailboxID: 20, ThreadID: 101, FolderID: 2, Subject: "Other"},
		},
		attachments: map[int64]Attachment{
			300: {ID: 300, TenantID: 1, MailboxID: 10, MessageID: 200, Filename: "doc.pdf"},
		},
		nextID: 1000,
	}
}

func (s *stubStore) ListFolders(_ context.Context, tenantID, mailboxID int64) ([]Folder, error) {
	var out []Folder
	for _, f := range s.folders {
		if f.TenantID == tenantID && f.MailboxID == mailboxID {
			out = append(out, f)
		}
	}
	return out, nil
}

func (s *stubStore) ListThreads(_ context.Context, tenantID, mailboxID int64, _ ListOptions) ([]Thread, error) {
	var out []Thread
	for _, th := range s.threads {
		if th.TenantID == tenantID && th.MailboxID == mailboxID {
			out = append(out, th)
		}
	}
	return out, nil
}

func (s *stubStore) GetThread(_ context.Context, tenantID, mailboxID, threadID int64) (*Thread, error) {
	th, ok := s.threads[threadID]
	if !ok || th.TenantID != tenantID || th.MailboxID != mailboxID {
		return nil, ErrNotFound
	}
	return &th, nil
}

func (s *stubStore) ListMessages(_ context.Context, tenantID, mailboxID int64, _ ListOptions) ([]Message, error) {
	var out []Message
	for _, m := range s.messages {
		if m.TenantID == tenantID && m.MailboxID == mailboxID {
			out = append(out, m)
		}
	}
	return out, nil
}

func (s *stubStore) GetMessage(_ context.Context, tenantID, mailboxID, messageID int64) (*Message, error) {
	m, ok := s.messages[messageID]
	if !ok || m.TenantID != tenantID || m.MailboxID != mailboxID {
		return nil, ErrNotFound
	}
	return &m, nil
}

func (s *stubStore) GetAttachment(_ context.Context, tenantID, mailboxID, messageID, attachmentID int64) (*Attachment, error) {
	a, ok := s.attachments[attachmentID]
	if !ok || a.TenantID != tenantID || a.MailboxID != mailboxID || a.MessageID != messageID {
		return nil, ErrNotFound
	}
	return &a, nil
}

func (s *stubStore) UpdateMessageFlags(_ context.Context, tenantID, mailboxID, messageID int64, flags FlagsUpdate) (*Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.messages[messageID]
	if !ok || m.TenantID != tenantID || m.MailboxID != mailboxID {
		return nil, ErrNotFound
	}
	if flags.Read != nil {
		m.Read = *flags.Read
	}
	if flags.Starred != nil {
		m.Starred = *flags.Starred
	}
	if flags.Archive != nil {
		m.Archived = *flags.Archive
	}
	if flags.Spam != nil {
		m.Spam = *flags.Spam
	}
	s.messages[messageID] = m
	return &m, nil
}

func (s *stubStore) ListContacts(_ context.Context, tenantID, mailboxID int64, _ ListOptions) ([]Contact, error) {
	var out []Contact
	for _, c := range s.contacts {
		if c.TenantID == tenantID && c.MailboxID == mailboxID {
			out = append(out, c)
		}
	}
	return out, nil
}

func (s *stubStore) CreateContact(_ context.Context, _ int64, _ int64, c Contact) (Contact, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextID++
	c.ID = s.nextID
	s.contacts = append(s.contacts, c)
	return c, nil
}

func (s *stubStore) ListCalendarEvents(_ context.Context, tenantID, mailboxID int64, _ ListOptions) ([]CalendarEvent, error) {
	var out []CalendarEvent
	for _, ev := range s.events {
		if ev.TenantID == tenantID && ev.MailboxID == mailboxID {
			out = append(out, ev)
		}
	}
	return out, nil
}

func (s *stubStore) CreateCalendarEvent(_ context.Context, _ int64, _ int64, ev CalendarEvent) (CalendarEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextID++
	ev.ID = s.nextID
	s.events = append(s.events, ev)
	return ev, nil
}

type stubGrantStore struct {
	mu     sync.Mutex
	grants map[int64]grants.Grant
	audits []grants.AuditEntry
	nextID int64
}

func (s *stubGrantStore) CreateGrant(_ context.Context, g grants.Grant) (grants.Grant, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextID++
	g.ID = s.nextID
	s.grants[g.ID] = g
	return g, nil
}

func (s *stubGrantStore) RevokeGrant(_ context.Context, tenantID, grantID int64, revokedAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, ok := s.grants[grantID]
	if !ok || g.TenantID != tenantID {
		return grants.ErrGrantNotFound
	}
	t := revokedAt
	g.RevokedAt = &t
	s.grants[grantID] = g
	return nil
}

func (s *stubGrantStore) FindActiveGrant(_ context.Context, tenantID, targetMailboxID, grantedToUserID int64, now time.Time) (*grants.Grant, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, g := range s.grants {
		if g.TenantID == tenantID && g.TargetMailboxID == targetMailboxID && g.GrantedToUserID == grantedToUserID && g.RevokedAt == nil && g.ExpiresAt.After(now) {
			cp := g
			return &cp, nil
		}
	}
	return nil, nil //nolint:nilnil // FindActiveGrant returns (nil, nil) when no active grant exists
}

func (s *stubGrantStore) AppendAudit(_ context.Context, entry grants.AuditEntry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.audits = append(s.audits, entry)
	return nil
}

func TestOpenMail_UserTokenIsolation(t *testing.T) {
	svc, err := New(Options{Store: newStubStore()})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	pat := principal.Principal{TenantID: 1, UserID: 50, MailboxID: 10, AuthType: principal.AuthTypePAT, Scopes: []string{"mail:read", "mail:write", "contacts:read", "contacts:write", "calendar:read", "calendar:write"}}
	oauth := principal.Principal{TenantID: 1, UserID: 50, MailboxID: 10, AuthType: principal.AuthTypeOAuth, Scopes: []string{"mail:read", "mail:write", "contacts:read", "contacts:write", "calendar:read", "calendar:write"}}

	// Own mailbox succeeds for folders, threads, messages, attachments, flags, contacts, calendar.
	if folders, err := svc.ListFolders(context.Background(), pat, 10); err != nil || len(folders) != 1 {
		t.Fatalf("ListFolders own mailbox failed: %v, len=%d", err, len(folders))
	}
	if _, err := svc.GetThread(context.Background(), oauth, 10, 100); err != nil {
		t.Fatalf("GetThread own mailbox failed: %v", err)
	}
	if _, err := svc.GetAttachment(context.Background(), pat, 10, 200, 300); err != nil {
		t.Fatalf("GetAttachment own mailbox failed: %v", err)
	}
	tr := true
	if msg, err := svc.UpdateFlags(context.Background(), pat, 10, 200, FlagsUpdate{Read: &tr, Starred: &tr, Archive: &tr, Spam: &tr}); err != nil || !msg.Read || !msg.Starred || !msg.Archived || !msg.Spam {
		t.Fatalf("UpdateFlags failed: msg=%+v err=%v", msg, err)
	}
	if _, err := svc.CreateContact(context.Background(), pat, 10, Contact{Name: "Bob", Email: "bob@example.com"}); err != nil {
		t.Fatalf("CreateContact failed: %v", err)
	}
	now := time.Now().UTC()
	if _, err := svc.CreateCalendarEvent(context.Background(), oauth, 10, CalendarEvent{Title: "Sync", StartAt: now, EndAt: now.Add(time.Hour)}); err != nil {
		t.Fatalf("CreateCalendarEvent failed: %v", err)
	}

	// Accessing another mailbox (20) is strictly forbidden for PAT and OAuth.
	if _, err := svc.ListMessages(context.Background(), pat, 20, ListOptions{}); !errors.Is(err, ErrForbiddenMailboxAccess) {
		t.Fatalf("PAT cross-mailbox expected ErrForbiddenMailboxAccess, got %v", err)
	}
	if _, err := svc.ListMessages(context.Background(), oauth, 20, ListOptions{}); !errors.Is(err, ErrForbiddenMailboxAccess) {
		t.Fatalf("OAuth cross-mailbox expected ErrForbiddenMailboxAccess, got %v", err)
	}
}

func TestOpenMail_AdminAPIKeyDeniedByDefaultUnlessGrantActive(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	grantStore := &stubGrantStore{grants: make(map[int64]grants.Grant)}
	grantSvc, err := grants.New(grantStore, func() time.Time { return now })
	if err != nil {
		t.Fatalf("grants.New() error = %v", err)
	}

	svc, err := New(Options{
		Store:      newStubStore(),
		Authorizer: grantSvc,
	})
	if err != nil {
		t.Fatalf("openmail.New() error = %v", err)
	}

	adminKey := principal.Principal{TenantID: 1, UserID: 999, AuthType: principal.AuthTypeAPIKey, Scopes: []string{"compliance:read"}}

	// Denied by default without active compliance grant.
	if _, err := svc.GetMessage(context.Background(), adminKey, 10, 200); !errors.Is(err, ErrComplianceGrantRequired) {
		t.Fatalf("expected ErrComplianceGrantRequired, got %v", err)
	}
	if len(grantStore.audits) != 1 || grantStore.audits[0].Allowed {
		t.Fatalf("expected denied audit entry, got %+v", grantStore.audits)
	}

	// Approve compliance read grant.
	_, err = grantSvc.RequestAndApprove(context.Background(), grants.RequestAndApproveParams{
		TenantID:         1,
		TargetMailboxID:  10,
		GrantedToUserID:  999,
		ApprovedByUserID: 1,
		Reason:           "incident audit",
		ExpiresAt:        now.Add(1 * time.Hour),
	})
	if err != nil {
		t.Fatalf("RequestAndApprove() error = %v", err)
	}

	// Now read succeeds and writes an allowed audit entry.
	msg, err := svc.GetMessage(context.Background(), adminKey, 10, 200)
	if err != nil || msg.ID != 200 {
		t.Fatalf("GetMessage with active grant failed: msg=%+v err=%v", msg, err)
	}
	if len(grantStore.audits) != 3 || !grantStore.audits[2].Allowed {
		t.Fatalf("expected allowed audit entry, got %+v", grantStore.audits)
	}

	// Write operations remain denied for admin api_key even with a read grant.
	tr := true
	if _, err := svc.UpdateFlags(context.Background(), adminKey, 10, 200, FlagsUpdate{Read: &tr}); !errors.Is(err, ErrWriteDeniedForAPIKey) {
		t.Fatalf("expected ErrWriteDeniedForAPIKey, got %v", err)
	}
}

func TestOpenMail_AdminComplianceReadDirectWithoutGrant(t *testing.T) {
	svc, err := New(Options{Store: newStubStore()})
	if err != nil {
		t.Fatalf("openmail.New() error = %v", err)
	}

	adminSession := principal.Principal{
		TenantID: 1,
		UserID:   77,
		Role:     "admin",
		AuthType: principal.AuthTypeSession,
		Scopes:   []string{"compliance:read"},
	}

	folders, err := svc.ListFolders(context.Background(), adminSession, 10)
	if err != nil || len(folders) != 1 {
		t.Fatalf("ListFolders with compliance:read failed: err=%v len=%d", err, len(folders))
	}
	msg, err := svc.GetMessage(context.Background(), adminSession, 10, 200)
	if err != nil || msg.ID != 200 {
		t.Fatalf("GetMessage with compliance:read failed: msg=%+v err=%v", msg, err)
	}

	// Write operations remain denied for admin without matching MailboxID.
	tr := true
	if _, err := svc.UpdateFlags(context.Background(), adminSession, 10, 200, FlagsUpdate{Read: &tr}); !errors.Is(err, ErrForbiddenMailboxAccess) {
		t.Fatalf("expected ErrForbiddenMailboxAccess for admin write, got %v", err)
	}
}

func TestOpenMail_PerResourceScopeEnforcement(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	grantStore := &stubGrantStore{grants: make(map[int64]grants.Grant)}
	grantSvc, err := grants.New(grantStore, func() time.Time { return now })
	if err != nil {
		t.Fatalf("grants.New() error = %v", err)
	}
	svc, err := New(Options{Store: newStubStore(), Authorizer: grantSvc})
	if err != nil {
		t.Fatalf("openmail.New() error = %v", err)
	}
	ctx := context.Background()

	// PAT with only mail:read cannot write flags, read/write contacts, or read/write calendar.
	readOnlyPAT := principal.Principal{TenantID: 1, UserID: 50, MailboxID: 10, AuthType: principal.AuthTypePAT, Scopes: []string{"mail:read"}}
	if _, err := svc.ListMessages(ctx, readOnlyPAT, 10, ListOptions{}); err != nil {
		t.Fatalf("ListMessages with mail:read failed: %v", err)
	}
	tr := true
	if _, err := svc.UpdateFlags(ctx, readOnlyPAT, 10, 200, FlagsUpdate{Read: &tr}); !errors.Is(err, ErrForbiddenMailboxAccess) {
		t.Fatalf("UpdateFlags without mail:write expected ErrForbiddenMailboxAccess, got %v", err)
	}
	if _, err := svc.ListContacts(ctx, readOnlyPAT, 10, ListOptions{}); !errors.Is(err, ErrForbiddenMailboxAccess) {
		t.Fatalf("ListContacts without contacts:read expected ErrForbiddenMailboxAccess, got %v", err)
	}
	if _, err := svc.CreateContact(ctx, readOnlyPAT, 10, Contact{Name: "Bob", Email: "b@x.com"}); !errors.Is(err, ErrForbiddenMailboxAccess) {
		t.Fatalf("CreateContact without contacts:write expected ErrForbiddenMailboxAccess, got %v", err)
	}
	if _, err := svc.ListCalendarEvents(ctx, readOnlyPAT, 10, ListOptions{}); !errors.Is(err, ErrForbiddenMailboxAccess) {
		t.Fatalf("ListCalendarEvents without calendar:read expected ErrForbiddenMailboxAccess, got %v", err)
	}
	if _, err := svc.CreateCalendarEvent(ctx, readOnlyPAT, 10, CalendarEvent{Title: "Meet", StartAt: now, EndAt: now.Add(time.Hour)}); !errors.Is(err, ErrForbiddenMailboxAccess) {
		t.Fatalf("CreateCalendarEvent without calendar:write expected ErrForbiddenMailboxAccess, got %v", err)
	}

	// OAuth with contacts:read cannot read mail or calendar.
	contactsOAuth := principal.Principal{TenantID: 1, UserID: 50, MailboxID: 10, AuthType: principal.AuthTypeOAuth, Scopes: []string{"contacts:read"}}
	if _, err := svc.ListContacts(ctx, contactsOAuth, 10, ListOptions{}); err != nil {
		t.Fatalf("ListContacts with contacts:read failed: %v", err)
	}
	if _, err := svc.ListFolders(ctx, contactsOAuth, 10); !errors.Is(err, ErrForbiddenMailboxAccess) {
		t.Fatalf("ListFolders without mail:read expected ErrForbiddenMailboxAccess, got %v", err)
	}

	// APIKey without resource or compliance scope is denied even if grant exists.
	_, _ = grantSvc.RequestAndApprove(ctx, grants.RequestAndApproveParams{
		TenantID: 1, TargetMailboxID: 10, GrantedToUserID: 999, ApprovedByUserID: 1, Reason: "audit", ExpiresAt: now.Add(time.Hour),
	})
	unrelatedKey := principal.Principal{TenantID: 1, UserID: 999, AuthType: principal.AuthTypeAPIKey, Scopes: []string{"domains:read"}}
	if _, err := svc.GetMessage(ctx, unrelatedKey, 10, 200); !errors.Is(err, ErrForbiddenMailboxAccess) {
		t.Fatalf("APIKey without mail:read or compliance scope expected ErrForbiddenMailboxAccess, got %v", err)
	}
}
