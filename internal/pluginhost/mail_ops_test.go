package pluginhost

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net"
	"net/smtp"
	"strings"
	"testing"
	"time"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/platform/ssrf"
)

func TestMailOpsSSRFAndHostValidation(t *testing.T) {
	ctx := context.Background()

	cases := []struct {
		name    string
		env     *HostEnv
		host    string
		port    int
		wantErr string
	}{
		{
			name:    "unapproved host rejected",
			env:     &HostEnv{ApprovedHosts: []string{"imap.gmail.com"}, ApprovedHostCapabilities: []string{"net:imap_smtp@1"}},
			host:    "imap.evil.com",
			port:    993,
			wantErr: "not in approved_hosts",
		},
		{
			name:    "hard denied internal host dovecot",
			env:     &HostEnv{ApprovedHosts: []string{"*"}, ApprovedHostCapabilities: []string{"net:imap_smtp@1"}},
			host:    "dovecot",
			port:    993,
			wantErr: "forbidden",
		},
		{
			name:    "hard denied internal host postfix",
			env:     &HostEnv{ApprovedHosts: []string{"*"}, ApprovedHostCapabilities: []string{"net:imap_smtp@1"}},
			host:    "postfix",
			port:    587,
			wantErr: "forbidden",
		},
		{
			name:    "hard denied metadata host",
			env:     &HostEnv{ApprovedHosts: []string{"*"}, ApprovedHostCapabilities: []string{"net:imap_smtp@1"}},
			host:    "metadata.google.internal",
			port:    993,
			wantErr: "forbidden",
		},
		{
			name:    "hard denied link-local IP",
			env:     &HostEnv{ApprovedHosts: []string{"*"}, ApprovedHostCapabilities: []string{"net:imap_smtp@1"}},
			host:    "169.254.169.254",
			port:    993,
			wantErr: "forbidden",
		},
		{
			name:    "private RFC1918 IP blocked by SSRFGuard",
			env:     &HostEnv{ApprovedHosts: []string{"*"}, ApprovedHostCapabilities: []string{"net:imap_smtp@1"}},
			host:    "10.0.0.5",
			port:    993,
			wantErr: "blocked",
		},
		{
			name:    "loopback IP blocked by SSRFGuard",
			env:     &HostEnv{ApprovedHosts: []string{"*"}, ApprovedHostCapabilities: []string{"net:imap_smtp@1"}},
			host:    "127.0.0.1",
			port:    993,
			wantErr: "blocked",
		},
		{
			name: "DNS resolving to private IP blocked",
			env: &HostEnv{
				ApprovedHosts:            []string{"*"},
				ApprovedHostCapabilities: []string{"net:imap_smtp@1"},
				SSRFGuard: &ssrf.Guard{
					LookupIP: func(_ context.Context, _, _ string) ([]net.IP, error) {
						return []net.IP{net.ParseIP("192.168.1.10")}, nil
					},
				},
			},
			host:    "mail.example.com",
			port:    993,
			wantErr: "blocked",
		},
		{
			name:    "non-mail port rejected",
			env:     &HostEnv{ApprovedHosts: []string{"*"}, ApprovedHostCapabilities: []string{"net:imap_smtp@1"}},
			host:    "93.184.216.34",
			port:    8080,
			wantErr: "not allowed",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rawIMAP, _ := json.Marshal(plugingo.IMAPOpRequest{
				Host:     tc.host,
				Port:     tc.port,
				Username: "user@example.com",
				Password: "secret",
				Op:       "ping",
			})
			imapResp := tc.env.handleMailIMAPOp(ctx, rawIMAP)
			if imapResp.OK || !strings.Contains(strings.ToLower(imapResp.Error), tc.wantErr) {
				t.Fatalf("expected IMAP error containing %q, got %+v", tc.wantErr, imapResp)
			}

			rawSMTP, _ := json.Marshal(plugingo.SMTPSendRequest{
				Host:          tc.host,
				Port:          tc.port,
				Username:      "user@example.com",
				Password:      "secret",
				From:          "user@example.com",
				To:            []string{"to@example.com"},
				RawMessageB64: base64.StdEncoding.EncodeToString([]byte("Subject: hi\r\n\r\nbody")),
			})
			smtpResp := tc.env.handleMailSMTPSend(ctx, rawSMTP)
			if smtpResp.OK || !strings.Contains(strings.ToLower(smtpResp.Error), tc.wantErr) {
				t.Fatalf("expected SMTP error containing %q, got %+v", tc.wantErr, smtpResp)
			}
		})
	}

	t.Run("explicitly allowlisted private host passes validation", func(t *testing.T) {
		env := &HostEnv{
			ApprovedHosts:          []string{},
			ExplicitAllowedOrigins: []string{"imap://10.0.0.50:993"},
		}
		allowed, err := env.validateMailTarget(ctx, "10.0.0.50", 993)
		if err != nil || !allowed {
			t.Fatalf("expected explicit allowlist to pass, got allowed=%v err=%v", allowed, err)
		}
	})

	t.Run("explicit allowlist never bypasses hard denied IP", func(t *testing.T) {
		env := &HostEnv{
			ExplicitAllowedOrigins: []string{"169.254.169.254:993"},
		}
		if _, err := env.validateMailTarget(ctx, "169.254.169.254", 993); err == nil {
			t.Fatalf("expected hard denied IP to fail even when explicitly allowlisted")
		}
	})
}

