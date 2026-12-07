package bot

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// HostHTTPRequest represents an outbound HTTP request executed by the plugin host.
type HostHTTPRequest struct {
	Method    string            `json:"method"`
	URL       string            `json:"url"`
	Headers   map[string]string `json:"headers,omitempty"`
	BodyB64   string            `json:"body_b64,omitempty"`
	TimeoutMS int               `json:"timeout_ms,omitempty"`
}

// HostHTTPResponse represents an outbound HTTP response returned by the plugin host.
type HostHTTPResponse struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers,omitempty"`
	BodyB64 string            `json:"body_b64,omitempty"`
	Error   string            `json:"error,omitempty"`
}

// HostAPICallRequest represents a call to /api/plugin/v1/* on urmail-gateway.
type HostAPICallRequest struct {
	Method  string            `json:"method"`
	Path    string            `json:"path"`
	Headers map[string]string `json:"headers,omitempty"`
	BodyB64 string            `json:"body_b64,omitempty"`
}

// HostAPICallResponse represents the response from /api/plugin/v1/*.
type HostAPICallResponse struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers,omitempty"`
	BodyB64 string            `json:"body_b64,omitempty"`
	Error   string            `json:"error,omitempty"`
}

// HostPlatform abstracts the WASM host functions (sdk/plugin-go) so that all
// plugin logic can be unit-tested natively without wasip1.
type HostPlatform interface {
	HostAPICall(ctx context.Context, req HostAPICallRequest) (HostAPICallResponse, error)
	DoHTTPRequest(ctx context.Context, req HostHTTPRequest) (HostHTTPResponse, error)
	KVGet(ctx context.Context, key string) ([]byte, bool, error)
	KVPut(ctx context.Context, key string, val []byte, ttlSeconds int64) error
	KVDelete(ctx context.Context, key string) error
	KVList(ctx context.Context, prefix string, limit int) ([]string, error)
	Log(level, msg string, fields map[string]any)
	NowUnix() int64
	RandomBytes(n int) []byte
}

// PluginConfigData mirrors the unified config_schema in manifest.json.
type PluginConfigData struct {
	BotToken              string             `json:"bot_token"`
	BotUsername           string             `json:"bot_username,omitempty"`
	Mode                  string             `json:"mode,omitempty"`
	WebhookURL            string             `json:"webhook_url,omitempty"`
	APIBaseURL            string             `json:"api_base_url,omitempty"`
	MiniAppURL            string             `json:"mini_app_url,omitempty"`
	OpsChatIDs            []int64            `json:"ops_chat_ids,omitempty"`
	AdminChatIDs          []int64            `json:"admin_chat_ids,omitempty"`
	ContentPolicy         ContentPolicy      `json:"content_policy,omitempty"`
	DefaultFilters        NotificationFilter `json:"default_filters,omitempty"`
	NotifyAnomalousLogins *bool              `json:"notify_anomalous_logins,omitempty"`
	NotifyAlerts          *bool              `json:"notify_alerts,omitempty"`
	NotifyTenantAlerts    *bool              `json:"notify_tenant_alerts,omitempty"`
}

func (c PluginConfigData) EffectiveNotifyAnomalousLogins() bool {
	if c.NotifyAnomalousLogins == nil {
		return true
	}
	return *c.NotifyAnomalousLogins
}

func (c PluginConfigData) EffectiveNotifyAlerts() bool {
	if c.NotifyAlerts != nil {
		return *c.NotifyAlerts
	}
	if c.NotifyTenantAlerts != nil {
		return *c.NotifyTenantAlerts
	}
	return true
}

// DeriveWebhookSecret deterministically derives a Telegram webhook secret_token
// from the configured bot_token when no explicit secret is provided.
func DeriveWebhookSecret(botToken string) string {
	tok := strings.TrimSpace(botToken)
	if tok == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("urmail-tg-webhook-v2:" + tok))
	return hex.EncodeToString(sum[:16])
}

func (c PluginConfigData) ToRuntimeConfig() RuntimeConfig {
	mode := normalizeMode(c.Mode)
	baseURL := strings.TrimRight(strings.TrimSpace(c.APIBaseURL), "/")
	if baseURL == "" {
		baseURL = "https://api.telegram.org"
	}
	miniApp := strings.TrimSpace(c.MiniAppURL)
	if miniApp == "" && strings.TrimSpace(c.WebhookURL) != "" {
		if u, err := url.Parse(strings.TrimSpace(c.WebhookURL)); err == nil && u.Scheme != "" && u.Host != "" {
			miniApp = u.Scheme + "://" + u.Host + "/tg-app"
		}
	}
	return RuntimeConfig{
		Configured:    strings.TrimSpace(c.BotToken) != "",
		BotToken:      strings.TrimSpace(c.BotToken),
		BotUsername:   strings.TrimSpace(c.BotUsername),
		Mode:          mode,
		WebhookURL:    strings.TrimSpace(c.WebhookURL),
		WebhookSecret: DeriveWebhookSecret(c.BotToken),
		APIBaseURL:    baseURL,
		MiniAppURL:    miniApp,
		OpsChatIDs:    append([]int64(nil), c.OpsChatIDs...),
	}
}

// HostSelfConfigResponse mirrors /api/plugin/v1/self/config.
type HostSelfConfigResponse struct {
	PluginID       string          `json:"plugin_id"`
	Enabled        bool            `json:"enabled"`
	ApprovedScopes []string        `json:"approved_scopes,omitempty"`
	ApprovedHosts  []string        `json:"approved_hosts,omitempty"`
	ContentPolicy  string          `json:"content_policy"`
	Config         json.RawMessage `json:"config"`
}

