package handlers

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"os"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/pquerna/otp/totp"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	domainMail "github.com/bushixiucai/urmail/internal/domain/mail"
	"github.com/bushixiucai/urmail/internal/domain/panelpassword"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
	"github.com/bushixiucai/urmail/internal/secrets"
)

// ErrSetupAlreadyInitialized is returned when cold-start setup has already completed.
var ErrSetupAlreadyInitialized = errors.New("instance is already initialized")

// ErrSetupEmailDomainMismatch is returned when the first administrator address is
// not on the primary domain: that mailbox could not exist.
var ErrSetupEmailDomainMismatch = errors.New("administrator email must be an address on the primary domain")

var (
	runtimeSetupTokenMu sync.RWMutex
	runtimeSetupToken   string
)

// SetRuntimeSetupToken stores an ephemeral one-time setup token in process memory.
func SetRuntimeSetupToken(token string) {
	runtimeSetupTokenMu.Lock()
	defer runtimeSetupTokenMu.Unlock()
	runtimeSetupToken = strings.TrimSpace(token)
}

// GetRuntimeSetupToken returns the configured setup token from process memory or URMAIL_SETUP_TOKEN.
func GetRuntimeSetupToken() string {
	if env := strings.TrimSpace(os.Getenv("URMAIL_SETUP_TOKEN")); env != "" {
		return env
	}
	runtimeSetupTokenMu.RLock()
	defer runtimeSetupTokenMu.RUnlock()
	return runtimeSetupToken
}

// EnsureStartupSetupToken checks whether the database is initialized; if not,
// and URMAIL_SETUP_TOKEN is unset, it generates a random 32-byte hex token,
// registers it in process memory/env, and returns it for startup logging.
func EnsureStartupSetupToken(ctx context.Context, pool *db.Pool) (string, bool, error) {
	if strings.TrimSpace(os.Getenv("URMAIL_SETUP_TOKEN")) != "" {
		return "", false, nil
	}
	if pool == nil {
		return "", false, nil
	}
	st, err := (&PGSetupBootstrapStore{Pool: pool}).GetSetupState(ctx)
	if err != nil {
		return "", false, err
	}
	if st.Initialized {
		return "", false, nil
	}
	tok, err := randomHexToken()
	if err != nil {
		return "", false, err
	}
	SetRuntimeSetupToken(tok)
	_ = os.Setenv("URMAIL_SETUP_TOKEN", tok)
	return tok, true, nil
}

// SetupState describes whether the instance has completed initial setup.
type SetupState struct {
	Initialized bool `json:"initialized"`
}

// SetupBootstrapInput contains validated parameters for cold-start initialization.
type SetupBootstrapInput struct {
	Domain             string
	Email              string
	MailboxHash        string
	PanelHash          string
	BrandName          string
	EncryptedMFASecret string
	CloudflareToken    string
	MasterKeyPath      string
}

// SetupBootstrapResult contains the IDs created during cold-start initialization.
type SetupBootstrapResult struct {
	TenantID  int64 `json:"tenant_id"`
	DomainID  int64 `json:"domain_id"`
	MailboxID int64 `json:"mailbox_id"`
	UserID    int64 `json:"user_id"`
}

// SetupBootstrapStore persists cold-start setup state and initial super_admin entities.
type SetupBootstrapStore interface {
	GetSetupState(ctx context.Context) (SetupState, error)
	Bootstrap(ctx context.Context, in SetupBootstrapInput) (SetupBootstrapResult, error)
}

// PGSetupBootstrapStore implements SetupBootstrapStore using PostgreSQL.
type PGSetupBootstrapStore struct {
	Pool *db.Pool
}

