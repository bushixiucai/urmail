package telegrambridge

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bushixiucai/urmail/internal/ai"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/imageproxy"
	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/timeutil"
	"github.com/bushixiucai/urmail/internal/webmail"
)

var (
	ErrPolicyDenied   = errors.New("telegrambridge: action denied by tenant content_policy")
	ErrSendDenied     = errors.New("telegrambridge: mailbox is not allowed to send")
	ErrQuotaExceeded  = errors.New("telegrambridge: AI quota exceeded")
	ErrAIUnavailable  = errors.New("telegrambridge: AI provider not configured or disabled")
	ErrInvalidAction  = errors.New("telegrambridge: invalid mail action")
	ErrSecretMissing  = errors.New("telegrambridge: mailbox credential unavailable")
	ErrExcludedFolder = errors.New("telegrambridge: folder is excluded from monitoring")
)

// PolicyAllows checks whether a tenant content_policy permits an operation:
//   - read: requires full_body or allow_send
//   - summarize: requires summary, full_body, or allow_send
//   - action (read/star/archive/spam): allowed on any enabled binding
//   - send: requires allow_send
func PolicyAllows(policy, op string) bool {
	p := strings.TrimSpace(policy)
	if p == "" {
		p = ContentPolicyNotifyOnly
	}
	switch op {
	case "action":
		return p == ContentPolicyNotifyOnly || p == ContentPolicySummary || p == ContentPolicyFullBody || p == ContentPolicyAllowSend
	case "summarize":
		return p == ContentPolicySummary || p == ContentPolicyFullBody || p == ContentPolicyAllowSend
	case "read":
		return p == ContentPolicyFullBody || p == ContentPolicyAllowSend
	case "send":
		return p == ContentPolicyAllowSend
	default:
		return false
	}
}

// IsExcludedFolder returns true for Junk, Spam, Trash, Deleted Items, Drafts,
// Sent, Sent Messages (case-insensitive) or SPECIAL-USE flags \Junk, \Trash, \Drafts, \Sent.
func IsExcludedFolder(name string, flags []string) bool {
	for _, f := range flags {
		switch strings.ToLower(strings.TrimSpace(f)) {
		case `\junk`, `\trash`, `\drafts`, `\sent`:
			return true
		}
	}
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "junk", "spam", "trash", "deleted items", "drafts", "sent", "sent messages":
		return true
	}
	return false
}

// AttachmentMeta is the metadata-only attachment descriptor (no body bytes).
type AttachmentMeta struct {
	PartID      string `json:"part_id,omitempty"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type,omitempty"`
	SizeBytes   int64  `json:"size_bytes"`
}

// MailListItem is a compact message header entry for /inbox and Mini App lists.
type MailListItem struct {
	MailboxID      int64      `json:"mailbox_id,omitempty"`
	MailboxAddress string     `json:"mailbox_address,omitempty"`
	Folder         string     `json:"folder,omitempty"`
	UID            uint32     `json:"uid"`
	UIDValidity    uint32     `json:"uid_validity,omitempty"`
	Subject        string     `json:"subject"`
	From           string     `json:"from"`
	To             string     `json:"to,omitempty"`
	Snippet        string     `json:"snippet,omitempty"`
	Unread         bool       `json:"unread"`
	Flagged        bool       `json:"flagged"`
	HasAttachments bool       `json:"has_attachments"`
	Date           *time.Time `json:"date,omitempty"`
}

// MailListResult is returned by ListMessages.
type MailListResult struct {
	MailboxID      int64          `json:"mailbox_id"`
	MailboxAddress string         `json:"mailbox_address"`
	Folder         string         `json:"folder"`
	Total          int            `json:"total"`
	HasMore        bool           `json:"has_more"`
	Messages       []MailListItem `json:"messages"`
}

// UnifiedMailListResult merges INBOX messages across all bound mailboxes for a Telegram user.
type UnifiedMailListResult struct {
	Total          int            `json:"total"`
	HasMore        bool           `json:"has_more"`
	MailboxesCount int            `json:"mailboxes_count"`
	Messages       []MailListItem `json:"messages"`
}

// MailReadResult is returned by ReadMessage.
type MailReadResult struct {
	TenantID           int64             `json:"tenant_id"`
	MailboxID          int64             `json:"mailbox_id"`
	Folder             string            `json:"folder"`
	UID                uint32            `json:"uid"`
	UIDValidity        uint32            `json:"uid_validity"`
	Subject            string            `json:"subject"`
	From               []webmail.Address `json:"from"`
	To                 []webmail.Address `json:"to,omitempty"`
	Cc                 []webmail.Address `json:"cc,omitempty"`
	ReplyTo            []webmail.Address `json:"reply_to,omitempty"`
	Date               *time.Time        `json:"date,omitempty"`
	MessageID          string            `json:"message_id,omitempty"`
	Text               string            `json:"text"`
	HTML               string            `json:"html,omitempty"`
	HasRemoteImages    bool              `json:"has_remote_images,omitempty"`
	RemoteImagesLoaded bool              `json:"remote_images_loaded,omitempty"`
	Unread             bool              `json:"unread"`
	Flagged            bool              `json:"flagged"`
	Attachments        []AttachmentMeta  `json:"attachments,omitempty"`
}

// MailSummarizeResult is returned by SummarizeMessage.
type MailSummarizeResult struct {
	TenantID    int64           `json:"tenant_id"`
	MailboxID   int64           `json:"mailbox_id"`
	Folder      string          `json:"folder"`
	UID         uint32          `json:"uid"`
	Subject     string          `json:"subject"`
	Summary     json.RawMessage `json:"summary"`
	SummaryText string          `json:"summary_text,omitempty"`
	Model       string          `json:"model,omitempty"`
}

