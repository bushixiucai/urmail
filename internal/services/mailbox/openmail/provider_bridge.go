package openmail

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/principal"
	"github.com/bushixiucai/urmail/internal/services/mailbox/provider"
)

// SendMessageRequest represents an outgoing message request in OpenMail.
type SendMessageRequest struct {
	From        string               `json:"from,omitempty"`
	ReplyTo     string               `json:"reply_to,omitempty"`
	To          []string             `json:"to"`
	Cc          []string             `json:"cc,omitempty"`
	Bcc         []string             `json:"bcc,omitempty"`
	Subject     string               `json:"subject"`
	TextBody    string               `json:"text_body,omitempty"`
	HTMLBody    string               `json:"html_body,omitempty"`
	InReplyTo   string               `json:"in_reply_to,omitempty"`
	References  string               `json:"references,omitempty"`
	Attachments []OutgoingAttachment `json:"attachments,omitempty"`
	SaveToSent  bool                 `json:"save_to_sent,omitempty"`
}

// OutgoingAttachment represents an attachment on SendMessageRequest.
type OutgoingAttachment struct {
	ContentID   string `json:"content_id,omitempty"`
	Inline      bool   `json:"inline,omitempty"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	Content     []byte `json:"content"`
}

// SendMessageResult summarizes a submitted outgoing message.
type SendMessageResult struct {
	MessageID string `json:"message_id,omitempty"`
	SentUID   string `json:"sent_uid,omitempty"`
}

// ProviderBridgeOption configures a ProviderBridge.
type ProviderBridgeOption func(*ProviderBridge)

// WithAddressResolver configures how mailbox IDs are resolved to email addresses
// when calling the underlying MailProvider.
func WithAddressResolver(fn func(ctx context.Context, p principal.Principal, mailboxID int64) (string, error)) ProviderBridgeOption {
	return func(b *ProviderBridge) {
		b.addressResolver = fn
	}
}

// WithDefaultFolder sets the default IMAP folder name used when FolderID is 0 or 1.
func WithDefaultFolder(folder string) ProviderBridgeOption {
	return func(b *ProviderBridge) {
		if strings.TrimSpace(folder) != "" {
			b.defaultFolder = strings.TrimSpace(folder)
		}
	}
}

// ProviderBridge adapts a unified provider.MailProvider to OpenMail's
// mailbox-scoped operations.
type ProviderBridge struct {
	provider        provider.MailProvider
	addressResolver func(ctx context.Context, p principal.Principal, mailboxID int64) (string, error)
	defaultFolder   string
}

// NewProviderBridge constructs a ProviderBridge for p.
func NewProviderBridge(p provider.MailProvider, opts ...ProviderBridgeOption) *ProviderBridge {
	b := &ProviderBridge{
		provider:      p,
		defaultFolder: "INBOX",
	}
	for _, opt := range opts {
		if opt != nil {
			opt(b)
		}
	}
	return b
}

func (b *ProviderBridge) resolveAddress(ctx context.Context, p principal.Principal, mailboxID int64) (string, error) {
	if b.addressResolver == nil {
		return "", nil
	}
	return b.addressResolver(ctx, p, mailboxID)
}

func (b *ProviderBridge) contextWithPrincipal(ctx context.Context, p principal.Principal) context.Context {
	if _, ok := principal.FromContext(ctx); ok {
		return ctx
	}
	return principal.WithContext(ctx, p)
}

func mapProviderErr(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, provider.ErrForbiddenMailboxAccess):
		return fmt.Errorf("%w: %v", ErrForbiddenMailboxAccess, err)
	case errors.Is(err, provider.ErrUnauthorized):
		return fmt.Errorf("%w: %v", ErrUnauthorized, err)
	case errors.Is(err, provider.ErrInvalidInput):
		return fmt.Errorf("%w: %v", ErrInvalidInput, err)
	case errors.Is(err, provider.ErrNotFound):
		return fmt.Errorf("%w: %v", ErrNotFound, err)
	default:
		return err
	}
}

// ListFolders delegates folder listing to MailProvider.
func (b *ProviderBridge) ListFolders(ctx context.Context, p principal.Principal, mailboxID int64) ([]Folder, error) {
	addr, err := b.resolveAddress(ctx, p, mailboxID)
	if err != nil {
		return nil, err
	}
	folders, err := b.provider.ListFolders(b.contextWithPrincipal(ctx, p), provider.ListFoldersRequest{
		MailboxID: mailboxID,
		Address:   addr,
	})
	if err != nil {
		return nil, mapProviderErr(err)
	}
	out := make([]Folder, 0, len(folders))
	for i, f := range folders {
		out = append(out, Folder{
			ID:          int64(i + 1),
			TenantID:    p.TenantID,
			MailboxID:   mailboxID,
			Name:        f.Name,
			SpecialUse:  f.SpecialUse,
			UnreadCount: f.UnreadCount,
			TotalCount:  f.TotalCount,
		})
	}
	return out, nil
}

// ListMessages delegates message listing to MailProvider.
func (b *ProviderBridge) ListMessages(ctx context.Context, p principal.Principal, mailboxID int64, opts ListOptions) ([]Message, error) {
	addr, err := b.resolveAddress(ctx, p, mailboxID)
	if err != nil {
		return nil, err
	}
	folder := b.folderForID(ctx, p, mailboxID, opts.FolderID)
	res, err := b.provider.ListMessages(b.contextWithPrincipal(ctx, p), provider.ListMessagesRequest{
		MailboxID: mailboxID,
		Address:   addr,
		Folder:    folder,
		Limit:     opts.Limit,
		Offset:    opts.Offset,
		Preview:   true,
	})
	if err != nil {
		return nil, mapProviderErr(err)
	}
	out := make([]Message, 0, len(res.Messages))
	for _, m := range res.Messages {
		out = append(out, mapProviderSummaryToOpenMail(p.TenantID, mailboxID, opts.FolderID, m))
	}
	return out, nil
}

// GetMessage delegates message retrieval to MailProvider.
func (b *ProviderBridge) GetMessage(ctx context.Context, p principal.Principal, mailboxID, messageID int64) (*Message, error) {
	addr, err := b.resolveAddress(ctx, p, mailboxID)
	if err != nil {
		return nil, err
	}
	detail, err := b.provider.GetMessage(b.contextWithPrincipal(ctx, p), provider.GetMessageRequest{
		MailboxID: mailboxID,
		Address:   addr,
		Folder:    b.defaultFolder,
		ID: provider.CanonicalMessageID{
			ProviderNativeID: strconv.FormatInt(messageID, 10),
		},
	})
	if err != nil {
		return nil, mapProviderErr(err)
	}
	msg := mapProviderSummaryToOpenMail(p.TenantID, mailboxID, 0, detail.MessageSummary)
	msg.TextBody = detail.TextBody
	msg.HTMLBody = detail.HTMLBody
	return &msg, nil
}

// GetAttachment delegates attachment retrieval to MailProvider.
func (b *ProviderBridge) GetAttachment(ctx context.Context, p principal.Principal, mailboxID, messageID, attachmentID int64) (*Attachment, error) {
	addr, err := b.resolveAddress(ctx, p, mailboxID)
	if err != nil {
		return nil, err
	}
	att, err := b.provider.GetAttachment(b.contextWithPrincipal(ctx, p), provider.GetAttachmentRequest{
		MailboxID: mailboxID,
		Address:   addr,
		Folder:    b.defaultFolder,
		ID: provider.CanonicalMessageID{
			ProviderNativeID: strconv.FormatInt(messageID, 10),
		},
		PartID: strconv.FormatInt(attachmentID, 10),
	})
	if err != nil {
		return nil, mapProviderErr(err)
	}
	return &Attachment{
		ID:          attachmentID,
		TenantID:    p.TenantID,
		MailboxID:   mailboxID,
		MessageID:   messageID,
		Filename:    att.Filename,
		ContentType: att.ContentType,
		SizeBytes:   att.SizeBytes,
		Content:     att.Data,
	}, nil
}

// UpdateMessageFlags delegates flag updates to MailProvider and returns the updated message.
func (b *ProviderBridge) UpdateMessageFlags(ctx context.Context, p principal.Principal, mailboxID, messageID int64, flags FlagsUpdate) (*Message, error) {
	addr, err := b.resolveAddress(ctx, p, mailboxID)
	if err != nil {
		return nil, err
	}
	var addFlags, removeFlags []string
	if flags.Read != nil {
		if *flags.Read {
			addFlags = append(addFlags, `\Seen`)
		} else {
			removeFlags = append(removeFlags, `\Seen`)
		}
	}
	if flags.Starred != nil {
		if *flags.Starred {
			addFlags = append(addFlags, `\Flagged`)
		} else {
			removeFlags = append(removeFlags, `\Flagged`)
		}
	}

	cid := provider.CanonicalMessageID{
		ProviderNativeID: strconv.FormatInt(messageID, 10),
	}
	ctxWithP := b.contextWithPrincipal(ctx, p)
	if len(addFlags) > 0 || len(removeFlags) > 0 {
		if err := b.provider.SetFlags(ctxWithP, provider.SetFlagsRequest{
			MailboxID:   mailboxID,
			Address:     addr,
			Folder:      b.defaultFolder,
			IDs:         []provider.CanonicalMessageID{cid},
			AddFlags:    addFlags,
			RemoveFlags: removeFlags,
		}); err != nil {
			return nil, mapProviderErr(err)
		}
	}

	if flags.Spam != nil && *flags.Spam {
		if _, err := b.provider.MoveMessages(ctxWithP, provider.MoveMessagesRequest{
			MailboxID:    mailboxID,
			Address:      addr,
			SourceFolder: b.defaultFolder,
			DestFolder:   "Junk",
			IDs:          []provider.CanonicalMessageID{cid},
		}); err != nil {
			return nil, mapProviderErr(err)
		}
	} else if flags.Archive != nil && *flags.Archive {
		if _, err := b.provider.MoveMessages(ctxWithP, provider.MoveMessagesRequest{
			MailboxID:    mailboxID,
			Address:      addr,
			SourceFolder: b.defaultFolder,
			DestFolder:   "Archive",
			IDs:          []provider.CanonicalMessageID{cid},
		}); err != nil {
			return nil, mapProviderErr(err)
		}
	}

	return b.GetMessage(ctxWithP, p, mailboxID, messageID)
}

// SendMessage submits an outgoing email through MailProvider.
func (b *ProviderBridge) SendMessage(ctx context.Context, p principal.Principal, mailboxID int64, req SendMessageRequest) (*SendMessageResult, error) {
	addr, err := b.resolveAddress(ctx, p, mailboxID)
	if err != nil {
		return nil, err
	}
	atts := make([]provider.OutgoingAttachment, 0, len(req.Attachments))
	for _, att := range req.Attachments {
		atts = append(atts, provider.OutgoingAttachment{
			ContentID:   att.ContentID,
			Inline:      att.Inline,
			Filename:    att.Filename,
			ContentType: att.ContentType,
			Content:     att.Content,
		})
	}
	res, err := b.provider.SendMessage(b.contextWithPrincipal(ctx, p), provider.SendMessageRequest{
		MailboxID:   mailboxID,
		Address:     addr,
		From:        req.From,
		ReplyTo:     req.ReplyTo,
		To:          append([]string(nil), req.To...),
		Cc:          append([]string(nil), req.Cc...),
		Bcc:         append([]string(nil), req.Bcc...),
		Subject:     req.Subject,
		TextBody:    req.TextBody,
		HTMLBody:    req.HTMLBody,
		InReplyTo:   req.InReplyTo,
		References:  req.References,
		Attachments: atts,
		SaveToSent:  req.SaveToSent,
	})
	if err != nil {
		return nil, mapProviderErr(err)
	}
	return &SendMessageResult{
		MessageID: res.MessageID,
		SentUID:   res.SentUID,
	}, nil
}

func (b *ProviderBridge) folderForID(ctx context.Context, p principal.Principal, mailboxID, folderID int64) string {
	if folderID <= 1 {
		return b.defaultFolder
	}
	folders, err := b.ListFolders(ctx, p, mailboxID)
	if err != nil {
		return b.defaultFolder
	}
	for _, f := range folders {
		if f.ID == folderID {
			return f.Name
		}
	}
	return b.defaultFolder
}

func mapProviderSummaryToOpenMail(tenantID, mailboxID, folderID int64, m provider.MessageSummary) Message {
	var msgID int64
	if parsed, err := parseNativeNumericID(m.ID.ProviderNativeID); err == nil {
		msgID = parsed
	}
	var threadID int64
	if parsed, err := strconv.ParseInt(m.ThreadID, 10, 64); err == nil {
		threadID = parsed
	}
	var fromStr string
	if len(m.From) > 0 {
		fromStr = m.From[0].Email
	}
	toList := make([]string, 0, len(m.To))
	for _, a := range m.To {
		if a.Email != "" {
			toList = append(toList, a.Email)
		}
	}
	var receivedAt time.Time
	if m.InternalDate != nil {
		receivedAt = *m.InternalDate
	} else if m.Date != nil {
		receivedAt = *m.Date
	}

	return Message{
		ID:         msgID,
		TenantID:   tenantID,
		MailboxID:  mailboxID,
		ThreadID:   threadID,
		FolderID:   folderID,
		From:       fromStr,
		To:         toList,
		Subject:    m.Subject,
		Snippet:    m.Snippet,
		Read:       m.Read,
		Starred:    m.Starred,
		ReceivedAt: receivedAt,
	}
}

func parseNativeNumericID(nativeID string) (int64, error) {
	if idx := strings.LastIndex(nativeID, ":"); idx >= 0 && idx < len(nativeID)-1 {
		nativeID = nativeID[idx+1:]
	}
	return strconv.ParseInt(nativeID, 10, 64)
}
