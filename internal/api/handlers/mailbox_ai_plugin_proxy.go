package handlers

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"golang.org/x/net/html"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/webmail"
	plugingo "github.com/bushixiucai/urmail/sdk/plugin-go"
)

const aiPluginID = "urmail-ai"

// MailboxAIPluginProxy forwards authenticated Webmail AI requests to the
// urmail-ai WASM plugin running inside urmail-plugin-host.
type MailboxAIPluginProxy struct {
	PlatformPool   *db.Pool
	Native         *MailboxNativeHandler
	Secrets        SecretsBox
	PluginHostURL  string
	InternalSecret []byte
	ConfigPepper   string
	HTTPClient     *http.Client

	migrationMu  sync.Mutex
	migratedDone atomic.Bool
}

// RegisterNativeMailboxAIPluginProxy mounts the Webmail AI proxy routes onto group.
func RegisterNativeMailboxAIPluginProxy(group *gin.RouterGroup, proxy *MailboxAIPluginProxy) {
	if group == nil || proxy == nil {
		return
	}
	group.GET("/ai/target", proxy.Target)
	group.GET("/ai/settings", proxy.GetSettings)
	group.PUT("/ai/settings", proxy.PutSettings)
	group.POST("/ai/consent", proxy.Consent)
	group.POST("/ai/models", proxy.Models)
	group.POST("/ai/assist", proxy.Assist)
	group.GET("/ai/phishing", proxy.Phishing)

	if proxy.PlatformPool != nil {
		go func() {
			for range 6 {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				proxy.ensureMigrated(ctx)
				cancel()
				if proxy.migratedDone.Load() {
					return
				}
				time.Sleep(2 * time.Second)
			}
		}()
	}
}

func (p *MailboxAIPluginProxy) httpClient() *http.Client {
	if p.HTTPClient != nil {
		return p.HTTPClient
	}
	return &http.Client{Timeout: 65 * time.Second}
}

func (p *MailboxAIPluginProxy) pluginHostBaseURL() string {
	base := strings.TrimRight(strings.TrimSpace(p.PluginHostURL), "/")
	if base == "" {
		return "http://127.0.0.1:18082"
	}
	return base
}

func (p *MailboxAIPluginProxy) requireMailbox(c *gin.Context) (webmail.Session, bool) {
	sess, ok := middleware.GetMailboxSession(c)
	if !ok || sess.TenantID <= 0 || sess.MailboxID <= 0 {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return sess, false
	}
	return sess, true
}

func (p *MailboxAIPluginProxy) isPluginEnabled(ctx context.Context) (bool, error) {
	if p.PlatformPool == nil {
		return false, nil
	}
	ctx = isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
	var enabled bool
	err := p.PlatformPool.QueryRow(ctx,
		`SELECT enabled FROM integration.plugins WHERE id = $1`,
		aiPluginID,
	).Scan(&enabled)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return enabled, nil
}

