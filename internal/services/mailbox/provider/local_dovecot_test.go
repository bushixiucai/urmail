package provider

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/principal"
	"github.com/bushixiucai/urmail/internal/webmail"
)

type mockIMAPClient struct {
	mu           sync.Mutex
	folders      []webmail.Folder
	messages     map[string]map[uint32]*webmail.Message
	attachments  map[string][]byte
	uidValidity  map[string]uint32
	setFlagsLog  []string
	movedLog     []string
	deletedLog   []string
	savedSentRaw [][]byte
	closed       bool
}

func newMockIMAPClient() *mockIMAPClient {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	msgs := uint32(1)
	unseen := uint32(1)
	return &mockIMAPClient{
		folders: []webmail.Folder{
			{Name: "INBOX", Delimiter: "/", Flags: []string{`\HasNoChildren`}, Messages: &msgs, Unseen: &unseen},
			{Name: "Sent", Delimiter: "/", Flags: []string{`\Sent`}},
			{Name: "Archive", Delimiter: "/", Flags: []string{`\Archive`}},
		},
		uidValidity: map[string]uint32{
			"INBOX":   1001,
			"Sent":    1002,
			"Archive": 1003,
		},
		messages: map[string]map[uint32]*webmail.Message{
			"INBOX": {
				10: {
					MessageSummary: webmail.MessageSummary{
						UIDValidity:    1001,
						UID:            10,
						Subject:        "Hello Dovecot",
						From:           []webmail.Address{{Name: "Alice", Email: "alice@example.com"}},
						To:             []webmail.Address{{Name: "Bob", Email: "bob@example.com"}},
						Flags:          []string{`\Recent`},
						Size:           512,
						Date:           &now,
						InternalDate:   &now,
						MessageID:      "<msg-10@example.com>",
						HasAttachments: true,
						Preview:        "Hello preview",
					},
					UIDValidity: 1001,
					To:          []webmail.Address{{Name: "Bob", Email: "bob@example.com"}},
					Text:        "Hello plain body",
					HTML:        "<p>Hello html body</p>",
					Attachments: []webmail.AttachmentMeta{
						{PartID: "2", Filename: "report.pdf", ContentType: "application/pdf", Size: 9},
					},
				},
			},
			"Sent": {},
		},
		attachments: map[string][]byte{
			"INBOX:10:2": []byte("pdf-bytes"),
		},
	}
}

func (m *mockIMAPClient) ListFolders(_ context.Context) ([]webmail.Folder, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]webmail.Folder(nil), m.folders...), nil
}

func (m *mockIMAPClient) ListMessages(_ context.Context, folder string, opts webmail.ListOpts) (webmail.ListResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	folderMsgs := m.messages[folder]
	var out []webmail.MessageSummary
	for _, msg := range folderMsgs {
		if opts.CursorUID > 0 && msg.UID <= opts.CursorUID {
			continue
		}
		out = append(out, msg.MessageSummary)
	}
	return webmail.ListResult{
		UIDValidity: m.uidValidity[folder],
		Messages:    out,
		Total:       len(out),
	}, nil
}

func (m *mockIMAPClient) GetMessage(_ context.Context, folder string, uid uint32) (*webmail.Message, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if folderMsgs, ok := m.messages[folder]; ok {
		if msg, ok := folderMsgs[uid]; ok {
			cp := *msg
			return &cp, nil
		}
	}
	return nil, ErrNotFound
}

func (m *mockIMAPClient) GetAttachment(_ context.Context, folder string, uid uint32, partID string) (string, string, []byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := fmt.Sprintf("%s:%d:%s", folder, uid, partID)
	data, ok := m.attachments[key]
	if !ok {
		return "", "", nil, ErrNotFound
	}
	return "report.pdf", "application/pdf", append([]byte(nil), data...), nil
}

func (m *mockIMAPClient) SetFlags(_ context.Context, folder string, uids []uint32, add, remove []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.setFlagsLog = append(m.setFlagsLog, fmt.Sprintf("%s:%v:+%v:-%v", folder, uids, add, remove))
	for _, uid := range uids {
		if msg, ok := m.messages[folder][uid]; ok {
			flagSet := make(map[string]bool)
			for _, f := range msg.Flags {
				flagSet[f] = true
			}
			for _, f := range add {
				flagSet[f] = true
			}
			for _, f := range remove {
				delete(flagSet, f)
			}
			msg.Flags = make([]string, 0, len(flagSet))
			for f := range flagSet {
				msg.Flags = append(msg.Flags, f)
			}
		}
	}
	return nil
}

