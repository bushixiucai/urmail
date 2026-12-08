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
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"golang.org/x/crypto/acme"

	"github.com/bushixiucai/urmail/internal/dnsprovider"
	"github.com/bushixiucai/urmail/internal/store"
)

const (
	letsEncryptStagingURL = "https://acme-staging-v02.api.letsencrypt.org/directory"
	zeroSSLDirectoryURL   = "https://acme.zerossl.com/v2/DV90"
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
	return m.issueACMEOrder(ctx, []string{domain}, csrDER, "acme_http01", pgtype.Int8{})
}

type resolvedACMEConfig struct {
	DirectoryURL    string
	ContactEmail    string
	EABKid          string
	EABHMACKey      []byte
	RenewBeforeDays int
}

func (m *ApplyManager) loadACMEConfig(ctx context.Context) resolvedACMEConfig {
	dirURL := acme.LetsEncryptURL
	if m.cfg != nil && m.cfg.ACMEServer != "" {
		dirURL = m.cfg.ACMEServer
	}
	primaryDomain := ""
	if m.cfg != nil {
		primaryDomain = m.cfg.PrimaryDomain
	}
	out := resolvedACMEConfig{
		DirectoryURL:    dirURL,
		ContactEmail:    "hostmaster@" + primaryDomain,
		RenewBeforeDays: 30,
	}
	if m.pool == nil {
		return out
	}
	q := store.NewCompat(m.pool.Pool)
	row, err := q.PlatformGetACMESettings(ctx, 1)
	if err != nil {
		return out
	}
	if row.RenewBeforeDays > 0 {
		out.RenewBeforeDays = int(row.RenewBeforeDays)
	}
	if strings.TrimSpace(row.ContactEmail) != "" {
		out.ContactEmail = strings.TrimSpace(row.ContactEmail)
	}
	if m.cfg == nil || m.cfg.ACMEServer == "" {
		switch row.CaPreset {
		case "letsencrypt_staging":
			out.DirectoryURL = letsEncryptStagingURL
		case "zerossl":
			out.DirectoryURL = zeroSSLDirectoryURL
		case "custom":
			if strings.TrimSpace(row.DirectoryUrl) != "" {
				out.DirectoryURL = strings.TrimSpace(row.DirectoryUrl)
			}
		default:
			out.DirectoryURL = acme.LetsEncryptURL
		}
	}
	if strings.TrimSpace(row.EabKid) != "" && row.EabHmacEnc.Valid {
		if box, boxErr := m.loadMasterBox(); boxErr == nil {
			if dec, decErr := box.DecryptString(row.EabHmacEnc.String); decErr == nil {
				if rawHMAC, bErr := decodeEABHMAC(dec); bErr == nil {
					out.EABKid = strings.TrimSpace(row.EabKid)
					out.EABHMACKey = rawHMAC
				}
			}
		}
	}
	return out
}

func decodeEABHMAC(raw string) ([]byte, error) {
	trimmed := strings.TrimSpace(raw)
	if b, err := base64.RawURLEncoding.DecodeString(trimmed); err == nil && len(b) > 0 {
		return b, nil
	}
	if b, err := base64.StdEncoding.DecodeString(trimmed); err == nil && len(b) > 0 {
		return b, nil
	}
	return []byte(trimmed), nil
}

