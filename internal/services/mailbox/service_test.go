package mailbox

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/bushixiucai/urmail/internal/platform/grpcx"
	"github.com/bushixiucai/urmail/internal/platform/principal"
	"github.com/bushixiucai/urmail/internal/services/mailbox/provider"
	"github.com/bushixiucai/urmail/internal/webmail"
)

type stubIMAPClient struct {
	mu           sync.Mutex
	folders      []webmail.Folder
	messages     map[string]map[uint32]*webmail.Message
	uidValidity  map[string]uint32
	savedSentRaw [][]byte
}

func newStubIMAPClient() *stubIMAPClient {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	total := uint32(1)
	unseen := uint32(1)
	return &stubIMAPClient{
		folders: []webmail.Folder{
			{Name: "INBOX", Delimiter: "/", Flags: []string{`\Inbox`}, Messages: &total, Unseen: &unseen},
			{Name: "Sent", Delimiter: "/", Flags: []string{`\Sent`}},
		},
		uidValidity: map[string]uint32{"INBOX": 2001, "Sent": 2002},
		messages: map[string]map[uint32]*webmail.Message{
			"INBOX": {
				15: {
					MessageSummary: webmail.MessageSummary{
						UIDValidity: 2001,
						UID:         15,
						Subject:     "gRPC Hello",
						From:        []webmail.Address{{Email: "alice@example.com"}},
						To:          []webmail.Address{{Email: "bob@example.com"}},
						Flags:       []string{`\Recent`},
						Date:        &now,
						Preview:     "Preview text",
					},
					UIDValidity: 2001,
					To:          []webmail.Address{{Email: "bob@example.com"}},
					Text:        "Full gRPC body",
				},
			},
		},
	}
}

func (c *stubIMAPClient) ListFolders(context.Context) ([]webmail.Folder, error) {
	return c.folders, nil
}

func (c *stubIMAPClient) ListMessages(_ context.Context, folder string, opts webmail.ListOpts) (webmail.ListResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []webmail.MessageSummary
	for _, m := range c.messages[folder] {
		if opts.CursorUID > 0 && m.UID <= opts.CursorUID {
			continue
		}
		out = append(out, m.MessageSummary)
	}
	return webmail.ListResult{
		UIDValidity: c.uidValidity[folder],
		Messages:    out,
		Total:       len(out),
	}, nil
}

func (c *stubIMAPClient) GetMessage(_ context.Context, folder string, uid uint32) (*webmail.Message, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if m, ok := c.messages[folder][uid]; ok {
		cp := *m
		return &cp, nil
	}
	return nil, provider.ErrNotFound
}

func (c *stubIMAPClient) GetAttachment(context.Context, string, uint32, string) (string, string, []byte, error) {
	return "", "", nil, provider.ErrNotFound
}
func (c *stubIMAPClient) SetFlags(context.Context, string, []uint32, []string, []string) error {
	return nil
}
func (c *stubIMAPClient) MoveMessages(context.Context, string, []uint32, string) (webmail.MoveResult, error) {
	return webmail.MoveResult{}, nil
}
func (c *stubIMAPClient) DeleteMessages(context.Context, string, []uint32, bool) error { return nil }
func (c *stubIMAPClient) EnsureDraftsFolder(context.Context) (string, error)           { return "Drafts", nil }
func (c *stubIMAPClient) SaveDraft(context.Context, string, webmail.Outgoing, uint32, uint32) (webmail.DraftSaveResult, error) {
	return webmail.DraftSaveResult{}, nil
}
func (c *stubIMAPClient) FolderUIDValidity(_ context.Context, folder string) (uint32, error) {
	return c.uidValidity[folder], nil
}
func (c *stubIMAPClient) SaveSentCopy(_ context.Context, raw []byte) (webmail.DraftSaveResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.savedSentRaw = append(c.savedSentRaw, append([]byte(nil), raw...))
	return webmail.DraftSaveResult{UID: 99, UIDValidity: 2002}, nil
}
func (c *stubIMAPClient) MoveToTrash(context.Context, string, []uint32) (string, error) {
	return "Trash", nil
}
func (c *stubIMAPClient) GetThreadMembers(context.Context, string, uint32, webmail.ThreadMembersOpts) (webmail.ThreadMembersResult, error) {
	return webmail.ThreadMembersResult{}, nil
}
func (c *stubIMAPClient) Close() error { return nil }

type stubDialer struct {
	mu     sync.Mutex
	dialed int
	client *stubIMAPClient
}

func (d *stubDialer) DialForPrincipal(_ context.Context, pr principal.Principal, addr string) (webmail.Client, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if pr.MailboxID != 10 || addr != "bob@example.com" {
		return nil, fmt.Errorf("%w: forbidden", webmail.ErrMasterDialDenied)
	}
	d.dialed++
	return d.client, nil
}

type stubSubmitter struct {
	mu   sync.Mutex
	sent int
}

func (s *stubSubmitter) SendForPrincipal(_ context.Context, pr principal.Principal, addr string, msg webmail.Outgoing) (webmail.Submission, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if pr.MailboxID != 10 || addr != "bob@example.com" {
		return webmail.Submission{}, provider.ErrForbiddenMailboxAccess
	}
	s.sent++
	return webmail.Submission{Raw: []byte("Subject: " + msg.Subject + "\r\n\r\n" + msg.Text)}, nil
}