func TestMailIMAPOpMockServer(t *testing.T) {
	ctx := context.Background()
	env := &HostEnv{
		ApprovedHosts:            []string{"imap.example.com"},
		ApprovedHostCapabilities: []string{"net:imap_smtp@1"},
		SSRFGuard: &ssrf.Guard{
			LookupIP: func(_ context.Context, _, _ string) ([]net.IP, error) {
				return []net.IP{net.ParseIP("93.184.216.34")}, nil
			},
		},
		allowPlaintextMailForTest: true,
		MailDialContext: func(_ context.Context, _, _ string) (net.Conn, error) {
			c, s := net.Pipe()
			go serveMockIMAP(s)
			return c, nil
		},
	}

	callIMAP := func(req plugingo.IMAPOpRequest) plugingo.IMAPOpResponse {
		req.Host = "imap.example.com"
		req.Port = 143
		req.TLSMode = "plain"
		req.Username = "alice@example.com"
		req.Password = "pw"
		raw, _ := json.Marshal(req)
		return env.handleMailIMAPOp(ctx, raw)
	}

	foldersResp := callIMAP(plugingo.IMAPOpRequest{Op: "list_folders"})
	if !foldersResp.OK || len(foldersResp.Folders) != 1 || foldersResp.Folders[0].Name != "INBOX" {
		t.Fatalf("unexpected list_folders response: %+v", foldersResp)
	}

	hdrResp := callIMAP(plugingo.IMAPOpRequest{Op: "fetch_headers", Folder: "INBOX"})
	if !hdrResp.OK || len(hdrResp.Messages) != 1 || hdrResp.Messages[0].Subject != "Hello WASM" {
		t.Fatalf("unexpected fetch_headers response: %+v", hdrResp)
	}

	bodyResp := callIMAP(plugingo.IMAPOpRequest{Op: "fetch_body", Folder: "INBOX", UID: 42})
	if !bodyResp.OK || bodyResp.BodyB64 == "" {
		t.Fatalf("unexpected fetch_body response: %+v", bodyResp)
	}
	rawBody, _ := base64.StdEncoding.DecodeString(bodyResp.BodyB64)
	if !strings.Contains(string(rawBody), "Hello world body") {
		t.Fatalf("unexpected fetched body: %s", string(rawBody))
	}

	syncResp := callIMAP(plugingo.IMAPOpRequest{Op: "sync_uids", Folder: "INBOX", SinceUID: 10, UIDValidity: 100})
	if !syncResp.OK || len(syncResp.UIDs) != 1 || syncResp.UIDs[0] != 42 {
		t.Fatalf("unexpected sync_uids response: %+v", syncResp)
	}

	readResp := callIMAP(plugingo.IMAPOpRequest{Op: "mark_read", Folder: "INBOX", UIDs: []uint32{42}, Read: true})
	if !readResp.OK {
		t.Fatalf("unexpected mark_read response: %+v", readResp)
	}

	starResp := callIMAP(plugingo.IMAPOpRequest{Op: "set_starred", Folder: "INBOX", UIDs: []uint32{42}, Starred: true})
	if !starResp.OK {
		t.Fatalf("unexpected set_starred(true) response: %+v", starResp)
	}
	unstarResp := callIMAP(plugingo.IMAPOpRequest{Op: "set_starred", Folder: "INBOX", UIDs: []uint32{42}, Starred: false})
	if !unstarResp.OK {
		t.Fatalf("unexpected set_starred(false) response: %+v", unstarResp)
	}

	delResp := callIMAP(plugingo.IMAPOpRequest{Op: "delete", Folder: "INBOX", UIDs: []uint32{42}})
	if !delResp.OK {
		t.Fatalf("unexpected delete response: %+v", delResp)
	}
}

func TestMailSMTPSendMockServer(t *testing.T) {
	ctx := context.Background()
	cert := generateSelfSignedCert(t, "smtp.example.com")
	var receivedData strings.Builder
	env := &HostEnv{
		ApprovedHosts:            []string{"smtp.example.com"},
		ApprovedHostCapabilities: []string{"net:imap_smtp@1"},
		SSRFGuard: &ssrf.Guard{
			LookupIP: func(_ context.Context, _, _ string) ([]net.IP, error) {
				return []net.IP{net.ParseIP("93.184.216.34")}, nil
			},
		},
		MailTLSConfig: &tls.Config{
			InsecureSkipVerify: true, //nolint:gosec // test-only self-signed cert
		},
		MailDialContext: func(_ context.Context, _, _ string) (net.Conn, error) {
			c, s := net.Pipe()
			tlsSrv := tls.Server(s, &tls.Config{Certificates: []tls.Certificate{cert}})
			go serveMockSMTP(tlsSrv, &receivedData)
			return c, nil
		},
	}

	raw, _ := json.Marshal(plugingo.SMTPSendRequest{
		Host:          "smtp.example.com",
		Port:          465,
		TLSMode:       "tls",
		Username:      "alice@example.com",
		Password:      "pw",
		From:          "alice@example.com",
		To:            []string{"bob@example.com"},
		RawMessageB64: base64.StdEncoding.EncodeToString([]byte("Subject: Test\r\n\r\nHello Bob")),
	})
	resp := env.handleMailSMTPSend(ctx, raw)
	if !resp.OK {
		t.Fatalf("expected SMTP send OK, got %+v", resp)
	}
	if !strings.Contains(receivedData.String(), "Hello Bob") {
		t.Fatalf("mock SMTP did not receive message body, got: %q", receivedData.String())
	}

	// Structured MIME send with text + html + attachments
	receivedData.Reset()
	attPayload := []byte("hello attachment bytes")
	rawStructured, _ := json.Marshal(plugingo.SMTPSendRequest{
		Host:      "smtp.example.com",
		Port:      465,
		TLSMode:   "tls",
		Username:  "alice@example.com",
		Password:  "pw",
		From:      "alice@example.com",
		To:        []string{"bob@example.com"},
		Cc:        []string{"carol@example.com"},
		Subject:   "Structured MIME",
		TextBody:  "Plain text body",
		HTMLBody:  "<p>HTML body</p>",
		InReplyTo: "<prev@example.com>",
		Attachments: []plugingo.SMTPAttachment{
			{
				Filename:    "../dir/report.txt",
				ContentType: "text/plain",
				ContentB64:  base64.StdEncoding.EncodeToString(attPayload),
			},
		},
	})
	respStructured := env.handleMailSMTPSend(ctx, rawStructured)
	if !respStructured.OK {
		t.Fatalf("expected structured SMTP send OK, got %+v", respStructured)
	}
	gotMIME := receivedData.String()
	for _, want := range []string{
		"multipart/mixed",
		"multipart/alternative",
		"Plain text body",
		"<p>HTML body</p>",
		`Content-Disposition: attachment; filename="report.txt"`,
		base64.StdEncoding.EncodeToString(attPayload),
	} {
		if !strings.Contains(gotMIME, want) {
			t.Fatalf("structured MIME missing %q in:\n%s", want, gotMIME)
		}
	}

	// Attachment exceeding 25 MiB cap must fail
	oversized := make([]byte, maxSMTPAttachmentsBytes+1)
	rawOversized, _ := json.Marshal(plugingo.SMTPSendRequest{
		Host:     "smtp.example.com",
		Port:     465,
		TLSMode:  "tls",
		Username: "alice@example.com",
		Password: "pw",
		From:     "alice@example.com",
		To:       []string{"bob@example.com"},
		Subject:  "Too big",
		Attachments: []plugingo.SMTPAttachment{
			{
				Filename:   "huge.bin",
				ContentB64: base64.StdEncoding.EncodeToString(oversized),
			},
		},
	})
	respOversized := env.handleMailSMTPSend(ctx, rawOversized)
	if respOversized.OK || !strings.Contains(respOversized.Error, "25 MiB") {
		t.Fatalf("expected 25 MiB limit error, got %+v", respOversized)
	}
}

