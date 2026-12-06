// Package identity implements the v2 identity service skeleton.
package identity

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/bushixiucai/urmail/internal/platform/principal"
	"github.com/bushixiucai/urmail/internal/services/identity/oauth"
)

// Options configures an identity Service instance.
type Options struct {
	ListenAddr      string
	DatabaseURL     string
	PrincipalSecret string
	OAuth           *oauth.Service
	Signer          principal.Signer
	Logger          *zap.Logger
}

// Service implements the identity service lifecycle.
type Service struct {
	listenAddr      string
	databaseURL     string
	principalSecret string
	oauth           *oauth.Service
	signer          principal.Signer
	logger          *zap.Logger
}

// New constructs an identity Service.
func New(opts Options) (*Service, error) {
	logger := opts.Logger
	if logger == nil {
		logger = zap.NewNop()
	}
	signer := opts.Signer
	if signer == nil && strings.TrimSpace(opts.PrincipalSecret) != "" {
		var err error
		signer, err = principal.NewHMACSigner("identity", []byte(opts.PrincipalSecret))
		if err != nil {
			return nil, err
		}
	}
	return &Service{
		listenAddr:      strings.TrimSpace(opts.ListenAddr),
		databaseURL:     opts.DatabaseURL,
		principalSecret: opts.PrincipalSecret,
		oauth:           opts.OAuth,
		signer:          signer,
		logger:          logger,
	}, nil
}

// Name returns the service identifier.
func (s *Service) Name() string {
	return "identity"
}

// Health reports whether the service is healthy.
func (s *Service) Health(ctx context.Context) error {
	return ctx.Err()
}

// Run starts the service and blocks until ctx is cancelled.
func (s *Service) Run(ctx context.Context) error {
	if s.listenAddr == "" {
		s.logger.Info("service started", zap.String("service", s.Name()))
		<-ctx.Done()
		return nil
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok","service":"identity"}`))
	})

	srv := &http.Server{
		Addr:              s.listenAddr,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		s.logger.Info("service listening", zap.String("service", s.Name()), zap.String("addr", s.listenAddr))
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
