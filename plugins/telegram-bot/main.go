// Command telegram-bot runs the official out-of-container urMail.cn Telegram Bot plugin.
package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/bushixiucai/urmail/plugins/telegram-bot/bot"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	listenAddr := envOrDefault("LISTEN_ADDR", ":8080")
	internalBase := strings.TrimRight(envOrDefault("URMAIL_INTERNAL_BASE_URL", "http://127.0.0.1:8080/api/v1/internal/telegram"), "/")
	explicitSecret := envOrDefault("URMAIL_PLUGIN_INTERNAL_SECRET", os.Getenv("URMAIL_PLUGIN_SECRET"))
	pluginSecret := deriveInternalSecret(explicitSecret, os.Getenv("URMAIL_PRINCIPAL_SECRET"))
	webhookHMACSecret := envOrDefault("URMAIL_WEBHOOK_SECRET", pluginSecret)

	defaultToken := strings.TrimSpace(os.Getenv("TELEGRAM_DEFAULT_BOT_TOKEN"))
	initialMode := envOrDefault("TELEGRAM_MODE", bot.ModeWebhook)
	telegramWebhookSecret := strings.TrimSpace(os.Getenv("TELEGRAM_WEBHOOK_SECRET"))
	telegramAPIBase := strings.TrimSpace(os.Getenv("TELEGRAM_API_BASE_URL"))
	defaultMiniAppURL := strings.TrimSpace(os.Getenv("TELEGRAM_MINI_APP_URL"))
	if defaultMiniAppURL == "" {
		if host := strings.TrimSpace(os.Getenv("URMAIL_MYHOSTNAME")); host != "" {
			defaultMiniAppURL = "https://" + strings.TrimRight(host, "/") + "/tg-app"
		}
	}

	opsChats, err := bot.ParseChatIDList(os.Getenv("OPS_CHAT_IDS"))
	if err != nil {
		logger.Error("invalid OPS_CHAT_IDS", "error", err)
		os.Exit(1)
	}

	backend := &urmailInternalClient{
		baseURL:      internalBase,
		pluginSecret: pluginSecret,
		http:         &http.Client{Timeout: 15 * time.Second},
		logger:       logger,
	}
	tgClient := bot.NewHTTPTelegramClient(telegramAPIBase, nil)

	b, err := bot.New(bot.Config{
		BotToken:           defaultToken,
		Mode:               initialMode,
		WebhookSecret:      telegramWebhookSecret,
		MiniAppURL:         defaultMiniAppURL,
		PlatformOpsChatIDs: opsChats,
		Telegram:           tgClient,
		Backend:            backend,
	})
	if err != nil {
		logger.Error("failed to initialize telegram bot", "error", err)
		os.Exit(1)
	}

	rt := bot.NewRuntime(b, bot.RuntimeOptions{
		PluginSecret:      pluginSecret,
		WebhookHMACSecret: webhookHMACSecret,
		Logger:            logger,
	})

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	rt.Start(ctx)

	srv := &http.Server{
		Addr:              listenAddr,
		Handler:           rt.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		configured, mode := b.StatusSnapshot()
		logger.Info("telegram-bot plugin listening",
			"addr", listenAddr,
			"internal_base", internalBase,
			"configured", configured,
			"mode", mode,
		)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("http server error", "error", err)
			stop()
		}
	}()

	<-ctx.Done()
	rt.Stop()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Error("graceful shutdown failed", "error", err)
	}
}

