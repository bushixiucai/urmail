package agentd

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type mockACMEServer struct {
	t               *testing.T
	srv             *httptest.Server
	ca              *x509.Certificate
	caKey           *rsa.PrivateKey
	caPEM           []byte
	webroot         string
	token           string
	mu              sync.Mutex
	nonceSeq        int
	accountCreated  bool
	registerCalls   int
	getRegCalls     int
	challengeBody   string
	certPEM         []byte
	orderStatus     string
	authzStatus     string
	challengeStatus string
	failFinalize    bool
	wrongSan        bool
}

func newMockACMEServer(t *testing.T, webroot, token string) *mockACMEServer {
	t.Helper()
	ca, caKey, caPEM := certificateAuthority(t)
	m := &mockACMEServer{
		t:               t,
		ca:              ca,
		caKey:           caKey,
		caPEM:           caPEM,
		webroot:         webroot,
		token:           token,
		orderStatus:     "pending",
		authzStatus:     "pending",
		challengeStatus: "pending",
	}
	m.srv = httptest.NewTLSServer(http.HandlerFunc(m.handle))
	t.Cleanup(m.srv.Close)
	return m
}

func (s *mockACMEServer) nextNonce() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nonceSeq++
	return fmt.Sprintf("nonce-%d", s.nonceSeq)
}

func (s *mockACMEServer) rootCAPath(dir string) string {
	s.t.Helper()
	// Trust both the httptest TLS server cert and the test CA used to sign issued leaf certs.
	srvCertPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.srv.Certificate().Raw})
	combined := append(append([]byte(nil), srvCertPEM...), s.caPEM...)
	path := filepath.Join(dir, "acme-test-ca.pem")
	if err := os.WriteFile(path, combined, 0o600); err != nil {
		s.t.Fatal(err)
	}
	return path
}

func (s *mockACMEServer) writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Replay-Nonce", s.nextNonce())
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func decodeJWSPayload(r *http.Request) ([]byte, error) {
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	var jws struct {
		Payload string `json:"payload"`
	}
	if err := json.Unmarshal(raw, &jws); err != nil {
		return nil, err
	}
	if jws.Payload == "" {
		return nil, nil
	}
	return base64.RawURLEncoding.DecodeString(jws.Payload)
}

