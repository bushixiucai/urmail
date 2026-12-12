package pluginhost

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
	"golang.org/x/net/html/charset"

	"github.com/bushixiucai/urmail/internal/platform/ssrf"
)

const (
	defaultMailTimeout      = 15 * time.Second
	maxMailTimeout          = 60 * time.Second
	maxMailFetchLimit       = 200
	maxSMTPAttachmentsBytes = 25 << 20
)

func (e *HostEnv) validateMailTarget(ctx context.Context, host string, port int) (bool, error) {
	h := strings.Trim(strings.TrimSpace(host), "[]")
	if h == "" {
		return false, errors.New("mail host is required")
	}
	if port <= 0 || port > 65535 {
		return false, fmt.Errorf("invalid mail port %d", port)
	}
	if isHardDeniedHostOrPort(h, "0") {
		return false, fmt.Errorf("target %s:%d is forbidden", h, port)
	}

	explicitAllowed := isExplicitMailTarget(h, port, e.ExplicitAllowedOrigins)
	if !explicitAllowed {
		if !isApprovedHost(h, e.ApprovedHosts) {
			return false, fmt.Errorf("host %q is not in approved_hosts", h)
		}
		if err := ssrf.ValidateMailPort(port, e.ExtraMailPorts); err != nil {
			return false, err
		}
	} else if isHardDeniedNonMailPort(h, port) {
		return false, fmt.Errorf("target %s:%d is forbidden", h, port)
	}

	guard := e.mailSSRFGuard()
	if ip := net.ParseIP(h); ip != nil {
		if isHardDeniedIP(ip) {
			return false, fmt.Errorf("target IP %s is forbidden", ip.String())
		}
		if !explicitAllowed && guard.IsBlockedIP(ip) {
			return false, fmt.Errorf("%w: %s", ssrf.ErrBlockedIP, ip.String())
		}
		return explicitAllowed, nil
	}

	// Skip DNS pre-resolution if a custom MailDialContext is injected for tests
	// and no LookupIP override is provided.
	if e.MailDialContext != nil && (guard == nil || guard.LookupIP == nil) {
		return explicitAllowed, nil
	}

	ips, err := lookupMailIPs(ctx, guard, h)
	if err != nil || len(ips) == 0 {
		return false, fmt.Errorf("failed to resolve mail host %s", h)
	}
	for _, ip := range ips {
		if isHardDeniedIP(ip) {
			return false, fmt.Errorf("%s resolved to forbidden IP %s", h, ip.String())
		}
		if !explicitAllowed && guard.IsBlockedIP(ip) {
			return false, fmt.Errorf("%w: %s resolved to %s", ssrf.ErrBlockedIP, h, ip.String())
		}
	}
	return explicitAllowed, nil
}

func (e *HostEnv) mailSSRFGuard() *ssrf.Guard {
	if e.SSRFGuard == nil {
		return &ssrf.Guard{}
	}
	cp := *e.SSRFGuard
	cp.AllowHosts = nil
	return &cp
}

func lookupMailIPs(ctx context.Context, guard *ssrf.Guard, host string) ([]net.IP, error) {
	if guard != nil && guard.LookupIP != nil {
		return guard.LookupIP(ctx, "ip", host)
	}
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	ips := make([]net.IP, 0, len(addrs))
	for _, a := range addrs {
		ips = append(ips, a.IP)
	}
	return ips, nil
}

// isExplicitMailTarget reports whether host:port is explicitly allowlisted.
// The match is exact on host AND port: an entry without a port, or for another
// port of the same host, never grants access (a bare host used to open every
// port, including sibling services on the same machine).
func isExplicitMailTarget(host string, port int, allowed []string) bool {
	if len(allowed) == 0 {
		return false
	}
	h := strings.ToLower(strings.Trim(strings.TrimSpace(host), "[]"))
	hp := net.JoinHostPort(h, strconv.Itoa(port))
	for _, cand := range allowed {
		c := strings.ToLower(strings.TrimSpace(cand))
		if c == "" {
			continue
		}
		c = strings.TrimPrefix(c, "imap://")
		c = strings.TrimPrefix(c, "imaps://")
		c = strings.TrimPrefix(c, "smtp://")
		c = strings.TrimPrefix(c, "smtps://")
		c = strings.TrimRight(c, "/")
		ch, cp, err := net.SplitHostPort(c)
		if err != nil || ch == "" || cp == "" {
			continue
		}
		if net.JoinHostPort(strings.Trim(ch, "[]"), cp) == hp {
			return true
		}
	}
	return false
}

// isHardDeniedNonMailPort denies platform service ports for explicitly
// allowlisted mail targets. Standard mail ports stay usable (that is the point
// of the allowlist); core/monitoring ports never are.
func isHardDeniedNonMailPort(host string, port int) bool {
	switch port {
	case 25, 110, 143, 465, 587, 993, 995, 4190:
		return false
	}
	return isHardDeniedHostOrPort(host, strconv.Itoa(port))
}

func (e *HostEnv) dialMail(ctx context.Context, host string, port int, timeout time.Duration, explicitAllowed bool) (net.Conn, error) {
	addr := net.JoinHostPort(strings.TrimSpace(host), strconv.Itoa(port))
	if e.MailDialContext != nil {
		return e.MailDialContext(ctx, "tcp", addr)
	}
	if explicitAllowed {
		d := &net.Dialer{
			Timeout:   timeout,
			KeepAlive: 30 * time.Second,
			Control: func(_, address string, _ syscall.RawConn) error {
				h, pStr, err := net.SplitHostPort(address)
				if err != nil {
					return err
				}
				if p, err := strconv.Atoi(pStr); err == nil && isHardDeniedNonMailPort(h, p) {
					return fmt.Errorf("ssrf: target %s is forbidden", address)
				}
				if ip := net.ParseIP(h); ip != nil && isHardDeniedIP(ip) {
					return fmt.Errorf("ssrf: target IP %s is forbidden", ip.String())
				}
				return nil
			},
		}
		return d.DialContext(ctx, "tcp", addr)
	}
	return ssrf.NewSafeDialer(ssrf.DialerConfig{
		Guard:        e.mailSSRFGuard(),
		AllowedPorts: e.ExtraMailPorts,
		Timeout:      timeout,
	}).DialContext(ctx, "tcp", addr)
}

func (e *HostEnv) mailTLSConfig(host string) *tls.Config {
	if e.MailTLSConfig != nil {
		cfg := e.MailTLSConfig.Clone()
		if cfg.ServerName == "" {
			cfg.ServerName = host
		}
		return cfg
	}
	return &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
}

// resolveMailTLSMode validates the requested transport security. Only "tls"
// (implicit TLS) and "starttls" are accepted; an empty value picks the
// protocol default for the port. Any other value is rejected instead of
// silently degrading to a plaintext session that would send credentials in
// the clear.
func (e *HostEnv) resolveMailTLSMode(raw string, port, implicitTLSPort int) (string, error) {
	mode := strings.ToLower(strings.TrimSpace(raw))
	switch mode {
	case "":
		if port == implicitTLSPort {
			return "tls", nil
		}
		return "starttls", nil
	case "tls", "starttls":
		return mode, nil
	case "plain":
		if e.allowPlaintextMailForTest && e.MailDialContext != nil {
			return mode, nil
		}
	}
	return "", fmt.Errorf("unsupported tls_mode %q (allowed: tls, starttls)", raw)
}

func mailTimeout(timeoutMS int) time.Duration {
	if timeoutMS <= 0 {
		return defaultMailTimeout
	}
	d := time.Duration(timeoutMS) * time.Millisecond
	if d > maxMailTimeout {
		return maxMailTimeout
	}
	return d
}