// HostAccountLink mirrors PluginAccountLink from /api/plugin/v1/links.
type HostAccountLink struct {
	ID                int64          `json:"id"`
	PluginID          string         `json:"plugin_id"`
	MailboxID         int64          `json:"mailbox_id"`
	Email             string         `json:"email,omitempty"`
	ExternalSubject   string         `json:"external_subject"`
	ExternalChatID    string         `json:"external_chat_id,omitempty"`
	DelegatedScopes   []string       `json:"delegated_scopes"`
	ContentPolicy     string         `json:"content_policy,omitempty"`
	IsActiveSelection bool           `json:"is_active_selection"`
	Preferences       map[string]any `json:"preferences,omitempty"`
	CreatedAt         time.Time      `json:"created_at"`
	RevokedAt         *time.Time     `json:"revoked_at,omitempty"`
}

// HostMailFolder mirrors PluginMailFolder from /api/plugin/v1/mailboxes/:id/folders.
type HostMailFolder struct {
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

// HostMailListResponse mirrors PluginMailListResult from /api/plugin/v1/mailboxes/:id/messages.
type HostMailListResponse struct {
	MailboxID      int64             `json:"mailbox_id,omitempty"`
	MailboxAddress string            `json:"mailbox_address,omitempty"`
	Folder         string            `json:"folder,omitempty"`
	Total          int               `json:"total"`
	HasMore        bool              `json:"has_more"`
	Messages       []HostMailSummary `json:"messages"`
}

// HostMailAddress mirrors PluginMailAddress.
type HostMailAddress struct {
	Name  string `json:"name,omitempty"`
	Email string `json:"email"`
}

// HostMailSummary mirrors PluginMailMessageSummary.
type HostMailSummary struct {
	MailboxID      int64      `json:"mailbox_id,omitempty"`
	MailboxAddress string     `json:"mailbox_address,omitempty"`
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

// HostMailDetail mirrors PluginMailMessageDetail.
type HostMailDetail struct {
	HostMailSummary
	TenantID           int64                `json:"tenant_id,omitempty"`
	FromAddresses      []HostMailAddress    `json:"from_addresses,omitempty"`
	ToAddresses        []HostMailAddress    `json:"to_addresses,omitempty"`
	CcAddresses        []HostMailAddress    `json:"cc_addresses,omitempty"`
	ReplyToAddresses   []HostMailAddress    `json:"reply_to_addresses,omitempty"`
	MessageID          string               `json:"message_id,omitempty"`
	TextBody           string               `json:"text_body,omitempty"`
	HTMLBody           string               `json:"html_body,omitempty"`
	SanitizedHTML      string               `json:"sanitized_html,omitempty"`
	HasRemoteImages    bool                 `json:"has_remote_images,omitempty"`
	RemoteImagesLoaded bool                 `json:"remote_images_loaded,omitempty"`
	Attachments        []HostAttachmentMeta `json:"attachments,omitempty"`
}

// HostAttachmentData mirrors PluginAttachmentData.
type HostAttachmentData struct {
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	DataB64     string `json:"data_b64"`
}

// HostAttachmentMeta mirrors PluginAttachmentMeta.
type HostAttachmentMeta struct {
	PartID      string `json:"part_id"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	SizeBytes   int64  `json:"size_bytes"`
}

// HostAttachmentLink mirrors PluginAttachmentLink.
type HostAttachmentLink struct {
	PartID    string    `json:"part_id"`
	Filename  string    `json:"filename"`
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expires_at"`
}

// TelegramBotInfo is returned by Telegram getMe.
type TelegramBotInfo struct {
	ID        int64  `json:"id"`
	IsBot     bool   `json:"is_bot"`
	FirstName string `json:"first_name"`
	Username  string `json:"username"`
}

// WASMTelegramClient implements TelegramClient using HostPlatform.DoHTTPRequest.
type WASMTelegramClient struct {
	mu       sync.RWMutex
	baseURL  string
	platform HostPlatform
}

// NewWASMTelegramClient creates a Telegram Bot API client backed by HostPlatform.
func NewWASMTelegramClient(baseURL string, platform HostPlatform) *WASMTelegramClient {
	b := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if b == "" {
		b = "https://api.telegram.org"
	}
	return &WASMTelegramClient{
		baseURL:  b,
		platform: platform,
	}
}

func (c *WASMTelegramClient) SetBaseURL(baseURL string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	b := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if b == "" {
		b = "https://api.telegram.org"
	}
	c.baseURL = b
}

func (c *WASMTelegramClient) currentBaseURL() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.baseURL
}

func (c *WASMTelegramClient) SendMessage(ctx context.Context, botToken string, req SendMessageRequest) error {
	payload := map[string]any{
		"chat_id":                  req.ChatID,
		"text":                     req.Text,
		"disable_web_page_preview": req.DisableLink,
	}
	if strings.TrimSpace(req.ParseMode) != "" {
		payload["parse_mode"] = strings.TrimSpace(req.ParseMode)
	}
	if len(req.Buttons) > 0 {
		payload["reply_markup"] = map[string]any{
			"inline_keyboard": req.Buttons,
		}
	}
	return c.postJSON(ctx, botToken, "sendMessage", payload, nil)
}

func (c *WASMTelegramClient) EditMessageText(ctx context.Context, botToken string, req EditMessageRequest) error {
	payload := map[string]any{
		"chat_id":                  req.ChatID,
		"message_id":               req.MessageID,
		"text":                     req.Text,
		"disable_web_page_preview": req.DisableLink,
	}
	if strings.TrimSpace(req.ParseMode) != "" {
		payload["parse_mode"] = strings.TrimSpace(req.ParseMode)
	}
	if req.Buttons != nil {
		payload["reply_markup"] = map[string]any{
			"inline_keyboard": req.Buttons,
		}
	} else {
		payload["reply_markup"] = map[string]any{
			"inline_keyboard": [][]InlineButton{},
		}
	}
	return c.postJSON(ctx, botToken, "editMessageText", payload, nil)
}

func (c *WASMTelegramClient) DeleteMessage(ctx context.Context, botToken string, chatID, messageID int64) error {
	return c.postJSON(ctx, botToken, "deleteMessage", map[string]any{
		"chat_id":    chatID,
		"message_id": messageID,
	}, nil)
}

func (c *WASMTelegramClient) SetMyCommands(ctx context.Context, botToken, languageCode string, commands []BotCommand) error {
	payload := map[string]any{"commands": commands}
	if strings.TrimSpace(languageCode) != "" {
		payload["language_code"] = strings.TrimSpace(languageCode)
	}
	return c.postJSON(ctx, botToken, "setMyCommands", payload, nil)
}

func (c *WASMTelegramClient) SetChatCommands(ctx context.Context, botToken string, chatID int64, languageCode string, commands []BotCommand) error {
	payload := map[string]any{
		"commands": commands,
		"scope": map[string]any{
			"type":    "chat",
			"chat_id": chatID,
		},
	}
	if strings.TrimSpace(languageCode) != "" {
		payload["language_code"] = strings.TrimSpace(languageCode)
	}
	return c.postJSON(ctx, botToken, "setMyCommands", payload, nil)
}

func (c *WASMTelegramClient) SetChatMenuButton(ctx context.Context, botToken, text, webAppURL string) error {
	trimmedURL := strings.TrimSpace(webAppURL)
	if trimmedURL == "" {
		return c.postJSON(ctx, botToken, "setChatMenuButton", map[string]any{
			"menu_button": map[string]any{"type": "commands"},
		}, nil)
	}
	return c.postJSON(ctx, botToken, "setChatMenuButton", map[string]any{
		"menu_button": map[string]any{
			"type":    "web_app",
			"text":    fallbackStr(text, "urMail"),
			"web_app": map[string]string{"url": trimmedURL},
		},
	}, nil)
}

func (c *WASMTelegramClient) AnswerCallbackQuery(ctx context.Context, botToken, callbackID, text string) error {
	return c.postJSON(ctx, botToken, "answerCallbackQuery", map[string]any{
		"callback_query_id": callbackID,
		"text":              text,
	}, nil)
}

func (c *WASMTelegramClient) GetUpdates(ctx context.Context, botToken string, offset int64, timeoutSec int) ([]TelegramUpdate, error) {
	q := url.Values{}
	if offset > 0 {
		q.Set("offset", strconv.FormatInt(offset, 10))
	}
	if timeoutSec > 0 {
		q.Set("timeout", strconv.Itoa(timeoutSec))
	}
	endpoint := fmt.Sprintf("%s/bot%s/getUpdates?%s", c.currentBaseURL(), botToken, q.Encode())
	timeoutMS := (timeoutSec + 5) * 1000
	if timeoutMS < 10000 {
		timeoutMS = 10000
	}
	resp, err := c.platform.DoHTTPRequest(ctx, HostHTTPRequest{
		Method:    "GET",
		URL:       endpoint,
		TimeoutMS: timeoutMS,
	})
	if err != nil {
		return nil, err
	}
	if resp.Error != "" {
		return nil, errors.New(resp.Error)
	}
	rawBody, err := base64.StdEncoding.DecodeString(resp.BodyB64)
	if err != nil {
		return nil, err
	}
	if resp.Status >= 300 {
		return nil, fmt.Errorf("telegram api getUpdates: status %d: %s", resp.Status, strings.TrimSpace(string(rawBody)))
	}
	var out struct {
		OK     bool             `json:"ok"`
		Result []TelegramUpdate `json:"result"`
	}
	if err := json.Unmarshal(rawBody, &out); err != nil {
		return nil, err
	}
	return out.Result, nil
}

// GetMe calls Telegram getMe to verify the bot token and fetch its username.
func (c *WASMTelegramClient) GetMe(ctx context.Context, botToken string) (TelegramBotInfo, error) {
	var out TelegramBotInfo
	err := c.postJSON(ctx, botToken, "getMe", map[string]any{}, &out)
	return out, err
}

// SetWebhook registers the webhook URL and secret_token with Telegram.
func (c *WASMTelegramClient) SetWebhook(ctx context.Context, botToken, webhookURL, secretToken string) error {
	payload := map[string]any{
		"url":             webhookURL,
		"allowed_updates": []string{"message", "callback_query"},
	}
	if strings.TrimSpace(secretToken) != "" {
		payload["secret_token"] = strings.TrimSpace(secretToken)
	}
	return c.postJSON(ctx, botToken, "setWebhook", payload, nil)
}

// DeleteWebhook removes any active webhook (used when switching to polling mode).
func (c *WASMTelegramClient) DeleteWebhook(ctx context.Context, botToken string) error {
	return c.postJSON(ctx, botToken, "deleteWebhook", map[string]any{"drop_pending_updates": false}, nil)
}

func (c *WASMTelegramClient) postJSON(ctx context.Context, botToken, method string, payload, out any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	endpoint := fmt.Sprintf("%s/bot%s/%s", c.currentBaseURL(), botToken, method)
	resp, err := c.platform.DoHTTPRequest(ctx, HostHTTPRequest{
		Method: "POST",
		URL:    endpoint,
		Headers: map[string]string{
			"Content-Type": "application/json",
			"Accept":       "application/json",
		},
		BodyB64:   base64.StdEncoding.EncodeToString(raw),
		TimeoutMS: 15000,
	})
	if err != nil {
		return err
	}
	if resp.Error != "" {
		return errors.New(resp.Error)
	}
	rawBody, err := base64.StdEncoding.DecodeString(resp.BodyB64)
	if err != nil {
		return err
	}
	if resp.Status >= 300 {
		return fmt.Errorf("telegram api %s: status %d: %s", method, resp.Status, strings.TrimSpace(string(rawBody)))
	}
	var envelope struct {
		OK          bool            `json:"ok"`
		Description string          `json:"description,omitempty"`
		Result      json.RawMessage `json:"result,omitempty"`
	}
	if err := json.Unmarshal(rawBody, &envelope); err != nil {
		return err
	}
	if !envelope.OK {
		return fmt.Errorf("telegram api %s: %s", method, envelope.Description)
	}
	if out != nil && len(envelope.Result) > 0 {
		return json.Unmarshal(envelope.Result, out)
	}
	return nil
}

// HostAPIBackend implements BackendClient and Mini App backend calls via /api/plugin/v1/* and Host KV.
type HostAPIBackend struct {
	platform HostPlatform
}

// NewHostAPIBackend creates a HostAPIBackend.
func NewHostAPIBackend(platform HostPlatform) *HostAPIBackend {
	return &HostAPIBackend{platform: platform}
}

const (
	kvConfigKey        = "__config__"
	kvPollOffsetKey    = "poll_offset"
	kvMiniAppSecretKey = "__miniapp_secret__"
)

func (b *HostAPIBackend) doAPI(ctx context.Context, method, path string, reqBody, respBody any) (int, error) {
	var bodyB64 string
	headers := map[string]string{"Accept": "application/json"}
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return 0, err
		}
		bodyB64 = base64.StdEncoding.EncodeToString(raw)
		headers["Content-Type"] = "application/json"
	}
	resp, err := b.platform.HostAPICall(ctx, HostAPICallRequest{
		Method:  method,
		Path:    path,
		Headers: headers,
		BodyB64: bodyB64,
	})
	if err != nil {
		return 0, err
	}
	if resp.Error != "" {
		return resp.Status, errors.New(resp.Error)
	}
	var rawResp []byte
	if resp.BodyB64 != "" {
		rawResp, err = base64.StdEncoding.DecodeString(resp.BodyB64)
		if err != nil {
			return resp.Status, err
		}
	}
	switch resp.Status {
	case 429:
		return resp.Status, ErrQuotaExceeded
	case 403:
		lower := strings.ToLower(string(rawResp))
		if strings.Contains(lower, "ops") {
			return resp.Status, ErrUnauthorizedOps
		}
		return resp.Status, ErrPolicyDenied
	case 404:
		if strings.Contains(string(rawResp), "LINK_NOT_FOUND") || strings.Contains(string(rawResp), "BINDING_NOT_FOUND") {
			return resp.Status, ErrNotBound
		}
		return resp.Status, fmt.Errorf("host api %s %s: status %d: %s", method, path, resp.Status, strings.TrimSpace(string(rawResp)))
	}
	if resp.Status >= 300 {
		return resp.Status, fmt.Errorf("host api %s %s: status %d: %s", method, path, resp.Status, strings.TrimSpace(string(rawResp)))
	}
	if respBody != nil && len(rawResp) > 0 {
		if err := json.Unmarshal(rawResp, respBody); err != nil {
			return resp.Status, err
		}
	}
	return resp.Status, nil
}

