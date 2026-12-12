// Package gateway implements the v2 API gateway service.
package gateway

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	openapiv1 "github.com/bushixiucai/urmail/api/open/v1"
	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/platform/principal"
	"github.com/bushixiucai/urmail/internal/platform/problem"
	"github.com/bushixiucai/urmail/internal/platform/resourcetoken"
	"github.com/bushixiucai/urmail/internal/services/integration/catalog"
	"github.com/bushixiucai/urmail/internal/services/integration/outbox"
	"github.com/bushixiucai/urmail/internal/services/integration/pipeline"
	"github.com/bushixiucai/urmail/internal/services/integration/remote"
	mailsync "github.com/bushixiucai/urmail/internal/services/mailbox/sync"
	"github.com/bushixiucai/urmail/internal/services/mcp"
)

const defaultListenAddr = ":8080"

// Options configures a gateway Service instance.
type Options struct {
	ListenAddr          string
	DatabaseURL         string
	PlatformDatabaseURL string
	UrmaildBaseURL      string
	PrincipalSecret     string
	APIKeyPepper        string
	AgentSocket         string
	CosignPublicKey     string
	CosignStrict        bool
	Logger              *zap.Logger
	OpenAPI             *OpenAPIDeps
	OAuthBrowser        *OAuthBrowserHandler
	ClientBFF           *ClientBFFHandler
	MCP                 *mcp.Server
	MCPResourceBaseURL  string
	CoreVersion         string
	BundledPluginsDir   string
	UrmaildTransport    http.RoundTripper
	// PipelineMail 为 M4 邮件管线打开邮箱会话（IMAP master 登录）；为空时需要读写邮箱的阶段不会成功。
	PipelineMail pipeline.MailAccess
	// Remote 是远程 Provider 运行时（M3）：验证 urp_rmt. 回调令牌并提供凭据换令牌；nil 时这两项不可用。
	Remote *remote.Service
	// MCPPluginTools 把应用声明的 MCP 工具（mcp.tool@1）接入默认 MCP 服务器；nil 时不暴露应用工具。
	MCPPluginTools mcp.PluginToolProvider
}

// Service implements the gateway HTTP entrypoint.
type Service struct {
	listenAddr         string
	databaseURL        string
	urmaildBaseURL     string
	urmaildTransport   http.RoundTripper
	signer             principal.Signer
	logger             *zap.Logger
	openAPI            *OpenAPIDeps
	oauthBrowser       *OAuthBrowserHandler
	clientBFF          *ClientBFFHandler
	mcpServer          *mcp.Server
	mcpResourceBaseURL string
	coreVersion        string
	bundledPluginsDir  string
	pool               *pgxpool.Pool
	platformPool       *pgxpool.Pool
	relay              *outbox.Relay
	router             *gin.Engine
	// pluginDegraded is set when boot compatibility handling tolerated an extension failure.
	pluginDegraded atomic.Bool
	pipelineMail   pipeline.MailAccess
}

