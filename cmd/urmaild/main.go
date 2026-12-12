// Command urmaild is the urMail management service.
//
// It serves the management API and the embedded web interface on loopback.
// Privileged work is delegated to urmaild-agent over a unix socket.
package main

import (
	"context"
	"encoding/hex"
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
	"github.com/bushixiucai/urmail/internal/certs"
	appcollab "github.com/bushixiucai/urmail/internal/collab"
	"github.com/bushixiucai/urmail/internal/config"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/dnsprovider"
	"github.com/bushixiucai/urmail/internal/domain/collab/syncpatch"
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
	"github.com/bushixiucai/urmail/internal/notify"
	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/platform/pluginsecret"
	"github.com/bushixiucai/urmail/internal/reconcile"
	"github.com/bushixiucai/urmail/internal/secrets"
	"github.com/bushixiucai/urmail/internal/services/gateway"
	"github.com/bushixiucai/urmail/internal/services/integration/approval"
	"github.com/bushixiucai/urmail/internal/services/integration/pipeline"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/integration/watcher"
	"github.com/bushixiucai/urmail/internal/services/workspace/davsource"
	syncadapterreg "github.com/bushixiucai/urmail/internal/services/workspace/sync/adapterreg"
	syncdav "github.com/bushixiucai/urmail/internal/services/workspace/sync/davadapter"
	syncengine "github.com/bushixiucai/urmail/internal/services/workspace/sync/engine"
	syncprovider "github.com/bushixiucai/urmail/internal/services/workspace/sync/provideradapter"
	syncsched "github.com/bushixiucai/urmail/internal/services/workspace/sync/sched"
	"github.com/bushixiucai/urmail/internal/services/workspace/trash"
	"github.com/bushixiucai/urmail/internal/telemetry"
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

	backgroundPool, err := db.OpenPlatformBudgeted(ctx, cfg.DatabaseURLPlatform, "background", cfg.DatabaseBudgets.Background)
	if err != nil {
		return fail(fmt.Errorf("open background database pool: %w", err))
	}
	closers = append(closers, backgroundPool.Close)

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
	davSourceWorker := davsource.Service{Pool: backgroundPool, Secrets: secretBox, Client: davsource.NewClient(), Provider: plugin.ProviderClient{
		BaseURL: os.Getenv("URMAIL_PLUGIN_HOST_URL"), ControlSecret: pluginsecret.HostControl(os.Getenv, nil),
	}}
	startPeriodicWorker(ctx, cfg, 30*time.Second, "external DAV refresh failed", davSourceWorker.RefreshDue, logger)

	// M5-T3b: 适配器工厂注册表（按来源端点 scheme 分派；T3a / T3b 各自注册、互不改对方文件）。
	//   provider://<plugin_id>/<source_id> → Provider 适配器（WASM 插件宿主 / M3 远程服务共用 plugin.ProviderClient，传输对适配器透明）。
	// 授权与安全模式每次调用前后都重新检查（撤权 / 移出启用范围 / 改指 / 安全模式即刻生效）；
	// 收件人地址哈希的盐与调度确认服务同源（HostControl → Internal 密钥回退，见 sched.SaltFunc）。
	syncAdapters := syncadapterreg.New()
	syncAdapters.MustRegister("provider", syncprovider.NewFactory(syncprovider.Deps{
		Caller: plugin.ProviderClient{
			BaseURL: os.Getenv("URMAIL_PLUGIN_HOST_URL"), ControlSecret: pluginsecret.HostControl(os.Getenv, nil),
		},
		Grants:   syncprovider.PGGrants{Pool: backgroundPool},
		SafeMode: syncprovider.PGSafeMode(backgroundPool),
		SaltFor:  syncsched.SaltFunc(pluginsecret.HostControl(os.Getenv, nil)),
	}))
	// M5-T3a: "https" → 直连 CalDAV 适配器（CardDAV 由 T7 补充；通讯录链路在此之前降级退避）。
	// 收件人哈希盐与调度闸同源（租户盐）；凭据从 dav_sources.credentials 解密。
	syncAdapters.MustRegister("https", syncdav.NewFactory(syncdav.Deps{
		Pool:    backgroundPool,
		Secrets: secretBox,
		Salt:    syncsched.SaltFunc(pluginsecret.HostControl(os.Getenv, nil)),
	}))

	// M5-T2: 可写来源双向同步引擎（进程内；PG 租约 + generation 栅栏保证多实例互斥）。
	// 适配器工厂由 T3a / T3b 接入前使用 UnavailableFactory（链路降级退避、不会崩溃）；调度闸由路由装配时经 LateGate 接入。
	// 实例开关（URMAIL_SYNC_WRITABLE_ENABLED / URMAIL_SYNC_CONTACTS_WRITABLE）随进程环境读取，修改需重启。
	syncEngine, err := syncengine.New(syncengine.Config{
		Pool:    backgroundPool,
		Factory: syncAdapters, // M5-T3b：注册表（未注册的 scheme → ErrNoAdapter，链路降级退避）
		// M5-T3a: ICS 属性级补丁器。其 ParseScheduleStatus 兜底只有实例级盐；逐租户的投递证据由适配器经 ScheduleResults（租户盐）给出。
		Patcher: syncpatch.New(syncsched.AddrHashKey(pluginsecret.HostControl(os.Getenv, nil))), // T7：日历 + 通讯录组合补丁器
		Gate:    &syncengine.LateGate{},
		Audit:   syncengine.PGAuditor{Pool: backgroundPool},
		Notify:  syncengine.PGNotifier{Pool: backgroundPool},
		Metrics: telemetry.SyncMetrics{},
		Switches: func() syncengine.Switches {
			return syncengine.Switches{Writable: cfg.SyncWritableEnabled, ContactsWritable: cfg.SyncContactsWritable}
		},
	})
	if err != nil {
		return fail(fmt.Errorf("init sync engine: %w", err))
	}
	startPeriodicWorker(ctx, cfg, 10*time.Second, "sync engine pass failed", syncEngine.RunDue, logger)
	startPeriodicWorker(ctx, cfg, 30*time.Second, "sync engine gauge sampling failed", syncEngine.SampleGauges, logger)
	// M5-T2b: 调度表保留期清理（确认令牌 30 天、外发账本 90 天、冲突区到期行）与 notify_plan 明文收件人 / 凭据的兜底擦除。
	startPeriodicWorker(ctx, cfg, time.Hour, "sync scheduling retention failed", func(ctx context.Context) error {
		res, rerr := syncsched.Retain(ctx, backgroundPool)
		if rerr == nil && (res.PlansWiped+res.Confirmations+res.Ledger+res.Conflicts) > 0 {
			logger.Info("sync scheduling retention", zap.Int64("plans_wiped", res.PlansWiped), zap.Int64("confirmations", res.Confirmations),
				zap.Int64("ledger", res.Ledger), zap.Int64("conflicts", res.Conflicts))
		}
		return rerr
	}, logger)

	// M5-T4: 回收站 floor 判定（所有协议入口，含非后台进程）、过期条目清理、存量墓碑清理器。
	// floor 读取走平台池并带显式 tenant/mailbox 谓词；清理与存量清理只在允许后台任务的实例上运行。
	trash.UseFloorSource(trash.NewPoolFloors(platformPool))
	trashPurger := trash.NewPurger(backgroundPool)
	startPeriodicWorker(ctx, cfg, time.Minute, "trash purge pass failed", func(ctx context.Context) error {
		_, err := trashPurger.Tick(ctx)
		return err
	}, logger)
	trashBackfill := trash.NewBackfill(backgroundPool, cfg.TrashBackfillRowsPerSec)
	startPeriodicWorker(ctx, cfg, 10*time.Second, "trash backfill pass failed", func(ctx context.Context) error {
		_, err := trashBackfill.Tick(ctx)
		return err
	}, logger)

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
		go watchPluginChangedForReconcile(ctx, backgroundPool, reconcilePipeline, logger)
	}

	dnsPlans := startDomainOnboarding(ctx, cfg, platformPool, secretBox, reconcilePipeline, logger)
	startMailTelemetry(ctx, cfg, backgroundPool, logger)
	startMailObservability(ctx, cfg, backgroundPool, logger)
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

	approvalStore := &approval.Store{
		PlatformPool: platformPool,
	}
	var pipelineMail pipeline.MailAccess
	if cfg.WebmailNative && cfg.BackgroundWorkersAllowed() {
		var watcherLoopback *certs.LoopbackCertificatePolicy
		if strings.TrimSpace(cfg.MyHostname) != "" {
			watcherLoopback = &certs.LoopbackCertificatePolicy{ServerName: cfg.MyHostname, SkipVerification: true}
		}
		inboundWatcher := &watcher.Watcher{
			AppPool:      appPool,
			PlatformPool: backgroundPool,
			Dialer:       webmail.NetDialer{Addr: cfg.IMAPAddr, AuthenticationSecrets: secretBox, LoopbackPolicy: watcherLoopback},
			Secrets:      secretBox,
			MasterUser:   strings.TrimSpace(os.Getenv("URMAIL_DOVECOT_MASTER_USER")),
			MasterSecret: deriveDovecotMasterSecret(secretBox),
			Logger:       logger,
		}
		// M4 邮件管线：到达入队与水位线同事务；管线 worker 经同一套 master 登录访问邮箱。
		pipelineSvc := pipeline.NewRuntimeService(backgroundPool.Pool, pipeline.RuntimeConfig{
			HostURL:       os.Getenv("URMAIL_PLUGIN_HOST_URL"),
			ControlSecret: pluginsecret.HostControl(os.Getenv, nil),
			Logger:        logger.Named("mail-pipeline"),
		})
		inboundWatcher.Pipeline = pipelineSvc.Enqueuer()
		pipelineMail = pipeline.IMAPAccess{Dial: inboundWatcher.DialMailboxClient}
		go inboundWatcher.Run(ctx)
	}
	m3 := buildM3Runtime(platformPool, secretBox, baseURL, logger)
	if cfg.BackgroundWorkersAllowed() {
		go m3.runConfirmationPurge(ctx, logger)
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
	if setupTok, generated, tokErr := handlers.EnsureStartupSetupToken(ctx, platformPool); tokErr != nil {
		logger.Warn("failed to check cold-start setup token", zap.Error(tokErr))
	} else if generated {
		logger.Warn("instance is not initialized; generated one-time setup token (pass as X-Setup-Token to /api/v1/setup/bootstrap)",
			zap.String("setup_token", setupTok),
		)
	}
	engine := api.New(api.Options{
		RoundcubeEnabled:     cfg.RoundcubeEnabled,
		WebmailNative:        cfg.WebmailNative,
		CardDAVEnabled:       &cfg.CardDAVEnabled,
		CalDAVEnabled:        &cfg.CalDAVEnabled,
		EASEnabled:           &cfg.EASEnabled,
		IMAPAddr:             cfg.IMAPAddr,
		SMTPAddr:             smtpAddr,
		WebmailVault:         webmailVault,
		MetricsToken:         cfg.MetricsToken,
		SieveActivator:       sieveActivator,
		StorageRoot:          cfg.StorageRoot,
		Quarantined:          cfg.Quarantined,
		WorkersHeld:          cfg.WorkersHeld,
		SieveGateReady:       sieveGateReady,
		DNSAuthorityAgent:    agent.NewClient(cfg.AgentSocket),
		AgentSocket:          cfg.AgentSocket,
		PublicIPv4:           cfg.PublicIPv4,
		GrafanaHostname:      cfg.GrafanaHostname,
		Recall:               recallClient,
		Queue:                queueReader,
		TelemetryStream:      telemetryStream,
		DevMode:              cfg.DevMode,
		Logger:               logger,
		AppPool:              appPool,
		PlatformPool:         platformPool,
		Messages:             messages,
		Version:              version,
		AppName:              cfg.AppName,
		MyHostname:           cfg.MyHostname,
		PrimaryDomain:        cfg.PrimaryDomain,
		Reconcile:            reconcilePipeline,
		Audit:                db.Querier(platformPool),
		Secrets:              secretBox,
		SyncEngine:           syncEngine, // M5-T2
		DNSProvider:          dnsProvider,
		DNSManagedZones:      cfg.DNSManagedZones,
		DNSPlans:             dnsPlans,
		QuoteHMACKey:         cfg.QuoteHMACKey,
		WebmailRenderKey:     webmailRenderKey,
		BaseURL:              baseURL,
		RoundcubeBridgeKey:   cfg.RoundcubeBridgeKey,
		ApprovalStore:        approvalStore,
		PluginInternalSecret: pluginsecret.Internal(os.Getenv),
		PluginHookSecret:     pluginsecret.Hook(os.Getenv, nil),
		PluginRemote:         m3.Remote,
		MCPConfirmations:     m3.Confirmations,
	})

	gw, gwErr := gateway.New(gateway.Options{
		DatabaseURL:         cfg.DatabaseURL,
		PlatformDatabaseURL: cfg.DatabaseURLPlatform,
		PrincipalSecret:     os.Getenv("URMAIL_PRINCIPAL_SECRET"),
		APIKeyPepper:        os.Getenv("URMAIL_API_KEY_PEPPER"),
		AgentSocket:         cfg.AgentSocket,
		CosignPublicKey:     os.Getenv("URMAIL_COSIGN_PUBLIC_KEY"),
		CosignStrict:        strings.EqualFold(strings.TrimSpace(os.Getenv("URMAIL_COSIGN_STRICT")), "true"),
		Logger:              logger.Named("gateway"),
		UrmaildBaseURL:      localLoopbackBaseURL(cfg.ListenAddr),
		MCPResourceBaseURL:  baseURL,
		CoreVersion:         contracts.CoreVersion(),
		PipelineMail:        pipelineMail,
		Remote:              m3.Remote,
		MCPPluginTools:      m3.MCPTools,
	})
	if gwErr != nil {
		return fail(fmt.Errorf("initialize gateway: %w", gwErr))
	}
	if err := gw.RunBootCompatibilityCheck(ctx, func(_ context.Context) {
		if reconcilePipeline != nil {
			reconcilePipeline.Trigger()
		}
	}); err != nil {
		// A misbehaving plugin or theme must never stop the core (backend, /login,
		// /console): log loudly and keep starting in a degraded plugin state.
		logger.Error("boot plugin compatibility check failed; continuing with the plugin subsystem degraded", zap.Error(err))
	}
	if gw.PluginSubsystemDegraded() {
		logger.Warn("plugin subsystem is degraded: some plugins or themes were quarantined or could not be reconciled; the core is running normally")
	}
	gw.MountRoutes(engine)
	if cfg.BackgroundWorkersAllowed() {
		gw.StartBackground(ctx)
		gw.StartCatalogScheduler(ctx)
	}
	closers = append(closers, gw.Close)

	if sockPath := strings.TrimSpace(os.Getenv("URMAIL_GATEWAY_PLUGIN_SOCKET")); sockPath != "" {
		_ = os.MkdirAll(filepath.Dir(sockPath), 0o750) //nolint:gosec // sockPath comes from URMAIL_GATEWAY_PLUGIN_SOCKET env config
		_ = os.Remove(sockPath)                        //nolint:gosec // sockPath comes from URMAIL_GATEWAY_PLUGIN_SOCKET env config
		ln, lerr := (&net.ListenConfig{}).Listen(ctx, "unix", sockPath)
		if lerr != nil {
			return fail(fmt.Errorf("listen gateway plugin unix socket %s: %w", sockPath, lerr))
		}
		_ = os.Chmod(sockPath, 0o660) //nolint:gosec // sockPath comes from URMAIL_GATEWAY_PLUGIN_SOCKET env config
		unixSrv := &http.Server{
			Handler:           gateway.NewPluginSocketHandler(engine),
			ReadHeaderTimeout: 10 * time.Second,
			ReadTimeout:       60 * time.Second,
			WriteTimeout:      120 * time.Second,
			IdleTimeout:       120 * time.Second,
		}
		closers = append(closers, func() {
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = unixSrv.Shutdown(shutdownCtx)
			_ = ln.Close()
			_ = os.Remove(sockPath) //nolint:gosec // sockPath comes from URMAIL_GATEWAY_PLUGIN_SOCKET env config
		})
		go func() {
			logger.Info("gateway plugin unix socket listening", zap.String("path", sockPath))
			if err := unixSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				logger.Warn("gateway plugin unix socket stopped", zap.Error(err))
			}
		}()
	}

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

