// Command urmail is the single-binary multi-service entrypoint for urMail v2.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"go.uber.org/zap"

	"github.com/bushixiucai/urmail/internal/platform/grpcx"
	"github.com/bushixiucai/urmail/internal/services"
)

// version is stamped at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	cmd := grpcx.ModeAllInOne
	if len(os.Args) >= 2 {
		cmd = strings.TrimSpace(os.Args[1])
	}

	switch cmd {
	case "-h", "--help", "help":
		printUsage(os.Stdout)
		return
	case "-v", "--version", "version":
		fmt.Printf("urmail %s\n", version)
		return
	case "mcp":
		if err := runMCP(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "urmail mcp: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if err := run(cmd); err != nil {
		fmt.Fprintf(os.Stderr, "urmail %s: %v\n", cmd, err)
		os.Exit(1)
	}
}

func run(cmd string) error {
	logger, err := zap.NewProduction()
	if err != nil {
		return fmt.Errorf("init logger: %w", err)
	}
	defer func() { _ = logger.Sync() }()

	if cmd == grpcx.ModeAllInOne {
		aio, err := services.NewAllInOne(services.AllInOneConfig{
			ListenAddr:          os.Getenv("URMAIL_LISTEN_ADDR"),
			DatabaseURL:         os.Getenv("URMAIL_DATABASE_URL"),
			PlatformDatabaseURL: os.Getenv("URMAIL_DATABASE_URL_PLATFORM"),
			UrmaildBaseURL:      os.Getenv("URMAIL_URMAILD_URL"),
			PrincipalSecret:     os.Getenv("URMAIL_PRINCIPAL_SECRET"),
			APIKeyPepper:        os.Getenv("URMAIL_API_KEY_PEPPER"),
			Logger:              logger.Named("all-in-one"),
		})
		if err != nil {
			return err
		}

		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()

		logger.Info("starting urmail in all-in-one mode", zap.String("version", version))
		if err := aio.Run(ctx); err != nil {
			return err
		}
		logger.Info("all-in-one stopped")
		return nil
	}

	serviceName := cmd
	monolithCompat := false
	if cmd == "monolith-compat" {
		serviceName = "gateway"
		monolithCompat = true
	}

	if _, ok := services.Lookup(serviceName); !ok {
		printUsage(os.Stderr)
		return fmt.Errorf("unknown service %q", cmd)
	}

	if monolithCompat {
		logger.Warn("starting urmail in monolith-compat mode", zap.String("delegate_service", serviceName))
	}

	cfg := services.Config{
		ServiceName:         serviceName,
		ListenAddr:          os.Getenv("URMAIL_LISTEN_ADDR"),
		GRPCListenAddr:      os.Getenv("URMAIL_GRPC_LISTEN"),
		DatabaseURL:         services.DatabaseURLForService(serviceName, os.Getenv("URMAIL_DATABASE_URL")),
		PlatformDatabaseURL: os.Getenv("URMAIL_DATABASE_URL_PLATFORM"),
		UrmaildBaseURL:      os.Getenv("URMAIL_URMAILD_URL"),
		PrincipalSecret:     os.Getenv("URMAIL_PRINCIPAL_SECRET"),
		APIKeyPepper:        os.Getenv("URMAIL_API_KEY_PEPPER"),
		Logger:              logger.Named(serviceName),
	}

	svc, err := services.New(serviceName, cfg)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	logger.Info("starting service",
		zap.String("service", svc.Name()),
		zap.String("version", version),
		zap.String("mode", grpcx.ModeSplit),
		zap.String("listen_addr", cfg.ListenAddr),
		zap.String("grpc_listen_addr", cfg.GRPCListenAddr),
	)

	if err := svc.Run(ctx); err != nil {
		return err
	}

	logger.Info("service stopped", zap.String("service", svc.Name()))
	return nil
}

func printUsage(w *os.File) {
	all := append([]string{grpcx.ModeAllInOne}, services.Names()...)
	all = append(all, "monolith-compat")
	fmt.Fprintf(w, "Usage: urmail [all-in-one|<service>]\n\nModes & Services:\n  %s\n", strings.Join(all, ", "))
}