// GetSetupState reads identity.setup_state with a fallback check on domains/admin_profiles.
func (s *PGSetupBootstrapStore) GetSetupState(ctx context.Context) (SetupState, error) {
	if s == nil || s.Pool == nil {
		return SetupState{}, errors.New("platform pool is nil")
	}
	var initialized bool
	err := s.Pool.QueryRow(ctx, `SELECT initialized FROM identity.setup_state WHERE id = 1`).Scan(&initialized)
	if err == nil && initialized {
		return SetupState{Initialized: true}, nil
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) && !errors.Is(err, sql.ErrNoRows) {
		return SetupState{}, err
	}
	var exists bool
	if err := s.Pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM public.domains) OR EXISTS(SELECT 1 FROM identity.admin_profiles)`,
	).Scan(&exists); err != nil {
		return SetupState{}, err
	}
	return SetupState{Initialized: exists}, nil
}

// Bootstrap atomically creates the primary domain, initial super_admin mailbox,
// linked user/admin profile, and marks identity.setup_state.initialized = true.
func (s *PGSetupBootstrapStore) Bootstrap(ctx context.Context, in SetupBootstrapInput) (SetupBootstrapResult, error) {
	if s == nil || s.Pool == nil {
		return SetupBootstrapResult{}, errors.New("platform pool is nil")
	}
	ctx = isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
	tx, err := s.Pool.PlatformTx(ctx)
	if err != nil {
		return SetupBootstrapResult{}, fmt.Errorf("begin setup bootstrap tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var already bool
	err = tx.QueryRow(ctx, `SELECT initialized FROM identity.setup_state WHERE id = 1 FOR UPDATE`).Scan(&already)
	if err == nil && already {
		return SetupBootstrapResult{}, ErrSetupAlreadyInitialized
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) && !errors.Is(err, sql.ErrNoRows) {
		return SetupBootstrapResult{}, err
	}
	var existing bool
	if err := tx.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM public.domains) OR EXISTS(SELECT 1 FROM identity.admin_profiles)`,
	).Scan(&existing); err != nil {
		return SetupBootstrapResult{}, err
	}
	if existing {
		return SetupBootstrapResult{}, ErrSetupAlreadyInitialized
	}

	// The administrator is the mailbox account, so its address must live on the
	// primary domain being created.
	if _, emailDomain, hasAt := strings.Cut(strings.ToLower(strings.TrimSpace(in.Email)), "@"); !hasAt || emailDomain != strings.ToLower(strings.TrimSpace(in.Domain)) {
		return SetupBootstrapResult{}, ErrSetupEmailDomainMismatch
	}

	brandName := strings.TrimSpace(in.BrandName)
	if brandName == "" {
		brandName = "urMail"
	}
	var brandID int64
	if err := tx.QueryRow(ctx, `
		INSERT INTO public.brands (slug, name)
		VALUES ('default', $1)
		ON CONFLICT (slug) DO UPDATE SET name = EXCLUDED.name
		RETURNING id`, brandName).Scan(&brandID); err != nil {
		return SetupBootstrapResult{}, fmt.Errorf("upsert default brand: %w", err)
	}

	var tenantID int64
	if err := tx.QueryRow(ctx, `
		INSERT INTO public.tenants (brand_id, name, slug, status)
		VALUES ($1, $2, 'default', 'active')
		ON CONFLICT (brand_id, slug) DO UPDATE SET status = 'active', name = EXCLUDED.name
		RETURNING id`, brandID, brandName).Scan(&tenantID); err != nil {
		return SetupBootstrapResult{}, fmt.Errorf("upsert default tenant: %w", err)
	}

	verTok, _ := randomHexToken()
	dkim, dkimErr := domainMail.GenerateDKIMKeypair("mail")
	if dkimErr != nil {
		return SetupBootstrapResult{}, fmt.Errorf("generate primary domain dkim: %w", dkimErr)
	}
	cfToken := strings.TrimSpace(in.CloudflareToken)
	dnsSetupMode := "manual"
	if cfToken != "" {
		dnsSetupMode = "provider"
	}
	var domainID int64
	if err := tx.QueryRow(ctx, `
		INSERT INTO public.domains (
			tenant_id, fqdn, mode, status, verified_at, verification_token, tls_mode,
			dkim_selector, dkim_private_key, provisioning_state, dns_setup_mode
		)
		VALUES ($1, $2, 'delegated', 'active', now(), $3, 'letsencrypt', 'mail', $4, 'pending', $5)
		RETURNING id`, tenantID, in.Domain, verTok, dkim.PrivateKey, dnsSetupMode).Scan(&domainID); err != nil {
		return SetupBootstrapResult{}, fmt.Errorf("create primary domain: %w", err)
	}

	if cfToken != "" && strings.TrimSpace(in.MasterKeyPath) != "" {
		box, boxErr := secrets.Load(in.MasterKeyPath)
		if boxErr != nil {
			return SetupBootstrapResult{}, fmt.Errorf("load master key for cloudflare token: %w", boxErr)
		}
		secretJSON, _ := json.Marshal(map[string]string{"api_token": cfToken})
		encSecret, encErr := box.EncryptString(string(secretJSON))
		if encErr != nil {
			return SetupBootstrapResult{}, fmt.Errorf("encrypt cloudflare token: %w", encErr)
		}
		var credID int64
		if err := tx.QueryRow(ctx, `
			SELECT urmail_save_platform_dns_credential($1, 'Cloudflare', 'cloudflare', $2)::bigint`,
			tenantID, encSecret).Scan(&credID); err != nil {
			return SetupBootstrapResult{}, fmt.Errorf("save platform cloudflare credential: %w", err)
		}
		if _, err := tx.Exec(ctx, `
			SELECT urmail_bind_domain_dns_credential($1, $2, 'cloudflare', $3, '', $4, $5, true)`,
			tenantID, domainID, in.Domain, encSecret, credID); err != nil {
			return SetupBootstrapResult{}, fmt.Errorf("bind primary domain cloudflare credential: %w", err)
		}
	}

	localPart := in.Email
	if at := strings.IndexByte(in.Email, '@'); at > 0 {
		localPart = in.Email[:at]
	}
	var mailboxID int64
	if err := tx.QueryRow(ctx, `
		INSERT INTO public.mailboxes (tenant_id, domain_id, local_part, address, display_name, password_hash, quota_bytes, status, send_enabled)
		VALUES ($1, $2, $3, $4, 'Administrator', $5, 0, 'active', true)
		RETURNING id`, tenantID, domainID, localPart, in.Email, in.MailboxHash).Scan(&mailboxID); err != nil {
		return SetupBootstrapResult{}, fmt.Errorf("create super_admin mailbox: %w", err)
	}

	var userID int64
	if err := tx.QueryRow(ctx, `
		INSERT INTO public.users (email, password_hash, display_name, status, mfa_secret, mfa_enabled)
		VALUES ($1, $2, 'Administrator', 'active', NULLIF($3, ''), false)
		ON CONFLICT (email) DO UPDATE
		SET password_hash = EXCLUDED.password_hash,
		    status = 'active',
		    mfa_secret = COALESCE(NULLIF($3, ''), public.users.mfa_secret)
		RETURNING id`, in.Email, in.PanelHash, in.EncryptedMFASecret).Scan(&userID); err != nil {
		return SetupBootstrapResult{}, fmt.Errorf("upsert admin user: %w", err)
	}

	if _, err := tx.Exec(ctx, `UPDATE public.mailboxes SET user_id = $2, updated_at = now() WHERE id = $1`, mailboxID, userID); err != nil {
		return SetupBootstrapResult{}, fmt.Errorf("link mailbox to admin user: %w", err)
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO identity.admin_profiles (user_id, mailbox_id, role_preset, is_super_admin, permissions, domain_scope)
		VALUES ($1, $2, $3, true, '{}'::text[], $4)
		ON CONFLICT (user_id) DO UPDATE
		SET mailbox_id = EXCLUDED.mailbox_id,
		    role_preset = EXCLUDED.role_preset,
		    is_super_admin = true,
		    domain_scope = EXCLUDED.domain_scope,
		    updated_at = now()`,
		userID, mailboxID, rbac.PresetSuperAdmin, rbac.DomainScopeAll); err != nil {
		return SetupBootstrapResult{}, fmt.Errorf("create admin_profile: %w", err)
	}

	if _, err := tx.Exec(ctx, `INSERT INTO public.platform_admins (user_id) VALUES ($1) ON CONFLICT (user_id) DO NOTHING`, userID); err != nil {
		return SetupBootstrapResult{}, fmt.Errorf("grant platform_admin: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO public.user_tenant_roles (user_id, tenant_id, role)
		VALUES ($1, $2, 'owner')
		ON CONFLICT (user_id, tenant_id) DO UPDATE SET role = 'owner'`, userID, tenantID); err != nil {
		return SetupBootstrapResult{}, fmt.Errorf("grant tenant owner: %w", err)
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO identity.setup_state (id, initialized, primary_domain, initial_admin_email, initialized_at, updated_at)
		VALUES (1, true, $1, $2, now(), now())
		ON CONFLICT (id) DO UPDATE
		SET initialized = true,
		    primary_domain = EXCLUDED.primary_domain,
		    initial_admin_email = EXCLUDED.initial_admin_email,
		    initialized_at = COALESCE(identity.setup_state.initialized_at, now()),
		    updated_at = now()`, in.Domain, in.Email); err != nil {
		return SetupBootstrapResult{}, fmt.Errorf("update setup_state: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return SetupBootstrapResult{}, fmt.Errorf("commit setup bootstrap: %w", err)
	}
	return SetupBootstrapResult{
		TenantID:  tenantID,
		DomainID:  domainID,
		MailboxID: mailboxID,
		UserID:    userID,
	}, nil
}

// SetupBootstrapHandler serves cold-start initialization endpoints:
// GET /api/v1/setup/status and POST /api/v1/setup/bootstrap.
type SetupBootstrapHandler struct {
	Store      SetupBootstrapStore
	Secrets    SecretsBox
	Issuer     string
	SetupToken string
}

// RegisterRoutes mounts the cold-start setup endpoints onto r.
func (h *SetupBootstrapHandler) RegisterRoutes(r gin.IRouter) {
	if r == nil {
		return
	}
	r.GET("/setup/status", h.Status)
	r.POST("/setup/bootstrap", h.Bootstrap)
}

func (h *SetupBootstrapHandler) effectiveSetupToken() string {
	if strings.TrimSpace(h.SetupToken) != "" {
		return strings.TrimSpace(h.SetupToken)
	}
	return GetRuntimeSetupToken()
}

// Status reports whether the instance is initialized and whether /setup is enabled.
func (h *SetupBootstrapHandler) Status(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if h.Store == nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	st, err := h.Store.GetSetupState(c.Request.Context())
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"initialized":   st.Initialized,
		"setup_enabled": !st.Initialized && h.effectiveSetupToken() != "",
	})
}

type setupBootstrapRequest struct {
	Domain    string `json:"domain"`
	Email     string `json:"email"`
	Password  string `json:"password"`
	BrandName string `json:"brand_name"`
}

// Bootstrap initializes the primary domain, first super_admin mailbox, and
// initial TOTP enrollment secret when authenticated with X-Setup-Token.
func (h *SetupBootstrapHandler) Bootstrap(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if h.Store == nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}

	expected := h.effectiveSetupToken()
	supplied := strings.TrimSpace(c.GetHeader("X-Setup-Token"))
	if expected == "" || subtle.ConstantTimeCompare([]byte(supplied), []byte(expected)) != 1 {
		authError(c, http.StatusUnauthorized, "INVALID_SETUP_TOKEN")
		return
	}

	st, err := h.Store.GetSetupState(c.Request.Context())
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	if st.Initialized {
		authError(c, http.StatusConflict, "ALREADY_INITIALIZED")
		return
	}

	var req setupBootstrapRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	domain := strings.TrimSpace(strings.ToLower(req.Domain))
	email := strings.TrimSpace(strings.ToLower(req.Email))
	password := req.Password
	if domain == "" || !strings.Contains(domain, ".") || strings.ContainsAny(domain, " /@") {
		authError(c, http.StatusBadRequest, "INVALID_DOMAIN")
		return
	}
	addr, err := mail.ParseAddress(email)
	if err != nil || strings.ToLower(addr.Address) != email {
		authError(c, http.StatusBadRequest, "INVALID_EMAIL")
		return
	}
	if len(password) < 8 || len(password) > 4096 || !utf8.ValidString(password) {
		authError(c, http.StatusBadRequest, "INVALID_PASSWORD")
		return
	}

	mailboxHash, err := domainMail.HashPassword(password)
	if err != nil {
		authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
		return
	}
	panelHash, err := panelpassword.Hash(password)
	if err != nil {
		authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
		return
	}

	issuer := strings.TrimSpace(h.Issuer)
	if issuer == "" {
		issuer = mfaIssuer
	}
	key, err := totp.Generate(totp.GenerateOpts{
		Issuer:      issuer,
		AccountName: email,
	})
	if err != nil {
		authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
		return
	}
	storedSecret := key.Secret()
	if h.Secrets != nil {
		enc, encErr := h.Secrets.EncryptString(storedSecret)
		if encErr != nil {
			authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
			return
		}
		storedSecret = enc
	}

	res, err := h.Store.Bootstrap(c.Request.Context(), SetupBootstrapInput{
		Domain:             domain,
		Email:              email,
		MailboxHash:        mailboxHash,
		PanelHash:          panelHash,
		BrandName:          req.BrandName,
		EncryptedMFASecret: storedSecret,
	})
	if errors.Is(err, ErrSetupAlreadyInitialized) {
		authError(c, http.StatusConflict, "ALREADY_INITIALIZED")
		return
	}
	if errors.Is(err, ErrSetupEmailDomainMismatch) {
		authError(c, http.StatusBadRequest, "INVALID_EMAIL")
		return
	}
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}

	// Burn ephemeral runtime token after successful initialization.
	SetRuntimeSetupToken("")

	c.JSON(http.StatusOK, gin.H{
		"initialized":          true,
		"domain":               domain,
		"email":                email,
		"tenant_id":            res.TenantID,
		"domain_id":            res.DomainID,
		"mailbox_id":           res.MailboxID,
		"user_id":              res.UserID,
		"mfa_secret":           key.Secret(),
		"mfa_provisioning_uri": key.URL(),
	})
}
