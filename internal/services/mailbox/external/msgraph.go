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
)

const defaultMSGraphBaseURL = "https://graph.microsoft.com/v1.0"

// MSGraphConfig configures an MSGraphProvider.
type MSGraphConfig struct {
	LinkedAccountID int64
	Email           string
	BaseURL         string
	HTTPClient      *http.Client
	SSRFGuard       *ssrf.Guard
	AccessToken     string
	TokenSource     func(ctx context.Context) (string, error)
}

// MSGraphProvider implements provider.MailProvider against the Microsoft Graph API.
type MSGraphProvider struct {
	cfg        MSGraphConfig
	baseURL    string
	httpClient *http.Client
}

// NewMSGraphProvider constructs an MSGraphProvider.
func NewMSGraphProvider(cfg MSGraphConfig) *MSGraphProvider {
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		base = defaultMSGraphBaseURL
	}
	client := cfg.HTTPClient
	if client == nil {
		guard := cfg.SSRFGuard
		if guard == nil {
			guard = &ssrf.Guard{}
		}
		client = guard.NewHTTPClient(30 * time.Second)
	}
	return &MSGraphProvider{
		cfg:        cfg,
		baseURL:    base,
		httpClient: client,
	}
}

// ProviderKind returns provider.ProviderKindMSGraph.
func (p *MSGraphProvider) ProviderKind() string {
	return provider.ProviderKindMSGraph
}

func (p *MSGraphProvider) resolveAccountID(ids ...int64) int64 {
	for _, id := range ids {
		if id > 0 {
			return id
		}
	}
	return p.cfg.LinkedAccountID
}

func (p *MSGraphProvider) bearerToken(ctx context.Context) (string, error) {
	if p.cfg.TokenSource != nil {
		tok, err := p.cfg.TokenSource(ctx)
		if err != nil {
			return "", fmt.Errorf("msgraph token source: %w", err)
		}
		if tok != "" {
			return tok, nil
		}
	}
	if p.cfg.AccessToken != "" {
		return p.cfg.AccessToken, nil
	}
	return "", fmt.Errorf("%w: missing msgraph access token", provider.ErrUnauthorized)
}

func (p *MSGraphProvider) doJSON(ctx context.Context, method, pathOrURL string, body any, dst any) (int, error) {
	token, err := p.bearerToken(ctx)
	if err != nil {
		return 0, err
	}
	targetURL := pathOrURL
	if !strings.HasPrefix(pathOrURL, "http://") && !strings.HasPrefix(pathOrURL, "https://") {
		targetURL = p.baseURL + pathOrURL
	} else if !strings.HasPrefix(pathOrURL, p.baseURL) {
		return 0, fmt.Errorf("%w: msgraph cursor URL origin mismatch", provider.ErrInvalidInput)
	}

	var reqBody io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return 0, err
		}
		reqBody = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, targetURL, reqBody)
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
		return resp.StatusCode, fmt.Errorf("%w: msgraph status %d: %s", provider.ErrUnauthorized, resp.StatusCode, string(respBytes))
	}
	if resp.StatusCode == http.StatusNotFound {
		return resp.StatusCode, fmt.Errorf("%w: msgraph 404: %s", provider.ErrNotFound, string(respBytes))
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, fmt.Errorf("msgraph api error %d: %s", resp.StatusCode, string(respBytes))
	}
	if dst != nil && len(respBytes) > 0 {
		if err := json.Unmarshal(respBytes, dst); err != nil {
			return resp.StatusCode, fmt.Errorf("decode msgraph response: %w", err)
		}
	}
	return resp.StatusCode, nil
}