// New constructs a gateway Service with /healthz, /readyz, and /api/open/v1/meta routes.
func New(opts Options) (*Service, error) {
	logger := opts.Logger
	if logger == nil {
		logger = zap.NewNop()
	}

	addr := strings.TrimSpace(opts.ListenAddr)
	if addr == "" {
		addr = defaultListenAddr
	}

	var signer principal.Signer
	if opts.PrincipalSecret != "" {
		var err error
		signer, err = principal.NewHMACSigner("v1", []byte(opts.PrincipalSecret))
		if err != nil {
			return nil, err
		}
	}

	coreVer := contracts.NormalizeCoreVersion(opts.CoreVersion)
	opts.CoreVersion = coreVer

	openAPI := opts.OpenAPI
	var (
		pool         *pgxpool.Pool
		platformPool *pgxpool.Pool
		relay        *outbox.Relay
	)
	if openAPI == nil && strings.TrimSpace(opts.DatabaseURL) != "" {
		bootCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var err error
		openAPI, pool, platformPool, relay, err = bootstrapFromDatabase(bootCtx, opts, signer, logger)
		if err != nil {
			return nil, err
		}
	}
	if openAPI != nil {
		if openAPI.Plugins != nil {
			openAPI.Plugins.SetCoreVersion(coreVer)
		}
	}

	oauthBrowser := opts.OAuthBrowser
	if oauthBrowser == nil {
		var resolver func(ctx context.Context, r *http.Request) (*principal.Principal, error)
		if openAPI != nil {
			resolver = openAPI.SessionResolver
		}
		oauthBrowser = NewOAuthBrowserHandler(OAuthBrowserOptions{
			SessionResolver: resolver,
		})
	}

	clientBFF := opts.ClientBFF
	if clientBFF == nil {
		var err error
		clientBFF, err = newDefaultClientBFFHandler(opts.PrincipalSecret)
		if err != nil {
			return nil, err
		}
	}

	mcpServer := opts.MCP
	if mcpServer == nil {
		mcpServer = mcp.NewServer(mcp.ServerConfig{
			ServerName:  "urmail-mcp",
			PluginTools: opts.MCPPluginTools,
		})
	}

	bundledPluginsDir := strings.TrimSpace(opts.BundledPluginsDir)
	if bundledPluginsDir == "" && openAPI != nil {
		bundledPluginsDir = strings.TrimSpace(openAPI.BundledPluginsDir)
	}
	if bundledPluginsDir == "" {
		bundledPluginsDir = strings.TrimSpace(os.Getenv("URMAIL_BUILTIN_PLUGINS_DIR"))
	}
	if bundledPluginsDir == "" {
		bundledPluginsDir = catalog.DefaultBundledDir
	}

	s := &Service{
		listenAddr:         addr,
		databaseURL:        opts.DatabaseURL,
		urmaildBaseURL:     strings.TrimRight(strings.TrimSpace(opts.UrmaildBaseURL), "/"),
		signer:             signer,
		logger:             logger,
		openAPI:            openAPI,
		oauthBrowser:       oauthBrowser,
		clientBFF:          clientBFF,
		mcpServer:          mcpServer,
		mcpResourceBaseURL: opts.MCPResourceBaseURL,
		coreVersion:        coreVer,
		bundledPluginsDir:  bundledPluginsDir,
		urmaildTransport:   opts.UrmaildTransport,
		pool:               pool,
		platformPool:       platformPool,
		relay:              relay,
		pipelineMail:       opts.PipelineMail,
	}
	s.router = s.buildRouter()
	return s, nil
}

// Name returns the service identifier.
func (s *Service) Name() string {
	return "gateway"
}

// Health checks whether the gateway service is ready to serve traffic.
func (s *Service) Health(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.pool != nil {
		return s.pool.Ping(ctx)
	}
	return nil
}

// Router returns the underlying gin.Engine for testing or embedding.
func (s *Service) Router() *gin.Engine {
	return s.router
}

// Run starts the HTTP server and blocks until ctx is canceled or the server fails.
func (s *Service) Run(ctx context.Context) error {
	defer s.Close()
	s.StartBackground(ctx)

	srv := &http.Server{
		Addr:              s.listenAddr,
		Handler:           s.router,
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 2)
	go func() {
		s.logger.Info("gateway listening", zap.String("addr", s.listenAddr))
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	var unixSrv *http.Server
	if sockPath := strings.TrimSpace(os.Getenv("URMAIL_GATEWAY_PLUGIN_SOCKET")); sockPath != "" {
		//nolint:gosec // sockPath is operator-configured via URMAIL_GATEWAY_PLUGIN_SOCKET
		_ = os.MkdirAll(filepath.Dir(sockPath), 0o750)
		//nolint:gosec // sockPath is operator-configured via URMAIL_GATEWAY_PLUGIN_SOCKET
		_ = os.Remove(sockPath)
		ln, lerr := (&net.ListenConfig{}).Listen(ctx, "unix", sockPath)
		if lerr != nil {
			return lerr
		}
		//nolint:gosec // sockPath is operator-configured via URMAIL_GATEWAY_PLUGIN_SOCKET
		_ = os.Chmod(sockPath, 0o660)
		unixSrv = &http.Server{Handler: NewPluginSocketHandler(s.router), ReadHeaderTimeout: 10 * time.Second}
		go func() {
			s.logger.Info("gateway plugin unix socket listening", zap.String("path", sockPath))
			if err := unixSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errCh <- err
			}
		}()
	}

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if unixSrv != nil {
			_ = unixSrv.Shutdown(shutdownCtx)
		}
		if err := srv.Shutdown(shutdownCtx); err != nil {
			return err
		}
		return <-errCh
	}
}