// MigrateLegacyAISecrets converts any enc:v1: legacy AI secrets migrated by 0188
// into the urmail-ai WASM plugin's enc:v2 config and KV format.
func (p *MailboxAIPluginProxy) MigrateLegacyAISecrets(ctx context.Context) {
	if p.PlatformPool == nil || p.Secrets == nil || p.migratedDone.Load() {
		return
	}
	p.migrationMu.Lock()
	defer p.migrationMu.Unlock()
	if p.migratedDone.Load() {
		return
	}
	ctx = isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})

	platformDone := false
	var migRaw []byte
	err := p.PlatformPool.QueryRow(ctx,
		`SELECT value FROM integration.plugin_kv WHERE plugin_id = $1 AND key = '_migration:platform_config'`,
		aiPluginID,
	).Scan(&migRaw)
	if errors.Is(err, pgx.ErrNoRows) {
		platformDone = true
	} else if err == nil && len(migRaw) > 0 && p.ConfigPepper != "" {
		var legacy struct {
			Enabled                   bool     `json:"enabled"`
			Provider                  string   `json:"provider"`
			Endpoint                  string   `json:"endpoint"`
			Model                     string   `json:"model"`
			EncryptedKey              string   `json:"encrypted_key"`
			AllowPrivateEndpoint      bool     `json:"allow_private_endpoint"`
			PersonalBYOKMode          string   `json:"personal_byok_mode"`
			ApprovedBYOKEndpoints     []string `json:"approved_byok_endpoints"`
			DailyTokenLimitPerMailbox int64    `json:"daily_token_limit_per_mailbox"`
			DailyCallLimitPerMailbox  int64    `json:"daily_call_limit_per_mailbox"`
		}
		if json.Unmarshal(migRaw, &legacy) == nil {
			plainKey := legacy.EncryptedKey
			if strings.HasPrefix(plainKey, "enc:v1:") {
				if dec, decErr := p.Secrets.DecryptString(plainKey); decErr == nil {
					plainKey = dec
				} else {
					plainKey = ""
				}
			}
			cfgMap := map[string]any{
				"provider":                      legacy.Provider,
				"endpoint":                      legacy.Endpoint,
				"model":                         legacy.Model,
				"api_key":                       plainKey,
				"allow_private_endpoint":        legacy.AllowPrivateEndpoint,
				"enable_reading_assist":         true,
				"enable_writing_assist":         true,
				"enable_phishing_check":         true,
				"personal_byok_mode":            legacy.PersonalBYOKMode,
				"approved_byok_endpoints":       legacy.ApprovedBYOKEndpoints,
				"daily_call_limit_per_mailbox":  legacy.DailyCallLimitPerMailbox,
				"daily_token_limit_per_mailbox": legacy.DailyTokenLimitPerMailbox,
			}
			if plainJSON, mErr := json.Marshal(cfgMap); mErr == nil {
				if sealed, sErr := plugin.EncryptPluginConfig(p.ConfigPepper, plainJSON); sErr == nil {
					if tag, uErr := p.PlatformPool.Exec(ctx,
						`UPDATE integration.plugins
						 SET config_encrypted = $2,
						     approved_hosts = CASE WHEN array_length(approved_hosts, 1) IS NULL THEN ARRAY['*']::text[] ELSE approved_hosts END,
						     approved_by_operator = true,
						     enabled = CASE WHEN $3 THEN true ELSE enabled END,
						     updated_at = now()
						 WHERE id = $1`,
						aiPluginID, sealed, legacy.Enabled,
					); uErr == nil && tag.RowsAffected() > 0 {
						_, _ = p.PlatformPool.Exec(ctx, `SELECT pg_notify('urmail_plugin_changed', $1)`, aiPluginID)
						_, _ = p.PlatformPool.Exec(ctx,
							`DELETE FROM integration.plugin_kv WHERE plugin_id = $1 AND key = '_migration:platform_config'`,
							aiPluginID,
						)
						platformDone = true
					}
				}
			}
		}
	}

	// Also migrate any enc:v1: user_cfg:* entries.
	rows, qErr := p.PlatformPool.Query(ctx,
		`SELECT key, value FROM integration.plugin_kv WHERE plugin_id = $1 AND key LIKE 'user_cfg:%'`,
		aiPluginID,
	)
	if qErr != nil {
		return
	}
	type kvPatch struct {
		key string
		val []byte
	}
	var patches []kvPatch
	for rows.Next() {
		var k string
		var v []byte
		if scanErr := rows.Scan(&k, &v); scanErr != nil {
			continue
		}
		var obj map[string]any
		if json.Unmarshal(v, &obj) != nil || obj == nil {
			continue
		}
		if rawKey, ok := obj["api_key"].(string); ok && strings.HasPrefix(rawKey, "enc:v1:") {
			if dec, decErr := p.Secrets.DecryptString(rawKey); decErr == nil {
				obj["api_key"] = dec
				if updated, mErr := json.Marshal(obj); mErr == nil {
					patches = append(patches, kvPatch{key: k, val: updated})
				}
			}
		}
	}
	rows.Close()
	for _, patch := range patches {
		_, _ = p.PlatformPool.Exec(ctx,
			`UPDATE integration.plugin_kv SET value = $3, updated_at = now() WHERE plugin_id = $1 AND key = $2`,
			aiPluginID, patch.key, patch.val,
		)
	}
	if platformDone {
		p.migratedDone.Store(true)
	}
}

func (p *MailboxAIPluginProxy) ensureMigrated(ctx context.Context) {
	p.MigrateLegacyAISecrets(ctx)
}

// Target returns the active AI capability descriptor; when urmail-ai is disabled,
// returns enabled=false, plugin_enabled=false so Webmail hides all AI UI cleanly.
func (p *MailboxAIPluginProxy) Target(c *gin.Context) {
	sess, ok := p.requireMailbox(c)
	if !ok {
		return
	}
	p.ensureMigrated(c.Request.Context())
	enabled, err := p.isPluginEnabled(c.Request.Context())
	if err != nil || !enabled {
		c.JSON(http.StatusOK, gin.H{
			"enabled":        false,
			"plugin_enabled": false,
			"allowed":        false,
			"features": gin.H{
				"reading_assist": false,
				"writing_assist": false,
				"phishing_check": false,
			},
		})
		return
	}
	p.forward(c, sess.MailboxID, http.MethodGet, "/v1/mailbox/target", "", nil)
}

