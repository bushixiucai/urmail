package bot

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	initDataMaxAge           = 5 * time.Minute
	initDataMaxFutureSkew    = 60 * time.Second
	miniAppTokenPrefix       = "urmt_"
	miniAppSecretDomain      = "urmail-tg-miniapp-v1"
	bindConfirmDomain        = "urmail-tg-bind-confirm-v1"
	attachmentDownloadDomain = "urmail-tg-att-dl-v1"
	tgAppAPIPrefix           = "/tg-app/api"
)

var (
	ErrInvalidInitData    = errors.New("telegram-bot: invalid telegram initData")
	ErrExpiredInitData    = errors.New("telegram-bot: expired telegram initData")
	ErrInvalidMiniAppAuth = errors.New("telegram-bot: invalid mini app session token")
)

// TelegramWebAppUser represents the signed user object inside Telegram Mini App initData.
type TelegramWebAppUser struct {
	ID           int64  `json:"id"`
	Username     string `json:"username,omitempty"`
	FirstName    string `json:"first_name,omitempty"`
	LastName     string `json:"last_name,omitempty"`
	LanguageCode string `json:"language_code,omitempty"`
}

// MiniAppClaims holds signed session claims for /tg-app/api/* endpoints.
type MiniAppClaims struct {
	TelegramUserID   int64  `json:"tg_user_id"`
	TelegramUsername string `json:"tg_username,omitempty"`
	Locale           string `json:"locale,omitempty"`
	ExpiresAt        int64  `json:"exp"`
}

// BindConfirmPayload holds signed short-lived preview state for confirming a Mini App mailbox bind.
type BindConfirmPayload struct {
	TelegramUserID int64  `json:"tg_user_id"`
	TenantID       int64  `json:"tenant_id"`
	MailboxID      int64  `json:"mailbox_id"`
	MailboxAddress string `json:"mailbox_address"`
	ExpiresAt      int64  `json:"exp"`
}

// AttachmentDownloadPayload holds a signed short-lived grant for downloading one attachment.
type AttachmentDownloadPayload struct {
	TelegramUserID int64  `json:"tg_user_id"`
	MailboxID      int64  `json:"mailbox_id"`
	Folder         string `json:"folder,omitempty"`
	UID            int64  `json:"uid"`
	PartID         string `json:"part_id"`
	SignedURL      string `json:"signed_url,omitempty"`
	ExpiresAt      int64  `json:"exp"`
}

// VerifyInitData cryptographically verifies Telegram Mini App WebApp.initData
// using HMAC-SHA256("WebAppData", botToken) and checks auth_date freshness.
func VerifyInitData(initData, botToken string, now time.Time) (*TelegramWebAppUser, error) {
	token := strings.TrimSpace(botToken)
	if token == "" || strings.TrimSpace(initData) == "" {
		return nil, ErrInvalidInitData
	}
	vals, err := url.ParseQuery(initData)
	if err != nil {
		return nil, ErrInvalidInitData
	}
	hashHex := strings.ToLower(strings.TrimSpace(vals.Get("hash")))
	if hashHex == "" {
		return nil, ErrInvalidInitData
	}
	authDateRaw := strings.TrimSpace(vals.Get("auth_date"))
	authSec, err := strconv.ParseInt(authDateRaw, 10, 64)
	if err != nil || authSec <= 0 {
		return nil, ErrInvalidInitData
	}
	authTime := time.Unix(authSec, 0)
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if now.Sub(authTime) > initDataMaxAge || authTime.Sub(now) > initDataMaxFutureSkew {
		return nil, ErrExpiredInitData
	}

	keys := make([]string, 0, len(vals))
	for k := range vals {
		if k == "hash" {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)

	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+vals.Get(k))
	}
	dataCheckString := strings.Join(parts, "\n")

	secretMAC := hmac.New(sha256.New, []byte("WebAppData"))
	_, _ = secretMAC.Write([]byte(token))
	secretKey := secretMAC.Sum(nil)

	checkMAC := hmac.New(sha256.New, secretKey)
	_, _ = checkMAC.Write([]byte(dataCheckString))
	expectedHex := hex.EncodeToString(checkMAC.Sum(nil))

	if len(hashHex) != len(expectedHex) || subtle.ConstantTimeCompare([]byte(expectedHex), []byte(hashHex)) != 1 {
		return nil, ErrInvalidInitData
	}

	userRaw := strings.TrimSpace(vals.Get("user"))
	if userRaw == "" {
		return nil, ErrInvalidInitData
	}
	var user TelegramWebAppUser
	if err := json.Unmarshal([]byte(userRaw), &user); err != nil || user.ID <= 0 {
		return nil, ErrInvalidInitData
	}
	user.Username = strings.TrimPrefix(strings.TrimSpace(user.Username), "@")
	return &user, nil
}

func signTokenPart(secret, domain, payload string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(domain + ":" + payload))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// SignMiniAppToken creates a short-lived HMAC-signed bearer token for Mini App API calls.
func SignMiniAppToken(secret string, claims MiniAppClaims) (string, error) {
	if strings.TrimSpace(secret) == "" || claims.TelegramUserID <= 0 {
		return "", errors.New("telegram-bot: invalid mini app token arguments")
	}
	raw, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(raw)
	sig := signTokenPart(secret, miniAppSecretDomain, payload)
	return miniAppTokenPrefix + payload + "." + sig, nil
}

