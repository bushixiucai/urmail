package handlers

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	domainMail "github.com/bushixiucai/urmail/internal/domain/mail"
	"github.com/bushixiucai/urmail/internal/imageproxy"
	"github.com/bushixiucai/urmail/internal/services/workspace/aitask"
	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/webmail"
)

const (
	pluginPrefKeyTrustedImageSenders = "trusted_image_senders"
	pluginMaxTrustedImageSenders     = 50
	pluginMaxTrustedSendersStringLen = 2048
	pluginMaxInlineCIDBytes          = 512 * 1024
	pluginMaxInlineCIDTotalBytes     = 2 * 1024 * 1024
)

// PluginMailInternalHandler exposes Dovecot IMAP / SMTP / AI / Settings operations over
// /api/v1/internal/plugin-mail for urmail-gateway's /api/plugin/v1 proxy.
// Authentication is enforced via X-Internal-Secret.
type PluginMailInternalHandler struct {
	PlatformPool   *db.Pool
	Dialer         webmail.Dialer
	Submitter      webmail.Submitter
	MaySend        func(context.Context, int64, int64) (bool, error)
	SelfSettings   MailboxSelfSettingsStore
	Secrets        SecretsBox
	RenderKey      []byte
	InternalSecret string
}

// RequireInternalSecret validates the shared X-Internal-Secret header.
func (h *PluginMailInternalHandler) RequireInternalSecret() gin.HandlerFunc {
	return func(c *gin.Context) {
		expected := strings.TrimSpace(h.InternalSecret)
		got := strings.TrimSpace(c.GetHeader("X-Internal-Secret"))
		if expected == "" || got == "" || subtle.ConstantTimeCompare([]byte(got), []byte(expected)) != 1 {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "UNAUTHORIZED"})
			return
		}
		c.Next()
	}
}

func (h *PluginMailInternalHandler) dialMailbox(ctx context.Context, pluginID string, mailboxID int64) (webmail.Client, string, string, error) {
	if h.PlatformPool == nil || h.Dialer == nil || h.Secrets == nil {
		return nil, "", "", errors.New("plugin mail proxy unavailable")
	}
	var address string
	var prefsRaw []byte
	err := h.PlatformPool.Pool.QueryRow(ctx, `
		SELECT m.address, COALESCE(l.preferences, '{}'::jsonb)
		FROM integration.plugin_account_links l
		JOIN public.mailboxes m ON m.id = l.mailbox_id AND m.tenant_id = l.tenant_id
		WHERE l.tenant_id = 1
		  AND l.mailbox_id = $1
		  AND l.revoked_at IS NULL
		  AND ($2 = '' OR l.plugin_id = $2)
		ORDER BY l.is_active_selection DESC, l.id ASC
		LIMIT 1
	`, mailboxID, strings.TrimSpace(pluginID)).Scan(&address, &prefsRaw)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, "", "", errors.New("mailbox link not found")
		}
		return nil, "", "", err
	}

	var prefs map[string]any
	_ = json.Unmarshal(prefsRaw, &prefs)
	sealed, _ := prefs["sealed_mail_secret"].(string)
	if strings.TrimSpace(sealed) == "" {
		return nil, "", "", errors.New("mailbox sealed_mail_secret missing")
	}
	secret, err := h.Secrets.DecryptString(sealed)
	if err != nil {
		return nil, "", "", err
	}
	client, err := h.Dialer.Dial(ctx, address, secret)
	if err != nil {
		return nil, "", "", err
	}
	return client, address, secret, nil
}

func pluginHasIMAPFlag(flags []string, target string) bool {
	for _, f := range flags {
		if strings.EqualFold(strings.TrimSpace(f), target) {
			return true
		}
	}
	return false
}