func (m *mockIMAPClient) MoveMessages(_ context.Context, folder string, uids []uint32, dest string) (webmail.MoveResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.movedLog = append(m.movedLog, fmt.Sprintf("%s->%s:%v", folder, dest, uids))
	if m.messages[dest] == nil {
		m.messages[dest] = make(map[uint32]*webmail.Message)
	}
	var destUIDs []uint32
	for _, uid := range uids {
		if msg, ok := m.messages[folder][uid]; ok {
			newUID := uid + 100
			cp := *msg
			cp.UID = newUID
			cp.Folder = dest
			m.messages[dest][newUID] = &cp
			delete(m.messages[folder], uid)
			destUIDs = append(destUIDs, newUID)
		}
	}
	return webmail.MoveResult{
		DestinationUIDs:        destUIDs,
		DestinationUIDValidity: m.uidValidity[dest],
	}, nil
}

func (m *mockIMAPClient) DeleteMessages(_ context.Context, folder string, uids []uint32, expunge bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.deletedLog = append(m.deletedLog, fmt.Sprintf("%s:%v:expunge=%v", folder, uids, expunge))
	for _, uid := range uids {
		delete(m.messages[folder], uid)
	}
	return nil
}

func (m *mockIMAPClient) EnsureDraftsFolder(context.Context) (string, error) { return "Drafts", nil }
func (m *mockIMAPClient) SaveDraft(context.Context, string, webmail.Outgoing, uint32, uint32) (webmail.DraftSaveResult, error) {
	return webmail.DraftSaveResult{}, nil
}
func (m *mockIMAPClient) FolderUIDValidity(_ context.Context, folder string) (uint32, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.uidValidity[folder], nil
}
func (m *mockIMAPClient) SaveSentCopy(_ context.Context, raw []byte) (webmail.DraftSaveResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.savedSentRaw = append(m.savedSentRaw, append([]byte(nil), raw...))
	return webmail.DraftSaveResult{UID: 77, UIDValidity: 1002}, nil
}
func (m *mockIMAPClient) MoveToTrash(context.Context, string, []uint32) (string, error) {
	return "Trash", nil
}
func (m *mockIMAPClient) GetThreadMembers(context.Context, string, uint32, webmail.ThreadMembersOpts) (webmail.ThreadMembersResult, error) {
	return webmail.ThreadMembersResult{}, nil
}
func (m *mockIMAPClient) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	return nil
}

type mockDialer struct {
	mu      sync.Mutex
	client  *mockIMAPClient
	dialed  int
	lastAdr string
}

func (d *mockDialer) DialForPrincipal(_ context.Context, _ principal.Principal, targetAddress string) (webmail.Client, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.dialed++
	d.lastAdr = targetAddress
	return d.client, nil
}

type mockSubmitter struct {
	mu         sync.Mutex
	sent       int
	lastUser   string
	lastSecret string
	lastMsg    webmail.Outgoing
}

func (s *mockSubmitter) Send(_ context.Context, address, password string, msg webmail.Outgoing) (webmail.Submission, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sent++
	s.lastUser = address
	s.lastSecret = password
	s.lastMsg = msg
	return webmail.Submission{Raw: []byte("Subject: " + msg.Subject + "\r\n\r\n" + msg.Text)}, nil
}

