package handlers

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/webmail"
)

// PluginMailInternalHandler exposes Dovecot IMAP / SMTP / AI operations over
// /api/v1/internal/plugin-mail for urmail-gateway's /api/plugin/v1 proxy.
// Authentication is enforced via X-Internal-Secret.
type PluginMailInternalHandler struct {
	PlatformPool   *db.Pool
	Dialer         webmail.Dialer
	Submitter      webmail.Submitter
	Secrets        SecretsBox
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

// ListFolders returns IMAP folders for a linked mailbox.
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
	type outFolder struct {
		Name        string `json:"name"`
		UnreadCount int    `json:"unread_count"`
		TotalCount  int    `json:"total_count"`
	}
	out := make([]outFolder, 0, len(folders))
	for _, f := range folders {
		lower := strings.ToLower(strings.TrimSpace(f.Name))
		if lower == "dovecot" || strings.HasPrefix(lower, "dovecot.") {
			continue
		}
		var unread, total int
		if f.Unseen != nil {
			unread = int(*f.Unseen)
		}
		if f.Messages != nil {
			total = int(*f.Messages)
		}
		out = append(out, outFolder{
			Name:        f.Name,
			UnreadCount: unread,
			TotalCount:  total,
		})
	}
	c.JSON(http.StatusOK, gin.H{"folders": out})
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
		limit = 20
	}
	offset, _ := strconv.Atoi(c.Query("offset"))
	if offset < 0 {
		offset = 0
	}

	pluginID := strings.TrimSpace(c.GetHeader("X-Plugin-ID"))
	client, _, _, err := h.dialMailbox(c.Request.Context(), pluginID, mbID)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	defer func() { _ = client.Close() }()

	res, err := client.ListMessages(c.Request.Context(), folder, webmail.ListOpts{
		Limit:   limit,
		Offset:  offset,
		Query:   strings.TrimSpace(c.Query("q")),
		Preview: true,
	})
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}

	type msgSummary struct {
		UID        int64     `json:"uid"`
		Folder     string    `json:"folder"`
		From       string    `json:"from"`
		To         []string  `json:"to,omitempty"`
		Subject    string    `json:"subject"`
		Snippet    string    `json:"snippet,omitempty"`
		Seen       bool      `json:"seen"`
		Flagged    bool      `json:"flagged"`
		ReceivedAt time.Time `json:"received_at"`
	}
	out := make([]msgSummary, 0, len(res.Messages))
	for _, m := range res.Messages {
		from := ""
		if len(m.From) > 0 {
			if m.From[0].Name != "" {
				from = m.From[0].Name + " <" + m.From[0].Email + ">"
			} else {
				from = m.From[0].Email
			}
		}
		var seen, flagged bool
		for _, fl := range m.Flags {
			switch strings.ToLower(fl) {
			case `\seen`:
				seen = true
			case `\flagged`:
				flagged = true
			}
		}
		var recAt time.Time
		if m.Date != nil {
			recAt = *m.Date
		}
		out = append(out, msgSummary{
			UID:        int64(m.UID),
			Folder:     folder,
			From:       from,
			Subject:    m.Subject,
			Snippet:    m.Preview,
			Seen:       seen,
			Flagged:    flagged,
			ReceivedAt: recAt,
		})
	}
	c.JSON(http.StatusOK, gin.H{"messages": out})
}

