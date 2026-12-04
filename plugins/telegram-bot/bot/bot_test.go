package bot_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/plugins/telegram-bot/bot"
)

type sentTelegramMsg struct {
	BotToken string
	Req      bot.SendMessageRequest
}

type fakeTelegram struct {
	mu        sync.Mutex
	messages  []sentTelegramMsg
	callbacks []string
}

func (f *fakeTelegram) SendMessage(_ context.Context, botToken string, req bot.SendMessageRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.messages = append(f.messages, sentTelegramMsg{BotToken: botToken, Req: req})
	return nil
}

func (f *fakeTelegram) AnswerCallbackQuery(_ context.Context, botToken, callbackID, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.callbacks = append(f.callbacks, botToken+":"+callbackID+":"+text)
	return nil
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

type fakeTenantStore struct {
	mu      sync.RWMutex
	configs map[string]bot.TenantConfig
}

func (s *fakeTenantStore) GetTenantConfig(_ context.Context, tenantID string) (bot.TenantConfig, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	cfg, ok := s.configs[tenantID]
	if !ok {
		return bot.TenantConfig{}, bot.ErrNotBound
	}
	return cfg, nil
}

type fakePrefsStore struct {
	prefs map[string]bot.UserPreferences
}

func (s *fakePrefsStore) GetUserPreferences(_ context.Context, tenantID, userID string) (bot.UserPreferences, error) {
	p, ok := s.prefs[tenantID+":"+userID]
	if !ok {
		return bot.UserPreferences{Enabled: true}, nil
	}
	return p, nil
}

type fakeServices struct {
	mu           sync.Mutex
	summarizeHit int
	quotaErr     error
	summaryText  string
	message      bot.MailMessage
	sent         []bot.SendMailRequest
	actions      []string
	challenges   []bot.LoginChallengeResponse
	opsStatus    bot.OpsStatus
}

func (f *fakeServices) SummarizeMessage(_ context.Context, req bot.SummarizeRequest) (bot.SummarizeResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.summarizeHit++
	if f.quotaErr != nil {
		return bot.SummarizeResult{}, f.quotaErr
	}
	return bot.SummarizeResult{
		Summary:        f.summaryText + " [" + req.TenantID + "/" + req.UserID + "]",
		QuotaRemaining: 42,
	}, nil
}

func (f *fakeServices) GetMessage(_ context.Context, _, _, _, messageID string) (bot.MailMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m := f.message
	m.ID = messageID
	return m, nil
}

func (f *fakeServices) SendMail(_ context.Context, req bot.SendMailRequest) (bot.SendMailResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, req)
	return bot.SendMailResult{MessageID: "sent-999"}, nil
}

func (f *fakeServices) MarkRead(_ context.Context, _, _, _, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.actions = append(f.actions, "read:"+id)
	return nil
}

func (f *fakeServices) Archive(_ context.Context, _, _, _, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.actions = append(f.actions, "archive:"+id)
	return nil
}

func (f *fakeServices) ReportSpam(_ context.Context, _, _, _, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.actions = append(f.actions, "spam:"+id)
	return nil
}

func (f *fakeServices) Star(_ context.Context, _, _, _, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.actions = append(f.actions, "star:"+id)
	return nil
}

func (f *fakeServices) RespondLoginChallenge(_ context.Context, req bot.LoginChallengeResponse) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.challenges = append(f.challenges, req)
	return nil
}

func (f *fakeServices) GetStatus(_ context.Context) (bot.OpsStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.opsStatus, nil
}

type fakeOAuth struct {
	now time.Time
}

func (f *fakeOAuth) ExchangeCode(_ context.Context, tenantHint, code string, chatID, userID int64) (bot.OAuthToken, error) {
	tenant := tenantHint
	if tenant == "" {
		tenant = "t1"
	}
	return bot.OAuthToken{
		TenantID:       tenant,
		UserID:         "u-" + code,
		TelegramChatID: chatID,
		TelegramUserID: userID,
		AccessToken:    "tok-" + code,
		RefreshToken:   "ref-" + code,
		ExpiresAt:      f.now.Add(time.Hour),
	}, nil
}

