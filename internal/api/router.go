// Package api wires the HTTP surface of urMail.
package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.uber.org/zap"

	"github.com/bushixiucai/urmail/internal/agent"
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
	"github.com/bushixiucai/urmail/internal/platform/pluginsecret"
	"github.com/bushixiucai/urmail/internal/rendercache"
	"github.com/bushixiucai/urmail/internal/services/identity/org"
	"github.com/bushixiucai/urmail/internal/services/integration/approval"
	"github.com/bushixiucai/urmail/internal/services/integration/mcptools"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/integration/remote"
	"github.com/bushixiucai/urmail/internal/services/workspace/davsource"
	syncengine "github.com/bushixiucai/urmail/internal/services/workspace/sync/engine"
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
	MarketingAppPool      *db.Pool
	MarketingPlatformPool *db.Pool
	// SyncEngine 是 M5 可写来源同步引擎（urmaild 构造；为空时链路 API 返回 503、sync 块省略）。
	SyncEngine *syncengine.Engine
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
	SMTPAddr       string
	SieveActivator handlers.SieveActivator
	StorageRoot    string
	MetricsToken   string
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
	// ApprovalStore backs generic plugin approval channels and Push MFA.
	ApprovalStore *approval.Store
	// AgentSocket is the root agent unix socket path.
	AgentSocket string
	// PublicIPv4 and PublicIPv6 are the host public addresses used for web DNS generation/checks.
	PublicIPv4         string
	PublicIPv6         string
	GrafanaHostname    string
	CORSAllowedOrigins []string
	// PluginInternalSecret is URMAIL_PLUGIN_INTERNAL_SECRET: signs urp_host.
	// tokens, theme previews and the plugin config pepper fallback. It is NOT
	// presented to the plugin host (see PluginHookSecret).
	PluginInternalSecret string
	// PluginHookSecret authenticates core -> plugin-host /_internal/* requests
	// (hooks, filters, calls). Empty falls back to the environment
	// (URMAIL_PLUGIN_HOOK_SECRET, then URMAIL_PLUGIN_INTERNAL_SECRET).
	PluginHookSecret string
	// PluginRemote 是远程 Provider 运行时（M3）；nil 时远程服务管理接口返回 503。
	PluginRemote *remote.Service
	// MCPConfirmations 是 MCP 破坏性工具调用的成员确认存储（M3）；nil 时确认接口返回 503。
	MCPConfirmations *mcptools.ConfirmStore
	// PluginHostControlSecret authenticates core -> plugin-host control calls
	// (/_internal/call, /_internal/actions, /_internal/events, /_internal/lifecycle).
	// Empty falls back to the environment (URMAIL_PLUGIN_HOST_CONTROL_SECRET,
	// then URMAIL_PLUGIN_INTERNAL_SECRET). The milters never receive it.
	PluginHostControlSecret string
}

// pluginHostSecret returns the secret core callers present to the plugin host.
// It resolves through pluginsecret so it always agrees with the host's own
// fallback rules; opts.PluginInternalSecret is only a last resort for embedders
// that never set the environment.
func pluginHostSecret(opts Options) string {
	if v := strings.TrimSpace(opts.PluginHookSecret); v != "" {
		return v
	}
	if v := pluginsecret.Hook(os.Getenv, nil); v != "" {
		return v
	}
	return strings.TrimSpace(opts.PluginInternalSecret)
}

// pluginHostControlSecret returns the secret core callers present to the plugin
// host's control endpoints (/_internal/call etc.). It is a different secret
// from pluginHostSecret, which is the milter-shared HOOK secret the host refuses
// on those endpoints. Resolution goes through pluginsecret so it agrees with the
// host's own fallback to URMAIL_PLUGIN_INTERNAL_SECRET.
func pluginHostControlSecret(opts Options) string {
	if v := strings.TrimSpace(opts.PluginHostControlSecret); v != "" {
		return v
	}
	if v := pluginsecret.HostControl(os.Getenv, nil); v != "" {
		return v
	}
	return strings.TrimSpace(opts.PluginInternalSecret)
}

