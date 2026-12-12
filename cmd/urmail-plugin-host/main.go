// urmail-plugin-host is the single-container Extism/wazero WASM plugin host
// for urMail. It serves declared plugin routes, verifies and dispatches
// internal events and actions, runs on_tick schedulers, and hot-reloads
// plugins via PostgreSQL LISTEN/NOTIFY.
package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/pluginhost"
	"github.com/bushixiucai/urmail/internal/services/identity/sso"
	_ "github.com/bushixiucai/urmail/internal/services/integration/appext/hostops"        // 登记 core:jobs@1 / core:broker@1 转发 op（M1-C）
	_ "github.com/bushixiucai/urmail/internal/services/integration/collections/pluginops" // 登记 core:collections@1 转发 op（M1-A）
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	_ "github.com/bushixiucai/urmail/internal/services/workspace/pluginops" // 登记 core:workspace@1 转发 op（M1-B）
)

var version = "dev"

func main() {
	os.Exit(run())
}

func run() int {
	listenAddr := flag.String("listen", envOrDefault("URMAIL_PLUGIN_HOST_LISTEN", ":18082"), "HTTP listen address")
	gatewayURL := flag.String("gateway-url", envOrDefault("URMAIL_GATEWAY_URL", "http://urmaild:8080"), "urmaild gateway base URL")
	databaseURL := flag.String("database-url", strings.TrimSpace(os.Getenv("URMAIL_DATABASE_URL")), "PostgreSQL connection URL")
	internalSecret := flag.String("internal-secret", os.Getenv("URMAIL_PLUGIN_INTERNAL_SECRET"), "legacy shared secret (urp_host. token signing, KV key fallback; also the fallback for the hook/control secrets)")
	proxyURL := flag.String("outbound-proxy", strings.TrimSpace(os.Getenv("URMAIL_OUTBOUND_PROXY_URL")), "optional HTTP proxy URL for plugin outbound requests")
	reconcileStr := flag.String("reconcile-interval", envOrDefault("URMAIL_PLUGIN_RECONCILE_INTERVAL", "30s"), "fallback plugin reconciliation interval")
	flag.Parse()

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	// Secret split (D10): the control-plane secret authenticates this host to
	// the gateway, the hook secret authenticates inbound core/milter callers.
	// Both fall back to the legacy internal secret with a one-time warning.
	// The legacy secret itself keeps signing urp_host. tokens and acts as the
	// KV/config encryption fallback.
	getenv := func(key string) string {
		if key == pluginhost.EnvPluginInternalSecret {
			return *internalSecret // honors the -internal-secret flag override
		}
		return os.Getenv(key)
	}
	controlSecret, _ := pluginhost.ResolveScopedSecret(getenv, pluginhost.EnvPluginHostControlSecret, pluginhost.EnvPluginInternalSecret, logger)
	hookSecret, _ := pluginhost.ResolveScopedSecret(getenv, pluginhost.EnvPluginHookSecret, pluginhost.EnvPluginInternalSecret, logger)

	reconcileInterval, err := time.ParseDuration(*reconcileStr)
	if err != nil || reconcileInterval <= 0 {
		reconcileInterval = 30 * time.Second
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var (
		pool            *pgxpool.Pool
		source          pluginhost.PluginSource
		statusReporter  pluginhost.StatusReporter
		safeModeChecker pluginhost.SafeModeChecker
	)
	if gw := strings.TrimSpace(*gatewayURL); gw != "" {
		httpSource := &pluginhost.HTTPPluginSource{
			GatewayURL:      gw,
			InternalSecret:  controlSecret,
			ProxyURL:        *proxyURL,
			CoreVersion:     contracts.CoreVersion(),
			DefaultEventSec: []byte(*internalSecret),
			Logger:          logger,
		}
		source = httpSource
		statusReporter = httpSource
		safeModeChecker = httpSource
		logger.Info("using HTTPPluginSource", "gateway_url", gw)
	} else if *databaseURL != "" {
		pool, err = pgxpool.New(ctx, *databaseURL)
		if err != nil {
			logger.Error("failed to connect to PostgreSQL", "error", err)
			return 1
		}
		defer pool.Close()

		configPepper := firstNonEmpty(
			os.Getenv("URMAIL_PLUGIN_CONFIG_PEPPER"),
			os.Getenv("URMAIL_API_KEY_PEPPER"),
			os.Getenv("URMAIL_PRINCIPAL_SECRET"),
			*internalSecret,
		)
		var decryptor pluginhost.SecretDecryptor
		if configPepper != "" {
			decryptor = pepperConfigDecryptor{pepper: configPepper}
		}

		pgSource := &pluginhost.PGPluginSource{
			Pool:            pool,
			GatewayURL:      *gatewayURL,
			ProxyURL:        *proxyURL,
			Decryptor:       decryptor,
			DefaultEventSec: []byte(*internalSecret),
			CoreVersion:     contracts.CoreVersion(),
			Logger:          logger,
		}
		source = pgSource
		statusReporter = pgSource
		safeModeChecker = pgSource
		logger.Info("using PGPluginSource")
	}

	var statusCB pluginhost.StatusChangeCallback
	if statusReporter != nil {
		statusCB = func(pluginID, status, lastError string) {
			repCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if repErr := statusReporter.ReportStatus(repCtx, pluginID, status, lastError); repErr != nil {
				logger.Warn("failed to persist plugin status", "plugin_id", pluginID, "status", status, "error", repErr)
			}
		}
	}

	manager := pluginhost.NewHostManager(logger, statusCB)
	// host_call 转发网关时签名调用上下文，网关用同一个 control 密钥验签（EX-31，不引入新密钥）。
	manager.SetCallContextSecret([]byte(controlSecret))
	defer manager.Close(context.Background())
	if safeModeChecker != nil {
		manager.SetSafeModeChecker(safeModeChecker)
	}
	if recChecker, ok := source.(pluginhost.RecoveryModeChecker); ok {
		manager.SetRecoveryModeChecker(recChecker)
	}

	scheduler := pluginhost.NewScheduler(manager, logger)
	scheduler.Start(ctx)
	defer scheduler.Stop()

	if source != nil {
		watcher := pluginhost.NewWatcher(source, pool, manager, scheduler, reconcileInterval, logger)
		go watcher.Run(ctx)
	} else {
		logger.Warn("neither URMAIL_GATEWAY_URL nor URMAIL_DATABASE_URL is set; running without plugin watcher")
	}

	// /_internal/* is split by blast radius: the milter-facing endpoints
	// (hooks, filters, hook-actions, stage-policy) accept only the hook secret;
	// call / actions / lifecycle (and the events signing fallback) accept only
	// the control secret. A deployment that predates the split resolves both to
	// the legacy internal secret above.
	srv := pluginhost.NewServer(manager, pluginhost.ServerConfig{
		HookSecret:    []byte(hookSecret),
		ControlSecret: []byte(controlSecret),
		Logger:        logger,
	})

	httpServer := &http.Server{
		Addr:              *listenAddr,
		Handler:           srv,
		ReadHeaderTimeout: 10 * time.Second,
		// The host serves no SSE or long-poll endpoint (the SSE stream is a
		// client of the gateway, not served here), so global deadlines are
		// safe. ReadTimeout bounds slow request bodies (max 12 MiB);
		// WriteTimeout must exceed the longest wasm call budget (60s,
		// maxCallTimeout) plus queueing so legitimate slow plugin calls
		// finish while stalled clients cannot pin connections forever.
		ReadTimeout:    60 * time.Second,
		WriteTimeout:   90 * time.Second,
		IdleTimeout:    60 * time.Second,
		MaxHeaderBytes: 64 << 10,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("urmail-plugin-host listening", "addr", *listenAddr)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case <-ctx.Done():
		logger.Info("shutting down urmail-plugin-host")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(shutdownCtx)
		return 0
	case err := <-errCh:
		if err != nil {
			logger.Error("http server exited with error", "error", err)
			return 1
		}
		return 0
	}
}

func envOrDefault(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

type pepperConfigDecryptor struct {
	pepper string
}

func (d pepperConfigDecryptor) Decrypt(ciphertext []byte) ([]byte, error) {
	plain, err := plugin.DecryptPluginConfig(d.pepper, string(ciphertext))
	if err == nil {
		return plain, nil
	}
	key := sha256.Sum256([]byte(d.pepper))
	if c, cErr := sso.NewAESGCMCipher(key[:]); cErr == nil {
		if dec, dErr := c.Decrypt(strings.TrimSpace(string(ciphertext))); dErr == nil {
			return dec, nil
		}
	}
	return nil, err
}
