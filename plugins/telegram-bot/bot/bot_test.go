package bot_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/plugins/telegram-bot/bot"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return fn(r)
}

type sentTelegramMsg struct {
	BotToken string
	Req      bot.SendMessageRequest
}

type chatCommandCall struct {
	ChatID       int64
	LanguageCode string
	Commands     []bot.BotCommand
}

type inboxCall struct {
	ChatID     int64
	MailboxID  int64
	UnreadOnly bool
	Limit      int
	Offset     int
}

type pollCall struct {
	BotToken string
	BaseURL  string
	Offset   int64
	Timeout  int
}

type fakeTelegram struct {
	mu           sync.Mutex
	baseURL      string
	messages     []sentTelegramMsg
	edits        []bot.EditMessageRequest
	deleted      []int64
	callbacks    []string
	commands     [][]bot.BotCommand
	chatCommands []chatCommandCall
	menuButtons  []string
	pollCalls    []pollCall
	pollQueue    [][]bot.TelegramUpdate
}

func (f *fakeTelegram) SetBaseURL(u string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.baseURL = u
}

func (f *fakeTelegram) SendMessage(_ context.Context, botToken string, req bot.SendMessageRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.messages = append(f.messages, sentTelegramMsg{BotToken: botToken, Req: req})
	return nil
}

func (f *fakeTelegram) EditMessageText(_ context.Context, _ string, req bot.EditMessageRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.edits = append(f.edits, req)
	return nil
}

func (f *fakeTelegram) DeleteMessage(_ context.Context, _ string, _ int64, messageID int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted = append(f.deleted, messageID)
	return nil
}

func (f *fakeTelegram) SetMyCommands(_ context.Context, _ string, _ string, commands []bot.BotCommand) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.commands = append(f.commands, commands)
	return nil
}

func (f *fakeTelegram) SetChatCommands(_ context.Context, _ string, chatID int64, languageCode string, commands []bot.BotCommand) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := make([]bot.BotCommand, len(commands))
	copy(cp, commands)
	f.chatCommands = append(f.chatCommands, chatCommandCall{
		ChatID:       chatID,
		LanguageCode: languageCode,
		Commands:     cp,
	})
	return nil
}

func (f *fakeTelegram) SetChatMenuButton(_ context.Context, _ string, _ string, webAppURL string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.menuButtons = append(f.menuButtons, webAppURL)
	return nil
}

func (f *fakeTelegram) AnswerCallbackQuery(_ context.Context, botToken, callbackID, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.callbacks = append(f.callbacks, botToken+":"+callbackID+":"+text)
	return nil
}

func (f *fakeTelegram) GetUpdates(ctx context.Context, botToken string, offset int64, timeoutSec int) ([]bot.TelegramUpdate, error) {
	f.mu.Lock()
	f.pollCalls = append(f.pollCalls, pollCall{
		BotToken: botToken,
		BaseURL:  f.baseURL,
		Offset:   offset,
		Timeout:  timeoutSec,
	})
	if len(f.pollQueue) > 0 {
		batch := f.pollQueue[0]
		f.pollQueue = f.pollQueue[1:]
		f.mu.Unlock()
		return batch, nil
	}
	f.mu.Unlock()

	<-ctx.Done()
	return nil, ctx.Err()
}

func (f *fakeTelegram) last() (sentTelegramMsg, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.messages) == 0 {
		return sentTelegramMsg{}, false
	}
	return f.messages[len(f.messages)-1], true
}

func (f *fakeTelegram) all() []sentTelegramMsg {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]sentTelegramMsg, len(f.messages))
	copy(out, f.messages)
	return out
}

type fakeBackend struct {
	mu              sync.Mutex
	runtimeCfg      bot.RuntimeConfig
	runtimeErr      error
	dispatchByKey   map[string]bot.DispatchContext
	bindResults     map[string]bot.BindConsumeResult
	consumedTokens  []bot.BindConsumeRequest
	mailboxesByChat map[int64][]bot.MailboxBinding
	sessions        map[int64]*bot.ChatSession
	messagesByRef   map[string]bot.MailMessage
	summaryText     string
	quotaErr        error
	sentMails       []bot.SendMailRequest
	actions         []string
	challenges      []bot.LoginChallengeResponse
	opsStatus       bot.OpsStatus
	opsAuthChats    map[int64]bool
	panelChats      map[int64]bool
	unbindCalls     []bot.UnbindRequest
	inboxCalls      []inboxCall
	inboxByMailbox  map[int64][]bot.InboxMessageSummary
}

func newFakeBackend() *fakeBackend {
	return &fakeBackend{
		dispatchByKey:   make(map[string]bot.DispatchContext),
		bindResults:     make(map[string]bot.BindConsumeResult),
		mailboxesByChat: make(map[int64][]bot.MailboxBinding),
		sessions:        make(map[int64]*bot.ChatSession),
		messagesByRef:   make(map[string]bot.MailMessage),
		opsAuthChats:    map[int64]bool{9001: true},
		panelChats:      make(map[int64]bool),
		inboxByMailbox:  make(map[int64][]bot.InboxMessageSummary),
		summaryText:     "Concise AI summary",
		opsStatus: bot.OpsStatus{
			QueueDepth:       3,
			DeferredCount:    1,
			LastBackupStatus: "healthy",
			ServiceHealth:    map[string]string{"postfix": "healthy", "dovecot": "healthy"},
		},
	}
}

func refKey(mbID int64, folder string, uid, uv int64) string {
	return fmt.Sprintf("%d:%s:%d:%d", mbID, folder, uid, uv)
}

func (b *fakeBackend) GetRuntimeConfig(_ context.Context) (bot.RuntimeConfig, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.runtimeErr != nil {
		return bot.RuntimeConfig{}, b.runtimeErr
	}
	return b.runtimeCfg, nil
}

func (b *fakeBackend) GetDispatchContext(_ context.Context, eventType, tenantID, userID string, mailboxID int64) (bot.DispatchContext, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if dc, ok := b.dispatchByKey[eventType+":"+tenantID+":"+userID]; ok {
		return dc, nil
	}
	if dc, ok := b.dispatchByKey[tenantID]; ok {
		return dc, nil
	}
	return bot.DispatchContext{}, nil
}

func (b *fakeBackend) PreviewBindToken(_ context.Context, token string) (bot.BindPreviewResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	res, ok := b.bindResults[token]
	if !ok {
		return bot.BindPreviewResult{}, fmt.Errorf("invalid or expired token")
	}
	return bot.BindPreviewResult{
		Kind:           res.Kind,
		MailboxID:      res.MailboxID,
		MailboxAddress: res.MailboxAddress,
		Locale:         res.Locale,
		ExpiresAt:      time.Now().Add(5 * time.Minute),
	}, nil
}

func (b *fakeBackend) CancelBindToken(_ context.Context, _ string) error {
	return nil
}

func (b *fakeBackend) GetChatStatus(_ context.Context, chatID int64) (bot.ChatStatus, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	list := b.mailboxesByChat[chatID]
	out := make([]bot.MailboxBinding, len(list))
	copy(out, list)
	return bot.ChatStatus{
		Mailboxes:     out,
		HasPanel:      b.panelChats[chatID],
		OpsAuthorized: b.opsAuthChats[chatID],
	}, nil
}

func (b *fakeBackend) ToggleMailboxNotify(_ context.Context, chatID, mailboxID int64, notifyEnabled bool) (bot.MailboxBinding, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	list := b.mailboxesByChat[chatID]
	for i := range list {
		if list[i].MailboxID == mailboxID {
			list[i].NotifyEnabled = notifyEnabled
			b.mailboxesByChat[chatID] = list
			return list[i], nil
		}
	}
	return bot.MailboxBinding{}, fmt.Errorf("mailbox not found")
}

func (b *fakeBackend) ListInbox(_ context.Context, chatID, mailboxID int64, unreadOnly bool, limit, offset int) (bot.InboxPageResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.inboxCalls = append(b.inboxCalls, inboxCall{
		ChatID:     chatID,
		MailboxID:  mailboxID,
		UnreadOnly: unreadOnly,
		Limit:      limit,
		Offset:     offset,
	})
	list := b.mailboxesByChat[chatID]
	if len(list) == 0 {
		return bot.InboxPageResult{}, bot.ErrNotBound
	}
	selected := list[0]
	for _, mb := range list {
		if mb.IsDefault {
			selected = mb
			break
		}
	}
	if mailboxID > 0 {
		for _, mb := range list {
			if mb.MailboxID == mailboxID {
				selected = mb
				break
			}
		}
		if selected.MailboxID != mailboxID {
			selected.MailboxID = mailboxID
		}
	}
	allMsgs, hasCustom := b.inboxByMailbox[selected.MailboxID]
	if !hasCustom {
		allMsgs = []bot.InboxMessageSummary{
			{UID: 101, Subject: "Project Alpha", From: "sender@partner.com", Unread: true},
		}
	}
	var filtered []bot.InboxMessageSummary
	for _, m := range allMsgs {
		if unreadOnly && !m.Unread {
			continue
		}
		filtered = append(filtered, m)
	}
	total := len(filtered)
	start := offset
	if start > total {
		start = total
	}
	end := start + limit
	if limit <= 0 || end > total {
		end = total
	}
	return bot.InboxPageResult{
		MailboxID:      selected.MailboxID,
		MailboxAddress: selected.MailboxAddress,
		Folder:         "INBOX",
		Total:          total,
		HasMore:        end < total,
		Messages:       filtered[start:end],
	}, nil
}

func (b *fakeBackend) ConsumeBindToken(_ context.Context, req bot.BindConsumeRequest) (bot.BindConsumeResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.consumedTokens = append(b.consumedTokens, req)
	res, ok := b.bindResults[req.Token]
	if !ok {
		return bot.BindConsumeResult{}, fmt.Errorf("invalid or expired token")
	}
	if res.Kind == "panel" {
		b.panelChats[req.TelegramChatID] = true
	}
	if res.Kind == "mailbox" {
		b.mailboxesByChat[req.TelegramChatID] = append(b.mailboxesByChat[req.TelegramChatID], bot.MailboxBinding{
			TenantID:       res.TenantID,
			MailboxID:      res.MailboxID,
			MailboxAddress: res.MailboxAddress,
			TelegramChatID: req.TelegramChatID,
			TelegramUserID: req.TelegramUserID,
			Locale:         res.Locale,
			IsDefault:      len(b.mailboxesByChat[req.TelegramChatID]) == 0,
			NotifyEnabled:  true,
		})
	}
	return res, nil
}

func (b *fakeBackend) ListMailboxes(_ context.Context, chatID int64) ([]bot.MailboxBinding, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	list := b.mailboxesByChat[chatID]
	out := make([]bot.MailboxBinding, len(list))
	copy(out, list)
	return out, nil
}

