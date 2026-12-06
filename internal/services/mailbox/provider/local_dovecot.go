package provider

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/principal"
	"github.com/bushixiucai/urmail/internal/webmail"
)

const defaultInboxFolder = "INBOX"

// PrincipalIMAPDialer opens an authenticated IMAP session for a verified
// mailbox Principal without requiring a plaintext user password.
type PrincipalIMAPDialer interface {
	DialForPrincipal(ctx context.Context, p principal.Principal, targetAddress string) (webmail.Client, error)
}

// PrincipalSubmitter submits outgoing mail on behalf of a verified mailbox
// Principal without requiring a plaintext user password.
type PrincipalSubmitter interface {
	SendForPrincipal(ctx context.Context, p principal.Principal, targetAddress string, msg webmail.Outgoing) (webmail.Submission, error)
}

// MasterSubmitter adapts a webmail.Submitter using Dovecot/Postfix master-user
// credentials so LocalDovecotProvider can submit mail without user passwords.
type MasterSubmitter struct {
	Submitter           webmail.Submitter
	MasterUser          string
	MasterSecret        string
	AllowedAddressCheck func(ctx context.Context, p principal.Principal, targetAddress string) bool
	AuditFunc           func(ctx context.Context, p principal.Principal, targetAddress string)
}

// SendForPrincipal authorizes p, emits an audit record, and submits msg via
// "<targetAddress>*<MasterUser>" with MasterSecret.
func (m MasterSubmitter) SendForPrincipal(ctx context.Context, p principal.Principal, targetAddress string, msg webmail.Outgoing) (webmail.Submission, error) {
	if err := validateMailboxPrincipal(p, p.MailboxID); err != nil {
		return webmail.Submission{}, err
	}
	targetAddress = strings.TrimSpace(targetAddress)
	if targetAddress == "" || strings.ContainsAny(targetAddress, "*\r\n\t ") {
		return webmail.Submission{}, fmt.Errorf("%w: invalid target address", ErrInvalidInput)
	}
	if m.AllowedAddressCheck != nil && !m.AllowedAddressCheck(ctx, p, targetAddress) {
		return webmail.Submission{}, fmt.Errorf("%w: target address not permitted for principal", ErrForbiddenMailboxAccess)
	}
	if m.Submitter == nil || m.MasterSecret == "" {
		return webmail.Submission{}, fmt.Errorf("%w: submitter not configured", ErrUnsupported)
	}
	masterUser := strings.TrimSpace(m.MasterUser)
	if masterUser == "" {
		masterUser = "urmail-master"
	}
	if strings.ContainsAny(masterUser, "*:\r\n\t ") {
		return webmail.Submission{}, fmt.Errorf("%w: invalid master user", ErrInvalidInput)
	}
	if m.AuditFunc != nil {
		m.AuditFunc(ctx, p, targetAddress)
	}
	if msg.From == "" {
		msg.From = targetAddress
	}
	masterLogin := fmt.Sprintf("%s*%s", targetAddress, masterUser)
	return m.Submitter.Send(ctx, masterLogin, m.MasterSecret, msg)
}

// LocalDovecotOptions configures a LocalDovecotProvider.
type LocalDovecotOptions struct {
	Dialer          PrincipalIMAPDialer
	Submitter       PrincipalSubmitter
	AddressResolver func(ctx context.Context, p principal.Principal, reqAddress string) (string, error)
	AuditFunc       func(ctx context.Context, p principal.Principal, op, targetAddress string)
	Clock           func() time.Time
}

// LocalDovecotProvider implements MailProvider against local Dovecot (IMAP)
// and Postfix (SMTP submission) using Principal-authorized master credentials.
type LocalDovecotProvider struct {
	dialer          PrincipalIMAPDialer
	submitter       PrincipalSubmitter
	addressResolver func(ctx context.Context, p principal.Principal, reqAddress string) (string, error)
	auditFunc       func(ctx context.Context, p principal.Principal, op, targetAddress string)
	now             func() time.Time
}