func generateSelfSignedCert(t *testing.T, dnsName string) tls.Certificate {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	tmpl := x509.Certificate{
		SerialNumber: big.NewInt(1),
		DNSNames:     []string{dnsName},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatalf("create cert: %v", err)
	}
	return tls.Certificate{
		Certificate: [][]byte{der},
		PrivateKey:  priv,
	}
}

func serveMockIMAP(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	r := bufio.NewReader(conn)
	_, _ = fmt.Fprintf(conn, "* OK Mock IMAP Ready\r\n")
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		parts := strings.SplitN(line, " ", 2)
		if len(parts) < 2 {
			continue
		}
		tag, cmd := parts[0], parts[1]
		upper := strings.ToUpper(cmd)
		switch {
		case upper == "CAPABILITY":
			_, _ = fmt.Fprintf(conn, "* CAPABILITY IMAP4rev1 UIDPLUS\r\n%s OK CAPABILITY\r\n", tag)
		case strings.HasPrefix(upper, "LOGIN "):
			_, _ = fmt.Fprintf(conn, "%s OK LOGIN\r\n", tag)
		case strings.HasPrefix(upper, "LIST "):
			_, _ = fmt.Fprintf(conn, "* LIST (\\HasNoChildren) \"/\" \"INBOX\"\r\n%s OK LIST\r\n", tag)
		case strings.HasPrefix(upper, "STATUS "):
			_, _ = fmt.Fprintf(conn, "* STATUS \"INBOX\" (UIDVALIDITY 100 UIDNEXT 43 MESSAGES 1 UNSEEN 1)\r\n%s OK STATUS\r\n", tag)
		case strings.HasPrefix(upper, "SELECT "):
			_, _ = fmt.Fprintf(conn, "* 1 EXISTS\r\n* OK [UIDVALIDITY 100] UIDs valid\r\n%s OK SELECT\r\n", tag)
		case strings.HasPrefix(upper, "UID SEARCH SINCE "):
			_, _ = fmt.Fprintf(conn, "* SEARCH 42\r\n%s OK SEARCH\r\n", tag)
		case strings.HasPrefix(upper, "UID FETCH ") && strings.Contains(upper, "(UID INTERNALDATE)"):
			_, _ = fmt.Fprintf(conn, "* 1 FETCH (UID 42 INTERNALDATE \"06-Dec-2026 15:20:00 +0800\")\r\n%s OK FETCH\r\n", tag)
		case strings.HasPrefix(upper, "FETCH ") && strings.Contains(upper, "BODY.PEEK[HEADER]"):
			hdr := "Subject: Hello WASM\r\nFrom: sender@example.com\r\nTo: alice@example.com\r\n\r\n"
			_, _ = fmt.Fprintf(conn, "* 1 FETCH (UID 42 FLAGS () RFC822.SIZE %d BODY[HEADER] {%d}\r\n%s)\r\n%s OK FETCH\r\n", len(hdr), len(hdr), hdr, tag)
		case strings.HasPrefix(upper, "FETCH ") && strings.Contains(upper, "(UID)"):
			_, _ = fmt.Fprintf(conn, "* 1 FETCH (UID 42)\r\n%s OK FETCH\r\n", tag)
		case strings.HasPrefix(upper, "UID FETCH ") && strings.Contains(upper, "BODY.PEEK[HEADER]"):
			hdr := "Subject: Hello WASM\r\nFrom: sender@example.com\r\nTo: alice@example.com\r\n\r\n"
			_, _ = fmt.Fprintf(conn, "* 1 FETCH (UID 42 FLAGS () RFC822.SIZE %d BODY[HEADER] {%d}\r\n%s)\r\n%s OK FETCH\r\n", len(hdr), len(hdr), hdr, tag)
		case strings.HasPrefix(upper, "UID FETCH ") && strings.Contains(upper, "BODY.PEEK[]"):
			full := "Subject: Hello WASM\r\nFrom: sender@example.com\r\n\r\nHello world body"
			_, _ = fmt.Fprintf(conn, "* 1 FETCH (UID 42 FLAGS (\\Seen) RFC822.SIZE %d BODY[] {%d}\r\n%s)\r\n%s OK FETCH\r\n", len(full), len(full), full, tag)
		case strings.HasPrefix(upper, "UID STORE ") || strings.HasPrefix(upper, "UID EXPUNGE ") || upper == "EXPUNGE":
			_, _ = fmt.Fprintf(conn, "%s OK done\r\n", tag)
		case upper == "LOGOUT":
			_, _ = fmt.Fprintf(conn, "* BYE\r\n%s OK LOGOUT\r\n", tag)
			return
		default:
			_, _ = fmt.Fprintf(conn, "%s OK\r\n", tag)
		}
	}
}

func serveMockSMTP(conn net.Conn, dataOut *strings.Builder) {
	defer func() { _ = conn.Close() }()
	r := bufio.NewReader(conn)
	_, _ = fmt.Fprintf(conn, "220 mock.smtp.local ESMTP\r\n")
	inData := false
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		trimmed := strings.TrimRight(line, "\r\n")
		if inData {
			if trimmed == "." {
				inData = false
				_, _ = fmt.Fprintf(conn, "250 2.0.0 OK queued\r\n")
				continue
			}
			dataOut.WriteString(line)
			continue
		}
		upper := strings.ToUpper(trimmed)
		switch {
		case strings.HasPrefix(upper, "EHLO "), strings.HasPrefix(upper, "HELO "):
			_, _ = fmt.Fprintf(conn, "250-mock.smtp.local\r\n250 AUTH PLAIN\r\n")
		case strings.HasPrefix(upper, "AUTH PLAIN "):
			_, _ = fmt.Fprintf(conn, "235 2.7.0 Authentication successful\r\n")
		case strings.HasPrefix(upper, "MAIL FROM:"), strings.HasPrefix(upper, "RCPT TO:"):
			_, _ = fmt.Fprintf(conn, "250 2.1.0 OK\r\n")
		case upper == "DATA":
			inData = true
			_, _ = fmt.Fprintf(conn, "354 End data with <CR><LF>.<CR><LF>\r\n")
		case upper == "QUIT":
			_, _ = fmt.Fprintf(conn, "221 Bye\r\n")
			return
		default:
			_, _ = fmt.Fprintf(conn, "250 OK\r\n")
		}
	}
}

