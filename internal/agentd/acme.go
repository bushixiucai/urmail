package agentd

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"golang.org/x/crypto/acme"
)

var acmeTokenPattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

func (m *ApplyManager) loadOrCreateACMEAccountKey() (crypto.Signer, error) {
	keyPath := filepath.Join(m.root, "acme-account.key")
	raw, err := os.ReadFile(keyPath) // #nosec G304 -- canonical agent-owned ACME account key.
	if err == nil {
		block, _ := pem.Decode(raw)
		if block == nil {
			return nil, fmt.Errorf("invalid ACME account key PEM")
		}
		if key, e := x509.ParseECPrivateKey(block.Bytes); e == nil {
			return key, nil
		}
		if parsed, e := x509.ParsePKCS8PrivateKey(block.Bytes); e == nil {
			if signer, ok := parsed.(crypto.Signer); ok {
				return signer, nil
			}
		}
		return nil, fmt.Errorf("unsupported ACME account key")
	}
	if !os.IsNotExist(err) {
		return nil, err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, err
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})
	if _, err := writeFileAtomic(keyPath, keyPEM, 0o600, []string{m.root}); err != nil {
		return nil, err
	}
	return key, nil
}

func (m *ApplyManager) newACMEClient(accountKey crypto.Signer) (*acme.Client, error) {
	dirURL := acme.LetsEncryptURL
	if m.cfg != nil && m.cfg.ACMEServer != "" {
		dirURL = m.cfg.ACMEServer
	}
	httpClient := &http.Client{Timeout: 30 * time.Second}
	if m.cfg != nil && m.cfg.ACMERootCA != "" {
		roots, err := x509.SystemCertPool()
		if err != nil {
			return nil, err
		}
		raw, err := os.ReadFile(m.cfg.ACMERootCA) // #nosec G304 -- root CA path is provided exclusively by the root environment.
		if err != nil {
			return nil, err
		}
		if !roots.AppendCertsFromPEM(raw) {
			return nil, fmt.Errorf("invalid ACME root CA")
		}
		httpClient.Transport = &http.Transport{
			TLSClientConfig: &tls.Config{
				RootCAs:    roots,
				MinVersion: tls.VersionTLS12,
			},
		}
	}
	return &acme.Client{
		Key:          accountKey,
		DirectoryURL: dirURL,
		HTTPClient:   httpClient,
	}, nil
}

func (m *ApplyManager) issueACMECertificate(ctx context.Context, domain string, csrDER []byte) ([]byte, error) {
	accountKey, err := m.loadOrCreateACMEAccountKey()
	if err != nil {
		return nil, fmt.Errorf("load ACME account key: %w", err)
	}
	client, err := m.newACMEClient(accountKey)
	if err != nil {
		return nil, fmt.Errorf("configure ACME client: %w", err)
	}
	primaryDomain := ""
	if m.cfg != nil {
		primaryDomain = m.cfg.PrimaryDomain
	}
	acct := &acme.Account{
		Contact: []string{"mailto:hostmaster@" + primaryDomain},
	}
	if _, err := client.Register(ctx, acct, acme.AcceptTOS); err != nil {
		if !errors.Is(err, acme.ErrAccountAlreadyExists) {
			return nil, fmt.Errorf("register ACME account: %w", err)
		}
		if _, err := client.GetReg(ctx, ""); err != nil {
			return nil, fmt.Errorf("fetch existing ACME account: %w", err)
		}
	}
	order, err := client.AuthorizeOrder(ctx, acme.DomainIDs(domain))
	if err != nil {
		return nil, fmt.Errorf("authorize ACME order: %w", err)
	}
	webroot := m.acmeWebroot()
	if order.Status != acme.StatusReady && order.Status != acme.StatusValid {
		for _, authzURL := range order.AuthzURLs {
			if err := fulfillHTTP01Authorization(ctx, client, authzURL, webroot); err != nil {
				return nil, err
			}
		}
	}
	order, err = client.WaitOrder(ctx, order.URI)
	if err != nil {
		return nil, fmt.Errorf("wait for ACME order: %w", err)
	}
	derChain, _, err := client.CreateOrderCert(ctx, order.FinalizeURL, csrDER, true)
	if err != nil {
		return nil, fmt.Errorf("finalize ACME order: %w", err)
	}
	if len(derChain) == 0 {
		return nil, fmt.Errorf("ACME server returned empty certificate chain")
	}
	var fullchain bytes.Buffer
	for _, der := range derChain {
		if err := pem.Encode(&fullchain, &pem.Block{Type: "CERTIFICATE", Bytes: der}); err != nil {
			return nil, err
		}
	}
	return fullchain.Bytes(), nil
}

func fulfillHTTP01Authorization(ctx context.Context, client *acme.Client, authzURL, webroot string) error {
	authz, err := client.GetAuthorization(ctx, authzURL)
	if err != nil {
		return fmt.Errorf("get ACME authorization: %w", err)
	}
	if authz.Status == acme.StatusValid {
		return nil
	}
	var challenge *acme.Challenge
	for _, ch := range authz.Challenges {
		if ch.Type == "http-01" {
			challenge = ch
			break
		}
	}
	if challenge == nil {
		return fmt.Errorf("no http-01 challenge offered for %s", authz.Identifier.Value)
	}
	if !acmeTokenPattern.MatchString(challenge.Token) {
		return fmt.Errorf("%w: invalid ACME http-01 token", ErrRejected)
	}
	resp, err := client.HTTP01ChallengeResponse(challenge.Token)
	if err != nil {
		return fmt.Errorf("compute http-01 response: %w", err)
	}
	challengeDir := filepath.Join(webroot, ".well-known", "acme-challenge")
	if err := os.MkdirAll(challengeDir, 0o755); err != nil {
		return fmt.Errorf("create ACME challenge directory: %w", err)
	}
	challengePath := filepath.Join(challengeDir, challenge.Token)
	if err := os.WriteFile(challengePath, []byte(resp), 0o644); err != nil { // #nosec G304,G306 -- token validated against ^[A-Za-z0-9_-]+$; 0644 required for web server read.
		return fmt.Errorf("write ACME challenge file: %w", err)
	}
	defer func() { _ = os.Remove(challengePath) }()

	if _, err := client.Accept(ctx, challenge); err != nil {
		return fmt.Errorf("accept http-01 challenge: %w", err)
	}
	if _, err := client.WaitAuthorization(ctx, authz.URI); err != nil {
		return fmt.Errorf("wait for http-01 authorization: %w", err)
	}
	return nil
}
