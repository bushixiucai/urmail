package gateway

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	"github.com/bushixiucai/urmail/internal/domain/rbac"
	"github.com/bushixiucai/urmail/internal/platform/principal"
	"github.com/bushixiucai/urmail/internal/platform/ratelimit"
	"github.com/bushixiucai/urmail/internal/platform/webhooks"
	"github.com/bushixiucai/urmail/internal/services/compliance/grants"
	"github.com/bushixiucai/urmail/internal/services/identity/apikey"
	"github.com/bushixiucai/urmail/internal/services/identity/oauth"
	"github.com/bushixiucai/urmail/internal/services/identity/pat"
	"github.com/bushixiucai/urmail/internal/services/identity/sso"
	"github.com/bushixiucai/urmail/internal/services/integration/marketplace"
	"github.com/bushixiucai/urmail/internal/services/integration/outbox"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/integration/webhook"
	"github.com/bushixiucai/urmail/internal/services/mailbox/external"
	"github.com/bushixiucai/urmail/internal/services/mailbox/openmail"
	"github.com/bushixiucai/urmail/internal/services/mailbox/profile"
	"github.com/bushixiucai/urmail/internal/services/messaging/send"
	opsopenapi "github.com/bushixiucai/urmail/internal/services/ops/openapi"
	"github.com/bushixiucai/urmail/internal/services/provisioning/admin"
)