// ListFolders returns IMAP folders for a linked mailbox, enriching unread/total counts when supported.
func (h *PluginMailInternalHandler) ListFolders(c *gin.Context) {
	mbID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || mbID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid mailbox_id"})
		return
	}
	pluginID := strings.TrimSpace(c.GetHeader("X-Plugin-ID"))
	client, _, _, err := h.dialMailbox(c.Request.Context(), pluginID, mbID)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	defer func() { _ = client.Close() }()

	folders, err := client.ListFolders(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}

	visible := make([]webmail.Folder, 0, len(folders))
	for _, f := range folders {
		lower := strings.ToLower(strings.TrimSpace(f.Name))
		if pluginHasIMAPFlag(f.Flags, `\Noselect`) || lower == "dovecot" || strings.HasPrefix(lower, "dovecot.") {
			continue
		}
		visible = append(visible, f)
	}
	if statusReader, ok := client.(webmail.FolderStatusReader); ok {
		statusCtx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
		defer cancel()
		for i := range visible {
			if i >= 20 || statusCtx.Err() != nil {
				break
			}
			if visible[i].Unseen != nil && visible[i].Messages != nil {
				continue
			}
			msgs, unseen, cErr := statusReader.FolderCounts(statusCtx, visible[i].Name)
			if cErr == nil {
				mCount := msgs
				uCount := unseen
				visible[i].Messages = &mCount
				visible[i].Unseen = &uCount
			}
		}
	}

	type outFolder struct {
		Name        string   `json:"name"`
		Delimiter   string   `json:"delimiter,omitempty"`
		Flags       []string `json:"flags,omitempty"`
		UnreadCount int      `json:"unread_count"`
		TotalCount  int      `json:"total_count"`
		Unread      int      `json:"unread"`
		Unseen      int      `json:"unseen"`
		Total       int      `json:"total"`
		Messages    int      `json:"messages"`
	}
	out := make([]outFolder, 0, len(visible))
	for _, f := range visible {
		var unread, total int
		if f.Unseen != nil {
			unread = int(*f.Unseen)
		}
		if f.Messages != nil {
			total = int(*f.Messages)
		}
		out = append(out, outFolder{
			Name:        f.Name,
			Delimiter:   f.Delimiter,
			Flags:       f.Flags,
			UnreadCount: unread,
			TotalCount:  total,
			Unread:      unread,
			Unseen:      unread,
			Total:       total,
			Messages:    total,
		})
	}
	c.JSON(http.StatusOK, gin.H{"folders": out})
}

