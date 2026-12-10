// Command urmail-milter is the outbound DKIM signing milter service
// (compose urmail-signer profile, command ["urmail-milter", "sign"]).
//
// It listens on the endpoint Postfix's rendered smtpd_milters chain
// references (default inet 0.0.0.0:12301, published to the host loopback
// by the compose service so the host-network Postfix reaches it), signs
// authenticated local submissions whose From-domain has a provisioned key
// in the OpenDKIM-compatible key directory, and passes everything else
// through unsigned (the chain's milter_default_action=accept stays the
// degrade posture).
//
// Subcommands:
//
//	sign        run the signing milter (default behavior of the compose
//	            service; required for the signer profile)
//	healthcheck compose HEALTHCHECK probe: SMFIC_OPTNEG handshake against
//	            the loopback form of URMAIL_MILTER_LISTEN, exit 0 on a
//	            valid OPTNEG reply, 1 otherwise
//
// Environment:
//
//	URMAIL_MILTER_LISTEN   listen address (default 0.0.0.0:12301)
//	URMAIL_DKIM_KEY_DIR    OpenDKIM-compatible key directory
//	                       (<dir>/<domain>/<selector>.private; required)
//	URMAIL_DKIM_SELECTOR   selector, default "mail" (matches the existing
//	                       mail._domainkey DNS records — no DNS change)
package main

import (
	"context"
	"fmt"
	"net"
	"net/mail"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/bushixiucai/urmail/internal/dkimsign"
	"github.com/bushixiucai/urmail/internal/mail/frombind"
	"github.com/bushixiucai/urmail/internal/mailspam"
)

type signHandler struct {
	store          *dkimsign.Store
	senderLoginMap string
	hooks          PluginHookInvoker
}