// LoadCachedConfig reads the plugin config from Host KV or falls back to /api/plugin/v1/self/config.
func (b *HostAPIBackend) LoadCachedConfig(ctx context.Context) (PluginConfigData, error) {
	if raw, ok, err := b.platform.KVGet(ctx, kvConfigKey); err == nil && ok && len(raw) > 0 {
		var cfg PluginConfigData
		if err := json.Unmarshal(raw, &cfg); err == nil {
			return cfg, nil
		}
	}
	var self HostSelfConfigResponse
	if _, err := b.doAPI(ctx, "GET", "/api/plugin/v1/self/config", nil, &self); err != nil {
		return PluginConfigData{}, err
	}
	var cfg PluginConfigData
	if len(self.Config) > 0 {
		if err := json.Unmarshal(self.Config, &cfg); err != nil {
			return PluginConfigData{}, err
		}
	}
	if cfg.ContentPolicy == "" && self.ContentPolicy != "" {
		cfg.ContentPolicy = ContentPolicy(self.ContentPolicy)
	}
	if strings.TrimSpace(cfg.MiniAppURL) == "" {
		var site struct {
			BaseURL string `json:"base_url"`
		}
		if _, siteErr := b.doAPI(ctx, "GET", "/api/plugin/v1/self/site", nil, &site); siteErr == nil {
			base := strings.TrimRight(strings.TrimSpace(site.BaseURL), "/")
			if strings.HasPrefix(base, "https://") {
				cfg.MiniAppURL = base + "/tg-app"
			}
		}
	}
	_ = b.SaveCachedConfig(ctx, cfg)
	return cfg, nil
}

