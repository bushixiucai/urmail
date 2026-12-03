// Command urmaild is the urMail.cn management service.
//
// It serves the management API and the embedded web interface on loopback.
// Privileged work is delegated to urmaild-agent over a unix socket.
package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"go.uber.org/zap"

	"github.com/bushixiucai/urmail/internal/agent"
	"github.com/bushixiucai/urmail/internal/agentd"
	"github.com/bushixiucai/urmail/internal/api"
	"github.com/bushixiucai/urmail/internal/api/handlers"
	archiveStore "github.com/bushixiucai/urmail/internal/archive"
	appcollab "github.com/bushixiucai/urmail/internal/collab"
	"github.com/bushixiucai/urmail/internal/config"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/dnsprovider"
	domainMail "github.com/bushixiucai/urmail/internal/domain/mail"
	"github.com/bushixiucai/urmail/internal/i18n"
	"github.com/bushixiucai/urmail/internal/logging"
	"github.com/bushixiucai/urmail/internal/mail/forwardrelay"
	"github.com/bushixiucai/urmail/internal/mail/frombind"
	"github.com/bushixiucai/urmail/internal/mail/frommilter"
	"github.com/bushixiucai/urmail/internal/mail/policy"
	"github.com/bushixiucai/urmail/internal/mail/postfix"
	"github.com/bushixiucai/urmail/internal/mailauth"
	"github.com/bushixiucai/urmail/internal/mailboxschedule"
	"github.com/bushixiucai/urmail/internal/mailspam"
	"github.com/bushixiucai/urmail/internal/marketing"
	"github.com/bushixiucai/urmail/internal/notify"
	"github.com/bushixiucai/urmail/internal/reconcile"
	"github.com/bushixiucai/urmail/internal/secrets"
	"github.com/bushixiucai/urmail/internal/sqlitedb"
	"github.com/bushixiucai/urmail/internal/webmail"
)

// version is stamped at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	if len(os.Args) > 1 {
		if len(os.Args) == 2 {
			switch os.Args[1] {
			case "--version", "-version":
				fmt.Printf("urmaild %s\n", version)
				return
			case "--help", "-h":
				fmt.Println("Usage: urmaild [--version|--help] (configuration is read from the environment)")
				return
			}
		}
		fmt.Fprintln(os.Stderr, "urmaild: unexpected arguments; use --help")
		os.Exit(2)
	}
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "urmaild: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if cfg.DNSSecondaryOnly {
		return fmt.Errorf("DNS-only secondary configuration is only accepted by urmaild-agent")
	}

	logger, err := logging.New(cfg.LogLevel)
	if err != nil {
		return fmt.Errorf("build logger: %w", err)
	}
	defer func() { _ = logger.Sync() }()
	// The frozen S7 rule requires the raw driver error in the log when a
	// database failure cannot be classified. Install the process logger as the
	// zap global so handler helpers that predate a logger field log for real.
	zap.ReplaceGlobals(logger)

	logger.Info("starting urmaild",
		zap.String("version", version),
		zap.String("listen", cfg.ListenAddr),
	)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	server, cleanup, err := prepareDaemon(ctx, cfg, logger)
	if err != nil {
		return err
	}
	defer cleanup()

	serverErr := make(chan error, 1)
	go func() {
		logger.Info("http server listening", zap.String("addr", cfg.ListenAddr))
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr <- err
			return
		}
		serverErr <- nil
	}()

	select {
	case err := <-serverErr:
		return err
	case <-ctx.Done():
		logger.Info("shutting down")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("graceful shutdown: %w", err)
	}
	return nil
}