func pluginBuildListQuery(query string, unreadOnly, starredOnly bool) string {
	q := strings.TrimSpace(query)
	fields := strings.Fields(strings.ToLower(q))
	var prefixes []string
	if unreadOnly {
		if !slices.Contains(fields, "is:unread") && !slices.Contains(fields, "is:unseen") &&
			!slices.Contains(fields, "unread") && !slices.Contains(fields, "unseen") {
			prefixes = append(prefixes, "is:unread")
		}
	}
	if starredOnly {
		if !slices.Contains(fields, "is:starred") && !slices.Contains(fields, "is:flagged") &&
			!slices.Contains(fields, "starred") && !slices.Contains(fields, "flagged") {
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

func pluginFormatAddressHeader(addrs []webmail.Address) string {
	if len(addrs) == 0 {
		return ""
	}
	if strings.TrimSpace(addrs[0].Name) != "" {
		return addrs[0].Name + " <" + addrs[0].Email + ">"
	}
	return addrs[0].Email
}

// ListMessages lists IMAP messages in a folder for a linked mailbox.
func (h *PluginMailInternalHandler) ListMessages(c *gin.Context) {
	mbID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || mbID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid mailbox_id"})
		return
	}
	folder := strings.TrimSpace(c.Query("folder"))
	if folder == "" {
		folder = "INBOX"
	}
	limit, _ := strconv.Atoi(c.Query("limit"))
	if limit <= 0 || limit > 100 {
		limit = 25
	}
	offset, _ := strconv.Atoi(c.Query("offset"))
	if offset < 0 {
		offset = 0
	}
	unreadOnly := c.Query("unread_only") == "true" || c.Query("unread_only") == "1"
	starredOnly := c.Query("starred_only") == "true" || c.Query("starred_only") == "1"

	pluginID := strings.TrimSpace(c.GetHeader("X-Plugin-ID"))
	client, address, _, err := h.dialMailbox(c.Request.Context(), pluginID, mbID)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	defer func() { _ = client.Close() }()

	res, err := client.ListMessages(c.Request.Context(), folder, webmail.ListOpts{
		Limit:    limit,
		Offset:   offset,
		SortDesc: true,
		Query:    pluginBuildListQuery(c.Query("q"), unreadOnly, starredOnly),
		Preview:  true,
	})
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}

	type msgSummary struct {
		MailboxID      int64      `json:"mailbox_id"`
		MailboxAddress string     `json:"mailbox_address"`
		UID            int64      `json:"uid"`
		UIDValidity    uint32     `json:"uid_validity,omitempty"`
		Folder         string     `json:"folder"`
		From           string     `json:"from"`
		To             []string   `json:"to,omitempty"`
		Subject        string     `json:"subject"`
		Snippet        string     `json:"snippet,omitempty"`
		Seen           bool       `json:"seen"`
		Unread         bool       `json:"unread"`
		Flagged        bool       `json:"flagged"`
		HasAttachments bool       `json:"has_attachments"`
		ReceivedAt     time.Time  `json:"received_at"`
		Date           *time.Time `json:"date,omitempty"`
	}
	out := make([]msgSummary, 0, len(res.Messages))
	for _, m := range res.Messages {
		seen := pluginHasIMAPFlag(m.Flags, `\Seen`)
		flagged := pluginHasIMAPFlag(m.Flags, `\Flagged`)
		dt := m.Date
		if dt == nil {
			dt = m.InternalDate
		}
		var recAt time.Time
		if dt != nil {
			recAt = *dt
		}
		var toSlice []string
		if len(m.To) > 0 {
			toSlice = make([]string, 0, len(m.To))
			for _, a := range m.To {
				toSlice = append(toSlice, a.Email)
			}
		}
		out = append(out, msgSummary{
			MailboxID:      mbID,
			MailboxAddress: address,
			UID:            int64(m.UID),
			UIDValidity:    res.UIDValidity,
			Folder:         folder,
			From:           pluginFormatAddressHeader(m.From),
			To:             toSlice,
			Subject:        m.Subject,
			Snippet:        strings.TrimSpace(m.Preview),
			Seen:           seen,
			Unread:         !seen,
			Flagged:        flagged,
			HasAttachments: m.HasAttachments,
			ReceivedAt:     recAt,
			Date:           dt,
		})
	}
	c.JSON(http.StatusOK, gin.H{
		"mailbox_id":      mbID,
		"mailbox_address": address,
		"folder":          folder,
		"total":           res.Total,
		"has_more":        offset+len(res.Messages) < res.Total,
		"messages":        out,
	})
}

func pluginResolveMessageDate(msg *webmail.Message) *time.Time {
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

func pluginSenderMatchesTrusted(from []webmail.Address, trusted []string) bool {
	if len(from) == 0 || len(trusted) == 0 {
		return false
	}
	for _, a := range from {
		email := strings.ToLower(strings.TrimSpace(a.Email))
		if email == "" {
			continue
		}
		for _, t := range trusted {
			if cand := strings.ToLower(strings.TrimSpace(t)); cand != "" && email == cand {
				return true
			}
		}
	}
	return false
}

func pluginNormalizeSafeInlineImageMIME(raw string) (string, bool) {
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

func pluginBuildInlineCIDRewriter(ctx context.Context, client webmail.Client, folder string, uid uint32, atts []webmail.AttachmentMeta) func(string) (string, bool) {
	if client == nil || len(atts) == 0 {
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
		if !ok || meta.Size > pluginMaxInlineCIDBytes {
			cache[key] = ""
			return "", false
		}
		_, contentType, data, err := client.GetAttachment(ctx, folder, uid, meta.PartID)
		if err != nil || len(data) == 0 || len(data) > pluginMaxInlineCIDBytes {
			cache[key] = ""
			return "", false
		}
		mimeType, ok := pluginNormalizeSafeInlineImageMIME(contentType)
		if !ok {
			mimeType, ok = pluginNormalizeSafeInlineImageMIME(meta.ContentType)
		}
		if !ok {
			lowerCT := strings.ToLower(strings.TrimSpace(contentType))
			if lowerCT == "" || strings.HasPrefix(lowerCT, "application/octet-stream") {
				mimeType, ok = pluginNormalizeSafeInlineImageMIME(http.DetectContentType(data))
			}
		}
		if !ok || totalBytes+len(data) > pluginMaxInlineCIDTotalBytes {
			cache[key] = ""
			return "", false
		}
		totalBytes += len(data)
		dataURI := "data:" + mimeType + ";base64," + base64.StdEncoding.EncodeToString(data)
		cache[key] = dataURI
		return dataURI, true
	}
}

func pluginImageProxyRewriter(renderKey []byte, mailboxID int64, uid uint32) func(string) (string, bool) {
	signer := imageproxy.NewSigner(renderKey)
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

// GetMessage fetches a full IMAP message by UID with sanitized mobile HTML and image preferences.
func (h *PluginMailInternalHandler) GetMessage(c *gin.Context) {
	mbID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || mbID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid mailbox_id"})
		return
	}
	uid, err := strconv.ParseUint(c.Param("uid"), 10, 32)
	if err != nil || uid == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid uid"})
		return
	}
	folder := strings.TrimSpace(c.Query("folder"))
	if folder == "" {
		folder = "INBOX"
	}
	rawLoadImages := strings.TrimSpace(c.Query("load_images"))
	loadImagesExplicit := rawLoadImages != ""
	loadImages := rawLoadImages == "1" || strings.EqualFold(rawLoadImages, "true")
	markSeen := c.Query("mark_seen") != "0" && !strings.EqualFold(c.Query("mark_seen"), "false")
	scheme := webmail.ParseColorScheme(c.Query("theme"))

	pluginID := strings.TrimSpace(c.GetHeader("X-Plugin-ID"))
	client, _, _, err := h.dialMailbox(c.Request.Context(), pluginID, mbID)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	defer func() { _ = client.Close() }()

	m, err := client.GetMessage(c.Request.Context(), folder, uint32(uid))
	if err != nil || m == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "message not found"})
		return
	}

	unread := !pluginHasIMAPFlag(m.Flags, `\Seen`)
	if markSeen && unread {
		if setErr := client.SetFlags(c.Request.Context(), folder, []uint32{uint32(uid)}, []string{`\Seen`}, nil); setErr == nil {
			unread = false
		}
	}
	flagged := pluginHasIMAPFlag(m.Flags, `\Flagged`)

	allowRemote := false
	if loadImagesExplicit {
		allowRemote = loadImages
	} else if h.SelfSettings != nil {
		if settings, sErr := h.SelfSettings.Settings(c.Request.Context(), 1, mbID); sErr == nil {
			allowAllRemote, trustedSenders := extractPluginImagePrefsFromJSON(settings.Preferences)
			allowRemote = allowAllRemote || pluginSenderMatchesTrusted(m.From, trustedSenders)
		}
	}

	htmlBody := m.HTML
	hasRemoteImages := false
	if strings.TrimSpace(htmlBody) != "" {
		cidRewriter := pluginBuildInlineCIDRewriter(c.Request.Context(), client, folder, uint32(uid), m.Attachments)
		inlined := webmail.InlineCSS(htmlBody, webmail.UAClassMobile, scheme)
		sanitizeOpts := webmail.SanitizeOptions{
			AllowRemoteImages: allowRemote,
			CIDRewriter:       cidRewriter,
		}
		if allowRemote {
			sanitizeOpts.RemoteImageProxy = pluginImageProxyRewriter(h.RenderKey, mbID, m.UID)
		}
		safe, notes := webmail.SanitizeHTMLOpts(inlined, sanitizeOpts)
		hasRemoteImages = slices.Contains(notes, webmail.NoteRemoteImagesBlocked)
		htmlBody = webmail.AdaptHTMLForViewport(safe, webmail.Viewport{
			UAClass:     webmail.UAClassMobile,
			Width:       390,
			ColorScheme: scheme,
		})
	}

	to := make([]string, 0, len(m.To))
	for _, a := range m.To {
		to = append(to, a.Email)
	}
	dt := pluginResolveMessageDate(m)
	var recAt time.Time
	if dt != nil {
		recAt = *dt
	}

	type attMeta struct {
		PartID      string `json:"part_id"`
		Filename    string `json:"filename"`
		ContentType string `json:"content_type"`
		SizeBytes   int64  `json:"size_bytes"`
	}
	atts := make([]attMeta, 0, len(m.Attachments))
	for _, a := range m.Attachments {
		if a.Inline {
			continue
		}
		atts = append(atts, attMeta{
			PartID:      a.PartID,
			Filename:    a.Filename,
			ContentType: a.ContentType,
			SizeBytes:   a.Size,
		})
	}

	c.JSON(http.StatusOK, gin.H{
		"tenant_id":            int64(1),
		"mailbox_id":           mbID,
		"uid":                  int64(m.UID),
		"uid_validity":         m.UIDValidity,
		"folder":               folder,
		"from":                 pluginFormatAddressHeader(m.From),
		"to":                   to,
		"from_addresses":       m.From,
		"to_addresses":         m.To,
		"cc_addresses":         m.Cc,
		"reply_to_addresses":   m.ReplyTo,
		"subject":              m.Subject,
		"message_id":           m.MessageID,
		"text_body":            m.Text,
		"html_body":            htmlBody,
		"sanitized_html":       htmlBody,
		"has_remote_images":    hasRemoteImages,
		"remote_images_loaded": allowRemote,
		"seen":                 !unread,
		"unread":               unread,
		"flagged":              flagged,
		"received_at":          recAt,
		"date":                 dt,
		"attachments":          atts,
	})
}

