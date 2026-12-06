package external

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/ssrf"
	"github.com/bushixiucai/urmail/internal/services/mailbox/provider"
)

// --- 1. Envelope Encryption Tests ---

func TestEnvelopeCipherRoundTripAndTamper(t *testing.T) {
	masterKey := make([]byte, 32)
	if _, err := rand.Read(masterKey); err != nil {
		t.Fatal(err)
	}
	cipher, err := NewEnvelopeCipher(masterKey)
	if err != nil {
		t.Fatalf("NewEnvelopeCipher: %v", err)
	}

	aad := []byte("linked_account:1:42:gmail")
	plaintext := []byte(`{"refresh_token":"1//0gSecretRefreshToken"}`)

	sealed, err := cipher.SealSecret(plaintext, aad)
	if err != nil {
		t.Fatalf("SealSecret: %v", err)
	}
	if bytes.Contains(sealed, plaintext) {
		t.Fatalf("sealed output leaked plaintext")
	}

	opened, err := cipher.OpenSecret(sealed, aad)
	if err != nil {
		t.Fatalf("OpenSecret: %v", err)
	}
	if !bytes.Equal(opened, plaintext) {
		t.Fatalf("opened mismatch: got %q want %q", opened, plaintext)
	}

	// Wrong AAD must be rejected.
	if _, err := cipher.OpenSecret(sealed, []byte("linked_account:1:99:gmail")); !errors.Is(err, ErrDecryptFailed) {
		t.Fatalf("expected ErrDecryptFailed for wrong AAD, got %v", err)
	}

	// Tampered ciphertext must be rejected.
	tampered := append([]byte(nil), sealed...)
	tampered[len(tampered)-1] ^= 0xff
	if _, err := cipher.OpenSecret(tampered, aad); !errors.Is(err, ErrDecryptFailed) {
		t.Fatalf("expected ErrDecryptFailed for tampered ciphertext, got %v", err)
	}

	// Unsupported version byte must be rejected.
	badVer := append([]byte(nil), sealed...)
	badVer[0] = 99
	if _, err := cipher.OpenSecret(badVer, aad); !errors.Is(err, ErrUnsupportedEnvelopeVersion) {
		t.Fatalf("expected ErrUnsupportedEnvelopeVersion, got %v", err)
	}

	// Truncated envelope must be rejected.
	if _, err := cipher.OpenSecret(sealed[:5], aad); !errors.Is(err, ErrInvalidCiphertext) {
		t.Fatalf("expected ErrInvalidCiphertext, got %v", err)
	}

	// Package-level helpers should interoperate with EnvelopeCipher.
	opened2, err := OpenSecret(masterKey, sealed, aad)
	if err != nil || !bytes.Equal(opened2, plaintext) {
		t.Fatalf("package OpenSecret failed: err=%v", err)
	}
}