// MailOps executes real IMAP, SMTP, and AI operations on behalf of bound Telegram users.
type MailOps struct {
	Store             *Store
	Dialer            webmail.Dialer
	Submitter         webmail.Submitter
	MaySend           func(context.Context, int64, int64) (bool, error)
	Secrets           SecretsBox
	AICloudEndpoints  []string
	AILocalEndpoints  []string
	AIProviderFactory func(store.AiProviderConfigs) (ai.Provider, error)
	RenderKey         []byte
}

func (m *MailOps) unsealSecret(sealed string) (string, error) {
	if strings.TrimSpace(sealed) == "" || m.Secrets == nil {
		return "", ErrSecretMissing
	}
	plain, err := m.Secrets.DecryptString(sealed)
	if err != nil || strings.TrimSpace(plain) == "" {
		return "", ErrSecretMissing
	}
	return plain, nil
}

func (m *MailOps) dialBinding(ctx context.Context, b *MailboxBinding) (webmail.Client, string, error) {
	if m.Dialer == nil {
		return nil, "", errors.New("telegrambridge: IMAP dialer not configured")
	}
	secret, err := m.unsealSecret(b.SealedMailSecret)
	if err != nil {
		return nil, "", err
	}
	client, err := m.Dialer.Dial(ctx, b.MailboxAddress, secret)
	if err != nil {
		return nil, "", err
	}
	return client, secret, nil
}

func isInternalDovecotFolder(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	return lower == "dovecot" || strings.HasPrefix(lower, "dovecot.")
}

func filterVisibleFolders(folders []webmail.Folder) []webmail.Folder {
	visible := make([]webmail.Folder, 0, len(folders))
	for _, f := range folders {
		if hasIMAPFlag(f.Flags, `\Noselect`) || isInternalDovecotFolder(f.Name) {
			continue
		}
		visible = append(visible, f)
	}
	return visible
}

// ListFolders lists IMAP folders for a bound mailbox, enriching unread/total counts when supported.
func (m *MailOps) ListFolders(ctx context.Context, chatID, tenantID, mailboxID int64) ([]webmail.Folder, error) {
	b, err := m.Store.GetMailboxBindingForChat(ctx, chatID, tenantID, mailboxID)
	if err != nil {
		return nil, err
	}
	client, _, err := m.dialBinding(ctx, b)
	if err != nil {
		return nil, err
	}
	defer func() { _ = client.Close() }()
	folders, err := client.ListFolders(ctx)
	if err != nil {
		return nil, err
	}
	folders = filterVisibleFolders(folders)
	if statusReader, ok := client.(webmail.FolderStatusReader); ok {
		statusCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		for i := range folders {
			if i >= 20 || statusCtx.Err() != nil {
				break
			}
			if folders[i].Unseen != nil && folders[i].Messages != nil {
				continue
			}
			msgs, unseen, cErr := statusReader.FolderCounts(statusCtx, folders[i].Name)
			if cErr == nil {
				mCount := msgs
				uCount := unseen
				folders[i].Messages = &mCount
				folders[i].Unseen = &uCount
			}
		}
	}
	return folders, nil
}

func buildUnreadQuery(query string, unreadOnly bool) string {
	return buildListQuery(query, unreadOnly, false)
}

func buildListQuery(query string, unreadOnly, starredOnly bool) string {
	q := strings.TrimSpace(query)
	lower := strings.ToLower(q)
	fields := strings.Fields(lower)
	var prefixes []string
	if unreadOnly {
		hasUnread := false
		for _, tok := range fields {
			if tok == "is:unread" || tok == "is:unseen" || tok == "unread" || tok == "unseen" {
				hasUnread = true
				break
			}
		}
		if !hasUnread {
			prefixes = append(prefixes, "is:unread")
		}
	}
	if starredOnly {
		hasStarred := false
		for _, tok := range fields {
			if tok == "is:starred" || tok == "is:flagged" || tok == "starred" || tok == "flagged" {
				hasStarred = true
				break
			}
		}
		if !hasStarred {
			prefixes = append(prefixes, "is:starred")
		}
	}
	if len(prefixes) == 0 {
		return q
	}
	if q == "" {
		return strings.Join(prefixes, " ")
	}
	return strings.Join(prefixes, " ") + " " + q
}

func formatFirstAddress(addrs []webmail.Address) string {
	if len(addrs) == 0 {
		return ""
	}
	if strings.TrimSpace(addrs[0].Name) != "" {
		return fmt.Sprintf("%s <%s>", addrs[0].Name, addrs[0].Email)
	}
	return addrs[0].Email
}

func mapSummariesToMailListItems(b *MailboxBinding, folder string, res webmail.ListResult) []MailListItem {
	items := make([]MailListItem, 0, len(res.Messages))
	for _, msg := range res.Messages {
		unread := !hasIMAPFlag(msg.Flags, `\Seen`)
		date := msg.Date
		if date == nil {
			date = msg.InternalDate
		}
		items = append(items, MailListItem{
			MailboxID:      b.MailboxID,
			MailboxAddress: b.MailboxAddress,
			Folder:         folder,
			UID:            msg.UID,
			UIDValidity:    res.UIDValidity,
			Subject:        msg.Subject,
			From:           formatFirstAddress(msg.From),
			To:             formatFirstAddress(msg.To),
			Snippet:        strings.TrimSpace(msg.Preview),
			Unread:         unread,
			Flagged:        hasIMAPFlag(msg.Flags, `\Flagged`),
			HasAttachments: msg.HasAttachments,
			Date:           date,
		})
	}
	return items
}