func (e *HostEnv) handleMailIMAPOp(ctx context.Context, raw []byte) plugingo.IMAPOpResponse {
	if _, guarded := aiProviderCallFrom(ctx); guarded {
		return plugingo.IMAPOpResponse{Error: "mail operations unavailable during an AI task"}
	}
	if !e.HasHostCapability("net:imap_smtp@1") {
		return plugingo.IMAPOpResponse{Error: e.hostCapabilityDeniedError("net:imap_smtp@1")}
	}
	var req plugingo.IMAPOpRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return plugingo.IMAPOpResponse{Error: "invalid request JSON: " + err.Error()}
	}
	host := strings.TrimSpace(req.Host)
	port := req.Port
	if port == 0 {
		port = 993
	}
	if _, err := e.resolveMailTLSMode(req.TLSMode, port, 993); err != nil {
		return plugingo.IMAPOpResponse{Error: err.Error()}
	}
	explicitAllowed, err := e.validateMailTarget(ctx, host, port)
	if err != nil {
		return plugingo.IMAPOpResponse{Error: err.Error()}
	}
	if strings.TrimSpace(req.Username) == "" {
		return plugingo.IMAPOpResponse{Error: "username is required"}
	}
	timeout := mailTimeout(req.TimeoutMS)

	ic, err := e.openHostIMAP(ctx, req, host, port, timeout, explicitAllowed)
	if err != nil {
		return plugingo.IMAPOpResponse{Error: err.Error()}
	}
	defer func() { _ = ic.Close() }()

	folder := strings.TrimSpace(req.Folder)
	if folder == "" {
		folder = "INBOX"
	}

	switch strings.ToLower(strings.TrimSpace(req.Op)) {
	case "ping":
		return plugingo.IMAPOpResponse{OK: true}

	case "list_folders":
		lines, err := ic.cmd(`LIST "" "*"`)
		if err != nil {
			return plugingo.IMAPOpResponse{Error: err.Error()}
		}
		var folders []plugingo.IMAPFolder
		for _, line := range lines {
			if !strings.HasPrefix(strings.ToUpper(line), "* LIST ") {
				continue
			}
			f, ok := parseHostIMAPListLine(line)
			if !ok {
				continue
			}
			if st, stErr := ic.status(f.Name); stErr == nil {
				f.Total = st.Messages
				f.Unread = st.Unseen
				f.UIDValidity = st.UIDValidity
			}
			folders = append(folders, f)
		}
		return plugingo.IMAPOpResponse{OK: true, Folders: folders}

	case "fetch_headers":
		sel, err := ic.selectGeneration(folder, req.UIDValidity)
		if err != nil {
			return plugingo.IMAPOpResponse{Error: err.Error()}
		}
		total := sel.Exists
		var msgs []plugingo.IMAPMessage
		if len(req.UIDs) > 0 {
			fetched, err := ic.uidFetchHeaders(req.UIDs)
			if err != nil {
				return plugingo.IMAPOpResponse{Error: err.Error()}
			}
			for _, fm := range fetched {
				msgs = append(msgs, toHostIMAPMessage(fm, sel.UIDValidity, false))
			}
		} else if sel.Exists > 0 {
			limit := req.Limit
			if limit <= 0 {
				limit = 50
			}
			if limit > maxMailFetchLimit {
				limit = maxMailFetchLimit
			}
			usedSince := false
			if req.BeforeUnix > 0 || req.OrderByInternalDate {
				var before time.Time
				if req.BeforeUnix > 0 {
					before = time.Unix(req.BeforeUnix, 0).UTC()
				}
				pageUIDs, err := ic.findUIDsBeforeDate(before, req.BeforeUID, limit, sel.Exists)
				if err != nil {
					return plugingo.IMAPOpResponse{Error: err.Error()}
				}
				fetched, err := ic.uidFetchHeaders(pageUIDs)
				if err != nil {
					return plugingo.IMAPOpResponse{Error: err.Error()}
				}
				for _, fm := range fetched {
					msgs = append(msgs, toHostIMAPMessage(fm, sel.UIDValidity, false))
				}
				sortHostIMAPMessagesByDateDesc(msgs)
				usedSince = true
			} else if req.Offset == 0 {
				if recentUIDs, searchErr := ic.findRecentUIDsByDate(limit); searchErr == nil && len(recentUIDs) > 0 {
					fetched, err := ic.uidFetchHeaders(recentUIDs)
					if err != nil {
						return plugingo.IMAPOpResponse{Error: err.Error()}
					}
					for _, fm := range fetched {
						msgs = append(msgs, toHostIMAPMessage(fm, sel.UIDValidity, false))
					}
					sortHostIMAPMessagesByDateDesc(msgs)
					usedSince = true
				}
			}
			if !usedSince {
				endSeq := sel.Exists - max(req.Offset, 0)
				if endSeq >= 1 {
					startSeq := max(1, endSeq-limit+1)
					fetched, err := ic.seqFetchHeaders(startSeq, endSeq)
					if err != nil {
						return plugingo.IMAPOpResponse{Error: err.Error()}
					}
					for _, fm := range fetched {
						msgs = append(msgs, toHostIMAPMessage(fm, sel.UIDValidity, false))
					}
					slices.SortFunc(msgs, func(a, b plugingo.IMAPMessage) int {
						if a.UID > b.UID {
							return -1
						}
						if a.UID < b.UID {
							return 1
						}
						return 0
					})
				}
			}
		}
		return plugingo.IMAPOpResponse{
			OK:          true,
			Messages:    msgs,
			UIDValidity: sel.UIDValidity,
			Total:       total,
		}

	case "fetch_body":
		if req.UID == 0 {
			return plugingo.IMAPOpResponse{Error: "uid is required for fetch_body"}
		}
		sel, err := ic.selectGeneration(folder, req.UIDValidity)
		if err != nil {
			return plugingo.IMAPOpResponse{Error: err.Error()}
		}
		fm, err := ic.uidFetchFull(req.UID)
		if err != nil {
			return plugingo.IMAPOpResponse{Error: err.Error()}
		}
		if int64(len(fm.Raw)) > e.maxRespBytes() {
			return plugingo.IMAPOpResponse{Error: fmt.Sprintf("message body exceeded limit of %d bytes", e.maxRespBytes())}
		}
		msg := toHostIMAPMessage(*fm, sel.UIDValidity, true)
		return plugingo.IMAPOpResponse{
			OK:          true,
			Messages:    []plugingo.IMAPMessage{msg},
			BodyB64:     base64.StdEncoding.EncodeToString(fm.Raw),
			UIDValidity: sel.UIDValidity,
		}

	case "mark_read":
		return setHostIMAPFlag(ic, folder, req.UIDValidity, req.UIDs, `\Seen`, req.Read)

	case "set_starred":
		return setHostIMAPFlag(ic, folder, req.UIDValidity, req.UIDs, `\Flagged`, req.Starred)

	case "delete":
		if len(req.UIDs) == 0 {
			return plugingo.IMAPOpResponse{OK: true}
		}
		if _, err := ic.selectGeneration(folder, req.UIDValidity); err != nil {
			return plugingo.IMAPOpResponse{Error: err.Error()}
		}
		uidSet := joinHostUIDSet(req.UIDs)
		if _, err := ic.cmd(fmt.Sprintf(`UID STORE %s +FLAGS.SILENT (\Deleted)`, uidSet)); err != nil {
			return plugingo.IMAPOpResponse{Error: err.Error()}
		}
		if ic.hasCap("UIDPLUS") {
			_, _ = ic.cmd(fmt.Sprintf("UID EXPUNGE %s", uidSet))
		} else {
			_, _ = ic.cmd("EXPUNGE")
		}
		return plugingo.IMAPOpResponse{OK: true}

	case "sync_uids":
		sel, err := ic.selectFolder(folder)
		if err != nil {
			return plugingo.IMAPOpResponse{Error: err.Error()}
		}
		if sel.Exists <= 0 {
			return plugingo.IMAPOpResponse{
				OK:          true,
				UIDValidity: sel.UIDValidity,
				Total:       0,
			}
		}
		limit := req.Limit
		if limit <= 0 || limit > maxMailFetchLimit {
			limit = maxMailFetchLimit
		}
		startSeq := max(1, sel.Exists-limit+1)
		var (
			uids []uint32
			msgs []plugingo.IMAPMessage
		)
		if recentUIDs, searchErr := ic.findRecentUIDsByDate(limit); searchErr == nil && len(recentUIDs) > 0 {
			fetched, err := ic.uidFetchHeaders(recentUIDs)
			if err != nil {
				return plugingo.IMAPOpResponse{Error: err.Error()}
			}
			for _, fm := range fetched {
				uids = append(uids, fm.UID)
				msgs = append(msgs, toHostIMAPMessage(fm, sel.UIDValidity, false))
			}
			sortHostIMAPMessagesByDateDesc(msgs)
			var firstDate, lastDate string
			if len(msgs) > 0 {
				firstDate = msgs[0].InternalDate
				lastDate = msgs[len(msgs)-1].InternalDate
			}
			e.logger().Info("imap sync_uids",
				"host", host,
				"folder", folder,
				"exists", sel.Exists,
				"mode", "since",
				"matched_count", len(msgs),
				"first_date", firstDate,
				"last_date", lastDate,
			)
		} else if req.SinceUID == 0 || (req.UIDValidity != 0 && req.UIDValidity != sel.UIDValidity) {
			fetched, err := ic.seqFetchHeaders(startSeq, sel.Exists)
			if err != nil {
				return plugingo.IMAPOpResponse{Error: err.Error()}
			}
			for _, fm := range fetched {
				uids = append(uids, fm.UID)
				msgs = append(msgs, toHostIMAPMessage(fm, sel.UIDValidity, false))
			}
			slices.Sort(uids)
		} else {
			tailUIDs, err := ic.seqFetchUIDs(startSeq, sel.Exists)
			if err != nil {
				return plugingo.IMAPOpResponse{Error: err.Error()}
			}
			for _, u := range tailUIDs {
				if u > req.SinceUID {
					uids = append(uids, u)
				}
			}
			if len(uids) > 0 {
				fetched, err := ic.uidFetchHeaders(uids)
				if err != nil {
					return plugingo.IMAPOpResponse{Error: err.Error()}
				}
				for _, fm := range fetched {
					msgs = append(msgs, toHostIMAPMessage(fm, sel.UIDValidity, false))
				}
			}
		}
		return plugingo.IMAPOpResponse{
			OK:          true,
			UIDs:        uids,
			Messages:    msgs,
			UIDValidity: sel.UIDValidity,
			Total:       sel.Exists,
		}

	default:
		return plugingo.IMAPOpResponse{Error: fmt.Sprintf("unsupported imap op %q", req.Op)}
	}
}

