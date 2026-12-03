// Package forwardrelay provides a loopback-only SMTP relay for Dovecot Sieve
// redirects. It preserves SPF alignment via the envelope sender and protects
// forwarded mail from DMARC p=reject/quarantine rejections at external providers
// (such as Gmail or Outlook) by encapsulating From with Reply-To preservation
// and stripping stale DKIM signatures before Postfix re-signing.
package forwardrelay

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"os"
	"strings"
	"sync"
	"time"
)

// Default relay addresses and bounds.
const (
	DefaultListenAddr   = "127.0.0.1:10028"
	DefaultUpstreamAddr = "127.0.0.1:10029"
	maxMessageBytes     = 64 << 20
	ioTimeout           = 30 * time.Second
	dmarcCacheTTL       = 5 * time.Minute
)

// DMARCPolicy represents the parsed p= tag of a domain's DMARC record.
type DMARCPolicy string

// DMARC policy levels.
const (
	PolicyNone       DMARCPolicy = "none"
	PolicyQuarantine DMARCPolicy = "quarantine"
	PolicyReject     DMARCPolicy = "reject"
)

// DMARCLookup resolves the DMARC policy for a sender domain.
type DMARCLookup interface {
	LookupPolicy(ctx context.Context, domain string) DMARCPolicy
}

// Config configures the loopback forward relay server.
type Config struct {
	ListenAddr      string
	UpstreamAddr    string
	Hostname        string
	DMARCLookup     DMARCLookup
	Dial            func(ctx context.Context, network, addr string) (net.Conn, error)
	OnForwardResult func(ctx context.Context, mailboxAddr, targetAddr string, err error)
}

// Server relays Sieve-redirected messages from Dovecot to Postfix.
type Server struct {
	cfg Config
}

// New constructs a Server with defaults applied.
func New(cfg Config) *Server {
	if cfg.ListenAddr == "" {
		cfg.ListenAddr = DefaultListenAddr
	}
	if cfg.UpstreamAddr == "" {
		cfg.UpstreamAddr = DefaultUpstreamAddr
	}
	if cfg.Hostname == "" {
		cfg.Hostname = "localhost"
	}
	if cfg.DMARCLookup == nil {
		cfg.DMARCLookup = NewDNSDMARCLookup()
	}
	return &Server{cfg: cfg}
}

// ListenAndServeFromEnv starts the relay if URMAIL_FORWARD_RELAY_LISTEN is not
// explicitly set to "off".
func ListenAndServeFromEnv(ctx context.Context, hostname string, onResult func(ctx context.Context, mailboxAddr, targetAddr string, err error)) (net.Listener, *Server, error) {
	listenAddr := strings.TrimSpace(os.Getenv("URMAIL_FORWARD_RELAY_LISTEN"))
	if strings.EqualFold(listenAddr, "off") || strings.EqualFold(listenAddr, "disabled") {
		return nil, nil, nil
	}
	if listenAddr == "" {
		listenAddr = DefaultListenAddr
	}
	upstreamAddr := strings.TrimSpace(os.Getenv("URMAIL_FORWARD_RELAY_UPSTREAM"))
	if upstreamAddr == "" {
		upstreamAddr = DefaultUpstreamAddr
	}
	srv := New(Config{
		ListenAddr:      listenAddr,
		UpstreamAddr:    upstreamAddr,
		Hostname:        hostname,
		OnForwardResult: onResult,
	})
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", srv.cfg.ListenAddr)
	if err != nil {
		return nil, nil, err
	}
	return ln, srv, nil
}

// Serve accepts loopback connections until ctx is canceled or listener closes.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		if !isLoopbackPeer(conn.RemoteAddr()) {
			_ = conn.Close()
			continue
		}
		go s.handleConn(ctx, conn)
	}
}

func isLoopbackPeer(addr net.Addr) bool {
	tcpAddr, ok := addr.(*net.TCPAddr)
	if !ok || tcpAddr.IP == nil {
		return false
	}
	return tcpAddr.IP.IsLoopback()
}