// SaveCachedConfig persists PluginConfigData into Host KV for sibling WASM instances.
func (b *HostAPIBackend) SaveCachedConfig(ctx context.Context, cfg PluginConfigData) error {
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	return b.platform.KVPut(ctx, kvConfigKey, raw, 0)
}

func (b *HostAPIBackend) GetSelfContentPolicy(ctx context.Context) ContentPolicy {
	if cfg, err := b.LoadCachedConfig(ctx); err == nil && cfg.ContentPolicy != "" {
		return cfg.ContentPolicy.Effective()
	}
	var self HostSelfConfigResponse
	if _, err := b.doAPI(ctx, "GET", "/api/plugin/v1/self/config", nil, &self); err == nil && self.ContentPolicy != "" {
		return ContentPolicy(self.ContentPolicy).Effective()
	}
	return PolicyNotifyOnly
}

func (b *HostAPIBackend) GetRuntimeConfig(ctx context.Context) (RuntimeConfig, error) {
	cfg, err := b.LoadCachedConfig(ctx)
	if err != nil {
		return RuntimeConfig{}, err
	}
	return cfg.ToRuntimeConfig(), nil
}

func (b *HostAPIBackend) GetDispatchContext(ctx context.Context, _ string, _, _ string, mailboxID int64) (DispatchContext, error) {
	cfg, err := b.LoadCachedConfig(ctx)
	if err != nil {
		return DispatchContext{}, err
	}
	path := "/api/plugin/v1/links"
	if mailboxID > 0 {
		path += "?mailbox_id=" + strconv.FormatInt(mailboxID, 10)
	}
	var res struct {
		Links []HostAccountLink `json:"links"`
	}
	if _, err := b.doAPI(ctx, "GET", path, nil, &res); err != nil {
		return DispatchContext{}, err
	}
	bindings := make([]MailboxBinding, 0, len(res.Links))
	panelBindings := make([]PanelBinding, 0, len(res.Links))
	for _, link := range res.Links {
		mb := linkToMailboxBinding(link)
		bindings = append(bindings, mb)
		panelBindings = append(panelBindings, PanelBinding{
			TelegramChatID:      mb.TelegramChatID,
			TelegramUserID:      mb.TelegramUserID,
			TelegramUsername:    mb.TelegramUsername,
			Locale:              mb.Locale,
			ReceiveOpsAlerts:    containsInt64(cfg.OpsChatIDs, mb.TelegramChatID),
			ReceiveTenantAlerts: containsInt64(cfg.AdminChatIDs, mb.TelegramChatID),
		})
	}
	rc := cfg.ToRuntimeConfig()
	return DispatchContext{
		Tenant: TenantConfig{
			TenantID:              "1",
			Enabled:               true,
			ContentPolicy:         cfg.ContentPolicy.Effective(),
			AdminChatIDs:          append([]int64(nil), cfg.AdminChatIDs...),
			DefaultFilters:        cfg.DefaultFilters,
			NotifyAnomalousLogins: cfg.EffectiveNotifyAnomalousLogins(),
			NotifyTenantAlerts:    cfg.EffectiveNotifyAlerts(),
		},
		MailboxBindings: bindings,
		PanelBindings:   panelBindings,
		OpsChatIDs:      append([]int64(nil), cfg.OpsChatIDs...),
		MiniAppURL:      rc.MiniAppURL,
	}, nil
}