// ListMessages lists messages in a bound mailbox folder with native IMAP unread/search filtering and snippets.
func (m *MailOps) ListMessages(ctx context.Context, chatID, tenantID, mailboxID int64, folder, query string, unreadOnly bool, limit, offset int) (*MailListResult, error) {
	return m.ListMessagesFiltered(ctx, chatID, tenantID, mailboxID, folder, query, unreadOnly, false, limit, offset)
}

// ListMessagesFiltered lists messages in a bound mailbox folder with unread/starred/search filtering.
func (m *MailOps) ListMessagesFiltered(ctx context.Context, chatID, tenantID, mailboxID int64, folder, query string, unreadOnly, starredOnly bool, limit, offset int) (*MailListResult, error) {
	b, err := m.Store.GetMailboxBindingForChat(ctx, chatID, tenantID, mailboxID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(folder) == "" {
		folder = "INBOX"
	}
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	if offset < 0 {
		offset = 0
	}
	client, _, err := m.dialBinding(ctx, b)
	if err != nil {
		return nil, err
	}
	defer func() { _ = client.Close() }()

	res, err := client.ListMessages(ctx, folder, webmail.ListOpts{
		Limit:    limit,
		Offset:   offset,
		SortBy:   "", // default UID-descending (newest first), matching Webmail and immune to restored mtimes
		SortDesc: true,
		Query:    buildListQuery(query, unreadOnly, starredOnly),
		Preview:  true,
	})
	if err != nil {
		return nil, err
	}
	items := mapSummariesToMailListItems(b, folder, res)
	return &MailListResult{
		MailboxID:      b.MailboxID,
		MailboxAddress: b.MailboxAddress,
		Folder:         folder,
		Total:          res.Total,
		HasMore:        offset+len(res.Messages) < res.Total,
		Messages:       items,
	}, nil
}

// ListUnifiedInbox merges recent INBOX messages across all bound mailboxes for a Telegram chat.
func (m *MailOps) ListUnifiedInbox(ctx context.Context, chatID int64, query string, unreadOnly bool, limit int) (*UnifiedMailListResult, error) {
	return m.ListUnifiedInboxFiltered(ctx, chatID, query, unreadOnly, false, limit)
}

// ListUnifiedInboxFiltered merges recent INBOX messages across all bound mailboxes with unread/starred filtering.
func (m *MailOps) ListUnifiedInboxFiltered(ctx context.Context, chatID int64, query string, unreadOnly, starredOnly bool, limit int) (*UnifiedMailListResult, error) {
	bindings, err := m.Store.ListMailboxBindingsByChat(ctx, chatID)
	if err != nil {
		return nil, err
	}
	if len(bindings) == 0 {
		return nil, ErrBindingNotFound
	}
	if limit <= 0 || limit > 50 {
		limit = 25
	}
	const maxMergedMailboxes = 10
	if len(bindings) > maxMergedMailboxes {
		bindings = bindings[:maxMergedMailboxes]
	}

	type boxResult struct {
		items   []MailListItem
		total   int
		hasMore bool
		err     error
	}
	results := make([]boxResult, len(bindings))
	var wg sync.WaitGroup
	effectiveQuery := buildListQuery(query, unreadOnly, starredOnly)

	for i := range bindings {
		idx := i
		b := bindings[idx]
		wg.Add(1)
		go func() {
			defer wg.Done()
			boxCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
			defer cancel()
			client, _, dialErr := m.dialBinding(boxCtx, &b)
			if dialErr != nil {
				results[idx].err = dialErr
				return
			}
			defer func() { _ = client.Close() }()
			res, listErr := client.ListMessages(boxCtx, "INBOX", webmail.ListOpts{
				Limit:    limit,
				Offset:   0,
				SortBy:   "", // default UID-descending (newest first), matching Webmail and immune to restored mtimes
				SortDesc: true,
				Query:    effectiveQuery,
				Preview:  true,
			})
			if listErr != nil {
				results[idx].err = listErr
				return
			}
			results[idx] = boxResult{
				items:   mapSummariesToMailListItems(&b, "INBOX", res),
				total:   res.Total,
				hasMore: len(res.Messages) < res.Total,
			}
		}()
	}
	wg.Wait()

	var merged []MailListItem
	total := 0
	anyMore := false
	successCount := 0
	var firstErr error
	for _, r := range results {
		if r.err != nil {
			if firstErr == nil {
				firstErr = r.err
			}
			continue
		}
		successCount++
		total += r.total
		if r.hasMore {
			anyMore = true
		}
		merged = append(merged, r.items...)
	}
	if successCount == 0 && firstErr != nil {
		return nil, firstErr
	}
	sort.SliceStable(merged, func(i, j int) bool {
		di, dj := merged[i].Date, merged[j].Date
		if di != nil && dj != nil {
			if !di.Equal(*dj) {
				return di.After(*dj)
			}
		} else if di != nil {
			return true
		} else if dj != nil {
			return false
		}
		if merged[i].UID != merged[j].UID {
			return merged[i].UID > merged[j].UID
		}
		return merged[i].MailboxID < merged[j].MailboxID
	})
	if len(merged) > limit {
		merged = merged[:limit]
		anyMore = true
	}
	if merged == nil {
		merged = []MailListItem{}
	}
	return &UnifiedMailListResult{
		Total:          total,
		HasMore:        anyMore || total > len(merged),
		MailboxesCount: len(bindings),
		Messages:       merged,
	}, nil
}

func hasIMAPFlag(flags []string, want string) bool {
	for _, f := range flags {
		if strings.EqualFold(strings.TrimSpace(f), want) {
			return true
		}
	}
	return false
}

// ReadMiniAppOpts controls Mini App message rendering, remote-image loading, and seen marking.
type ReadMiniAppOpts struct {
	LoadImages           bool
	LoadImagesExplicit   bool
	AllowAllRemoteImages bool
	TrustedImageSenders  []string
	MarkSeen             bool
	ColorScheme          webmail.ColorScheme
}

// ReadMessage fetches full message body + attachment metadata when content_policy allows.
func (m *MailOps) ReadMessage(ctx context.Context, chatID, tenantID, mailboxID int64, folder string, uid uint32) (*MailReadResult, error) {
	return m.readMessage(ctx, chatID, tenantID, mailboxID, folder, uid, false, ReadMiniAppOpts{})
}

// ReadMessageForMiniApp fetches a full message with sanitized HTML for direct HTTPS Mini App display
// and marks the message as \Seen on IMAP if it was unread.
func (m *MailOps) ReadMessageForMiniApp(ctx context.Context, chatID, tenantID, mailboxID int64, folder string, uid uint32) (*MailReadResult, error) {
	return m.ReadMessageForMiniAppOpts(ctx, chatID, tenantID, mailboxID, folder, uid, false, webmail.ColorSchemeNone)
}

// ReadMessageForMiniAppOpts fetches a full message for Mini App with mobile viewport adaptation
// and optional remote-image loading.
func (m *MailOps) ReadMessageForMiniAppOpts(ctx context.Context, chatID, tenantID, mailboxID int64, folder string, uid uint32, loadImages bool, colorScheme webmail.ColorScheme) (*MailReadResult, error) {
	return m.ReadMessageForMiniAppWithOpts(ctx, chatID, tenantID, mailboxID, folder, uid, ReadMiniAppOpts{
		LoadImages:         loadImages,
		LoadImagesExplicit: loadImages,
		MarkSeen:           true,
		ColorScheme:        colorScheme,
	})
}

// ReadMessageForMiniAppWithOpts fetches a full message for Mini App with fine-grained image and seen options.
func (m *MailOps) ReadMessageForMiniAppWithOpts(ctx context.Context, chatID, tenantID, mailboxID int64, folder string, uid uint32, opts ReadMiniAppOpts) (*MailReadResult, error) {
	return m.readMessage(ctx, chatID, tenantID, mailboxID, folder, uid, true, opts)
}

type flagSetter interface {
	SetFlags(ctx context.Context, folder string, uids []uint32, add, remove []string) error
}

func markSeenOnRead(ctx context.Context, client flagSetter, folder string, uid uint32, flags []string) bool {
	if hasIMAPFlag(flags, `\Seen`) {
		return false
	}
	if err := client.SetFlags(ctx, folder, []uint32{uid}, []string{`\Seen`}, nil); err != nil {
		return true
	}
	return false
}

const (
	maxInlineCIDBytes      = 512 * 1024
	maxInlineCIDTotalBytes = 2 * 1024 * 1024
)

type attachmentFetcher interface {
	GetAttachment(ctx context.Context, folder string, uid uint32, partID string) (filename, contentType string, data []byte, err error)
}

func normalizeSafeInlineImageMIME(raw string) (string, bool) {
	mimeType := strings.ToLower(strings.TrimSpace(raw))
	if idx := strings.IndexByte(mimeType, ';'); idx >= 0 {
		mimeType = strings.TrimSpace(mimeType[:idx])
	}
	if mimeType == "image/jpg" {
		mimeType = "image/jpeg"
	}
	switch mimeType {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return mimeType, true
	default:
		return "", false
	}
}

func buildInlineCIDRewriter(ctx context.Context, fetcher attachmentFetcher, folder string, uid uint32, atts []webmail.AttachmentMeta) func(cid string) (string, bool) {
	if fetcher == nil || len(atts) == 0 {
		return nil
	}
	byCID := make(map[string]webmail.AttachmentMeta)
	for _, a := range atts {
		cid := strings.ToLower(strings.Trim(strings.TrimSpace(a.ContentID), "<>"))
		if cid == "" || strings.TrimSpace(a.PartID) == "" {
			continue
		}
		if _, exists := byCID[cid]; !exists {
			byCID[cid] = a
		}
	}
	if len(byCID) == 0 {
		return nil
	}
	cache := make(map[string]string, len(byCID))
	totalBytes := 0
	return func(rawCID string) (string, bool) {
		key := strings.ToLower(strings.Trim(strings.TrimSpace(rawCID), "<>"))
		if key == "" {
			return "", false
		}
		meta, ok := byCID[key]
		if !ok {
			if unesc, err := url.PathUnescape(rawCID); err == nil {
				alt := strings.ToLower(strings.Trim(strings.TrimSpace(unesc), "<>"))
				if alt != "" && alt != key {
					key = alt
					meta, ok = byCID[key]
				}
			}
		}
		if cached, found := cache[key]; found {
			return cached, cached != ""
		}
		if !ok {
			cache[key] = ""
			return "", false
		}
		if meta.Size > maxInlineCIDBytes {
			cache[key] = ""
			return "", false
		}
		_, contentType, data, err := fetcher.GetAttachment(ctx, folder, uid, meta.PartID)
		if err != nil || len(data) == 0 || len(data) > maxInlineCIDBytes {
			cache[key] = ""
			return "", false
		}
		mimeType, ok := normalizeSafeInlineImageMIME(contentType)
		if !ok {
			mimeType, ok = normalizeSafeInlineImageMIME(meta.ContentType)
		}
		if !ok {
			lowerCT := strings.ToLower(strings.TrimSpace(contentType))
			if lowerCT == "" || strings.HasPrefix(lowerCT, "application/octet-stream") {
				mimeType, ok = normalizeSafeInlineImageMIME(http.DetectContentType(data))
			}
		}
		if !ok {
			cache[key] = ""
			return "", false
		}
		if totalBytes+len(data) > maxInlineCIDTotalBytes {
			cache[key] = ""
			return "", false
		}
		totalBytes += len(data)
		dataURI := "data:" + mimeType + ";base64," + base64.StdEncoding.EncodeToString(data)
		cache[key] = dataURI
		return dataURI, true
	}
}

func resolveMessageDate(msg *webmail.Message) *time.Time {
	if msg == nil {
		return nil
	}
	if msg.Date != nil {
		return msg.Date
	}
	if msg.ReceivedDate != nil {
		return msg.ReceivedDate
	}
	return msg.InternalDate
}

func senderMatchesTrusted(from []webmail.Address, trusted []string) bool {
	if len(from) == 0 || len(trusted) == 0 {
		return false
	}
	for _, a := range from {
		email := strings.ToLower(strings.TrimSpace(a.Email))
		if email == "" {
			continue
		}
		for _, t := range trusted {
			cand := strings.ToLower(strings.TrimSpace(t))
			if cand != "" && email == cand {
				return true
			}
		}
	}
	return false
}

func (m *MailOps) imageProxyRewriter(mailboxID int64, uid uint32) func(string) (string, bool) {
	signer := imageproxy.NewSigner(m.RenderKey)
	if !signer.Enabled() {
		return nil
	}
	return func(remote string) (string, bool) {
		token, signature, err := signer.Sign(imageproxy.Payload{
			MailboxID: mailboxID,
			UID:       uid,
			Expires:   time.Now().Add(imageproxy.SignatureTTL).Unix(),
			URL:       remote,
		})
		if err != nil {
			return "", false
		}
		return "/api/v1/mailbox/images/proxy?u=" + token + "&sig=" + signature, true
	}
}

func (m *MailOps) readMessage(ctx context.Context, chatID, tenantID, mailboxID int64, folder string, uid uint32, bypassPolicy bool, opts ReadMiniAppOpts) (*MailReadResult, error) {
	b, err := m.Store.GetMailboxBindingForChat(ctx, chatID, tenantID, mailboxID)
	if err != nil {
		return nil, err
	}
	if !bypassPolicy && !PolicyAllows(b.ContentPolicy, "read") {
		return nil, ErrPolicyDenied
	}
	if strings.TrimSpace(folder) == "" {
		folder = "INBOX"
	}
	client, _, err := m.dialBinding(ctx, b)
	if err != nil {
		return nil, err
	}
	defer func() { _ = client.Close() }()

	msg, err := client.GetMessage(ctx, folder, uid)
	if err != nil {
		return nil, err
	}
	unread := !hasIMAPFlag(msg.Flags, `\Seen`)
	if opts.MarkSeen && unread {
		unread = markSeenOnRead(ctx, client, folder, uid, msg.Flags)
	}
	atts := make([]AttachmentMeta, 0, len(msg.Attachments))
	for _, a := range msg.Attachments {
		if a.Inline {
			continue
		}
		atts = append(atts, AttachmentMeta{
			PartID:      a.PartID,
			Filename:    a.Filename,
			ContentType: a.ContentType,
			SizeBytes:   a.Size,
		})
	}
	allowRemote := false
	if bypassPolicy {
		if opts.LoadImagesExplicit {
			allowRemote = opts.LoadImages
		} else {
			allowRemote = opts.AllowAllRemoteImages || senderMatchesTrusted(msg.From, opts.TrustedImageSenders)
		}
	}
	htmlBody := msg.HTML
	hasRemoteImages := false
	if bypassPolicy && strings.TrimSpace(htmlBody) != "" {
		cidRewriter := buildInlineCIDRewriter(ctx, client, folder, uid, msg.Attachments)
		inlined := webmail.InlineCSS(htmlBody, webmail.UAClassMobile, opts.ColorScheme)
		sanitizeOpts := webmail.SanitizeOptions{
			AllowRemoteImages: allowRemote,
			CIDRewriter:       cidRewriter,
		}
		if allowRemote {
			sanitizeOpts.RemoteImageProxy = m.imageProxyRewriter(b.MailboxID, msg.UID)
		}
		safe, notes := webmail.SanitizeHTMLOpts(inlined, sanitizeOpts)
		hasRemoteImages = slices.Contains(notes, webmail.NoteRemoteImagesBlocked)
		htmlBody = webmail.AdaptHTMLForViewport(safe, webmail.Viewport{
			UAClass:     webmail.UAClassMobile,
			Width:       390,
			ColorScheme: opts.ColorScheme,
		})
	}
	return &MailReadResult{
		TenantID:           b.TenantID,
		MailboxID:          b.MailboxID,
		Folder:             folder,
		UID:                msg.UID,
		UIDValidity:        msg.UIDValidity,
		Subject:            msg.Subject,
		From:               msg.From,
		To:                 msg.To,
		Cc:                 msg.Cc,
		ReplyTo:            msg.ReplyTo,
		Date:               resolveMessageDate(msg),
		MessageID:          msg.MessageID,
		Text:               msg.Text,
		HTML:               htmlBody,
		HasRemoteImages:    hasRemoteImages,
		RemoteImagesLoaded: allowRemote,
		Unread:             unread,
		Flagged:            hasIMAPFlag(msg.Flags, `\Flagged`),
		Attachments:        atts,
	}, nil
}

// GetAttachmentForMiniApp downloads a specific attachment part for a bound mailbox.
func (m *MailOps) GetAttachmentForMiniApp(ctx context.Context, chatID, tenantID, mailboxID int64, folder string, uid uint32, partID string) (filename, contentType string, data []byte, err error) {
	b, err := m.Store.GetMailboxBindingForChat(ctx, chatID, tenantID, mailboxID)
	if err != nil {
		return "", "", nil, err
	}
	if strings.TrimSpace(folder) == "" {
		folder = "INBOX"
	}
	client, _, err := m.dialBinding(ctx, b)
	if err != nil {
		return "", "", nil, err
	}
	defer func() { _ = client.Close() }()
	return client.GetAttachment(ctx, folder, uid, partID)
}

// SummarizeMessage generates an AI summary for a message when content_policy and AI quota allow.
func (m *MailOps) SummarizeMessage(ctx context.Context, chatID, tenantID, mailboxID int64, folder string, uid uint32) (*MailSummarizeResult, error) {
	return m.summarizeMessage(ctx, chatID, tenantID, mailboxID, folder, uid, false)
}

// SummarizeMessageForMiniApp generates an AI summary for direct HTTPS Mini App display.
func (m *MailOps) SummarizeMessageForMiniApp(ctx context.Context, chatID, tenantID, mailboxID int64, folder string, uid uint32) (*MailSummarizeResult, error) {
	return m.summarizeMessage(ctx, chatID, tenantID, mailboxID, folder, uid, true)
}

func (m *MailOps) summarizeMessage(ctx context.Context, chatID, tenantID, mailboxID int64, folder string, uid uint32, bypassPolicy bool) (*MailSummarizeResult, error) {
	b, err := m.Store.GetMailboxBindingForChat(ctx, chatID, tenantID, mailboxID)
	if err != nil {
		return nil, err
	}
	if !bypassPolicy && !PolicyAllows(b.ContentPolicy, "summarize") {
		return nil, ErrPolicyDenied
	}
	if strings.TrimSpace(folder) == "" {
		folder = "INBOX"
	}

	providerCfg, provider, err := m.resolveAIProvider(ctx, b.TenantID, b.MailboxID)
	if err != nil {
		return nil, err
	}

	client, _, err := m.dialBinding(ctx, b)
	if err != nil {
		return nil, err
	}
	defer func() { _ = client.Close() }()

	msg, err := client.GetMessage(ctx, folder, uid)
	if err != nil {
		return nil, err
	}

	body := strings.TrimSpace(msg.Text)
	if body == "" {
		body = strings.TrimSpace(msg.HTML)
	}
	if len(body) > 65536 {
		body = body[:65536]
	}
	if body == "" {
		body = msg.Subject
	}
	if strings.TrimSpace(body) == "" {
		return nil, errors.New("telegrambridge: message has no summarizable content")
	}

	fromStr := ""
	if len(msg.From) > 0 {
		fromStr = msg.From[0].Email
	}
	input := ai.OperationInput{
		Operation:   "summarize",
		Subject:     msg.Subject,
		From:        fromStr,
		Body:        body,
		LengthLimit: 3,
	}
	req, err := ai.StructuredRequest(input)
	if err != nil {
		return nil, err
	}
	req.Model = providerCfg.Model

	callCtx, cancel := context.WithTimeout(ctx, ai.OperationCallTimeout("summarize"))
	defer cancel()
	raw, _, _, err := ai.CompleteValidated(callCtx, provider, "summarize", req, ai.StructuredParams(input))
	if err != nil {
		return nil, err
	}

	return &MailSummarizeResult{
		TenantID:    b.TenantID,
		MailboxID:   b.MailboxID,
		Folder:      folder,
		UID:         msg.UID,
		Subject:     msg.Subject,
		Summary:     raw,
		SummaryText: extractSummaryText(raw),
		Model:       providerCfg.Model,
	}, nil
}

func extractSummaryText(raw json.RawMessage) string {
	var m map[string]any
	if json.Unmarshal(raw, &m) == nil {
		for _, k := range []string{"summary", "text", "tldr"} {
			if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
		if bullets, ok := m["bullets"].([]any); ok && len(bullets) > 0 {
			var lines []string
			for _, item := range bullets {
				if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
					lines = append(lines, "• "+strings.TrimSpace(s))
				}
			}
			if len(lines) > 0 {
				return strings.Join(lines, "\n")
			}
		}
	}
	return strings.TrimSpace(string(raw))
}

func (m *MailOps) resolveAIProvider(ctx context.Context, tenantID, mailboxID int64) (store.AiProviderConfigs, ai.Provider, error) {
	if m.Store == nil || m.Store.PlatformPool == nil {
		return store.AiProviderConfigs{}, nil, ErrAIUnavailable
	}
	pCtx := isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
	q := db.Queries(m.Store.PlatformPool)
	cfg, err := q.PlatformGetAIProvider(pCtx, tenantID)
	if err != nil || !cfg.Enabled {
		return store.AiProviderConfigs{}, nil, ErrAIUnavailable
	}

	// Enforce tenant/mailbox AI call quota when limits are configured.
	now := m.Store.now()
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 1, 0)
	usage, uErr := q.PlatformAIQuotaUsage(pCtx, store.PlatformAIQuotaUsageParams{
		TenantID:          tenantID,
		MailboxID:         mailboxID,
		IndependentWindow: false,
		PeriodStart:       timeutil.Micro(start),
		PeriodEnd:         timeutil.Micro(end),
	})
	if uErr == nil {
		if cfg.NonplatformCallLimit > 0 && usage.CallsUsed >= cfg.NonplatformCallLimit {
			return cfg, nil, ErrQuotaExceeded
		}
		if cfg.NonplatformMailboxCallLimit > 0 && usage.MailboxCallsUsed >= cfg.NonplatformMailboxCallLimit {
			return cfg, nil, ErrQuotaExceeded
		}
	}

	if m.AIProviderFactory != nil {
		p, fErr := m.AIProviderFactory(cfg)
		return cfg, p, fErr
	}
	cred := ""
	if cfg.Provider != ai.ProviderOllama {
		if m.Secrets == nil {
			return cfg, nil, ErrAIUnavailable
		}
		cred, err = m.Secrets.DecryptString(cfg.EncryptedKey)
		if err != nil {
			return cfg, nil, ErrAIUnavailable
		}
	}
	p, err := ai.ConfiguredProvider(cfg.Provider, cfg.Endpoint, cfg.Model, cred, m.AICloudEndpoints, m.AILocalEndpoints)
	return cfg, p, err
}

