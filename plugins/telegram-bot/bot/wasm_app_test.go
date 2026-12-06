package bot_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/plugins/telegram-bot/bot"
)

type mockHostPlatform struct {
	mu       sync.Mutex
	kv       map[string][]byte
	nowUnix  int64
	apiCalls []bot.HostAPICallRequest
	httpReqs []bot.HostHTTPRequest

	apiHandler  func(req bot.HostAPICallRequest) (bot.HostAPICallResponse, error)
	httpHandler func(req bot.HostHTTPRequest) (bot.HostHTTPResponse, error)
}

func newMockHostPlatform() *mockHostPlatform {
	return &mockHostPlatform{
		kv:      make(map[string][]byte),
		nowUnix: 1700000000,
	}
}

func (m *mockHostPlatform) HostAPICall(_ context.Context, req bot.HostAPICallRequest) (bot.HostAPICallResponse, error) {
	m.mu.Lock()
	m.apiCalls = append(m.apiCalls, req)
	fn := m.apiHandler
	m.mu.Unlock()
	if fn != nil {
		return fn(req)
	}
	return bot.HostAPICallResponse{Status: 200, BodyB64: base64.StdEncoding.EncodeToString([]byte(`{}`))}, nil
}

func (m *mockHostPlatform) DoHTTPRequest(_ context.Context, req bot.HostHTTPRequest) (bot.HostHTTPResponse, error) {
	m.mu.Lock()
	m.httpReqs = append(m.httpReqs, req)
	fn := m.httpHandler
	m.mu.Unlock()
	if fn != nil {
		return fn(req)
	}
	return bot.HostHTTPResponse{Status: 200, BodyB64: base64.StdEncoding.EncodeToString([]byte(`{"ok":true,"result":true}`))}, nil
}

func (m *mockHostPlatform) KVGet(_ context.Context, key string) ([]byte, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.kv[key]
	if !ok {
		return nil, false, nil
	}
	cp := append([]byte(nil), v...)
	return cp, true, nil
}

func (m *mockHostPlatform) KVPut(_ context.Context, key string, val []byte, _ int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.kv[key] = append([]byte(nil), val...)
	return nil
}

func (m *mockHostPlatform) KVDelete(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.kv, key)
	return nil
}

func (m *mockHostPlatform) KVList(_ context.Context, prefix string, _ int) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var keys []string
	for k := range m.kv {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return keys, nil
}

func (m *mockHostPlatform) Log(_, _ string, _ map[string]any) {}
func (m *mockHostPlatform) NowUnix() int64                    { return m.nowUnix }
func (m *mockHostPlatform) RandomBytes(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i + 1)
	}
	return b
}

func signTestInitData(botToken string, user bot.TelegramWebAppUser, authDate int64) string {
	userJSON, _ := json.Marshal(user)
	vals := url.Values{}
	vals.Set("auth_date", strconv.FormatInt(authDate, 10))
	vals.Set("user", string(userJSON))

	keys := []string{"auth_date", "user"}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+vals.Get(k))
	}
	dataCheck := strings.Join(parts, "\n")

	secretMAC := hmac.New(sha256.New, []byte("WebAppData"))
	_, _ = secretMAC.Write([]byte(botToken))
	checkMAC := hmac.New(sha256.New, secretMAC.Sum(nil))
	_, _ = checkMAC.Write([]byte(dataCheck))
	vals.Set("hash", hex.EncodeToString(checkMAC.Sum(nil)))
	return vals.Encode()
}

func b64JSON(v any) string {
	raw, _ := json.Marshal(v)
	return base64.StdEncoding.EncodeToString(raw)
}