func (b *HostAPIBackend) PreviewBindToken(ctx context.Context, token string) (BindPreviewResult, error) {
	var res struct {
		Token           string    `json:"token"`
		MailboxID       int64     `json:"mailbox_id"`
		Email           string    `json:"email"`
		DelegatedScopes []string  `json:"delegated_scopes"`
		ExpiresAt       time.Time `json:"expires_at"`
	}
	if _, err := b.doAPI(ctx, "POST", "/api/plugin/v1/bind-tokens/preview", map[string]string{"token": token}, &res); err != nil {
		return BindPreviewResult{}, err
	}
	return BindPreviewResult{
		Kind:           "mailbox",
		TenantID:       1,
		MailboxID:      res.MailboxID,
		MailboxAddress: res.Email,
		Email:          res.Email,
		ExpiresAt:      res.ExpiresAt,
	}, nil
}

func (b *HostAPIBackend) CancelBindToken(ctx context.Context, token string) error {
	_, err := b.doAPI(ctx, "POST", "/api/plugin/v1/bind-tokens/cancel", map[string]string{"token": token}, nil)
	return err
}

func (b *HostAPIBackend) ConsumeBindToken(ctx context.Context, req BindConsumeRequest) (BindConsumeResult, error) {
	var link HostAccountLink
	payload := map[string]any{
		"token":            req.Token,
		"external_subject": strconv.FormatInt(req.TelegramUserID, 10),
		"external_chat_id": strconv.FormatInt(req.TelegramChatID, 10),
		"preferences": map[string]any{
			"telegram_username": req.TelegramUsername,
			"notify_enabled":    true,
		},
	}
	if _, err := b.doAPI(ctx, "POST", "/api/plugin/v1/bind-tokens/consume", payload, &link); err != nil {
		return BindConsumeResult{}, err
	}
	return BindConsumeResult{
		Kind:           "mailbox",
		TenantID:       "1",
		MailboxID:      link.MailboxID,
		MailboxAddress: link.Email,
	}, nil
}

func (b *HostAPIBackend) ListLinks(ctx context.Context, externalSubject string) ([]HostAccountLink, error) {
	path := "/api/plugin/v1/links"
	if strings.TrimSpace(externalSubject) != "" {
		path += "?external_subject=" + url.QueryEscape(strings.TrimSpace(externalSubject))
	}
	var res struct {
		Links []HostAccountLink `json:"links"`
	}
	if _, err := b.doAPI(ctx, "GET", path, nil, &res); err != nil {
		return nil, err
	}
	return res.Links, nil
}

func (b *HostAPIBackend) PatchLink(ctx context.Context, linkID int64, patch map[string]any) (HostAccountLink, error) {
	var out HostAccountLink
	_, err := b.doAPI(ctx, "PATCH", fmt.Sprintf("/api/plugin/v1/links/%d", linkID), patch, &out)
	return out, err
}

func (b *HostAPIBackend) DeleteLink(ctx context.Context, linkID int64) error {
	_, err := b.doAPI(ctx, "DELETE", fmt.Sprintf("/api/plugin/v1/links/%d", linkID), nil, nil)
	return err
}

func (b *HostAPIBackend) GetChatStatus(ctx context.Context, chatID int64) (ChatStatus, error) {
	cfg, _ := b.LoadCachedConfig(ctx)
	bindings, err := b.ListMailboxes(ctx, chatID)
	if err != nil {
		return ChatStatus{}, err
	}
	return ChatStatus{
		Mailboxes:     bindings,
		OpsAuthorized: containsInt64(cfg.OpsChatIDs, chatID),
	}, nil
}

func (b *HostAPIBackend) ListMailboxes(ctx context.Context, chatID int64) ([]MailboxBinding, error) {
	links, err := b.ListLinks(ctx, strconv.FormatInt(chatID, 10))
	if err != nil {
		return nil, err
	}
	out := make([]MailboxBinding, 0, len(links))
	for _, link := range links {
		out = append(out, linkToMailboxBinding(link))
	}
	return out, nil
}

func (b *HostAPIBackend) UseMailbox(ctx context.Context, req UseMailboxRequest) (MailboxBinding, error) {
	links, err := b.ListLinks(ctx, strconv.FormatInt(req.TelegramChatID, 10))
	if err != nil {
		return MailboxBinding{}, err
	}
	for _, link := range links {
		if (req.MailboxID > 0 && link.MailboxID == req.MailboxID) ||
			(req.Email != "" && strings.EqualFold(link.Email, req.Email)) {
			updated, err := b.PatchLink(ctx, link.ID, map[string]any{"is_active_selection": true})
			if err != nil {
				return MailboxBinding{}, err
			}
			return linkToMailboxBinding(updated), nil
		}
	}
	return MailboxBinding{}, ErrNotBound
}

