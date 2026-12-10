package gateway

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/platform/pluginsecret"
	"github.com/bushixiucai/urmail/internal/platform/principal"
	"github.com/bushixiucai/urmail/internal/platform/ratelimit"
	"github.com/bushixiucai/urmail/internal/services/compliance/grants"
	"github.com/bushixiucai/urmail/internal/services/identity/apikey"
	"github.com/bushixiucai/urmail/internal/services/identity/oauth"
	"github.com/bushixiucai/urmail/internal/services/identity/pat"
	"github.com/bushixiucai/urmail/internal/services/identity/sso"
	"github.com/bushixiucai/urmail/internal/services/integration/catalog"
	"github.com/bushixiucai/urmail/internal/services/integration/marketplace"
	"github.com/bushixiucai/urmail/internal/services/integration/outbox"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
	"github.com/bushixiucai/urmail/internal/services/integration/webhook"
	"github.com/bushixiucai/urmail/internal/services/mailbox/openmail"
	"github.com/bushixiucai/urmail/internal/services/messaging/send"
	opsopenapi "github.com/bushixiucai/urmail/internal/services/ops/openapi"
	"github.com/bushixiucai/urmail/internal/services/provisioning/admin"
	"github.com/bushixiucai/urmail/internal/services/workspace"
	"github.com/bushixiucai/urmail/internal/services/workspace/aitask"
	"github.com/bushixiucai/urmail/internal/store"
)