func TestMailIMAPSyncUIDsNewestFirst(t *testing.T) {
	ctx := context.Background()
	searchReturns := "* SEARCH" // 1st run: empty UID SEARCH SINCE -> sequence-number tail fallback
	env := &HostEnv{
		ApprovedHosts:            []string{"imap.example.com"},
		ApprovedHostCapabilities: []string{"net:imap_smtp@1"},
		SSRFGuard: &ssrf.Guard{
			LookupIP: func(_ context.Context, _, _ string) ([]net.IP, error) {
				return []net.IP{net.ParseIP("93.184.216.34")}, nil
			},
		},
		allowPlaintextMailForTest: true,
		MailDialContext: func(_ context.Context, _, _ string) (net.Conn, error) {
			c, s := net.Pipe()
			go func(conn net.Conn) {
				defer func() { _ = conn.Close() }()
				r := bufio.NewReader(conn)
				_, _ = fmt.Fprintf(conn, "* OK Mock IMAP Ready\r\n")
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					line = strings.TrimRight(line, "\r\n")
					parts := strings.SplitN(line, " ", 2)
					if len(parts) < 2 {
						continue
					}
					tag, cmd := parts[0], parts[1]
					upper := strings.ToUpper(cmd)
					switch {
					case upper == "CAPABILITY":
						_, _ = fmt.Fprintf(conn, "* CAPABILITY IMAP4rev1 UIDPLUS\r\n%s OK CAPABILITY\r\n", tag)
					case strings.HasPrefix(upper, "LOGIN "):
						_, _ = fmt.Fprintf(conn, "%s OK LOGIN\r\n", tag)
					case strings.HasPrefix(upper, "SELECT "):
						_, _ = fmt.Fprintf(conn, "* 10789 EXISTS\r\n* OK [UIDVALIDITY 200] UIDs valid\r\n%s OK SELECT\r\n", tag)
					case strings.HasPrefix(upper, "UID SEARCH SINCE "):
						_, _ = fmt.Fprintf(conn, "%s\r\n%s OK SEARCH\r\n", searchReturns, tag)
					case strings.HasPrefix(upper, "UID FETCH ") && strings.Contains(upper, "(UID INTERNALDATE)"):
						_, _ = fmt.Fprintf(conn, "* 1 FETCH (UID 500 INTERNALDATE \"06-Dec-2026 15:20:00 +0800\")\r\n")
						_, _ = fmt.Fprintf(conn, "* 2 FETCH (UID 420 INTERNALDATE \"03-Dec-2026 10:00:00 +0800\")\r\n")
						_, _ = fmt.Fprintf(conn, "* 3 FETCH (UID 10880 INTERNALDATE \"14-Dec-2020 01:20:04 +0800\")\r\n")
						_, _ = fmt.Fprintf(conn, "%s OK FETCH\r\n", tag)
					case strings.HasPrefix(upper, "UID FETCH 500,420 "):
						for i, uid := range []int{500, 420} {
							hdr := fmt.Sprintf("Subject: Recent %d\r\nFrom: s@example.com\r\n\r\n", uid)
							_, _ = fmt.Fprintf(conn, "* %d FETCH (UID %d FLAGS () RFC822.SIZE %d BODY[HEADER] {%d}\r\n%s)\r\n", i+1, uid, len(hdr), len(hdr), hdr)
						}
						_, _ = fmt.Fprintf(conn, "%s OK FETCH\r\n", tag)
					case strings.HasPrefix(upper, "FETCH 10787:10789 ") && strings.Contains(upper, "BODY.PEEK[HEADER]"):
						for i, uid := range []int{50030, 50040, 50050} {
							hdr := fmt.Sprintf("Subject: Msg %d\r\nFrom: s@example.com\r\n\r\n", uid)
							_, _ = fmt.Fprintf(conn, "* %d FETCH (UID %d FLAGS () RFC822.SIZE %d BODY[HEADER] {%d}\r\n%s)\r\n", 10787+i, uid, len(hdr), len(hdr), hdr)
						}
						_, _ = fmt.Fprintf(conn, "%s OK FETCH\r\n", tag)
					case strings.HasPrefix(upper, "FETCH 10787:10789 (UID)"):
						for i, uid := range []int{50030, 50040, 50050} {
							_, _ = fmt.Fprintf(conn, "* %d FETCH (UID %d)\r\n", 10787+i, uid)
						}
						_, _ = fmt.Fprintf(conn, "%s OK FETCH\r\n", tag)
					case strings.HasPrefix(upper, "UID FETCH 50040,50050 "):
						for i, uid := range []int{50040, 50050} {
							hdr := fmt.Sprintf("Subject: Msg %d\r\nFrom: s@example.com\r\n\r\n", uid)
							_, _ = fmt.Fprintf(conn, "* %d FETCH (UID %d FLAGS () RFC822.SIZE %d BODY[HEADER] {%d}\r\n%s)\r\n", 10788+i, uid, len(hdr), len(hdr), hdr)
						}
						_, _ = fmt.Fprintf(conn, "%s OK FETCH\r\n", tag)
					case upper == "LOGOUT":
						_, _ = fmt.Fprintf(conn, "* BYE\r\n%s OK LOGOUT\r\n", tag)
						return
					default:
						_, _ = fmt.Fprintf(conn, "%s OK\r\n", tag)
					}
				}
			}(s)
			return c, nil
		},
	}

	raw, _ := json.Marshal(plugingo.IMAPOpRequest{
		Host:     "imap.example.com",
		Port:     143,
		TLSMode:  "plain",
		Username: "alice@example.com",
		Password: "pw",
		Op:       "sync_uids",
		Folder:   "INBOX",
		SinceUID: 0,
		Limit:    3,
	})
	resp := env.handleMailIMAPOp(ctx, raw)
	if !resp.OK {
		t.Fatalf("sync_uids failed: %+v", resp)
	}
	if len(resp.UIDs) != 3 || resp.UIDs[0] != 50030 || resp.UIDs[1] != 50040 || resp.UIDs[2] != 50050 {
		t.Fatalf("expected fallback newest 3 UIDs [50030 50040 50050], got %v", resp.UIDs)
	}

	// Incremental fallback when UID SEARCH SINCE is empty.
	rawInc, _ := json.Marshal(plugingo.IMAPOpRequest{
		Host:        "imap.example.com",
		Port:        143,
		TLSMode:     "plain",
		Username:    "alice@example.com",
		Password:    "pw",
		Op:          "sync_uids",
		Folder:      "INBOX",
		SinceUID:    50030,
		UIDValidity: 200,
		Limit:       3,
	})
	respInc := env.handleMailIMAPOp(ctx, rawInc)
	if !respInc.OK {
		t.Fatalf("incremental sync_uids failed: %+v", respInc)
	}
	if len(respInc.UIDs) != 2 || respInc.UIDs[0] != 50040 || respInc.UIDs[1] != 50050 {
		t.Fatalf("expected incremental UIDs [50040 50050], got %v", respInc.UIDs)
	}

	// Non-monotonic UIDs (QQ Mail case): UID SEARCH SINCE returns 500, 420, 10880;
	// even with SinceUID=10880, newest 2 by INTERNALDATE [500, 420] must be returned.
	searchReturns = "* SEARCH 500 420 10880"
	rawRecent, _ := json.Marshal(plugingo.IMAPOpRequest{
		Host:        "imap.example.com",
		Port:        143,
		TLSMode:     "plain",
		Username:    "alice@example.com",
		Password:    "pw",
		Op:          "sync_uids",
		Folder:      "INBOX",
		SinceUID:    10880,
		UIDValidity: 200,
		Limit:       2,
	})
	respRecent := env.handleMailIMAPOp(ctx, rawRecent)
	if !respRecent.OK {
		t.Fatalf("recent date sync_uids failed: %+v", respRecent)
	}
	if len(respRecent.UIDs) != 2 || respRecent.UIDs[0] != 500 || respRecent.UIDs[1] != 420 {
		t.Fatalf("expected newest 2 UIDs by INTERNALDATE [500 420], got %v", respRecent.UIDs)
	}
}