func (b *HostAPIBackend) ToggleMailboxNotify(ctx context.Context, chatID, mailboxID int64, notifyEnabled bool) (MailboxBinding, error) {
	links, err := b.ListLinks(ctx, strconv.FormatInt(chatID, 10))
	if err != nil {
		return MailboxBinding{}, err
	}
	for _, link := range links {
		if link.MailboxID == mailboxID {
			prefs := cloneAnyMap(link.Preferences)
			prefs["notify_enabled"] = notifyEnabled
			updated, err := b.PatchLink(ctx, link.ID, map[string]any{"preferences": prefs})
			if err != nil {
				return MailboxBinding{}, err
			}
			return linkToMailboxBinding(updated), nil
		}
	}
	return MailboxBinding{}, ErrNotBound
}

func (b *HostAPIBackend) Unbind(ctx context.Context, req UnbindRequest) (UnbindResult, error) {
	links, err := b.ListLinks(ctx, strconv.FormatInt(req.TelegramChatID, 10))
	if err != nil {
		return UnbindResult{}, err
	}
	target := strings.TrimSpace(req.Target)
	var removed int
	for _, link := range links {
		if target == "" || target == "all" || strings.EqualFold(link.Email, target) || strconv.FormatInt(link.MailboxID, 10) == target {
			if err := b.DeleteLink(ctx, link.ID); err != nil {
				return UnbindResult{}, err
			}
			removed++
		}
	}
	return UnbindResult{RemovedCount: removed}, nil
}

func (b *HostAPIBackend) GetSession(ctx context.Context, chatID int64) (*ChatSession, error) {
	raw, ok, err := b.platform.KVGet(ctx, "session:"+strconv.FormatInt(chatID, 10))
	if err != nil || !ok || len(raw) == 0 {
		return nil, err
	}
	var sess ChatSession
	if err := json.Unmarshal(raw, &sess); err != nil {
		return nil, err
	}
	return &sess, nil
}

func (b *HostAPIBackend) PutSession(ctx context.Context, sess ChatSession) error {
	raw, err := json.Marshal(sess)
	if err != nil {
		return err
	}
	return b.platform.KVPut(ctx, "session:"+strconv.FormatInt(sess.TelegramChatID, 10), raw, 3600)
}

func (b *HostAPIBackend) DeleteSession(ctx context.Context, chatID int64) error {
	return b.platform.KVDelete(ctx, "session:"+strconv.FormatInt(chatID, 10))
}

func (b *HostAPIBackend) resolveActiveMailboxID(ctx context.Context, chatID, mailboxID int64) (int64, string, error) {
	bindings, err := b.ListMailboxes(ctx, chatID)
	if err != nil {
		return 0, "", err
	}
	if len(bindings) == 0 {
		return 0, "", ErrNotBound
	}
	for _, mb := range bindings {
		if mailboxID > 0 && mb.MailboxID == mailboxID {
			return mb.MailboxID, mb.MailboxAddress, nil
		}
	}
	if mailboxID == 0 {
		for _, mb := range bindings {
			if mb.IsDefault {
				return mb.MailboxID, mb.MailboxAddress, nil
			}
		}
		return bindings[0].MailboxID, bindings[0].MailboxAddress, nil
	}
	return 0, "", ErrNotBound
}

func (b *HostAPIBackend) ListInbox(ctx context.Context, chatID, mailboxID int64, unreadOnly bool, limit, offset int) (InboxPageResult, error) {
	mbID, mbAddr, err := b.resolveActiveMailboxID(ctx, chatID, mailboxID)
	if err != nil {
		return InboxPageResult{}, err
	}
	if limit <= 0 {
		limit = 5
	}
	msgs, err := b.ListMessages(ctx, mbID, "INBOX", "", limit+1, offset)
	if err != nil {
		return InboxPageResult{}, err
	}
	hasMore := len(msgs) > limit
	if hasMore {
		msgs = msgs[:limit]
	}
	items := make([]InboxMessageSummary, 0, len(msgs))
	for _, m := range msgs {
		if unreadOnly && m.Seen {
			continue
		}
		received := m.ReceivedAt
		items = append(items, InboxMessageSummary{
			UID:     uint32(m.UID),
			Subject: m.Subject,
			From:    m.From,
			Unread:  !m.Seen,
			Date:    &received,
		})
	}
	return InboxPageResult{
		MailboxID:      mbID,
		MailboxAddress: mbAddr,
		Folder:         "INBOX",
		Total:          offset + len(items),
		HasMore:        hasMore,
		Messages:       items,
	}, nil
}

func (b *HostAPIBackend) ReadMail(ctx context.Context, ref MailRef) (MailMessage, error) {
	detail, err := b.GetMessage(ctx, ref.MailboxID, ref.UID)
	if err != nil {
		return MailMessage{}, err
	}
	atts := make([]AttachmentMeta, 0, len(detail.Attachments))
	for _, a := range detail.Attachments {
		atts = append(atts, AttachmentMeta{
			Filename:  a.Filename,
			SizeBytes: a.SizeBytes,
		})
	}
	bodyText := detail.TextBody
	if bodyText == "" {
		bodyText = detail.Snippet
	}
	return MailMessage{
		TenantID:    "1",
		MailboxID:   ref.MailboxID,
		Folder:      detail.Folder,
		UID:         detail.UID,
		UIDValidity: ref.UIDValidity,
		From:        detail.From,
		To:          detail.To,
		Subject:     detail.Subject,
		BodyText:    bodyText,
		Attachments: atts,
		ReceivedAt:  detail.ReceivedAt,
	}, nil
}

func (b *HostAPIBackend) SummarizeMail(ctx context.Context, ref MailRef) (SummarizeResult, error) {
	return b.SummarizeMessage(ctx, ref.MailboxID, ref.UID, ref.Folder, "", 0)
}

func (b *HostAPIBackend) SendMail(ctx context.Context, req SendMailRequest) (SendMailResult, error) {
	return b.SendMessageRaw(ctx, req.MailboxID, map[string]any{
		"to":          req.To,
		"subject":     req.Subject,
		"text_body":   req.Body,
		"in_reply_to": req.InReplyToMsgID,
	})
}

