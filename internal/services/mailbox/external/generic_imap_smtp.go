package external

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/ssrf"
	"github.com/bushixiucai/urmail/internal/services/mailbox/provider"
	"github.com/bushixiucai/urmail/internal/webmail"
)

// Supported TLS modes and authentication methods for generic IMAP/SMTP accounts.
const (
	TLSModeTLS      = "tls"
	TLSModeSTARTTLS = "starttls"
	TLSModePlain    = "plain"

	AuthMethodPlain   = "plain"
	AuthMethodXOAuth2 = "xoauth2"

	defaultIMAPTimeout = 15 * time.Second
	defaultPageSize    = 50
	maxPageSize        = 100
)

// GenericIMAPSMTPConfig configures a GenericIMAPSMTPProvider for an external
// IMAP/SMTP account.
type GenericIMAPSMTPConfig struct {
	LinkedAccountID   int64
	Email             string
	IMAPHost          string
	IMAPPort          int
	IMAPTLSMode       string
	SMTPHost          string
	SMTPPort          int
	SMTPTLSMode       string
	Username          string
	Password          string
	OAuthAccessToken  string
	TokenSource       func(ctx context.Context) (string, error)
	AuthMethod        string
	ExtraAllowedPorts []int
	SSRFGuard         *ssrf.Guard
	TLSConfig         *tls.Config
	Timeout           time.Duration

	// DialContext is an optional dial override for in-memory tests (e.g. net.Pipe).
	// When nil, all connections are dialed via ssrf.NewSafeDialer.
	DialContext func(ctx context.Context, network, addr string) (net.Conn, error)
}

// GenericIMAPSMTPProvider implements provider.MailProvider against an external
// IMAP server (with UIDVALIDITY/CONDSTORE/QRESYNC support) and external SMTP
// server (PLAIN / XOAUTH2), enforcing SSRF IP and port checks on every dial.
type GenericIMAPSMTPProvider struct {
	cfg GenericIMAPSMTPConfig
}

// NewGenericIMAPSMTPProvider validates cfg and constructs a GenericIMAPSMTPProvider.
func NewGenericIMAPSMTPProvider(cfg GenericIMAPSMTPConfig) (*GenericIMAPSMTPProvider, error) {
	if strings.TrimSpace(cfg.IMAPHost) == "" && strings.TrimSpace(cfg.SMTPHost) == "" {
		return nil, fmt.Errorf("%w: imap_host or smtp_host required", provider.ErrInvalidInput)
	}
	if cfg.IMAPPort == 0 && strings.TrimSpace(cfg.IMAPHost) != "" {
		cfg.IMAPPort = 993
	}
	if cfg.SMTPPort == 0 && strings.TrimSpace(cfg.SMTPHost) != "" {
		cfg.SMTPPort = 465
	}
	if cfg.IMAPHost != "" {
		if err := ssrf.ValidateMailPort(cfg.IMAPPort, cfg.ExtraAllowedPorts); err != nil {
			return nil, err
		}
	}
	if cfg.SMTPHost != "" {
		if err := ssrf.ValidateMailPort(cfg.SMTPPort, cfg.ExtraAllowedPorts); err != nil {
			return nil, err
		}
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = defaultIMAPTimeout
	}
	if strings.TrimSpace(cfg.Username) == "" {
		cfg.Username = strings.TrimSpace(cfg.Email)
	}
	return &GenericIMAPSMTPProvider{cfg: cfg}, nil
}

// ProviderKind returns provider.ProviderKindGenericIMAPSMTP.
func (p *GenericIMAPSMTPProvider) ProviderKind() string {
	return provider.ProviderKindGenericIMAPSMTP
}

func (p *GenericIMAPSMTPProvider) safeDialer() *net.Dialer {
	return ssrf.NewSafeDialer(ssrf.DialerConfig{
		Guard:        p.cfg.SSRFGuard,
		AllowedPorts: p.cfg.ExtraAllowedPorts,
		Timeout:      p.cfg.Timeout,
	})
}

func (p *GenericIMAPSMTPProvider) dial(ctx context.Context, host string, port int) (net.Conn, error) {
	if strings.TrimSpace(host) == "" {
		return nil, fmt.Errorf("%w: host required", provider.ErrInvalidInput)
	}
	if err := ssrf.ValidateMailPort(port, p.cfg.ExtraAllowedPorts); err != nil {
		return nil, err
	}
	addr := net.JoinHostPort(strings.TrimSpace(host), strconv.Itoa(port))
	if p.cfg.DialContext != nil {
		return p.cfg.DialContext(ctx, "tcp", addr)
	}
	return p.safeDialer().DialContext(ctx, "tcp", addr)
}

func (p *GenericIMAPSMTPProvider) tlsConfigFor(host string) *tls.Config {
	if p.cfg.TLSConfig != nil {
		cfg := p.cfg.TLSConfig.Clone()
		if cfg.ServerName == "" {
			cfg.ServerName = host
		}
		return cfg
	}
	return &tls.Config{
		ServerName: host,
		MinVersion: tls.VersionTLS12,
	}
}

func (p *GenericIMAPSMTPProvider) resolveAuth(ctx context.Context) (method, user, secret string, err error) {
	user = strings.TrimSpace(p.cfg.Username)
	if user == "" {
		user = strings.TrimSpace(p.cfg.Email)
	}
	if user == "" {
		return "", "", "", fmt.Errorf("%w: username required", provider.ErrUnauthorized)
	}
	method = strings.ToLower(strings.TrimSpace(p.cfg.AuthMethod))
	if method == AuthMethodXOAuth2 || (method == "" && (p.cfg.TokenSource != nil || p.cfg.OAuthAccessToken != "")) {
		token := p.cfg.OAuthAccessToken
		if p.cfg.TokenSource != nil {
			token, err = p.cfg.TokenSource(ctx)
			if err != nil {
				return "", "", "", fmt.Errorf("resolve oauth token: %w", err)
			}
		}
		if token == "" {
			return "", "", "", fmt.Errorf("%w: empty oauth token", provider.ErrUnauthorized)
		}
		return AuthMethodXOAuth2, user, token, nil
	}
	if p.cfg.Password == "" {
		return "", "", "", fmt.Errorf("%w: password required", provider.ErrUnauthorized)
	}
	return AuthMethodPlain, user, p.cfg.Password, nil
}