// NewLocalDovecotProvider constructs a LocalDovecotProvider.
func NewLocalDovecotProvider(opts LocalDovecotOptions) *LocalDovecotProvider {
	nowFn := opts.Clock
	if nowFn == nil {
		nowFn = time.Now
	}
	return &LocalDovecotProvider{
		dialer:          opts.Dialer,
		submitter:       opts.Submitter,
		addressResolver: opts.AddressResolver,
		auditFunc:       opts.AuditFunc,
		now:             nowFn,
	}
}

// ProviderKind returns ProviderKindLocalDovecot.
func (p *LocalDovecotProvider) ProviderKind() string {
	return ProviderKindLocalDovecot
}

func validateMailboxPrincipal(pr principal.Principal, reqMailboxID int64) error {
	if pr.TenantID <= 0 || pr.MailboxID <= 0 {
		return ErrUnauthorized
	}
	if pr.UserID != 0 || pr.Role == principal.RolePlatformAdmin {
		return ErrForbiddenMailboxAccess
	}
	if pr.SubType != "" && pr.SubType != principal.SubTypeMailbox {
		return ErrForbiddenMailboxAccess
	}
	if reqMailboxID > 0 && reqMailboxID != pr.MailboxID {
		return ErrForbiddenMailboxAccess
	}
	return nil
}

func (p *LocalDovecotProvider) authorizeAndResolve(ctx context.Context, reqMailboxID int64, reqAddress, op string) (principal.Principal, string, error) {
	pr, ok := principal.FromContext(ctx)
	if !ok {
		return principal.Principal{}, "", ErrUnauthorized
	}
	if err := validateMailboxPrincipal(pr, reqMailboxID); err != nil {
		return principal.Principal{}, "", err
	}

	targetAddr := strings.TrimSpace(reqAddress)
	if p.addressResolver != nil {
		resolved, err := p.addressResolver(ctx, pr, targetAddr)
		if err != nil {
			return principal.Principal{}, "", err
		}
		targetAddr = strings.TrimSpace(resolved)
	}
	if targetAddr == "" {
		return principal.Principal{}, "", fmt.Errorf("%w: target address required", ErrInvalidInput)
	}

	if p.auditFunc != nil {
		p.auditFunc(ctx, pr, op, targetAddr)
	}
	return pr, targetAddr, nil
}

func (p *LocalDovecotProvider) dial(ctx context.Context, pr principal.Principal, targetAddr string) (webmail.Client, error) {
	if p.dialer == nil {
		return nil, fmt.Errorf("%w: imap dialer not configured", ErrUnsupported)
	}
	return p.dialer.DialForPrincipal(ctx, pr, targetAddr)
}

// ListFolders lists IMAP folders for the authorized mailbox.
func (p *LocalDovecotProvider) ListFolders(ctx context.Context, req ListFoldersRequest) ([]Folder, error) {
	pr, targetAddr, err := p.authorizeAndResolve(ctx, req.MailboxID, req.Address, "folders:list")
	if err != nil {
		return nil, err
	}
	client, err := p.dial(ctx, pr, targetAddr)
	if err != nil {
		return nil, err
	}
	defer func() { _ = client.Close() }()

	rawFolders, err := client.ListFolders(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Folder, 0, len(rawFolders))
	for _, f := range rawFolders {
		item := Folder{
			ID:         f.Name,
			Name:       f.Name,
			Delimiter:  f.Delimiter,
			SpecialUse: detectSpecialUse(f.Name, f.Flags),
			Flags:      append([]string(nil), f.Flags...),
		}
		if f.Messages != nil {
			item.TotalCount = int(*f.Messages)
		}
		if f.Unseen != nil {
			item.UnreadCount = int(*f.Unseen)
		}
		out = append(out, item)
	}
	return out, nil
}