func TestWASMPlugin_ConfigActionWebhookAndMiniApp(t *testing.T) {
	ctx := context.Background()
	plat := newMockHostPlatform()
	const botToken = "123456:TEST_TOKEN"

	plat.httpHandler = func(req bot.HostHTTPRequest) (bot.HostHTTPResponse, error) {
		switch {
		case strings.HasSuffix(req.URL, "/getMe"):
			return bot.HostHTTPResponse{
				Status:  200,
				BodyB64: b64JSON(map[string]any{"ok": true, "result": map[string]any{"id": 999, "is_bot": true, "username": "urmail_test_bot"}}),
			}, nil
		default:
			return bot.HostHTTPResponse{
				Status:  200,
				BodyB64: b64JSON(map[string]any{"ok": true, "result": true}),
			}, nil
		}
	}

	plat.apiHandler = func(req bot.HostAPICallRequest) (bot.HostAPICallResponse, error) {
		switch {
		case req.Method == "GET" && strings.HasPrefix(req.Path, "/api/plugin/v1/links"):
			return bot.HostAPICallResponse{
				Status: 200,
				BodyB64: b64JSON(map[string]any{
					"links": []map[string]any{
						{
							"id":                  10,
							"plugin_id":           "telegram-bot",
							"mailbox_id":          42,
							"email":               "alice@example.com",
							"external_subject":    "1001",
							"external_chat_id":    "1001",
							"delegated_scopes":    []string{"mail:read", "mail:send", "ai:summarize"},
							"content_policy":      "allow_send",
							"is_active_selection": true,
							"preferences":         map[string]any{"notify_enabled": true, "locale": "en"},
						},
					},
				}),
			}, nil
		case req.Method == "GET" && req.Path == "/api/plugin/v1/mailboxes/42/folders":
			return bot.HostAPICallResponse{
				Status:  200,
				BodyB64: b64JSON(map[string]any{"folders": []map[string]any{{"name": "INBOX", "unread_count": 1, "total_count": 5}}}),
			}, nil
		case req.Method == "GET" && strings.HasPrefix(req.Path, "/api/plugin/v1/mailboxes/42/messages?"):
			return bot.HostAPICallResponse{
				Status: 200,
				BodyB64: b64JSON(map[string]any{
					"messages": []map[string]any{
						{"uid": 7, "folder": "INBOX", "from": "bob@example.com", "subject": "Hello", "received_at": time.Unix(1700000000, 0).UTC()},
					},
				}),
			}, nil
		case req.Method == "GET" && req.Path == "/api/plugin/v1/ops/status":
			return bot.HostAPICallResponse{
				Status:  200,
				BodyB64: b64JSON(map[string]any{"queue_depth": 3, "deferred_count": 0}),
			}, nil
		case req.Method == "POST" && req.Path == "/api/plugin/v1/approvals/ch-1/respond":
			return bot.HostAPICallResponse{
				Status:  200,
				BodyB64: b64JSON(map[string]any{"challenge_id": "ch-1", "status": "approved", "decision": "approve"}),
			}, nil
		default:
			return bot.HostAPICallResponse{Status: 200, BodyB64: b64JSON(map[string]any{"ok": true})}, nil
		}
	}

	app, err := bot.NewWASMPlugin(plat)
	if err != nil {
		t.Fatalf("NewWASMPlugin: %v", err)
	}

	cfgBytes, _ := json.Marshal(map[string]any{
		"bot_token":      botToken,
		"bot_username":   "urmail_test_bot",
		"mode":           "webhook",
		"webhook_url":    "https://mail.example.com/hooks/telegram/webhook",
		"ops_chat_ids":   []int64{1001},
		"content_policy": "allow_send",
	})
	if err := app.OnConfigChanged(ctx, cfgBytes); err != nil {
		t.Fatalf("OnConfigChanged: %v", err)
	}

	// 1. Test on_action ("test")
	actResp := app.OnAction(ctx, bot.PluginActionRequest{ActionID: "test"})
	if !actResp.OK {
		t.Fatalf("OnAction(test) failed: %s", actResp.Error)
	}

	// 2. Test webhook secret verification & update handling
	badWebhook := app.HandleHTTP(ctx, bot.PluginHTTPRequest{
		Method:  "POST",
		Path:    "/hooks/telegram/webhook",
		Headers: map[string]string{"X-Telegram-Bot-Api-Secret-Token": "wrong"},
		BodyB64: b64JSON(bot.TelegramUpdate{UpdateID: 1}),
	})
	if badWebhook.Status != 401 {
		t.Fatalf("expected 401 for bad webhook secret, got %d", badWebhook.Status)
	}

	goodWebhook := app.HandleHTTP(ctx, bot.PluginHTTPRequest{
		Method:  "POST",
		Path:    "/hooks/telegram/webhook",
		Headers: map[string]string{"X-Telegram-Bot-Api-Secret-Token": bot.DeriveWebhookSecret(botToken)},
		BodyB64: b64JSON(bot.TelegramUpdate{
			UpdateID: 2,
			Message: &bot.TelegramMessage{
				MessageID: 10,
				From:      &bot.TelegramUser{ID: 1001, Username: "alice", LanguageCode: "en"},
				Chat:      bot.TelegramChat{ID: 1001, Type: "private"},
				Text:      "/start",
			},
		}),
	})
	if goodWebhook.Status != 200 {
		t.Fatalf("expected 200 for valid webhook, got %d", goodWebhook.Status)
	}

	// 3. Test Mini App /tg-app/api/auth & authenticated endpoints
	initData := signTestInitData(botToken, bot.TelegramWebAppUser{
		ID:           1001,
		Username:     "alice",
		LanguageCode: "en",
	}, plat.nowUnix)
	authResp := app.HandleHTTP(ctx, bot.PluginHTTPRequest{
		Method:  "POST",
		Path:    "/tg-app/api/auth",
		BodyB64: b64JSON(map[string]string{"init_data": initData}),
	})
	if authResp.Status != 200 {
		t.Fatalf("expected 200 for /tg-app/api/auth, got %d", authResp.Status)
	}
	var authOut struct {
		Token         string `json:"token"`
		OpsAuthorized bool   `json:"ops_authorized"`
	}
	rawAuth, _ := base64.StdEncoding.DecodeString(authResp.BodyB64)
	_ = json.Unmarshal(rawAuth, &authOut)
	if !strings.HasPrefix(authOut.Token, "urmt_") || !authOut.OpsAuthorized {
		t.Fatalf("unexpected auth output: %+v", authOut)
	}

	// Call /tg-app/api/ops/status with Bearer token
	opsResp := app.HandleHTTP(ctx, bot.PluginHTTPRequest{
		Method:  "GET",
		Path:    "/tg-app/api/ops/status",
		Headers: map[string]string{"Authorization": "Bearer " + authOut.Token},
	})
	if opsResp.Status != 200 {
		t.Fatalf("expected 200 for /tg-app/api/ops/status, got %d", opsResp.Status)
	}

	// Call /tg-app/api/messages/unified
	uniResp := app.HandleHTTP(ctx, bot.PluginHTTPRequest{
		Method:  "GET",
		Path:    "/tg-app/api/messages/unified",
		Headers: map[string]string{"Authorization": "Bearer " + authOut.Token},
	})
	if uniResp.Status != 200 {
		t.Fatalf("expected 200 for /tg-app/api/messages/unified, got %d", uniResp.Status)
	}

	// 4. Test OnEvent auth.login_challenge.v1 + approval callback
	challengePayload, _ := json.Marshal(bot.LoginChallengeData{
		ChallengeID: "ch-1",
		Token:       "one-time-tok",
		Email:       "alice@example.com",
		IP:          "1.2.3.4",
	})
	if err := app.OnEvent(ctx, bot.PluginEventEnvelope{
		DeliveryID: "deliv-1",
		EventType:  bot.EventAuthLoginChallenge,
		Timestamp:  plat.nowUnix,
		Payload:    challengePayload,
	}); err != nil {
		t.Fatalf("OnEvent(login_challenge): %v", err)
	}

	approveResp := app.HandleHTTP(ctx, bot.PluginHTTPRequest{
		Method:  "POST",
		Path:    "/hooks/telegram/webhook",
		Headers: map[string]string{"X-Telegram-Bot-Api-Secret-Token": bot.DeriveWebhookSecret(botToken)},
		BodyB64: b64JSON(bot.TelegramUpdate{
			UpdateID: 3,
			CallbackQuery: &bot.TelegramCallbackQuery{
				ID:   "cb-1",
				From: bot.TelegramUser{ID: 1001, LanguageCode: "en"},
				Message: &bot.TelegramMessage{
					MessageID: 20,
					Chat:      bot.TelegramChat{ID: 1001, Type: "private"},
				},
				Data: "mfa:y:ch-1",
			},
		}),
	})
	if approveResp.Status != 200 {
		t.Fatalf("expected 200 for approval callback, got %d", approveResp.Status)
	}

	// Verify /api/plugin/v1/approvals/ch-1/respond was called with one-time token
	foundApproval := false
	for _, c := range plat.apiCalls {
		if c.Path == "/api/plugin/v1/approvals/ch-1/respond" {
			foundApproval = true
			raw, _ := base64.StdEncoding.DecodeString(c.BodyB64)
			if !strings.Contains(string(raw), `"token":"one-time-tok"`) || !strings.Contains(string(raw), `"decision":"approve"`) {
				t.Fatalf("unexpected approval payload: %s", string(raw))
			}
		}
	}
	if !foundApproval {
		t.Fatalf("expected /api/plugin/v1/approvals/ch-1/respond call")
	}
}

