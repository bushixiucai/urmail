package frommilter

import (
	"bytes"
	"net"
	"testing"
)

type allowAllHandler struct{}

func (allowAllHandler) Authorize(_ string, _ []string) (bool, string) {
	return false, ""
}

func TestSessionCapsFromHeaders(t *testing.T) {
	s := &session{}
	var buf bytes.Buffer

	for i := 0; i < maxFromHeaders+10; i++ {
		pkt := append([]byte{cmdHeader}, []byte("From\x00alice@example.com\x00")...)
		resp, done, err := s.handlePacket(allowAllHandler{}, pkt, &buf)
		if err != nil || done || resp != resContinue {
			t.Fatalf("header %d: resp=%c done=%v err=%v", i, resp, done, err)
		}
	}
	if len(s.fromHeaders) != maxFromHeaders {
		t.Fatalf("len(fromHeaders) = %d, want %d", len(s.fromHeaders), maxFromHeaders)
	}
	resp, _, err := s.handlePacket(allowAllHandler{}, []byte{cmdEOH}, &buf)
	if err != nil || resp != resReject {
		t.Fatalf("EOH after overflow: resp=%c err=%v, want reject", resp, err)
	}
}

func TestServeWithLimitRejectsExcessConnections(t *testing.T) {
	ctx := t.Context()
	var listener net.ListenConfig
	ln, err := listener.Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = ln.Close() }()

	go func() {
		_ = serveWithLimit(ln, allowAllHandler{}, 1)
	}()

	var dialer net.Dialer
	c1, err := dialer.DialContext(ctx, "tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("dial c1: %v", err)
	}
	defer func() { _ = c1.Close() }()

	c2, err := dialer.DialContext(ctx, "tcp", ln.Addr().String())
	if err == nil {
		var b [1]byte
		_, rerr := c2.Read(b[:])
		_ = c2.Close()
		if rerr == nil {
			t.Fatalf("expected second connection to be closed when concurrency limit=1 is reached")
		}
	}
}
