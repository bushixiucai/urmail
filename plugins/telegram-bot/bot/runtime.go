package bot

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultConfigSyncInterval = 30 * time.Second
	defaultPollTimeoutSec     = 25
	defaultPollRetryDelay     = 2 * time.Second
	maxWebhookSkew            = 5 * time.Minute
)

// RuntimeConfig holds the runtime supervisor configuration.
type RuntimeOptions struct {
	PluginSecret       string
	WebhookHMACSecret  string
	ConfigSyncInterval time.Duration
	PollTimeoutSec     int
	PollRetryDelay     time.Duration
	Logger             *slog.Logger
}

// Runtime supervises Bot configuration sync, dual-mode (webhook/polling) ingestion, and HTTP endpoints.
type Runtime struct {
	bot  *Bot
	opts RuntimeOptions

	mu            sync.Mutex
	rootCtx       context.Context
	apiBaseURL    string
	pollCancel    context.CancelFunc
	pollDone      chan struct{}
	pollOffset    int64
	syncCancel    context.CancelFunc
	syncDone      chan struct{}
	reloadingLock sync.Mutex
}

// NewRuntime creates a Runtime supervisor around Bot.
func NewRuntime(b *Bot, opts RuntimeOptions) *Runtime {
	if opts.ConfigSyncInterval <= 0 {
		opts.ConfigSyncInterval = defaultConfigSyncInterval
	}
	if opts.PollTimeoutSec <= 0 {
		opts.PollTimeoutSec = defaultPollTimeoutSec
	}
	if opts.PollRetryDelay <= 0 {
		opts.PollRetryDelay = defaultPollRetryDelay
	}
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}
	return &Runtime{
		bot:  b,
		opts: opts,
	}
}

// Start begins background /runtime-config synchronization and, if configured in polling mode,
// starts the supervised getUpdates loop.
func (rt *Runtime) Start(ctx context.Context) {
	rt.mu.Lock()
	rt.rootCtx = ctx
	// Start polling immediately if initial config is already in polling mode.
	configured, mode := rt.bot.StatusSnapshot()
	if configured && mode == ModePolling {
		rt.startPollerLocked(rt.bot.currentBotToken())
	}
	syncCtx, syncCancel := context.WithCancel(ctx)
	syncDone := make(chan struct{})
	rt.syncCancel = syncCancel
	rt.syncDone = syncDone
	rt.mu.Unlock()

	go rt.configSyncLoop(syncCtx, syncDone)
}

// Stop gracefully stops the background config sync and any active polling goroutine.
func (rt *Runtime) Stop() {
	rt.mu.Lock()
	syncCancel := rt.syncCancel
	syncDone := rt.syncDone
	rt.syncCancel = nil
	rt.syncDone = nil
	rt.mu.Unlock()

	if syncCancel != nil {
		syncCancel()
		if syncDone != nil {
			<-syncDone
		}
	}

	rt.mu.Lock()
	rt.stopPollerLocked()
	rt.mu.Unlock()
}

func (rt *Runtime) configSyncLoop(ctx context.Context, done chan struct{}) {
	defer close(done)

	// Fetch immediately on startup; if urmaild is not ready yet, log and retry every 30s.
	if err := rt.ReloadConfig(ctx); err != nil {
		rt.opts.Logger.Warn("initial runtime-config fetch failed; staying idle until next sync", "error", err)
	}

	ticker := time.NewTicker(rt.opts.ConfigSyncInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := rt.ReloadConfig(ctx); err != nil {
				rt.opts.Logger.Warn("background runtime-config sync failed", "error", err)
			}
		}
	}
}

// ReloadConfig fetches GET /runtime-config from urmaild and reconfigures the bot and poller.
func (rt *Runtime) ReloadConfig(ctx context.Context) error {
	rt.reloadingLock.Lock()
	defer rt.reloadingLock.Unlock()

	rc, err := rt.bot.backend.GetRuntimeConfig(ctx)
	if err != nil {
		return err
	}
	rt.ApplyConfig(rc)
	return nil
}