func bootstrapFromDatabase(ctx context.Context, opts Options, signer principal.Signer, logger *zap.Logger) (*OpenAPIDeps, *pgxpool.Pool, *pgxpool.Pool, *outbox.Relay, error) {
	if strings.TrimSpace(opts.DatabaseURL) == "" {
		return opts.OpenAPI, nil, nil, nil, nil
	}

	pool, err := db.OpenPGXPool(ctx, opts.DatabaseURL)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("gateway: connect postgres: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, nil, nil, nil, fmt.Errorf("gateway: ping postgres: %w", err)
	}

	platformPool := pool
	if platURL := strings.TrimSpace(opts.PlatformDatabaseURL); platURL != "" {
		pp, err := db.OpenPGXPool(ctx, platURL)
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
	adminSvc, err := admin.New(admin.NewPGStore(platformPool), admin.WithDNSVerifier(netTXTDNSVerifier{}))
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

	pluginStore := plugin.NewPGStore(pool)
	pluginStore.SetLogger(logger)
	pluginSvc, err := plugin.NewService(pluginStore, &pgPluginClientBinder{oauth: oauthSvc})
	if err != nil {
		closePools()
		return nil, nil, nil, nil, err
	}
	pluginSvc.SetConfigPepper(pepper)
	coreVer := normalizeCoreVersion(opts.CoreVersion)
	pluginSvc.SetCoreVersion(coreVer)
	themeStore := theme.NewPGStore(platformPool)
	themeSvc := theme.NewService(themeStore)
	themeSvc.SetCoreVersion(coreVer)
	bundledDir := strings.TrimSpace(opts.BundledPluginsDir)
	if bundledDir == "" {
		bundledDir = strings.TrimSpace(os.Getenv("URMAIL_BUILTIN_PLUGINS_DIR"))
	}
	if bundledDir == "" {
		bundledDir = catalog.DefaultBundledDir
	}
	seedBundledPluginsIfEmpty(ctx, logger, pluginSvc, bundledDir)
	seedOfficialCatalogSource(ctx, logger, platformPool)
	catalogSvc := catalog.NewService(catalog.NewPGStore(platformPool), nil)
	catalogSvc.SetPublisherRevocationChecker(&pgPublisherRevocationChecker{pool: platformPool})

	marketplaceSvc, err := marketplace.New(marketplace.Options{
		Store: marketplace.NewPGStore(pool),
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

	pluginHostBaseURL := strings.TrimSpace(os.Getenv("URMAIL_PLUGIN_HOST_URL"))
	pluginInternalSecret := []byte(pluginsecret.Internal(os.Getenv))
	pluginDeliveryStore := &pgPluginDeliveryStore{
		pool:           platformPool,
		baseURL:        pluginHostBaseURL,
		internalSecret: pluginInternalSecret,
	}
	pluginDispatcher, err := webhook.NewPluginDispatcher(pluginDeliveryStore, webhook.PluginDeliveryConfig{
		PluginHostBaseURL: pluginHostBaseURL,
		Authorize:         pluginDeliveryStore.authorizeProviderEvent,
	})
	if err != nil {
		logger.Warn("plugin dispatcher init skipped", zap.Error(err))
		pluginDispatcher = nil
	}

	memberNotifications := &workspace.Notifications{Pool: &db.Pool{Pool: platformPool}, Access: plugin.NewPGWorkspaceAccessStore(platformPool)}
	relay, err := outbox.NewRelay(
		outboxStore,
		func(ctx context.Context, ev outbox.Event) error {
			if err := memberNotifications.ConsumeEvent(ctx, ev); err != nil {
				return err
			}
			if strings.HasPrefix(ev.EventType, "workspace.notification.") {
				if ev.EventType == "workspace.notification.mail_received" && pluginDispatcher != nil {
					return pluginDispatcher.EnqueueProviderEvent(ctx, ev.TenantID, ev.ID, "message.received.v1", ev.Payload)
				}
				return nil
			}
			if pluginDispatcher != nil {
				if err := pluginDispatcher.EnqueueEvent(ctx, ev.TenantID, ev.ID, ev.EventType, ev.Payload); err != nil {
					return err
				}
			}
			return webhookDispatcher.DispatchEvent(ctx, ev.TenantID, ev.ID, ev.EventType, ev.Payload)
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
		enforceConsoleMFA := strings.EqualFold(strings.TrimSpace(os.Getenv("URMAIL_ENFORCE_CONSOLE_MFA")), "true") ||
			strings.TrimSpace(os.Getenv("URMAIL_ENFORCE_CONSOLE_MFA")) == "1"
		sessionResolver = NewLocalSessionResolver(&pgLocalSessionLookup{pool: platformPool}, signer, WithEnforceConsoleMFA(enforceConsoleMFA)).Resolve
	}

	primaryDomain := strings.TrimSpace(os.Getenv("URMAIL_PRIMARY_DOMAIN"))
	myHostname := strings.TrimSpace(os.Getenv("URMAIL_MY_HOSTNAME"))
	if myHostname == "" {
		myHostname = strings.TrimSpace(os.Getenv("PRIMARY_HOSTNAME"))
	}
	siteBaseURL := strings.TrimRight(strings.TrimSpace(opts.MCPResourceBaseURL), "/")
	if siteBaseURL == "" {
		siteBaseURL = strings.TrimRight(strings.TrimSpace(os.Getenv("URMAIL_PUBLIC_BASE_URL")), "/")
	}
	if siteBaseURL == "" {
		siteBaseURL = strings.TrimRight(strings.TrimSpace(os.Getenv("URMAIL_SITE_BASE_URL")), "/")
	}
	if siteBaseURL == "" && myHostname != "" {
		siteBaseURL = "https://" + myHostname
	}

	pluginInternalSecretStr := pluginsecret.Internal(os.Getenv)
	pluginMailProxy := &pgPluginMailProxy{urmaildURL: strings.TrimRight(strings.TrimSpace(opts.UrmaildBaseURL), "/"), internalSecret: pluginInternalSecretStr}
	aiService := aitask.NewMailboxService(&db.Pool{Pool: platformPool}, aitask.HostProvider{Client: plugin.ProviderClient{BaseURL: pluginHostBaseURL, ControlSecret: pluginsecret.HostControl(os.Getenv, nil)}}, plugin.NewPGWorkspaceAccessStore(platformPool))
	hostStore := &pgPluginHostStore{plugins: pluginSvc, pool: platformPool, pepper: pepper, cipher: cipher, mailProxy: pluginMailProxy}
	if err := importAIBudgets(ctx, store.New(platformPool), hostStore); err != nil {
		logger.Warn("previous AI budget remains locked until imported or explicitly configured", zap.Error(err))
	}
	pluginHostDeps := &PluginHostDeps{
		Notifications:           memberNotifications,
		Authenticator:           &oauthPluginAuthenticator{oauth: oauthSvc, plugins: pluginSvc, internalSecret: []byte(pluginInternalSecretStr)},
		Store:                   hostStore,
		Governance:              newPGPluginGovernance(pluginSvc, platformPool),
		Mail:                    pluginMailProxy,
		AI:                      &mailSummaryService{mail: pluginMailProxy, tasks: aiService},
		Approvals:               &pgPluginApprovalResponder{plugins: pluginSvc},
		Ops:                     &pgPluginOpsReader{ops: opsSvc, pool: platformPool},
		Capabilities:            pluginSvc,
		PluginHostBaseURL:       pluginHostBaseURL,
		PluginHostControlSecret: pluginsecret.HostControl(os.Getenv, nil),
		SiteBaseURL:             siteBaseURL,
		PrimaryDomain:           primaryDomain,
		MyHostname:              myHostname,
	}

	selfCheckPluginHostGovernance(logger, pluginHostDeps)
	deps := &OpenAPIDeps{
		APIKeys:           apiKeySvc,
		PATs:              patSvc,
		OAuth:             oauthSvc,
		Admin:             adminSvc,
		SSO:               ssoSvc,
		Send:              sendSvc,
		OpenMail:          openMailSvc,
		Grants:            grantsSvc,
		Webhooks:          webhookDispatcher,
		pluginEvents:      pluginDispatcher,
		Plugins:           pluginSvc,
		Themes:            themeSvc,
		ThemeStore:        themeStore,
		Catalog:           catalogSvc,
		BundledPluginsDir: bundledDir,
		Marketplace:       marketplaceSvc,
		Ops:               opsSvc,
		SessionResolver:   sessionResolver,
		AdminScopeResolver: func(ctx context.Context, userID int64) (bool, string, []int64, error) {
			if platformPool == nil || userID <= 0 {
				return false, "", nil, nil
			}
			var isSuperAdmin bool
			var domainScope string
			err := platformPool.QueryRow(ctx, `
				SELECT ap.is_super_admin, ap.domain_scope
				FROM identity.admin_profiles ap
				JOIN public.users u ON u.id = ap.user_id
				WHERE ap.user_id = $1 AND u.status = 'active'
			`, userID).Scan(&isSuperAdmin, &domainScope)
			if err != nil {
				return false, "", nil, err
			}
			var allowed []int64
			if strings.EqualFold(domainScope, "selected") {
				rows, err := platformPool.Query(ctx, `
					SELECT domain_id
					FROM identity.admin_domain_scopes
					WHERE user_id = $1
					ORDER BY domain_id ASC
				`, userID)
				if err != nil {
					return false, "", nil, err
				}
				defer rows.Close()
				for rows.Next() {
					var id int64
					if err := rows.Scan(&id); err != nil {
						return false, "", nil, err
					}
					allowed = append(allowed, id)
				}
				if err := rows.Err(); err != nil {
					return false, "", nil, err
				}
			}
			return isSuperAdmin, domainScope, allowed, nil
		},
		StepUpVerifier:     newUrmaildStepUpVerifier(opts.UrmaildBaseURL),
		PluginAuditor:      &pgPluginAuditor{pool: platformPool},
		PluginConfigCipher: cipher,
		PluginConfigPepper: pepper,
		PluginHostBaseURL:  pluginHostBaseURL,
		PluginHost:         pluginHostDeps,
		PluginSafeMode:     &pgPluginHookSafeModeStore{pool: platformPool},
		PluginHostControl: &PluginHostControlDeps{
			InternalSecret: pluginHostControlSecret(logger),
			Store: &pgPluginHostControlStore{
				logger:         logger,
				pool:           platformPool,
				pepper:         pepper,
				cipher:         cipher,
				internalSecret: pluginInternalSecretStr,
			},
		},
		IdempotencyStore: &pgIdempotencyStore{pool: platformPool},
		RateLimiter: ratelimit.NewDualLimiter(ratelimit.Config{
			CredentialLimit: 600,
			TenantLimit:     6000,
			Window:          time.Minute,
		}),
	}
	return deps, pool, platformPool, relay, nil
}

const (
	defaultOfficialCatalogName = "urMail Official Catalog"
	defaultOfficialCatalogURL  = "https://raw.githubusercontent.com/urApps-app/urmail-catalog/main/index.json"
)

func seedOfficialCatalogSource(ctx context.Context, logger *zap.Logger, pool *pgxpool.Pool) {
	if pool == nil {
		return
	}
	indexURL := strings.TrimSpace(os.Getenv("URMAIL_OFFICIAL_CATALOG_URL"))
	if indexURL == "" {
		indexURL = defaultOfficialCatalogURL
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO integration.catalog_sources (name, index_url, publisher, public_key_b64, enabled)
		VALUES ($1, $2, $3, $4, true)
		ON CONFLICT (index_url) DO NOTHING
	`, defaultOfficialCatalogName, indexURL, plugin.OfficialPublisher, plugin.OfficialPublicKeyB64); err != nil && logger != nil {
		logger.Warn("seed official catalog source failed", zap.Error(err))
	}
}

func seedBundledPluginsIfEmpty(ctx context.Context, logger *zap.Logger, pluginSvc *plugin.Service, dir string) {
	if pluginSvc == nil {
		return
	}
	existing, err := pluginSvc.ListPlugins(ctx)
	if err != nil {
		if logger != nil {
			logger.Warn("list plugins before bundled seed failed", zap.Error(err))
		}
		return
	}
	if len(existing) > 0 {
		return
	}
	if strings.TrimSpace(dir) == "" {
		dir = catalog.DefaultBundledDir
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	allowUnsigned := plugin.IsExtensionDevMode()
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".urplug") {
			continue
		}
		//nolint:gosec // dir is operator-configured plugin root and entry.Name() is a single directory entry
		archiveBytes, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			if logger != nil {
				logger.Warn("read bundled plugin archive failed", zap.String("file", entry.Name()), zap.Error(err))
			}
			continue
		}
		if _, err := pluginSvc.InstallPackage(ctx, archiveBytes, allowUnsigned); err != nil {
			if logger != nil {
				logger.Debug("bundled plugin seed skipped", zap.String("file", entry.Name()), zap.Error(err))
			}
		}
	}
}

// pluginAccessTokenVerifier verifies OAuth access tokens (implemented by *oauth.Service).
type pluginAccessTokenVerifier interface {
	VerifyAccessToken(ctx context.Context, rawAccessToken string) (*oauth.AccessTokenInfo, error)
}

// pluginRecordLookup is the narrow plugin lookup surface the authenticator needs
// (implemented by *plugin.Service). Lookups are single-row; never a full-table scan.
type pluginRecordLookup interface {
	GetPlugin(ctx context.Context, pluginID string) (plugin.PluginRecord, error)
	GetPluginByClientID(ctx context.Context, clientID string) (plugin.PluginRecord, error)
}

type oauthPluginAuthenticator struct {
	oauth          pluginAccessTokenVerifier
	plugins        pluginRecordLookup
	internalSecret []byte
}

func (a *oauthPluginAuthenticator) Authenticate(ctx context.Context, bearerToken string) (PluginIdentity, error) {
	if a.plugins == nil {
		return PluginIdentity{}, ErrPluginUnauthorized
	}
	if strings.HasPrefix(bearerToken, "urp_host.") && len(a.internalSecret) > 0 {
		parts := strings.SplitN(bearerToken, ".", 4)
		if len(parts) == 4 {
			pluginID, expStr, sigHex := parts[1], parts[2], parts[3]
			if expUnix, err := strconv.ParseInt(expStr, 10, 64); err == nil && time.Now().UTC().Unix() <= expUnix+30 {
				mac := hmac.New(sha256.New, a.internalSecret)
				mac.Write([]byte(pluginID + "|" + expStr))
				expected := hex.EncodeToString(mac.Sum(nil))
				if hmac.Equal([]byte(sigHex), []byte(expected)) {
					pl, err := a.plugins.GetPlugin(ctx, pluginID)
					if err == nil && pl.Enabled && pl.ApprovedByOperator {
						return PluginIdentity{
							PluginID:       pl.ID,
							ApprovedScopes: pl.ApprovedScopes,
						}, nil
					}
				}
			}
		}
		return PluginIdentity{}, ErrPluginUnauthorized
	}
	if a.oauth == nil {
		return PluginIdentity{}, ErrPluginUnauthorized
	}
	info, err := a.oauth.VerifyAccessToken(ctx, bearerToken)
	if err != nil || info == nil {
		return PluginIdentity{}, ErrPluginUnauthorized
	}
	// Single indexed lookup: a corrupt or unrelated plugin row must never affect
	// (or slow down) authentication of a healthy plugin. The DB approved_scopes
	// column stays authoritative regardless of the scopes baked into the OAuth client.
	pl, err := a.plugins.GetPluginByClientID(ctx, info.ClientID)
	if err != nil || !pl.Enabled || !pl.ApprovedByOperator {
		return PluginIdentity{}, ErrPluginUnauthorized
	}
	return PluginIdentity{
		PluginID:       pl.ID,
		ApprovedScopes: pl.ApprovedScopes,
	}, nil
}

type pgPluginHostStore struct {
	plugins   *plugin.Service
	pool      *pgxpool.Pool
	pepper    string
	cipher    sso.ConfigCipher
	mailProxy *pgPluginMailProxy
}

func (s *pgPluginHostStore) GetPluginConfig(ctx context.Context, pluginID string) (PluginSelfConfig, error) {
	pl, err := s.plugins.GetPlugin(ctx, pluginID)
	if err != nil {
		return PluginSelfConfig{}, ErrPluginNotFound
	}
	plain, err := s.plugins.GetPluginConfigDecrypted(ctx, pluginID, s.pepper)
	if err != nil && s.cipher != nil {
		// Fallback for configs migrated from legacy platform_config_encrypted (encrypted with sso.ConfigCipher).
		var enc string
		if qErr := s.pool.QueryRow(ctx, `SELECT COALESCE(config_encrypted, '') FROM integration.plugins WHERE id = $1`, pluginID).Scan(&enc); qErr == nil && enc != "" {
			if dec, dErr := s.cipher.Decrypt(enc); dErr == nil {
				plain = dec
				err = nil
			}
		}
	}
	if err != nil {
		return PluginSelfConfig{}, err
	}
	cfgMap := map[string]any{}
	if len(plain) > 0 {
		if err := json.Unmarshal(plain, &cfgMap); err != nil || cfgMap == nil {
			return PluginSelfConfig{}, errors.New("invalid stored plugin configuration")
		}
	}
	policy, _ := cfgMap["content_policy"].(string)
	if policy == "" {
		policy = ContentPolicyNotifyOnly
	}
	return PluginSelfConfig{
		PluginID:       pl.ID,
		Version:        pl.ActiveVersion,
		ApprovedScopes: pl.ApprovedScopes,
		ApprovedHosts:  pl.ApprovedHosts,
		ContentPolicy:  policy,
		Config:         cfgMap,
	}, nil
}

func (s *pgPluginHostStore) CreateBindToken(ctx context.Context, pluginID string, req CreateBindTokenRequest) (CreateBindTokenResult, error) {
	if s.plugins == nil {
		return CreateBindTokenResult{}, ErrPluginNotFound
	}
	tokBytes := make([]byte, 24)
	if _, err := rand.Read(tokBytes); err != nil {
		return CreateBindTokenResult{}, err
	}
	plainToken := hex.EncodeToString(tokBytes)
	sum := sha256.Sum256([]byte(plainToken))
	tokenHash := hex.EncodeToString(sum[:])

	ttl := req.TTLSeconds
	if ttl <= 0 {
		ttl = 300
	}
	expiresAt := time.Now().UTC().Add(time.Duration(ttl) * time.Second)

	scopes := req.DelegatedScopes
	if scopes == nil {
		scopes = []string{}
	}
	rec, err := s.plugins.CreateBindToken(ctx, plugin.BindTokenRecord{
		TokenHash:       tokenHash,
		TenantID:        1,
		PluginID:        pluginID,
		MailboxID:       req.MailboxID,
		DelegatedScopes: scopes,
		ExpiresAt:       expiresAt,
	})
	if err != nil {
		return CreateBindTokenResult{}, err
	}
	if req.MailboxID > 0 && s.mailProxy != nil && strings.TrimSpace(s.mailProxy.urmaildURL) != "" {
		if secretPayload, mintErr := s.mailProxy.MintBindSecret(ctx, pluginID, req.MailboxID); mintErr == nil && len(secretPayload) > 0 {
			if raw, mErr := json.Marshal(secretPayload); mErr == nil {
				ttlSec := int64(ttl)
				_ = s.plugins.KVPut(ctx, pluginID, "_bind_secret:"+tokenHash, raw, ttlSec)
			}
		}
	}
	return CreateBindTokenResult{
		Token:     plainToken,
		ExpiresAt: rec.ExpiresAt,
	}, nil
}

func (s *pgPluginHostStore) PreviewBindToken(ctx context.Context, pluginID, rawToken string) (BindTokenPreview, error) {
	sum := sha256.Sum256([]byte(rawToken))
	tok, err := s.plugins.PreviewBindToken(ctx, 1, hex.EncodeToString(sum[:]))
	if err != nil || tok.PluginID != pluginID {
		return BindTokenPreview{}, ErrPluginInvalidToken
	}
	var email string
	if s.pool != nil {
		_ = s.pool.QueryRow(ctx, `SELECT address FROM public.mailboxes WHERE id = $1 AND tenant_id = $2`, tok.MailboxID, tok.TenantID).Scan(&email)
	}
	return BindTokenPreview{
		Token:           rawToken,
		MailboxID:       tok.MailboxID,
		Email:           email,
		DelegatedScopes: tok.DelegatedScopes,
		ExpiresAt:       tok.ExpiresAt,
	}, nil
}

func (s *pgPluginHostStore) ConsumeBindToken(ctx context.Context, pluginID string, req ConsumeBindTokenRequest) (PluginAccountLink, error) {
	sum := sha256.Sum256([]byte(req.Token))
	var chatID *int64
	if strings.TrimSpace(req.ExternalChatID) != "" {
		if parsed, err := strconv.ParseInt(strings.TrimSpace(req.ExternalChatID), 10, 64); err == nil {
			chatID = &parsed
		}
	}
	prefs := map[string]any{}
	for k, v := range req.Preferences {
		prefs[k] = v
	}
	secretKey := "_bind_secret:" + hex.EncodeToString(sum[:])
	if kvRec, kvErr := s.plugins.KVGet(ctx, pluginID, secretKey); kvErr == nil && len(kvRec.Value) > 0 {
		var pending map[string]any
		if json.Unmarshal(kvRec.Value, &pending) == nil {
			for k, v := range pending {
				prefs[k] = v
			}
		}
		_ = s.plugins.KVDelete(ctx, pluginID, secretKey)
	}
	prefsRaw, _ := json.Marshal(prefs)
	rec, err := s.plugins.ConsumeBindToken(ctx, 1, hex.EncodeToString(sum[:]), req.ExternalSubject, chatID, prefsRaw)
	if err != nil {
		return PluginAccountLink{}, ErrPluginInvalidToken
	}
	if rec.PluginID != pluginID {
		return PluginAccountLink{}, ErrPluginInvalidToken
	}
	return s.enrichAccountLink(ctx, mapAccountLink(rec)), nil
}

func (s *pgPluginHostStore) enrichAccountLink(ctx context.Context, link PluginAccountLink) PluginAccountLink {
	if s.pool != nil && link.MailboxID > 0 && link.Email == "" {
		var addr string
		if err := s.pool.QueryRow(ctx, `SELECT address FROM public.mailboxes WHERE id = $1 AND tenant_id = 1`, link.MailboxID).Scan(&addr); err == nil {
			link.Email = addr
		}
	}
	if link.ContentPolicy == "" {
		if selfCfg, err := s.GetPluginConfig(ctx, link.PluginID); err == nil && selfCfg.ContentPolicy != "" {
			link.ContentPolicy = selfCfg.ContentPolicy
		} else {
			link.ContentPolicy = ContentPolicyNotifyOnly
		}
	}
	return link
}

func (s *pgPluginHostStore) CancelBindToken(ctx context.Context, pluginID string, rawToken string) error {
	if strings.TrimSpace(pluginID) == "" {
		return ErrPluginInvalidToken
	}
	sum := sha256.Sum256([]byte(rawToken))
	return s.plugins.CancelBindTokenForPlugin(ctx, 1, pluginID, hex.EncodeToString(sum[:]))
}

func (s *pgPluginHostStore) ListAccountLinks(ctx context.Context, pluginID string, filter AccountLinkFilter) ([]PluginAccountLink, error) {
	recs, err := s.plugins.ListAccountLinks(ctx, 1, plugin.AccountLinkFilter{
		PluginID:        pluginID,
		MailboxID:       filter.MailboxID,
		ExternalSubject: filter.ExternalSubject,
	})
	if err != nil {
		return nil, err
	}
	out := make([]PluginAccountLink, 0, len(recs))
	for _, r := range recs {
		out = append(out, s.enrichAccountLink(ctx, mapAccountLink(r)))
	}
	return out, nil
}

func (s *pgPluginHostStore) GetActiveMailboxLink(ctx context.Context, pluginID string, mailboxID int64) (PluginAccountLink, error) {
	recs, err := s.plugins.ListAccountLinks(ctx, 1, plugin.AccountLinkFilter{
		PluginID:  pluginID,
		MailboxID: mailboxID,
	})
	if err != nil || len(recs) == 0 {
		return PluginAccountLink{}, ErrPluginDelegationMissing
	}
	return s.enrichAccountLink(ctx, mapAccountLink(recs[0])), nil
}

func (s *pgPluginHostStore) UpdateAccountLink(ctx context.Context, pluginID string, linkID int64, patch AccountLinkPatch) (PluginAccountLink, error) {
	if strings.TrimSpace(pluginID) == "" {
		return PluginAccountLink{}, ErrPluginNotFound
	}
	var prefsRaw []byte
	if patch.Preferences != nil {
		prefsRaw, _ = json.Marshal(patch.Preferences)
	}
	rec, err := s.plugins.UpdateAccountLinkForPlugin(ctx, 1, pluginID, linkID, prefsRaw, patch.IsActiveSelection)
	if err != nil {
		return PluginAccountLink{}, ErrPluginNotFound
	}
	return s.enrichAccountLink(ctx, mapAccountLink(rec)), nil
}

func (s *pgPluginHostStore) DeleteAccountLink(ctx context.Context, pluginID string, linkID int64) error {
	if strings.TrimSpace(pluginID) == "" {
		return ErrPluginNotFound
	}
	if err := s.plugins.RevokeAccountLinkForPlugin(ctx, 1, pluginID, linkID); err != nil {
		return ErrPluginNotFound
	}
	return nil
}

type pgPublisherRevocationChecker struct {
	pool *pgxpool.Pool
}

func (c *pgPublisherRevocationChecker) IsPublisherRevoked(ctx context.Context, publisher string) (bool, error) {
	if c == nil || c.pool == nil || strings.TrimSpace(publisher) == "" {
		return false, nil
	}
	var revoked bool
	err := c.pool.QueryRow(ctx,
		`SELECT revoked_at IS NOT NULL
		 FROM integration.plugin_trusted_publishers
		 WHERE publisher = $1`,
		publisher,
	).Scan(&revoked)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return revoked, nil
}

func (s *pgPluginHostStore) ListKV(ctx context.Context, pluginID, prefix string) ([]PluginKVEntry, error) {
	recs, err := s.plugins.KVList(ctx, pluginID, prefix, 100)
	if err != nil {
		return nil, err
	}
	out := make([]PluginKVEntry, 0, len(recs))
	for _, r := range recs {
		out = append(out, PluginKVEntry{
			Key:       r.Key,
			ExpiresAt: r.ExpiresAt,
		})
	}
	return out, nil
}

func (s *pgPluginHostStore) GetKV(ctx context.Context, pluginID, key string) (PluginKVEntry, error) {
	rec, err := s.plugins.KVGet(ctx, pluginID, key)
	if err != nil {
		return PluginKVEntry{}, ErrPluginNotFound
	}
	return PluginKVEntry{
		Key:       rec.Key,
		ValueB64:  base64.StdEncoding.EncodeToString(rec.Value),
		ExpiresAt: rec.ExpiresAt,
	}, nil
}

func (s *pgPluginHostStore) PutKV(ctx context.Context, pluginID, key string, value []byte, ttlSeconds *int64) error {
	var ttl int64
	if ttlSeconds != nil {
		ttl = *ttlSeconds
	}
	return s.plugins.KVPut(ctx, pluginID, key, value, ttl)
}

func (s *pgPluginHostStore) DeleteKV(ctx context.Context, pluginID, key string) error {
	return s.plugins.KVDelete(ctx, pluginID, key)
}

func (s *pgPluginHostStore) AckEventDelivery(ctx context.Context, pluginID, deliveryID string) error {
	if s == nil || s.pool == nil {
		return nil
	}
	var hasTable bool
	if err := s.pool.QueryRow(ctx, `SELECT to_regclass('integration.plugin_event_deliveries') IS NOT NULL`).Scan(&hasTable); err != nil {
		return err
	}
	if !hasTable {
		return nil
	}
	id, err := strconv.ParseInt(strings.TrimSpace(deliveryID), 10, 64)
	if err != nil {
		return ErrPluginInvalidToken
	}
	tag, err := s.pool.Exec(ctx,
		`UPDATE integration.plugin_event_deliveries
		 SET status = 'acked', acked_at = now(), updated_at = now()
		 WHERE id = $1 AND plugin_id = $2`,
		id, pluginID,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrPluginNotFound
	}
	return nil
}

func mapAccountLink(r plugin.AccountLinkRecord) PluginAccountLink {
	var prefs map[string]any
	if len(r.Preferences) > 0 {
		_ = json.Unmarshal(r.Preferences, &prefs)
		if prefs != nil {
			delete(prefs, "sealed_mail_secret")
			delete(prefs, "app_password_id")
		}
	}
	var chatID string
	if r.ExternalChatID != nil {
		chatID = strconv.FormatInt(*r.ExternalChatID, 10)
	}
	return PluginAccountLink{
		ID:                r.ID,
		PluginID:          r.PluginID,
		MailboxID:         r.MailboxID,
		ExternalSubject:   r.ExternalSubject,
		ExternalChatID:    chatID,
		DelegatedScopes:   r.DelegatedScopes,
		IsActiveSelection: r.IsActiveSelection,
		Preferences:       prefs,
		CreatedAt:         r.CreatedAt,
		RevokedAt:         r.RevokedAt,
	}
}

type pgPluginApprovalResponder struct {
	plugins *plugin.Service
}

func (r *pgPluginApprovalResponder) RespondChallenge(ctx context.Context, pluginID string, challengeID string, req PluginApprovalRespondRequest) (PluginApprovalRespondResult, error) {
	sum := sha256.Sum256([]byte(req.Token))
	decision := "denied"
	if req.Decision == "approve" {
		decision = "approved"
	}
	rec, err := r.plugins.RespondApprovalChallenge(ctx, pluginID, req.ExternalSubject, challengeID, hex.EncodeToString(sum[:]), decision)
	if err != nil {
		return PluginApprovalRespondResult{}, ErrPluginChallengeExpired
	}
	respondedAt := time.Now().UTC()
	if rec.RespondedAt != nil {
		respondedAt = *rec.RespondedAt
	}
	return PluginApprovalRespondResult{
		ChallengeID: rec.ID,
		Status:      rec.Status,
		Decision:    req.Decision,
		ResolvedAt:  respondedAt,
	}, nil
}

type pgPluginOpsReader struct {
	ops  *opsopenapi.Service
	pool *pgxpool.Pool
}

func (r *pgPluginOpsReader) GetOpsStatus(ctx context.Context) (map[string]any, error) {
	status := map[string]any{
		"queue_depth":        0,
		"deferred_count":     0,
		"last_backup_status": "unknown",
		"service_health": map[string]string{
			"database":    "ok",
			"gateway":     "ok",
			"plugin_host": "ok",
		},
		"domains":               0,
		"mailboxes":             0,
		"aliases":               0,
		"admins":                0,
		"tg_bindings":           0,
		"mailbox_storage_bytes": int64(0),
		"mailbox_quota_bytes":   int64(0),
		"outbox_pending":        0,
		"outbox_failed":         0,
		"delivery_24h": map[string]int{
			"sent":     0,
			"deferred": 0,
			"bounced":  0,
		},
		"tls_certs": map[string]any{
			"total":         0,
			"expiring_soon": 0,
			"error_count":   0,
		},
	}
	if r.pool == nil {
		return status, nil
	}
	var domains, mailboxes, aliases, admins, tgBindings, outboxPending, outboxFailed int
	var storageBytes, quotaBytes int64
	_ = r.pool.QueryRow(ctx, `SELECT count(*) FROM public.domains WHERE tenant_id = 1`).Scan(&domains)
	_ = r.pool.QueryRow(ctx, `SELECT count(*), COALESCE(SUM(quota_bytes), 0) FROM public.mailboxes WHERE tenant_id = 1`).Scan(&mailboxes, &quotaBytes)
	_ = r.pool.QueryRow(ctx, `SELECT count(*) FROM public.mailbox_aliases WHERE tenant_id = 1`).Scan(&aliases)
	_ = r.pool.QueryRow(ctx, `SELECT count(*) FROM public.users WHERE status = 'active'`).Scan(&admins)
	_ = r.pool.QueryRow(ctx, `SELECT count(*) FROM integration.plugin_account_links WHERE tenant_id = 1 AND revoked_at IS NULL`).Scan(&tgBindings)
	_ = r.pool.QueryRow(ctx, `SELECT COALESCE(SUM(used_bytes), 0) FROM public.mailbox_usage WHERE tenant_id = 1`).Scan(&storageBytes)
	_ = r.pool.QueryRow(ctx, `SELECT count(*) FROM integration.outbox_events WHERE status = 'pending'`).Scan(&outboxPending)
	_ = r.pool.QueryRow(ctx, `SELECT count(*) FROM integration.outbox_events WHERE status = 'failed'`).Scan(&outboxFailed)

	status["domains"] = domains
	status["mailboxes"] = mailboxes
	status["aliases"] = aliases
	status["admins"] = admins
	status["tg_bindings"] = tgBindings
	status["mailbox_storage_bytes"] = storageBytes
	status["mailbox_quota_bytes"] = quotaBytes
	status["outbox_pending"] = outboxPending
	status["outbox_failed"] = outboxFailed

	var sent24, deferred24, bounced24 int
	_ = r.pool.QueryRow(ctx, `
		SELECT
			COALESCE(COUNT(*) FILTER (WHERE status = 'sent'), 0),
			COALESCE(COUNT(*) FILTER (WHERE status = 'deferred'), 0),
			COALESCE(COUNT(*) FILTER (WHERE status = 'bounced'), 0)
		FROM messaging.delivery_events
		WHERE created_at >= now() - interval '24 hours'
	`).Scan(&sent24, &deferred24, &bounced24)
	status["delivery_24h"] = map[string]int{
		"sent":     sent24,
		"deferred": deferred24,
		"bounced":  bounced24,
	}
	status["deferred_count"] = deferred24

	var backupStatus string
	var backupAt time.Time
	var backupBytes int64
	if err := r.pool.QueryRow(ctx, `
		SELECT status, created_at, COALESCE(size_bytes, 0)
		FROM ops.backup_runs
		ORDER BY created_at DESC
		LIMIT 1
	`).Scan(&backupStatus, &backupAt, &backupBytes); err == nil {
		status["last_backup_status"] = backupStatus
		status["last_backup_at"] = backupAt.UTC().Format(time.RFC3339)
		status["last_backup_bytes"] = backupBytes
	}

	var certTotal, certExpiring, certErrors int
	var nextExpiry *time.Time
	if err := r.pool.QueryRow(ctx, `
		SELECT
			count(*),
			COALESCE(COUNT(*) FILTER (WHERE expires_at IS NOT NULL AND expires_at < now() + interval '14 days'), 0),
			COALESCE(COUNT(*) FILTER (WHERE status = 'error'), 0),
			MIN(expires_at)
		FROM public.tls_certificates
	`).Scan(&certTotal, &certExpiring, &certErrors, &nextExpiry); err == nil {
		tc := map[string]any{
			"total":         certTotal,
			"expiring_soon": certExpiring,
			"error_count":   certErrors,
		}
		if nextExpiry != nil {
			tc["next_expiry_at"] = nextExpiry.UTC().Format(time.RFC3339)
		}
		status["tls_certs"] = tc
	}
	return status, nil
}

func (r *pgPluginOpsReader) ListAlerts(_ context.Context, _ int) ([]map[string]any, error) {
	return []map[string]any{}, nil
}

type pgPluginMailProxy struct {
	urmaildURL     string
	internalSecret string
	client         *http.Client
}

func (p *pgPluginMailProxy) MintBindSecret(ctx context.Context, pluginID string, mailboxID int64) (map[string]any, error) {
	var out map[string]any
	err := p.doInternal(ctx, http.MethodPost, fmt.Sprintf("/mailboxes/%d/app-password", mailboxID), map[string]any{
		"plugin_id": pluginID,
	}, &out)
	return out, err
}

func (p *pgPluginMailProxy) doInternal(ctx context.Context, method, path string, reqBody, respBody any) error {
	base := strings.TrimRight(p.urmaildURL, "/")
	if base == "" {
		base = "http://127.0.0.1:8080"
	}
	var bodyReader io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, base+"/api/v1/internal/plugin-mail"+path, bodyReader)
	if err != nil {
		return err
	}
	if pluginID, ok := ctx.Value(authenticatedPluginIDKey{}).(string); ok {
		req.Header.Set("X-Plugin-ID", pluginID)
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if p.internalSecret != "" {
		req.Header.Set("X-Internal-Secret", p.internalSecret)
	}
	cli := p.client
	if cli == nil {
		cli = &http.Client{Timeout: 20 * time.Second}
	}
	resp, err := cli.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("plugin-mail %s %s: status %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(rawResp)))
	}
	if respBody != nil && len(rawResp) > 0 {
		return json.Unmarshal(rawResp, respBody)
	}
	return nil
}

func (p *pgPluginMailProxy) ListFolders(ctx context.Context, mailboxID int64) ([]PluginMailFolder, error) {
	var res struct {
		Folders []PluginMailFolder `json:"folders"`
	}
	if err := p.doInternal(ctx, http.MethodGet, fmt.Sprintf("/mailboxes/%d/folders", mailboxID), nil, &res); err != nil {
		return nil, err
	}
	if res.Folders == nil {
		return []PluginMailFolder{}, nil
	}
	return res.Folders, nil
}

func (p *pgPluginMailProxy) ListMessages(ctx context.Context, mailboxID int64, opts PluginListMessagesOpts) (PluginMailListResult, error) {
	q := url.Values{}
	if strings.TrimSpace(opts.Folder) != "" {
		q.Set("folder", strings.TrimSpace(opts.Folder))
	}
	if opts.Limit > 0 {
		q.Set("limit", strconv.Itoa(opts.Limit))
	}
	if opts.Offset > 0 {
		q.Set("offset", strconv.Itoa(opts.Offset))
	}
	if strings.TrimSpace(opts.Query) != "" {
		q.Set("q", strings.TrimSpace(opts.Query))
	}
	if opts.UnreadOnly {
		q.Set("unread_only", "true")
	}
	if opts.StarredOnly {
		q.Set("starred_only", "true")
	}
	path := fmt.Sprintf("/mailboxes/%d/messages", mailboxID)
	if enc := q.Encode(); enc != "" {
		path += "?" + enc
	}
	var res PluginMailListResult
	if err := p.doInternal(ctx, http.MethodGet, path, nil, &res); err != nil {
		return PluginMailListResult{}, err
	}
	if res.Messages == nil {
		res.Messages = []PluginMailMessageSummary{}
	}
	return res, nil
}

func (p *pgPluginMailProxy) GetMessage(ctx context.Context, mailboxID, uid int64, opts PluginGetMessageOpts) (PluginMailMessageDetail, error) {
	q := url.Values{}
	if strings.TrimSpace(opts.Folder) != "" {
		q.Set("folder", strings.TrimSpace(opts.Folder))
	}
	if strings.TrimSpace(opts.LoadImages) != "" {
		q.Set("load_images", strings.TrimSpace(opts.LoadImages))
	}
	if strings.TrimSpace(opts.MarkSeen) != "" {
		q.Set("mark_seen", strings.TrimSpace(opts.MarkSeen))
	}
	if strings.TrimSpace(opts.Theme) != "" {
		q.Set("theme", strings.TrimSpace(opts.Theme))
	}
	path := fmt.Sprintf("/mailboxes/%d/messages/%d", mailboxID, uid)
	if enc := q.Encode(); enc != "" {
		path += "?" + enc
	}
	var res PluginMailMessageDetail
	if err := p.doInternal(ctx, http.MethodGet, path, nil, &res); err != nil {
		return PluginMailMessageDetail{}, err
	}
	return res, nil
}

func (p *pgPluginMailProxy) ApplyMessageActions(ctx context.Context, mailboxID int64, folder string, uids []int64, actions []string) error {
	return p.doInternal(ctx, http.MethodPost, fmt.Sprintf("/mailboxes/%d/messages/actions", mailboxID), map[string]any{
		"folder":  folder,
		"uids":    uids,
		"actions": actions,
	}, nil)
}

func (p *pgPluginMailProxy) MoveMessage(ctx context.Context, mailboxID, uid int64, folder, targetFolder string) error {
	return p.doInternal(ctx, http.MethodPost, fmt.Sprintf("/mailboxes/%d/messages/%d/move", mailboxID, uid), map[string]any{
		"folder":        folder,
		"target_folder": targetFolder,
	}, nil)
}

func (p *pgPluginMailProxy) CreateAttachmentLinks(_ context.Context, _ int64, _ PluginAttachmentLinksRequest) ([]PluginAttachmentLink, error) {
	return []PluginAttachmentLink{}, nil
}

func (p *pgPluginMailProxy) GetAttachment(ctx context.Context, mailboxID, uid int64, folder, partID string) (PluginAttachmentData, error) {
	q := url.Values{}
	if strings.TrimSpace(folder) != "" {
		q.Set("folder", strings.TrimSpace(folder))
	}
	path := fmt.Sprintf("/mailboxes/%d/messages/%d/attachments/%s", mailboxID, uid, url.PathEscape(partID))
	if enc := q.Encode(); enc != "" {
		path += "?" + enc
	}
	var out PluginAttachmentData
	if err := p.doInternal(ctx, http.MethodGet, path, nil, &out); err != nil {
		return PluginAttachmentData{}, err
	}
	return out, nil
}

func (p *pgPluginMailProxy) GetMailboxPreferences(ctx context.Context, mailboxID int64) (map[string]any, error) {
	var out map[string]any
	if err := p.doInternal(ctx, http.MethodGet, fmt.Sprintf("/mailboxes/%d/preferences", mailboxID), nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (p *pgPluginMailProxy) UpdateMailboxPreferences(ctx context.Context, mailboxID int64, patch map[string]any) (map[string]any, error) {
	var out map[string]any
	if err := p.doInternal(ctx, http.MethodPatch, fmt.Sprintf("/mailboxes/%d/preferences", mailboxID), patch, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (p *pgPluginMailProxy) ListContacts(ctx context.Context, mailboxID int64, query string, limit int) ([]map[string]any, error) {
	q := url.Values{}
	if strings.TrimSpace(query) != "" {
		q.Set("q", strings.TrimSpace(query))
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	path := fmt.Sprintf("/mailboxes/%d/contacts", mailboxID)
	if enc := q.Encode(); enc != "" {
		path += "?" + enc
	}
	var res struct {
		Contacts []map[string]any `json:"contacts"`
	}
	if err := p.doInternal(ctx, http.MethodGet, path, nil, &res); err != nil {
		return nil, err
	}
	if res.Contacts == nil {
		return []map[string]any{}, nil
	}
	return res.Contacts, nil
}

func (p *pgPluginMailProxy) SendMessage(ctx context.Context, mailboxID int64, req PluginSendRequest) (PluginSendResult, error) {
	var res PluginSendResult
	if err := p.doInternal(ctx, http.MethodPost, fmt.Sprintf("/mailboxes/%d/send", mailboxID), req, &res); err != nil {
		return PluginSendResult{}, err
	}
	return res, nil
}

type pgPluginDeliveryStore struct {
	pool           *pgxpool.Pool
	baseURL        string
	internalSecret []byte
}

func (s *pgPluginDeliveryStore) ListSubscribedPlugins(ctx context.Context, _ int64, eventType string) ([]webhook.PluginSubscription, error) {
	if s == nil || s.pool == nil {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx,
		`SELECT sub.plugin_id, sub.event_type, (sub.enabled AND p.enabled), COALESCE(p.oauth_client_id,'')
		 FROM integration.plugin_event_subscriptions sub
		 JOIN integration.plugins p ON p.id = sub.plugin_id
		 WHERE sub.event_type = $1
		   AND sub.enabled = true
		   AND p.enabled = true`,
		eventType,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []webhook.PluginSubscription
	for rows.Next() {
		var sub webhook.PluginSubscription
		var oauthClientID string
		if err := rows.Scan(&sub.PluginID, &sub.EventType, &sub.Enabled, &oauthClientID); err != nil {
			return nil, err
		}
		if len(s.internalSecret) > 0 {
			sub.SigningSecret = append([]byte(nil), s.internalSecret...)
		} else {
			sum := sha256.Sum256([]byte(sub.PluginID + ":" + oauthClientID))
			sub.SigningSecret = sum[:]
		}
		out = append(out, sub)
	}
	return out, rows.Err()
}

func (s *pgPluginDeliveryStore) GetPluginSubscription(ctx context.Context, pluginID, eventType string) (webhook.PluginSubscription, error) {
	if s == nil || s.pool == nil {
		return webhook.PluginSubscription{}, webhook.ErrPluginDeliveryNotFound
	}
	var sub webhook.PluginSubscription
	var oauthClientID string
	err := s.pool.QueryRow(ctx,
		`SELECT sub.plugin_id, sub.event_type, (sub.enabled AND p.enabled), COALESCE(p.oauth_client_id,'')
		 FROM integration.plugin_event_subscriptions sub
		 JOIN integration.plugins p ON p.id = sub.plugin_id
		 WHERE sub.plugin_id = $1 AND sub.event_type = $2`,
		pluginID, eventType,
	).Scan(&sub.PluginID, &sub.EventType, &sub.Enabled, &oauthClientID)
	if errors.Is(err, pgx.ErrNoRows) {
		return webhook.PluginSubscription{}, webhook.ErrPluginDeliveryNotFound
	}
	if err != nil {
		return webhook.PluginSubscription{}, err
	}
	if len(s.internalSecret) > 0 {
		sub.SigningSecret = append([]byte(nil), s.internalSecret...)
	} else {
		sum := sha256.Sum256([]byte(sub.PluginID + ":" + oauthClientID))
		sub.SigningSecret = sum[:]
	}
	return sub, nil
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

func (p *pgSSOProvisioner) SetAppPasswordOnly(_ context.Context, _, _ int64, _ bool) error {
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

func (c *pgSuppressionChecker) IsSuppressed(_ context.Context, _ int64, _ string) (bool, error) {
	return false, nil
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

func normalizeCoreVersion(v string) string {
	trimmed := strings.TrimSpace(v)
	if trimmed == "" || strings.EqualFold(trimmed, "dev") {
		return "1.0.0"
	}
	if _, err := contracts.ParseSemVer(trimmed); err != nil {
		return "1.0.0"
	}
	return strings.TrimPrefix(trimmed, "v")
}

const (
	// bootAutoUpgradePerPluginTimeout bounds one catalog fetch + install during the
	// background auto-upgrade pass.
	bootAutoUpgradePerPluginTimeout = 30 * time.Second
	// bootAutoUpgradeTotalTimeout bounds the whole background auto-upgrade pass.
	bootAutoUpgradeTotalTimeout = 5 * time.Minute
	// bootThemeFetchTimeout bounds a single theme catalog fetch on the boot path.
	bootThemeFetchTimeout = 5 * time.Second
	// bootThemeFetchBudget is the total network time themes may spend during boot.
	bootThemeFetchBudget = 20 * time.Second
)

// PluginSubsystemDegraded reports whether the boot compatibility check hit a failure it
// had to tolerate (the core keeps running; the plugin/theme subsystem may be partial).
func (s *Service) PluginSubsystemDegraded() bool {
	return s != nil && s.pluginDegraded.Load()
}

func (s *Service) markPluginSubsystemDegraded(reason string, err error) {
	if s == nil {
		return
	}
	s.pluginDegraded.Store(true)
	if s.logger != nil {
		s.logger.Error("plugin subsystem degraded; core startup continues",
			zap.String("reason", reason), zap.Error(err))
	}
}

// RunBootCompatibilityCheck evaluates installed plugins and themes against the running core
// contracts, disabling incompatible extensions (and activating hook safe mode where
// required) or auto-restoring previously disabled extensions after a core rollback.
//
// A misbehaving plugin or theme must never stop the core: every failure (including a
// panic) is logged, flips the "plugin subsystem degraded" flag and is otherwise ignored,
// so this method never returns an error for extension problems. Catalog network access
// (auto-upgrade) happens in a background goroutine with independent timeouts.
func (s *Service) RunBootCompatibilityCheck(ctx context.Context, onChanged func(context.Context)) error {
	if s == nil {
		return nil
	}
	defer func() {
		if r := recover(); r != nil {
			s.markPluginSubsystemDegraded("panic in boot compatibility check", fmt.Errorf("%v", r))
		}
	}()
	coreVer := normalizeCoreVersion(s.coreVersion)
	core := contracts.CurrentCoreContracts(coreVer)

	s.runPluginBootCheck(ctx, core, coreVer, onChanged)
	s.runThemeBootCheck(ctx, core, coreVer)
	return nil
}

func (s *Service) runPluginBootCheck(ctx context.Context, core contracts.CoreContracts, coreVer string, onChanged func(context.Context)) {
	if s.openAPI == nil || s.openAPI.Plugins == nil {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			s.markPluginSubsystemDegraded("panic in plugin boot reconcile", fmt.Errorf("%v", r))
		}
	}()
	bundledDir := strings.TrimSpace(s.bundledPluginsDir)
	if bundledDir == "" {
		bundledDir = strings.TrimSpace(s.openAPI.BundledPluginsDir)
	}
	if bundledDir == "" {
		bundledDir = catalog.DefaultBundledDir
	}
	hooks := &bootCompatHooks{
		pool:       s.platformPool,
		auditor:    s.openAPI.PluginAuditor,
		catalog:    s.openAPI.Catalog,
		bundledDir: bundledDir,
		logger:     s.logger,
		onChanged:  onChanged,
	}
	res, err := s.openAPI.Plugins.ReconcileBootCompatibility(ctx, core, hooks)
	if err != nil {
		s.markPluginSubsystemDegraded("plugin boot reconcile failed", err)
	}
	for _, e := range res.Errors {
		if s.logger != nil {
			s.logger.Warn("plugin boot reconcile: tolerated error",
				zap.String("plugin_id", e.PluginID), zap.String("step", e.Step), zap.String("error", e.Error))
		}
	}
	if len(res.Errors) > 0 || len(res.QuarantinedIDs) > 0 {
		s.markPluginSubsystemDegraded("plugin boot reconcile tolerated failures",
			fmt.Errorf("%d error(s), quarantined=%v", len(res.Errors), res.QuarantinedIDs))
	}
	if s.logger != nil && (len(res.DisabledIDs) > 0 || len(res.RestoredIDs) > 0 || len(res.SafeModeStages) > 0 || len(res.QuarantinedIDs) > 0) {
		s.logger.Info("boot plugin compatibility check completed",
			zap.String("core_version", coreVer),
			zap.Int("checked", res.CheckedCount),
			zap.Strings("disabled", res.DisabledIDs),
			zap.Strings("restored", res.RestoredIDs),
			zap.Strings("quarantined", res.QuarantinedIDs),
			zap.Strings("safe_mode_stages", res.SafeModeStages),
		)
	}
	if len(res.AutoUpgradeCandidates) > 0 {
		s.startBackgroundAutoUpgrade(ctx, core, hooks, res.AutoUpgradeCandidates)
	}
}

// startBackgroundAutoUpgrade runs the catalog-dependent auto-upgrade pass outside the
// startup critical path, bounded by independent timeouts.
func (s *Service) startBackgroundAutoUpgrade(ctx context.Context, core contracts.CoreContracts, hooks plugin.CompatReconcileHooks, ids []string) {
	plugins := s.openAPI.Plugins
	logger := s.logger
	ids = slices.Clone(ids)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				s.markPluginSubsystemDegraded("panic in background plugin auto-upgrade", fmt.Errorf("%v", r))
			}
		}()
		bgCtx, cancel := context.WithTimeout(ctx, bootAutoUpgradeTotalTimeout)
		defer cancel()
		res := plugins.AutoUpgradeIncompatible(bgCtx, core, hooks, ids, bootAutoUpgradePerPluginTimeout)
		if logger == nil {
			return
		}
		for _, e := range res.Errors {
			logger.Warn("plugin auto-upgrade: tolerated error",
				zap.String("plugin_id", e.PluginID), zap.String("step", e.Step), zap.String("error", e.Error))
		}
		if len(res.AutoUpgraded) > 0 {
			logger.Info("background plugin auto-upgrade completed", zap.Strings("auto_upgraded", res.AutoUpgraded))
		}
	}()
}

func (s *Service) runThemeBootCheck(ctx context.Context, core contracts.CoreContracts, coreVer string) {
	themeSvc := s.Themes
	if themeSvc == nil && s.openAPI != nil {
		themeSvc = s.openAPI.Themes
	}
	if themeSvc == nil {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			s.markPluginSubsystemDegraded("panic in theme boot reconcile", fmt.Errorf("%v", r))
		}
	}()
	var thHooks theme.CompatReconcileHooks
	if s.openAPI != nil {
		bundledDir := strings.TrimSpace(s.openAPI.BundledPluginsDir)
		if bundledDir == "" {
			bundledDir = catalog.DefaultBundledDir
		}
		thHooks = &themeBootCompatHooks{
			bootCompatHooks: &bootCompatHooks{
				pool:       s.platformPool,
				auditor:    s.openAPI.PluginAuditor,
				catalog:    s.openAPI.Catalog,
				bundledDir: bundledDir,
				logger:     s.logger,
			},
			fetchBudgetUntil: time.Now().Add(bootThemeFetchBudget),
		}
	}
	tres, err := themeSvc.ReconcileThemes(ctx, core, thHooks)
	if err != nil {
		s.markPluginSubsystemDegraded("theme boot reconcile failed", err)
		return
	}
	if len(tres.Errors) > 0 {
		s.markPluginSubsystemDegraded("theme boot reconcile tolerated failures",
			fmt.Errorf("%d error(s)", len(tres.Errors)))
	}
	if s.logger != nil && (len(tres.DisabledIDs) > 0 || len(tres.RestoredIDs) > 0 || len(tres.AutoUpgraded) > 0) {
		s.logger.Info("boot theme compatibility check completed",
			zap.String("core_version", coreVer),
			zap.Int("checked", tres.CheckedCount),
			zap.Strings("disabled", tres.DisabledIDs),
			zap.Strings("restored", tres.RestoredIDs),
			zap.Strings("auto_upgraded", tres.AutoUpgraded),
		)
	}
}

type bootCompatHooks struct {
	pool       *pgxpool.Pool
	auditor    PluginAuditor
	catalog    *catalog.Service
	bundledDir string
	logger     *zap.Logger
	onChanged  func(context.Context)
}

var _ plugin.CompatAutoUpdateHooks = (*bootCompatHooks)(nil)

func (h *bootCompatHooks) FindAndFetchCompatibleUpdate(ctx context.Context, pl plugin.PluginRecord, core contracts.CoreContracts) ([]byte, string, bool, error) {
	if h == nil || h.catalog == nil {
		return nil, "", false, nil
	}
	bundledDir := strings.TrimSpace(h.bundledDir)
	if bundledDir == "" {
		bundledDir = catalog.DefaultBundledDir
	}
	updates, err := h.catalog.AvailableUpdates(ctx, []catalog.InstalledSummary{{
		ID:           pl.ID,
		Kind:         catalog.KindPlugin,
		Version:      pl.Version,
		Incompatible: true,
	}}, core, bundledDir)
	if err != nil {
		return nil, "", false, err
	}
	if len(updates) == 0 {
		return nil, "", false, nil
	}
	upd := updates[0]
	archiveBytes, err := h.catalog.DownloadRelease(ctx, upd.Release)
	if err != nil {
		return nil, "", false, err
	}
	return archiveBytes, upd.Release.Version, true, nil
}

type themeBootCompatHooks struct {
	*bootCompatHooks
	// fetchBudgetUntil caps the total time boot may spend on theme catalog fetches.
	fetchBudgetUntil time.Time
}

var _ theme.CompatAutoUpdateHooks = (*themeBootCompatHooks)(nil)

func (h *themeBootCompatHooks) FindAndFetchCompatibleUpdate(ctx context.Context, t theme.ThemeRecord, core contracts.CoreContracts) ([]byte, string, bool, error) {
	if h == nil || h.bootCompatHooks == nil || h.catalog == nil {
		return nil, "", false, nil
	}
	// Themes are reconciled synchronously during boot, so catalog access is strictly
	// bounded: a per-fetch timeout plus an overall budget; beyond it nothing is fetched.
	if !h.fetchBudgetUntil.IsZero() && !time.Now().Before(h.fetchBudgetUntil) {
		return nil, "", false, nil
	}
	fetchCtx, cancel := context.WithTimeout(ctx, bootThemeFetchTimeout)
	defer cancel()
	ctx = fetchCtx
	bundledDir := strings.TrimSpace(h.bundledDir)
	if bundledDir == "" {
		bundledDir = catalog.DefaultBundledDir
	}
	updates, err := h.catalog.AvailableUpdates(ctx, []catalog.InstalledSummary{{
		ID:           t.ID,
		Kind:         catalog.KindTheme,
		Version:      t.ActiveVersion,
		Incompatible: true,
	}}, core, bundledDir)
	if err != nil {
		return nil, "", false, err
	}
	if len(updates) == 0 {
		return nil, "", false, nil
	}
	upd := updates[0]
	archiveBytes, err := h.catalog.DownloadRelease(ctx, upd.Release)
	if err != nil {
		return nil, "", false, err
	}
	return archiveBytes, upd.Release.Version, true, nil
}

func (h *bootCompatHooks) UpsertAlert(ctx context.Context, alertKey, _ /* severity */, _ /* summary */ string, _ any) error {
	if h == nil || h.pool == nil {
		return nil
	}
	kind := "plugin_compatibility"
	switch {
	case strings.HasPrefix(alertKey, "hook_stage_safe_mode:"):
		kind = "hook_stage_safe_mode"
	case strings.HasPrefix(alertKey, "plugin_incompatible:"):
		kind = "plugin_incompatible"
	case strings.HasPrefix(alertKey, "theme_incompatible:"):
		kind = "theme_incompatible"
	}
	_, err := h.pool.Exec(ctx,
		`INSERT INTO public.operational_alerts (alert_key, kind, state)
		 VALUES ($1, $2, 'firing')
		 ON CONFLICT (alert_key) DO UPDATE
		 SET kind = EXCLUDED.kind,
		     state = 'firing',
		     first_seen_at = CASE WHEN public.operational_alerts.state = 'resolved' THEN now() ELSE public.operational_alerts.first_seen_at END,
		     last_seen_at = now(),
		     resolved_at = NULL`,
		alertKey, kind,
	)
	if err != nil && h.logger != nil {
		h.logger.Warn("upsert boot compat operational alert failed", zap.String("alert_key", alertKey), zap.Error(err))
	}
	return err
}

func (h *bootCompatHooks) ResolveAlert(ctx context.Context, alertKey string) error {
	if h == nil || h.pool == nil {
		return nil
	}
	_, err := h.pool.Exec(ctx,
		`UPDATE public.operational_alerts
		 SET state = 'resolved', last_seen_at = now(), resolved_at = now()
		 WHERE alert_key = $1`,
		alertKey,
	)
	if err != nil && h.logger != nil {
		h.logger.Warn("resolve boot compat operational alert failed", zap.String("alert_key", alertKey), zap.Error(err))
	}
	return err
}

func (h *bootCompatHooks) WriteAuditLog(ctx context.Context, action, targetID string, details any) error {
	if h == nil || h.auditor == nil {
		return nil
	}
	var detailStr string
	if details != nil {
		if raw, err := json.Marshal(details); err == nil {
			detailStr = string(raw)
		}
	}
	h.auditor.LogPluginAction(ctx, 0, 1, action, targetID, "", "system:compat-reconciler", detailStr)
	return nil
}

func (h *bootCompatHooks) OnPluginsChanged(ctx context.Context, pluginIDs []string) error {
	if h != nil && h.onChanged != nil && len(pluginIDs) > 0 {
		h.onChanged(ctx)
	}
	return nil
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
		defer func() { _ = resp.Body.Close() }()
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

func (b *pgPluginClientBinder) BindClient(ctx context.Context, tenantID int64, pluginID string, scopes []string) (string, string, error) {
	resp, err := b.oauth.RegisterInternalClient(ctx, oauth.DynamicClientRegistrationRequest{
		TenantID:                &tenantID,
		ClientName:              "plugin:" + pluginID,
		GrantTypes:              []string{"client_credentials"},
		Scopes:                  scopes,
		TokenEndpointAuthMethod: "client_secret_basic",
	})
	if err != nil {
		return "", "", err
	}
	return resp.Client.ClientID, resp.ClientSecret, nil
}

// RevokeClient revokes a plugin's OAuth client and every token issued to it.
func (b *pgPluginClientBinder) RevokeClient(ctx context.Context, clientID string) error {
	if b == nil || b.oauth == nil {
		return errors.New("plugin oauth binder is not configured")
	}
	return b.oauth.RevokeClient(ctx, clientID)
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
		defer func() { _ = resp.Body.Close() }()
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
						defer func() { _ = mbResp.Body.Close() }()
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
		       COALESCE(EXTRACT(EPOCH FROM s.mfa_verified_at)::bigint, 0),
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
		&rec.MfaVerifiedAt,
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

type netTXTDNSVerifier struct {
	lookupTXT func(ctx context.Context, name string) ([]string, error)
}

func (v netTXTDNSVerifier) VerifyDomainDNS(ctx context.Context, fqdn, token string) (bool, error) {
	fqdn = strings.TrimSpace(fqdn)
	token = strings.TrimSpace(token)
	if fqdn == "" || token == "" {
		return false, nil
	}
	lookup := v.lookupTXT
	if lookup == nil {
		lookup = net.DefaultResolver.LookupTXT
	}
	qCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var lastErr error
	for _, name := range []string{"_urmail-verify." + fqdn, fqdn} {
		records, err := lookup(qCtx, name)
		if err != nil {
			var dnsErr *net.DNSError
			if errors.As(err, &dnsErr) && dnsErr.IsNotFound {
				continue
			}
			lastErr = err
			continue
		}
		for _, rec := range records {
			if strings.TrimSpace(rec) == token {
				return true, nil
			}
		}
	}
	if lastErr != nil {
		return false, lastErr
	}
	return false, nil
}
