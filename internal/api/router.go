// Package api wires the HTTP surface of urMail.cn.
package api

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.uber.org/zap"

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
	"github.com/bushixiucai/urmail/internal/eas"
	"github.com/bushixiucai/urmail/internal/i18n"
	"github.com/bushixiucai/urmail/internal/onboarding"
	"github.com/bushixiucai/urmail/internal/rendercache"
	"github.com/bushixiucai/urmail/internal/sqlitedb"
	"github.com/bushixiucai/urmail/internal/store"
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
	// SQLiteStore, when non-nil, wires the slice-1 mailbox native surface
	// (login/session + self settings, V2 contract §5) to the authoritative
	// SQLite file instead of PostgreSQL. It is a runtime engine selector for
	// the migration candidate, never a fallback: routes outside the slice
	// keep their PG wiring and stay unavailable in SQLite mode.
	SQLiteStore *sql.DB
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

func workloadTenantGroup(v1 *gin.RouterGroup, opts Options, auth middleware.SessionStore, pool *db.Pool) *gin.RouterGroup {
	group := v1.Group("")
	if opts.Audit != nil {
		group.Use(middleware.Audit(opts.Audit, opts.Logger))
	}
	group.Use(middleware.RequireAuth(auth), middleware.RequireTenantTx(pool, opts.Logger), middleware.RequireCSRF())
	return group
}

