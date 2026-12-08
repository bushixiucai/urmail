package handlers

import (
	"context"
	"crypto/md5" //nolint:gosec // Matches PostgreSQL md5(password_hash) password_version binding.
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bushixiucai/urmail/internal/timeutil"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	domainMail "github.com/bushixiucai/urmail/internal/domain/mail"
	"github.com/bushixiucai/urmail/internal/eas"
	"github.com/bushixiucai/urmail/internal/mailboxprincipal"
	"github.com/bushixiucai/urmail/internal/platform/principal"
	"github.com/bushixiucai/urmail/internal/rendercache"
	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/webmail"
)

var (
	// ErrMailboxNotFound reports that the session's (tenant_id, mailbox_id) is missing or inactive.
	ErrMailboxNotFound = errors.New("mailbox not found")
	// ErrFolderNotFound reports that the requested mailbox folder does not exist.
	ErrFolderNotFound = errors.New("mailbox folder not found")
)

func timestamptzTime(v int64) time.Time {
	return timeutil.FromMicro(v)
}

// MailboxNativeHandler serves the native webmail API (IMAP proxy).
// It never consumes a panel session and does not require Roundcube HMAC.
type MailboxNativeHandler struct {
	// MailHost is operator-configured, never inferred from the request Host header.
	MailHost string
	Enabled  bool
	// Auth / Sessions / SelfSettings / ReadOnlyStore back the native webmail
	// handler. In SQLite single-engine mode ReadOnlyStore serves folder and
	// message-summary reads scoped strictly to (session.TenantID, session.MailboxID)
	// without dialing an external IMAP server.
	Auth          MailboxNativeAuth
	Sessions      MailboxNativeSessions
	ReadOnlyStore MailboxReadOnlyStore
	Vault         webmail.CredentialVault
	Dialer        webmail.Dialer
	MasterDialer  MasterIMAPDialer
	Submitter     webmail.Submitter
	// MaySend reports whether this mailbox may submit mail. Nil preserves older routes.
	MaySend func(context.Context, int64, int64) (bool, error)
	// Secrets seals SMTP passwords into mailbox_scheduled_sends.smtp_secret.
	Secrets SecretsBox
	// SendLedger backs the slice-runtime send pipeline, server-side drafts
	// and send receipts (pm-webmail-writepath-1). nil on the PG engine —
	// its path keeps the platform store behind h.Pool.
	SendLedger SendLedger
	// Pool is required for self-service password change (platform transaction).
	Pool *db.Pool
	// Conversation reads use a distinct, tenant-role pool subject to mailbox RLS.
	ConversationPool    *db.Pool
	ConversationFilters *ConversationFilters
	// SelfSettings serves per-mailbox signature, preferences, quota and
	// authorized sending identities; nil keeps those endpoints disabled.
	SelfSettings MailboxSelfSettingsStore
	// Sieve activates persisted mailbox rule scripts; nil keeps rules read-only.
	Sieve SieveActivator
	// StorageRoot locates legacy ManageSieve scripts for read-only preview & takeover.
	StorageRoot string
	// Rules reads and writes the mailbox's own managed Sieve script.
	Rules MailboxRulesStore
	// EAS serves the ActiveSync transport; nil keeps the not-implemented stub.
	EAS *eas.Server
	// RenderKey signs webmail image proxy URLs (and, later, link
	// confirmation tokens). An empty key disables those features: remote
	// images stay blocked and links keep their plain form.
	RenderKey []byte
	// ProtocolValidateOnly turns ProtocolAuth into a side-effect-free
	// credential check: password verification and the rate limiter still
	// run, but no session row is created or revoked, no credential is
	// vaulted and no bearer is minted. The SQLite slice-1 runtime sets this
	// (contract V2 §5: authentication is allowed only as side-effect-free
	// validation); the router's out-of-group gate then denies the unapproved
	// protocol surface. PG mode must leave it false.
	ProtocolValidateOnly bool
	// ImageFetcher downloads proxied images. Nil uses the default fetcher
	// with its SSRF screen and limits; tests inject their own.
	ImageFetcher ImageProxyFetcher
	// RenderCache stores short-lived GetMessage JSON keyed by
	// (mailbox, folder, uid, uid_validity, load_images, ua, viewport).
	// Nil disables caching. HTTP responses still carry Cache-Control:
	// no-store so browsers never keep the body.
	RenderCache *rendercache.Cache
	// HookInvoker evaluates mail.compose.before_send@1 before SMTP submission.
	HookInvoker PluginHookInvoker
}

