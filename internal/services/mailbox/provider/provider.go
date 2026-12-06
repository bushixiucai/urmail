// Package provider defines the unified MailProvider abstraction and message
// addressing model for local Dovecot and external mail providers (Gmail,
// Microsoft Graph, generic IMAP/SMTP).
package provider

import (
	"context"
	"errors"
	"fmt"
	"time"
)

const (
	// ProviderKindLocalDovecot identifies the local Dovecot + Postfix provider.
	ProviderKindLocalDovecot = "local_dovecot"
	// ProviderKindGmail identifies the Gmail API provider.
	ProviderKindGmail = "gmail"
	// ProviderKindMSGraph identifies the Microsoft Graph provider.
	ProviderKindMSGraph = "msgraph"
	// ProviderKindGenericIMAPSMTP identifies a generic external IMAP/SMTP provider.
	ProviderKindGenericIMAPSMTP = "generic_imap_smtp"
)

const (
	// DeltaChangeUpsert indicates a created or updated message in SyncDelta.
	DeltaChangeUpsert = "upsert"
	// DeltaChangeDelete indicates a deleted message in SyncDelta.
	DeltaChangeDelete = "delete"
	// DeltaChangeFlags indicates a flag-only update in SyncDelta.
	DeltaChangeFlags = "flags"
)

var (
	// ErrUnauthorized is returned when a request lacks a valid Principal.
	ErrUnauthorized = errors.New("mailbox provider: unauthorized principal")
	// ErrForbiddenMailboxAccess is returned when a principal attempts to access
	// another mailbox or lacks mailbox-level authority.
	ErrForbiddenMailboxAccess = errors.New("mailbox provider: forbidden mailbox access")
	// ErrInvalidInput is returned when request parameters are malformed.
	ErrInvalidInput = errors.New("mailbox provider: invalid input")
	// ErrNotFound is returned when the requested folder, message, or attachment does not exist.
	ErrNotFound = errors.New("mailbox provider: resource not found")
	// ErrUnsupported is returned when a provider does not support an operation.
	ErrUnsupported = errors.New("mailbox provider: operation unsupported")
)

// CanonicalMessageID uniquely addresses a message across linked accounts and
// heterogeneous mail providers.
type CanonicalMessageID struct {
	LinkedAccountID  int64  `json:"linked_account_id"`
	ProviderNativeID string `json:"provider_native_id"`
}

// String returns a human-readable representation of CanonicalMessageID.
func (id CanonicalMessageID) String() string {
	return fmt.Sprintf("%d:%s", id.LinkedAccountID, id.ProviderNativeID)
}

// IsZero reports whether the canonical ID has no provider native identifier.
func (id CanonicalMessageID) IsZero() bool {
	return id.ProviderNativeID == ""
}

// Address represents a parsed email display name and address.
type Address struct {
	Name  string `json:"name,omitempty"`
	Email string `json:"email"`
}

// Folder represents a mailbox folder or label.
type Folder struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Delimiter   string   `json:"delimiter,omitempty"`
	SpecialUse  string   `json:"special_use,omitempty"`
	Flags       []string `json:"flags,omitempty"`
	UnreadCount int      `json:"unread_count"`
	TotalCount  int      `json:"total_count"`
	UIDValidity uint32   `json:"uid_validity,omitempty"`
}

