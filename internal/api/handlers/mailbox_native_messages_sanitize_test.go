package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bushixiucai/urmail/internal/domain/mail"
	"github.com/bushixiucai/urmail/internal/webmail"
)

func newSanitizeTestHandler(t *testing.T, msg *webmail.Message) (*MailboxNativeHandler, *fakeIMAPClient, func(method, path string) *httptest.ResponseRecorder) {
	t.Helper()
	loginAttempts = newLoginLimiter()
	password := "correct-horse-battery"
	hash, err := mail.HashPassword(password)
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	sessions := &fakeMailboxSessions{}
	imap := &fakeIMAPClient{message: msg}
	h := &MailboxNativeHandler{
		Enabled:  true,
		Auth:     fakeMailboxAuth{tenantID: 7, mailboxID: 9, address: "alice@example.test", hash: hash},
		Sessions: sessions,
		Vault:    webmail.NewMemoryVault(),
		Dialer:   &fakeDialer{wantAddress: "alice@example.test", client: imap},
	}
	r := newNativeTestRouter(t, h, sessions)
	token := loginNative(t, r, "alice@example.test", password)
	return h, imap, func(method, path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(context.Background(), method, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		r.ServeHTTP(w, req)
		return w
	}
}

func TestGetMessageSanitizesHTMLRenderTime(t *testing.T) {
	msg := &webmail.Message{
		MessageSummary: webmail.MessageSummary{UID: 7, Subject: "Hi"},
		UIDValidity:    42,
		HTML: "<p>hi</p><script>alert(1)</script><img src=" + "\"" +
			"https://track.example/pixel.gif" + "\"" + "><img src=" + "\"" +
			"cid:logo@x" + "\"" + "><a href=" + "\"" +
			"javascript:alert(1)" + "\"" + ">x</a>",
		Attachments: []webmail.AttachmentMeta{
			{PartID: "3", Filename: "logo.png", ContentType: "image/png", Size: 3, ContentID: "logo@x"},
		},
	}
	msg2 := *msg
	msg2.HTML = "<p>hi</p><img src=\"https://track.example/pixel.gif\">"
	_, imap, auth := newSanitizeTestHandler(t, msg)
	folder := webmail.EncodeFolderName("INBOX")

	w := auth(http.MethodGet, "/api/v1/mailbox/folders/"+folder+"/messages/7")
	if w.Code != http.StatusOK {
		t.Fatalf("get %d %s", w.Code, w.Body.String())
	}
	var got struct {
		HTML  string   `json:"html"`
		Notes []string `json:"notes"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	body := strings.ToLower(got.HTML)
	for _, banned := range []string{"<script", "alert(1)", "https://track.example", "javascript:"} {
		if strings.Contains(body, banned) {
			t.Fatalf("unsanitized output contains %q: %s", banned, got.HTML)
		}
	}
	// cid image rewritten to the same-origin attachment endpoint.
	if !strings.Contains(got.HTML, "/api/v1/mailbox/folders/"+folder+"/messages/7/attachments/3?uid_validity=42") {
		t.Fatalf("cid not rewritten: %s", got.HTML)
	}
	blocked := false
	for _, n := range got.Notes {
		if n == webmail.NoteRemoteImagesBlocked {
			blocked = true
		}
	}
	if !blocked {
		t.Fatalf("want remote_images_blocked note, got %v", got.Notes)
	}

	// Opt-in re-request allows remote images (per-message user action).
	// The fake returns the same pointer; restore the fixture so this
	// request exercises a fresh parse (the handler mutates the returned
	// view render-time, the IMAP original is untouched in production).
	//
	// Without a render key the proxy cannot sign a URL, so the opt-in
	// stays blocked: a direct third-party URL would hand the reader's
	// address to the sender.
	imap.message = &msg2
	w = auth(http.MethodGet, "/api/v1/mailbox/folders/"+folder+"/messages/7?load_images=1")
	if w.Code != http.StatusOK {
		t.Fatalf("opt-in get %d %s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if strings.Contains(got.HTML, "https://track.example/pixel.gif") {
		t.Fatalf("remote image leaked without a render key: %s", got.HTML)
	}
}

// With a render key the opt-in request routes the remote image through
// the server-side proxy: the browser never contacts the third party.
func TestGetMessageProxiesRemoteImagesWhenAllowed(t *testing.T) {
	msg := &webmail.Message{
		MessageSummary: webmail.MessageSummary{UID: 7, Subject: "Hi"},
		UIDValidity:    42,
		HTML:           "<p>hi</p><img src=\"https://track.example/pixel.gif\" alt=\"pixel\">",
	}
	handler, imap, auth := newSanitizeTestHandler(t, msg)
	handler.RenderKey = []byte("render-key")
	folder := webmail.EncodeFolderName("INBOX")

	w := auth(http.MethodGet, "/api/v1/mailbox/folders/"+folder+"/messages/7?load_images=1")
	if w.Code != http.StatusOK {
		t.Fatalf("get %d %s", w.Code, w.Body.String())
	}
	var got struct {
		HTML string `json:"html"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if strings.Contains(got.HTML, "track.example") {
		t.Fatalf("third-party host survived the proxy rewrite: %s", got.HTML)
	}
	if !strings.Contains(got.HTML, "/api/v1/mailbox/images/proxy?u=") {
		t.Fatalf("remote image not proxied: %s", got.HTML)
	}

	// The default request still blocks remote images.
	imap.message = msg
	w = auth(http.MethodGet, "/api/v1/mailbox/folders/"+folder+"/messages/7")
	if w.Code != http.StatusOK {
		t.Fatalf("get %d %s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if strings.Contains(got.HTML, "/api/v1/mailbox/images/proxy") {
		t.Fatalf("remote image proxied without opt-in: %s", got.HTML)
	}
}

func TestGetMessageLoadImagesAuto(t *testing.T) {
	makeMsg := func(fromEmail string) *webmail.Message {
		return &webmail.Message{
			MessageSummary: webmail.MessageSummary{
				UID:     7,
				Subject: "Hi",
				From:    []webmail.Address{{Email: fromEmail}},
			},
			UIDValidity: 42,
			HTML:        "<p>hi</p><img src=\"https://track.example/pixel.gif\" alt=\"pixel\">",
		}
	}

	handler, imap, auth := newSanitizeTestHandler(t, makeMsg("newsletter@sender.test"))
	handler.RenderKey = []byte("render-key")
	settingsStore := &fakeSelfSettings{
		settings: MailboxSettings{
			Version:     1,
			Preferences: json.RawMessage(`{"allow_all_remote_images":true}`),
		},
	}
	handler.SelfSettings = settingsStore
	folder := webmail.EncodeFolderName("INBOX")

	// 1. load_images=auto honors allow_all_remote_images=true.
	w := auth(http.MethodGet, "/api/v1/mailbox/folders/"+folder+"/messages/7?load_images=auto")
	if w.Code != http.StatusOK {
		t.Fatalf("auto get %d %s", w.Code, w.Body.String())
	}
	var got struct {
		HTML  string   `json:"html"`
		Notes []string `json:"notes"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !strings.Contains(got.HTML, "/api/v1/mailbox/images/proxy?u=") {
		t.Fatalf("expected proxied remote image with allow_all_remote_images=true, got %s", got.HTML)
	}
	for _, n := range got.Notes {
		if n == webmail.NoteRemoteImagesBlocked {
			t.Fatalf("unexpected remote_images_blocked note: %v", got.Notes)
		}
	}

	// 2. Default request (no load_images) still blocks even when allow_all_remote_images=true.
	imap.message = makeMsg("newsletter@sender.test")
	w = auth(http.MethodGet, "/api/v1/mailbox/folders/"+folder+"/messages/7")
	if w.Code != http.StatusOK {
		t.Fatalf("default get %d %s", w.Code, w.Body.String())
	}
	got = struct {
		HTML  string   `json:"html"`
		Notes []string `json:"notes"`
	}{}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if strings.Contains(got.HTML, "/api/v1/mailbox/images/proxy") {
		t.Fatalf("default request must not proxy remote images: %s", got.HTML)
	}

	// 3. load_images=auto with allow_all_remote_images=false honors trusted_image_senders.
	settingsStore.settings.Preferences = json.RawMessage(`{"allow_all_remote_images":false,"trusted_image_senders":"trusted@sender.test"}`)
	imap.message = makeMsg("trusted@sender.test")
	w = auth(http.MethodGet, "/api/v1/mailbox/folders/"+folder+"/messages/7?load_images=auto")
	if w.Code != http.StatusOK {
		t.Fatalf("trusted auto get %d %s", w.Code, w.Body.String())
	}
	got = struct {
		HTML  string   `json:"html"`
		Notes []string `json:"notes"`
	}{}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !strings.Contains(got.HTML, "/api/v1/mailbox/images/proxy?u=") {
		t.Fatalf("expected proxied remote image for trusted sender, got %s", got.HTML)
	}

	// 4. load_images=auto with allow_all_remote_images=false blocks untrusted senders.
	imap.message = makeMsg("untrusted@sender.test")
	w = auth(http.MethodGet, "/api/v1/mailbox/folders/"+folder+"/messages/7?load_images=auto")
	if w.Code != http.StatusOK {
		t.Fatalf("untrusted auto get %d %s", w.Code, w.Body.String())
	}
	got = struct {
		HTML  string   `json:"html"`
		Notes []string `json:"notes"`
	}{}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if strings.Contains(got.HTML, "/api/v1/mailbox/images/proxy") {
		t.Fatalf("untrusted sender must stay blocked: %s", got.HTML)
	}
	blocked := false
	for _, n := range got.Notes {
		if n == webmail.NoteRemoteImagesBlocked {
			blocked = true
		}
	}
	if !blocked {
		t.Fatalf("want remote_images_blocked note for untrusted sender, got %v", got.Notes)
	}
}

func TestAttachmentContentDispositionSanitized(t *testing.T) {
	cases := []struct{ name, in, wantSub, banned string }{
		{"traversal", "../../etc/passwd", "passwd", "../"},
		{"backslash", "..\\..\\win", "win", "..\\"},
		{"control chars", "bad\n\rname.txt", "badname.txt", "\n"},
		{"empty", "", "attachment; filename=attachment-2.1", ""},
		{"dot", ".", "attachment; filename=attachment-2.1", ""},
		{"utf8 encoded", "r\u00e9sum\u00e9.pdf", "pdf", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := attachmentContentDisposition(tc.in, "2.1")
			if !strings.Contains(got, tc.wantSub) {
				t.Fatalf("want %q in %q", tc.wantSub, got)
			}
			if tc.banned != "" && strings.Contains(got, tc.banned) {
				t.Fatalf("banned %q in %q", tc.banned, got)
			}
			if !strings.HasPrefix(got, "attachment") {
				t.Fatalf("not attachment disposition: %q", got)
			}
		})
	}
}

func TestCIDAttachmentURLMapping(t *testing.T) {
	atts := []webmail.AttachmentMeta{
		{PartID: "1.2", ContentID: "logo@x"},
		{PartID: "2"},
	}
	fn := cidAttachmentURL("收件/工作", 9, atts, 42)
	url, ok := fn("logo@x")
	if !ok || url != "/api/v1/mailbox/folders/"+webmail.EncodeFolderName("收件/工作")+"/messages/9/attachments/1.2?uid_validity=42" {
		t.Fatalf("map: %q %v", url, ok)
	}
	if _, ok := fn("missing@x"); ok {
		t.Fatalf("unknown cid must not map")
	}
}
