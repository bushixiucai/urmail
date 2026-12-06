// Package api wires the HTTP surface of urMail.cn.
package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.uber.org/zap"

	"github.com/bushixiucai/urmail/internal/agent"
	"github.com/bushixiucai/urmail/internal/ai"
	"github.com/bushixiucai/urmail/internal/api/handlers"
	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/autoconfig"
	"github.com/bushixiucai/urmail/internal/caldav"
	"github.com/bushixiucai/urmail/internal/carddav"
	"github.com/bushixiucai/urmail/internal/certs"
	appcollab "github.com/bushixiucai/urmail/internal/collab"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/dnsprovider"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
	"github.com/bushixiucai/urmail/internal/eas"
	"github.com/bushixiucai/urmail/internal/i18n"
	"github.com/bushixiucai/urmail/internal/onboarding"
	"github.com/bushixiucai/urmail/internal/rendercache"
	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/telegrambridge"
	"github.com/bushixiucai/urmail/internal/web"
	"github.com/bushixiucai/urmail/internal/webmail"
)

// Options carries the dependencies of the HTTP server.
type Options struct {
	DNSAuthorityAgent  handlers.DNSAuthorityAgent
	BrandHostTXTLookup func(context.Context, string) ([]string, error)
	// ArchiveRoot overrides the trusted archive storage root for isolated hosts.
	ArchiveRoot      string
	DevMode          bool
	Quarantined      bool
	MarketingEnabled bool
	WorkersHeld      bool
	SieveGateReady   func() bool
	DNSPlans         *onboarding.Service
	Logger           *zap.Logger
	// AppPool is the tenant-scoped pool.
	AppPool *db.Pool
	// PlatformPool is the platform-scoped pool.
	PlatformPool *db.Pool
	// Dedicated workload pools; nil preserves legacy embedders and tests.
	AIAppPool             *db.Pool
	AIPlatformPool        *db.Pool
	MarketingAppPool      *db.Pool
	MarketingPlatformPool *db.Pool
	// Messages is the message catalog.
	Messages *i18n.Store
	// Version is reported by /api/v1/healthz.
	Version string
	// AppName overrides the default fallback brand and MFA issuer ("urMail").
	AppName string
	// MyHostname is the public MX host advertised in domain DNS guidance.
	MyHostname string
	// PrimaryDomain is the mail primary domain; it drives the parent-domain
	// AuthProxy cookie domain (GRAFANA-DESIGN §4) and the Grafana site host.
	PrimaryDomain string
	// Reconcile is the configuration reconcile trigger.
	Reconcile handlers.ReconcileTrigger
	// Recall processes persisted local mailbox recalls through the root agent.
	Recall             handlers.RecallExpunger
	Queue              handlers.QueueReader
	TelemetryStream    string
	RoundcubeBridgeKey string
	RoundcubeEnabled   bool
	WebmailNative      bool
	// Nil preserves the historical protocol-enabled behavior for embedders.
	CardDAVEnabled *bool
	CalDAVEnabled  *bool
	EASEnabled     *bool
	IMAPAddr       string
	// SMTPAddr is the loopback submission endpoint for native webmail send.
	// Empty defaults to 127.0.0.1:587.
	SMTPAddr         string
	AICloudEndpoints []string
	AILocalEndpoints []string
	SieveActivator   handlers.SieveActivator
	StorageRoot      string
	MetricsToken     string
	// WebmailVault holds IMAP passwords for live native sessions (process memory).
	WebmailVault webmail.CredentialVault
	// WebmailSubmitter is the loopback submission endpoint for mailbox-originated
	// outbound mail such as calendar invitations.
	WebmailSubmitter webmail.Submitter

	// Audit receives one row per successful mutating tenant request.
	Audit middleware.AuditWriter
	// Secrets encrypts TOTP seeds at rest. Nil keeps legacy plaintext support.
	Secrets handlers.SecretsBox
	// DNSProvider writes verification records for delegated domains when set.
	DNSProvider dnsprovider.Provider
	// DNSManagedZones allow-lists the zones DNSProvider may write; a domain
	// outside them verifies manually (M5 review 3.11).
	DNSManagedZones []string
	// QuoteHMACKey signs support diagnostics.
	QuoteHMACKey string
	// WebmailRenderKey signs webmail image proxy URLs and link
	// confirmation tokens. An empty key disables both: remote images stay
	// blocked and links keep their plain form.
	WebmailRenderKey []byte
	// BaseURL is the public panel origin used for Stripe redirects.
	BaseURL string
	// MarketingTokens verifies stateless, signed unsubscribe tokens.
	MarketingTokens interface {
		VerifyUnsubscribeToken(string) (int64, string, bool)
	}
	// TelegramStore backs panel/webmail Telegram bindings and Push MFA.
	TelegramStore *telegrambridge.Store
	// PluginInternalSecret authenticates /api/v1/internal/telegram/* requests.
	PluginInternalSecret string
	// PlatformConfigPepper decrypts integration.plugins.platform_config_encrypted.
	PlatformConfigPepper string
	// AgentSocket is the root agent unix socket path.
	AgentSocket string
	// PublicIPv4 and PublicIPv6 are the host public addresses used for web DNS generation/checks.
	PublicIPv4         string
	PublicIPv6         string
	GrafanaHostname    string
	CORSAllowedOrigins []string
}

// workloadPoolDefaults keeps existing embedders working while production supplies
// explicit capacity-isolated pools.
func workloadPoolDefaults(opts Options) Options {
	if opts.AIAppPool == nil {
		opts.AIAppPool = opts.AppPool
	}
	if opts.AIPlatformPool == nil {
		opts.AIPlatformPool = opts.PlatformPool
	}
	if opts.MarketingAppPool == nil {
		opts.MarketingAppPool = opts.AppPool
	}
	if opts.MarketingPlatformPool == nil {
		opts.MarketingPlatformPool = opts.PlatformPool
	}
	return opts
}

func workloadTenantGroup(v1 *gin.RouterGroup, opts Options, auth middleware.SessionStore, adminStore middleware.AdminAccessStore, pool *db.Pool) *gin.RouterGroup {
	group := v1.Group("")
	if opts.Audit != nil {
		group.Use(middleware.Audit(opts.Audit, opts.Logger))
	}
	group.Use(middleware.RequireAuth(auth), middleware.AttachAdminAccess(adminStore), middleware.RequireTenantTx(pool, opts.Logger), middleware.RequireCSRF())
	return group
}