// ListMessages lists messages in a folder with pagination and optional preview.
func (p *LocalDovecotProvider) ListMessages(ctx context.Context, req ListMessagesRequest) (*ListMessagesResult, error) {
	pr, targetAddr, err := p.authorizeAndResolve(ctx, req.MailboxID, req.Address, "messages:list")
	if err != nil {
		return nil, err
	}
	client, err := p.dial(ctx, pr, targetAddr)
	if err != nil {
		return nil, err
	}
	defer func() { _ = client.Close() }()

	folder := normalizeFolder(req.Folder)
	var cursorUID uint32
	if req.Cursor != "" {
		parsed, parseErr := strconv.ParseUint(strings.TrimSpace(req.Cursor), 10, 32)
		if parseErr != nil {
			return nil, fmt.Errorf("%w: invalid cursor", ErrInvalidInput)
		}
		cursorUID = uint32(parsed)
	}

	res, err := client.ListMessages(ctx, folder, webmail.ListOpts{
		Limit:     req.Limit,
		Offset:    req.Offset,
		Query:     req.Query,
		SortBy:    req.SortBy,
		SortDesc:  req.SortDesc,
		CursorUID: cursorUID,
		Preview:   req.Preview,
	})
	if err != nil {
		return nil, err
	}

	msgs := make([]MessageSummary, 0, len(res.Messages))
	for _, m := range res.Messages {
		msgs = append(msgs, mapWebmailSummary(req.LinkedAccountID, folder, m))
	}

	var nextCursor string
	if res.NextCursor > 0 {
		nextCursor = strconv.FormatUint(uint64(res.NextCursor), 10)
	}

	return &ListMessagesResult{
		Messages:    msgs,
		Total:       res.Total,
		NextCursor:  nextCursor,
		CursorReset: res.CursorReset,
		UIDValidity: res.UIDValidity,
	}, nil
}

// GetMessage fetches a single message detail by canonical ID.
func (p *LocalDovecotProvider) GetMessage(ctx context.Context, req GetMessageRequest) (*MessageDetail, error) {
	pr, targetAddr, err := p.authorizeAndResolve(ctx, req.MailboxID, req.Address, "messages:get")
	if err != nil {
		return nil, err
	}
	folder, uid, err := parseNativeID(req.Folder, req.ID.ProviderNativeID)
	if err != nil {
		return nil, err
	}
	client, err := p.dial(ctx, pr, targetAddr)
	if err != nil {
		return nil, err
	}
	defer func() { _ = client.Close() }()

	msg, err := client.GetMessage(ctx, folder, uid)
	if err != nil {
		return nil, err
	}
	if msg == nil {
		return nil, ErrNotFound
	}

	linkedID := req.LinkedAccountID
	if linkedID == 0 {
		linkedID = req.ID.LinkedAccountID
	}

	detail := &MessageDetail{
		MessageSummary: mapWebmailSummary(linkedID, folder, msg.MessageSummary),
		Cc:             mapAddresses(msg.Cc),
		Bcc:            mapAddresses(msg.Bcc),
		ReplyTo:        mapAddresses(msg.ReplyTo),
		TextBody:       msg.Text,
		HTMLBody:       msg.HTML,
		Attachments:    make([]AttachmentMeta, 0, len(msg.Attachments)),
	}
	detail.To = mapAddresses(msg.To)
	if msg.UIDValidity > 0 {
		detail.UIDValidity = msg.UIDValidity
	}
	for _, att := range msg.Attachments {
		detail.Attachments = append(detail.Attachments, AttachmentMeta{
			PartID:      att.PartID,
			Filename:    att.Filename,
			ContentType: att.ContentType,
			SizeBytes:   att.Size,
			ContentID:   att.ContentID,
			Inline:      att.Inline,
		})
	}
	return detail, nil
}

