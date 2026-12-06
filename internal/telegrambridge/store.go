package telegrambridge

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
)

const (
	TelegramPluginID = "telegram-bot"

	BindTokenTTL     = 5 * time.Minute
	ChatSessionTTL   = 15 * time.Minute
	PushChallengeTTL = 60 * time.Second

	ContentPolicyNotifyOnly = "notify_only"
	ContentPolicySummary    = "summary"
	ContentPolicyFullBody   = "full_body"
	ContentPolicyAllowSend  = "allow_send"
)

var (
	ErrBindTokenInvalid     = errors.New("telegrambridge: bind token invalid or expired")
	ErrBindingNotFound      = errors.New("telegrambridge: binding not found")
	ErrChallengeNotFound    = errors.New("telegrambridge: push challenge not found")
	ErrChallengeExpired     = errors.New("telegrambridge: push challenge expired")
	ErrChallengeAlreadyUsed = errors.New("telegrambridge: push challenge already decided")
	ErrChallengeForbidden   = errors.New("telegrambridge: chat not authorized for challenge")
)

// SecretsBox seals and unseals mailbox app password secrets stored in PG.
type SecretsBox interface {
	EncryptString(plain string) (string, error)
	DecryptString(value string) (string, error)
}

// Store provides PostgreSQL persistence for the Telegram bridge.
type Store struct {
	AppPool      *db.Pool
	PlatformPool *db.Pool
	Pepper       string
	Secrets      SecretsBox
	Now          func() time.Time
}

func (s *Store) now() time.Time {
	if s != nil && s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Store) platformTx(ctx context.Context) (pgx.Tx, error) {
	if s == nil || s.PlatformPool == nil {
		return nil, errors.New("telegrambridge: platform pool unavailable")
	}
	ctx = isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
	return s.PlatformPool.PlatformTx(ctx)
}

func (s *Store) tenantTx(ctx context.Context, tenantID int64) (pgx.Tx, error) {
	if s == nil {
		return nil, errors.New("telegrambridge: store is nil")
	}
	if tenantID <= 0 {
		return nil, db.ErrNoTenant
	}
	if s.AppPool != nil {
		return s.AppPool.TenantTx(ctx, tenantID)
	}
	if s.PlatformPool != nil {
		return s.PlatformPool.TenantTx(ctx, tenantID)
	}
	return nil, errors.New("telegrambridge: tenant pool unavailable")
}

// RuntimeConfig holds the decrypted platform-wide Telegram Bot configuration.
type RuntimeConfig struct {
	Enabled     bool    `json:"enabled"`
	BotToken    string  `json:"bot_token"`
	BotUsername string  `json:"bot_username"`
	Mode        string  `json:"mode"`
	WebhookURL  string  `json:"webhook_url"`
	APIBaseURL  string  `json:"api_base_url"`
	MiniAppURL  string  `json:"mini_app_url,omitempty"`
	OpsChatIDs  []int64 `json:"ops_chat_ids"`
}

// BindTokenPreview describes an unconsumed bind token for user confirmation.
type BindTokenPreview struct {
	Kind           string    `json:"kind"`
	TenantID       int64     `json:"tenant_id"`
	UserID         int64     `json:"user_id,omitempty"`
	Email          string    `json:"email,omitempty"`
	DisplayName    string    `json:"display_name,omitempty"`
	MailboxID      int64     `json:"mailbox_id,omitempty"`
	MailboxAddress string    `json:"mailbox_address,omitempty"`
	Locale         string    `json:"locale"`
	ExpiresAt      time.Time `json:"expires_at"`
}

// PanelBinding links one panel user to one Telegram chat for Push MFA & alerts.
type PanelBinding struct {
	ID                  int64     `json:"id"`
	UserID              int64     `json:"user_id"`
	Email               string    `json:"email,omitempty"`
	DisplayName         string    `json:"display_name,omitempty"`
	TelegramChatID      int64     `json:"telegram_chat_id"`
	TelegramUserID      int64     `json:"telegram_user_id"`
	TelegramUsername    string    `json:"telegram_username"`
	Locale              string    `json:"locale"`
	ReceiveOpsAlerts    bool      `json:"receive_ops_alerts"`
	ReceiveTenantAlerts bool      `json:"receive_tenant_alerts"`
	CreatedAt           time.Time `json:"created_at"`
	UpdatedAt           time.Time `json:"updated_at"`
}

// MailboxFilters configures per-binding notification filtering.
type MailboxFilters struct {
	Senders []string `json:"senders"`
	Folders []string `json:"folders"`
}

// MailboxBinding links one Telegram chat to one mailbox in a tenant.
type MailboxBinding struct {
	ID                 int64          `json:"id"`
	TenantID           int64          `json:"tenant_id"`
	MailboxID          int64          `json:"mailbox_id"`
	MailboxAddress     string         `json:"mailbox_address"`
	TelegramChatID     int64          `json:"telegram_chat_id"`
	TelegramUserID     int64          `json:"telegram_user_id"`
	TelegramUsername   string         `json:"telegram_username"`
	Locale             string         `json:"locale"`
	IsDefault          bool           `json:"is_default"`
	AppPasswordID      *int64         `json:"app_password_id,omitempty"`
	SealedMailSecret   string         `json:"-"`
	NotifyEnabled      bool           `json:"notify_enabled"`
	Filters            MailboxFilters `json:"filters"`
	AutoSummaryOnMatch bool           `json:"auto_summary_on_match"`
	ContentPolicy      string         `json:"content_policy"`
	CreatedAt          time.Time      `json:"created_at"`
	UpdatedAt          time.Time      `json:"updated_at"`
}