// ListFolders lists Microsoft Graph mail folders.
func (p *MSGraphProvider) ListFolders(ctx context.Context, _ provider.ListFoldersRequest) ([]provider.Folder, error) {
	var resp struct {
		Value []msGraphFolder `json:"value"`
	}
	if _, err := p.doJSON(ctx, http.MethodGet, "/me/mailFolders?$top=100", nil, &resp); err != nil {
		return nil, err
	}
	folders := make([]provider.Folder, 0, len(resp.Value))
	for _, f := range resp.Value {
		folders = append(folders, provider.Folder{
			ID:          f.ID,
			Name:        f.DisplayName,
			SpecialUse:  detectSpecialUseFromFlags(f.DisplayName, nil),
			UnreadCount: f.UnreadItemCount,
			TotalCount:  f.TotalItemCount,
		})
	}
	return folders, nil
}

// ListMessages lists message summaries in a folder (or all folders when empty).
func (p *MSGraphProvider) ListMessages(ctx context.Context, req provider.ListMessagesRequest) (*provider.ListMessagesResult, error) {
	if strings.HasPrefix(req.Cursor, p.baseURL) {
		return p.fetchMessagesPage(ctx, req.Cursor, p.resolveAccountID(req.LinkedAccountID), req.Folder)
	}

	limit := req.Limit
	if limit <= 0 {
		limit = defaultPageSize
	}
	if limit > maxPageSize {
		limit = maxPageSize
	}
	q := url.Values{}
	q.Set("$top", strconv.Itoa(limit))
	if req.Offset > 0 {
		q.Set("$skip", strconv.Itoa(req.Offset))
	}
	if strings.TrimSpace(req.Query) != "" {
		q.Set("$search", `"`+strings.ReplaceAll(strings.TrimSpace(req.Query), `"`, "")+`"`)
	} else {
		q.Set("$orderby", "receivedDateTime desc")
	}

	path := "/me/messages?" + q.Encode()
	if folder := mapFolderToMSGraphWellKnown(req.Folder); folder != "" {
		path = fmt.Sprintf("/me/mailFolders/%s/messages?%s", url.PathEscape(folder), q.Encode())
	}
	return p.fetchMessagesPage(ctx, path, p.resolveAccountID(req.LinkedAccountID), req.Folder)
}

func (p *MSGraphProvider) fetchMessagesPage(ctx context.Context, pathOrURL string, accountID int64, folder string) (*provider.ListMessagesResult, error) {
	var resp struct {
		Value    []msGraphMessage `json:"value"`
		NextLink string           `json:"@odata.nextLink"`
		Count    int              `json:"@odata.count"`
	}
	if _, err := p.doJSON(ctx, http.MethodGet, pathOrURL, nil, &resp); err != nil {
		return nil, err
	}
	out := make([]provider.MessageSummary, 0, len(resp.Value))
	for _, m := range resp.Value {
		out = append(out, m.toSummary(accountID, folder))
	}
	total := resp.Count
	if total == 0 {
		total = len(out)
	}
	return &provider.ListMessagesResult{
		Messages:   out,
		Total:      total,
		NextCursor: resp.NextLink,
	}, nil
}

// GetMessage retrieves a full Microsoft Graph message with expanded attachments.
func (p *MSGraphProvider) GetMessage(ctx context.Context, req provider.GetMessageRequest) (*provider.MessageDetail, error) {
	if strings.TrimSpace(req.ID.ProviderNativeID) == "" {
		return nil, fmt.Errorf("%w: provider_native_id required", provider.ErrInvalidInput)
	}
	path := fmt.Sprintf("/me/messages/%s?$expand=attachments($select=id,name,contentType,size,isInline,contentId)",
		url.PathEscape(req.ID.ProviderNativeID),
	)
	var gm msGraphMessage
	if _, err := p.doJSON(ctx, http.MethodGet, path, nil, &gm); err != nil {
		return nil, err
	}
	accountID := p.resolveAccountID(req.LinkedAccountID, req.ID.LinkedAccountID)
	return gm.toDetail(accountID, req.Folder), nil
}