func (p *GenericIMAPSMTPProvider) openIMAP(ctx context.Context) (*imapConn, error) {
	host := strings.TrimSpace(p.cfg.IMAPHost)
	if host == "" {
		return nil, fmt.Errorf("%w: imap_host not configured", provider.ErrUnsupported)
	}
	conn, err := p.dial(ctx, host, p.cfg.IMAPPort)
	if err != nil {
		return nil, err
	}

	mode := strings.ToLower(strings.TrimSpace(p.cfg.IMAPTLSMode))
	if mode == "" {
		if p.cfg.IMAPPort == 993 {
			mode = TLSModeTLS
		} else {
			mode = TLSModeSTARTTLS
		}
	}

	if mode == TLSModeTLS {
		tlsConn := tls.Client(conn, p.tlsConfigFor(host))
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("imap tls handshake: %w", err)
		}
		conn = tlsConn
	}

	ic := newIMAPConn(conn, p.cfg.Timeout)
	if err := ic.readGreeting(); err != nil {
		_ = ic.Close()
		return nil, err
	}
	if err := ic.fetchCapabilities(); err != nil {
		_ = ic.Close()
		return nil, err
	}

	if mode == TLSModeSTARTTLS && ic.hasCap("STARTTLS") {
		if _, err := ic.cmd("STARTTLS"); err != nil {
			_ = ic.Close()
			return nil, err
		}
		tlsConn := tls.Client(ic.rawConn, p.tlsConfigFor(host))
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

	method, user, secret, err := p.resolveAuth(ctx)
	if err != nil {
		_ = ic.Close()
		return nil, err
	}
	if method == AuthMethodXOAuth2 {
		ir := buildXOAuth2SASL(user, secret)
		if _, err := ic.cmd("AUTHENTICATE XOAUTH2 " + base64.StdEncoding.EncodeToString([]byte(ir))); err != nil {
			_ = ic.Close()
			return nil, fmt.Errorf("%w: %w", provider.ErrUnauthorized, err)
		}
	} else {
		if _, err := ic.cmd("LOGIN " + quoteIMAPString(user) + " " + quoteIMAPString(secret)); err != nil {
			_ = ic.Close()
			return nil, fmt.Errorf("%w: %w", provider.ErrUnauthorized, err)
		}
	}
	return ic, nil
}

// ListFolders lists IMAP folders with SpecialUse detection and optional counts.
func (p *GenericIMAPSMTPProvider) ListFolders(ctx context.Context, _ provider.ListFoldersRequest) ([]provider.Folder, error) {
	ic, err := p.openIMAP(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = ic.Close() }()

	lines, err := ic.cmd(`LIST "" "*"`)
	if err != nil {
		return nil, err
	}

	folders := make([]provider.Folder, 0, len(lines))
	for _, line := range lines {
		if !strings.HasPrefix(strings.ToUpper(line), "* LIST ") {
			continue
		}
		f, ok := parseIMAPListLine(line)
		if !ok {
			continue
		}
		if st, stErr := ic.status(f.Name); stErr == nil {
			f.TotalCount = st.Messages
			f.UnreadCount = st.Unseen
			f.UIDValidity = st.UIDValidity
		}
		folders = append(folders, f)
	}
	return folders, nil
}

// ListMessages lists message summaries in req.Folder with pagination.
func (p *GenericIMAPSMTPProvider) ListMessages(ctx context.Context, req provider.ListMessagesRequest) (*provider.ListMessagesResult, error) {
	ic, err := p.openIMAP(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = ic.Close() }()

	folder := normalizeIMAPFolder(req.Folder)
	sel, err := ic.selectFolder(folder, "")
	if err != nil {
		return nil, err
	}

	searchQuery := "ALL"
	if q := strings.TrimSpace(req.Query); q != "" {
		searchQuery = "TEXT " + quoteIMAPString(q)
	}
	uids, err := ic.uidSearch(searchQuery)
	if err != nil {
		return nil, err
	}

	total := len(uids)
	if req.SortDesc || req.SortBy == "" {
		slices.Reverse(uids)
	}

	limit := req.Limit
	if limit <= 0 {
		limit = defaultPageSize
	}
	if limit > maxPageSize {
		limit = maxPageSize
	}

	start := max(req.Offset, 0)
	if req.Cursor != "" {
		if cursorUID, parseErr := strconv.ParseUint(req.Cursor, 10, 32); parseErr == nil && cursorUID > 0 {
			for idx, u := range uids {
				if u == uint32(cursorUID) {
					start = idx + 1
					break
				}
			}
		}
	}
	if start >= len(uids) {
		return &provider.ListMessagesResult{
			Messages:    nil,
			Total:       total,
			UIDValidity: sel.UIDValidity,
		}, nil
	}
	end := min(start+limit, len(uids))
	pageUIDs := uids[start:end]

	var nextCursor string
	if end < len(uids) {
		nextCursor = strconv.FormatUint(uint64(pageUIDs[len(pageUIDs)-1]), 10)
	}

	fetched, err := ic.uidFetchHeaders(pageUIDs)
	if err != nil {
		return nil, err
	}

	accountID := p.resolveAccountID(req.LinkedAccountID)
	out := make([]provider.MessageSummary, 0, len(fetched))
	for _, msg := range fetched {
		summary := buildSummaryFromMIME(accountID, folder, msg.UID, sel.UIDValidity, msg.Flags, msg.Size, msg.InternalDate, msg.Raw)
		out = append(out, summary)
	}

	return &provider.ListMessagesResult{
		Messages:    out,
		Total:       total,
		NextCursor:  nextCursor,
		UIDValidity: sel.UIDValidity,
	}, nil
}

// GetMessage fetches and parses a full message by canonical ID.
func (p *GenericIMAPSMTPProvider) GetMessage(ctx context.Context, req provider.GetMessageRequest) (*provider.MessageDetail, error) {
	folder, uid, err := parseIMAPNativeID(req.Folder, req.ID.ProviderNativeID)
	if err != nil {
		return nil, err
	}
	ic, err := p.openIMAP(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = ic.Close() }()

	sel, err := ic.selectFolder(folder, "")
	if err != nil {
		return nil, err
	}
	fetched, err := ic.uidFetchFull(uid)
	if err != nil {
		return nil, err
	}

	accountID := p.resolveAccountID(req.LinkedAccountID, req.ID.LinkedAccountID)
	detail, _ := buildDetailFromMIME(accountID, folder, fetched.UID, sel.UIDValidity, fetched.Flags, fetched.Size, fetched.InternalDate, fetched.Raw)
	return detail, nil
}

// GetAttachment fetches a specific attachment part of a message.
func (p *GenericIMAPSMTPProvider) GetAttachment(ctx context.Context, req provider.GetAttachmentRequest) (*provider.AttachmentContent, error) {
	if strings.TrimSpace(req.PartID) == "" {
		return nil, fmt.Errorf("%w: part_id required", provider.ErrInvalidInput)
	}
	folder, uid, err := parseIMAPNativeID(req.Folder, req.ID.ProviderNativeID)
	if err != nil {
		return nil, err
	}
	ic, err := p.openIMAP(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = ic.Close() }()

	sel, err := ic.selectFolder(folder, "")
	if err != nil {
		return nil, err
	}
	fetched, err := ic.uidFetchFull(uid)
	if err != nil {
		return nil, err
	}

	accountID := p.resolveAccountID(req.LinkedAccountID, req.ID.LinkedAccountID)
	_, attachments := buildDetailFromMIME(accountID, folder, fetched.UID, sel.UIDValidity, fetched.Flags, fetched.Size, fetched.InternalDate, fetched.Raw)
	for _, att := range attachments {
		if att.PartID == req.PartID {
			cp := att
			return &cp, nil
		}
	}
	return nil, provider.ErrNotFound
}