func pluginFindSpecialFolder(ctx context.Context, client webmail.Client, flagName, fallback string) string {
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

// ApplyMessageActions applies IMAP flag or folder actions to one or more message UIDs.
func (h *PluginMailInternalHandler) ApplyMessageActions(c *gin.Context) {
	mbID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || mbID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid mailbox_id"})
		return
	}
	var req struct {
		Folder  string   `json:"folder"`
		UIDs    []uint32 `json:"uids"`
		Action  string   `json:"action"`
		Actions []string `json:"actions"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if uidStr := strings.TrimSpace(c.Param("uid")); uidStr != "" {
		uid, uErr := strconv.ParseUint(uidStr, 10, 32)
		if uErr != nil || uid == 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid uid"})
			return
		}
		req.UIDs = append(req.UIDs, uint32(uid))
	}
	cleanUIDs := make([]uint32, 0, len(req.UIDs))
	seenUID := make(map[uint32]struct{}, len(req.UIDs))
	for _, u := range req.UIDs {
		if u == 0 {
			continue
		}
		if _, dup := seenUID[u]; dup {
			continue
		}
		seenUID[u] = struct{}{}
		cleanUIDs = append(cleanUIDs, u)
	}
	if len(cleanUIDs) == 0 || len(cleanUIDs) > 100 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid uids"})
		return
	}
	actions := req.Actions
	if len(actions) == 0 && strings.TrimSpace(req.Action) != "" {
		actions = []string{strings.TrimSpace(req.Action)}
	}
	if len(actions) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "missing action"})
		return
	}
	folder := strings.TrimSpace(req.Folder)
	if folder == "" {
		folder = "INBOX"
	}

	pluginID := strings.TrimSpace(c.GetHeader("X-Plugin-ID"))
	client, _, _, err := h.dialMailbox(c.Request.Context(), pluginID, mbID)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	defer func() { _ = client.Close() }()

	for _, act := range actions {
		var actErr error
		switch strings.ToLower(strings.TrimSpace(act)) {
		case "read":
			actErr = client.SetFlags(c.Request.Context(), folder, cleanUIDs, []string{`\Seen`}, nil)
		case "unread":
			actErr = client.SetFlags(c.Request.Context(), folder, cleanUIDs, nil, []string{`\Seen`})
		case "star":
			actErr = client.SetFlags(c.Request.Context(), folder, cleanUIDs, []string{`\Flagged`}, nil)
		case "unstar":
			actErr = client.SetFlags(c.Request.Context(), folder, cleanUIDs, nil, []string{`\Flagged`})
		case "archive":
			dest := pluginFindSpecialFolder(c.Request.Context(), client, `\Archive`, "Archive")
			if !strings.EqualFold(folder, dest) {
				_, actErr = client.MoveMessages(c.Request.Context(), folder, cleanUIDs, dest)
			}
		case "spam":
			dest := pluginFindSpecialFolder(c.Request.Context(), client, `\Junk`, "Junk")
			if !strings.EqualFold(folder, dest) {
				_, actErr = client.MoveMessages(c.Request.Context(), folder, cleanUIDs, dest)
			}
		case "delete":
			trash := pluginFindSpecialFolder(c.Request.Context(), client, `\Trash`, "Trash")
			if strings.EqualFold(folder, trash) {
				uidValidity, vErr := client.FolderUIDValidity(c.Request.Context(), folder)
				actErr = client.DeleteMessages(c.Request.Context(), folder, cleanUIDs, true)
				if actErr == nil && vErr == nil && uidValidity > 0 && h.PlatformPool != nil && h.PlatformPool.Pool != nil {
					svc := aitask.New(h.PlatformPool, nil, nil)
					owner := aitask.Owner{TenantID: 1, MailboxID: mbID}
					for _, uid := range cleanUIDs {
						if err := svc.PurgeMessage(c.Request.Context(), owner, aitask.NativeMessage(folder, uid, uidValidity)); err != nil {
							c.JSON(http.StatusServiceUnavailable, gin.H{"error": "AI_CLEANUP_PENDING"})
							return
						}
					}
				}
			} else {
				_, actErr = client.MoveMessages(c.Request.Context(), folder, cleanUIDs, trash)
			}
		default:
			c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_ACTION"})
			return
		}
		if actErr != nil {
			c.JSON(http.StatusBadGateway, gin.H{"error": actErr.Error()})
			return
		}
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "status": "ok", "count": len(cleanUIDs)})
}

// MoveMessage moves a message UID to a target folder.
func (h *PluginMailInternalHandler) MoveMessage(c *gin.Context) {
	mbID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || mbID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid mailbox_id"})
		return
	}
	uid, err := strconv.ParseUint(c.Param("uid"), 10, 32)
	if err != nil || uid == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid uid"})
		return
	}
	var req struct {
		Folder       string `json:"folder"`
		TargetFolder string `json:"target_folder" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.TargetFolder) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_PARAMS"})
		return
	}
	folder := strings.TrimSpace(req.Folder)
	if folder == "" {
		folder = "INBOX"
	}
	dest := strings.TrimSpace(req.TargetFolder)
	if strings.EqualFold(folder, dest) {
		c.JSON(http.StatusOK, gin.H{"ok": true, "status": "ok"})
		return
	}

	pluginID := strings.TrimSpace(c.GetHeader("X-Plugin-ID"))
	client, _, _, err := h.dialMailbox(c.Request.Context(), pluginID, mbID)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	defer func() { _ = client.Close() }()

	if _, err := client.MoveMessages(c.Request.Context(), folder, []uint32{uint32(uid)}, dest); err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "status": "ok"})
}