// GetSettings returns the calling mailbox's personal AI configuration.
func (p *MailboxAIPluginProxy) GetSettings(c *gin.Context) {
	sess, ok := p.requireMailbox(c)
	if !ok {
		return
	}
	p.ensureMigrated(c.Request.Context())
	if !p.requireEnabled(c) {
		return
	}
	p.forward(c, sess.MailboxID, http.MethodGet, "/v1/mailbox/settings", "", nil)
}

// PutSettings updates the calling mailbox's personal AI configuration.
func (p *MailboxAIPluginProxy) PutSettings(c *gin.Context) {
	sess, ok := p.requireMailbox(c)
	if !ok {
		return
	}
	p.ensureMigrated(c.Request.Context())
	if !p.requireEnabled(c) {
		return
	}
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, 256<<10))
	if err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	p.forward(c, sess.MailboxID, http.MethodPut, "/v1/mailbox/settings", "", raw)
}

// Consent records or revokes the calling mailbox's cloud AI privacy consent.
func (p *MailboxAIPluginProxy) Consent(c *gin.Context) {
	sess, ok := p.requireMailbox(c)
	if !ok {
		return
	}
	if !p.requireEnabled(c) {
		return
	}
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, 64<<10))
	if err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	p.forward(c, sess.MailboxID, http.MethodPost, "/v1/mailbox/consent", "", raw)
}

// Models lists available models from the active AI provider endpoint.
func (p *MailboxAIPluginProxy) Models(c *gin.Context) {
	sess, ok := p.requireMailbox(c)
	if !ok {
		return
	}
	if !p.requireEnabled(c) {
		return
	}
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, 64<<10))
	if err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	p.forward(c, sess.MailboxID, http.MethodPost, "/v1/mailbox/models", "", raw)
}

// Phishing retrieves any persisted phishing verdict for the requested message.
func (p *MailboxAIPluginProxy) Phishing(c *gin.Context) {
	sess, ok := p.requireMailbox(c)
	if !ok {
		return
	}
	if !p.requireEnabled(c) {
		return
	}
	folderEnc := strings.TrimSpace(c.Query("folder_enc"))
	folder, err := webmail.DecodeFolderName(folderEnc)
	if err != nil || folder == "" {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	q := url.Values{}
	q.Set("folder", folder)
	q.Set("uid_validity", strings.TrimSpace(c.Query("uid_validity")))
	q.Set("uid", strings.TrimSpace(c.Query("uid")))
	p.forward(c, sess.MailboxID, http.MethodGet, "/v1/mailbox/phishing", q.Encode(), nil)
}

// Assist executes an AI reading, writing, or phishing analysis operation.
func (p *MailboxAIPluginProxy) Assist(c *gin.Context) {
	sess, ok := p.requireMailbox(c)
	if !ok {
		return
	}
	p.ensureMigrated(c.Request.Context())
	if !p.requireEnabled(c) {
		return
	}

	var req struct {
		Operation    string  `json:"operation"`
		FolderEnc    string  `json:"folder_enc"`
		UID          uint32  `json:"uid"`
		UIDValidity  uint32  `json:"uid_validity"`
		Selection    *string `json:"selection"`
		Draft        string  `json:"draft"`
		Body         string  `json:"body"`
		Subject      string  `json:"subject"`
		From         string  `json:"from"`
		Instruction  string  `json:"instruction"`
		Language     string  `json:"target_language"`
		LengthLimit  int     `json:"length_limit"`
		ConsentCloud bool    `json:"consent_cloud"`
	}
	if !bindMailboxMessage(c, &req) {
		return
	}

	var decodedFolder string
	if req.UID != 0 {
		if p.Native == nil {
			authError(c, http.StatusServiceUnavailable, "AI_UNAVAILABLE")
			return
		}
		folder, msg, ok := p.readMessageContext(c, req.FolderEnc, req.UID, req.UIDValidity)
		if !ok {
			return
		}
		decodedFolder = folder
		fullBody := extractPlainEmailText(msg)
		selected := fullBody
		if req.Selection != nil {
			if strings.TrimSpace(*req.Selection) == "" {
				authError(c, http.StatusBadRequest, "AI_SELECTED_CONTENT_REQUIRED")
				return
			}
			if !strings.Contains(fullBody, *req.Selection) {
				authError(c, http.StatusConflict, "AI_SOURCE_CHANGED")
				return
			}
			selected = *req.Selection
		}
		if req.Operation == "draft_reply" || req.Operation == "polish" {
			candidateDraft := req.Draft
			if candidateDraft == "" && req.Body != "" && req.Body != fullBody && req.Body != selected && !strings.Contains(req.Body, fullBody) {
				candidateDraft = req.Body
			}
			if candidateDraft != "" && candidateDraft != fullBody && candidateDraft != selected && !strings.Contains(candidateDraft, fullBody) {
				if req.Selection == nil || !strings.Contains(fullBody, candidateDraft) {
					req.Draft = candidateDraft
				}
			}
		} else {
			req.Draft = ""
		}
		req.Subject = msg.Subject
		req.Body = selected
		if len(msg.From) > 0 {
			req.From = msg.From[0].Email
		}
	}

	payload, _ := json.Marshal(map[string]any{
		"operation":       req.Operation,
		"subject":         req.Subject,
		"body":            req.Body,
		"from":            req.From,
		"draft":           req.Draft,
		"instruction":     req.Instruction,
		"target_language": req.Language,
		"length_limit":    req.LengthLimit,
		"folder":          decodedFolder,
		"uid":             req.UID,
		"uid_validity":    req.UIDValidity,
		"consent_cloud":   req.ConsentCloud,
	})
	p.forward(c, sess.MailboxID, http.MethodPost, "/v1/mailbox/assist", "", payload)
}

func (p *MailboxAIPluginProxy) requireEnabled(c *gin.Context) bool {
	enabled, err := p.isPluginEnabled(c.Request.Context())
	if err != nil || !enabled {
		authError(c, http.StatusServiceUnavailable, "AI_DISABLED")
		return false
	}
	return true
}

func (p *MailboxAIPluginProxy) forward(c *gin.Context, mailboxID int64, method, path, query string, body []byte) {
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
	targetURL := p.pluginHostBaseURL() + "/_internal/call/" + aiPluginID

	httpReq, err := http.NewRequestWithContext(c.Request.Context(), http.MethodPost, targetURL, bytes.NewReader(reqBytes))
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "AI_UNAVAILABLE")
		return
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if len(p.InternalSecret) > 0 {
		httpReq.Header.Set("X-Internal-Secret", string(p.InternalSecret))
	}

	resp, err := p.httpClient().Do(httpReq)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "AI_UNAVAILABLE")
		return
	}
	defer func() { _ = resp.Body.Close() }()

	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		authError(c, http.StatusBadGateway, "AI_UNAVAILABLE")
		return
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		authError(c, http.StatusServiceUnavailable, "AI_UNAVAILABLE")
		return
	}

	var pluginResp plugingo.HTTPResponse
	if err := json.Unmarshal(rawResp, &pluginResp); err != nil {
		authError(c, http.StatusBadGateway, "AI_UNAVAILABLE")
		return
	}
	status := pluginResp.Status
	if status <= 0 {
		status = http.StatusOK
	}
	var respBody []byte
	if pluginResp.BodyB64 != "" {
		respBody, err = base64.StdEncoding.DecodeString(pluginResp.BodyB64)
		if err != nil {
			authError(c, http.StatusBadGateway, "AI_UNAVAILABLE")
			return
		}
	}
	c.Data(status, "application/json", respBody)
}

