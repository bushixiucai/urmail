package telegrambridge

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/agentd"
	"github.com/bushixiucai/urmail/internal/webmail"
)

func TestDeriveInternalSecretAndDecryptPlatformConfig(t *testing.T) {
	if got := DeriveInternalSecret("explicit-sec", "principal"); got != "explicit-sec" {
		t.Fatalf("expected explicit secret, got %q", got)
	}
	derived1 := DeriveInternalSecret("", "principal-abc")
	derived2 := DeriveInternalSecret("", "principal-abc")
	if derived1 == "" || derived1 != derived2 || len(derived1) != 64 {
		t.Fatalf("expected deterministic 64-hex derived secret, got %q", derived1)
	}
	if DeriveInternalSecret("", "") != "" {
		t.Fatal("expected empty secret when both inputs are empty")
	}

	// Encrypt platform config matching gateway/bootstrap.go AES-256-GCM(sha256(pepper)).
	pepper := "test-pepper-secret"
	key := sha256.Sum256([]byte(pepper))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		t.Fatal(err)
	}
	plain := `{"bot_token":"123:abc","bot_username":"urmail_test_bot","ops_chat_ids":[1001,1002]}`
	sealed := base64.StdEncoding.EncodeToString(gcm.Seal(nonce, nonce, []byte(plain), nil))

	cfg, err := DecryptPlatformConfig(sealed, pepper)
	if err != nil {
		t.Fatalf("DecryptPlatformConfig failed: %v", err)
	}
	if cfg["bot_token"] != "123:abc" || cfg["bot_username"] != "urmail_test_bot" {
		t.Fatalf("unexpected decrypted config: %+v", cfg)
	}
	ops := parseInt64Slice(cfg["ops_chat_ids"])
	if len(ops) != 2 || ops[0] != 1001 || ops[1] != 1002 {
		t.Fatalf("unexpected ops_chat_ids: %+v", ops)
	}
	if _, err := DecryptPlatformConfig(sealed, "wrong-pepper"); err == nil {
		t.Fatal("expected decryption failure with wrong pepper")
	}
}

func TestRequireInternalAuth(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/test", RequireInternalAuth("top-secret", false), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	// Non-loopback rejected even with valid secret.
	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	req.RemoteAddr = "198.51.100.2:12345"
	req.Header.Set(HeaderPluginSecret, "top-secret")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-loopback, got %d", w.Code)
	}

	// Loopback with wrong secret rejected.
	req = httptest.NewRequest(http.MethodGet, "/test", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	req.Header.Set(HeaderPluginSecret, "wrong")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for wrong secret, got %d", w.Code)
	}

	// Loopback with valid secret allowed.
	req = httptest.NewRequest(http.MethodGet, "/test", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	req.Header.Set(HeaderPluginSecret, "top-secret")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 for loopback + valid secret, got %d", w.Code)
	}
}

func TestPolicyAllowsCrossTenantIsolation(t *testing.T) {
	cases := []struct {
		policy string
		op     string
		want   bool
	}{
		{ContentPolicyNotifyOnly, "action", true},
		{ContentPolicyNotifyOnly, "summarize", false},
		{ContentPolicyNotifyOnly, "read", false},
		{ContentPolicyNotifyOnly, "send", false},

		{ContentPolicySummary, "action", true},
		{ContentPolicySummary, "summarize", true},
		{ContentPolicySummary, "read", false},
		{ContentPolicySummary, "send", false},

		{ContentPolicyFullBody, "action", true},
		{ContentPolicyFullBody, "summarize", true},
		{ContentPolicyFullBody, "read", true},
		{ContentPolicyFullBody, "send", false},

		{ContentPolicyAllowSend, "action", true},
		{ContentPolicyAllowSend, "summarize", true},
		{ContentPolicyAllowSend, "read", true},
		{ContentPolicyAllowSend, "send", true},
	}
	for _, tc := range cases {
		if got := PolicyAllows(tc.policy, tc.op); got != tc.want {
			t.Errorf("PolicyAllows(%q, %q) = %v, want %v", tc.policy, tc.op, got, tc.want)
		}
	}
}