func (f *fakeOAuth) RefreshToken(_ context.Context, token bot.OAuthToken) (bot.OAuthToken, error) {
	token.AccessToken = "refreshed-" + token.AccessToken
	token.ExpiresAt = f.now.Add(time.Hour)
	return token, nil
}

func newTestHarness(t *testing.T) (*bot.Bot, *fakeTelegram, *fakeTenantStore, *fakePrefsStore, *fakeServices, *bot.MemoryOAuthTokenStore) {
	t.Helper()
	tg := &fakeTelegram{}
	tenants := &fakeTenantStore{configs: map[string]bot.TenantConfig{}}
	prefs := &fakePrefsStore{prefs: map[string]bot.UserPreferences{}}
	svc := &fakeServices{
		summaryText: "Quarterly invoice attached",
		message: bot.MailMessage{
			From:     "alice@example.com",
			Subject:  "Q4 Invoice",
			BodyText: "CONFIDENTIAL BODY SECRET TEXT",
		},
		opsStatus: bot.OpsStatus{
			QueueDepth:       3,
			DeferredCount:    1,
			LastBackupStatus: "ok",
			LastBackupAt:     time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC),
			ServiceHealth:    map[string]string{"postfix": "healthy", "dovecot": "healthy"},
		},
	}
	tokens := bot.NewMemoryOAuthTokenStore()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

	b, err := bot.New(bot.Config{
		DefaultBotToken:    "platform-default-token",
		WebhookSecret:      "hook-secret",
		PlatformOpsChatIDs: []int64{9001},
		Telegram:           tg,
		Tokens:             tokens,
		OAuth:              &fakeOAuth{now: now},
		Tenants:            tenants,
		Preferences:        prefs,
		MailReader:         svc,
		AISummarize:        svc,
		MailSender:         svc,
		MailActions:        svc,
		Auth:               svc,
		Ops:                svc,
		Now:                func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("bot.New: %v", err)
	}
	return b, tg, tenants, prefs, svc, tokens
}

func bindUser(t *testing.T, tokens *bot.MemoryOAuthTokenStore, tenantID, userID string, chatID int64) {
	t.Helper()
	if err := tokens.Save(context.Background(), bot.OAuthToken{
		TenantID:       tenantID,
		UserID:         userID,
		TelegramChatID: chatID,
		AccessToken:    "access-" + userID,
		RefreshToken:   "refresh-" + userID,
	}); err != nil {
		t.Fatalf("tokens.Save: %v", err)
	}
}