// MoveMessage moves a single message UID to destFolder.
func (m *MailOps) MoveMessage(ctx context.Context, chatID, tenantID, mailboxID int64, fromFolder string, uid uint32, destFolder string) error {
	b, err := m.Store.GetMailboxBindingForChat(ctx, chatID, tenantID, mailboxID)
	if err != nil {
		return err
	}
	if !PolicyAllows(b.ContentPolicy, "action") {
		return ErrPolicyDenied
	}
	from := strings.TrimSpace(fromFolder)
	if from == "" {
		from = "INBOX"
	}
	dest := strings.TrimSpace(destFolder)
	if uid == 0 || dest == "" {
		return ErrInvalidAction
	}
	if strings.EqualFold(from, dest) {
		return nil
	}
	client, _, err := m.dialBinding(ctx, b)
	if err != nil {
		return err
	}
	defer func() { _ = client.Close() }()
	_, err = client.MoveMessages(ctx, from, []uint32{uid}, dest)
	return err
}

// PerformAction executes read, unread, star, unstar, archive, spam, or delete on a bound mailbox message.
func (m *MailOps) PerformAction(ctx context.Context, chatID, tenantID, mailboxID int64, folder string, uid uint32, action string) error {
	return m.BatchAction(ctx, chatID, tenantID, mailboxID, folder, []uint32{uid}, action)
}

