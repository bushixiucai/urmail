// Package gateway implements the v2 API gateway service.
package gateway

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/bushixiucai/urmail/internal/platform/principal"
	"github.com/bushixiucai/urmail/internal/platform/problem"
)

const defaultListenAddr = ":8080"

// Options configures a gateway Service instance.
type Options struct {
	ListenAddr      string
	DatabaseURL     string
	PrincipalSecret string
	Logger          *zap.Logger
	OpenAPI         *OpenAPIDeps
}

// Service implements the gateway HTTP entrypoint.
type Service struct {
	listenAddr  string
	databaseURL string
	signer      principal.Signer
	logger      *zap.Logger
	openAPI     *OpenAPIDeps
	router      *gin.Engine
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

	s := &Service{
		listenAddr:  addr,
		databaseURL: opts.DatabaseURL,
		signer:      signer,
		logger:      logger,
		openAPI:     opts.OpenAPI,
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
	return ctx.Err()
}

// Router returns the underlying gin.Engine for testing or embedding.
func (s *Service) Router() *gin.Engine {
	return s.router
}

// Run starts the HTTP server and blocks until ctx is cancelled or the server fails.
func (s *Service) Run(ctx context.Context) error {
	srv := &http.Server{
		Addr:              s.listenAddr,
		Handler:           s.router,
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		s.logger.Info("gateway listening", zap.String("addr", s.listenAddr))
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			return err
		}
		return <-errCh
	}
}

func (s *Service) buildRouter() *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	r.Use(gin.Recovery())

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
				err.Error(),
			))
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"status":  "ready",
			"service": s.Name(),
		})
	})

	openV1 := r.Group("/api/open/v1")
	openV1.GET("/meta", s.handleOpenMeta)
	if s.openAPI != nil {
		s.registerOpenAPI(openV1, s.openAPI)
	}

	r.NoRoute(func(c *gin.Context) {
		problem.Write(c, problem.NotFound("NOT_FOUND", "Not Found", "route not found"))
	})

	return r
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
	}

	c.JSON(http.StatusOK, resp)
}