func envOrDefault(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func deriveInternalSecret(explicit, principalSecret string) string {
	if s := strings.TrimSpace(explicit); s != "" {
		return s
	}
	p := strings.TrimSpace(principalSecret)
	if p == "" {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(p))
	_, _ = mac.Write([]byte("urmail-plugin-internal-v1"))
	return hex.EncodeToString(mac.Sum(nil))
}

// urmailInternalClient adapts urmaild's internal Telegram plugin endpoints to bot.BackendClient.
type urmailInternalClient struct {
	baseURL      string
	pluginSecret string
	http         *http.Client
	logger       *slog.Logger
}

func (c *urmailInternalClient) doJSON(ctx context.Context, method, path string, reqBody, respBody any) (int, error) {
	var bodyReader io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return 0, err
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bodyReader)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Accept", "application/json")
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.pluginSecret != "" {
		req.Header.Set("X-UrMail-Plugin-Secret", c.pluginSecret)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusTooManyRequests:
		return resp.StatusCode, bot.ErrQuotaExceeded
	case http.StatusForbidden:
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		if strings.Contains(strings.ToLower(string(msg)), "ops") {
			return resp.StatusCode, bot.ErrUnauthorizedOps
		}
		return resp.StatusCode, bot.ErrPolicyDenied
	case http.StatusNotFound:
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		if strings.Contains(string(msg), "BINDING_NOT_FOUND") {
			return resp.StatusCode, bot.ErrNotBound
		}
		return resp.StatusCode, fmt.Errorf("urmail internal api %s %s: status %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		err := fmt.Errorf("urmail internal api %s %s: status %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(msg)))
		if resp.StatusCode >= 500 && c.logger != nil {
			c.logger.Warn("urmail internal api error", "method", method, "path", path, "status", resp.StatusCode, "error", err)
		}
		return resp.StatusCode, err
	}
	if respBody != nil {
		if err := json.NewDecoder(resp.Body).Decode(respBody); err != nil {
			if c.logger != nil {
				c.logger.Warn("urmail internal api decode failed", "method", method, "path", path, "error", err)
			}
			return resp.StatusCode, err
		}
	}
	return resp.StatusCode, nil
}

func (c *urmailInternalClient) GetRuntimeConfig(ctx context.Context) (bot.RuntimeConfig, error) {
	var out bot.RuntimeConfig
	_, err := c.doJSON(ctx, http.MethodGet, "/runtime-config", nil, &out)
	return out, err
}

func (c *urmailInternalClient) GetDispatchContext(ctx context.Context, eventType, tenantID, userID string, mailboxID int64) (bot.DispatchContext, error) {
	q := url.Values{}
	q.Set("event_type", eventType)
	if tenantID != "" {
		q.Set("tenant_id", tenantID)
	}
	if userID != "" {
		q.Set("user_id", userID)
	}
	if mailboxID > 0 {
		q.Set("mailbox_id", strconv.FormatInt(mailboxID, 10))
	}
	var out bot.DispatchContext
	_, err := c.doJSON(ctx, http.MethodGet, "/dispatch-context?"+q.Encode(), nil, &out)
	return out, err
}

func (c *urmailInternalClient) PreviewBindToken(ctx context.Context, token string) (bot.BindPreviewResult, error) {
	var out bot.BindPreviewResult
	_, err := c.doJSON(ctx, http.MethodPost, "/bind/preview", map[string]string{"token": token}, &out)
	return out, err
}

func (c *urmailInternalClient) CancelBindToken(ctx context.Context, token string) error {
	_, err := c.doJSON(ctx, http.MethodPost, "/bind/cancel", map[string]string{"token": token}, nil)
	return err
}

func (c *urmailInternalClient) ConsumeBindToken(ctx context.Context, req bot.BindConsumeRequest) (bot.BindConsumeResult, error) {
	var out bot.BindConsumeResult
	_, err := c.doJSON(ctx, http.MethodPost, "/bind/consume", req, &out)
	return out, err
}

func (c *urmailInternalClient) GetChatStatus(ctx context.Context, chatID int64) (bot.ChatStatus, error) {
	var out bot.ChatStatus
	_, err := c.doJSON(ctx, http.MethodGet, "/mailboxes?telegram_chat_id="+strconv.FormatInt(chatID, 10), nil, &out)
	return out, err
}

func (c *urmailInternalClient) ListMailboxes(ctx context.Context, chatID int64) ([]bot.MailboxBinding, error) {
	var out struct {
		Mailboxes []bot.MailboxBinding `json:"mailboxes"`
	}
	_, err := c.doJSON(ctx, http.MethodGet, "/mailboxes?telegram_chat_id="+strconv.FormatInt(chatID, 10), nil, &out)
	return out.Mailboxes, err
}