// BatchAction executes read, unread, star, unstar, archive, spam, or delete across up to 100 UIDs in one IMAP session.
func (m *MailOps) BatchAction(ctx context.Context, chatID, tenantID, mailboxID int64, folder string, uids []uint32, action string) error {
	b, err := m.Store.GetMailboxBindingForChat(ctx, chatID, tenantID, mailboxID)
	if err != nil {
		return err
	}
	if !PolicyAllows(b.ContentPolicy, "action") {
		return ErrPolicyDenied
	}
	cleanUIDs := make([]uint32, 0, len(uids))
	seen := make(map[uint32]struct{}, len(uids))
	for _, u := range uids {
		if u == 0 {
			continue
		}
		if _, dup := seen[u]; dup {
			continue
		}
		seen[u] = struct{}{}
		cleanUIDs = append(cleanUIDs, u)
	}
	if len(cleanUIDs) == 0 || len(cleanUIDs) > 100 {
		return ErrInvalidAction
	}
	if strings.TrimSpace(folder) == "" {
		folder = "INBOX"
	}
	client, _, err := m.dialBinding(ctx, b)
	if err != nil {
		return err
	}
	defer func() { _ = client.Close() }()

	switch strings.ToLower(strings.TrimSpace(action)) {
	case "read":
		return client.SetFlags(ctx, folder, cleanUIDs, []string{`\Seen`}, nil)
	case "unread":
		return client.SetFlags(ctx, folder, cleanUIDs, nil, []string{`\Seen`})
	case "star":
		return client.SetFlags(ctx, folder, cleanUIDs, []string{`\Flagged`}, nil)
	case "unstar":
		return client.SetFlags(ctx, folder, cleanUIDs, nil, []string{`\Flagged`})
	case "archive":
		dest := findSpecialFolder(ctx, client, `\Archive`, "Archive")
		if strings.EqualFold(folder, dest) {
			return nil
		}
		_, err = client.MoveMessages(ctx, folder, cleanUIDs, dest)
		return err
	case "spam":
		dest := findSpecialFolder(ctx, client, `\Junk`, "Junk")
		if strings.EqualFold(folder, dest) {
			return nil
		}
		_, err = client.MoveMessages(ctx, folder, cleanUIDs, dest)
		return err
	case "delete":
		trash := findSpecialFolder(ctx, client, `\Trash`, "Trash")
		if strings.EqualFold(folder, trash) {
			return client.DeleteMessages(ctx, folder, cleanUIDs, true)
		}
		_, err = client.MoveMessages(ctx, folder, cleanUIDs, trash)
		return err
	default:
		return ErrInvalidAction
	}
}