func TestLocalDovecotProvider_CRUDAndSend(t *testing.T) {
	client := newMockIMAPClient()
	dialer := &mockDialer{client: client}
	rawSub := &mockSubmitter{}

	var audits []string
	p := NewLocalDovecotProvider(LocalDovecotOptions{
		Dialer: dialer,
		Submitter: MasterSubmitter{
			Submitter:    rawSub,
			MasterUser:   "urmail-master",
			MasterSecret: "master-secret",
			AllowedAddressCheck: func(_ context.Context, pr principal.Principal, addr string) bool {
				return pr.MailboxID == 10 && addr == "bob@example.com"
			},
		},
		AddressResolver: func(_ context.Context, pr principal.Principal, _ string) (string, error) {
			if pr.MailboxID == 10 {
				return "bob@example.com", nil
			}
			return "", ErrForbiddenMailboxAccess
		},
		AuditFunc: func(_ context.Context, pr principal.Principal, op, addr string) {
			audits = append(audits, fmt.Sprintf("%d:%s:%s", pr.MailboxID, op, addr))
		},
	})

	if p.ProviderKind() != ProviderKindLocalDovecot {
		t.Fatalf("ProviderKind() = %q, want %q", p.ProviderKind(), ProviderKindLocalDovecot)
	}

	ctx := principal.WithContext(context.Background(), principal.Principal{
		TenantID:  1,
		MailboxID: 10,
		SubType:   principal.SubTypeMailbox,
		AuthType:  principal.AuthTypeSession,
	})

	folders, err := p.ListFolders(ctx, ListFoldersRequest{MailboxID: 10})
	if err != nil || len(folders) != 3 {
		t.Fatalf("ListFolders() = (%v, %v), want 3 folders", folders, err)
	}
	if folders[0].SpecialUse != `\Inbox` || folders[1].SpecialUse != `\Sent` {
		t.Fatalf("unexpected special use flags: %+v", folders)
	}

	listRes, err := p.ListMessages(ctx, ListMessagesRequest{MailboxID: 10, LinkedAccountID: 5, Folder: "INBOX"})
	if err != nil || len(listRes.Messages) != 1 {
		t.Fatalf("ListMessages() = (%+v, %v)", listRes, err)
	}
	if listRes.Messages[0].ID.ProviderNativeID != "INBOX:10" || listRes.Messages[0].ID.LinkedAccountID != 5 {
		t.Fatalf("unexpected canonical ID: %+v", listRes.Messages[0].ID)
	}

	detail, err := p.GetMessage(ctx, GetMessageRequest{
		MailboxID: 10,
		ID:        CanonicalMessageID{LinkedAccountID: 5, ProviderNativeID: "INBOX:10"},
	})
	if err != nil || detail.TextBody != "Hello plain body" || len(detail.Attachments) != 1 {
		t.Fatalf("GetMessage() = (%+v, %v)", detail, err)
	}

	att, err := p.GetAttachment(ctx, GetAttachmentRequest{
		MailboxID: 10,
		ID:        CanonicalMessageID{ProviderNativeID: "INBOX:10"},
		PartID:    "2",
	})
	if err != nil || string(att.Data) != "pdf-bytes" {
		t.Fatalf("GetAttachment() = (%+v, %v)", att, err)
	}

	if err := p.SetFlags(ctx, SetFlagsRequest{
		MailboxID: 10,
		IDs:       []CanonicalMessageID{{ProviderNativeID: "INBOX:10"}},
		AddFlags:  []string{`\Seen`},
	}); err != nil {
		t.Fatalf("SetFlags() error = %v", err)
	}

	state, err := p.SyncState(ctx, SyncStateRequest{MailboxID: 10, LinkedAccountID: 5, Folder: "INBOX"})
	if err != nil || state.UIDValidity != 1001 || state.TotalMessages != 1 {
		t.Fatalf("SyncState() = (%+v, %v)", state, err)
	}

	delta, err := p.SyncDelta(ctx, SyncDeltaRequest{MailboxID: 10, LinkedAccountID: 5, Folder: "INBOX"})
	if err != nil || len(delta.Changes) != 1 || delta.Changes[0].Kind != DeltaChangeUpsert {
		t.Fatalf("SyncDelta() = (%+v, %v)", delta, err)
	}

	sendRes, err := p.SendMessage(ctx, SendMessageRequest{
		MailboxID:  10,
		To:         []string{"alice@example.com"},
		Subject:    "Hi Alice",
		TextBody:   "Test body",
		SaveToSent: true,
	})
	if err != nil || sendRes.SentUID != "77" {
		t.Fatalf("SendMessage() = (%+v, %v)", sendRes, err)
	}
	if rawSub.lastUser != "bob@example.com*urmail-master" || rawSub.lastSecret != "master-secret" {
		t.Fatalf("unexpected master submitter credentials: user=%q", rawSub.lastUser)
	}

	moveRes, err := p.MoveMessages(ctx, MoveMessagesRequest{
		MailboxID:    10,
		SourceFolder: "INBOX",
		DestFolder:   "Archive",
		IDs:          []CanonicalMessageID{{ProviderNativeID: "INBOX:10"}},
	})
	if err != nil || len(moveRes.MovedIDs) != 1 || moveRes.MovedIDs[0].ProviderNativeID != "Archive:110" {
		t.Fatalf("MoveMessages() = (%+v, %v)", moveRes, err)
	}

	if err := p.DeleteMessages(ctx, DeleteMessagesRequest{
		MailboxID: 10,
		Folder:    "Archive",
		IDs:       []CanonicalMessageID{{ProviderNativeID: "Archive:110"}},
		Expunge:   true,
	}); err != nil {
		t.Fatalf("DeleteMessages() error = %v", err)
	}

	if len(audits) == 0 {
		t.Fatal("expected audit records to be emitted")
	}
}