func (s *mockACMEServer) handle(w http.ResponseWriter, r *http.Request) {
	base := s.srv.URL
	switch r.URL.Path {
	case "/directory":
		s.writeJSON(w, http.StatusOK, map[string]string{
			"newNonce":   base + "/new-nonce",
			"newAccount": base + "/new-account",
			"newOrder":   base + "/new-order",
		})
	case "/new-nonce":
		w.Header().Set("Replay-Nonce", s.nextNonce())
		w.WriteHeader(http.StatusNoContent)
	case "/new-account":
		payload, err := decodeJWSPayload(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var req struct {
			OnlyReturnExisting bool     `json:"onlyReturnExisting"`
			Contact            []string `json:"contact"`
		}
		_ = json.Unmarshal(payload, &req)
		s.mu.Lock()
		if req.OnlyReturnExisting {
			s.getRegCalls++
			s.mu.Unlock()
			w.Header().Set("Location", base+"/account/1")
			s.writeJSON(w, http.StatusOK, map[string]any{
				"status":  "valid",
				"contact": req.Contact,
			})
			return
		}
		s.registerCalls++
		already := s.accountCreated
		s.accountCreated = true
		s.mu.Unlock()
		w.Header().Set("Location", base+"/account/1")
		code := http.StatusCreated
		if already {
			code = http.StatusOK
		}
		s.writeJSON(w, code, map[string]any{
			"status":  "valid",
			"contact": req.Contact,
		})
	case "/new-order":
		s.mu.Lock()
		s.orderStatus = "pending"
		s.authzStatus = "pending"
		s.challengeStatus = "pending"
		s.mu.Unlock()
		w.Header().Set("Location", base+"/order/1")
		s.writeJSON(w, http.StatusCreated, map[string]any{
			"status":         "pending",
			"authorizations": []string{base + "/authz/1"},
			"finalize":       base + "/order/1/finalize",
		})
	case "/authz/1":
		s.mu.Lock()
		authzStatus := s.authzStatus
		challStatus := s.challengeStatus
		tok := s.token
		s.mu.Unlock()
		s.writeJSON(w, http.StatusOK, map[string]any{
			"status":     authzStatus,
			"identifier": map[string]string{"type": "dns", "value": "box.example.com"},
			"challenges": []map[string]any{{
				"type":   "http-01",
				"url":    base + "/chall/1",
				"status": challStatus,
				"token":  tok,
			}},
		})
	case "/chall/1":
		s.mu.Lock()
		tok := s.token
		s.mu.Unlock()
		challPath := filepath.Join(s.webroot, ".well-known", "acme-challenge", tok)
		data, err := os.ReadFile(challPath)
		if err != nil {
			http.Error(w, "challenge file missing: "+err.Error(), http.StatusInternalServerError)
			return
		}
		s.mu.Lock()
		s.challengeBody = string(data)
		s.challengeStatus = "valid"
		s.authzStatus = "valid"
		s.orderStatus = "ready"
		s.mu.Unlock()
		s.writeJSON(w, http.StatusOK, map[string]any{
			"type":   "http-01",
			"url":    base + "/chall/1",
			"status": "valid",
			"token":  tok,
		})
	case "/order/1":
		s.mu.Lock()
		status := s.orderStatus
		s.mu.Unlock()
		resp := map[string]any{
			"status":         status,
			"authorizations": []string{base + "/authz/1"},
			"finalize":       base + "/order/1/finalize",
		}
		if status == "valid" {
			resp["certificate"] = base + "/cert/1"
		}
		s.writeJSON(w, http.StatusOK, resp)
	case "/order/1/finalize":
		if s.failFinalize {
			w.Header().Set("Content-Type", "application/problem+json")
			w.Header().Set("Replay-Nonce", s.nextNonce())
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"type":"urn:ietf:params:acme:error:malformed","detail":"forced finalize failure"}`))
			return
		}
		payload, err := decodeJWSPayload(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var req struct {
			CSR string `json:"csr"`
		}
		if err := json.Unmarshal(payload, &req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		csrDER, err := base64.RawURLEncoding.DecodeString(req.CSR)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		csrPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: csrDER})
		domain := "box.example.com"
		if s.wrongSan {
			domain = "wrong.example.com"
		}
		issued := signedCSR(s.t, csrPEM, s.ca, s.caKey, s.caPEM, domain, time.Now().Add(90*24*time.Hour))
		s.mu.Lock()
		s.certPEM = issued
		s.orderStatus = "valid"
		s.mu.Unlock()
		w.Header().Set("Location", base+"/order/1")
		s.writeJSON(w, http.StatusOK, map[string]any{
			"status":         "valid",
			"authorizations": []string{base + "/authz/1"},
			"finalize":       base + "/order/1/finalize",
			"certificate":    base + "/cert/1",
		})
	case "/cert/1":
		s.mu.Lock()
		cert := s.certPEM
		s.mu.Unlock()
		w.Header().Set("Content-Type", "application/pem-certificate-chain")
		w.Header().Set("Replay-Nonce", s.nextNonce())
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(cert)
	default:
		http.NotFound(w, r)
	}
}

func TestACMEHTTP01IssuanceAndCleanup(t *testing.T) {
	m := testManager(t)
	if err := m.ensureBootstrap(ApplyParams{}); err != nil {
		t.Fatal(err)
	}
	token := "valid-Token_123"
	acmeSrv := newMockACMEServer(t, m.acmeWebroot(), token)
	m.cfg.ACMEServer = acmeSrv.srv.URL + "/directory"
	m.cfg.ACMERootCA = acmeSrv.rootCAPath(m.root)
	m.run = func(_ context.Context, _ string, _ ...string) error { return nil }

	raw, _ := json.Marshal(CertificateParams{Domain: m.hostname()})
	if _, _, err := m.IssueCertificate(raw); err != nil {
		t.Fatalf("IssueCertificate: %v", err)
	}

	// Account key persisted with 0600 as ECDSA P-256.
	acctPath := filepath.Join(m.root, "acme-account.key")
	info, err := os.Stat(acctPath)
	if err != nil {
		t.Fatalf("stat acme-account.key: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("acme-account.key mode = %o, want 0600", info.Mode().Perm())
	}
	acctRaw, err := os.ReadFile(acctPath)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(acctRaw)
	if block == nil {
		t.Fatal("invalid acme-account.key PEM")
	}
	acctKey, err := x509.ParseECPrivateKey(block.Bytes)
	if err != nil {
		t.Fatalf("parse EC account key: %v", err)
	}

	// Verify HTTP-01 challenge file was written with "<token>.<thumbprint>" and cleaned up.
	jwk := fmt.Sprintf(`{"crv":"P-256","kty":"EC","x":"%s","y":"%s"}`,
		base64.RawURLEncoding.EncodeToString(acctKey.X.FillBytes(make([]byte, 32))),
		base64.RawURLEncoding.EncodeToString(acctKey.Y.FillBytes(make([]byte, 32))),
	)
	sum := sha256.Sum256([]byte(jwk))
	wantBody := token + "." + base64.RawURLEncoding.EncodeToString(sum[:])
	if acmeSrv.challengeBody != wantBody {
		t.Fatalf("http-01 challenge body = %q, want %q", acmeSrv.challengeBody, wantBody)
	}
	challPath := filepath.Join(m.acmeWebroot(), ".well-known", "acme-challenge", token)
	if _, err := os.Stat(challPath); !os.IsNotExist(err) {
		t.Fatalf("expected challenge file %s to be removed, got err=%v", challPath, err)
	}

	// Verify issued certificate installed and valid.
	paths := m.certificatePaths(m.hostname())
	pair, err := tls.LoadX509KeyPair(certificateCertPath(paths), certificateKeyPath(paths))
	if err != nil {
		t.Fatalf("LoadX509KeyPair: %v", err)
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := leaf.VerifyHostname(m.hostname()); err != nil {
		t.Fatalf("VerifyHostname: %v", err)
	}
	if leaf.Issuer.String() == leaf.Subject.String() {
		t.Fatal("expected CA-signed certificate, still self-signed")
	}
	if _, ok := leaf.PublicKey.(*rsa.PublicKey); !ok {
		t.Fatalf("expected fixed RSA key preserved, got %T", leaf.PublicKey)
	}
	if _, ok := any(&acctKey.PublicKey).(*ecdsa.PublicKey); !ok {
		t.Fatal("expected ECDSA account key")
	}

	// Second issuance reuses the existing account key and handles ErrAccountAlreadyExists via GetReg.
	if _, _, err := m.IssueCertificate(raw); err != nil {
		t.Fatalf("second IssueCertificate: %v", err)
	}
	if acmeSrv.registerCalls != 2 || acmeSrv.getRegCalls != 1 {
		t.Fatalf("expected registerCalls=2, getRegCalls=1, got %d, %d", acmeSrv.registerCalls, acmeSrv.getRegCalls)
	}
}

func TestACMERejectsTraversalTokenAndRollsBackOnError(t *testing.T) {
	for _, tc := range []struct {
		name     string
		token    string
		finalize bool
		wrongSan bool
	}{
		{name: "traversal-token", token: "../../etc/passwd"},
		{name: "finalize-error", token: "valid-token", finalize: true},
		{name: "wrong-san", token: "valid-token", wrongSan: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := testManager(t)
			if err := m.ensureBootstrap(ApplyParams{}); err != nil {
				t.Fatal(err)
			}
			certPath := certificateCertPath(m.certificatePaths(m.hostname()))
			before, err := os.ReadFile(certPath)
			if err != nil {
				t.Fatal(err)
			}

			acmeSrv := newMockACMEServer(t, m.acmeWebroot(), tc.token)
			acmeSrv.failFinalize = tc.finalize
			acmeSrv.wrongSan = tc.wrongSan
			m.cfg.ACMEServer = acmeSrv.srv.URL + "/directory"
			m.cfg.ACMERootCA = acmeSrv.rootCAPath(m.root)
			m.run = func(_ context.Context, _ string, _ ...string) error { return nil }

			raw, _ := json.Marshal(CertificateParams{Domain: m.hostname()})
			if _, _, err := m.IssueCertificate(raw); err == nil {
				t.Fatal("expected IssueCertificate to fail")
			}

			after, err := os.ReadFile(certPath)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(after, before) {
				t.Fatal("failed ACME issuance modified existing certificate")
			}
			// Ensure no leftover challenge files.
			entries, _ := os.ReadDir(filepath.Join(m.acmeWebroot(), ".well-known", "acme-challenge"))
			if len(entries) != 0 {
				t.Fatalf("expected no leftover challenge files, got %d", len(entries))
			}
		})
	}
}

func TestACMEAccountKeyRejectsEmptyPEM(t *testing.T) {
	m := testManager(t)
	if err := os.WriteFile(filepath.Join(m.root, "acme-account.key"), []byte("not a pem"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.loadOrCreateACMEAccountKey(); err == nil {
		t.Fatal("expected invalid PEM error")
	}
}
