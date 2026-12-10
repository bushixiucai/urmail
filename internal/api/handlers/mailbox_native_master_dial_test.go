package handlers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/principal"
	"github.com/bushixiucai/urmail/internal/webmail"
)

type fakeMasterDialer struct {
	called        bool
	gotPrincipal  principal.Principal
	gotTargetAddr string
	client        webmail.Client
	err           error
}

func (f *fakeMasterDialer) DialForPrincipal(_ context.Context, p principal.Principal, targetAddress string) (webmail.Client, error) {
	f.called = true
	f.gotPrincipal = p
	f.gotTargetAddr = targetAddress
	if f.err != nil {
		return nil, f.err
	}
	return f.client, nil
}

func seedDirectMailboxSession(sessions *fakeMailboxSessions, rawToken string, tenantID, mailboxID int64, address string) {
	sum := sha256.Sum256([]byte(rawToken))
	tokenHash := hex.EncodeToString(sum[:])
	sessions.byHash[tokenHash] = webmail.Session{
		TokenHash:       tokenHash,
		TenantID:        tenantID,
		MailboxID:       mailboxID,
		Address:         address,
		PasswordVersion: "pv1",
		ExpiresAt:       time.Now().Add(time.Hour),
	}
}

func TestMailboxNativeMasterUserFallbackWhenVaultEmpty(t *testing.T) {
	sessions := &fakeMailboxSessions{byHash: make(map[string]webmail.Session)}
	rawToken := "mfa-hydrated-session-token"
	seedDirectMailboxSession(sessions, rawToken, 7, 9, "alice@example.test")

	normalDialer := &fakeDialer{
		wantAddress: "alice@example.test",
		client:      &fakeIMAPClient{folders: []webmail.Folder{{Name: "INBOX"}}},
	}
	masterDialer := &fakeMasterDialer{
		client: &fakeIMAPClient{folders: []webmail.Folder{{Name: "INBOX"}}},
	}

	h := &MailboxNativeHandler{
		Enabled:      true,
		Auth:         &fakeMailboxAuth{},
		Sessions:     sessions,
		Vault:        webmail.NewMemoryVault(),
		Dialer:       normalDialer,
		MasterDialer: masterDialer,
	}
	r := newNativeTestRouter(t, h, sessions)

	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/mailbox/folders", nil)
	req.Header.Set("Authorization", "Bearer "+rawToken)
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK via master-user fallback, got %d body=%s", w.Code, w.Body.String())
	}
	if !masterDialer.called {
		t.Fatal("expected MasterDialer.DialForPrincipal to be called when vault has no password")
	}
	if masterDialer.gotPrincipal.TenantID != 7 || masterDialer.gotPrincipal.MailboxID != 9 || masterDialer.gotPrincipal.SubType != principal.SubTypeMailbox {
		t.Fatalf("unexpected principal passed to MasterDialer: %+v", masterDialer.gotPrincipal)
	}
	if masterDialer.gotTargetAddr != "alice@example.test" {
		t.Fatalf("expected target address alice@example.test, got %q", masterDialer.gotTargetAddr)
	}
	var resp struct {
		Folders []webmail.Folder `json:"folders"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(resp.Folders) != 1 || resp.Folders[0].Name != "INBOX" {
		t.Fatalf("unexpected folders: %+v", resp.Folders)
	}
}

func TestMailboxNativeUsesVaultPasswordBeforeMasterDialer(t *testing.T) {
	sessions := &fakeMailboxSessions{byHash: make(map[string]webmail.Session)}
	rawToken := "password-session-token"
	seedDirectMailboxSession(sessions, rawToken, 7, 9, "alice@example.test")

	sum := sha256.Sum256([]byte(rawToken))
	tokenHash := hex.EncodeToString(sum[:])
	vault := webmail.NewMemoryVault()
	if err := vault.PutSession(sessions.byHash[tokenHash], "plain-imap-password"); err != nil {
		t.Fatal(err)
	}

	normalDialer := &fakeDialer{
		wantAddress: "alice@example.test",
		client:      &fakeIMAPClient{folders: []webmail.Folder{{Name: "INBOX"}}},
	}
	masterDialer := &fakeMasterDialer{
		client: &fakeIMAPClient{folders: []webmail.Folder{{Name: "INBOX"}}},
	}

	h := &MailboxNativeHandler{
		Enabled:      true,
		Auth:         &fakeMailboxAuth{},
		Sessions:     sessions,
		Vault:        vault,
		Dialer:       normalDialer,
		MasterDialer: masterDialer,
	}
	r := newNativeTestRouter(t, h, sessions)

	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/mailbox/folders", nil)
	req.Header.Set("Authorization", "Bearer "+rawToken)
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK via vaulted password, got %d body=%s", w.Code, w.Body.String())
	}
	if masterDialer.called {
		t.Fatal("did not expect MasterDialer to be called when vaulted password is present")
	}
}

func TestMailboxNativeMasterUserFallbackDeniedReturns401(t *testing.T) {
	sessions := &fakeMailboxSessions{byHash: make(map[string]webmail.Session)}
	rawToken := "denied-session-token"
	seedDirectMailboxSession(sessions, rawToken, 7, 9, "alice@example.test")

	masterDialer := &fakeMasterDialer{
		err: errors.Join(webmail.ErrMasterDialDenied, errors.New("policy denied")),
	}
	h := &MailboxNativeHandler{
		Enabled:      true,
		Auth:         &fakeMailboxAuth{},
		Sessions:     sessions,
		Vault:        webmail.NewMemoryVault(),
		Dialer:       &fakeDialer{wantAddress: "alice@example.test"},
		MasterDialer: masterDialer,
	}
	r := newNativeTestRouter(t, h, sessions)

	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/mailbox/folders", nil)
	req.Header.Set("Authorization", "Bearer "+rawToken)
	r.ServeHTTP(w, req)

	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when MasterDialer denies access, got %d body=%s", w.Code, w.Body.String())
	}
}

func TestMailboxNativeWithoutMasterDialerReturnsReauthRequired(t *testing.T) {
	t.Setenv("URMAIL_DOVECOT_MASTER_SECRET", "")
	sessions := &fakeMailboxSessions{byHash: make(map[string]webmail.Session)}
	rawToken := "no-vault-no-master-token"
	seedDirectMailboxSession(sessions, rawToken, 7, 9, "alice@example.test")

	h := &MailboxNativeHandler{
		Enabled:  true,
		Auth:     &fakeMailboxAuth{},
		Sessions: sessions,
		Vault:    webmail.NewMemoryVault(),
		Dialer:   &fakeDialer{wantAddress: "alice@example.test"},
	}
	r := newNativeTestRouter(t, h, sessions)

	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/mailbox/folders", nil)
	req.Header.Set("Authorization", "Bearer "+rawToken)
	r.ServeHTTP(w, req)

	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 MAILBOX_REAUTH_REQUIRED, got %d body=%s", w.Code, w.Body.String())
	}
}