func TestDefaultNotifyOnlyRedaction(t *testing.T) {
	b, tg, tenants, _, svc, tokens := newTestHarness(t)
	ctx := context.Background()

	// Unset ContentPolicy must fail-closed to notify_only.
	tenants.configs["t-default"] = bot.TenantConfig{
		TenantID: "t-default",
		Enabled:  true,
	}
	bindUser(t, tokens, "t-default", "u1", 101)

	raw, _ := json.Marshal(bot.MessageReceivedData{
		MessageID: "msg-1",
		From:      "boss@corp.com",
		Subject:   "Board Meeting",
		Folder:    "INBOX",
		BodyText:  "TOP SECRET MERGER DETAILS",
	})
	if err := b.HandleEvent(ctx, bot.EventEnvelope{
		ID:       "ev-1",
		Type:     bot.EventMessageReceived,
		TenantID: "t-default",
		UserID:   "u1",
		Data:     raw,
	}); err != nil {
		t.Fatalf("HandleEvent: %v", err)
	}

	got, ok := tg.last()
	if !ok {
		t.Fatal("expected telegram notification")
	}
	if !strings.Contains(got.Req.Text, "boss@corp.com") || !strings.Contains(got.Req.Text, "Board Meeting") {
		t.Fatalf("expected sender and subject, got %q", got.Req.Text)
	}
	if strings.Contains(got.Req.Text, "TOP SECRET") || strings.Contains(got.Req.Text, "AI Summary") {
		t.Fatalf("notify_only leaked body or summary: %q", got.Req.Text)
	}
	if svc.summarizeHit != 0 {
		t.Fatalf("expected 0 AI summary calls under notify_only, got %d", svc.summarizeHit)
	}

	// /summary, /read, /reply, /compose must all be denied under notify_only.
	for _, cmd := range []string{"/summary msg-1", "/read msg-1", "/reply msg-1 hi", "/compose a@b.com | subj | body"} {
		if err := b.HandleUpdate(ctx, "default", bot.TelegramUpdate{
			Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: 101}, Text: cmd},
		}); err != nil {
			t.Fatalf("HandleUpdate(%s): %v", cmd, err)
		}
		reply, _ := tg.last()
		if !strings.Contains(strings.ToLower(reply.Req.Text), "denied by tenant policy") {
			t.Fatalf("expected policy denial for %q, got %q", cmd, reply.Req.Text)
		}
	}
	if svc.summarizeHit != 0 || len(svc.sent) != 0 {
		t.Fatalf("expected no AI or mail send calls under notify_only")
	}
}

func TestPolicyEscalationSummaryFullBodyAllowSend(t *testing.T) {
	b, tg, tenants, _, svc, tokens := newTestHarness(t)
	ctx := context.Background()
	bindUser(t, tokens, "t1", "u1", 202)

	// 1. summary policy: allows AI summary, blocks full body and sending.
	tenants.configs["t1"] = bot.TenantConfig{
		TenantID:      "t1",
		Enabled:       true,
		ContentPolicy: bot.PolicySummary,
	}
	if err := b.HandleUpdate(ctx, "default", bot.TelegramUpdate{
		Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: 202}, Text: "/summary msg-2"},
	}); err != nil {
		t.Fatalf("summary cmd: %v", err)
	}
	msg, _ := tg.last()
	if !strings.Contains(msg.Req.Text, "Quarterly invoice attached [t1/u1]") {
		t.Fatalf("expected AI summary with tenant/user quota context, got %q", msg.Req.Text)
	}
	// /read under summary policy must only return summary, never full body.
	if err := b.HandleUpdate(ctx, "default", bot.TelegramUpdate{
		Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: 202}, Text: "/read msg-2"},
	}); err != nil {
		t.Fatalf("read under summary: %v", err)
	}
	msg, _ = tg.last()
	if strings.Contains(msg.Req.Text, "CONFIDENTIAL BODY") {
		t.Fatalf("summary policy leaked full body: %q", msg.Req.Text)
	}

	// 2. full_body policy: allows full body, still blocks sending.
	tenants.configs["t1"] = bot.TenantConfig{
		TenantID:      "t1",
		Enabled:       true,
		ContentPolicy: bot.PolicyFullBody,
	}
	if err := b.HandleUpdate(ctx, "default", bot.TelegramUpdate{
		Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: 202}, Text: "/read msg-2"},
	}); err != nil {
		t.Fatalf("read under full_body: %v", err)
	}
	msg, _ = tg.last()
	if !strings.Contains(msg.Req.Text, "CONFIDENTIAL BODY SECRET TEXT") {
		t.Fatalf("expected full body under full_body policy, got %q", msg.Req.Text)
	}
	if err := b.HandleUpdate(ctx, "default", bot.TelegramUpdate{
		Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: 202}, Text: "/reply msg-2 Thanks!"},
	}); err != nil {
		t.Fatalf("reply under full_body: %v", err)
	}
	msg, _ = tg.last()
	if !strings.Contains(strings.ToLower(msg.Req.Text), "denied by tenant policy") {
		t.Fatalf("expected send denial under full_body, got %q", msg.Req.Text)
	}

	// 3. allow_send policy: allows /reply and /compose.
	tenants.configs["t1"] = bot.TenantConfig{
		TenantID:      "t1",
		Enabled:       true,
		ContentPolicy: bot.PolicyAllowSend,
	}
	if err := b.HandleUpdate(ctx, "default", bot.TelegramUpdate{
		Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: 202}, Text: "/reply msg-2 Got it, thanks"},
	}); err != nil {
		t.Fatalf("reply under allow_send: %v", err)
	}
	if err := b.HandleUpdate(ctx, "default", bot.TelegramUpdate{
		Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: 202}, Text: "/compose bob@example.com | Hello | Meeting at 3pm"},
	}); err != nil {
		t.Fatalf("compose under allow_send: %v", err)
	}
	if len(svc.sent) != 2 {
		t.Fatalf("expected 2 sent emails, got %d", len(svc.sent))
	}
	if svc.sent[0].InReplyToMessageID != "msg-2" || svc.sent[0].Body != "Got it, thanks" {
		t.Fatalf("unexpected reply payload: %+v", svc.sent[0])
	}
	if svc.sent[1].To[0] != "bob@example.com" || svc.sent[1].Subject != "Hello" || svc.sent[1].Body != "Meeting at 3pm" {
		t.Fatalf("unexpected compose payload: %+v", svc.sent[1])
	}
}

