package composev2

// SMTP/IMAP/healthz readiness probes (wiring item 6, gap §1 line 5): real
// protocol probes filling the ReleaseStateMachine probe seams. Contract r3
// R2: SMTP = EHLO / MAIL FROM probe identity / RCPT TO the REFUSE probe
// address (a 5xx refusal is the PASS condition — nothing is delivered) →
// QUIT; IMAP = LOGIN / SELECT INBOX / STATUS → LOGOUT. Probe credentials are
// one-shot synthetic identities supplied by the caller and never persisted;
// transcripts are returned as text (the state machine digests them).
//
// The address is the injection point: tests bind 127.0.0.1 synthetic
// responders (offline fixtures); the authorized window binds the isolated
// project's mapped ports. TLS support is minimal (r3 §6 keeps real TLS
// provisioning an [L] item).

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// SMTPProbeTarget is the one-shot SMTP probe configuration.
type SMTPProbeTarget struct {
	Addr        string        // host:port of the isolated project's SMTP listener
	HeloDomain  string        // EHLO argument
	MailFrom    string        // probe envelope sender (synthetic one-shot identity)
	RefuseRcpt  string        // RCPT address that MUST be refused (5xx = PASS)
	UseTLS      bool          // STARTTLS attempt after EHLO (optional)
	TLSConfig   *tls.Config   // used only when UseTLS
	DialTimeout time.Duration // default 5s
	OverallTime time.Duration // default 15s
}

// NewSMTPProbe fills the SMTPProbeFunc seam with a real protocol probe.
func NewSMTPProbe(t SMTPProbeTarget) SMTPProbeFunc {
	return func() (string, error) {
		var tr strings.Builder
		timeout := orDefault(t.OverallTime, 15*time.Second)
		dialTimeout := orDefault(t.DialTimeout, 5*time.Second)
		deadline := time.Now().Add(timeout)
		dialer := &net.Dialer{Timeout: dialTimeout}
		conn, err := dialer.DialContext(context.Background(), "tcp", t.Addr)
		if err != nil {
			return tr.String(), fmt.Errorf("smtp dial %s: %w", t.Addr, err)
		}
		defer func() { _ = conn.Close() }()
		_ = conn.SetDeadline(deadline)
		br := bufio.NewReader(conn)

		// 1) greeting 220
		code, _, err := readSMTPReply(br, &tr)
		if err != nil {
			return tr.String(), fmt.Errorf("smtp greeting: %w", err)
		}
		if code != 220 {
			return tr.String(), fmt.Errorf("smtp greeting code=%d want 220", code)
		}
		// 2) EHLO 250
		helo := orDefaultStr(t.HeloDomain, "urmail-probe.invalid")
		code, _, err = smtpCmd(conn, br, &tr, "EHLO %s", helo)
		if err != nil {
			return tr.String(), fmt.Errorf("smtp ehlo: %w", err)
		}
		if code != 250 {
			return tr.String(), fmt.Errorf("smtp ehlo code=%d want 250", code)
		}
		// 2b) optional STARTTLS
		if t.UseTLS && t.TLSConfig != nil {
			code, _, err = smtpCmd(conn, br, &tr, "STARTTLS")
			if err != nil {
				return tr.String(), fmt.Errorf("smtp starttls: %w", err)
			}
			if code != 220 {
				return tr.String(), fmt.Errorf("smtp starttls code=%d want 220", code)
			}
			tlsConn := tls.Client(conn, t.TLSConfig)
			if err := tlsConn.HandshakeContext(context.Background()); err != nil {
				return tr.String(), fmt.Errorf("smtp tls handshake: %w", err)
			}
			br.Reset(tlsConn)
			conn = tlsConn
		}
		// 3) MAIL FROM (probe identity)
		mailFrom := orDefaultStr(t.MailFrom, "probe@urmail-probe.invalid")
		code, _, err = smtpCmd(conn, br, &tr, "MAIL FROM:<%s>", mailFrom)
		if err != nil {
			return tr.String(), fmt.Errorf("smtp mail-from: %w", err)
		}
		if code != 250 {
			return tr.String(), fmt.Errorf("smtp mail-from code=%d want 250", code)
		}
		// 4) RCPT TO the REFUSE address: a 5xx refusal is the PASS condition.
		rcpt := orDefaultStr(t.RefuseRcpt, "refuse@urmail-probe.invalid")
		code, _, err = smtpCmd(conn, br, &tr, "RCPT TO:<%s>", rcpt)
		if err != nil {
			return tr.String(), fmt.Errorf("smtp rcpt: %w", err)
		}
		if code < 500 || code > 599 {
			return tr.String(), fmt.Errorf("smtp rcpt to refuse-address code=%d want 5xx refusal (probe address must never accept mail)", code)
		}
		// 5) QUIT (best effort)
		_, _, _ = smtpCmd(conn, br, &tr, "QUIT")
		return tr.String(), nil
	}
}

func readSMTPReply(br *bufio.Reader, tr *strings.Builder) (int, []string, error) {
	var lines []string
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			if errors.Is(err, io.EOF) && len(lines) > 0 {
				break
			}
			return 0, lines, err
		}
		line = strings.TrimRight(line, "\r\n")
		tr.WriteString(line + "\n")
		if len(line) < 3 {
			return 0, lines, fmt.Errorf("malformed reply %q", line)
		}
		code, cerr := strconv.Atoi(line[:3])
		if cerr != nil {
			return 0, lines, fmt.Errorf("malformed reply code %q", line)
		}
		lines = append(lines, line)
		if len(line) == 3 || line[3] != '-' {
			return code, lines, nil // final line of the reply
		}
	}
	return 0, lines, errors.New("truncated reply")
}