func (b *HostAPIBackend) MailAction(ctx context.Context, action string, ref MailRef) error {
	return b.ApplyMessageActionsWithFolder(ctx, ref.MailboxID, ref.Folder, []int64{ref.UID}, []string{action})
}

// StoreApprovalToken caches the one-time approval token from auth.login_challenge.v1 in KV.
func (b *HostAPIBackend) StoreApprovalToken(ctx context.Context, challengeID, token string) error {
	if strings.TrimSpace(challengeID) == "" || strings.TrimSpace(token) == "" {
		return nil
	}
	return b.platform.KVPut(ctx, "approval_token:"+challengeID, []byte(token), 600)
}

func (b *HostAPIBackend) RespondLoginChallenge(ctx context.Context, req LoginChallengeResponse) error {
	var token string
	if raw, ok, err := b.platform.KVGet(ctx, "approval_token:"+req.ChallengeID); err == nil && ok {
		token = strings.TrimSpace(string(raw))
	}
	if token == "" {
		token = req.ChallengeID
	}
	decision := "reject"
	if req.Approved {
		decision = "approve"
	}
	_, err := b.doAPI(ctx, "POST", "/api/plugin/v1/approvals/"+url.PathEscape(req.ChallengeID)+"/respond", map[string]any{
		"token":            token,
		"external_subject": strconv.FormatInt(req.TelegramChatID, 10),
		"decision":         decision,
	}, nil)
	return err
}

func (b *HostAPIBackend) GetOpsStatus(ctx context.Context, _ int64) (OpsStatus, error) {
	m, err := b.GetOpsStatusMap(ctx)
	if err != nil {
		return OpsStatus{}, err
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return OpsStatus{}, err
	}
	var out OpsStatus
	_ = json.Unmarshal(raw, &out)
	return out, nil
}

// --- Direct /api/plugin/v1/* helpers used by MiniAppHandler & WASMPlugin ---

func (b *HostAPIBackend) ListFolders(ctx context.Context, mailboxID int64) ([]HostMailFolder, error) {
	var res struct {
		Folders []HostMailFolder `json:"folders"`
	}
	if _, err := b.doAPI(ctx, "GET", fmt.Sprintf("/api/plugin/v1/mailboxes/%d/folders", mailboxID), nil, &res); err != nil {
		return nil, err
	}
	return res.Folders, nil
}

func (b *HostAPIBackend) ListMessages(ctx context.Context, mailboxID int64, folder, query string, limit, offset int) ([]HostMailSummary, error) {
	res, err := b.ListMessagesFull(ctx, mailboxID, folder, query, false, false, limit, offset)
	if err != nil {
		return nil, err
	}
	return res.Messages, nil
}