func (e *HostEnv) handleMailSMTPSend(ctx context.Context, raw []byte) plugingo.SMTPSendResponse {
	if _, guarded := aiProviderCallFrom(ctx); guarded {
		return plugingo.SMTPSendResponse{Error: "mail operations unavailable during an AI task"}
	}
	// EX-32：同步钩子阶段（smtp.inbound 等）预算极短且不得产生外发副作用。
	if IsSyncHookContext(ctx) {
		return plugingo.SMTPSendResponse{Error: "mail_smtp_send is not allowed inside a synchronous hook (SYNC_HOOK_FORBIDDEN)"}
	}
	if !e.HasHostCapability("net:imap_smtp@1") {
		return plugingo.SMTPSendResponse{Error: e.hostCapabilityDeniedError("net:imap_smtp@1")}
	}
	var req plugingo.SMTPSendRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return plugingo.SMTPSendResponse{Error: "invalid request JSON: " + err.Error()}
	}
	host := strings.TrimSpace(req.Host)
	port := req.Port
	if port == 0 {
		port = 465
	}
	mode, err := e.resolveMailTLSMode(req.TLSMode, port, 465)
	if err != nil {
		return plugingo.SMTPSendResponse{Error: err.Error()}
	}
	explicitAllowed, err := e.validateMailTarget(ctx, host, port)
	if err != nil {
		return plugingo.SMTPSendResponse{Error: err.Error()}
	}
	if strings.TrimSpace(req.Username) == "" {
		return plugingo.SMTPSendResponse{Error: "username is required"}
	}
	if len(req.To) == 0 && len(req.Cc) == 0 && len(req.Bcc) == 0 {
		return plugingo.SMTPSendResponse{Error: "at least one recipient is required"}
	}
	from := strings.TrimSpace(req.From)
	if from == "" {
		from = req.Username
	}
	parsedFrom, err := mail.ParseAddress(from)
	if err != nil || parsedFrom.Address == "" {
		return plugingo.SMTPSendResponse{Error: "invalid sender address"}
	}

	var rawMsg []byte
	switch {
	case req.RawMessageB64 != "":
		rawMsg, err = base64.StdEncoding.DecodeString(req.RawMessageB64)
		if err != nil || len(rawMsg) == 0 {
			return plugingo.SMTPSendResponse{Error: "invalid or empty raw_message_b64"}
		}
	case req.Subject != "" || len(req.Attachments) > 0 || req.TextBody != "" || req.HTMLBody != "":
		rawMsg, err = buildHostSMTPSendMIME(req, from)
		if err != nil {
			return plugingo.SMTPSendResponse{Error: err.Error()}
		}
	default:
		return plugingo.SMTPSendResponse{Error: "invalid or empty raw_message_b64"}
	}

	timeout := mailTimeout(req.TimeoutMS)
	conn, err := e.dialMail(ctx, host, port, timeout, explicitAllowed)
	if err != nil {
		return plugingo.SMTPSendResponse{Error: err.Error()}
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(timeout))

	tlsCfg := e.mailTLSConfig(host)
	if mode == "tls" {
		tlsConn := tls.Client(conn, tlsCfg)
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			return plugingo.SMTPSendResponse{Error: fmt.Sprintf("smtp tls handshake: %v", err)}
		}
		conn = tlsConn
	}

	client, err := smtp.NewClient(conn, host)
	if err != nil {
		return plugingo.SMTPSendResponse{Error: fmt.Sprintf("smtp client: %v", err)}
	}
	defer func() { _ = client.Close() }()

	if mode == "starttls" {
		ok, _ := client.Extension("STARTTLS")
		if !ok {
			return plugingo.SMTPSendResponse{Error: "smtp server does not advertise STARTTLS"}
		}
		if err := client.StartTLS(tlsCfg); err != nil {
			return plugingo.SMTPSendResponse{Error: fmt.Sprintf("smtp starttls: %v", err)}
		}
	}

	authMethod := strings.ToLower(strings.TrimSpace(req.AuthMethod))
	if authMethod == "xoauth2" || (authMethod == "" && req.AccessToken != "") {
		if err := client.Auth(&hostSMTPXOAuth2Auth{user: req.Username, token: req.AccessToken}); err != nil {
			return plugingo.SMTPSendResponse{Error: fmt.Sprintf("smtp xoauth2: %v", err)}
		}
	} else {
		if err := client.Auth(smtp.PlainAuth("", req.Username, req.Password, host)); err != nil {
			return plugingo.SMTPSendResponse{Error: fmt.Sprintf("smtp plain auth: %v", err)}
		}
	}

	if err := client.Mail(parsedFrom.Address); err != nil {
		return plugingo.SMTPSendResponse{Error: fmt.Sprintf("smtp MAIL FROM: %v", err)}
	}

	seen := make(map[string]struct{})
	for _, list := range [][]string{req.To, req.Cc, req.Bcc} {
		for _, rcpt := range list {
			rcpt = strings.TrimSpace(rcpt)
			if rcpt == "" {
				continue
			}
			parsed, err := mail.ParseAddress(rcpt)
			if err != nil || parsed.Address == "" {
				return plugingo.SMTPSendResponse{Error: fmt.Sprintf("invalid recipient %q", rcpt)}
			}
			key := strings.ToLower(parsed.Address)
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			if err := client.Rcpt(parsed.Address); err != nil {
				return plugingo.SMTPSendResponse{Error: fmt.Sprintf("smtp RCPT TO: %v", err)}
			}
		}
	}

	w, err := client.Data()
	if err != nil {
		return plugingo.SMTPSendResponse{Error: fmt.Sprintf("smtp DATA: %v", err)}
	}
	if _, err := w.Write(rawMsg); err != nil {
		return plugingo.SMTPSendResponse{Error: fmt.Sprintf("smtp write DATA: %v", err)}
	}
	if err := w.Close(); err != nil {
		return plugingo.SMTPSendResponse{Error: fmt.Sprintf("smtp close DATA: %v", err)}
	}
	_ = client.Quit()
	return plugingo.SMTPSendResponse{OK: true}
}

