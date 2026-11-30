package composev2

// Probe tests over LOCAL synthetic responders on 127.0.0.1 (offline
// fixtures; zero external network). SMTP: greeting/EHLO/MAIL/RCPT-refuse/
// QUIT with positive and refusal-failure paths. IMAP: greeting/LOGIN/
// SELECT/STATUS/LOGOUT. Healthz: 2xx/5xx.

import (
	"bufio"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func localListener(t *testing.T) (net.Listener, string) {
	t.Helper()
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { l.Close() })
	return l, l.Addr().String()
}

// smtpFixture is a scripted SMTP responder.
type smtpFixture struct {
	greeting string
	rcptCode string // reply to RCPT TO
	seen     []string
}

func (f *smtpFixture) serve(t *testing.T) string {
	l, addr := localListener(t)
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		br := bufio.NewReader(conn)
		reply := func(s string) { conn.Write([]byte(s + "\r\n")) }
		reply(f.greeting)
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimRight(line, "\r\n")
			f.seen = append(f.seen, line)
			switch {
			case strings.HasPrefix(line, "EHLO"):
				reply("250-urmail-probe")
				reply("250 8BITMIME")
			case strings.HasPrefix(line, "MAIL FROM"):
				reply("250 ok")
			case strings.HasPrefix(line, "RCPT TO"):
				reply(f.rcptCode)
			case strings.HasPrefix(line, "QUIT"):
				reply("221 bye")
				return
			default:
				reply("500 unrecognized")
			}
		}
	}()
	return addr
}

func TestSMTPProbePositiveRefusal(t *testing.T) {
	f := &smtpFixture{greeting: "220 smtp-probe ESMTP", rcptCode: "553 refuse-probe-address"}
	addr := f.serve(t)
	tr, err := NewSMTPProbe(SMTPProbeTarget{Addr: addr, MailFrom: "probe@x.invalid", RefuseRcpt: "refuse@x.invalid", DialTimeout: time.Second, OverallTime: 3 * time.Second})()
	if err != nil {
		t.Fatalf("smtp probe: %v (transcript=%s)", err, tr)
	}
	joined := strings.Join(f.seen, "\n")
	for _, want := range []string{"EHLO", "MAIL FROM:<probe@x.invalid>", "RCPT TO:<refuse@x.invalid>", "QUIT"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("smtp fixture did not see %q; saw: %s", want, joined)
		}
	}
	if !strings.Contains(tr, "553") {
		t.Fatalf("transcript missing refusal code: %s", tr)
	}
}

func TestSMTPProbeFailsWhenRefuseAddressAccepts(t *testing.T) {
	f := &smtpFixture{greeting: "220 smtp-probe ESMTP", rcptCode: "250 accepted"}
	addr := f.serve(t)
	_, err := NewSMTPProbe(SMTPProbeTarget{Addr: addr, DialTimeout: time.Second, OverallTime: 3 * time.Second})()
	if err == nil || !strings.Contains(err.Error(), "5xx refusal") {
		t.Fatalf("accepted refuse-address err=%v want 5xx refusal failure", err)
	}
}

func TestSMTPProbeFailsOnBadGreeting(t *testing.T) {
	f := &smtpFixture{greeting: "554 not ready", rcptCode: "550"}
	addr := f.serve(t)
	_, err := NewSMTPProbe(SMTPProbeTarget{Addr: addr, DialTimeout: time.Second, OverallTime: 3 * time.Second})()
	if err == nil || !strings.Contains(err.Error(), "greeting") {
		t.Fatalf("bad greeting err=%v want greeting failure", err)
	}
}

func TestSMTPProbeFailsOnDeadAddress(t *testing.T) {
	l, addr := localListener(t)
	l.Close() // nothing listens
	_, err := NewSMTPProbe(SMTPProbeTarget{Addr: addr, DialTimeout: 300 * time.Millisecond, OverallTime: time.Second})()
	if err == nil {
		t.Fatal("dead address must fail the probe")
	}
}

// imapFixture is a scripted IMAP responder.
type imapFixture struct {
	greeting string
	selectOK bool
	seen     []string
}