// GetAttachment fetches raw attachment bytes for a linked mailbox message.
func (h *PluginMailInternalHandler) GetAttachment(c *gin.Context) {
	mbID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || mbID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid mailbox_id"})
		return
	}
	uid, err := strconv.ParseUint(c.Param("uid"), 10, 32)
	partID := strings.TrimSpace(c.Param("part_id"))
	if err != nil || uid == 0 || partID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_PARAMS"})
		return
	}
	folder := strings.TrimSpace(c.Query("folder"))
	if folder == "" {
		folder = "INBOX"
	}
	pluginID := strings.TrimSpace(c.GetHeader("X-Plugin-ID"))
	client, _, _, err := h.dialMailbox(c.Request.Context(), pluginID, mbID)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	defer func() { _ = client.Close() }()

	filename, ct, data, err := client.GetAttachment(c.Request.Context(), folder, uint32(uid), partID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "ATTACHMENT_NOT_FOUND"})
		return
	}
	if strings.TrimSpace(filename) == "" {
		filename = "attachment.bin"
	}
	if strings.TrimSpace(ct) == "" {
		ct = "application/octet-stream"
	}
	c.JSON(http.StatusOK, gin.H{
		"filename":     filename,
		"content_type": ct,
		"data_b64":     base64.StdEncoding.EncodeToString(data),
	})
}