func (b *fakeBackend) UseMailbox(_ context.Context, req bot.UseMailboxRequest) (bot.MailboxBinding, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	list := b.mailboxesByChat[req.TelegramChatID]
	var found *bot.MailboxBinding
	for i := range list {
		list[i].IsDefault = strings.EqualFold(list[i].MailboxAddress, req.Email)
		if list[i].IsDefault {
			cp := list[i]
			found = &cp
		}
	}
	b.mailboxesByChat[req.TelegramChatID] = list
	if found == nil {
		return bot.MailboxBinding{}, fmt.Errorf("mailbox not found")
	}
	return *found, nil
}

func (b *fakeBackend) Unbind(_ context.Context, req bot.UnbindRequest) (bot.UnbindResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.unbindCalls = append(b.unbindCalls, req)
	list := b.mailboxesByChat[req.TelegramChatID]
	locale := "zh-CN"
	if len(list) > 0 && list[0].Locale != "" {
		locale = list[0].Locale
	}
	if req.Target == "panel" {
		if b.panelChats[req.TelegramChatID] {
			delete(b.panelChats, req.TelegramChatID)
			return bot.UnbindResult{RemovedCount: 1, Locale: locale}, nil
		}
		return bot.UnbindResult{RemovedCount: 0, Locale: locale}, nil
	}
	if req.Target == "" || req.Target == "all" {
		n := len(list)
		delete(b.mailboxesByChat, req.TelegramChatID)
		return bot.UnbindResult{RemovedCount: n, Locale: locale}, nil
	}
	var kept []bot.MailboxBinding
	removed := 0
	for _, mb := range list {
		if strings.EqualFold(mb.MailboxAddress, req.Target) || strconv.FormatInt(mb.MailboxID, 10) == req.Target {
			removed++
		} else {
			kept = append(kept, mb)
		}
	}
	b.mailboxesByChat[req.TelegramChatID] = kept
	return bot.UnbindResult{RemovedCount: removed, Locale: locale}, nil
}

func (b *fakeBackend) GetSession(_ context.Context, chatID int64) (*bot.ChatSession, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s, ok := b.sessions[chatID]
	if !ok {
		return nil, nil
	}
	cp := *s
	return &cp, nil
}

func (b *fakeBackend) PutSession(_ context.Context, sess bot.ChatSession) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	cp := sess
	b.sessions[sess.TelegramChatID] = &cp
	return nil
}

func (b *fakeBackend) DeleteSession(_ context.Context, chatID int64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.sessions[chatID]; !ok {
		return fmt.Errorf("no session")
	}
	delete(b.sessions, chatID)
	return nil
}

func (b *fakeBackend) ReadMail(_ context.Context, ref bot.MailRef) (bot.MailMessage, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	m, ok := b.messagesByRef[refKey(ref.MailboxID, ref.Folder, ref.UID, ref.UIDValidity)]
	if !ok {
		return bot.MailMessage{}, fmt.Errorf("not found")
	}
	if m.TenantID == "t-notify-only" || m.TenantID == "t-summary" {
		return bot.MailMessage{}, bot.ErrPolicyDenied
	}
	return m, nil
}

func (b *fakeBackend) SummarizeMail(_ context.Context, ref bot.MailRef) (bot.SummarizeResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if m, ok := b.messagesByRef[refKey(ref.MailboxID, ref.Folder, ref.UID, ref.UIDValidity)]; ok && m.TenantID == "t-notify-only" {
		return bot.SummarizeResult{}, bot.ErrPolicyDenied
	}
	if b.quotaErr != nil {
		return bot.SummarizeResult{}, b.quotaErr
	}
	return bot.SummarizeResult{Summary: b.summaryText, QuotaRemaining: 10}, nil
}

func (b *fakeBackend) SendMail(_ context.Context, req bot.SendMailRequest) (bot.SendMailResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if list := b.mailboxesByChat[req.TelegramChatID]; len(list) == 0 {
		return bot.SendMailResult{}, bot.ErrNotBound
	}
	b.sentMails = append(b.sentMails, req)
	return bot.SendMailResult{MessageID: "sent-999"}, nil
}

func (b *fakeBackend) MailAction(_ context.Context, action string, ref bot.MailRef) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.actions = append(b.actions, fmt.Sprintf("%s:%d:%s:%d:%d", action, ref.MailboxID, ref.Folder, ref.UID, ref.UIDValidity))
	return nil
}

func (b *fakeBackend) RespondLoginChallenge(_ context.Context, req bot.LoginChallengeResponse) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.challenges = append(b.challenges, req)
	return nil
}

func (b *fakeBackend) GetOpsStatus(_ context.Context, chatID int64) (bot.OpsStatus, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.opsAuthChats[chatID] {
		return bot.OpsStatus{}, bot.ErrUnauthorizedOps
	}
	return b.opsStatus, nil
}

func TestIdleStartupWithoutTokenAndHealthz(t *testing.T) {
	tg := &fakeTelegram{}
	backend := newFakeBackend()
	backend.runtimeErr = fmt.Errorf("urmaild starting up")

	b, err := bot.New(bot.Config{
		BotToken: "", // empty token MUST NOT fail
		Mode:     bot.ModeWebhook,
		Telegram: tg,
		Backend:  backend,
	})
	if err != nil {
		t.Fatalf("expected idle startup without token to succeed, got %v", err)
	}

	rt := bot.NewRuntime(b, bot.RuntimeOptions{
		PluginSecret:       "plugin-sec",
		ConfigSyncInterval: time.Hour,
	})
	h := rt.Handler()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on /healthz, got %d", rec.Code)
	}
	var payload map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode /healthz: %v", err)
	}
	if payload["configured"] != false || payload["mode"] != "webhook" {
		t.Fatalf("unexpected /healthz payload: %+v", payload)
	}
}

func TestDynamicReloadAndWebhookPollingModeSwitching(t *testing.T) {
	tg := &fakeTelegram{
		pollQueue: [][]bot.TelegramUpdate{
			{
				{
					UpdateID: 100,
					Message: &bot.TelegramMessage{
						Chat: bot.TelegramChat{ID: 555},
						From: &bot.TelegramUser{ID: 555, LanguageCode: "en"},
						Text: "/help",
					},
				},
			},
		},
	}
	backend := newFakeBackend()
	backend.runtimeCfg = bot.RuntimeConfig{
		Configured:    true,
		BotToken:      "tok-poll-1",
		Mode:          bot.ModePolling,
		APIBaseURL:    "https://proxy.tg.local",
		WebhookSecret: "wh-sec-1",
	}

	b, err := bot.New(bot.Config{Telegram: tg, Backend: backend})
	if err != nil {
		t.Fatal(err)
	}
	rt := bot.NewRuntime(b, bot.RuntimeOptions{
		PluginSecret:       "plug-sec",
		ConfigSyncInterval: time.Hour,
		PollTimeoutSec:     25,
		PollRetryDelay:     10 * time.Millisecond,
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rt.Start(ctx)
	defer rt.Stop()

	// Wait for initial polling update to be processed.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(tg.all()) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	tg.mu.Lock()
	if len(tg.pollCalls) == 0 || tg.pollCalls[0].Timeout != 25 || tg.pollCalls[0].BaseURL != "https://proxy.tg.local" {
		tg.mu.Unlock()
		t.Fatalf("expected polling call with timeout=25 and custom base URL, got %+v", tg.pollCalls)
	}
	tg.mu.Unlock()

	// Unauthorized /internal/reload must fail.
	h := rt.Handler()
	unauthRec := httptest.NewRecorder()
	h.ServeHTTP(unauthRec, httptest.NewRequest(http.MethodPost, "/internal/reload", nil))
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on unauthorized reload, got %d", unauthRec.Code)
	}

	// Switch to webhook mode via /internal/reload.
	backend.mu.Lock()
	backend.runtimeCfg = bot.RuntimeConfig{
		Configured:    true,
		BotToken:      "tok-wh-2",
		Mode:          bot.ModeWebhook,
		WebhookSecret: "tg-secret-xyz",
		APIBaseURL:    "https://api.telegram.org",
	}
	backend.mu.Unlock()

	reloadReq := httptest.NewRequest(http.MethodPost, "/internal/reload", nil)
	reloadReq.Header.Set("X-UrMail-Plugin-Secret", "plug-sec")
	reloadRec := httptest.NewRecorder()
	h.ServeHTTP(reloadRec, reloadReq)
	if reloadRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on reload, got %d: %s", reloadRec.Code, reloadRec.Body.String())
	}

	// Verify /healthz reflects new mode.
	hzRec := httptest.NewRecorder()
	h.ServeHTTP(hzRec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if !strings.Contains(hzRec.Body.String(), `"mode":"webhook"`) {
		t.Fatalf("expected webhook mode in /healthz, got %s", hzRec.Body.String())
	}

	// Verify /hooks/telegram/webhook and alias /telegram/webhook enforce X-Telegram-Bot-Api-Secret-Token.
	updBody, _ := json.Marshal(bot.TelegramUpdate{
		UpdateID: 101,
		Message: &bot.TelegramMessage{
			Chat: bot.TelegramChat{ID: 556},
			From: &bot.TelegramUser{ID: 556, LanguageCode: "zh-CN"},
			Text: "/help",
		},
	})
	for _, path := range []string{"/hooks/telegram/webhook", "/telegram/webhook"} {
		badReq := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(updBody))
		badReq.Header.Set("X-Telegram-Bot-Api-Secret-Token", "wrong")
		badRec := httptest.NewRecorder()
		h.ServeHTTP(badRec, badReq)
		if badRec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 on %s with bad secret, got %d", path, badRec.Code)
		}

		okReq := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(updBody))
		okReq.Header.Set("X-Telegram-Bot-Api-Secret-Token", "tg-secret-xyz")
		okRec := httptest.NewRecorder()
		h.ServeHTTP(okRec, okReq)
		if okRec.Code != http.StatusOK {
			t.Fatalf("expected 200 on %s with valid secret, got %d", path, okRec.Code)
		}
	}
}