func bootstrapFromDatabase(ctx context.Context, opts Options, signer principal.Signer, logger *zap.Logger) (*OpenAPIDeps, *pgxpool.Pool, *pgxpool.Pool, *outbox.Relay, error) {
	if strings.TrimSpace(opts.DatabaseURL) == "" {
		return opts.OpenAPI, nil, nil, nil, nil
	}

	pool, err := pgxpool.New(ctx, opts.DatabaseURL)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("gateway: connect postgres: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, nil, nil, nil, fmt.Errorf("gateway: ping postgres: %w", err)
	}

	platformPool := pool
	if platURL := strings.TrimSpace(opts.PlatformDatabaseURL); platURL != "" {
		pp, err := pgxpool.New(ctx, platURL)
		if err != nil {
			pool.Close()
			return nil, nil, nil, nil, fmt.Errorf("gateway: connect platform postgres: %w", err)
		}
		if err := pp.Ping(ctx); err != nil {
			pp.Close()
			pool.Close()
			return nil, nil, nil, nil, fmt.Errorf("gateway: ping platform postgres: %w", err)
		}
		platformPool = pp
	}
	closePools := func() {
		if platformPool != nil && platformPool != pool {
			platformPool.Close()
		}
		pool.Close()
	}

	pepper := strings.TrimSpace(opts.APIKeyPepper)
	if pepper == "" {
		pepper = strings.TrimSpace(opts.PrincipalSecret)
	}
	if pepper == "" {
		closePools()
		return nil, nil, nil, nil, errors.New("gateway: APIKeyPepper or PrincipalSecret must be configured when DatabaseURL is set")
	}

	apiKeySvc, err := apikey.NewService(apikey.NewPGStore(platformPool), pepper)
	if err != nil {
		closePools()
		return nil, nil, nil, nil, err
	}
	patSvc, err := pat.NewService(pat.NewPGStore(platformPool), pepper)
	if err != nil {
		closePools()
		return nil, nil, nil, nil, err
	}
	oauthSvc, err := oauth.NewService(oauth.NewPGStore(platformPool), pepper)
	if err != nil {
		closePools()
		return nil, nil, nil, nil, err
	}
	adminSvc, err := admin.New(admin.NewPGStore(platformPool))
	if err != nil {
		closePools()
		return nil, nil, nil, nil, err
	}

	cipherKey := sha256.Sum256([]byte(pepper))
	cipher, err := sso.NewAESGCMCipher(cipherKey[:])
	if err != nil {
		closePools()
		return nil, nil, nil, nil, err
	}
	ssoSvc, err := sso.NewService(sso.Options{
		Store:       sso.NewPGStore(pool),
		Provisioner: &pgSSOProvisioner{pool: platformPool},
		Cipher:      cipher,
	})
	if err != nil {
		closePools()
		return nil, nil, nil, nil, err
	}

	outboxStore := outbox.NewPGStore(platformPool)
	sendStore := send.NewPGStore(pool)
	sendSvc, err := send.New(send.Options{
		Directory:           sendStore,
		MailboxSender:       &pgMailboxSender{pool: pool},
		TransactionalSender: &pgTransactionalSender{store: sendStore},
		SuppressionChecker:  &pgSuppressionChecker{pool: pool},
		RateQuotaLimiter:    &pgSendQuotaLimiter{pool: pool},
		Outbox:              &pgOutboxPublisher{pool: pool, pub: outbox.NewPublisher()},
	})
	if err != nil {
		closePools()
		return nil, nil, nil, nil, err
	}

	grantsSvc, err := grants.New(grants.NewPGStore(pool), nil)
	if err != nil {
		closePools()
		return nil, nil, nil, nil, err
	}
	openMailSvc, err := openmail.New(openmail.Options{
		Store:      openmail.NewPGStore(pool),
		Authorizer: grantsSvc,
	})
	if err != nil {
		closePools()
		return nil, nil, nil, nil, err
	}
	profileSvc, err := profile.NewService(profile.NewPGStore(pool), &profile.GovernancePolicy{})
	if err != nil {
		closePools()
		return nil, nil, nil, nil, err
	}
	extCipher, err := external.NewEnvelopeCipher(cipherKey[:])
	if err != nil {
		closePools()
		return nil, nil, nil, nil, err
	}
	extOAuthMgr, err := external.NewBYOOAuthManager(external.BYOOAuthConfig{
		Store:       external.NewMemoryOAuthAppStore(),
		Cipher:      extCipher,
		StateSecret: cipherKey[:],
	})
	if err != nil {
		closePools()
		return nil, nil, nil, nil, err
	}

	webhookDispatcher, err := webhook.NewDispatcher(webhook.NewPGStore(pool), webhook.Config{
		SecretEncryptor: func(_ context.Context, plaintext string) (string, error) {
			return cipher.Encrypt([]byte(plaintext))
		},
		SecretDecryptor: func(_ context.Context, encrypted string) ([]byte, error) {
			if strings.HasPrefix(encrypted, "whsec_") {
				return []byte(encrypted), nil
			}
			return cipher.Decrypt(encrypted)
		},
	})
	if err != nil {
		closePools()
		return nil, nil, nil, nil, err
	}

	pluginSvc, err := plugin.NewService(plugin.NewPGStore(pool), &pgPluginClientBinder{oauth: oauthSvc})
	if err != nil {
		closePools()
		return nil, nil, nil, nil, err
	}
	marketplaceSvc, err := marketplace.New(marketplace.Options{
		LocalCatalog: plugin.BuiltInMarketplaceCatalog(),
		Store:        marketplace.NewPGStore(pool),
	})
	if err != nil {
		closePools()
		return nil, nil, nil, nil, err
	}
	opsSvc, err := opsopenapi.New(opsopenapi.NewPGStore(platformPool), nil)
	if err != nil {
		closePools()
		return nil, nil, nil, nil, err
	}

	pluginInternalSecret := derivePluginInternalSecret(opts.PrincipalSecret, pepper)
	pluginEventClient := &http.Client{Timeout: 3 * time.Second}

	relay, err := outbox.NewRelay(
		outboxStore,
		func(ctx context.Context, ev outbox.Event) error {
			if err := webhookDispatcher.DispatchEvent(ctx, ev.TenantID, ev.ID, ev.EventType, ev.Payload); err != nil {
				return err
			}
			forwardOutboxEventToTelegramPlugin(ctx, logger, pluginSvc, pluginEventClient, pluginInternalSecret, ev)
			return nil
		},
		outbox.RelayConfig{
			PollInterval: 5 * time.Second,
			Wakeup:       outbox.NewPGWakeupSource(platformPool),
		},
	)
	if err != nil {
		logger.Warn("outbox relay init skipped", zap.Error(err))
		relay = nil
	}

	sessionResolver := newUrmaildSessionResolver(opts.UrmaildBaseURL)
	if signer != nil && platformPool != nil {
		sessionResolver = NewLocalSessionResolver(&pgLocalSessionLookup{pool: platformPool}, signer).Resolve
	}

	deps := &OpenAPIDeps{
		APIKeys:              apiKeySvc,
		PATs:                 patSvc,
		OAuth:                oauthSvc,
		Admin:                adminSvc,
		SSO:                  ssoSvc,
		Send:                 sendSvc,
		OpenMail:             openMailSvc,
		Profiles:             profileSvc,
		ExternalOAuth:        extOAuthMgr,
		Grants:               grantsSvc,
		Webhooks:             webhookDispatcher,
		Plugins:              pluginSvc,
		Marketplace:          marketplaceSvc,
		Ops:                  opsSvc,
		SessionResolver:      sessionResolver,
		StepUpVerifier:       newUrmaildStepUpVerifier(opts.UrmaildBaseURL),
		PluginAuditor:        &pgPluginAuditor{pool: platformPool},
		CosignVerifier:       &plugin.ExecCosignVerifier{PublicKey: opts.CosignPublicKey, Strict: opts.CosignStrict},
		AgentExecutor:        &plugin.SocketAgentExecutor{SocketPath: opts.AgentSocket},
		PluginConfigCipher:   cipher,
		PluginInternalSecret: pluginInternalSecret,
		IdempotencyStore:     &pgIdempotencyStore{pool: platformPool},
		RateLimiter: ratelimit.NewDualLimiter(ratelimit.Config{
			CredentialLimit: 600,
			TenantLimit:     6000,
			Window:          time.Minute,
		}),
	}
	return deps, pool, platformPool, relay, nil
}