// workloadPoolDefaults keeps existing embedders working while production supplies
// explicit capacity-isolated pools.
func workloadPoolDefaults(opts Options) Options {
	if opts.MarketingAppPool == nil {
		opts.MarketingAppPool = opts.AppPool
	}
	if opts.MarketingPlatformPool == nil {
		opts.MarketingPlatformPool = opts.PlatformPool
	}
	return opts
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

	var workspaceAccess plugin.WorkspaceAccessStore
	if opts.PlatformPool != nil && opts.PlatformPool.Pool != nil {
		workspaceAccess = plugin.NewPGWorkspaceAccessStore(opts.PlatformPool.Pool)
	}

	themeBootstrapHandler := &handlers.ThemeBootstrapHandler{
		PlatformPool: opts.PlatformPool,
		AppName:      opts.AppName,
		PrimaryHost:  opts.MyHostname,
	}
	pluginRuntimeBootstrapHandler := &handlers.PluginRuntimeBootstrapHandler{
		PlatformPool:      opts.PlatformPool,
		AccessStore:       workspaceAccess,
		PluginHostBaseURL: os.Getenv("URMAIL_PLUGIN_HOST_URL"),
	}
	engine.GET("/_plugin-sdk/ui-base.css", handlers.GetPluginSDKUIBaseCSS)
	engine.GET("/_plugin-sdk/plugin-ui-sdk.js", handlers.GetPluginSDKUIJS)

	extAssetsHandler := &handlers.ExtAssetsHandler{PlatformPool: opts.PlatformPool, CoreVersion: opts.Version}
	// URL contract: /_ext/plugins/:id/:version/:digest/*filepath, digest = first 16 hex of the package digest.
	engine.GET("/_ext/plugins/:plugin_id/:version/:digest/*filepath", extAssetsHandler.GetPluginAsset)

	appearanceHandler := &handlers.AppearanceHandler{
		PlatformPool:   opts.PlatformPool,
		StepUpVerifier: handlers.NewLocalStepUpVerifier(),
	}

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

	adminAccessStore := middleware.NewPGAdminAccessStore(opts.PlatformPool)
	authHandler := handlers.NewAuthHandler(authStore)
	authHandler.AdminStore = adminAccessStore
	authHandler.PlatformPool = opts.PlatformPool
	authHandler.Secrets = opts.Secrets
	authHandler.PanelDomain = opts.PrimaryDomain
	authHandler.Issuer = opts.AppName
	approvalStore := opts.ApprovalStore
	if approvalStore == nil && opts.PlatformPool != nil {
		approvalStore = &approval.Store{
			PlatformPool: opts.PlatformPool,
		}
	}
	authHandler.Approval = approvalStore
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
		AppPool:     opts.AppPool,
		Secrets:     opts.Secrets,
		AgentSocket: opts.AgentSocket,
		Reconcile:   opts.Reconcile,
		PrimaryHost: opts.MyHostname,
		AdminEmail:  adminEmail,
	}
	caddySitesHandler := &handlers.CaddySitesHandler{
		Store:           appQueries,
		AppPool:         opts.AppPool,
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
	mailboxHandler.PlatformPool = opts.PlatformPool
	aliasHandler := handlers.NewAliasHandler(appQueries, opts.Reconcile)
	transportHandler := handlers.NewTransportSecurityHandler(opts.PlatformPool, opts.AppPool, opts.MyHostname, opts.Reconcile)
	engine.GET("/.well-known/mta-sts.txt", transportHandler.Policy)
	engine.POST("/api/v1/tls-reports/:fqdn", middleware.RateLimitWindow(30, time.Minute, func(c *gin.Context) (string, bool) { return c.ClientIP() + "/" + c.Param("fqdn"), true }), transportHandler.Intake)
	supportHandler := &handlers.SupportHandler{Store: appQueries, Platform: platformQueries, PlatformPool: opts.PlatformPool, DiagnosticKey: []byte(opts.QuoteHMACKey)}
	recallHandler := &handlers.RecallHandler{AppPool: opts.AppPool, Store: appQueries, Platform: platformQueries, Expunger: opts.Recall}
	auditHandler := handlers.NewAuditHandler(appQueries)
	complianceGrantHandler := &handlers.ComplianceGrantHandler{Store: appQueries}
	brandingHandler := handlers.NewBrandingHandler(platformQueries)
	brandingHandler.Pool = opts.PlatformPool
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
	mailboxBridge := &handlers.MailboxBridgeHandler{Pool: opts.PlatformPool, Key: bridgeKey, Sieve: opts.SieveActivator}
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
	pluginUI := engine.Group("/_plugin-ui", middleware.RequireMailboxAuth(mailboxSessionLookup, webmailVault))
	pluginUI.GET("/:plugin_id", pluginRuntimeBootstrapHandler.ProxyPluginUI)
	pluginUI.GET("/:plugin_id/*path", pluginRuntimeBootstrapHandler.ProxyPluginUI)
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
	pluginHookSecret := pluginHostSecret(opts)
	composeHookInvoker := handlers.NewHTTPPluginHookInvoker(os.Getenv("URMAIL_PLUGIN_HOST_URL"), pluginHookSecret)
	if opts.PlatformPool != nil && opts.PlatformPool.Pool != nil {
		// Cold-start hole: without this the compose stage only learns it must
		// fail closed after one successful host response. Read the protected
		// stages from the database at start-up and every 60s so an unreachable
		// host defers the send from the very first request. The loop lives for
		// the process lifetime.
		handlers.StartStagePolicyRefresh(context.Background(), composeHookInvoker, &handlers.PGStagePolicySource{Pool: opts.PlatformPool})
	}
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
		Pool:                opts.PlatformPool,
		ConversationPool:    opts.AppPool,
		ConversationFilters: &handlers.ConversationFilters{},
		MaySend:             handlers.MailAllowed(platformQueries),
		RenderKey:           opts.WebmailRenderKey,
		RenderCache:         rendercache.New(),
		HookInvoker:         composeHookInvoker,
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
	contactsHandler := handlers.MailboxContactsHandler{Pool: opts.PlatformPool, Service: appcollab.Service{Q: platformQueries}, GroupStore: platformQueries, Groups: platformQueries}
	calendarHandler := handlers.MailboxCalendarHandler{Native: mailboxNative, Pool: opts.PlatformPool, Service: appcollab.Service{Q: platformQueries}, Submitter: mailboxNative.Submitter, Vault: webmailVault, MaySend: mailboxNative.MaySend}
	calendarHandler.Sched = newSyncSchedService(opts, mailboxNative) // M5-T2b：调度确认与单一发送方（nil = 沿用既有行为）
	bindSyncEngineGate(opts.SyncEngine, calendarHandler.Sched)       // M5-T2：引擎推送前后经调度闸裁决
	deliveryHandler := &handlers.DeliveryHandler{Store: appQueries, Platform: platformQueries, Queue: opts.Queue, AgentSocket: opts.AgentSocket, Stream: opts.TelemetryStream}

	engine.GET("/internal/metrics", middleware.MetricsAccess(opts.MetricsToken), gin.WrapH(promhttp.Handler()))
	// DAV-001 CardDAV adapter. It authenticates mailbox Bearer sessions
	// itself (same lookup as RequireMailboxAuth) and needs the WebDAV methods
	// PROPFIND/REPORT, which gin's Any() does not cover.
	davSources := davsource.Service{Pool: opts.PlatformPool, Secrets: opts.Secrets, Client: davsource.NewClient(), Provider: plugin.ProviderClient{
		BaseURL: os.Getenv("URMAIL_PLUGIN_HOST_URL"), ControlSecret: pluginHostControlSecret(opts),
	}}
	reconcileDAV := handlers.ReconcileDAVGrants(davSources)
	protocolAuth := mailboxNative.ProtocolAuth()
	if platformQueries != nil && protocolEnabled(opts.CardDAVEnabled) {
		carddavServer := &carddav.Handler{Service: appcollab.Service{Q: platformQueries}, Sessions: nativeStore, Prefix: "/api/v1/carddav"}
		engine.Any("/.well-known/carddav", gin.WrapH(carddavServer))
		v1Any := func(method, path string) {
			engine.Handle(method, path, protocolAuth, reconcileDAV, gin.WrapH(carddavServer))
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
			engine.Handle(method, "/caldav/*path", protocolAuth, reconcileDAV, serveCalendar)
			engine.Handle(method, "/api/v1/caldav/*path", protocolAuth, reconcileDAV, serveCalendar)
		}
	}
	easProtocolAuth := mailboxNative.EASProtocolAuth()
	engine.OPTIONS("/Microsoft-Server-ActiveSync", easProtocolAuth, mailboxNative.EASOptions)
	engine.POST("/Microsoft-Server-ActiveSync", easProtocolAuth, reconcileDAV, mailboxNative.EASCommand)
	engine.OPTIONS("/api/v1/eas", easProtocolAuth, mailboxNative.EASOptions)
	engine.POST("/api/v1/eas", easProtocolAuth, reconcileDAV, mailboxNative.EASCommand)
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
		mailboxAuthed.Use(middleware.RequireMailboxAuth(mailboxSessionLookup, webmailVault), middleware.RequireCSRF(), reconcileDAV)
		syncHandler := &handlers.WorkspaceSyncHandler{Engine: opts.SyncEngine, Pool: opts.PlatformPool, Auth: mailboxNative.Auth}
		workspacePlatformHandler := &handlers.WorkspacePlatformHandler{
			PlatformPool: opts.PlatformPool,
			Native:       mailboxNative,
			Provider:     davSources.Provider,
			Sync:         syncHandler,
		}
		workspaceMember := v1.Group("")
		workspaceMember.Use(middleware.RequireMailboxAuth(mailboxSessionLookup, webmailVault), middleware.RequireCSRF(), reconcileDAV)
		workspacePlatformHandler.RegisterMemberRoutes(workspaceMember)
		workspacePlatformHandler.RegisterMailSourceRoutes(mailboxAuthed)
		workspacePlatformHandler.RegisterDAVSourceRoutes(workspaceMember, davSources)
		// M5-T4: 日历 / 联系人 30 天回收站（列出 / 恢复 / 永久删除 / 清空）。
		handlers.RegisterTrashRoutes(workspaceMember, &handlers.WorkspaceTrashHandler{PlatformPool: opts.PlatformPool})
		// M5-T2: 可写来源链路（PATCH sync / run / pause / resume / issues / undo）。
		handlers.RegisterSyncRoutes(workspaceMember, nil, syncHandler)
		workspaceAIHandler := &handlers.WorkspaceAIHandler{Platform: workspacePlatformHandler}
		workspaceAIHandler.RegisterMemberRoutes(workspaceMember)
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
			pluginConfigPepper := firstNonEmptyEnv("URMAIL_PLUGIN_CONFIG_PEPPER", "URMAIL_API_KEY_PEPPER", "URMAIL_PRINCIPAL_SECRET")
			if pluginConfigPepper == "" {
				pluginConfigPepper = firstNonEmptyEnv("URMAIL_PLUGIN_INTERNAL_SECRET")
				if pluginConfigPepper == "" {
					pluginConfigPepper = opts.PluginInternalSecret
				}
			}
			mailboxConnectedApps := &handlers.MailboxConnectedAppsHandler{
				AppPool:      opts.AppPool,
				PlatformPool: opts.PlatformPool,
				Secrets:      opts.Secrets,
				ConfigPepper: pluginConfigPepper,

				PluginHostBaseURL: os.Getenv("URMAIL_PLUGIN_HOST_URL"),
				// Bind-info goes through /_internal/call: CONTROL secret.
				InternalSecret: pluginHostControlSecret(opts),
			}
			mailboxAuthed.GET("/connected-apps", mailboxConnectedApps.ListConnectedApps)
			mailboxAuthed.POST("/connected-apps/:plugin_id/bind-token", mailboxConnectedApps.CreateBindToken)
			mailboxAuthed.DELETE("/connected-apps/links/:id", mailboxConnectedApps.RevokeLink)
			// WEBMAIL-005 signature, display name, preferences, identities.
			mailboxAuthed.GET("/settings", mailboxNative.GetSettings)
			mailboxAuthed.PUT("/settings", mailboxNative.PutSettings)
			mailboxAuthed.GET("/identities", mailboxNative.ListIdentities)
			// WEBMAIL-006 server-authoritative quota visibility.
			mailboxAuthed.GET("/quota", mailboxNative.GetQuota)
			// WEBMAIL-006 user self-service managed-sieve rules.
			mailboxAuthed.GET("/rules", mailboxNative.GetRules)

			var orgSvc *org.Service
			if opts.PlatformPool != nil && opts.PlatformPool.Pool != nil {
				orgSvc, _ = org.NewService(org.NewPGStore(opts.PlatformPool.Pool))
			}
			orgDirectoryHandler := &handlers.OrgDirectoryHandler{Service: orgSvc}
			orgDirectoryHandler.RegisterMailboxRoutes(mailboxAuthed)
			workspacePlatformHandler.Directory = orgSvc

			workspaceAppsHandler := &handlers.WorkspaceAppsHandler{PlatformPool: opts.PlatformPool}
			workspaceAppsHandler.RegisterMailboxRoutes(mailboxAuthed)

			workspacePluginsHandler := &handlers.WorkspacePluginsHandler{PlatformPool: opts.PlatformPool}
			workspacePluginsHandler.RegisterMailboxRoutes(mailboxAuthed)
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
			mailboxPluginsHandler := &handlers.MailboxPluginsHandler{
				PlatformPool: opts.PlatformPool,
				AccessStore:  workspaceAccess,
			}
			mailboxAuthed.GET("/plugins", mailboxPluginsHandler.ListActive)
			mailboxAuthed.GET("/plugins/active", mailboxPluginsHandler.ListActive)
			mailboxAuthed.GET("/plugins/:plugin_id/i18n/:locale", mailboxPluginsHandler.GetPluginI18n)
			// 邮件管线（M4）：应用规则扩展 / 规则 CRUD / 撰写模板。
			(&handlers.MailboxPipelineHandler{PlatformPool: opts.PlatformPool, HostURL: os.Getenv("URMAIL_PLUGIN_HOST_URL"), ControlSecret: pluginHostControlSecret(opts)}).RegisterMailboxRoutes(mailboxAuthed)
			(&handlers.MCPToolConfirmHandler{Store: opts.MCPConfirmations, Audit: handlers.MCPToolAuditFunc(opts.PlatformPool)}).RegisterMailboxRoutes(mailboxAuthed) // MCP 破坏性工具确认（M3）
			mailboxAuthed.GET("/theme/bootstrap", themeBootstrapHandler.GetMailboxBootstrap)
			mailboxAppearancePrefsHandler := &handlers.MailboxAppearancePrefsHandler{
				PlatformPool: opts.PlatformPool,
			}
			mailboxAuthed.GET("/preferences/appearance", mailboxAppearancePrefsHandler.Get)
			mailboxAuthed.PUT("/preferences/appearance", mailboxAppearancePrefsHandler.Put)
			mailboxAuthed.PATCH("/preferences/appearance", mailboxAppearancePrefsHandler.Patch)
			// The bridge retains authorized application RPC, including OAuth callbacks.
			mailboxPluginBridge := &handlers.MailboxPluginBridgeHandler{
				PlatformPool:      opts.PlatformPool,
				AccessStore:       workspaceAccess,
				PluginHostBaseURL: os.Getenv("URMAIL_PLUGIN_HOST_URL"),
				InternalSecret:    pluginHostControlSecret(opts),
			}
			mailboxAuthed.Any("/plugins/:plugin_id/rpc/*path", mailboxPluginBridge.HandlePluginRPC)
			// Host Bridge data.query / data.write: member-delegated access for iframe apps (M2-C).
			(&handlers.WorkspaceBridgeHandler{PlatformPool: opts.PlatformPool}).RegisterRoutes(mailboxAuthed)
			// 声明式应用（local.*）的成员数据面：views / query / actions（M2-B）。
			(&handlers.DeclarativeRuntimeHandler{PlatformPool: opts.PlatformPool}).RegisterRoutes(mailboxAuthed)
			mailboxAuthed.Any("/capabilities/:capability/*path", mailboxPluginBridge.HandleCapabilityRPC)
			handlers.RegisterCalendarReminderRoutes(mailboxAuthed, calendarHandler)
			handlers.RegisterCalendarIncomingRoutes(mailboxAuthed, calendarHandler)
			handlers.RegisterCalendarSyncRoutes(mailboxAuthed, workspaceMember, calendarHandler) // M5-T2b：sync-preview / batch / resend / local-note
			mailboxAuthed.GET("/calendars", calendarHandler.ListCalendars)
			mailboxAuthed.POST("/calendars", calendarHandler.CreateCalendar)
			mailboxAuthed.PUT("/calendars/:id", calendarHandler.UpdateCalendar)
			mailboxAuthed.DELETE("/calendars/:id", calendarHandler.DeleteCalendar)
			mailboxAuthed.GET("/calendars/events", calendarHandler.ListEvents)
			mailboxAuthed.POST("/calendars/events", calendarHandler.CreateEvent)
			mailboxAuthed.POST("/calendars/events/:id/invitations", calendarHandler.SendInvitations)
			mailboxAuthed.POST("/calendars/events/:id/reply", calendarHandler.IngestReply)
			mailboxAuthed.POST("/calendars/events/:id/rsvp", calendarHandler.RSVPEvent)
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
		v1.GET("/themes/public/login-skin", themeBootstrapHandler.GetPublicLoginSkin)
		v1.GET("/appearance/assets/:sha256", appearanceHandler.GetAsset)
		v1.GET("/i18n/:locale", i18nCatalog(opts))
		i18nDomainHandler := &handlers.I18nDomainHandler{
			PlatformPool: opts.PlatformPool,
			Messages:     opts.Messages,
			AuthSessionChecker: func(c *gin.Context) bool {
				return middleware.TryResolveAnySession(c, authStore, mailboxSessionLookup)
			},
		}
		v1.GET("/i18n/core/:locale", i18nDomainHandler.GetCoreI18n)
		v1.GET("/i18n/plugins/:plugin_id/:locale", i18nDomainHandler.GetPluginI18n)
		v1.GET("/oauth/plugin/:plugin_id/callback", handlers.HandleGenericPluginOAuthCallback)

		// Cold-start setup & unified auth
		setupBootstrapHandler := &handlers.SetupBootstrapHandler{
			Store:      &handlers.PGSetupBootstrapStore{Pool: opts.PlatformPool},
			Secrets:    opts.Secrets,
			SetupToken: os.Getenv("URMAIL_SETUP_TOKEN"),
		}
		setupBootstrapHandler.RegisterRoutes(v1)

		authPolicySecret := pluginHostSecret(opts)
		authPolicyHook := &handlers.AuthPolicyHookHandler{
			PluginHostBaseURL: os.Getenv("URMAIL_PLUGIN_HOST_URL"),
			InternalSecret:    authPolicySecret,
			AdminBypassToken:  os.Getenv("URMAIL_ADMIN_BYPASS_TOKEN"),
			SuperAdmins:       newSuperAdminChecker(opts.PlatformPool),
		}

		unifiedAuthHandler := &handlers.UnifiedAuthHandler{
			PlatformPool: opts.PlatformPool,
			Auth:         authHandler,
			Mailbox:      mailboxNative,
			AdminStore:   adminAccessStore,
			AuthPolicy:   authPolicyHook,
			Secrets:      opts.Secrets,
		}
		authHandler.Mailbox = mailboxNative

		// Public Auth
		authGroup := v1.Group("/auth")
		// b7（pm-fe-b7-recover-existing-implementation-1）: per-route 拆分——login/check/mfa-verify
		// 在 slice 模式放行（SQLiteAuthStore 已接；fail-closed 语义在 handler/中间件内）；
		// 未迁移认证面在 userLevelGated 保持 503 fail-closed。PG 模式行为零改动。
		{
			authGroup.POST("/login", middleware.RateLimitWindow(20, time.Minute, func(c *gin.Context) (string, bool) { return c.ClientIP(), true }), authHandler.Login)
			authGroup.POST("/unified-login", middleware.RateLimitWindow(20, time.Minute, func(c *gin.Context) (string, bool) { return c.ClientIP(), true }), unifiedAuthHandler.UnifiedLogin)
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
			authGroup.GET("/me", authHandler.Me)
		}

		enforceConsoleMFA := strings.EqualFold(strings.TrimSpace(os.Getenv("URMAIL_ENFORCE_CONSOLE_MFA")), "true") || strings.TrimSpace(os.Getenv("URMAIL_ENFORCE_CONSOLE_MFA")) == "1"

		// Platform administration. These routes deliberately run outside
		// RequireTenantTx: the platform role is cross-tenant by design.
		if authStore != nil && platformQueries != nil {
			// Operator telemetry sits behind monitoring:read permission.
			metrics := engine.Group("")
			metrics.Use(middleware.RequireAuth(authStore))
			metrics.Use(middleware.AttachAdminAccess(adminAccessStore))
			metrics.Use(middleware.RequireConsoleMFA(enforceConsoleMFA, nil))
			metrics.Use(middleware.RequirePermission(rbac.PermMonitoringRead))
			metrics.GET("/metrics", gin.WrapH(promhttp.Handler()))

			// Multi-admin management & granular RBAC routes.
			adminHandler := handlers.NewAdminsHandler(opts.PlatformPool)
			admins := v1.Group("/admins")
			admins.Use(middleware.AuditPlatform(opts.Audit, opts.Logger))
			admins.Use(middleware.RequireAuth(authStore))
			admins.Use(middleware.AttachAdminAccess(adminAccessStore))
			admins.Use(middleware.RequireConsoleMFA(enforceConsoleMFA, nil))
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

			var orgConsoleSvc *org.Service
			if opts.PlatformPool != nil && opts.PlatformPool.Pool != nil {
				orgConsoleSvc, _ = org.NewService(org.NewPGStore(opts.PlatformPool.Pool))
			}
			orgConsoleHandler := &handlers.OrgDirectoryHandler{Service: orgConsoleSvc}
			orgConsoleGroup := v1.Group("")
			orgConsoleGroup.Use(middleware.AuditPlatform(opts.Audit, opts.Logger))
			orgConsoleGroup.Use(middleware.RequireAuth(authStore))
			orgConsoleGroup.Use(middleware.AttachAdminAccess(adminAccessStore))
			orgConsoleGroup.Use(middleware.RequireConsoleMFA(enforceConsoleMFA, nil))
			orgConsoleGroup.Use(middleware.RequireCSRF())
			orgConsoleHandler.RegisterConsoleRoutes(orgConsoleGroup)
			workspacePluginsConsoleHandler := &handlers.WorkspacePluginsHandler{PlatformPool: opts.PlatformPool}
			workspacePluginsConsoleHandler.RegisterConsoleRoutes(orgConsoleGroup)
			(&handlers.PluginServiceGrantsHandler{PlatformPool: opts.PlatformPool}).RegisterConsoleRoutes(orgConsoleGroup)                                                                                        // 应用服务主体授权（M1-B）
			(&handlers.PluginRuntimeStatsHandler{PlatformPool: opts.PlatformPool}).RegisterConsoleRoutes(orgConsoleGroup)                                                                                         // 应用运行状态只读视图（M1-D）
			(&handlers.PluginCollectionsAdminHandler{PlatformPool: opts.PlatformPool}).RegisterConsoleRoutes(orgConsoleGroup)                                                                                     // 集合清单 / 配额 / 显式清除（M1-E）
			(&handlers.PluginPipelineHandler{PlatformPool: opts.PlatformPool, HostURL: os.Getenv("URMAIL_PLUGIN_HOST_URL"), ControlSecret: pluginHostControlSecret(opts)}).RegisterConsoleRoutes(orgConsoleGroup) // 邮件管线（M4）
			(&handlers.PluginRemoteHandler{Remote: opts.PluginRemote, PlatformPool: opts.PlatformPool}).RegisterConsoleRoutes(orgConsoleGroup)                                                                    // 远程服务（M3）
			orgConsoleGroup.GET("/workspace/notification-policy",
				middleware.RequirePermission(rbac.PermPluginsRead), workspacePlatformHandler.ListNotificationPolicies)
			orgConsoleGroup.PUT("/workspace/notification-policy",
				middleware.RequirePermission(rbac.PermPluginsWrite), workspacePlatformHandler.SetNotificationPolicy)
			workspaceAIHandler.RegisterAdminRoutes(orgConsoleGroup)
			// M5-T2: 同步策略 / 链路列表 / 挂起 / 插件级暂停（超管写 + Step-Up）。
			handlers.RegisterSyncRoutes(nil, orgConsoleGroup, syncHandler)
			// M5-T4: 存量墓碑清理器状态 / 暂停 / 继续 / 中止（超管 + Step-Up）。
			(&handlers.TrashBackfillAdminHandler{PlatformPool: opts.PlatformPool}).RegisterConsoleRoutes(orgConsoleGroup)
			// M5-T2b: 解除链路调度锁（超管 + Step-Up；疑似双发须显式确认）。
			(&handlers.SyncSchedAdminHandler{PlatformPool: opts.PlatformPool, Sched: calendarHandler.Sched}).RegisterConsoleRoutes(orgConsoleGroup)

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
			userLevel.POST("/auth/bind-mailbox", unifiedAuthHandler.BindMailbox)
			userLevel.POST("/auth/logout", authHandler.Logout)

			// MFA management (any logged-in user, role-independent)
			userLevel.GET("/auth/mfa/status", authHandler.MFAStatus)
			userLevel.POST("/auth/mfa/setup", authHandler.MFASetup)
			userLevel.POST("/auth/mfa/enable", authHandler.MFAEnable)
			userLevel.POST("/auth/mfa/disable", authHandler.MFADisable)
			userLevel.POST("/auth/step-up", authHandler.StepUp)
			userLevel.POST("/auth/step-up/push/start", authHandler.PushStepUpStart)
			userLevel.GET("/auth/step-up/push/:id", authHandler.PushStepUpStatus)

			userLevel.POST("/auth/password", authHandler.ChangePassword)
			userLevel.GET("/auth/sessions", authHandler.ListSessions)
			userLevel.DELETE("/auth/sessions/:id", authHandler.RevokeSession)
		}
		// Internal gateway step-up verification only validates a short-lived token and performs no state mutation.
		v1.POST("/auth/step-up/verify", middleware.RequireAuth(authStore), authHandler.VerifyStepUp)

		// Tenant-scoped routes run inside the RLS transaction.
		// Provider reads finish before acquiring the final audited tenant transaction.
		dnsPrepared := v1.Group("")
		if opts.Audit != nil {
			dnsPrepared.Use(middleware.Audit(opts.Audit, opts.Logger))
		}
		dnsPrepared.Use(middleware.RequireAuth(authStore), middleware.AttachAdminAccess(adminAccessStore), middleware.RequireConsoleMFA(enforceConsoleMFA, nil), middleware.RequireCSRF(), middleware.RateLimitWindow(5, time.Minute, middleware.TenantRateKey), dnsPlanHandler.Preflight, middleware.RequireTenantTx(opts.AppPool, opts.Logger), middleware.RequirePermission(rbac.PermDomainsWrite))
		dnsPrepared.PUT("/domains/:id/dns/credentials", dnsPlanHandler.SaveCredential)
		dnsPrepared.POST("/domains/:id/dns/plans", dnsPlanHandler.Preview)
		dnsPrepared.POST("/domains/:id/dns/plans/:plan/reconcile", dnsPlanHandler.Reconcile)

		// Network probes own short repository transactions, not a request-long tx.
		probes := v1.Group("")
		probes.Use(middleware.RequireAuth(authStore), middleware.AttachAdminAccess(adminAccessStore), middleware.RequireConsoleMFA(enforceConsoleMFA, nil), middleware.RequireCSRF(), middleware.RateLimitWindow(5, time.Minute, middleware.TenantRateKey))
		probes.POST("/domains/:id/verify", middleware.RequirePermission(rbac.PermDomainsWrite), domainHandler.Verify)
		probes.GET("/domains/:id/dns/status", middleware.RequirePermission(rbac.PermDomainsRead, rbac.PermDomainsWrite), dnsPlanHandler.Status)
		probes.POST("/domains/:id/dns/check", middleware.RequirePermission(rbac.PermDomainsWrite), dnsPlanHandler.Check)
		probes.POST("/domains/:id/dns/discover", middleware.RequirePermission(rbac.PermDomainsWrite), dnsPlanHandler.Discover)
		probes.POST("/dns/credentials/:cred_id/match-zone", middleware.RequirePermission(rbac.PermDomainsWrite), platformDNSCredHandler.MatchZone)
		probes.GET("/system/deployment-preflight", middleware.RequirePermission(rbac.PermDomainsRead, rbac.PermSystemRead, rbac.PermSystemManage), deploymentPreflightHandler.Get)

		pluginMailInternal := &handlers.PluginMailInternalHandler{
			PlatformPool:   opts.PlatformPool,
			Dialer:         mailboxNative.Dialer,
			Submitter:      mailboxNative.Submitter,
			MaySend:        mailboxNative.MaySend,
			SelfSettings:   mailboxNative.SelfSettings,
			Secrets:        opts.Secrets,
			RenderKey:      opts.WebmailRenderKey,
			InternalSecret: opts.PluginInternalSecret,
		}
		pluginMailGroup := v1.Group("/internal/plugin-mail")
		pluginMailGroup.Use(pluginMailInternal.RequireInternalSecret())
		{
			pluginMailGroup.GET("/mailboxes/:id/folders", pluginMailInternal.ListFolders)
			pluginMailGroup.GET("/mailboxes/:id/messages", pluginMailInternal.ListMessages)
			pluginMailGroup.GET("/mailboxes/:id/messages/:uid", pluginMailInternal.GetMessage)
			pluginMailGroup.POST("/mailboxes/:id/messages/actions", pluginMailInternal.ApplyMessageActions)
			pluginMailGroup.POST("/mailboxes/:id/messages/:uid/actions", pluginMailInternal.ApplyMessageActions)
			pluginMailGroup.POST("/mailboxes/:id/messages/:uid/move", pluginMailInternal.MoveMessage)
			pluginMailGroup.GET("/mailboxes/:id/messages/:uid/attachments/:part_id", pluginMailInternal.GetAttachment)
			pluginMailGroup.GET("/mailboxes/:id/preferences", pluginMailInternal.GetMailboxPreferences)
			pluginMailGroup.PATCH("/mailboxes/:id/preferences", pluginMailInternal.UpdateMailboxPreferences)
			pluginMailGroup.GET("/mailboxes/:id/contacts", pluginMailInternal.ListRecentContacts)
			pluginMailGroup.POST("/mailboxes/:id/send", pluginMailInternal.SendMessage)
			pluginMailGroup.POST("/mailboxes/:id/messages/send", pluginMailInternal.SendMessage)
			pluginMailGroup.POST("/mailboxes/:id/app-password", pluginMailInternal.CreateAppPassword)
		}
		v1.POST("/internal/auth-policy", authPolicyHook.Handle)

		// System-managed network/agent operations (no long-held DB transaction during external I/O)
		systemProbes := v1.Group("")
		if opts.Audit != nil {
			systemProbes.Use(middleware.Audit(opts.Audit, opts.Logger))
		}
		systemProbes.Use(middleware.RequireAuth(authStore), middleware.AttachAdminAccess(adminAccessStore), middleware.RequireConsoleMFA(enforceConsoleMFA, nil), middleware.RequireCSRF())
		systemProbes.POST("/system/certificates/issue", middleware.RequirePermission(rbac.PermSystemManage), systemCertHandler.IssueCertificate)
		systemProbes.POST("/system/certificates/upload", middleware.RequirePermission(rbac.PermSystemManage), systemCertHandler.UploadCertificate)
		systemProbes.POST("/system/certificates/:id/renew", middleware.RequirePermission(rbac.PermSystemManage), systemCertHandler.RenewCertificate)
		systemProbes.POST("/system/certificates/renew-domain", middleware.RequirePermission(rbac.PermSystemManage), systemCertHandler.RenewDomainCertificate)
		systemProbes.GET("/system/caddy-sites/capabilities", middleware.RequirePermission(rbac.PermSystemRead, rbac.PermSystemManage), caddySitesHandler.Capabilities)
		systemProbes.GET("/system/caddy-sites/listening-ports", middleware.RequirePermission(rbac.PermSystemRead, rbac.PermSystemManage), caddySitesHandler.ListeningPorts)
		systemProbes.POST("/system/caddy-sites/preview", middleware.RequirePermission(rbac.PermSystemManage), caddySitesHandler.Preview)
		systemProbes.POST("/system/caddy-sites/dns-probe", middleware.RequirePermission(rbac.PermSystemManage), caddySitesHandler.DNSProbe)
		systemProbes.POST("/system/caddy-sites/:id/dns-sync", middleware.RequirePermission(rbac.PermSystemManage), caddySitesHandler.DNSSync)
		systemProbes.POST("/system/caddy-sites/:id/dns-check", middleware.RequirePermission(rbac.PermSystemManage), caddySitesHandler.DNSCheck)
		systemProbes.POST("/system/caddy-sites/:id/ssl/issue", middleware.RequirePermission(rbac.PermSystemManage), caddySitesHandler.IssueSSL)
		systemProbes.POST("/system/caddy-sites/:id/ssl/upload", middleware.RequirePermission(rbac.PermSystemManage), caddySitesHandler.UploadSSL)
		systemProbes.POST("/system/caddy-sites/:id/files/deploy-zip", middleware.RequirePermission(rbac.PermSystemManage), caddySitesHandler.DeployZip)
		systemProbes.GET("/system/caddy-sites/:id/files", middleware.RequirePermission(rbac.PermSystemRead, rbac.PermSystemManage), caddySitesHandler.ListFiles)
		systemProbes.DELETE("/system/caddy-sites/:id/files", middleware.RequirePermission(rbac.PermSystemManage), caddySitesHandler.ClearFiles)
		systemProbes.GET("/system/caddy-sites/:id/fs/list", middleware.RequirePermission(rbac.PermSystemRead, rbac.PermSystemManage), caddySitesHandler.FSList)
		systemProbes.GET("/system/caddy-sites/:id/fs/read", middleware.RequirePermission(rbac.PermSystemRead, rbac.PermSystemManage), caddySitesHandler.FSRead)
		systemProbes.GET("/system/caddy-sites/:id/fs/download", middleware.RequirePermission(rbac.PermSystemRead, rbac.PermSystemManage), caddySitesHandler.FSDownload)
		systemProbes.POST("/system/caddy-sites/:id/fs/upload", middleware.RequirePermission(rbac.PermSystemManage), caddySitesHandler.FSUpload)
		systemProbes.PUT("/system/caddy-sites/:id/fs/write", middleware.RequirePermission(rbac.PermSystemManage), caddySitesHandler.FSWrite)
		systemProbes.POST("/system/caddy-sites/:id/fs/mkdir", middleware.RequirePermission(rbac.PermSystemManage), caddySitesHandler.FSMkdir)
		systemProbes.POST("/system/caddy-sites/:id/fs/rename", middleware.RequirePermission(rbac.PermSystemManage), caddySitesHandler.FSRename)
		systemProbes.POST("/system/caddy-sites/:id/fs/delete", middleware.RequirePermission(rbac.PermSystemManage), caddySitesHandler.FSDelete)
		systemProbes.POST("/system/caddy-sites/:id/fs/copy", middleware.RequirePermission(rbac.PermSystemManage), caddySitesHandler.FSCopy)
		systemProbes.POST("/system/caddy-sites/:id/fs/move", middleware.RequirePermission(rbac.PermSystemManage), caddySitesHandler.FSMove)
		systemProbes.POST("/system/caddy-sites/:id/fs/compress", middleware.RequirePermission(rbac.PermSystemManage), caddySitesHandler.FSCompress)
		systemProbes.POST("/system/caddy-sites/:id/fs/extract", middleware.RequirePermission(rbac.PermSystemManage), caddySitesHandler.FSExtract)
		systemProbes.GET("/system/caddy-sites/:id/fs/export-zip", middleware.RequirePermission(rbac.PermSystemRead, rbac.PermSystemManage), caddySitesHandler.FSExportZip)
		systemProbes.GET("/system/caddy-sites/:id/releases", middleware.RequirePermission(rbac.PermSystemRead, rbac.PermSystemManage), caddySitesHandler.ListReleases)
		systemProbes.POST("/system/caddy-sites/:id/releases/rollback", middleware.RequirePermission(rbac.PermSystemManage), caddySitesHandler.RollbackRelease)
		systemProbes.GET("/system/caddy-sites/:id/logs", middleware.RequirePermission(rbac.PermSystemRead, rbac.PermSystemManage), caddySitesHandler.QueryLogs)
		upgradeCheckHandler := &handlers.UpgradeCheckHandler{PlatformPool: opts.PlatformPool}
		systemProbes.POST("/console/system/upgrade-check", middleware.RequirePermission(rbac.PermPluginsRead), upgradeCheckHandler.Post)

		platformOps := v1.Group("")
		if opts.Audit != nil {
			platformOps.Use(middleware.Audit(opts.Audit, opts.Logger))
		}
		platformOps.Use(middleware.RequireAuth(authStore))
		platformOps.Use(middleware.AttachAdminAccess(adminAccessStore))
		platformOps.Use(middleware.RequireConsoleMFA(enforceConsoleMFA, nil))
		platformOps.Use(middleware.RequireCSRF())

		platformOps.GET("/console/appearance/settings", middleware.RequirePermission(rbac.PermAppearanceRead), appearanceHandler.GetSettings)
		platformOps.PUT("/console/appearance/draft", middleware.RequirePermission(rbac.PermAppearanceWrite), appearanceHandler.SaveDraft)
		platformOps.POST("/console/appearance/publish", middleware.RequirePermission(rbac.PermAppearanceWrite), appearanceHandler.Publish)
		platformOps.POST("/console/appearance/discard", middleware.RequirePermission(rbac.PermAppearanceWrite), appearanceHandler.DiscardDraft)
		platformOps.POST("/console/appearance/reset-inheritance", middleware.RequirePermission(rbac.PermAppearanceWrite), appearanceHandler.ResetInheritance)
		platformOps.POST("/console/appearance/assets", middleware.RequirePermission(rbac.PermAppearanceWrite), appearanceHandler.UploadAsset)
		platformOps.GET("/console/appearance/migration-reports", middleware.RequirePermission(rbac.PermAppearanceRead), appearanceHandler.ListMigrationReports)
		platformOps.DELETE("/console/appearance/migration-reports", middleware.RequirePermission(rbac.PermAppearanceWrite), appearanceHandler.DismissMigrationReport)
		platformOps.DELETE("/console/appearance/migration-reports/:id", middleware.RequirePermission(rbac.PermAppearanceWrite), appearanceHandler.DismissMigrationReport)
		consolePluginsHandler := &handlers.MailboxPluginsHandler{PlatformPool: opts.PlatformPool}
		platformOps.GET("/console/plugins/:plugin_id/i18n/:locale", middleware.RequirePermission(rbac.PermPluginsRead), consolePluginsHandler.GetPluginI18n)

		protected := v1.Group("")
		if opts.Audit != nil {
			protected.Use(middleware.Audit(opts.Audit, opts.Logger))
		}
		protected.Use(middleware.RequireAuth(authStore))
		protected.Use(middleware.AttachAdminAccess(adminAccessStore))
		protected.Use(middleware.RequireConsoleMFA(enforceConsoleMFA, nil))
		protected.Use(middleware.RequireTenantTx(opts.AppPool, opts.Logger))
		protected.Use(middleware.RequireCSRF())
		{
			// Console Ops Command Center & Quick Search
			var agentStatusReader handlers.AgentStatusReader
			if r, ok := opts.DNSAuthorityAgent.(handlers.AgentStatusReader); ok && r != nil {
				agentStatusReader = r
			} else if strings.TrimSpace(opts.AgentSocket) != "" {
				agentStatusReader = agent.NewClient(opts.AgentSocket)
			}
			consoleHandler := &handlers.ConsoleHandler{
				Store:        appQueries,
				Platform:     platformQueries,
				PlatformPool: opts.PlatformPool,
				AdminStore:   handlers.NewAdminsHandler(opts.PlatformPool).Store,
				Queue:        opts.Queue,
				Agent:        agentStatusReader,
				Stream:       opts.TelemetryStream,
				Version:      opts.Version,
				DevMode:      opts.DevMode,
				Quarantined:  opts.Quarantined,
				WorkersHeld:  opts.WorkersHeld,
			}
			protected.GET("/console/overview", consoleHandler.Overview)
			protected.GET("/console/search", consoleHandler.Search)

			// Onboarding & DNS plans
			protected.GET("/onboarding/tasks", middleware.RequirePermission(rbac.PermDomainsRead, rbac.PermDomainsWrite), onboardingHandler.List)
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
			handlers.RegisterAdminCorporateDirectoryRoutes(protected, &handlers.MailboxCorporateDirectoryHandler{Pool: opts.AppPool})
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
			protected.GET("/compliance/grants", middleware.RequirePermission(rbac.PermSystemRead, rbac.PermSystemManage), complianceGrantHandler.List)
			protected.POST("/compliance/grants", middleware.RequirePermission(rbac.PermSystemManage), middleware.RateLimitWindow(10, time.Minute, middleware.TenantRateKey), complianceGrantHandler.Create)
			protected.POST("/compliance/grants/:id/revoke", middleware.RequirePermission(rbac.PermSystemManage), complianceGrantHandler.Revoke)
			protected.GET("/mail/health", middleware.RequirePermission(rbac.PermDeliveryRead, rbac.PermDeliveryManage), deliveryHandler.Health)
			protected.GET("/mail/queue", middleware.RequirePermission(rbac.PermDeliveryRead, rbac.PermDeliveryManage), middleware.RateLimitWindow(5, time.Minute, middleware.TenantRateKey), deliveryHandler.QueueForTenant)
			protected.POST("/mail/queue/flush", middleware.RequirePermission(rbac.PermDeliveryManage), deliveryHandler.FlushQueue)
			protected.DELETE("/mail/queue/:queue_id", middleware.RequirePermission(rbac.PermDeliveryManage), deliveryHandler.DeleteQueueEntry)
			protected.GET("/notifications", middleware.RequirePermission(rbac.PermNotificationsRead, rbac.PermNotificationsManage), notificationHandler.List)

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

			protected.GET("/support/announcements", supportHandler.Announcements)
			handlers.RegisterDNSAuthorityRoutes(protected, &handlers.DNSAuthorityHandler{App: opts.AppPool, Agent: opts.DNSAuthorityAgent, Reconcile: opts.Reconcile})
			protected.GET("/support/help", supportHandler.Help)
			protected.GET("/domains/:id/transport-security", middleware.RequirePermission(rbac.PermDomainsRead, rbac.PermDomainsWrite), transportHandler.Get)
			protected.PUT("/domains/:id/transport-security", middleware.RequirePermission(rbac.PermDomainsWrite), transportHandler.Publish)
			protected.DELETE("/domains/:id/transport-security", middleware.RequirePermission(rbac.PermDomainsWrite), transportHandler.Disable)
			protected.POST("/domains/:id/transport-security/observe", middleware.RequirePermission(rbac.PermDomainsWrite), transportHandler.Observe)
			protected.GET("/domains/:id/transport-security/reports", middleware.RequirePermission(rbac.PermDomainsRead, rbac.PermDomainsWrite), transportHandler.Reports)
			protected.POST("/support/diagnostics", middleware.RequirePermission(rbac.PermSystemRead, rbac.PermSystemManage), supportHandler.Diagnostics)

			protected.POST("/compliance/recalls", middleware.RequirePermission(rbac.PermSystemManage), recallHandler.Create)
			protected.GET("/compliance/recalls", middleware.RequirePermission(rbac.PermSystemRead, rbac.PermSystemManage), recallHandler.List)
			protected.GET("/compliance/recalls/:id", middleware.RequirePermission(rbac.PermSystemRead, rbac.PermSystemManage), recallHandler.Get)
			handlers.RegisterRecallProductRoutes(protected, recallHandler)

		}
	}

	// Workspace SPA entrypoint (/workspace and /workspace/*filepath).
	workspaceSPA := web.ServeIndex
	engine.GET("/workspace", workspaceSPA)
	engine.HEAD("/workspace", workspaceSPA)
	engine.GET("/workspace/*filepath", workspaceSPA)
	engine.HEAD("/workspace/*filepath", workspaceSPA)

	// Legacy /webmail* permanent 301 redirects (W-03).
	webmailRedirect := func(c *gin.Context) {
		c.Redirect(http.StatusMovedPermanently, webmailRedirectTarget(c.Param("filepath"), c.Request.URL.RawQuery))
	}
	engine.GET("/webmail", webmailRedirect)
	engine.HEAD("/webmail", webmailRedirect)
	engine.GET("/webmail/*filepath", webmailRedirect)
	engine.HEAD("/webmail/*filepath", webmailRedirect)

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

