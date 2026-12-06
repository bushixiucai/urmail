// Package services defines the common v2 service lifecycle contract and registry.
package services

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"go.uber.org/zap"
	"google.golang.org/grpc"

	"github.com/bushixiucai/urmail/internal/services/ai"
	"github.com/bushixiucai/urmail/internal/services/compliance"
	"github.com/bushixiucai/urmail/internal/services/gateway"
	"github.com/bushixiucai/urmail/internal/services/identity"
	"github.com/bushixiucai/urmail/internal/services/integration"
	"github.com/bushixiucai/urmail/internal/services/mailbox"
	"github.com/bushixiucai/urmail/internal/services/messaging"
	"github.com/bushixiucai/urmail/internal/services/ops"
	"github.com/bushixiucai/urmail/internal/services/provisioning"
)

// ErrUnknownService is returned when a requested service name is not registered.
var ErrUnknownService = errors.New("services: unknown service")

// Service defines the lifecycle contract implemented by all v2 services.
type Service interface {
	Name() string
	Run(ctx context.Context) error
	Health(ctx context.Context) error
}

// GRPCService is an optional interface implemented by services that register
// internal gRPC handlers on a shared or standalone gRPC server.
type GRPCService interface {
	Service
	RegisterGRPC(s *grpc.Server)
}

// Config holds runtime configuration passed to a service constructor.
type Config struct {
	ServiceName         string
	ListenAddr          string
	GRPCListenAddr      string
	DatabaseURL         string
	PlatformDatabaseURL string
	UrmaildBaseURL      string
	PrincipalSecret     string
	APIKeyPepper        string
	Logger              *zap.Logger
}

// Constructor builds a Service from Config.
type Constructor func(cfg Config) (Service, error)

var orderedNames = []string{
	"gateway",
	"identity",
	"provisioning",
	"mailbox",
	"messaging",
	"ai",
	"compliance",
	"integration",
	"ops",
}

var registry = map[string]Constructor{
	"gateway": func(cfg Config) (Service, error) {
		return gateway.New(gateway.Options{
			ListenAddr:          cfg.ListenAddr,
			DatabaseURL:         cfg.DatabaseURL,
			PlatformDatabaseURL: cfg.PlatformDatabaseURL,
			UrmaildBaseURL:      cfg.UrmaildBaseURL,
			PrincipalSecret:     cfg.PrincipalSecret,
			APIKeyPepper:        cfg.APIKeyPepper,
			AgentSocket:         os.Getenv("URMAIL_AGENT_SOCKET"),
			CosignPublicKey:     os.Getenv("URMAIL_COSIGN_PUBLIC_KEY"),
			CosignStrict:        strings.EqualFold(strings.TrimSpace(os.Getenv("URMAIL_COSIGN_STRICT")), "true"),
			Logger:              cfg.Logger,
		})
	},
	"identity": func(cfg Config) (Service, error) {
		return identity.New(identity.Options{
			ListenAddr:      cfg.ListenAddr,
			DatabaseURL:     cfg.DatabaseURL,
			PrincipalSecret: cfg.PrincipalSecret,
			Logger:          cfg.Logger,
		})
	},
	"provisioning": func(cfg Config) (Service, error) {
		return provisioning.New(provisioning.Options{
			ListenAddr:      cfg.ListenAddr,
			GRPCListenAddr:  cfg.GRPCListenAddr,
			DatabaseURL:     cfg.DatabaseURL,
			PrincipalSecret: cfg.PrincipalSecret,
			Logger:          cfg.Logger,
		})
	},
	"mailbox": func(cfg Config) (Service, error) {
		return mailbox.New(mailbox.Options{
			ListenAddr:      cfg.ListenAddr,
			DatabaseURL:     cfg.DatabaseURL,
			PrincipalSecret: cfg.PrincipalSecret,
			Logger:          cfg.Logger,
		})
	},
	"messaging": func(cfg Config) (Service, error) {
		return messaging.New(messaging.Options{
			ListenAddr:      cfg.ListenAddr,
			GRPCListenAddr:  cfg.GRPCListenAddr,
			DatabaseURL:     cfg.DatabaseURL,
			PrincipalSecret: cfg.PrincipalSecret,
			Logger:          cfg.Logger,
		})
	},
	"ai": func(cfg Config) (Service, error) {
		return ai.New(ai.Options{
			ListenAddr:      cfg.ListenAddr,
			GRPCListenAddr:  cfg.GRPCListenAddr,
			DatabaseURL:     cfg.DatabaseURL,
			PrincipalSecret: cfg.PrincipalSecret,
			Logger:          cfg.Logger,
		})
	},
	"compliance": func(cfg Config) (Service, error) {
		return compliance.New(compliance.Options{
			ListenAddr:      cfg.ListenAddr,
			GRPCListenAddr:  cfg.GRPCListenAddr,
			DatabaseURL:     cfg.DatabaseURL,
			PrincipalSecret: cfg.PrincipalSecret,
			Logger:          cfg.Logger,
		})
	},
	"integration": func(cfg Config) (Service, error) {
		return integration.New(integration.Options{
			ListenAddr:      cfg.ListenAddr,
			GRPCListenAddr:  cfg.GRPCListenAddr,
			DatabaseURL:     cfg.DatabaseURL,
			PrincipalSecret: cfg.PrincipalSecret,
			Logger:          cfg.Logger,
		})
	},
	"ops": func(cfg Config) (Service, error) {
		return ops.New(ops.Options{
			ListenAddr:      cfg.ListenAddr,
			GRPCListenAddr:  cfg.GRPCListenAddr,
			DatabaseURL:     cfg.DatabaseURL,
			PrincipalSecret: cfg.PrincipalSecret,
			Logger:          cfg.Logger,
		})
	},
}

// Names returns a copy of all registered service names in canonical order.
func Names() []string {
	return slices.Clone(orderedNames)
}

// Lookup returns the constructor for the named service.
func Lookup(name string) (Constructor, bool) {
	ctor, ok := registry[name]
	return ctor, ok
}

// New constructs the named service with cfg.
func New(name string, cfg Config) (Service, error) {
	ctor, ok := registry[name]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownService, name)
	}
	if cfg.ServiceName == "" {
		cfg.ServiceName = name
	}
	if cfg.Logger == nil {
		cfg.Logger = zap.NewNop()
	}
	return ctor(cfg)
}