// AttachmentMeta describes a message attachment without its binary payload.
type AttachmentMeta struct {
	PartID      string `json:"part_id"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	SizeBytes   int64  `json:"size_bytes"`
	ContentID   string `json:"content_id,omitempty"`
	Inline      bool   `json:"inline,omitempty"`
}

// AttachmentContent holds attachment metadata and raw bytes.
type AttachmentContent struct {
	AttachmentMeta
	Data []byte `json:"data,omitempty"`
}

// MessageSummary represents a message list item in the unified model.
type MessageSummary struct {
	ID             CanonicalMessageID `json:"id"`
	ThreadID       string             `json:"thread_id,omitempty"`
	FolderLabels   []string           `json:"folder_labels,omitempty"`
	Subject        string             `json:"subject"`
	From           []Address          `json:"from,omitempty"`
	To             []Address          `json:"to,omitempty"`
	Snippet        string             `json:"snippet,omitempty"`
	Flags          []string           `json:"flags,omitempty"`
	Read           bool               `json:"read"`
	Starred        bool               `json:"starred"`
	HasAttachments bool               `json:"has_attachments"`
	SizeBytes      int64              `json:"size_bytes"`
	Date           *time.Time         `json:"date,omitempty"`
	InternalDate   *time.Time         `json:"internal_date,omitempty"`
	MessageID      string             `json:"message_id,omitempty"`
	InReplyTo      string             `json:"in_reply_to,omitempty"`
	UIDValidity    uint32             `json:"uid_validity,omitempty"`
}

// MessageDetail represents a full message with bodies and attachment metadata.
type MessageDetail struct {
	MessageSummary
	Cc          []Address        `json:"cc,omitempty"`
	Bcc         []Address        `json:"bcc,omitempty"`
	ReplyTo     []Address        `json:"reply_to,omitempty"`
	TextBody    string           `json:"text_body,omitempty"`
	HTMLBody    string           `json:"html_body,omitempty"`
	Attachments []AttachmentMeta `json:"attachments,omitempty"`
}

// SyncState captures incremental synchronization progress for a folder/account.
type SyncState struct {
	LinkedAccountID int64     `json:"linked_account_id"`
	Folder          string    `json:"folder"`
	UIDValidity     uint32    `json:"uid_validity,omitempty"`
	Cursor          string    `json:"cursor,omitempty"`
	HighestModSeq   uint64    `json:"highest_modseq,omitempty"`
	TotalMessages   int       `json:"total_messages"`
	UnreadMessages  int       `json:"unread_messages"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// DeltaChange describes one incremental change returned by SyncDelta.
type DeltaChange struct {
	Kind    string             `json:"kind"`
	ID      CanonicalMessageID `json:"id"`
	Message *MessageSummary    `json:"message,omitempty"`
	Flags   []string           `json:"flags,omitempty"`
}

// SyncDeltaResult contains incremental changes and the resulting SyncState.
type SyncDeltaResult struct {
	State   SyncState     `json:"state"`
	Changes []DeltaChange `json:"changes"`
	HasMore bool          `json:"has_more"`
}

// OutgoingAttachment is an attachment included in SendMessageRequest.
type OutgoingAttachment struct {
	ContentID   string `json:"content_id,omitempty"`
	Inline      bool   `json:"inline,omitempty"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	Content     []byte `json:"content"`
}

// ListFoldersRequest requests the folder list for a mailbox or linked account.
type ListFoldersRequest struct {
	MailboxID       int64  `json:"mailbox_id"`
	LinkedAccountID int64  `json:"linked_account_id,omitempty"`
	Address         string `json:"address,omitempty"`
}

// ListMessagesRequest requests a paginated list of messages.
type ListMessagesRequest struct {
	MailboxID       int64  `json:"mailbox_id"`
	LinkedAccountID int64  `json:"linked_account_id,omitempty"`
	Address         string `json:"address,omitempty"`
	Folder          string `json:"folder,omitempty"`
	Query           string `json:"query,omitempty"`
	Limit           int    `json:"limit,omitempty"`
	Offset          int    `json:"offset,omitempty"`
	Cursor          string `json:"cursor,omitempty"`
	SortBy          string `json:"sort_by,omitempty"`
	SortDesc        bool   `json:"sort_desc,omitempty"`
	Preview         bool   `json:"preview,omitempty"`
}

// ListMessagesResult holds a page of MessageSummary values.
type ListMessagesResult struct {
	Messages    []MessageSummary `json:"messages"`
	Total       int              `json:"total"`
	NextCursor  string           `json:"next_cursor,omitempty"`
	CursorReset bool             `json:"cursor_reset,omitempty"`
	UIDValidity uint32           `json:"uid_validity,omitempty"`
}

// GetMessageRequest requests a full message by canonical ID.
type GetMessageRequest struct {
	MailboxID       int64              `json:"mailbox_id"`
	LinkedAccountID int64              `json:"linked_account_id,omitempty"`
	Address         string             `json:"address,omitempty"`
	Folder          string             `json:"folder,omitempty"`
	ID              CanonicalMessageID `json:"id"`
}

// GetAttachmentRequest requests a specific attachment part of a message.
type GetAttachmentRequest struct {
	MailboxID       int64              `json:"mailbox_id"`
	LinkedAccountID int64              `json:"linked_account_id,omitempty"`
	Address         string             `json:"address,omitempty"`
	Folder          string             `json:"folder,omitempty"`
	ID              CanonicalMessageID `json:"id"`
	PartID          string             `json:"part_id"`
}

// SetFlagsRequest updates flags on one or more messages.
type SetFlagsRequest struct {
	MailboxID       int64                `json:"mailbox_id"`
	LinkedAccountID int64                `json:"linked_account_id,omitempty"`
	Address         string               `json:"address,omitempty"`
	Folder          string               `json:"folder,omitempty"`
	IDs             []CanonicalMessageID `json:"ids"`
	AddFlags        []string             `json:"add_flags,omitempty"`
	RemoveFlags     []string             `json:"remove_flags,omitempty"`
}

// MoveMessagesRequest moves messages from SourceFolder to DestFolder.
type MoveMessagesRequest struct {
	MailboxID       int64                `json:"mailbox_id"`
	LinkedAccountID int64                `json:"linked_account_id,omitempty"`
	Address         string               `json:"address,omitempty"`
	SourceFolder    string               `json:"source_folder"`
	DestFolder      string               `json:"dest_folder"`
	IDs             []CanonicalMessageID `json:"ids"`
}

// MoveMessagesResult returns destination canonical IDs when known.
type MoveMessagesResult struct {
	MovedIDs               []CanonicalMessageID `json:"moved_ids,omitempty"`
	DestinationUIDValidity uint32               `json:"destination_uid_validity,omitempty"`
}

// DeleteMessagesRequest deletes or expunges one or more messages.
type DeleteMessagesRequest struct {
	MailboxID       int64                `json:"mailbox_id"`
	LinkedAccountID int64                `json:"linked_account_id,omitempty"`
	Address         string               `json:"address,omitempty"`
	Folder          string               `json:"folder,omitempty"`
	IDs             []CanonicalMessageID `json:"ids"`
	Expunge         bool                 `json:"expunge,omitempty"`
}

// SendMessageRequest submits an outgoing email message.
type SendMessageRequest struct {
	MailboxID       int64                `json:"mailbox_id"`
	LinkedAccountID int64                `json:"linked_account_id,omitempty"`
	Address         string               `json:"address,omitempty"`
	From            string               `json:"from,omitempty"`
	ReplyTo         string               `json:"reply_to,omitempty"`
	To              []string             `json:"to"`
	Cc              []string             `json:"cc,omitempty"`
	Bcc             []string             `json:"bcc,omitempty"`
	Subject         string               `json:"subject"`
	TextBody        string               `json:"text_body,omitempty"`
	HTMLBody        string               `json:"html_body,omitempty"`
	InReplyTo       string               `json:"in_reply_to,omitempty"`
	References      string               `json:"references,omitempty"`
	Attachments     []OutgoingAttachment `json:"attachments,omitempty"`
	SaveToSent      bool                 `json:"save_to_sent,omitempty"`
}

// SendMessageResult summarizes a completed message submission.
type SendMessageResult struct {
	MessageID string `json:"message_id,omitempty"`
	Raw       []byte `json:"raw,omitempty"`
	SentUID   string `json:"sent_uid,omitempty"`
}

// SyncStateRequest queries current sync state for a folder.
type SyncStateRequest struct {
	MailboxID       int64  `json:"mailbox_id"`
	LinkedAccountID int64  `json:"linked_account_id,omitempty"`
	Address         string `json:"address,omitempty"`
	Folder          string `json:"folder,omitempty"`
}

// SyncDeltaRequest fetches incremental changes since Cursor.
type SyncDeltaRequest struct {
	MailboxID       int64  `json:"mailbox_id"`
	LinkedAccountID int64  `json:"linked_account_id,omitempty"`
	Address         string `json:"address,omitempty"`
	Folder          string `json:"folder,omitempty"`
	Cursor          string `json:"cursor,omitempty"`
	Limit           int    `json:"limit,omitempty"`
}

// MailProvider defines the unified mail engine contract implemented by
// local Dovecot and external mail providers.
type MailProvider interface {
	ProviderKind() string
	ListFolders(ctx context.Context, req ListFoldersRequest) ([]Folder, error)
	ListMessages(ctx context.Context, req ListMessagesRequest) (*ListMessagesResult, error)
	GetMessage(ctx context.Context, req GetMessageRequest) (*MessageDetail, error)
	GetAttachment(ctx context.Context, req GetAttachmentRequest) (*AttachmentContent, error)
	SetFlags(ctx context.Context, req SetFlagsRequest) error
	MoveMessages(ctx context.Context, req MoveMessagesRequest) (*MoveMessagesResult, error)
	DeleteMessages(ctx context.Context, req DeleteMessagesRequest) error
	SendMessage(ctx context.Context, req SendMessageRequest) (*SendMessageResult, error)
	SyncState(ctx context.Context, req SyncStateRequest) (*SyncState, error)
	SyncDelta(ctx context.Context, req SyncDeltaRequest) (*SyncDeltaResult, error)
}