// MasterIMAPDialer opens an IMAP session on behalf of an authenticated mailbox
// principal using Dovecot master-user authentication.
type MasterIMAPDialer interface {
	DialForPrincipal(ctx context.Context, p principal.Principal, targetAddress string) (webmail.Client, error)
}

// ImageProxyFetcher downloads one remote image for the proxy endpoint.
type ImageProxyFetcher interface {
	// Fetch returns the image bytes and its media type.
	Fetch(ctx context.Context, rawURL string) (data []byte, contentType string, err error)
}

// MailboxNativeAuth looks up active mailbox credentials for login.
type MailboxNativeAuth interface {
	Lookup(ctx context.Context, address string) (tenantID, mailboxID int64, canonicalAddress, passwordHash string, err error)
}

// MailboxReadOnlyStore serves read-only folder and message-summary listings in
// SQLite single-engine mode. Every implementation must enforce tenantID and
// mailboxID ownership derived from the verified session principal.
type MailboxReadOnlyStore interface {
	ListFolders(ctx context.Context, tenantID, mailboxID int64) ([]webmail.Folder, error)
	ListMessages(ctx context.Context, tenantID, mailboxID int64, folder string, opts webmail.ListOpts) (webmail.ListResult, error)
}

// MailboxNativeSessions persists short-lived mailbox bearer tokens.
type MailboxNativeSessions interface {
	// Create inserts a session; remember extends its TTL from 30 minutes to
	// 30 days. Password-version binding and every other check are unchanged.
	Create(ctx context.Context, tokenHash, address, expectedHash string, remember bool) (webmail.Session, error)
	Get(ctx context.Context, tokenHash string) (webmail.Session, error)
	Revoke(ctx context.Context, tokenHash string) error
}

// MailboxNativeSealedSessions persists a bound, encrypted IMAP credential
// alongside remembered mailbox sessions so restarts preserve unlock state.
type MailboxNativeSealedSessions interface {
	CreateWithSecret(ctx context.Context, tokenHash, address, expectedHash string, remember bool, imapSecret string) (webmail.Session, error)
}

type sealedSessionCredential struct {
	TokenHash       string `json:"th"`
	TenantID        int64  `json:"tid"`
	MailboxID       int64  `json:"mid"`
	PasswordVersion string `json:"pv"`
	Password        string `json:"pw"`
}

// StoreMailboxNative adapts sqlc platform queries for native webmail.
type StoreMailboxNative struct {
	Q *store.Queries
}

// Lookup resolves an active mailbox by address.
func (s StoreMailboxNative) Lookup(ctx context.Context, address string) (int64, int64, string, string, error) {
	ctx = isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
	if s.Q == nil {
		return 0, 0, "", "", pgx.ErrNoRows
	}
	row, err := s.Q.PlatformMailboxAuthLookup(ctx, address)
	if err != nil {
		return 0, 0, "", "", err
	}
	return row.TenantID, row.MailboxID, row.Address, row.PasswordHash, nil
}

// Session TTLs passed to the parameterized interval column: 30 minutes by
// default, 30 days when the login asked to remember the session. Both are
// caller constants, never raw user input. The session stays bound to
// password_version in either case.
func mailboxSessionTTL(remember bool) pgtype.Interval {
	if remember {
		return pgtype.Interval{Days: 30, Valid: true}
	}
	return pgtype.Interval{Microseconds: 30 * 60 * 1_000_000, Valid: true}
}