func (p *MailboxAIPluginProxy) readMessageContext(c *gin.Context, folderEnc string, uid, validity uint32) (string, *webmail.Message, bool) {
	folder, err := webmail.DecodeFolderName(folderEnc)
	if err != nil || uid == 0 || validity == 0 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return "", nil, false
	}
	client, _, ok := p.Native.dialIMAP(c)
	if !ok {
		return "", nil, false
	}
	defer func() { _ = client.Close() }()

	current, err := client.FolderUIDValidity(c, folder)
	if err != nil || current != validity {
		authError(c, http.StatusConflict, "AI_SOURCE_CHANGED")
		return "", nil, false
	}
	msg, err := client.GetMessage(c, folder, uid)
	if err != nil || msg == nil {
		authError(c, http.StatusNotFound, "MESSAGE_NOT_FOUND")
		return "", nil, false
	}
	if msg.UIDValidity != 0 && msg.UIDValidity != validity {
		authError(c, http.StatusConflict, "AI_SOURCE_CHANGED")
		return "", nil, false
	}
	return folder, msg, true
}

func extractPlainEmailText(msg *webmail.Message) string {
	if msg.Text != "" {
		return msg.Text
	}
	tokenizer := html.NewTokenizer(strings.NewReader(msg.HTML))
	var out strings.Builder
	skip := 0
	for {
		kind := tokenizer.Next()
		if kind == html.ErrorToken {
			break
		}
		if kind == html.StartTagToken || kind == html.EndTagToken {
			token := tokenizer.Token()
			if token.Data == "script" || token.Data == "style" {
				if kind == html.StartTagToken {
					skip++
				} else if skip > 0 {
					skip--
				}
			}
		}
		if kind == html.TextToken && skip == 0 {
			out.WriteString(tokenizer.Token().Data)
		}
	}
	return out.String()
}