func TestLocalDovecotProvider_AuthorizationAndCrossMailboxDenied(t *testing.T) {
	dialer := &mockDialer{client: newMockIMAPClient()}
	audited := false
	p := NewLocalDovecotProvider(LocalDovecotOptions{
		Dialer: dialer,
		AddressResolver: func(_ context.Context, _ principal.Principal, _ string) (string, error) {
			return "bob@example.com", nil
		},
		AuditFunc: func(context.Context, principal.Principal, string, string) {
			audited = true
		},
	})

	// 1. Missing principal in context.
	if _, err := p.ListFolders(context.Background(), ListFoldersRequest{MailboxID: 10}); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("missing principal expected ErrUnauthorized, got %v", err)
	}

	// 2. Cross-mailbox access must be rejected before dial or audit.
	ctx10 := principal.WithContext(context.Background(), principal.Principal{
		TenantID:  1,
		MailboxID: 10,
		SubType:   principal.SubTypeMailbox,
	})
	if _, err := p.ListMessages(ctx10, ListMessagesRequest{MailboxID: 20}); !errors.Is(err, ErrForbiddenMailboxAccess) {
		t.Fatalf("cross-mailbox expected ErrForbiddenMailboxAccess, got %v", err)
	}

	// 3. Admin SubType must be rejected.
	adminCtx := principal.WithContext(context.Background(), principal.Principal{
		TenantID:  1,
		MailboxID: 10,
		SubType:   principal.SubTypeAdmin,
	})
	if _, err := p.ListFolders(adminCtx, ListFoldersRequest{MailboxID: 10}); !errors.Is(err, ErrForbiddenMailboxAccess) {
		t.Fatalf("admin sub_type expected ErrForbiddenMailboxAccess, got %v", err)
	}

	if dialer.dialed != 0 || audited {
		t.Fatalf("expected 0 dials and no audit on rejected requests (dialed=%d, audited=%v)", dialer.dialed, audited)
	}
}

func TestLocalDovecotProvider_MasterUserDialerWithSubTypeMailbox(t *testing.T) {
	dialer := webmail.MasterUserDialer{
		Addr:         "127.0.0.1:143",
		MasterUser:   "urmail-master",
		MasterSecret: "secret",
		Timeout:      2 * time.Second,
		DialContext: func(_ context.Context, _, _ string) (net.Conn, error) {
			c, s := net.Pipe()
			go func() {
				defer s.Close()
				_, _ = fmt.Fprint(s, "* OK [CAPABILITY IMAP4rev1 AUTH=PLAIN] ready\r\n")
				sc := bufio.NewScanner(s)
				for sc.Scan() {
					parts := strings.SplitN(sc.Text(), " ", 3)
					if len(parts) < 2 {
						continue
					}
					tag, cmd := parts[0], strings.ToUpper(parts[1])
					switch cmd {
					case "LOGIN":
						_, _ = fmt.Fprintf(s, "%s OK Logged in\r\n", tag)
					case "LIST":
						_, _ = fmt.Fprintf(s, "* LIST (\\HasNoChildren) \"/\" \"INBOX\"\r\n%s OK List completed\r\n", tag)
					case "LOGOUT":
						_, _ = fmt.Fprintf(s, "* BYE\r\n%s OK Logout\r\n", tag)
						return
					default:
						_, _ = fmt.Fprintf(s, "%s OK\r\n", tag)
					}
				}
			}()
			return c, nil
		},
		AllowedAddressCheck: func(_ context.Context, pr principal.Principal, addr string) bool {
			return pr.MailboxID == 7 && addr == "user@example.com"
		},
	}

	p := NewLocalDovecotProvider(LocalDovecotOptions{
		Dialer: dialer,
		AddressResolver: func(_ context.Context, _ principal.Principal, _ string) (string, error) {
			return "user@example.com", nil
		},
	})

	ctx := principal.WithContext(context.Background(), principal.Principal{
		TenantID:  1,
		MailboxID: 7,
		SubType:   principal.SubTypeMailbox,
	})
	folders, err := p.ListFolders(ctx, ListFoldersRequest{MailboxID: 7})
	if err != nil || len(folders) != 1 || folders[0].Name != "INBOX" {
		t.Fatalf("ListFolders via MasterUserDialer failed: folders=%+v err=%v", folders, err)
	}

	// Verify MasterUserDialer rejects SubTypeAdmin even if MailboxID is set.
	_, err = dialer.DialForPrincipal(context.Background(), principal.Principal{
		TenantID:  1,
		MailboxID: 7,
		SubType:   principal.SubTypeAdmin,
	}, "user@example.com")
	if !errors.Is(err, webmail.ErrMasterDialDenied) {
		t.Fatalf("expected ErrMasterDialDenied for SubTypeAdmin, got %v", err)
	}
}
