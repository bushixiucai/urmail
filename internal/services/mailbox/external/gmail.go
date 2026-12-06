package external

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/ssrf"
	"github.com/bushixiucai/urmail/internal/services/mailbox/provider"
	"github.com/bushixiucai/urmail/internal/webmail"
)

const defaultGmailBaseURL = "https://gmail.googleapis.com/gmail/v1"

// GmailConfig configures a GmailProvider.
type GmailConfig struct {
	LinkedAccountID int64
	Email           string
	BaseURL         string
	HTTPClient      *http.Client
	SSRFGuard       *ssrf.Guard
	AccessToken     string
	TokenSource     func(ctx context.Context) (string, error)
}

// GmailProvider implements provider.MailProvider against the Gmail REST API.
type GmailProvider struct {
	cfg        GmailConfig
	baseURL    string
	httpClient *http.Client
}

// NewGmailProvider constructs a GmailProvider.
func NewGmailProvider(cfg GmailConfig) *GmailProvider {
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		base = defaultGmailBaseURL
	}
	client := cfg.HTTPClient
	if client == nil {
		guard := cfg.SSRFGuard
		if guard == nil {
			guard = &ssrf.Guard{}
		}
		client = guard.NewHTTPClient(30 * time.Second)
	}
	return &GmailProvider{
		cfg:        cfg,
		baseURL:    base,
		httpClient: client,
	}
}

// ProviderKind returns provider.ProviderKindGmail.
func (p *GmailProvider) ProviderKind() string {
	return provider.ProviderKindGmail
}

func (p *GmailProvider) resolveAccountID(ids ...int64) int64 {
	for _, id := range ids {
		if id > 0 {
			return id
		}
	}
	return p.cfg.LinkedAccountID
}

func (p *GmailProvider) bearerToken(ctx context.Context) (string, error) {
	if p.cfg.TokenSource != nil {
		tok, err := p.cfg.TokenSource(ctx)
		if err != nil {
			return "", fmt.Errorf("gmail token source: %w", err)
		}
		if tok != "" {
			return tok, nil
		}
	}
	if p.cfg.AccessToken != "" {
		return p.cfg.AccessToken, nil
	}
	return "", fmt.Errorf("%w: missing gmail access token", provider.ErrUnauthorized)
}

func (p *GmailProvider) doJSON(ctx context.Context, method, path string, body any, dst any) (int, error) {
	token, err := p.bearerToken(ctx)
	if err != nil {
		return 0, err
	}
	var reqBody io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return 0, err
		}
		reqBody = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, p.baseURL+path, reqBody)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := p.httpClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 32*1024*1024))
	if err != nil {
		return resp.StatusCode, err
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return resp.StatusCode, fmt.Errorf("%w: gmail status %d: %s", provider.ErrUnauthorized, resp.StatusCode, string(respBytes))
	}
	if resp.StatusCode == http.StatusNotFound {
		return resp.StatusCode, fmt.Errorf("%w: gmail 404: %s", provider.ErrNotFound, string(respBytes))
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, fmt.Errorf("gmail api error %d: %s", resp.StatusCode, string(respBytes))
	}
	if dst != nil && len(respBytes) > 0 {
		if err := json.Unmarshal(respBytes, dst); err != nil {
			return resp.StatusCode, fmt.Errorf("decode gmail response: %w", err)
		}
	}
	return resp.StatusCode, nil
}

// ListFolders lists Gmail labels mapped to unified provider.Folder entries.
func (p *GmailProvider) ListFolders(ctx context.Context, _ provider.ListFoldersRequest) ([]provider.Folder, error) {
	var listResp struct {
		Labels []gmailLabel `json:"labels"`
	}
	if _, err := p.doJSON(ctx, http.MethodGet, "/users/me/labels", nil, &listResp); err != nil {
		return nil, err
	}
	folders := make([]provider.Folder, 0, len(listResp.Labels))
	for _, lbl := range listResp.Labels {
		folders = append(folders, provider.Folder{
			ID:          lbl.ID,
			Name:        lbl.Name,
			SpecialUse:  gmailLabelSpecialUse(lbl.ID),
			TotalCount:  lbl.MessagesTotal,
			UnreadCount: lbl.MessagesUnread,
		})
	}
	return folders, nil
}