// GetAttachment downloads a single attachment part from a message.
func (p *LocalDovecotProvider) GetAttachment(ctx context.Context, req GetAttachmentRequest) (*AttachmentContent, error) {
	pr, targetAddr, err := p.authorizeAndResolve(ctx, req.MailboxID, req.Address, "attachments:get")
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.PartID) == "" {
		return nil, fmt.Errorf("%w: part_id required", ErrInvalidInput)
	}
	folder, uid, err := parseNativeID(req.Folder, req.ID.ProviderNativeID)
	if err != nil {
		return nil, err
	}
	client, err := p.dial(ctx, pr, targetAddr)
	if err != nil {
		return nil, err
	}
	defer func() { _ = client.Close() }()

	filename, contentType, data, err := client.GetAttachment(ctx, folder, uid, req.PartID)
	if err != nil {
		return nil, err
	}
	return &AttachmentContent{
		AttachmentMeta: AttachmentMeta{
			PartID:      req.PartID,
			Filename:    filename,
			ContentType: contentType,
			SizeBytes:   int64(len(data)),
		},
		Data: data,
	}, nil
}

// SetFlags adds or removes IMAP flags on the specified messages.
func (p *LocalDovecotProvider) SetFlags(ctx context.Context, req SetFlagsRequest) error {
	pr, targetAddr, err := p.authorizeAndResolve(ctx, req.MailboxID, req.Address, "messages:set_flags")
	if err != nil {
		return err
	}
	if len(req.IDs) == 0 || (len(req.AddFlags) == 0 && len(req.RemoveFlags) == 0) {
		return fmt.Errorf("%w: ids and flags required", ErrInvalidInput)
	}
	byFolder, order, err := groupUIDsByFolder(req.Folder, req.IDs)
	if err != nil {
		return err
	}
	client, err := p.dial(ctx, pr, targetAddr)
	if err != nil {
		return err
	}
	defer func() { _ = client.Close() }()

	for _, folder := range order {
		if err := client.SetFlags(ctx, folder, byFolder[folder], req.AddFlags, req.RemoveFlags); err != nil {
			return err
		}
	}
	return nil
}

// MoveMessages moves messages from SourceFolder to DestFolder.
func (p *LocalDovecotProvider) MoveMessages(ctx context.Context, req MoveMessagesRequest) (*MoveMessagesResult, error) {
	pr, targetAddr, err := p.authorizeAndResolve(ctx, req.MailboxID, req.Address, "messages:move")
	if err != nil {
		return nil, err
	}
	destFolder := strings.TrimSpace(req.DestFolder)
	if destFolder == "" || len(req.IDs) == 0 {
		return nil, fmt.Errorf("%w: dest_folder and ids required", ErrInvalidInput)
	}
	srcFolder := normalizeFolder(req.SourceFolder)
	uids := make([]uint32, 0, len(req.IDs))
	for _, id := range req.IDs {
		f, uid, parseErr := parseNativeID(srcFolder, id.ProviderNativeID)
		if parseErr != nil {
			return nil, parseErr
		}
		if req.SourceFolder == "" {
			srcFolder = f
		}
		uids = append(uids, uid)
	}

	client, err := p.dial(ctx, pr, targetAddr)
	if err != nil {
		return nil, err
	}
	defer func() { _ = client.Close() }()

	res, err := client.MoveMessages(ctx, srcFolder, uids, destFolder)
	if err != nil {
		return nil, err
	}

	moved := make([]CanonicalMessageID, 0, len(res.DestinationUIDs))
	for _, uid := range res.DestinationUIDs {
		moved = append(moved, CanonicalMessageID{
			LinkedAccountID:  req.LinkedAccountID,
			ProviderNativeID: formatNativeID(destFolder, uid),
		})
	}
	return &MoveMessagesResult{
		MovedIDs:               moved,
		DestinationUIDValidity: res.DestinationUIDValidity,
	}, nil
}

