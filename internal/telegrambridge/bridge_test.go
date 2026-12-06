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

type stubCertInventoryReader struct {
	certs []agentd.CertificateInventoryItem
	err   error
}

func (s stubCertInventoryReader) CertificateInventory(context.Context) ([]agentd.CertificateInventoryItem, error) {
	return s.certs, s.err
}

func TestEnrichOpsStatusWithCerts(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	in5Days := now.Add(5 * 24 * time.Hour)
	in60Days := now.Add(60 * 24 * time.Hour)
	expiredAt := now.Add(-2 * 24 * time.Hour)

	// 1. Empty DB tls_certs + on-disk certs (active, expiring within 14d, expired, pending)
	status := map[string]any{
		"tls_certs": map[string]any{
			"total":         int64(0),
			"expiring_soon": int64(0),
			"error_count":   int64(0),
		},
	}
	EnrichOpsStatusWithCerts(context.Background(), status, nil, stubCertInventoryReader{
		certs: []agentd.CertificateInventoryItem{
			{PrimaryDomain: "box.urmail.cn", Usage: "panel", Status: "active", NotAfter: &in60Days},
			{PrimaryDomain: "urmail.cn", Usage: "mail", Status: "expiring", NotAfter: &in5Days},
			{PrimaryDomain: "old.example.com", Usage: "mail", Status: "expired", NotAfter: &expiredAt},
			{PrimaryDomain: "888646.xyz", Usage: "mail", Status: "pending", NotAfter: &in60Days},
		},
	})
	tls := status["tls_certs"].(map[string]any)
	if tls["total"] != int64(4) {
		t.Fatalf("total = %v, want 4", tls["total"])
	}
	if tls["expiring_soon"] != int64(2) {
		t.Fatalf("expiring_soon = %v, want 2", tls["expiring_soon"])
	}
	if tls["error_count"] != int64(1) {
		t.Fatalf("error_count = %v, want 1", tls["error_count"])
	}
	if tls["next_expiry_at"] != expiredAt.Format(time.RFC3339) {
		t.Fatalf("next_expiry_at = %v, want %s", tls["next_expiry_at"], expiredAt.Format(time.RFC3339))
	}

	// 2. Merging with pre-existing DB tls_certs counts and earlier DB next_expiry_at
	in2Days := now.Add(2 * 24 * time.Hour)
	mergedStatus := map[string]any{
		"tls_certs": map[string]any{
			"total":          int64(2),
			"expiring_soon":  int64(1),
			"error_count":    int64(1),
			"next_expiry_at": in2Days.Format(time.RFC3339),
		},
	}
	EnrichOpsStatusWithCerts(context.Background(), mergedStatus, nil, stubCertInventoryReader{
		certs: []agentd.CertificateInventoryItem{
			{PrimaryDomain: "box.urmail.cn", Usage: "panel", Status: "active", NotAfter: &in60Days},
		},
	})
	mergedTLS := mergedStatus["tls_certs"].(map[string]any)
	if mergedTLS["total"] != int64(3) || mergedTLS["expiring_soon"] != int64(1) || mergedTLS["error_count"] != int64(1) {
		t.Fatalf("merged tls_certs = %+v", mergedTLS)
	}
	if mergedTLS["next_expiry_at"] != in2Days.Format(time.RFC3339) {
		t.Fatalf("merged next_expiry_at = %v, want %s", mergedTLS["next_expiry_at"], in2Days.Format(time.RFC3339))
	}

	// 3. Graceful degradation when CertInventoryReader returns an error
	errStatus := map[string]any{
		"tls_certs": map[string]any{
			"total":         int64(1),
			"expiring_soon": int64(0),
			"error_count":   int64(0),
		},
	}
	EnrichOpsStatusWithCerts(context.Background(), errStatus, nil, stubCertInventoryReader{
		err: context.DeadlineExceeded,
	})
	errTLS := errStatus["tls_certs"].(map[string]any)
	if errTLS["total"] != int64(1) {
		t.Fatalf("error fallback total = %v, want 1", errTLS["total"])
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

func TestFilterVisibleFolders(t *testing.T) {
	in := []webmail.Folder{
		{Name: "INBOX"},
		{Name: "dovecot", Flags: []string{`\Noselect`}},
		{Name: "dovecot.lda-dupes"},
		{Name: "dovecot.lda-dupes.locks"},
		{Name: "Dovecot.Index"},
		{Name: "Archive", Flags: []string{`\Archive`}},
		{Name: "NonSelectableParent", Flags: []string{`\Noselect`, `\HasChildren`}},
		{Name: "Sent", Flags: []string{`\Sent`}},
	}
	got := filterVisibleFolders(in)
	if len(got) != 3 {
		t.Fatalf("got %d visible folders (%+v), want 3", len(got), got)
	}
	want := []string{"INBOX", "Archive", "Sent"}
	for i, name := range want {
		if got[i].Name != name {
			t.Fatalf("got[%d] = %q, want %q", i, got[i].Name, name)
		}
	}
}

func TestMapSummariesDateFallbackAndTo(t *testing.T) {
	internal := time.Date(2026, 7, 28, 6, 36, 41, 0, time.UTC)
	explicit := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	b := &MailboxBinding{MailboxID: 10, MailboxAddress: "me@urmail.cn"}
	res := webmail.ListResult{
		UIDValidity: 7,
		Messages: []webmail.MessageSummary{
			{
				UID:          8,
				Subject:      "Undated Mail",
				From:         []webmail.Address{{Name: "Me", Email: "me@urmail.cn"}},
				To:           []webmail.Address{{Name: "Alice", Email: "alice@example.com"}},
				Date:         nil,
				InternalDate: &internal,
			},
			{
				UID:          9,
				Subject:      "Dated Mail",
				From:         []webmail.Address{{Email: "bob@example.com"}},
				To:           []webmail.Address{{Email: "me@urmail.cn"}},
				Date:         &explicit,
				InternalDate: &internal,
			},
		},
	}
	items := mapSummariesToMailListItems(b, "Sent", res)
	if len(items) != 2 {
		t.Fatalf("got %d items, want 2", len(items))
	}
	if items[0].Date == nil || !items[0].Date.Equal(internal) {
		t.Fatalf("expected InternalDate fallback %v, got %v", internal, items[0].Date)
	}
	if items[0].To != "Alice <alice@example.com>" {
		t.Fatalf("items[0].To = %q, want Alice <alice@example.com>", items[0].To)
	}
	if items[1].Date == nil || !items[1].Date.Equal(explicit) {
		t.Fatalf("expected explicit Date %v, got %v", explicit, items[1].Date)
	}
	if items[1].To != "me@urmail.cn" {
		t.Fatalf("items[1].To = %q, want me@urmail.cn", items[1].To)
	}
}

func TestResolveMessageDatePrecedence(t *testing.T) {
	d1 := time.Date(2026, 12, 5, 1, 0, 0, 0, time.UTC)
	d2 := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	d3 := time.Date(2026, 12, 5, 3, 0, 0, 0, time.UTC)

	if got := resolveMessageDate(&webmail.Message{MessageSummary: webmail.MessageSummary{Date: &d1, InternalDate: &d3}, ReceivedDate: &d2}); got == nil || !got.Equal(d1) {
		t.Fatalf("want Date %v, got %v", d1, got)
	}
	if got := resolveMessageDate(&webmail.Message{MessageSummary: webmail.MessageSummary{InternalDate: &d3}, ReceivedDate: &d2}); got == nil || !got.Equal(d2) {
		t.Fatalf("want ReceivedDate %v, got %v", d2, got)
	}
	if got := resolveMessageDate(&webmail.Message{MessageSummary: webmail.MessageSummary{InternalDate: &d3}}); got == nil || !got.Equal(d3) {
		t.Fatalf("want InternalDate %v, got %v", d3, got)
	}
}

type stubAttachmentFetcher struct {
	parts map[string]struct {
		ct   string
		data []byte
	}
	calls map[string]int
}

func (s *stubAttachmentFetcher) GetAttachment(_ context.Context, _ string, _ uint32, partID string) (string, string, []byte, error) {
	if s.calls == nil {
		s.calls = make(map[string]int)
	}
	s.calls[partID]++
	p, ok := s.parts[partID]
	if !ok {
		return "", "", nil, io.EOF
	}
	return "inline", p.ct, p.data, nil
}

func TestBuildInlineCIDRewriter(t *testing.T) {
	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 0}
	fetcher := &stubAttachmentFetcher{
		parts: map[string]struct {
			ct   string
			data []byte
		}{
			"1.2": {ct: "image/png; name=logo.png", data: pngBytes},
			"1.3": {ct: "image/jpg", data: []byte{0xff, 0xd8, 0xff, 0xe0}},
			"1.4": {ct: "image/svg+xml", data: []byte("<svg></svg>")},
		},
	}
	atts := []webmail.AttachmentMeta{
		{Inline: true, PartID: "1.2", ContentType: "image/png", ContentID: "<Logo@Contabo.com>", Size: int64(len(pngBytes))},
		{Inline: true, PartID: "1.3", ContentType: "image/jpg", ContentID: "banner@contabo.com", Size: 4},
		{Inline: true, PartID: "1.4", ContentType: "image/svg+xml", ContentID: "evil@contabo.com", Size: 11},
	}

	rw := buildInlineCIDRewriter(context.Background(), fetcher, "INBOX", 38716, atts)
	if rw == nil {
		t.Fatal("expected non-nil CIDRewriter")
	}

	htmlIn := `<p><img src="CID:logo@contabo.com"><img src="cid:logo%40contabo.com"><img src="cid:banner@contabo.com"><img src="cid:evil@contabo.com"></p>`
	out, notes := webmail.SanitizeHTMLOpts(htmlIn, webmail.SanitizeOptions{
		AllowRemoteImages: false,
		CIDRewriter:       rw,
	})

	wantPNG := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes)
	if !strings.Contains(out, wantPNG) {
		t.Fatalf("expected inline PNG data URI in sanitized HTML, got: %s", out)
	}
	if !strings.Contains(out, "data:image/jpeg;base64,") {
		t.Fatalf("expected image/jpg normalized to data:image/jpeg;base64, got: %s", out)
	}
	if strings.Contains(out, "image/svg+xml") {
		t.Fatalf("SVG cid must be rejected, got: %s", out)
	}
	if fetcher.calls["1.2"] != 1 {
		t.Fatalf("expected CID part 1.2 fetched once (cached), got %d", fetcher.calls["1.2"])
	}
	if len(notes) == 0 || notes[0] != webmail.NoteCIDUnresolved {
		t.Fatalf("expected NoteCIDUnresolved for rejected SVG part, got %+v", notes)
	}
}