// Decide signs AUTHENTICATED LOCAL submissions only: the submission must
// carry a SASL identity (587/465 after AUTH) or originate from the host
// loopback (SMFIC_CONNECT address / {client_addr} macro — local
// injection). The global smtpd_milters chain also covers port 25, where an
// external attacker can forge From: user@example.com — signing that would
// put OUR key under an attacker-controlled identity (QA wiring-fix-2 item
// 1). Unkeyed domains, foreign senders, unauthenticated external mail and
// truncated messages all pass through unsigned.
func (h *signHandler) Decide(ctx context.Context, req mailspam.VerdictRequest) mailspam.VerdictResponse {
	if req.PeerAddr != "" && !isTrustedMilterPeer(req.PeerAddr) {
		return mailspam.VerdictResponse{}
	}
	if req.SASLUser == "" && !isLoopbackClient(req.ClientAddr) {
		return mailspam.VerdictResponse{}
	}
	if req.FullBodyIncomplete || req.HeadersIncomplete {
		// Truncated capture cannot produce a verifiable signature.
		return mailspam.VerdictResponse{}
	}
	var fromHeaders []string
	for _, header := range req.Headers {
		if strings.EqualFold(header.Name, "From") {
			fromHeaders = append(fromHeaders, header.Value)
		}
	}
	if len(fromHeaders) != 1 {
		return mailspam.VerdictResponse{}
	}
	from := fromHeaders[0]
	if req.SASLUser != "" && h.senderLoginMap != "" {
		if reject, _ := (frombind.MapFileAuthorizer{Path: h.senderLoginMap}).Authorize(req.SASLUser, fromHeaders); reject {
			return mailspam.VerdictResponse{}
		}
	}
	address, err := mail.ParseAddress(strings.TrimPrefix(from, " "))
	if err != nil {
		return mailspam.VerdictResponse{}
	}
	at := strings.LastIndex(address.Address, "@")
	if at <= 0 {
		return mailspam.VerdictResponse{}
	}
	domain := strings.ToLower(address.Address[at+1:])
	var hookInsertHeaders [][2]string
	var hookDeleteHeaders []string
	if h.hooks != nil {
		hookResp, hookErr := h.hooks.InvokeHook(ctx, "smtp.submission@1", buildHookRequest("smtp.submission@1", domain, req))
		if hookErr != nil {
			// Decision D6: defer (451, the client retries) when the plugin host last
			// reported an approved security_critical fail-closed hook for this
			// stage; otherwise fail open.
			if fc, ok := h.hooks.(stageFailClosedReporter); ok && fc.FailClosed("smtp.submission@1") {
				fmt.Fprintf(os.Stderr, "urmail-milter: submission hook failed (fail-closed, deferring): %v\n", hookErr)
				return mailspam.VerdictResponse{TempFail: true, TempFailReason: deferOnHostFailureReason}
			}
			fmt.Fprintf(os.Stderr, "urmail-milter: submission hook failed (fail-open): %v\n", hookErr)
		} else {
			switch strings.ToLower(strings.TrimSpace(hookResp.Action)) {
			case "defer":
				return mailspam.VerdictResponse{TempFail: true, TempFailReason: hookResp.Reason}
			case "reject":
				return mailspam.VerdictResponse{Reject: true, RejectReason: hookResp.Reason}
			}
			req.Headers, hookInsertHeaders, hookDeleteHeaders = applyHeaderMutations(req.Headers, hookResp.AddHeaders, hookResp.SetHeaders)
		}
	}
	key, selector, ok, err := h.store.KeyAndSelectorFor(domain)
	if err != nil {
		fmt.Fprintf(os.Stderr, "urmail-milter: load key for %s: %v\n", domain, err)
		return mailspam.VerdictResponse{
			InsertHeaders: hookInsertHeaders,
			DeleteHeaders: hookDeleteHeaders,
		}
	}
	if !ok {
		return mailspam.VerdictResponse{
			InsertHeaders: hookInsertHeaders,
			DeleteHeaders: hookDeleteHeaders,
		}
	}
	message := append(append([]byte{}, headersBytes(req.Headers)...), req.FullBody...)
	if !strings.HasSuffix(string(message), "\r\n") {
		message = append(message, '\r', '\n')
	}
	value, err := dkimsign.SignHeader(message, key, domain, selector)
	if err != nil {
		// Signing failure degrades to unsigned delivery: never block mail
		// on the signer's own errors (the chain default is accept).
		return mailspam.VerdictResponse{
			InsertHeaders: hookInsertHeaders,
			DeleteHeaders: hookDeleteHeaders,
		}
	}
	insertHeaders := make([][2]string, 0, 1+len(hookInsertHeaders))
	insertHeaders = append(insertHeaders, [2]string{"DKIM-Signature", value})
	insertHeaders = append(insertHeaders, hookInsertHeaders...)
	return mailspam.VerdictResponse{
		InsertHeaders: insertHeaders,
		DeleteHeaders: hookDeleteHeaders,
	}
}

// headersBytes reassembles the milter header block in received order.
func headersBytes(headers []mailspam.Header) []byte {
	var out []byte
	for _, h := range headers {
		out = append(out, h.Name...)
		out = append(out, ':')
		if !strings.HasPrefix(h.Value, " ") {
			out = append(out, ' ')
		}
		out = append(out, h.Value...)
		out = append(out, '\r', '\n')
	}
	out = append(out, '\r', '\n')
	return out
}

// isTrustedMilterPeer accepts loopback and private-network (Docker bridge) peers.
func isTrustedMilterPeer(addr string) bool {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return false
	}
	if host, _, err := net.SplitHostPort(addr); err == nil {
		addr = host
	}
	ip := net.ParseIP(strings.Trim(addr, "[]"))
	return ip != nil && (ip.IsLoopback() || ip.IsPrivate())
}

