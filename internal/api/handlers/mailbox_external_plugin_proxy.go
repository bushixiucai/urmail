package handlers

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/webmail"
	plugingo "github.com/bushixiucai/urmail/sdk/plugin-go"
)

const externalMailPluginID = "external-mail"

// MailboxExternalPluginProxy forwards authenticated Webmail external-mail
// requests to the external-mail WASM plugin running inside urmail-plugin-host.
type MailboxExternalPluginProxy struct {
	PlatformPool   *db.Pool
	PluginHostURL  string
	InternalSecret []byte
	HTTPClient     *http.Client
}

// RegisterNativeMailboxExternalPluginProxy mounts the external-mail proxy routes onto group.
func RegisterNativeMailboxExternalPluginProxy(group *gin.RouterGroup, proxy *MailboxExternalPluginProxy) {
	if group == nil || proxy == nil {
		return
	}
	group.GET("/external/status", proxy.Status)
	group.POST("/external/oauth/start", proxy.OAuthStart)
	group.POST("/external/oauth/callback", proxy.OAuthCallback)
	group.GET("/external/accounts", proxy.ListAccounts)
	group.POST("/external/accounts/test", proxy.TestAccount)
	group.POST("/external/accounts", proxy.CreateAccount)
	group.PATCH("/external/accounts/:id", proxy.UpdateAccount)
	group.DELETE("/external/accounts/:id", proxy.DeleteAccount)
	group.POST("/external/accounts/:id/sync", proxy.SyncAccount)
	group.GET("/external/accounts/:id/folders", proxy.ListFolders)
	group.GET("/external/accounts/:id/messages", proxy.ListMessages)
	group.GET("/external/accounts/:id/messages/:msg_id", proxy.GetMessage)
	group.GET("/external/accounts/:id/messages/:msg_id/attachments/:part_id", proxy.GetAttachment)
	group.POST("/external/accounts/:id/messages/read", proxy.MarkRead)
	group.POST("/external/accounts/:id/messages/star", proxy.MarkStarred)
	group.POST("/external/accounts/:id/messages/delete", proxy.DeleteMessages)
	group.POST("/external/accounts/:id/send", proxy.SendMessage)
	group.GET("/external/unified-inbox", proxy.UnifiedInbox)
}

func (p *MailboxExternalPluginProxy) httpClient() *http.Client {
	if p.HTTPClient != nil {
		return p.HTTPClient
	}
	return &http.Client{Timeout: 65 * time.Second}
}

func (p *MailboxExternalPluginProxy) pluginHostBaseURL() string {
	base := strings.TrimRight(strings.TrimSpace(p.PluginHostURL), "/")
	if base == "" {
		return "http://127.0.0.1:18082"
	}
	return base
}

func (p *MailboxExternalPluginProxy) requireMailbox(c *gin.Context) (webmail.Session, bool) {
	sess, ok := middleware.GetMailboxSession(c)
	if !ok || sess.TenantID <= 0 || sess.MailboxID <= 0 {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return sess, false
	}
	return sess, true
}

func (p *MailboxExternalPluginProxy) isPluginEnabled(ctx context.Context) (bool, error) {
	if p.PlatformPool == nil {
		return false, nil
	}
	ctx = isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
	var enabled bool
	err := p.PlatformPool.QueryRow(ctx,
		`SELECT enabled FROM integration.plugins WHERE id = $1`,
		externalMailPluginID,
	).Scan(&enabled)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return enabled, nil
}

func (p *MailboxExternalPluginProxy) requireEnabled(c *gin.Context) bool {
	enabled, err := p.isPluginEnabled(c.Request.Context())
	if err != nil || !enabled {
		authError(c, http.StatusServiceUnavailable, "EXTERNAL_MAIL_DISABLED")
		return false
	}
	return true
}

// Status returns the external-mail plugin availability and policy status.
// When the plugin is disabled it returns 200 OK with enabled=false so Webmail
// does not log 503 errors on load.
func (p *MailboxExternalPluginProxy) Status(c *gin.Context) {
	sess, ok := p.requireMailbox(c)
	if !ok {
		return
	}
	enabled, err := p.isPluginEnabled(c.Request.Context())
	if err != nil || !enabled {
		c.JSON(http.StatusOK, gin.H{
			"enabled":                  false,
			"allow_user_binding":       false,
			"max_accounts_per_mailbox": 0,
		})
		return
	}
	p.forward(c, sess.MailboxID, http.MethodGet, "/v1/external/status", "", nil)
}

// OAuthStart forwards the external mailbox OAuth initiation request to the plugin.
func (p *MailboxExternalPluginProxy) OAuthStart(c *gin.Context) {
	p.forwardWithBody(c, http.MethodPost, "/v1/external/oauth/start", "", 64<<10)
}

// OAuthCallback forwards the external mailbox OAuth callback request to the plugin.
func (p *MailboxExternalPluginProxy) OAuthCallback(c *gin.Context) {
	p.forwardWithBody(c, http.MethodPost, "/v1/external/oauth/callback", "", 64<<10)
}