// prepareDaemon validates single-engine database setup, starts approved
// background workers, and constructs the HTTP server without listening.
func prepareDaemon(ctx context.Context, cfg *config.Config, logger *zap.Logger) (*http.Server, func(), error) {
	if cfg == nil {
		return nil, nil, errors.New("configuration is required")
	}
	if cfg.DNSSecondaryOnly {
		return nil, nil, fmt.Errorf("DNS-only secondary configuration is only accepted by urmaild-agent")
	}
	if logger == nil {
		logger = zap.NewNop()
	}

	// Ensure S3 application-layer isolation hooks are active in daemon startup
	// across both SQLite single-engine and PG runtimes.
	db.SetIsolationHook(isolation.DBTXScopeHook())
	db.SetQuerierHook(isolation.WrapQuerier)

	// Validate the encryption authority before opening databases or starting any
	// listener or worker. A missing key must never enable plaintext secret writes.
	secretBox, err := loadRuntimeSecrets(cfg)
	if err != nil {
		return nil, nil, err
	}
	// The webmail render key signs image proxy URLs and link confirmation
	// tokens. An operator may set its own key; otherwise one is derived
	// from the master key, so the feature works out of the box and the
	// key stays stable across restarts. Without a key the privacy layer
	// stays off and remote images remain blocked.
	webmailRenderKey := []byte(cfg.WebmailRenderKey)
	if len(webmailRenderKey) == 0 {
		if deriver, ok := secretBox.(interface{ DeriveKey(string) []byte }); ok {
			webmailRenderKey = deriver.DeriveKey("webmail-render-v1")
		}
	}

	messages, err := i18n.NewStore()
	if err != nil {
		return nil, nil, fmt.Errorf("load message catalog: %w", err)
	}

	baseURL := "https://" + cfg.MyHostname
	if cfg.MyHostname == "" {
		baseURL = "https://box." + cfg.PrimaryDomain
	}
	telemetryStream := cfg.MyHostname
	if telemetryStream == "" {
		telemetryStream = "local"
	}
	smtpAddr := "127.0.0.1:587"
	tokenVerifier := marketingTokenManager(cfg)

	if cfg.IsSQLite() {
		if strings.TrimSpace(cfg.SQLitePath) == "" {
			return nil, nil, errors.New("SQLite mode requires URMAIL_SQLITE_PATH")
		}
		if strings.TrimSpace(cfg.DatabaseURL) != "" ||
			strings.TrimSpace(cfg.DatabaseURLPlatform) != "" ||
			strings.TrimSpace(cfg.DatabaseURLMigrate) != "" ||
			strings.TrimSpace(cfg.DatabaseURLDovecot) != "" {
			return nil, nil, errors.New("single-engine configuration rejects PostgreSQL database URLs in SQLite mode")
		}
		sqliteDB, openErr := sqlitedb.OpenExisting(ctx, cfg.SQLitePath, sqlitedb.ExpectedSchemaVersion)
		if openErr != nil {
			return nil, nil, fmt.Errorf("open verified sqlite database: %w", openErr)
		}
		cleanup := func() { _ = sqliteDB.Close() }

		logger.Info("starting urmaild in SQLite single-engine slice-1 mode; PG pools and unmigrated workers remain fail-closed",
			zap.String("sqlite_path", cfg.SQLitePath),
			zap.Int("schema_version", sqlitedb.ExpectedSchemaVersion),
		)

		webmailVault := webmail.NewMemoryVault()
		go webmailVault.Run(ctx, handlers.SQLiteMailboxStore{DB: sqliteDB}.Get)

		engine := api.New(api.Options{
			PrimaryDomain:      cfg.PrimaryDomain,
			RoundcubeEnabled:   cfg.RoundcubeEnabled,
			WebmailNative:      cfg.WebmailNative,
			CardDAVEnabled:     &cfg.CardDAVEnabled,
			CalDAVEnabled:      &cfg.CalDAVEnabled,
			EASEnabled:         &cfg.EASEnabled,
			IMAPAddr:           cfg.IMAPAddr,
			SMTPAddr:           smtpAddr,
			WebmailVault:       webmailVault,
			MetricsToken:       cfg.MetricsToken,
			AICloudEndpoints:   cfg.AICloudEndpoints,
			AILocalEndpoints:   cfg.AILocalEndpoints,
			Quarantined:        cfg.Quarantined,
			WorkersHeld:        cfg.WorkersHeld,
			TelemetryStream:    telemetryStream,
			DevMode:            cfg.DevMode,
			Logger:             logger,
			SQLiteStore:        sqliteDB,
			Messages:           messages,
			Version:            version,
			MyHostname:         cfg.MyHostname,
			Secrets:            secretBox,
			DNSManagedZones:    cfg.DNSManagedZones,
			QuoteHMACKey:       cfg.QuoteHMACKey,
			WebmailRenderKey:   webmailRenderKey,
			BaseURL:            baseURL,
			MarketingTokens:    tokenVerifier,
			MarketingEnabled:   false,
			RoundcubeBridgeKey: cfg.RoundcubeBridgeKey,
		})

		// Cutover-blockers Blocker A: the auth snapshot must be wired in the
		// slice-1 branch too — the early return here used to leave the
		// manager dead, so dovecot auth kept reading a stale file. The
		// builder's SELECT set is dialect-neutral and the SQLite store
		// carries the same columns (dovecotauth.Source contract).
		startDovecotAuthSnapshot(ctx, cfg, sqliteDovecotAuthSource{db: sqliteDB}, logger)
		if startReceiveAuthCapture(ctx, cfg.ReceiveAuthMilterListen, secretBox, logger) {
			logger.Info("receive-auth capture enabled (sqlite single-engine path, bound)", zap.String("addr", cfg.ReceiveAuthMilterListen))
		}

		server := &http.Server{
			Addr:              cfg.ListenAddr,
			Handler:           engine,
			ReadHeaderTimeout: 10 * time.Second,
			ReadTimeout:       60 * time.Second,
			WriteTimeout:      120 * time.Second,
			IdleTimeout:       120 * time.Second,
		}
		return server, cleanup, nil
	}

	if strings.TrimSpace(cfg.SQLitePath) != "" {
		return nil, nil, errors.New("single-engine configuration rejects URMAIL_SQLITE_PATH in PostgreSQL mode")
	}

	var closers []func()
	closeAll := func() {
		for i := len(closers) - 1; i >= 0; i-- {
			closers[i]()
		}
	}
	fail := func(err error) (*http.Server, func(), error) {
		closeAll()
		return nil, nil, err
	}

	appPool, err := db.OpenTenantBudgeted(ctx, cfg.DatabaseURL, "core-app", cfg.DatabaseBudgets.Core)
	if err != nil {
		return fail(fmt.Errorf("open tenant database pool: %w", err))
	}
	closers = append(closers, appPool.Close)

	platformPool, err := db.OpenPlatformBudgeted(ctx, cfg.DatabaseURLPlatform, "core-platform", cfg.DatabaseBudgets.Core)
	if err != nil {
		return fail(fmt.Errorf("open platform database pool: %w", err))
	}
	closers = append(closers, platformPool.Close)

	// Seal legacy recovery MIME before any worker can read it, including on a
	// quarantined restore where delivery workers deliberately remain stopped.
	if secretBox != nil {
		if err := mailboxschedule.SealLegacyCopies(ctx, platformPool, secretBox); err != nil {
			return fail(fmt.Errorf("seal legacy webmail recovery material: %w", err))
		}
	}

	marketingPool, err := db.OpenPlatformBudgeted(ctx, cfg.DatabaseURLPlatform, "marketing-platform", cfg.DatabaseBudgets.Marketing)
	if err != nil {
		return fail(fmt.Errorf("open marketing database pool: %w", err))
	}
	closers = append(closers, marketingPool.Close)
	backgroundPool, err := db.OpenPlatformBudgeted(ctx, cfg.DatabaseURLPlatform, "background", cfg.DatabaseBudgets.Background)
	if err != nil {
		return fail(fmt.Errorf("open background database pool: %w", err))
	}
	closers = append(closers, backgroundPool.Close)
	aiAppPool, err := db.OpenTenantBudgeted(ctx, cfg.DatabaseURL, "ai-app", cfg.DatabaseBudgets.AI)
	if err != nil {
		return fail(fmt.Errorf("open AI tenant pool: %w", err))
	}
	closers = append(closers, aiAppPool.Close)
	aiPlatformPool, err := db.OpenPlatformBudgeted(ctx, cfg.DatabaseURLPlatform, "ai-platform", cfg.DatabaseBudgets.AI)
	if err != nil {
		return fail(fmt.Errorf("open AI platform pool: %w", err))
	}
	closers = append(closers, aiPlatformPool.Close)
	marketingAppPool, err := db.OpenTenantBudgeted(ctx, cfg.DatabaseURL, "marketing-app", cfg.DatabaseBudgets.Marketing)
	if err != nil {
		return fail(fmt.Errorf("open marketing tenant pool: %w", err))
	}
	closers = append(closers, marketingAppPool.Close)

	var dnsProvider dnsprovider.Provider
	switch cfg.DNSProvider {
	case "cloudflare":
		if cfg.CloudflareToken != "" {
			dnsProvider = dnsprovider.NewCloudflare(cfg.CloudflareToken)
		}
	case "dnspod":
		if cfg.DNSPodToken != "" {
			dnsProvider = dnsprovider.NewDNSPod(cfg.DNSPodToken)
		}
	case "aliyun":
		if cfg.AliyunAccessKeyID != "" && cfg.AliyunAccessKeySecret != "" {
			dnsProvider = dnsprovider.NewAliyun(cfg.AliyunAccessKeyID, cfg.AliyunAccessKeySecret)
		}
	}

	// Periodically purge expired sessions so the sessions table does not
	// grow without bound. Expired sessions are already rejected at lookup
	// time; this is pure housekeeping. The app role has no access to
	// sessions (0008), so the platform pool performs the delete.
	go purgeExpiredSessions(ctx, backgroundPool, logger)
	go handlers.RunMFAReaper(ctx)
	startBackgroundWorker(ctx, cfg, func(ctx context.Context) { notify.Run(ctx, backgroundPool, logger) })
	notificationWorker := &notify.Worker{Pool: backgroundPool, Secrets: secretBox, Messages: messages, FallbackLocale: cfg.Locale, BaseURL: baseURL, Enabled: cfg.NotificationsEnabled, DevMode: cfg.DevMode, Quarantined: cfg.Quarantined}
	startBackgroundWorker(ctx, cfg, func(ctx context.Context) { notificationWorker.Run(ctx, logger) })
	reminderWorker := appcollab.ReminderWorker{Pool: backgroundPool, Logger: logger}
	startPeriodicWorker(ctx, cfg, time.Minute, "calendar reminder pass failed", reminderWorker.RunOnce, logger)

	var sieveGateReady func() bool
	if !cfg.DevMode && !cfg.Quarantined {
		sieveGateReady, err = startSieveGate(ctx, platformPool, cfg, logger)
		if err != nil {
			return fail(fmt.Errorf("start personal Sieve entitlement gate: %w", err))
		}
	}

	// Complete automatic backups run in the independent root-owned systemd
	// service, outside the daemon and agent cgroups paused by maintenance.

	// MAIL-04: Postfix submission/smtps consult this From-authorization
	// milter before accepting a message; it fails closed (submission-side
	// tempfail) when unavailable. Port 25 inbound is deliberately not gated
	// on it.
	listenConfig := net.ListenConfig{}
	frombindListener, frombindErr := listenConfig.Listen(ctx, "tcp", "127.0.0.1:12302")
	if frombindErr != nil {
		logger.Error("frombind milter listen failed; authenticated submissions will tempfail", zap.Error(frombindErr))
	} else {
		authorizer := frombind.MapFileAuthorizer{
			Path: frombindSenderLoginMapPath(cfg),
		}
		go func() {
			logger.Info("frombind milter listening", zap.String("addr", "127.0.0.1:12302"))
			// The listener closes with ctx, so the final Serve error is the
			// expected shutdown signal and is logged at info level.
			logger.Info("frombind milter stopped", zap.Error(frommilter.Serve(frombindListener, authorizer)))
		}()
	}

	if !cfg.DevMode && !cfg.Quarantined {
		onForwardResult := func(fctx context.Context, mailboxAddr, targetAddr string, ferr error) {
			if platformPool == nil {
				return
			}
			localPart, domainFQDN, ok := strings.Cut(strings.ToLower(strings.TrimSpace(mailboxAddr)), "@")
			if !ok {
				return
			}
			pctx := isolation.WithScope(fctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
			tx, err := platformPool.PlatformTx(pctx)
			if err != nil {
				return
			}
			defer func() { _ = tx.Rollback(pctx) }()
			errMsg := ""
			if ferr != nil {
				errMsg = ferr.Error()
				if len(errMsg) > 500 {
					errMsg = errMsg[:500]
				}
			}
			_, _ = tx.Exec(pctx, `
				UPDATE mailbox_forwarding_targets mft
				SET last_forwarded_at = CASE WHEN $4 = '' THEN now() ELSE mft.last_forwarded_at END,
				    last_error = $4,
				    updated_at = now()
				FROM mailboxes m
				JOIN domains d ON d.id = m.domain_id AND d.tenant_id = m.tenant_id
				WHERE mft.mailbox_id = m.id AND mft.tenant_id = m.tenant_id
				  AND lower(m.local_part) = $1 AND lower(d.fqdn) = $2
				  AND lower(mft.target_email) = $3`,
				localPart, domainFQDN, strings.ToLower(strings.TrimSpace(targetAddr)), errMsg,
			)
			_ = tx.Commit(pctx)
		}
		if relayLn, relaySrv, relayErr := forwardrelay.ListenAndServeFromEnv(ctx, cfg.MyHostname, onForwardResult); relayErr != nil {
			logger.Warn("forward relay listen failed", zap.Error(relayErr))
		} else if relayLn != nil && relaySrv != nil {
			go func() {
				logger.Info("forward relay listening", zap.String("addr", relayLn.Addr().String()))
				if err := relaySrv.Serve(ctx, relayLn); err != nil && ctx.Err() == nil {
					logger.Warn("forward relay stopped", zap.Error(err))
				}
			}()
		}
	}

	// The Postfix submission/smtps services ask this socket whether an
	// authenticated sender is still within their plan's daily send limit.
	if cfg.PolicyEnabled && !cfg.Quarantined {
		svc := policy.NewService()
		svc.InboundChecker = &policy.DBInboundChecker{Store: db.Queries(platformPool)}
		svc.RateLimiter = policy.NewRateLimiter(300, time.Minute)
		svc.QuotaChecker = policy.NewAtomicDBQuotaChecker(
			db.Queries(platformPool), platformPool.Pool, 0,
		)
		policyServer := policy.NewServer(cfg.PolicySocket, svc)
		policyCtx := isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
		go func() {
			logger.Info("policy service listening", zap.String("socket", cfg.PolicySocket))
			if err := policyServer.Start(policyCtx); err != nil && ctx.Err() == nil {
				logger.Error("policy service stopped", zap.Error(err))
			}
		}()
	}

	// MAIL-002: spam verdict milter on loopback. The generated Postfix
	// smtpd_milters chain references inet:127.0.0.1:11339 (after the
	// DKIM/DMARC milters); main.cf keeps milter_default_action=accept, which
	// is the documented degrade path, and unavailability raises the
	// spam_milter_unavailable alert instead of blocking mail.
	if !cfg.Quarantined {
		spamVerdict := &mailspam.Engine{
			Platform: platformPool,
			App:      appPool,
			Config: mailspam.EngineConfig{
				// OpenDKIM/OpenDMARC sign Authentication-Results with the
				// MTA hostname as authserv-id; anything else is untrusted.
				TrustedAuthServIDs: []string{cfg.MyHostname},
			},
		}
		spamMilter := &mailspam.Server{Addr: mailspam.DefaultAddr, Handler: spamVerdict, Config: mailspam.MilterConfig{Authentication: &mailauth.Receiver{Secrets: secretBox}}}
		go func() {
			logger.Info("spam verdict milter listening", zap.String("addr", mailspam.DefaultAddr))
			if err := spamMilter.ListenAndServe(ctx); err != nil && ctx.Err() == nil {
				logger.Error("spam verdict milter stopped", zap.Error(err))
			}
		}()
	}

	// The reconcile pipeline re-renders all configuration files whenever a
	// domain or mailbox changes and pushes them through the privileged
	// agent, followed by the affected service reloads.
	agentClient := agent.NewClient(cfg.AgentSocket)
	applyFn := func(applyCtx context.Context, params reconcile.ApplyParams) (string, error) {
		if cfg.DevMode {
			logger.Info("development configuration rendered without privileged apply", zap.Int("domains", len(params.Postfix.Domains)))
			return "dev-mode", nil
		}
		resp, err := agentClient.Do(applyCtx, agentd.OpConfigApply, params)
		if err != nil {
			return "", err
		}
		return resp.Stdout, nil
	}
	reconcilePipeline := reconcile.NewPipeline(cfg, &reconcile.VersionedStore{StoreQuerier: db.Queries(platformPool), DB: platformPool.Pool}, cfg.PublicIPv4, cfg.Nameservers).
		WithLogger(logger).
		WithApplier(applyFn)
	if !cfg.Quarantined {
		go reconcilePipeline.StartWorker(ctx, 2*time.Second, nil)

		// Render once on startup so a fresh install does not keep the stock
		// distribution configuration until the first tenant write.
		reconcilePipeline.Trigger()
		startDNSReconcileRefresh(ctx, cfg, reconcilePipeline)
	}

	if cfg.BackgroundWorkersAllowed() {
		archiveWorker := &archiveStore.Worker{Pool: backgroundPool}
		go archiveWorker.Start(ctx, logger)
	}
	dnsPlans := startDomainOnboarding(ctx, cfg, platformPool, secretBox, reconcilePipeline, logger)
	startMailTelemetry(ctx, cfg, backgroundPool, logger)
	startMailObservability(ctx, cfg, backgroundPool, logger)
	startDovecotAuthSnapshot(ctx, cfg, dovecotAuthSource{pool: platformPool}, logger)
	tokenManager, _ := tokenVerifier.(*domainMail.SuppressionManager)
	marketingWorker, workerErr := marketing.NewWorker(marketing.Options{Pool: marketingPool, Secrets: secretBox, Tokens: tokenManager, Enabled: cfg.MarketingEnabled && cfg.BackgroundWorkersAllowed(), DevMode: cfg.DevMode, Quarantined: cfg.Quarantined,
		Hostname: cfg.MyHostname, UnsubscribeURL: baseURL + "/api/v1/marketing/unsubscribe", Logger: logger})
	if workerErr != nil {
		return fail(fmt.Errorf("configure marketing worker: %w", workerErr))
	}
	startBackgroundWorker(ctx, cfg, marketingWorker.Run)
	flowWorker, flowWorkerErr := marketing.NewFlowWorker(marketing.FlowOptions{
		Pool:    marketingPool,
		Sender:  (&marketing.FlowSender{Pool: marketingPool, Secrets: secretBox, Tokens: tokenManager, Hostname: cfg.MyHostname, UnsubscribeURL: baseURL + "/api/v1/marketing/unsubscribe", Content: marketing.TemplateFlowContent(marketingPool)}).Send,
		Enabled: cfg.MarketingEnabled && cfg.BackgroundWorkersAllowed(), DevMode: cfg.DevMode, Quarantined: cfg.Quarantined, Logger: logger,
	})
	if flowWorkerErr != nil {
		return fail(fmt.Errorf("configure marketing flow worker: %w", flowWorkerErr))
	}
	startBackgroundWorker(ctx, cfg, flowWorker.Run)
	webmailVault := webmail.NewMemoryVault()
	go webmailVault.Run(ctx, handlers.StoreMailboxNative{Q: db.Queries(backgroundPool)}.Get)
	if cfg.WebmailNative && cfg.BackgroundWorkersAllowed() && secretBox != nil {
		schedWorker := mailboxschedule.NewWorker(mailboxschedule.Options{
			Pool:      backgroundPool,
			Secrets:   secretBox,
			Vault:     webmailVault,
			Dialer:    webmail.NetDialer{Addr: cfg.IMAPAddr},
			Submitter: webmail.NetSubmitter{Addr: smtpAddr},
			MaySend:   handlers.MailAllowed(db.Queries(backgroundPool)),
			Logger:    logger,
		})
		go schedWorker.Run(ctx)
	}
	var queueReader handlers.QueueReader
	if !cfg.DevMode {
		queueReader = agent.NewClient(cfg.AgentSocket)
	}
	var recallClient handlers.RecallExpunger
	if !cfg.DevMode {
		recallClient = agent.NewClient(cfg.AgentSocket)
	}
	var sieveActivator handlers.SieveActivator
	if !cfg.DevMode && !cfg.Quarantined {
		sieveClient := agent.NewClient(cfg.AgentSocket)
		sieveActivator = sieveClient
		go handlers.RunSieveReconciler(ctx, platformPool, sieveClient, logger)
	}
	engine := api.New(api.Options{
		RoundcubeEnabled:      cfg.RoundcubeEnabled,
		WebmailNative:         cfg.WebmailNative,
		CardDAVEnabled:        &cfg.CardDAVEnabled,
		CalDAVEnabled:         &cfg.CalDAVEnabled,
		EASEnabled:            &cfg.EASEnabled,
		IMAPAddr:              cfg.IMAPAddr,
		SMTPAddr:              smtpAddr,
		WebmailVault:          webmailVault,
		MetricsToken:          cfg.MetricsToken,
		SieveActivator:        sieveActivator,
		StorageRoot:           cfg.StorageRoot,
		AICloudEndpoints:      cfg.AICloudEndpoints,
		AILocalEndpoints:      cfg.AILocalEndpoints,
		Quarantined:           cfg.Quarantined,
		WorkersHeld:           cfg.WorkersHeld,
		SieveGateReady:        sieveGateReady,
		DNSAuthorityAgent:     agent.NewClient(cfg.AgentSocket),
		Recall:                recallClient,
		Queue:                 queueReader,
		TelemetryStream:       telemetryStream,
		DevMode:               cfg.DevMode,
		Logger:                logger,
		AppPool:               appPool,
		PlatformPool:          platformPool,
		AIAppPool:             aiAppPool,
		AIPlatformPool:        aiPlatformPool,
		MarketingAppPool:      marketingAppPool,
		MarketingPlatformPool: marketingPool,
		Messages:              messages,
		Version:               version,
		AppName:               cfg.AppName,
		MyHostname:            cfg.MyHostname,
		PrimaryDomain:         cfg.PrimaryDomain,
		Reconcile:             reconcilePipeline,
		Audit:                 db.Querier(platformPool),
		Secrets:               secretBox,
		DNSProvider:           dnsProvider,
		DNSManagedZones:       cfg.DNSManagedZones,
		DNSPlans:              dnsPlans,
		QuoteHMACKey:          cfg.QuoteHMACKey,
		WebmailRenderKey:      webmailRenderKey,
		BaseURL:               baseURL,
		MarketingTokens:       tokenVerifier,
		MarketingEnabled:      cfg.MarketingEnabled && !cfg.WorkersHeld,
		RoundcubeBridgeKey:    cfg.RoundcubeBridgeKey,
	})

	server := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           engine,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      120 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	return server, closeAll, nil
}

func loadRuntimeSecrets(cfg *config.Config) (handlers.SecretsBox, error) {
	box, err := secrets.Load(cfg.MasterKeyPath)
	if err != nil {
		if cfg.DevMode {
			return nil, nil //nolint:nilnil // Explicit development fixtures may omit secrets; production always fails closed.
		}
		return nil, errors.New("production requires a readable, valid master key; restore the original key before starting urmaild")
	}
	return box, nil
}

// purgeExpiredSessions deletes expired sessions once an hour until ctx is
// canceled.
func purgeExpiredSessions(ctx context.Context, pool *db.Pool, logger *zap.Logger) {
	queries := db.Querier(pool)
	systemCtx := isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopeSystem})
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := queries.DeleteExpiredSessions(systemCtx); err != nil {
				logger.Warn("purge expired sessions", zap.Error(err))
			}
		}
	}
}