// GetAttachment downloads a Microsoft Graph fileAttachment payload.
func (p *MSGraphProvider) GetAttachment(ctx context.Context, req provider.GetAttachmentRequest) (*provider.AttachmentContent, error) {
	if strings.TrimSpace(req.ID.ProviderNativeID) == "" || strings.TrimSpace(req.PartID) == "" {
		return nil, fmt.Errorf("%w: provider_native_id and part_id required", provider.ErrInvalidInput)
	}
	path := fmt.Sprintf("/me/messages/%s/attachments/%s",
		url.PathEscape(req.ID.ProviderNativeID),
		url.PathEscape(req.PartID),
	)
	var att msGraphAttachment
	if _, err := p.doJSON(ctx, http.MethodGet, path, nil, &att); err != nil {
		return nil, err
	}
	decoded, err := base64.StdEncoding.DecodeString(att.ContentBytes)
	if err != nil {
		return nil, fmt.Errorf("decode msgraph attachment: %w", err)
	}
	return &provider.AttachmentContent{
		AttachmentMeta: provider.AttachmentMeta{
			PartID:      att.ID,
			Filename:    att.Name,
			ContentType: att.ContentType,
			SizeBytes:   int64(len(decoded)),
			ContentID:   att.ContentID,
			Inline:      att.IsInline,
		},
		Data: decoded,
	}, nil
}

// SetFlags updates isRead and flagStatus on Microsoft Graph messages.
func (p *MSGraphProvider) SetFlags(ctx context.Context, req provider.SetFlagsRequest) error {
	if len(req.IDs) == 0 {
		return nil
	}
	patch := make(map[string]any)
	for _, f := range req.AddFlags {
		switch strings.ToLower(f) {
		case `\seen`:
			patch["isRead"] = true
		case `\flagged`:
			patch["flag"] = map[string]string{"flagStatus": "flagged"}
		}
	}
	for _, f := range req.RemoveFlags {
		switch strings.ToLower(f) {
		case `\seen`:
			patch["isRead"] = false
		case `\flagged`:
			patch["flag"] = map[string]string{"flagStatus": "notFlagged"}
		}
	}
	if len(patch) == 0 {
		return nil
	}
	for _, id := range req.IDs {
		if _, err := p.doJSON(ctx, http.MethodPatch, "/me/messages/"+url.PathEscape(id.ProviderNativeID), patch, nil); err != nil {
			return err
		}
	}
	return nil
}

// MoveMessages moves messages to DestFolder via POST /me/messages/{id}/move.
func (p *MSGraphProvider) MoveMessages(ctx context.Context, req provider.MoveMessagesRequest) (*provider.MoveMessagesResult, error) {
	if strings.TrimSpace(req.DestFolder) == "" {
		return nil, fmt.Errorf("%w: dest_folder required", provider.ErrInvalidInput)
	}
	dest := mapFolderToMSGraphWellKnown(req.DestFolder)
	accountID := p.resolveAccountID(req.LinkedAccountID)
	moved := make([]provider.CanonicalMessageID, 0, len(req.IDs))
	for _, id := range req.IDs {
		var resp msGraphMessage
		if _, err := p.doJSON(ctx, http.MethodPost, "/me/messages/"+url.PathEscape(id.ProviderNativeID)+"/move", map[string]string{
			"destinationId": dest,
		}, &resp); err != nil {
			return nil, err
		}
		newID := resp.ID
		if newID == "" {
			newID = id.ProviderNativeID
		}
		moved = append(moved, provider.CanonicalMessageID{
			LinkedAccountID:  accountID,
			ProviderNativeID: newID,
		})
	}
	return &provider.MoveMessagesResult{MovedIDs: moved}, nil
}

// DeleteMessages moves messages to deleteditems or permanently deletes them when Expunge is true.
func (p *MSGraphProvider) DeleteMessages(ctx context.Context, req provider.DeleteMessagesRequest) error {
	for _, id := range req.IDs {
		if req.Expunge {
			if _, err := p.doJSON(ctx, http.MethodDelete, "/me/messages/"+url.PathEscape(id.ProviderNativeID), nil, nil); err != nil {
				return err
			}
			continue
		}
		if _, err := p.doJSON(ctx, http.MethodPost, "/me/messages/"+url.PathEscape(id.ProviderNativeID)+"/move", map[string]string{
			"destinationId": "deleteditems",
		}, nil); err != nil {
			return err
		}
	}
	return nil
}