func TestWhiteLabelBotRouting(t *testing.T) {
	b, tg, tenants, _, _, tokens := newTestHarness(t)
	ctx := context.Background()

	tenants.configs["acme"] = bot.TenantConfig{
		TenantID:           "acme",
		Enabled:            true,
		ContentPolicy:      bot.PolicyNotifyOnly,
		WhiteLabelBotToken: "acme-whitelabel-token",
		AdminChatIDs:       []int64{5001},
		NotifyTenantAlerts: true,
	}
	bindUser(t, tokens, "acme", "u-acme", 301)

	raw, _ := json.Marshal(bot.MessageReceivedData{
		MessageID: "m-wl",
		From:      "vip@partner.com",
		Subject:   "Contract",
		Folder:    "INBOX",
	})
	if err := b.HandleEvent(ctx, bot.EventEnvelope{
		ID:       "ev-wl",
		Type:     bot.EventMessageReceived,
		TenantID: "acme",
		UserID:   "u-acme",
		Data:     raw,
	}); err != nil {
		t.Fatalf("HandleEvent: %v", err)
	}

	got, _ := tg.last()
	if got.BotToken != "acme-whitelabel-token" {
		t.Fatalf("expected white-label token, got %q", got.BotToken)
	}

	// Inbound command on white-label webhook routes reply via white-label token.
	if err := b.HandleUpdate(ctx, "acme", bot.TelegramUpdate{
		Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: 301}, Text: "/help"},
	}); err != nil {
		t.Fatalf("HandleUpdate white-label: %v", err)
	}
	got, _ = tg.last()
	if got.BotToken != "acme-whitelabel-token" {
		t.Fatalf("expected white-label reply token, got %q", got.BotToken)
	}
}

