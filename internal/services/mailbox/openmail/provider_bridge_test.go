package openmail

import (
	"context"
	"errors"
	"testing"

	"github.com/bushixiucai/urmail/internal/platform/principal"
	"github.com/bushixiucai/urmail/internal/services/mailbox/provider"
)

type stubMailProvider struct {
	folders []provider.Folder
	msgs    []provider.MessageSummary
	detail  *provider.MessageDetail
	att     *provider.AttachmentContent
	sentReq *provider.SendMessageRequest
	flagged []string
}

func (s *stubMailProvider) ProviderKind() string { return provider.ProviderKindLocalDovecot }

func (s *stubMailProvider) ListFolders(context.Context, provider.ListFoldersRequest) ([]provider.Folder, error) {
	return s.folders, nil
}

func (s *stubMailProvider) ListMessages(context.Context, provider.ListMessagesRequest) (*provider.ListMessagesResult, error) {
	return &provider.ListMessagesResult{Messages: s.msgs, Total: len(s.msgs)}, nil
}

func (s *stubMailProvider) GetMessage(context.Context, provider.GetMessageRequest) (*provider.MessageDetail, error) {
	if s.detail == nil {
		return nil, provider.ErrNotFound
	}
	return s.detail, nil
}

func (s *stubMailProvider) GetAttachment(context.Context, provider.GetAttachmentRequest) (*provider.AttachmentContent, error) {
	if s.att == nil {
		return nil, provider.ErrNotFound
	}
	return s.att, nil
}

func (s *stubMailProvider) SetFlags(_ context.Context, req provider.SetFlagsRequest) error {
	s.flagged = append(s.flagged, req.AddFlags...)
	return nil
}

func (s *stubMailProvider) MoveMessages(context.Context, provider.MoveMessagesRequest) (*provider.MoveMessagesResult, error) {
	return &provider.MoveMessagesResult{}, nil
}

func (s *stubMailProvider) DeleteMessages(context.Context, provider.DeleteMessagesRequest) error {
	return nil
}

func (s *stubMailProvider) SendMessage(_ context.Context, req provider.SendMessageRequest) (*provider.SendMessageResult, error) {
	cp := req
	s.sentReq = &cp
	return &provider.SendMessageResult{MessageID: "<sent-1@example.com>", SentUID: "88"}, nil
}

func (s *stubMailProvider) SyncState(context.Context, provider.SyncStateRequest) (*provider.SyncState, error) {
	return &provider.SyncState{}, nil
}

func (s *stubMailProvider) SyncDelta(context.Context, provider.SyncDeltaRequest) (*provider.SyncDeltaResult, error) {
	return &provider.SyncDeltaResult{}, nil
}

func TestOpenMail_WithProviderBridge(t *testing.T) {
	mp := &stubMailProvider{
		folders: []provider.Folder{{ID: "INBOX", Name: "INBOX", SpecialUse: `\Inbox`, TotalCount: 1, UnreadCount: 1}},
		msgs: []provider.MessageSummary{
			{
				ID:      provider.CanonicalMessageID{ProviderNativeID: "INBOX:42"},
				Subject: "Bridge Hello",
				From:    []provider.Address{{Email: "alice@example.com"}},
				To:      []provider.Address{{Email: "bob@example.com"}},
				Snippet: "Hello snippet",
			},
		},
		detail: &provider.MessageDetail{
			MessageSummary: provider.MessageSummary{
				ID:      provider.CanonicalMessageID{ProviderNativeID: "INBOX:42"},
				Subject: "Bridge Hello",
				Read:    true,
			},
			TextBody: "Plain text body",
		},
		att: &provider.AttachmentContent{
			AttachmentMeta: provider.AttachmentMeta{PartID: "2", Filename: "a.txt", ContentType: "text/plain", SizeBytes: 2},
			Data:           []byte("hi"),
		},
	}

	svc, err := New(
		Options{},
		WithProvider(mp),
		WithProviderAddressResolver(func(_ context.Context, _ principal.Principal, _ int64) (string, error) {
			return "bob@example.com", nil
		}),
	)
	if err != nil {
		t.Fatalf("New(WithProvider) error = %v", err)
	}

	p := principal.Principal{
		TenantID:  1,
		MailboxID: 10,
		SubType:   principal.SubTypeMailbox,
		AuthType:  principal.AuthTypePAT,
		Scopes:    []string{"mail:read", "mail:write", "mail:send"},
	}

	folders, err := svc.ListFolders(context.Background(), p, 10)
	if err != nil || len(folders) != 1 || folders[0].Name != "INBOX" {
		t.Fatalf("ListFolders() = (%+v, %v)", folders, err)
	}

	msgs, err := svc.ListMessages(context.Background(), p, 10, ListOptions{})
	if err != nil || len(msgs) != 1 || msgs[0].ID != 42 || msgs[0].Subject != "Bridge Hello" {
		t.Fatalf("ListMessages() = (%+v, %v)", msgs, err)
	}

	msg, err := svc.GetMessage(context.Background(), p, 10, 42)
	if err != nil || msg.TextBody != "Plain text body" {
		t.Fatalf("GetMessage() = (%+v, %v)", msg, err)
	}

	att, err := svc.GetAttachment(context.Background(), p, 10, 42, 2)
	if err != nil || string(att.Content) != "hi" {
		t.Fatalf("GetAttachment() = (%+v, %v)", att, err)
	}

	tr := true
	updated, err := svc.UpdateFlags(context.Background(), p, 10, 42, FlagsUpdate{Read: &tr})
	if err != nil || !updated.Read || len(mp.flagged) != 1 || mp.flagged[0] != `\Seen` {
		t.Fatalf("UpdateFlags() = (%+v, %v), flagged=%v", updated, err, mp.flagged)
	}

	sent, err := svc.SendMessage(context.Background(), p, 10, SendMessageRequest{
		To:         []string{"alice@example.com"},
		Subject:    "Reply",
		TextBody:   "Thanks!",
		SaveToSent: true,
	})
	if err != nil || sent.SentUID != "88" || mp.sentReq == nil || mp.sentReq.Address != "bob@example.com" {
		t.Fatalf("SendMessage() = (%+v, %v)", sent, err)
	}

	// Cross-mailbox access must still be rejected.
	if _, err := svc.ListFolders(context.Background(), p, 20); !errors.Is(err, ErrForbiddenMailboxAccess) {
		t.Fatalf("expected ErrForbiddenMailboxAccess, got %v", err)
	}
}