func TestLoadEnvelopeCipherFromFiles(t *testing.T) {
	dir := t.TempDir()

	// Raw 32-byte key file.
	rawPath := filepath.Join(dir, "raw.key")
	rawKey := bytes.Repeat([]byte{0xAB}, 32)
	if err := os.WriteFile(rawPath, rawKey, 0o600); err != nil {
		t.Fatal(err)
	}
	c1, err := LoadEnvelopeCipher(rawPath)
	if err != nil {
		t.Fatalf("LoadEnvelopeCipher raw: %v", err)
	}
	sealed, err := c1.SealSecret([]byte("imap-pass"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := c1.OpenSecret(sealed, nil); err != nil || string(got) != "imap-pass" {
		t.Fatalf("raw key roundtrip failed: %v", err)
	}

	// PEM RSA private key file.
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(priv),
	})
	pemPath := filepath.Join(dir, "master.key")
	if err := os.WriteFile(pemPath, pemBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	c2, err := LoadEnvelopeCipher(pemPath)
	if err != nil {
		t.Fatalf("LoadEnvelopeCipher PEM: %v", err)
	}
	sealedPEM, err := c2.SealSecret([]byte("oauth-refresh"), []byte("aad"))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := c2.OpenSecret(sealedPEM, []byte("aad")); err != nil || string(got) != "oauth-refresh" {
		t.Fatalf("PEM key roundtrip failed: %v", err)
	}
}

// --- 2. SSRF & Port Whitelist Tests ---

func TestGenericIMAPSMTPSSRFAndPortWhitelist(t *testing.T) {
	// Non-whitelisted ports must be rejected at construction.
	for _, badPort := range []int{22, 25, 80, 8080, 6379} {
		_, err := NewGenericIMAPSMTPProvider(GenericIMAPSMTPConfig{
			IMAPHost: "imap.example.com",
			IMAPPort: badPort,
			Email:    "user@example.com",
			Password: "secret",
		})
		if !errors.Is(err, ssrf.ErrBlockedPort) {
			t.Fatalf("port %d: expected ssrf.ErrBlockedPort, got %v", badPort, err)
		}
	}

	// ExtraAllowedPorts should permit explicit admin exceptions.
	if _, err := NewGenericIMAPSMTPProvider(GenericIMAPSMTPConfig{
		IMAPHost:          "imap.example.com",
		IMAPPort:          2993,
		ExtraAllowedPorts: []int{2993},
		Email:             "user@example.com",
		Password:          "secret",
	}); err != nil {
		t.Fatalf("expected extra allowed port 2993 to succeed, got %v", err)
	}

	// Private / loopback / metadata IPs must be rejected by NewSafeDialer.
	blockedIPs := []string{"127.0.0.1", "10.0.0.5", "172.16.1.10", "192.168.1.1", "169.254.169.254", "::1"}
	for _, ipStr := range blockedIPs {
		p, err := NewGenericIMAPSMTPProvider(GenericIMAPSMTPConfig{
			IMAPHost:    ipStr,
			IMAPPort:    993,
			SMTPHost:    ipStr,
			SMTPPort:    465,
			Email:       "user@example.com",
			Password:    "secret",
			IMAPTLSMode: TLSModePlain,
			SMTPTLSMode: TLSModePlain,
		})
		if err != nil {
			t.Fatalf("construct provider for %s: %v", ipStr, err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, err = p.ListFolders(ctx, provider.ListFoldersRequest{})
		cancel()
		if !errors.Is(err, ssrf.ErrBlockedIP) {
			t.Fatalf("IP %s: expected ssrf.ErrBlockedIP, got %v", ipStr, err)
		}

		ctx2, cancel2 := context.WithTimeout(context.Background(), 2*time.Second)
		_, err = p.SendMessage(ctx2, provider.SendMessageRequest{
			To:      []string{"dest@example.com"},
			Subject: "hi",
		})
		cancel2()
		if !errors.Is(err, ssrf.ErrBlockedIP) {
			t.Fatalf("SMTP IP %s: expected ssrf.ErrBlockedIP, got %v", ipStr, err)
		}
	}

	// DNS rebinding / Guard.DialContext with blocked resolved IP.
	guard := &ssrf.Guard{
		LookupIP: func(_ context.Context, _, host string) ([]net.IP, error) {
			return []net.IP{net.ParseIP("169.254.169.254")}, nil
		},
	}
	if _, err := guard.DialContext(context.Background(), "tcp", "rebind.example.com:993"); !errors.Is(err, ssrf.ErrBlockedIP) {
		t.Fatalf("expected ErrBlockedIP on DNS rebind, got %v", err)
	}
}

// --- 3. GenericIMAPSMTPProvider Tests (in-memory net.Pipe) ---

func TestGenericIMAPSMTPOperationsAndSync(t *testing.T) {
	sampleMIME := "From: Alice <alice@remote.test>\r\n" +
		"To: Bob <bob@remote.test>\r\n" +
		"Subject: Hello External\r\n" +
		"Date: Mon, 01 Dec 2026 10:00:00 +0000\r\n" +
		"Message-ID: <msg-101@remote.test>\r\n" +
		"MIME-Version: 1.0\r\n" +
		"Content-Type: multipart/mixed; boundary=\"b1\"\r\n" +
		"\r\n" +
		"--b1\r\n" +
		"Content-Type: text/plain; charset=utf-8\r\n" +
		"\r\n" +
		"Hello from external IMAP!\r\n" +
		"--b1\r\n" +
		"Content-Type: text/plain; name=\"note.txt\"\r\n" +
		"Content-Disposition: attachment; filename=\"note.txt\"\r\n" +
		"Content-Transfer-Encoding: base64\r\n" +
		"\r\n" +
		base64.StdEncoding.EncodeToString([]byte("attachment-body")) + "\r\n" +
		"--b1--\r\n"

	var recordedCommands []string
	var smtpAuthSeen string
	var smtpRcpts []string
	var smtpData string

	dialPipe := func(_ context.Context, _, addr string) (net.Conn, error) {
		clientConn, serverConn := net.Pipe()
		if strings.HasSuffix(addr, ":993") || strings.HasSuffix(addr, ":143") {
			go serveMockIMAP(serverConn, sampleMIME, &recordedCommands)
		} else {
			go serveMockSMTP(serverConn, &smtpAuthSeen, &smtpRcpts, &smtpData)
		}
		return clientConn, nil
	}

	p, err := NewGenericIMAPSMTPProvider(GenericIMAPSMTPConfig{
		LinkedAccountID:  7,
		Email:            "bob@remote.test",
		IMAPHost:         "imap.remote.test",
		IMAPPort:         143,
		IMAPTLSMode:      TLSModePlain,
		SMTPHost:         "smtp.remote.test",
		SMTPPort:         587,
		SMTPTLSMode:      TLSModePlain,
		AuthMethod:       AuthMethodXOAuth2,
		OAuthAccessToken: "ya29.test-token",
		DialContext:      dialPipe,
	})
	if err != nil {
		t.Fatalf("NewGenericIMAPSMTPProvider: %v", err)
	}
	if p.ProviderKind() != provider.ProviderKindGenericIMAPSMTP {
		t.Fatalf("unexpected kind: %s", p.ProviderKind())
	}

	ctx := context.Background()

	folders, err := p.ListFolders(ctx, provider.ListFoldersRequest{})
	if err != nil {
		t.Fatalf("ListFolders: %v", err)
	}
	if len(folders) != 2 || folders[0].SpecialUse != `\Inbox` || folders[1].SpecialUse != `\Sent` {
		t.Fatalf("unexpected folders: %+v", folders)
	}

	listed, err := p.ListMessages(ctx, provider.ListMessagesRequest{Folder: "INBOX", Limit: 10})
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	if len(listed.Messages) != 1 || listed.Messages[0].Subject != "Hello External" || listed.UIDValidity != 555 {
		t.Fatalf("unexpected list result: %+v", listed)
	}

	detail, err := p.GetMessage(ctx, provider.GetMessageRequest{
		Folder: "INBOX",
		ID:     listed.Messages[0].ID,
	})
	if err != nil {
		t.Fatalf("GetMessage: %v", err)
	}
	if !strings.Contains(detail.TextBody, "Hello from external IMAP!") || len(detail.Attachments) != 1 {
		t.Fatalf("unexpected detail: %+v", detail)
	}

	att, err := p.GetAttachment(ctx, provider.GetAttachmentRequest{
		Folder: "INBOX",
		ID:     listed.Messages[0].ID,
		PartID: detail.Attachments[0].PartID,
	})
	if err != nil || string(att.Data) != "attachment-body" {
		t.Fatalf("GetAttachment failed: att=%+v err=%v", att, err)
	}

	// QRESYNC incremental delta test.
	prevCursor, _ := encodeIMAPCursor(imapSyncCursor{
		UIDValidity:   555,
		LastUID:       100,
		HighestModSeq: 900,
	})
	delta, err := p.SyncDelta(ctx, provider.SyncDeltaRequest{
		Folder: "INBOX",
		Cursor: prevCursor,
	})
	if err != nil {
		t.Fatalf("SyncDelta QRESYNC: %v", err)
	}
	if delta.State.UIDValidity != 555 || delta.State.HighestModSeq != 950 {
		t.Fatalf("unexpected delta state: %+v", delta.State)
	}
	if len(delta.Changes) != 2 {
		t.Fatalf("expected 2 delta changes (1 vanished, 1 new), got %+v", delta.Changes)
	}
	if delta.Changes[0].Kind != provider.DeltaChangeDelete || delta.Changes[1].Kind != provider.DeltaChangeUpsert {
		t.Fatalf("unexpected delta change kinds: %+v", delta.Changes)
	}

	// SendMessage via external SMTP with XOAUTH2 and Bcc stripping.
	sendRes, err := p.SendMessage(ctx, provider.SendMessageRequest{
		From:     "bob@remote.test",
		To:       []string{"alice@example.com"},
		Bcc:      []string{"secret@example.com"},
		Subject:  "Outbound Test",
		TextBody: "Hello via XOAUTH2 SMTP",
	})
	if err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	if sendRes.MessageID == "" || len(sendRes.Raw) == 0 {
		t.Fatalf("expected MessageID and Raw in SendMessageResult")
	}
	if !strings.HasPrefix(smtpAuthSeen, "XOAUTH2 ") {
		t.Fatalf("expected XOAUTH2 auth, got %q", smtpAuthSeen)
	}
	if len(smtpRcpts) != 2 {
		t.Fatalf("expected 2 RCPT TO (To + Bcc), got %v", smtpRcpts)
	}
	if strings.Contains(smtpData, "secret@example.com") {
		t.Fatalf("SMTP DATA must not leak Bcc header")
	}
}

func serveMockIMAP(conn net.Conn, sampleMIME string, recorded *[]string) {
	defer func() { _ = conn.Close() }()
	r := bufio.NewReader(conn)
	write := func(s string) { _, _ = io.WriteString(conn, s+"\r\n") }

	write("* OK [CAPABILITY IMAP4rev1 CONDSTORE QRESYNC MOVE UIDPLUS AUTH=XOAUTH2] MockIMAP ready")
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		*recorded = append(*recorded, line)
		tag, cmd, _ := strings.Cut(line, " ")
		upper := strings.ToUpper(cmd)

		switch {
		case upper == "CAPABILITY":
			write("* CAPABILITY IMAP4rev1 CONDSTORE QRESYNC MOVE UIDPLUS AUTH=XOAUTH2")
			write(tag + " OK CAPABILITY completed")
		case strings.HasPrefix(upper, "AUTHENTICATE XOAUTH2 "), strings.HasPrefix(upper, "LOGIN "):
			write(tag + " OK Authenticated")
		case strings.HasPrefix(upper, "LIST "):
			write(`* LIST (\HasNoChildren \Inbox) "/" "INBOX"`)
			write(`* LIST (\HasNoChildren \Sent) "/" "Sent"`)
			write(tag + " OK LIST completed")
		case strings.HasPrefix(upper, "STATUS "):
			write(`* STATUS "INBOX" (UIDVALIDITY 555 UIDNEXT 102 MESSAGES 1 UNSEEN 1 HIGHESTMODSEQ 950)`)
			write(tag + " OK STATUS completed")
		case strings.HasPrefix(upper, "ENABLE "):
			write("* ENABLED QRESYNC")
			write(tag + " OK ENABLE completed")
		case strings.HasPrefix(upper, "SELECT "):
			write("* 1 EXISTS")
			write("* OK [UIDVALIDITY 555] Ok")
			write("* OK [HIGHESTMODSEQ 950] Ok")
			if strings.Contains(upper, "QRESYNC") {
				write("* VANISHED (EARLIER) 99")
				write(`* 1 FETCH (UID 101 FLAGS (\Seen))`)
			}
			write(tag + " OK [READ-WRITE] SELECT completed")
		case strings.HasPrefix(upper, "UID SEARCH"):
			write("* SEARCH 101")
			write(tag + " OK SEARCH completed")
		case strings.HasPrefix(upper, "UID FETCH "):
			write(fmt.Sprintf(`* 1 FETCH (UID 101 FLAGS (\Seen) RFC822.SIZE %d BODY[] {%d}`, len(sampleMIME), len(sampleMIME)))
			_, _ = io.WriteString(conn, sampleMIME)
			write(")")
			write(tag + " OK FETCH completed")
		case strings.HasPrefix(upper, "UID STORE "):
			write(tag + " OK STORE completed")
		case strings.HasPrefix(upper, "UID MOVE "):
			write(tag + " OK [COPYUID 555 101 201] MOVE completed")
		default:
			write(tag + " OK")
		}
	}
}

func serveMockSMTP(conn net.Conn, authSeen *string, rcpts *[]string, dataOut *string) {
	defer func() { _ = conn.Close() }()
	r := bufio.NewReader(conn)
	write := func(s string) { _, _ = io.WriteString(conn, s+"\r\n") }

	write("220 smtp.remote.test ESMTP Mock")
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		upper := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(upper, "EHLO "):
			write("250-smtp.remote.test")
			write("250 AUTH PLAIN XOAUTH2")
		case strings.HasPrefix(upper, "AUTH "):
			*authSeen = line[5:]
			write("235 2.7.0 Authentication successful")
		case strings.HasPrefix(upper, "MAIL FROM:"):
			write("250 2.1.0 Ok")
		case strings.HasPrefix(upper, "RCPT TO:"):
			*rcpts = append(*rcpts, line[8:])
			write("250 2.1.5 Ok")
		case upper == "DATA":
			write("354 End data with <CR><LF>.<CR><LF>")
			var buf strings.Builder
			for {
				dl, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if dl == ".\r\n" || dl == ".\n" {
					break
				}
				buf.WriteString(dl)
			}
			*dataOut = buf.String()
			write("250 2.0.0 Ok: queued")
		case upper == "QUIT":
			write("221 2.0.0 Bye")
			return
		default:
			write("250 Ok")
		}
	}
}