// SetFlags adds and/or removes IMAP flags on the specified messages.
func (p *GenericIMAPSMTPProvider) SetFlags(ctx context.Context, req provider.SetFlagsRequest) error {
	if len(req.IDs) == 0 {
		return nil
	}
	ic, err := p.openIMAP(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = ic.Close() }()

	byFolder, order, err := groupIMAPUIDs(req.Folder, req.IDs)
	if err != nil {
		return err
	}
	for _, folder := range order {
		if _, err := ic.selectFolder(folder, ""); err != nil {
			return err
		}
		uidSet := joinUIDSet(byFolder[folder])
		if len(req.AddFlags) > 0 {
			if _, err := ic.cmd(fmt.Sprintf("UID STORE %s +FLAGS.SILENT (%s)", uidSet, strings.Join(req.AddFlags, " "))); err != nil {
				return err
			}
		}
		if len(req.RemoveFlags) > 0 {
			if _, err := ic.cmd(fmt.Sprintf("UID STORE %s -FLAGS.SILENT (%s)", uidSet, strings.Join(req.RemoveFlags, " "))); err != nil {
				return err
			}
		}
	}
	return nil
}

// MoveMessages moves messages from SourceFolder to DestFolder using UID MOVE
// when available, falling back to UID COPY + STORE \Deleted + EXPUNGE.
func (p *GenericIMAPSMTPProvider) MoveMessages(ctx context.Context, req provider.MoveMessagesRequest) (*provider.MoveMessagesResult, error) {
	if strings.TrimSpace(req.DestFolder) == "" {
		return nil, fmt.Errorf("%w: dest_folder required", provider.ErrInvalidInput)
	}
	if len(req.IDs) == 0 {
		return &provider.MoveMessagesResult{}, nil
	}
	ic, err := p.openIMAP(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = ic.Close() }()

	src := normalizeIMAPFolder(req.SourceFolder)
	if _, err := ic.selectFolder(src, ""); err != nil {
		return nil, err
	}
	uids := make([]uint32, 0, len(req.IDs))
	for _, id := range req.IDs {
		_, uid, parseErr := parseIMAPNativeID(src, id.ProviderNativeID)
		if parseErr != nil {
			return nil, parseErr
		}
		uids = append(uids, uid)
	}
	uidSet := joinUIDSet(uids)
	dest := quoteIMAPString(req.DestFolder)

	var respLines []string
	if ic.hasCap("MOVE") {
		respLines, err = ic.cmd(fmt.Sprintf("UID MOVE %s %s", uidSet, dest))
		if err != nil {
			return nil, err
		}
	} else {
		respLines, err = ic.cmd(fmt.Sprintf("UID COPY %s %s", uidSet, dest))
		if err != nil {
			return nil, err
		}
		if _, err := ic.cmd(fmt.Sprintf(`UID STORE %s +FLAGS.SILENT (\Deleted)`, uidSet)); err != nil {
			return nil, err
		}
		if ic.hasCap("UIDPLUS") {
			_, _ = ic.cmd(fmt.Sprintf("UID EXPUNGE %s", uidSet))
		} else {
			_, _ = ic.cmd("EXPUNGE")
		}
	}

	destValidity, destUIDs := parseCopyUID(respLines)
	accountID := p.resolveAccountID(req.LinkedAccountID)
	moved := make([]provider.CanonicalMessageID, 0, len(destUIDs))
	for _, du := range destUIDs {
		moved = append(moved, provider.CanonicalMessageID{
			LinkedAccountID:  accountID,
			ProviderNativeID: formatIMAPNativeID(req.DestFolder, du),
		})
	}
	return &provider.MoveMessagesResult{
		MovedIDs:               moved,
		DestinationUIDValidity: destValidity,
	}, nil
}