// ListAccounts lists connected external mailbox accounts for the current mailbox.
func (p *MailboxExternalPluginProxy) ListAccounts(c *gin.Context) {
	p.forwardNoBody(c, http.MethodGet, "/v1/external/accounts", "")
}

// TestAccount tests IMAP/SMTP connectivity for an external mailbox account via the plugin.
func (p *MailboxExternalPluginProxy) TestAccount(c *gin.Context) {
	p.forwardWithBody(c, http.MethodPost, "/v1/external/accounts/test", "", 64<<10)
}

// CreateAccount creates a new external mailbox account connection via the plugin.
func (p *MailboxExternalPluginProxy) CreateAccount(c *gin.Context) {
	p.forwardWithBody(c, http.MethodPost, "/v1/external/accounts", "", 128<<10)
}

// UpdateAccount updates an existing external mailbox account connection via the plugin.
func (p *MailboxExternalPluginProxy) UpdateAccount(c *gin.Context) {
	id := url.PathEscape(strings.TrimSpace(c.Param("id")))
	p.forwardWithBody(c, http.MethodPatch, "/v1/external/accounts/"+id, "", 128<<10)
}

// DeleteAccount disconnects and removes an external mailbox account.
func (p *MailboxExternalPluginProxy) DeleteAccount(c *gin.Context) {
	id := url.PathEscape(strings.TrimSpace(c.Param("id")))
	p.forwardNoBody(c, http.MethodDelete, "/v1/external/accounts/"+id, "")
}

// SyncAccount triggers an immediate sync for an external mailbox account.
func (p *MailboxExternalPluginProxy) SyncAccount(c *gin.Context) {
	id := url.PathEscape(strings.TrimSpace(c.Param("id")))
	p.forwardNoBody(c, http.MethodPost, "/v1/external/accounts/"+id+"/sync", "")
}

// ListFolders lists folders for an external mailbox account.
func (p *MailboxExternalPluginProxy) ListFolders(c *gin.Context) {
	id := url.PathEscape(strings.TrimSpace(c.Param("id")))
	p.forwardNoBody(c, http.MethodGet, "/v1/external/accounts/"+id+"/folders", "")
}

// ListMessages lists messages in an external mailbox account.
func (p *MailboxExternalPluginProxy) ListMessages(c *gin.Context) {
	id := url.PathEscape(strings.TrimSpace(c.Param("id")))
	p.forwardNoBody(c, http.MethodGet, "/v1/external/accounts/"+id+"/messages", c.Request.URL.RawQuery)
}

// GetMessage retrieves a single message from an external mailbox account.
func (p *MailboxExternalPluginProxy) GetMessage(c *gin.Context) {
	id := url.PathEscape(strings.TrimSpace(c.Param("id")))
	msgID := url.PathEscape(strings.TrimSpace(c.Param("msg_id")))
	p.forwardNoBody(c, http.MethodGet, "/v1/external/accounts/"+id+"/messages/"+msgID, "")
}

// GetAttachment downloads an attachment part from an external mailbox message
// and streams raw bytes with sanitized Content-Disposition.
func (p *MailboxExternalPluginProxy) GetAttachment(c *gin.Context) {
	sess, ok := p.requireMailbox(c)
	if !ok || !p.requireEnabled(c) {
		return
	}
	id := url.PathEscape(strings.TrimSpace(c.Param("id")))
	msgID := url.PathEscape(strings.TrimSpace(c.Param("msg_id")))
	partID := url.PathEscape(strings.TrimSpace(c.Param("part_id")))
	status, respBody, ok := p.callPlugin(
		c,
		sess.MailboxID,
		http.MethodGet,
		"/v1/external/accounts/"+id+"/messages/"+msgID+"/attachments/"+partID,
		"",
		nil,
		36<<20,
	)
	if !ok {
		return
	}
	if status != http.StatusOK {
		c.Data(status, "application/json", respBody)
		return
	}
	var att struct {
		Filename    string `json:"filename"`
		ContentType string `json:"content_type"`
		ContentB64  string `json:"content_b64"`
	}
	if err := json.Unmarshal(respBody, &att); err != nil {
		authError(c, http.StatusBadGateway, "EXTERNAL_MAIL_UNAVAILABLE")
		return
	}
	rawBytes, err := base64.StdEncoding.DecodeString(att.ContentB64)
	if err != nil {
		authError(c, http.StatusBadGateway, "EXTERNAL_MAIL_UNAVAILABLE")
		return
	}
	contentType := "application/octet-stream"
	if ct, params, ctErr := mime.ParseMediaType(att.ContentType); ctErr == nil && ct != "" && !strings.ContainsAny(ct, "\r\n") {
		if formatted := mime.FormatMediaType(ct, params); formatted != "" {
			contentType = formatted
		}
	}
	c.Header("Content-Disposition", attachmentContentDisposition(att.Filename, partID))
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, contentType, rawBytes)
}