func TestWASMPlugin_PollingTick(t *testing.T) {
	ctx := context.Background()
	plat := newMockHostPlatform()
	const botToken = "123456:POLL_TOKEN"

	plat.httpHandler = func(req bot.HostHTTPRequest) (bot.HostHTTPResponse, error) {
		if strings.Contains(req.URL, "/getUpdates") {
			return bot.HostHTTPResponse{
				Status: 200,
				BodyB64: b64JSON(map[string]any{
					"ok": true,
					"result": []bot.TelegramUpdate{
						{
							UpdateID: 55,
							Message: &bot.TelegramMessage{
								MessageID: 1,
								From:      &bot.TelegramUser{ID: 2002, LanguageCode: "en"},
								Chat:      bot.TelegramChat{ID: 2002, Type: "private"},
								Text:      "/help",
							},
						},
					},
				}),
			}, nil
		}
		return bot.HostHTTPResponse{Status: 200, BodyB64: b64JSON(map[string]any{"ok": true, "result": true})}, nil
	}

	app, err := bot.NewWASMPlugin(plat)
	if err != nil {
		t.Fatalf("NewWASMPlugin: %v", err)
	}
	cfgBytes, _ := json.Marshal(map[string]any{
		"bot_token": botToken,
		"mode":      "polling",
	})
	if err := app.OnConfigChanged(ctx, cfgBytes); err != nil {
		t.Fatalf("OnConfigChanged: %v", err)
	}
	if err := app.OnTick(ctx, bot.PluginTickRequest{TickName: "poll_updates", NowUnix: plat.nowUnix}); err != nil {
		t.Fatalf("OnTick: %v", err)
	}
	rawOff, ok, _ := plat.KVGet(ctx, "poll_offset")
	if !ok || string(rawOff) != "56" {
		t.Fatalf("expected poll_offset=56, got %q (ok=%v)", string(rawOff), ok)
	}
}