func derivePluginInternalSecret(principalSecret, pepper string) string {
	if env := strings.TrimSpace(os.Getenv("URMAIL_PLUGIN_INTERNAL_SECRET")); env != "" {
		return env
	}
	key := strings.TrimSpace(principalSecret)
	if key == "" {
		key = strings.TrimSpace(pepper)
	}
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte("urmail-plugin-internal-v1"))
	return hex.EncodeToString(mac.Sum(nil))
}

func forwardOutboxEventToTelegramPlugin(ctx context.Context, logger *zap.Logger, pluginSvc *plugin.Service, client *http.Client, internalSecret string, ev outbox.Event) {
	if pluginSvc == nil || client == nil {
		return
	}
	pl, err := pluginSvc.GetPlugin(ctx, "telegram-bot")
	if err != nil || !pl.ApprovedByOperator || !pl.Enabled {
		return
	}

	var probe struct {
		Type string `json:"type"`
	}
	_ = json.Unmarshal(ev.Payload, &probe)
	body := ev.Payload
	if probe.Type == "" {
		wrapped, err := json.Marshal(map[string]any{
			"id":          strconv.FormatInt(ev.ID, 10),
			"type":        ev.EventType,
			"tenant_id":   strconv.FormatInt(ev.TenantID, 10),
			"occurred_at": ev.CreatedAt.UTC(),
			"data":        ev.Payload,
		})
		if err != nil {
			logger.Warn("telegram plugin event marshal failed", zap.Error(err), zap.Int64("event_id", ev.ID))
			return
		}
		body = wrapped
	}

	now := time.Now().UTC()
	msgID := fmt.Sprintf("msg_%d_tg", ev.ID)
	sig, err := webhooks.Sign([]byte(internalSecret), msgID, now, body)
	if err != nil {
		logger.Warn("telegram plugin event sign failed", zap.Error(err), zap.Int64("event_id", ev.ID))
		return
	}

	reqCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, "http://127.0.0.1:18082/events", bytes.NewReader(body))
	if err != nil {
		logger.Warn("telegram plugin event request failed", zap.Error(err), zap.Int64("event_id", ev.ID))
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-UrMail-Plugin-Secret", internalSecret)
	req.Header.Set("webhook-id", msgID)
	req.Header.Set("webhook-timestamp", strconv.FormatInt(now.Unix(), 10))
	req.Header.Set("webhook-signature", sig)

	resp, err := client.Do(req)
	if err != nil {
		logger.Warn("telegram plugin event forward failed", zap.Error(err), zap.Int64("event_id", ev.ID))
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		logger.Warn("telegram plugin event forward non-2xx", zap.Int("status", resp.StatusCode), zap.Int64("event_id", ev.ID))
	}
}