func findSpecialFolder(ctx context.Context, client webmail.Client, flagName, fallback string) string {
	folders, err := client.ListFolders(ctx)
	if err != nil {
		return fallback
	}
	for _, f := range folders {
		for _, fl := range f.Flags {
			if strings.EqualFold(strings.TrimSpace(fl), flagName) {
				return f.Name
			}
		}
	}
	for _, f := range folders {
		if strings.EqualFold(f.Name, fallback) || (fallback == "Junk" && strings.EqualFold(f.Name, "Spam")) {
			return f.Name
		}
	}
	return fallback
}

// SendMessage submits an email via SMTP and saves a copy in Sent.
func (m *MailOps) SendMessage(ctx context.Context, chatID, tenantID, mailboxID int64, to []string, subject, text, inReplyTo string) error {
	_, err := m.sendMessage(ctx, chatID, tenantID, mailboxID, to, nil, nil, subject, text, inReplyTo, "", nil, false)
	return err
}

// SendMessageWithID submits an email via SMTP, enforcing content_policy, and returns its Message-ID.
func (m *MailOps) SendMessageWithID(ctx context.Context, chatID, tenantID, mailboxID int64, to []string, subject, text, inReplyTo string) (string, error) {
	return m.sendMessage(ctx, chatID, tenantID, mailboxID, to, nil, nil, subject, text, inReplyTo, "", nil, false)
}