func (s *Server) handleConn(ctx context.Context, conn net.Conn) {
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(ioTimeout))

	r := bufio.NewReader(io.LimitReader(conn, maxMessageBytes+65536))
	w := bufio.NewWriter(conn)
	writeLine := func(line string) bool {
		_ = conn.SetWriteDeadline(time.Now().Add(ioTimeout))
		if _, err := w.WriteString(line + "\r\n"); err != nil {
			return false
		}
		return w.Flush() == nil
	}

	if !writeLine(fmt.Sprintf("220 %s ESMTP urmail-forward-relay", s.cfg.Hostname)) {
		return
	}

	var mailFrom string
	var mailReceived bool
	var rcpts []string

	for {
		_ = conn.SetReadDeadline(time.Now().Add(ioTimeout))
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		upper := strings.ToUpper(line)

		switch {
		case strings.HasPrefix(upper, "EHLO"):
			if !writeLine(fmt.Sprintf("250-%s", s.cfg.Hostname)) ||
				!writeLine(fmt.Sprintf("250-SIZE %d", maxMessageBytes)) ||
				!writeLine("250 8BITMIME") {
				return
			}
		case strings.HasPrefix(upper, "HELO"):
			if !writeLine(fmt.Sprintf("250 %s", s.cfg.Hostname)) {
				return
			}
		case strings.HasPrefix(upper, "NOOP"):
			if !writeLine("250 2.0.0 Ok") {
				return
			}
		case strings.HasPrefix(upper, "RSET"):
			mailFrom = ""
			mailReceived = false
			rcpts = nil
			if !writeLine("250 2.0.0 Ok") {
				return
			}
		case strings.HasPrefix(upper, "QUIT"):
			_ = writeLine("221 2.0.0 Bye")
			return
		case strings.HasPrefix(upper, "MAIL FROM:"):
			addr, ok := parseSMTPPath(line[len("MAIL FROM:"):])
			if !ok {
				if !writeLine("501 5.1.7 Bad sender address syntax") {
					return
				}
				continue
			}
			mailFrom = addr
			mailReceived = true
			rcpts = make([]string, 0, 1)
			if !writeLine("250 2.1.0 Ok") {
				return
			}
		case strings.HasPrefix(upper, "RCPT TO:"):
			if !mailReceived {
				if !writeLine("503 5.5.1 Need MAIL command") {
					return
				}
				continue
			}
			addr, ok := parseSMTPPath(line[len("RCPT TO:"):])
			if !ok || addr == "" {
				if !writeLine("501 5.1.3 Bad recipient address syntax") {
					return
				}
				continue
			}
			if len(rcpts) >= 32 {
				if !writeLine("452 4.5.3 Too many recipients") {
					return
				}
				continue
			}
			rcpts = append(rcpts, addr)
			if !writeLine("250 2.1.5 Ok") {
				return
			}
		case upper == "DATA":
			if len(rcpts) == 0 {
				if !writeLine("503 5.5.1 Need RCPT command") {
					return
				}
				continue
			}
			if !writeLine("354 End data with <CR><LF>.<CR><LF>") {
				return
			}
			raw, readErr := readDotTerminated(r, maxMessageBytes)
			if readErr != nil {
				_ = writeLine("552 5.3.4 Message size exceeds fixed maximum")
				return
			}
			relayErr := s.relayMessage(ctx, mailFrom, rcpts, raw)
			if s.cfg.OnForwardResult != nil {
				for _, rcpt := range rcpts {
					s.cfg.OnForwardResult(ctx, mailFrom, rcpt, relayErr)
				}
			}
			if relayErr != nil {
				if !writeLine("451 4.3.0 Temporary forward relay failure") {
					return
				}
			} else {
				if !writeLine("250 2.0.0 Ok: queued via forward-relay") {
					return
				}
			}
			mailFrom = ""
			mailReceived = false
			rcpts = nil
		default:
			if !writeLine("502 5.5.2 Command not recognized") {
				return
			}
		}
	}
}

func parseSMTPPath(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if idx := strings.IndexByte(s, '<'); idx >= 0 {
		end := strings.IndexByte(s[idx+1:], '>')
		if end < 0 {
			return "", false
		}
		addr := strings.TrimSpace(s[idx+1 : idx+1+end])
		if addr == "" {
			return "", true
		}
		if !strings.Contains(addr, "@") || strings.ContainsAny(addr, " \t\r\n") {
			return "", false
		}
		return addr, true
	}
	fields := strings.Fields(s)
	if len(fields) == 0 || !strings.Contains(fields[0], "@") {
		return "", false
	}
	return fields[0], true
}

