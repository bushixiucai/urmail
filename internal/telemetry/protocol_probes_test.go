package telemetry

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"math/big"
	"net"
	"strings"
	"testing"
	"time"
)

func TestProbeSMTPSuccessAndFailure(t *testing.T) {
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp: %v", err)
	}
	defer func() { _ = ln.Close() }()

	go func() {
		conn, acceptErr := ln.Accept()
		if acceptErr != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_, _ = fmt.Fprintf(conn, "220 box.example.test ESMTP\r\n")
		r := bufio.NewReader(conn)
		for {
			line, readErr := r.ReadString('\n')
			if readErr != nil {
				return
			}
			upper := strings.ToUpper(strings.TrimSpace(line))
			switch {
			case strings.HasPrefix(upper, "EHLO"):
				_, _ = fmt.Fprintf(conn, "250-box.example.test\r\n250 SIZE 1024\r\n")
			case upper == "NOOP":
				_, _ = fmt.Fprintf(conn, "250 2.0.0 Ok\r\n")
			case upper == "QUIT":
				_, _ = fmt.Fprintf(conn, "221 2.0.0 Bye\r\n")
				return
			default:
				_, _ = fmt.Fprintf(conn, "500 Unknown\r\n")
			}
		}
	}()

	ok, dur := ProbeSMTP(context.Background(), ln.Addr().String())
	if !ok || dur <= 0 {
		t.Fatalf("ProbeSMTP = (%v, %v), want healthy", ok, dur)
	}

	failOK, _ := ProbeSMTP(context.Background(), "127.0.0.1:1")
	if failOK {
		t.Fatal("ProbeSMTP succeeded against closed port")
	}
}

func TestProbeIMAPSSuccessAndFailure(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "box.example.test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		DNSNames:     []string{"box.example.test"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
	rawLn, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp: %v", err)
	}
	ln := tls.NewListener(rawLn, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
	defer func() { _ = ln.Close() }()

	go func() {
		conn, acceptErr := ln.Accept()
		if acceptErr != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_, _ = fmt.Fprintf(conn, "* OK Dovecot ready.\r\n")
		r := bufio.NewReader(conn)
		for {
			line, readErr := r.ReadString('\n')
			if readErr != nil {
				return
			}
			fields := strings.Fields(line)
			if len(fields) >= 2 && strings.EqualFold(fields[1], "NOOP") {
				_, _ = fmt.Fprintf(conn, "%s OK NOOP completed\r\n", fields[0])
			} else if len(fields) >= 2 && strings.EqualFold(fields[1], "LOGOUT") {
				_, _ = fmt.Fprintf(conn, "* BYE Logging out\r\n%s OK Logout completed\r\n", fields[0])
				return
			}
		}
	}()

	ok, dur := ProbeIMAPS(context.Background(), ln.Addr().String())
	if !ok || dur <= 0 {
		t.Fatalf("ProbeIMAPS = (%v, %v), want healthy", ok, dur)
	}

	failOK, _ := ProbeIMAPS(context.Background(), "127.0.0.1:1")
	if failOK {
		t.Fatal("ProbeIMAPS succeeded against closed port")
	}
}