func parsePluginPreferenceMap(raw json.RawMessage) map[string]any {
	out := make(map[string]any)
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	if out == nil {
		out = make(map[string]any)
	}
	return out
}

func parsePluginTrustedSendersScalar(v any) []string {
	raw, ok := v.(string)
	if !ok || strings.TrimSpace(raw) == "" {
		return []string{}
	}
	seen := make(map[string]struct{})
	var out []string
	for _, part := range strings.Split(raw, ",") {
		addr := strings.ToLower(strings.TrimSpace(part))
		if addr == "" {
			continue
		}
		if _, exists := seen[addr]; exists {
			continue
		}
		seen[addr] = struct{}{}
		out = append(out, addr)
	}
	if out == nil {
		return []string{}
	}
	return out
}

func formatPluginTrustedSendersScalar(list []string) string {
	if len(list) == 0 {
		return ""
	}
	var kept []string
	totalLen := 0
	for _, s := range list {
		addr := strings.ToLower(strings.TrimSpace(s))
		if addr == "" {
			continue
		}
		addLen := len(addr)
		if len(kept) > 0 {
			addLen++
		}
		if len(kept) >= pluginMaxTrustedImageSenders || totalLen+addLen > pluginMaxTrustedSendersStringLen {
			break
		}
		kept = append(kept, addr)
		totalLen += addLen
	}
	return strings.Join(kept, ",")
}

func extractPluginImagePrefsFromJSON(raw json.RawMessage) (allowAll bool, trusted []string) {
	m := parsePluginPreferenceMap(raw)
	allowAll, _ = m["allow_all_remote_images"].(bool)
	trusted = parsePluginTrustedSendersScalar(m[pluginPrefKeyTrustedImageSenders])
	return allowAll, trusted
}

func pluginNormalizeSingleEmail(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > 320 {
		return "", false
	}
	parsed, err := mail.ParseAddress(s)
	if err != nil || parsed == nil || strings.TrimSpace(parsed.Address) == "" {
		return "", false
	}
	return strings.ToLower(strings.TrimSpace(parsed.Address)), true
}

// GetMailboxPreferences returns Webmail-synced remote-image preferences, signature, and storage quota.
func (h *PluginMailInternalHandler) GetMailboxPreferences(c *gin.Context) {
	mbID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || mbID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid mailbox_id"})
		return
	}
	allowAll := false
	trusted := []string{}
	signatureText := ""
	var quotaUsed, quotaLimit int64

	if h.SelfSettings != nil {
		if settings, sErr := h.SelfSettings.Settings(c.Request.Context(), 1, mbID); sErr == nil {
			allowAll, trusted = extractPluginImagePrefsFromJSON(settings.Preferences)
			signatureText = settings.SignatureText
		}
		if used, limit, qErr := h.SelfSettings.Quota(c.Request.Context(), 1, mbID); qErr == nil {
			quotaUsed = used
			quotaLimit = limit
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"allow_all_remote_images": allowAll,
		"trusted_image_senders":   trusted,
		"signature_text":          signatureText,
		"quota_used_bytes":        quotaUsed,
		"quota_limit_bytes":       quotaLimit,
	})
}