// New builds the gin engine with all middleware and routes attached.
func New(opts Options) *gin.Engine {
	db.SetIsolationHook(isolation.DBTXScopeHook())
	db.SetQuerierHook(isolation.WrapQuerier)
	// Single-engine guard (V2 §1.9): the SQLite runtime candidate must never
	// share a process with PostgreSQL pools — any non-nil pool would let a
	// feature route bypass the authoritative single store. Fail before any
	// route, middleware or default pool wiring exists.
	if opts.SQLiteStore != nil {
		for _, pool := range []*db.Pool{opts.AppPool, opts.PlatformPool, opts.AIAppPool, opts.AIPlatformPool, opts.MarketingAppPool, opts.MarketingPlatformPool} {
			if pool != nil {
				panic("api.New: SQLiteStore and PostgreSQL pools are mutually exclusive (single-engine ruling, contract V2 §1.9)")
			}
		}
	}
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
	// Brand boundary keeps the same lookup-based core in both engines: the
	// SQLite slice-1 store implements BrandHostLookup directly, so branded
	// requests are scoped (and stale hosts rejected) even with no PG pool.
	sqliteMode := opts.SQLiteStore != nil
	// #178: the public MTA-STS policy read is the only SQLite-mode route that
	// needs a platform-scoped handle on the authoritative store. Derive one
	// from SQLiteStore itself; no PostgreSQL pool is introduced and no other
	// SQLite feature gate or protected route is widened. NewSQLitePool only
	// fails on a nil handle or an invalid scope, both excluded here, but keep
	// the nil result fail-closed at the route below.
	var sqlitePlatformPool *db.Pool
	if sqliteMode {
		if pool, err := db.NewSQLitePool(opts.SQLiteStore, isolation.ScopePlatform); err == nil {
			sqlitePlatformPool = pool
		}
	}
	sqliteStore := handlers.SQLiteMailboxStore{DB: opts.SQLiteStore}
	var brandHostBoundaryMiddleware gin.HandlerFunc
	if sqliteMode {
		brandHostBoundaryMiddleware = middleware.BrandHostBoundaryLookup(sqliteStore, devCanonical)
	} else {
		brandHostBoundaryMiddleware = middleware.BrandHostBoundary(opts.PlatformPool, devCanonical)
	}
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
	if opts.Quarantined {
		engine.Use(func(c *gin.Context) {
			readOnly := c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead || c.Request.Method == http.MethodOptions
			authException := false
			if c.Request.Method == http.MethodPost {
				switch c.Request.URL.Path {
				case "/api/v1/auth/login", "/api/v1/auth/mfa/verify", "/api/v1/auth/logout", "/api/v1/auth/switch-tenant":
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

	var authHandler *handlers.AuthHandler
	if opts.SQLiteStore != nil {
		authHandler = handlers.NewAuthHandler(handlers.NewSQLiteAuthStore(opts.SQLiteStore))
	} else {
		authHandler = handlers.NewAuthHandler(authStore)
	}
	authHandler.Secrets = opts.Secrets
	authHandler.PanelDomain = opts.PrimaryDomain
	authHandler.Issuer = opts.AppName
	var platformQueries *store.Queries
	if opts.PlatformPool != nil {
		platformQueries = db.Queries(opts.PlatformPool)
	}
	tenantHandler := handlers.NewTenantHandler(appQueries, platformQueries)
	onboardingHandler := &handlers.OnboardingHandler{Store: appQueries}
	dnsPlanHandler := &handlers.DNSPlanHandler{Store: appQueries, Service: opts.DNSPlans}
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
	// Only the public policy read gets the SQLite platform-scoped handle. TLS
	// intake, tenant writes and every other SQLite gate stay exactly as they
	// were; the extra handler is never reused by those routes.
	var sqlitePolicyHandler *handlers.TransportSecurityHandler
	if sqlitePlatformPool != nil {
		sqlitePolicyHandler = handlers.NewTransportSecurityHandler(sqlitePlatformPool, nil, opts.MyHostname, opts.Reconcile)
	}
	engine.GET("/.well-known/mta-sts.txt", func(c *gin.Context) {
		if sqliteMode {
			if sqlitePolicyHandler == nil {
				c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{
					"error": gin.H{"code": "FEATURE_UNAVAILABLE", "message": "error.FEATURE_UNAVAILABLE"},
				})
				return
			}
			sqlitePolicyHandler.Policy(c)
			return
		}
		transportHandler.Policy(c)
	})
	engine.POST("/api/v1/tls-reports/:fqdn", middleware.RateLimitWindow(30, time.Minute, func(c *gin.Context) (string, bool) { return c.ClientIP() + "/" + c.Param("fqdn"), true }), func(c *gin.Context) {
		if sqliteMode {
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{
				"error": gin.H{"code": "FEATURE_UNAVAILABLE", "message": "error.FEATURE_UNAVAILABLE"},
			})
			return
		}
		transportHandler.Intake(c)
	})
	supportHandler := &handlers.SupportHandler{Store: appQueries, Platform: platformQueries, PlatformPool: opts.PlatformPool, DiagnosticKey: []byte(opts.QuoteHMACKey)}
	recallHandler := &handlers.RecallHandler{AppPool: opts.AppPool, Store: appQueries, Platform: platformQueries, Expunger: opts.Recall}
	auditHandler := handlers.NewAuditHandler(appQueries)
	complianceGrantHandler := &handlers.ComplianceGrantHandler{Store: appQueries}
	brandingHandler := handlers.NewBrandingHandler(platformQueries)
	brandingHandler.PrimaryHost = opts.MyHostname
	brandingHandler.AppName = opts.AppName
	brandingHandler.Reconcile = opts.Reconcile
	// pm-be-brand174-sqlite-public-read: the slice runtime serves the public
	// branding reads from SQLite with application-layer tenant binding.
	if sqliteMode {
		brandingHandler.PublicReads = &handlers.SQLiteBrandingPublicStore{DB: opts.SQLiteStore}
	}
	platformHandler := handlers.NewPlatformHandler(platformQueries)
	platformHandler.Pool = opts.PlatformPool
	platformHandler.Reconcile = opts.Reconcile
	legacyTenantID := int64(1)
	if platformQueries != nil {
		platCtx := isolation.WithScope(context.Background(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
		if tenants, err := platformQueries.PlatformListTenants(platCtx); err == nil && len(tenants) > 0 {
			legacyTenantID = tenants[0].ID
		}
	}
	legacyHandler := handlers.NewLegacyHandler(authStore, platformQueries, legacyTenantID, opts.Version)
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
	// Rules stay PG-only: the managed-Sieve queries are not part of the
	// slice-1 allow set. In SQLite mode the concrete PG implementation must
	// not be reachable at all, so the interface stays nil (rulesReady 503s).
	var mailboxRules handlers.MailboxRulesStore = handlers.StoreMailboxRules{Pool: opts.PlatformPool}
	// Slice-1.5: folder/message listings are IMAP-backed in SQLite mode too.
	// The SQLite index tables (mailbox_folders/mailbox_messages) still have
	// no production writer, and wiring them here answered a silently empty
	// list while Dovecot held the real messages (post-cutover QA TC-13a).
	// Leaving ReadOnlyStore nil routes the read-only listing handlers through
	// the live dialIMAP path, so the webmail serves the authoritative Dovecot
	// data with its real UIDVALIDITY instead of a placeholder. Fail-loud
	// IMAP_UNAVAILABLE (502) replaces any wrong-empty answer.
	var mailboxReadOnly handlers.MailboxReadOnlyStore
	if sqliteMode {
		mailboxSessionLookup = sqliteStore
		mailboxAuthStore = sqliteStore
		mailboxSessionsStore = sqliteStore
		mailboxSelfSettings = sqliteStore
		mailboxRules = nil
	}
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
		Enabled:             opts.WebmailNative && (platformQueries != nil || sqliteMode),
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
		// SQLite slice-1: Basic protocol authentication validates
		// credentials only — no session-row write, no vault, no bearer
		// (contract V2 §5).
		ProtocolValidateOnly: sqliteMode,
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
	// Compose v2 unlock (contract r3, M2 wiring): when the slice store is
	// present the EAS transport face is served by the SQLite EAS server; the
	// per-command whitelist and clean rejections live inside the transport.
	if sqliteMode && opts.SQLiteStore != nil && protocolEnabled(opts.EASEnabled) {
		easServer := eas.NewServerSQLite(
			eas.NewSQLiteSyncStorage(opts.SQLiteStore),
			eas.MailSourceFromDialer(mailboxNative.Dialer, webmailVault),
			eas.EmailFoldersFrom(mailboxNative.Dialer, webmailVault),
			mailboxNative.Submitter, mailboxNative.Dialer, webmailVault,
			mailboxNative.MaySend, mailboxNative.SelfSettings.SenderIdentityAllowed)
		mailboxNative.EAS = easServer
	}
	// AI methods get their own pool without moving core mailbox operations.
	mailboxNativeAI := *mailboxNative
	mailboxNativeAI.Pool = opts.AIPlatformPool
	contactsHandler := handlers.MailboxContactsHandler{Pool: opts.PlatformPool, Service: appcollab.Service{Q: platformQueries}, GroupStore: platformQueries, Groups: platformQueries}
	calendarHandler := handlers.MailboxCalendarHandler{Native: mailboxNative, Pool: opts.PlatformPool, Service: appcollab.Service{Q: platformQueries}, Submitter: mailboxNative.Submitter, Vault: webmailVault, MaySend: mailboxNative.MaySend}
	deliveryHandler := &handlers.DeliveryHandler{Store: appQueries, Platform: platformQueries, Queue: opts.Queue, Stream: opts.TelemetryStream}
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
	// Standard devices authenticate here, before the shared EAS transport.
	// SQLite slice-1 single default-deny boundary for native entry points
	// OUTSIDE the mailboxAuthed group that reach real provider/write
	// surfaces (the EAS alias through protocol auth, the image proxy
	// fetch). Protocol auth stays a side-effect-free validation (no
	// session-row write via ProtocolValidateOnly); the gate then denies the
	// surface before any provider handling — 503 FEATURE_UNAVAILABLE, no
	// Retry-After, no fallback. PG mode never sees the gate.
	sqliteNativeGate := func(c *gin.Context) {
		if !sqliteMode {
			c.Next()
			return
		}
		// Compose v2 unlock: the EAS transport face passes the gate once the
		// SQLite EAS server is wired — the per-command whitelist and clean
		// rejections are enforced inside the transport (contract r3 §0).
		if opts.SQLiteStore != nil && protocolEnabled(opts.EASEnabled) &&
			(c.Request.URL.Path == "/api/v1/eas" || c.Request.URL.Path == "/Microsoft-Server-ActiveSync") {
			c.Next()
			return
		}
		c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{
			"error": gin.H{"code": "FEATURE_UNAVAILABLE", "message": "error.FEATURE_UNAVAILABLE"},
		})
	}
	easProtocolAuth := mailboxNative.EASProtocolAuth()
	engine.OPTIONS("/Microsoft-Server-ActiveSync", easProtocolAuth, sqliteNativeGate, mailboxNative.EASOptions)
	engine.POST("/Microsoft-Server-ActiveSync", easProtocolAuth, sqliteNativeGate, mailboxNative.EASCommand)
	engine.OPTIONS("/api/v1/eas", easProtocolAuth, sqliteNativeGate, mailboxNative.EASOptions)
	engine.POST("/api/v1/eas", easProtocolAuth, sqliteNativeGate, mailboxNative.EASCommand)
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
		if sqliteMode {
			// Slice-1 gate (V2 §5, authoritative allow-list): run AFTER
			// authentication (unauthenticated callers keep the original 401)
			// and BEFORE any handler side effect — IMAP dial, SMTP submit,
			// secret unseal, PG query. Approved per slice:
			//   slice-1: login/logout, settings, quota, identities;
			//   slice-3: send (SMTP submitter), drafts (IMAP Drafts), rules
			//   (mailboxes.sieve_script + agent activator);
			//   slice-1.5: read-only folder/message listings (live dialIMAP,
			//   TC-13a fix);
			//   slice-1.6: the image proxy (sanitizer-signed,
			//   self-authorizing);
			//   b5 (this change): search GET, message flags POST, folder
			//   create/rename/delete, the scheduled-sends and send-receipts
			//   families, and mailbox password POST. The IMAP-backed doors
			//   (search/flags/folders writes) route through the live
			//   dialIMAP path and fail loudly at that boundary (502
			//   IMAP_UNAVAILABLE); the platform-backed doors
			//   (scheduled-sends, send-receipts, password) reach their
			//   handlers, which answer 503 WEBMAIL_DISABLED while the slice
			//   runtime carries no PG pool — the gate lifts, fail-closed is
			//   preserved, and the doors become fully functional on the PG
			//   engine where the gate never applies.
			// Everything else answers 503 FEATURE_UNAVAILABLE with no
			// Retry-After and no fallback — message move/copy/trash/delete/
			// restore/import remain gated (corporate-directory left at b6).
			mailboxAuthed.Use(func(c *gin.Context) {
				method := c.Request.Method
				switch c.FullPath() {
				case "/api/v1/mailbox/settings":
					if method == http.MethodGet || method == http.MethodPut {
						c.Next()
						return
					}
				case "/api/v1/mailbox/quota", "/api/v1/mailbox/identities":
					if method == http.MethodGet {
						c.Next()
						return
					}
				case "/api/v1/mailbox/session":
					if method == http.MethodDelete || method == http.MethodHead {
						c.Next()
						return
					}
				case "/api/v1/mailbox/send":
					if method == http.MethodPost {
						c.Next()
						return
					}
				case "/api/v1/mailbox/drafts":
					// (no DELETE on the collection; deletion is per-uid below)
					if method == http.MethodPut || method == http.MethodGet {
						c.Next()
						return
					}
				case "/api/v1/mailbox/drafts/:uid":
					// S3-1: the uid sub-route carries the family's DELETE —
					// without this case the delete-approval method in the
					// parent case was dead (the FullPaths differ).
					if method == http.MethodDelete {
						c.Next()
						return
					}
				case "/api/v1/mailbox/rules":
					if method == http.MethodGet || method == http.MethodPut {
						c.Next()
						return
					}
				case "/api/v1/mailbox/search":
					// b5: WEBMAIL-004 cross-folder search — read-only IMAP
					// fan-out through the live dialIMAP path.
					if method == http.MethodGet {
						c.Next()
						return
					}
				case "/api/v1/mailbox/folders":
					// b5: folder create joins the slice-1.5 listing read on
					// the same path (IMAP-backed write).
					if method == http.MethodGet || method == http.MethodPost {
						c.Next()
						return
					}
				case "/api/v1/mailbox/folders/:name":
					// b5: folder rename/delete (IMAP-backed writes).
					if method == http.MethodPatch || method == http.MethodDelete {
						c.Next()
						return
					}
				case "/api/v1/mailbox/messages",
					"/api/v1/mailbox/folders/:name/messages",
					"/api/v1/mailbox/folders/:name/messages/:uid",
					"/api/v1/mailbox/folders/:name/messages/:uid/thread",
					"/api/v1/mailbox/folders/:name/messages/:uid/attachments/:part_id",
					"/api/v1/mailbox/folders/:name/messages/:uid/raw":
					// Slice-1.5: read-only listing/read surfaces. Writes on
					// these paths keep their existing 405/404 semantics from
					// the router (no mutating routes are registered on them).
					if method == http.MethodGet {
						c.Next()
						return
					}
				case "/api/v1/mailbox/folders/:name/messages/flags", "/api/v1/mailbox/selections", "/api/v1/mailbox/selections/:token/apply":
					// b5: message flag add/remove (IMAP STORE-backed write).
					if method == http.MethodPost {
						c.Next()
						return
					}
				case "/api/v1/mailbox/scheduled-sends":
					// b5: the scheduled-sends family leaves the gate. The
					// handler is platform-backed: with no PG pool in the
					// slice runtime it answers 503 WEBMAIL_DISABLED
					// (fail-closed), never the gate FEATURE_UNAVAILABLE.
					if method == http.MethodPost || method == http.MethodGet {
						c.Next()
						return
					}
				case "/api/v1/mailbox/scheduled-sends/:id":
					if method == http.MethodDelete {
						c.Next()
						return
					}
				case "/api/v1/mailbox/scheduled-sends/:id/repair-sent-copy",
					"/api/v1/mailbox/scheduled-sends/:id/acknowledge-uncertain":
					if method == http.MethodPost {
						c.Next()
						return
					}
				case "/api/v1/mailbox/send-receipts":
					// b5: the send-receipts family leaves the gate with the
					// same platform-backed fail-closed posture as
					// scheduled-sends above.
					if method == http.MethodGet {
						c.Next()
						return
					}
				case "/api/v1/mailbox/send-receipts/:id":
					if method == http.MethodGet {
						c.Next()
						return
					}
				case "/api/v1/mailbox/send-receipts/:id/repair-sent-copy":
					if method == http.MethodPost {
						c.Next()
						return
					}
				case "/api/v1/mailbox/password":
					// b5: mailbox password rotation leaves the gate; the
					// platform-backed handler keeps the fail-closed
					// WEBMAIL_DISABLED posture in the slice runtime, and its
					// old-password proof / audit / session-invalidation
					// semantics stay covered by the PG integration tests
					// (mailbox_password_integration_test.go).
					if method == http.MethodPost {
						c.Next()
						return
					}
				case "/api/v1/mailbox/corporate-directory", "/api/v1/mailbox/corporate-directory/search":
					// b6: the corporate directory read surface leaves the
					// gate — slice-mode data access runs on the SQLite store
					// with application-layer tenant scoping, and the PG
					// engine keeps its mailbox-scoped transaction path.
					if method == http.MethodGet {
						c.Next()
						return
					}
				}
				c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{
					"error": gin.H{"code": "FEATURE_UNAVAILABLE", "message": "error.FEATURE_UNAVAILABLE"},
				})
			})
		}
		{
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
			handlers.RegisterMailboxSelectionRoutes(mailboxAuthed, mailboxNative, sqliteMode)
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
			// b6: the mailbox corporate directory is structurally available
			// in the slice runtime — the read surface binds every query to
			// the session's tenant at the application layer (ruling ①), no
			// RLS or PG pool involved. The PG engine keeps its Pool path.
			// pm-webmail-writepath-1: the slice runtime carries the SQLite
			// send ledger — the webmail write path (send, server-side
			// drafts, receipts) is functional and exactly-once without a
			// PG pool. Fail-closed: an engine without either store keeps
			// the 503 WEBMAIL_DISABLED posture.
			if sqliteMode {
				mailboxNative.SendLedger = &handlers.SQLiteSendLedger{DB: opts.SQLiteStore}
			}
			corporateDirectory := &handlers.MailboxCorporateDirectoryHandler{Pool: opts.AppPool}
			if sqliteMode {
				corporateDirectory.Store = &handlers.SQLiteCorporateDirectoryStore{DB: opts.SQLiteStore}
			}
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
		v1.POST("/mailbox/sieve/exchange", sqliteNativeGate, sieveBridge.Exchange)
		v1.GET("/mailbox/sieve/session", sqliteNativeGate, sieveBridge.Session)
		v1.PUT("/mailbox/sieve/rules", sqliteNativeGate, sieveBridge.Save)
		v1.POST("/mailbox/sieve/logout", sqliteNativeGate, sieveBridge.Logout)
		v1.GET("/branding", brandingHandler.Public)
		v1.GET("/i18n/:locale", i18nCatalog(opts))

		v1.POST("/marketing/unsubscribe", sqliteNativeGate, marketingSuppressionHandler.OneClick)
		v1.GET("/marketing/unsubscribe", sqliteNativeGate, marketingSuppressionHandler.Confirmation)
		v1.POST("/marketing/channels/:channel_id/feedback", sqliteNativeGate, marketingHandler.Feedback)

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
		}

		// Legacy Mail-in-a-Box API. Basic auth; platform administrators only.
		if authStore != nil && platformQueries != nil {
			legacy := v1.Group("/admin")
			{
				legacy.GET("/system/status", legacyHandler.Status)
				legacy.GET("/system/version", legacyHandler.VersionInfo)
				legacy.GET("/mail/users", legacyHandler.MailUsers)
				legacy.GET("/mail/domains", legacyHandler.MailDomains)
				legacy.GET("/mail/aliases", legacyHandler.MailAliases)
				legacy.GET("/dns/zones", legacyHandler.DNSZones)
				legacy.POST("/mail/users/add", legacyHandler.AddMailUser)
				legacy.POST("/mail/aliases/add", legacyHandler.AddMailAlias)
				legacy.POST("/mail/users/remove", legacyHandler.RemoveMailUser)
				legacy.POST("/mail/users/password", legacyHandler.SetMailUserPassword)
				legacy.POST("/mail/aliases/remove", legacyHandler.RemoveMailAlias)
				legacy.GET("/ssl/status", legacyHandler.SSLStatus)
				legacy.GET("/dns/zonefile/:zone", legacyHandler.ZoneFile)
			}
		}

		// Platform administration. These routes deliberately run outside
		// RequireTenantTx: the platform role is cross-tenant by design.
		if authStore != nil && platformQueries != nil {
			// Operator telemetry sits behind the platform admin session.
			metrics := engine.Group("")
			metrics.Use(middleware.RequireAuth(authStore))
			metrics.Use(middleware.RequirePlatformAdmin(authStore))
			metrics.GET("/metrics", gin.WrapH(promhttp.Handler()))

			platform := v1.Group("/platform")
			platform.Use(middleware.AuditPlatform(opts.Audit, opts.Logger))
			platform.Use(middleware.RequireAuth(authStore))
			platform.Use(middleware.RequirePlatformAdmin(authStore))
			platform.Use(middleware.RequireCSRF())
			{
				platform.GET("/overview", platformHandler.Overview)
				platform.GET("/settings", platformHandler.Settings)
				platform.PATCH("/settings", middleware.RequirePlatformTx(opts.PlatformPool, opts.Logger), platformHandler.UpdateSettings)
				platform.GET("/tenants", platformHandler.ListTenants)
				platform.POST("/tenants", middleware.RequirePlatformTx(opts.PlatformPool, opts.Logger), platformHandler.CreateTenant)
				platform.GET("/brands/:id/settings", platformHandler.BrandSettings)
				platform.PATCH("/brands/:id/settings", middleware.RequirePlatformTx(opts.PlatformPool, opts.Logger), platformHandler.UpdateBrandSettings)
				platform.GET("/brands", brandingHandler.List)
				platform.POST("/brands", middleware.RequirePlatformTx(opts.PlatformPool, opts.Logger), brandingHandler.Save)
				platform.GET("/brand-hosts", brandingHandler.Hosts)
				platform.GET("/brand-hosts/:hostname/lifecycle", (&handlers.BrandHostLifecycleHandler{Pool: opts.PlatformPool, Agent: opts.DNSAuthorityAgent}).Status)
				platform.POST("/brand-hosts/:hostname/lifecycle", (&handlers.BrandHostLifecycleHandler{Pool: opts.PlatformPool, Agent: opts.DNSAuthorityAgent, Reconcile: opts.Reconcile, LookupTXT: opts.BrandHostTXTLookup}).Action)
				platform.POST("/brand-hosts", middleware.RequirePlatformTx(opts.PlatformPool, opts.Logger), brandingHandler.BindHost)
				platform.DELETE("/brand-hosts/:hostname", middleware.RequirePlatformTx(opts.PlatformPool, opts.Logger), brandingHandler.UnbindHost)
				platform.PATCH("/brands/:id/status", middleware.RequirePlatformTx(opts.PlatformPool, opts.Logger), brandingHandler.SetStatus)
				platform.DELETE("/brands/:id", middleware.RequirePlatformTx(opts.PlatformPool, opts.Logger), brandingHandler.Delete)
				platform.POST("/brands/:id/reset-theme", middleware.RequirePlatformTx(opts.PlatformPool, opts.Logger), brandingHandler.ResetTheme)
				platform.GET("/channels", platformHandler.Channels)
				platform.GET("/audit", platformHandler.AuditLogs)
				platform.GET("/support/tenants/:id/attachments/:attachment_id", supportHandler.PlatformAttachment)
				platform.GET("/support/tickets", supportHandler.PlatformList)
				platform.GET("/support/tenants/:id/tickets/:ticket_id", supportHandler.PlatformGet)
				platform.POST("/support/tenants/:id/tickets/:ticket_id/messages", middleware.RequirePlatformTx(opts.PlatformPool, opts.Logger), supportHandler.PlatformReply)
				platform.PATCH("/support/tenants/:id/tickets/:ticket_id/status", middleware.RequirePlatformTx(opts.PlatformPool, opts.Logger), supportHandler.PlatformUpdate)
				platform.GET("/support/announcements", supportHandler.PlatformAnnouncements)
				platform.POST("/support/announcements", middleware.RequirePlatformTx(opts.PlatformPool, opts.Logger), supportHandler.SaveAnnouncement)
				platform.PATCH("/support/announcements/:announcement_id", middleware.RequirePlatformTx(opts.PlatformPool, opts.Logger), supportHandler.SaveAnnouncement)

				platform.GET("/alerts", platformNotifications.Alerts)
				platform.GET("/tenants/:id/ai/configuration", aiConfiguration.PlatformGet)
				platform.POST("/tenants/:id/ai/configuration", aiConfiguration.PlatformPut)
				platform.GET("/tenants/:id/ai/usage", aiConfiguration.PlatformUsage)
				platform.POST("/tenants/:id/ai/health", middleware.RateLimitWindow(5, time.Minute, middleware.TenantRateKey), aiConfiguration.PlatformHealth)
				platform.POST("/tenants/:id/ai/usage/:request_id/resolve", aiConfiguration.ResolveUsage)
				platform.GET("/tenants/:id/ai/budget", aiConfiguration.PlatformBudgetGet)
				platform.POST("/tenants/:id/ai/budget", aiConfiguration.PlatformBudgetPut)
				platform.PUT("/tenants/:id/ai", aiConfiguration.PlatformPut)
				platform.POST("/tenants/:id/ai/requests/:request_id/resolve", aiConfiguration.ResolveUsage)
				platform.GET("/reminder-policy", (&handlers.NotificationConfigHandler{Store: platformQueries, Secrets: opts.Secrets}).ReminderPolicy)
				platform.PUT("/reminder-policy", middleware.RequirePlatformTx(opts.PlatformPool, opts.Logger), (&handlers.NotificationConfigHandler{Store: platformQueries, Secrets: opts.Secrets}).SaveReminderPolicy)
				platform.PUT("/notification-channel", middleware.RequirePlatformTx(opts.PlatformPool, opts.Logger), (&handlers.NotificationConfigHandler{Store: platformQueries, Secrets: opts.Secrets}).Save)
				offsiteBackup := &handlers.BackupOffsiteAdminHandler{Store: platformQueries, Pool: opts.PlatformPool, Secrets: opts.Secrets, Agent: opts.DNSAuthorityAgent}
				platform.GET("/backup/offsite", offsiteBackup.Get)
				platform.PUT("/backup/offsite", middleware.RequirePlatformTx(opts.PlatformPool, opts.Logger), offsiteBackup.Put)
				platform.POST("/backup/offsite/test-connection", offsiteBackup.TestConnection)
				platform.GET("/backup/runs", offsiteBackup.ListRuns)
				platform.POST("/backup/trigger", offsiteBackup.TriggerBackup)
				platform.POST("/channels", middleware.RequirePlatformTx(opts.PlatformPool, opts.Logger), platformHandler.UpsertChannel)
				platform.POST("/tenants/:id/suspend", middleware.RequirePlatformTx(opts.PlatformPool, opts.Logger), platformHandler.SuspendTenant)
				platform.POST("/tenants/:id/activate", middleware.RequirePlatformTx(opts.PlatformPool, opts.Logger), platformHandler.ActivateTenant)
				platform.POST("/tenants/:id/close", middleware.RequirePlatformTx(opts.PlatformPool, opts.Logger), platformHandler.CloseTenant)
				platform.POST("/tenants/:id/assume", platformHandler.AssumeTenant)
				platform.POST("/tenants/assume/exit", platformHandler.ExitAssumeTenant)
				platform.PATCH("/tenants/:id", middleware.RequirePlatformTx(opts.PlatformPool, opts.Logger), platformHandler.UpdateTenant)
				platform.POST("/tenants/:id/owner", middleware.RequirePlatformTx(opts.PlatformPool, opts.Logger), platformHandler.TransferOwner)
				platform.POST("/tenants/:id/marketing/channel", middleware.RequirePlatformTx(opts.MarketingPlatformPool, opts.Logger), marketingHandler.ConfigureChannel)
				platform.PATCH("/tenants/:id/marketing/channels/:channel_id", middleware.RequirePlatformTx(opts.MarketingPlatformPool, opts.Logger), marketingHandler.ConfigureChannel)
				platform.POST("/tenants/:id/marketing/recipients/:recipient_id/resolve", middleware.RequirePlatformTx(opts.MarketingPlatformPool, opts.Logger), marketingHandler.ResolveAttempt)
				platform.GET("/mail/queue", deliveryHandler.PlatformQueue)
				platform.GET("/mail/collectors", deliveryHandler.CollectorHealth)
			}
		}

		// User-level routes need a session but not a tenant transaction.
		// Keeping logout/me/switch here means a user removed from their
		// current tenant can still switch or sign out instead of getting a
		// permanent 403 from RequireTenantTx.
		// b7 注销链修补（pm-fe-b7-recover-existing-implementation-1 定向核实）: slice 模式下
		// authStore（PG Querier）为 nil，RequireAuth(nil) 会把已登录的 SQLite 用户挡在
		// /auth/logout 之外（middleware/auth.go:59-66 401）——注销是产品契约常开面
		// （隔离恢复例外清单含 /auth/logout，router.go:217），故 slice 模式以
		// SQLiteAuthStore 作为 RequireAuth 的会话存储；PG 模式 authStore 不变零改动。
		effectiveAuthStore := middleware.SessionStore(authStore)
		if opts.SQLiteStore != nil {
			effectiveAuthStore = handlers.NewSQLiteAuthStore(opts.SQLiteStore)
		}
		userLevel := v1.Group("")
		userLevel.Use(middleware.RequireAuth(effectiveAuthStore))
		userLevel.Use(middleware.RequireCSRF())
		{
			userLevel.GET("/auth/me", authHandler.Me)
			userLevel.POST("/auth/logout", authHandler.Logout)
		}

		// b7: slice 引擎下未迁移认证面一律 503 fail-closed——门置于 RequireAuth 之前，
		// Valid sessions also receive 503 on the remaining unsupported routes.
		sliceUnmigratedGate := func(c *gin.Context) {
			if !sqliteMode {
				c.Next()
				return
			}
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{
				"error": gin.H{"code": "FEATURE_UNAVAILABLE", "message": "error.FEATURE_UNAVAILABLE"},
			})
		}
		userLevelGated := v1.Group("")
		userLevelGated.Use(sliceUnmigratedGate)
		userLevelGated.Use(middleware.RequireAuth(authStore))
		userLevelGated.Use(middleware.RequireCSRF())
		{

			// MFA management (any logged-in user, role-independent)
			userLevelGated.GET("/auth/mfa/status", authHandler.MFAStatus)
			userLevelGated.POST("/auth/mfa/setup", authHandler.MFASetup)
			userLevelGated.POST("/auth/mfa/enable", authHandler.MFAEnable)
			userLevelGated.POST("/auth/mfa/disable", authHandler.MFADisable)

			userLevelGated.POST("/auth/switch-tenant", authHandler.SwitchTenant)
			userLevelGated.POST("/auth/password", authHandler.ChangePassword)
			userLevelGated.POST("/auth/legacy-session", authHandler.CreateLegacySession)
			userLevelGated.GET("/auth/application-credentials", authHandler.ListApplicationCredentials)
			userLevelGated.POST("/auth/application-credentials", authHandler.CreateApplicationCredential)
			userLevelGated.DELETE("/auth/application-credentials/:id", authHandler.RevokeApplicationCredential)
			userLevelGated.GET("/auth/sessions", authHandler.ListSessions)
			userLevelGated.DELETE("/auth/sessions/:id", authHandler.RevokeSession)
		}

		// Tenant-scoped routes run inside the RLS transaction.
		// Provider reads finish before acquiring the final audited tenant transaction.
		dnsPrepared := v1.Group("")
		if opts.Audit != nil {
			dnsPrepared.Use(middleware.Audit(opts.Audit, opts.Logger))
		}
		dnsPrepared.Use(middleware.RequireAuth(authStore), middleware.RequireCSRF(), middleware.RateLimitWindow(5, time.Minute, middleware.TenantRateKey), dnsPlanHandler.Preflight, middleware.RequireTenantTx(opts.AppPool, opts.Logger), middleware.RequireRole("owner", "admin"))
		dnsPrepared.PUT("/domains/:id/dns/credentials", dnsPlanHandler.SaveCredential)
		dnsPrepared.POST("/domains/:id/dns/plans", dnsPlanHandler.Preview)
		dnsPrepared.POST("/domains/:id/dns/plans/:plan/reconcile", dnsPlanHandler.Reconcile)

		// Network probes own short repository transactions, not a request-long tx.
		probes := v1.Group("")
		probes.Use(middleware.RequireAuth(authStore), middleware.RequireCSRF(), middleware.RateLimitWindow(5, time.Minute, middleware.TenantRateKey))
		probes.POST("/domains/:id/verify", domainHandler.Verify)
		probes.POST("/ai/health", aiConfiguration.Health)

		aiProtected := workloadTenantGroup(v1, opts, authStore, opts.AIAppPool)
		marketingProtected := workloadTenantGroup(v1, opts, authStore, opts.MarketingAppPool)
		// #174: slice 模式专用只读组只在 SQLite 装配时创建；PG 装配沿用下方
		// protected 原注册点，避免同一 engine 重复注册 /tenants/current。
		if opts.SQLiteStore != nil {
			// #174 Console (brand174-l3w1-takeover F1): slice 模式下 protected 组挂
			// PG authStore/AppPool（slice 均为 nil）→ 合法 SQLite 会话在
			// /tenants/current 被 RequireAuth(nil) 快拒 401 SESSION_EXPIRED，并吞掉
			// 无成员会话的 NO_TENANT_CONTEXT 正确拒绝语义。仅此已迁移只读入口沿 b7
			// 模式接 effectiveAuthStore（真实 SQLite 会话校验，含过期/撤销/来源与
			// 品牌匹配分支），并复用 tenantHandler 的权威租户读取（会话携带的
			// current_tenant_id 平台域读本租户，404/500 分支原样）。protected 组内
			// 其余路由、写面（PATCH 等）与未迁移组一律不动——未迁移面保持安全拒绝；
			// PG 模式 effectiveAuthStore==authStore，行为零改动。
			currentTenantRead := v1.Group("")
			currentTenantRead.Use(middleware.RequireAuth(effectiveAuthStore))
			currentTenantRead.Use(middleware.RequireCSRF())
			// Dedicated handler instance: slice 模式下共享 appQueries 为 nil（仅 PG
			// 池赋值），此处以权威 SQLiteStore 派生本入口专用的 Queries——影响面收敛
			// 于 /tenants/current 一条只读路由；PG 模式沿用共享 appQueries 零改动。
			currentTenantQueries := appQueries
			if currentTenantQueries == nil && opts.SQLiteStore != nil {
				// 沿 u178 formal 先例：*sql.DB 经 NewSQLitePool 适配 store.DBTX。
				if pool, poolErr := db.NewSQLitePool(opts.SQLiteStore, isolation.ScopePlatform); poolErr == nil {
					currentTenantQueries = db.Queries(pool)
				}
			}
			// PG 模式沿用原 handler（原中间件面零改动）；slice 模式专用 handler
			// 接同一平台作用域 Queries：Store 供权威租户读取，Platform 供品牌主题
			// （Logo/favicon/primary_color）读取——PlatformGetBrandThemeByTenant
			// 在 method_scopes.json 已冻结为 platform 作用域，非新增权限。共享
			// platformQueries 是 typed-nil（空 *store.Queries 装接口 != nil）故不可用。
			currentTenantHandler := tenantHandler
			if opts.SQLiteStore != nil {
				currentTenantHandler = &handlers.TenantHandler{Store: currentTenantQueries, Platform: currentTenantQueries}
			}
			{
				if currentTenantQueries != nil {
					currentTenantRead.GET("/tenants/current", currentTenantHandler.Current)
				} else {
					// fail-closed：派生失败（不应发生）→ 503，绝不退回 401 冒充会话失效。
					currentTenantRead.GET("/tenants/current", func(c *gin.Context) {
						c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "TRANSPORT_UNAVAILABLE"}})
					})
				}
			}
		}
		protected := v1.Group("")
		if opts.Audit != nil {
			protected.Use(middleware.Audit(opts.Audit, opts.Logger))
		}
		protected.Use(middleware.RequireAuth(authStore))
		protected.Use(middleware.RequireTenantTx(opts.AppPool, opts.Logger))
		protected.Use(middleware.RequireCSRF())
		handlers.RegisterArchiveCaseRoutes(protected, opts.AppPool, opts.PlatformPool, opts.ArchiveRoot)
		handlers.RegisterMarketingFlowRoutes(marketingProtected, marketingAppQueries, opts.MarketingEnabled && !opts.DevMode && !opts.Quarantined)
		handlers.RegisterMarketingReportRoutes(marketingProtected, marketingAppQueries)
		{
			// Tenants
			// #174: PG 模式逐字保留原 protected 注册点（Audit/RequireAuth/
			// RequireTenantTx/RequireCSRF 顺序与语义不变）；slice 模式改由上方
			// 专用只读组承载，避免同路由重复注册。
			if opts.SQLiteStore == nil {
				protected.GET("/tenants/current", tenantHandler.Current)
			}
			protected.GET("/onboarding/tasks", onboardingHandler.List)
			protected.GET("/domains/:id/dns/credentials", middleware.RequireRole("owner", "admin"), dnsPlanHandler.Credentials)
			protected.DELETE("/domains/:id/dns/credentials", middleware.RequireRole("owner", "admin"), middleware.RateLimitWindow(5, time.Minute, middleware.TenantRateKey), dnsPlanHandler.RevokeCredential)
			protected.GET("/domains/:id/dns/plans", middleware.RequireRole("owner", "admin"), dnsPlanHandler.Plans)
			protected.POST("/domains/:id/dns/plans/:plan/confirm", middleware.RequireRole("owner", "admin"), middleware.RateLimitWindow(5, time.Minute, middleware.TenantRateKey), dnsPlanHandler.Confirm)
			protected.POST("/domains/:id/dns/plans/:plan/cancel", middleware.RequireRole("owner", "admin"), middleware.RateLimitWindow(5, time.Minute, middleware.TenantRateKey), dnsPlanHandler.Cancel)
			protected.POST("/domains/:id/dns/plans/:plan/rollback", middleware.RequireRole("owner", "admin"), middleware.RateLimitWindow(5, time.Minute, middleware.TenantRateKey), dnsPlanHandler.Rollback)
			protected.POST("/domains/:id/dns/plans/:plan/abandon", middleware.RequireRole("owner", "admin"), middleware.RateLimitWindow(5, time.Minute, middleware.TenantRateKey), dnsPlanHandler.Abandon)
			protected.POST("/domains/:id/onboarding/retry", middleware.RequireRole("owner", "admin"), middleware.RateLimitWindow(5, time.Minute, middleware.TenantRateKey), dnsPlanHandler.Retry)
			protected.PATCH("/tenants/current", middleware.RequireRole("owner", "admin"), tenantHandler.UpdateSettings)

			// Domains
			handlers.RegisterAdminCorporateDirectoryRoutes(protected.Group("", middleware.RequireRole("owner", "admin")), &handlers.MailboxCorporateDirectoryHandler{Pool: opts.AppPool})
			protected.GET("/domains", domainHandler.List)
			protected.POST("/domains", middleware.RequireRole("owner", "admin"), domainHandler.Create)
			protected.POST("/domains/:id/challenge", middleware.RequireRole("owner", "admin"), middleware.RateLimitWindow(5, time.Minute, middleware.TenantRateKey), domainHandler.ReissueChallenge)
			protected.PATCH("/domains/:id", middleware.RequireRole("owner", "admin"), domainHandler.Update)
			protected.DELETE("/domains/:id", middleware.RequireRole("owner", "admin"), domainHandler.Delete)

			// Mailboxes
			protected.GET("/mailboxes", mailboxHandler.List)
			protected.POST("/mailboxes", middleware.RequireRole("owner", "admin"), mailboxHandler.Create)
			protected.POST("/mailboxes/:id/password", middleware.RequireRole("owner", "admin"), mailboxHandler.UpdatePassword)
			protected.POST("/mailboxes/:id/quota", middleware.RequireRole("owner", "admin"), mailboxHandler.UpdateQuota)
			protected.PATCH("/mailboxes/:id", middleware.RequireRole("owner", "admin"), mailboxHandler.UpdateSettings)
			protected.DELETE("/mailboxes/:id", middleware.RequireRole("owner", "admin"), mailboxHandler.Delete)

			// Aliases
			protected.GET("/aliases", aliasHandler.List)
			protected.POST("/aliases", middleware.RequireRole("owner", "admin"), aliasHandler.Create)
			protected.PATCH("/aliases/:id", middleware.RequireRole("owner", "admin"), aliasHandler.Update)
			protected.DELETE("/aliases/:id", middleware.RequireRole("owner", "admin"), aliasHandler.Delete)

			protected.GET("/audit", auditHandler.List)
			protected.GET("/audit/export", middleware.RequireRole("owner", "admin"), auditHandler.Export)
			protected.GET("/compliance/grants", middleware.RequireRole("owner"), complianceGrantHandler.List)
			protected.POST("/compliance/grants", middleware.RequireRole("owner"), middleware.RateLimitWindow(10, time.Minute, middleware.TenantRateKey), complianceGrantHandler.Create)
			protected.POST("/compliance/grants/:id/revoke", middleware.RequireRole("owner"), complianceGrantHandler.Revoke)
			protected.GET("/mail/health", middleware.RequireRole("owner", "admin"), deliveryHandler.Health)
			protected.GET("/mail/queue", middleware.RequireRole("owner", "admin"), middleware.RateLimitWindow(5, time.Minute, middleware.TenantRateKey), deliveryHandler.QueueForTenant)
			marketingProtected.GET("/marketing/campaigns/:campaign_id/preview", middleware.RequireRole("owner", "admin"), marketingHandler.PreviewCampaign)
			marketingProtected.GET("/marketing/campaigns/:campaign_id/report", middleware.RequireRole("owner", "admin"), marketingHandler.CampaignReport)
			protected.GET("/notifications", notificationHandler.List)
			aiProtected.POST("/ai/consent", middleware.RequireRole("owner", "admin"), middleware.RateLimitWindow(10, time.Minute, middleware.TenantRateKey), aiConfiguration.Consent)
			aiProtected.GET("/ai/budget", middleware.RequireRole("owner", "admin"), aiConfiguration.TenantBudgetGet)
			aiProtected.GET("/ai/configuration", middleware.RequireRole("owner", "admin"), aiConfiguration.Get)
			aiProtected.PUT("/ai/configuration", middleware.RequireRole("owner", "admin"), aiConfiguration.Put)
			aiProtected.GET("/ai/usage", middleware.RequireRole("owner", "admin"), aiConfiguration.Usage)
			marketingProtected.GET("/marketing/channels", middleware.RequireRole("owner", "admin"), marketingHandler.Channels)
			marketingProtected.GET("/marketing/templates", middleware.RequireRole("owner", "admin"), marketingHandler.Templates)
			marketingProtected.POST("/marketing/templates", middleware.RequireRole("owner", "admin"), marketingHandler.CreateTemplate)
			marketingProtected.GET("/marketing/lists", middleware.RequireRole("owner", "admin"), marketingHandler.Lists)
			marketingProtected.POST("/marketing/lists", middleware.RequireRole("owner", "admin"), marketingHandler.CreateList)
			marketingProtected.GET("/marketing/lists/:list_id/contacts", middleware.RequireRole("owner", "admin"), marketingHandler.Contacts)
			marketingProtected.POST("/marketing/lists/:list_id/contacts", middleware.RequireRole("owner", "admin"), marketingHandler.ImportContacts)
			marketingProtected.GET("/marketing/campaigns", middleware.RequireRole("owner", "admin"), marketingHandler.Campaigns)
			marketingProtected.POST("/marketing/campaigns", middleware.RequireRole("owner", "admin"), marketingHandler.CreateCampaign)
			marketingProtected.POST("/marketing/campaigns/:campaign_id/confirm", middleware.RequireRole("owner", "admin"), marketingHandler.ConfirmCampaign)
			marketingProtected.PATCH("/marketing/campaigns/:campaign_id", middleware.RequireRole("owner", "admin"), marketingHandler.ChangeCampaign)
			marketingProtected.GET("/marketing/campaigns/:campaign_id/recipients", middleware.RequireRole("owner", "admin"), marketingHandler.Recipients)
			marketingProtected.GET("/marketing/suppressions", middleware.RequireRole("owner", "admin"), marketingSuppressionHandler.List)
			marketingProtected.POST("/marketing/suppressions", middleware.RequireRole("owner", "admin"), marketingSuppressionHandler.Add)
			marketingProtected.DELETE("/marketing/suppressions", middleware.RequireRole("owner", "admin"), marketingSuppressionHandler.Remove)

			// Archive / legal hold
			protected.GET("/archive", archiveHandler.List)
			protected.GET("/archive/search", middleware.RequireRole("owner", "admin"), archiveContent.Search)
			protected.POST("/archive/:id/restore", middleware.RequireRole("owner", "admin"), archiveContent.Restore)
			protected.GET("/archive/:id/attachments/:attachment", middleware.RequireRole("owner", "admin"), archiveContent.Attachment)
			protected.GET("/archive/:id/content", middleware.RequireRole("owner", "admin"), archiveContent.Content)
			protected.GET("/archive/:id/export", middleware.RequireRole("owner", "admin"), archiveContent.Export)
			protected.GET("/archive/evidence/:id", archiveEvidence.Download)
			protected.GET("/archive/retention", middleware.RequireRole("owner", "admin"), archiveContent.RetentionStatus)
			protected.DELETE("/archive/retention", middleware.RequireRole("owner", "admin"), archiveContent.RetentionDisable)
			protected.POST("/archive/retention/preview", middleware.RequireRole("owner", "admin"), archiveContent.RetentionPreview)
			protected.POST("/archive/retention/confirm", middleware.RequireRole("owner", "admin"), archiveContent.RetentionConfirm)
			protected.GET("/support/tickets", supportHandler.List)
			protected.POST("/support/tickets", supportHandler.Create)
			protected.GET("/support/tickets/:ticket_id", supportHandler.Get)
			protected.POST("/support/tickets/:ticket_id/messages", supportHandler.Reply)
			protected.PATCH("/support/tickets/:ticket_id/status", supportHandler.Status)
			protected.GET("/support/attachments/:attachment_id", supportHandler.Attachment)
			protected.GET("/support/announcements", supportHandler.Announcements)
			handlers.RegisterDNSAuthorityRoutes(protected, &handlers.DNSAuthorityHandler{App: opts.AppPool, Agent: opts.DNSAuthorityAgent, Reconcile: opts.Reconcile})
			protected.GET("/support/help", supportHandler.Help)
			protected.GET("/domains/:id/transport-security", middleware.RequireRole("owner", "admin"), transportHandler.Get)
			protected.PUT("/domains/:id/transport-security", middleware.RequireRole("owner", "admin"), transportHandler.Publish)
			protected.DELETE("/domains/:id/transport-security", middleware.RequireRole("owner", "admin"), transportHandler.Disable)
			protected.POST("/domains/:id/transport-security/observe", middleware.RequireRole("owner", "admin"), transportHandler.Observe)
			protected.GET("/domains/:id/transport-security/reports", middleware.RequireRole("owner", "admin"), transportHandler.Reports)
			protected.POST("/support/diagnostics", middleware.RequireRole("owner", "admin"), supportHandler.Diagnostics)

			protected.POST("/compliance/recalls", middleware.RequireRole("owner", "admin"), recallHandler.Create)
			protected.GET("/compliance/recalls", middleware.RequireRole("owner", "admin"), recallHandler.List)
			protected.GET("/compliance/recalls/:id", middleware.RequireRole("owner", "admin"), recallHandler.Get)
			handlers.RegisterRecallProductRoutes(protected, recallHandler)
			protected.POST("/archive/:id/hold", middleware.RequireRole("owner", "admin"), archiveHandler.SetHold)
			protected.POST("/archive/:id/release", middleware.RequireRole("owner", "admin"), archiveHandler.ClearHold)
			protected.DELETE("/archive/:id", middleware.RequireRole("owner", "admin"), archiveHandler.Delete)

		}
	}

	// The legacy Mail-in-a-Box UI calls /admin/* directly, outside /api/v1.
	if authStore != nil && platformQueries != nil {
		legacyRoot := engine.Group("/admin")
		{
			legacyRoot.GET("/system/status", legacyHandler.Status)
			legacyRoot.GET("/system/version", legacyHandler.VersionInfo)
			legacyRoot.GET("/mail/users", legacyHandler.MailUsers)
			legacyRoot.GET("/mail/domains", legacyHandler.MailDomains)
			legacyRoot.GET("/mail/aliases", legacyHandler.MailAliases)
			legacyRoot.GET("/dns/zones", legacyHandler.DNSZones)
			legacyRoot.POST("/mail/users/add", legacyHandler.AddMailUser)
			legacyRoot.POST("/mail/aliases/add", legacyHandler.AddMailAlias)
			legacyRoot.POST("/mail/users/remove", legacyHandler.RemoveMailUser)
			legacyRoot.POST("/mail/users/password", legacyHandler.SetMailUserPassword)
			legacyRoot.POST("/mail/aliases/remove", legacyHandler.RemoveMailAlias)
			legacyRoot.GET("/ssl/status", legacyHandler.SSLStatus)
			legacyRoot.GET("/system/updates", legacyHandler.Updates)
			legacyRoot.GET("/system/backup/status", legacyHandler.BackupStatus)
			legacyRoot.GET("/web/domains", legacyHandler.WebDomains)
			legacyRoot.GET("/mfa/status", legacyHandler.MFAStatus)
			legacyRoot.GET("/system/latest-upstream-version", legacyHandler.LatestVersion)
			legacyRoot.GET("/system/privacy", legacyHandler.Privacy)
			legacyRoot.GET("/dns/custom", legacyHandler.EmptyList)
			legacyRoot.GET("/mail/users/privileges", legacyHandler.EmptyList)
			legacyRoot.POST("/system/reboot", legacyHandler.Unsupported)
			legacyRoot.POST("/system/update-packages", legacyHandler.Unsupported)
			legacyRoot.POST("/ssl/install", legacyHandler.Unsupported)
			legacyRoot.POST("/ssl/provision", legacyHandler.Unsupported)
			legacyRoot.POST("/web/update", legacyHandler.Unsupported)
			legacyRoot.POST("/dns/update", legacyHandler.Unsupported)
			legacyRoot.POST("/mail/users/privileges/add", legacyHandler.Unsupported)
			legacyRoot.GET("/dns/zonefile/:zone", legacyHandler.ZoneFile)
		}
	}

	// Single-Page Application Fallback
	engine.NoRoute(func(c *gin.Context) {
		if strings.HasPrefix(c.Request.URL.Path, "/dashboard/") ||
			strings.HasPrefix(c.Request.URL.Path, "/api/") || strings.HasPrefix(c.Request.URL.Path, "/admin/") ||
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
		var dbErr error
		if opts.SQLiteStore != nil {
			dbErr = pingSQLite(ctx, opts.SQLiteStore)
		} else {
			dbErr = ping(ctx, opts.AppPool)
		}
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

func pingSQLite(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return errors.New("sqlite database is not configured")
	}
	if err := db.PingContext(ctx); err != nil {
		return err
	}
	return sqlitedb.AssertPragmas(ctx, db)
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