// StartBackground starts gateway background workers (such as the outbox relay).
func (s *Service) StartBackground(ctx context.Context) {
	s.startPluginExt(ctx)
	s.startPipeline(ctx)              // 邮件管线（M4）：after_store / 规则 / 附件扫描 / 归档导出
	s.startCollectionMaintenance(ctx) // 集合保留期清理（M1-E，每日一次）
	if s.openAPI != nil && s.openAPI.pluginEvents != nil {
		for range 2 {
			go s.runPluginEventDeliveries(ctx)
		}
	}
	if s.openAPI != nil && s.openAPI.PluginHost != nil {
		if ai, ok := s.openAPI.PluginHost.AI.(*mailSummaryService); ok {
			go func() {
				tick := time.NewTicker(time.Minute)
				defer tick.Stop()
				for {
					select {
					case <-ctx.Done():
						return
					case <-tick.C:
						if e := ai.tasks.RecoverDue(ctx); e != nil && ctx.Err() == nil {
							s.logger.Warn("AI receipt recovery incomplete")
						}
					}
				}
			}()
		}
	}
	if s.openAPI != nil && s.openAPI.PluginHost != nil && s.openAPI.PluginHost.Notifications != nil {
		for range 4 {
			go s.runNotificationDeliveries(ctx, s.openAPI.PluginHost)
		}
	}
	if s.relay != nil {
		go func() {
			if err := s.relay.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
				s.logger.Warn("outbox relay stopped", zap.Error(err))
			}
		}()
	}
}

// StartCatalogScheduler starts the periodic catalog sync and safe auto-update scheduler.
func (s *Service) StartCatalogScheduler(ctx context.Context) {
	if s == nil || s.openAPI == nil || s.openAPI.Catalog == nil {
		return
	}
	sched := catalog.NewScheduler(catalog.SchedulerConfig{
		Catalog:     s.openAPI.Catalog,
		Plugins:     s.openAPI.Plugins,
		Auditor:     s.openAPI.PluginAuditor,
		CoreVersion: s.coreVersion,
		BundledDir:  s.openAPI.BundledPluginsDir,
		Logger:      s.logger.Named("catalog-scheduler"),
	})
	go sched.Run(ctx)
}

// Close releases database connection pools held by the gateway service.
func (s *Service) Close() {
	if s.pool != nil {
		s.pool.Close()
	}
	if s.platformPool != nil && s.platformPool != s.pool {
		s.platformPool.Close()
	}
}

// MountRoutes mounts gateway HTTP routes onto an existing gin.Engine without
// the /api/v1 reverse proxy or NoRoute fallback.
func (s *Service) MountRoutes(r *gin.Engine) {
	if r == nil {
		return
	}
	s.mountRoutes(r, false)
}

func (s *Service) buildRouter() *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	r.Use(gin.Recovery())
	s.mountRoutes(r, true)
	return r
}