func TestIsExcludedFolder(t *testing.T) {
	excluded := []struct {
		name  string
		flags []string
	}{
		{"Junk", nil},
		{"spam", nil},
		{"Trash", nil},
		{"Deleted Items", nil},
		{"drafts", nil},
		{"Sent", nil},
		{"Sent Messages", nil},
		{"CustomSpam", []string{`\Junk`}},
		{"MyTrash", []string{`\Trash`}},
		{"MyDrafts", []string{`\Drafts`}},
		{"OutboxCopy", []string{`\Sent`}},
	}
	for _, tc := range excluded {
		if !IsExcludedFolder(tc.name, tc.flags) {
			t.Errorf("expected IsExcludedFolder(%q, %v) = true", tc.name, tc.flags)
		}
	}
	if IsExcludedFolder("INBOX", []string{`\HasNoChildren`}) {
		t.Error("INBOX must not be excluded")
	}
	if IsExcludedFolder("VIP", nil) {
		t.Error("VIP custom folder must not be excluded")
	}
}

func TestBuildMessageReceivedPayloadMetadataOnly(t *testing.T) {
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	b := MailboxBinding{
		TenantID:       42,
		MailboxID:      99,
		MailboxAddress: "alice@example.com",
		TelegramChatID: 777001,
		Locale:         "en",
		ContentPolicy:  ContentPolicyNotifyOnly,
	}
	msg := &webmail.Message{
		MessageSummary: webmail.MessageSummary{
			UID:       123,
			Subject:   "Invoice #2026",
			From:      []webmail.Address{{Name: "Billing", Email: "billing@vendor.com"}},
			Date:      &now,
			MessageID: "<inv@vendor.com>",
		},
		UIDValidity: 55,
		Text:        "SUPER SECRET BODY TEXT THAT MUST NOT APPEAR IN OUTBOX",
		HTML:        "<p>SUPER SECRET HTML</p>",
		Attachments: []webmail.AttachmentMeta{
			{Inline: false, PartID: "2", Filename: "invoice.pdf", ContentType: "application/pdf", Size: 48120},
			{Inline: true, PartID: "1.2", Filename: "logo.png", ContentType: "image/png", Size: 1200},
		},
	}

	payload := BuildMessageReceivedPayload(b, "INBOX", msg)
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	if strings.Contains(s, "SUPER SECRET") {
		t.Fatalf("outbox payload leaked body content: %s", s)
	}
	atts, ok := payload["attachments"].([]AttachmentMeta)
	if !ok || len(atts) != 1 || atts[0].Filename != "invoice.pdf" || atts[0].SizeBytes != 48120 {
		t.Fatalf("unexpected attachment metadata: %+v", payload["attachments"])
	}
}

type stubQueueReader struct {
	snap agentd.QueueSnapshot
	err  error
}

func (s stubQueueReader) QueueSnapshot(context.Context) (agentd.QueueSnapshot, error) {
	return s.snap, s.err
}