// MarkRead updates the read status of messages in an external mailbox account.
func (p *MailboxExternalPluginProxy) MarkRead(c *gin.Context) {
	id := url.PathEscape(strings.TrimSpace(c.Param("id")))
	p.forwardWithBody(c, http.MethodPost, "/v1/external/accounts/"+id+"/messages/read", "", 64<<10)
}

// MarkStarred updates the starred/flagged status of messages in an external mailbox account.
func (p *MailboxExternalPluginProxy) MarkStarred(c *gin.Context) {
	id := url.PathEscape(strings.TrimSpace(c.Param("id")))
	p.forwardWithBody(c, http.MethodPost, "/v1/external/accounts/"+id+"/messages/star", "", 64<<10)
}

// DeleteMessages deletes messages from an external mailbox account.
func (p *MailboxExternalPluginProxy) DeleteMessages(c *gin.Context) {
	id := url.PathEscape(strings.TrimSpace(c.Param("id")))
	p.forwardWithBody(c, http.MethodPost, "/v1/external/accounts/"+id+"/messages/delete", "", 64<<10)
}

// SendMessage sends an email through an external mailbox account.
func (p *MailboxExternalPluginProxy) SendMessage(c *gin.Context) {
	id := url.PathEscape(strings.TrimSpace(c.Param("id")))
	p.forwardWithBody(c, http.MethodPost, "/v1/external/accounts/"+id+"/send", "", 4<<20)
}

// UnifiedInbox returns the aggregated unified inbox across connected external accounts.
func (p *MailboxExternalPluginProxy) UnifiedInbox(c *gin.Context) {
	p.forwardNoBody(c, http.MethodGet, "/v1/external/unified-inbox", c.Request.URL.RawQuery)
}

func (p *MailboxExternalPluginProxy) forwardNoBody(c *gin.Context, method, path, query string) {
	sess, ok := p.requireMailbox(c)
	if !ok || !p.requireEnabled(c) {
		return
	}
	p.forward(c, sess.MailboxID, method, path, query, nil)
}

func (p *MailboxExternalPluginProxy) forwardWithBody(c *gin.Context, method, path, query string, maxBytes int64) {
	sess, ok := p.requireMailbox(c)
	if !ok || !p.requireEnabled(c) {
		return
	}
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, maxBytes))
	if err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	p.forward(c, sess.MailboxID, method, path, query, raw)
}

func (p *MailboxExternalPluginProxy) forward(c *gin.Context, mailboxID int64, method, path, query string, body []byte) {
	status, respBody, ok := p.callPlugin(c, mailboxID, method, path, query, body, 4<<20)
	if !ok {
		return
	}
	c.Data(status, "application/json", respBody)
}

func (p *MailboxExternalPluginProxy) callPlugin(c *gin.Context, mailboxID int64, method, path, query string, body []byte, maxRespBytes int64) (int, []byte, bool) {
	var bodyB64 string
	if len(body) > 0 {
		bodyB64 = base64.StdEncoding.EncodeToString(body)
	}
	callReq := plugingo.HTTPRequest{
		Method: method,
		Path:   path,
		Query:  query,
		Headers: map[string]string{
			"Content-Type":        "application/json",
			"X-Urmail-Mailbox-ID": strconv.FormatInt(mailboxID, 10),
		},
		BodyB64: bodyB64,
	}
	reqBytes, _ := json.Marshal(callReq)
	targetURL := p.pluginHostBaseURL() + "/_internal/call/" + externalMailPluginID

	httpReq, err := http.NewRequestWithContext(c.Request.Context(), http.MethodPost, targetURL, bytes.NewReader(reqBytes))
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "EXTERNAL_MAIL_UNAVAILABLE")
		return 0, nil, false
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if len(p.InternalSecret) > 0 {
		httpReq.Header.Set("X-Internal-Secret", string(p.InternalSecret))
	}

	resp, err := p.httpClient().Do(httpReq)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "EXTERNAL_MAIL_UNAVAILABLE")
		return 0, nil, false
	}
	defer func() { _ = resp.Body.Close() }()

	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, maxRespBytes))
	if err != nil {
		authError(c, http.StatusBadGateway, "EXTERNAL_MAIL_UNAVAILABLE")
		return 0, nil, false
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		authError(c, http.StatusServiceUnavailable, "EXTERNAL_MAIL_UNAVAILABLE")
		return 0, nil, false
	}

	var pluginResp plugingo.HTTPResponse
	if err := json.Unmarshal(rawResp, &pluginResp); err != nil {
		authError(c, http.StatusBadGateway, "EXTERNAL_MAIL_UNAVAILABLE")
		return 0, nil, false
	}
	status := pluginResp.Status
	if status <= 0 {
		status = http.StatusOK
	}
	var respBody []byte
	if pluginResp.BodyB64 != "" {
		respBody, err = base64.StdEncoding.DecodeString(pluginResp.BodyB64)
		if err != nil {
			authError(c, http.StatusBadGateway, "EXTERNAL_MAIL_UNAVAILABLE")
			return 0, nil, false
		}
	}
	return status, respBody, true
}