type pgSSOProvisioner struct {
	pool *pgxpool.Pool
}

func (p *pgSSOProvisioner) ResolveOrProvisionUser(ctx context.Context, tenantID int64, email, displayName string) (int64, *int64, bool, error) {
	norm := strings.ToLower(strings.TrimSpace(email))
	var userID int64
	var mailboxID *int64
	err := p.pool.QueryRow(ctx, `SELECT id FROM public.users WHERE lower(email) = $1`, norm).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		if err := p.pool.QueryRow(ctx,
			`INSERT INTO public.users (email, password_hash, display_name, status)
			 VALUES ($1, '!sso', NULLIF($2, ''), 'active')
			 RETURNING id`,
			norm, displayName,
		).Scan(&userID); err != nil {
			return 0, nil, false, err
		}
		var mbID int64
		if err := p.pool.QueryRow(ctx, `SELECT id FROM public.mailboxes WHERE tenant_id = $1 AND lower(address) = $2`, tenantID, norm).Scan(&mbID); err == nil {
			mailboxID = &mbID
		}
		return userID, mailboxID, true, nil
	}
	if err != nil {
		return 0, nil, false, err
	}
	var mbID int64
	if err := p.pool.QueryRow(ctx, `SELECT id FROM public.mailboxes WHERE tenant_id = $1 AND lower(address) = $2`, tenantID, norm).Scan(&mbID); err == nil {
		mailboxID = &mbID
	}
	return userID, mailboxID, false, nil
}

func (p *pgSSOProvisioner) DisableUser(ctx context.Context, tenantID, userID int64) error {
	tag, err := p.pool.Exec(ctx,
		`UPDATE public.users u
		 SET status = 'disabled'
		 WHERE u.id = $2
		   AND EXISTS (
		       SELECT 1 FROM public.user_tenant_roles utr
		       WHERE utr.tenant_id = $1 AND utr.user_id = u.id
		   )`,
		tenantID, userID,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errors.New("sso: user does not belong to tenant")
	}
	return nil
}

func (p *pgSSOProvisioner) SetAppPasswordOnly(ctx context.Context, tenantID, userID int64, enabled bool) error {
	return nil
}

type pgMailboxSender struct {
	pool *pgxpool.Pool
}

func (s *pgMailboxSender) SendMailbox(ctx context.Context, p principal.Principal, mb send.MailboxRecord, req send.Request) (send.MailboxSendResult, error) {
	msgID := "<" + uuid.NewString() + "@urmail.local>"
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return send.MailboxSendResult{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT set_config('urmail.tenant_id', $1, true)`, strconv.FormatInt(p.TenantID, 10)); err != nil {
		return send.MailboxSendResult{}, err
	}
	_, err = tx.Exec(ctx,
		`INSERT INTO mailbox.openmail_messages
		 (tenant_id, mailbox_id, sender, recipients, subject, snippet, text_body, html_body, is_read, received_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, true, now())`,
		p.TenantID, mb.ID, mb.Address, req.To, req.Subject, req.Subject, req.TextBody, req.HTMLBody,
	)
	if err != nil {
		return send.MailboxSendResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return send.MailboxSendResult{}, err
	}
	return send.MailboxSendResult{
		MessageID:       msgID,
		SentCopyWritten: true,
		QuotaCounted:    true,
	}, nil
}

type pgTransactionalSender struct {
	store *send.PGStore
}

func (s *pgTransactionalSender) SendTransactional(ctx context.Context, p principal.Principal, sender send.TransactionalSenderRecord, req send.Request) (send.TransactionalSendResult, error) {
	msgID := "<" + uuid.NewString() + "@tx.urmail.local>"
	for _, rcpt := range req.To {
		if _, err := s.store.RecordTransactionalMessage(ctx, send.TransactionalMessage{
			TenantID:          p.TenantID,
			SenderAddress:     sender.Address,
			Recipient:         rcpt,
			Subject:           req.Subject,
			Status:            "queued",
			ProviderMessageID: msgID,
		}); err != nil {
			return send.TransactionalSendResult{}, err
		}
	}
	return send.TransactionalSendResult{
		MessageID:         msgID,
		ProviderMessageID: msgID,
	}, nil
}

type pgSuppressionChecker struct {
	pool *pgxpool.Pool
}

func (c *pgSuppressionChecker) IsSuppressed(ctx context.Context, tenantID int64, address string) (bool, error) {
	var suppressed bool
	tx, err := c.pool.Begin(ctx)
	if err != nil {
		return true, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT set_config('urmail.tenant_id', $1, true)`, strconv.FormatInt(tenantID, 10)); err != nil {
		return true, err
	}
	err = tx.QueryRow(ctx,
		`SELECT EXISTS(
		   SELECT 1 FROM public.marketing_suppressions
		   WHERE tenant_id = $1 AND lower(email) = $2
		 )`,
		tenantID, strings.ToLower(strings.TrimSpace(address)),
	).Scan(&suppressed)
	if err != nil {
		return true, err
	}
	if err := tx.Commit(ctx); err != nil {
		return true, err
	}
	return suppressed, nil
}