func TestBuildListQueryStarredAndUnread(t *testing.T) {
	if got := buildListQuery("", false, true); got != "is:starred" {
		t.Fatalf("got %q, want is:starred", got)
	}
	if got := buildListQuery("invoice", true, true); got != "is:unread is:starred invoice" {
		t.Fatalf("got %q, want is:unread is:starred invoice", got)
	}
	if got := buildListQuery("is:flagged invoice", true, true); got != "is:unread is:flagged invoice" {
		t.Fatalf("got %q, want is:unread is:flagged invoice", got)
	}
}

func TestSenderMatchesTrusted(t *testing.T) {
	from := []webmail.Address{{Name: "GitHub", Email: "Notifications@GitHub.com"}}
	if !senderMatchesTrusted(from, []string{"notifications@github.com"}) {
		t.Fatal("expected case-insensitive match for trusted sender")
	}
	if senderMatchesTrusted(from, []string{"other@github.com"}) {
		t.Fatal("did not expect non-matching sender to match")
	}
}

func TestMailOpsImageProxyRewriter(t *testing.T) {
	opsNoKey := &MailOps{}
	if rw := opsNoKey.imageProxyRewriter(1, 10); rw != nil {
		t.Fatal("expected nil rewriter when RenderKey is empty")
	}

	ops := &MailOps{RenderKey: []byte("test-render-signing-key-123")}
	rw := ops.imageProxyRewriter(7, 99)
	if rw == nil {
		t.Fatal("expected non-nil rewriter when RenderKey is set")
	}
	proxied, ok := rw("https://tracker.example.com/pixel.png")
	if !ok {
		t.Fatal("expected proxy rewrite to succeed")
	}
	if !strings.HasPrefix(proxied, "/api/v1/mailbox/images/proxy?u=") || !strings.Contains(proxied, "&sig=") {
		t.Fatalf("unexpected proxy URL format: %q", proxied)
	}
}