func (f *imapFixture) serve(t *testing.T) string {
	l, addr := localListener(t)
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		br := bufio.NewReader(conn)
		reply := func(s string) { conn.Write([]byte(s + "\r\n")) }
		reply(f.greeting)
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimRight(line, "\r\n")
			f.seen = append(f.seen, line)
			switch {
			case strings.HasPrefix(line, "a1 "):
				reply("a1 OK LOGIN done")
			case strings.HasPrefix(line, "a2 "):
				reply("* 3 EXISTS")
				if f.selectOK {
					reply("a2 OK SELECT done")
				} else {
					reply("a2 NO mailbox unavailable")
				}
			case strings.HasPrefix(line, "a3 "):
				reply("* STATUS INBOX (MESSAGES 3)")
				reply("a3 OK STATUS done")
			case strings.HasPrefix(line, "a4 "):
				reply("* BYE")
				reply("a4 OK LOGOUT done")
				return
			default:
				reply("* BAD unrecognized")
			}
		}
	}()
	return addr
}

func TestIMAPProbePositiveSequence(t *testing.T) {
	f := &imapFixture{greeting: "* OK IMAP4rev1 ready", selectOK: true}
	addr := f.serve(t)
	tr, err := NewIMAPProbe(IMAPProbeTarget{Addr: addr, Username: "probe-once", Password: "one-shot-secret", DialTimeout: time.Second, OverallTime: 3 * time.Second})()
	if err != nil {
		t.Fatalf("imap probe: %v (transcript=%s)", err, tr)
	}
	joined := strings.Join(f.seen, "\n")
	for _, want := range []string{"a1 LOGIN", "a2 SELECT INBOX", "a3 STATUS INBOX", "a4 LOGOUT"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("imap fixture did not see %q; saw: %s", want, joined)
		}
	}
	if !strings.Contains(tr, "a3 OK") {
		t.Fatalf("transcript missing STATUS OK: %s", tr)
	}
}

func TestIMAPProbeFailsOnSelectNO(t *testing.T) {
	f := &imapFixture{greeting: "* OK ready", selectOK: false}
	addr := f.serve(t)
	_, err := NewIMAPProbe(IMAPProbeTarget{Addr: addr, Username: "p", Password: "s", DialTimeout: time.Second, OverallTime: 3 * time.Second})()
	if err == nil || !strings.Contains(err.Error(), "a2") {
		t.Fatalf("SELECT NO err=%v want a2 failure", err)
	}
}

func TestIMAPProbeFailsOnBadGreeting(t *testing.T) {
	f := &imapFixture{greeting: "* NO goaway", selectOK: true}
	addr := f.serve(t)
	_, err := NewIMAPProbe(IMAPProbeTarget{Addr: addr, Username: "p", Password: "s", DialTimeout: time.Second, OverallTime: 3 * time.Second})()
	if err == nil || !strings.Contains(err.Error(), "greeting") {
		t.Fatalf("bad greeting err=%v want greeting failure", err)
	}
}

func TestIMAPProbeEmptyPasswordFailsClosed(t *testing.T) {
	f := &imapFixture{greeting: "* OK ready", selectOK: true}
	addr := f.serve(t)
	_, err := NewIMAPProbe(IMAPProbeTarget{Addr: addr, Username: "p", DialTimeout: time.Second, OverallTime: 3 * time.Second})()
	if err == nil || !errors.Is(err, err) || !strings.Contains(err.Error(), "one-shot password") {
		t.Fatalf("empty password err=%v want fail-closed password error", err)
	}
}

func TestHealthzProbe(t *testing.T) {
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("alive"))
	}))
	defer ok.Close()
	out, err := NewHealthzProbe(ok.URL, nil)()
	if err != nil || !strings.Contains(out, "alive") {
		t.Fatalf("healthz ok err=%v out=%q", err, out)
	}
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer bad.Close()
	if _, err := NewHealthzProbe(bad.URL, nil)(); err == nil || !strings.Contains(err.Error(), "503") {
		t.Fatalf("healthz 503 err=%v want status failure", err)
	}
}