func TestEventAuthAndCrossTenantPolicyWithCompactCallbacks(t *testing.T) {
	tg := &fakeTelegram{}
	backend := newFakeBackend()
	now := time.Unix(1750000000, 0).UTC()

	// Tenant A: notify_only (even if auto_summary_on_match=true, MUST NOT summarize or show sum/rd/rp).
	backend.dispatchByKey["tA"] = bot.DispatchContext{
		Tenant: bot.TenantConfig{
			TenantID:      "tA",
			Enabled:       true,
			ContentPolicy: bot.PolicyNotifyOnly,
		},
		MailboxBindings: []bot.MailboxBinding{
			{
				TenantID:           "tA",
				MailboxID:          999888777,
				MailboxAddress:     "alice@tA.com",
				TelegramChatID:     1001,
				Locale:             "en",
				NotifyEnabled:      true,
				AutoSummaryOnMatch: true,
			},
		},
	}

	// Tenant B: allow_send with auto_summary_on_match=true and long Unicode folder name.
	longUnicodeFolder := "Archive/2026/重要项目-财务与法务归档-超长文件夹名称测试"
	backend.dispatchByKey["tB"] = bot.DispatchContext{
		Tenant: bot.TenantConfig{
			TenantID:      "tB",
			Enabled:       true,
			ContentPolicy: bot.PolicyAllowSend,
		},
		MailboxBindings: []bot.MailboxBinding{
			{
				TenantID:           "tB",
				MailboxID:          123456789012,
				MailboxAddress:     "bob@tB.com",
				TelegramChatID:     2002,
				Locale:             "zh-CN",
				NotifyEnabled:      true,
				AutoSummaryOnMatch: true,
			},
		},
	}

	b, err := bot.New(bot.Config{
		BotToken: "plat-tok",
		Telegram: tg,
		Backend:  backend,
		Now:      func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}

	hmacSecret := "whsec_" + base64.StdEncoding.EncodeToString([]byte("super-secret-key-bytes"))
	rt := bot.NewRuntime(b, bot.RuntimeOptions{
		PluginSecret:      "plug-sec",
		WebhookHMACSecret: hmacSecret,
	})
	h := rt.Handler()

	// 1. Send event for tA via Standard Webhooks HMAC signature.
	evAData, _ := json.Marshal(bot.MessageReceivedData{
		MailboxID:   999888777,
		From:        "ceo@example.com",
		Subject:     "Secret Merger",
		Folder:      "INBOX",
		UID:         42,
		UIDValidity: 17000001,
		Attachments: []bot.AttachmentMeta{
			{Filename: "term-sheet.pdf", SizeBytes: 12288},
		},
	})
	evABody, _ := json.Marshal(bot.EventEnvelope{
		ID:       "ev-1",
		Type:     bot.EventMessageReceived,
		TenantID: "tA",
		Data:     evAData,
	})

	msgID := "msg_1_1"
	ts := fmt.Sprintf("%d", now.Unix())
	keyBytes, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(hmacSecret, "whsec_"))
	mac := hmac.New(sha256.New, keyBytes)
	mac.Write([]byte(msgID + "." + ts + "."))
	mac.Write(evABody)
	sig := "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil))

	reqA := httptest.NewRequest(http.MethodPost, "/events", bytes.NewReader(evABody))
	reqA.Header.Set("webhook-id", msgID)
	reqA.Header.Set("webhook-timestamp", ts)
	reqA.Header.Set("webhook-signature", sig)
	recA := httptest.NewRecorder()
	h.ServeHTTP(recA, reqA)
	if recA.Code != http.StatusAccepted {
		t.Fatalf("expected 202 for Standard Webhooks signed event, got %d: %s", recA.Code, recA.Body.String())
	}

	// Verify tA notification: metadata + attachment only, NO summary, only ac:* buttons, and <= 64 bytes.
	msgA, ok := tg.last()
	if !ok {
		t.Fatal("expected message for tA")
	}
	if !strings.Contains(msgA.Req.Text, "term-sheet.pdf (12 KB)") {
		t.Fatalf("expected attachment metadata in card, got %q", msgA.Req.Text)
	}
	if strings.Contains(msgA.Req.Text, "Concise AI summary") {
		t.Fatalf("notify_only tenant MUST NOT receive AI summary, got %q", msgA.Req.Text)
	}
	if len(msgA.Req.Buttons) != 1 {
		t.Fatalf("expected only 1 row of quick action buttons for notify_only, got %d rows", len(msgA.Req.Buttons))
	}
	for _, btn := range msgA.Req.Buttons[0] {
		if !strings.HasPrefix(btn.CallbackData, "ac:") || !strings.Contains(btn.CallbackData, ":999888777:I:42:17000001") {
			t.Fatalf("expected compact INBOX code 'I' in %q", btn.CallbackData)
		}
		if len(btn.CallbackData) > 64 {
			t.Fatalf("callback_data exceeds 64 bytes: %d (%q)", len(btn.CallbackData), btn.CallbackData)
		}
	}

	// 2. Send event for tB via X-UrMail-Plugin-Secret with long Unicode folder.
	evBData, _ := json.Marshal(bot.MessageReceivedData{
		MailboxID:   123456789012,
		From:        "partner@tB.com",
		Subject:     "合同审核",
		Folder:      longUnicodeFolder,
		UID:         987654321,
		UIDValidity: 17000009,
	})
	evBBody, _ := json.Marshal(bot.EventEnvelope{
		ID:       "ev-2",
		Type:     bot.EventMessageReceived,
		TenantID: "tB",
		Data:     evBData,
	})
	reqB := httptest.NewRequest(http.MethodPost, "/events", bytes.NewReader(evBBody))
	reqB.Header.Set("X-UrMail-Plugin-Secret", "plug-sec")
	recB := httptest.NewRecorder()
	h.ServeHTTP(recB, reqB)
	if recB.Code != http.StatusAccepted {
		t.Fatalf("expected 202 for plugin-secret event, got %d", recB.Code)
	}

	msgB, _ := tg.last()
	if !strings.Contains(msgB.Req.Text, "Concise AI summary") {
		t.Fatalf("expected auto AI summary for allow_send + auto_summary_on_match, got %q", msgB.Req.Text)
	}
	if msgB.Req.ParseMode != "HTML" {
		t.Fatalf("expected HTML parse_mode for new email notification, got %q", msgB.Req.ParseMode)
	}
	if len(msgB.Req.Buttons) != 2 || len(msgB.Req.Buttons[0]) != 4 || len(msgB.Req.Buttons[1]) != 1 || !strings.HasPrefix(msgB.Req.Buttons[1][0].CallbackData, "sum:") {
		t.Fatalf("expected compact 2-row buttons (4 quick actions + sum), got %+v", msgB.Req.Buttons)
	}
	for _, row := range msgB.Req.Buttons {
		for _, btn := range row {
			if len(btn.CallbackData) > 64 {
				t.Fatalf("callback_data exceeds 64 bytes (%d): %q", len(btn.CallbackData), btn.CallbackData)
			}
		}
	}

	// 3. Unauthorized /events must be rejected with 401.
	badRec := httptest.NewRecorder()
	h.ServeHTTP(badRec, httptest.NewRequest(http.MethodPost, "/events", bytes.NewReader(evBBody)))
	if badRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unsigned /events, got %d", badRec.Code)
	}
}

func TestDeepLinkBindCommandsAndConversationalReply(t *testing.T) {
	tg := &fakeTelegram{}
	backend := newFakeBackend()
	backend.bindResults["tok-abc"] = bot.BindConsumeResult{
		Kind:           "mailbox",
		TenantID:       "t1",
		MailboxID:      42,
		MailboxAddress: "alice@example.com",
		Locale:         "zh-CN",
	}
	backend.bindResults["tok-en"] = bot.BindConsumeResult{
		Kind:           "mailbox",
		TenantID:       "t1",
		MailboxID:      43,
		MailboxAddress: "work@example.com",
		Locale:         "en",
	}
	backend.messagesByRef[refKey(42, "INBOX", 101, 202)] = bot.MailMessage{
		TenantID:    "t1",
		MailboxID:   42,
		Folder:      "INBOX",
		UID:         101,
		UIDValidity: 202,
		From:        "sender@partner.com",
		Subject:     "Project Alpha",
		BodyText:    "Please review the attached proposal.",
	}

	b, err := bot.New(bot.Config{BotToken: "plat-tok", Telegram: tg, Backend: backend})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// 1. Deep Link /start bind_tok-abc -> sends preview confirmation card first (does NOT consume yet)
	if err := b.HandleUpdate(ctx, bot.TelegramUpdate{
		Message: &bot.TelegramMessage{
			Chat: bot.TelegramChat{ID: 7001, Type: "private"},
			From: &bot.TelegramUser{ID: 7001, Username: "alice"},
			Text: "/start bind_tok-abc",
		},
	}); err != nil {
		t.Fatal(err)
	}
	if len(backend.consumedTokens) != 0 {
		t.Fatalf("expected bind token not to be consumed before confirmation")
	}
	m1, _ := tg.last()
	if !strings.Contains(m1.Req.Text, "alice@example.com") || len(m1.Req.Buttons) != 1 || len(m1.Req.Buttons[0]) != 2 {
		t.Fatalf("expected bind confirmation card with 2 buttons, got text=%q buttons=%+v", m1.Req.Text, m1.Req.Buttons)
	}
	confirmCB := m1.Req.Buttons[0][0].CallbackData
	if err := b.HandleUpdate(ctx, bot.TelegramUpdate{
		CallbackQuery: &bot.TelegramCallbackQuery{
			ID:      "cb-bind-1",
			From:    bot.TelegramUser{ID: 7001, Username: "alice"},
			Message: &bot.TelegramMessage{MessageID: 10, Chat: bot.TelegramChat{ID: 7001, Type: "private"}},
			Data:    confirmCB,
		},
	}); err != nil {
		t.Fatal(err)
	}
	if len(backend.consumedTokens) != 1 {
		t.Fatalf("expected 1 consumed token after confirm, got %d", len(backend.consumedTokens))
	}
	if len(tg.edits) == 0 || !strings.Contains(tg.edits[len(tg.edits)-1].Text, "alice@example.com") || !strings.Contains(tg.edits[len(tg.edits)-1].Text, "已成功绑定") {
		t.Fatalf("unexpected zh-CN bind edit reply: %+v", tg.edits)
	}

	// 2. Bind second mailbox in English (preview + confirm) + /mailboxes + /use
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		Message: &bot.TelegramMessage{
			Chat: bot.TelegramChat{ID: 7001, Type: "private"},
			From: &bot.TelegramUser{ID: 7001},
			Text: "/bind tok-en",
		},
	})
	m2Prev, _ := tg.last()
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		CallbackQuery: &bot.TelegramCallbackQuery{
			ID:      "cb-bind-2",
			From:    bot.TelegramUser{ID: 7001},
			Message: &bot.TelegramMessage{MessageID: 11, Chat: bot.TelegramChat{ID: 7001, Type: "private"}},
			Data:    m2Prev.Req.Buttons[0][0].CallbackData,
		},
	})
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		Message: &bot.TelegramMessage{
			Chat: bot.TelegramChat{ID: 7001},
			Text: "/mailboxes",
		},
	})
	mBoxes, _ := tg.last()
	if !strings.Contains(mBoxes.Req.Text, "alice@example.com") || !strings.Contains(mBoxes.Req.Text, "work@example.com") {
		t.Fatalf("expected both mailboxes listed, got %q", mBoxes.Req.Text)
	}
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		Message: &bot.TelegramMessage{
			Chat: bot.TelegramChat{ID: 7001},
			Text: "/use work@example.com",
		},
	})
	mUse, _ := tg.last()
	if !strings.Contains(mUse.Req.Text, "work@example.com") {
		t.Fatalf("expected /use confirmation, got %q", mUse.Req.Text)
	}

	// 3. Conversational Reply: click rp:42:I:101:202 -> PUT /session -> type text -> POST /mail/send -> DELETE /session
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		CallbackQuery: &bot.TelegramCallbackQuery{
			ID:      "cb-rp",
			From:    bot.TelegramUser{ID: 7001},
			Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: 7001}},
			Data:    "rp:42:I:101:202",
		},
	})
	mPrompt, _ := tg.last()
	if !strings.Contains(mPrompt.Req.Text, "sender@partner.com") || !strings.Contains(mPrompt.Req.Text, "Re: Project Alpha") {
		t.Fatalf("expected reply prompt, got %q", mPrompt.Req.Text)
	}

	// Send non-command reply text.
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		Message: &bot.TelegramMessage{
			Chat: bot.TelegramChat{ID: 7001},
			From: &bot.TelegramUser{ID: 7001},
			Text: "Looks good, approved!",
		},
	})
	mSent, _ := tg.last()
	if !strings.Contains(mSent.Req.Text, "sent-999") {
		t.Fatalf("expected reply sent confirmation, got %q", mSent.Req.Text)
	}
	if len(backend.sentMails) != 1 || backend.sentMails[0].Body != "Looks good, approved!" || backend.sentMails[0].ReplyUID != 101 {
		t.Fatalf("unexpected sent mail: %+v", backend.sentMails)
	}
	if s, _ := backend.GetSession(ctx, 7001); s != nil {
		t.Fatalf("expected session deleted after conversational reply, got %+v", s)
	}

	// 4. /compose and /unbind
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		Message: &bot.TelegramMessage{
			Chat: bot.TelegramChat{ID: 7001},
			Text: "/compose bob@partner.com | Hello | Quick check",
		},
	})
	if len(backend.sentMails) != 2 || backend.sentMails[1].Subject != "Hello" {
		t.Fatalf("expected /compose to send email, got %+v", backend.sentMails)
	}
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		Message: &bot.TelegramMessage{
			Chat: bot.TelegramChat{ID: 7001},
			Text: "/unbind all",
		},
	})
	mUnbind, _ := tg.last()
	if !strings.Contains(mUnbind.Req.Text, "2") {
		t.Fatalf("expected 2 bindings removed, got %q", mUnbind.Req.Text)
	}
}