// DeleteMessages deletes (and optionally expunges) the specified messages.
func (p *LocalDovecotProvider) DeleteMessages(ctx context.Context, req DeleteMessagesRequest) error {
	pr, targetAddr, err := p.authorizeAndResolve(ctx, req.MailboxID, req.Address, "messages:delete")
	if err != nil {
		return err
	}
	if len(req.IDs) == 0 {
		return fmt.Errorf("%w: ids required", ErrInvalidInput)
	}
	byFolder, order, err := groupUIDsByFolder(req.Folder, req.IDs)
	if err != nil {
		return err
	}
	client, err := p.dial(ctx, pr, targetAddr)
	if err != nil {
		return err
	}
	defer func() { _ = client.Close() }()

	for _, folder := range order {
		if err := client.DeleteMessages(ctx, folder, byFolder[folder], req.Expunge); err != nil {
			return err
		}
	}
	return nil
}

// SendMessage submits an outgoing message via PrincipalSubmitter and
// optionally appends a copy to Sent.
func (p *LocalDovecotProvider) SendMessage(ctx context.Context, req SendMessageRequest) (*SendMessageResult, error) {
	pr, targetAddr, err := p.authorizeAndResolve(ctx, req.MailboxID, req.Address, "messages:send")
	if err != nil {
		return nil, err
	}
	if len(req.To) == 0 && len(req.Cc) == 0 && len(req.Bcc) == 0 {
		return nil, fmt.Errorf("%w: at least one recipient required", ErrInvalidInput)
	}
	if p.submitter == nil {
		return nil, fmt.Errorf("%w: submitter not configured", ErrUnsupported)
	}

	from := strings.TrimSpace(req.From)
	if from == "" {
		from = targetAddr
	}
	outgoing := webmail.Outgoing{
		From:        from,
		ReplyTo:     req.ReplyTo,
		To:          append([]string(nil), req.To...),
		Cc:          append([]string(nil), req.Cc...),
		Bcc:         append([]string(nil), req.Bcc...),
		Subject:     req.Subject,
		Text:        req.TextBody,
		HTML:        req.HTMLBody,
		InReplyTo:   req.InReplyTo,
		References:  req.References,
		Date:        p.now().UTC(),
		Attachments: make([]webmail.OutgoingAttachment, 0, len(req.Attachments)),
	}
	for _, att := range req.Attachments {
		outgoing.Attachments = append(outgoing.Attachments, webmail.OutgoingAttachment{
			ContentID:   att.ContentID,
			Inline:      att.Inline,
			Filename:    att.Filename,
			ContentType: att.ContentType,
			Content:     att.Content,
		})
	}

	sub, err := p.submitter.SendForPrincipal(ctx, pr, targetAddr, outgoing)
	if err != nil {
		return nil, err
	}

	result := &SendMessageResult{
		MessageID: outgoing.MessageID,
		Raw:       sub.Raw,
	}

	if req.SaveToSent && len(sub.Raw) > 0 && p.dialer != nil {
		client, dialErr := p.dial(ctx, pr, targetAddr)
		if dialErr != nil {
			return nil, dialErr
		}
		defer func() { _ = client.Close() }()
		saved, saveErr := client.SaveSentCopy(ctx, sub.Raw)
		if saveErr != nil {
			return nil, saveErr
		}
		if saved.UID > 0 {
			result.SentUID = strconv.FormatUint(uint64(saved.UID), 10)
		}
	}

	return result, nil
}