// ApplyConfig applies a RuntimeConfig and restarts/stops the polling loop if token, mode, or api_base_url changed.
func (rt *Runtime) ApplyConfig(rc RuntimeConfig) {
	rt.mu.Lock()
	defer rt.mu.Unlock()

	oldToken := rt.bot.currentBotToken()
	_, oldMode := rt.bot.StatusSnapshot()
	oldBaseURL := rt.apiBaseURL
	oldMiniApp := rt.bot.currentMiniAppURL()

	newToken := strings.TrimSpace(rc.BotToken)
	newMode := normalizeMode(rc.Mode)
	newBaseURL := strings.TrimRight(strings.TrimSpace(rc.APIBaseURL), "/")
	newMiniApp := strings.TrimSpace(rc.MiniAppURL)

	if setter, ok := rt.bot.telegram.(interface{ SetBaseURL(string) }); ok && newBaseURL != oldBaseURL {
		setter.SetBaseURL(newBaseURL)
	}
	rt.apiBaseURL = newBaseURL
	rt.bot.ApplyRuntimeConfig(rc)

	if newToken != "" && (oldToken != newToken || (newMiniApp != "" && newMiniApp != oldMiniApp)) {
		go rt.syncTelegramMenu(newToken, newMiniApp)
	}

	changed := oldToken != newToken || oldMode != newMode || oldBaseURL != newBaseURL
	if !changed && (newMode != ModePolling || newToken == "" || rt.pollCancel != nil) {
		return
	}

	// Stop existing poller before starting a new one or switching to webhook.
	rt.stopPollerLocked()

	if newMode == ModePolling && newToken != "" && rt.rootCtx != nil && rt.rootCtx.Err() == nil {
		rt.startPollerLocked(newToken)
	}
}

func (rt *Runtime) syncTelegramMenu(botToken, miniAppURL string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	effectiveMiniApp := strings.TrimSpace(miniAppURL)
	if effectiveMiniApp == "" {
		effectiveMiniApp = strings.TrimSpace(rt.bot.currentMiniAppURL())
	}
	hasMiniApp := strings.HasPrefix(effectiveMiniApp, "https://")

	zhCmds := defaultMenuCommands("zh-CN", hasMiniApp)
	enCmds := defaultMenuCommands("en", hasMiniApp)
	if err := rt.bot.telegram.SetMyCommands(ctx, botToken, "", zhCmds); err != nil {
		rt.opts.Logger.Warn("failed to set default telegram commands", "error", err)
	}
	if err := rt.bot.telegram.SetMyCommands(ctx, botToken, "zh", zhCmds); err != nil {
		rt.opts.Logger.Warn("failed to set zh telegram commands", "error", err)
	}
	if err := rt.bot.telegram.SetMyCommands(ctx, botToken, "en", enCmds); err != nil {
		rt.opts.Logger.Warn("failed to set en telegram commands", "error", err)
	}

	// Restore Telegram's bottom-left "≡ Menu / 菜单" command list button (type: "commands").
	// Mini App stays accessible from /start, /menu cards, email push cards, and Bot profile.
	if err := rt.bot.telegram.SetChatMenuButton(ctx, botToken, "", ""); err != nil {
		rt.opts.Logger.Warn("failed to set telegram chat menu button", "error", err)
	} else {
		rt.opts.Logger.Info("synced telegram bot commands and menu button", "menu_type", "commands")
	}
}

func (rt *Runtime) startPollerLocked(botToken string) {
	pCtx, cancel := context.WithCancel(rt.rootCtx)
	done := make(chan struct{})
	rt.pollCancel = cancel
	rt.pollDone = done
	go rt.pollLoop(pCtx, done, botToken)
}

func (rt *Runtime) stopPollerLocked() {
	if rt.pollCancel == nil {
		return
	}
	cancel := rt.pollCancel
	done := rt.pollDone
	rt.pollCancel = nil
	rt.pollDone = nil
	rt.mu.Unlock()
	cancel()
	if done != nil {
		<-done
	}
	rt.mu.Lock()
}

func (rt *Runtime) pollLoop(ctx context.Context, done chan struct{}, botToken string) {
	defer close(done)

	for {
		if ctx.Err() != nil {
			return
		}
		rt.mu.Lock()
		offset := rt.pollOffset
		rt.mu.Unlock()

		updates, err := rt.bot.telegram.GetUpdates(ctx, botToken, offset, rt.opts.PollTimeoutSec)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			rt.opts.Logger.Warn("telegram getUpdates failed", "error", err)
			timer := time.NewTimer(rt.opts.PollRetryDelay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			continue
		}

		for _, upd := range updates {
			if upd.UpdateID >= offset {
				offset = upd.UpdateID + 1
				rt.mu.Lock()
				if offset > rt.pollOffset {
					rt.pollOffset = offset
				}
				rt.mu.Unlock()
			}
			if err := rt.bot.HandleUpdate(ctx, upd); err != nil {
				rt.opts.Logger.Error("failed to handle polled telegram update", "update_id", upd.UpdateID, "error", err)
			}
		}
	}
}