func smtpCmd(conn net.Conn, br *bufio.Reader, tr *strings.Builder, format string, args ...any) (int, []string, error) {
	_, _ = fmt.Fprintf(conn, format+"\r\n", args...)
	tr.WriteString("> " + fmt.Sprintf(format, args...) + "\n")
	return readSMTPReply(br, tr)
}

// IMAPProbeTarget is the one-shot IMAP probe configuration.
type IMAPProbeTarget struct {
	Addr        string        // host:port of the isolated project's IMAP listener
	Username    string        // one-shot synthetic probe identity
	Password    string        // one-shot; never persisted
	UseTLS      bool          // implicit TLS
	TLSConfig   *tls.Config   // used only when UseTLS
	DialTimeout time.Duration // default 5s
	OverallTime time.Duration // default 15s
}

// NewIMAPProbe fills the IMAPProbeFunc seam: greeting * OK → LOGIN →
// SELECT INBOX → STATUS INBOX (MESSAGES) → LOGOUT, each tagged OK.
func NewIMAPProbe(t IMAPProbeTarget) IMAPProbeFunc {
	return func() (string, error) {
		var tr strings.Builder
		timeout := orDefault(t.OverallTime, 15*time.Second)
		dialTimeout := orDefault(t.DialTimeout, 5*time.Second)
		var conn net.Conn
		var err error
		if t.UseTLS {
			d := &net.Dialer{Timeout: dialTimeout}
			cfg := t.TLSConfig
			if cfg == nil {
				cfg = &tls.Config{InsecureSkipVerify: true} // #nosec G402 -- mapped-port probe face; real TLS provisioning is [L]
			}
			tlsDialer := &tls.Dialer{NetDialer: d, Config: cfg}
			conn, err = tlsDialer.DialContext(context.Background(), "tcp", t.Addr)
		} else {
			dialer := &net.Dialer{Timeout: dialTimeout}
			conn, err = dialer.DialContext(context.Background(), "tcp", t.Addr)
		}
		if err != nil {
			return tr.String(), fmt.Errorf("imap dial %s: %w", t.Addr, err)
		}
		defer func() { _ = conn.Close() }()
		_ = conn.SetDeadline(time.Now().Add(timeout))
		br := bufio.NewReader(conn)

		// greeting: "* OK ..."
		greet, err := br.ReadString('\n')
		if err != nil {
			return tr.String(), fmt.Errorf("imap greeting: %w", err)
		}
		greet = strings.TrimRight(greet, "\r\n")
		tr.WriteString(greet + "\n")
		if !strings.HasPrefix(greet, "* OK") {
			return tr.String(), fmt.Errorf("imap greeting %q want \"* OK\"", greet)
		}

		user := orDefaultStr(t.Username, "probe")
		pass := t.Password
		if pass == "" {
			return tr.String(), errors.New("imap probe: empty one-shot password (fail-closed)")
		}
		if err := imapCmd(conn, br, &tr, "a1", "LOGIN \"%s\" \"%s\"", user, pass); err != nil {
			return tr.String(), err
		}
		if err := imapCmd(conn, br, &tr, "a2", "SELECT INBOX"); err != nil {
			return tr.String(), err
		}
		if err := imapCmd(conn, br, &tr, "a3", "STATUS INBOX (MESSAGES)"); err != nil {
			return tr.String(), err
		}
		if err := imapCmd(conn, br, &tr, "a4", "LOGOUT"); err != nil {
			return tr.String(), err
		}
		return tr.String(), nil
	}
}

func imapCmd(conn net.Conn, br *bufio.Reader, tr *strings.Builder, tag, format string, args ...any) error {
	_, _ = fmt.Fprintf(conn, "%s %s\r\n", tag, fmt.Sprintf(format, args...))
	tr.WriteString("> " + tag + " " + fmt.Sprintf(format, args...) + "\n")
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return fmt.Errorf("imap %s: %w", tag, err)
		}
		line = strings.TrimRight(line, "\r\n")
		tr.WriteString(line + "\n")
		if strings.HasPrefix(line, tag+" ") {
			if !strings.HasPrefix(line, tag+" OK") {
				return fmt.Errorf("imap %s not OK: %q", tag, line)
			}
			return nil
		}
	}
}

// NewHealthzProbe fills the HealthzProbeFunc seam: HTTP GET, any 2xx = alive.
func NewHealthzProbe(url string, client *http.Client) HealthzProbeFunc {
	return func() (string, error) {
		if client == nil {
			client = &http.Client{Timeout: 5 * time.Second}
		}
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, url, nil)
		if err != nil {
			return "", fmt.Errorf("healthz request: %w", err)
		}
		resp, err := client.Do(req)
		if err != nil {
			return "", fmt.Errorf("healthz get: %w", err)
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if resp.StatusCode < 200 || resp.StatusCode > 299 {
			return string(body), fmt.Errorf("healthz status=%d want 2xx", resp.StatusCode)
		}
		return string(body), nil
	}
}

func orDefault(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

func orDefaultStr(s, def string) string {
	if strings.TrimSpace(s) != "" {
		return s
	}
	return def
}