// --- 4. RoundTripper Helper & GmailProvider Tests ---

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func jsonResponse(status int, payload any) *http.Response {
	var body []byte
	if payload != nil {
		body, _ = json.Marshal(payload)
	}
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(bytes.NewReader(body)),
	}
}

func TestGmailProvider(t *testing.T) {
	var sentRaw string
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "Bearer gmail-tok" {
			return jsonResponse(http.StatusUnauthorized, map[string]string{"error": "unauthorized"}), nil
		}
		p := r.URL.Path
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(p, "/users/me/labels"):
			return jsonResponse(http.StatusOK, map[string]any{
				"labels": []map[string]any{
					{"id": "INBOX", "name": "INBOX", "messagesTotal": 12, "messagesUnread": 3},
					{"id": "SENT", "name": "SENT", "messagesTotal": 5, "messagesUnread": 0},
				},
			}), nil
		case r.Method == http.MethodGet && strings.HasSuffix(p, "/users/me/labels/INBOX"):
			return jsonResponse(http.StatusOK, map[string]any{
				"id": "INBOX", "name": "INBOX", "messagesTotal": 12, "messagesUnread": 3,
			}), nil
		case r.Method == http.MethodGet && strings.HasSuffix(p, "/users/me/profile"):
			return jsonResponse(http.StatusOK, map[string]any{
				"historyId": "9001", "messagesTotal": 12,
			}), nil
		case r.Method == http.MethodGet && strings.HasSuffix(p, "/users/me/messages"):
			return jsonResponse(http.StatusOK, map[string]any{
				"messages":           []map[string]string{{"id": "gm-1", "threadId": "th-1"}},
				"resultSizeEstimate": 1,
			}), nil
		case r.Method == http.MethodGet && strings.HasSuffix(p, "/users/me/messages/gm-1"):
			return jsonResponse(http.StatusOK, map[string]any{
				"id":           "gm-1",
				"threadId":     "th-1",
				"labelIds":     []string{"INBOX", "UNREAD"},
				"snippet":      "Hi Gmail",
				"sizeEstimate": 512,
				"payload": map[string]any{
					"headers": []map[string]string{
						{"name": "Subject", "value": "Gmail Subject"},
						{"name": "From", "value": "sender@gmail.com"},
					},
					"parts": []map[string]any{
						{
							"partId":   "0",
							"mimeType": "text/plain",
							"body":     map[string]any{"data": base64.RawURLEncoding.EncodeToString([]byte("Hello Gmail body"))},
						},
						{
							"partId":   "1",
							"mimeType": "application/pdf",
							"filename": "doc.pdf",
							"body":     map[string]any{"attachmentId": "att-1", "size": 7},
						},
					},
				},
			}), nil
		case r.Method == http.MethodGet && strings.HasSuffix(p, "/users/me/messages/gm-1/attachments/att-1"):
			return jsonResponse(http.StatusOK, map[string]any{
				"size": 7,
				"data": base64.RawURLEncoding.EncodeToString([]byte("pdfdata")),
			}), nil
		case r.Method == http.MethodGet && strings.HasSuffix(p, "/users/me/history"):
			if r.URL.Query().Get("startHistoryId") == "expired" {
				return jsonResponse(http.StatusNotFound, map[string]string{"error": "historyId expired"}), nil
			}
			return jsonResponse(http.StatusOK, map[string]any{
				"historyId": "9005",
				"history": []map[string]any{
					{
						"messagesAdded": []map[string]any{
							{"message": map[string]any{"id": "gm-2", "labelIds": []string{"INBOX"}}},
						},
						"messagesDeleted": []map[string]any{
							{"message": map[string]any{"id": "gm-0"}},
						},
					},
				},
			}), nil
		case r.Method == http.MethodPost && strings.HasSuffix(p, "/users/me/messages/send"):
			var body struct {
				Raw string `json:"raw"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			rawBytes, _ := decodeBase64URL(body.Raw)
			sentRaw = string(rawBytes)
			return jsonResponse(http.StatusOK, map[string]string{"id": "gm-sent-1"}), nil
		case r.Method == http.MethodPost && strings.HasSuffix(p, "/users/me/messages/batchModify"):
			return jsonResponse(http.StatusOK, nil), nil
		default:
			return jsonResponse(http.StatusNotFound, nil), nil
		}
	})

	gp := NewGmailProvider(GmailConfig{
		LinkedAccountID: 11,
		Email:           "me@gmail.com",
		AccessToken:     "gmail-tok",
		HTTPClient:      &http.Client{Transport: rt},
	})
	if gp.ProviderKind() != provider.ProviderKindGmail {
		t.Fatalf("unexpected kind: %s", gp.ProviderKind())
	}

	ctx := context.Background()
	folders, err := gp.ListFolders(ctx, provider.ListFoldersRequest{})
	if err != nil || len(folders) != 2 || folders[0].SpecialUse != `\Inbox` {
		t.Fatalf("ListFolders: %+v, err=%v", folders, err)
	}

	detail, err := gp.GetMessage(ctx, provider.GetMessageRequest{
		ID: provider.CanonicalMessageID{LinkedAccountID: 11, ProviderNativeID: "gm-1"},
	})
	if err != nil || detail.TextBody != "Hello Gmail body" || len(detail.Attachments) != 1 {
		t.Fatalf("GetMessage: %+v, err=%v", detail, err)
	}

	att, err := gp.GetAttachment(ctx, provider.GetAttachmentRequest{
		ID:     detail.ID,
		PartID: "att-1",
	})
	if err != nil || string(att.Data) != "pdfdata" {
		t.Fatalf("GetAttachment: %+v, err=%v", att, err)
	}

	delta, err := gp.SyncDelta(ctx, provider.SyncDeltaRequest{Folder: "INBOX", Cursor: "9001"})
	if err != nil || delta.State.Cursor != "9005" || len(delta.Changes) != 2 {
		t.Fatalf("SyncDelta: %+v, err=%v", delta, err)
	}

	// Expired historyId falls back cleanly to initialSyncDelta.
	resetDelta, err := gp.SyncDelta(ctx, provider.SyncDeltaRequest{Folder: "INBOX", Cursor: "expired"})
	if err != nil || resetDelta.State.Cursor != "9001" || len(resetDelta.Changes) != 1 {
		t.Fatalf("SyncDelta expired fallback: %+v, err=%v", resetDelta, err)
	}

	sendRes, err := gp.SendMessage(ctx, provider.SendMessageRequest{
		To:       []string{"dest@example.com"},
		Subject:  "Gmail Outbound",
		TextBody: "Hi from GmailProvider",
	})
	if err != nil || sendRes.SentUID != "gm-sent-1" || !strings.Contains(sentRaw, "Subject: Gmail Outbound") {
		t.Fatalf("SendMessage: %+v, err=%v", sendRes, err)
	}
}

// --- 5. MSGraphProvider Tests ---

func TestMSGraphProvider(t *testing.T) {
	var sendMailBody map[string]any
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "Bearer ms-tok" {
			return jsonResponse(http.StatusUnauthorized, nil), nil
		}
		p := r.URL.Path
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(p, "/me/mailFolders"):
			return jsonResponse(http.StatusOK, map[string]any{
				"value": []map[string]any{
					{"id": "f-inbox", "displayName": "Inbox", "unreadItemCount": 2, "totalItemCount": 10},
				},
			}), nil
		case r.Method == http.MethodGet && strings.Contains(p, "/messages/delta"):
			if r.URL.Query().Get("$deltatoken") == "page2" {
				return jsonResponse(http.StatusOK, map[string]any{
					"value": []map[string]any{
						{"id": "msg-del", "@removed": map[string]string{"reason": "deleted"}},
					},
					"@odata.deltaLink": "https://graph.microsoft.com/v1.0/me/mailFolders/inbox/messages/delta?$deltatoken=final",
				}), nil
			}
			return jsonResponse(http.StatusOK, map[string]any{
				"value": []map[string]any{
					{
						"id":             "msg-1",
						"subject":        "Graph Hello",
						"isRead":         false,
						"hasAttachments": true,
					},
				},
				"@odata.nextLink": "https://graph.microsoft.com/v1.0/me/mailFolders/inbox/messages/delta?$deltatoken=page2",
			}), nil
		case r.Method == http.MethodGet && strings.HasSuffix(p, "/me/messages/msg-1"):
			return jsonResponse(http.StatusOK, map[string]any{
				"id":      "msg-1",
				"subject": "Graph Hello",
				"body":    map[string]string{"contentType": "html", "content": "<p>Hi Graph</p>"},
				"attachments": []map[string]any{
					{"id": "att-g1", "name": "a.txt", "contentType": "text/plain", "size": 4},
				},
			}), nil
		case r.Method == http.MethodGet && strings.HasSuffix(p, "/me/messages/msg-1/attachments/att-g1"):
			return jsonResponse(http.StatusOK, map[string]any{
				"id":           "att-g1",
				"name":         "a.txt",
				"contentType":  "text/plain",
				"contentBytes": base64.StdEncoding.EncodeToString([]byte("test")),
			}), nil
		case r.Method == http.MethodPost && strings.HasSuffix(p, "/me/sendMail"):
			_ = json.NewDecoder(r.Body).Decode(&sendMailBody)
			return jsonResponse(http.StatusAccepted, nil), nil
		default:
			return jsonResponse(http.StatusNotFound, nil), nil
		}
	})

	mg := NewMSGraphProvider(MSGraphConfig{
		LinkedAccountID: 22,
		AccessToken:     "ms-tok",
		HTTPClient:      &http.Client{Transport: rt},
	})
	ctx := context.Background()

	d1, err := mg.SyncDelta(ctx, provider.SyncDeltaRequest{Folder: "INBOX"})
	if err != nil || !d1.HasMore || len(d1.Changes) != 1 {
		t.Fatalf("SyncDelta page1: %+v, err=%v", d1, err)
	}
	d2, err := mg.SyncDelta(ctx, provider.SyncDeltaRequest{Folder: "INBOX", Cursor: d1.State.Cursor})
	if err != nil || d2.HasMore || len(d2.Changes) != 1 || d2.Changes[0].Kind != provider.DeltaChangeDelete {
		t.Fatalf("SyncDelta page2: %+v, err=%v", d2, err)
	}

	// Cursor URL from a foreign origin must be rejected.
	if _, err := mg.SyncDelta(ctx, provider.SyncDeltaRequest{
		Folder: "INBOX",
		Cursor: "https://evil.example.com/steal-token",
	}); !errors.Is(err, provider.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for foreign cursor URL, got %v", err)
	}

	detail, err := mg.GetMessage(ctx, provider.GetMessageRequest{
		ID: provider.CanonicalMessageID{LinkedAccountID: 22, ProviderNativeID: "msg-1"},
	})
	if err != nil || detail.HTMLBody != "<p>Hi Graph</p>" || len(detail.Attachments) != 1 {
		t.Fatalf("GetMessage: %+v, err=%v", detail, err)
	}

	if _, err := mg.SendMessage(ctx, provider.SendMessageRequest{
		To:       []string{"user@outlook.com"},
		Subject:  "Graph Out",
		TextBody: "Body",
	}); err != nil || sendMailBody == nil {
		t.Fatalf("SendMessage failed: %v", err)
	}
}

// --- 6. BYOOAuthManager Tests ---

func TestBYOOAuthManagerLifecycle(t *testing.T) {
	masterKey := bytes.Repeat([]byte{0x42}, 32)
	cipher, err := NewEnvelopeCipher(masterKey)
	if err != nil {
		t.Fatal(err)
	}
	store := NewMemoryOAuthAppStore()

	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		vals, _ := url.ParseQuery(string(raw))
		if vals.Get("client_secret") != "super-secret-client" {
			return jsonResponse(http.StatusUnauthorized, map[string]string{"error": "invalid_client"}), nil
		}
		if vals.Get("grant_type") == "authorization_code" {
			return jsonResponse(http.StatusOK, map[string]any{
				"access_token":  "at-123",
				"refresh_token": "rt-456",
				"token_type":    "Bearer",
				"expires_in":    3600,
				"scope":         "https://mail.google.com/",
			}), nil
		}
		return jsonResponse(http.StatusOK, map[string]any{
			"access_token": "at-refreshed",
			"token_type":   "Bearer",
			"expires_in":   3600,
		}), nil
	})

	mgr, err := NewBYOOAuthManager(BYOOAuthConfig{
		Store:          store,
		Cipher:         cipher,
		StateSecret:    []byte("0123456789abcdef0123456789abcdef"),
		AllowedDomains: []string{"mail.example.com", "*.tenant.example.com"},
		HTTPClient:     &http.Client{Transport: rt},
	})
	if err != nil {
		t.Fatalf("NewBYOOAuthManager: %v", err)
	}

	ctx := context.Background()

	// Invalid redirect URIs must be rejected.
	for _, bad := range []string{
		"http://mail.example.com/api/v1/oauth/external/callback",
		"https://mail.example.com/wrong/path",
		"https://evil.com/api/v1/oauth/external/callback",
	} {
		if _, err := mgr.SaveApp(ctx, 1, SaveOAuthAppRequest{
			Provider:     provider.ProviderKindGmail,
			ClientID:     "cid",
			ClientSecret: "sec",
			RedirectURI:  bad,
			Enabled:      true,
		}); !errors.Is(err, ErrInvalidRedirectURI) {
			t.Fatalf("expected ErrInvalidRedirectURI for %q, got %v", bad, err)
		}
	}

	// Valid wildcard domain + fixed callback path.
	summary, err := mgr.SaveApp(ctx, 1, SaveOAuthAppRequest{
		Provider:     provider.ProviderKindGmail,
		ClientID:     "google-client-id",
		ClientSecret: "super-secret-client",
		RedirectURI:  "https://sub.tenant.example.com/api/v1/oauth/external/callback",
		Enabled:      true,
	})
	if err != nil || !summary.HasSecret {
		t.Fatalf("SaveApp failed: summary=%+v err=%v", summary, err)
	}

	authRes, err := mgr.BuildAuthorizationURL(ctx, 1, AuthorizationURLRequest{
		Provider:     provider.ProviderKindGmail,
		MailboxID:    99,
		CodeVerifier: "pkce-verifier-123",
	})
	if err != nil {
		t.Fatalf("BuildAuthorizationURL: %v", err)
	}
	parsedAuth, err := url.Parse(authRes.URL)
	if err != nil {
		t.Fatal(err)
	}
	if parsedAuth.Query().Get("redirect_uri") != "https://sub.tenant.example.com/api/v1/oauth/external/callback" {
		t.Fatalf("unexpected redirect_uri: %s", parsedAuth.Query().Get("redirect_uri"))
	}
	if parsedAuth.Query().Get("code_challenge_method") != "S256" {
		t.Fatalf("missing PKCE S256")
	}

	// Tampered state must be rejected.
	if _, err := mgr.ExchangeCallback(ctx, 1, CallbackRequest{
		Code:  "auth-code",
		State: authRes.State + "tamper",
	}); !errors.Is(err, ErrInvalidOAuthState) {
		t.Fatalf("expected ErrInvalidOAuthState, got %v", err)
	}

	// Valid callback exchanges code and seals credentials.
	sealed, err := mgr.ExchangeCallback(ctx, 1, CallbackRequest{
		Code:         "auth-code",
		State:        authRes.State,
		CodeVerifier: "pkce-verifier-123",
	})
	if err != nil {
		t.Fatalf("ExchangeCallback: %v", err)
	}
	var decoded OAuthTokenPayload
	if err := cipher.OpenJSON(sealed.EncryptedBlob, linkedAccountAAD(1, 99, provider.ProviderKindGmail), &decoded); err != nil {
		t.Fatalf("OpenJSON sealed tokens: %v", err)
	}
	if decoded.AccessToken != "at-123" || decoded.RefreshToken != "rt-456" {
		t.Fatalf("unexpected decoded tokens: %+v", decoded)
	}

	// Refresh preserves existing refresh_token when omitted by provider.
	refreshed, newAT, err := mgr.RefreshAccessToken(ctx, 1, 99, provider.ProviderKindGmail, sealed.EncryptedBlob)
	if err != nil || newAT != "at-refreshed" {
		t.Fatalf("RefreshAccessToken: newAT=%q err=%v", newAT, err)
	}
	var decodedRefreshed OAuthTokenPayload
	if err := cipher.OpenJSON(refreshed.EncryptedBlob, linkedAccountAAD(1, 99, provider.ProviderKindGmail), &decodedRefreshed); err != nil {
		t.Fatal(err)
	}
	if decodedRefreshed.RefreshToken != "rt-456" || decodedRefreshed.AccessToken != "at-refreshed" {
		t.Fatalf("unexpected refreshed payload: %+v", decodedRefreshed)
	}
}