func TestPushMFACallbacksAndOpsAlerts(t *testing.T) {
	tg := &fakeTelegram{}
	backend := newFakeBackend()
	backend.dispatchByKey[bot.EventAuthLoginChallenge+":t1:u1"] = bot.DispatchContext{
		Tenant: bot.TenantConfig{TenantID: "t1", Enabled: true},
		PanelBindings: []bot.PanelBinding{
			{UserID: "u1", TelegramChatID: 8001, Locale: "en"},
		},
	}

	b, err := bot.New(bot.Config{
		BotToken:           "plat-tok",
		PlatformOpsChatIDs: []int64{9001},
		Telegram:           tg,
		Backend:            backend,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	chalRaw, _ := json.Marshal(bot.LoginChallengeData{
		ChallengeID: "chal-abc-123",
		Email:       "admin@t1.com",
		IP:          "198.51.100.10",
		UserAgent:   "Safari/18.0",
	})
	if err := b.HandleEvent(ctx, bot.EventEnvelope{
		Type:     bot.EventAuthLoginChallenge,
		TenantID: "t1",
		UserID:   "u1",
		Data:     chalRaw,
	}); err != nil {
		t.Fatal(err)
	}

	chalMsg, ok := tg.last()
	if !ok || len(chalMsg.Req.Buttons) != 1 || len(chalMsg.Req.Buttons[0]) != 2 {
		t.Fatalf("expected Push MFA buttons, got %+v", chalMsg)
	}
	if chalMsg.Req.Buttons[0][0].CallbackData != "mfa:y:chal-abc-123" || chalMsg.Req.Buttons[0][1].CallbackData != "mfa:n:chal-abc-123" {
		t.Fatalf("unexpected MFA callback_data: %+v", chalMsg.Req.Buttons[0])
	}

	// Approve & Deny callbacks
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		CallbackQuery: &bot.TelegramCallbackQuery{
			ID:      "cb-1",
			From:    bot.TelegramUser{ID: 8001, LanguageCode: "en"},
			Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: 8001}},
			Data:    "mfa:y:chal-abc-123",
		},
	})
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		CallbackQuery: &bot.TelegramCallbackQuery{
			ID:      "cb-2",
			From:    bot.TelegramUser{ID: 8001, LanguageCode: "en"},
			Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: 8001}},
			Data:    "mfa:n:chal-abc-456",
		},
	})
	if len(backend.challenges) != 2 || !backend.challenges[0].Approved || backend.challenges[1].Approved {
		t.Fatalf("unexpected challenge decisions: %+v", backend.challenges)
	}

	// /ops authorized vs unauthorized
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: 9001}, From: &bot.TelegramUser{LanguageCode: "en"}, Text: "/ops"},
	})
	opsMsg, _ := tg.last()
	if !strings.Contains(opsMsg.Req.Text, "Queue Depth: 3") {
		t.Fatalf("unexpected /ops output: %q", opsMsg.Req.Text)
	}

	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: 8001}, From: &bot.TelegramUser{LanguageCode: "en"}, Text: "/ops"},
	})
	deniedMsg, _ := tg.last()
	if !strings.Contains(deniedMsg.Req.Text, "Unauthorized") {
		t.Fatalf("expected unauthorized ops reply, got %q", deniedMsg.Req.Text)
	}

	// Unused atomic import guard: ensure concurrent HandleUpdate safety.
	var wg sync.WaitGroup
	var counter atomic.Int32
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
				Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: int64(10000 + i)}, Text: "/help"},
			})
			counter.Add(1)
		}(i)
	}
	wg.Wait()
	if counter.Load() != 10 {
		t.Fatalf("expected 10 concurrent updates")
	}
}

func TestSecurityGatingAndMiniAppButtons(t *testing.T) {
	tg := &fakeTelegram{}
	backend := newFakeBackend()
	backend.bindResults["tok-sec"] = bot.BindConsumeResult{
		Kind:           "mailbox",
		TenantID:       "t1",
		MailboxID:      42,
		MailboxAddress: "alice@example.com",
		Locale:         "zh-CN",
	}

	b, err := bot.New(bot.Config{
		BotToken:   "plat-tok",
		MiniAppURL: "https://box.urmail.cn/tg-app",
		Telegram:   tg,
		Backend:    backend,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// 1. Unbound user calling /inbox or /mailboxes is blocked and given Mini App CTA.
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: 5555, Type: "private"}, Text: "/inbox"},
	})
	mUnbound, _ := tg.last()
	if !strings.Contains(mUnbound.Req.Text, "请先绑定") || len(mUnbound.Req.Buttons) == 0 || mUnbound.Req.Buttons[0][0].WebApp == nil {
		t.Fatalf("expected BindRequired + MiniApp button, got %+v", mUnbound.Req)
	}

	// 2. /bind in a group chat is rejected and message deletion is attempted.
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		Message: &bot.TelegramMessage{
			MessageID: 888,
			Chat:      bot.TelegramChat{ID: -100999, Type: "supergroup"},
			Text:      "/bind tok-sec",
		},
	})
	mGroup, _ := tg.last()
	if !strings.Contains(mGroup.Req.Text, "私聊") || len(tg.deleted) != 1 || tg.deleted[0] != 888 {
		t.Fatalf("expected group rejection + deleteMessage(888), got text=%q deleted=%v", mGroup.Req.Text, tg.deleted)
	}

	// 3. Cancel bind confirmation flow.
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: 5555, Type: "private"}, Text: "/bind tok-sec"},
	})
	mPrev, _ := tg.last()
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		CallbackQuery: &bot.TelegramCallbackQuery{
			ID:      "cb-cancel",
			Message: &bot.TelegramMessage{MessageID: 99, Chat: bot.TelegramChat{ID: 5555, Type: "private"}},
			Data:    mPrev.Req.Buttons[0][1].CallbackData,
		},
	})
	if len(backend.consumedTokens) != 0 {
		t.Fatalf("expected cancelled bind not to consume token")
	}
}