// SendMessage submits outgoing mail via POST /me/sendMail.
func (p *MSGraphProvider) SendMessage(ctx context.Context, req provider.SendMessageRequest) (*provider.SendMessageResult, error) {
	if len(req.To) == 0 && len(req.Cc) == 0 && len(req.Bcc) == 0 {
		return nil, fmt.Errorf("%w: at least one recipient required", provider.ErrInvalidInput)
	}
	contentType := "Text"
	content := req.TextBody
	if req.HTMLBody != "" {
		contentType = "HTML"
		content = req.HTMLBody
	}
	msg := map[string]any{
		"subject": req.Subject,
		"body": map[string]string{
			"contentType": contentType,
			"content":     content,
		},
		"toRecipients": toMSGraphRecipients(req.To),
	}
	if len(req.Cc) > 0 {
		msg["ccRecipients"] = toMSGraphRecipients(req.Cc)
	}
	if len(req.Bcc) > 0 {
		msg["bccRecipients"] = toMSGraphRecipients(req.Bcc)
	}
	if strings.TrimSpace(req.ReplyTo) != "" {
		msg["replyTo"] = toMSGraphRecipients([]string{req.ReplyTo})
	}
	if len(req.Attachments) > 0 {
		atts := make([]map[string]any, 0, len(req.Attachments))
		for _, a := range req.Attachments {
			atts = append(atts, map[string]any{
				"@odata.type":  "#microsoft.graph.fileAttachment",
				"name":         a.Filename,
				"contentType":  a.ContentType,
				"contentBytes": base64.StdEncoding.EncodeToString(a.Content),
				"isInline":     a.Inline,
				"contentId":    a.ContentID,
			})
		}
		msg["attachments"] = atts
	}
	payload := map[string]any{
		"message":         msg,
		"saveToSentItems": req.SaveToSent,
	}
	if _, err := p.doJSON(ctx, http.MethodPost, "/me/sendMail", payload, nil); err != nil {
		return nil, err
	}
	return &provider.SendMessageResult{}, nil
}

// SyncState queries folder counts and returns an initial delta state.
func (p *MSGraphProvider) SyncState(ctx context.Context, req provider.SyncStateRequest) (*provider.SyncState, error) {
	folder := normalizeIMAPFolder(req.Folder)
	graphFolder := mapFolderToMSGraphWellKnown(folder)
	var f msGraphFolder
	if _, err := p.doJSON(ctx, http.MethodGet, "/me/mailFolders/"+url.PathEscape(graphFolder), nil, &f); err != nil {
		return nil, err
	}
	return &provider.SyncState{
		LinkedAccountID: p.resolveAccountID(req.LinkedAccountID),
		Folder:          folder,
		TotalMessages:   f.TotalItemCount,
		UnreadMessages:  f.UnreadItemCount,
		UpdatedAt:       time.Now().UTC(),
	}, nil
}