type pgSendQuotaLimiter struct {
	pool *pgxpool.Pool
}

func (l *pgSendQuotaLimiter) AllowAndConsume(ctx context.Context, sender send.TransactionalSenderRecord, recipientCount int) error {
	if sender.DailyQuota <= 0 || recipientCount <= 0 {
		return nil
	}
	tx, err := l.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT set_config('urmail.tenant_id', $1, true)`, strconv.FormatInt(sender.TenantID, 10)); err != nil {
		return err
	}
	var newCount int
	err = tx.QueryRow(ctx,
		`INSERT INTO messaging.transactional_daily_quotas (tenant_id, sender_id, quota_date, sent_count, updated_at)
		 VALUES ($1, $2, CURRENT_DATE, $3, now())
		 ON CONFLICT (tenant_id, sender_id, quota_date)
		 DO UPDATE SET
		   sent_count = messaging.transactional_daily_quotas.sent_count + EXCLUDED.sent_count,
		   updated_at = now()
		 WHERE messaging.transactional_daily_quotas.sent_count + EXCLUDED.sent_count <= $4
		 RETURNING sent_count`,
		sender.TenantID, sender.ID, recipientCount, sender.DailyQuota,
	).Scan(&newCount)
	if errors.Is(err, pgx.ErrNoRows) {
		return send.ErrDailyQuotaExceeded
	}
	if err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	_ = newCount
	return nil
}

type pgIdempotencyStore struct {
	pool *pgxpool.Pool
}

func (s *pgIdempotencyStore) Get(ctx context.Context, key string) (int, []byte, bool) {
	if s == nil || s.pool == nil {
		return 0, nil, false
	}
	var status int
	var body []byte
	err := s.pool.QueryRow(ctx,
		`SELECT status, response_body
		 FROM ops.idempotency_keys
		 WHERE cache_key = $1 AND expires_at > now()`,
		key,
	).Scan(&status, &body)
	if err != nil {
		return 0, nil, false
	}
	return status, body, true
}

func (s *pgIdempotencyStore) Put(ctx context.Context, key string, tenantID int64, status int, body []byte) {
	if s == nil || s.pool == nil {
		return
	}
	_, _ = s.pool.Exec(ctx,
		`INSERT INTO ops.idempotency_keys (cache_key, tenant_id, status, response_body, created_at, expires_at)
		 VALUES ($1, $2, $3, $4, now(), now() + interval '24 hours')
		 ON CONFLICT (cache_key) DO UPDATE SET
		   status = EXCLUDED.status,
		   response_body = EXCLUDED.response_body,
		   created_at = EXCLUDED.created_at,
		   expires_at = EXCLUDED.expires_at`,
		key, tenantID, status, body,
	)
}

type pgPluginAuditor struct {
	pool *pgxpool.Pool
}

func (a *pgPluginAuditor) LogPluginAction(ctx context.Context, actorUserID, tenantID int64, action, pluginID, digest, authMethod, detail string) {
	if a == nil || a.pool == nil {
		return
	}
	_, _ = a.pool.Exec(ctx,
		`INSERT INTO compliance.plugin_audit_logs (actor_user_id, tenant_id, action, plugin_id, digest, auth_method, detail)
		 VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		actorUserID, tenantID, action, pluginID, digest, authMethod, detail,
	)
}