func TestNotificationFiltersAndQuickActions(t *testing.T) {
	b, tg, tenants, prefs, svc, tokens := newTestHarness(t)
	ctx := context.Background()

	tenants.configs["t1"] = bot.TenantConfig{
		TenantID:      "t1",
		Enabled:       true,
		ContentPolicy: bot.PolicyNotifyOnly,
	}
	prefs.prefs["t1:u1"] = bot.UserPreferences{
		Enabled: true,
		Filters: bot.NotificationFilter{
			Senders: []string{"@vip.com"},
			Folders: []string{"INBOX"},
			RuleIDs: []string{"rule-urgent"},
		},
	}
	bindUser(t, tokens, "t1", "u1", 401)

	// Non-matching sender should be filtered out.
	nonMatch, _ := json.Marshal(bot.MessageReceivedData{
		MessageID: "m-skip",
		From:      "spam@other.com",
		Subject:   "Promo",
		Folder:    "INBOX",
		RuleIDs:   []string{"rule-urgent"},
	})
	_ = b.HandleEvent(ctx, bot.EventEnvelope{Type: bot.EventMessageReceived, TenantID: "t1", UserID: "u1", Data: nonMatch})
	if len(tg.all()) != 0 {
		t.Fatalf("expected filtered message to be skipped")
	}

	// Matching message triggers notification.
	match, _ := json.Marshal(bot.MessageReceivedData{
		MessageID: "m-keep",
		From:      "ceo@vip.com",
		Subject:   "Urgent",
		Folder:    "INBOX",
		RuleIDs:   []string{"rule-urgent"},
	})
	_ = b.HandleEvent(ctx, bot.EventEnvelope{Type: bot.EventMessageReceived, TenantID: "t1", UserID: "u1", Data: match})
	if len(tg.all()) != 1 {
		t.Fatalf("expected 1 notification, got %d", len(tg.all()))
	}

	// Quick actions via callback queries and commands.
	for _, cbData := range []string{"act:read:m-keep", "act:archive:m-keep", "act:spam:m-keep", "act:star:m-keep"} {
		if err := b.HandleUpdate(ctx, "default", bot.TelegramUpdate{
			CallbackQuery: &bot.TelegramCallbackQuery{
				ID:      "cb-1",
				Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: 401}},
				Data:    cbData,
			},
		}); err != nil {
			t.Fatalf("callback %s: %v", cbData, err)
		}
	}
	if len(svc.actions) != 4 {
		t.Fatalf("expected 4 quick actions, got %v", svc.actions)
	}
}

func TestSecurityAlertsTenantAlertsAndOps(t *testing.T) {
	b, tg, tenants, _, svc, tokens := newTestHarness(t)
	ctx := context.Background()

	tenants.configs["t1"] = bot.TenantConfig{
		TenantID:              "t1",
		Enabled:               true,
		AdminChatIDs:          []int64{7001},
		NotifyAnomalousLogins: true,
		NotifyTenantAlerts:    true,
	}
	bindUser(t, tokens, "t1", "u1", 601)

	// Capability 5: Anomalous login alert & 2FA approval.
	anomRaw, _ := json.Marshal(bot.LoginAnomalyData{
		Email:    "u1@t1.com",
		IP:       "203.0.113.5",
		Location: "Unknown",
		Reason:   "impossible_travel",
		Attempts: 5,
	})
	_ = b.HandleEvent(ctx, bot.EventEnvelope{Type: bot.EventAuthLoginFailedAnomaly, TenantID: "t1", UserID: "u1", Data: anomRaw})

	chalRaw, _ := json.Marshal(bot.LoginChallengeData{
		ChallengeID: "chal-77",
		Email:       "u1@t1.com",
		IP:          "203.0.113.5",
	})
	_ = b.HandleEvent(ctx, bot.EventEnvelope{Type: bot.EventAuthLoginChallenge, TenantID: "t1", UserID: "u1", Data: chalRaw})
	_ = b.HandleUpdate(ctx, "default", bot.TelegramUpdate{
		CallbackQuery: &bot.TelegramCallbackQuery{
			ID:      "cb-auth",
			Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: 601}},
			Data:    "auth:approve:chal-77",
		},
	})
	if len(svc.challenges) != 1 || !svc.challenges[0].Approved || svc.challenges[0].ChallengeID != "chal-77" {
		t.Fatalf("expected login approval recorded, got %+v", svc.challenges)
	}

	// Capability 6: Tenant admin alerts (DNS error, quota warning, bounce rate).
	dnsRaw, _ := json.Marshal(bot.DomainDNSErrorData{Domain: "t1.com", RecordType: "MX", Error: "NXDOMAIN"})
	quotaRaw, _ := json.Marshal(bot.QuotaWarningData{Resource: "storage", UsedPercent: 92.5, Detail: "92.5GB/100GB"})
	bounceRaw, _ := json.Marshal(bot.BounceRateHighData{Domain: "t1.com", BounceRate: 8.4, Window: "1h"})
	_ = b.HandleEvent(ctx, bot.EventEnvelope{Type: bot.EventDomainDNSError, TenantID: "t1", Data: dnsRaw})
	_ = b.HandleEvent(ctx, bot.EventEnvelope{Type: bot.EventQuotaWarning, TenantID: "t1", Data: quotaRaw})
	_ = b.HandleEvent(ctx, bot.EventEnvelope{Type: bot.EventBounceRateHigh, TenantID: "t1", Data: bounceRaw})

	// Capability 7: Platform ops alert (backup.failed.v1) & /ops query.
	backupRaw, _ := json.Marshal(bot.BackupFailedData{Target: "s3://backups/daily", Error: "timeout"})
	_ = b.HandleEvent(ctx, bot.EventEnvelope{Type: bot.EventBackupFailed, Data: backupRaw})

	// Authorized ops chat (9001) succeeds; unauthorized chat (601) denied.
	_ = b.HandleUpdate(ctx, "default", bot.TelegramUpdate{
		Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: 9001}, Text: "/ops"},
	})
	opsReply, _ := tg.last()
	if !strings.Contains(opsReply.Req.Text, "Queue Depth: 3") || !strings.Contains(opsReply.Req.Text, "postfix: healthy") {
		t.Fatalf("unexpected /ops reply: %q", opsReply.Req.Text)
	}

	_ = b.HandleUpdate(ctx, "default", bot.TelegramUpdate{
		Message: &bot.TelegramMessage{Chat: bot.TelegramChat{ID: 601}, Text: "/ops"},
	})
	deniedReply, _ := tg.last()
	if !strings.Contains(strings.ToLower(deniedReply.Req.Text), "unauthorized") {
		t.Fatalf("expected unauthorized for non-ops chat, got %q", deniedReply.Req.Text)
	}
}

