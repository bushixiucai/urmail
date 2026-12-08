// Package openmail implements the OpenMail API service for folders, threads,
// messages, attachments, flags, contacts, and calendar events with strict
// per-mailbox token isolation and compliance read-grant enforcement.
package openmail

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/principal"
	"github.com/bushixiucai/urmail/internal/services/compliance/grants"
	"github.com/bushixiucai/urmail/internal/services/mailbox/provider"
)

// OpenMail service sentinel errors.
var (
	ErrMissingStore            = errors.New("openmail: store must not be nil")
	ErrUnauthorized            = errors.New("openmail: unauthorized principal")
	ErrForbiddenMailboxAccess  = errors.New("openmail: token cannot access another mailbox")
	ErrComplianceGrantRequired = errors.New("openmail: admin api key denied without active compliance read grant")
	ErrWriteDeniedForAPIKey    = errors.New("openmail: admin api key cannot mutate mailbox state")
	ErrInvalidInput            = errors.New("openmail: invalid input")
	ErrNotFound                = errors.New("openmail: resource not found")
)

// Folder represents a mailbox folder.
type Folder struct {
	ID          int64  `json:"id"`
	TenantID    int64  `json:"tenant_id"`
	MailboxID   int64  `json:"mailbox_id"`
	Name        string `json:"name"`
	SpecialUse  string `json:"special_use,omitempty"`
	UnreadCount int    `json:"unread_count"`
	TotalCount  int    `json:"total_count"`
}

// Thread represents a conversation thread in a mailbox.
type Thread struct {
	ID           int64     `json:"id"`
	TenantID     int64     `json:"tenant_id"`
	MailboxID    int64     `json:"mailbox_id"`
	Subject      string    `json:"subject"`
	MessageCount int       `json:"message_count"`
	UnreadCount  int       `json:"unread_count"`
	LastActiveAt time.Time `json:"last_active_at"`
}

// Message represents an email message in a mailbox.
type Message struct {
	ID         int64     `json:"id"`
	TenantID   int64     `json:"tenant_id"`
	MailboxID  int64     `json:"mailbox_id"`
	ThreadID   int64     `json:"thread_id"`
	FolderID   int64     `json:"folder_id"`
	From       string    `json:"from"`
	To         []string  `json:"to"`
	Subject    string    `json:"subject"`
	Snippet    string    `json:"snippet,omitempty"`
	TextBody   string    `json:"text_body,omitempty"`
	HTMLBody   string    `json:"html_body,omitempty"`
	Read       bool      `json:"read"`
	Starred    bool      `json:"starred"`
	Archived   bool      `json:"archived"`
	Spam       bool      `json:"spam"`
	ReceivedAt time.Time `json:"received_at"`
}