// Create inserts a mailbox_sessions row (same principal table as Roundcube bridge).
func (s StoreMailboxNative) Create(ctx context.Context, tokenHash, address, expectedHash string, remember bool) (webmail.Session, error) {
	return s.CreateWithSecret(ctx, tokenHash, address, expectedHash, remember, "")
}

// CreateWithSecret inserts a mailbox_sessions row with an optional sealed IMAP secret.
func (s StoreMailboxNative) CreateWithSecret(ctx context.Context, tokenHash, address, expectedHash string, remember bool, imapSecret string) (webmail.Session, error) {
	ctx = isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
	if s.Q == nil {
		return webmail.Session{}, pgx.ErrNoRows
	}
	row, err := s.Q.PlatformCreateVerifiedMailboxSession(ctx, store.PlatformCreateVerifiedMailboxSessionParams{
		TokenHash:    tokenHash,
		Ttl:          mailboxSessionTTL(remember),
		ExpectedHash: expectedHash,
		OriginHost:   webmail.OriginHost(ctx),
		Address:      address,
		ImapSecret:   imapSecret,
	})
	if err != nil {
		return webmail.Session{}, err
	}
	return webmail.Session{
		OriginHost:      row.OriginHost,
		TokenHash:       row.TokenHash,
		TenantID:        row.TenantID,
		MailboxID:       row.MailboxID,
		PasswordVersion: row.PasswordVersion,
		IMAPSecret:      row.ImapSecret,
		Address:         address,
		ExpiresAt:       timestamptzTime(row.ExpiresAt),
	}, nil
}

// Get loads a still-valid mailbox session.
func (s StoreMailboxNative) Get(ctx context.Context, tokenHash string) (webmail.Session, error) {
	ctx = isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
	if s.Q == nil {
		return webmail.Session{}, pgx.ErrNoRows
	}
	row, err := s.Q.PlatformGetMailboxSession(ctx, tokenHash)
	if err != nil {
		return webmail.Session{}, err
	}
	return webmail.Session{
		OriginHost:      row.OriginHost,
		TokenHash:       row.TokenHash,
		TenantID:        row.TenantID,
		MailboxID:       row.MailboxID,
		PasswordVersion: row.PasswordVersion,
		IMAPSecret:      row.ImapSecret,
		Address:         row.Address,
		ExpiresAt:       timestamptzTime(row.ExpiresAt),
	}, nil
}

// Revoke marks the session revoked.
func (s StoreMailboxNative) Revoke(ctx context.Context, tokenHash string) error {
	ctx = isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
	if s.Q == nil {
		return nil
	}
	return s.Q.PlatformRevokeMailboxSession(ctx, tokenHash)
}

// GetMailboxSession satisfies middleware.MailboxSessionLookup.
func (s StoreMailboxNative) GetMailboxSession(ctx context.Context, tokenHash string) (webmail.Session, error) {
	return s.Get(ctx, tokenHash)
}

type mailboxNativeLoginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	// Remember extends the session TTL from 30 minutes to 30 days. The session
	// stays bound to password_version, so a password change still revokes it.
	Remember     bool   `json:"remember"`
	TOTPCode     string `json:"totp_code"`
	RecoveryCode string `json:"recovery_code"`
}

// Status reports whether the native webmail API is enabled.
func (h *MailboxNativeHandler) Status(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	host := ""
	if h != nil {
		host = h.MailHost
	}
	c.JSON(http.StatusOK, gin.H{"native": h != nil && h.Enabled, "mail_host": host})
}

func (h *MailboxNativeHandler) requireEnabled(c *gin.Context) bool {
	c.Header("Cache-Control", "no-store")
	if h == nil || !h.Enabled || h.Auth == nil || h.Sessions == nil {
		authError(c, http.StatusServiceUnavailable, "WEBMAIL_DISABLED")
		return false
	}
	return true
}