func TestStrictRoleBasedAuthorizationAndCallbacks(t *testing.T) {
	tg := &fakeTelegram{}
	backend := newFakeBackend()
	backend.bindResults["tok-own"] = bot.BindConsumeResult{
		Kind:           "mailbox",
		TenantID:       "t1",
		MailboxID:      42,
		MailboxAddress: "alice@example.com",
		Locale:         "zh-CN",
	}
	backend.mailboxesByChat[7001] = []bot.MailboxBinding{{MailboxID: 42, MailboxAddress: "alice@example.com", IsDefault: true, NotifyEnabled: true}}
	backend.panelChats[7002] = true

	b, err := bot.New(bot.Config{
		BotToken:   "plat-tok",
		MiniAppURL: "https://box.urmail.cn/tg-app",
		Telegram:   tg,
		Backend:    backend,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// 1. Unbound user /help gets HelpUnbound only (no /ops, /inbox, /compose).
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: 6001, Type: "private"}, From: &bot.TelegramUser{ID: 6001, LanguageCode: "en"}, Text: "/help"},
	})
	m, _ := tg.last()
	if !strings.Contains(m.Req.Text, "/bind") || strings.Contains(m.Req.Text, "/ops") || strings.Contains(m.Req.Text, "/inbox") || strings.Contains(m.Req.Text, "/compose") {
		t.Fatalf("unbound /help leaked privileged commands: %q", m.Req.Text)
	}

	// 2. Unbound user calling unknown command gets BindRequired (not UnknownCommand).
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: 6001, Type: "private"}, From: &bot.TelegramUser{ID: 6001, LanguageCode: "en"}, Text: "/randomcmd"},
	})
	m, _ = tg.last()
	if !strings.Contains(m.Req.Text, "Please bind") {
		t.Fatalf("expected BindRequired for unbound unknown command, got %q", m.Req.Text)
	}

	// 3. Bound non-ops mailbox user /help excludes /ops, and /ops returns OpsUnauthorized.
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: 7001, Type: "private"}, From: &bot.TelegramUser{ID: 7001, LanguageCode: "en"}, Text: "/help"},
	})
	m, _ = tg.last()
	if !strings.Contains(m.Req.Text, "/inbox") || strings.Contains(m.Req.Text, "/ops") {
		t.Fatalf("mailbox user /help unexpected: %q", m.Req.Text)
	}
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: 7001, Type: "private"}, From: &bot.TelegramUser{ID: 7001, LanguageCode: "en"}, Text: "/ops"},
	})
	m, _ = tg.last()
	if !strings.Contains(m.Req.Text, "Unauthorized") {
		t.Fatalf("expected OpsUnauthorized for non-ops mailbox user, got %q", m.Req.Text)
	}

	// 4. Panel-only admin (HasPanel=true, Mailboxes=empty) is blocked from /inbox and /mailboxes,
	// while /unbind panel works.
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: 7002, Type: "private"}, From: &bot.TelegramUser{ID: 7002, LanguageCode: "en"}, Text: "/inbox"},
	})
	m, _ = tg.last()
	if !strings.Contains(m.Req.Text, "Please bind") {
		t.Fatalf("expected panel-only admin blocked from /inbox, got %q", m.Req.Text)
	}
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: 7002, Type: "private"}, From: &bot.TelegramUser{ID: 7002, LanguageCode: "en"}, Text: "/unbind panel"},
	})
	if len(backend.unbindCalls) == 0 || backend.unbindCalls[len(backend.unbindCalls)-1].Target != "panel" {
		t.Fatalf("expected /unbind panel to be forwarded for panel-only admin, got %+v", backend.unbindCalls)
	}

	// 5. Personal callbacks in group chat are rejected with PrivateChatOnly.
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		CallbackQuery: &bot.TelegramCallbackQuery{
			ID:      "cb-group-inb",
			From:    bot.TelegramUser{ID: 7001, LanguageCode: "en"},
			Message: &bot.TelegramMessage{MessageID: 12, Chat: bot.TelegramChat{ID: -100555, Type: "supergroup"}},
			Data:    "inb:42:0",
		},
	})
	if got := tg.callbacks[len(tg.callbacks)-1]; !strings.Contains(got, "private chat") {
		t.Fatalf("expected PrivateChatOnly ack on group personal callback, got %q", got)
	}

	// 6. Cross-user bind:y callback does not consume or delete the owner's pending bind.
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: 6002, Type: "private"}, From: &bot.TelegramUser{ID: 6002, LanguageCode: "en"}, Text: "/bind tok-own"},
	})
	prevMsg, _ := tg.last()
	confirmData := prevMsg.Req.Buttons[0][0].CallbackData
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		CallbackQuery: &bot.TelegramCallbackQuery{
			ID:      "cb-attacker",
			From:    bot.TelegramUser{ID: 999999, LanguageCode: "en"},
			Message: &bot.TelegramMessage{MessageID: 20, Chat: bot.TelegramChat{ID: 6002, Type: "private"}},
			Data:    confirmData,
		},
	})
	if len(backend.consumedTokens) != 0 {
		t.Fatalf("cross-user bind callback must not consume token")
	}
	// Real owner can still confirm afterwards.
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		CallbackQuery: &bot.TelegramCallbackQuery{
			ID:      "cb-owner",
			From:    bot.TelegramUser{ID: 6002, LanguageCode: "en"},
			Message: &bot.TelegramMessage{MessageID: 20, Chat: bot.TelegramChat{ID: 6002, Type: "private"}},
			Data:    confirmData,
		},
	})
	if len(backend.consumedTokens) != 1 || backend.consumedTokens[0].Token != "tok-own" {
		t.Fatalf("expected owner to still confirm pending bind, got %+v", backend.consumedTokens)
	}

	// 7. Stale inb: callback from an unbound chat returns BindRequired.
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		CallbackQuery: &bot.TelegramCallbackQuery{
			ID:      "cb-stale",
			From:    bot.TelegramUser{ID: 6003, LanguageCode: "en"},
			Message: &bot.TelegramMessage{MessageID: 30, Chat: bot.TelegramChat{ID: 6003, Type: "private"}},
			Data:    "inb:42:0",
		},
	})
	if got := tg.callbacks[len(tg.callbacks)-1]; !strings.Contains(got, "bind") {
		t.Fatalf("expected BindRequired ack on stale callback, got %q", got)
	}
}