func readDotTerminated(r *bufio.Reader, limit int) ([]byte, error) {
	tp := textproto.NewReader(r)
	dr := tp.DotReader()
	var buf bytes.Buffer
	n, err := io.Copy(&buf, io.LimitReader(dr, int64(limit)+1))
	if err != nil {
		return nil, err
	}
	if n > int64(limit) {
		return nil, errors.New("message exceeds limit")
	}
	return buf.Bytes(), nil
}

func (s *Server) relayMessage(ctx context.Context, mailFrom string, rcpts []string, raw []byte) error {
	rewritten := RewriteForDMARC(ctx, raw, mailFrom, s.cfg.DMARCLookup)
	c, err := s.dialSMTPTimeout(ctx, s.cfg.UpstreamAddr, ioTimeout)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()

	if err := c.Hello(s.cfg.Hostname); err != nil {
		return err
	}
	if err := c.Mail(mailFrom); err != nil {
		return err
	}
	for _, rcpt := range rcpts {
		if err := c.Rcpt(rcpt); err != nil {
			return err
		}
	}
	wc, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := wc.Write(rewritten); err != nil {
		_ = wc.Close()
		return err
	}
	if err := wc.Close(); err != nil {
		return err
	}
	// The message is already queued after a successful DATA reply.
	_ = c.Quit()
	return nil
}

func (s *Server) dialSMTPTimeout(ctx context.Context, addr string, timeout time.Duration) (*smtp.Client, error) {
	dialFn := s.cfg.Dial
	if dialFn == nil {
		d := &net.Dialer{Timeout: timeout}
		dialFn = d.DialContext
	}
	conn, err := dialFn(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	_ = conn.SetDeadline(time.Now().Add(timeout))
	host, _, _ := net.SplitHostPort(addr)
	if host == "" {
		host = "127.0.0.1"
	}
	return smtp.NewClient(conn, host)
}

// RewriteForDMARC inspects raw RFC 5322 message bytes and, when the envelope
// sender differs from a strict DMARC (p=reject or p=quarantine) From domain,
// encapsulates From using envelopeFrom, preserves Reply-To, records
// X-Original-From, and strips stale DKIM-Signature headers so Postfix can
// re-sign cleanly.
func RewriteForDMARC(ctx context.Context, raw []byte, envelopeFrom string, lookup DMARCLookup) []byte {
	if envelopeFrom == "" || !strings.Contains(envelopeFrom, "@") || lookup == nil {
		return raw
	}
	_, envDomain, _ := strings.Cut(strings.ToLower(envelopeFrom), "@")
	sepIdx, sepLen := findHeaderBodySeparator(raw)
	if sepIdx < 0 {
		return raw
	}
	headerBytes := raw[:sepIdx]
	bodyBytes := raw[sepIdx+sepLen:]

	lines := splitHeaderLines(string(headerBytes))
	var fromVal string
	hasReplyTo := false
	for _, h := range lines {
		name, val, ok := strings.Cut(h, ":")
		if !ok {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(name)) {
		case "from":
			if fromVal == "" {
				fromVal = strings.TrimSpace(unfoldHeader(val))
			}
		case "reply-to":
			hasReplyTo = true
		}
	}
	if fromVal == "" {
		return raw
	}
	parsed, err := mail.ParseAddress(fromVal)
	if err != nil || parsed == nil || !strings.Contains(parsed.Address, "@") {
		return raw
	}
	_, fromDomain, _ := strings.Cut(strings.ToLower(parsed.Address), "@")
	if fromDomain == "" || fromDomain == envDomain {
		return raw
	}
	policy := lookup.LookupPolicy(ctx, fromDomain)
	if policy != PolicyReject && policy != PolicyQuarantine {
		return raw
	}

	displayLabel := strings.TrimSpace(parsed.Name)
	if displayLabel == "" {
		displayLabel = parsed.Address
	}
	newDisplay := fmt.Sprintf("%s (via %s)", displayLabel, envelopeFrom)
	encodedDisplay := mime.BEncoding.Encode("UTF-8", newDisplay)
	newFromLine := fmt.Sprintf("From: %s <%s>", encodedDisplay, envelopeFrom)

	out := make([]string, 0, len(lines)+2)
	replacedFrom := false
	for _, h := range lines {
		name, _, ok := strings.Cut(h, ":")
		if !ok {
			out = append(out, h)
			continue
		}
		lower := strings.ToLower(strings.TrimSpace(name))
		switch lower {
		case "dkim-signature":
			continue
		case "from":
			if !replacedFrom {
				out = append(out, newFromLine)
				if !hasReplyTo {
					out = append(out, "Reply-To: "+fromVal)
					hasReplyTo = true
				}
				out = append(out, "X-Original-From: "+fromVal)
				replacedFrom = true
			}
		default:
			out = append(out, h)
		}
	}

	var b bytes.Buffer
	for _, h := range out {
		b.WriteString(h)
		b.WriteString("\r\n")
	}
	b.WriteString("\r\n")
	b.Write(bodyBytes)
	return b.Bytes()
}

func findHeaderBodySeparator(raw []byte) (int, int) {
	if idx := bytes.Index(raw, []byte("\r\n\r\n")); idx >= 0 {
		return idx, 4
	}
	if idx := bytes.Index(raw, []byte("\n\n")); idx >= 0 {
		return idx, 2
	}
	return -1, 0
}

func splitHeaderLines(headers string) []string {
	normalized := strings.ReplaceAll(headers, "\r\n", "\n")
	rawLines := strings.Split(normalized, "\n")
	var result []string
	for _, l := range rawLines {
		if l == "" {
			continue
		}
		if (strings.HasPrefix(l, " ") || strings.HasPrefix(l, "\t")) && len(result) > 0 {
			result[len(result)-1] += "\r\n" + l
		} else {
			result = append(result, l)
		}
	}
	return result
}

func unfoldHeader(val string) string {
	val = strings.ReplaceAll(val, "\r\n", " ")
	val = strings.ReplaceAll(val, "\n", " ")
	return strings.Join(strings.Fields(val), " ")
}

type cachedPolicy struct {
	policy    DMARCPolicy
	expiresAt time.Time
}

// DNSDMARCLookup queries _dmarc.<domain> TXT records with a bounded cache.
type DNSDMARCLookup struct {
	mu    sync.RWMutex
	cache map[string]cachedPolicy
}

// NewDNSDMARCLookup constructs a cached DNS DMARC policy resolver.
func NewDNSDMARCLookup() *DNSDMARCLookup {
	return &DNSDMARCLookup{cache: make(map[string]cachedPolicy)}
}

// LookupPolicy resolves DMARC p= policy for domain, falling back to its
// organizational domain when no subdomain record exists.
func (d *DNSDMARCLookup) LookupPolicy(ctx context.Context, domain string) DMARCPolicy {
	domain = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), "."))
	if domain == "" {
		return PolicyNone
	}
	d.mu.RLock()
	if c, ok := d.cache[domain]; ok && time.Now().Before(c.expiresAt) {
		d.mu.RUnlock()
		return c.policy
	}
	d.mu.RUnlock()

	policy := d.queryDomain(ctx, domain)
	d.mu.Lock()
	if len(d.cache) > 2048 {
		d.cache = make(map[string]cachedPolicy)
	}
	d.cache[domain] = cachedPolicy{policy: policy, expiresAt: time.Now().Add(dmarcCacheTTL)}
	d.mu.Unlock()
	return policy
}