func TestOAuthBindUnbindAndHTTPHandlers(t *testing.T) {
	b, tg, _, _, _, _ := newTestHarness(t)
	ctx := context.Background()

	// Bind via /bind command.
	if err := b.HandleUpdate(ctx, "default", bot.TelegramUpdate{
		Message: &bot.TelegramMessage{
			Chat: bot.TelegramChat{ID: 801},
			From: &bot.TelegramUser{ID: 8010},
			Text: "/bind code-123",
		},
	}); err != nil {
		t.Fatalf("/bind: %v", err)
	}
	msg, _ := tg.last()
	if !strings.Contains(msg.Req.Text, "Mailbox bound") {
		t.Fatalf("expected bind confirmation, got %q", msg.Req.Text)
	}

	// HTTP /healthz & signed /events check.
	h := b.Handler()
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /healthz, got %d", rec.Code)
	}

	evBody, _ := json.Marshal(bot.EventEnvelope{
		ID:       "ev-http",
		Type:     bot.EventBackupFailed,
		Data:     json.RawMessage(`{"target":"pg","error":"disk full"}`),
	})
	mac := hmac.New(sha256.New, []byte("hook-secret"))
	mac.Write(evBody)
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))

	evReq := httptest.NewRequest(http.MethodPost, "/events", bytes.NewReader(evBody))
	evReq.Header.Set("X-UrMail-Signature", sig)
	evRec := httptest.NewRecorder()
	h.ServeHTTP(evRec, evReq)
	if evRec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 on signed /events, got %d: %s", evRec.Code, evRec.Body.String())
	}

	// Bad signature rejected.
	badReq := httptest.NewRequest(http.MethodPost, "/events", bytes.NewReader(evBody))
	badReq.Header.Set("X-UrMail-Signature", "sha256=deadbeef")
	badRec := httptest.NewRecorder()
	h.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on bad signature, got %d", badRec.Code)
	}
}