func TestToHostIMAPMessageDecoding(t *testing.T) {
	// "测试主题" in UTF-8 base64 = 5rWL6K+V5Li76aKY
	// "测试主题" in GBK/GB18030 = \xb2\xe2\xca\xd4\xd6\xf7\xcc\xe2 -> base64: suLK1Nb3zOI=
	// "支付宝" in GBK = \xd6\xa7\xb8\xb6\xb1\xa6 -> base64: 1qe4trGm
	// "系统" in GB2312 Q-encoding = =CF=B5=CD=B3
	raw := strings.Join([]string{
		"Subject: =?UTF-8?B?5rWL6K+V5Li76aKY?= =?gb2312?Q?=CF=B5=CD=B3?=",
		"From: =?GBK?B?1qe4trGm?= <alipay@mail.alipay.com>",
		"To: =?gb18030?B?suLK1Nb3zOI=?= <user@example.com>",
		"Date: Wed, 03 Sep 2014 20:40:00 +0800",
		"Content-Type: multipart/mixed; boundary=abc",
		"",
		"",
	}, "\r\n")

	msg := toHostIMAPMessage(hostIMAPFetched{UID: 101, Raw: []byte(raw)}, 1, false)
	if msg.Subject != "测试主题系统" {
		t.Fatalf("unexpected decoded subject: %q", msg.Subject)
	}
	if !strings.Contains(msg.From, "支付宝") || !strings.Contains(msg.From, "alipay@mail.alipay.com") {
		t.Fatalf("unexpected decoded from: %q", msg.From)
	}
	if strings.Contains(msg.From, "=?") {
		t.Fatalf("from still contains encoded-word: %q", msg.From)
	}
	if len(msg.To) != 1 || msg.To[0] != "user@example.com" {
		t.Fatalf("unexpected decoded to: %v", msg.To)
	}
	if !msg.HasAttachments {
		t.Fatalf("expected HasAttachments=true")
	}

	// Raw unencoded GBK bytes in Subject and From
	rawGBK := "Subject: \xb2\xe2\xca\xd4\xd6\xf7\xcc\xe2\r\nFrom: \xd6\xa7\xb8\xb6\xb1\xa6 <pay@example.com>\r\n\r\n"
	msgGBK := toHostIMAPMessage(hostIMAPFetched{UID: 102, Raw: []byte(rawGBK)}, 1, false)
	if msgGBK.Subject != "测试主题" {
		t.Fatalf("unexpected raw GBK subject: %q", msgGBK.Subject)
	}
	if !strings.Contains(msgGBK.From, "支付宝") || !strings.Contains(msgGBK.From, "pay@example.com") {
		t.Fatalf("unexpected raw GBK from: %q", msgGBK.From)
	}
}