// SendMessageForMiniApp submits an email from the direct HTTPS Mini App (bypasses Telegram chat content_policy).
func (m *MailOps) SendMessageForMiniApp(ctx context.Context, chatID, tenantID, mailboxID int64, to, cc []string, subject, text, inReplyTo string) (string, error) {
	return m.SendMessageForMiniAppFull(ctx, chatID, tenantID, mailboxID, to, cc, subject, text, inReplyTo, "", nil)
}

// SendMessageForMiniAppFull submits an email with optional references and attachments from the Mini App.
func (m *MailOps) SendMessageForMiniAppFull(ctx context.Context, chatID, tenantID, mailboxID int64, to, cc []string, subject, text, inReplyTo, references string, attachments []webmail.OutgoingAttachment) (string, error) {
	return m.SendMessageForMiniAppWithBcc(ctx, chatID, tenantID, mailboxID, to, cc, nil, subject, text, inReplyTo, references, attachments)
}

// SendMessageForMiniAppWithBcc submits an email with optional Cc, Bcc, references, and attachments from the Mini App.
func (m *MailOps) SendMessageForMiniAppWithBcc(ctx context.Context, chatID, tenantID, mailboxID int64, to, cc, bcc []string, subject, text, inReplyTo, references string, attachments []webmail.OutgoingAttachment) (string, error) {
	return m.sendMessage(ctx, chatID, tenantID, mailboxID, to, cc, bcc, subject, text, inReplyTo, references, attachments, true)
}