// isLoopbackClient accepts the loopback {client_addr} forms Postfix macro
// expansion produces.
func isLoopbackClient(addr string) bool {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return false
	}
	if host, _, err := net.SplitHostPort(addr); err == nil {
		addr = host
	}
	ip := net.ParseIP(strings.Trim(addr, "[]"))
	return ip != nil && ip.IsLoopback()
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: urmail-milter sign|inbound|healthcheck")
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "sign":
		err = runSign()
	case "inbound":
		err = runInbound()
	case "healthcheck":
		err = runHealthcheck(os.Getenv("URMAIL_MILTER_LISTEN"))
	case "spam":
		// Machine-verifiable mutual exclusion at the startup entry: the
		// standalone spam milter must never run while the receive-auth
		// capture (URMAIL_RECEIVE_AUTH_MILTER_LISTEN) claims the shared
		// loopback slot; with the key unset the standalone subcommand is
		// still not available in this build (the verdict/capture milter is
		// embedded in urmaild). Either way the container refuses to start
		// instead of binding a retired endpoint.
		err = spamProfileGuardError(os.Getenv("URMAIL_RECEIVE_AUTH_MILTER_LISTEN"))
	default:
		err = fmt.Errorf("unknown subcommand %q (want sign|inbound|healthcheck)", os.Args[1])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "urmail-milter:", err)
		os.Exit(1)
	}
}

// runSign runs the DKIM signing milter until SIGTERM/SIGINT.
func runSign() error {
	listen := os.Getenv("URMAIL_MILTER_LISTEN")
	if listen == "" {
		listen = "127.0.0.1:12301"
	}
	selector := os.Getenv("URMAIL_DKIM_SELECTOR")
	if selector == "" {
		selector = "mail"
	}
	keyDir := os.Getenv("URMAIL_DKIM_KEY_DIR")
	if keyDir == "" {
		return fmt.Errorf("URMAIL_DKIM_KEY_DIR is required")
	}
	store := dkimsign.NewStore(keyDir, selector)
	if domains, err := store.SignDomains(); err == nil {
		fmt.Printf("urmail-milter: signing domains %v (selector %q)\n", domains, selector)
	} else {
		fmt.Fprintf(os.Stderr, "urmail-milter: key dir %s unreadable: %v\n", keyDir, err)
	}
	hooks := newPluginHookClientFromEnv()
	server := &mailspam.Server{
		Addr: listen,
		Handler: &signHandler{
			store:          store,
			senderLoginMap: os.Getenv("URMAIL_SENDER_LOGIN_MAP"),
			hooks:          hooks,
		},
		Config: mailspam.MilterConfig{KeepFullBody: true, MaxFullBodyBytes: 32 << 20, DenyActions: true},
	}
	// Graceful SIGTERM: stop accepting, let the in-flight milter session
	// finish (Postfix retries on the next connection; the chain default is
	// accept, so a restarting signer never blocks mail).
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	startStagePolicyRefresh(ctx, hooks)
	if err := server.ListenAndServe(ctx); err != nil && ctx.Err() == nil {
		return fmt.Errorf("milter serve: %w", err)
	}
	return nil
}

func inboundListenAddr() string {
	if listen := strings.TrimSpace(os.Getenv("URMAIL_MILTER_LISTEN")); listen != "" {
		return listen
	}
	return "0.0.0.0:12303"
}

func newInboundServer(listen string, hooks PluginHookInvoker) *mailspam.Server {
	return &mailspam.Server{
		Addr:    listen,
		Handler: &inboundHandler{hooks: hooks},
		Config:  mailspam.MilterConfig{DenyActions: true},
	}
}

// runInbound runs the inbound plugin/before-store milter until SIGTERM/SIGINT.
func runInbound() error {
	hooks := newPluginHookClientFromEnv()
	server := newInboundServer(inboundListenAddr(), hooks)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	startStagePolicyRefresh(ctx, hooks)
	if err := server.ListenAndServe(ctx); err != nil && ctx.Err() == nil {
		return fmt.Errorf("inbound milter serve: %w", err)
	}
	return nil
}