func TestMailIMAPFetchHeadersBeforeUnix(t *testing.T) {
	ctx := context.Background()
	var seenSearchCmd string
	env := &HostEnv{
		ApprovedHosts:            []string{"imap.example.com"},
		ApprovedHostCapabilities: []string{"net:imap_smtp@1"},
		SSRFGuard: &ssrf.Guard{
			LookupIP: func(_ context.Context, _, _ string) ([]net.IP, error) {
				return []net.IP{net.ParseIP("93.184.216.34")}, nil
			},
		},
		allowPlaintextMailForTest: true,
		MailDialContext: func(_ context.Context, _, _ string) (net.Conn, error) {
			c, s := net.Pipe()
			go func(conn net.Conn) {
				defer func() { _ = conn.Close() }()
				r := bufio.NewReader(conn)
				_, _ = fmt.Fprintf(conn, "* OK Mock IMAP Ready\r\n")
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					line = strings.TrimRight(line, "\r\n")
					parts := strings.SplitN(line, " ", 2)
					if len(parts) < 2 {
						continue
					}
					tag, cmd := parts[0], parts[1]
					upper := strings.ToUpper(cmd)
					switch {
					case upper == "CAPABILITY":
						_, _ = fmt.Fprintf(conn, "* CAPABILITY IMAP4rev1 UIDPLUS\r\n%s OK CAPABILITY\r\n", tag)
					case strings.HasPrefix(upper, "LOGIN "):
						_, _ = fmt.Fprintf(conn, "%s OK LOGIN\r\n", tag)
					case strings.HasPrefix(upper, "SELECT "):
						_, _ = fmt.Fprintf(conn, "* 10789 EXISTS\r\n* OK [UIDVALIDITY 200] UIDs valid\r\n%s OK SELECT\r\n", tag)
					case strings.HasPrefix(upper, "UID SEARCH BEFORE "):
						if seenSearchCmd == "" {
							seenSearchCmd = cmd
						}
						_, _ = fmt.Fprintf(conn, "* SEARCH 100 200 300 400\r\n%s OK SEARCH\r\n", tag)
					case strings.HasPrefix(upper, "UID FETCH ") && strings.Contains(upper, "(UID INTERNALDATE)"):
						_, _ = fmt.Fprintf(conn, "* 1 FETCH (UID 100 INTERNALDATE \"06-Nov-2026 10:11:56 +0000\")\r\n")
						_, _ = fmt.Fprintf(conn, "* 2 FETCH (UID 200 INTERNALDATE \"05-Nov-2026 09:00:00 +0000\")\r\n")
						_, _ = fmt.Fprintf(conn, "* 3 FETCH (UID 300 INTERNALDATE \"04-Nov-2026 08:00:00 +0000\")\r\n")
						_, _ = fmt.Fprintf(conn, "* 4 FETCH (UID 400 INTERNALDATE \"01-Nov-2026 07:00:00 +0000\")\r\n")
						_, _ = fmt.Fprintf(conn, "%s OK FETCH\r\n", tag)
					case strings.HasPrefix(upper, "UID FETCH 100,200 "):
						for i, item := range []struct {
							uid  int
							date string
						}{{100, "06-Nov-2026 10:11:56 +0000"}, {200, "05-Nov-2026 09:00:00 +0000"}} {
							hdr := fmt.Sprintf("Subject: Message %d\r\n\r\n", item.uid)
							_, _ = fmt.Fprintf(conn, "* %d FETCH (UID %d FLAGS () INTERNALDATE %q RFC822.SIZE %d BODY[HEADER] {%d}\r\n%s)\r\n", i+1, item.uid, item.date, len(hdr), len(hdr), hdr)
						}
						_, _ = fmt.Fprintf(conn, "%s OK FETCH\r\n", tag)
					case strings.HasPrefix(upper, "UID FETCH 200,300 "):
						for i, item := range []struct {
							uid int
							dt  string
						}{
							{300, "04-Nov-2026 08:00:00 +0000"},
							{200, "05-Nov-2026 09:00:00 +0000"},
						} {
							hdr := fmt.Sprintf("Subject: Older %d\r\nFrom: s@example.com\r\n\r\n", item.uid)
							_, _ = fmt.Fprintf(conn, "* %d FETCH (UID %d FLAGS () INTERNALDATE %q RFC822.SIZE %d BODY[HEADER] {%d}\r\n%s)\r\n", i+1, item.uid, item.dt, len(hdr), len(hdr), hdr)
						}
						_, _ = fmt.Fprintf(conn, "%s OK FETCH\r\n", tag)
					case upper == "LOGOUT":
						_, _ = fmt.Fprintf(conn, "* BYE\r\n%s OK LOGOUT\r\n", tag)
						return
					default:
						_, _ = fmt.Fprintf(conn, "%s OK\r\n", tag)
					}
				}
			}(s)
			return c, nil
		},
	}

	cutoff := time.Date(2026, 11, 6, 10, 11, 56, 0, time.UTC).Unix()
	raw, _ := json.Marshal(plugingo.IMAPOpRequest{
		Host:       "imap.example.com",
		Port:       143,
		TLSMode:    "plain",
		Username:   "alice@example.com",
		Password:   "pw",
		Op:         "fetch_headers",
		Folder:     "INBOX",
		BeforeUnix: cutoff,
		Limit:      2,
	})
	resp := env.handleMailIMAPOp(ctx, raw)
	if !resp.OK {
		t.Fatalf("fetch_headers before_unix failed: %+v", resp)
	}
	if !strings.HasPrefix(strings.ToUpper(seenSearchCmd), "UID SEARCH BEFORE ") {
		t.Fatalf("expected UID SEARCH BEFORE, got %q", seenSearchCmd)
	}
	if len(resp.Messages) != 2 || resp.Messages[0].UID != 200 || resp.Messages[1].UID != 300 {
		t.Fatalf("expected strictly older messages [200, 300] sorted desc, got %+v", resp.Messages)
	}
	if resp.Total != 10789 {
		t.Fatalf("expected Total=10789, got %d", resp.Total)
	}
	var afterSameSecond plugingo.IMAPOpRequest
	if err := json.Unmarshal(raw, &afterSameSecond); err != nil {
		t.Fatal(err)
	}
	afterSameSecond.BeforeUID = 101
	raw, _ = json.Marshal(afterSameSecond)
	tie := env.handleMailIMAPOp(ctx, raw)
	if !tie.OK || len(tie.Messages) != 2 || tie.Messages[0].UID != 100 || tie.Messages[1].UID != 200 {
		t.Fatalf("expected same-second UID 100 before older UID 200: %+v", tie)
	}

	afterSameSecond.UIDValidity = 201
	raw, _ = json.Marshal(afterSameSecond)
	if stale := env.handleMailIMAPOp(ctx, raw); stale.OK || stale.Error != "IMAP UIDVALIDITY changed" {
		t.Fatalf("stale mailbox generation: %+v", stale)
	}

}

func TestQuoteHostIMAPStringRejectsControlChars(t *testing.T) {
	q, err := quoteHostIMAPString(`INBOX\"test`)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if q != `"INBOX\\\"test"` {
		t.Fatalf("unexpected quoted output: %s", q)
	}

	for _, bad := range []string{"foo\rbar", "foo\nbar", "foo\x00bar", "INBOX\r\nLOGOUT"} {
		if _, err := quoteHostIMAPString(bad); err == nil {
			t.Fatalf("expected error for control char in %q", bad)
		}
	}
}

func TestIMAPLiteralAndResponseSizeCaps(t *testing.T) {
	// Case 1: literal larger than maxIMAPLiteralBytes must be rejected before allocating.
	c1, s1 := net.Pipe()
	go func() {
		defer func() { _ = s1.Close() }()
		r := bufio.NewReader(s1)
		_, _ = r.ReadString('\n')
		_, _ = fmt.Fprintf(s1, "* 1 FETCH (BODY[] {%d}\r\n", maxIMAPLiteralBytes+1)
	}()
	ic1 := newHostIMAPConn(c1, 2*time.Second)
	_, err := ic1.cmd("UID FETCH 1 BODY.PEEK[]")
	_ = ic1.Close()
	if err == nil || !strings.Contains(err.Error(), "literal too large") {
		t.Fatalf("expected literal too large error, got: %v", err)
	}

	// Case 2: cumulative response bytes larger than maxIMAPResponseBytes must be rejected.
	c2, s2 := net.Pipe()
	go func() {
		defer func() { _ = s2.Close() }()
		r := bufio.NewReader(s2)
		_, _ = r.ReadString('\n')
		// Two 16 MiB literals + line overhead exceeds 32 MiB maxIMAPResponseBytes.
		chunk := strings.Repeat("A", 16<<20)
		_, _ = fmt.Fprintf(s2, "* 1 FETCH (BODY[1] {%d}\r\n%s\r\n", len(chunk), chunk)
		_, _ = fmt.Fprintf(s2, "* 2 FETCH (BODY[2] {%d}\r\n", len(chunk))
	}()
	ic2 := newHostIMAPConn(c2, 5*time.Second)
	_, err = ic2.cmd("UID FETCH 1,2 BODY.PEEK[]")
	_ = ic2.Close()
	if err == nil || !strings.Contains(err.Error(), "exceeded limit") {
		t.Fatalf("expected response exceeded limit error, got: %v", err)
	}
}