// CreateSession authenticates a mailbox email+password and returns a bearer token.
// Panel accounts are never accepted here.
func (h *MailboxNativeHandler) CreateSession(c *gin.Context) {
	if !h.requireEnabled(c) {
		return
	}
	var req mailboxNativeLoginRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	address := strings.TrimSpace(strings.ToLower(req.Email))
	password := req.Password
	if address == "" || len(address) > 320 || password == "" || len(password) > 4096 || !utf8.ValidString(password) {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}

	ipKey := "mbox-ip|" + c.ClientIP()
	limiterKey := "mbox|" + c.ClientIP() + "|" + address
	reservation, err := loginAttempts.BeginAttempt(limiterKey, ipKey, DefaultLoginBudgets)
	if err != nil {
		authError(c, http.StatusTooManyRequests, "RATE_LIMITED")
		return
	}
	defer reservation.Discard()

	tenantID, mailboxID, canonical, hash, err := h.Auth.Lookup(c.Request.Context(), address)
	if err != nil {
		if _, verifyErr := domainMail.VerifyPasswordContext(c.Request.Context(), password, dummyMailboxPasswordHash); verifyErr != nil {
			authError(c, 429, "RATE_LIMITED")
			return
		}
		reservation.RecordFailure()
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}
	matches, verifyErr := domainMail.VerifyPasswordContext(c.Request.Context(), password, hash)
	if verifyErr != nil {
		authError(c, 429, "RATE_LIMITED")
		return
	}
	if !matches {
		reservation.RecordFailure()
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}
	if brand, ok := c.Get(middleware.ContextBrandID); ok {
		bound, ok := h.Sessions.(interface {
			BrandTenantMatches(context.Context, int64, int64) bool
		})
		if !ok || !bound.BrandTenantMatches(c, tenantID, brand.(int64)) {
			reservation.RecordFailure()
			authError(c, 403, "BRAND_HOST_TENANT_MISMATCH")
			return
		}
	}
	if h.Pool != nil && mailboxID > 0 {
		mfaState, err := h.mailboxMFAState(c.Request.Context(), tenantID, mailboxID)
		if err != nil {
			authError(c, http.StatusServiceUnavailable, "DB_ERROR")
			return
		}
		if mfaState.MfaEnabled {
			totpCode := strings.TrimSpace(req.TOTPCode)
			recoveryCode := strings.TrimSpace(req.RecoveryCode)
			if totpCode == "" && recoveryCode == "" {
				authError(c, http.StatusUnauthorized, "MAILBOX_MFA_REQUIRED")
				return
			}
			mfaOK := false
			if totpCode != "" && h.Secrets != nil && mfaState.MfaSecret.Valid {
				if secret, decErr := h.Secrets.DecryptString(mfaState.MfaSecret.String); decErr == nil {
					mfaOK = validateTOTP(totpCode, secret)
				}
			} else if recoveryCode != "" {
				if remaining, matched := consumeMailboxRecoveryCode(mfaState.MfaRecoveryCodes, recoveryCode); matched {
					if saveErr := h.setMailboxMFA(c.Request.Context(), store.PlatformSetMailboxMFAConfigParams{
						MfaEnabled:                true,
						MfaSecret:                 mfaState.MfaSecret,
						MfaRecoveryCodes:          remaining,
						TenantID:                  tenantID,
						MailboxID:                 mailboxID,
						ExpectedCredentialVersion: mfaState.CredentialVersion,
					}); saveErr == nil {
						mfaOK = true
					}
				}
			}
			if !mfaOK {
				reservation.RecordFailure()
				authError(c, http.StatusUnauthorized, "MFA_INVALID_CODE")
				return
			}
		}
	}
	reservation.CompleteSuccess()

	token, tokenHash, err := mailboxprincipal.NewToken()
	if err != nil {
		authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
		return
	}
	var imapSecret string
	sealedStore, canSeal := h.Sessions.(MailboxNativeSealedSessions)
	// Seal imap_secret for every active session (both 30m and 30d) so any
	// valid, non-expired token recovers across restarts without re-unlock.
	if h.Secrets != nil && canSeal {
		pwSum := md5.Sum([]byte(hash)) //nolint:gosec // Matches PostgreSQL md5(password_hash) password_version binding.
		env := sealedSessionCredential{
			TokenHash:       tokenHash,
			TenantID:        tenantID,
			MailboxID:       mailboxID,
			PasswordVersion: fmt.Sprintf("%x", pwSum),
			Password:        password,
		}
		if rawEnv, marshalErr := json.Marshal(env); marshalErr == nil { //nolint:gosec // G117: env is immediately AEAD-sealed via SecretsBox before storage.
			if sealed, encErr := h.Secrets.EncryptString(string(rawEnv)); encErr == nil {
				imapSecret = sealed
			}
		}
	}
	var session webmail.Session
	if canSeal {
		session, err = sealedStore.CreateWithSecret(c.Request.Context(), tokenHash, canonical, hash, req.Remember, imapSecret)
	} else {
		session, err = h.Sessions.Create(c.Request.Context(), tokenHash, canonical, hash, req.Remember)
	}
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
			return
		}
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	if session.TenantID == 0 {
		session.TenantID = tenantID
	}
	if session.MailboxID == 0 {
		session.MailboxID = mailboxID
	}
	if session.Address == "" {
		session.Address = canonical
	}
	if h.Vault != nil {
		if bounded, ok := h.Vault.(webmail.SessionVault); ok {
			if bounded.PutSession(session, password) != nil {
				_ = h.Sessions.Revoke(c.Request.Context(), tokenHash)
				authError(c, 429, "RATE_LIMITED")
				return
			}
		} else {
			h.Vault.Put(tokenHash, password)
		}
	}
	maxAge := int(time.Until(session.ExpiresAt).Seconds())
	if maxAge <= 0 {
		if req.Remember {
			maxAge = 30 * 24 * 3600
		} else {
			maxAge = 30 * 60
		}
	}
	middleware.SetMailboxSessionCookie(c, token, maxAge)
	csrfToken, csrfErr := randomHexToken()
	if csrfErr == nil {
		middleware.SetCSRFCookie(c, csrfToken, maxAge)
	}
	resp := gin.H{
		"token":      token,
		"expires_at": session.ExpiresAt.UTC().Format(time.RFC3339),
		"address":    session.Address,
	}
	if csrfToken != "" {
		resp["csrf_token"] = csrfToken
	}
	c.JSON(http.StatusOK, resp)
}