func webmailRedirectTarget(filepathParam, rawQuery string) string {
	var target string
	switch filepathParam {
	case "", "/", "/inbox":
		target = "/workspace/mail"
	case "/login":
		target = "/login"
	case "/calendar":
		target = "/workspace/calendar"
	case "/contacts":
		target = "/workspace/contacts"
	default:
		if !strings.HasPrefix(filepathParam, "/") {
			filepathParam = "/" + filepathParam
		}
		target = "/workspace/mail" + filepathParam
	}
	if rawQuery != "" {
		target += "?" + rawQuery
	}
	return target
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

type archiveI18nCache struct {
	mu      sync.RWMutex
	entries map[string]map[string]map[string]string
	extract func([]byte) map[string]map[string]string
}

func newArchiveI18nCache(extract func([]byte) map[string]map[string]string) *archiveI18nCache {
	return &archiveI18nCache{
		entries: make(map[string]map[string]map[string]string),
		extract: extract,
	}
}

func (c *archiveI18nCache) getOrLoad(cacheKey string, pkgBytes []byte) map[string]map[string]string {
	c.mu.RLock()
	if hit, ok := c.entries[cacheKey]; ok {
		c.mu.RUnlock()
		return hit
	}
	c.mu.RUnlock()

	parsed := c.extract(pkgBytes)
	c.mu.Lock()
	c.entries[cacheKey] = parsed
	c.mu.Unlock()
	return parsed
}

func extractPluginI18nFromArchive(pkgBytes []byte) map[string]map[string]string {
	out := make(map[string]map[string]string)
	if len(pkgBytes) == 0 {
		return out
	}
	arc, err := plugin.UnpackArchive(pkgBytes)
	if err != nil {
		return out
	}
	for filename, data := range arc.I18nFiles {
		var dict map[string]string
		if err := json.Unmarshal(data, &dict); err != nil || len(dict) == 0 {
			continue
		}
		filtered := make(map[string]string)
		for k, v := range dict {
			if strings.HasPrefix(k, "plugin.") {
				filtered[k] = v
			}
		}
		if len(filtered) > 0 {
			out[filename] = filtered
		}
	}
	return out
}

func mergePrefixedI18nDicts(base map[string]string, localesList []map[string]map[string]string, locale, prefix string) map[string]string {
	if len(localesList) == 0 {
		return base
	}
	merged := make(map[string]string, len(base))
	for k, v := range base {
		merged[k] = v
	}
	primaryFile := locale + ".json"
	for _, locales := range localesList {
		if len(locales) == 0 {
			continue
		}
		dict, ok := locales[primaryFile]
		if !ok && primaryFile != "en.json" {
			dict, ok = locales["en.json"]
		}
		if !ok {
			continue
		}
		for k, v := range dict {
			if strings.HasPrefix(k, prefix) {
				merged[k] = v
			}
		}
	}
	return merged
}

func mergePluginI18nDicts(base map[string]string, pluginLocalesList []map[string]map[string]string, locale string) map[string]string {
	return mergePrefixedI18nDicts(base, pluginLocalesList, locale, "plugin.")
}

func i18nCatalog(opts Options) gin.HandlerFunc {
	pluginCache := newArchiveI18nCache(extractPluginI18nFromArchive)
	return func(c *gin.Context) {
		locale := c.Param("locale")
		if locale == "" {
			locale = i18n.DefaultLocale
		}
		raw := opts.Messages.Raw(locale)
		if opts.PlatformPool != nil && opts.PlatformPool.Pool != nil {
			ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
			rows, err := opts.PlatformPool.Pool.Query(ctx,
				`SELECT p.id, COALESCE(NULLIF(p.active_version, ''), p.version), pkg.digest, pkg.package_bytes
				 FROM integration.plugins p
				 JOIN integration.plugin_packages pkg
				   ON pkg.plugin_id = p.id
				  AND pkg.version = COALESCE(NULLIF(p.active_version, ''), p.version)
				 ORDER BY p.id ASC`,
			)
			if err == nil {
				var pluginLocalesList []map[string]map[string]string
				for rows.Next() {
					var id, ver, digest string
					var pkgBytes []byte
					if scanErr := rows.Scan(&id, &ver, &digest, &pkgBytes); scanErr == nil {
						key := id + "|" + ver + "|" + digest
						pluginLocalesList = append(pluginLocalesList, pluginCache.getOrLoad(key, pkgBytes))
					}
				}
				rows.Close()
				raw = mergePluginI18nDicts(raw, pluginLocalesList, locale)
			}
		}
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

// newSuperAdminChecker returns the anti-lockout checker for the auth policy
// hook, or nil (hook then relies on the console/bypass exemptions only) when
// the platform pool is unavailable.
func newSuperAdminChecker(pool *db.Pool) handlers.SuperAdminMailboxChecker {
	if pool == nil || pool.Pool == nil {
		return nil
	}
	return &handlers.PGSuperAdminMailboxChecker{Pool: pool}
}

func firstNonEmptyEnv(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}