// SyncDelta performs incremental synchronization using Microsoft Graph deltaLink / nextLink.
func (p *MSGraphProvider) SyncDelta(ctx context.Context, req provider.SyncDeltaRequest) (*provider.SyncDeltaResult, error) {
	accountID := p.resolveAccountID(req.LinkedAccountID)
	folder := normalizeIMAPFolder(req.Folder)

	target := strings.TrimSpace(req.Cursor)
	if target == "" {
		graphFolder := mapFolderToMSGraphWellKnown(folder)
		q := url.Values{}
		if req.Limit > 0 {
			q.Set("$top", strconv.Itoa(min(req.Limit, maxPageSize)))
		}
		target = fmt.Sprintf("/me/mailFolders/%s/messages/delta", url.PathEscape(graphFolder))
		if len(q) > 0 {
			target += "?" + q.Encode()
		}
	}

	var resp struct {
		Value     []msGraphMessage `json:"value"`
		NextLink  string           `json:"@odata.nextLink"`
		DeltaLink string           `json:"@odata.deltaLink"`
	}
	if _, err := p.doJSON(ctx, http.MethodGet, target, nil, &resp); err != nil {
		return nil, err
	}

	changes := make([]provider.DeltaChange, 0, len(resp.Value))
	for _, m := range resp.Value {
		if m.Removed != nil {
			changes = append(changes, provider.DeltaChange{
				Kind: provider.DeltaChangeDelete,
				ID: provider.CanonicalMessageID{
					LinkedAccountID:  accountID,
					ProviderNativeID: m.ID,
				},
			})
			continue
		}
		summary := m.toSummary(accountID, folder)
		changes = append(changes, provider.DeltaChange{
			Kind:    provider.DeltaChangeUpsert,
			ID:      summary.ID,
			Message: &summary,
			Flags:   summary.Flags,
		})
	}

	nextCursor := resp.DeltaLink
	hasMore := false
	if resp.NextLink != "" {
		nextCursor = resp.NextLink
		hasMore = true
	}

	return &provider.SyncDeltaResult{
		State: provider.SyncState{
			LinkedAccountID: accountID,
			Folder:          folder,
			Cursor:          nextCursor,
			UpdatedAt:       time.Now().UTC(),
		},
		Changes: changes,
		HasMore: hasMore,
	}, nil
}

// --- Microsoft Graph Wire Types ---

type msGraphFolder struct {
	ID              string `json:"id"`
	DisplayName     string `json:"displayName"`
	UnreadItemCount int    `json:"unreadItemCount"`
	TotalItemCount  int    `json:"totalItemCount"`
}

type msGraphEmailAddr struct {
	Name    string `json:"name"`
	Address string `json:"address"`
}

type msGraphRecipient struct {
	EmailAddress msGraphEmailAddr `json:"emailAddress"`
}

type msGraphBody struct {
	ContentType string `json:"contentType"`
	Content     string `json:"content"`
}

type msGraphFlag struct {
	FlagStatus string `json:"flagStatus"`
}

type msGraphAttachment struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	ContentType  string `json:"contentType"`
	Size         int64  `json:"size"`
	IsInline     bool   `json:"isInline"`
	ContentID    string `json:"contentId"`
	ContentBytes string `json:"contentBytes"`
}

type msGraphMessage struct {
	ID                string              `json:"id"`
	ConversationID    string              `json:"conversationId"`
	Subject           string              `json:"subject"`
	BodyPreview       string              `json:"bodyPreview"`
	Body              msGraphBody         `json:"body"`
	From              *msGraphRecipient   `json:"from"`
	ToRecipients      []msGraphRecipient  `json:"toRecipients"`
	CcRecipients      []msGraphRecipient  `json:"ccRecipients"`
	BccRecipients     []msGraphRecipient  `json:"bccRecipients"`
	ReplyTo           []msGraphRecipient  `json:"replyTo"`
	IsRead            bool                `json:"isRead"`
	Flag              *msGraphFlag        `json:"flag"`
	HasAttachments    bool                `json:"hasAttachments"`
	ReceivedDateTime  string              `json:"receivedDateTime"`
	SentDateTime      string              `json:"sentDateTime"`
	InternetMessageID string              `json:"internetMessageId"`
	ParentFolderID    string              `json:"parentFolderId"`
	Attachments       []msGraphAttachment `json:"attachments"`
	Removed           *struct {
		Reason string `json:"reason"`
	} `json:"@removed"`
}