// VerifyMiniAppToken validates a Mini App bearer token and checks expiration.
func VerifyMiniAppToken(secret, token string, now time.Time) (*MiniAppClaims, error) {
	if strings.TrimSpace(secret) == "" {
		return nil, ErrInvalidMiniAppAuth
	}
	trimmed := strings.TrimSpace(token)
	if !strings.HasPrefix(trimmed, miniAppTokenPrefix) {
		return nil, ErrInvalidMiniAppAuth
	}
	rest := strings.TrimPrefix(trimmed, miniAppTokenPrefix)
	payload, sig, ok := strings.Cut(rest, ".")
	if !ok || payload == "" || sig == "" {
		return nil, ErrInvalidMiniAppAuth
	}
	expected := signTokenPart(secret, miniAppSecretDomain, payload)
	if subtle.ConstantTimeCompare([]byte(expected), []byte(sig)) != 1 {
		return nil, ErrInvalidMiniAppAuth
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return nil, ErrInvalidMiniAppAuth
	}
	var claims MiniAppClaims
	if err := json.Unmarshal(raw, &claims); err != nil || claims.TelegramUserID <= 0 {
		return nil, ErrInvalidMiniAppAuth
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if claims.ExpiresAt <= now.Unix() {
		return nil, ErrInvalidMiniAppAuth
	}
	return &claims, nil
}

// SignAttachmentDownloadToken signs a short-lived attachment download token.
func SignAttachmentDownloadToken(secret string, p AttachmentDownloadPayload) (string, error) {
	if strings.TrimSpace(secret) == "" || p.TelegramUserID <= 0 || p.MailboxID <= 0 {
		return "", errors.New("telegram-bot: invalid attachment download arguments")
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(raw)
	sig := signTokenPart(secret, attachmentDownloadDomain, payload)
	return "urmdl_" + payload + "." + sig, nil
}

// VerifyAttachmentDownloadToken validates a signed attachment download token.
func VerifyAttachmentDownloadToken(secret, token string, now time.Time) (*AttachmentDownloadPayload, error) {
	const prefix = "urmdl_"
	if strings.TrimSpace(secret) == "" || !strings.HasPrefix(token, prefix) {
		return nil, ErrInvalidMiniAppAuth
	}
	rest := strings.TrimPrefix(token, prefix)
	payload, sig, ok := strings.Cut(rest, ".")
	if !ok || payload == "" || sig == "" {
		return nil, ErrInvalidMiniAppAuth
	}
	expected := signTokenPart(secret, attachmentDownloadDomain, payload)
	if subtle.ConstantTimeCompare([]byte(expected), []byte(sig)) != 1 {
		return nil, ErrInvalidMiniAppAuth
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return nil, ErrInvalidMiniAppAuth
	}
	var out AttachmentDownloadPayload
	if err := json.Unmarshal(raw, &out); err != nil || out.TelegramUserID <= 0 {
		return nil, ErrInvalidMiniAppAuth
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if out.ExpiresAt <= now.Unix() {
		return nil, ErrInvalidMiniAppAuth
	}
	return &out, nil
}

// MiniAppHandler serves /tg-app/api/* endpoints inside the WASM plugin.
type MiniAppHandler struct {
	platform HostPlatform
	backend  *HostAPIBackend
	bot      *Bot
}

// NewMiniAppHandler creates a MiniAppHandler.
func NewMiniAppHandler(platform HostPlatform, backend *HostAPIBackend, b *Bot) *MiniAppHandler {
	return &MiniAppHandler{
		platform: platform,
		backend:  backend,
		bot:      b,
	}
}

func (h *MiniAppHandler) now() time.Time {
	return time.Unix(h.platform.NowUnix(), 0).UTC()
}

func (h *MiniAppHandler) ensureSecret(ctx context.Context) (string, error) {
	if raw, ok, err := h.platform.KVGet(ctx, kvMiniAppSecretKey); err == nil && ok && len(raw) >= 16 {
		return string(raw), nil
	}
	rnd := h.platform.RandomBytes(32)
	if len(rnd) == 0 {
		return "", errors.New("failed to generate miniapp secret")
	}
	secret := hex.EncodeToString(rnd)
	if err := h.platform.KVPut(ctx, kvMiniAppSecretKey, []byte(secret), 0); err != nil {
		return "", err
	}
	return secret, nil
}

// Handle routes /tg-app/api/* HTTP requests.
func (h *MiniAppHandler) Handle(ctx context.Context, req PluginHTTPRequest) PluginHTTPResponse {
	rel := strings.TrimPrefix(req.Path, tgAppAPIPrefix)
	if rel == "" {
		rel = "/"
	}

	// Unauthenticated routes: POST /auth and GET /download/:token
	if req.Method == "POST" && rel == "/auth" {
		return h.handleAuth(ctx, req)
	}
	if req.Method == "GET" && strings.HasPrefix(rel, "/download/") {
		tok := strings.TrimPrefix(rel, "/download/")
		return h.handleDownloadByToken(ctx, tok)
	}

	// Require Bearer urmt_... for all other /tg-app/api/* routes.
	claims, errResp := h.authenticate(ctx, req)
	if errResp != nil {
		return *errResp
	}

	switch {
	case req.Method == "GET" && rel == "/me":
		return h.handleMe(ctx, claims)
	case req.Method == "GET" && rel == "/ops/status":
		return h.handleOpsStatus(ctx, claims)
	case req.Method == "GET" && rel == "/messages/unified":
		return h.handleUnifiedMessages(ctx, req, claims)
	case req.Method == "POST" && rel == "/bind/preview":
		return h.handleBindPreview(ctx, req)
	case req.Method == "POST" && rel == "/bind/confirm":
		return h.handleBindConfirm(ctx, req, claims)
	case strings.HasPrefix(rel, "/bindings/"):
		idStr := strings.TrimPrefix(rel, "/bindings/")
		if req.Method == "PATCH" {
			return h.handleUpdateBinding(ctx, req, claims, idStr)
		}
		if req.Method == "DELETE" {
			return h.handleDeleteBinding(ctx, claims, idStr)
		}
	case strings.HasPrefix(rel, "/mailboxes/"):
		return h.routeMailboxSubpath(ctx, req, claims, strings.TrimPrefix(rel, "/mailboxes/"))
	}

	return jsonResp(404, map[string]string{"error": "NOT_FOUND"})
}

func (h *MiniAppHandler) authenticate(ctx context.Context, req PluginHTTPRequest) (*MiniAppClaims, *PluginHTTPResponse) {
	authHeader := headerIgnoreCase(req.Headers, "Authorization")
	if !strings.HasPrefix(strings.ToLower(authHeader), "bearer ") {
		r := jsonResp(401, map[string]string{"error": "UNAUTHORIZED"})
		return nil, &r
	}
	token := strings.TrimSpace(authHeader[len("bearer "):])
	secret, err := h.ensureSecret(ctx)
	if err != nil {
		r := jsonResp(500, map[string]string{"error": "INTERNAL_ERROR"})
		return nil, &r
	}
	claims, err := VerifyMiniAppToken(secret, token, h.now())
	if err != nil {
		r := jsonResp(401, map[string]string{"error": "UNAUTHORIZED"})
		return nil, &r
	}
	rc, err := h.backend.GetRuntimeConfig(ctx)
	if err != nil || !rc.Configured || strings.TrimSpace(rc.BotToken) == "" {
		r := jsonResp(503, map[string]string{"error": "TELEGRAM_NOT_CONFIGURED"})
		return nil, &r
	}
	return claims, nil
}

func (h *MiniAppHandler) handleAuth(ctx context.Context, req PluginHTTPRequest) PluginHTTPResponse {
	var body struct {
		InitData string `json:"init_data"`
	}
	if err := decodeJSONBody(req.BodyB64, &body); err != nil || strings.TrimSpace(body.InitData) == "" {
		return jsonResp(400, map[string]string{"error": "INVALID_PARAMS"})
	}
	rc, err := h.backend.GetRuntimeConfig(ctx)
	if err != nil || !rc.Configured || strings.TrimSpace(rc.BotToken) == "" {
		return jsonResp(503, map[string]string{"error": "TELEGRAM_NOT_CONFIGURED"})
	}
	h.bot.ApplyRuntimeConfig(rc)
	tgUser, err := VerifyInitData(body.InitData, rc.BotToken, h.now())
	if err != nil {
		return jsonResp(401, map[string]string{"error": "TELEGRAM_INIT_DATA_INVALID"})
	}
	locale := "zh-CN"
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(tgUser.LanguageCode)), "en") {
		locale = "en"
	}
	secret, err := h.ensureSecret(ctx)
	if err != nil {
		return jsonResp(500, map[string]string{"error": "INTERNAL_ERROR"})
	}
	exp := h.now().Add(30 * time.Minute)
	token, err := SignMiniAppToken(secret, MiniAppClaims{
		TelegramUserID:   tgUser.ID,
		TelegramUsername: tgUser.Username,
		Locale:           locale,
		ExpiresAt:        exp.Unix(),
	})
	if err != nil {
		return jsonResp(500, map[string]string{"error": "INTERNAL_ERROR"})
	}
	bindings, err := h.backend.ListMailboxes(ctx, tgUser.ID)
	if err != nil {
		bindings = []MailboxBinding{}
	}
	policy := h.backend.GetSelfContentPolicy(ctx)
	return jsonResp(200, map[string]any{
		"token":          token,
		"expires_at":     exp.Format(time.RFC3339),
		"telegram_user":  tgUser,
		"bot_username":   rc.BotUsername,
		"content_policy": policy,
		"bindings":       formatMiniAppBindings(bindings, policy),
		"ops_authorized": h.bot.isOpsChat(tgUser.ID),
	})
}

func (h *MiniAppHandler) ensureRuntimeConfig(ctx context.Context) {
	if rc, err := h.backend.GetRuntimeConfig(ctx); err == nil {
		h.bot.ApplyRuntimeConfig(rc)
	}
}

func formatMiniAppBinding(b MailboxBinding, fallbackPolicy ContentPolicy) map[string]any {
	tid, _ := strconv.ParseInt(strings.TrimSpace(string(b.TenantID)), 10, 64)
	if tid <= 0 {
		tid = 1
	}
	senders := b.Filters.Senders
	if senders == nil {
		senders = []string{}
	}
	folders := b.Filters.Folders
	if folders == nil {
		folders = []string{}
	}
	pol := b.ContentPolicy
	if pol == "" {
		pol = fallbackPolicy
	}
	return map[string]any{
		"id":                    b.ID,
		"tenant_id":             tid,
		"mailbox_id":            b.MailboxID,
		"mailbox_address":       b.MailboxAddress,
		"telegram_chat_id":      b.TelegramChatID,
		"telegram_username":     b.TelegramUsername,
		"locale":                b.Locale,
		"is_default":            b.IsDefault,
		"notify_enabled":        b.NotifyEnabled,
		"auto_summary_on_match": b.AutoSummaryOnMatch,
		"content_policy":        pol,
		"filters": map[string]any{
			"senders": senders,
			"folders": folders,
		},
	}
}

func formatMiniAppBindings(bindings []MailboxBinding, fallbackPolicy ContentPolicy) []map[string]any {
	out := make([]map[string]any, 0, len(bindings))
	for _, b := range bindings {
		out = append(out, formatMiniAppBinding(b, fallbackPolicy))
	}
	return out
}

func (h *MiniAppHandler) handleMe(ctx context.Context, claims *MiniAppClaims) PluginHTTPResponse {
	h.ensureRuntimeConfig(ctx)
	bindings, err := h.backend.ListMailboxes(ctx, claims.TelegramUserID)
	if err != nil {
		return jsonResp(500, map[string]string{"error": "BACKEND_ERROR"})
	}
	if bindings == nil {
		bindings = []MailboxBinding{}
	}
	policy := h.backend.GetSelfContentPolicy(ctx)
	return jsonResp(200, map[string]any{
		"telegram_user_id":  claims.TelegramUserID,
		"telegram_username": claims.TelegramUsername,
		"locale":            claims.Locale,
		"content_policy":    policy,
		"bindings":          formatMiniAppBindings(bindings, policy),
		"ops_authorized":    h.bot.isOpsChat(claims.TelegramUserID),
	})
}

func (h *MiniAppHandler) handleOpsStatus(ctx context.Context, claims *MiniAppClaims) PluginHTTPResponse {
	h.ensureRuntimeConfig(ctx)
	if !h.bot.isOpsChat(claims.TelegramUserID) {
		return jsonResp(403, map[string]string{"error": "UNAUTHORIZED_OPS"})
	}
	status, err := h.backend.GetOpsStatusMap(ctx)
	if err != nil {
		return mapBackendError(err)
	}
	if status == nil {
		status = map[string]any{}
	}
	status["checked_at"] = h.now().Format(time.RFC3339)
	return jsonResp(200, status)
}

func mapHostSummaryToMiniAppItem(mbID int64, mbAddr, fallbackFolder string, m HostMailSummary) map[string]any {
	id := mbID
	if m.MailboxID > 0 {
		id = m.MailboxID
	}
	addr := mbAddr
	if m.MailboxAddress != "" {
		addr = m.MailboxAddress
	}
	fld := m.Folder
	if fld == "" {
		fld = fallbackFolder
	}
	var dateVal any
	if m.Date != nil {
		dateVal = m.Date.UTC().Format(time.RFC3339)
	} else if !m.ReceivedAt.IsZero() {
		dateVal = m.ReceivedAt.UTC().Format(time.RFC3339)
	}
	return map[string]any{
		"mailbox_id":      id,
		"mailbox_address": addr,
		"folder":          fld,
		"uid":             m.UID,
		"uid_validity":    m.UIDValidity,
		"subject":         m.Subject,
		"from":            m.From,
		"to":              strings.Join(m.To, ", "),
		"snippet":         m.Snippet,
		"unread":          !m.Seen,
		"flagged":         m.Flagged,
		"has_attachments": m.HasAttachments,
		"date":            dateVal,
	}
}

func (h *MiniAppHandler) handleUnifiedMessages(ctx context.Context, req PluginHTTPRequest, claims *MiniAppClaims) PluginHTTPResponse {
	q, _ := url.ParseQuery(req.Query)
	folder := strings.TrimSpace(q.Get("folder"))
	if folder == "" {
		folder = "INBOX"
	}
	searchQ := strings.TrimSpace(q.Get("q"))
	unreadOnly := q.Get("unread_only") == "true" || q.Get("unread_only") == "1"
	starredOnly := q.Get("starred_only") == "true" || q.Get("starred_only") == "1"
	limit := parseIntQuery(q.Get("limit"), 25, 1, 50)
	offset := parseIntQuery(q.Get("offset"), 0, 0, 10000)

	bindings, err := h.backend.ListMailboxes(ctx, claims.TelegramUserID)
	if err != nil {
		return mapBackendError(err)
	}
	type unifiedEntry struct {
		item   map[string]any
		sortAt time.Time
		uid    int64
	}
	var all []unifiedEntry
	total := 0
	anyMore := false
	for _, mb := range bindings {
		res, err := h.backend.ListMessagesFull(ctx, mb.MailboxID, folder, searchQ, unreadOnly, starredOnly, limit+offset, 0)
		if err != nil {
			continue
		}
		total += res.Total
		if res.HasMore {
			anyMore = true
		}
		for _, m := range res.Messages {
			sortAt := m.ReceivedAt
			if m.Date != nil {
				sortAt = *m.Date
			}
			all = append(all, unifiedEntry{
				item:   mapHostSummaryToMiniAppItem(mb.MailboxID, mb.MailboxAddress, folder, m),
				sortAt: sortAt,
				uid:    m.UID,
			})
		}
	}
	sort.SliceStable(all, func(i, j int) bool {
		if !all[i].sortAt.Equal(all[j].sortAt) {
			return all[i].sortAt.After(all[j].sortAt)
		}
		return all[i].uid > all[j].uid
	})
	if offset >= len(all) {
		all = nil
	} else {
		end := offset + limit
		if end > len(all) {
			anyMore = true
			end = len(all)
		}
		all = all[offset:end]
	}
	items := make([]map[string]any, 0, len(all))
	for _, e := range all {
		items = append(items, e.item)
	}
	return jsonResp(200, map[string]any{
		"total":           total,
		"has_more":        anyMore || offset+len(items) < total,
		"mailboxes_count": len(bindings),
		"messages":        items,
	})
}

func (h *MiniAppHandler) handleBindPreview(ctx context.Context, req PluginHTTPRequest) PluginHTTPResponse {
	var body struct {
		BindToken string `json:"bind_token"`
	}
	if err := decodeJSONBody(req.BodyB64, &body); err != nil || strings.TrimSpace(body.BindToken) == "" {
		return jsonResp(400, map[string]string{"error": "INVALID_PARAMS"})
	}
	prev, err := h.backend.PreviewBindToken(ctx, strings.TrimSpace(body.BindToken))
	if err != nil {
		return jsonResp(400, map[string]string{"error": "BIND_TOKEN_INVALID"})
	}
	return jsonResp(200, map[string]any{
		"mode":            "token",
		"kind":            prev.Kind,
		"mailbox_id":      prev.MailboxID,
		"mailbox_address": prev.MailboxAddress,
		"email":           prev.Email,
		"display_name":    prev.DisplayName,
		"expires_at":      prev.ExpiresAt.Format(time.RFC3339),
	})
}

func (h *MiniAppHandler) handleBindConfirm(ctx context.Context, req PluginHTTPRequest, claims *MiniAppClaims) PluginHTTPResponse {
	var body struct {
		BindToken string `json:"bind_token"`
	}
	if err := decodeJSONBody(req.BodyB64, &body); err != nil || strings.TrimSpace(body.BindToken) == "" {
		return jsonResp(400, map[string]string{"error": "INVALID_PARAMS"})
	}
	res, err := h.backend.ConsumeBindToken(ctx, BindConsumeRequest{
		Token:            strings.TrimSpace(body.BindToken),
		TelegramChatID:   claims.TelegramUserID,
		TelegramUserID:   claims.TelegramUserID,
		TelegramUsername: claims.TelegramUsername,
	})
	if err != nil {
		return mapBackendError(err)
	}
	return jsonResp(200, res)
}

func (h *MiniAppHandler) handleUpdateBinding(ctx context.Context, req PluginHTTPRequest, claims *MiniAppClaims, idStr string) PluginHTTPResponse {
	mbID, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil || mbID <= 0 {
		return jsonResp(400, map[string]string{"error": "INVALID_MAILBOX_ID"})
	}
	var body struct {
		IsDefault          *bool               `json:"is_default"`
		NotifyEnabled      *bool               `json:"notify_enabled"`
		AutoSummaryOnMatch *bool               `json:"auto_summary_on_match"`
		Filters            *NotificationFilter `json:"filters"`
	}
	if err := decodeJSONBody(req.BodyB64, &body); err != nil {
		return jsonResp(400, map[string]string{"error": "INVALID_PARAMS"})
	}
	links, err := h.backend.ListLinks(ctx, strconv.FormatInt(claims.TelegramUserID, 10))
	if err != nil {
		return mapBackendError(err)
	}
	for _, link := range links {
		if link.MailboxID == mbID {
			patch := map[string]any{}
			if body.IsDefault != nil {
				patch["is_active_selection"] = *body.IsDefault
			}
			prefs := cloneAnyMap(link.Preferences)
			prefsChanged := false
			if body.NotifyEnabled != nil {
				prefs["notify_enabled"] = *body.NotifyEnabled
				prefsChanged = true
			}
			if body.AutoSummaryOnMatch != nil {
				prefs["auto_summary_on_match"] = *body.AutoSummaryOnMatch
				prefsChanged = true
			}
			if body.Filters != nil {
				prefs["filters"] = body.Filters
				prefsChanged = true
			}
			if prefsChanged {
				patch["preferences"] = prefs
			}
			updated, err := h.backend.PatchLink(ctx, link.ID, patch)
			if err != nil {
				return mapBackendError(err)
			}
			mb := linkToMailboxBinding(updated)
			policy := h.backend.GetSelfContentPolicy(ctx)
			return jsonResp(200, map[string]any{
				"binding": formatMiniAppBinding(mb, policy),
			})
		}
	}
	return jsonResp(404, map[string]string{"error": "BINDING_NOT_FOUND"})
}

func (h *MiniAppHandler) handleDeleteBinding(ctx context.Context, claims *MiniAppClaims, idStr string) PluginHTTPResponse {
	mbID, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil || mbID <= 0 {
		return jsonResp(400, map[string]string{"error": "INVALID_MAILBOX_ID"})
	}
	res, err := h.backend.Unbind(ctx, UnbindRequest{
		TelegramChatID: claims.TelegramUserID,
		Target:         strconv.FormatInt(mbID, 10),
	})
	if err != nil {
		return mapBackendError(err)
	}
	if res.RemovedCount == 0 {
		return jsonResp(404, map[string]string{"error": "BINDING_NOT_FOUND"})
	}
	return jsonResp(200, map[string]any{"status": "ok"})
}

func (h *MiniAppHandler) routeMailboxSubpath(ctx context.Context, req PluginHTTPRequest, claims *MiniAppClaims, sub string) PluginHTTPResponse {
	// sub is "<mailbox_id>/<rest...>"
	mbStr, rest, ok := strings.Cut(sub, "/")
	if !ok {
		return jsonResp(404, map[string]string{"error": "NOT_FOUND"})
	}
	mbID, err := strconv.ParseInt(mbStr, 10, 64)
	if err != nil || mbID <= 0 {
		return jsonResp(400, map[string]string{"error": "INVALID_MAILBOX_ID"})
	}

	// Verify the Telegram user has an active binding for this mailbox.
	links, err := h.backend.ListLinks(ctx, strconv.FormatInt(claims.TelegramUserID, 10))
	if err != nil {
		return mapBackendError(err)
	}
	var activeLink *HostAccountLink
	for i := range links {
		if links[i].MailboxID == mbID {
			activeLink = &links[i]
			break
		}
	}
	if activeLink == nil {
		return jsonResp(404, map[string]string{"error": "BINDING_NOT_FOUND"})
	}

	switch {
	case req.Method == "GET" && rest == "preferences":
		prefs, err := h.backend.GetMailboxPreferences(ctx, mbID)
		if err != nil {
			return mapBackendError(err)
		}
		return jsonResp(200, prefs)
	case req.Method == "PATCH" && rest == "preferences":
		var patch map[string]any
		if err := decodeJSONBody(req.BodyB64, &patch); err != nil {
			return jsonResp(400, map[string]string{"error": "INVALID_PARAMS"})
		}
		updated, err := h.backend.UpdateMailboxPreferences(ctx, mbID, patch)
		if err != nil {
			return mapBackendError(err)
		}
		return jsonResp(200, updated)

	case req.Method == "GET" && rest == "folders":
		folders, err := h.backend.ListFolders(ctx, mbID)
		if err != nil {
			return mapBackendError(err)
		}
		return jsonResp(200, map[string]any{"folders": folders})

	case req.Method == "GET" && rest == "messages":
		q, _ := url.ParseQuery(req.Query)
		folder := strings.TrimSpace(q.Get("folder"))
		if folder == "" {
			folder = "INBOX"
		}
		unreadOnly := q.Get("unread_only") == "true" || q.Get("unread_only") == "1"
		starredOnly := q.Get("starred_only") == "true" || q.Get("starred_only") == "1"
		res, err := h.backend.ListMessagesFull(ctx, mbID, folder, q.Get("q"), unreadOnly, starredOnly, parseIntQuery(q.Get("limit"), 25, 1, 100), parseIntQuery(q.Get("offset"), 0, 0, 10000))
		if err != nil {
			return mapBackendError(err)
		}
		mb := linkToMailboxBinding(*activeLink)
		items := make([]map[string]any, 0, len(res.Messages))
		for _, m := range res.Messages {
			items = append(items, mapHostSummaryToMiniAppItem(mb.MailboxID, mb.MailboxAddress, folder, m))
		}
		return jsonResp(200, map[string]any{
			"mailbox_id":      mb.MailboxID,
			"mailbox_address": mb.MailboxAddress,
			"folder":          folder,
			"total":           res.Total,
			"has_more":        res.HasMore,
			"messages":        items,
		})

	case req.Method == "POST" && rest == "messages/batch-action":
		var body struct {
			Folder  string   `json:"folder"`
			UIDs    []int64  `json:"uids"`
			Action  string   `json:"action"`
			Actions []string `json:"actions"`
		}
		if err := decodeJSONBody(req.BodyB64, &body); err != nil || len(body.UIDs) == 0 {
			return jsonResp(400, map[string]string{"error": "INVALID_PARAMS"})
		}
		actions := body.Actions
		if len(actions) == 0 && strings.TrimSpace(body.Action) != "" {
			actions = []string{strings.TrimSpace(body.Action)}
		}
		if len(actions) == 0 {
			return jsonResp(400, map[string]string{"error": "INVALID_PARAMS"})
		}
		if err := h.backend.ApplyMessageActionsWithFolder(ctx, mbID, body.Folder, body.UIDs, actions); err != nil {
			return mapBackendError(err)
		}
		return jsonResp(200, map[string]any{"status": "ok", "count": len(body.UIDs)})

	case req.Method == "GET" && rest == "contacts":
		q, _ := url.ParseQuery(req.Query)
		contacts, err := h.backend.ListContacts(ctx, mbID, q.Get("q"), parseIntQuery(q.Get("limit"), 20, 1, 50))
		if err != nil {
			return mapBackendError(err)
		}
		if contacts == nil {
			contacts = []map[string]any{}
		}
		return jsonResp(200, map[string]any{"contacts": contacts})

	case req.Method == "POST" && rest == "send":
		var payload map[string]any
		if err := decodeJSONBody(req.BodyB64, &payload); err != nil {
			return jsonResp(400, map[string]string{"error": "INVALID_PARAMS"})
		}
		res, err := h.backend.SendMessageRaw(ctx, mbID, payload)
		if err != nil {
			return mapBackendError(err)
		}
		return jsonResp(200, map[string]any{
			"status":     "ok",
			"message_id": res.MessageID,
		})

	case strings.HasPrefix(rest, "messages/"):
		return h.routeMessageSubpath(ctx, req, claims, mbID, strings.TrimPrefix(rest, "messages/"))
	}

	return jsonResp(404, map[string]string{"error": "NOT_FOUND"})
}

func (h *MiniAppHandler) routeMessageSubpath(ctx context.Context, req PluginHTTPRequest, claims *MiniAppClaims, mbID int64, msgRest string) PluginHTTPResponse {
	uidStr, tail, hasTail := strings.Cut(msgRest, "/")
	uid, err := strconv.ParseInt(uidStr, 10, 64)
	if err != nil || uid <= 0 {
		return jsonResp(400, map[string]string{"error": "INVALID_UID"})
	}
	if !hasTail {
		if req.Method == "GET" {
			q, _ := url.ParseQuery(req.Query)
			folder := strings.TrimSpace(q.Get("folder"))
			if folder == "" {
				folder = "INBOX"
			}
			detail, err := h.backend.GetMessageWithOpts(ctx, mbID, uid, q)
			if err != nil {
				return mapBackendError(err)
			}
			fromAddrs := detail.FromAddresses
			if len(fromAddrs) == 0 && strings.TrimSpace(detail.From) != "" {
				fromAddrs = []HostMailAddress{{Email: detail.From}}
			}
			toAddrs := detail.ToAddresses
			if len(toAddrs) == 0 && len(detail.To) > 0 {
				toAddrs = make([]HostMailAddress, 0, len(detail.To))
				for _, addr := range detail.To {
					toAddrs = append(toAddrs, HostMailAddress{Email: addr})
				}
			}
			htmlOut := detail.SanitizedHTML
			if htmlOut == "" {
				htmlOut = detail.HTMLBody
			}
			var dateVal any
			if detail.Date != nil {
				dateVal = detail.Date.UTC().Format(time.RFC3339)
			} else if !detail.ReceivedAt.IsZero() {
				dateVal = detail.ReceivedAt.UTC().Format(time.RFC3339)
			}
			return jsonResp(200, map[string]any{
				"tenant_id":            1,
				"mailbox_id":           mbID,
				"folder":               folder,
				"uid":                  detail.UID,
				"uid_validity":         detail.UIDValidity,
				"subject":              detail.Subject,
				"from":                 fromAddrs,
				"to":                   toAddrs,
				"cc":                   detail.CcAddresses,
				"reply_to":             detail.ReplyToAddresses,
				"date":                 dateVal,
				"message_id":           detail.MessageID,
				"text":                 detail.TextBody,
				"html":                 htmlOut,
				"has_remote_images":    detail.HasRemoteImages,
				"remote_images_loaded": detail.RemoteImagesLoaded,
				"unread":               !detail.Seen,
				"flagged":              detail.Flagged,
				"attachments":          detail.Attachments,
			})
		}
		return jsonResp(404, map[string]string{"error": "NOT_FOUND"})
	}

	switch {
	case req.Method == "POST" && tail == "summarize":
		q, _ := url.ParseQuery(req.Query)
		folder := strings.TrimSpace(q.Get("folder"))
		if folder == "" {
			folder = "INBOX"
		}
		var body struct {
			Language string `json:"language"`
			MaxWords int    `json:"max_words"`
		}
		_ = decodeJSONBody(req.BodyB64, &body)
		if body.Language == "" {
			body.Language = claims.Locale
		}
		res, err := h.backend.SummarizeMessage(ctx, mbID, uid, folder, body.Language, body.MaxWords)
		if err != nil {
			return mapBackendError(err)
		}
		return jsonResp(200, map[string]any{
			"summary":      res.Summary,
			"summary_text": res.Summary,
		})

	case req.Method == "POST" && tail == "action":
		var body struct {
			Folder  string   `json:"folder"`
			Action  string   `json:"action"`
			Actions []string `json:"actions"`
		}
		if err := decodeJSONBody(req.BodyB64, &body); err != nil {
			return jsonResp(400, map[string]string{"error": "INVALID_PARAMS"})
		}
		actions := body.Actions
		if len(actions) == 0 && strings.TrimSpace(body.Action) != "" {
			actions = []string{strings.TrimSpace(body.Action)}
		}
		if len(actions) == 0 {
			return jsonResp(400, map[string]string{"error": "INVALID_PARAMS"})
		}
		if err := h.backend.ApplyMessageActionsWithFolder(ctx, mbID, body.Folder, []int64{uid}, actions); err != nil {
			return mapBackendError(err)
		}
		return jsonResp(200, map[string]any{"status": "ok"})

	case req.Method == "POST" && tail == "move":
		var body struct {
			Folder       string `json:"folder"`
			TargetFolder string `json:"target_folder"`
		}
		if err := decodeJSONBody(req.BodyB64, &body); err != nil || strings.TrimSpace(body.TargetFolder) == "" {
			return jsonResp(400, map[string]string{"error": "INVALID_PARAMS"})
		}
		if err := h.backend.MoveMessageWithFolder(ctx, mbID, uid, body.Folder, strings.TrimSpace(body.TargetFolder)); err != nil {
			return mapBackendError(err)
		}
		return jsonResp(200, map[string]any{"status": "ok"})

	case req.Method == "POST" && strings.HasPrefix(tail, "attachments/") && strings.HasSuffix(tail, "/link"):
		q, _ := url.ParseQuery(req.Query)
		folder := strings.TrimSpace(q.Get("folder"))
		if folder == "" {
			folder = "INBOX"
		}
		partID := strings.TrimSuffix(strings.TrimPrefix(tail, "attachments/"), "/link")
		secret, err := h.ensureSecret(ctx)
		if err != nil {
			return jsonResp(500, map[string]string{"error": "INTERNAL_ERROR"})
		}
		exp := h.now().Add(5 * time.Minute)
		dlTok, err := SignAttachmentDownloadToken(secret, AttachmentDownloadPayload{
			TelegramUserID: claims.TelegramUserID,
			MailboxID:      mbID,
			Folder:         folder,
			UID:            uid,
			PartID:         partID,
			ExpiresAt:      exp.Unix(),
		})
		if err != nil {
			return jsonResp(500, map[string]string{"error": "INTERNAL_ERROR"})
		}
		return jsonResp(200, map[string]any{
			"url":        tgAppAPIPrefix + "/download/" + url.PathEscape(dlTok),
			"expires_at": exp.Format(time.RFC3339),
		})
	}

	return jsonResp(404, map[string]string{"error": "NOT_FOUND"})
}

func (h *MiniAppHandler) handleDownloadByToken(ctx context.Context, rawToken string) PluginHTTPResponse {
	tok, err := url.PathUnescape(rawToken)
	if err != nil {
		return jsonResp(400, map[string]string{"error": "INVALID_TOKEN"})
	}
	secret, err := h.ensureSecret(ctx)
	if err != nil {
		return jsonResp(500, map[string]string{"error": "INTERNAL_ERROR"})
	}
	payload, err := VerifyAttachmentDownloadToken(secret, tok, h.now())
	if err != nil {
		return jsonResp(401, map[string]string{"error": "INVALID_TOKEN"})
	}
	att, err := h.backend.GetAttachmentData(ctx, payload.MailboxID, payload.UID, payload.Folder, payload.PartID)
	if err != nil || att.DataB64 == "" {
		return jsonResp(404, map[string]string{"error": "ATTACHMENT_NOT_FOUND"})
	}
	filename := strings.TrimSpace(att.Filename)
	if filename == "" {
		filename = "attachment.bin"
	}
	ct := strings.TrimSpace(att.ContentType)
	if ct == "" {
		ct = "application/octet-stream"
	}
	return PluginHTTPResponse{
		Status: 200,
		Headers: map[string]string{
			"Content-Type":            ct,
			"Content-Disposition":     `attachment; filename*=UTF-8''` + url.PathEscape(filename),
			"Content-Security-Policy": "default-src 'none'; sandbox",
			"X-Content-Type-Options":  "nosniff",
			"Cache-Control":           "no-store",
		},
		BodyB64: att.DataB64,
	}
}

func mapBackendError(err error) PluginHTTPResponse {
	switch {
	case errors.Is(err, ErrNotBound):
		return jsonResp(404, map[string]string{"error": "BINDING_NOT_FOUND"})
	case errors.Is(err, ErrPolicyDenied):
		return jsonResp(403, map[string]string{"error": "POLICY_DENIED"})
	case errors.Is(err, ErrUnauthorizedOps):
		return jsonResp(403, map[string]string{"error": "UNAUTHORIZED_OPS"})
	case errors.Is(err, ErrQuotaExceeded):
		return jsonResp(429, map[string]string{"error": "AI_QUOTA_EXCEEDED"})
	default:
		return jsonResp(502, map[string]string{"error": err.Error()})
	}
}

func decodeJSONBody(bodyB64 string, dst any) error {
	if strings.TrimSpace(bodyB64) == "" {
		return errors.New("empty body")
	}
	raw, err := base64.StdEncoding.DecodeString(bodyB64)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, dst)
}

func jsonResp(status int, v any) PluginHTTPResponse {
	raw, _ := json.Marshal(v)
	return PluginHTTPResponse{
		Status: status,
		Headers: map[string]string{
			"Content-Type": "application/json",
		},
		BodyB64: base64.StdEncoding.EncodeToString(raw),
	}
}

func headerIgnoreCase(headers map[string]string, key string) string {
	for k, v := range headers {
		if strings.EqualFold(k, key) {
			return v
		}
	}
	return ""
}

func parseIntQuery(raw string, def, minVal, maxVal int) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return def
	}
	if n < minVal {
		return minVal
	}
	if n > maxVal {
		return maxVal
	}
	return n
}