type hostSMTPXOAuth2Auth struct {
	user  string
	token string
}

func (a *hostSMTPXOAuth2Auth) Start(server *smtp.ServerInfo) (string, []byte, error) {
	if server == nil || !server.TLS {
		return "", nil, errors.New("unencrypted connection")
	}
	if strings.ContainsAny(a.user, "\r\n\x00") || strings.ContainsAny(a.token, "\r\n\x00") {
		return "", nil, errors.New("smtp xoauth2 credential contains forbidden control character")
	}
	ir := fmt.Sprintf("user=%s\x01auth=Bearer %s\x01\x01", a.user, a.token)
	return "XOAUTH2", []byte(ir), nil
}

func (a *hostSMTPXOAuth2Auth) Next(_ []byte, more bool) ([]byte, error) {
	if more {
		return []byte{}, nil
	}
	return nil, nil
}

func (e *HostEnv) openHostIMAP(ctx context.Context, req plugingo.IMAPOpRequest, host string, port int, timeout time.Duration, explicitAllowed bool) (*hostIMAPConn, error) {
	mode, err := e.resolveMailTLSMode(req.TLSMode, port, 993)
	if err != nil {
		return nil, err
	}
	conn, err := e.dialMail(ctx, host, port, timeout, explicitAllowed)
	if err != nil {
		return nil, err
	}

	tlsCfg := e.mailTLSConfig(host)
	if mode == "tls" {
		tlsConn := tls.Client(conn, tlsCfg)
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("imap tls handshake: %w", err)
		}
		conn = tlsConn
	}

	ic := newHostIMAPConn(conn, timeout)
	if err := ic.readGreeting(); err != nil {
		_ = ic.Close()
		return nil, err
	}
	if err := ic.fetchCapabilities(); err != nil {
		_ = ic.Close()
		return nil, err
	}

	if mode == "starttls" {
		if !ic.hasCap("STARTTLS") {
			_ = ic.Close()
			return nil, errors.New("imap server does not advertise STARTTLS")
		}
		if _, err := ic.cmd("STARTTLS"); err != nil {
			_ = ic.Close()
			return nil, err
		}
		tlsConn := tls.Client(ic.rawConn, tlsCfg)
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			_ = ic.Close()
			return nil, fmt.Errorf("imap starttls handshake: %w", err)
		}
		ic.resetConn(tlsConn)
		if err := ic.fetchCapabilities(); err != nil {
			_ = ic.Close()
			return nil, err
		}
	}

	authMethod := strings.ToLower(strings.TrimSpace(req.AuthMethod))
	if authMethod == "xoauth2" || (authMethod == "" && req.AccessToken != "") {
		if strings.ContainsAny(req.Username, "\r\n\x00") || strings.ContainsAny(req.AccessToken, "\r\n\x00") {
			_ = ic.Close()
			return nil, errors.New("imap credential contains forbidden control character")
		}
		ir := fmt.Sprintf("user=%s\x01auth=Bearer %s\x01\x01", req.Username, req.AccessToken)
		if _, err := ic.cmd("AUTHENTICATE XOAUTH2 " + base64.StdEncoding.EncodeToString([]byte(ir))); err != nil {
			_ = ic.Close()
			return nil, err
		}
	} else {
		qUser, err := quoteHostIMAPString(req.Username)
		if err != nil {
			_ = ic.Close()
			return nil, err
		}
		qPass, err := quoteHostIMAPString(req.Password)
		if err != nil {
			_ = ic.Close()
			return nil, err
		}
		if _, err := ic.cmd("LOGIN " + qUser + " " + qPass); err != nil {
			_ = ic.Close()
			return nil, err
		}
	}
	return ic, nil
}

const (
	maxIMAPLiteralBytes  = 16 << 20 // 16 MiB per IMAP literal
	maxIMAPResponseBytes = 32 << 20 // 32 MiB total per IMAP command response
	maxIMAPLineBytes     = 64 << 10 // 64 KiB per IMAP response line (literals are read separately)
	maxIMAPResponseLines = 100_000  // lines per IMAP command response (bounds empty-line floods)
	// maxIMAPCommandDuration bounds one command end to end so a server that
	// drips bytes just inside the per-read timeout cannot pin a plugin call.
	maxIMAPCommandDuration = 2 * time.Minute
)

type hostIMAPConn struct {
	rawConn net.Conn
	r       *bufio.Reader
	w       *bufio.Writer
	timeout time.Duration
	tagSeq  int
	caps    map[string]bool

	cmdDeadline   time.Time // absolute deadline of the command in flight
	lastLineBytes int       // raw length (incl. line ending) of the last readLine
}

func newHostIMAPConn(conn net.Conn, timeout time.Duration) *hostIMAPConn {
	return &hostIMAPConn{
		rawConn: conn,
		r:       bufio.NewReaderSize(conn, 32*1024),
		w:       bufio.NewWriterSize(conn, 16*1024),
		timeout: timeout,
		caps:    make(map[string]bool),
	}
}

func (c *hostIMAPConn) resetConn(conn net.Conn) {
	c.rawConn = conn
	c.r = bufio.NewReaderSize(conn, 32*1024)
	c.w = bufio.NewWriterSize(conn, 16*1024)
}

func (c *hostIMAPConn) Close() error {
	_, _ = c.cmd("LOGOUT")
	return c.rawConn.Close()
}