// GetMessage fetches a full IMAP message by UID.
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
	from := ""
	if len(m.From) > 0 {
		if m.From[0].Name != "" {
			from = m.From[0].Name + " <" + m.From[0].Email + ">"
		} else {
			from = m.From[0].Email
		}
	}
	to := make([]string, 0, len(m.To))
	for _, a := range m.To {
		to = append(to, a.Email)
	}
	var seen, flagged bool
	for _, fl := range m.Flags {
		switch strings.ToLower(fl) {
		case `\seen`:
			seen = true
		case `\flagged`:
			flagged = true
		}
	}
	var recAt time.Time
	if m.Date != nil {
		recAt = *m.Date
	}
	type attMeta struct {
		PartID      string `json:"part_id"`
		Filename    string `json:"filename"`
		ContentType string `json:"content_type"`
		SizeBytes   int64  `json:"size_bytes"`
	}
	atts := make([]attMeta, 0, len(m.Attachments))
	for _, a := range m.Attachments {
		atts = append(atts, attMeta{
			PartID:      a.PartID,
			Filename:    a.Filename,
			ContentType: a.ContentType,
			SizeBytes:   int64(a.Size),
		})
	}
	c.JSON(http.StatusOK, gin.H{
		"uid":         int64(m.UID),
		"folder":      folder,
		"from":        from,
		"to":          to,
		"subject":     m.Subject,
		"text_body":   m.Text,
		"html_body":   m.HTML,
		"seen":        seen,
		"flagged":     flagged,
		"received_at": recAt,
		"attachments": atts,
	})
}

// ApplyMessageActions applies IMAP flag or folder actions to a message UID.
func (h *PluginMailInternalHandler) ApplyMessageActions(c *gin.Context) {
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
		Folder  string   `json:"folder"`
		Actions []string `json:"actions"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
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

	for _, act := range req.Actions {
		switch strings.ToLower(strings.TrimSpace(act)) {
		case "read":
			_ = client.SetFlags(c.Request.Context(), folder, []uint32{uint32(uid)}, []string{`\Seen`}, nil)
		case "unread":
			_ = client.SetFlags(c.Request.Context(), folder, []uint32{uint32(uid)}, nil, []string{`\Seen`})
		case "star":
			_ = client.SetFlags(c.Request.Context(), folder, []uint32{uint32(uid)}, []string{`\Flagged`}, nil)
		case "unstar":
			_ = client.SetFlags(c.Request.Context(), folder, []uint32{uint32(uid)}, nil, []string{`\Flagged`})
		case "archive":
			_, _ = client.MoveMessages(c.Request.Context(), folder, []uint32{uint32(uid)}, "Archive")
		case "spam":
			_, _ = client.MoveMessages(c.Request.Context(), folder, []uint32{uint32(uid)}, "Junk")
		case "delete":
			_, _ = client.MoveToTrash(c.Request.Context(), folder, []uint32{uint32(uid)})
		}
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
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
		TargetFolder string `json:"target_folder"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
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

	if _, err := client.MoveMessages(c.Request.Context(), folder, []uint32{uint32(uid)}, strings.TrimSpace(req.TargetFolder)); err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SendMessage submits an email via SMTP for a linked mailbox.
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
		To        []string `json:"to"`
		Cc        []string `json:"cc"`
		Subject   string   `json:"subject"`
		TextBody  string   `json:"text_body"`
		HTMLBody  string   `json:"html_body"`
		InReplyTo string   `json:"in_reply_to"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	pluginID := strings.TrimSpace(c.GetHeader("X-Plugin-ID"))
	client, address, secret, err := h.dialMailbox(c.Request.Context(), pluginID, mbID)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	_ = client.Close()

	toAddrs := make([]string, 0, len(req.To))
	for _, a := range req.To {
		if trimmed := strings.TrimSpace(a); trimmed != "" {
			toAddrs = append(toAddrs, trimmed)
		}
	}
	ccAddrs := make([]string, 0, len(req.Cc))
	for _, a := range req.Cc {
		if trimmed := strings.TrimSpace(a); trimmed != "" {
			ccAddrs = append(ccAddrs, trimmed)
		}
	}
	_, err = h.Submitter.Send(c.Request.Context(), address, secret, webmail.Outgoing{
		From:      address,
		To:        toAddrs,
		Cc:        ccAddrs,
		Subject:   req.Subject,
		Text:      req.TextBody,
		HTML:      req.HTMLBody,
		InReplyTo: req.InReplyTo,
	})
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "queued"})
}