// frombindSenderLoginMapPath resolves the Postfix sender_login.map path for
// the active topology (Compose rendered config dir vs host /etc/postfix).
func frombindSenderLoginMapPath(cfg *config.Config) string {
	if cfg != nil && strings.TrimSpace(cfg.RenderedConfigDir) != "" {
		return filepath.Join(strings.TrimSpace(cfg.RenderedConfigDir), "postfix", postfix.FileSenderLoginMap)
	}
	return "/etc/postfix/" + postfix.FileSenderLoginMap
}

// startReceiveAuthCapture starts the loopback receive-auth capture milter
// (MAIL-002, auth-only variant): it seals bounded receive-time DKIM facts via
// mailauth.Receiver and never classifies spam, so the verdict degrades to
// unflagged delivery exactly like milter_default_action=accept. Readiness is
// bind-gated: the address must validate as loopback (only 127/8, ::1 or
// "localhost" with a legal port — wildcard/LAN/dead forms are rejected), the
// bind must SUCCEED before any enabled/ready line is logged (an occupied
// port publishes the spam_milter_unavailable alert and returns false, it is
// never announced as enabled), and runtime secrets must be available. The
// rendered smtpd_milters slot must reference the same address (single config
// key); the port is shared with the urmail-spam profile service, so at most
// one of the two may claim it — a collision surfaces as the alert, never as
// a false enabled report.
func startReceiveAuthCapture(ctx context.Context, addr string, secrets mailauth.Secrets, logger *zap.Logger) bool {
	if strings.TrimSpace(addr) == "" || secrets == nil {
		return false
	}
	if err := mailauth.ValidateLoopbackMilterAddr(addr); err != nil {
		logger.Error("receive-auth capture address rejected (loopback-only)", zap.String("addr", addr), zap.Error(err))
		return false
	}
	srv := &mailspam.Server{
		Addr:   addr,
		Config: mailspam.MilterConfig{Authentication: &mailauth.Receiver{Secrets: secrets}},
	}
	if err := srv.Listen(ctx); err != nil {
		// Bind failed (occupied/invalid): the unavailable alert has already
		// been published by Listen; report disabled, never enabled.
		logger.Error("receive-auth capture milter bind failed; staying disabled", zap.String("addr", addr), zap.Error(err))
		return false
	}
	// Post-bind identity check: the ACTUAL listener address must equal the
	// requested one. Any mismatch (substitution/wildcard) closes the listener
	// immediately and reports disabled — readiness is never assumed.
	bound, boundOK := srv.BoundAddr()
	if !boundOK || bound != addr {
		_ = srv.Close()
		logger.Error("receive-auth capture milter bound to unexpected address; closing and staying disabled", zap.String("requested", addr), zap.String("bound", bound))
		return false
	}
	// Bound and verified: only now may the process report enabled/ready.
	logger.Info("receive-auth capture milter ready (bound, verified)", zap.String("addr", bound))
	go func() {
		if err := srv.Serve(ctx); err != nil && ctx.Err() == nil {
			logger.Error("receive-auth capture milter stopped", zap.Error(err))
		}
	}()
	return true
}