// ListFolders returns IMAP folders for the authenticated mailbox principal.
func (h *MailboxNativeHandler) ListFolders(c *gin.Context) {
	if h.ReadOnlyStore != nil {
		if !h.requireEnabled(c) {
			return
		}
		session, ok := middleware.GetMailboxSession(c)
		if !ok || session.TenantID <= 0 || session.MailboxID <= 0 {
			authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
			return
		}
		folders, err := h.ReadOnlyStore.ListFolders(c.Request.Context(), session.TenantID, session.MailboxID)
		if err != nil {
			if errors.Is(err, ErrMailboxNotFound) {
				authError(c, http.StatusNotFound, "MAILBOX_NOT_FOUND")
				return
			}
			authError(c, http.StatusServiceUnavailable, "DB_ERROR")
			return
		}
		if folders == nil {
			folders = []webmail.Folder{}
		}
		c.JSON(http.StatusOK, gin.H{"folders": folders})
		return
	}
	client, session, ok := h.dialIMAP(c)
	if !ok {
		return
	}
	defer func() { _ = client.Close() }()
	h.wakeDueSnoozes(c.Request.Context(), session, client)
	folders, err := client.ListFolders(c.Request.Context())
	if err != nil {
		authError(c, http.StatusBadGateway, "IMAP_UNAVAILABLE")
		return
	}
	filtered := make([]webmail.Folder, 0, len(folders))
	for _, f := range folders {
		lowerName := strings.ToLower(strings.TrimSpace(f.Name))
		if lowerName == "dovecot" || strings.HasPrefix(lowerName, "dovecot.") {
			continue
		}
		filtered = append(filtered, f)
	}
	folders = filtered
	if c.Query("with_counts") == "1" {
		if statusReader, ok := client.(webmail.FolderStatusReader); ok {
			for i := range folders {
				skip := false
				for _, fl := range folders[i].Flags {
					if strings.EqualFold(fl, `\Noselect`) {
						skip = true
						break
					}
				}
				if skip {
					continue
				}
				if msgs, unseen, countErr := statusReader.FolderCounts(c.Request.Context(), folders[i].Name); countErr == nil {
					m, u := msgs, unseen
					folders[i].Messages = &m
					folders[i].Unseen = &u
				}
			}
		}
	}
	c.JSON(http.StatusOK, gin.H{"folders": folders})
}