// ListMessages lists message summaries filtered by folder label and query.
func (p *GmailProvider) ListMessages(ctx context.Context, req provider.ListMessagesRequest) (*provider.ListMessagesResult, error) {
	q := url.Values{}
	if labelID := mapFolderToGmailLabel(req.Folder); labelID != "" {
		q.Add("labelIds", labelID)
	}
	if strings.TrimSpace(req.Query) != "" {
		q.Set("q", strings.TrimSpace(req.Query))
	}
	limit := req.Limit
	if limit <= 0 {
		limit = defaultPageSize
	}
	if limit > maxPageSize {
		limit = maxPageSize
	}
	q.Set("maxResults", strconv.Itoa(limit))
	if strings.TrimSpace(req.Cursor) != "" {
		q.Set("pageToken", strings.TrimSpace(req.Cursor))
	}

	var listResp struct {
		Messages           []struct{ ID, ThreadID string } `json:"messages"`
		NextPageToken      string                          `json:"nextPageToken"`
		ResultSizeEstimate int                             `json:"resultSizeEstimate"`
	}
	if _, err := p.doJSON(ctx, http.MethodGet, "/users/me/messages?"+q.Encode(), nil, &listResp); err != nil {
		return nil, err
	}

	accountID := p.resolveAccountID(req.LinkedAccountID)
	out := make([]provider.MessageSummary, 0, len(listResp.Messages))
	for _, ref := range listResp.Messages {
		var gm gmailMessage
		if _, err := p.doJSON(ctx, http.MethodGet, "/users/me/messages/"+url.PathEscape(ref.ID)+"?format=metadata", nil, &gm); err != nil {
			return nil, err
		}
		out = append(out, gm.toSummary(accountID))
	}

	return &provider.ListMessagesResult{
		Messages:   out,
		Total:      listResp.ResultSizeEstimate,
		NextCursor: listResp.NextPageToken,
	}, nil
}

// GetMessage retrieves a full Gmail message including decoded body and attachments.
func (p *GmailProvider) GetMessage(ctx context.Context, req provider.GetMessageRequest) (*provider.MessageDetail, error) {
	if strings.TrimSpace(req.ID.ProviderNativeID) == "" {
		return nil, fmt.Errorf("%w: provider_native_id required", provider.ErrInvalidInput)
	}
	var gm gmailMessage
	if _, err := p.doJSON(ctx, http.MethodGet, "/users/me/messages/"+url.PathEscape(req.ID.ProviderNativeID)+"?format=full", nil, &gm); err != nil {
		return nil, err
	}
	accountID := p.resolveAccountID(req.LinkedAccountID, req.ID.LinkedAccountID)
	return gm.toDetail(accountID), nil
}

// GetAttachment downloads a Gmail message attachment by AttachmentID.
func (p *GmailProvider) GetAttachment(ctx context.Context, req provider.GetAttachmentRequest) (*provider.AttachmentContent, error) {
	if strings.TrimSpace(req.ID.ProviderNativeID) == "" || strings.TrimSpace(req.PartID) == "" {
		return nil, fmt.Errorf("%w: provider_native_id and part_id required", provider.ErrInvalidInput)
	}
	var attResp struct {
		Size int64  `json:"size"`
		Data string `json:"data"`
	}
	path := fmt.Sprintf("/users/me/messages/%s/attachments/%s",
		url.PathEscape(req.ID.ProviderNativeID),
		url.PathEscape(req.PartID),
	)
	if _, err := p.doJSON(ctx, http.MethodGet, path, nil, &attResp); err != nil {
		return nil, err
	}
	decoded, err := decodeBase64URL(attResp.Data)
	if err != nil {
		return nil, fmt.Errorf("decode gmail attachment: %w", err)
	}
	return &provider.AttachmentContent{
		AttachmentMeta: provider.AttachmentMeta{
			PartID:    req.PartID,
			SizeBytes: int64(len(decoded)),
		},
		Data: decoded,
	}, nil
}