// Attachment represents a message attachment.
type Attachment struct {
	ID          int64  `json:"id"`
	TenantID    int64  `json:"tenant_id"`
	MailboxID   int64  `json:"mailbox_id"`
	MessageID   int64  `json:"message_id"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	SizeBytes   int64  `json:"size_bytes"`
	Content     []byte `json:"content,omitempty"`
}

// FlagsUpdate updates one or more supported message flags:
// read, starred, archive, spam.
type FlagsUpdate struct {
	Read    *bool `json:"read,omitempty"`
	Starred *bool `json:"starred,omitempty"`
	Archive *bool `json:"archive,omitempty"`
	Spam    *bool `json:"spam,omitempty"`
}

// Contact represents a mailbox address-book contact.
type Contact struct {
	ID        int64  `json:"id"`
	TenantID  int64  `json:"tenant_id"`
	MailboxID int64  `json:"mailbox_id"`
	Name      string `json:"name"`
	Email     string `json:"email"`
	Phone     string `json:"phone,omitempty"`
	Notes     string `json:"notes,omitempty"`
}

// CalendarEvent represents a mailbox calendar event.
type CalendarEvent struct {
	ID          int64     `json:"id"`
	TenantID    int64     `json:"tenant_id"`
	MailboxID   int64     `json:"mailbox_id"`
	Title       string    `json:"title"`
	Description string    `json:"description,omitempty"`
	Location    string    `json:"location,omitempty"`
	StartAt     time.Time `json:"start_at"`
	EndAt       time.Time `json:"end_at"`
	AllDay      bool      `json:"all_day"`
}

// ListOptions holds pagination and filtering parameters.
type ListOptions struct {
	FolderID int64 `json:"folder_id,omitempty"`
	Limit    int   `json:"limit,omitempty"`
	Offset   int   `json:"offset,omitempty"`
}

// Store abstracts tenant- and mailbox-scoped persistence for OpenMail.
type Store interface {
	ListFolders(ctx context.Context, tenantID, mailboxID int64) ([]Folder, error)
	ListThreads(ctx context.Context, tenantID, mailboxID int64, opts ListOptions) ([]Thread, error)
	GetThread(ctx context.Context, tenantID, mailboxID, threadID int64) (*Thread, error)
	ListMessages(ctx context.Context, tenantID, mailboxID int64, opts ListOptions) ([]Message, error)
	GetMessage(ctx context.Context, tenantID, mailboxID, messageID int64) (*Message, error)
	GetAttachment(ctx context.Context, tenantID, mailboxID, messageID, attachmentID int64) (*Attachment, error)
	UpdateMessageFlags(ctx context.Context, tenantID, mailboxID, messageID int64, flags FlagsUpdate) (*Message, error)
	ListContacts(ctx context.Context, tenantID, mailboxID int64, opts ListOptions) ([]Contact, error)
	CreateContact(ctx context.Context, tenantID, mailboxID int64, c Contact) (Contact, error)
	ListCalendarEvents(ctx context.Context, tenantID, mailboxID int64, opts ListOptions) ([]CalendarEvent, error)
	CreateCalendarEvent(ctx context.Context, tenantID, mailboxID int64, ev CalendarEvent) (CalendarEvent, error)
}

// Options configures an OpenMail Service.
type Options struct {
	Store           Store
	Authorizer      grants.Authorizer
	Provider        provider.MailProvider
	AddressResolver func(ctx context.Context, p principal.Principal, mailboxID int64) (string, error)
}

// ServiceOption applies optional configuration to OpenMail Service construction.
type ServiceOption func(*Options)

// WithProvider configures a unified MailProvider for real mail read/write/send operations.
func WithProvider(p provider.MailProvider) ServiceOption {
	return func(o *Options) {
		o.Provider = p
	}
}

// WithProviderAddressResolver configures address resolution when using MailProvider.
func WithProviderAddressResolver(fn func(ctx context.Context, p principal.Principal, mailboxID int64) (string, error)) ServiceOption {
	return func(o *Options) {
		o.AddressResolver = fn
	}
}

// Service implements OpenMail API operations with strict access control.
type Service struct {
	store      Store
	authorizer grants.Authorizer
	bridge     *ProviderBridge
}

// New constructs an OpenMail Service.
func New(opts Options, serviceOpts ...ServiceOption) (*Service, error) {
	for _, opt := range serviceOpts {
		if opt != nil {
			opt(&opts)
		}
	}
	if opts.Store == nil && opts.Provider == nil {
		return nil, ErrMissingStore
	}
	var bridge *ProviderBridge
	if opts.Provider != nil {
		bridge = NewProviderBridge(opts.Provider, WithAddressResolver(opts.AddressResolver))
	}
	return &Service{
		store:      opts.Store,
		authorizer: opts.Authorizer,
		bridge:     bridge,
	}, nil
}

func isAdminRole(p principal.Principal) bool {
	return p.Role == "platform_admin" || p.Role == "admin"
}

func readScopeForResource(resource string) string {
	switch {
	case strings.HasPrefix(resource, "contacts:"):
		return "contacts:read"
	case strings.HasPrefix(resource, "calendar:"):
		return "calendar:read"
	default:
		return "mail:read"
	}
}

func (s *Service) authorizeRead(ctx context.Context, p principal.Principal, targetMailboxID int64, resource string) error {
	if p.TenantID <= 0 || targetMailboxID <= 0 {
		return ErrUnauthorized
	}
	if isAdminRole(p) && p.HasScope("compliance:read") {
		return nil
	}
	requiredScope := readScopeForResource(resource)

	switch p.AuthType {
	case principal.AuthTypePAT, principal.AuthTypeOAuth:
		if p.MailboxID <= 0 || p.MailboxID != targetMailboxID {
			return ErrForbiddenMailboxAccess
		}
		if !p.HasScope(requiredScope) {
			return fmt.Errorf("%w: missing required scope %s", ErrForbiddenMailboxAccess, requiredScope)
		}
		return nil
	case principal.AuthTypeSession:
		if p.MailboxID <= 0 || p.MailboxID != targetMailboxID {
			return ErrForbiddenMailboxAccess
		}
		return nil
	case principal.AuthTypeAPIKey:
		if !p.HasScope(requiredScope) && !p.HasScope("compliance:read") && !p.HasScope("compliance:write") {
			return fmt.Errorf("%w: missing required scope %s", ErrForbiddenMailboxAccess, requiredScope)
		}
		if s.authorizer == nil || p.UserID <= 0 {
			return ErrComplianceGrantRequired
		}
		if _, err := s.authorizer.AuthorizeRead(ctx, p.TenantID, targetMailboxID, p.UserID, resource); err != nil {
			return fmt.Errorf("%w: %w", ErrComplianceGrantRequired, err)
		}
		return nil
	default:
		return ErrUnauthorized
	}
}

func (s *Service) authorizeWrite(p principal.Principal, targetMailboxID int64, requiredScope string) error {
	if p.TenantID <= 0 || targetMailboxID <= 0 {
		return ErrUnauthorized
	}

	switch p.AuthType {
	case principal.AuthTypePAT, principal.AuthTypeOAuth:
		if p.MailboxID <= 0 || p.MailboxID != targetMailboxID {
			return ErrForbiddenMailboxAccess
		}
		if !p.HasScope(requiredScope) {
			return fmt.Errorf("%w: missing required scope %s", ErrForbiddenMailboxAccess, requiredScope)
		}
		return nil
	case principal.AuthTypeSession:
		if p.MailboxID <= 0 || p.MailboxID != targetMailboxID {
			return ErrForbiddenMailboxAccess
		}
		return nil
	case principal.AuthTypeAPIKey:
		return ErrWriteDeniedForAPIKey
	default:
		return ErrUnauthorized
	}
}

// ListFolders returns folders belonging to mailboxID.
func (s *Service) ListFolders(ctx context.Context, p principal.Principal, mailboxID int64) ([]Folder, error) {
	if err := s.authorizeRead(ctx, p, mailboxID, "folders:list"); err != nil {
		return nil, err
	}
	if s.bridge != nil {
		return s.bridge.ListFolders(ctx, p, mailboxID)
	}
	return s.store.ListFolders(ctx, p.TenantID, mailboxID)
}

// ListThreads lists message threads in mailboxID.
func (s *Service) ListThreads(ctx context.Context, p principal.Principal, mailboxID int64, opts ListOptions) ([]Thread, error) {
	if err := s.authorizeRead(ctx, p, mailboxID, "threads:list"); err != nil {
		return nil, err
	}
	if s.store == nil {
		return nil, ErrMissingStore
	}
	return s.store.ListThreads(ctx, p.TenantID, mailboxID, opts)
}

// GetThread fetches a single thread by ID from mailboxID.
func (s *Service) GetThread(ctx context.Context, p principal.Principal, mailboxID, threadID int64) (*Thread, error) {
	if err := s.authorizeRead(ctx, p, mailboxID, fmt.Sprintf("threads:get:%d", threadID)); err != nil {
		return nil, err
	}
	if threadID <= 0 {
		return nil, ErrInvalidInput
	}
	if s.store == nil {
		return nil, ErrMissingStore
	}
	return s.store.GetThread(ctx, p.TenantID, mailboxID, threadID)
}

// ListMessages lists messages in mailboxID matching opts.
func (s *Service) ListMessages(ctx context.Context, p principal.Principal, mailboxID int64, opts ListOptions) ([]Message, error) {
	if err := s.authorizeRead(ctx, p, mailboxID, "messages:list"); err != nil {
		return nil, err
	}
	if s.bridge != nil {
		return s.bridge.ListMessages(ctx, p, mailboxID, opts)
	}
	return s.store.ListMessages(ctx, p.TenantID, mailboxID, opts)
}

// GetMessage fetches a single message by ID from mailboxID.
func (s *Service) GetMessage(ctx context.Context, p principal.Principal, mailboxID, messageID int64) (*Message, error) {
	if err := s.authorizeRead(ctx, p, mailboxID, fmt.Sprintf("messages:get:%d", messageID)); err != nil {
		return nil, err
	}
	if messageID <= 0 {
		return nil, ErrInvalidInput
	}
	if s.bridge != nil {
		return s.bridge.GetMessage(ctx, p, mailboxID, messageID)
	}
	return s.store.GetMessage(ctx, p.TenantID, mailboxID, messageID)
}

// GetAttachment fetches a message attachment by ID from mailboxID.
func (s *Service) GetAttachment(ctx context.Context, p principal.Principal, mailboxID, messageID, attachmentID int64) (*Attachment, error) {
	if err := s.authorizeRead(ctx, p, mailboxID, fmt.Sprintf("attachments:get:%d:%d", messageID, attachmentID)); err != nil {
		return nil, err
	}
	if messageID <= 0 || attachmentID <= 0 {
		return nil, ErrInvalidInput
	}
	if s.bridge != nil {
		return s.bridge.GetAttachment(ctx, p, mailboxID, messageID, attachmentID)
	}
	return s.store.GetAttachment(ctx, p.TenantID, mailboxID, messageID, attachmentID)
}

// UpdateFlags updates flags on a message in mailboxID.
func (s *Service) UpdateFlags(ctx context.Context, p principal.Principal, mailboxID, messageID int64, flags FlagsUpdate) (*Message, error) {
	if err := s.authorizeWrite(p, mailboxID, "mail:write"); err != nil {
		return nil, err
	}
	if messageID <= 0 || (flags.Read == nil && flags.Starred == nil && flags.Archive == nil && flags.Spam == nil) {
		return nil, ErrInvalidInput
	}
	if s.bridge != nil {
		return s.bridge.UpdateMessageFlags(ctx, p, mailboxID, messageID, flags)
	}
	return s.store.UpdateMessageFlags(ctx, p.TenantID, mailboxID, messageID, flags)
}

// SendMessage submits an outgoing email when a MailProvider is configured.
func (s *Service) SendMessage(ctx context.Context, p principal.Principal, mailboxID int64, req SendMessageRequest) (*SendMessageResult, error) {
	if err := s.authorizeWrite(p, mailboxID, "mail:send"); err != nil {
		return nil, err
	}
	if s.bridge == nil {
		return nil, provider.ErrUnsupported
	}
	if len(req.To) == 0 && len(req.Cc) == 0 && len(req.Bcc) == 0 {
		return nil, ErrInvalidInput
	}
	return s.bridge.SendMessage(ctx, p, mailboxID, req)
}

// ListContacts lists contacts belonging to mailboxID.
func (s *Service) ListContacts(ctx context.Context, p principal.Principal, mailboxID int64, opts ListOptions) ([]Contact, error) {
	if err := s.authorizeRead(ctx, p, mailboxID, "contacts:list"); err != nil {
		return nil, err
	}
	if s.store == nil {
		return nil, ErrMissingStore
	}
	return s.store.ListContacts(ctx, p.TenantID, mailboxID, opts)
}

// CreateContact creates a new contact in mailboxID.
func (s *Service) CreateContact(ctx context.Context, p principal.Principal, mailboxID int64, c Contact) (Contact, error) {
	if err := s.authorizeWrite(p, mailboxID, "contacts:write"); err != nil {
		return Contact{}, err
	}
	if s.store == nil {
		return Contact{}, ErrMissingStore
	}
	c.Email = strings.TrimSpace(strings.ToLower(c.Email))
	c.Name = strings.TrimSpace(c.Name)
	if c.Email == "" && c.Name == "" {
		return Contact{}, ErrInvalidInput
	}
	c.TenantID = p.TenantID
	c.MailboxID = mailboxID
	return s.store.CreateContact(ctx, p.TenantID, mailboxID, c)
}

// ListCalendarEvents lists calendar events belonging to mailboxID.
func (s *Service) ListCalendarEvents(ctx context.Context, p principal.Principal, mailboxID int64, opts ListOptions) ([]CalendarEvent, error) {
	if err := s.authorizeRead(ctx, p, mailboxID, "calendar:list"); err != nil {
		return nil, err
	}
	if s.store == nil {
		return nil, ErrMissingStore
	}
	return s.store.ListCalendarEvents(ctx, p.TenantID, mailboxID, opts)
}

// CreateCalendarEvent creates a new calendar event in mailboxID.
func (s *Service) CreateCalendarEvent(ctx context.Context, p principal.Principal, mailboxID int64, ev CalendarEvent) (CalendarEvent, error) {
	if err := s.authorizeWrite(p, mailboxID, "calendar:write"); err != nil {
		return CalendarEvent{}, err
	}
	if s.store == nil {
		return CalendarEvent{}, ErrMissingStore
	}
	ev.Title = strings.TrimSpace(ev.Title)
	if ev.Title == "" || ev.StartAt.IsZero() || ev.EndAt.Before(ev.StartAt) {
		return CalendarEvent{}, ErrInvalidInput
	}
	ev.TenantID = p.TenantID
	ev.MailboxID = mailboxID
	return s.store.CreateCalendarEvent(ctx, p.TenantID, mailboxID, ev)
}