// dialIMAP opens an authenticated IMAP client using the vaulted session password,
// falling back to Dovecot master-user authentication when no plaintext password
// is present in the session vault (e.g. MFA, Push 2FA, SSO, or /auth/me sessions).
// On failure it has already written the HTTP error response.
func (h *MailboxNativeHandler) dialIMAP(c *gin.Context) (webmail.Client, webmail.Session, bool) {
	if !h.requireEnabled(c) {
		return nil, webmail.Session{}, false
	}
	if h.Dialer == nil && h.MasterDialer == nil {
		authError(c, http.StatusServiceUnavailable, "WEBMAIL_DISABLED")
		return nil, webmail.Session{}, false
	}
	session, ok := middleware.GetMailboxSession(c)
	if !ok {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return nil, webmail.Session{}, false
	}
	masterDialer := h.resolveMasterDialer(session.Address)
	if h.Vault == nil && masterDialer == nil {
		authError(c, http.StatusServiceUnavailable, "WEBMAIL_DISABLED")
		return nil, webmail.Session{}, false
	}
	if h.Dialer != nil {
		if password, ok := recoverSessionPassword(c, h.Vault, h.Secrets); ok {
			client, err := h.Dialer.Dial(c.Request.Context(), session.Address, password)
			if err != nil {
				authError(c, http.StatusBadGateway, "IMAP_UNAVAILABLE")
				return nil, webmail.Session{}, false
			}
			return client, session, true
		}
	}
	if masterDialer != nil {
		p := principal.Principal{
			TenantID:  session.TenantID,
			MailboxID: session.MailboxID,
			SubType:   principal.SubTypeMailbox,
			AuthType:  principal.AuthTypeSession,
		}
		client, err := masterDialer.DialForPrincipal(c.Request.Context(), p, session.Address)
		if err != nil {
			if errors.Is(err, webmail.ErrMasterDialDenied) {
				authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
			} else {
				authError(c, http.StatusBadGateway, "IMAP_UNAVAILABLE")
			}
			return nil, webmail.Session{}, false
		}
		return client, session, true
	}
	authError(c, http.StatusUnauthorized, "MAILBOX_REAUTH_REQUIRED")
	return nil, webmail.Session{}, false
}

func (h *MailboxNativeHandler) resolveMasterDialer(targetAddress string) MasterIMAPDialer {
	if h.MasterDialer != nil {
		return h.MasterDialer
	}
	nd, ok := h.Dialer.(webmail.NetDialer)
	if !ok || strings.TrimSpace(nd.Addr) == "" {
		return nil
	}
	masterSecret := strings.TrimSpace(os.Getenv("URMAIL_DOVECOT_MASTER_SECRET"))
	if masterSecret == "" && h.Secrets != nil {
		if deriver, ok := h.Secrets.(interface{ DeriveKey(string) []byte }); ok {
			if derived := deriver.DeriveKey("urmail-dovecot-master-user-v1"); len(derived) > 0 {
				masterSecret = hex.EncodeToString(derived)
			}
		}
	}
	if masterSecret == "" {
		return nil
	}
	masterUser := strings.TrimSpace(os.Getenv("URMAIL_DOVECOT_MASTER_USER"))
	if masterUser == "" {
		masterUser = "urmail-master"
	}
	return webmail.MasterUserDialer{
		Addr:                  nd.Addr,
		MasterUser:            masterUser,
		MasterSecret:          masterSecret,
		Timeout:               nd.Timeout,
		TLS:                   nd.TLS,
		DialContext:           nd.DialContext,
		LoopbackPolicy:        nd.LoopbackPolicy,
		DateIndex:             nd.DateIndex,
		AuthenticationSecrets: nd.AuthenticationSecrets,
		AllowedAddressCheck: func(_ context.Context, p principal.Principal, addr string) bool {
			return p.MailboxID > 0 && p.TenantID > 0 && strings.EqualFold(addr, targetAddress)
		},
	}
}