// SetFlags maps IMAP-style flags (\Seen, \Flagged) to Gmail label mutations.
func (p *GmailProvider) SetFlags(ctx context.Context, req provider.SetFlagsRequest) error {
	if len(req.IDs) == 0 {
		return nil
	}
	var addLabels, removeLabels []string
	for _, f := range req.AddFlags {
		switch strings.ToLower(f) {
		case `\seen`:
			removeLabels = append(removeLabels, "UNREAD")
		case `\flagged`:
			addLabels = append(addLabels, "STARRED")
		}
	}
	for _, f := range req.RemoveFlags {
		switch strings.ToLower(f) {
		case `\seen`:
			addLabels = append(addLabels, "UNREAD")
		case `\flagged`:
			removeLabels = append(removeLabels, "STARRED")
		}
	}
	if len(addLabels) == 0 && len(removeLabels) == 0 {
		return nil
	}
	ids := extractNativeIDs(req.IDs)
	payload := map[string]any{
		"ids":            ids,
		"addLabelIds":    addLabels,
		"removeLabelIds": removeLabels,
	}
	_, err := p.doJSON(ctx, http.MethodPost, "/users/me/messages/batchModify", payload, nil)
	return err
}

// MoveMessages adds the destination label and removes the source label.
func (p *GmailProvider) MoveMessages(ctx context.Context, req provider.MoveMessagesRequest) (*provider.MoveMessagesResult, error) {
	if strings.TrimSpace(req.DestFolder) == "" {
		return nil, fmt.Errorf("%w: dest_folder required", provider.ErrInvalidInput)
	}
	if len(req.IDs) == 0 {
		return &provider.MoveMessagesResult{}, nil
	}
	destLabel := mapFolderToGmailLabel(req.DestFolder)
	srcLabel := mapFolderToGmailLabel(req.SourceFolder)

	payload := map[string]any{
		"ids":         extractNativeIDs(req.IDs),
		"addLabelIds": []string{destLabel},
	}
	if srcLabel != "" && srcLabel != destLabel {
		payload["removeLabelIds"] = []string{srcLabel}
	}
	if _, err := p.doJSON(ctx, http.MethodPost, "/users/me/messages/batchModify", payload, nil); err != nil {
		return nil, err
	}
	return &provider.MoveMessagesResult{MovedIDs: req.IDs}, nil
}

// DeleteMessages moves messages to TRASH or permanently deletes them when Expunge is true.
func (p *GmailProvider) DeleteMessages(ctx context.Context, req provider.DeleteMessagesRequest) error {
	if len(req.IDs) == 0 {
		return nil
	}
	if req.Expunge {
		payload := map[string]any{"ids": extractNativeIDs(req.IDs)}
		_, err := p.doJSON(ctx, http.MethodPost, "/users/me/messages/batchDelete", payload, nil)
		return err
	}
	for _, id := range req.IDs {
		if _, err := p.doJSON(ctx, http.MethodPost, "/users/me/messages/"+url.PathEscape(id.ProviderNativeID)+"/trash", nil, nil); err != nil {
			return err
		}
	}
	return nil
}

// SendMessage submits an RFC 5322 message via Gmail messages.send.
func (p *GmailProvider) SendMessage(ctx context.Context, req provider.SendMessageRequest) (*provider.SendMessageResult, error) {
	if len(req.To) == 0 && len(req.Cc) == 0 && len(req.Bcc) == 0 {
		return nil, fmt.Errorf("%w: at least one recipient required", provider.ErrInvalidInput)
	}
	from := strings.TrimSpace(req.From)
	if from == "" {
		from = strings.TrimSpace(p.cfg.Email)
	}
	outgoing := webmail.FreezeOutgoing(toWebmailOutgoing(from, req))
	rawMIME := webmail.BuildMIME(from, outgoing)

	// Gmail messages.send expects base64url encoded RFC 2822 message (with Bcc if needed).
	encoded := base64.RawURLEncoding.EncodeToString([]byte(rawMIME))
	var sendResp struct {
		ID       string `json:"id"`
		ThreadID string `json:"threadId"`
	}
	if _, err := p.doJSON(ctx, http.MethodPost, "/users/me/messages/send", map[string]string{"raw": encoded}, &sendResp); err != nil {
		return nil, err
	}
	return &provider.SendMessageResult{
		MessageID: outgoing.MessageID,
		Raw:       []byte(rawMIME),
		SentUID:   sendResp.ID,
	}, nil
}