// SyncState returns the current folder UIDValidity and message counts.
func (p *LocalDovecotProvider) SyncState(ctx context.Context, req SyncStateRequest) (*SyncState, error) {
	pr, targetAddr, err := p.authorizeAndResolve(ctx, req.MailboxID, req.Address, "sync:state")
	if err != nil {
		return nil, err
	}
	client, err := p.dial(ctx, pr, targetAddr)
	if err != nil {
		return nil, err
	}
	defer func() { _ = client.Close() }()

	folder := normalizeFolder(req.Folder)
	uidValidity, err := client.FolderUIDValidity(ctx, folder)
	if err != nil {
		return nil, err
	}

	state := &SyncState{
		LinkedAccountID: req.LinkedAccountID,
		Folder:          folder,
		UIDValidity:     uidValidity,
		UpdatedAt:       p.now().UTC(),
	}

	if sr, ok := client.(webmail.FolderStatusReader); ok {
		total, unseen, countErr := sr.FolderCounts(ctx, folder)
		if countErr == nil {
			state.TotalMessages = int(total)
			state.UnreadMessages = int(unseen)
			return state, nil
		}
	}

	listRes, err := client.ListMessages(ctx, folder, webmail.ListOpts{Limit: 1})
	if err != nil {
		return nil, err
	}
	state.TotalMessages = listRes.Total
	if listRes.UIDValidity > 0 {
		state.UIDValidity = listRes.UIDValidity
	}
	if len(listRes.Messages) > 0 {
		state.Cursor = strconv.FormatUint(uint64(listRes.Messages[0].UID), 10)
	}
	return state, nil
}

// SyncDelta fetches incremental message changes starting after req.Cursor.
func (p *LocalDovecotProvider) SyncDelta(ctx context.Context, req SyncDeltaRequest) (*SyncDeltaResult, error) {
	pr, targetAddr, err := p.authorizeAndResolve(ctx, req.MailboxID, req.Address, "sync:delta")
	if err != nil {
		return nil, err
	}
	client, err := p.dial(ctx, pr, targetAddr)
	if err != nil {
		return nil, err
	}
	defer func() { _ = client.Close() }()

	folder := normalizeFolder(req.Folder)
	var cursorUID uint32
	if req.Cursor != "" {
		parsed, parseErr := strconv.ParseUint(strings.TrimSpace(req.Cursor), 10, 32)
		if parseErr != nil {
			return nil, fmt.Errorf("%w: invalid cursor", ErrInvalidInput)
		}
		cursorUID = uint32(parsed)
	}

	res, err := client.ListMessages(ctx, folder, webmail.ListOpts{
		Limit:     req.Limit,
		CursorUID: cursorUID,
	})
	if err != nil {
		return nil, err
	}

	changes := make([]DeltaChange, 0, len(res.Messages))
	for _, m := range res.Messages {
		summary := mapWebmailSummary(req.LinkedAccountID, folder, m)
		changes = append(changes, DeltaChange{
			Kind:    DeltaChangeUpsert,
			ID:      summary.ID,
			Message: &summary,
			Flags:   append([]string(nil), summary.Flags...),
		})
	}

	nextCursor := req.Cursor
	if res.NextCursor > 0 {
		nextCursor = strconv.FormatUint(uint64(res.NextCursor), 10)
	} else if len(res.Messages) > 0 {
		nextCursor = strconv.FormatUint(uint64(res.Messages[len(res.Messages)-1].UID), 10)
	}

	return &SyncDeltaResult{
		State: SyncState{
			LinkedAccountID: req.LinkedAccountID,
			Folder:          folder,
			UIDValidity:     res.UIDValidity,
			Cursor:          nextCursor,
			TotalMessages:   res.Total,
			UpdatedAt:       p.now().UTC(),
		},
		Changes: changes,
		HasMore: res.NextCursor > 0,
	}, nil
}

func normalizeFolder(folder string) string {
	trimmed := strings.TrimSpace(folder)
	if trimmed == "" {
		return defaultInboxFolder
	}
	return trimmed
}

func formatNativeID(folder string, uid uint32) string {
	return normalizeFolder(folder) + ":" + strconv.FormatUint(uint64(uid), 10)
}