// readLine reads one CRLF-terminated line of at most maxIMAPLineBytes. A server
// that streams an endless line must not be able to exhaust host memory, so the
// accumulated length is checked while reading (bufio.Reader.ReadString would
// buffer without bound). The read deadline never extends past the enclosing
// command's absolute deadline.
func (c *hostIMAPConn) readLine() (string, error) {
	deadline := time.Now().Add(c.timeout)
	if !c.cmdDeadline.IsZero() && c.cmdDeadline.Before(deadline) {
		deadline = c.cmdDeadline
	}
	_ = c.rawConn.SetReadDeadline(deadline)
	var buf []byte
	for {
		chunk, err := c.r.ReadSlice('\n')
		if len(buf)+len(chunk) > maxIMAPLineBytes {
			return "", fmt.Errorf("imap response line exceeds limit of %d bytes", maxIMAPLineBytes)
		}
		buf = append(buf, chunk...)
		if err == nil {
			break
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return "", err
	}
	c.lastLineBytes = len(buf)
	return strings.TrimRight(string(buf), "\r\n"), nil
}

func (c *hostIMAPConn) readGreeting() error {
	line, err := c.readLine()
	if err != nil {
		return fmt.Errorf("imap greeting: %w", err)
	}
	if !strings.HasPrefix(strings.ToUpper(line), "* OK") && !strings.HasPrefix(strings.ToUpper(line), "* PREAUTH") {
		return fmt.Errorf("imap unexpected greeting: %s", line)
	}
	return nil
}

func (c *hostIMAPConn) fetchCapabilities() error {
	lines, err := c.cmd("CAPABILITY")
	if err != nil {
		return err
	}
	for _, line := range lines {
		upper := strings.ToUpper(line)
		if !strings.HasPrefix(upper, "* CAPABILITY ") {
			continue
		}
		for _, capName := range strings.Fields(upper[len("* CAPABILITY "):]) {
			c.caps[capName] = true
		}
	}
	return nil
}

func (c *hostIMAPConn) hasCap(name string) bool {
	return c.caps[strings.ToUpper(name)]
}

func (c *hostIMAPConn) cmd(command string) ([]string, error) {
	c.tagSeq++
	tag := fmt.Sprintf("U%04d", c.tagSeq)
	_ = c.rawConn.SetWriteDeadline(time.Now().Add(c.timeout))
	if _, err := fmt.Fprintf(c.w, "%s %s\r\n", tag, command); err != nil {
		return nil, fmt.Errorf("imap write %s: %w", tag, err)
	}
	if err := c.w.Flush(); err != nil {
		return nil, fmt.Errorf("imap flush %s: %w", tag, err)
	}

	c.cmdDeadline = time.Now().Add(maxIMAPCommandDuration)
	defer func() { c.cmdDeadline = time.Time{} }()

	var lines []string
	var totalBytes int
	for {
		line, err := c.readLine()
		if err != nil {
			return lines, fmt.Errorf("imap read %s: %w", tag, err)
		}
		// Count the raw bytes (line ending included) so blank-line floods
		// cannot grow the response for free.
		totalBytes += c.lastLineBytes
		if totalBytes > maxIMAPResponseBytes {
			return nil, fmt.Errorf("imap response exceeded limit of %d bytes", maxIMAPResponseBytes)
		}
		if len(lines) >= maxIMAPResponseLines {
			return nil, fmt.Errorf("imap response exceeded limit of %d lines", maxIMAPResponseLines)
		}
		if strings.HasPrefix(line, tag+" ") {
			rest := strings.TrimSpace(line[len(tag)+1:])
			upper := strings.ToUpper(rest)
			if strings.HasPrefix(upper, "OK") {
				return lines, nil
			}
			return lines, fmt.Errorf("imap command %s failed: %s", tag, rest)
		}
		lines = append(lines, line)
		if litLen, ok := parseHostTrailingLiteralSize(line); ok {
			if litLen > maxIMAPLiteralBytes {
				return nil, fmt.Errorf("imap literal too large: %d bytes (max %d)", litLen, maxIMAPLiteralBytes)
			}
			if totalBytes+litLen > maxIMAPResponseBytes {
				return nil, fmt.Errorf("imap response exceeded limit of %d bytes", maxIMAPResponseBytes)
			}
			buf := make([]byte, litLen)
			_ = c.rawConn.SetReadDeadline(time.Now().Add(c.timeout))
			if _, err := io.ReadFull(c.r, buf); err != nil {
				return nil, fmt.Errorf("imap literal read: %w", err)
			}
			totalBytes += litLen
			lines = append(lines, string(buf))
			tail, err := c.readLine()
			if err != nil {
				return nil, fmt.Errorf("imap literal tail: %w", err)
			}
			totalBytes += c.lastLineBytes
			if totalBytes > maxIMAPResponseBytes {
				return nil, fmt.Errorf("imap response exceeded limit of %d bytes", maxIMAPResponseBytes)
			}
			if tail != "" {
				lines = append(lines, tail)
			}
		}
	}
}

type hostIMAPStatus struct {
	UIDValidity uint32
	UIDNext     uint32
	Messages    int
	Unseen      int
}

func (c *hostIMAPConn) status(folder string) (hostIMAPStatus, error) {
	qFolder, err := quoteHostIMAPString(folder)
	if err != nil {
		return hostIMAPStatus{}, err
	}
	lines, err := c.cmd(fmt.Sprintf("STATUS %s (UIDVALIDITY UIDNEXT MESSAGES UNSEEN)", qFolder))
	if err != nil {
		return hostIMAPStatus{}, err
	}
	var out hostIMAPStatus
	for _, line := range lines {
		upper := strings.ToUpper(line)
		if !strings.HasPrefix(upper, "* STATUS ") {
			continue
		}
		lParen := strings.LastIndexByte(line, '(')
		rParen := strings.LastIndexByte(line, ')')
		if lParen < 0 || rParen <= lParen {
			continue
		}
		fields := strings.Fields(line[lParen+1 : rParen])
		for i := 0; i+1 < len(fields); i += 2 {
			k := strings.ToUpper(fields[i])
			v, _ := strconv.ParseUint(fields[i+1], 10, 64)
			switch k {
			case "UIDVALIDITY":
				if v <= math.MaxUint32 {
					out.UIDValidity = uint32(v)
				}
			case "UIDNEXT":
				if v <= math.MaxUint32 {
					out.UIDNext = uint32(v)
				}
			case "MESSAGES":
				if v <= math.MaxInt {
					out.Messages = int(v)
				}
			case "UNSEEN":
				if v <= math.MaxInt {
					out.Unseen = int(v)
				}
			}
		}
	}
	return out, nil
}

type hostIMAPSelect struct {
	UIDValidity uint32
	Exists      int
}

func (c *hostIMAPConn) selectGeneration(folder string, validity uint32) (hostIMAPSelect, error) {
	selected, err := c.selectFolder(folder)
	if err == nil && validity != 0 && validity != selected.UIDValidity {
		return hostIMAPSelect{}, errors.New("IMAP UIDVALIDITY changed")
	}
	return selected, err
}

func (c *hostIMAPConn) selectFolder(folder string) (hostIMAPSelect, error) {
	qFolder, err := quoteHostIMAPString(folder)
	if err != nil {
		return hostIMAPSelect{}, err
	}
	lines, err := c.cmd("SELECT " + qFolder)
	if err != nil {
		return hostIMAPSelect{}, err
	}
	var res hostIMAPSelect
	for _, line := range lines {
		upper := strings.ToUpper(line)
		if strings.HasSuffix(upper, " EXISTS") && strings.HasPrefix(upper, "* ") {
			parts := strings.Fields(line)
			if len(parts) >= 3 {
				res.Exists, _ = strconv.Atoi(parts[1])
			}
		}
		if idx := strings.Index(upper, "[UIDVALIDITY "); idx >= 0 {
			rest := upper[idx+len("[UIDVALIDITY "):]
			if end := strings.IndexByte(rest, ']'); end >= 0 {
				v, _ := strconv.ParseUint(strings.TrimSpace(rest[:end]), 10, 32)
				res.UIDValidity = uint32(v)
			}
		}
	}
	return res, nil
}

func (c *hostIMAPConn) seqFetchUIDs(startSeq, endSeq int) ([]uint32, error) {
	if startSeq <= 0 || endSeq < startSeq {
		return nil, nil
	}
	lines, err := c.cmd(fmt.Sprintf("FETCH %d:%d (UID)", startSeq, endSeq))
	if err != nil {
		return nil, err
	}
	var uids []uint32
	for _, line := range lines {
		upper := strings.ToUpper(line)
		if !strings.HasPrefix(upper, "* ") || !strings.Contains(upper, " FETCH (") {
			continue
		}
		if uid := extractHostFetchUint32(line, "UID "); uid > 0 {
			uids = append(uids, uid)
		}
	}
	slices.Sort(uids)
	return uids, nil
}

func (c *hostIMAPConn) uidSearchSince(since time.Time) ([]uint32, error) {
	lines, err := c.cmd("UID SEARCH SINCE " + since.UTC().Format("02-Jan-2006"))
	if err != nil {
		return nil, err
	}
	seen := make(map[uint32]struct{})
	var uids []uint32
	for _, line := range lines {
		upper := strings.ToUpper(line)
		if !strings.HasPrefix(upper, "* SEARCH") {
			continue
		}
		for _, tok := range strings.Fields(line[len("* SEARCH"):]) {
			if v, err := strconv.ParseUint(tok, 10, 32); err == nil && v > 0 {
				u := uint32(v)
				if _, ok := seen[u]; !ok {
					seen[u] = struct{}{}
					uids = append(uids, u)
				}
			}
		}
	}
	return uids, nil
}

func parseHostIMAPInternalDate(dt string) (time.Time, bool) {
	for _, layout := range []string{
		"02-Jan-2006 15:04:05 -0700",
		"_2-Jan-2006 15:04:05 -0700",
		"2-Jan-2006 15:04:05 -0700",
	} {
		if parsed, err := time.Parse(layout, dt); err == nil {
			return parsed, true
		}
	}
	return time.Time{}, false
}

func (c *hostIMAPConn) uidFetchInternalDates(uids []uint32) (map[uint32]time.Time, error) {
	dates := make(map[uint32]time.Time, len(uids))
	const chunkSize = 200
	for start := 0; start < len(uids); start += chunkSize {
		end := min(start+chunkSize, len(uids))
		lines, err := c.cmd(fmt.Sprintf("UID FETCH %s (UID INTERNALDATE)", joinHostUIDSet(uids[start:end])))
		if err != nil {
			return nil, err
		}
		for _, line := range lines {
			upper := strings.ToUpper(line)
			if !strings.HasPrefix(upper, "* ") || !strings.Contains(upper, " FETCH (") {
				continue
			}
			uid := extractHostFetchUint32(line, "UID ")
			if uid == 0 {
				continue
			}
			if dt := extractHostFetchQuoted(line, "INTERNALDATE "); dt != "" {
				if parsed, ok := parseHostIMAPInternalDate(dt); ok {
					dates[uid] = parsed
				}
			}
		}
	}
	return dates, nil
}

func (c *hostIMAPConn) findRecentUIDsByDate(limit int) ([]uint32, error) {
	now := time.Now().UTC()
	uids, err := c.uidSearchSince(now.AddDate(0, 0, -30))
	if err != nil || len(uids) < limit {
		if uids90, err90 := c.uidSearchSince(now.AddDate(0, 0, -90)); err90 == nil && len(uids90) > len(uids) {
			uids = uids90
			err = nil
		}
	}
	if err != nil {
		return nil, err
	}
	if len(uids) == 0 {
		return nil, nil
	}
	const maxDateProbeUIDs = 1000
	if len(uids) > maxDateProbeUIDs {
		uids = uids[len(uids)-maxDateProbeUIDs:]
	}
	dates, err := c.uidFetchInternalDates(uids)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(uids, func(a, b uint32) int {
		da, db := dates[a], dates[b]
		if !da.Equal(db) {
			if da.After(db) {
				return -1
			}
			return 1
		}
		if a > b {
			return -1
		}
		if a < b {
			return 1
		}
		return 0
	})
	if len(uids) > limit {
		uids = uids[:limit]
	}
	return uids, nil
}

func (c *hostIMAPConn) uidSearchBeforeSince(before, since time.Time) ([]uint32, error) {
	var terms []string
	if !before.IsZero() {
		// SEARCH compares calendar dates without taking the message's zone into account.
		terms = append(terms, "BEFORE", before.UTC().AddDate(0, 0, 2).Format("02-Jan-2006"))
	}
	if !since.IsZero() {
		terms = append(terms, "SINCE", since.UTC().Format("02-Jan-2006"))
	}
	if len(terms) == 0 {
		terms = []string{"ALL"}
	}
	cmd := "UID SEARCH " + strings.Join(terms, " ")
	lines, err := c.cmd(cmd)
	if err != nil {
		return nil, err
	}
	seen := make(map[uint32]struct{})
	var uids []uint32
	for _, line := range lines {
		upper := strings.ToUpper(line)
		if !strings.HasPrefix(upper, "* SEARCH") {
			continue
		}
		for _, tok := range strings.Fields(line[len("* SEARCH"):]) {
			if v, err := strconv.ParseUint(tok, 10, 32); err == nil && v > 0 {
				u := uint32(v)
				if _, ok := seen[u]; !ok {
					seen[u] = struct{}{}
					uids = append(uids, u)
				}
			}
		}
	}
	return uids, nil
}

func (c *hostIMAPConn) findUIDsBeforeDate(before time.Time, beforeUID uint32, limit, total int) ([]uint32, error) {
	anchor := before
	if anchor.IsZero() {
		anchor = time.Now().UTC()
	}
	seen := map[uint32]bool{}
	dates := map[uint32]time.Time{}
	var candidates []uint32
	for _, days := range []int{2, 14, 60, 365, 0} {
		var since time.Time
		if days != 0 {
			since = anchor.UTC().Truncate(24*time.Hour).AddDate(0, 0, -days)
		}
		uids, err := c.uidSearchBeforeSince(before, since)
		if err != nil {
			return nil, err
		}
		newUIDs := uids[:0]
		for _, uid := range uids {
			if !seen[uid] {
				seen[uid] = true
				newUIDs = append(newUIDs, uid)
			}
		}
		newDates, err := c.uidFetchInternalDates(newUIDs)
		if err != nil {
			return nil, err
		}
		for uid, d := range newDates {
			if before.IsZero() || d.Before(before) || (d.Equal(before) && uid < beforeUID) {
				dates[uid] = d
				candidates = append(candidates, uid)
			}
		}
		slices.SortFunc(candidates, func(a, b uint32) int {
			if diff := dates[b].Compare(dates[a]); diff != 0 {
				return diff
			}
			return cmp.Compare(b, a)
		})
		// One day of overlap covers every zone of INTERNALDATE at the SINCE boundary.
		if days == 0 || len(seen) >= total || (len(candidates) >= limit && !dates[candidates[limit-1]].Before(since.Add(24*time.Hour))) {
			return candidates[:min(limit, len(candidates))], nil
		}
	}
	return nil, nil
}

func sortHostIMAPMessagesByDateDesc(msgs []plugingo.IMAPMessage) {
	msgTime := func(m plugingo.IMAPMessage) time.Time {
		if m.InternalDate != "" {
			if t, err := time.Parse(time.RFC3339, m.InternalDate); err == nil {
				return t
			}
		}
		if m.Date != "" {
			if t, err := time.Parse(time.RFC3339, m.Date); err == nil {
				return t
			}
		}
		return time.Time{}
	}
	slices.SortFunc(msgs, func(a, b plugingo.IMAPMessage) int {
		ta, tb := msgTime(a), msgTime(b)
		if !ta.Equal(tb) {
			if ta.After(tb) {
				return -1
			}
			return 1
		}
		if a.UID > b.UID {
			return -1
		}
		if a.UID < b.UID {
			return 1
		}
		return 0
	})
}

func (c *hostIMAPConn) seqFetchHeaders(startSeq, endSeq int) ([]hostIMAPFetched, error) {
	if startSeq <= 0 || endSeq < startSeq {
		return nil, nil
	}
	lines, err := c.cmd(fmt.Sprintf("FETCH %d:%d (UID FLAGS INTERNALDATE RFC822.SIZE BODY.PEEK[HEADER])", startSeq, endSeq))
	if err != nil {
		return nil, err
	}
	return parseHostFetchMessages(lines), nil
}

type hostIMAPFetched struct {
	UID          uint32
	Flags        []string
	Size         int64
	InternalDate *time.Time
	Raw          []byte
}

func (c *hostIMAPConn) uidFetchHeaders(uids []uint32) ([]hostIMAPFetched, error) {
	if len(uids) == 0 {
		return nil, nil
	}
	lines, err := c.cmd(fmt.Sprintf("UID FETCH %s (UID FLAGS INTERNALDATE RFC822.SIZE BODY.PEEK[HEADER])", joinHostUIDSet(uids)))
	if err != nil {
		return nil, err
	}
	return parseHostFetchMessages(lines), nil
}

func (c *hostIMAPConn) uidFetchFull(uid uint32) (*hostIMAPFetched, error) {
	lines, err := c.cmd(fmt.Sprintf("UID FETCH %d (UID FLAGS INTERNALDATE RFC822.SIZE BODY.PEEK[])", uid))
	if err != nil {
		return nil, err
	}
	msgs := parseHostFetchMessages(lines)
	if len(msgs) == 0 {
		return nil, errors.New("imap message not found")
	}
	return &msgs[0], nil
}

func quoteHostIMAPString(s string) (string, error) {
	if strings.ContainsAny(s, "\r\n\x00") {
		return "", errors.New("imap string contains forbidden control character")
	}
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return `"` + s + `"`, nil
}

func joinHostUIDSet(uids []uint32) string {
	parts := make([]string, 0, len(uids))
	for _, u := range uids {
		parts = append(parts, strconv.FormatUint(uint64(u), 10))
	}
	return strings.Join(parts, ",")
}

func parseHostTrailingLiteralSize(line string) (int, bool) {
	if !strings.HasSuffix(line, "}") {
		return 0, false
	}
	idx := strings.LastIndexByte(line, '{')
	if idx < 0 {
		return 0, false
	}
	numStr := strings.TrimSuffix(line[idx+1:len(line)-1], "+")
	n, err := strconv.Atoi(numStr)
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

func parseHostIMAPListLine(line string) (plugingo.IMAPFolder, bool) {
	rest := strings.TrimSpace(line[len("* LIST "):])
	if !strings.HasPrefix(rest, "(") {
		return plugingo.IMAPFolder{}, false
	}
	closeIdx := strings.IndexByte(rest, ')')
	if closeIdx < 0 {
		return plugingo.IMAPFolder{}, false
	}
	flags := strings.Fields(rest[1:closeIdx])
	after := strings.TrimSpace(rest[closeIdx+1:])
	delim, after, ok := readHostIMAPToken(after)
	if !ok {
		return plugingo.IMAPFolder{}, false
	}
	if strings.EqualFold(delim, "NIL") {
		delim = ""
	}
	name, _, ok := readHostIMAPToken(after)
	if !ok || name == "" {
		return plugingo.IMAPFolder{}, false
	}
	return plugingo.IMAPFolder{
		Name:      name,
		Delimiter: delim,
		Flags:     flags,
	}, true
}

func readHostIMAPToken(s string) (token string, rest string, ok bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", "", false
	}
	if s[0] == '"' {
		var b strings.Builder
		escaped := false
		for i := 1; i < len(s); i++ {
			ch := s[i]
			if escaped {
				b.WriteByte(ch)
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == '"' {
				return b.String(), strings.TrimSpace(s[i+1:]), true
			}
			b.WriteByte(ch)
		}
		return "", "", false
	}
	if idx := strings.IndexByte(s, ' '); idx >= 0 {
		return s[:idx], strings.TrimSpace(s[idx+1:]), true
	}
	return s, "", true
}

func parseHostFetchMessages(lines []string) []hostIMAPFetched {
	var out []hostIMAPFetched
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		upper := strings.ToUpper(line)
		if !strings.HasPrefix(upper, "* ") || !strings.Contains(upper, " FETCH (") {
			continue
		}
		msg := hostIMAPFetched{
			UID:   extractHostFetchUint32(line, "UID "),
			Flags: extractHostFetchFlags(line),
			Size:  int64(extractHostFetchUint32(line, "RFC822.SIZE ")),
		}
		if dt := extractHostFetchQuoted(line, "INTERNALDATE "); dt != "" {
			for _, layout := range []string{
				"02-Jan-2006 15:04:05 -0700",
				"_2-Jan-2006 15:04:05 -0700",
				"2-Jan-2006 15:04:05 -0700",
			} {
				if parsed, err := time.Parse(layout, dt); err == nil {
					msg.InternalDate = &parsed
					break
				}
			}
		}
		if _, hasLit := parseHostTrailingLiteralSize(line); hasLit && i+1 < len(lines) {
			msg.Raw = []byte(lines[i+1])
			i++
		}
		if msg.UID > 0 {
			out = append(out, msg)
		}
	}
	return out
}

func extractHostFetchUint32(line, key string) uint32 {
	upper := strings.ToUpper(line)
	idx := strings.Index(upper, key)
	if idx < 0 {
		return 0
	}
	rest := strings.TrimSpace(line[idx+len(key):])
	end := 0
	for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
		end++
	}
	if end == 0 {
		return 0
	}
	v, _ := strconv.ParseUint(rest[:end], 10, 32)
	return uint32(v)
}