// SyncState returns the current Gmail profile historyId and message counts.
func (p *GmailProvider) SyncState(ctx context.Context, req provider.SyncStateRequest) (*provider.SyncState, error) {
	var profile struct {
		HistoryID     string `json:"historyId"`
		MessagesTotal int    `json:"messagesTotal"`
	}
	if _, err := p.doJSON(ctx, http.MethodGet, "/users/me/profile", nil, &profile); err != nil {
		return nil, err
	}
	folder := normalizeIMAPFolder(req.Folder)
	labelID := mapFolderToGmailLabel(folder)
	var lbl gmailLabel
	_, _ = p.doJSON(ctx, http.MethodGet, "/users/me/labels/"+url.PathEscape(labelID), nil, &lbl)

	total := profile.MessagesTotal
	if lbl.MessagesTotal > 0 {
		total = lbl.MessagesTotal
	}
	return &provider.SyncState{
		LinkedAccountID: p.resolveAccountID(req.LinkedAccountID),
		Folder:          folder,
		Cursor:          profile.HistoryID,
		TotalMessages:   total,
		UnreadMessages:  lbl.MessagesUnread,
		UpdatedAt:       time.Now().UTC(),
	}, nil
}

// SyncDelta fetches incremental changes since req.Cursor (historyId). When
// req.Cursor is empty or expired (404), it falls back to a fresh listing and
// anchors on the current profile historyId.
func (p *GmailProvider) SyncDelta(ctx context.Context, req provider.SyncDeltaRequest) (*provider.SyncDeltaResult, error) {
	accountID := p.resolveAccountID(req.LinkedAccountID)
	folder := normalizeIMAPFolder(req.Folder)

	if strings.TrimSpace(req.Cursor) == "" {
		return p.initialSyncDelta(ctx, accountID, folder, req.Limit)
	}

	q := url.Values{}
	q.Set("startHistoryId", strings.TrimSpace(req.Cursor))
	if req.Limit > 0 {
		q.Set("maxResults", strconv.Itoa(min(req.Limit, maxPageSize)))
	}
	if labelID := mapFolderToGmailLabel(folder); labelID != "" && !strings.EqualFold(folder, "ALL") {
		q.Set("labelId", labelID)
	}

	var histResp struct {
		History       []gmailHistoryRecord `json:"history"`
		NextPageToken string               `json:"nextPageToken"`
		HistoryID     string               `json:"historyId"`
	}
	status, err := p.doJSON(ctx, http.MethodGet, "/users/me/history?"+q.Encode(), nil, &histResp)
	if status == http.StatusNotFound {
		return p.initialSyncDelta(ctx, accountID, folder, req.Limit)
	}
	if err != nil {
		return nil, err
	}

	var changes []provider.DeltaChange
	for _, rec := range histResp.History {
		for _, added := range rec.MessagesAdded {
			summary := added.Message.toSummary(accountID)
			changes = append(changes, provider.DeltaChange{
				Kind:    provider.DeltaChangeUpsert,
				ID:      summary.ID,
				Message: &summary,
				Flags:   summary.Flags,
			})
		}
		for _, del := range rec.MessagesDeleted {
			changes = append(changes, provider.DeltaChange{
				Kind: provider.DeltaChangeDelete,
				ID: provider.CanonicalMessageID{
					LinkedAccountID:  accountID,
					ProviderNativeID: del.Message.ID,
				},
			})
		}
		for _, lblAdd := range rec.LabelsAdded {
			changes = append(changes, provider.DeltaChange{
				Kind: provider.DeltaChangeFlags,
				ID: provider.CanonicalMessageID{
					LinkedAccountID:  accountID,
					ProviderNativeID: lblAdd.Message.ID,
				},
				Flags: gmailLabelsToFlags(lblAdd.Message.LabelIDs),
			})
		}
		for _, lblRem := range rec.LabelsRemoved {
			changes = append(changes, provider.DeltaChange{
				Kind: provider.DeltaChangeFlags,
				ID: provider.CanonicalMessageID{
					LinkedAccountID:  accountID,
					ProviderNativeID: lblRem.Message.ID,
				},
				Flags: gmailLabelsToFlags(lblRem.Message.LabelIDs),
			})
		}
	}

	nextCursor := histResp.HistoryID
	if nextCursor == "" {
		nextCursor = req.Cursor
	}
	return &provider.SyncDeltaResult{
		State: provider.SyncState{
			LinkedAccountID: accountID,
			Folder:          folder,
			Cursor:          nextCursor,
			UpdatedAt:       time.Now().UTC(),
		},
		Changes: changes,
		HasMore: histResp.NextPageToken != "",
	}, nil
}

