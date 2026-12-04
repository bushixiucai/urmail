// Package provisioning implements the v2 provisioning service skeleton.
package provisioning

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"go.uber.org/zap"
)

// Options configures a provisioning Service instance.
type Options struct {
	ListenAddr      string
	DatabaseURL     string
	PrincipalSecret string
	Logger          *zap.Logger
}

// Service implements the provisioning service lifecycle.
type Service struct {
	listenAddr      string
	databaseURL     string
	principalSecret string
	logger          *zap.Logger
}

// New constructs a provisioning Service.
func New(opts Options) (*Service, error) {
	logger := opts.Logger
	if logger == nil {
		logger = zap.NewNop()
	}
	return &Service{
		listenAddr:      strings.TrimSpace(opts.ListenAddr),
		databaseURL:     opts.DatabaseURL,
		principalSecret: opts.PrincipalSecret,
		logger:          logger,
	}, nil
}

// Name returns the service identifier.
func (s *Service) Name() string {
	return "provisioning"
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
		_, _ = w.Write([]byte(`{"status":"ok","service":"provisioning"}`))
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
