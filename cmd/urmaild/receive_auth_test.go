package main

import (
	"context"
	"net"
	"testing"
	"time"

	"go.uber.org/zap"
)

// fakeSecrets is the minimal authenticated-encryption stand-in for wiring
// tests; the real receiver contract is covered by internal/mailauth tests.
type fakeSecrets struct{}

func (fakeSecrets) EncryptString(string) (string, error) { return "sealed", nil }
func (fakeSecrets) DecryptString(string) (string, error) { return "plain", nil }

// TestStartReceiveAuthCaptureDisabled covers the default-off contract: no
// address or no runtime secrets must not start any listener.
func TestStartReceiveAuthCaptureDisabled(t *testing.T) {
	logger := zap.NewNop()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if startReceiveAuthCapture(ctx, "", fakeSecrets{}, logger) {
		t.Fatal("empty address must not start the capture milter")
	}
	if startReceiveAuthCapture(ctx, "127.0.0.1:11399", nil, logger) {
		t.Fatal("nil secrets must not start the capture milter (would seal nothing)")
	}
}

// TestStartReceiveAuthCaptureEnabled proves the enabled path binds the loopback
// endpoint and that cancellation releases it (observable degrade boundary).
func TestStartReceiveAuthCaptureEnabled(t *testing.T) {
	logger := zap.NewNop()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if !startReceiveAuthCapture(ctx, "127.0.0.1:11399", fakeSecrets{}, logger) {
		t.Fatal("enabled wiring must report started")
	}
	var conn net.Conn
	var err error
	deadline := time.Now().Add(2 * time.Second)
	for {
		conn, err = (&net.Dialer{Timeout: 200 * time.Millisecond}).DialContext(t.Context(), "tcp", "127.0.0.1:11399")
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("capture milter not accepting: %v", err)
		}
		time.Sleep(25 * time.Millisecond)
	}
	conn.Close()
	cancel()
	time.Sleep(100 * time.Millisecond)
	if conn2, err := (&net.Dialer{Timeout: 300 * time.Millisecond}).DialContext(t.Context(), "tcp", "127.0.0.1:11399"); err == nil {
		conn2.Close()
		t.Fatal("listener must stop after ctx cancel")
	}
}

// TestStartReceiveAuthCaptureNonLoopbackRejected: non-loopback forms are
// rejected before any bind attempt — no listener, not enabled.
func TestStartReceiveAuthCaptureNonLoopbackRejected(t *testing.T) {
	logger := zap.NewNop()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for _, addr := range []string{"10.0.0.5:11399", "0.0.0.0:11399", "127.0.0.1:0", "localhost:11399"} {
		if startReceiveAuthCapture(ctx, addr, fakeSecrets{}, logger) {
			t.Fatalf("address %q must be rejected (not enabled)", addr)
		}
	}
}

// TestStartReceiveAuthCapturePortCollision: when the loopback port is already
// owned, the capture milter must FAIL to bind and report disabled (never
// enabled), while the original owner keeps serving.
func TestStartReceiveAuthCapturePortCollision(t *testing.T) {
	logger := zap.NewNop()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:11398")
	if err != nil {
		t.Fatalf("owner bind: %v", err)
	}
	defer owner.Close()
	if startReceiveAuthCapture(ctx, "127.0.0.1:11398", fakeSecrets{}, logger) {
		t.Fatal("colliding capture milter must not report enabled")
	}
	conn, derr := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "tcp", "127.0.0.1:11398")
	if derr != nil {
		t.Fatalf("original owner must keep serving: %v", derr)
	}
	conn.Close()
}