func (p *GmailProvider) initialSyncDelta(ctx context.Context, accountID int64, folder string, limit int) (*provider.SyncDeltaResult, error) {
	state, err := p.SyncState(ctx, provider.SyncStateRequest{
		LinkedAccountID: accountID,
		Folder:          folder,
	})
	if err != nil {
		return nil, err
	}
	listed, err := p.ListMessages(ctx, provider.ListMessagesRequest{
		LinkedAccountID: accountID,
		Folder:          folder,
		Limit:           limit,
	})
	if err != nil {
		return nil, err
	}
	changes := make([]provider.DeltaChange, 0, len(listed.Messages))
	for i := range listed.Messages {
		msg := listed.Messages[i]
		changes = append(changes, provider.DeltaChange{
			Kind:    provider.DeltaChangeUpsert,
			ID:      msg.ID,
			Message: &msg,
			Flags:   msg.Flags,
		})
	}
	return &provider.SyncDeltaResult{
		State:   *state,
		Changes: changes,
		HasMore: listed.NextCursor != "",
	}, nil
}

// --- Gmail API Wire Types ---

type gmailLabel struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Type           string `json:"type"`
	MessagesTotal  int    `json:"messagesTotal"`
	MessagesUnread int    `json:"messagesUnread"`
}

type gmailHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type gmailPartBody struct {
	AttachmentID string `json:"attachmentId"`
	Size         int64  `json:"size"`
	Data         string `json:"data"`
}

type gmailMessagePart struct {
	PartID   string             `json:"partId"`
	MimeType string             `json:"mimeType"`
	Filename string             `json:"filename"`
	Headers  []gmailHeader      `json:"headers"`
	Body     gmailPartBody      `json:"body"`
	Parts    []gmailMessagePart `json:"parts"`
}

type gmailMessage struct {
	ID           string           `json:"id"`
	ThreadID     string           `json:"threadId"`
	LabelIDs     []string         `json:"labelIds"`
	Snippet      string           `json:"snippet"`
	HistoryID    string           `json:"historyId"`
	InternalDate string           `json:"internalDate"`
	SizeEstimate int64            `json:"sizeEstimate"`
	Payload      gmailMessagePart `json:"payload"`
}

type gmailHistoryMsgRef struct {
	Message gmailMessage `json:"message"`
}

type gmailHistoryRecord struct {
	ID              string               `json:"id"`
	MessagesAdded   []gmailHistoryMsgRef `json:"messagesAdded"`
	MessagesDeleted []gmailHistoryMsgRef `json:"messagesDeleted"`
	LabelsAdded     []gmailHistoryMsgRef `json:"labelsAdded"`
	LabelsRemoved   []gmailHistoryMsgRef `json:"labelsRemoved"`
}

func (m gmailMessage) toSummary(accountID int64) provider.MessageSummary {
	flags := gmailLabelsToFlags(m.LabelIDs)
	var internal *time.Time
	if ms, err := strconv.ParseInt(m.InternalDate, 10, 64); err == nil && ms > 0 {
		t := time.UnixMilli(ms).UTC()
		internal = &t
	}
	hdr := m.headerMap()
	var datePtr *time.Time
	if rawDate := hdr["date"]; rawDate != "" {
		if parsed, err := parseFlexibleDate(rawDate); err == nil {
			datePtr = &parsed
		}
	}
	return provider.MessageSummary{
		ID: provider.CanonicalMessageID{
			LinkedAccountID:  accountID,
			ProviderNativeID: m.ID,
		},
		ThreadID:     m.ThreadID,
		FolderLabels: append([]string(nil), m.LabelIDs...),
		Subject:      decodeMIMEHeader(hdr["subject"]),
		From:         parseAddressListHeader(hdr["from"]),
		To:           parseAddressListHeader(hdr["to"]),
		Snippet:      m.Snippet,
		Flags:        flags,
		Read:         !hasFlagFold(m.LabelIDs, "UNREAD"),
		Starred:      hasFlagFold(m.LabelIDs, "STARRED"),
		SizeBytes:    m.SizeEstimate,
		Date:         datePtr,
		InternalDate: internal,
		MessageID:    hdr["message-id"],
		InReplyTo:    hdr["in-reply-to"],
	}
}