func (m *ApplyManager) issueACMEOrder(
	ctx context.Context,
	domains []string,
	csrDER []byte,
	source string,
	platformCredID pgtype.Int8,
) ([]byte, error) {
	accountKey, err := m.loadOrCreateACMEAccountKey()
	if err != nil {
		return nil, fmt.Errorf("load ACME account key: %w", err)
	}
	acmeCfg := m.loadACMEConfig(ctx)
	client, err := m.newACMEClient(accountKey)
	if err != nil {
		return nil, fmt.Errorf("configure ACME client: %w", err)
	}
	client.DirectoryURL = acmeCfg.DirectoryURL

	acct := &acme.Account{
		Contact: []string{"mailto:" + strings.TrimPrefix(acmeCfg.ContactEmail, "mailto:")},
	}
	if acmeCfg.EABKid != "" && len(acmeCfg.EABHMACKey) > 0 {
		acct.ExternalAccountBinding = &acme.ExternalAccountBinding{
			KID: acmeCfg.EABKid,
			Key: acmeCfg.EABHMACKey,
		}
	}
	if _, err := client.Register(ctx, acct, acme.AcceptTOS); err != nil {
		if !errors.Is(err, acme.ErrAccountAlreadyExists) {
			return nil, fmt.Errorf("register ACME account: %w", err)
		}
		if _, err := client.GetReg(ctx, ""); err != nil {
			return nil, fmt.Errorf("fetch existing ACME account: %w", err)
		}
	}
	order, err := client.AuthorizeOrder(ctx, acme.DomainIDs(domains...))
	if err != nil {
		return nil, fmt.Errorf("authorize ACME order: %w", err)
	}
	webroot := m.acmeWebroot()
	if order.Status != acme.StatusReady && order.Status != acme.StatusValid {
		for _, authzURL := range order.AuthzURLs {
			if source == "acme_dns01" {
				if err := m.fulfillDNS01Authorization(ctx, client, authzURL, platformCredID); err != nil {
					return nil, err
				}
			} else {
				if err := fulfillHTTP01Authorization(ctx, client, authzURL, webroot); err != nil {
					return nil, err
				}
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

func (m *ApplyManager) fulfillDNS01Authorization(
	ctx context.Context,
	client *acme.Client,
	authzURL string,
	platformCredID pgtype.Int8,
) error {
	if !platformCredID.Valid || m.pool == nil {
		return fmt.Errorf("dns-01 requires a platform DNS credential")
	}
	authz, err := client.GetAuthorization(ctx, authzURL)
	if err != nil {
		return fmt.Errorf("get ACME authorization: %w", err)
	}
	if authz.Status == acme.StatusValid {
		return nil
	}
	var challenge *acme.Challenge
	for _, ch := range authz.Challenges {
		if ch.Type == "dns-01" {
			challenge = ch
			break
		}
	}
	if challenge == nil {
		return fmt.Errorf("no dns-01 challenge offered for %s", authz.Identifier.Value)
	}
	txtValue, err := client.DNS01ChallengeRecord(challenge.Token)
	if err != nil {
		return fmt.Errorf("compute dns-01 record: %w", err)
	}
	q := store.NewCompat(store.PostgresCompatibleDBTX(m.pool.Pool))
	credRow, err := q.PlatformGetPlatformDNSCredential(ctx, store.PlatformGetPlatformDNSCredentialParams{TenantID: 1, ID: platformCredID.Int64})
	if err != nil {
		return fmt.Errorf("load platform DNS credential: %w", err)
	}
	box, err := m.loadMasterBox()
	if err != nil {
		return fmt.Errorf("load master key: %w", err)
	}
	decSecret, err := box.DecryptString(credRow.EncryptedSecret)
	if err != nil {
		return fmt.Errorf("decrypt DNS credential: %w", err)
	}
	var creds dnsprovider.Credentials
	if err := json.Unmarshal([]byte(decSecret), &creds); err != nil {
		return fmt.Errorf("decode DNS credential: %w", err)
	}
	manager, err := dnsprovider.NewRecordManager(credRow.Provider, creds)
	if err != nil {
		return err
	}
	zone, ok := probeZoneForDomain(ctx, manager, authz.Identifier.Value)
	if !ok {
		return fmt.Errorf("no matching DNS zone found for %s", authz.Identifier.Value)
	}
	recordName := "_acme-challenge." + strings.TrimPrefix(strings.ToLower(authz.Identifier.Value), "*.")
	rec := dnsprovider.Record{
		Type:     dnsprovider.RecordTypeTXT,
		Name:     recordName,
		Value:    txtValue,
		TTL:      60,
		Category: dnsprovider.CategoryMail,
	}
	created, err := manager.Create(ctx, zone, rec)
	if err != nil {
		return fmt.Errorf("create dns-01 TXT record: %w", err)
	}
	defer func() {
		cleanCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = manager.Delete(cleanCtx, zone, created)
	}()

	waitForDNS01Propagation(ctx, recordName, txtValue, 60*time.Second)
	if _, err := client.Accept(ctx, challenge); err != nil {
		return fmt.Errorf("accept dns-01 challenge: %w", err)
	}
	if _, err := client.WaitAuthorization(ctx, authz.URI); err != nil {
		return fmt.Errorf("wait for dns-01 authorization: %w", err)
	}
	return nil
}

func waitForDNS01Propagation(ctx context.Context, recordName, expectedTXT string, timeout time.Duration) {
	resolvers := []*net.Resolver{
		{
			PreferGo: true,
			Dial: func(dCtx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(dCtx, network, "1.1.1.1:53")
			},
		},
		{
			PreferGo: true,
			Dial: func(dCtx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(dCtx, network, "8.8.8.8:53")
			},
		},
		net.DefaultResolver,
	}
	deadline := time.Now().Add(timeout)
	for {
		for _, r := range resolvers {
			qCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
			txts, err := r.LookupTXT(qCtx, recordName)
			cancel()
			if err == nil && slices.Contains(txts, expectedTXT) {
				return
			}
		}
		if time.Now().After(deadline) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(3 * time.Second):
		}
	}
}

func probeZoneForDomain(ctx context.Context, manager dnsprovider.RecordManager, domain string) (dnsprovider.Zone, bool) {
	clean := strings.TrimPrefix(strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), ".")), "*.")
	labels := strings.Split(clean, ".")
	for i := 0; i <= len(labels)-2; i++ {
		candidate := strings.Join(labels[i:], ".")
		if zone, err := manager.Probe(ctx, candidate); err == nil && zone.Name == candidate {
			return zone, true
		}
	}
	return dnsprovider.Zone{}, false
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