func newUrmaildStepUpVerifier(baseURL string) func(ctx context.Context, r *http.Request, stepUpToken string) (string, error) {
	targetBase := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if targetBase == "" {
		targetBase = "http://127.0.0.1:8080"
	}
	client := &http.Client{Timeout: 5 * time.Second}
	return func(ctx context.Context, r *http.Request, stepUpToken string) (string, error) {
		payload, _ := json.Marshal(map[string]string{"step_up_token": stepUpToken})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetBase+"/api/v1/auth/step-up/verify", bytes.NewReader(payload))
		if err != nil {
			return "", err
		}
		req.Header.Set("Content-Type", "application/json")
		if cookie := strings.TrimSpace(r.Header.Get("Cookie")); cookie != "" {
			req.Header.Set("Cookie", cookie)
		}
		if authHeader := strings.TrimSpace(r.Header.Get("Authorization")); authHeader != "" {
			req.Header.Set("Authorization", authHeader)
		}
		if csrfToken := strings.TrimSpace(r.Header.Get("X-CSRF-Token")); csrfToken != "" {
			req.Header.Set("X-CSRF-Token", csrfToken)
		}
		if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
			req.Header.Set("Origin", origin)
		}
		if referer := strings.TrimSpace(r.Header.Get("Referer")); referer != "" {
			req.Header.Set("Referer", referer)
		}
		if r.Host != "" {
			req.Host = r.Host
			req.Header.Set("X-Forwarded-Host", r.Host)
		}
		resp, err := client.Do(req)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return "", fmt.Errorf("step-up verification failed with status %d", resp.StatusCode)
		}
		var out struct {
			Valid      bool   `json:"valid"`
			AuthMethod string `json:"auth_method"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || !out.Valid {
			return "", errors.New("invalid step-up token")
		}
		return out.AuthMethod, nil
	}
}

type pgOutboxPublisher struct {
	pool *pgxpool.Pool
	pub  *outbox.Publisher
}

func (p *pgOutboxPublisher) Publish(ctx context.Context, tenantID int64, eventType string, payload any) (int64, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT set_config('urmail.tenant_id', $1, true)`, strconv.FormatInt(tenantID, 10)); err != nil {
		return 0, err
	}
	id, err := p.pub.PublishTx(ctx, tx, tenantID, eventType, payload)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return id, nil
}

type pgPluginClientBinder struct {
	oauth *oauth.Service
}

func (b *pgPluginClientBinder) BindClient(ctx context.Context, tenantID int64, pluginID string, scopes []string) (string, error) {
	resp, err := b.oauth.RegisterInternalClient(ctx, oauth.DynamicClientRegistrationRequest{
		TenantID:                &tenantID,
		ClientName:              "plugin:" + pluginID,
		GrantTypes:              []string{"client_credentials"},
		Scopes:                  scopes,
		TokenEndpointAuthMethod: "client_secret_basic",
	})
	if err != nil {
		return "", err
	}
	return resp.Client.ClientID, nil
}