// New builds the gin engine with all middleware and routes attached.
func New(opts Options) *gin.Engine {
	opts = workloadPoolDefaults(opts)
	if opts.Logger == nil {
		opts.Logger = zap.NewNop()
	}
	gin.SetMode(gin.ReleaseMode)

	engine := gin.New()
	// Dev stacks listen on 127.0.0.1:<dev port>, which can never match the
	// configured canonical mail host; pinning it there would 403 every
	// platform-admin request. Production keeps the canonical pin.
	devCanonical := opts.MyHostname
	if opts.DevMode {
		devCanonical = ""
	}
	brandHostBoundaryMiddleware := middleware.BrandHostBoundary(opts.PlatformPool, devCanonical)
	engine.Use(brandHostBoundaryMiddleware)
	engine.Use(collaborationProtocolGate(opts))
	clientConfig := autoconfig.Config{PrimaryMailHost: opts.MyHostname, POP3Enabled: true, CardDAVPath: "/api/v1/carddav/", CalDAVPath: "/caldav/", EASPath: "/Microsoft-Server-ActiveSync"}
	if !protocolEnabled(opts.CardDAVEnabled) {
		clientConfig.CardDAVPath = "-"
	}
	if !protocolEnabled(opts.CalDAVEnabled) {
		clientConfig.CalDAVPath = "-"
	}
	if !protocolEnabled(opts.EASEnabled) {
		clientConfig.EASPath = "-"
	}
	autoconfig.Mount(engine, clientConfig)

	// The reverse proxy is the only trusted peer. Client-supplied
	// X-Forwarded-For headers must not influence rate limiting or audit IPs.
	_ = engine.SetTrustedProxies([]string{"127.0.0.1", "::1"})
	engine.Use(middleware.RequestID())
	engine.Use(middleware.HTTPMetrics())
	engine.Use(middleware.Recover(opts.Logger))
	engine.Use(middleware.AccessLog(opts.Logger))
	if len(opts.CORSAllowedOrigins) > 0 {
		engine.Use(middleware.CORSAllowlist(opts.CORSAllowedOrigins))
	}
	if opts.Quarantined {
		engine.Use(func(c *gin.Context) {
			readOnly := c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead || c.Request.Method == http.MethodOptions
			authException := false
			if c.Request.Method == http.MethodPost {
				switch c.Request.URL.Path {
				case "/api/v1/auth/login", "/api/v1/auth/mfa/verify", "/api/v1/auth/mfa/push/start", "/api/v1/auth/logout":
					authException = true
				}
			}
			if readOnly || authException {
				c.Next()
				return
			}
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "RESTORE_QUARANTINED", "message": "error.RESTORE_QUARANTINED"}})
		})
	}

	engine.Use(middleware.BodyLimitWithMailboxUploads(1<<20, 16<<20))
	engine.Use(middleware.Timeout(30 * time.Second))

	// /metrics is operator-facing telemetry and must not be world-readable
	// (M6 review D12). With an auth store it requires a platform admin
	// session; the fallback keeps bare builds (no auth store) working and is
	// only reachable on deployments that never configure one.
	// NOTE: the platform admin group uses the same middleware set.

	// Bundled web assets
	engine.GET("/assets/*filepath", gin.WrapH(web.AssetHandler()))

	// Authentication runs against the platform pool: users, sessions and
	// tenants are covered by RLS, and the platform role bypasses it. All
	// tenant-scoped handlers run inside the RequireTenantTx transaction
	// instead, where the RLS context is published with SET LOCAL.
	var authStore store.Querier
	if opts.PlatformPool != nil {
		authStore = db.Querier(opts.PlatformPool)
	}
	var appQueries *store.Queries
	if opts.AppPool != nil {
		appQueries = db.Queries(opts.AppPool)
	}

	var aiPlatformQueries, marketingAppQueries, marketingPlatformQueries *store.Queries
	if opts.AIPlatformPool != nil {
		aiPlatformQueries = db.Queries(opts.AIPlatformPool)
	}
	if opts.MarketingAppPool != nil {
		marketingAppQueries = db.Queries(opts.MarketingAppPool)
	}
	if opts.MarketingPlatformPool != nil {
		marketingPlatformQueries = db.Queries(opts.MarketingPlatformPool)
	}

	adminAccessStore := middleware.NewPGAdminAccessStore(opts.PlatformPool)
	authHandler := handlers.NewAuthHandler(authStore)
	authHandler.AdminStore = adminAccessStore
	authHandler.Secrets = opts.Secrets
	authHandler.PanelDomain = opts.PrimaryDomain
	authHandler.Issuer = opts.AppName
	telegramStore := opts.TelegramStore
	if telegramStore == nil && opts.PlatformPool != nil {
		telegramStore = &telegrambridge.Store{
			AppPool:      opts.AppPool,
			PlatformPool: opts.PlatformPool,
			Pepper:       opts.PlatformConfigPepper,
			Secrets:      opts.Secrets,
		}
	}
	authHandler.Telegram = telegramStore
	var platformQueries *store.Queries
	if opts.PlatformPool != nil {
		platformQueries = db.Queries(opts.PlatformPool)
	}
	onboardingHandler := &handlers.OnboardingHandler{Store: appQueries}
	dnsPlanHandler := &handlers.DNSPlanHandler{Store: appQueries, Service: opts.DNSPlans}
	platformDNSCredHandler := &handlers.PlatformDNSCredentialHandler{Store: appQueries, Service: opts.DNSPlans}
	deploymentPreflightHandler := &handlers.DeploymentPreflightHandler{Pool: opts.AppPool, Store: appQueries, Hostname: opts.MyHostname, Agent: opts.DNSAuthorityAgent}
	adminEmail := ""
	if strings.TrimSpace(opts.PrimaryDomain) != "" {
		adminEmail = "hostmaster@" + strings.TrimSpace(opts.PrimaryDomain)
	}
	systemCertHandler := &handlers.SystemCertificateHandler{
		Store:       appQueries,
		Secrets:     opts.Secrets,
		AgentSocket: opts.AgentSocket,
		Reconcile:   opts.Reconcile,
		PrimaryHost: opts.MyHostname,
		AdminEmail:  adminEmail,
	}
	caddySitesHandler := &handlers.CaddySitesHandler{
		Store:           appQueries,
		PlatformPool:    opts.PlatformPool,
		Secrets:         opts.Secrets,
		AgentSocket:     opts.AgentSocket,
		Reconcile:       opts.Reconcile,
		MyHostname:      opts.MyHostname,
		PrimaryDomain:   opts.PrimaryDomain,
		GrafanaHostname: opts.GrafanaHostname,
		PublicIPv4:      opts.PublicIPv4,
		PublicIPv6:      opts.PublicIPv6,
	}
	domainHandler := handlers.NewDomainHandler(appQueries, opts.Reconcile)
	domainHandler.DNS = opts.DNSProvider
	domainHandler.DNSManagedZones = opts.DNSManagedZones
	domainHandler.Hostname = opts.MyHostname
	domainHandler.Verification = handlers.NewDomainVerificationRepository(opts.AppPool)
	mailboxHandler := handlers.NewMailboxHandler(appQueries, opts.Reconcile)
	aliasHandler := handlers.NewAliasHandler(appQueries, opts.Reconcile)
	archiveHandler := handlers.NewArchiveHandler(appQueries)
	archiveEvidence := handlers.ArchiveEvidence{Q: platformQueries}
	archiveContent := &handlers.ArchiveContentHandler{Store: appQueries, Root: opts.ArchiveRoot}
	transportHandler := handlers.NewTransportSecurityHandler(opts.PlatformPool, opts.AppPool, opts.MyHostname, opts.Reconcile)
	engine.GET("/.well-known/mta-sts.txt", transportHandler.Policy)
	engine.POST("/api/v1/tls-reports/:fqdn", middleware.RateLimitWindow(30, time.Minute, func(c *gin.Context) (string, bool) { return c.ClientIP() + "/" + c.Param("fqdn"), true }), transportHandler.Intake)
	supportHandler := &handlers.SupportHandler{Store: appQueries, Platform: platformQueries, PlatformPool: opts.PlatformPool, DiagnosticKey: []byte(opts.QuoteHMACKey)}
	recallHandler := &handlers.RecallHandler{AppPool: opts.AppPool, Store: appQueries, Platform: platformQueries, Expunger: opts.Recall}
	auditHandler := handlers.NewAuditHandler(appQueries)
	complianceGrantHandler := &handlers.ComplianceGrantHandler{Store: appQueries}
	brandingHandler := handlers.NewBrandingHandler(platformQueries)
	brandingHandler.PrimaryHost = opts.MyHostname
	brandingHandler.AppName = opts.AppName
	brandingHandler.Reconcile = opts.Reconcile
	platformHandler := handlers.NewPlatformHandler(platformQueries)
	platformHandler.Pool = opts.PlatformPool
	platformHandler.Reconcile = opts.Reconcile
	notificationHandler := &handlers.NotificationHandler{Store: appQueries}
	platformNotifications := &handlers.NotificationHandler{Store: platformQueries}
	bridgeKey := []byte(opts.RoundcubeBridgeKey)
	if !opts.RoundcubeEnabled {
		bridgeKey = nil
	}
	sieveBridge := &handlers.SieveBridgeHandler{Pool: opts.PlatformPool, Key: bridgeKey, Activator: opts.SieveActivator}
	mailboxAI := &handlers.MailboxAIService{Pool: opts.AIPlatformPool, Secrets: opts.Secrets, CloudEndpoints: opts.AICloudEndpoints, LocalEndpoints: opts.AILocalEndpoints, ResultCache: ai.NewResultCache()}
	aiConfiguration := &handlers.AIConfigurationHandler{HealthRepository: handlers.NewAIHealthRepository(opts.AIPlatformPool), Pool: opts.AIPlatformPool, Secrets: opts.Secrets, CloudEndpoints: opts.AICloudEndpoints, LocalEndpoints: opts.AILocalEndpoints}
	mailboxBridge := &handlers.MailboxBridgeHandler{Pool: opts.PlatformPool, Key: bridgeKey, AI: mailboxAI, Sieve: opts.SieveActivator}
	webmailVault := opts.WebmailVault
	if webmailVault == nil {
		webmailVault = webmail.NewMemoryVault()
	}
	if revoker, ok := webmailVault.(interface{ DeleteMailbox(int64, int64) }); ok {
		mailboxHandler.Vault = revoker
	}
	nativeStore := handlers.StoreMailboxNative{Q: platformQueries}
	// Runtime engine selection (V2 §1.9): SQLiteStore routes the slice-1
	// mailbox surface to the authoritative SQLite file; everything else
	// keeps its PG wiring. No PG fallback exists inside the slice. The
	// sqliteMode/sqliteStore values are established at the top of New for
	// the brand boundary and reused here.
	mailboxSessionLookup := middleware.MailboxSessionLookup(nativeStore)
	mailboxAuthStore := handlers.MailboxNativeAuth(nativeStore)
	mailboxSessionsStore := handlers.MailboxNativeSessions(nativeStore)
	mailboxSelfSettings := handlers.MailboxSelfSettingsStore(handlers.StoreMailboxSelfSettings{Pool: opts.PlatformPool})
	var mailboxRules handlers.MailboxRulesStore = handlers.StoreMailboxRules{Pool: opts.PlatformPool}
	var mailboxReadOnly handlers.MailboxReadOnlyStore
	smtpAddr := opts.SMTPAddr
	if smtpAddr == "" {
		smtpAddr = "127.0.0.1:587"
	}
	var loopbackPolicy *certs.LoopbackCertificatePolicy
	if strings.TrimSpace(opts.MyHostname) != "" {
		loopbackPolicy = &certs.LoopbackCertificatePolicy{ServerName: opts.MyHostname, SkipVerification: true}
	}
	aiDrafts := handlers.AIDrafts{Q: aiPlatformQueries}
	aiSearchAsk := &handlers.AISearchAsk{Pool: opts.AIPlatformPool, Dialer: webmail.NetDialer{Addr: opts.IMAPAddr, LoopbackPolicy: loopbackPolicy}, Vault: webmailVault, Secrets: opts.Secrets, ModelFor: handlers.TenantCitationModel(opts.AIPlatformPool, opts.Secrets, opts.AICloudEndpoints, opts.AILocalEndpoints)}
	aiSearchAsk.Accounting = handlers.AISearchAskAccounting{Pool: opts.AIPlatformPool}
	aiBudgetStatus := &handlers.AISearchAskAccounting{Pool: opts.AIPlatformPool}
	mailboxNative := &handlers.MailboxNativeHandler{
		MailHost:            opts.MyHostname,
		StorageRoot:         opts.StorageRoot,
		Enabled:             opts.WebmailNative && platformQueries != nil,
		Auth:                mailboxAuthStore,
		Sessions:            mailboxSessionsStore,
		ReadOnlyStore:       mailboxReadOnly,
		Vault:               webmailVault,
		Dialer:              webmail.NetDialer{DateIndex: &webmail.DateIndex{}, Addr: opts.IMAPAddr, AuthenticationSecrets: opts.Secrets, LoopbackPolicy: loopbackPolicy},
		Submitter:           webmail.NetSubmitter{Addr: smtpAddr, LoopbackPolicy: loopbackPolicy},
		Secrets:             opts.Secrets,
		AILocalEndpoints:    opts.AILocalEndpoints,
		Pool:                opts.PlatformPool,
		ConversationPool:    opts.AppPool,
		ConversationFilters: &handlers.ConversationFilters{},
		MaySend:             handlers.MailAllowed(platformQueries),
		RenderKey:           opts.WebmailRenderKey,
		RenderCache:         rendercache.New(),
		// WEBMAIL-005/006 mailbox self-service: signature, identities,
		// quota and managed-sieve rules through the existing safe pipeline.
		SelfSettings: mailboxSelfSettings,
		Rules:        mailboxRules,
		Sieve:        opts.SieveActivator,
	}
	if opts.WebmailSubmitter != nil {
		mailboxNative.Submitter = opts.WebmailSubmitter
	}
	if protocolEnabled(opts.EASEnabled) && platformQueries != nil {
		easServer := eas.NewServer(opts.PlatformPool)
		easServer.Vault = webmailVault
		easServer.Submitter = mailboxNative.Submitter
		easServer.Dialer = mailboxNative.Dialer
		easServer.MaySend = mailboxNative.MaySend
		easServer.SenderAllowed = mailboxNative.SelfSettings.SenderIdentityAllowed
		easServer.EmailFolders = eas.EmailFoldersFrom(mailboxNative.Dialer, webmailVault)
		easServer.Mail = eas.MailSourceFromDialer(mailboxNative.Dialer, webmailVault)
		mailboxNative.EAS = easServer
	}
	// AI methods get their own pool without moving core mailbox operations.
	mailboxNativeAI := *mailboxNative
	mailboxNativeAI.Pool = opts.AIPlatformPool
	contactsHandler := handlers.MailboxContactsHandler{Pool: opts.PlatformPool, Service: appcollab.Service{Q: platformQueries}, GroupStore: platformQueries, Groups: platformQueries}
	calendarHandler := handlers.MailboxCalendarHandler{Native: mailboxNative, Pool: opts.PlatformPool, Service: appcollab.Service{Q: platformQueries}, Submitter: mailboxNative.Submitter, Vault: webmailVault, MaySend: mailboxNative.MaySend}
	deliveryHandler := &handlers.DeliveryHandler{Store: appQueries, Platform: platformQueries, Queue: opts.Queue, AgentSocket: opts.AgentSocket, Stream: opts.TelemetryStream}
	marketingHandler := &handlers.MarketingHandler{Store: marketingAppQueries, Platform: marketingPlatformQueries, Secrets: opts.Secrets}
	marketingSuppressionHandler := &handlers.MarketingSuppressionHandler{Store: marketingAppQueries, Tokens: opts.MarketingTokens, AppPool: opts.MarketingAppPool, Messages: opts.Messages}

	engine.GET("/internal/metrics", middleware.MetricsAccess(opts.MetricsToken), gin.WrapH(promhttp.Handler()))
	// DAV-001 CardDAV adapter. It authenticates mailbox Bearer sessions
	// itself (same lookup as RequireMailboxAuth) and needs the WebDAV methods
	// PROPFIND/REPORT, which gin's Any() does not cover.
	protocolAuth := mailboxNative.ProtocolAuth()
	if platformQueries != nil && protocolEnabled(opts.CardDAVEnabled) {
		carddavServer := &carddav.Handler{Service: appcollab.Service{Q: platformQueries}, Sessions: nativeStore, Prefix: "/api/v1/carddav"}
		engine.Any("/.well-known/carddav", gin.WrapH(carddavServer))
		v1Any := func(method, path string) {
			engine.Handle(method, path, protocolAuth, gin.WrapH(carddavServer))
		}
		for _, m := range []string{"GET", "HEAD", "PUT", "DELETE", "OPTIONS", "PROPFIND", "REPORT"} {
			v1Any(m, "/api/v1/carddav/*path")
		}
	}
	// Mount the writable CalDAV server, not the legacy read-only export
	// helper. Both aliases keep one authenticated mailbox principal.
	for _, method := range []string{"GET", "HEAD", "OPTIONS", "PROPFIND", "REPORT"} {
		engine.Handle(method, "/.well-known/caldav", func(c *gin.Context) {
			c.Redirect(http.StatusMovedPermanently, "/caldav/")
		})
	}
	if platformQueries != nil && protocolEnabled(opts.CalDAVEnabled) {
		calendarServer := caldav.NewServer(platformQueries)
		serveCalendar := func(c *gin.Context) {
			session, ok := middleware.GetMailboxSession(c)
			if !ok {
				c.AbortWithStatus(http.StatusUnauthorized)
				return
			}
			// The CalDAV server owns the platform query surface; bind its
			// scope at this trusted, authenticated entry.
			ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
			ctx = caldav.WithSession(ctx, caldav.Session{TenantID: session.TenantID, MailboxID: session.MailboxID})
			request := c.Request.WithContext(ctx)
			if strings.HasPrefix(request.URL.Path, "/api/v1/caldav") {
				urlCopy := *request.URL
				urlCopy.Path = "/caldav" + strings.TrimPrefix(urlCopy.Path, "/api/v1/caldav")
				request.URL = &urlCopy
			}
			calendarServer.ServeHTTP(c.Writer, request)
		}
		for _, method := range []string{"GET", "HEAD", "PUT", "DELETE", "OPTIONS", "PROPFIND", "REPORT"} {
			engine.Handle(method, "/caldav/*path", protocolAuth, serveCalendar)
			engine.Handle(method, "/api/v1/caldav/*path", protocolAuth, serveCalendar)
		}
	}
	easProtocolAuth := mailboxNative.EASProtocolAuth()
	engine.OPTIONS("/Microsoft-Server-ActiveSync", easProtocolAuth, mailboxNative.EASOptions)
	engine.POST("/Microsoft-Server-ActiveSync", easProtocolAuth, mailboxNative.EASCommand)
	engine.OPTIONS("/api/v1/eas", easProtocolAuth, mailboxNative.EASOptions)
	engine.POST("/api/v1/eas", easProtocolAuth, mailboxNative.EASCommand)
	v1 := engine.Group("/api/v1")
	{
		v1.GET("/healthz", healthz(opts))
		v1.GET("/roundcube/status", func(c *gin.Context) { c.JSON(200, gin.H{"enabled": opts.RoundcubeEnabled}) })
		if opts.RoundcubeEnabled {
			v1.POST("/roundcube/bridge", mailboxBridge.Bridge)
		}
		v1.GET("/mailbox/status", mailboxNative.Status)
		// The image proxy is authorized by the signed URL alone: an image
		// inside the sandboxed message frame cannot present the mailbox
		// bearer token. A bearer that is sent anyway must belong to the
		// signed mailbox. Slice-1.6: it leaves the default-deny gate — the
		// gate's network-side-effect concern is owned by the Fetcher itself
		// (SSRF screen before every dial, redirect re-screen, response type
		// allowlist with magic-byte verification), and gating it broke every
		// remote image in every rendered message.
		v1.GET("/mailbox/images/proxy", middleware.RateLimitWindow(600, time.Minute, func(c *gin.Context) (string, bool) {
			return c.ClientIP(), true
		}), mailboxNative.ImageProxy)
		v1.GET("/mailbox/links/confirm", mailboxNative.LinkConfirm)
		v1.POST("/mailbox/links/confirm", middleware.RateLimitWindow(60, time.Minute, func(c *gin.Context) (string, bool) {
			return c.ClientIP(), true
		}), mailboxNative.LinkConfirm)
		v1.GET("/internal/status/ready", middleware.MetricsAccess(opts.MetricsToken), func(c *gin.Context) {
			if opts.PlatformPool != nil {
				c.Set("statusReadyQuerier", opts.PlatformPool)
			} else {
				c.Set("statusReadyQuerier", nil)
			}
			handlers.StatusReady(c)
		})
		v1.POST("/mailbox/session", middleware.RateLimitWindow(20, time.Minute, func(c *gin.Context) (string, bool) {
			return c.ClientIP(), true
		}), mailboxNative.CreateSession)
		mailboxAuthed := v1.Group("/mailbox")
		mailboxAuthed.Use(middleware.RequireMailboxAuth(mailboxSessionLookup, webmailVault))
		{
			mailboxAuthed.GET("/me", mailboxNative.Me)
			mailboxAuthed.GET("/folders", mailboxNative.ListFolders)
			mailboxAuthed.POST("/folders", mailboxNative.CreateFolder)
			mailboxAuthed.PATCH("/folders/:name", mailboxNative.RenameFolder)
			mailboxAuthed.DELETE("/folders/:name", mailboxNative.DeleteFolder)
			mailboxAuthed.GET("/labels", mailboxNative.ListMailboxLabels)
			mailboxAuthed.POST("/labels", mailboxNative.CreateMailboxLabel)
			mailboxAuthed.PATCH("/labels/:id", mailboxNative.UpdateMailboxLabel)
			mailboxAuthed.DELETE("/labels/:id", mailboxNative.DeleteMailboxLabel)
			mailboxAuthed.GET("/snoozes", mailboxNative.ListMailboxSnoozes)
			mailboxAuthed.POST("/snoozes", mailboxNative.CreateMailboxSnooze)
			mailboxAuthed.DELETE("/snoozes/:id", mailboxNative.CancelMailboxSnooze)
			mailboxAuthed.POST("/messages/unsubscribe", mailboxNative.UnsubscribeMessage)
			mailboxAuthed.POST("/folders/:name/messages/copy", mailboxNative.CopyMessages)
			mailboxAuthed.POST("/folders/:name/messages/trash", mailboxNative.TrashMessages)
			mailboxAuthed.POST("/folders/:name/messages/restore", mailboxNative.RestoreMessages)
			// WEBMAIL-004 cross-folder search (bounded fan-out + date merge).
			mailboxAuthed.GET("/search", mailboxNative.CrossFolderSearch)
			mailboxAuthed.GET("/messages", mailboxNative.ListMessages)
			mailboxAuthed.GET("/folders/:name/messages", mailboxNative.ListMessages)
			mailboxAuthed.POST("/folders/:name/messages/flags", mailboxNative.FlagMessages)
			mailboxAuthed.POST("/folders/:name/messages/move", mailboxNative.MoveMessages)
			mailboxAuthed.POST("/folders/:name/messages/delete", mailboxNative.DeleteMessages)
			mailboxAuthed.GET("/folders/:name/messages/:uid", mailboxNative.GetMessage)
			mailboxAuthed.GET("/folders/:name/messages/:uid/thread", mailboxNative.ThreadMembers)
			mailboxAuthed.GET("/folders/:name/messages/:uid/attachments/:part_id", mailboxNative.GetAttachment)
			mailboxAuthed.GET("/folders/:name/messages/:uid/raw", mailboxNative.GetRawMessage)
			handlers.RegisterMailboxSelectionRoutes(mailboxAuthed, mailboxNative, false)
			handlers.RegisterMailboxImportRoutes(mailboxAuthed, mailboxNative)
			mailboxAuthed.POST("/folders/:name/import", mailboxNative.ImportMessage)
			mailboxAuthed.POST("/send", mailboxNative.SendMessage)
			mailboxAuthed.GET("/send-receipts", mailboxNative.ListSendReceipts)
			mailboxAuthed.GET("/send-receipts/:id", mailboxNative.GetSendReceipt)
			mailboxAuthed.POST("/send-receipts/:id/repair-sent-copy", mailboxNative.RepairSendReceiptCopy)
			mailboxAuthed.POST("/scheduled-sends/:id/acknowledge-uncertain", mailboxNative.AcknowledgeUncertainScheduledSend)
			mailboxAuthed.PUT("/drafts", mailboxNative.SaveDraft)
			mailboxAuthed.GET("/drafts", mailboxNative.ListDrafts)
			mailboxAuthed.DELETE("/drafts/:uid", mailboxNative.DeleteDraft)
			mailboxAuthed.POST("/scheduled-sends", mailboxNative.CreateScheduledSend)
			mailboxAuthed.GET("/scheduled-sends", mailboxNative.ListScheduledSends)
			mailboxAuthed.PATCH("/scheduled-sends/:id", mailboxNative.RescheduleScheduledSend)
			mailboxAuthed.DELETE("/scheduled-sends/:id", mailboxNative.CancelScheduledSend)
			mailboxAuthed.POST("/scheduled-sends/:id/repair-sent-copy", mailboxNative.RepairScheduledSentCopy)
			mailboxAuthed.POST("/password", mailboxNative.ChangePassword)
			mailboxAuthed.GET("/mfa/status", mailboxNative.GetMailboxMFAStatus)
			mailboxAuthed.POST("/mfa/enroll", mailboxNative.EnrollMailboxMFA)
			mailboxAuthed.POST("/mfa/verify-enroll", mailboxNative.VerifyEnrollMailboxMFA)
			mailboxAuthed.POST("/mfa/disable", mailboxNative.DisableMailboxMFA)
			mailboxAuthed.GET("/app-passwords", mailboxNative.ListMailboxAppPasswords)
			mailboxAuthed.POST("/app-passwords", mailboxNative.CreateMailboxAppPassword)
			mailboxAuthed.DELETE("/app-passwords/:id", mailboxNative.RevokeMailboxAppPassword)
			mailboxTelegram := &handlers.MailboxTelegramHandler{Pool: opts.PlatformPool, Secrets: opts.Secrets, Telegram: telegramStore}
			mailboxAuthed.GET("/telegram/binding", mailboxTelegram.GetBinding)
			mailboxAuthed.PATCH("/telegram/binding", mailboxTelegram.UpdateBinding)
			mailboxAuthed.DELETE("/telegram/binding", mailboxTelegram.DeleteBinding)
			mailboxAuthed.POST("/telegram/bind-token", mailboxTelegram.CreateBindToken)
			// WEBMAIL-005 signature, display name, preferences, identities.
			mailboxAuthed.GET("/settings", mailboxNative.GetSettings)
			mailboxAuthed.PUT("/settings", mailboxNative.PutSettings)
			mailboxAuthed.GET("/identities", mailboxNative.ListIdentities)
			// WEBMAIL-006 server-authoritative quota visibility.
			mailboxAuthed.GET("/quota", mailboxNative.GetQuota)
			// WEBMAIL-006 user self-service managed-sieve rules.
			mailboxAuthed.GET("/rules", mailboxNative.GetRules)
			mailboxAuthed.PUT("/rules", mailboxNative.PutRules)
			mailboxAuthed.POST("/rules/takeover", mailboxNative.TakeoverRules)
			mailboxAuthed.POST("/rules/apply-existing", mailboxNative.ApplyExistingRules)
			mailboxAuthed.GET("/forwarding-targets", mailboxNative.ListForwardingTargets)
			mailboxAuthed.POST("/forwarding-targets", mailboxNative.CreateForwardingTarget)
			mailboxAuthed.POST("/forwarding-targets/verify", mailboxNative.VerifyForwardingTarget)
			mailboxAuthed.DELETE("/forwarding-targets/:id", mailboxNative.DeleteForwardingTarget)
			// MAIL-002: user spam feedback drives the per-mailbox allow/deny
			// delivery policies; private rules never classify another recipient.
			spamFeedbackHandler := &handlers.MailboxSpamFeedback{Pool: opts.AppPool, Reconcile: opts.Reconcile}
			mailboxAuthed.POST("/spam/feedback", spamFeedbackHandler.Feedback)
			handlers.RegisterMailboxSpamSenderRoutes(mailboxAuthed, spamFeedbackHandler)
			handlers.RegisterMailboxSnippetRoutes(mailboxAuthed, &handlers.MailboxSnippetsHandler{Pool: opts.AppPool})
			corporateDirectory := &handlers.MailboxCorporateDirectoryHandler{Pool: opts.AppPool}
			handlers.RegisterMailboxCorporateDirectoryRoutes(mailboxAuthed, corporateDirectory)
			mailboxAuthed.GET("/contacts", contactsHandler.ListContacts)
			mailboxDataImport := handlers.MailboxDataImport{Pool: opts.PlatformPool}
			mailboxAuthed.POST("/data/import/:action", mailboxDataImport.Handle)
			mailboxAuthed.GET("/data/imports", mailboxDataImport.History)
			mailboxAuthed.POST("/contacts", contactsHandler.CreateContact)
			mailboxAuthed.PUT("/contacts/:id", contactsHandler.UpdateContact)
			mailboxAuthed.DELETE("/contacts/:id", contactsHandler.DeleteContact)
			mailboxAuthed.GET("/contacts/:id/vcard", contactsHandler.ExportContact)
			mailboxAuthed.GET("/contacts/export.vcf", contactsHandler.ExportContactsVCF)
			mailboxAuthed.GET("/contacts/export.csv", contactsHandler.ExportContactsCSV)
			mailboxAuthed.POST("/contacts/bulk", contactsHandler.BulkContacts)
			mailboxAuthed.GET("/contacts/recent", contactsHandler.ListRecentRecipients)
			mailboxAuthed.DELETE("/contacts/recent/:id", contactsHandler.DeleteRecentRecipient)
			mailboxAuthed.GET("/contacts/duplicates", contactsHandler.ListDuplicates)
			mailboxAuthed.POST("/contacts/merge", contactsHandler.MergeContacts)
			mailboxAuthed.POST("/contacts/import", contactsHandler.ImportContact)
			mailboxAuthed.POST("/contacts/import.csv", contactsHandler.ImportContactsCSV)
			mailboxAuthed.GET("/contacts/groups", contactsHandler.ListGroups)
			mailboxAuthed.POST("/contacts/groups", contactsHandler.CreateGroup)
			mailboxAuthed.PUT("/contacts/groups/:id", contactsHandler.RenameGroup)
			mailboxAuthed.DELETE("/contacts/groups/:id", contactsHandler.DeleteGroup)
			mailboxAuthed.POST("/contacts/groups/members", contactsHandler.AddGroupMember)
			mailboxAuthed.GET("/contacts/groups/:id/members", contactsHandler.ListGroupMembers)
			mailboxAuthed.DELETE("/contacts/groups/:id/members/:contact", contactsHandler.RemoveGroupMember)
			mailboxAuthed.GET("/carddav/addressbook", contactsHandler.CardDAVReport)
			mailboxAuthed.Handle("PROPFIND", "/carddav/addressbook", contactsHandler.CardDAVPropfind)
			mailboxAuthed.PUT("/carddav/addressbook", contactsHandler.CardDAVWrite)
			mailboxAuthed.DELETE("/carddav/addressbook", contactsHandler.CardDAVWrite)
			mailboxAuthed.GET("/caldav/calendar", calendarHandler.CalDAVReport)
			mailboxAuthed.Handle("PROPFIND", "/caldav/calendar", calendarHandler.CalDAVPropfind)
			mailboxAuthed.PUT("/caldav/calendar", calendarHandler.CalDAVWrite)
			mailboxAuthed.DELETE("/caldav/calendar", calendarHandler.CalDAVWrite)
			mailboxAuthed.OPTIONS("/eas", mailboxNative.EASOptions)
			mailboxAuthed.POST("/eas", mailboxNative.EASCommand)
			mailboxAuthed.POST("/ai/drafts", aiDrafts.Create)
			mailboxAuthed.GET("/ai/drafts/:id", aiDrafts.Get)
			mailboxAuthed.PUT("/ai/drafts/:id", aiDrafts.Update)
			mailboxAuthed.POST("/ai/search-ask", aiSearchAsk.Handle)
			mailboxAuthed.GET("/ai/search-ask/status", aiSearchAsk.Status)
			mailboxAuthed.POST("/ai/search-ask/clear", aiSearchAsk.Clear)
			mailboxAuthed.DELETE("/ai/search-ask/index", aiSearchAsk.Clear)
			mailboxAuthed.GET("/ai/index/status", aiSearchAsk.Status)
			mailboxAuthed.POST("/ai/index/clear", aiSearchAsk.Clear)
			mailboxAuthed.DELETE("/ai/index", aiSearchAsk.Clear)
			handlers.RegisterNativeMailboxAI(mailboxAuthed, &mailboxNativeAI, mailboxAI, aiSearchAsk)
			// AI-005 server-authoritative tenant budget visibility.
			mailboxAuthed.GET("/ai/budget", aiBudgetStatus.BudgetStatus)
			handlers.RegisterCalendarReminderRoutes(mailboxAuthed, calendarHandler)
			handlers.RegisterCalendarIncomingRoutes(mailboxAuthed, calendarHandler)
			mailboxAuthed.GET("/calendars", calendarHandler.ListCalendars)
			mailboxAuthed.POST("/calendars", calendarHandler.CreateCalendar)
			mailboxAuthed.PUT("/calendars/:id", calendarHandler.UpdateCalendar)
			mailboxAuthed.DELETE("/calendars/:id", calendarHandler.DeleteCalendar)
			mailboxAuthed.GET("/calendars/events", calendarHandler.ListEvents)
			mailboxAuthed.POST("/calendars/events", calendarHandler.CreateEvent)
			mailboxAuthed.POST("/calendars/events/:id/invitations", calendarHandler.SendInvitations)
			mailboxAuthed.POST("/calendars/events/:id/reply", calendarHandler.IngestReply)
			mailboxAuthed.PUT("/calendars/events/:id", calendarHandler.UpdateEvent)
			mailboxAuthed.DELETE("/calendars/events/:id", calendarHandler.DeleteEvent)
			mailboxAuthed.GET("/calendars/events/:id/ics", calendarHandler.ExportEvent)
			mailboxAuthed.GET("/calendars/export.ics", calendarHandler.ExportCalendarICS)
			mailboxAuthed.POST("/calendars/import", calendarHandler.ImportEvent)
			mailboxAuthed.HEAD("/session", func(c *gin.Context) { c.Status(http.StatusNoContent) })
			mailboxAuthed.DELETE("/session", mailboxNative.DeleteSession)
		}
		v1.POST("/mailbox/sieve/exchange", sieveBridge.Exchange)
		v1.GET("/mailbox/sieve/session", sieveBridge.Session)
		v1.PUT("/mailbox/sieve/rules", sieveBridge.Save)
		v1.POST("/mailbox/sieve/logout", sieveBridge.Logout)
		v1.GET("/branding", brandingHandler.Public)
		v1.GET("/i18n/:locale", i18nCatalog(opts))

		v1.POST("/marketing/unsubscribe", marketingSuppressionHandler.OneClick)
		v1.GET("/marketing/unsubscribe", marketingSuppressionHandler.Confirmation)
		v1.POST("/marketing/channels/:channel_id/feedback", marketingHandler.Feedback)

		// Public Auth
		authGroup := v1.Group("/auth")
		// b7（pm-fe-b7-recover-existing-implementation-1）: per-route 拆分——login/check/mfa-verify
		// 在 slice 模式放行（SQLiteAuthStore 已接；fail-closed 语义在 handler/中间件内）；
		// 未迁移认证面在 userLevelGated 保持 503 fail-closed。PG 模式行为零改动。
		{
			authGroup.POST("/login", middleware.RateLimitWindow(20, time.Minute, func(c *gin.Context) (string, bool) { return c.ClientIP(), true }), authHandler.Login)
			// Grafana AuthProxy chain (GRAFANA-DESIGN §4): Caddy forward_auth
			// calls this with the browser's parent-domain cookie. Fail-closed
			// for any non-platform-admin credential; no session is created.
			authGroup.GET("/check", authHandler.CheckAuthProxy)
			authGroup.GET("/dashboard", authHandler.DashboardAccess)
			// Second MFA login leg: authenticated by the short-lived
			// one-time mfa_token, not a session.
			authGroup.POST("/mfa/verify", authHandler.MFAVerify)
			authGroup.POST("/mfa/push/start", authHandler.PushMFAStart)
			authGroup.GET("/mfa/push/:id", authHandler.PushMFAStatus)
		}

		// Platform administration. These routes deliberately run outside
		// RequireTenantTx: the platform role is cross-tenant by design.
		if authStore != nil && platformQueries != nil {
			// Operator telemetry sits behind monitoring:read permission.
			metrics := engine.Group("")
			metrics.Use(middleware.RequireAuth(authStore))
			metrics.Use(middleware.AttachAdminAccess(adminAccessStore))
			metrics.Use(middleware.RequirePermission(rbac.PermMonitoringRead))
			metrics.GET("/metrics", gin.WrapH(promhttp.Handler()))

			// Multi-admin management & granular RBAC routes.
			adminHandler := handlers.NewAdminsHandler(opts.PlatformPool)
			admins := v1.Group("/admins")
			admins.Use(middleware.AuditPlatform(opts.Audit, opts.Logger))
			admins.Use(middleware.RequireAuth(authStore))
			admins.Use(middleware.AttachAdminAccess(adminAccessStore))
			admins.Use(middleware.RequireCSRF())
			{
				admins.GET("", middleware.RequirePermission(rbac.PermAdminsRead, rbac.PermAdminsManage), adminHandler.List)
				admins.POST("", middleware.RequirePermission(rbac.PermAdminsManage), adminHandler.Create)
				admins.PATCH("/:id", middleware.RequirePermission(rbac.PermAdminsManage), adminHandler.Update)
				admins.POST("/:id/password", middleware.RequirePermission(rbac.PermAdminsManage), adminHandler.ResetPassword)
				admins.POST("/:id/reset-mfa", middleware.RequirePermission(rbac.PermAdminsManage), adminHandler.ResetMFA)
				admins.POST("/:id/revoke-sessions", middleware.RequirePermission(rbac.PermAdminsManage), adminHandler.RevokeSessions)
				admins.DELETE("/:id", middleware.RequirePermission(rbac.PermAdminsManage), adminHandler.Delete)
			}

			// Platform-level routes removed; console endpoints live under protected /api/v1/*
		}

		// User-level routes need a session but not a tenant transaction.
		// Keeping logout/me/switch here means a user removed from their
		// current tenant can still switch or sign out instead of getting a
		// permanent 403 from RequireTenantTx.
		// b7 注销链修补（pm-fe-b7-recover-existing-implementation-1 定向核实）: slice 模式下
		userLevel := v1.Group("")
		userLevel.Use(middleware.RequireAuth(authStore))
		userLevel.Use(middleware.RequireCSRF())
		{
			userLevel.GET("/auth/me", authHandler.Me)
			userLevel.POST("/auth/logout", authHandler.Logout)

			// MFA management (any logged-in user, role-independent)
			userLevel.GET("/auth/mfa/status", authHandler.MFAStatus)
			userLevel.POST("/auth/mfa/setup", authHandler.MFASetup)
			userLevel.POST("/auth/mfa/enable", authHandler.MFAEnable)
			userLevel.POST("/auth/mfa/disable", authHandler.MFADisable)
			userLevel.POST("/auth/step-up", authHandler.StepUp)
			userLevel.POST("/auth/step-up/push/start", authHandler.PushStepUpStart)
			userLevel.GET("/auth/step-up/push/:id", authHandler.PushStepUpStatus)
			userLevel.GET("/auth/telegram/binding", authHandler.GetTelegramBinding)
			userLevel.PATCH("/auth/telegram/binding", authHandler.UpdateTelegramBinding)
			userLevel.DELETE("/auth/telegram/binding", authHandler.DeleteTelegramBinding)
			userLevel.POST("/auth/telegram/bind-token", authHandler.CreateTelegramBindToken)

			userLevel.POST("/auth/password", authHandler.ChangePassword)
			userLevel.GET("/auth/sessions", authHandler.ListSessions)
			userLevel.DELETE("/auth/sessions/:id", authHandler.RevokeSession)
		}
		// Internal gateway step-up verification only validates a short-lived token and performs no state mutation.
		v1.POST("/auth/step-up/verify", middleware.RequireAuth(authStore), authHandler.VerifyStepUp)

		if telegramStore != nil {
			certReader, _ := opts.Queue.(telegrambridge.CertInventoryReader)
			if certReader == nil && strings.TrimSpace(opts.AgentSocket) != "" {
				certReader = agent.NewClient(opts.AgentSocket)
			}

			internalTelegram := v1.Group("/internal/telegram")
			internalTelegram.Use(telegrambridge.RequireInternalAuth(opts.PluginInternalSecret, opts.DevMode))
			telegrambridge.RegisterInternalRoutes(internalTelegram, &telegrambridge.Handler{
				Store: telegramStore,
				Queue: opts.Queue,
				Certs: certReader,
				MailOps: &telegrambridge.MailOps{
					Store:            telegramStore,
					Dialer:           mailboxNative.Dialer,
					Submitter:        mailboxNative.Submitter,
					MaySend:          mailboxNative.MaySend,
					Secrets:          opts.Secrets,
					AICloudEndpoints: opts.AICloudEndpoints,
					AILocalEndpoints: opts.AILocalEndpoints,
				},
			})

			miniAppHandler := &handlers.TelegramMiniAppHandler{
				Pool:          opts.PlatformPool,
				MailboxAuth:   mailboxNative.Auth,
				Secrets:       opts.Secrets,
				Store:         telegramStore,
				Queue:         opts.Queue,
				Certs:         certReader,
				SelfSettings:  mailboxNative.SelfSettings,
				RenderKey:     opts.WebmailRenderKey,
				MiniAppSecret: telegrambridge.DeriveMiniAppSecret(opts.PlatformConfigPepper),
				MailOps: &telegrambridge.MailOps{
					Store:            telegramStore,
					Dialer:           mailboxNative.Dialer,
					Submitter:        mailboxNative.Submitter,
					MaySend:          mailboxNative.MaySend,
					Secrets:          opts.Secrets,
					AICloudEndpoints: opts.AICloudEndpoints,
					AILocalEndpoints: opts.AILocalEndpoints,
					RenderKey:        opts.WebmailRenderKey,
				},
			}
			tgApp := v1.Group("/tg-app")
			tgApp.POST("/auth", middleware.RateLimitWindow(20, time.Minute, func(c *gin.Context) (string, bool) { return c.ClientIP(), true }), miniAppHandler.Auth)
			tgApp.GET("/download/:token", middleware.RateLimitWindow(60, time.Minute, func(c *gin.Context) (string, bool) { return c.ClientIP(), true }), miniAppHandler.DownloadAttachmentByToken)
			tgAppAuthed := tgApp.Group("")
			tgAppAuthed.Use(miniAppHandler.RequireAuth())
			{
				tgAppAuthed.GET("/me", miniAppHandler.Me)
				tgAppAuthed.GET("/ops/status", miniAppHandler.OpsStatus)
				tgAppAuthed.GET("/messages/unified", miniAppHandler.ListUnifiedMessages)
				tgAppAuthed.POST("/bind/preview", middleware.RateLimitWindow(10, time.Minute, func(c *gin.Context) (string, bool) { return c.ClientIP(), true }), miniAppHandler.PreviewBind)
				tgAppAuthed.POST("/bind/confirm", miniAppHandler.ConfirmBind)
				tgAppAuthed.PATCH("/bindings/:mailbox_id", miniAppHandler.UpdateBinding)
				tgAppAuthed.DELETE("/bindings/:mailbox_id", miniAppHandler.DeleteBinding)
				tgAppAuthed.GET("/mailboxes/:mailbox_id/preferences", miniAppHandler.GetMailboxPreferences)
				tgAppAuthed.PATCH("/mailboxes/:mailbox_id/preferences", miniAppHandler.UpdateMailboxPreferences)
				tgAppAuthed.GET("/mailboxes/:mailbox_id/folders", miniAppHandler.ListFolders)
				tgAppAuthed.GET("/mailboxes/:mailbox_id/messages", miniAppHandler.ListMessages)
				tgAppAuthed.POST("/mailboxes/:mailbox_id/messages/batch-action", miniAppHandler.BatchMailAction)
				tgAppAuthed.GET("/mailboxes/:mailbox_id/messages/:uid", miniAppHandler.ReadMessage)
				tgAppAuthed.GET("/mailboxes/:mailbox_id/messages/:uid/attachments/:part_id", miniAppHandler.DownloadAttachment)
				tgAppAuthed.POST("/mailboxes/:mailbox_id/messages/:uid/attachments/:part_id/link", miniAppHandler.CreateAttachmentLink)
				tgAppAuthed.POST("/mailboxes/:mailbox_id/messages/:uid/summarize", miniAppHandler.SummarizeMessage)
				tgAppAuthed.POST("/mailboxes/:mailbox_id/messages/:uid/action", miniAppHandler.MailAction)
				tgAppAuthed.POST("/mailboxes/:mailbox_id/messages/:uid/move", miniAppHandler.MoveMessage)
				tgAppAuthed.GET("/mailboxes/:mailbox_id/contacts", miniAppHandler.ListRecentContacts)
				tgAppAuthed.POST("/mailboxes/:mailbox_id/send", miniAppHandler.SendMail)
			}
		}

		// Tenant-scoped routes run inside the RLS transaction.
		// Provider reads finish before acquiring the final audited tenant transaction.
		dnsPrepared := v1.Group("")
		if opts.Audit != nil {
			dnsPrepared.Use(middleware.Audit(opts.Audit, opts.Logger))
		}
		dnsPrepared.Use(middleware.RequireAuth(authStore), middleware.AttachAdminAccess(adminAccessStore), middleware.RequireCSRF(), middleware.RateLimitWindow(5, time.Minute, middleware.TenantRateKey), dnsPlanHandler.Preflight, middleware.RequireTenantTx(opts.AppPool, opts.Logger), middleware.RequirePermission(rbac.PermDomainsWrite))
		dnsPrepared.PUT("/domains/:id/dns/credentials", dnsPlanHandler.SaveCredential)
		dnsPrepared.POST("/domains/:id/dns/plans", dnsPlanHandler.Preview)
		dnsPrepared.POST("/domains/:id/dns/plans/:plan/reconcile", dnsPlanHandler.Reconcile)

		// Network probes own short repository transactions, not a request-long tx.
		probes := v1.Group("")
		probes.Use(middleware.RequireAuth(authStore), middleware.AttachAdminAccess(adminAccessStore), middleware.RequireCSRF(), middleware.RateLimitWindow(5, time.Minute, middleware.TenantRateKey))
		probes.POST("/domains/:id/verify", middleware.RequirePermission(rbac.PermDomainsWrite), domainHandler.Verify)
		probes.GET("/domains/:id/dns/status", middleware.RequirePermission(rbac.PermDomainsRead, rbac.PermDomainsWrite), dnsPlanHandler.Status)
		probes.POST("/domains/:id/dns/check", middleware.RequirePermission(rbac.PermDomainsWrite), dnsPlanHandler.Check)
		probes.POST("/domains/:id/dns/discover", middleware.RequirePermission(rbac.PermDomainsWrite), dnsPlanHandler.Discover)
		probes.POST("/dns/credentials/:cred_id/match-zone", middleware.RequirePermission(rbac.PermDomainsWrite), platformDNSCredHandler.MatchZone)
		probes.GET("/system/deployment-preflight", middleware.RequirePermission(rbac.PermDomainsRead, rbac.PermSystemRead, rbac.PermSystemManage), deploymentPreflightHandler.Get)
		probes.POST("/ai/health", middleware.RequirePermission(rbac.PermAIRead, rbac.PermAIManage), aiConfiguration.Health)

		// System-managed network/agent operations (no long-held DB transaction during external I/O)
		systemProbes := v1.Group("")
		if opts.Audit != nil {
			systemProbes.Use(middleware.Audit(opts.Audit, opts.Logger))
		}
		systemProbes.Use(middleware.RequireAuth(authStore), middleware.AttachAdminAccess(adminAccessStore), middleware.RequireCSRF())
		systemProbes.POST("/system/certificates/issue", middleware.RequirePermission(rbac.PermSystemManage), middleware.RequireTenantTx(opts.AppPool, opts.Logger), systemCertHandler.IssueCertificate)
		systemProbes.POST("/system/certificates/upload", middleware.RequirePermission(rbac.PermSystemManage), middleware.RequireTenantTx(opts.AppPool, opts.Logger), systemCertHandler.UploadCertificate)
		systemProbes.POST("/system/certificates/:id/renew", middleware.RequirePermission(rbac.PermSystemManage), middleware.RequireTenantTx(opts.AppPool, opts.Logger), systemCertHandler.RenewCertificate)
		systemProbes.POST("/system/certificates/renew-domain", middleware.RequirePermission(rbac.PermSystemManage), systemCertHandler.RenewDomainCertificate)
		systemProbes.GET("/system/caddy-sites/capabilities", middleware.RequirePermission(rbac.PermSystemRead, rbac.PermSystemManage), caddySitesHandler.Capabilities)
		systemProbes.GET("/system/caddy-sites/listening-ports", middleware.RequirePermission(rbac.PermSystemRead, rbac.PermSystemManage), caddySitesHandler.ListeningPorts)
		systemProbes.POST("/system/caddy-sites/preview", middleware.RequirePermission(rbac.PermSystemManage), caddySitesHandler.Preview)
		systemProbes.POST("/system/caddy-sites/dns-probe", middleware.RequirePermission(rbac.PermSystemManage), caddySitesHandler.DNSProbe)
		systemProbes.POST("/system/caddy-sites/:id/dns-sync", middleware.RequirePermission(rbac.PermSystemManage), caddySitesHandler.DNSSync)
		systemProbes.POST("/system/caddy-sites/:id/dns-check", middleware.RequirePermission(rbac.PermSystemManage), caddySitesHandler.DNSCheck)
		systemProbes.POST("/system/caddy-sites/:id/ssl/issue", middleware.RequirePermission(rbac.PermSystemManage), middleware.RequireTenantTx(opts.AppPool, opts.Logger), caddySitesHandler.IssueSSL)
		systemProbes.POST("/system/caddy-sites/:id/ssl/upload", middleware.RequirePermission(rbac.PermSystemManage), middleware.RequireTenantTx(opts.AppPool, opts.Logger), caddySitesHandler.UploadSSL)
		systemProbes.POST("/system/caddy-sites/:id/files/deploy-zip", middleware.RequirePermission(rbac.PermSystemManage), middleware.RequireTenantTx(opts.AppPool, opts.Logger), caddySitesHandler.DeployZip)
		systemProbes.GET("/system/caddy-sites/:id/files", middleware.RequirePermission(rbac.PermSystemRead, rbac.PermSystemManage), middleware.RequireTenantTx(opts.AppPool, opts.Logger), caddySitesHandler.ListFiles)
		systemProbes.DELETE("/system/caddy-sites/:id/files", middleware.RequirePermission(rbac.PermSystemManage), middleware.RequireTenantTx(opts.AppPool, opts.Logger), caddySitesHandler.ClearFiles)
		systemProbes.GET("/system/caddy-sites/:id/fs/list", middleware.RequirePermission(rbac.PermSystemRead, rbac.PermSystemManage), middleware.RequireTenantTx(opts.AppPool, opts.Logger), caddySitesHandler.FSList)
		systemProbes.GET("/system/caddy-sites/:id/fs/read", middleware.RequirePermission(rbac.PermSystemRead, rbac.PermSystemManage), middleware.RequireTenantTx(opts.AppPool, opts.Logger), caddySitesHandler.FSRead)
		systemProbes.GET("/system/caddy-sites/:id/fs/download", middleware.RequirePermission(rbac.PermSystemRead, rbac.PermSystemManage), middleware.RequireTenantTx(opts.AppPool, opts.Logger), caddySitesHandler.FSDownload)
		systemProbes.POST("/system/caddy-sites/:id/fs/upload", middleware.RequirePermission(rbac.PermSystemManage), middleware.RequireTenantTx(opts.AppPool, opts.Logger), caddySitesHandler.FSUpload)
		systemProbes.PUT("/system/caddy-sites/:id/fs/write", middleware.RequirePermission(rbac.PermSystemManage), middleware.RequireTenantTx(opts.AppPool, opts.Logger), caddySitesHandler.FSWrite)
		systemProbes.POST("/system/caddy-sites/:id/fs/mkdir", middleware.RequirePermission(rbac.PermSystemManage), middleware.RequireTenantTx(opts.AppPool, opts.Logger), caddySitesHandler.FSMkdir)
		systemProbes.POST("/system/caddy-sites/:id/fs/rename", middleware.RequirePermission(rbac.PermSystemManage), middleware.RequireTenantTx(opts.AppPool, opts.Logger), caddySitesHandler.FSRename)
		systemProbes.POST("/system/caddy-sites/:id/fs/delete", middleware.RequirePermission(rbac.PermSystemManage), middleware.RequireTenantTx(opts.AppPool, opts.Logger), caddySitesHandler.FSDelete)
		systemProbes.POST("/system/caddy-sites/:id/fs/copy", middleware.RequirePermission(rbac.PermSystemManage), middleware.RequireTenantTx(opts.AppPool, opts.Logger), caddySitesHandler.FSCopy)
		systemProbes.POST("/system/caddy-sites/:id/fs/move", middleware.RequirePermission(rbac.PermSystemManage), middleware.RequireTenantTx(opts.AppPool, opts.Logger), caddySitesHandler.FSMove)
		systemProbes.POST("/system/caddy-sites/:id/fs/compress", middleware.RequirePermission(rbac.PermSystemManage), middleware.RequireTenantTx(opts.AppPool, opts.Logger), caddySitesHandler.FSCompress)
		systemProbes.POST("/system/caddy-sites/:id/fs/extract", middleware.RequirePermission(rbac.PermSystemManage), middleware.RequireTenantTx(opts.AppPool, opts.Logger), caddySitesHandler.FSExtract)
		systemProbes.GET("/system/caddy-sites/:id/fs/export-zip", middleware.RequirePermission(rbac.PermSystemRead, rbac.PermSystemManage), middleware.RequireTenantTx(opts.AppPool, opts.Logger), caddySitesHandler.FSExportZip)
		systemProbes.GET("/system/caddy-sites/:id/releases", middleware.RequirePermission(rbac.PermSystemRead, rbac.PermSystemManage), middleware.RequireTenantTx(opts.AppPool, opts.Logger), caddySitesHandler.ListReleases)
		systemProbes.POST("/system/caddy-sites/:id/releases/rollback", middleware.RequirePermission(rbac.PermSystemManage), middleware.RequireTenantTx(opts.AppPool, opts.Logger), caddySitesHandler.RollbackRelease)
		systemProbes.GET("/system/caddy-sites/:id/logs", middleware.RequirePermission(rbac.PermSystemRead, rbac.PermSystemManage), middleware.RequireTenantTx(opts.AppPool, opts.Logger), caddySitesHandler.QueryLogs)

		aiProtected := workloadTenantGroup(v1, opts, authStore, adminAccessStore, opts.AIAppPool)
		marketingProtected := workloadTenantGroup(v1, opts, authStore, adminAccessStore, opts.MarketingAppPool)
		platformOps := v1.Group("")
		if opts.Audit != nil {
			platformOps.Use(middleware.Audit(opts.Audit, opts.Logger))
		}
		platformOps.Use(middleware.RequireAuth(authStore))
		platformOps.Use(middleware.AttachAdminAccess(adminAccessStore))
		platformOps.Use(middleware.RequireCSRF())

		protected := v1.Group("")
		if opts.Audit != nil {
			protected.Use(middleware.Audit(opts.Audit, opts.Logger))
		}
		protected.Use(middleware.RequireAuth(authStore))
		protected.Use(middleware.AttachAdminAccess(adminAccessStore))
		protected.Use(middleware.RequireTenantTx(opts.AppPool, opts.Logger))
		protected.Use(middleware.RequireCSRF())
		handlers.RegisterArchiveCaseRoutes(protected, opts.AppPool, opts.PlatformPool, opts.ArchiveRoot)
		handlers.RegisterMarketingFlowRoutes(marketingProtected, marketingAppQueries, opts.MarketingEnabled && !opts.DevMode && !opts.Quarantined)
		handlers.RegisterMarketingReportRoutes(marketingProtected, marketingAppQueries)
		{
			// Console Ops Command Center & Quick Search
			consoleHandler := &handlers.ConsoleHandler{
				Store:        appQueries,
				Platform:     platformQueries,
				PlatformPool: opts.PlatformPool,
				AdminStore:   handlers.NewAdminsHandler(opts.PlatformPool).Store,
				Queue:        opts.Queue,
				Stream:       opts.TelemetryStream,
				Version:      opts.Version,
				DevMode:      opts.DevMode,
				Quarantined:  opts.Quarantined,
				WorkersHeld:  opts.WorkersHeld,
			}
			protected.GET("/console/overview", consoleHandler.Overview)
			protected.GET("/console/search", consoleHandler.Search)

			// Onboarding & DNS plans
			protected.GET("/onboarding/tasks", onboardingHandler.List)
			protected.GET("/domains/:id/dns/credentials", middleware.RequirePermission(rbac.PermDomainsRead, rbac.PermDomainsWrite), dnsPlanHandler.Credentials)
			protected.DELETE("/domains/:id/dns/credentials", middleware.RequirePermission(rbac.PermDomainsWrite), middleware.RateLimitWindow(5, time.Minute, middleware.TenantRateKey), dnsPlanHandler.RevokeCredential)
			protected.GET("/domains/:id/dns/plans", middleware.RequirePermission(rbac.PermDomainsRead, rbac.PermDomainsWrite), dnsPlanHandler.Plans)
			protected.POST("/domains/:id/dns/plans/:plan/confirm", middleware.RequirePermission(rbac.PermDomainsWrite), middleware.RateLimitWindow(5, time.Minute, middleware.TenantRateKey), dnsPlanHandler.Confirm)
			protected.POST("/domains/:id/dns/plans/:plan/cancel", middleware.RequirePermission(rbac.PermDomainsWrite), middleware.RateLimitWindow(5, time.Minute, middleware.TenantRateKey), dnsPlanHandler.Cancel)
			protected.POST("/domains/:id/dns/plans/:plan/rollback", middleware.RequirePermission(rbac.PermDomainsWrite), middleware.RateLimitWindow(5, time.Minute, middleware.TenantRateKey), dnsPlanHandler.Rollback)
			protected.POST("/domains/:id/dns/plans/:plan/abandon", middleware.RequirePermission(rbac.PermDomainsWrite), middleware.RateLimitWindow(5, time.Minute, middleware.TenantRateKey), dnsPlanHandler.Abandon)
			protected.POST("/domains/:id/onboarding/retry", middleware.RequirePermission(rbac.PermDomainsWrite), middleware.RateLimitWindow(5, time.Minute, middleware.TenantRateKey), dnsPlanHandler.Retry)

			platformOps.GET("/system/settings", middleware.RequirePermission(rbac.PermSystemRead, rbac.PermSystemManage), platformHandler.Settings)
			platformOps.PATCH("/system/settings", middleware.RequirePermission(rbac.PermSystemManage), middleware.RequirePlatformTx(opts.PlatformPool, opts.Logger), platformHandler.UpdateSettings)
			platformOps.GET("/system/brands/:id/settings", middleware.RequirePermission(rbac.PermSystemRead, rbac.PermSystemManage), platformHandler.BrandSettings)
			platformOps.PATCH("/system/brands/:id/settings", middleware.RequirePermission(rbac.PermSystemManage), middleware.RequirePlatformTx(opts.PlatformPool, opts.Logger), platformHandler.UpdateBrandSettings)
			platformOps.GET("/system/brands", middleware.RequirePermission(rbac.PermSystemRead, rbac.PermSystemManage), brandingHandler.List)
			platformOps.POST("/system/brands", middleware.RequirePermission(rbac.PermSystemManage), middleware.RequirePlatformTx(opts.PlatformPool, opts.Logger), brandingHandler.Save)
			platformOps.GET("/system/brand-hosts", middleware.RequirePermission(rbac.PermSystemRead, rbac.PermSystemManage), brandingHandler.Hosts)
			platformOps.GET("/system/brand-hosts/:hostname/lifecycle", middleware.RequirePermission(rbac.PermSystemRead, rbac.PermSystemManage), (&handlers.BrandHostLifecycleHandler{Pool: opts.PlatformPool, Agent: opts.DNSAuthorityAgent}).Status)
			platformOps.POST("/system/brand-hosts/:hostname/lifecycle", middleware.RequirePermission(rbac.PermSystemManage), (&handlers.BrandHostLifecycleHandler{Pool: opts.PlatformPool, Agent: opts.DNSAuthorityAgent, Reconcile: opts.Reconcile, LookupTXT: opts.BrandHostTXTLookup}).Action)
			platformOps.POST("/system/brand-hosts", middleware.RequirePermission(rbac.PermSystemManage), middleware.RequirePlatformTx(opts.PlatformPool, opts.Logger), brandingHandler.BindHost)
			platformOps.DELETE("/system/brand-hosts/:hostname", middleware.RequirePermission(rbac.PermSystemManage), middleware.RequirePlatformTx(opts.PlatformPool, opts.Logger), brandingHandler.UnbindHost)
			platformOps.PATCH("/system/brands/:id/status", middleware.RequirePermission(rbac.PermSystemManage), middleware.RequirePlatformTx(opts.PlatformPool, opts.Logger), brandingHandler.SetStatus)
			platformOps.DELETE("/system/brands/:id", middleware.RequirePermission(rbac.PermSystemManage), middleware.RequirePlatformTx(opts.PlatformPool, opts.Logger), brandingHandler.Delete)
			platformOps.POST("/system/brands/:id/reset-theme", middleware.RequirePermission(rbac.PermSystemManage), middleware.RequirePlatformTx(opts.PlatformPool, opts.Logger), brandingHandler.ResetTheme)
			platformOps.GET("/system/announcements", middleware.RequirePermission(rbac.PermSystemRead, rbac.PermSystemManage), supportHandler.PlatformAnnouncements)
			platformOps.POST("/system/announcements", middleware.RequirePermission(rbac.PermSystemManage), middleware.RequirePlatformTx(opts.PlatformPool, opts.Logger), supportHandler.SaveAnnouncement)
			platformOps.PATCH("/system/announcements/:announcement_id", middleware.RequirePermission(rbac.PermSystemManage), middleware.RequirePlatformTx(opts.PlatformPool, opts.Logger), supportHandler.SaveAnnouncement)

			offsiteBackup := &handlers.BackupOffsiteAdminHandler{Store: platformQueries, Pool: opts.PlatformPool, Secrets: opts.Secrets, Agent: opts.DNSAuthorityAgent}
			platformOps.GET("/system/backup/offsite", middleware.RequirePermission(rbac.PermBackupRead, rbac.PermBackupManage), offsiteBackup.Get)
			platformOps.PUT("/system/backup/offsite", middleware.RequirePermission(rbac.PermBackupManage), middleware.RequirePlatformTx(opts.PlatformPool, opts.Logger), offsiteBackup.Put)
			platformOps.POST("/system/backup/offsite/test-connection", middleware.RequirePermission(rbac.PermBackupRead, rbac.PermBackupManage), offsiteBackup.TestConnection)
			platformOps.GET("/system/backup/runs", middleware.RequirePermission(rbac.PermBackupRead, rbac.PermBackupManage), offsiteBackup.ListRuns)
			platformOps.POST("/system/backup/trigger", middleware.RequirePermission(rbac.PermBackupManage), offsiteBackup.TriggerBackup)

			notifConfig := &handlers.NotificationConfigHandler{Store: platformQueries, Secrets: opts.Secrets}
			platformOps.GET("/notifications/alerts", middleware.RequirePermission(rbac.PermNotificationsRead, rbac.PermNotificationsManage), platformNotifications.Alerts)
			platformOps.GET("/notifications/reminder-policy", middleware.RequirePermission(rbac.PermNotificationsRead, rbac.PermNotificationsManage), notifConfig.ReminderPolicy)
			platformOps.PUT("/notifications/reminder-policy", middleware.RequirePermission(rbac.PermNotificationsManage), middleware.RequirePlatformTx(opts.PlatformPool, opts.Logger), notifConfig.SaveReminderPolicy)
			platformOps.PUT("/notifications/channel", middleware.RequirePermission(rbac.PermNotificationsManage), middleware.RequirePlatformTx(opts.PlatformPool, opts.Logger), notifConfig.Save)

			// Platform-level routes removed; console endpoints live under protected /api/v1/*

			// Domains
			handlers.RegisterAdminCorporateDirectoryRoutes(protected.Group("", middleware.RequirePermission(rbac.PermMailboxesRead, rbac.PermMailboxesWrite)), &handlers.MailboxCorporateDirectoryHandler{Pool: opts.AppPool})
			protected.GET("/dns/credentials", middleware.RequirePermission(rbac.PermDomainsRead, rbac.PermDomainsWrite), platformDNSCredHandler.List)
			protected.POST("/dns/credentials", middleware.RequirePermission(rbac.PermDomainsWrite), platformDNSCredHandler.Save)
			protected.DELETE("/dns/credentials/:cred_id", middleware.RequirePermission(rbac.PermDomainsWrite), platformDNSCredHandler.Delete)
			protected.GET("/domains", middleware.RequirePermission(rbac.PermDomainsRead, rbac.PermDomainsWrite), domainHandler.List)
			protected.GET("/domains/:id", middleware.RequirePermission(rbac.PermDomainsRead, rbac.PermDomainsWrite), domainHandler.Get)
			protected.POST("/domains", middleware.RequirePermission(rbac.PermDomainsWrite), domainHandler.Create)
			protected.POST("/domains/:id/challenge", middleware.RequirePermission(rbac.PermDomainsWrite), middleware.RateLimitWindow(5, time.Minute, middleware.TenantRateKey), domainHandler.ReissueChallenge)
			protected.PATCH("/domains/:id", middleware.RequirePermission(rbac.PermDomainsWrite), domainHandler.Update)
			protected.DELETE("/domains/:id", middleware.RequirePermission(rbac.PermDomainsWrite), domainHandler.Delete)

			// Mailboxes
			protected.GET("/mailboxes", middleware.RequirePermission(rbac.PermMailboxesRead, rbac.PermMailboxesWrite), mailboxHandler.List)
			protected.POST("/mailboxes", middleware.RequirePermission(rbac.PermMailboxesWrite), mailboxHandler.Create)
			protected.POST("/mailboxes/batch", middleware.RequirePermission(rbac.PermMailboxesWrite), mailboxHandler.Batch)
			protected.POST("/mailboxes/:id/password", middleware.RequirePermission(rbac.PermMailboxesWrite), mailboxHandler.UpdatePassword)
			protected.POST("/mailboxes/:id/quota", middleware.RequirePermission(rbac.PermMailboxesWrite), mailboxHandler.UpdateQuota)
			protected.PATCH("/mailboxes/:id", middleware.RequirePermission(rbac.PermMailboxesWrite), mailboxHandler.UpdateSettings)
			protected.DELETE("/mailboxes/:id", middleware.RequirePermission(rbac.PermMailboxesWrite), mailboxHandler.Delete)

			// Aliases
			protected.GET("/aliases", middleware.RequirePermission(rbac.PermAliasesRead, rbac.PermAliasesWrite), aliasHandler.List)
			protected.POST("/aliases", middleware.RequirePermission(rbac.PermAliasesWrite), aliasHandler.Create)
			protected.POST("/aliases/batch", middleware.RequirePermission(rbac.PermAliasesWrite), aliasHandler.Batch)
			protected.PATCH("/aliases/:id", middleware.RequirePermission(rbac.PermAliasesWrite), aliasHandler.Update)
			protected.DELETE("/aliases/:id", middleware.RequirePermission(rbac.PermAliasesWrite), aliasHandler.Delete)

			protected.GET("/audit", middleware.RequirePermission(rbac.PermAuditRead, rbac.PermAuditExport), auditHandler.List)
			protected.GET("/audit/export", middleware.RequirePermission(rbac.PermAuditExport), auditHandler.Export)
			protected.GET("/compliance/grants", middleware.RequirePermission(rbac.PermArchiveManage), complianceGrantHandler.List)
			protected.POST("/compliance/grants", middleware.RequirePermission(rbac.PermArchiveManage), middleware.RateLimitWindow(10, time.Minute, middleware.TenantRateKey), complianceGrantHandler.Create)
			protected.POST("/compliance/grants/:id/revoke", middleware.RequirePermission(rbac.PermArchiveManage), complianceGrantHandler.Revoke)
			protected.GET("/mail/health", middleware.RequirePermission(rbac.PermDeliveryRead, rbac.PermDeliveryManage), deliveryHandler.Health)
			protected.GET("/mail/queue", middleware.RequirePermission(rbac.PermDeliveryRead, rbac.PermDeliveryManage), middleware.RateLimitWindow(5, time.Minute, middleware.TenantRateKey), deliveryHandler.QueueForTenant)
			protected.POST("/mail/queue/flush", middleware.RequirePermission(rbac.PermDeliveryManage), deliveryHandler.FlushQueue)
			protected.DELETE("/mail/queue/:queue_id", middleware.RequirePermission(rbac.PermDeliveryManage), deliveryHandler.DeleteQueueEntry)
			marketingProtected.GET("/marketing/campaigns/:campaign_id/preview", middleware.RequirePermission(rbac.PermMarketingRead, rbac.PermMarketingWrite), marketingHandler.PreviewCampaign)
			marketingProtected.GET("/marketing/campaigns/:campaign_id/report", middleware.RequirePermission(rbac.PermMarketingRead, rbac.PermMarketingWrite), marketingHandler.CampaignReport)
			protected.GET("/notifications", middleware.RequirePermission(rbac.PermNotificationsRead, rbac.PermNotificationsManage), notificationHandler.List)
			aiProtected.POST("/ai/consent", middleware.RequirePermission(rbac.PermAIManage), middleware.RateLimitWindow(10, time.Minute, middleware.TenantRateKey), aiConfiguration.Consent)
			aiProtected.GET("/ai/budget", middleware.RequirePermission(rbac.PermAIRead, rbac.PermAIManage), aiConfiguration.TenantBudgetGet)
			platformOps.PUT("/ai/budget", middleware.RequirePermission(rbac.PermAIManage), aiConfiguration.PlatformBudgetPut)
			aiProtected.GET("/ai/configuration", middleware.RequirePermission(rbac.PermAIRead, rbac.PermAIManage), aiConfiguration.Get)
			aiProtected.PUT("/ai/configuration", middleware.RequirePermission(rbac.PermAIManage), aiConfiguration.Put)
			platformOps.POST("/ai/platform-configuration", middleware.RequirePermission(rbac.PermAIManage), aiConfiguration.PlatformPut)
			aiProtected.GET("/ai/usage", middleware.RequirePermission(rbac.PermAIRead, rbac.PermAIManage), aiConfiguration.Usage)
			platformOps.POST("/ai/usage/:request_id/resolve", middleware.RequirePermission(rbac.PermAIManage), aiConfiguration.ResolveUsage)
			marketingProtected.GET("/marketing/channels", middleware.RequirePermission(rbac.PermMarketingRead, rbac.PermMarketingWrite), marketingHandler.Channels)
			platformOps.POST("/marketing/channels", middleware.RequirePermission(rbac.PermMarketingWrite), middleware.RequirePlatformTx(opts.MarketingPlatformPool, opts.Logger), marketingHandler.ConfigureChannel)
			platformOps.PATCH("/marketing/channels/:channel_id", middleware.RequirePermission(rbac.PermMarketingWrite), middleware.RequirePlatformTx(opts.MarketingPlatformPool, opts.Logger), marketingHandler.ConfigureChannel)
			platformOps.POST("/marketing/recipients/:recipient_id/resolve", middleware.RequirePermission(rbac.PermMarketingWrite), middleware.RequirePlatformTx(opts.MarketingPlatformPool, opts.Logger), marketingHandler.ResolveAttempt)
			marketingProtected.GET("/marketing/templates", middleware.RequirePermission(rbac.PermMarketingRead, rbac.PermMarketingWrite), marketingHandler.Templates)
			marketingProtected.POST("/marketing/templates", middleware.RequirePermission(rbac.PermMarketingWrite), marketingHandler.CreateTemplate)
			marketingProtected.GET("/marketing/lists", middleware.RequirePermission(rbac.PermMarketingRead, rbac.PermMarketingWrite), marketingHandler.Lists)
			marketingProtected.POST("/marketing/lists", middleware.RequirePermission(rbac.PermMarketingWrite), marketingHandler.CreateList)
			marketingProtected.GET("/marketing/lists/:list_id/contacts", middleware.RequirePermission(rbac.PermMarketingRead, rbac.PermMarketingWrite), marketingHandler.Contacts)
			marketingProtected.POST("/marketing/lists/:list_id/contacts", middleware.RequirePermission(rbac.PermMarketingWrite), marketingHandler.ImportContacts)
			marketingProtected.GET("/marketing/campaigns", middleware.RequirePermission(rbac.PermMarketingRead, rbac.PermMarketingWrite), marketingHandler.Campaigns)
			marketingProtected.POST("/marketing/campaigns", middleware.RequirePermission(rbac.PermMarketingWrite), marketingHandler.CreateCampaign)
			marketingProtected.POST("/marketing/campaigns/:campaign_id/confirm", middleware.RequirePermission(rbac.PermMarketingWrite), marketingHandler.ConfirmCampaign)
			marketingProtected.PATCH("/marketing/campaigns/:campaign_id", middleware.RequirePermission(rbac.PermMarketingWrite), marketingHandler.ChangeCampaign)
			marketingProtected.GET("/marketing/campaigns/:campaign_id/recipients", middleware.RequirePermission(rbac.PermMarketingRead, rbac.PermMarketingWrite), marketingHandler.Recipients)
			marketingProtected.GET("/marketing/suppressions", middleware.RequirePermission(rbac.PermMarketingRead, rbac.PermMarketingWrite), marketingSuppressionHandler.List)
			marketingProtected.POST("/marketing/suppressions", middleware.RequirePermission(rbac.PermMarketingWrite), marketingSuppressionHandler.Add)
			marketingProtected.DELETE("/marketing/suppressions", middleware.RequirePermission(rbac.PermMarketingWrite), marketingSuppressionHandler.Remove)

			// ACME, TLS certificates & Caddy custom sites (RBAC system:read / system:manage)
			protected.GET("/system/acme-settings", middleware.RequirePermission(rbac.PermSystemRead, rbac.PermSystemManage), systemCertHandler.GetACMESettings)
			protected.PUT("/system/acme-settings", middleware.RequirePermission(rbac.PermSystemManage), systemCertHandler.UpdateACMESettings)
			protected.GET("/system/certificates", middleware.RequirePermission(rbac.PermSystemRead, rbac.PermSystemManage), systemCertHandler.ListCertificates)
			protected.DELETE("/system/certificates/:id", middleware.RequirePermission(rbac.PermSystemManage), systemCertHandler.DeleteCertificate)
			protected.GET("/system/caddy-sites", middleware.RequirePermission(rbac.PermSystemRead, rbac.PermSystemManage), caddySitesHandler.List)
			protected.GET("/system/caddy-sites/:id", middleware.RequirePermission(rbac.PermSystemRead, rbac.PermSystemManage), caddySitesHandler.Get)
			protected.POST("/system/caddy-sites", middleware.RequirePermission(rbac.PermSystemManage), caddySitesHandler.Create)
			protected.PUT("/system/caddy-sites/:id", middleware.RequirePermission(rbac.PermSystemManage), caddySitesHandler.Update)
			protected.PATCH("/system/caddy-sites/:id/toggle", middleware.RequirePermission(rbac.PermSystemManage), caddySitesHandler.Toggle)
			protected.DELETE("/system/caddy-sites/:id", middleware.RequirePermission(rbac.PermSystemManage), caddySitesHandler.Delete)

			// Archive / legal hold
			protected.GET("/archive", middleware.RequirePermission(rbac.PermArchiveRead, rbac.PermArchiveContent, rbac.PermArchiveManage), archiveHandler.List)
			protected.GET("/archive/search", middleware.RequirePermission(rbac.PermArchiveContent), archiveContent.Search)
			protected.POST("/archive/:id/restore", middleware.RequirePermission(rbac.PermArchiveManage), archiveContent.Restore)
			protected.GET("/archive/:id/attachments/:attachment", middleware.RequirePermission(rbac.PermArchiveContent), archiveContent.Attachment)
			protected.GET("/archive/:id/content", middleware.RequirePermission(rbac.PermArchiveContent), archiveContent.Content)
			protected.GET("/archive/:id/export", middleware.RequirePermission(rbac.PermArchiveContent), archiveContent.Export)
			protected.GET("/archive/evidence/:id", middleware.RequirePermission(rbac.PermArchiveContent), archiveEvidence.Download)
			protected.GET("/archive/retention", middleware.RequirePermission(rbac.PermArchiveRead, rbac.PermArchiveManage), archiveContent.RetentionStatus)
			protected.DELETE("/archive/retention", middleware.RequirePermission(rbac.PermArchiveManage), archiveContent.RetentionDisable)
			protected.POST("/archive/retention/preview", middleware.RequirePermission(rbac.PermArchiveManage), archiveContent.RetentionPreview)
			protected.POST("/archive/retention/confirm", middleware.RequirePermission(rbac.PermArchiveManage), archiveContent.RetentionConfirm)
			protected.GET("/support/announcements", supportHandler.Announcements)
			handlers.RegisterDNSAuthorityRoutes(protected, &handlers.DNSAuthorityHandler{App: opts.AppPool, Agent: opts.DNSAuthorityAgent, Reconcile: opts.Reconcile})
			protected.GET("/support/help", supportHandler.Help)
			protected.GET("/domains/:id/transport-security", middleware.RequirePermission(rbac.PermDomainsRead, rbac.PermDomainsWrite), transportHandler.Get)
			protected.PUT("/domains/:id/transport-security", middleware.RequirePermission(rbac.PermDomainsWrite), transportHandler.Publish)
			protected.DELETE("/domains/:id/transport-security", middleware.RequirePermission(rbac.PermDomainsWrite), transportHandler.Disable)
			protected.POST("/domains/:id/transport-security/observe", middleware.RequirePermission(rbac.PermDomainsWrite), transportHandler.Observe)
			protected.GET("/domains/:id/transport-security/reports", middleware.RequirePermission(rbac.PermDomainsRead, rbac.PermDomainsWrite), transportHandler.Reports)
			protected.POST("/support/diagnostics", middleware.RequirePermission(rbac.PermSystemRead, rbac.PermSystemManage), supportHandler.Diagnostics)

			protected.POST("/compliance/recalls", middleware.RequirePermission(rbac.PermArchiveManage), recallHandler.Create)
			protected.GET("/compliance/recalls", middleware.RequirePermission(rbac.PermArchiveRead, rbac.PermArchiveManage), recallHandler.List)
			protected.GET("/compliance/recalls/:id", middleware.RequirePermission(rbac.PermArchiveRead, rbac.PermArchiveManage), recallHandler.Get)
			handlers.RegisterRecallProductRoutes(protected, recallHandler)
			protected.POST("/archive/:id/hold", middleware.RequirePermission(rbac.PermArchiveManage), archiveHandler.SetHold)
			protected.POST("/archive/:id/release", middleware.RequirePermission(rbac.PermArchiveManage), archiveHandler.ClearHold)
			protected.DELETE("/archive/:id", middleware.RequirePermission(rbac.PermArchiveManage), archiveHandler.Delete)

		}
	}

	// Single-Page Application Fallback
	engine.NoRoute(func(c *gin.Context) {
		if strings.HasPrefix(c.Request.URL.Path, "/dashboard/") ||
			strings.HasPrefix(c.Request.URL.Path, "/api/") ||
			(c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead) {
			c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "NOT_FOUND"}})
			return
		}
		if web.IsAssetPath(c.Request.URL.Path) {
			c.Status(http.StatusNotFound)
			return
		}
		web.ServeIndex(c)
	})

	return engine
}

