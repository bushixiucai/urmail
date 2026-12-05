package telegrambridge

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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
)

var (
	ErrInvalidInitData    = errors.New("telegrambridge: invalid telegram initData")
	ErrExpiredInitData    = errors.New("telegrambridge: expired telegram initData")
	ErrInvalidMiniAppAuth = errors.New("telegrambridge: invalid mini app session token")
)

// TelegramWebAppUser represents the signed user object inside Telegram Mini App initData.
type TelegramWebAppUser struct {
	ID           int64  `json:"id"`
	Username     string `json:"username,omitempty"`
	FirstName    string `json:"first_name,omitempty"`
	LastName     string `json:"last_name,omitempty"`
	LanguageCode string `json:"language_code,omitempty"`
}

// MiniAppClaims holds signed session claims for /api/v1/tg-app/* endpoints.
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

// AttachmentDownloadPayload holds a signed short-lived grant for downloading one attachment
// directly via Telegram WebView (openLink / downloadFile) without Bearer headers.
type AttachmentDownloadPayload struct {
	TelegramUserID int64  `json:"tg_user_id"`
	TenantID       int64  `json:"tenant_id"`
	MailboxID      int64  `json:"mailbox_id"`
	Folder         string `json:"folder"`
	UID            uint32 `json:"uid"`
	PartID         string `json:"part_id"`
	ExpiresAt      int64  `json:"exp"`
}

// DeriveMiniAppSecret derives a domain-separated HMAC key from the platform principal secret.
func DeriveMiniAppSecret(principalSecret string) string {
	p := strings.TrimSpace(principalSecret)
	if p == "" {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(p))
	_, _ = mac.Write([]byte(miniAppSecretDomain))
	return hex.EncodeToString(mac.Sum(nil))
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

// SignMiniAppToken creates a short-lived HMAC-signed bearer token for Mini App API calls.
func SignMiniAppToken(secret string, claims MiniAppClaims) (string, error) {
	if strings.TrimSpace(secret) == "" || claims.TelegramUserID <= 0 {
		return "", errors.New("telegrambridge: invalid mini app token arguments")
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

// SignBindConfirmToken signs a short-lived preview->confirm token for Mini App mailbox binding.
func SignBindConfirmToken(secret string, p BindConfirmPayload) (string, error) {
	if strings.TrimSpace(secret) == "" || p.TelegramUserID <= 0 || p.MailboxID <= 0 {
		return "", errors.New("telegrambridge: invalid bind confirm arguments")
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(raw)
	sig := signTokenPart(secret, bindConfirmDomain, payload)
	return payload + "." + sig, nil
}

// VerifyBindConfirmToken validates a Mini App bind confirm token.
func VerifyBindConfirmToken(secret, token string, now time.Time) (*BindConfirmPayload, error) {
	if strings.TrimSpace(secret) == "" {
		return nil, ErrBindTokenInvalid
	}
	payload, sig, ok := strings.Cut(strings.TrimSpace(token), ".")
	if !ok || payload == "" || sig == "" {
		return nil, ErrBindTokenInvalid
	}
	expected := signTokenPart(secret, bindConfirmDomain, payload)
	if subtle.ConstantTimeCompare([]byte(expected), []byte(sig)) != 1 {
		return nil, ErrBindTokenInvalid
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return nil, ErrBindTokenInvalid
	}
	var out BindConfirmPayload
	if err := json.Unmarshal(raw, &out); err != nil || out.TelegramUserID <= 0 || out.MailboxID <= 0 {
		return nil, ErrBindTokenInvalid
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if out.ExpiresAt <= now.Unix() {
		return nil, ErrBindTokenInvalid
	}
	return &out, nil
}

// SignAttachmentDownloadToken signs a short-lived download grant for one attachment part.
func SignAttachmentDownloadToken(secret string, p AttachmentDownloadPayload) (string, error) {
	if strings.TrimSpace(secret) == "" || p.TelegramUserID <= 0 || p.MailboxID <= 0 || p.UID == 0 || strings.TrimSpace(p.PartID) == "" {
		return "", errors.New("telegrambridge: invalid attachment download arguments")
	}
	if strings.TrimSpace(p.Folder) == "" {
		p.Folder = "INBOX"
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(raw)
	sig := signTokenPart(secret, attachmentDownloadDomain, payload)
	return payload + "." + sig, nil
}

// VerifyAttachmentDownloadToken validates a signed attachment download grant and checks expiry.
func VerifyAttachmentDownloadToken(secret, token string, now time.Time) (*AttachmentDownloadPayload, error) {
	if strings.TrimSpace(secret) == "" {
		return nil, ErrInvalidMiniAppAuth
	}
	payload, sig, ok := strings.Cut(strings.TrimSpace(token), ".")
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
	if err := json.Unmarshal(raw, &out); err != nil || out.TelegramUserID <= 0 || out.MailboxID <= 0 || out.UID == 0 || strings.TrimSpace(out.PartID) == "" {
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

func signTokenPart(secret, domain, payload string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(fmt.Sprintf("%s:%s", domain, payload)))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}