func (d *DNSDMARCLookup) queryDomain(ctx context.Context, domain string) DMARCPolicy {
	candidates := []string{"_dmarc." + domain}
	parts := strings.Split(domain, ".")
	if len(parts) > 2 {
		candidates = append(candidates, "_dmarc."+strings.Join(parts[len(parts)-2:], "."))
	}
	resolver := net.Resolver{}
	for i, name := range candidates {
		qctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		txts, err := resolver.LookupTXT(qctx, name)
		cancel()
		if err != nil {
			continue
		}
		for _, txt := range txts {
			if p, ok := parseDMARCRecord(txt, i > 0); ok {
				return p
			}
		}
	}
	return PolicyNone
}

func parseDMARCRecord(txt string, subdomain bool) (DMARCPolicy, bool) {
	lower := strings.ToLower(txt)
	if !strings.Contains(lower, "v=dmarc1") {
		return PolicyNone, false
	}
	var p, sp DMARCPolicy
	for _, tag := range strings.Split(lower, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(tag), "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		switch k {
		case "p":
			if v == "reject" || v == "quarantine" || v == "none" {
				p = DMARCPolicy(v)
			}
		case "sp":
			if v == "reject" || v == "quarantine" || v == "none" {
				sp = DMARCPolicy(v)
			}
		}
	}
	if subdomain && sp != "" {
		return sp, true
	}
	if p != "" {
		return p, true
	}
	return PolicyNone, false
}