// ChatSession stores conversational reply/compose state for a Telegram chat.
type ChatSession struct {
	TelegramChatID   int64     `json:"telegram_chat_id"`
	Mode             string    `json:"mode"`
	TenantID         int64     `json:"tenant_id"`
	MailboxID        int64     `json:"mailbox_id"`
	ReplyFolder      string    `json:"reply_folder"`
	ReplyUID         int64     `json:"reply_uid"`
	ReplyUIDValidity int64     `json:"reply_uid_validity"`
	ReplyToAddress   string    `json:"reply_to_address"`
	ReplySubject     string    `json:"reply_subject"`
	ExpiresAt        time.Time `json:"expires_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

// UIDWatermark tracks the last seen IMAP UID per (tenant_id, mailbox_id, folder).
type UIDWatermark struct {
	TenantID    int64     `json:"tenant_id"`
	MailboxID   int64     `json:"mailbox_id"`
	Folder      string    `json:"folder"`
	UIDValidity int64     `json:"uid_validity"`
	LastUID     int64     `json:"last_uid"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// PushChallenge represents a 60s Push MFA or Step-Up approval request.
type PushChallenge struct {
	ChallengeID     string     `json:"challenge_id"`
	Purpose         string     `json:"purpose"`
	UserID          int64      `json:"user_id"`
	MFAPendingToken string     `json:"-"`
	OriginHost      string     `json:"origin_host"`
	RequestIP       string     `json:"request_ip"`
	UserAgent       string     `json:"user_agent"`
	Status          string     `json:"status"`
	ExpiresAt       time.Time  `json:"expires_at"`
	DecidedAt       *time.Time `json:"decided_at,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
}

// TenantPolicy holds tenant-level Telegram plugin policy from integration.tenant_plugins.
type TenantPolicy struct {
	ContentPolicy         string         `json:"content_policy"`
	AdminChatIDs          []int64        `json:"admin_chat_ids"`
	NotifyAnomalousLogins bool           `json:"notify_anomalous_logins"`
	NotifyTenantAlerts    bool           `json:"notify_tenant_alerts"`
	DefaultFilters        MailboxFilters `json:"default_filters"`
}

// DispatchContext merges platform ops chats and per-tenant admin chats/policies.
type DispatchContext struct {
	OpsChatIDs       []int64                `json:"ops_chat_ids"`
	TenantAdminChats map[int64][]int64      `json:"tenant_admin_chats"`
	TenantPolicies   map[int64]TenantPolicy `json:"tenant_policies"`
}

func randomHex(nBytes int) (string, error) {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(raw)))
	return hex.EncodeToString(sum[:])
}

// GetRuntimeConfig loads and decrypts the platform-wide telegram-bot configuration.
func (s *Store) GetRuntimeConfig(ctx context.Context) (RuntimeConfig, error) {
	out := RuntimeConfig{
		Mode:       "webhook",
		APIBaseURL: "https://api.telegram.org",
		OpsChatIDs: []int64{},
	}
	tx, err := s.platformTx(ctx)
	if err != nil {
		return out, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var enabled bool
	var encrypted string
	err = tx.QueryRow(ctx,
		`SELECT enabled, COALESCE(platform_config_encrypted, '')
		 FROM integration.plugins
		 WHERE id = $1`,
		TelegramPluginID,
	).Scan(&enabled, &encrypted)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	out.Enabled = enabled

	cfg, err := DecryptPlatformConfig(encrypted, s.Pepper)
	if err != nil {
		return out, err
	}
	if v, ok := cfg["bot_token"].(string); ok {
		out.BotToken = strings.TrimSpace(v)
	}
	if v, ok := cfg["bot_username"].(string); ok {
		out.BotUsername = strings.TrimPrefix(strings.TrimSpace(v), "@")
	}
	if v, ok := cfg["mode"].(string); ok && (v == "webhook" || v == "polling") {
		out.Mode = v
	}
	if v, ok := cfg["webhook_url"].(string); ok {
		out.WebhookURL = strings.TrimSpace(v)
	}
	if v, ok := cfg["api_base_url"].(string); ok && strings.TrimSpace(v) != "" {
		out.APIBaseURL = strings.TrimRight(strings.TrimSpace(v), "/")
	}
	if v, ok := cfg["mini_app_url"].(string); ok && strings.TrimSpace(v) != "" {
		out.MiniAppURL = strings.TrimSpace(v)
	} else if host := strings.TrimSpace(os.Getenv("URMAIL_MYHOSTNAME")); host != "" {
		out.MiniAppURL = "https://" + strings.TrimRight(host, "/") + "/tg-app"
	}
	out.OpsChatIDs = parseInt64Slice(cfg["ops_chat_ids"])
	return out, nil
}

func parseInt64Slice(raw any) []int64 {
	res := []int64{}
	arr, ok := raw.([]any)
	if !ok {
		return res
	}
	seen := make(map[int64]struct{}, len(arr))
	for _, item := range arr {
		var id int64
		switch v := item.(type) {
		case float64:
			id = int64(v)
		case int64:
			id = v
		case int:
			id = int64(v)
		case json.Number:
			if n, err := v.Int64(); err == nil {
				id = n
			}
		}
		if id != 0 {
			if _, exists := seen[id]; !exists {
				seen[id] = struct{}{}
				res = append(res, id)
			}
		}
	}
	return res
}

// CreateBindToken creates a one-time 5-minute Deep Link bind token.
func (s *Store) CreateBindToken(ctx context.Context, kind string, tenantID, userID, mailboxID int64, mailboxAddress string, appPasswordID *int64, sealedSecret, locale string) (string, time.Time, error) {
	if kind != "panel" && kind != "mailbox" {
		return "", time.Time{}, fmt.Errorf("telegrambridge: invalid bind token kind %q", kind)
	}
	raw, err := randomHex(24)
	if err != nil {
		return "", time.Time{}, err
	}
	if strings.TrimSpace(locale) == "" {
		locale = "zh-CN"
	}
	exp := s.now().Add(BindTokenTTL)
	tx, err := s.platformTx(ctx)
	if err != nil {
		return "", time.Time{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var appPW pgtype.Int8
	if appPasswordID != nil && *appPasswordID > 0 {
		appPW = pgtype.Int8{Int64: *appPasswordID, Valid: true}
	}
	_, err = tx.Exec(ctx,
		`DELETE FROM integration.telegram_bind_tokens WHERE expires_at < now()`,
	)
	if err != nil {
		return "", time.Time{}, err
	}
	_, err = tx.Exec(ctx,
		`INSERT INTO integration.telegram_bind_tokens
		 (token_hash, kind, tenant_id, user_id, mailbox_id, mailbox_address, app_password_id, sealed_mail_secret, locale, expires_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		hashToken(raw), kind, tenantID, userID, mailboxID, mailboxAddress, appPW, sealedSecret, locale, exp,
	)
	if err != nil {
		return "", time.Time{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", time.Time{}, err
	}
	return raw, exp, nil
}

// ConsumeBindToken atomically consumes a one-time bind token and creates or updates
// the corresponding panel or mailbox binding.
func (s *Store) ConsumeBindToken(ctx context.Context, rawToken string, chatID, tgUserID int64, tgUsername, locale string) (string, *PanelBinding, *MailboxBinding, error) {
	if strings.TrimSpace(rawToken) == "" || chatID == 0 {
		return "", nil, nil, ErrBindTokenInvalid
	}
	tx, err := s.platformTx(ctx)
	if err != nil {
		return "", nil, nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var kind, mailboxAddress, sealedSecret, tokLocale string
	var tenantID, userID, mailboxID int64
	var appPW pgtype.Int8
	var expiresAt time.Time
	err = tx.QueryRow(ctx,
		`DELETE FROM integration.telegram_bind_tokens
		 WHERE token_hash = $1
		 RETURNING kind, tenant_id, user_id, mailbox_id, mailbox_address, app_password_id, sealed_mail_secret, locale, expires_at`,
		hashToken(rawToken),
	).Scan(&kind, &tenantID, &userID, &mailboxID, &mailboxAddress, &appPW, &sealedSecret, &tokLocale, &expiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil, nil, ErrBindTokenInvalid
	}
	if err != nil {
		return "", nil, nil, err
	}
	if !s.now().Before(expiresAt) {
		_ = tx.Commit(ctx)
		return "", nil, nil, ErrBindTokenInvalid
	}
	if strings.TrimSpace(locale) == "" {
		locale = tokLocale
	}
	if strings.TrimSpace(locale) == "" {
		locale = "zh-CN"
	}

	tgUsername = strings.TrimPrefix(strings.TrimSpace(tgUsername), "@")

	if kind == "panel" {
		var pb PanelBinding
		err = tx.QueryRow(ctx,
			`INSERT INTO integration.telegram_panel_bindings
			 (user_id, telegram_chat_id, telegram_user_id, telegram_username, locale)
			 VALUES ($1, $2, $3, $4, $5)
			 ON CONFLICT (user_id) DO UPDATE SET
			   telegram_chat_id = EXCLUDED.telegram_chat_id,
			   telegram_user_id = EXCLUDED.telegram_user_id,
			   telegram_username = EXCLUDED.telegram_username,
			   locale = EXCLUDED.locale,
			   updated_at = now()
			 RETURNING id, user_id, telegram_chat_id, telegram_user_id, telegram_username, locale, receive_ops_alerts, receive_tenant_alerts, created_at, updated_at`,
			userID, chatID, tgUserID, tgUsername, locale,
		).Scan(&pb.ID, &pb.UserID, &pb.TelegramChatID, &pb.TelegramUserID, &pb.TelegramUsername, &pb.Locale, &pb.ReceiveOpsAlerts, &pb.ReceiveTenantAlerts, &pb.CreatedAt, &pb.UpdatedAt)
		if err != nil {
			return "", nil, nil, err
		}
		if err := tx.Commit(ctx); err != nil {
			return "", nil, nil, err
		}
		return "panel", &pb, nil, nil
	}

	// kind == "mailbox": check if chat already has a default mailbox binding.
	var hasDefault bool
	_ = tx.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM integration.telegram_mailbox_bindings WHERE telegram_chat_id = $1 AND is_default = true)`,
		chatID,
	).Scan(&hasDefault)
	if err := tx.Commit(ctx); err != nil {
		return "", nil, nil, err
	}

	ttx, err := s.tenantTx(ctx, tenantID)
	if err != nil {
		return "", nil, nil, err
	}
	defer func() { _ = ttx.Rollback(ctx) }()

	var mb MailboxBinding
	var filtersRaw []byte
	var mbAppPW pgtype.Int8
	err = ttx.QueryRow(ctx,
		`INSERT INTO integration.telegram_mailbox_bindings
		 (tenant_id, mailbox_id, mailbox_address, telegram_chat_id, telegram_user_id, telegram_username, locale, is_default, app_password_id, sealed_mail_secret, notify_enabled)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, true)
		 ON CONFLICT (tenant_id, mailbox_id, telegram_chat_id) DO UPDATE SET
		   mailbox_address = EXCLUDED.mailbox_address,
		   telegram_user_id = EXCLUDED.telegram_user_id,
		   telegram_username = EXCLUDED.telegram_username,
		   locale = EXCLUDED.locale,
		   app_password_id = EXCLUDED.app_password_id,
		   sealed_mail_secret = EXCLUDED.sealed_mail_secret,
		   notify_enabled = true,
		   updated_at = now()
		 RETURNING id, tenant_id, mailbox_id, mailbox_address, telegram_chat_id, telegram_user_id, telegram_username, locale, is_default, app_password_id, notify_enabled, filters, auto_summary_on_match, created_at, updated_at`,
		tenantID, mailboxID, mailboxAddress, chatID, tgUserID, tgUsername, locale, !hasDefault, appPW, sealedSecret,
	).Scan(&mb.ID, &mb.TenantID, &mb.MailboxID, &mb.MailboxAddress, &mb.TelegramChatID, &mb.TelegramUserID, &mb.TelegramUsername, &mb.Locale, &mb.IsDefault, &mbAppPW, &mb.NotifyEnabled, &filtersRaw, &mb.AutoSummaryOnMatch, &mb.CreatedAt, &mb.UpdatedAt)
	if err != nil {
		return "", nil, nil, err
	}
	if mbAppPW.Valid {
		v := mbAppPW.Int64
		mb.AppPasswordID = &v
	}
	_ = json.Unmarshal(filtersRaw, &mb.Filters)
	if err := ttx.Commit(ctx); err != nil {
		return "", nil, nil, err
	}
	mb.ContentPolicy = s.getTenantContentPolicy(ctx, tenantID)
	return "mailbox", nil, &mb, nil
}

// PreviewBindToken inspects a bind token without consuming it so the Bot or Mini App
// can present an explicit confirmation card to the user.
func (s *Store) PreviewBindToken(ctx context.Context, rawToken string) (*BindTokenPreview, error) {
	if strings.TrimSpace(rawToken) == "" {
		return nil, ErrBindTokenInvalid
	}
	tx, err := s.platformTx(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var prev BindTokenPreview
	err = tx.QueryRow(ctx,
		`SELECT t.kind, t.tenant_id, t.user_id, t.mailbox_id, COALESCE(t.mailbox_address, ''), COALESCE(t.locale, 'zh-CN'), t.expires_at,
		        COALESCE(u.email, ''), COALESCE(u.display_name, '')
		 FROM integration.telegram_bind_tokens t
		 LEFT JOIN public.users u ON u.id = t.user_id
		 WHERE t.token_hash = $1`,
		hashToken(rawToken),
	).Scan(&prev.Kind, &prev.TenantID, &prev.UserID, &prev.MailboxID, &prev.MailboxAddress, &prev.Locale, &prev.ExpiresAt, &prev.Email, &prev.DisplayName)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrBindTokenInvalid
	}
	if err != nil {
		return nil, err
	}
	if !s.now().Before(prev.ExpiresAt) {
		_, _ = tx.Exec(ctx, `DELETE FROM integration.telegram_bind_tokens WHERE token_hash = $1`, hashToken(rawToken))
		_ = tx.Commit(ctx)
		return nil, ErrBindTokenInvalid
	}
	return &prev, nil
}

// CancelBindToken revokes an unconsumed bind token when the user declines confirmation.
func (s *Store) CancelBindToken(ctx context.Context, rawToken string) error {
	if strings.TrimSpace(rawToken) == "" {
		return nil
	}
	tx, err := s.platformTx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = tx.Exec(ctx, `DELETE FROM integration.telegram_bind_tokens WHERE token_hash = $1`, hashToken(rawToken))
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// CreateDirectMailboxBinding creates or updates a mailbox binding directly after
// Mini App password/TOTP verification and explicit user confirmation.
func (s *Store) CreateDirectMailboxBinding(ctx context.Context, tenantID, mailboxID int64, address string, chatID, tgUserID int64, tgUsername, locale string, appPasswordID *int64, sealedSecret string) (*MailboxBinding, error) {
	if tenantID <= 0 || mailboxID <= 0 || chatID == 0 {
		return nil, ErrBindingNotFound
	}
	if strings.TrimSpace(locale) == "" {
		locale = "zh-CN"
	}
	tgUsername = strings.TrimPrefix(strings.TrimSpace(tgUsername), "@")

	ptx, err := s.platformTx(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = ptx.Rollback(ctx) }()
	var hasDefault bool
	_ = ptx.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM integration.telegram_mailbox_bindings WHERE telegram_chat_id = $1 AND is_default = true)`,
		chatID,
	).Scan(&hasDefault)
	if err := ptx.Commit(ctx); err != nil {
		return nil, err
	}

	ttx, err := s.tenantTx(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = ttx.Rollback(ctx) }()

	var appPW pgtype.Int8
	if appPasswordID != nil && *appPasswordID > 0 {
		appPW = pgtype.Int8{Int64: *appPasswordID, Valid: true}
	}
	var mb MailboxBinding
	var filtersRaw []byte
	var mbAppPW pgtype.Int8
	err = ttx.QueryRow(ctx,
		`INSERT INTO integration.telegram_mailbox_bindings
		 (tenant_id, mailbox_id, mailbox_address, telegram_chat_id, telegram_user_id, telegram_username, locale, is_default, app_password_id, sealed_mail_secret, notify_enabled)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, true)
		 ON CONFLICT (tenant_id, mailbox_id, telegram_chat_id) DO UPDATE SET
		   mailbox_address = EXCLUDED.mailbox_address,
		   telegram_user_id = EXCLUDED.telegram_user_id,
		   telegram_username = EXCLUDED.telegram_username,
		   locale = EXCLUDED.locale,
		   app_password_id = EXCLUDED.app_password_id,
		   sealed_mail_secret = EXCLUDED.sealed_mail_secret,
		   notify_enabled = true,
		   updated_at = now()
		 RETURNING id, tenant_id, mailbox_id, mailbox_address, telegram_chat_id, telegram_user_id, telegram_username, locale, is_default, app_password_id, notify_enabled, filters, auto_summary_on_match, created_at, updated_at`,
		tenantID, mailboxID, address, chatID, tgUserID, tgUsername, locale, !hasDefault, appPW, sealedSecret,
	).Scan(&mb.ID, &mb.TenantID, &mb.MailboxID, &mb.MailboxAddress, &mb.TelegramChatID, &mb.TelegramUserID, &mb.TelegramUsername, &mb.Locale, &mb.IsDefault, &mbAppPW, &mb.NotifyEnabled, &filtersRaw, &mb.AutoSummaryOnMatch, &mb.CreatedAt, &mb.UpdatedAt)
	if err != nil {
		return nil, err
	}
	if mbAppPW.Valid {
		v := mbAppPW.Int64
		mb.AppPasswordID = &v
	}
	_ = json.Unmarshal(filtersRaw, &mb.Filters)
	if err := ttx.Commit(ctx); err != nil {
		return nil, err
	}
	mb.ContentPolicy = s.getTenantContentPolicy(ctx, tenantID)
	return &mb, nil
}