// healthz reports whether the process can serve requests.
func healthz(opts Options) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 3*time.Second)
		defer cancel()

		status := gin.H{"status": "ok", "version": opts.Version, "mode": "production", "quarantined": opts.Quarantined, "workers_held": opts.WorkersHeld}
		if opts.DevMode {
			status["mode"] = "development"
		}
		dbErr := ping(ctx, opts.AppPool)
		if dbErr != nil {
			status["status"] = "degraded"
			status["db"] = "unavailable"
			c.JSON(http.StatusServiceUnavailable, status)
			return
		}
		status["db"] = "ok"
		if opts.SieveGateReady != nil {
			status["sieve_outbound_gate_ready"] = opts.SieveGateReady()
			if status["sieve_outbound_gate_ready"] == false {
				status["status"] = "degraded"
				c.JSON(http.StatusServiceUnavailable, status)
				return
			}
		}
		c.JSON(http.StatusOK, status)
	}
}

func ping(ctx context.Context, pool *db.Pool) error {
	if pool == nil {
		return errors.New("database pool is not configured")
	}
	return pool.Ping(ctx)
}

func i18nCatalog(opts Options) gin.HandlerFunc {
	return func(c *gin.Context) {
		locale := c.Param("locale")
		if locale == "" {
			locale = i18n.DefaultLocale
		}
		raw := opts.Messages.Raw(locale)
		// REVIEW-FE-002: the 214KB locale catalog was re-downloaded on
		// every cold start with no caching. Content-hash ETag + immutable
		// cache headers: the catalog is build-constant, so a matching
		// If-None-Match answers 304 with zero body and browsers keep the
		// cached copy for the asset lifetime.
		body, err := json.Marshal(raw)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "INTERNAL_ERROR"}})
			return
		}
		sum := sha256.Sum256(body)
		etag := `"` + hex.EncodeToString(sum[:16]) + `"`
		c.Header("ETag", etag)
		c.Header("Cache-Control", "public, max-age=3600, must-revalidate")
		if matches := c.Request.Header.Get("If-None-Match"); matches != "" {
			for _, candidate := range strings.Split(matches, ",") {
				if strings.TrimSpace(candidate) == etag {
					c.AbortWithStatus(http.StatusNotModified)
					return
				}
			}
		}
		c.Data(http.StatusOK, "application/json; charset=utf-8", body)
	}
}