// DeleteMessages marks messages \Deleted and optionally expunges them.
func (p *GenericIMAPSMTPProvider) DeleteMessages(ctx context.Context, req provider.DeleteMessagesRequest) error {
	if len(req.IDs) == 0 {
		return nil
	}
	ic, err := p.openIMAP(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = ic.Close() }()

	byFolder, order, err := groupIMAPUIDs(req.Folder, req.IDs)
	if err != nil {
		return err
	}
	for _, folder := range order {
		if _, err := ic.selectFolder(folder, ""); err != nil {
			return err
		}
		uidSet := joinUIDSet(byFolder[folder])
		if _, err := ic.cmd(fmt.Sprintf(`UID STORE %s +FLAGS.SILENT (\Deleted)`, uidSet)); err != nil {
			return err
		}
		if req.Expunge {
			if ic.hasCap("UIDPLUS") {
				if _, err := ic.cmd(fmt.Sprintf("UID EXPUNGE %s", uidSet)); err != nil {
					return err
				}
			} else {
				if _, err := ic.cmd("EXPUNGE"); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// SendMessage submits outgoing mail directly to the external SMTP server via
// ssrf.NewSafeDialer using PLAIN or XOAUTH2 authentication. Local Postfix is
// never used for external accounts.
func (p *GenericIMAPSMTPProvider) SendMessage(ctx context.Context, req provider.SendMessageRequest) (*provider.SendMessageResult, error) {
	host := strings.TrimSpace(p.cfg.SMTPHost)
	if host == "" {
		return nil, fmt.Errorf("%w: smtp_host not configured", provider.ErrUnsupported)
	}
	if len(req.To) == 0 && len(req.Cc) == 0 && len(req.Bcc) == 0 {
		return nil, fmt.Errorf("%w: at least one recipient required", provider.ErrInvalidInput)
	}

	method, user, secret, err := p.resolveAuth(ctx)
	if err != nil {
		return nil, err
	}

	conn, err := p.dial(ctx, host, p.cfg.SMTPPort)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()

	deadline := time.Now().Add(p.cfg.Timeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetDeadline(deadline)

	mode := strings.ToLower(strings.TrimSpace(p.cfg.SMTPTLSMode))
	if mode == "" {
		if p.cfg.SMTPPort == 465 {
			mode = TLSModeTLS
		} else {
			mode = TLSModeSTARTTLS
		}
	}

	if mode == TLSModeTLS {
		tlsConn := tls.Client(conn, p.tlsConfigFor(host))
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			return nil, fmt.Errorf("smtp tls handshake: %w", err)
		}
		conn = tlsConn
	}

	client, err := smtp.NewClient(conn, host)
	if err != nil {
		return nil, fmt.Errorf("smtp client: %w", err)
	}
	defer func() { _ = client.Close() }()

	if mode == TLSModeSTARTTLS {
		if ok, _ := client.Extension("STARTTLS"); ok {
			if err := client.StartTLS(p.tlsConfigFor(host)); err != nil {
				return nil, fmt.Errorf("smtp starttls: %w", err)
			}
		}
	}

	if method == AuthMethodXOAuth2 {
		if err := client.Auth(&smtpXOAuth2Auth{user: user, token: secret}); err != nil {
			return nil, fmt.Errorf("%w: smtp xoauth2: %w", provider.ErrUnauthorized, err)
		}
	} else {
		if err := client.Auth(smtp.PlainAuth("", user, secret, host)); err != nil {
			return nil, fmt.Errorf("%w: smtp plain: %w", provider.ErrUnauthorized, err)
		}
	}

	from := strings.TrimSpace(req.From)
	if from == "" {
		from = strings.TrimSpace(p.cfg.Email)
	}
	if from == "" {
		from = user
	}
	parsedFrom, err := mail.ParseAddress(from)
	if err != nil || parsedFrom.Address == "" {
		return nil, fmt.Errorf("%w: invalid sender address", provider.ErrInvalidInput)
	}
	if err := client.Mail(parsedFrom.Address); err != nil {
		return nil, fmt.Errorf("smtp MAIL FROM: %w", err)
	}

	rcpts := dedupeRecipients(req.To, req.Cc, req.Bcc)
	for _, rcpt := range rcpts {
		parsedRcpt, err := mail.ParseAddress(rcpt)
		if err != nil || parsedRcpt.Address == "" {
			return nil, fmt.Errorf("%w: invalid recipient %q", provider.ErrInvalidInput, rcpt)
		}
		if err := client.Rcpt(parsedRcpt.Address); err != nil {
			return nil, fmt.Errorf("smtp RCPT TO: %w", err)
		}
	}

	outgoing := webmail.FreezeOutgoing(toWebmailOutgoing(from, req))
	rawMIME := webmail.BuildMIME(from, outgoing)

	w, err := client.Data()
	if err != nil {
		return nil, fmt.Errorf("smtp DATA: %w", err)
	}
	if _, err := io.WriteString(w, rawMIME); err != nil {
		return nil, fmt.Errorf("smtp write DATA: %w", err)
	}
	if err := w.Close(); err != nil {
		return nil, fmt.Errorf("smtp close DATA: %w", err)
	}
	_ = client.Quit()

	return &provider.SendMessageResult{
		MessageID: outgoing.MessageID,
		Raw:       []byte(rawMIME),
	}, nil
}

// SyncState queries current UIDVALIDITY, HIGHESTMODSEQ, and counts for a folder.
func (p *GenericIMAPSMTPProvider) SyncState(ctx context.Context, req provider.SyncStateRequest) (*provider.SyncState, error) {
	ic, err := p.openIMAP(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = ic.Close() }()

	folder := normalizeIMAPFolder(req.Folder)
	st, err := ic.status(folder)
	if err != nil {
		return nil, err
	}
	cur, _ := encodeIMAPCursor(imapSyncCursor{
		UIDValidity:   st.UIDValidity,
		LastUID:       st.UIDNext - 1,
		HighestModSeq: st.HighestModSeq,
	})
	return &provider.SyncState{
		LinkedAccountID: p.resolveAccountID(req.LinkedAccountID),
		Folder:          folder,
		UIDValidity:     st.UIDValidity,
		Cursor:          cur,
		HighestModSeq:   st.HighestModSeq,
		TotalMessages:   st.Messages,
		UnreadMessages:  st.Unseen,
		UpdatedAt:       time.Now().UTC(),
	}, nil
}

// SyncDelta performs incremental synchronization using QRESYNC, CONDSTORE, or
// UIDVALIDITY+UID fallback depending on server capabilities.
func (p *GenericIMAPSMTPProvider) SyncDelta(ctx context.Context, req provider.SyncDeltaRequest) (*provider.SyncDeltaResult, error) {
	ic, err := p.openIMAP(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = ic.Close() }()

	folder := normalizeIMAPFolder(req.Folder)
	accountID := p.resolveAccountID(req.LinkedAccountID)

	var prev imapSyncCursor
	hasPrev := false
	if strings.TrimSpace(req.Cursor) != "" {
		if parsed, err := decodeIMAPCursor(req.Cursor); err == nil {
			prev = parsed
			hasPrev = true
		}
	}

	// Try QRESYNC when we have a prior cursor with UIDValidity and HighestModSeq.
	if hasPrev && prev.UIDValidity > 0 && prev.HighestModSeq > 0 && ic.hasCap("QRESYNC") {
		_, _ = ic.cmd("ENABLE QRESYNC")
		sel, err := ic.selectFolder(folder, fmt.Sprintf("(QRESYNC (%d %d))", prev.UIDValidity, prev.HighestModSeq))
		if err != nil {
			return nil, err
		}
		if sel.UIDValidity == prev.UIDValidity {
			return p.buildQResyncDelta(ic, accountID, folder, prev, sel)
		}
		// UIDVALIDITY changed -> fall through to fresh initial sync.
	}

	// Try CONDSTORE when we have a prior cursor with HighestModSeq.
	if hasPrev && prev.UIDValidity > 0 && prev.HighestModSeq > 0 && ic.hasCap("CONDSTORE") {
		sel, err := ic.selectFolder(folder, "(CONDSTORE)")
		if err != nil {
			return nil, err
		}
		if sel.UIDValidity == prev.UIDValidity {
			return p.buildCondstoreDelta(ic, accountID, folder, prev, sel)
		}
	}

	// Standard SELECT (initial sync, UIDVALIDITY reset, or basic UID > LastUID).
	sel, err := ic.selectFolder(folder, "")
	if err != nil {
		return nil, err
	}

	searchCmd := "ALL"
	if hasPrev && sel.UIDValidity == prev.UIDValidity && prev.LastUID > 0 {
		searchCmd = fmt.Sprintf("UID %d:*", prev.LastUID+1)
	}
	uids, err := ic.uidSearch(searchCmd)
	if err != nil {
		return nil, err
	}
	if hasPrev && sel.UIDValidity == prev.UIDValidity && prev.LastUID > 0 {
		filtered := uids[:0]
		for _, u := range uids {
			if u > prev.LastUID {
				filtered = append(filtered, u)
			}
		}
		uids = filtered
	}

	limit := req.Limit
	hasMore := false
	if limit > 0 && len(uids) > limit {
		uids = uids[:limit]
		hasMore = true
	}

	changes := make([]provider.DeltaChange, 0, len(uids))
	maxUID := prev.LastUID
	if sel.UIDValidity != prev.UIDValidity {
		maxUID = 0
	}
	if len(uids) > 0 {
		fetched, err := ic.uidFetchHeaders(uids)
		if err != nil {
			return nil, err
		}
		for _, msg := range fetched {
			if msg.UID > maxUID {
				maxUID = msg.UID
			}
			summary := buildSummaryFromMIME(accountID, folder, msg.UID, sel.UIDValidity, msg.Flags, msg.Size, msg.InternalDate, msg.Raw)
			changes = append(changes, provider.DeltaChange{
				Kind:    provider.DeltaChangeUpsert,
				ID:      summary.ID,
				Message: &summary,
				Flags:   summary.Flags,
			})
		}
	}

	cur, _ := encodeIMAPCursor(imapSyncCursor{
		UIDValidity:   sel.UIDValidity,
		LastUID:       maxUID,
		HighestModSeq: sel.HighestModSeq,
	})
	return &provider.SyncDeltaResult{
		State: provider.SyncState{
			LinkedAccountID: accountID,
			Folder:          folder,
			UIDValidity:     sel.UIDValidity,
			Cursor:          cur,
			HighestModSeq:   sel.HighestModSeq,
			TotalMessages:   sel.Exists,
			UpdatedAt:       time.Now().UTC(),
		},
		Changes: changes,
		HasMore: hasMore,
	}, nil
}

func (p *GenericIMAPSMTPProvider) buildQResyncDelta(ic *imapConn, accountID int64, folder string, prev imapSyncCursor, sel imapSelectResult) (*provider.SyncDeltaResult, error) {
	changes := make([]provider.DeltaChange, 0, len(sel.VanishedUIDs)+len(sel.FetchedFlags))
	for _, uid := range sel.VanishedUIDs {
		changes = append(changes, provider.DeltaChange{
			Kind: provider.DeltaChangeDelete,
			ID: provider.CanonicalMessageID{
				LinkedAccountID:  accountID,
				ProviderNativeID: formatIMAPNativeID(folder, uid),
			},
		})
	}

	var newUIDs []uint32
	maxUID := prev.LastUID
	for uid, flags := range sel.FetchedFlags {
		if uid > maxUID {
			maxUID = uid
		}
		if uid > prev.LastUID {
			newUIDs = append(newUIDs, uid)
		} else {
			changes = append(changes, provider.DeltaChange{
				Kind: provider.DeltaChangeFlags,
				ID: provider.CanonicalMessageID{
					LinkedAccountID:  accountID,
					ProviderNativeID: formatIMAPNativeID(folder, uid),
				},
				Flags: flags,
			})
		}
	}
	if len(newUIDs) > 0 {
		slices.Sort(newUIDs)
		fetched, err := ic.uidFetchHeaders(newUIDs)
		if err != nil {
			return nil, err
		}
		for _, msg := range fetched {
			summary := buildSummaryFromMIME(accountID, folder, msg.UID, sel.UIDValidity, msg.Flags, msg.Size, msg.InternalDate, msg.Raw)
			changes = append(changes, provider.DeltaChange{
				Kind:    provider.DeltaChangeUpsert,
				ID:      summary.ID,
				Message: &summary,
				Flags:   summary.Flags,
			})
		}
	}

	cur, _ := encodeIMAPCursor(imapSyncCursor{
		UIDValidity:   sel.UIDValidity,
		LastUID:       maxUID,
		HighestModSeq: max(sel.HighestModSeq, prev.HighestModSeq),
	})
	return &provider.SyncDeltaResult{
		State: provider.SyncState{
			LinkedAccountID: accountID,
			Folder:          folder,
			UIDValidity:     sel.UIDValidity,
			Cursor:          cur,
			HighestModSeq:   max(sel.HighestModSeq, prev.HighestModSeq),
			TotalMessages:   sel.Exists,
			UpdatedAt:       time.Now().UTC(),
		},
		Changes: changes,
	}, nil
}

func (p *GenericIMAPSMTPProvider) buildCondstoreDelta(ic *imapConn, accountID int64, folder string, prev imapSyncCursor, sel imapSelectResult) (*provider.SyncDeltaResult, error) {
	lines, err := ic.cmd(fmt.Sprintf("UID FETCH 1:* (UID FLAGS) (CHANGEDSINCE %d)", prev.HighestModSeq))
	if err != nil {
		return nil, err
	}
	fetchedFlags := parseFetchUIDFlags(lines)
	changes := make([]provider.DeltaChange, 0, len(fetchedFlags))
	var newUIDs []uint32
	maxUID := prev.LastUID
	for uid, flags := range fetchedFlags {
		if uid > maxUID {
			maxUID = uid
		}
		if uid > prev.LastUID {
			newUIDs = append(newUIDs, uid)
		} else {
			changes = append(changes, provider.DeltaChange{
				Kind: provider.DeltaChangeFlags,
				ID: provider.CanonicalMessageID{
					LinkedAccountID:  accountID,
					ProviderNativeID: formatIMAPNativeID(folder, uid),
				},
				Flags: flags,
			})
		}
	}
	if len(newUIDs) > 0 {
		slices.Sort(newUIDs)
		fetched, err := ic.uidFetchHeaders(newUIDs)
		if err != nil {
			return nil, err
		}
		for _, msg := range fetched {
			summary := buildSummaryFromMIME(accountID, folder, msg.UID, sel.UIDValidity, msg.Flags, msg.Size, msg.InternalDate, msg.Raw)
			changes = append(changes, provider.DeltaChange{
				Kind:    provider.DeltaChangeUpsert,
				ID:      summary.ID,
				Message: &summary,
				Flags:   summary.Flags,
			})
		}
	}
	cur, _ := encodeIMAPCursor(imapSyncCursor{
		UIDValidity:   sel.UIDValidity,
		LastUID:       maxUID,
		HighestModSeq: max(sel.HighestModSeq, prev.HighestModSeq),
	})
	return &provider.SyncDeltaResult{
		State: provider.SyncState{
			LinkedAccountID: accountID,
			Folder:          folder,
			UIDValidity:     sel.UIDValidity,
			Cursor:          cur,
			HighestModSeq:   max(sel.HighestModSeq, prev.HighestModSeq),
			TotalMessages:   sel.Exists,
			UpdatedAt:       time.Now().UTC(),
		},
		Changes: changes,
	}, nil
}

func (p *GenericIMAPSMTPProvider) resolveAccountID(ids ...int64) int64 {
	for _, id := range ids {
		if id > 0 {
			return id
		}
	}
	return p.cfg.LinkedAccountID
}

// --- IMAP Wire Client ---

type imapSyncCursor struct {
	UIDValidity   uint32 `json:"uid_validity"`
	LastUID       uint32 `json:"last_uid"`
	HighestModSeq uint64 `json:"highest_modseq"`
}

func encodeIMAPCursor(c imapSyncCursor) (string, error) {
	b, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func decodeIMAPCursor(s string) (imapSyncCursor, error) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil {
		return imapSyncCursor{}, err
	}
	var c imapSyncCursor
	if err := json.Unmarshal(raw, &c); err != nil {
		return imapSyncCursor{}, err
	}
	return c, nil
}

type imapConn struct {
	rawConn net.Conn
	r       *bufio.Reader
	timeout time.Duration
	tagSeq  int
	caps    map[string]struct{}
}

func newIMAPConn(conn net.Conn, timeout time.Duration) *imapConn {
	return &imapConn{
		rawConn: conn,
		r:       bufio.NewReader(conn),
		timeout: timeout,
		caps:    make(map[string]struct{}),
	}
}

func (c *imapConn) resetConn(conn net.Conn) {
	c.rawConn = conn
	c.r = bufio.NewReader(conn)
}

func (c *imapConn) Close() error {
	if c.rawConn != nil {
		return c.rawConn.Close()
	}
	return nil
}

func (c *imapConn) hasCap(name string) bool {
	_, ok := c.caps[strings.ToUpper(name)]
	return ok
}

func (c *imapConn) readLine() (string, error) {
	_ = c.rawConn.SetReadDeadline(time.Now().Add(c.timeout))
	line, err := c.r.ReadString('\n')
	if err != nil {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func (c *imapConn) readGreeting() error {
	line, err := c.readLine()
	if err != nil {
		return fmt.Errorf("imap greeting: %w", err)
	}
	if !strings.HasPrefix(line, "* OK") && !strings.HasPrefix(line, "* PREAUTH") {
		return fmt.Errorf("imap unexpected greeting: %s", line)
	}
	c.parseCapsFromLine(line)
	return nil
}

func (c *imapConn) fetchCapabilities() error {
	lines, err := c.cmd("CAPABILITY")
	if err != nil {
		return err
	}
	for _, l := range lines {
		c.parseCapsFromLine(l)
	}
	return nil
}

func (c *imapConn) parseCapsFromLine(line string) {
	upper := strings.ToUpper(line)
	if idx := strings.Index(upper, "[CAPABILITY "); idx >= 0 {
		rest := upper[idx+len("[CAPABILITY "):]
		if end := strings.IndexByte(rest, ']'); end >= 0 {
			for _, tok := range strings.Fields(rest[:end]) {
				c.caps[tok] = struct{}{}
			}
		}
	}
	if strings.HasPrefix(upper, "* CAPABILITY ") {
		for _, tok := range strings.Fields(upper[len("* CAPABILITY "):]) {
			c.caps[tok] = struct{}{}
		}
	}
}

func (c *imapConn) cmd(command string) ([]string, error) {
	c.tagSeq++
	tag := fmt.Sprintf("A%04d", c.tagSeq)
	_ = c.rawConn.SetWriteDeadline(time.Now().Add(c.timeout))
	if _, err := io.WriteString(c.rawConn, tag+" "+command+"\r\n"); err != nil {
		return nil, fmt.Errorf("imap write %s: %w", command, err)
	}

	var lines []string
	for {
		line, err := c.readLine()
		if err != nil {
			return nil, fmt.Errorf("imap read %s: %w", command, err)
		}
		if strings.HasPrefix(line, tag+" ") {
			rest := strings.TrimSpace(line[len(tag)+1:])
			upper := strings.ToUpper(rest)
			if strings.HasPrefix(upper, "OK") {
				c.parseCapsFromLine(line)
				return lines, nil
			}
			return lines, fmt.Errorf("imap command %s failed: %s", tag, rest)
		}
		lines = append(lines, line)
		// If the line ends with a literal size {N}, read N bytes + trailing line.
		if litLen, ok := parseTrailingLiteralSize(line); ok {
			buf := make([]byte, litLen)
			_ = c.rawConn.SetReadDeadline(time.Now().Add(c.timeout))
			if _, err := io.ReadFull(c.r, buf); err != nil {
				return nil, fmt.Errorf("imap literal read: %w", err)
			}
			lines = append(lines, string(buf))
			tail, err := c.readLine()
			if err != nil {
				return nil, fmt.Errorf("imap literal tail: %w", err)
			}
			if tail != "" {
				lines = append(lines, tail)
			}
		}
	}
}

type imapStatusResult struct {
	UIDValidity   uint32
	UIDNext       uint32
	Messages      int
	Unseen        int
	HighestModSeq uint64
}

func (c *imapConn) status(folder string) (imapStatusResult, error) {
	items := "UIDVALIDITY UIDNEXT MESSAGES UNSEEN"
	if c.hasCap("CONDSTORE") || c.hasCap("QRESYNC") {
		items += " HIGHESTMODSEQ"
	}
	lines, err := c.cmd(fmt.Sprintf("STATUS %s (%s)", quoteIMAPString(folder), items))
	if err != nil {
		return imapStatusResult{}, err
	}
	var out imapStatusResult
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
			case "HIGHESTMODSEQ":
				out.HighestModSeq = v
			}
		}
	}
	return out, nil
}

type imapSelectResult struct {
	UIDValidity   uint32
	HighestModSeq uint64
	Exists        int
	VanishedUIDs  []uint32
	FetchedFlags  map[uint32][]string
}

func (c *imapConn) selectFolder(folder, extraParam string) (imapSelectResult, error) {
	cmd := "SELECT " + quoteIMAPString(folder)
	if extraParam != "" {
		cmd += " " + extraParam
	}
	lines, err := c.cmd(cmd)
	if err != nil {
		return imapSelectResult{}, err
	}
	res := imapSelectResult{
		FetchedFlags: make(map[uint32][]string),
	}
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
		if idx := strings.Index(upper, "[HIGHESTMODSEQ "); idx >= 0 {
			rest := upper[idx+len("[HIGHESTMODSEQ "):]
			if end := strings.IndexByte(rest, ']'); end >= 0 {
				res.HighestModSeq, _ = strconv.ParseUint(strings.TrimSpace(rest[:end]), 10, 64)
			}
		}
		if strings.HasPrefix(upper, "* VANISHED ") {
			res.VanishedUIDs = append(res.VanishedUIDs, parseVanishedLine(line)...)
		}
		if strings.Contains(upper, " FETCH (") {
			for uid, flags := range parseFetchUIDFlags([]string{line}) {
				res.FetchedFlags[uid] = flags
			}
		}
	}
	return res, nil
}

func (c *imapConn) uidSearch(criteria string) ([]uint32, error) {
	lines, err := c.cmd("UID SEARCH " + criteria)
	if err != nil {
		return nil, err
	}
	var uids []uint32
	for _, line := range lines {
		upper := strings.ToUpper(line)
		if !strings.HasPrefix(upper, "* SEARCH") {
			continue
		}
		for _, tok := range strings.Fields(line[len("* SEARCH"):]) {
			if v, err := strconv.ParseUint(tok, 10, 32); err == nil && v > 0 {
				uids = append(uids, uint32(v))
			}
		}
	}
	return uids, nil
}

type imapFetchedMessage struct {
	UID          uint32
	Flags        []string
	Size         int64
	InternalDate *time.Time
	Raw          []byte
}

func (c *imapConn) uidFetchHeaders(uids []uint32) ([]imapFetchedMessage, error) {
	if len(uids) == 0 {
		return nil, nil
	}
	lines, err := c.cmd(fmt.Sprintf("UID FETCH %s (UID FLAGS INTERNALDATE RFC822.SIZE BODY.PEEK[HEADER])", joinUIDSet(uids)))
	if err != nil {
		return nil, err
	}
	return parseFetchMessages(lines), nil
}

func (c *imapConn) uidFetchFull(uid uint32) (*imapFetchedMessage, error) {
	lines, err := c.cmd(fmt.Sprintf("UID FETCH %d (UID FLAGS INTERNALDATE RFC822.SIZE BODY.PEEK[])", uid))
	if err != nil {
		return nil, err
	}
	msgs := parseFetchMessages(lines)
	if len(msgs) == 0 {
		return nil, provider.ErrNotFound
	}
	return &msgs[0], nil
}

// --- IMAP Response Parsing Helpers ---

func parseTrailingLiteralSize(line string) (int, bool) {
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

func parseIMAPListLine(line string) (provider.Folder, bool) {
	// * LIST (\HasNoChildren \Sent) "/" "Sent"
	rest := strings.TrimSpace(line[len("* LIST "):])
	if !strings.HasPrefix(rest, "(") {
		return provider.Folder{}, false
	}
	closeIdx := strings.IndexByte(rest, ')')
	if closeIdx < 0 {
		return provider.Folder{}, false
	}
	flags := strings.Fields(rest[1:closeIdx])
	after := strings.TrimSpace(rest[closeIdx+1:])
	delim, after, ok := readIMAPToken(after)
	if !ok {
		return provider.Folder{}, false
	}
	if strings.EqualFold(delim, "NIL") {
		delim = ""
	}
	name, _, ok := readIMAPToken(after)
	if !ok || name == "" {
		return provider.Folder{}, false
	}
	return provider.Folder{
		ID:         name,
		Name:       name,
		Delimiter:  delim,
		Flags:      flags,
		SpecialUse: detectSpecialUseFromFlags(name, flags),
	}, true
}

func readIMAPToken(s string) (token string, rest string, ok bool) {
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

func parseVanishedLine(line string) []uint32 {
	rest := strings.TrimSpace(line[len("* VANISHED "):])
	if strings.HasPrefix(strings.ToUpper(rest), "(EARLIER)") {
		rest = strings.TrimSpace(rest[len("(EARLIER)"):])
	}
	return expandUIDSet(rest)
}

func expandUIDSet(set string) []uint32 {
	var out []uint32
	for _, part := range strings.Split(strings.TrimSpace(set), ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if a, b, ok := strings.Cut(part, ":"); ok {
			start, err1 := strconv.ParseUint(a, 10, 32)
			end, err2 := strconv.ParseUint(b, 10, 32)
			if err1 == nil && err2 == nil && start > 0 && end >= start && end-start <= 10000 {
				for u := start; u <= end; u++ {
					if u <= math.MaxUint32 {
						out = append(out, uint32(u))
					}
				}
			}
			continue
		}
		if v, err := strconv.ParseUint(part, 10, 32); err == nil && v > 0 && v <= math.MaxUint32 {
			out = append(out, uint32(v))
		}
	}
	return out
}

func parseFetchUIDFlags(lines []string) map[uint32][]string {
	out := make(map[uint32][]string)
	for _, line := range lines {
		upper := strings.ToUpper(line)
		if !strings.Contains(upper, " FETCH (") {
			continue
		}
		uid := extractFetchUint32(line, "UID ")
		if uid == 0 {
			continue
		}
		flags := extractFetchFlags(line)
		out[uid] = flags
	}
	return out
}

func parseFetchMessages(lines []string) []imapFetchedMessage {
	var out []imapFetchedMessage
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		upper := strings.ToUpper(line)
		if !strings.HasPrefix(upper, "* ") || !strings.Contains(upper, " FETCH (") {
			continue
		}
		msg := imapFetchedMessage{
			UID:   extractFetchUint32(line, "UID "),
			Flags: extractFetchFlags(line),
			Size:  int64(extractFetchUint32(line, "RFC822.SIZE ")),
		}
		if dt := extractFetchQuoted(line, "INTERNALDATE "); dt != "" {
			if parsed, err := time.Parse("02-Jan-2006 15:04:05 -0700", dt); err == nil {
				msg.InternalDate = &parsed
			}
		}
		if _, hasLit := parseTrailingLiteralSize(line); hasLit && i+1 < len(lines) {
			msg.Raw = []byte(lines[i+1])
			i++
		}
		if msg.UID > 0 {
			out = append(out, msg)
		}
	}
	return out
}

func extractFetchUint32(line, key string) uint32 {
	upper := strings.ToUpper(line)
	idx := strings.Index(upper, key)
	if idx < 0 {
		return 0
	}
	rest := line[idx+len(key):]
	end := strings.IndexAny(rest, " )")
	if end >= 0 {
		rest = rest[:end]
	}
	v, _ := strconv.ParseUint(strings.TrimSpace(rest), 10, 32)
	return uint32(v)
}

func extractFetchFlags(line string) []string {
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

func extractFetchQuoted(line, key string) string {
	upper := strings.ToUpper(line)
	idx := strings.Index(upper, key)
	if idx < 0 {
		return ""
	}
	rest := strings.TrimSpace(line[idx+len(key):])
	tok, _, ok := readIMAPToken(rest)
	if !ok {
		return ""
	}
	return tok
}

func parseCopyUID(lines []string) (uint32, []uint32) {
	for _, line := range lines {
		upper := strings.ToUpper(line)
		idx := strings.Index(upper, "[COPYUID ")
		if idx < 0 {
			continue
		}
		rest := line[idx+len("[COPYUID "):]
		end := strings.IndexByte(rest, ']')
		if end < 0 {
			continue
		}
		parts := strings.Fields(rest[:end])
		if len(parts) < 3 {
			continue
		}
		validity, _ := strconv.ParseUint(parts[0], 10, 32)
		return uint32(validity), expandUIDSet(parts[2])
	}
	return 0, nil
}

// --- Shared MIME & Address Helpers ---

func quoteIMAPString(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return `"` + s + `"`
}

func normalizeIMAPFolder(folder string) string {
	if strings.TrimSpace(folder) == "" {
		return "INBOX"
	}
	return strings.TrimSpace(folder)
}

func formatIMAPNativeID(folder string, uid uint32) string {
	return normalizeIMAPFolder(folder) + ":" + strconv.FormatUint(uint64(uid), 10)
}

func parseIMAPNativeID(defaultFolder, nativeID string) (string, uint32, error) {
	raw := strings.TrimSpace(nativeID)
	if raw == "" {
		return "", 0, fmt.Errorf("%w: provider_native_id required", provider.ErrInvalidInput)
	}
	folder := normalizeIMAPFolder(defaultFolder)
	if idx := strings.LastIndex(raw, ":"); idx > 0 && idx < len(raw)-1 {
		if parsed, err := strconv.ParseUint(raw[idx+1:], 10, 32); err == nil && parsed > 0 {
			if strings.TrimSpace(defaultFolder) == "" {
				folder = raw[:idx]
			}
			return folder, uint32(parsed), nil
		}
	}
	parsed, err := strconv.ParseUint(raw, 10, 32)
	if err != nil || parsed == 0 {
		return "", 0, fmt.Errorf("%w: invalid provider_native_id %q", provider.ErrInvalidInput, nativeID)
	}
	return folder, uint32(parsed), nil
}

func groupIMAPUIDs(defaultFolder string, ids []provider.CanonicalMessageID) (map[string][]uint32, []string, error) {
	byFolder := make(map[string][]uint32)
	var order []string
	for _, id := range ids {
		folder, uid, err := parseIMAPNativeID(defaultFolder, id.ProviderNativeID)
		if err != nil {
			return nil, nil, err
		}
		if _, ok := byFolder[folder]; !ok {
			order = append(order, folder)
		}
		byFolder[folder] = append(byFolder[folder], uid)
	}
	return byFolder, order, nil
}

func joinUIDSet(uids []uint32) string {
	parts := make([]string, len(uids))
	for i, u := range uids {
		parts[i] = strconv.FormatUint(uint64(u), 10)
	}
	return strings.Join(parts, ",")
}

func detectSpecialUseFromFlags(name string, flags []string) string {
	for _, f := range flags {
		switch strings.ToLower(f) {
		case `\inbox`:
			return `\Inbox`
		case `\sent`:
			return `\Sent`
		case `\drafts`:
			return `\Drafts`
		case `\trash`:
			return `\Trash`
		case `\junk`:
			return `\Junk`
		case `\archive`:
			return `\Archive`
		}
	}
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "inbox":
		return `\Inbox`
	case "sent", "sent items", "sent messages":
		return `\Sent`
	case "drafts":
		return `\Drafts`
	case "trash", "deleted items", "bin":
		return `\Trash`
	case "junk", "spam", "junk email":
		return `\Junk`
	case "archive":
		return `\Archive`
	}
	return ""
}

func hasFlagFold(flags []string, target string) bool {
	for _, f := range flags {
		if strings.EqualFold(f, target) {
			return true
		}
	}
	return false
}

func decodeMIMEHeader(raw string) string {
	dec := mime.WordDecoder{}
	out, err := dec.DecodeHeader(raw)
	if err != nil {
		return raw
	}
	return out
}

func parseAddressListHeader(raw string) []provider.Address {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	list, err := mail.ParseAddressList(raw)
	if err != nil {
		return nil
	}
	out := make([]provider.Address, 0, len(list))
	for _, a := range list {
		out = append(out, provider.Address{
			Name:  decodeMIMEHeader(a.Name),
			Email: a.Address,
		})
	}
	return out
}

func buildSummaryFromMIME(accountID int64, folder string, uid, uidValidity uint32, flags []string, size int64, internalDate *time.Time, raw []byte) provider.MessageSummary {
	summary := provider.MessageSummary{
		ID: provider.CanonicalMessageID{
			LinkedAccountID:  accountID,
			ProviderNativeID: formatIMAPNativeID(folder, uid),
		},
		FolderLabels: []string{folder},
		Flags:        append([]string(nil), flags...),
		Read:         hasFlagFold(flags, `\Seen`),
		Starred:      hasFlagFold(flags, `\Flagged`),
		SizeBytes:    size,
		InternalDate: internalDate,
		UIDValidity:  uidValidity,
	}
	if len(raw) == 0 {
		return summary
	}
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return summary
	}
	summary.Subject = decodeMIMEHeader(msg.Header.Get("Subject"))
	summary.From = parseAddressListHeader(msg.Header.Get("From"))
	summary.To = parseAddressListHeader(msg.Header.Get("To"))
	summary.MessageID = strings.TrimSpace(msg.Header.Get("Message-Id"))
	summary.InReplyTo = strings.TrimSpace(msg.Header.Get("In-Reply-To"))
	if d, err := msg.Header.Date(); err == nil {
		summary.Date = &d
	}
	return summary
}

func buildDetailFromMIME(accountID int64, folder string, uid, uidValidity uint32, flags []string, size int64, internalDate *time.Time, raw []byte) (*provider.MessageDetail, []provider.AttachmentContent) {
	summary := buildSummaryFromMIME(accountID, folder, uid, uidValidity, flags, size, internalDate, raw)
	detail := &provider.MessageDetail{MessageSummary: summary}
	if len(raw) == 0 {
		return detail, nil
	}
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return detail, nil
	}
	detail.Cc = parseAddressListHeader(msg.Header.Get("Cc"))
	detail.Bcc = parseAddressListHeader(msg.Header.Get("Bcc"))
	detail.ReplyTo = parseAddressListHeader(msg.Header.Get("Reply-To"))

	var attachments []provider.AttachmentContent
	partSeq := 0
	walkMIMEPart(textproto.MIMEHeader(msg.Header), msg.Body, &detail.TextBody, &detail.HTMLBody, &attachments, &partSeq)
	for _, att := range attachments {
		detail.Attachments = append(detail.Attachments, att.AttachmentMeta)
	}
	detail.HasAttachments = len(detail.Attachments) > 0
	if detail.Snippet == "" && detail.TextBody != "" {
		detail.Snippet = truncateSnippet(detail.TextBody, 160)
	}
	return detail, attachments
}

func walkMIMEPart(hdr textproto.MIMEHeader, body io.Reader, textOut, htmlOut *string, attachments *[]provider.AttachmentContent, seq *int) {
	ct := hdr.Get("Content-Type")
	if ct == "" {
		ct = "text/plain"
	}
	mediaType, params, err := mime.ParseMediaType(ct)
	if err != nil {
		mediaType = "application/octet-stream"
	}
	mediaType = strings.ToLower(mediaType)

	if strings.HasPrefix(mediaType, "multipart/") && params["boundary"] != "" {
		mr := multipart.NewReader(body, params["boundary"])
		for {
			part, err := mr.NextPart()
			if err != nil {
				break
			}
			walkMIMEPart(part.Header, part, textOut, htmlOut, attachments, seq)
			_ = part.Close()
		}
		return
	}

	rawBytes, err := decodeTransferEncoding(hdr.Get("Content-Transfer-Encoding"), body)
	if err != nil {
		return
	}

	disp, dispParams, _ := mime.ParseMediaType(hdr.Get("Content-Disposition"))
	filename := decodeMIMEHeader(dispParams["filename"])
	if filename == "" {
		filename = decodeMIMEHeader(params["name"])
	}
	isAttachment := strings.EqualFold(disp, "attachment") || filename != ""

	if !isAttachment && mediaType == "text/plain" && *textOut == "" {
		*textOut = string(rawBytes)
		return
	}
	if !isAttachment && mediaType == "text/html" && *htmlOut == "" {
		*htmlOut = string(rawBytes)
		return
	}

	*seq++
	cid := strings.Trim(hdr.Get("Content-Id"), "<> ")
	*attachments = append(*attachments, provider.AttachmentContent{
		AttachmentMeta: provider.AttachmentMeta{
			PartID:      strconv.Itoa(*seq),
			Filename:    filename,
			ContentType: mediaType,
			SizeBytes:   int64(len(rawBytes)),
			ContentID:   cid,
			Inline:      strings.EqualFold(disp, "inline") || cid != "",
		},
		Data: rawBytes,
	})
}

func decodeTransferEncoding(cte string, r io.Reader) ([]byte, error) {
	switch strings.ToLower(strings.TrimSpace(cte)) {
	case "base64":
		return io.ReadAll(base64.NewDecoder(base64.StdEncoding, r))
	case "quoted-printable":
		return io.ReadAll(quotedprintable.NewReader(r))
	default:
		return io.ReadAll(r)
	}
}

func truncateSnippet(s string, maxLen int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen]
}