func (m *MailOps) sendMessage(ctx context.Context, chatID, tenantID, mailboxID int64, to, cc, bcc []string, subject, text, inReplyTo, references string, attachments []webmail.OutgoingAttachment, bypassPolicy bool) (string, error) {
	b, err := m.Store.GetMailboxBindingForChat(ctx, chatID, tenantID, mailboxID)
	if err != nil {
		return "", err
	}
	if !bypassPolicy && !PolicyAllows(b.ContentPolicy, "send") {
		return "", ErrPolicyDenied
	}
	if m.MaySend != nil {
		allowed, mErr := m.MaySend(ctx, b.TenantID, b.MailboxID)
		if mErr != nil {
			return "", mErr
		}
		if !allowed {
			return "", ErrSendDenied
		}
	}
	if m.Submitter == nil {
		return "", errors.New("telegrambridge: SMTP submitter not configured")
	}
	secret, err := m.unsealSecret(b.SealedMailSecret)
	if err != nil {
		return "", err
	}

	refs := strings.TrimSpace(references)
	if refs == "" {
		refs = strings.TrimSpace(inReplyTo)
	}
	out := webmail.Outgoing{
		From:        b.MailboxAddress,
		To:          to,
		Cc:          cc,
		Bcc:         bcc,
		Subject:     subject,
		Text:        text,
		InReplyTo:   strings.TrimSpace(inReplyTo),
		References:  refs,
		Attachments: attachments,
		Date:        m.Store.now(),
	}
	sub, err := m.Submitter.Send(ctx, b.MailboxAddress, secret, out)
	if err != nil {
		return "", err
	}

	if m.Dialer != nil && len(sub.Raw) > 0 {
		if client, dErr := m.Dialer.Dial(ctx, b.MailboxAddress, secret); dErr == nil {
			defer func() { _ = client.Close() }()
			_, _ = client.SaveSentCopy(ctx, sub.Raw)
		}
	}
	return fmt.Sprintf("sent-%d", m.Store.now().Unix()), nil
}

// ExtractAttachmentMeta returns metadata-only descriptors (filename + size_bytes).
func ExtractAttachmentMeta(atts []webmail.AttachmentMeta) []AttachmentMeta {
	out := make([]AttachmentMeta, 0, len(atts))
	for _, a := range atts {
		if a.Inline {
			continue
		}
		out = append(out, AttachmentMeta{
			Filename:  a.Filename,
			SizeBytes: a.Size,
		})
	}
	return out
}

// BuildMessageReceivedPayload constructs the metadata-only message.received.v1
// outbox event payload (headers + attachment filename/size_bytes ONLY, no body).
func BuildMessageReceivedPayload(b MailboxBinding, folder string, msg *webmail.Message) map[string]any {
	fromAddr := ""
	fromName := ""
	if len(msg.From) > 0 {
		fromAddr = msg.From[0].Email
		fromName = msg.From[0].Name
	}
	payload := map[string]any{
		"tenant_id":        b.TenantID,
		"mailbox_id":       b.MailboxID,
		"mailbox_address":  b.MailboxAddress,
		"telegram_chat_id": b.TelegramChatID,
		"locale":           b.Locale,
		"folder":           folder,
		"uid":              msg.UID,
		"uid_validity":     msg.UIDValidity,
		"from":             fromAddr,
		"from_name":        fromName,
		"subject":          msg.Subject,
		"message_id":       msg.MessageID,
		"content_policy":   b.ContentPolicy,
		"auto_summary":     b.AutoSummaryOnMatch,
		"attachments":      ExtractAttachmentMeta(msg.Attachments),
	}
	if date := resolveMessageDate(msg); date != nil {
		payload["date"] = date.UTC().Format(time.RFC3339)
	}
	return payload
}

// ValidateSafeSummaryText is a helper for formatting/logging without leaking raw bodies.
func ValidateSafeSummaryText(s string) string {
	return fmt.Sprintf("len=%d", len(s))
}