func (h *MailboxNativeHandler) vaultPassword(c *gin.Context) (string, bool) {
	pw, ok := recoverSessionPassword(c, h.Vault, h.Secrets)
	if !ok {
		authError(c, http.StatusUnauthorized, "MAILBOX_REAUTH_REQUIRED")
		return "", false
	}
	return pw, true
}

func recoverSessionPassword(c *gin.Context, vault webmail.CredentialVault, secrets SecretsBox) (string, bool) {
	if vault == nil {
		return "", false
	}
	tokenHash, _ := c.Get(middleware.ContextMailboxTokenHash)
	hash, _ := tokenHash.(string)
	session, hasSess := middleware.GetMailboxSession(c)
	if hash == "" && hasSess {
		hash = session.TokenHash
	}
	if password, ok := vault.Get(hash); ok && password != "" {
		return password, true
	}
	if hasSess && session.IMAPSecret != "" && secrets != nil {
		if plain, decErr := secrets.DecryptString(session.IMAPSecret); decErr == nil {
			var env sealedSessionCredential
			if json.Unmarshal([]byte(plain), &env) == nil &&
				env.Password != "" &&
				subtle.ConstantTimeCompare([]byte(env.TokenHash), []byte(hash)) == 1 &&
				env.TenantID == session.TenantID &&
				env.MailboxID == session.MailboxID &&
				subtle.ConstantTimeCompare([]byte(env.PasswordVersion), []byte(session.PasswordVersion)) == 1 {
				if bounded, isBounded := vault.(webmail.SessionVault); isBounded {
					_ = bounded.PutSession(session, env.Password)
				} else {
					vault.Put(hash, env.Password)
				}
				return env.Password, true
			}
		}
	}
	return "", false
}

func (h *MailboxNativeHandler) folderParam(c *gin.Context) (string, bool) {
	name, err := webmail.DecodeFolderName(c.Param("name"))
	if err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return "", false
	}
	return name, true
}

func bearerToken(c *gin.Context) string {
	authHeader := c.GetHeader("Authorization")
	parts := strings.SplitN(authHeader, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return ""
	}
	return strings.TrimSpace(parts[1])
}

// DeleteSession revokes the bearer token and clears the in-memory IMAP secret.
func (h *MailboxNativeHandler) DeleteSession(c *gin.Context) {
	if !h.requireEnabled(c) {
		return
	}
	tokenHash, _ := c.Get(middleware.ContextMailboxTokenHash)
	hash, _ := tokenHash.(string)
	if h.Vault != nil && hash != "" {
		h.Vault.Delete(hash)
	}
	if hash != "" && h.Sessions != nil {
		if err := h.Sessions.Revoke(c.Request.Context(), hash); err != nil {
			authError(c, 503, "DB_ERROR")
			return
		}
	}
	middleware.ClearMailboxSessionCookie(c)
	clearSieveCookie(c)
	if _, hasAdmin := middleware.ReadAdminSessionCookie(c); !hasAdmin {
		middleware.ClearCSRFCookie(c)
	}
	c.JSON(http.StatusOK, gin.H{"revoked": true})
}

// BrandTenantMatches preserves the current brand boundary for native sessions.
func (s StoreMailboxNative) BrandTenantMatches(ctx context.Context, tenant, brand int64) bool {
	ctx = isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
	if s.Q == nil {
		return false
	}
	ok, err := s.Q.PlatformTenantBrandMatches(ctx, store.PlatformTenantBrandMatchesParams{ID: tenant, BrandID: brand})
	return err == nil && ok
}