func TestSTARTTLSFailClosedAndXOAuth2RequiresTLS(t *testing.T) {
	ctx := context.Background()

	// 1. hostSMTPXOAuth2Auth.Start must reject non-TLS connections.
	auth := &hostSMTPXOAuth2Auth{user: "alice@example.com", token: "tok"}
	if _, _, err := auth.Start(nil); err == nil {
		t.Fatal("expected error when ServerInfo is nil")
	}
	if _, _, err := auth.Start(&smtp.ServerInfo{TLS: false}); err == nil {
		t.Fatal("expected error when ServerInfo.TLS is false")
	}
	if mech, ir, err := auth.Start(&smtp.ServerInfo{TLS: true}); err != nil || mech != "XOAUTH2" || len(ir) == 0 {
		t.Fatalf("expected XOAUTH2 success with TLS=true, got mech=%q len=%d err=%v", mech, len(ir), err)
	}

	// 2. SMTP starttls must fail closed when server does not advertise STARTTLS.
	smtpEnv := &HostEnv{
		ApprovedHosts:            []string{"smtp.example.com"},
		ApprovedHostCapabilities: []string{"net:imap_smtp@1"},
		SSRFGuard: &ssrf.Guard{
			LookupIP: func(_ context.Context, _, _ string) ([]net.IP, error) {
				return []net.IP{net.ParseIP("93.184.216.34")}, nil
			},
		},
		MailDialContext: func(_ context.Context, _, _ string) (net.Conn, error) {
			c, s := net.Pipe()
			go func(conn net.Conn) {
				defer func() { _ = conn.Close() }()
				r := bufio.NewReader(conn)
				_, _ = fmt.Fprintf(conn, "220 smtp.example.com ESMTP\r\n")
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					upper := strings.ToUpper(strings.TrimSpace(line))
					switch {
					case strings.HasPrefix(upper, "EHLO "):
						_, _ = fmt.Fprintf(conn, "250-smtp.example.com\r\n250 AUTH PLAIN\r\n")
					case strings.HasPrefix(upper, "QUIT"):
						_, _ = fmt.Fprintf(conn, "221 Bye\r\n")
						return
					default:
						_, _ = fmt.Fprintf(conn, "500 unexpected\r\n")
					}
				}
			}(s)
			return c, nil
		},
	}
	smtpRaw, _ := json.Marshal(plugingo.SMTPSendRequest{
		Host:          "smtp.example.com",
		Port:          587,
		TLSMode:       "starttls",
		Username:      "alice@example.com",
		Password:      "pw",
		From:          "alice@example.com",
		To:            []string{"bob@example.com"},
		RawMessageB64: base64.StdEncoding.EncodeToString([]byte("Subject: hi\r\n\r\nhello")),
	})
	smtpResp := smtpEnv.handleMailSMTPSend(ctx, smtpRaw)
	if smtpResp.OK || !strings.Contains(smtpResp.Error, "does not advertise STARTTLS") {
		t.Fatalf("expected SMTP STARTTLS fail-closed error, got %+v", smtpResp)
	}

	// 3. IMAP starttls must fail closed when server does not advertise STARTTLS.
	imapEnv := &HostEnv{
		ApprovedHosts:            []string{"imap.example.com"},
		ApprovedHostCapabilities: []string{"net:imap_smtp@1"},
		SSRFGuard: &ssrf.Guard{
			LookupIP: func(_ context.Context, _, _ string) ([]net.IP, error) {
				return []net.IP{net.ParseIP("93.184.216.34")}, nil
			},
		},
		MailDialContext: func(_ context.Context, _, _ string) (net.Conn, error) {
			c, s := net.Pipe()
			go func(conn net.Conn) {
				defer func() { _ = conn.Close() }()
				r := bufio.NewReader(conn)
				_, _ = fmt.Fprintf(conn, "* OK Mock IMAP Ready\r\n")
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					parts := strings.SplitN(strings.TrimRight(line, "\r\n"), " ", 2)
					if len(parts) < 2 {
						continue
					}
					tag, cmd := parts[0], strings.ToUpper(parts[1])
					if cmd == "CAPABILITY" {
						_, _ = fmt.Fprintf(conn, "* CAPABILITY IMAP4rev1 AUTH=PLAIN\r\n%s OK CAPABILITY\r\n", tag)
					} else {
						_, _ = fmt.Fprintf(conn, "%s OK\r\n", tag)
					}
				}
			}(s)
			return c, nil
		},
	}
	imapRaw, _ := json.Marshal(plugingo.IMAPOpRequest{
		Host:     "imap.example.com",
		Port:     143,
		TLSMode:  "starttls",
		Username: "alice@example.com",
		Password: "pw",
		Op:       "list_folders",
	})
	imapResp := imapEnv.handleMailIMAPOp(ctx, imapRaw)
	if imapResp.OK || !strings.Contains(imapResp.Error, "does not advertise STARTTLS") {
		t.Fatalf("expected IMAP STARTTLS fail-closed error, got %+v", imapResp)
	}
}

func TestMailTLSModeWhitelist(t *testing.T) {
	ctx := context.Background()
	dialed := false
	env := &HostEnv{
		ApprovedHosts:            []string{"imap.example.com"},
		ApprovedHostCapabilities: []string{"net:imap_smtp@1"},
		SSRFGuard: &ssrf.Guard{
			LookupIP: func(_ context.Context, _, _ string) ([]net.IP, error) {
				return []net.IP{net.ParseIP("93.184.216.34")}, nil
			},
		},
		MailDialContext: func(_ context.Context, _, _ string) (net.Conn, error) {
			dialed = true
			return nil, fmt.Errorf("must not dial")
		},
	}
	for _, mode := range []string{"plain", "none", "off", "PLAINTEXT", "ssl", "tls1"} {
		imapRaw, _ := json.Marshal(plugingo.IMAPOpRequest{
			Host: "imap.example.com", Port: 143, TLSMode: mode,
			Username: "alice@example.com", Password: "pw", Op: "ping",
		})
		if resp := env.handleMailIMAPOp(ctx, imapRaw); resp.OK || !strings.Contains(resp.Error, "unsupported tls_mode") {
			t.Fatalf("IMAP tls_mode %q must be rejected, got %+v", mode, resp)
		}
		smtpRaw, _ := json.Marshal(plugingo.SMTPSendRequest{
			Host: "imap.example.com", Port: 587, TLSMode: mode,
			Username: "alice@example.com", Password: "pw", From: "alice@example.com",
			To:            []string{"bob@example.com"},
			RawMessageB64: base64.StdEncoding.EncodeToString([]byte("Subject: hi\r\n\r\nhello")),
		})
		if resp := env.handleMailSMTPSend(ctx, smtpRaw); resp.OK || !strings.Contains(resp.Error, "unsupported tls_mode") {
			t.Fatalf("SMTP tls_mode %q must be rejected, got %+v", mode, resp)
		}
	}
	if dialed {
		t.Fatal("an invalid tls_mode must be rejected before any connection is made")
	}

	// "plain" is not honored without the in-package test hook either.
	if _, err := (&HostEnv{MailDialContext: env.MailDialContext}).resolveMailTLSMode("plain", 143, 993); err == nil {
		t.Fatal("plain must be rejected without the test-only hook")
	}

	for _, tc := range []struct{ input, want string }{
		{"", "starttls"}, {"TLS", "tls"}, {" starttls ", "starttls"},
	} {
		got, err := env.resolveMailTLSMode(tc.input, 143, 993)
		if err != nil || got != tc.want {
			t.Fatalf("resolveMailTLSMode(%q) = %q, %v; want %q", tc.input, got, err, tc.want)
		}
	}
	if got, _ := env.resolveMailTLSMode("", 993, 993); got != "tls" {
		t.Fatalf("default mode on the implicit-TLS port = %q, want tls", got)
	}
}