func deriveDovecotMasterSecret(secretBox handlers.SecretsBox) string {
	if env := strings.TrimSpace(os.Getenv("URMAIL_DOVECOT_MASTER_SECRET")); env != "" {
		return env
	}
	if deriver, ok := secretBox.(interface{ DeriveKey(string) []byte }); ok {
		if derived := deriver.DeriveKey("urmail-dovecot-master-user-v1"); len(derived) > 0 {
			return hex.EncodeToString(derived)
		}
	}
	return ""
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

func watchPluginChangedForReconcile(ctx context.Context, pool *db.Pool, pipeline *reconcile.Pipeline, logger *zap.Logger) {
	if pool == nil || pool.Pool == nil || pipeline == nil {
		return
	}
	for {
		if ctx.Err() != nil {
			return
		}
		conn, err := pool.Acquire(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
			}
			continue
		}
		if _, err := conn.Exec(ctx, `LISTEN urmail_plugin_changed`); err != nil {
			conn.Release()
			if ctx.Err() != nil {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
			}
			continue
		}
		for {
			if _, err := conn.Conn().WaitForNotification(ctx); err != nil {
				if ctx.Err() != nil {
					conn.Release()
					return
				}
				if logger != nil {
					logger.Debug("plugin route reconcile listener reconnecting", zap.Error(err))
				}
				break
			}
			pipeline.Trigger()
		}
		conn.Release()
	}
}

func localLoopbackBaseURL(listenAddr string) string {
	host, port, err := net.SplitHostPort(strings.TrimSpace(listenAddr))
	if err != nil || port == "" {
		return "http://127.0.0.1:8080"
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port)
}
