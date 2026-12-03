package telemetry

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var (
	probeSMTPSuccess = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "urmail_probe_smtp_success",
		Help: "Latest synthetic SMTP protocol probe result (1 = healthy, 0 = failed).",
	})
	probeSMTPDuration = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "urmail_probe_smtp_duration_seconds",
		Help: "Latest synthetic SMTP protocol probe handshake duration in seconds.",
	})
	probeIMAPSSuccess = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "urmail_probe_imaps_success",
		Help: "Latest synthetic IMAPS protocol probe result (1 = healthy, 0 = failed).",
	})
	probeIMAPSDuration = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "urmail_probe_imaps_duration_seconds",
		Help: "Latest synthetic IMAPS protocol probe handshake duration in seconds.",
	})
)

const protocolProbeTimeout = 3 * time.Second

// ProbeSMTP performs a lightweight SMTP handshake (220 -> EHLO -> NOOP -> QUIT)
// without authenticating or sending messages.
func ProbeSMTP(ctx context.Context, addr string) (bool, time.Duration) {
	start := time.Now()
	if strings.TrimSpace(addr) == "" {
		return false, 0
	}
	probeCtx, cancel := context.WithTimeout(ctx, protocolProbeTimeout)
	defer cancel()

	var d net.Dialer
	conn, err := d.DialContext(probeCtx, "tcp", addr)
	if err != nil {
		return false, time.Since(start)
	}
	defer func() { _ = conn.Close() }()
	if deadline, ok := probeCtx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}

	r := bufio.NewReader(conn)
	if err := expectSMTPReply(r, "220"); err != nil {
		return false, time.Since(start)
	}
	if _, err := fmt.Fprintf(conn, "EHLO urmail-probe.local\r\n"); err != nil {
		return false, time.Since(start)
	}
	if err := expectSMTPReply(r, "250"); err != nil {
		return false, time.Since(start)
	}
	if _, err := fmt.Fprintf(conn, "NOOP\r\n"); err != nil {
		return false, time.Since(start)
	}
	if err := expectSMTPReply(r, "250"); err != nil {
		return false, time.Since(start)
	}
	_, _ = fmt.Fprintf(conn, "QUIT\r\n")
	return true, time.Since(start)
}

func expectSMTPReply(r *bufio.Reader, wantCode string) error {
	for range 32 {
		line, err := r.ReadString('\n')
		if err != nil {
			return err
		}
		line = strings.TrimRight(line, "\r\n")
		if len(line) < 3 || line[:3] != wantCode {
			return fmt.Errorf("unexpected smtp reply %q", line)
		}
		if len(line) == 3 || line[3] == ' ' {
			return nil
		}
		if line[3] != '-' {
			return fmt.Errorf("malformed multiline smtp reply %q", line)
		}
	}
	return errors.New("smtp reply exceeded line limit")
}

// ProbeIMAPS performs a lightweight IMAPS TLS handshake (* OK -> NOOP -> LOGOUT)
// without authenticating or touching mailbox contents.
func ProbeIMAPS(ctx context.Context, addr string) (bool, time.Duration) {
	start := time.Now()
	if strings.TrimSpace(addr) == "" {
		return false, 0
	}
	probeCtx, cancel := context.WithTimeout(ctx, protocolProbeTimeout)
	defer cancel()

	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false, time.Since(start)
	}
	ip := net.ParseIP(host)
	// #nosec G402 -- local loopback health probe connects to 127.0.0.1:993 whose SAN matches the mail domain rather than 127.0.0.1.
	tlsCfg := &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: ip != nil && ip.IsLoopback(),
	}
	if ip == nil {
		tlsCfg.ServerName = host
	}
	dialer := &tls.Dialer{
		NetDialer: &net.Dialer{Timeout: protocolProbeTimeout},
		Config:    tlsCfg,
	}
	conn, err := dialer.DialContext(probeCtx, "tcp", addr)
	if err != nil {
		return false, time.Since(start)
	}
	defer func() { _ = conn.Close() }()
	if deadline, ok := probeCtx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}

	r := bufio.NewReader(conn)
	greeting, err := r.ReadString('\n')
	if err != nil || !strings.HasPrefix(greeting, "* OK") {
		return false, time.Since(start)
	}
	if _, err := fmt.Fprintf(conn, "a001 NOOP\r\n"); err != nil {
		return false, time.Since(start)
	}
	for range 16 {
		line, readErr := r.ReadString('\n')
		if readErr != nil {
			return false, time.Since(start)
		}
		if strings.HasPrefix(line, "a001 OK") {
			_, _ = fmt.Fprintf(conn, "a002 LOGOUT\r\n")
			return true, time.Since(start)
		}
		if strings.HasPrefix(line, "a001 BAD") || strings.HasPrefix(line, "a001 NO") {
			return false, time.Since(start)
		}
	}
	return false, time.Since(start)
}