func (s *Service) mountRoutes(r *gin.Engine, includeProxyAndNoRoute bool) {

	r.GET("/healthz", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{
			"status":  "ok",
			"service": s.Name(),
		})
	})

	r.GET("/readyz", func(c *gin.Context) {
		if err := s.Health(c.Request.Context()); err != nil {
			problem.Write(c, problem.New(
				http.StatusServiceUnavailable,
				"SERVICE_UNAVAILABLE",
				"Service Unavailable",
				"database unavailable",
			))
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"status":  "ready",
			"service": s.Name(),
		})
	})

	if s.oauthBrowser != nil {
		r.GET("/oauth/authorize", s.oauthBrowser.HandleAuthorize)
		r.GET("/.well-known/oauth-authorization-server", s.oauthBrowser.HandleAuthorizationServerMetadata)
		r.GET("/.well-known/oauth-protected-resource", s.oauthBrowser.HandleProtectedResourceMetadata)
	}

	if s.clientBFF != nil {
		clientV1 := r.Group("/api/client/v1")
		clientV1.Use(func(c *gin.Context) {
			if _, ok := principal.FromContext(c.Request.Context()); !ok && s.openAPI != nil {
				if p, ok := s.tryResolvePrincipal(c); ok {
					c.Request = c.Request.WithContext(principal.WithContext(c.Request.Context(), p))
				}
			}
			c.Next()
		})
		s.clientBFF.RegisterRoutes(clientV1)
	}

	if includeProxyAndNoRoute && s.urmaildBaseURL != "" {
		if targetURL, err := url.Parse(s.urmaildBaseURL); err == nil {
			proxy := &httputil.ReverseProxy{
				Rewrite: func(pr *httputil.ProxyRequest) {
					origHost := pr.In.Host
					pr.SetURL(targetURL)
					pr.SetXForwarded()
					pr.Out.Host = origHost
					if origHost != "" && pr.Out.Header.Get("X-Forwarded-Host") == "" {
						pr.Out.Header.Set("X-Forwarded-Host", origHost)
					}
				},
			}
			if s.urmaildTransport != nil {
				proxy.Transport = s.urmaildTransport
			}
			proxy.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, proxyErr error) {
				s.logger.Warn("urmaild proxy error", zap.Error(proxyErr))
				w.Header().Set("Content-Type", "application/problem+json")
				w.WriteHeader(http.StatusBadGateway)
				_, _ = w.Write([]byte(`{"type":"about:blank","title":"Bad Gateway","status":502,"code":"BAD_GATEWAY","detail":"upstream urmaild unavailable"}`))
			}

			v1 := r.Group("/api/v1")
			v1.Any("/*path", func(c *gin.Context) {
				if s.openAPI != nil && s.signer != nil && strings.TrimSpace(c.GetHeader("X-UrMail-Principal")) == "" {
					if p, ok := s.tryResolvePrincipal(c); ok {
						if tok, signErr := s.signer.Sign(p); signErr == nil {
							c.Request.Header.Set("X-UrMail-Principal", tok)
						}
					}
				}
				proxy.ServeHTTP(&proxyResponseWriter{w: c.Writer}, c.Request)
			})
		} else {
			s.logger.Warn("invalid UrmaildBaseURL, /api/v1 proxy disabled", zap.String("url", s.urmaildBaseURL), zap.Error(err))
		}
	}

	if s.mcpServer != nil {
		r.POST("/mcp", s.mcpServer.HandleHTTP(mcp.HTTPTransportConfig{
			ResourceBaseURL: s.mcpResourceBaseURL,
			Authenticator: func(_ context.Context, req *http.Request) (principal.Principal, error) {
				if s.openAPI == nil {
					return principal.Principal{}, errors.New("gateway: auth unavailable")
				}
				gc := &gin.Context{Request: req}
				p, ok := s.tryResolvePrincipal(gc)
				if !ok {
					return principal.Principal{}, errors.New("gateway: unauthorized")
				}
				return p, nil
			},
		}))
	}

	openV1 := r.Group("/api/open/v1")
	openV1.GET("/meta", s.handleOpenMeta)
	openV1.GET("/openapi.yaml", func(c *gin.Context) {
		c.Data(http.StatusOK, "application/yaml; charset=utf-8", openapiv1.OpenAPISpec)
	})
	if s.openAPI != nil {
		s.registerOpenAPI(openV1, s.openAPI)
		if s.openAPI.PluginHost != nil {
			RegisterPluginHostRoutes(r.Group("/api/plugin/v1"), *s.openAPI.PluginHost)
		}
		if s.openAPI.PluginHostControl != nil {
			RegisterPluginHostControlRoutes(r.Group("/api/plugin/v1/_host"), *s.openAPI.PluginHostControl)
		}
	}

	if includeProxyAndNoRoute {
		r.NoRoute(func(c *gin.Context) {
			problem.Write(c, problem.NotFound("NOT_FOUND", "Not Found", "route not found"))
		})
	}
}

func (s *Service) handleOpenMeta(c *gin.Context) {
	resp := gin.H{
		"api":     "open/v1",
		"service": s.Name(),
		"status":  "ok",
	}

	if token := strings.TrimSpace(c.GetHeader("X-UrMail-Principal")); token != "" {
		if s.signer == nil {
			problem.Write(c, problem.Unauthorized(
				"PRINCIPAL_UNAVAILABLE",
				"Unauthorized",
				"principal verification is not configured",
			))
			return
		}
		p, err := s.signer.Verify(token, time.Now())
		if err != nil {
			problem.Write(c, problem.Unauthorized(
				"INVALID_PRINCIPAL",
				"Unauthorized",
				err.Error(),
			))
			return
		}
		resp["tenant_id"] = p.TenantID
		resp["user_id"] = p.UserID
		resp["auth_type"] = p.AuthType
		resp["role"] = p.Role
	} else if s.openAPI != nil {
		if p, ok := s.tryResolvePrincipal(c); ok {
			resp["tenant_id"] = p.TenantID
			resp["user_id"] = p.UserID
			resp["auth_type"] = p.AuthType
			resp["role"] = p.Role
		}
	}

	c.JSON(http.StatusOK, resp)
}