// UpdateMailboxPreferences updates Webmail-synced remote-image preferences and trusted senders.
func (h *PluginMailInternalHandler) UpdateMailboxPreferences(c *gin.Context) {
	mbID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || mbID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid mailbox_id"})
		return
	}
	if h.SelfSettings == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "SETTINGS_UNAVAILABLE"})
		return
	}
	var req struct {
		AllowAllRemoteImages *bool   `json:"allow_all_remote_images"`
		AddTrustedSender     *string `json:"add_trusted_sender"`
		RemoveTrustedSender  *string `json:"remove_trusted_sender"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_PARAMS"})
		return
	}

	var addAddr string
	if req.AddTrustedSender != nil && strings.TrimSpace(*req.AddTrustedSender) != "" {
		addr, valid := pluginNormalizeSingleEmail(*req.AddTrustedSender)
		if !valid {
			c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_PARAMS"})
			return
		}
		addAddr = addr
	}
	var removeAddr string
	if req.RemoveTrustedSender != nil && strings.TrimSpace(*req.RemoveTrustedSender) != "" {
		removeAddr = strings.ToLower(strings.TrimSpace(*req.RemoveTrustedSender))
		if addr, valid := pluginNormalizeSingleEmail(removeAddr); valid {
			removeAddr = addr
		}
	}

	for attempt := 0; attempt < 2; attempt++ {
		current, sErr := h.SelfSettings.Settings(c.Request.Context(), 1, mbID)
		if sErr != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "DB_ERROR"})
			return
		}
		prefsMap := parsePluginPreferenceMap(current.Preferences)
		if req.AllowAllRemoteImages != nil {
			prefsMap["allow_all_remote_images"] = *req.AllowAllRemoteImages
		}
		trusted := parsePluginTrustedSendersScalar(prefsMap[pluginPrefKeyTrustedImageSenders])
		if addAddr != "" && !slices.Contains(trusted, addAddr) {
			trusted = append(trusted, addAddr)
		}
		if removeAddr != "" {
			filtered := make([]string, 0, len(trusted))
			for _, item := range trusted {
				if item != removeAddr {
					filtered = append(filtered, item)
				}
			}
			trusted = filtered
		}
		if len(trusted) > 0 {
			prefsMap[pluginPrefKeyTrustedImageSenders] = formatPluginTrustedSendersScalar(trusted)
		} else {
			delete(prefsMap, pluginPrefKeyTrustedImageSenders)
		}
		rawPrefs, mErr := json.Marshal(prefsMap)
		if mErr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_PARAMS"})
			return
		}
		_, saveErr := h.SelfSettings.SaveSettings(c.Request.Context(), MailboxSettingsSave{
			TenantID:         1,
			MailboxID:        mbID,
			DisplayName:      current.DisplayName,
			SignatureText:    current.SignatureText,
			SignatureHTML:    current.SignatureHTML,
			Preferences:      rawPrefs,
			IdentityProfiles: current.IdentityProfiles,
			ExpectedVersion:  current.Version,
		})
		if errors.Is(saveErr, ErrSettingsConflict) && attempt == 0 {
			continue
		}
		if errors.Is(saveErr, ErrSettingsConflict) {
			c.JSON(http.StatusConflict, gin.H{"error": "MAILBOX_SETTINGS_VERSION_CONFLICT"})
			return
		}
		if saveErr != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "DB_ERROR"})
			return
		}
		allowAll, nextTrusted := extractPluginImagePrefsFromJSON(rawPrefs)
		var quotaUsed, quotaLimit int64
		if used, limit, qErr := h.SelfSettings.Quota(c.Request.Context(), 1, mbID); qErr == nil {
			quotaUsed = used
			quotaLimit = limit
		}
		c.JSON(http.StatusOK, gin.H{
			"allow_all_remote_images": allowAll,
			"trusted_image_senders":   nextTrusted,
			"signature_text":          current.SignatureText,
			"quota_used_bytes":        quotaUsed,
			"quota_limit_bytes":       quotaLimit,
		})
		return
	}
}

// ListRecentContacts returns recent recipients for autocomplete in Mini App compose.
func (h *PluginMailInternalHandler) ListRecentContacts(c *gin.Context) {
	mbID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || mbID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid mailbox_id"})
		return
	}
	if h.PlatformPool == nil {
		c.JSON(http.StatusOK, gin.H{"contacts": []any{}})
		return
	}
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "20"))
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	qStr := strings.ToLower(strings.TrimSpace(c.Query("q")))
	pCtx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	rows, err := db.Queries(h.PlatformPool.Pool).PlatformListRecentRecipients(pCtx, store.PlatformListRecentRecipientsParams{
		TenantID:  1,
		MailboxID: mbID,
		PageLimit: 100,
	})
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"contacts": []any{}})
		return
	}
	type contactItem struct {
		Email       string `json:"email"`
		DisplayName string `json:"display_name,omitempty"`
		UseCount    int32  `json:"use_count"`
	}
	out := make([]contactItem, 0, min(len(rows), limit))
	for _, r := range rows {
		if qStr != "" && !strings.Contains(strings.ToLower(r.Email), qStr) && !strings.Contains(strings.ToLower(r.DisplayName), qStr) {
			continue
		}
		out = append(out, contactItem{
			Email:       r.Email,
			DisplayName: r.DisplayName,
			UseCount:    r.UseCount,
		})
		if len(out) >= limit {
			break
		}
	}
	c.JSON(http.StatusOK, gin.H{"contacts": out})
}

// SendMessage submits an email via SMTP, saves a copy in Sent, and records recent recipients.
func (h *PluginMailInternalHandler) SendMessage(c *gin.Context) {
	mbID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || mbID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid mailbox_id"})
		return
	}
	if h.Submitter == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "smtp submitter unavailable"})
		return
	}
	var req struct {
		To          []string                `json:"to"`
		Cc          []string                `json:"cc"`
		Bcc         []string                `json:"bcc"`
		Subject     string                  `json:"subject"`
		Body        string                  `json:"body"`
		TextBody    string                  `json:"text_body"`
		HTMLBody    string                  `json:"html_body"`
		InReplyTo   string                  `json:"in_reply_to"`
		References  string                  `json:"references"`
		Attachments []mailboxSendAttachment `json:"attachments"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	toAddrs := cleanAddrs(req.To)
	ccAddrs := cleanAddrs(req.Cc)
	bccAddrs := cleanAddrs(req.Bcc)
	text := req.TextBody
	if strings.TrimSpace(text) == "" {
		text = req.Body
	}
	if len(toAddrs) == 0 || len(req.Subject) > 998 || !utf8.ValidString(req.Subject) || !validReplyHeader(req.InReplyTo) || !validReplyHeader(req.References) || len(req.Attachments) > maxSendAttachments {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_PARAMS"})
		return
	}
	atts, ok := decodeSendAttachments(c, req.Attachments)
	if !ok {
		return
	}
	if h.MaySend != nil {
		allowed, mErr := h.MaySend(c.Request.Context(), 1, mbID)
		if mErr != nil {
			c.JSON(http.StatusBadGateway, gin.H{"error": mErr.Error()})
			return
		}
		if !allowed {
			c.JSON(http.StatusForbidden, gin.H{"error": "SEND_DENIED"})
			return
		}
	}

	pluginID := strings.TrimSpace(c.GetHeader("X-Plugin-ID"))
	client, address, secret, err := h.dialMailbox(c.Request.Context(), pluginID, mbID)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	defer func() { _ = client.Close() }()

	refs := strings.TrimSpace(req.References)
	if refs == "" {
		refs = strings.TrimSpace(req.InReplyTo)
	}
	sub, err := h.Submitter.Send(c.Request.Context(), address, secret, webmail.Outgoing{
		From:        address,
		To:          toAddrs,
		Cc:          ccAddrs,
		Bcc:         bccAddrs,
		Subject:     req.Subject,
		Text:        text,
		HTML:        req.HTMLBody,
		InReplyTo:   strings.TrimSpace(req.InReplyTo),
		References:  refs,
		Attachments: atts,
		Date:        time.Now().UTC(),
	})
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	if len(sub.Raw) > 0 {
		_, _ = client.SaveSentCopy(c.Request.Context(), sub.Raw)
	}
	if h.PlatformPool != nil {
		names := extractRecipientDisplayNames(req.To, req.Cc, req.Bcc)
		recordRecentRecipients(c.Request.Context(), db.Queries(h.PlatformPool.Pool), 1, mbID, names, toAddrs, ccAddrs, bccAddrs)
	}
	c.JSON(http.StatusOK, gin.H{
		"status":     "ok",
		"message_id": fmt.Sprintf("sent-%d", time.Now().UTC().Unix()),
	})
}