func parseNativeID(defaultFolder, nativeID string) (string, uint32, error) {
	raw := strings.TrimSpace(nativeID)
	if raw == "" {
		return "", 0, fmt.Errorf("%w: provider_native_id required", ErrInvalidInput)
	}
	folder := normalizeFolder(defaultFolder)
	uidPart := raw
	if idx := strings.LastIndex(raw, ":"); idx > 0 && idx < len(raw)-1 {
		if parsed, err := strconv.ParseUint(raw[idx+1:], 10, 32); err == nil && parsed > 0 {
			if strings.TrimSpace(defaultFolder) == "" {
				folder = raw[:idx]
			}
			return folder, uint32(parsed), nil
		}
	}
	parsed, err := strconv.ParseUint(uidPart, 10, 32)
	if err != nil || parsed == 0 {
		return "", 0, fmt.Errorf("%w: invalid provider_native_id %q", ErrInvalidInput, nativeID)
	}
	return folder, uint32(parsed), nil
}

func groupUIDsByFolder(defaultFolder string, ids []CanonicalMessageID) (map[string][]uint32, []string, error) {
	byFolder := make(map[string][]uint32)
	order := make([]string, 0, 1)
	for _, id := range ids {
		folder, uid, err := parseNativeID(defaultFolder, id.ProviderNativeID)
		if err != nil {
			return nil, nil, err
		}
		if _, exists := byFolder[folder]; !exists {
			order = append(order, folder)
		}
		byFolder[folder] = append(byFolder[folder], uid)
	}
	return byFolder, order, nil
}

func mapWebmailSummary(linkedAccountID int64, folder string, m webmail.MessageSummary) MessageSummary {
	resolvedFolder := folder
	if m.Folder != "" {
		resolvedFolder = m.Folder
	}
	flags := append([]string(nil), m.Flags...)
	return MessageSummary{
		ID: CanonicalMessageID{
			LinkedAccountID:  linkedAccountID,
			ProviderNativeID: formatNativeID(resolvedFolder, m.UID),
		},
		ThreadID:       formatOptionalUint32(m.ThreadID),
		FolderLabels:   []string{resolvedFolder},
		Subject:        m.Subject,
		From:           mapAddresses(m.From),
		To:             mapAddresses(m.To),
		Snippet:        m.Preview,
		Flags:          flags,
		Read:           hasIMAPFlag(flags, `\Seen`),
		Starred:        hasIMAPFlag(flags, `\Flagged`),
		HasAttachments: m.HasAttachments,
		SizeBytes:      m.Size,
		Date:           m.Date,
		InternalDate:   m.InternalDate,
		MessageID:      m.MessageID,
		InReplyTo:      m.InReplyTo,
		UIDValidity:    m.UIDValidity,
	}
}

func mapAddresses(in []webmail.Address) []Address {
	if len(in) == 0 {
		return nil
	}
	out := make([]Address, 0, len(in))
	for _, a := range in {
		out = append(out, Address{Name: a.Name, Email: a.Email})
	}
	return out
}

func hasIMAPFlag(flags []string, target string) bool {
	for _, f := range flags {
		if strings.EqualFold(f, target) {
			return true
		}
	}
	return false
}

func formatOptionalUint32(v uint32) string {
	if v == 0 {
		return ""
	}
	return strconv.FormatUint(uint64(v), 10)
}

func detectSpecialUse(name string, flags []string) string {
	for _, f := range flags {
		switch {
		case strings.EqualFold(f, `\Inbox`):
			return `\Inbox`
		case strings.EqualFold(f, `\Sent`):
			return `\Sent`
		case strings.EqualFold(f, `\Drafts`):
			return `\Drafts`
		case strings.EqualFold(f, `\Trash`):
			return `\Trash`
		case strings.EqualFold(f, `\Junk`):
			return `\Junk`
		case strings.EqualFold(f, `\Archive`):
			return `\Archive`
		}
	}
	if strings.EqualFold(name, "INBOX") {
		return `\Inbox`
	}
	return ""
}