// runHealthcheck performs a real milter SMFIC_OPTNEG handshake against the
// loopback form of the configured listener and returns nil only when the
// negotiation completes (compose HEALTHCHECK contract).
func runHealthcheck(listen string) error {
	_, port, err := net.SplitHostPort(listen)
	if err != nil {
		return fmt.Errorf("parse listen address: %w", err)
	}
	if port == "" {
		return fmt.Errorf("listen address has no port")
	}
	portNum, err := strconv.Atoi(port)
	if err != nil || portNum < 1 || portNum > 65535 {
		return fmt.Errorf("listen address has invalid port %q", port)
	}
	// Structured TCPAddr construction: the host is the constant loopback
	// IPv4 and the port is a validated integer — no string address flows
	// into the dial, so gosec G704 SSRF taint analysis finds no vector
	// (cutover-blockers Blocker B / QA wiring-fix-2).
	addr := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: portNum}
	conn, err := net.DialTCP("tcp", nil, addr)
	if err != nil {
		return fmt.Errorf("dial milter: %w", err)
	}
	defer func() { _ = conn.Close() }()
	if err = conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return err
	}
	// SMFIC_OPTNEG frame: [4B length=13]['O'][version 4B][actions 4B][mods
	// 4B] — rev-7 (QA S-1): the frame length must LEAD the frame. The
	// previous code wrote 'O' before the length, so the server read
	// 0x4F000000 as the frame size, exceeded maxPacket and reset the
	// connection: the probe never parsed an OPTNEG reply and the compose
	// urmail-signer healthcheck would have looped unhealthy forever.
	payload := []byte{
		0x00, 0x00, 0x00, 0x0d, // frame length: 1 cmd byte + 12B payload
		'O',
		0x00, 0x00, 0x00, 0x06, // protocol version 6
		0x00, 0x00, 0x00, 0x01, // SMFIF_ADDHDRS
		0x00, 0x00, 0x00, 0x03, // reserved mods (byte-identical to rev-6)
	}
	if _, err = conn.Write(payload); err != nil {
		return fmt.Errorf("write optneg: %w", err)
	}
	var hlen [4]byte
	if _, err = readFull(conn, hlen[:]); err != nil {
		return fmt.Errorf("read optneg reply: %w", err)
	}
	replyLen := int(hlen[0])<<24 | int(hlen[1])<<16 | int(hlen[2])<<8 | int(hlen[3])
	if replyLen < 1 || replyLen > 4096 {
		return fmt.Errorf("milter reply length %d out of range", replyLen)
	}
	reply := make([]byte, replyLen)
	if _, err = readFull(conn, reply); err != nil {
		return fmt.Errorf("read optneg body: %w", err)
	}
	if reply[0] != 'O' {
		return fmt.Errorf("milter reply %q is not OPTNEG", reply[0])
	}
	// SMFIC_QUIT: polite close.
	_, _ = conn.Write([]byte{0x00, 0x00, 0x00, 0x01, 'Q'})
	return nil
}

func readFull(conn net.Conn, buf []byte) (int, error) {
	total := 0
	for total < len(buf) {
		n, err := conn.Read(buf[total:])
		if err != nil {
			return total, err
		}
		total += n
	}
	return total, nil
}

// spamProfileGuardError implements the compose-level mutual exclusion for the
// retired standalone spam profile: it ALWAYS refuses to start, naming either
// the key conflict (capture milter owns the shared loopback slot) or the
// missing subcommand. The refusal is observable at the compose startup entry
// (container exits non-zero) rather than a silent bind.
func spamProfileGuardError(receiveAuthListen string) error {
	if receiveAuthListen != "" {
		return fmt.Errorf("mutual exclusion: URMAIL_RECEIVE_AUTH_MILTER_LISTEN=%q claims the shared loopback milter slot; the standalone spam milter must not run concurrently", receiveAuthListen)
	}
	return fmt.Errorf("standalone spam milter subcommand is not available in this build; the verdict/receive-auth capture milter is embedded in urmaild (compose profile 'milter' is retired)")
}