func (c *urmailInternalClient) UseMailbox(ctx context.Context, req bot.UseMailboxRequest) (bot.MailboxBinding, error) {
	var out bot.MailboxBinding
	_, err := c.doJSON(ctx, http.MethodPost, "/mailboxes/use", req, &out)
	return out, err
}

func (c *urmailInternalClient) ToggleMailboxNotify(ctx context.Context, chatID, mailboxID int64, notifyEnabled bool) (bot.MailboxBinding, error) {
	var out bot.MailboxBinding
	_, err := c.doJSON(ctx, http.MethodPost, "/mailboxes/toggle-notify", map[string]any{
		"telegram_chat_id": chatID,
		"mailbox_id":       mailboxID,
		"notify_enabled":   notifyEnabled,
	}, &out)
	return out, err
}

func (c *urmailInternalClient) Unbind(ctx context.Context, req bot.UnbindRequest) (bot.UnbindResult, error) {
	var out bot.UnbindResult
	_, err := c.doJSON(ctx, http.MethodPost, "/unbind", req, &out)
	return out, err
}

func (c *urmailInternalClient) ListInbox(ctx context.Context, chatID, mailboxID int64, unreadOnly bool, limit, offset int) (bot.InboxPageResult, error) {
	var out bot.InboxPageResult
	_, err := c.doJSON(ctx, http.MethodPost, "/mail/inbox", map[string]any{
		"telegram_chat_id": chatID,
		"mailbox_id":       mailboxID,
		"folder":           "INBOX",
		"unread_only":      unreadOnly,
		"limit":            limit,
		"offset":           offset,
	}, &out)
	return out, err
}

func (c *urmailInternalClient) GetSession(ctx context.Context, chatID int64) (*bot.ChatSession, error) {
	var out bot.ChatSession
	status, err := c.doJSON(ctx, http.MethodGet, "/session?telegram_chat_id="+strconv.FormatInt(chatID, 10), nil, &out)
	if status == http.StatusNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *urmailInternalClient) PutSession(ctx context.Context, sess bot.ChatSession) error {
	_, err := c.doJSON(ctx, http.MethodPut, "/session", sess, nil)
	return err
}

func (c *urmailInternalClient) DeleteSession(ctx context.Context, chatID int64) error {
	_, err := c.doJSON(ctx, http.MethodDelete, "/session?telegram_chat_id="+strconv.FormatInt(chatID, 10), nil, nil)
	return err
}

func (c *urmailInternalClient) ReadMail(ctx context.Context, ref bot.MailRef) (bot.MailMessage, error) {
	var out bot.MailMessage
	_, err := c.doJSON(ctx, http.MethodPost, "/mail/read", ref, &out)
	return out, err
}

func (c *urmailInternalClient) SummarizeMail(ctx context.Context, ref bot.MailRef) (bot.SummarizeResult, error) {
	var out bot.SummarizeResult
	_, err := c.doJSON(ctx, http.MethodPost, "/mail/summarize", ref, &out)
	return out, err
}

func (c *urmailInternalClient) SendMail(ctx context.Context, req bot.SendMailRequest) (bot.SendMailResult, error) {
	var out bot.SendMailResult
	_, err := c.doJSON(ctx, http.MethodPost, "/mail/send", req, &out)
	return out, err
}

func (c *urmailInternalClient) MailAction(ctx context.Context, action string, ref bot.MailRef) error {
	_, err := c.doJSON(ctx, http.MethodPost, "/mail/action/"+url.PathEscape(action), ref, nil)
	return err
}

func (c *urmailInternalClient) RespondLoginChallenge(ctx context.Context, req bot.LoginChallengeResponse) error {
	_, err := c.doJSON(ctx, http.MethodPost, "/auth/challenge/respond", req, nil)
	return err
}

func (c *urmailInternalClient) GetOpsStatus(ctx context.Context, chatID int64) (bot.OpsStatus, error) {
	var out bot.OpsStatus
	_, err := c.doJSON(ctx, http.MethodGet, "/ops/status?telegram_chat_id="+strconv.FormatInt(chatID, 10), nil, &out)
	return out, err
}