func (b *HostAPIBackend) ListMessagesFull(ctx context.Context, mailboxID int64, folder, query string, unreadOnly, starredOnly bool, limit, offset int) (HostMailListResponse, error) {
	q := url.Values{}
	if strings.TrimSpace(folder) != "" {
		q.Set("folder", strings.TrimSpace(folder))
	}
	if strings.TrimSpace(query) != "" {
		q.Set("q", strings.TrimSpace(query))
	}
	if unreadOnly {
		q.Set("unread_only", "true")
	}
	if starredOnly {
		q.Set("starred_only", "true")
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if offset > 0 {
		q.Set("offset", strconv.Itoa(offset))
	}
	var res HostMailListResponse
	path := fmt.Sprintf("/api/plugin/v1/mailboxes/%d/messages?%s", mailboxID, q.Encode())
	if _, err := b.doAPI(ctx, "GET", path, nil, &res); err != nil {
		return HostMailListResponse{}, err
	}
	return res, nil
}

func (b *HostAPIBackend) GetMessage(ctx context.Context, mailboxID, uid int64) (HostMailDetail, error) {
	return b.GetMessageWithOpts(ctx, mailboxID, uid, nil)
}

func (b *HostAPIBackend) GetMessageWithOpts(ctx context.Context, mailboxID, uid int64, query url.Values) (HostMailDetail, error) {
	var out HostMailDetail
	path := fmt.Sprintf("/api/plugin/v1/mailboxes/%d/messages/%d", mailboxID, uid)
	if enc := query.Encode(); enc != "" {
		path += "?" + enc
	}
	_, err := b.doAPI(ctx, "GET", path, nil, &out)
	return out, err
}

func (b *HostAPIBackend) ApplyMessageActions(ctx context.Context, mailboxID, uid int64, actions []string) error {
	return b.ApplyMessageActionsWithFolder(ctx, mailboxID, "", []int64{uid}, actions)
}

func (b *HostAPIBackend) ApplyMessageActionsWithFolder(ctx context.Context, mailboxID int64, folder string, uids []int64, actions []string) error {
	_, err := b.doAPI(ctx, "POST", fmt.Sprintf("/api/plugin/v1/mailboxes/%d/messages/actions", mailboxID), map[string]any{
		"folder":  folder,
		"uids":    uids,
		"actions": actions,
	}, nil)
	return err
}

func (b *HostAPIBackend) MoveMessage(ctx context.Context, mailboxID, uid int64, targetFolder string) error {
	return b.MoveMessageWithFolder(ctx, mailboxID, uid, "", targetFolder)
}

func (b *HostAPIBackend) MoveMessageWithFolder(ctx context.Context, mailboxID, uid int64, folder, targetFolder string) error {
	_, err := b.doAPI(ctx, "POST", fmt.Sprintf("/api/plugin/v1/mailboxes/%d/messages/%d/move", mailboxID, uid), map[string]any{
		"folder":        folder,
		"target_folder": targetFolder,
	}, nil)
	return err
}

func (b *HostAPIBackend) SummarizeMessage(ctx context.Context, mailboxID, uid int64, folder, language string, maxWords int) (SummarizeResult, error) {
	req := map[string]any{}
	if strings.TrimSpace(folder) != "" {
		req["folder"] = strings.TrimSpace(folder)
	}
	if strings.TrimSpace(language) != "" {
		req["language"] = strings.TrimSpace(language)
	}
	if maxWords > 0 {
		req["max_words"] = maxWords
	}
	var out SummarizeResult
	path := fmt.Sprintf("/api/plugin/v1/mailboxes/%d/messages/%d/summarize", mailboxID, uid)
	if strings.TrimSpace(folder) != "" {
		path += "?folder=" + url.QueryEscape(strings.TrimSpace(folder))
	}
	_, err := b.doAPI(ctx, "POST", path, req, &out)
	return out, err
}

func (b *HostAPIBackend) GetAttachmentData(ctx context.Context, mailboxID, uid int64, folder, partID string) (HostAttachmentData, error) {
	q := url.Values{}
	if strings.TrimSpace(folder) != "" {
		q.Set("folder", strings.TrimSpace(folder))
	}
	path := fmt.Sprintf("/api/plugin/v1/mailboxes/%d/messages/%d/attachments/%s", mailboxID, uid, url.PathEscape(partID))
	if enc := q.Encode(); enc != "" {
		path += "?" + enc
	}
	var out HostAttachmentData
	_, err := b.doAPI(ctx, "GET", path, nil, &out)
	return out, err
}

func (b *HostAPIBackend) GetMailboxPreferences(ctx context.Context, mailboxID int64) (map[string]any, error) {
	var out map[string]any
	_, err := b.doAPI(ctx, "GET", fmt.Sprintf("/api/plugin/v1/mailboxes/%d/preferences", mailboxID), nil, &out)
	return out, err
}

func (b *HostAPIBackend) UpdateMailboxPreferences(ctx context.Context, mailboxID int64, patch map[string]any) (map[string]any, error) {
	var out map[string]any
	_, err := b.doAPI(ctx, "PATCH", fmt.Sprintf("/api/plugin/v1/mailboxes/%d/preferences", mailboxID), patch, &out)
	return out, err
}

func (b *HostAPIBackend) ListContacts(ctx context.Context, mailboxID int64, query string, limit int) ([]map[string]any, error) {
	q := url.Values{}
	if strings.TrimSpace(query) != "" {
		q.Set("q", strings.TrimSpace(query))
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	path := fmt.Sprintf("/api/plugin/v1/mailboxes/%d/contacts", mailboxID)
	if enc := q.Encode(); enc != "" {
		path += "?" + enc
	}
	var res struct {
		Contacts []map[string]any `json:"contacts"`
	}
	_, err := b.doAPI(ctx, "GET", path, nil, &res)
	return res.Contacts, err
}

func (b *HostAPIBackend) CreateAttachmentLinks(ctx context.Context, mailboxID, uid int64, partIDs []string) ([]HostAttachmentLink, error) {
	var res struct {
		Attachments []HostAttachmentLink `json:"attachments"`
	}
	_, err := b.doAPI(ctx, "POST", fmt.Sprintf("/api/plugin/v1/mailboxes/%d/attachments/links", mailboxID), map[string]any{
		"uid":      uid,
		"part_ids": partIDs,
	}, &res)
	return res.Attachments, err
}

func (b *HostAPIBackend) SendMessageRaw(ctx context.Context, mailboxID int64, payload map[string]any) (SendMailResult, error) {
	var out SendMailResult
	_, err := b.doAPI(ctx, "POST", fmt.Sprintf("/api/plugin/v1/mailboxes/%d/send", mailboxID), payload, &out)
	return out, err
}

func (b *HostAPIBackend) GetOpsStatusMap(ctx context.Context) (map[string]any, error) {
	var out map[string]any
	_, err := b.doAPI(ctx, "GET", "/api/plugin/v1/ops/status", nil, &out)
	return out, err
}

func (b *HostAPIBackend) AckEvent(ctx context.Context, deliveryID string) error {
	if strings.TrimSpace(deliveryID) == "" {
		return nil
	}
	_, err := b.doAPI(ctx, "POST", "/api/plugin/v1/events/"+url.PathEscape(deliveryID)+"/ack", nil, nil)
	return err
}

func linkToMailboxBinding(link HostAccountLink) MailboxBinding {
	chatID, _ := strconv.ParseInt(strings.TrimSpace(link.ExternalChatID), 10, 64)
	userID, _ := strconv.ParseInt(strings.TrimSpace(link.ExternalSubject), 10, 64)
	if chatID == 0 {
		chatID = userID
	}
	if userID == 0 {
		userID = chatID
	}
	mb := MailboxBinding{
		ID:             link.ID,
		TenantID:       "1",
		MailboxID:      link.MailboxID,
		MailboxAddress: link.Email,
		TelegramChatID: chatID,
		TelegramUserID: userID,
		IsDefault:      link.IsActiveSelection,
		NotifyEnabled:  true,
		ContentPolicy:  ContentPolicy(link.ContentPolicy),
	}
	if mb.MailboxAddress == "" && link.Preferences != nil {
		if v, ok := link.Preferences["mailbox_address"].(string); ok {
			mb.MailboxAddress = v
		}
	}
	if link.Preferences != nil {
		if v, ok := link.Preferences["telegram_username"].(string); ok {
			mb.TelegramUsername = v
		}
		if v, ok := link.Preferences["locale"].(string); ok {
			mb.Locale = v
		}
		if v, ok := link.Preferences["notify_enabled"].(bool); ok {
			mb.NotifyEnabled = v
		}
		if v, ok := link.Preferences["auto_summary_on_match"].(bool); ok {
			mb.AutoSummaryOnMatch = v
		}
		if fRaw, ok := link.Preferences["filters"]; ok && fRaw != nil {
			if b, err := json.Marshal(fRaw); err == nil {
				_ = json.Unmarshal(b, &mb.Filters)
			}
		}
	}
	return mb
}

func containsInt64(list []int64, target int64) bool {
	for _, v := range list {
		if v == target {
			return true
		}
	}
	return false
}

func cloneAnyMap(src map[string]any) map[string]any {
	out := make(map[string]any, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}