func TestEnrichOpsStatusWithQueue(t *testing.T) {
	status := map[string]any{
		"queue_depth":        0,
		"deferred_count":     0,
		"last_backup_status": "success (uploaded)",
		"last_backup_at":     "2026-12-04T16:40:07Z",
		"service_health": map[string]string{
			"database":  "ok",
			"domains":   "4 active",
			"mailboxes": "47 active",
			"outbox":    "ok",
		},
	}

	EnrichOpsStatusWithQueue(context.Background(), status, stubQueueReader{
		snap: agentd.QueueSnapshot{
			Entries: []agentd.QueueEntry{
				{QueueID: "Q1", QueueName: "active"},
				{QueueID: "Q2", QueueName: "deferred"},
				{QueueID: "Q3", QueueName: "deferred"},
			},
		},
	})

	if status["queue_depth"] != 3 {
		t.Fatalf("queue_depth = %v, want 3", status["queue_depth"])
	}
	if status["deferred_count"] != 2 {
		t.Fatalf("deferred_count = %v, want 2", status["deferred_count"])
	}
	health := status["service_health"].(map[string]string)
	if health["postfix_queue"] != "ok" {
		t.Fatalf("postfix_queue = %q, want ok", health["postfix_queue"])
	}

	raw, err := json.Marshal(status)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		QueueDepth       int               `json:"queue_depth"`
		DeferredCount    int               `json:"deferred_count"`
		LastBackupStatus string            `json:"last_backup_status"`
		LastBackupAt     time.Time         `json:"last_backup_at"`
		ServiceHealth    map[string]string `json:"service_health"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal OpsStatus: %v", err)
	}
	if decoded.QueueDepth != 3 || decoded.DeferredCount != 2 || decoded.LastBackupStatus != "success (uploaded)" || decoded.LastBackupAt.IsZero() {
		t.Fatalf("unexpected decoded OpsStatus: %+v", decoded)
	}
}

func TestOpsStatusRejectsMissingChatID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	h := &Handler{Store: &Store{}}
	r.GET("/ops/status", h.OpsStatus)

	req := httptest.NewRequest(http.MethodGet, "/ops/status", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when telegram_chat_id is missing, got %d body=%s", w.Code, w.Body.String())
	}
}

type stubFlagSetter struct {
	calls int
	last  struct {
		folder string
		uids   []uint32
		add    []string
		remove []string
	}
	err error
}

func (s *stubFlagSetter) SetFlags(_ context.Context, folder string, uids []uint32, add, remove []string) error {
	s.calls++
	s.last.folder = folder
	s.last.uids = append([]uint32(nil), uids...)
	s.last.add = append([]string(nil), add...)
	s.last.remove = append([]string(nil), remove...)
	return s.err
}

func TestMarkSeenOnRead(t *testing.T) {
	ctx := context.Background()

	// Unread message: should call SetFlags with \Seen and return unread=false.
	st := &stubFlagSetter{}
	if unread := markSeenOnRead(ctx, st, "INBOX", 42, []string{`\Flagged`}); unread {
		t.Fatalf("expected unread=false after marking seen")
	}
	if st.calls != 1 || st.last.folder != "INBOX" || len(st.last.uids) != 1 || st.last.uids[0] != 42 || len(st.last.add) != 1 || st.last.add[0] != `\Seen` {
		t.Fatalf("unexpected SetFlags call: %+v", st.last)
	}

	// Already seen message: should skip SetFlags and return unread=false.
	st2 := &stubFlagSetter{}
	if unread := markSeenOnRead(ctx, st2, "INBOX", 43, []string{`\Seen`}); unread {
		t.Fatalf("expected unread=false for already-seen message")
	}
	if st2.calls != 0 {
		t.Fatalf("expected 0 SetFlags calls when already seen, got %d", st2.calls)
	}

	// SetFlags failure: keeps unread=true.
	st3 := &stubFlagSetter{err: context.DeadlineExceeded}
	if unread := markSeenOnRead(ctx, st3, "INBOX", 44, nil); !unread {
		t.Fatalf("expected unread=true when SetFlags fails")
	}
}

func TestBuildUnreadQuery(t *testing.T) {
	if got := buildUnreadQuery("", false); got != "" {
		t.Fatalf("got %q, want empty", got)
	}
	if got := buildUnreadQuery("", true); got != "is:unread" {
		t.Fatalf("got %q, want is:unread", got)
	}
	if got := buildUnreadQuery("invoice", true); got != "is:unread invoice" {
		t.Fatalf("got %q, want is:unread invoice", got)
	}
	if got := buildUnreadQuery("is:unread invoice", true); got != "is:unread invoice" {
		t.Fatalf("got %q, want is:unread invoice (no duplicate)", got)
	}
}
