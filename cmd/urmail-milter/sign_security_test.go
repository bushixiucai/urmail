package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"

	"github.com/bushixiucai/urmail/internal/dkimsign"
	"github.com/bushixiucai/urmail/internal/mailspam"
)

func TestSignHandlerSecurityGates(t *testing.T) {
	keyDir := t.TempDir()
	domainDir := filepath.Join(keyDir, "example.test")
	if err := os.MkdirAll(domainDir, 0o755); err != nil {
		t.Fatal(err)
	}
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	privPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(priv),
	})
	if err := os.WriteFile(filepath.Join(domainDir, "mail.private"), privPEM, 0o600); err != nil {
		t.Fatal(err)
	}

	mapPath := filepath.Join(t.TempDir(), "sender_login.map")
	mapContent := "alice@example.test\talice@example.test\nalias@example.test\talice@example.test\nceo@example.test\tceo@example.test\n"
	if err := os.WriteFile(mapPath, []byte(mapContent), 0o644); err != nil {
		t.Fatal(err)
	}

	h := &signHandler{
		store:          dkimsign.NewStore(keyDir, "mail"),
		senderLoginMap: mapPath,
	}

	baseReq := mailspam.VerdictRequest{
		SASLUser: "alice@example.test",
		PeerAddr: "127.0.0.1:41234",
		Headers: []mailspam.Header{
			{Name: "From", Value: "Alice <alice@example.test>"},
			{Name: "To", Value: "bob@other.test"},
			{Name: "Subject", Value: "hello"},
		},
		FullBody: []byte("body\r\n"),
	}

	// Authorized own address signs.
	if resp := h.Decide(context.Background(), baseReq); len(resp.InsertHeaders) != 1 {
		t.Fatalf("expected DKIM-Signature for authorized sender, got %+v", resp)
	}

	// Explicitly delegated alias signs.
	aliasReq := baseReq
	aliasReq.Headers = []mailspam.Header{
		{Name: "From", Value: "Alias <alias@example.test>"},
		{Name: "To", Value: "bob@other.test"},
	}
	if resp := h.Decide(context.Background(), aliasReq); len(resp.InsertHeaders) != 1 {
		t.Fatalf("expected DKIM-Signature for delegated alias, got %+v", resp)
	}

	// Intra-domain spoofed From is refused.
	spoofReq := baseReq
	spoofReq.Headers = []mailspam.Header{
		{Name: "From", Value: "CEO <ceo@example.test>"},
		{Name: "To", Value: "bob@other.test"},
	}
	if resp := h.Decide(context.Background(), spoofReq); len(resp.InsertHeaders) != 0 {
		t.Fatalf("expected unsigned response for unauthorized From, got %+v", resp)
	}

	// Multiple From headers are refused.
	multiReq := baseReq
	multiReq.Headers = []mailspam.Header{
		{Name: "From", Value: "Alice <alice@example.test>"},
		{Name: "From", Value: "CEO <ceo@example.test>"},
	}
	if resp := h.Decide(context.Background(), multiReq); len(resp.InsertHeaders) != 0 {
		t.Fatalf("expected unsigned response for multiple From headers, got %+v", resp)
	}

	// Untrusted public PeerAddr is refused.
	remoteReq := baseReq
	remoteReq.PeerAddr = "203.0.113.5:55555"
	if resp := h.Decide(context.Background(), remoteReq); len(resp.InsertHeaders) != 0 {
		t.Fatalf("expected unsigned response for public PeerAddr, got %+v", resp)
	}
}
