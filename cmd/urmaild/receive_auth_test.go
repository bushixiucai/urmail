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
		conn, err = net.DialTimeout("tcp", "127.0.0.1:11399", 200*time.Millisecond)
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
	if conn2, err := net.DialTimeout("tcp", "127.0.0.1:11399", 300*time.Millisecond); err == nil {
		conn2.Close()
		t.Fatal("listener must stop after ctx cancel")
	}
}
