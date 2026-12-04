// Command telegram-bot runs the official out-of-container urMail.cn Telegram Bot plugin.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/bushixiucai/urmail/plugins/telegram-bot/bot"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	listenAddr := envOrDefault("LISTEN_ADDR", ":8080")
	defaultToken := strings.TrimSpace(os.Getenv("TELEGRAM_DEFAULT_BOT_TOKEN"))
	if defaultToken == "" {
		logger.Error("TELEGRAM_DEFAULT_BOT_TOKEN is required")
		os.Exit(1)
	}

	opsChats, err := bot.ParseChatIDList(os.Getenv("OPS_CHAT_IDS"))
	if err != nil {
		logger.Error("invalid OPS_CHAT_IDS", "error", err)
		os.Exit(1)
	}

	apiBase := strings.TrimRight(envOrDefault("URMAIL_API_BASE_URL", "http://gateway:8080/api/open/v1"), "/")
	apiClient := &urmailAPIClient{
		baseURL: apiBase,
		http:    &http.Client{Timeout: 10 * time.Second},
	}

	b, err := bot.New(bot.Config{
		DefaultBotToken:    defaultToken,
		WebhookSecret:      strings.TrimSpace(os.Getenv("URMAIL_WEBHOOK_SECRET")),
		PlatformOpsChatIDs: opsChats,
		Telegram:           bot.NewHTTPTelegramClient(os.Getenv("TELEGRAM_API_BASE_URL"), nil),
		Tokens:             bot.NewMemoryOAuthTokenStore(),
		OAuth:              apiClient,
		Tenants:            apiClient,
		Preferences:        apiClient,
		MailReader:         apiClient,
		AISummarize:        apiClient,
		MailSender:         apiClient,
		MailActions:        apiClient,
		Auth:               apiClient,
		Ops:                apiClient,
	})
	if err != nil {
		logger.Error("failed to initialize telegram bot", "error", err)
		os.Exit(1)
	}

	srv := &http.Server{
		Addr:              listenAddr,
		Handler:           b.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	go func() {
		logger.Info("telegram-bot plugin listening", "addr", listenAddr, "api_base", apiBase)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("http server error", "error", err)
			stop()
		}
	}()

	<-ctx.Done()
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

// urmailAPIClient adapts urMail Open API endpoints to the bot service interfaces.
type urmailAPIClient struct {
	baseURL string
	http    *http.Client
}

func (c *urmailAPIClient) doJSON(ctx context.Context, method, path, bearer string, reqBody, respBody any) error {
	var bodyReader io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bodyReader)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusTooManyRequests {
		return bot.ErrQuotaExceeded
	}
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("urmail api %s %s: status %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	if respBody != nil {
		return json.NewDecoder(resp.Body).Decode(respBody)
	}
	return nil
}

func (c *urmailAPIClient) ExchangeCode(ctx context.Context, tenantHint, code string, telegramChatID, telegramUserID int64) (bot.OAuthToken, error) {
	var out bot.OAuthToken
	err := c.doJSON(ctx, http.MethodPost, "/oauth/token", "", map[string]any{
		"grant_type":       "authorization_code",
		"code":             code,
		"tenant_id":        tenantHint,
		"telegram_chat_id": telegramChatID,
		"telegram_user_id": telegramUserID,
	}, &out)
	out.TelegramChatID = telegramChatID
	out.TelegramUserID = telegramUserID
	return out, err
}

func (c *urmailAPIClient) RefreshToken(ctx context.Context, token bot.OAuthToken) (bot.OAuthToken, error) {
	var out bot.OAuthToken
	err := c.doJSON(ctx, http.MethodPost, "/oauth/token", "", map[string]any{
		"grant_type":    "refresh_token",
		"refresh_token": token.RefreshToken,
		"tenant_id":     token.TenantID,
	}, &out)
	out.TelegramChatID = token.TelegramChatID
	out.TelegramUserID = token.TelegramUserID
	return out, err
}

func (c *urmailAPIClient) GetTenantConfig(ctx context.Context, tenantID string) (bot.TenantConfig, error) {
	var out bot.TenantConfig
	err := c.doJSON(ctx, http.MethodGet, "/plugins/telegram-bot/tenants/"+url.PathEscape(tenantID), "", nil, &out)
	return out, err
}

func (c *urmailAPIClient) GetUserPreferences(ctx context.Context, tenantID, userID string) (bot.UserPreferences, error) {
	var out bot.UserPreferences
	path := fmt.Sprintf("/plugins/telegram-bot/tenants/%s/users/%s", url.PathEscape(tenantID), url.PathEscape(userID))
	err := c.doJSON(ctx, http.MethodGet, path, "", nil, &out)
	return out, err
}

func (c *urmailAPIClient) GetMessage(ctx context.Context, _, _, accessToken, messageID string) (bot.MailMessage, error) {
	var out bot.MailMessage
	err := c.doJSON(ctx, http.MethodGet, "/messages/"+url.PathEscape(messageID), accessToken, nil, &out)
	return out, err
}

func (c *urmailAPIClient) SummarizeMessage(ctx context.Context, req bot.SummarizeRequest) (bot.SummarizeResult, error) {
	var out bot.SummarizeResult
	err := c.doJSON(ctx, http.MethodPost, "/ai/summarize", req.AccessToken, map[string]any{
		"message_id": req.MessageID,
	}, &out)
	return out, err
}

func (c *urmailAPIClient) SendMail(ctx context.Context, req bot.SendMailRequest) (bot.SendMailResult, error) {
	var out bot.SendMailResult
	err := c.doJSON(ctx, http.MethodPost, "/messages/send", req.AccessToken, req, &out)
	return out, err
}

func (c *urmailAPIClient) MarkRead(ctx context.Context, _, _, accessToken, messageID string) error {
	return c.doJSON(ctx, http.MethodPost, "/messages/"+url.PathEscape(messageID)+"/read", accessToken, nil, nil)
}

func (c *urmailAPIClient) Archive(ctx context.Context, _, _, accessToken, messageID string) error {
	return c.doJSON(ctx, http.MethodPost, "/messages/"+url.PathEscape(messageID)+"/archive", accessToken, nil, nil)
}

func (c *urmailAPIClient) ReportSpam(ctx context.Context, _, _, accessToken, messageID string) error {
	return c.doJSON(ctx, http.MethodPost, "/messages/"+url.PathEscape(messageID)+"/spam", accessToken, nil, nil)
}

func (c *urmailAPIClient) Star(ctx context.Context, _, _, accessToken, messageID string) error {
	return c.doJSON(ctx, http.MethodPost, "/messages/"+url.PathEscape(messageID)+"/star", accessToken, nil, nil)
}

func (c *urmailAPIClient) RespondLoginChallenge(ctx context.Context, req bot.LoginChallengeResponse) error {
	return c.doJSON(ctx, http.MethodPost, "/auth/challenges/"+url.PathEscape(req.ChallengeID), req.AccessToken, map[string]any{
		"approved": req.Approved,
	}, nil)
}

func (c *urmailAPIClient) GetStatus(ctx context.Context) (bot.OpsStatus, error) {
	var out bot.OpsStatus
	err := c.doJSON(ctx, http.MethodGet, "/ops/status", "", nil, &out)
	return out, err
}