// protocolEnabled gives callers with pre-existing Options literal values the
// same behavior, while configuration-loaded false remains unambiguous.
func protocolEnabled(value *bool) bool { return value == nil || *value }

func collaborationProtocolGate(opts Options) gin.HandlerFunc {
	return func(c *gin.Context) {
		path := c.Request.URL.Path
		card := path == "/.well-known/carddav" || path == "/api/v1/carddav" || strings.HasPrefix(path, "/api/v1/carddav/") || strings.HasPrefix(path, "/api/v1/mailbox/carddav/")
		calendar := path == "/.well-known/caldav" || path == "/caldav" || strings.HasPrefix(path, "/caldav/") || path == "/api/v1/caldav" || strings.HasPrefix(path, "/api/v1/caldav/") || strings.HasPrefix(path, "/api/v1/mailbox/caldav/")
		easRequest := path == "/Microsoft-Server-ActiveSync" || path == "/api/v1/eas" || path == "/api/v1/mailbox/eas"
		if (card && !protocolEnabled(opts.CardDAVEnabled)) || (calendar && !protocolEnabled(opts.CalDAVEnabled)) || (easRequest && !protocolEnabled(opts.EASEnabled)) {
			c.AbortWithStatus(http.StatusNotFound)
			return
		}
		c.Next()
	}
}