func (m msGraphMessage) toSummary(accountID int64, folder string) provider.MessageSummary {
	var flags []string
	if m.IsRead {
		flags = append(flags, `\Seen`)
	}
	starred := m.Flag != nil && strings.EqualFold(m.Flag.FlagStatus, "flagged")
	if starred {
		flags = append(flags, `\Flagged`)
	}
	var from []provider.Address
	if m.From != nil && m.From.EmailAddress.Address != "" {
		from = []provider.Address{{Name: m.From.EmailAddress.Name, Email: m.From.EmailAddress.Address}}
	}
	var datePtr, internalPtr *time.Time
	if m.SentDateTime != "" {
		if t, err := time.Parse(time.RFC3339, m.SentDateTime); err == nil {
			u := t.UTC()
			datePtr = &u
		}
	}
	if m.ReceivedDateTime != "" {
		if t, err := time.Parse(time.RFC3339, m.ReceivedDateTime); err == nil {
			u := t.UTC()
			internalPtr = &u
		}
	}
	labels := []string{}
	if folder != "" {
		labels = append(labels, folder)
	} else if m.ParentFolderID != "" {
		labels = append(labels, m.ParentFolderID)
	}
	return provider.MessageSummary{
		ID: provider.CanonicalMessageID{
			LinkedAccountID:  accountID,
			ProviderNativeID: m.ID,
		},
		ThreadID:       m.ConversationID,
		FolderLabels:   labels,
		Subject:        m.Subject,
		From:           from,
		To:             fromMSGraphRecipients(m.ToRecipients),
		Snippet:        m.BodyPreview,
		Flags:          flags,
		Read:           m.IsRead,
		Starred:        starred,
		HasAttachments: m.HasAttachments,
		Date:           datePtr,
		InternalDate:   internalPtr,
		MessageID:      m.InternetMessageID,
	}
}

func (m msGraphMessage) toDetail(accountID int64, folder string) *provider.MessageDetail {
	detail := &provider.MessageDetail{
		MessageSummary: m.toSummary(accountID, folder),
		Cc:             fromMSGraphRecipients(m.CcRecipients),
		Bcc:            fromMSGraphRecipients(m.BccRecipients),
		ReplyTo:        fromMSGraphRecipients(m.ReplyTo),
	}
	if strings.EqualFold(m.Body.ContentType, "html") {
		detail.HTMLBody = m.Body.Content
	} else {
		detail.TextBody = m.Body.Content
	}
	for _, a := range m.Attachments {
		detail.Attachments = append(detail.Attachments, provider.AttachmentMeta{
			PartID:      a.ID,
			Filename:    a.Name,
			ContentType: a.ContentType,
			SizeBytes:   a.Size,
			ContentID:   a.ContentID,
			Inline:      a.IsInline,
		})
	}
	detail.HasAttachments = detail.HasAttachments || len(detail.Attachments) > 0
	return detail
}

func fromMSGraphRecipients(in []msGraphRecipient) []provider.Address {
	if len(in) == 0 {
		return nil
	}
	out := make([]provider.Address, 0, len(in))
	for _, r := range in {
		if r.EmailAddress.Address == "" {
			continue
		}
		out = append(out, provider.Address{
			Name:  r.EmailAddress.Name,
			Email: r.EmailAddress.Address,
		})
	}
	return out
}

func toMSGraphRecipients(addrs []string) []map[string]any {
	out := make([]map[string]any, 0, len(addrs))
	for _, a := range addrs {
		trimmed := strings.TrimSpace(a)
		if trimmed == "" {
			continue
		}
		out = append(out, map[string]any{
			"emailAddress": map[string]string{
				"address": trimmed,
			},
		})
	}
	return out
}

func mapFolderToMSGraphWellKnown(folder string) string {
	trimmed := strings.TrimSpace(folder)
	if trimmed == "" {
		return "inbox"
	}
	switch strings.ToLower(trimmed) {
	case "inbox", `\inbox`:
		return "inbox"
	case "sent", "sent items", "sent messages", `\sent`:
		return "sentitems"
	case "drafts", "draft", `\drafts`:
		return "drafts"
	case "trash", "deleted items", "bin", `\trash`:
		return "deleteditems"
	case "junk", "spam", "junk email", `\junk`:
		return "junkemail"
	case "archive", `\archive`:
		return "archive"
	default:
		return trimmed
	}
}