func TestIMAPReadLineBoundedAndResponseFloodsRejected(t *testing.T) {
	// A server streaming an endless line is cut off at maxIMAPLineBytes.
	c1, s1 := net.Pipe()
	go func() {
		defer func() { _ = s1.Close() }()
		chunk := []byte(strings.Repeat("A", 8<<10))
		for i := 0; i < (maxIMAPLineBytes/len(chunk))+4; i++ {
			if _, err := s1.Write(chunk); err != nil {
				return
			}
		}
	}()
	ic1 := newHostIMAPConn(c1, 5*time.Second)
	_, err := ic1.readLine()
	_ = c1.Close()
	if err == nil || !strings.Contains(err.Error(), "exceeds limit") {
		t.Fatalf("expected line limit error, got %v", err)
	}

	// A line just under the limit is still accepted.
	c2, s2 := net.Pipe()
	go func() {
		defer func() { _ = s2.Close() }()
		_, _ = s2.Write([]byte(strings.Repeat("B", maxIMAPLineBytes-2) + "\r\n"))
	}()
	ic2 := newHostIMAPConn(c2, 5*time.Second)
	line, err := ic2.readLine()
	_ = c2.Close()
	if err != nil || len(line) != maxIMAPLineBytes-2 {
		t.Fatalf("near-limit line rejected: len=%d err=%v", len(line), err)
	}

	// Blank-line floods are bounded by the line-count cap, not just bytes.
	c3, s3 := net.Pipe()
	go func() {
		defer func() { _ = s3.Close() }()
		r := bufio.NewReader(s3)
		_, _ = r.ReadString('\n')
		w := bufio.NewWriter(s3)
		for i := 0; i < maxIMAPResponseLines+10; i++ {
			if _, err := w.WriteString("\r\n"); err != nil {
				return
			}
		}
		_ = w.Flush()
	}()
	ic3 := newHostIMAPConn(c3, 10*time.Second)
	_, err = ic3.cmd("NOOP")
	_ = c3.Close()
	if err == nil || !strings.Contains(err.Error(), "exceeded limit") {
		t.Fatalf("expected line-count limit error, got %v", err)
	}
}

func TestExplicitMailTargetRequiresExactHostPort(t *testing.T) {
	allowed := []string{"imap://10.0.0.50:993", "smtps://MAIL.internal.test:465", "10.0.0.60", "[fd00::1]:993"}
	cases := []struct {
		host string
		port int
		want bool
	}{
		{"10.0.0.50", 993, true},
		{"10.0.0.50", 143, false}, // same host, other port
		{"mail.internal.test", 465, true},
		{"mail.internal.test", 587, false},
		{"10.0.0.60", 993, false}, // bare host entries no longer open every port
		{"fd00::1", 993, true},
		{"10.0.0.51", 993, false},
	}
	for _, tc := range cases {
		if got := isExplicitMailTarget(tc.host, tc.port, allowed); got != tc.want {
			t.Errorf("isExplicitMailTarget(%s:%d) = %v, want %v", tc.host, tc.port, got, tc.want)
		}
	}
}

func TestHardDeniedComposeServicesAndPorts(t *testing.T) {
	denied := []struct{ host, port string }{
		{"pg", "5432"}, {"pg", "1"}, {"PG.", "443"}, {"urmaild", "443"}, {"urmail-plugin-host", "443"},
		{"urmail-signer", "443"}, {"urmail-milter-inbound", "443"}, {"prometheus", "9090"},
		{"alertmanager", "443"}, {"grafana", "443"}, {"pushgateway", "443"}, {"w3-readproxy", "443"},
		{"node-exporter", "443"}, {"caddy", "443"}, {"urmaild.urmail_default", "443"},
		{"host.docker.internal", "443"},
		{"127.0.0.1", "3000"}, {"10.1.2.3", "9090"}, {"10.1.2.3", "9093"}, {"172.18.0.4", "12303"},
		{"grafana-internal", "3000"}, // single-label name on a monitoring port
		{"example.com", "8080"}, {"example.com", "18082"}, {"example.com", "18150"},
	}
	for _, tc := range denied {
		if !isHardDeniedHostOrPort(tc.host, tc.port) {
			t.Errorf("%s:%s must be hard denied", tc.host, tc.port)
		}
	}
	allowed := []struct{ host, port string }{
		{"api.example.com", "443"}, {"api.example.com", "3000"}, {"api.example.com", "9090"},
		{"93.184.216.34", "3000"}, {"10.1.2.3", "11434"}, {"127.0.0.1", "11434"},
	}
	for _, tc := range allowed {
		if isHardDeniedHostOrPort(tc.host, tc.port) {
			t.Errorf("%s:%s must not be hard denied", tc.host, tc.port)
		}
	}
	// Explicit mail targets keep standard mail ports but never platform ports.
	if isHardDeniedNonMailPort("10.0.0.50", 993) || isHardDeniedNonMailPort("10.0.0.50", 587) {
		t.Error("standard mail ports must stay usable for explicit targets")
	}
	for _, port := range []int{5432, 8080, 3000, 9090, 18082, 12303} {
		if !isHardDeniedNonMailPort("10.0.0.50", port) {
			t.Errorf("explicit mail target on port %d must be denied", port)
		}
	}
}