func extractHostFetchFlags(line string) []string {
	upper := strings.ToUpper(line)
	idx := strings.Index(upper, "FLAGS (")
	if idx < 0 {
		return nil
	}
	rest := line[idx+len("FLAGS ("):]
	end := strings.IndexByte(rest, ')')
	if end < 0 {
		return nil
	}
	return strings.Fields(rest[:end])
}

func extractHostFetchQuoted(line, key string) string {
	upper := strings.ToUpper(line)
	idx := strings.Index(upper, key)
	if idx < 0 {
		return ""
	}
	rest := strings.TrimSpace(line[idx+len(key):])
	if !strings.HasPrefix(rest, `"`) {
		return ""
	}
	val, _, ok := readHostIMAPToken(rest)
	if !ok {
		return ""
	}
	return val
}

var imapEncodedWordRE = regexp.MustCompile(`(?i)=\?[^?\s]+\?[bBqQ]\?[^\s?]*\?=`)

func imapWordDecoder() *mime.WordDecoder {
	return &mime.WordDecoder{CharsetReader: charset.NewReaderLabel}
}

func decodeIMAPMIMEHeader(s string) string {
	if s == "" {
		return ""
	}
	dec := imapWordDecoder()
	out, err := dec.DecodeHeader(s)
	if err != nil {
		out = imapEncodedWordRE.ReplaceAllStringFunc(s, func(word string) string {
			decoded, err := dec.Decode(word)
			if err != nil {
				return word
			}
			return decoded
		})
	}
	if !utf8.ValidString(out) {
		if r, err := charset.NewReaderLabel("gb18030", strings.NewReader(out)); err == nil {
			if decoded, readErr := io.ReadAll(r); readErr == nil && utf8.Valid(decoded) {
				out = string(decoded)
			}
		}
	}
	return out
}