func (m gmailMessage) toDetail(accountID int64) *provider.MessageDetail {
	summary := m.toSummary(accountID)
	hdr := m.headerMap()
	detail := &provider.MessageDetail{
		MessageSummary: summary,
		Cc:             parseAddressListHeader(hdr["cc"]),
		Bcc:            parseAddressListHeader(hdr["bcc"]),
		ReplyTo:        parseAddressListHeader(hdr["reply-to"]),
	}
	walkGmailParts(&m.Payload, &detail.TextBody, &detail.HTMLBody, &detail.Attachments)
	detail.HasAttachments = len(detail.Attachments) > 0
	return detail
}

func (m gmailMessage) headerMap() map[string]string {
	out := make(map[string]string, len(m.Payload.Headers))
	for _, h := range m.Payload.Headers {
		out[strings.ToLower(h.Name)] = h.Value
	}
	return out
}

func walkGmailParts(part *gmailMessagePart, textOut, htmlOut *string, attachments *[]provider.AttachmentMeta) {
	if part == nil {
		return
	}
	mt := strings.ToLower(strings.TrimSpace(part.MimeType))
	switch {
	case part.Filename != "" || part.Body.AttachmentID != "":
		partID := part.Body.AttachmentID
		if partID == "" {
			partID = part.PartID
		}
		var cid string
		inline := false
		for _, h := range part.Headers {
			if strings.EqualFold(h.Name, "Content-ID") {
				cid = strings.Trim(h.Value, "<> ")
			}
			if strings.EqualFold(h.Name, "Content-Disposition") && strings.Contains(strings.ToLower(h.Value), "inline") {
				inline = true
			}
		}
		*attachments = append(*attachments, provider.AttachmentMeta{
			PartID:      partID,
			Filename:    part.Filename,
			ContentType: mt,
			SizeBytes:   part.Body.Size,
			ContentID:   cid,
			Inline:      inline || cid != "",
		})
	case mt == "text/plain" && *textOut == "" && part.Body.Data != "":
		if b, err := decodeBase64URL(part.Body.Data); err == nil {
			*textOut = string(b)
		}
	case mt == "text/html" && *htmlOut == "" && part.Body.Data != "":
		if b, err := decodeBase64URL(part.Body.Data); err == nil {
			*htmlOut = string(b)
		}
	}
	for i := range part.Parts {
		walkGmailParts(&part.Parts[i], textOut, htmlOut, attachments)
	}
}

func mapFolderToGmailLabel(folder string) string {
	trimmed := strings.TrimSpace(folder)
	if trimmed == "" {
		return "INBOX"
	}
	switch strings.ToLower(trimmed) {
	case "inbox", `\inbox`:
		return "INBOX"
	case "sent", "sent items", "sent messages", `\sent`:
		return "SENT"
	case "drafts", "draft", `\drafts`:
		return "DRAFT"
	case "trash", "deleted items", "bin", `\trash`:
		return "TRASH"
	case "spam", "junk", "junk email", `\junk`:
		return "SPAM"
	case "starred", `\flagged`:
		return "STARRED"
	default:
		return trimmed
	}
}

func gmailLabelSpecialUse(labelID string) string {
	switch strings.ToUpper(labelID) {
	case "INBOX":
		return `\Inbox`
	case "SENT":
		return `\Sent`
	case "DRAFT":
		return `\Drafts`
	case "TRASH":
		return `\Trash`
	case "SPAM":
		return `\Junk`
	case "ARCHIVE":
		return `\Archive`
	default:
		return ""
	}
}

func gmailLabelsToFlags(labels []string) []string {
	var flags []string
	if !hasFlagFold(labels, "UNREAD") {
		flags = append(flags, `\Seen`)
	}
	if hasFlagFold(labels, "STARRED") {
		flags = append(flags, `\Flagged`)
	}
	if hasFlagFold(labels, "DRAFT") {
		flags = append(flags, `\Draft`)
	}
	return flags
}

func extractNativeIDs(ids []provider.CanonicalMessageID) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if id.ProviderNativeID != "" {
			out = append(out, id.ProviderNativeID)
		}
	}
	return out
}

func decodeBase64URL(s string) ([]byte, error) {
	if b, err := base64.RawURLEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.URLEncoding.DecodeString(s)
}

func parseFlexibleDate(raw string) (time.Time, error) {
	layouts := []string{
		time.RFC1123Z,
		time.RFC1123,
		time.RFC822Z,
		time.RFC822,
		time.RFC3339,
	}
	for _, l := range layouts {
		if t, err := time.Parse(l, strings.TrimSpace(raw)); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("unrecognized date: %s", raw)
}