func newDefaultClientBFFHandler(principalSecret string) (*ClientBFFHandler, error) {
	var cursorKey, ticketKey [32]byte
	if strings.TrimSpace(principalSecret) != "" {
		cursorKey = sha256.Sum256([]byte("urmail-client-cursor:" + principalSecret))
		ticketKey = sha256.Sum256([]byte("urmail-client-ticket:" + principalSecret))
	} else {
		_, _ = rand.Read(cursorKey[:])
		_, _ = rand.Read(ticketKey[:])
	}
	codec, err := mailsync.NewCodec(cursorKey[:])
	if err != nil {
		return nil, err
	}
	ticketSigner, err := resourcetoken.NewSigner(ticketKey[:])
	if err != nil {
		return nil, err
	}
	return NewClientBFFHandler(ClientBFFDeps{
		CursorCodec:  codec,
		TicketSigner: ticketSigner,
		SyncBackend:  &defaultClientSyncBackend{},
		DeviceStore:  &defaultClientDeviceStore{devices: make(map[int64]map[string]DeviceRegistration)},
	})
}

type defaultClientSyncBackend struct{}

func (b *defaultClientSyncBackend) Delta(_ context.Context, query DeltaQuery) (DeltaResult, error) {
	return DeltaResult{
		NextCursor: mailsync.NewCompositeCursor(query.ProfileID, time.Now().UTC()),
		Changes:    []SyncChangeItem{},
	}, nil
}

func (b *defaultClientSyncBackend) ApplyBatch(_ context.Context, profileID int64, ops []SyncBatchOperation) (BatchResult, error) {
	results := make([]SyncBatchOperationResult, 0, len(ops))
	for _, op := range ops {
		results = append(results, SyncBatchOperationResult{
			OpID:      op.OpID,
			Status:    "not_found",
			ErrorCode: "MESSAGE_NOT_FOUND",
		})
	}
	return BatchResult{
		Results:    results,
		NextCursor: mailsync.NewCompositeCursor(profileID, time.Now().UTC()),
	}, nil
}

type defaultClientDeviceStore struct {
	mu      sync.Mutex
	devices map[int64]map[string]DeviceRegistration
}

func (s *defaultClientDeviceStore) RegisterDevice(_ context.Context, profileID int64, req RegisterDeviceRequest) (DeviceRegistration, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.devices[profileID] == nil {
		s.devices[profileID] = make(map[string]DeviceRegistration)
	}
	reg := DeviceRegistration{
		AccountProfileID: profileID,
		DeviceID:         req.DeviceID,
		Platform:         req.Platform,
		DeviceName:       req.DeviceName,
		AppVersion:       req.AppVersion,
		PushProvider:     req.PushProvider,
		RegisteredAt:     time.Now().UTC(),
	}
	s.devices[profileID][req.DeviceID] = reg
	return reg, nil
}

func (s *defaultClientDeviceStore) DeleteDevice(_ context.Context, profileID int64, deviceID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.devices[profileID] != nil {
		if _, ok := s.devices[profileID][deviceID]; ok {
			delete(s.devices[profileID], deviceID)
			return nil
		}
	}
	return ErrDeviceNotFound
}

// proxyResponseWriter adapts gin.ResponseWriter for httputil.ReverseProxy without
// exposing gin's panicking CloseNotify wrapper when backed by httptest.ResponseRecorder.
type proxyResponseWriter struct {
	w gin.ResponseWriter
}

func (p *proxyResponseWriter) Header() http.Header         { return p.w.Header() }
func (p *proxyResponseWriter) Write(b []byte) (int, error) { return p.w.Write(b) }
func (p *proxyResponseWriter) WriteHeader(statusCode int)  { p.w.WriteHeader(statusCode) }
func (p *proxyResponseWriter) Flush()                      { p.w.Flush() }

// NewPluginSocketHandler restricts the plugin-host Unix socket to plugin API
// and OAuth token endpoints, blocking access to console/admin/mailbox routes.
//
// Requests accepted here are marked (via a private request-context key that no network
// client can forge) so that the _host control plane can refuse anything that did not
// arrive over this socket.
func NewPluginSocketHandler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := path.Clean("/" + strings.TrimPrefix(r.URL.Path, "/"))
		if p != "/api/open/v1/oauth/token" && !strings.HasPrefix(p, "/api/plugin/v1/") {
			http.NotFound(w, r)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), pluginSocketRequestKey{}, true)))
	})
}

type pluginSocketRequestKey struct{}

func isPluginSocketRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	v, _ := r.Context().Value(pluginSocketRequestKey{}).(bool)
	return v
}

// pluginSocketOnlyMiddleware answers 404 to every request that did not come through
// NewPluginSocketHandler.
func pluginSocketOnlyMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !isPluginSocketRequest(c.Request) {
			problem.Write(c, problem.NotFound("NOT_FOUND", "Not Found", "route not found"))
			c.Abort()
			return
		}
		c.Next()
	}
}