func TestMailboxGRPC_BufconnLifecycleAndIsolation(t *testing.T) {
	fixedNow := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	signer, err := principal.NewHMACSigner("k1", []byte("mailbox-grpc-secret"), principal.WithClock(func() time.Time {
		return fixedNow
	}))
	if err != nil {
		t.Fatalf("NewHMACSigner: %v", err)
	}

	dialer := &stubDialer{client: newStubIMAPClient()}
	submitter := &stubSubmitter{}
	mailProvider := provider.NewLocalDovecotProvider(provider.LocalDovecotOptions{
		Dialer:    dialer,
		Submitter: submitter,
		AddressResolver: func(_ context.Context, pr principal.Principal, _ string) (string, error) {
			if pr.MailboxID == 10 {
				return "bob@example.com", nil
			}
			return "", provider.ErrForbiddenMailboxAccess
		},
		Clock: func() time.Time { return fixedNow },
	})

	svc, err := New(Options{Provider: mailProvider})
	if err != nil {
		t.Fatalf("New(Options): %v", err)
	}

	lis := grpcx.ListenBufconn(0)
	srv := grpc.NewServer(
		grpc.UnaryInterceptor(grpcx.UnaryServerInterceptor(signer, grpcx.WithClock(func() time.Time { return fixedNow }))),
	)
	svc.RegisterGRPC(srv)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)

	conn, err := grpcx.DialBufconn(lis, grpc.WithUnaryInterceptor(grpcx.UnaryClientInterceptor(signer)))
	if err != nil {
		t.Fatalf("DialBufconn: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	client := NewGRPCClient(conn)

	mailboxCtx := principal.WithContext(context.Background(), principal.Principal{
		TenantID:  1,
		MailboxID: 10,
		SubType:   principal.SubTypeMailbox,
		AuthType:  principal.AuthTypeSession,
	})

	pingResp, err := client.Ping(mailboxCtx, &PingRequest{Payload: "ok"})
	if err != nil || pingResp.Service != "mailbox" || pingResp.Payload != "ok" {
		t.Fatalf("Ping() = (%+v, %v)", pingResp, err)
	}

	healthResp, err := client.HealthCheck(mailboxCtx, &HealthCheckRequest{})
	if err != nil || healthResp.Status != "ok" {
		t.Fatalf("HealthCheck() = (%+v, %v)", healthResp, err)
	}

	foldersResp, err := client.ListFolders(mailboxCtx, &provider.ListFoldersRequest{MailboxID: 10})
	if err != nil || len(foldersResp.Folders) != 2 {
		t.Fatalf("ListFolders() = (%+v, %v)", foldersResp, err)
	}

	listResp, err := client.ListMessages(mailboxCtx, &provider.ListMessagesRequest{MailboxID: 10, Folder: "INBOX"})
	if err != nil || len(listResp.Messages) != 1 || listResp.Messages[0].Subject != "gRPC Hello" {
		t.Fatalf("ListMessages() = (%+v, %v)", listResp, err)
	}

	msgResp, err := client.GetMessage(mailboxCtx, &provider.GetMessageRequest{
		MailboxID: 10,
		ID:        provider.CanonicalMessageID{ProviderNativeID: "INBOX:15"},
	})
	if err != nil || msgResp.TextBody != "Full gRPC body" {
		t.Fatalf("GetMessage() = (%+v, %v)", msgResp, err)
	}

	sendResp, err := client.SendMessage(mailboxCtx, &provider.SendMessageRequest{
		MailboxID:  10,
		To:         []string{"alice@example.com"},
		Subject:    "From gRPC",
		TextBody:   "Hello via gRPC",
		SaveToSent: true,
	})
	if err != nil || sendResp.SentUID != "99" || submitter.sent != 1 {
		t.Fatalf("SendMessage() = (%+v, %v), sent=%d", sendResp, err, submitter.sent)
	}

	deltaResp, err := client.SyncDelta(mailboxCtx, &provider.SyncDeltaRequest{MailboxID: 10, Folder: "INBOX"})
	if err != nil || len(deltaResp.Changes) != 1 || deltaResp.Changes[0].Kind != provider.DeltaChangeUpsert {
		t.Fatalf("SyncDelta() = (%+v, %v)", deltaResp, err)
	}

	// Missing principal -> Unauthenticated.
	if _, err := client.ListFolders(context.Background(), &provider.ListFoldersRequest{MailboxID: 10}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("missing principal expected Unauthenticated, got %v", err)
	}

	// Cross-mailbox access -> PermissionDenied.
	dialsBefore := dialer.dialed
	if _, err := client.ListMessages(mailboxCtx, &provider.ListMessagesRequest{MailboxID: 20, Folder: "INBOX"}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("cross-mailbox expected PermissionDenied, got %v", err)
	}
	if dialer.dialed != dialsBefore {
		t.Fatalf("cross-mailbox request must not dial IMAP")
	}

	// Admin SubType -> PermissionDenied.
	adminCtx := principal.WithContext(context.Background(), principal.Principal{
		TenantID:  1,
		MailboxID: 10,
		SubType:   principal.SubTypeAdmin,
	})
	if _, err := client.SendMessage(adminCtx, &provider.SendMessageRequest{
		MailboxID: 10,
		To:        []string{"alice@example.com"},
		Subject:   "Blocked",
	}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("admin sub_type expected PermissionDenied, got %v", err)
	}
}