// Handler returns the HTTP handler for /healthz, /internal/reload, /events, and Telegram webhooks.
func (rt *Runtime) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", rt.serveHealthz)
	mux.HandleFunc("POST /internal/reload", rt.serveInternalReload)
	mux.HandleFunc("POST /events", rt.serveEvents)
	mux.HandleFunc("POST /hooks/telegram/webhook", rt.serveTelegramWebhook)
	mux.HandleFunc("POST /telegram/webhook", rt.serveTelegramWebhook)
	return mux
}

func (rt *Runtime) serveHealthz(w http.ResponseWriter, _ *http.Request) {
	configured, mode := rt.bot.StatusSnapshot()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status":     "ok",
		"plugin":     "telegram-bot",
		"configured": configured,
		"mode":       mode,
	})
}

func (rt *Runtime) serveInternalReload(w http.ResponseWriter, r *http.Request) {
	if !rt.verifyPluginSecret(r.Header.Get("X-UrMail-Plugin-Secret")) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if err := rt.ReloadConfig(r.Context()); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	configured, mode := rt.bot.StatusSnapshot()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status":     "ok",
		"configured": configured,
		"mode":       mode,
	})
}

func (rt *Runtime) serveTelegramWebhook(w http.ResponseWriter, r *http.Request) {
	if secret := rt.bot.currentWebhookSecret(); secret != "" {
		got := r.Header.Get("X-Telegram-Bot-Api-Secret-Token")
		if !constantTimeEqualStr(got, secret) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
	}
	var upd TelegramUpdate
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&upd); err != nil {
		http.Error(w, "invalid update", http.StatusBadRequest)
		return
	}
	if err := rt.bot.HandleUpdate(r.Context(), upd); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (rt *Runtime) serveEvents(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}

	if !rt.authorizeEventRequest(r, body) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	var ev EventEnvelope
	if err := json.Unmarshal(body, &ev); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if err := rt.bot.HandleEvent(r.Context(), ev); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func (rt *Runtime) verifyPluginSecret(got string) bool {
	expected := strings.TrimSpace(rt.opts.PluginSecret)
	if expected == "" {
		return true
	}
	return constantTimeEqualStr(strings.TrimSpace(got), expected)
}

func (rt *Runtime) authorizeEventRequest(r *http.Request, body []byte) bool {
	pluginSecret := strings.TrimSpace(rt.opts.PluginSecret)
	hmacSecret := strings.TrimSpace(rt.opts.WebhookHMACSecret)

	// If neither secret is configured, allow (e.g. local dev/test without secrets).
	if pluginSecret == "" && hmacSecret == "" {
		return true
	}

	if gotPlugin := strings.TrimSpace(r.Header.Get("X-UrMail-Plugin-Secret")); gotPlugin != "" && pluginSecret != "" {
		if constantTimeEqualStr(gotPlugin, pluginSecret) {
			return true
		}
	}

	if hmacSecret != "" {
		msgID := strings.TrimSpace(r.Header.Get("webhook-id"))
		tsRaw := strings.TrimSpace(r.Header.Get("webhook-timestamp"))
		sigHeader := strings.TrimSpace(r.Header.Get("webhook-signature"))
		if msgID != "" && tsRaw != "" && sigHeader != "" {
			if verifyStandardWebhook(hmacSecret, msgID, tsRaw, sigHeader, body, rt.bot.nowFunc()) {
				return true
			}
		}
	}

	return false
}

func constantTimeEqualStr(a, b string) bool {
	if len(a) != len(b) || len(a) == 0 {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// verifyStandardWebhook verifies Standard Webhooks v1 signatures:
// header `webhook-signature` contains space-separated `v1,<base64>` entries over `<id>.<timestamp>.<body>`.
func verifyStandardWebhook(secret, msgID, tsRaw, sigHeader string, body []byte, now time.Time) bool {
	ts, err := strconv.ParseInt(tsRaw, 10, 64)
	if err != nil {
		return false
	}
	diff := now.Sub(time.Unix(ts, 0))
	if diff < -maxWebhookSkew || diff > maxWebhookSkew {
		return false
	}

	keyBytes := []byte(secret)
	if strings.HasPrefix(secret, "whsec_") {
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(secret, "whsec_"))
		if err != nil {
			return false
		}
		keyBytes = decoded
	}

	mac := hmac.New(sha256.New, keyBytes)
	mac.Write([]byte(msgID))
	mac.Write([]byte("."))
	mac.Write([]byte(tsRaw))
	mac.Write([]byte("."))
	mac.Write(body)
	expectedSig := base64.StdEncoding.EncodeToString(mac.Sum(nil))

	for _, part := range strings.Fields(sigHeader) {
		if !strings.HasPrefix(part, "v1,") {
			continue
		}
		gotSig := strings.TrimPrefix(part, "v1,")
		if constantTimeEqualStr(gotSig, expectedSig) {
			return true
		}
	}
	return false
}