func TestHTMLEscapingHostileInputsAndHTTPClientWire(t *testing.T) {
	tg := &fakeTelegram{}
	backend := newFakeBackend()
	backend.summaryText = `Summary with <script>alert("xss")</script> & <b>raw</b>`
	backend.dispatchByKey["t1"] = bot.DispatchContext{
		Tenant: bot.TenantConfig{
			TenantID:              "t1",
			Enabled:               true,
			ContentPolicy:         bot.PolicyAllowSend,
			NotifyAnomalousLogins: true,
			NotifyTenantAlerts:    true,
			AdminChatIDs:          []int64{9901},
		},
		MailboxBindings: []bot.MailboxBinding{
			{
				TenantID:           "t1",
				MailboxID:          42,
				MailboxAddress:     `a&b@example.com`,
				TelegramChatID:     1001,
				Locale:             "en",
				NotifyEnabled:      true,
				AutoSummaryOnMatch: true,
			},
		},
		OpsChatIDs: []int64{9902},
	}

	b, err := bot.New(bot.Config{
		BotToken:   "plat-tok",
		MiniAppURL: "https://box.urmail.cn/tg-app",
		Telegram:   tg,
		Backend:    backend,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// 1. Hostile new email notification
	mailRaw, _ := json.Marshal(bot.MessageReceivedData{
		MailboxID:   42,
		From:        `Mallory <mallory&evil@example.com>`,
		Subject:     `<script>alert("pwn")</script> & <b>urgent</b>`,
		Folder:      `INBOX/<tag>`,
		UID:         7,
		UIDValidity: 99,
		Attachments: []bot.AttachmentMeta{{Filename: `<invoice>&"1".pdf`, SizeBytes: 2048}},
	})
	if err := b.HandleEvent(ctx, bot.EventEnvelope{
		Type:     bot.EventMessageReceived,
		TenantID: "t1",
		Data:     mailRaw,
	}); err != nil {
		t.Fatal(err)
	}
	mailMsg, _ := tg.last()
	if mailMsg.Req.ParseMode != "HTML" {
		t.Fatalf("expected HTML parse_mode, got %q", mailMsg.Req.ParseMode)
	}
	if strings.Contains(mailMsg.Req.Text, "<script>") || strings.Contains(mailMsg.Req.Text, "<invoice>") {
		t.Fatalf("unescaped hostile HTML leaked into message: %q", mailMsg.Req.Text)
	}
	if !strings.Contains(mailMsg.Req.Text, "&lt;script&gt;alert(&#34;pwn&#34;)&lt;/script&gt; &amp; &lt;b&gt;urgent&lt;/b&gt;") {
		t.Fatalf("expected escaped subject in HTML card, got %q", mailMsg.Req.Text)
	}
	if !strings.Contains(mailMsg.Req.Text, "<blockquote>Summary with &lt;script&gt;") {
		t.Fatalf("expected escaped AI summary inside blockquote, got %q", mailMsg.Req.Text)
	}
	if !strings.Contains(mailMsg.Req.Text, "<code>a&amp;b@example.com</code>") {
		t.Fatalf("expected escaped mailbox inside code tag, got %q", mailMsg.Req.Text)
	}

	// 2. Hostile backup alert
	backupRaw, _ := json.Marshal(bot.BackupFailedData{
		Target: "s3://<bucket>&prod",
		Error:  `EOF <timeout> & "retry"`,
	})
	if err := b.HandleEvent(ctx, bot.EventEnvelope{
		Type:     bot.EventBackupFailed,
		TenantID: "t1",
		Data:     backupRaw,
	}); err != nil {
		t.Fatal(err)
	}
	backupMsg, _ := tg.last()
	if backupMsg.Req.ParseMode != "HTML" || strings.Contains(backupMsg.Req.Text, "<bucket>") || !strings.Contains(backupMsg.Req.Text, "&lt;timeout&gt;") {
		t.Fatalf("expected escaped HTML backup alert, got %+v", backupMsg.Req)
	}

	// 3. Wire-level check on HTTPTelegramClient for parse_mode and SetChatCommands scope
	var captured []map[string]any
	rtClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			var payload map[string]any
			_ = json.NewDecoder(r.Body).Decode(&payload)
			payload["_path"] = r.URL.Path
			captured = append(captured, payload)
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"ok":true}`)),
				Header:     make(http.Header),
			}, nil
		}),
	}

	httpTG := bot.NewHTTPTelegramClient("https://api.telegram.test", rtClient)
	if err := httpTG.SendMessage(ctx, "tok1", bot.SendMessageRequest{
		ChatID:    123,
		Text:      "<b>hi</b>",
		ParseMode: "HTML",
	}); err != nil {
		t.Fatal(err)
	}
	if err := httpTG.EditMessageText(ctx, "tok1", bot.EditMessageRequest{
		ChatID:    123,
		MessageID: 9,
		Text:      "<i>updated</i>",
		ParseMode: "HTML",
	}); err != nil {
		t.Fatal(err)
	}
	if err := httpTG.SetChatCommands(ctx, "tok1", 123, "", []bot.BotCommand{{Command: "start", Description: "Menu"}}); err != nil {
		t.Fatal(err)
	}
	if len(captured) != 3 {
		t.Fatalf("expected 3 HTTP calls, got %d", len(captured))
	}
	if captured[0]["parse_mode"] != "HTML" || captured[1]["parse_mode"] != "HTML" {
		t.Fatalf("expected parse_mode HTML on sendMessage/editMessageText, got %+v", captured)
	}
	scope, ok := captured[2]["scope"].(map[string]any)
	if !ok || scope["type"] != "chat" || scope["chat_id"] != float64(123) {
		t.Fatalf("expected chat scope on SetChatCommands, got %+v", captured[2])
	}
}

func TestCompactTwoRowCardAndInPlaceActionButtons(t *testing.T) {
	tg := &fakeTelegram{}
	backend := newFakeBackend()
	backend.dispatchByKey["t1"] = bot.DispatchContext{
		Tenant: bot.TenantConfig{
			TenantID:      "t1",
			Enabled:       true,
			ContentPolicy: bot.PolicyAllowSend,
		},
		MailboxBindings: []bot.MailboxBinding{
			{
				TenantID:       "t1",
				MailboxID:      42,
				MailboxAddress: "alice@example.com",
				TelegramChatID: 7001,
				Locale:         "zh-CN",
				NotifyEnabled:  true,
			},
		},
	}
	backend.messagesByRef[refKey(42, "INBOX", 55, 88)] = bot.MailMessage{
		TenantID:    "t1",
		MailboxID:   42,
		Folder:      "INBOX",
		UID:         55,
		UIDValidity: 88,
		From:        "boss@example.com",
		Subject:     "Q4 <Plan> & Notes",
		BodyText:    "Body with <tag> & details",
	}

	b, err := bot.New(bot.Config{
		BotToken:   "plat-tok",
		MiniAppURL: "https://box.urmail.cn/tg-app",
		Telegram:   tg,
		Backend:    backend,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// 1. Push notification has compact 2-row keyboard: [Read, Star, Archive, Spam] + [Summary, Open Email]
	mailRaw, _ := json.Marshal(bot.MessageReceivedData{
		MailboxID:   42,
		From:        "boss@example.com",
		Subject:     "Q4 <Plan> & Notes",
		Folder:      "INBOX",
		UID:         55,
		UIDValidity: 88,
	})
	if err := b.HandleEvent(ctx, bot.EventEnvelope{
		Type:     bot.EventMessageReceived,
		TenantID: "t1",
		Data:     mailRaw,
	}); err != nil {
		t.Fatal(err)
	}
	notif, _ := tg.last()
	if len(notif.Req.Buttons) != 2 || len(notif.Req.Buttons[0]) != 4 || len(notif.Req.Buttons[1]) != 2 {
		t.Fatalf("expected 2-row compact buttons (4 triage + 2 secondary), got %+v", notif.Req.Buttons)
	}
	if !strings.HasPrefix(notif.Req.Buttons[0][0].CallbackData, "ac:r:") ||
		!strings.HasPrefix(notif.Req.Buttons[0][1].CallbackData, "ac:s:") ||
		!strings.HasPrefix(notif.Req.Buttons[0][2].CallbackData, "ac:a:") ||
		!strings.HasPrefix(notif.Req.Buttons[0][3].CallbackData, "ac:j:") {
		t.Fatalf("unexpected row 1 triage order: %+v", notif.Req.Buttons[0])
	}
	if !strings.HasPrefix(notif.Req.Buttons[1][0].CallbackData, "sum:") || notif.Req.Buttons[1][1].WebApp == nil {
		t.Fatalf("unexpected row 2 buttons (expected sum + WebApp): %+v", notif.Req.Buttons[1])
	}

	// Simulate Telegram plain-text stripped callback message text (containing raw <Plan> & Notes).
	plainCardText := "📩 Q4 <Plan> & Notes\n👤 boss@example.com\n📥 alice@example.com · INBOX"

	// 2. Click ac:r (mark read) -> appends badge, escapes HTML, preserves Star/Archive/Spam + Open Mini App
	if err := b.HandleUpdate(ctx, bot.TelegramUpdate{
		CallbackQuery: &bot.TelegramCallbackQuery{
			ID:      "cb-r1",
			From:    bot.TelegramUser{ID: 7001, LanguageCode: "zh"},
			Message: &bot.TelegramMessage{MessageID: 301, Chat: bot.TelegramChat{ID: 7001, Type: "private"}, Text: plainCardText},
			Data:    notif.Req.Buttons[0][0].CallbackData,
		},
	}); err != nil {
		t.Fatal(err)
	}
	edit1 := tg.edits[len(tg.edits)-1]
	if edit1.ParseMode != "HTML" || !strings.Contains(edit1.Text, "&lt;Plan&gt; &amp; Notes") || !strings.Contains(edit1.Text, "<i>✓ 已标记为已读</i>") {
		t.Fatalf("unexpected edit after ac:r: %+v", edit1)
	}
	if len(edit1.Buttons) != 2 || len(edit1.Buttons[0]) != 3 || !strings.HasPrefix(edit1.Buttons[0][0].CallbackData, "ac:s:") || edit1.Buttons[1][0].WebApp == nil {
		t.Fatalf("expected remaining [Star, Archive, Spam] + [MiniApp] after ac:r, got %+v", edit1.Buttons)
	}

	// 3. Re-clicking ac:r on the already-badged card does NOT duplicate the badge
	afterReadPlain := plainCardText + "\n\n✓ 已标记为已读"
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		CallbackQuery: &bot.TelegramCallbackQuery{
			ID:      "cb-r2",
			From:    bot.TelegramUser{ID: 7001, LanguageCode: "zh"},
			Message: &bot.TelegramMessage{MessageID: 301, Chat: bot.TelegramChat{ID: 7001, Type: "private"}, Text: afterReadPlain},
			Data:    notif.Req.Buttons[0][0].CallbackData,
		},
	})
	editDup := tg.edits[len(tg.edits)-1]
	if strings.Count(editDup.Text, "已标记为已读") != 1 {
		t.Fatalf("expected deduplicated read badge, got %q", editDup.Text)
	}

	// 4. Click ac:s (star) after ac:r -> combines badges, preserves [Archive, Spam] + [MiniApp]
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		CallbackQuery: &bot.TelegramCallbackQuery{
			ID:      "cb-s1",
			From:    bot.TelegramUser{ID: 7001, LanguageCode: "zh"},
			Message: &bot.TelegramMessage{MessageID: 301, Chat: bot.TelegramChat{ID: 7001, Type: "private"}, Text: afterReadPlain},
			Data:    notif.Req.Buttons[0][1].CallbackData,
		},
	})
	editStar := tg.edits[len(tg.edits)-1]
	if !strings.Contains(editStar.Text, "<i>✓ 已标记为已读 · ⭐ 已加星标</i>") {
		t.Fatalf("expected combined read+star badge, got %q", editStar.Text)
	}
	if len(editStar.Buttons) != 2 || len(editStar.Buttons[0]) != 2 || editStar.Buttons[1][0].WebApp == nil {
		t.Fatalf("expected [Archive, Spam] + [MiniApp] after read+star, got %+v", editStar.Buttons)
	}

	// 5. Click ac:a (archive) -> collapses triage row, keeps ONLY [MiniApp]
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		CallbackQuery: &bot.TelegramCallbackQuery{
			ID:      "cb-a1",
			From:    bot.TelegramUser{ID: 7001, LanguageCode: "zh"},
			Message: &bot.TelegramMessage{MessageID: 301, Chat: bot.TelegramChat{ID: 7001, Type: "private"}, Text: afterReadPlain},
			Data:    notif.Req.Buttons[0][2].CallbackData,
		},
	})
	editArch := tg.edits[len(tg.edits)-1]
	if !strings.Contains(editArch.Text, "<i>📥 已归档</i>") {
		t.Fatalf("expected archive badge, got %q", editArch.Text)
	}
	if len(editArch.Buttons) != 1 || len(editArch.Buttons[0]) != 1 || editArch.Buttons[0][0].WebApp == nil {
		t.Fatalf("expected triage row collapsed to only MiniApp button on archive, got %+v", editArch.Buttons)
	}
	archURL := editArch.Buttons[0][0].WebApp.URL
	if !strings.Contains(archURL, "folder=Archive") || strings.Contains(archURL, "uid=") {
		t.Fatalf("expected archived MiniApp button to open Archive folder without stale uid, got %q", archURL)
	}

	// 6. Click ac:j (spam) -> collapses triage row, keeps ONLY [MiniApp]
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		CallbackQuery: &bot.TelegramCallbackQuery{
			ID:      "cb-j1",
			From:    bot.TelegramUser{ID: 7001, LanguageCode: "zh"},
			Message: &bot.TelegramMessage{MessageID: 301, Chat: bot.TelegramChat{ID: 7001, Type: "private"}, Text: plainCardText},
			Data:    notif.Req.Buttons[0][3].CallbackData,
		},
	})
	editSpam := tg.edits[len(tg.edits)-1]
	if !strings.Contains(editSpam.Text, "<i>🚫 已举报为垃圾邮件</i>") || len(editSpam.Buttons) != 1 || editSpam.Buttons[0][0].WebApp == nil {
		t.Fatalf("expected spam collapse to MiniApp button, got %+v", editSpam)
	}
	spamURL := editSpam.Buttons[0][0].WebApp.URL
	if !strings.Contains(spamURL, "folder=Spam") || strings.Contains(spamURL, "uid=") {
		t.Fatalf("expected spam MiniApp button to open Spam folder without stale uid, got %q", spamURL)
	}

	// 7. Backwards-compatible rd: callback still works with HTML escaping
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		CallbackQuery: &bot.TelegramCallbackQuery{
			ID:      "cb-rd",
			From:    bot.TelegramUser{ID: 7001, LanguageCode: "zh"},
			Message: &bot.TelegramMessage{MessageID: 301, Chat: bot.TelegramChat{ID: 7001, Type: "private"}},
			Data:    "rd:42:I:55:88",
		},
	})
	rdMsg, _ := tg.last()
	if rdMsg.Req.ParseMode != "HTML" || !strings.Contains(rdMsg.Req.Text, "&lt;tag&gt; &amp; details") {
		t.Fatalf("expected legacy rd: callback to still render escaped HTML, got %+v", rdMsg.Req)
	}
}

func TestInboxUnreadToggleMailboxSwitcherAndNavigation(t *testing.T) {
	tg := &fakeTelegram{}
	backend := newFakeBackend()
	backend.mailboxesByChat[7001] = []bot.MailboxBinding{
		{MailboxID: 42, MailboxAddress: "alice@example.com", Locale: "zh-CN", IsDefault: true, NotifyEnabled: true},
		{MailboxID: 43, MailboxAddress: "work@example.com", Locale: "zh-CN", IsDefault: false, NotifyEnabled: true},
	}
	backend.inboxByMailbox[42] = []bot.InboxMessageSummary{
		{UID: 1, Subject: "Unread <Alert>", From: "ops@example.com", Unread: true},
		{UID: 2, Subject: "Already Read", From: "news@example.com", Unread: false},
	}
	backend.inboxByMailbox[43] = []bot.InboxMessageSummary{
		{UID: 9, Subject: "Work Unread", From: "ceo@example.com", Unread: true},
	}

	b, err := bot.New(bot.Config{
		BotToken:   "plat-tok",
		MiniAppURL: "https://box.urmail.cn/tg-app",
		Telegram:   tg,
		Backend:    backend,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// 1. /inbox -> HTML card, unread toggle, mailbox switcher (>1 mailbox), and « 返回主菜单
	if err := b.HandleUpdate(ctx, bot.TelegramUpdate{
		Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: 7001, Type: "private"}, Text: "/inbox"},
	}); err != nil {
		t.Fatal(err)
	}
	inbMsg, _ := tg.last()
	if inbMsg.Req.ParseMode != "HTML" || !strings.Contains(inbMsg.Req.Text, "&lt;Alert&gt;") || !strings.Contains(inbMsg.Req.Text, "Already Read") {
		t.Fatalf("unexpected /inbox HTML text: %+v", inbMsg.Req)
	}
	var hasUnreadToggle, hasSwitch43, hasHomeBtn bool
	for _, row := range inbMsg.Req.Buttons {
		for _, btn := range row {
			if btn.CallbackData == "inb:42:0:1" {
				hasUnreadToggle = true
			}
			if btn.CallbackData == "inb:43:0:0" {
				hasSwitch43 = true
			}
			if btn.CallbackData == "menu:home" {
				hasHomeBtn = true
			}
		}
	}
	if !hasUnreadToggle || !hasSwitch43 || !hasHomeBtn {
		t.Fatalf("missing inbox controls (toggle=%v switch43=%v home=%v): %+v", hasUnreadToggle, hasSwitch43, hasHomeBtn, inbMsg.Req.Buttons)
	}

	// 2. Toggle unread-only via inb:42:0:1
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		CallbackQuery: &bot.TelegramCallbackQuery{
			ID:      "cb-u1",
			From:    bot.TelegramUser{ID: 7001},
			Message: &bot.TelegramMessage{MessageID: 50, Chat: bot.TelegramChat{ID: 7001, Type: "private"}},
			Data:    "inb:42:0:1",
		},
	})
	lastCall := backend.inboxCalls[len(backend.inboxCalls)-1]
	if !lastCall.UnreadOnly || lastCall.MailboxID != 42 {
		t.Fatalf("expected ListInbox(mb=42, unreadOnly=true), got %+v", lastCall)
	}
	editUnread := tg.edits[len(tg.edits)-1]
	if strings.Contains(editUnread.Text, "Already Read") || !strings.Contains(editUnread.Text, "&lt;Alert&gt;") {
		t.Fatalf("expected only unread messages in unread view, got %q", editUnread.Text)
	}

	// 3. Switch to mailbox 43 keeping unread filter via inb:43:0:1
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		CallbackQuery: &bot.TelegramCallbackQuery{
			ID:      "cb-sw43",
			From:    bot.TelegramUser{ID: 7001},
			Message: &bot.TelegramMessage{MessageID: 50, Chat: bot.TelegramChat{ID: 7001, Type: "private"}},
			Data:    "inb:43:0:1",
		},
	})
	edit43 := tg.edits[len(tg.edits)-1]
	if !strings.Contains(edit43.Text, "work@example.com") || !strings.Contains(edit43.Text, "Work Unread") {
		t.Fatalf("expected mailbox 43 unread inbox, got %q", edit43.Text)
	}

	// 4. Legacy 3-part callback inb:42:0 remains backwards compatible (unreadOnly=false)
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		CallbackQuery: &bot.TelegramCallbackQuery{
			ID:      "cb-legacy",
			From:    bot.TelegramUser{ID: 7001},
			Message: &bot.TelegramMessage{MessageID: 50, Chat: bot.TelegramChat{ID: 7001, Type: "private"}},
			Data:    "inb:42:0",
		},
	})
	if backend.inboxCalls[len(backend.inboxCalls)-1].UnreadOnly {
		t.Fatalf("expected legacy inb:42:0 callback to default unreadOnly=false")
	}

	// 5. /mailboxes includes « 返回主菜单 button
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: 7001, Type: "private"}, Text: "/mailboxes"},
	})
	mbMsg, _ := tg.last()
	lastRow := mbMsg.Req.Buttons[len(mbMsg.Req.Buttons)-1]
	if mbMsg.Req.ParseMode != "HTML" || len(lastRow) != 1 || lastRow[0].CallbackData != "menu:home" {
		t.Fatalf("expected /mailboxes HTML card with menu:home button at bottom, got %+v", mbMsg.Req)
	}
}

func TestOpsRefreshTimestampAndGroupNavigation(t *testing.T) {
	tg := &fakeTelegram{}
	backend := newFakeBackend()
	backend.opsAuthChats[9001] = true
	backend.opsAuthChats[-100777] = true

	clock := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	b, err := bot.New(bot.Config{
		BotToken:           "plat-tok",
		PlatformOpsChatIDs: []int64{9001, -100777},
		Telegram:           tg,
		Backend:            backend,
		Now:                func() time.Time { return clock },
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// 1. Private /ops has timestamp AND « Main Menu button
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: 9001, Type: "private"}, From: &bot.TelegramUser{ID: 9001, LanguageCode: "en"}, Text: "/ops"},
	})
	privOps, _ := tg.last()
	if privOps.Req.ParseMode != "HTML" || !strings.Contains(privOps.Req.Text, "<i>Updated: 12:00:00 UTC</i>") {
		t.Fatalf("expected HTML /ops with UTC timestamp, got %+v", privOps.Req)
	}
	if len(privOps.Req.Buttons) != 2 || privOps.Req.Buttons[1][0].CallbackData != "menu:home" {
		t.Fatalf("expected private /ops to include menu:home button, got %+v", privOps.Req.Buttons)
	}

	// 2. Refresh 5 seconds later produces updated timestamp text
	clock = clock.Add(5 * time.Second)
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		CallbackQuery: &bot.TelegramCallbackQuery{
			ID:      "cb-ops-ref",
			From:    bot.TelegramUser{ID: 9001, LanguageCode: "en"},
			Message: &bot.TelegramMessage{MessageID: 77, Chat: bot.TelegramChat{ID: 9001, Type: "private"}},
			Data:    "ops:ref",
		},
	})
	refEdit := tg.edits[len(tg.edits)-1]
	if !strings.Contains(refEdit.Text, "<i>Updated: 12:00:05 UTC</i>") || refEdit.Text == privOps.Req.Text {
		t.Fatalf("expected refreshed /ops timestamp to advance, got %q", refEdit.Text)
	}

	// 3. Group /ops has timestamp and Refresh button, but NO menu:home button
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: -100777, Type: "supergroup"}, From: &bot.TelegramUser{ID: 9001, LanguageCode: "en"}, Text: "/ops"},
	})
	grpOps, _ := tg.last()
	if len(grpOps.Req.Buttons) != 1 || grpOps.Req.Buttons[0][0].CallbackData != "ops:ref" {
		t.Fatalf("expected group /ops to have ONLY refresh button (no menu:home), got %+v", grpOps.Req.Buttons)
	}
}

func TestNonCommandGuideCooldownAndGroupSilence(t *testing.T) {
	tg := &fakeTelegram{}
	backend := newFakeBackend()
	backend.mailboxesByChat[7002] = []bot.MailboxBinding{
		{MailboxID: 42, MailboxAddress: "alice@example.com", Locale: "en", IsDefault: true, NotifyEnabled: true},
	}

	clock := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	b, err := bot.New(bot.Config{
		BotToken:   "plat-tok",
		MiniAppURL: "https://box.urmail.cn/tg-app",
		Telegram:   tg,
		Backend:    backend,
		Now:        func() time.Time { return clock },
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// 1. Unbound private chat non-command text -> friendly guide + Mini App button
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: 7001, Type: "private"}, From: &bot.TelegramUser{ID: 7001, LanguageCode: "en"}, Text: "hello"},
	})
	if len(tg.all()) != 1 {
		t.Fatalf("expected 1 guide message, got %d", len(tg.all()))
	}
	m1, _ := tg.last()
	if m1.Req.ParseMode != "HTML" || len(m1.Req.Buttons) != 1 || m1.Req.Buttons[0][0].WebApp == nil {
		t.Fatalf("expected unbound guide with Mini App button, got %+v", m1.Req)
	}

	// 2. Second message within 60s cooldown -> silently suppressed
	clock = clock.Add(30 * time.Second)
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: 7001, Type: "private"}, From: &bot.TelegramUser{ID: 7001, LanguageCode: "en"}, Text: "hello again"},
	})
	if len(tg.all()) != 1 {
		t.Fatalf("expected message within 60s cooldown to be suppressed, got %d total", len(tg.all()))
	}

	// 3. After 60s cooldown expires -> guide sent again
	clock = clock.Add(31 * time.Second)
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: 7001, Type: "private"}, From: &bot.TelegramUser{ID: 7001, LanguageCode: "en"}, Text: "still there?"},
	})
	if len(tg.all()) != 2 {
		t.Fatalf("expected guide after cooldown expiry, got %d total", len(tg.all()))
	}

	// 4. Bound private chat non-command text -> concise guide + [Mini App, Main Menu]
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: 7002, Type: "private"}, From: &bot.TelegramUser{ID: 7002, LanguageCode: "en"}, Text: "hi bot"},
	})
	mBound, _ := tg.last()
	if len(mBound.Req.Buttons) != 1 || len(mBound.Req.Buttons[0]) != 2 || mBound.Req.Buttons[0][0].WebApp == nil || mBound.Req.Buttons[0][1].CallbackData != "menu:home" {
		t.Fatalf("expected bound guide with [MiniApp, menu:home], got %+v", mBound.Req.Buttons)
	}

	// 5. Group chat non-command text -> completely silent
	beforeGroup := len(tg.all())
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: -100999, Type: "supergroup"}, From: &bot.TelegramUser{ID: 7002}, Text: "regular group chat"},
	})
	if len(tg.all()) != beforeGroup {
		t.Fatalf("expected group chat non-command text to stay silent, got %d new messages", len(tg.all())-beforeGroup)
	}
}

func TestPerChatDynamicSlashCommands(t *testing.T) {
	tg := &fakeTelegram{}
	backend := newFakeBackend()
	backend.bindResults["tok-mb"] = bot.BindConsumeResult{
		Kind:           "mailbox",
		TenantID:       "t1",
		MailboxID:      42,
		MailboxAddress: "alice@example.com",
		Locale:         "en",
	}
	backend.bindResults["tok-panel"] = bot.BindConsumeResult{
		Kind:   "panel",
		UserID: "u-admin",
		Locale: "en",
	}
	backend.opsAuthChats[8002] = true

	b, err := bot.New(bot.Config{
		BotToken: "plat-tok",
		Telegram: tg,
		Backend:  backend,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	cmdNames := func(cmds []bot.BotCommand) []string {
		out := make([]string, 0, len(cmds))
		for _, c := range cmds {
			out = append(out, c.Command)
		}
		return out
	}

	// 1. Unbound /start -> [menu, bind, help]
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: 8001, Type: "private"}, From: &bot.TelegramUser{ID: 8001, LanguageCode: "en"}, Text: "/start"},
	})
	if len(tg.chatCommands) == 0 {
		t.Fatal("expected SetChatCommands call on /start")
	}
	gotUnbound := cmdNames(tg.chatCommands[len(tg.chatCommands)-1].Commands)
	if !slices.Equal(gotUnbound, []string{"menu", "bind", "help"}) {
		t.Fatalf("unexpected unbound chat commands: %v", gotUnbound)
	}

	// 1b. /menu also opens main menu and refreshes chat commands
	prevCalls := len(tg.chatCommands)
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: 8001, Type: "private"}, From: &bot.TelegramUser{ID: 8001, LanguageCode: "en"}, Text: "/menu"},
	})
	if len(tg.chatCommands) <= prevCalls {
		t.Fatal("expected SetChatCommands call on /menu")
	}

	// 2. Bind mailbox via preview + bind:y -> [menu, inbox, mailboxes, bind, unbind, help]
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: 8001, Type: "private"}, From: &bot.TelegramUser{ID: 8001, LanguageCode: "en"}, Text: "/bind tok-mb"},
	})
	prevMsg, _ := tg.last()
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		CallbackQuery: &bot.TelegramCallbackQuery{
			ID:      "cb-bind-mb",
			From:    bot.TelegramUser{ID: 8001, LanguageCode: "en"},
			Message: &bot.TelegramMessage{MessageID: 10, Chat: bot.TelegramChat{ID: 8001, Type: "private"}},
			Data:    prevMsg.Req.Buttons[0][0].CallbackData,
		},
	})
	gotMailbox := cmdNames(tg.chatCommands[len(tg.chatCommands)-1].Commands)
	if !slices.Equal(gotMailbox, []string{"menu", "inbox", "mailboxes", "bind", "unbind", "help"}) {
		t.Fatalf("unexpected mailbox chat commands: %v", gotMailbox)
	}

	// 3. Unbind via mb:unb_y -> reverts to [menu, bind, help]
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		CallbackQuery: &bot.TelegramCallbackQuery{
			ID:      "cb-unb-mb",
			From:    bot.TelegramUser{ID: 8001, LanguageCode: "en"},
			Message: &bot.TelegramMessage{MessageID: 11, Chat: bot.TelegramChat{ID: 8001, Type: "private"}},
			Data:    "mb:unb_y:42",
		},
	})
	gotAfterUnbind := cmdNames(tg.chatCommands[len(tg.chatCommands)-1].Commands)
	if !slices.Equal(gotAfterUnbind, []string{"menu", "bind", "help"}) {
		t.Fatalf("unexpected commands after mb:unb_y: %v", gotAfterUnbind)
	}

	// 4. Ops-authorized panel-only admin bind -> [menu, bind, unbind, ops, help]
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: 8002, Type: "private"}, From: &bot.TelegramUser{ID: 8002, LanguageCode: "en"}, Text: "/bind tok-panel"},
	})
	prevPanel, _ := tg.last()
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		CallbackQuery: &bot.TelegramCallbackQuery{
			ID:      "cb-bind-panel",
			From:    bot.TelegramUser{ID: 8002, LanguageCode: "en"},
			Message: &bot.TelegramMessage{MessageID: 12, Chat: bot.TelegramChat{ID: 8002, Type: "private"}},
			Data:    prevPanel.Req.Buttons[0][0].CallbackData,
		},
	})
	gotPanelOps := cmdNames(tg.chatCommands[len(tg.chatCommands)-1].Commands)
	if !slices.Equal(gotPanelOps, []string{"menu", "bind", "unbind", "ops", "help"}) {
		t.Fatalf("unexpected ops-authorized panel commands: %v", gotPanelOps)
	}

	// 5. /unbind panel -> updates chat commands cleanly
	_ = b.HandleUpdate(ctx, bot.TelegramUpdate{
		Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: 8002, Type: "private"}, From: &bot.TelegramUser{ID: 8002, LanguageCode: "en"}, Text: "/unbind panel"},
	})
	gotPanelUnbound := cmdNames(tg.chatCommands[len(tg.chatCommands)-1].Commands)
	if !slices.Equal(gotPanelUnbound, []string{"menu", "bind", "ops", "help"}) {
		t.Fatalf("unexpected commands after /unbind panel: %v", gotPanelUnbound)
	}
}

func TestSetChatMenuButtonCommandsWireFormat(t *testing.T) {
	var captured map[string]any
	httpTG := bot.NewHTTPTelegramClient("https://tg.test", &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
				t.Errorf("decode request: %v", err)
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"ok":true,"result":true}`)),
				Header:     make(http.Header),
			}, nil
		}),
	})
	if err := httpTG.SetChatMenuButton(context.Background(), "tok1", "", ""); err != nil {
		t.Fatalf("SetChatMenuButton(commands): %v", err)
	}
	mb, _ := captured["menu_button"].(map[string]any)
	if mb["type"] != "commands" {
		t.Fatalf("expected menu_button.type=commands, got %+v", captured)
	}
}