func toWebmailOutgoing(from string, req provider.SendMessageRequest) webmail.Outgoing {
	atts := make([]webmail.OutgoingAttachment, 0, len(req.Attachments))
	for _, a := range req.Attachments {
		atts = append(atts, webmail.OutgoingAttachment{
			ContentID:   a.ContentID,
			Inline:      a.Inline,
			Filename:    a.Filename,
			ContentType: a.ContentType,
			Content:     a.Content,
		})
	}
	return webmail.Outgoing{
		From:        from,
		ReplyTo:     req.ReplyTo,
		To:          req.To,
		Cc:          req.Cc,
		Bcc:         req.Bcc,
		Subject:     req.Subject,
		Text:        req.TextBody,
		HTML:        req.HTMLBody,
		InReplyTo:   req.InReplyTo,
		References:  req.References,
		Attachments: atts,
	}
}

func dedupeRecipients(lists ...[]string) []string {
	seen := make(map[string]struct{})
	var out []string
	for _, list := range lists {
		for _, item := range list {
			trimmed := strings.TrimSpace(item)
			if trimmed == "" {
				continue
			}
			key := strings.ToLower(trimmed)
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, trimmed)
		}
	}
	return out
}

// --- SMTP XOAUTH2 SASL ---

func buildXOAuth2SASL(user, token string) string {
	return "user=" + user + "\x01auth=Bearer " + token + "\x01\x01"
}

type smtpXOAuth2Auth struct {
	user  string
	token string
}

func (a *smtpXOAuth2Auth) Start(_ *smtp.ServerInfo) (string, []byte, error) {
	return "XOAUTH2", []byte(buildXOAuth2SASL(a.user, a.token)), nil
}

func (a *smtpXOAuth2Auth) Next(fromServer []byte, more bool) ([]byte, error) {
	if more {
		return nil, fmt.Errorf("smtp xoauth2 challenge failed: %s", strings.TrimSpace(string(fromServer)))
	}
	return nil, nil
}