// CreateAppPassword mints an IMAP/SMTP app password for a plugin bind token and returns
// its sealed secret so gateway can attach it to _bind_secret:<tokenHash>.
func (h *PluginMailInternalHandler) CreateAppPassword(c *gin.Context) {
	if h.PlatformPool == nil || h.Secrets == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "plugin mail secrets unavailable"})
		return
	}
	mbID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || mbID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid mailbox_id"})
		return
	}
	var req struct {
		PluginID string `json:"plugin_id"`
	}
	_ = c.ShouldBindJSON(&req)
	pluginID := strings.TrimSpace(req.PluginID)
	if pluginID == "" {
		pluginID = strings.TrimSpace(c.GetHeader("X-Plugin-ID"))
	}
	if pluginID == "" {
		pluginID = "plugin"
	}

	ctx := c.Request.Context()
	var address string
	err = h.PlatformPool.Pool.QueryRow(ctx,
		`SELECT address FROM public.mailboxes WHERE id = $1 AND tenant_id = 1`,
		mbID,
	).Scan(&address)
	if errors.Is(err, pgx.ErrNoRows) {
		c.JSON(http.StatusNotFound, gin.H{"error": "mailbox not found"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	prefix, plaintext, err := generateAppPasswordToken()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	hash, err := domainMail.HashPassword(plaintext)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	sealed, err := h.Secrets.EncryptString(plaintext)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	var createdPW store.PlatformCreateMailboxAppPasswordRow
	if err := runMailboxPlatformTx(ctx, h.PlatformPool, func(ptx pgx.Tx) error {
		var txErr error
		createdPW, txErr = store.NewCompat(ptx).PlatformCreateMailboxAppPassword(ctx, store.PlatformCreateMailboxAppPasswordParams{
			TenantID:     1,
			MailboxID:    mbID,
			Name:         "plugin-" + pluginID,
			Prefix:       prefix,
			PasswordHash: hash,
			Scopes:       "imap,smtp",
			ExpiresAt:    0,
		})
		return txErr
	}); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"app_password_id":    createdPW.ID,
		"sealed_mail_secret": sealed,
		"mailbox_address":    address,
	})
}