func TestFlexStringDecodeFromUrmaildPayloads(t *testing.T) {
	// urmaild's GET /api/v1/internal/telegram/mailboxes returns tenant_id as a JSON number (int64).
	rawStatus := `{
		"mailboxes": [{
			"id": 3,
			"tenant_id": 1,
			"mailbox_id": 1,
			"mailbox_address": "tiger@urmail.cn",
			"telegram_chat_id": 5131924767,
			"telegram_user_id": 5131924767,
			"locale": "zh-CN",
			"is_default": true,
			"notify_enabled": true,
			"content_policy": "allow_send"
		}],
		"has_panel": true,
		"ops_authorized": true
	}`
	var st bot.ChatStatus
	if err := json.Unmarshal([]byte(rawStatus), &st); err != nil {
		t.Fatalf("unmarshal ChatStatus with numeric tenant_id: %v", err)
	}
	if len(st.Mailboxes) != 1 || st.Mailboxes[0].TenantID != "1" || st.Mailboxes[0].MailboxAddress != "tiger@urmail.cn" || !st.HasPanel || !st.OpsAuthorized {
		t.Fatalf("unexpected ChatStatus decoded: %+v", st)
	}

	// urmaild's GET /session returns tenant_id as a JSON number, and PanelBinding returns user_id as a JSON number.
	var sess bot.ChatSession
	if err := json.Unmarshal([]byte(`{"telegram_chat_id":5131924767,"mode":"reply","tenant_id":1,"mailbox_id":2}`), &sess); err != nil {
		t.Fatalf("unmarshal ChatSession with numeric tenant_id: %v", err)
	}
	if sess.TenantID != "1" {
		t.Fatalf("expected ChatSession.TenantID=1, got %q", sess.TenantID)
	}

	var pb bot.PanelBinding
	if err := json.Unmarshal([]byte(`{"user_id":42,"telegram_chat_id":5131924767,"receive_ops_alerts":true}`), &pb); err != nil {
		t.Fatalf("unmarshal PanelBinding with numeric user_id: %v", err)
	}
	if pb.UserID != "42" {
		t.Fatalf("expected PanelBinding.UserID=42, got %q", pb.UserID)
	}

	// String and null values must also decode cleanly.
	var ev bot.EventEnvelope
	if err := json.Unmarshal([]byte(`{"id":"e1","type":"message.received.v1","tenant_id":"1","user_id":null}`), &ev); err != nil {
		t.Fatalf("unmarshal EventEnvelope with string/null IDs: %v", err)
	}
	if ev.TenantID != "1" || ev.UserID != "" {
		t.Fatalf("unexpected EventEnvelope IDs: tenant=%q user=%q", ev.TenantID, ev.UserID)
	}

	// Non-scalar JSON values must still fail decoding.
	var bad bot.ChatSession
	if err := json.Unmarshal([]byte(`{"tenant_id":{"nested":1}}`), &bad); err == nil {
		t.Fatalf("expected error decoding object into FlexString")
	}
}