func decodeIMAPAddressHeader(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	parser := &mail.AddressParser{WordDecoder: imapWordDecoder()}
	addrs, err := parser.ParseList(raw)
	if err != nil {
		if single, singleErr := parser.Parse(raw); singleErr == nil {
			addrs = []*mail.Address{single}
		} else {
			return decodeIMAPMIMEHeader(raw)
		}
	}
	parts := make([]string, 0, len(addrs))
	for _, a := range addrs {
		name := strings.TrimSpace(decodeIMAPMIMEHeader(a.Name))
		email := strings.TrimSpace(a.Address)
		switch {
		case name != "" && email != "":
			parts = append(parts, strconv.Quote(name)+" <"+email+">")
		case email != "":
			parts = append(parts, email)
		case name != "":
			parts = append(parts, name)
		}
	}
	if len(parts) == 0 {
		return decodeIMAPMIMEHeader(raw)
	}
	return strings.Join(parts, ", ")
}

func toHostIMAPMessage(fm hostIMAPFetched, uidValidity uint32, includeRaw bool) plugingo.IMAPMessage {
	out := plugingo.IMAPMessage{
		UID:         fm.UID,
		UIDValidity: uidValidity,
		Flags:       fm.Flags,
		SizeBytes:   fm.Size,
		Read:        slices.Contains(fm.Flags, `\Seen`),
		Starred:     slices.Contains(fm.Flags, `\Flagged`),
	}
	if fm.InternalDate != nil {
		out.InternalDate = fm.InternalDate.UTC().Format(time.RFC3339)
	}
	if len(fm.Raw) > 0 {
		if parsed, err := mail.ReadMessage(strings.NewReader(string(fm.Raw))); err == nil {
			hdr := parsed.Header
			out.Subject = decodeIMAPMIMEHeader(hdr.Get("Subject"))
			out.MessageID = strings.TrimSpace(hdr.Get("Message-Id"))
			out.InReplyTo = strings.TrimSpace(hdr.Get("In-Reply-To"))
			out.From = decodeIMAPAddressHeader(hdr.Get("From"))
			parser := &mail.AddressParser{WordDecoder: imapWordDecoder()}
			if toRaw := hdr.Get("To"); toRaw != "" {
				if toList, err := parser.ParseList(toRaw); err == nil {
					for _, a := range toList {
						out.To = append(out.To, a.Address)
					}
				}
			}
			if ccRaw := hdr.Get("Cc"); ccRaw != "" {
				if ccList, err := parser.ParseList(ccRaw); err == nil {
					for _, a := range ccList {
						out.Cc = append(out.Cc, a.Address)
					}
				}
			}
			if dt, err := hdr.Date(); err == nil {
				out.Date = dt.UTC().Format(time.RFC3339)
			}
			ct := strings.ToLower(hdr.Get("Content-Type"))
			if strings.Contains(ct, "multipart/mixed") {
				out.HasAttachments = true
			}
			_ = textproto.MIMEHeader(hdr)
		}
		if includeRaw {
			out.RawB64 = base64.StdEncoding.EncodeToString(fm.Raw)
		}
	}
	return out
}