func newUrmaildSessionResolver(baseURL string) func(ctx context.Context, r *http.Request) (*principal.Principal, error) {
	targetBase := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if targetBase == "" {
		targetBase = "http://127.0.0.1:8080"
	}
	client := &http.Client{Timeout: 5 * time.Second}
	return func(ctx context.Context, r *http.Request) (*principal.Principal, error) {
		cookie := strings.TrimSpace(r.Header.Get("Cookie"))
		authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
		if cookie == "" && authHeader == "" {
			return nil, errors.New("missing session credentials")
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetBase+"/api/v1/auth/me", nil)
		if err != nil {
			return nil, err
		}
		if cookie != "" {
			req.Header.Set("Cookie", cookie)
		}
		if authHeader != "" {
			req.Header.Set("Authorization", authHeader)
		}
		if r.Host != "" {
			req.Host = r.Host
			req.Header.Set("X-Forwarded-Host", r.Host)
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			if authHeader != "" {
				mbReq, mbErr := http.NewRequestWithContext(ctx, http.MethodGet, targetBase+"/api/v1/mailbox/me", nil)
				if mbErr == nil {
					mbReq.Header.Set("Authorization", authHeader)
					if r.Host != "" {
						mbReq.Host = r.Host
						mbReq.Header.Set("X-Forwarded-Host", r.Host)
					}
					if mbResp, doErr := client.Do(mbReq); doErr == nil {
						defer mbResp.Body.Close()
						if mbResp.StatusCode == http.StatusOK {
							var mb struct {
								TenantID  int64 `json:"tenant_id"`
								MailboxID int64 `json:"mailbox_id"`
							}
							if decErr := json.NewDecoder(mbResp.Body).Decode(&mb); decErr == nil && mb.TenantID > 0 && mb.MailboxID > 0 {
								return &principal.Principal{
									TenantID:  mb.TenantID,
									MailboxID: mb.MailboxID,
									Role:      "mailbox_user",
									AuthType:  principal.AuthTypeSession,
									Scopes: []string{
										"pats:read", "pats:write",
										"oauth:read", "oauth:write",
									},
								}, nil
							}
						}
					}
				}
			}
			return nil, fmt.Errorf("session check returned status %d", resp.StatusCode)
		}
		var body struct {
			User struct {
				ID int64 `json:"id"`
			} `json:"user"`
			Tenants []struct {
				ID       int64  `json:"id"`
				TenantID int64  `json:"tenant_id"`
				Role     string `json:"role"`
			} `json:"tenants"`
			IsAdmin         bool   `json:"is_admin"`
			CurrentTenantID *int64 `json:"current_tenant_id"`
			Admin           *struct {
				RolePreset       string   `json:"role_preset"`
				IsSuperAdmin     bool     `json:"is_super_admin"`
				Permissions      []string `json:"permissions"`
				DomainScope      string   `json:"domain_scope"`
				AllowedDomainIDs []int64  `json:"allowed_domain_ids"`
			} `json:"admin"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
			return nil, err
		}
		if body.User.ID <= 0 {
			return nil, errors.New("invalid session user")
		}
		var tenantID int64
		if body.CurrentTenantID != nil && *body.CurrentTenantID > 0 {
			tenantID = *body.CurrentTenantID
		}
		if body.Admin != nil && (body.Admin.IsSuperAdmin || len(body.Admin.Permissions) > 0) {
			if tenantID <= 0 && len(body.Tenants) > 0 {
				tid := body.Tenants[0].ID
				if tid == 0 {
					tid = body.Tenants[0].TenantID
				}
				if tid > 0 {
					tenantID = tid
				}
			}
			if tenantID <= 0 {
				tenantID = 1
			}
			role := "admin"
			if body.Admin.IsSuperAdmin {
				role = "platform_admin"
			}
			return &principal.Principal{
				TenantID: tenantID,
				UserID:   body.User.ID,
				Role:     role,
				AuthType: principal.AuthTypeSession,
				Scopes:   rbac.AllowedOpenAPIScopes(body.Admin.IsSuperAdmin, body.Admin.Permissions),
			}, nil
		}
		if body.IsAdmin {
			return &principal.Principal{
				TenantID: tenantID,
				UserID:   body.User.ID,
				Role:     "platform_admin",
				AuthType: principal.AuthTypeSession,
				Scopes: []string{
					"tenants:read", "tenants:write",
					"domains:read", "domains:write",
					"mailboxes:read", "mailboxes:write",
					"aliases:read", "aliases:write",
					"directory:sync",
					"api_keys:read", "api_keys:write",
					"pats:read", "pats:write",
					"webhooks:read", "webhooks:write",
					"plugins:read", "plugins:write",
					"sso:read", "sso:write",
					"compliance:read", "compliance:write",
					"ops:read", "ops:write",
				},
			}, nil
		}
		if tenantID <= 0 {
			return nil, errors.New("session has no active tenant")
		}
		var tenantRole string
		for _, t := range body.Tenants {
			tid := t.ID
			if tid == 0 {
				tid = t.TenantID
			}
			if tid == tenantID {
				tenantRole = strings.ToLower(strings.TrimSpace(t.Role))
				break
			}
		}
		switch tenantRole {
		case "owner", "admin":
			return &principal.Principal{
				TenantID: tenantID,
				UserID:   body.User.ID,
				Role:     "admin",
				AuthType: principal.AuthTypeSession,
				Scopes: []string{
					"domains:read", "domains:write",
					"mailboxes:read", "mailboxes:write",
					"aliases:read", "aliases:write",
					"directory:sync",
					"api_keys:read", "api_keys:write",
					"pats:read", "pats:write",
					"webhooks:read", "webhooks:write",
					"plugins:read", "plugins:write",
					"sso:read", "sso:write",
					"compliance:read", "compliance:write",
					"ops:read",
				},
			}, nil
		case "member":
			return &principal.Principal{
				TenantID: tenantID,
				UserID:   body.User.ID,
				Role:     "member",
				AuthType: principal.AuthTypeSession,
				Scopes: []string{
					"domains:read",
					"mailboxes:read",
					"aliases:read",
				},
			}, nil
		default:
			return nil, errors.New("session user is not authorized for active tenant")
		}
	}
}

type pgLocalSessionLookup struct {
	pool *pgxpool.Pool
}

func (l *pgLocalSessionLookup) LookupAdminSession(ctx context.Context, tokenHash string) (*AdminSessionRecord, error) {
	if l == nil || l.pool == nil {
		return nil, ErrSessionNotFound
	}
	var (
		rec         AdminSessionRecord
		permissions []string
	)
	err := l.pool.QueryRow(ctx, `
		SELECT COALESCE(s.tenant_id, 1),
		       s.user_id,
		       ap.is_super_admin,
		       ap.permissions,
		       ap.domain_scope,
		       COALESCE(s.origin_host, ''),
		       s.expires_at
		FROM public.sessions s
		JOIN public.users u ON u.id = s.user_id AND u.status = 'active'
		JOIN identity.admin_profiles ap ON ap.user_id = u.id
		LEFT JOIN public.tenants t ON t.id = s.tenant_id
		WHERE s.id = $1
		  AND s.kind = 'panel'
		  AND s.credential_version = u.credential_version
		  AND (s.tenant_id IS NULL OR t.status IN ('active', 'pending'))
	`, tokenHash).Scan(
		&rec.TenantID,
		&rec.UserID,
		&rec.IsSuperAdmin,
		&permissions,
		&rec.DomainScope,
		&rec.OriginHost,
		&rec.ExpiresAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrSessionNotFound
		}
		return nil, err
	}
	rec.Permissions = permissions

	if strings.EqualFold(rec.DomainScope, "selected") {
		rows, err := l.pool.Query(ctx, `
			SELECT domain_id
			FROM identity.admin_domain_scopes
			WHERE user_id = $1
			ORDER BY domain_id ASC
		`, rec.UserID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var domainID int64
			if err := rows.Scan(&domainID); err != nil {
				return nil, err
			}
			rec.AllowedDomainIDs = append(rec.AllowedDomainIDs, domainID)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return &rec, nil
}

func (l *pgLocalSessionLookup) LookupMailboxSession(ctx context.Context, tokenHash string) (*MailboxSessionRecord, error) {
	if l == nil || l.pool == nil {
		return nil, ErrSessionNotFound
	}
	var rec MailboxSessionRecord
	err := l.pool.QueryRow(ctx, `
		SELECT s.tenant_id,
		       s.mailbox_id,
		       m.address,
		       COALESCE(ap.id, 0),
		       COALESCE(s.origin_host, ''),
		       s.expires_at,
		       (s.revoked_at IS NOT NULL)
		FROM public.mailbox_sessions s
		JOIN public.mailboxes m ON m.tenant_id = s.tenant_id AND m.id = s.mailbox_id
		JOIN public.tenants t ON t.id = m.tenant_id
		JOIN public.domains d ON d.tenant_id = m.tenant_id AND d.id = m.domain_id
		LEFT JOIN mailbox.account_profiles ap ON ap.tenant_id = s.tenant_id AND ap.primary_mailbox_id = s.mailbox_id
		WHERE s.token_hash = $1
		  AND s.password_version = md5(m.password_hash)
		  AND m.status = 'active'
		  AND t.status = 'active'
		  AND d.status = 'active'
	`, tokenHash).Scan(
		&rec.TenantID,
		&rec.MailboxID,
		&rec.Address,
		&rec.AccountProfileID,
		&rec.OriginHost,
		&rec.ExpiresAt,
		&rec.Revoked,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrSessionNotFound
		}
		return nil, err
	}
	return &rec, nil
}
