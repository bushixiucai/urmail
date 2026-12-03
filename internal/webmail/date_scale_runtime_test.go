package webmail

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type dateProbe struct {
	net.Conn
	batches, previews, fullBodies atomic.Int64
	cancel                        context.CancelFunc
}

func (p *dateProbe) Write(buf []byte) (int, error) {
	command := string(buf)
	switch {
	case strings.Contains(command, "(UID BODY.PEEK[HEADER.FIELDS (DATE)])"):
		if p.batches.Add(1) == 3 && p.cancel != nil {
			p.cancel()
		}
	case strings.Contains(command, "BODY.PEEK[TEXT]<0."):
		p.previews.Add(1)
	case strings.Contains(command, "BODY.PEEK[]"), strings.Contains(command, "BODY[]"):
		p.fullBodies.Add(1)
	}
	return p.Conn.Write(buf)
}

// The isolated Linux fixture owns this Maildir and exposes no host ports.
func TestMailboxDateScaleRuntime(t *testing.T) {
	if os.Getenv("URMAIL_DATE_SCALE_RUNTIME") != "1" {
		t.Skip("requires the isolated date-scale fixture")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	cert, err := os.ReadFile("/tmp/native-mail-runtime/cert.pem")
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(cert) {
		t.Fatal("invalid fixture CA")
	}
	d := NetDialer{Addr: "127.0.0.1:993", DateIndex: &DateIndex{}, TLS: &tls.Config{RootCAs: roots, ServerName: "runtime.example.test", MinVersion: tls.VersionTLS12}}
	const name = "DateScale"
	const count = 38000
	connect := func(index *DateIndex) (*imapConn, *dateProbe, error) {
		dialer := d
		dialer.DateIndex = index
		client, err := dialer.Dial(ctx, "alice@example.test", "isolated-fixture-password")
		if err != nil {
			return nil, nil, err
		}
		c := client.(*imapConn)
		probe := &dateProbe{Conn: c.conn}
		c.conn = probe
		return c, probe, nil
	}
	c, probe, err := connect(d.DateIndex)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if err = c.CreateFolder(ctx, name); err != nil {
		t.Fatal(err)
	}
	dir := "/tmp/native-mail-runtime/mail/alice/Maildir/.DateScale/new"
	startDate := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range count {
		date := ""
		switch i % 5 {
		case 0:
		case 1:
			date = "Date: malformed\r\n"
		default:
			date = "Date: " + startDate.Add(time.Duration(i)*time.Minute).Format(time.RFC1123Z) + "\r\n"
		}
		raw := fmt.Sprintf("From: probe@example.test\r\nTo: alice@example.test\r\nSubject: Scale %d\r\nMessage-Id: <%d@example.test>\r\n%s\r\nfixture\r\n", i, i, date)
		if err = os.WriteFile(filepath.Join(dir, fmt.Sprintf("1600000000.M%08dP123.fixture", i)), []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// Dovecot reads as the fixture's unprivileged mail user.
	if err = filepath.WalkDir(dir, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() {
			return walkErr
		}
		return os.Chown(path, 2000, 2000)
	}); err != nil {
		t.Fatal(err)
	}
	opts := ListOpts{Limit: 50, SortBy: "date", SortDesc: true, Thread: true, Preview: true}
	for _, stage := range []string{"cold", "warm-new-connection"} {
		if stage != "cold" {
			c, probe, err = connect(d.DateIndex)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = c.Close() }()
		}
		start := time.Now()
		res, e := c.ListMessages(ctx, name, opts)
		if e != nil || res.Total != count || len(res.Messages) != 50 || res.Messages[0].Date == nil {
			t.Fatalf("%s total=%d err=%v", stage, res.Total, e)
		}
		t.Logf("%s messages=%d elapsed=%v date_header_fetches=%d preview_prefix_fetches=%d full_body_fetches=%d", stage, count, time.Since(start), probe.batches.Load(), probe.previews.Load(), probe.fullBodies.Load())
		if probe.fullBodies.Load() != 0 || probe.previews.Load() != 1 || stage == "cold" && probe.batches.Load() != (count+511)/512 || stage != "cold" && probe.batches.Load() != 0 {
			t.Fatal("unexpected IMAP fetch scope")
		}
		opts.CursorUID = res.NextCursor
		_ = c.Close()
	}
	shared := &DateIndex{}
	canceling, interrupted, err := connect(shared)
	if err != nil {
		t.Fatal(err)
	}
	short, stop := context.WithCancel(ctx)
	interrupted.cancel = stop
	_, err = canceling.ListMessages(short, name, opts)
	stop()
	_ = canceling.Close()
	if !errors.Is(err, context.Canceled) || shared.count != 1024 {
		t.Fatalf("interrupted err=%v warmed=%d", err, shared.count)
	}
	start := time.Now()
	const concurrent = 4
	type result struct {
		batches int64
		err     error
	}
	done := make(chan result, concurrent)
	for range concurrent {
		go func() {
			fresh, p, e := connect(shared)
			if e != nil {
				done <- result{err: e}
				return
			}
			defer func() { _ = fresh.Close() }()
			res, e := fresh.ListMessages(ctx, name, opts)
			if e == nil && (res.Total != count || len(res.Messages) != 50) {
				e = fmt.Errorf("incomplete retry: %d", res.Total)
			}
			done <- result{p.batches.Load(), e}
		}()
	}
	var batches int64
	for range concurrent {
		r := <-done
		if r.err != nil {
			t.Fatal(r.err)
		}
		batches += r.batches
	}
	t.Logf("canceled_after=1024 concurrent_retries=%d combined_date_header_fetches=%d elapsed=%v", concurrent, batches, time.Since(start))
	if batches != (count-1024+511)/512 {
		t.Fatal("retried already indexed headers")
	}
}