func TestMiniAppMenuCommandAndLauncher(t *testing.T) {
	tg := &fakeTelegram{}
	backend := newFakeBackend()
	b, err := bot.New(bot.Config{
		BotToken:   "tok-app",
		MiniAppURL: "https://mail.example.com/tg-app",
		Telegram:   tg,
		Backend:    backend,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	cmdNames := func(cmds []bot.BotCommand) []string {
		out := make([]string, 0, len(cmds))
		for _, c := range cmds {
			out = append(out, c.Command)
		}
		return out
	}

	// 1. Unbound /start registers /app first in menu commands.
	if err := b.HandleUpdate(ctx, bot.TelegramUpdate{
		Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: 8501, Type: "private"}, From: &bot.TelegramUser{ID: 8501, LanguageCode: "zh"}, Text: "/start"},
	}); err != nil {
		t.Fatal(err)
	}
	gotUnbound := cmdNames(tg.chatCommands[len(tg.chatCommands)-1].Commands)
	if !slices.Equal(gotUnbound, []string{"app", "menu", "bind", "help"}) {
		t.Fatalf("expected unbound commands with /app first, got %v", gotUnbound)
	}

	// 2. Unbound /app opens launcher with WebApp button + Main Menu (no Compose button yet).
	if err := b.HandleUpdate(ctx, bot.TelegramUpdate{
		Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: 8501, Type: "private"}, From: &bot.TelegramUser{ID: 8501, LanguageCode: "zh"}, Text: "/app"},
	}); err != nil {
		t.Fatal(err)
	}
	unboundAppMsg, _ := tg.last()
	if len(unboundAppMsg.Req.Buttons) != 2 || unboundAppMsg.Req.Buttons[0][0].WebApp == nil || unboundAppMsg.Req.Buttons[0][0].WebApp.URL != "https://mail.example.com/tg-app" {
		t.Fatalf("expected WebApp launcher button on /app, got %+v", unboundAppMsg.Req)
	}
	if len(unboundAppMsg.Req.Buttons[1]) != 1 || unboundAppMsg.Req.Buttons[1][0].CallbackData != "menu:home" {
		t.Fatalf("expected only Main Menu button on row 2 for unbound /app, got %+v", unboundAppMsg.Req.Buttons[1])
	}

	// 3. Bound mailbox user gets /app in menu AND Compose shortcut on /miniapp.
	backend.mailboxesByChat[8502] = []bot.MailboxBinding{{
		TenantID: "1", MailboxID: 9, MailboxAddress: "alice@example.com", TelegramChatID: 8502, IsDefault: true, Locale: "en",
	}}
	if err := b.HandleUpdate(ctx, bot.TelegramUpdate{
		Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: 8502, Type: "private"}, From: &bot.TelegramUser{ID: 8502, LanguageCode: "en"}, Text: "/menu"},
	}); err != nil {
		t.Fatal(err)
	}
	gotBound := cmdNames(tg.chatCommands[len(tg.chatCommands)-1].Commands)
	if !slices.Equal(gotBound, []string{"app", "menu", "inbox", "mailboxes", "bind", "unbind", "help"}) {
		t.Fatalf("expected bound commands with /app first, got %v", gotBound)
	}
	if err := b.HandleUpdate(ctx, bot.TelegramUpdate{
		Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: 8502, Type: "private"}, From: &bot.TelegramUser{ID: 8502, LanguageCode: "en"}, Text: "/miniapp"},
	}); err != nil {
		t.Fatal(err)
	}
	boundAppMsg, _ := tg.last()
	if len(boundAppMsg.Req.Buttons) != 2 || len(boundAppMsg.Req.Buttons[1]) != 2 || boundAppMsg.Req.Buttons[1][0].WebApp == nil || boundAppMsg.Req.Buttons[1][0].WebApp.URL != "https://mail.example.com/tg-app?tab=compose" {
		t.Fatalf("expected Compose WebApp button + Main Menu on bound /miniapp, got %+v", boundAppMsg.Req.Buttons)
	}

	// 4. Group chat /app is rejected with PrivateChatOnly.
	if err := b.HandleUpdate(ctx, bot.TelegramUpdate{
		Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: -100999, Type: "supergroup"}, From: &bot.TelegramUser{ID: 8502, LanguageCode: "en"}, Text: "/app"},
	}); err != nil {
		t.Fatal(err)
	}
	grpMsg, _ := tg.last()
	if !strings.Contains(grpMsg.Req.Text, "private chat") {
		t.Fatalf("expected private chat only notice for group /app, got %q", grpMsg.Req.Text)
	}
}