func setHostIMAPFlag(ic *hostIMAPConn, folder string, validity uint32, uids []uint32, flag string, add bool) plugingo.IMAPOpResponse {
	if len(uids) == 0 {
		return plugingo.IMAPOpResponse{OK: true}
	}
	if _, err := ic.selectGeneration(folder, validity); err != nil {
		return plugingo.IMAPOpResponse{Error: err.Error()}
	}
	op := "+FLAGS.SILENT"
	if !add {
		op = "-FLAGS.SILENT"
	}
	if _, err := ic.cmd(fmt.Sprintf(`UID STORE %s %s (%s)`, joinHostUIDSet(uids), op, flag)); err != nil {
		return plugingo.IMAPOpResponse{Error: err.Error()}
	}
	return plugingo.IMAPOpResponse{OK: true}
}

type decodedSMTPAttachment struct {
	filename    string
	contentType string
	raw         []byte
}

func buildHostSMTPSendMIME(req plugingo.SMTPSendRequest, from string) ([]byte, error) {
	atts := make([]decodedSMTPAttachment, 0, len(req.Attachments))
	var totalAttBytes int64
	for i, att := range req.Attachments {
		raw, err := base64.StdEncoding.DecodeString(att.ContentB64)
		if err != nil {
			return nil, fmt.Errorf("invalid attachment %d base64: %w", i, err)
		}
		totalAttBytes += int64(len(raw))
		if totalAttBytes > maxSMTPAttachmentsBytes {
			return nil, errors.New("attachments exceed 25 MiB limit")
		}
		ct, params, ctErr := mime.ParseMediaType(att.ContentType)
		if ctErr != nil || strings.ContainsAny(ct, "\r\n") {
			ct = "application/octet-stream"
		} else {
			delete(params, "name")
			if formatted := mime.FormatMediaType(ct, params); formatted != "" {
				ct = formatted
			}
		}
		atts = append(atts, decodedSMTPAttachment{
			filename:    sanitizeMIMEFilename(att.Filename),
			contentType: ct,
			raw:         raw,
		})
	}

	var b bytes.Buffer
	writeMIMEHeader(&b, "Date", time.Now().UTC().Format(time.RFC1123Z))
	writeMIMEHeader(&b, "From", from)
	if len(req.To) > 0 {
		writeMIMEHeader(&b, "To", strings.Join(req.To, ", "))
	}
	if len(req.Cc) > 0 {
		writeMIMEHeader(&b, "Cc", strings.Join(req.Cc, ", "))
	}
	if req.Subject != "" {
		writeMIMEHeader(&b, "Subject", mime.QEncoding.Encode("utf-8", req.Subject))
	}
	if rt := strings.TrimSpace(req.InReplyTo); rt != "" {
		writeMIMEHeader(&b, "In-Reply-To", rt)
	}
	writeMIMEHeader(&b, "MIME-Version", "1.0")

	hasAtt := len(atts) > 0
	hasText := req.TextBody != ""
	hasHTML := req.HTMLBody != ""
	if !hasText && !hasHTML {
		hasText = true
	}

	switch {
	case hasAtt:
		boundary := newMIMEBoundary("urmail-mix")
		writeMIMEHeader(&b, "Content-Type", "multipart/mixed; boundary="+boundary)
		b.WriteString("\r\n")
		b.WriteString("--" + boundary + "\r\n")
		writeMIMEBodyPart(&b, hasText, hasHTML, req.TextBody, req.HTMLBody)
		for _, att := range atts {
			b.WriteString("--" + boundary + "\r\n")
			writeMIMEHeader(&b, "Content-Type", att.contentType+`; name="`+att.filename+`"`)
			writeMIMEHeader(&b, "Content-Transfer-Encoding", "base64")
			writeMIMEHeader(&b, "Content-Disposition", `attachment; filename="`+att.filename+`"`)
			b.WriteString("\r\n")
			b.WriteString(wrapMIMEBase64(base64.StdEncoding.EncodeToString(att.raw)))
			b.WriteString("\r\n")
		}
		b.WriteString("--" + boundary + "--\r\n")
	case hasText && hasHTML:
		writeMIMEBodyPart(&b, true, true, req.TextBody, req.HTMLBody)
	case hasHTML:
		writeMIMEHeader(&b, "Content-Type", "text/html; charset=UTF-8")
		b.WriteString("\r\n")
		b.WriteString(req.HTMLBody)
	default:
		writeMIMEHeader(&b, "Content-Type", "text/plain; charset=UTF-8")
		b.WriteString("\r\n")
		b.WriteString(req.TextBody)
	}
	return b.Bytes(), nil
}

func writeMIMEHeader(b *bytes.Buffer, k, v string) {
	v = strings.ReplaceAll(v, "\r", "")
	v = strings.ReplaceAll(v, "\n", "")
	b.WriteString(k)
	b.WriteString(": ")
	b.WriteString(v)
	b.WriteString("\r\n")
}

func writeMIMEBodyPart(b *bytes.Buffer, hasText, hasHTML bool, textBody, htmlBody string) {
	if hasText && hasHTML {
		boundary := newMIMEBoundary("urmail-alt")
		writeMIMEHeader(b, "Content-Type", "multipart/alternative; boundary="+boundary)
		b.WriteString("\r\n")
		b.WriteString("--" + boundary + "\r\n")
		b.WriteString("Content-Type: text/plain; charset=UTF-8\r\n\r\n")
		b.WriteString(textBody)
		b.WriteString("\r\n--" + boundary + "\r\n")
		b.WriteString("Content-Type: text/html; charset=UTF-8\r\n\r\n")
		b.WriteString(htmlBody)
		b.WriteString("\r\n--" + boundary + "--\r\n")
		return
	}
	if hasHTML {
		b.WriteString("Content-Type: text/html; charset=UTF-8\r\n\r\n")
		b.WriteString(htmlBody)
		b.WriteString("\r\n")
		return
	}
	b.WriteString("Content-Type: text/plain; charset=UTF-8\r\n\r\n")
	b.WriteString(textBody)
	b.WriteString("\r\n")
}

func newMIMEBoundary(prefix string) string {
	var buf [8]byte
	_, _ = rand.Read(buf[:])
	return prefix + "-" + hex.EncodeToString(buf[:])
}

func sanitizeMIMEFilename(name string) string {
	safe := path.Base(strings.ReplaceAll(name, "\\", "/"))
	safe = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == '"' {
			return -1
		}
		return r
	}, safe)
	if safe == "." || safe == "/" || safe == "" {
		return "attachment"
	}
	return safe
}

func wrapMIMEBase64(encoded string) string {
	const lineLen = 76
	if len(encoded) <= lineLen {
		return encoded
	}
	var b strings.Builder
	b.Grow(len(encoded) + len(encoded)/lineLen*2)
	for i := 0; i < len(encoded); i += lineLen {
		end := min(i+lineLen, len(encoded))
		if i > 0 {
			b.WriteString("\r\n")
		}
		b.WriteString(encoded[i:end])
	}
	return b.String()
}
