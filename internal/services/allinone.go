package services

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"

	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/test/bufconn"

	"github.com/bushixiucai/urmail/internal/platform/grpcx"
	"github.com/bushixiucai/urmail/internal/platform/principal"
	"github.com/bushixiucai/urmail/internal/services/gateway"
)

// AllInOneConfig configures the default single-process all-in-one deployment
// where all v2 services run in-process over an internal bufconn gRPC bus.
type AllInOneConfig struct {
	ListenAddr          string
	DatabaseURL         string
	PlatformDatabaseURL string
	UrmaildBaseURL      string
	PrincipalSecret     string
	APIKeyPepper        string
	BufconnSize         int
	Logger              *zap.Logger
}

// AllInOne runs the gateway HTTP entrypoint together with all backend v2
// services in a single process, connected via an in-memory bufconn gRPC server.
type AllInOne struct {
	cfg        AllInOneConfig
	logger     *zap.Logger
	signer     principal.Signer
	lis        *bufconn.Listener
	grpcServer *grpc.Server
	gateway    *gateway.Service
	backends   []Service

	mu   sync.Mutex
	conn *grpc.ClientConn
}

// DatabaseURLForService resolves the PostgreSQL connection string for a
// specific service by checking URMAIL_DATABASE_URL_<SERVICE> first and falling
// back to defaultURL (or URMAIL_DATABASE_URL if defaultURL is empty).
func DatabaseURLForService(serviceName, defaultURL string) string {
	envKey := "URMAIL_DATABASE_URL_" + strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(serviceName), "-", "_"))
	if v := strings.TrimSpace(os.Getenv(envKey)); v != "" {
		return v
	}
	if strings.TrimSpace(defaultURL) != "" {
		return defaultURL
	}
	return strings.TrimSpace(os.Getenv("URMAIL_DATABASE_URL"))
}

// NewAllInOne constructs an AllInOne runtime with an in-process bufconn gRPC
// server, all backend services, and the HTTP gateway.
func NewAllInOne(cfg AllInOneConfig) (*AllInOne, error) {
	logger := cfg.Logger
	if logger == nil {
		logger = zap.NewNop()
	}

	var signer principal.Signer
	if cfg.PrincipalSecret != "" {
		var err error
		signer, err = principal.NewHMACSigner("v1", []byte(cfg.PrincipalSecret))
		if err != nil {
			return nil, fmt.Errorf("allinone: init principal signer: %w", err)
		}
	}

	var serverOpts []grpc.ServerOption
	if signer != nil {
		serverOpts = append(serverOpts, grpc.UnaryInterceptor(grpcx.UnaryServerInterceptor(signer, grpcx.WithAllowAnonymous(true))))
	}
	grpcSrv := grpc.NewServer(serverOpts...)
	lis := grpcx.ListenBufconn(cfg.BufconnSize)

	backends := make([]Service, 0, len(orderedNames)-1)
	for _, name := range orderedNames {
		if name == "gateway" {
			continue
		}
		svc, err := New(name, Config{
			ServiceName:     name,
			DatabaseURL:     DatabaseURLForService(name, cfg.DatabaseURL),
			PrincipalSecret: cfg.PrincipalSecret,
			Logger:          logger.Named(name),
		})
		if err != nil {
			_ = lis.Close()
			return nil, fmt.Errorf("allinone: init %s: %w", name, err)
		}
		if gs, ok := svc.(GRPCService); ok {
			gs.RegisterGRPC(grpcSrv)
		}
		backends = append(backends, svc)
	}

	gwSvc, err := New("gateway", Config{
		ServiceName:         "gateway",
		ListenAddr:          cfg.ListenAddr,
		DatabaseURL:         DatabaseURLForService("gateway", cfg.DatabaseURL),
		PlatformDatabaseURL: cfg.PlatformDatabaseURL,
		UrmaildBaseURL:      cfg.UrmaildBaseURL,
		PrincipalSecret:     cfg.PrincipalSecret,
		APIKeyPepper:        cfg.APIKeyPepper,
		Logger:              logger.Named("gateway"),
	})
	if err != nil {
		_ = lis.Close()
		return nil, fmt.Errorf("allinone: init gateway: %w", err)
	}
	gw, ok := gwSvc.(*gateway.Service)
	if !ok {
		_ = lis.Close()
		return nil, fmt.Errorf("allinone: unexpected gateway type %T", gwSvc)
	}

	return &AllInOne{
		cfg:        cfg,
		logger:     logger,
		signer:     signer,
		lis:        lis,
		grpcServer: grpcSrv,
		gateway:    gw,
		backends:   backends,
	}, nil
}

// Gateway returns the HTTP gateway service instance.
func (a *AllInOne) Gateway() *gateway.Service {
	return a.gateway
}

// Services returns a copy of the backend service instances.
func (a *AllInOne) Services() []Service {
	out := make([]Service, len(a.backends))
	copy(out, a.backends)
	return out
}

// BufconnListener returns the in-process bufconn listener.
func (a *AllInOne) BufconnListener() *bufconn.Listener {
	return a.lis
}

// Dial returns a cached gRPC ClientConn connected to the in-process bufconn
// gRPC server with automatic Principal propagation when configured.
func (a *AllInOne) Dial() (*grpc.ClientConn, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.conn != nil {
		return a.conn, nil
	}
	var opts []grpc.DialOption
	if a.signer != nil {
		opts = append(opts, grpc.WithUnaryInterceptor(grpcx.UnaryClientInterceptor(a.signer)))
	}
	conn, err := grpcx.DialBufconn(a.lis, opts...)
	if err != nil {
		return nil, err
	}
	a.conn = conn
	return conn, nil
}

// Health verifies readiness of the gateway and all backend services.
func (a *AllInOne) Health(ctx context.Context) error {
	if err := a.gateway.Health(ctx); err != nil {
		return fmt.Errorf("gateway: %w", err)
	}
	for _, svc := range a.backends {
		if err := svc.Health(ctx); err != nil {
			return fmt.Errorf("%s: %w", svc.Name(), err)
		}
	}
	return nil
}

// Run starts the in-process gRPC bus, all backend services, and the HTTP
// gateway, blocking until ctx is cancelled or a component fails.
func (a *AllInOne) Run(ctx context.Context) error {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	total := len(a.backends) + 2
	errCh := make(chan error, total)

	go func() {
		a.logger.Info("all-in-one gRPC bufconn server started")
		if err := a.grpcServer.Serve(a.lis); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			errCh <- fmt.Errorf("grpc server: %w", err)
			return
		}
		errCh <- nil
	}()

	for _, svc := range a.backends {
		s := svc
		go func() {
			if err := s.Run(runCtx); err != nil && !errors.Is(err, context.Canceled) {
				errCh <- fmt.Errorf("%s: %w", s.Name(), err)
				return
			}
			errCh <- nil
		}()
	}

	go func() {
		if err := a.gateway.Run(runCtx); err != nil && !errors.Is(err, context.Canceled) {
			errCh <- fmt.Errorf("gateway: %w", err)
			return
		}
		errCh <- nil
	}()

	var firstErr error
	select {
	case err := <-errCh:
		if err != nil {
			firstErr = err
		}
		cancel()
	case <-ctx.Done():
	}

	a.mu.Lock()
	if a.conn != nil {
		_ = a.conn.Close()
		a.conn = nil
	}
	a.mu.Unlock()

	a.grpcServer.GracefulStop()

	remaining := total - 1
	if firstErr == nil && ctx.Err() != nil {
		remaining = total
	}
	for i := 0; i < remaining; i++ {
		if err := <-errCh; err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