// GetPanelBindingByUser returns the panel binding for userID, or nil if unbound.
func (s *Store) GetPanelBindingByUser(ctx context.Context, userID int64) (*PanelBinding, error) {
	tx, err := s.platformTx(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var pb PanelBinding
	err = tx.QueryRow(ctx,
		`SELECT id, user_id, telegram_chat_id, telegram_user_id, telegram_username, locale, receive_ops_alerts, receive_tenant_alerts, created_at, updated_at
		 FROM integration.telegram_panel_bindings
		 WHERE user_id = $1`,
		userID,
	).Scan(&pb.ID, &pb.UserID, &pb.TelegramChatID, &pb.TelegramUserID, &pb.TelegramUsername, &pb.Locale, &pb.ReceiveOpsAlerts, &pb.ReceiveTenantAlerts, &pb.CreatedAt, &pb.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &pb, nil
}

// HasPanelBinding returns true if the user has a Telegram panel binding.
func (s *Store) HasPanelBinding(ctx context.Context, userID int64) (bool, error) {
	pb, err := s.GetPanelBindingByUser(ctx, userID)
	if err != nil {
		return false, err
	}
	return pb != nil, nil
}

// UpdatePanelBindingAlerts updates alert preferences for a panel user's Telegram binding.
func (s *Store) UpdatePanelBindingAlerts(ctx context.Context, userID int64, receiveOps, receiveTenant *bool) (*PanelBinding, error) {
	tx, err := s.platformTx(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var pb PanelBinding
	err = tx.QueryRow(ctx,
		`UPDATE integration.telegram_panel_bindings
		 SET receive_ops_alerts = COALESCE($2, receive_ops_alerts),
		     receive_tenant_alerts = COALESCE($3, receive_tenant_alerts),
		     updated_at = now()
		 WHERE user_id = $1
		 RETURNING id, user_id, telegram_chat_id, telegram_user_id, telegram_username, locale, receive_ops_alerts, receive_tenant_alerts, created_at, updated_at`,
		userID, receiveOps, receiveTenant,
	).Scan(&pb.ID, &pb.UserID, &pb.TelegramChatID, &pb.TelegramUserID, &pb.TelegramUsername, &pb.Locale, &pb.ReceiveOpsAlerts, &pb.ReceiveTenantAlerts, &pb.CreatedAt, &pb.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrBindingNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return &pb, nil
}

// DeletePanelBinding removes the panel user's Telegram binding.
func (s *Store) DeletePanelBinding(ctx context.Context, userID int64) error {
	tx, err := s.platformTx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	_, err = tx.Exec(ctx, `DELETE FROM integration.telegram_panel_bindings WHERE user_id = $1`, userID)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// GetMailboxBindingByMailbox returns the Telegram binding for (tenantID, mailboxID).
func (s *Store) GetMailboxBindingByMailbox(ctx context.Context, tenantID, mailboxID int64) (*MailboxBinding, error) {
	tx, err := s.tenantTx(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var mb MailboxBinding
	var filtersRaw []byte
	var appPW pgtype.Int8
	err = tx.QueryRow(ctx,
		`SELECT id, tenant_id, mailbox_id, mailbox_address, telegram_chat_id, telegram_user_id, telegram_username, locale, is_default, app_password_id, sealed_mail_secret, notify_enabled, filters, auto_summary_on_match, created_at, updated_at
		 FROM integration.telegram_mailbox_bindings
		 WHERE tenant_id = $1 AND mailbox_id = $2
		 ORDER BY is_default DESC, id ASC
		 LIMIT 1`,
		tenantID, mailboxID,
	).Scan(&mb.ID, &mb.TenantID, &mb.MailboxID, &mb.MailboxAddress, &mb.TelegramChatID, &mb.TelegramUserID, &mb.TelegramUsername, &mb.Locale, &mb.IsDefault, &appPW, &mb.SealedMailSecret, &mb.NotifyEnabled, &filtersRaw, &mb.AutoSummaryOnMatch, &mb.CreatedAt, &mb.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if appPW.Valid {
		v := appPW.Int64
		mb.AppPasswordID = &v
	}
	_ = json.Unmarshal(filtersRaw, &mb.Filters)
	mb.ContentPolicy = s.getTenantContentPolicy(ctx, tenantID)
	return &mb, nil
}

// UpdateMailboxBinding updates notification settings for a mailbox binding.
func (s *Store) UpdateMailboxBinding(ctx context.Context, tenantID, mailboxID int64, notifyEnabled *bool, filters *MailboxFilters, autoSummary *bool, isDefault *bool) (*MailboxBinding, error) {
	tx, err := s.tenantTx(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var filtersJSON []byte
	if filters != nil {
		filtersJSON, err = json.Marshal(filters)
		if err != nil {
			return nil, err
		}
	}

	var mb MailboxBinding
	var filtersRaw []byte
	var appPW pgtype.Int8
	err = tx.QueryRow(ctx,
		`UPDATE integration.telegram_mailbox_bindings
		 SET notify_enabled = COALESCE($3, notify_enabled),
		     filters = COALESCE($4::jsonb, filters),
		     auto_summary_on_match = COALESCE($5, auto_summary_on_match),
		     is_default = COALESCE($6, is_default),
		     updated_at = now()
		 WHERE tenant_id = $1 AND mailbox_id = $2
		 RETURNING id, tenant_id, mailbox_id, mailbox_address, telegram_chat_id, telegram_user_id, telegram_username, locale, is_default, app_password_id, sealed_mail_secret, notify_enabled, filters, auto_summary_on_match, created_at, updated_at`,
		tenantID, mailboxID, notifyEnabled, nullableJSON(filtersJSON), autoSummary, isDefault,
	).Scan(&mb.ID, &mb.TenantID, &mb.MailboxID, &mb.MailboxAddress, &mb.TelegramChatID, &mb.TelegramUserID, &mb.TelegramUsername, &mb.Locale, &mb.IsDefault, &appPW, &mb.SealedMailSecret, &mb.NotifyEnabled, &filtersRaw, &mb.AutoSummaryOnMatch, &mb.CreatedAt, &mb.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrBindingNotFound
	}
	if err != nil {
		return nil, err
	}
	if appPW.Valid {
		v := appPW.Int64
		mb.AppPasswordID = &v
	}
	_ = json.Unmarshal(filtersRaw, &mb.Filters)
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	mb.ContentPolicy = s.getTenantContentPolicy(ctx, tenantID)
	return &mb, nil
}

func nullableJSON(b []byte) *string {
	if len(b) == 0 {
		return nil
	}
	s := string(b)
	return &s
}

// DeleteMailboxBinding deletes a mailbox's Telegram binding and revokes its app password.
func (s *Store) DeleteMailboxBinding(ctx context.Context, tenantID, mailboxID int64) error {
	tx, err := s.tenantTx(ctx, tenantID)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := tx.Query(ctx,
		`DELETE FROM integration.telegram_mailbox_bindings
		 WHERE tenant_id = $1 AND mailbox_id = $2
		 RETURNING app_password_id`,
		tenantID, mailboxID,
	)
	if err != nil {
		return err
	}
	var appPWIDs []int64
	for rows.Next() {
		var id pgtype.Int8
		if scanErr := rows.Scan(&id); scanErr == nil && id.Valid {
			appPWIDs = append(appPWIDs, id.Int64)
		}
	}
	rows.Close()
	if err := tx.Commit(ctx); err != nil {
		return err
	}

	if len(appPWIDs) > 0 {
		ptx, err := s.platformTx(ctx)
		if err == nil {
			defer func() { _ = ptx.Rollback(ctx) }()
			for _, id := range appPWIDs {
				_, _ = ptx.Exec(ctx,
					`UPDATE public.mailbox_app_passwords SET revoked_at = COALESCE(revoked_at, now()) WHERE tenant_id = $1 AND mailbox_id = $2 AND id = $3`,
					tenantID, mailboxID, id,
				)
			}
			_ = ptx.Commit(ctx)
		}
	}
	return nil
}

// ListMailboxBindingsByChat returns all mailbox bindings for a Telegram chat across tenants.
func (s *Store) ListMailboxBindingsByChat(ctx context.Context, chatID int64) ([]MailboxBinding, error) {
	tx, err := s.platformTx(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := tx.Query(ctx,
		`SELECT tb.id, tb.tenant_id, tb.mailbox_id, tb.mailbox_address, tb.telegram_chat_id, tb.telegram_user_id, tb.telegram_username, tb.locale, tb.is_default, tb.app_password_id, tb.notify_enabled, tb.filters, tb.auto_summary_on_match, tb.created_at, tb.updated_at,
		        COALESCE(tp.config->>'content_policy', 'notify_only') AS content_policy
		 FROM integration.telegram_mailbox_bindings tb
		 JOIN public.mailboxes m ON m.tenant_id = tb.tenant_id AND m.id = tb.mailbox_id AND m.status = 'active'
		 LEFT JOIN integration.tenant_plugins tp ON tp.tenant_id = tb.tenant_id AND tp.plugin_id = $2 AND tp.enabled = true
		 WHERE tb.telegram_chat_id = $1
		 ORDER BY tb.is_default DESC, tb.id ASC`,
		chatID, TelegramPluginID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []MailboxBinding
	for rows.Next() {
		var mb MailboxBinding
		var appPW pgtype.Int8
		var filtersRaw []byte
		if err := rows.Scan(&mb.ID, &mb.TenantID, &mb.MailboxID, &mb.MailboxAddress, &mb.TelegramChatID, &mb.TelegramUserID, &mb.TelegramUsername, &mb.Locale, &mb.IsDefault, &appPW, &mb.NotifyEnabled, &filtersRaw, &mb.AutoSummaryOnMatch, &mb.CreatedAt, &mb.UpdatedAt, &mb.ContentPolicy); err != nil {
			return nil, err
		}
		if appPW.Valid {
			v := appPW.Int64
			mb.AppPasswordID = &v
		}
		_ = json.Unmarshal(filtersRaw, &mb.Filters)
		out = append(out, mb)
	}
	return out, rows.Err()
}

// GetMailboxBindingForChat resolves the binding for (chatID, tenantID, mailboxID).
// When tenantID/mailboxID are 0, it picks the default binding for chatID.
func (s *Store) GetMailboxBindingForChat(ctx context.Context, chatID, tenantID, mailboxID int64) (*MailboxBinding, error) {
	if tenantID <= 0 || mailboxID <= 0 {
		list, err := s.ListMailboxBindingsByChat(ctx, chatID)
		if err != nil {
			return nil, err
		}
		if len(list) == 0 {
			return nil, ErrBindingNotFound
		}
		selected := list[0]
		tenantID = selected.TenantID
		mailboxID = selected.MailboxID
	}

	tx, err := s.tenantTx(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var mb MailboxBinding
	var appPW pgtype.Int8
	var filtersRaw []byte
	err = tx.QueryRow(ctx,
		`SELECT tb.id, tb.tenant_id, tb.mailbox_id, tb.mailbox_address, tb.telegram_chat_id, tb.telegram_user_id, tb.telegram_username, tb.locale, tb.is_default, tb.app_password_id, tb.sealed_mail_secret, tb.notify_enabled, tb.filters, tb.auto_summary_on_match, tb.created_at, tb.updated_at
		 FROM integration.telegram_mailbox_bindings tb
		 JOIN public.mailboxes m ON m.tenant_id = tb.tenant_id AND m.id = tb.mailbox_id AND m.status = 'active'
		 WHERE tb.tenant_id = $1 AND tb.mailbox_id = $2 AND tb.telegram_chat_id = $3`,
		tenantID, mailboxID, chatID,
	).Scan(&mb.ID, &mb.TenantID, &mb.MailboxID, &mb.MailboxAddress, &mb.TelegramChatID, &mb.TelegramUserID, &mb.TelegramUsername, &mb.Locale, &mb.IsDefault, &appPW, &mb.SealedMailSecret, &mb.NotifyEnabled, &filtersRaw, &mb.AutoSummaryOnMatch, &mb.CreatedAt, &mb.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrBindingNotFound
	}
	if err != nil {
		return nil, err
	}
	if appPW.Valid {
		v := appPW.Int64
		mb.AppPasswordID = &v
	}
	_ = json.Unmarshal(filtersRaw, &mb.Filters)
	mb.ContentPolicy = s.getTenantContentPolicy(ctx, tenantID)
	return &mb, nil
}

// SetDefaultMailboxBinding marks (tenantID, mailboxID) as the default mailbox for chatID.
func (s *Store) SetDefaultMailboxBinding(ctx context.Context, chatID, tenantID, mailboxID int64) error {
	tx, err := s.platformTx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx,
		`UPDATE integration.telegram_mailbox_bindings
		 SET is_default = (tenant_id = $2 AND mailbox_id = $3), updated_at = now()
		 WHERE telegram_chat_id = $1`,
		chatID, tenantID, mailboxID,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrBindingNotFound
	}
	return tx.Commit(ctx)
}

// UnbindMailboxByChat removes a specific mailbox binding for chatID and revokes its app password.
func (s *Store) UnbindMailboxByChat(ctx context.Context, chatID, tenantID, mailboxID int64) error {
	tx, err := s.tenantTx(ctx, tenantID)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var appPW pgtype.Int8
	err = tx.QueryRow(ctx,
		`DELETE FROM integration.telegram_mailbox_bindings
		 WHERE tenant_id = $1 AND mailbox_id = $2 AND telegram_chat_id = $3
		 RETURNING app_password_id`,
		tenantID, mailboxID, chatID,
	).Scan(&appPW)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrBindingNotFound
	}
	if err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}

	if appPW.Valid {
		if ptx, pErr := s.platformTx(ctx); pErr == nil {
			defer func() { _ = ptx.Rollback(ctx) }()
			_, _ = ptx.Exec(ctx,
				`UPDATE public.mailbox_app_passwords SET revoked_at = COALESCE(revoked_at, now()) WHERE tenant_id = $1 AND mailbox_id = $2 AND id = $3`,
				tenantID, mailboxID, appPW.Int64,
			)
			_ = ptx.Commit(ctx)
		}
	}
	return nil
}

// IsOpsAuthorized reports whether chatID is either in platform ops_chat_ids or
// bound to an active administrator with ops/monitoring/system/backup permissions.
func (s *Store) IsOpsAuthorized(ctx context.Context, chatID int64) (bool, error) {
	if chatID == 0 {
		return false, nil
	}
	rt, err := s.GetRuntimeConfig(ctx)
	if err != nil || !rt.Enabled {
		return false, nil
	}
	for _, id := range rt.OpsChatIDs {
		if id == chatID {
			return true, nil
		}
	}
	tx, err := s.platformTx(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var allowed bool
	err = tx.QueryRow(ctx,
		`SELECT EXISTS(
		   SELECT 1
		   FROM integration.telegram_panel_bindings pb
		   JOIN public.users u ON u.id = pb.user_id
		   LEFT JOIN identity.admin_profiles ap ON ap.user_id = pb.user_id
		   LEFT JOIN public.platform_admins pa ON pa.user_id = pb.user_id
		   WHERE pb.telegram_chat_id = $1
		     AND u.status = 'active'
		     AND (
		       ap.is_super_admin = true
		       OR 'system:read' = ANY(ap.permissions)
		       OR 'system:manage' = ANY(ap.permissions)
		       OR 'monitoring:read' = ANY(ap.permissions)
		       OR 'backup:read' = ANY(ap.permissions)
		       OR 'backup:manage' = ANY(ap.permissions)
		       OR (ap.user_id IS NULL AND pa.user_id IS NOT NULL)
		     )
		 )`,
		chatID,
	).Scan(&allowed)
	return allowed, err
}

// HasAnyBinding reports whether chatID has at least one mailbox or panel binding.
func (s *Store) HasAnyBinding(ctx context.Context, chatID int64) (hasMailbox bool, hasPanel bool, err error) {
	if chatID == 0 {
		return false, false, nil
	}
	tx, err := s.platformTx(ctx)
	if err != nil {
		return false, false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	_ = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM integration.telegram_mailbox_bindings tb JOIN public.mailboxes m ON m.tenant_id = tb.tenant_id AND m.id = tb.mailbox_id AND m.status = 'active' WHERE tb.telegram_chat_id = $1)`, chatID).Scan(&hasMailbox)
	_ = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM integration.telegram_panel_bindings pb JOIN public.users u ON u.id = pb.user_id AND u.status = 'active' WHERE pb.telegram_chat_id = $1)`, chatID).Scan(&hasPanel)
	return hasMailbox, hasPanel, nil
}

// SetDefaultMailboxByEmailOrID marks the matching mailbox binding as default for chatID.
func (s *Store) SetDefaultMailboxByEmailOrID(ctx context.Context, chatID int64, email string, mailboxID int64) (*MailboxBinding, error) {
	list, err := s.ListMailboxBindingsByChat(ctx, chatID)
	if err != nil {
		return nil, err
	}
	var target *MailboxBinding
	normEmail := strings.ToLower(strings.TrimSpace(email))
	for i := range list {
		if (mailboxID > 0 && list[i].MailboxID == mailboxID) || (normEmail != "" && strings.ToLower(list[i].MailboxAddress) == normEmail) {
			target = &list[i]
			break
		}
	}
	if target == nil {
		return nil, ErrBindingNotFound
	}
	if err := s.SetDefaultMailboxBinding(ctx, chatID, target.TenantID, target.MailboxID); err != nil {
		return nil, err
	}
	target.IsDefault = true
	return target, nil
}

// ToggleMailboxNotifyByChat updates notify_enabled for a specific bound mailbox on chatID.
func (s *Store) ToggleMailboxNotifyByChat(ctx context.Context, chatID, mailboxID int64, notifyEnabled bool) (*MailboxBinding, error) {
	list, err := s.ListMailboxBindingsByChat(ctx, chatID)
	if err != nil {
		return nil, err
	}
	var target *MailboxBinding
	for i := range list {
		if list[i].MailboxID == mailboxID {
			target = &list[i]
			break
		}
	}
	if target == nil {
		return nil, ErrBindingNotFound
	}
	return s.UpdateMailboxBinding(ctx, target.TenantID, target.MailboxID, &notifyEnabled, nil, nil, nil)
}

// UnbindByTarget removes bindings for chatID matching target ("", "all", "panel", mailbox email, or mailbox ID).
func (s *Store) UnbindByTarget(ctx context.Context, chatID int64, target string) (int, string, error) {
	t := strings.TrimSpace(strings.ToLower(target))
	locale := "zh-CN"
	removed := 0

	list, _ := s.ListMailboxBindingsByChat(ctx, chatID)
	if len(list) > 0 && strings.TrimSpace(list[0].Locale) != "" {
		locale = list[0].Locale
	}

	if t == "panel" || t == "" || t == "all" {
		tx, err := s.platformTx(ctx)
		if err != nil {
			return 0, locale, err
		}
		tag, err := tx.Exec(ctx, `DELETE FROM integration.telegram_panel_bindings WHERE telegram_chat_id = $1`, chatID)
		if err != nil {
			_ = tx.Rollback(ctx)
			return 0, locale, err
		}
		if err := tx.Commit(ctx); err != nil {
			return 0, locale, err
		}
		removed += int(tag.RowsAffected())
		if t == "panel" {
			return removed, locale, nil
		}
	}

	targetID, _ := strconv.ParseInt(t, 10, 64)
	for _, mb := range list {
		if t == "" || t == "all" || strings.ToLower(mb.MailboxAddress) == t || (targetID > 0 && mb.MailboxID == targetID) {
			if err := s.UnbindMailboxByChat(ctx, chatID, mb.TenantID, mb.MailboxID); err == nil {
				removed++
			}
		}
	}
	return removed, locale, nil
}

// GetChatSession returns the active conversational reply/compose session for chatID, or nil.
func (s *Store) GetChatSession(ctx context.Context, chatID int64) (*ChatSession, error) {
	tx, err := s.platformTx(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var sess ChatSession
	err = tx.QueryRow(ctx,
		`SELECT telegram_chat_id, mode, tenant_id, mailbox_id, reply_folder, reply_uid, reply_uid_validity, reply_to_address, reply_subject, expires_at, updated_at
		 FROM integration.telegram_chat_sessions
		 WHERE telegram_chat_id = $1`,
		chatID,
	).Scan(&sess.TelegramChatID, &sess.Mode, &sess.TenantID, &sess.MailboxID, &sess.ReplyFolder, &sess.ReplyUID, &sess.ReplyUIDValidity, &sess.ReplyToAddress, &sess.ReplySubject, &sess.ExpiresAt, &sess.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !s.now().Before(sess.ExpiresAt) {
		_, _ = tx.Exec(ctx, `DELETE FROM integration.telegram_chat_sessions WHERE telegram_chat_id = $1`, chatID)
		_ = tx.Commit(ctx)
		return nil, nil
	}
	return &sess, nil
}

// PutChatSession creates or refreshes a 15-minute conversational reply/compose session.
func (s *Store) PutChatSession(ctx context.Context, sess ChatSession) error {
	if sess.Mode != "reply" && sess.Mode != "compose" {
		return fmt.Errorf("telegrambridge: invalid chat session mode %q", sess.Mode)
	}
	exp := s.now().Add(ChatSessionTTL)
	tx, err := s.platformTx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	_, err = tx.Exec(ctx,
		`INSERT INTO integration.telegram_chat_sessions
		 (telegram_chat_id, mode, tenant_id, mailbox_id, reply_folder, reply_uid, reply_uid_validity, reply_to_address, reply_subject, expires_at, updated_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, now())
		 ON CONFLICT (telegram_chat_id) DO UPDATE SET
		   mode = EXCLUDED.mode,
		   tenant_id = EXCLUDED.tenant_id,
		   mailbox_id = EXCLUDED.mailbox_id,
		   reply_folder = EXCLUDED.reply_folder,
		   reply_uid = EXCLUDED.reply_uid,
		   reply_uid_validity = EXCLUDED.reply_uid_validity,
		   reply_to_address = EXCLUDED.reply_to_address,
		   reply_subject = EXCLUDED.reply_subject,
		   expires_at = EXCLUDED.expires_at,
		   updated_at = now()`,
		sess.TelegramChatID, sess.Mode, sess.TenantID, sess.MailboxID, sess.ReplyFolder, sess.ReplyUID, sess.ReplyUIDValidity, sess.ReplyToAddress, sess.ReplySubject, exp,
	)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// DeleteChatSession clears the active conversational session for chatID.
func (s *Store) DeleteChatSession(ctx context.Context, chatID int64) error {
	tx, err := s.platformTx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = tx.Exec(ctx, `DELETE FROM integration.telegram_chat_sessions WHERE telegram_chat_id = $1`, chatID)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Store) getTenantContentPolicy(ctx context.Context, tenantID int64) string {
	tx, err := s.platformTx(ctx)
	if err != nil {
		return ContentPolicyNotifyOnly
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var cfgRaw []byte
	err = tx.QueryRow(ctx,
		`SELECT config FROM integration.tenant_plugins WHERE tenant_id = $1 AND plugin_id = $2 AND enabled = true`,
		tenantID, TelegramPluginID,
	).Scan(&cfgRaw)
	if err != nil {
		return ContentPolicyNotifyOnly
	}
	var cfg map[string]any
	if json.Unmarshal(cfgRaw, &cfg) != nil {
		return ContentPolicyNotifyOnly
	}
	if p, ok := cfg["content_policy"].(string); ok {
		switch p {
		case ContentPolicyNotifyOnly, ContentPolicySummary, ContentPolicyFullBody, ContentPolicyAllowSend:
			return p
		}
	}
	return ContentPolicyNotifyOnly
}

// GetDispatchContext merges ops_chat_ids / admin_chat_ids with bound panel admins
// who opted into ops or tenant alerts.
func (s *Store) GetDispatchContext(ctx context.Context) (DispatchContext, error) {
	dc := DispatchContext{
		OpsChatIDs:       []int64{},
		TenantAdminChats: make(map[int64][]int64),
		TenantPolicies:   make(map[int64]TenantPolicy),
	}
	rt, err := s.GetRuntimeConfig(ctx)
	if err == nil {
		dc.OpsChatIDs = append(dc.OpsChatIDs, rt.OpsChatIDs...)
	}

	tx, err := s.platformTx(ctx)
	if err != nil {
		return dc, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Merge platform ops admins (super admins or admins with monitoring/backup/system perms) who bound Telegram and opted into ops alerts.
	opsRows, err := tx.Query(ctx,
		`SELECT DISTINCT pb.telegram_chat_id
		 FROM integration.telegram_panel_bindings pb
		 JOIN public.users u ON u.id = pb.user_id
		 LEFT JOIN identity.admin_profiles ap ON ap.user_id = pb.user_id
		 LEFT JOIN public.platform_admins pa ON pa.user_id = pb.user_id
		 WHERE pb.receive_ops_alerts = true
		   AND u.status = 'active'
		   AND (
		     ap.is_super_admin = true
		     OR 'monitoring:read' = ANY(ap.permissions)
		     OR 'backup:manage' = ANY(ap.permissions)
		     OR 'system:manage' = ANY(ap.permissions)
		     OR (ap.user_id IS NULL AND pa.user_id IS NOT NULL)
		   )`,
	)
	if err == nil {
		for opsRows.Next() {
			var cid int64
			if opsRows.Scan(&cid) == nil && cid != 0 {
				dc.OpsChatIDs = appendUniqueInt64(dc.OpsChatIDs, cid)
			}
		}
		opsRows.Close()
	}

	// Load tenant plugin configs.
	tpRows, err := tx.Query(ctx,
		`SELECT tenant_id, config FROM integration.tenant_plugins WHERE plugin_id = $1 AND enabled = true`,
		TelegramPluginID,
	)
	if err == nil {
		for tpRows.Next() {
			var tid int64
			var raw []byte
			if tpRows.Scan(&tid, &raw) == nil {
				pol := TenantPolicy{
					ContentPolicy:         ContentPolicyNotifyOnly,
					AdminChatIDs:          []int64{},
					NotifyAnomalousLogins: true,
					NotifyTenantAlerts:    true,
				}
				var m map[string]any
				if json.Unmarshal(raw, &m) == nil {
					if cp, ok := m["content_policy"].(string); ok && cp != "" {
						pol.ContentPolicy = cp
					}
					pol.AdminChatIDs = parseInt64Slice(m["admin_chat_ids"])
					if v, ok := m["notify_anomalous_logins"].(bool); ok {
						pol.NotifyAnomalousLogins = v
					}
					if v, ok := m["notify_tenant_alerts"].(bool); ok {
						pol.NotifyTenantAlerts = v
					}
					if df, ok := m["default_filters"]; ok {
						if b, mErr := json.Marshal(df); mErr == nil {
							_ = json.Unmarshal(b, &pol.DefaultFilters)
						}
					}
				}
				dc.TenantPolicies[tid] = pol
				if len(pol.AdminChatIDs) > 0 {
					dc.TenantAdminChats[tid] = append([]int64(nil), pol.AdminChatIDs...)
				}
			}
		}
		tpRows.Close()
	}

	// Merge active admins who bound Telegram and opted into admin/tenant alerts.
	taRows, err := tx.Query(ctx,
		`SELECT DISTINCT utr.tenant_id, pb.telegram_chat_id
		 FROM integration.telegram_panel_bindings pb
		 JOIN public.users u ON u.id = pb.user_id
		 JOIN public.user_tenant_roles utr ON utr.user_id = pb.user_id
		 LEFT JOIN identity.admin_profiles ap ON ap.user_id = pb.user_id
		 WHERE pb.receive_tenant_alerts = true
		   AND u.status = 'active'
		   AND (
		     ap.is_super_admin = true
		     OR 'domains:read' = ANY(ap.permissions)
		     OR 'delivery:read' = ANY(ap.permissions)
		     OR 'notifications:read' = ANY(ap.permissions)
		     OR (ap.user_id IS NULL AND utr.role IN ('owner', 'admin'))
		   )`,
	)
	if err == nil {
		for taRows.Next() {
			var tid, cid int64
			if taRows.Scan(&tid, &cid) == nil && tid > 0 && cid != 0 {
				dc.TenantAdminChats[tid] = appendUniqueInt64(dc.TenantAdminChats[tid], cid)
			}
		}
		taRows.Close()
	}
	return dc, nil
}

// EventDispatchTenantConfig mirrors plugins/telegram-bot/bot.TenantConfig.
type EventDispatchTenantConfig struct {
	TenantID              string         `json:"tenant_id"`
	Enabled               bool           `json:"enabled"`
	ContentPolicy         string         `json:"content_policy"`
	AdminChatIDs          []int64        `json:"admin_chat_ids,omitempty"`
	DefaultFilters        MailboxFilters `json:"default_filters,omitempty"`
	NotifyAnomalousLogins bool           `json:"notify_anomalous_logins"`
	NotifyTenantAlerts    bool           `json:"notify_tenant_alerts"`
}

// EventDispatchMailboxBinding mirrors plugins/telegram-bot/bot.MailboxBinding.
type EventDispatchMailboxBinding struct {
	ID                 int64          `json:"id,omitempty"`
	TenantID           string         `json:"tenant_id"`
	MailboxID          int64          `json:"mailbox_id"`
	MailboxAddress     string         `json:"mailbox_address"`
	TelegramChatID     int64          `json:"telegram_chat_id"`
	TelegramUserID     int64          `json:"telegram_user_id"`
	TelegramUsername   string         `json:"telegram_username,omitempty"`
	Locale             string         `json:"locale,omitempty"`
	IsDefault          bool           `json:"is_default"`
	NotifyEnabled      bool           `json:"notify_enabled"`
	Filters            MailboxFilters `json:"filters,omitempty"`
	AutoSummaryOnMatch bool           `json:"auto_summary_on_match"`
	ContentPolicy      string         `json:"content_policy,omitempty"`
}

// EventDispatchPanelBinding mirrors plugins/telegram-bot/bot.PanelBinding.
type EventDispatchPanelBinding struct {
	UserID              string `json:"user_id"`
	TelegramChatID      int64  `json:"telegram_chat_id"`
	TelegramUserID      int64  `json:"telegram_user_id"`
	TelegramUsername    string `json:"telegram_username,omitempty"`
	Locale              string `json:"locale,omitempty"`
	ReceiveOpsAlerts    bool   `json:"receive_ops_alerts"`
	ReceiveTenantAlerts bool   `json:"receive_tenant_alerts"`
}

// EventDispatchContext matches the exact JSON contract consumed by plugins/telegram-bot.
type EventDispatchContext struct {
	Tenant          EventDispatchTenantConfig     `json:"tenant"`
	MailboxBindings []EventDispatchMailboxBinding `json:"mailbox_bindings,omitempty"`
	PanelBindings   []EventDispatchPanelBinding   `json:"panel_bindings,omitempty"`
	OpsChatIDs      []int64                       `json:"ops_chat_ids,omitempty"`
	MiniAppURL      string                        `json:"mini_app_url,omitempty"`
}

// GetEventDispatchContext resolves target bindings and policy for an outbox event.
func (s *Store) GetEventDispatchContext(ctx context.Context, tenantID, userID, mailboxID int64) (EventDispatchContext, error) {
	if tenantID <= 0 {
		tenantID = 1
	}
	rt, _ := s.GetRuntimeConfig(ctx)
	dc, err := s.GetDispatchContext(ctx)
	if err != nil {
		return EventDispatchContext{}, err
	}

	pol, hasPolicy := dc.TenantPolicies[tenantID]
	if !hasPolicy {
		pol = TenantPolicy{
			ContentPolicy:         ContentPolicyNotifyOnly,
			AdminChatIDs:          []int64{},
			NotifyAnomalousLogins: true,
			NotifyTenantAlerts:    true,
		}
	}
	out := EventDispatchContext{
		Tenant: EventDispatchTenantConfig{
			TenantID:              strconv.FormatInt(tenantID, 10),
			Enabled:               rt.Enabled,
			ContentPolicy:         pol.ContentPolicy,
			AdminChatIDs:          pol.AdminChatIDs,
			DefaultFilters:        pol.DefaultFilters,
			NotifyAnomalousLogins: pol.NotifyAnomalousLogins,
			NotifyTenantAlerts:    pol.NotifyTenantAlerts,
		},
		OpsChatIDs: dc.OpsChatIDs,
		MiniAppURL: rt.MiniAppURL,
	}

	tx, err := s.platformTx(ctx)
	if err != nil {
		return out, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Query matching mailbox bindings.
	mbQuery := `
		SELECT id, tenant_id, mailbox_id, mailbox_address, telegram_chat_id, telegram_user_id, telegram_username, locale, is_default, notify_enabled, filters, auto_summary_on_match
		FROM integration.telegram_mailbox_bindings
		WHERE tenant_id = $1`
	mbArgs := []any{tenantID}
	if mailboxID > 0 {
		mbQuery += ` AND mailbox_id = $2`
		mbArgs = append(mbArgs, mailboxID)
	}
	mbRows, err := tx.Query(ctx, mbQuery, mbArgs...)
	if err == nil {
		for mbRows.Next() {
			var b EventDispatchMailboxBinding
			var tid int64
			var filtersRaw []byte
			if scanErr := mbRows.Scan(&b.ID, &tid, &b.MailboxID, &b.MailboxAddress, &b.TelegramChatID, &b.TelegramUserID, &b.TelegramUsername, &b.Locale, &b.IsDefault, &b.NotifyEnabled, &filtersRaw, &b.AutoSummaryOnMatch); scanErr == nil {
				b.TenantID = strconv.FormatInt(tid, 10)
				b.ContentPolicy = pol.ContentPolicy
				_ = json.Unmarshal(filtersRaw, &b.Filters)
				out.MailboxBindings = append(out.MailboxBindings, b)
			}
		}
		mbRows.Close()
	}

	// Query matching panel bindings (for a specific user if userID > 0, else all active bound panel admins).
	pbQuery := `
		SELECT pb.user_id, pb.telegram_chat_id, pb.telegram_user_id, pb.telegram_username, pb.locale, pb.receive_ops_alerts, pb.receive_tenant_alerts
		FROM integration.telegram_panel_bindings pb
		JOIN public.users u ON u.id = pb.user_id
		WHERE u.status = 'active'`
	var pbArgs []any
	if userID > 0 {
		pbQuery += ` AND pb.user_id = $1`
		pbArgs = append(pbArgs, userID)
	}
	pbRows, err := tx.Query(ctx, pbQuery, pbArgs...)
	if err == nil {
		for pbRows.Next() {
			var p EventDispatchPanelBinding
			var uid int64
			if scanErr := pbRows.Scan(&uid, &p.TelegramChatID, &p.TelegramUserID, &p.TelegramUsername, &p.Locale, &p.ReceiveOpsAlerts, &p.ReceiveTenantAlerts); scanErr == nil {
				p.UserID = strconv.FormatInt(uid, 10)
				out.PanelBindings = append(out.PanelBindings, p)
			}
		}
		pbRows.Close()
	}

	return out, nil
}

func appendUniqueInt64(slice []int64, val int64) []int64 {
	for _, v := range slice {
		if v == val {
			return slice
		}
	}
	return append(slice, val)
}

// GetUIDWatermark reads the IMAP UID watermark for (tenantID, mailboxID, folder) under tenant RLS.
func (s *Store) GetUIDWatermark(ctx context.Context, tenantID, mailboxID int64, folder string) (*UIDWatermark, error) {
	tx, err := s.tenantTx(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var wm UIDWatermark
	err = tx.QueryRow(ctx,
		`SELECT tenant_id, mailbox_id, folder, uid_validity, last_uid, updated_at
		 FROM mailbox.telegram_uid_watermarks
		 WHERE tenant_id = $1 AND mailbox_id = $2 AND folder = $3`,
		tenantID, mailboxID, folder,
	).Scan(&wm.TenantID, &wm.MailboxID, &wm.Folder, &wm.UIDValidity, &wm.LastUID, &wm.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &wm, nil
}

// UpsertUIDWatermark writes the IMAP UID watermark for (tenantID, mailboxID, folder) under tenant RLS.
func (s *Store) UpsertUIDWatermark(ctx context.Context, tenantID, mailboxID int64, folder string, uidValidity, lastUID int64) error {
	tx, err := s.tenantTx(ctx, tenantID)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	_, err = tx.Exec(ctx,
		`INSERT INTO mailbox.telegram_uid_watermarks (tenant_id, mailbox_id, folder, uid_validity, last_uid, updated_at)
		 VALUES ($1, $2, $3, $4, $5, now())
		 ON CONFLICT (tenant_id, mailbox_id, folder) DO UPDATE SET
		   uid_validity = EXCLUDED.uid_validity,
		   last_uid = EXCLUDED.last_uid,
		   updated_at = now()`,
		tenantID, mailboxID, folder, uidValidity, lastUID,
	)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ListActiveWatcherMailboxes returns all active bound mailboxes with notify_enabled=true.
func (s *Store) ListActiveWatcherMailboxes(ctx context.Context) ([]MailboxBinding, error) {
	tx, err := s.platformTx(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := tx.Query(ctx,
		`SELECT tb.id, tb.tenant_id, tb.mailbox_id, tb.mailbox_address, tb.telegram_chat_id, tb.telegram_user_id, tb.telegram_username, tb.locale, tb.is_default, tb.app_password_id, tb.sealed_mail_secret, tb.notify_enabled, tb.filters, tb.auto_summary_on_match, tb.created_at, tb.updated_at,
		        COALESCE(tp.config->>'content_policy', 'notify_only') AS content_policy
		 FROM integration.telegram_mailbox_bindings tb
		 JOIN public.mailboxes m ON m.id = tb.mailbox_id AND m.tenant_id = tb.tenant_id AND m.status = 'active'
		 LEFT JOIN integration.tenant_plugins tp ON tp.tenant_id = tb.tenant_id AND tp.plugin_id = $1 AND tp.enabled = true
		 WHERE tb.notify_enabled = true
		   AND tb.sealed_mail_secret <> ''`,
		TelegramPluginID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []MailboxBinding
	for rows.Next() {
		var mb MailboxBinding
		var appPW pgtype.Int8
		var filtersRaw []byte
		if err := rows.Scan(&mb.ID, &mb.TenantID, &mb.MailboxID, &mb.MailboxAddress, &mb.TelegramChatID, &mb.TelegramUserID, &mb.TelegramUsername, &mb.Locale, &mb.IsDefault, &appPW, &mb.SealedMailSecret, &mb.NotifyEnabled, &filtersRaw, &mb.AutoSummaryOnMatch, &mb.CreatedAt, &mb.UpdatedAt, &mb.ContentPolicy); err != nil {
			return nil, err
		}
		if appPW.Valid {
			v := appPW.Int64
			mb.AppPasswordID = &v
		}
		_ = json.Unmarshal(filtersRaw, &mb.Filters)
		out = append(out, mb)
	}
	return out, rows.Err()
}

// CreatePushChallenge persists a 60s Push MFA or Step-Up challenge.
func (s *Store) CreatePushChallenge(ctx context.Context, purpose string, userID int64, mfaPendingToken, originHost, requestIP, userAgent string) (*PushChallenge, error) {
	if purpose != "login_mfa" && purpose != "step_up" {
		return nil, fmt.Errorf("telegrambridge: invalid push challenge purpose %q", purpose)
	}
	id, err := randomHex(16)
	if err != nil {
		return nil, err
	}
	exp := s.now().Add(PushChallengeTTL)

	tx, err := s.platformTx(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var ch PushChallenge
	err = tx.QueryRow(ctx,
		`INSERT INTO identity.auth_push_challenges
		 (challenge_id, purpose, user_id, mfa_pending_token, origin_host, request_ip, user_agent, status, expires_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, 'pending', $8)
		 RETURNING challenge_id, purpose, user_id, mfa_pending_token, origin_host, request_ip, user_agent, status, expires_at, decided_at, created_at`,
		id, purpose, userID, mfaPendingToken, originHost, requestIP, userAgent, exp,
	).Scan(&ch.ChallengeID, &ch.Purpose, &ch.UserID, &ch.MFAPendingToken, &ch.OriginHost, &ch.RequestIP, &ch.UserAgent, &ch.Status, &ch.ExpiresAt, &ch.DecidedAt, &ch.CreatedAt)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return &ch, nil
}

// GetPushChallenge reads a push challenge and transitions expired pending challenges to 'expired'.
func (s *Store) GetPushChallenge(ctx context.Context, challengeID string) (*PushChallenge, error) {
	tx, err := s.platformTx(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var ch PushChallenge
	err = tx.QueryRow(ctx,
		`SELECT challenge_id, purpose, user_id, mfa_pending_token, origin_host, request_ip, user_agent, status, expires_at, decided_at, created_at
		 FROM identity.auth_push_challenges
		 WHERE challenge_id = $1`,
		challengeID,
	).Scan(&ch.ChallengeID, &ch.Purpose, &ch.UserID, &ch.MFAPendingToken, &ch.OriginHost, &ch.RequestIP, &ch.UserAgent, &ch.Status, &ch.ExpiresAt, &ch.DecidedAt, &ch.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrChallengeNotFound
	}
	if err != nil {
		return nil, err
	}
	if ch.Status == "pending" && !s.now().Before(ch.ExpiresAt) {
		_, _ = tx.Exec(ctx,
			`UPDATE identity.auth_push_challenges SET status = 'expired', decided_at = now() WHERE challenge_id = $1 AND status = 'pending'`,
			challengeID,
		)
		_ = tx.Commit(ctx)
		ch.Status = "expired"
	}
	return &ch, nil
}

// RespondPushChallenge records an approve/deny decision from Telegram for challengeID.
func (s *Store) RespondPushChallenge(ctx context.Context, challengeID string, chatID int64, approve bool) (*PushChallenge, error) {
	tx, err := s.platformTx(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var ch PushChallenge
	err = tx.QueryRow(ctx,
		`SELECT challenge_id, purpose, user_id, mfa_pending_token, origin_host, request_ip, user_agent, status, expires_at, decided_at, created_at
		 FROM identity.auth_push_challenges
		 WHERE challenge_id = $1
		 FOR UPDATE`,
		challengeID,
	).Scan(&ch.ChallengeID, &ch.Purpose, &ch.UserID, &ch.MFAPendingToken, &ch.OriginHost, &ch.RequestIP, &ch.UserAgent, &ch.Status, &ch.ExpiresAt, &ch.DecidedAt, &ch.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrChallengeNotFound
	}
	if err != nil {
		return nil, err
	}

	var boundChatID int64
	err = tx.QueryRow(ctx,
		`SELECT telegram_chat_id FROM integration.telegram_panel_bindings WHERE user_id = $1`,
		ch.UserID,
	).Scan(&boundChatID)
	if errors.Is(err, pgx.ErrNoRows) || boundChatID != chatID {
		return nil, ErrChallengeForbidden
	}
	if err != nil {
		return nil, err
	}

	if ch.Status != "pending" {
		return nil, ErrChallengeAlreadyUsed
	}
	if !s.now().Before(ch.ExpiresAt) {
		_, _ = tx.Exec(ctx,
			`UPDATE identity.auth_push_challenges SET status = 'expired', decided_at = now() WHERE challenge_id = $1`,
			challengeID,
		)
		_ = tx.Commit(ctx)
		return nil, ErrChallengeExpired
	}

	newStatus := "denied"
	if approve {
		newStatus = "approved"
	}
	err = tx.QueryRow(ctx,
		`UPDATE identity.auth_push_challenges
		 SET status = $2, decided_at = now()
		 WHERE challenge_id = $1 AND status = 'pending'
		 RETURNING status, decided_at`,
		challengeID, newStatus,
	).Scan(&ch.Status, &ch.DecidedAt)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return &ch, nil
}

// ConsumeApprovedPushChallenge atomically clears mfa_pending_token on an approved
// challenge so it can only be redeemed once.
func (s *Store) ConsumeApprovedPushChallenge(ctx context.Context, challengeID, expectedPurpose string, userID int64) (*PushChallenge, error) {
	tx, err := s.platformTx(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var ch PushChallenge
	err = tx.QueryRow(ctx,
		`SELECT challenge_id, purpose, user_id, mfa_pending_token, origin_host, request_ip, user_agent, status, expires_at, decided_at, created_at
		 FROM identity.auth_push_challenges
		 WHERE challenge_id = $1
		 FOR UPDATE`,
		challengeID,
	).Scan(&ch.ChallengeID, &ch.Purpose, &ch.UserID, &ch.MFAPendingToken, &ch.OriginHost, &ch.RequestIP, &ch.UserAgent, &ch.Status, &ch.ExpiresAt, &ch.DecidedAt, &ch.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrChallengeNotFound
	}
	if err != nil {
		return nil, err
	}
	if ch.Purpose != expectedPurpose || (userID > 0 && ch.UserID != userID) {
		return nil, ErrChallengeForbidden
	}
	if ch.Status != "approved" {
		return nil, ErrChallengeAlreadyUsed
	}
	if _, err := tx.Exec(ctx,
		`UPDATE identity.auth_push_challenges SET status = 'expired', mfa_pending_token = '' WHERE challenge_id = $1`,
		challengeID,
	); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return &ch, nil
}

// EmitOutboxEvent inserts an event into integration.outbox_events and notifies relays.
func (s *Store) EmitOutboxEvent(ctx context.Context, tenantID int64, eventType string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	tx, err := s.platformTx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var id int64
	err = tx.QueryRow(ctx,
		`INSERT INTO integration.outbox_events (tenant_id, event_type, payload)
		 VALUES ($1, $2, $3::jsonb)
		 RETURNING id`,
		tenantID, eventType, string(raw),
	).Scan(&id)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `SELECT pg_notify('urmail_outbox', $1)`, fmt.Sprintf("%d", id)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// GetOpsStatus returns a platform operational summary for /ops/status matching
// the Telegram Bot OpsStatus contract plus legacy diagnostic fields.
func (s *Store) GetOpsStatus(ctx context.Context) (map[string]any, error) {
	tx, err := s.platformTx(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var domains, mailboxes, aliases, admins, tgBindings, pendingOutbox, failedOutbox int64
	var mailboxStorageBytes, mailboxQuotaBytes int64
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM public.domains`).Scan(&domains); err != nil {
		return nil, fmt.Errorf("ops status domains: %w", err)
	}
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM public.mailboxes WHERE status = 'active'`).Scan(&mailboxes); err != nil {
		return nil, fmt.Errorf("ops status mailboxes: %w", err)
	}
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM public.mailbox_aliases`).Scan(&aliases); err != nil {
		return nil, fmt.Errorf("ops status mailbox_aliases: %w", err)
	}
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM public.users WHERE status = 'active'`).Scan(&admins); err != nil {
		return nil, fmt.Errorf("ops status admins: %w", err)
	}
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM integration.telegram_mailbox_bindings`).Scan(&tgBindings); err != nil {
		return nil, fmt.Errorf("ops status tg_bindings: %w", err)
	}
	if err := tx.QueryRow(ctx, `SELECT COALESCE(SUM(bytes_used), 0), COALESCE(SUM(CASE WHEN quota_bytes > 0 THEN quota_bytes ELSE 0 END), 0) FROM public.mailboxes WHERE status = 'active'`).Scan(&mailboxStorageBytes, &mailboxQuotaBytes); err != nil {
		return nil, fmt.Errorf("ops status mailbox_storage: %w", err)
	}
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM integration.outbox_events WHERE status IN ('pending', 'processing')`).Scan(&pendingOutbox); err != nil {
		return nil, fmt.Errorf("ops status outbox_pending: %w", err)
	}
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM integration.outbox_events WHERE status = 'failed'`).Scan(&failedOutbox); err != nil {
		return nil, fmt.Errorf("ops status outbox_failed: %w", err)
	}

	var backupState, offsiteState, backupErr string
	var backupBytes, backupDurationMs int64
	var backupAt pgtype.Timestamptz
	lastBackupStatus := "none"
	scanErr := tx.QueryRow(ctx, `
		SELECT COALESCE(state, ''), COALESCE(offsite_state, ''), COALESCE(finished_at, started_at), COALESCE(bytes, 0), COALESCE(duration_ms, 0), COALESCE(error, '')
		FROM public.backup_runs
		ORDER BY id DESC
		LIMIT 1
	`).Scan(&backupState, &offsiteState, &backupAt, &backupBytes, &backupDurationMs, &backupErr)
	if scanErr != nil {
		if !errors.Is(scanErr, pgx.ErrNoRows) {
			return nil, fmt.Errorf("ops status backup_runs: %w", scanErr)
		}
	} else if strings.TrimSpace(backupState) != "" {
		if strings.TrimSpace(offsiteState) != "" {
			lastBackupStatus = fmt.Sprintf("%s (%s)", backupState, offsiteState)
		} else {
			lastBackupStatus = backupState
		}
	}

	var sent24h, deferred24h, bounced24h int64
	rows, qErr := tx.Query(ctx, `
		SELECT status, count(*)::bigint
		FROM (
			SELECT DISTINCT ON (instance, lifecycle_id, recipient) status
			FROM public.delivery_events
			WHERE occurred_at >= now() - interval '24 hours'
			  AND recipient IS NOT NULL
			  AND status IN ('sent', 'bounced', 'expired', 'deferred')
			ORDER BY instance, lifecycle_id, recipient, occurred_at DESC, id DESC
		) AS latest
		GROUP BY status
	`)
	if qErr != nil {
		return nil, fmt.Errorf("ops status delivery_24h: %w", qErr)
	}
	for rows.Next() {
		var st string
		var cnt int64
		if err := rows.Scan(&st, &cnt); err != nil {
			rows.Close()
			return nil, fmt.Errorf("ops status delivery_24h scan: %w", err)
		}
		switch st {
		case "sent":
			sent24h += cnt
		case "deferred":
			deferred24h += cnt
		case "bounced", "expired":
			bounced24h += cnt
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("ops status delivery_24h rows: %w", err)
	}
	rows.Close()

	var tlsTotal, tlsExpiringSoon, tlsErrorCount int64
	var tlsNextExpiry pgtype.Timestamptz
	if err := tx.QueryRow(ctx, `
		SELECT
			COUNT(*)::bigint,
			COUNT(*) FILTER (WHERE not_after IS NOT NULL AND not_after <= now() + interval '14 days')::bigint,
			COUNT(*) FILTER (WHERE COALESCE(last_error, '') <> '' OR status = 'error')::bigint,
			MIN(not_after) FILTER (WHERE not_after IS NOT NULL)
		FROM public.tls_certificates
	`).Scan(&tlsTotal, &tlsExpiringSoon, &tlsErrorCount, &tlsNextExpiry); err != nil {
		return nil, fmt.Errorf("ops status tls_certs: %w", err)
	}
	tlsCerts := map[string]any{
		"total":         tlsTotal,
		"expiring_soon": tlsExpiringSoon,
		"error_count":   tlsErrorCount,
	}
	if tlsNextExpiry.Valid && !tlsNextExpiry.Time.IsZero() {
		tlsCerts["next_expiry_at"] = tlsNextExpiry.Time.UTC().Format(time.RFC3339)
	}

	outboxHealth := "ok"
	if failedOutbox > 0 {
		outboxHealth = fmt.Sprintf("%d failed, %d pending", failedOutbox, pendingOutbox)
	}
	serviceHealth := map[string]string{
		"database":  "ok",
		"domains":   fmt.Sprintf("%d active", domains),
		"mailboxes": fmt.Sprintf("%d active", mailboxes),
		"outbox":    outboxHealth,
	}

	out := map[string]any{
		"status":                  "ok",
		"queue_depth":             0,
		"deferred_count":          0,
		"last_backup_status":      lastBackupStatus,
		"last_backup_bytes":       backupBytes,
		"last_backup_duration_ms": backupDurationMs,
		"service_health":          serviceHealth,
		"domains":                 domains,
		"mailboxes":               mailboxes,
		"aliases":                 aliases,
		"admins":                  admins,
		"tg_bindings":             tgBindings,
		"mailbox_storage_bytes":   mailboxStorageBytes,
		"mailbox_quota_bytes":     mailboxQuotaBytes,
		"delivery_24h": map[string]int64{
			"sent":     sent24h,
			"deferred": deferred24h,
			"bounced":  bounced24h,
		},
		"tls_certs":      tlsCerts,
		"outbox_pending": pendingOutbox,
		"outbox_failed":  failedOutbox,
		"checked_at":     s.now().Format(time.RFC3339),
	}
	if strings.TrimSpace(backupErr) != "" {
		out["last_backup_error"] = strings.TrimSpace(backupErr)
	}
	if backupAt.Valid && !backupAt.Time.IsZero() {
		out["last_backup_at"] = backupAt.Time.UTC().Format(time.RFC3339)
	}
	return out, nil
}

// TLSCertificateKeys returns the set of lower(primary_domain)|usage keys
// present in public.tls_certificates for deduplicating on-disk certificates.
func (s *Store) TLSCertificateKeys(ctx context.Context) (map[string]struct{}, error) {
	tx, err := s.platformTx(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := tx.Query(ctx, `SELECT lower(primary_domain), usage FROM public.tls_certificates`)
	if err != nil {
		return nil, fmt.Errorf("tls certificate keys: %w", err)
	}
	defer rows.Close()

	keys := make(map[string]struct{})
	for rows.Next() {
		var domain, usage string
		if err := rows.Scan(&domain, &usage); err != nil {
			return nil, fmt.Errorf("tls certificate keys scan: %w", err)
		}
		keys[domain+"|"+usage] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("tls certificate keys rows: %w", err)
	}
	return keys, nil
}
