package ops

import (
	"context"
	"net"
	"strings"
	"time"

	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/bushixiucai/urmail/internal/platform/grpcx"
	"github.com/bushixiucai/urmail/internal/platform/principal"
)

// GRPCServiceName is the canonical gRPC service name for ops.
const GRPCServiceName = "urmail.v2.OpsService"

// PingRequest is the request payload for Ping.
type PingRequest struct{}

// PingResponse is the response payload for Ping.
type PingResponse struct {
	Status    string `json:"status"`
	Service   string `json:"service"`
	Timestamp string `json:"timestamp"`
}

// HealthCheckRequest is the request payload for HealthCheck.
type HealthCheckRequest struct{}

// HealthCheckResponse is the response payload for HealthCheck.
type HealthCheckResponse struct {
	Status  string `json:"status"`
	Service string `json:"service"`
}

// GetSystemStatusRequest is the skeleton request for GetSystemStatus.
type GetSystemStatusRequest struct{}

// GetSystemStatusResponse is the skeleton response for GetSystemStatus.
type GetSystemStatusResponse struct {
	DesiredGeneration int64 `json:"desired_generation"`
	AppliedGeneration int64 `json:"applied_generation"`
	Converged         bool  `json:"converged"`
}

// TriggerReconcileRequest is the skeleton request for TriggerReconcile.
type TriggerReconcileRequest struct {
	Reason string `json:"reason,omitempty"`
}

// TriggerReconcileResponse is the skeleton response for TriggerReconcile.
type TriggerReconcileResponse struct {
	TargetGeneration int64 `json:"target_generation"`
	Accepted         bool  `json:"accepted"`
}

// StartBackupRequest is the skeleton request for StartBackup.
type StartBackupRequest struct {
	Full bool `json:"full"`
}

// BackupJobResponse is the skeleton response for StartBackup.
type BackupJobResponse struct {
	JobID     string `json:"job_id"`
	Status    string `json:"status"`
	SizeBytes int64  `json:"size_bytes"`
}

// ListBackupsRequest is the skeleton request for ListBackups.
type ListBackupsRequest struct{}

// ListBackupsResponse is the skeleton response for ListBackups.
type ListBackupsResponse struct{}

// GRPCServer defines the gRPC contract implemented by ops.Service.
type GRPCServer interface {
	Ping(ctx context.Context, req *PingRequest) (*PingResponse, error)
	HealthCheck(ctx context.Context, req *HealthCheckRequest) (*HealthCheckResponse, error)
	GetSystemStatus(ctx context.Context, req *GetSystemStatusRequest) (*GetSystemStatusResponse, error)
	TriggerReconcile(ctx context.Context, req *TriggerReconcileRequest) (*TriggerReconcileResponse, error)
	StartBackup(ctx context.Context, req *StartBackupRequest) (*BackupJobResponse, error)
	ListBackups(ctx context.Context, req *ListBackupsRequest) (*ListBackupsResponse, error)
}

// ServiceDesc describes urmail.v2.OpsService for gRPC registration.
var ServiceDesc = grpc.ServiceDesc{
	ServiceName: GRPCServiceName,
	HandlerType: (*GRPCServer)(nil),
	Methods: []grpc.MethodDesc{
		unaryMethod("Ping", func() any { return new(PingRequest) }, func(srv any, ctx context.Context, req any) (any, error) {
			return srv.(GRPCServer).Ping(ctx, req.(*PingRequest))
		}),
		unaryMethod("HealthCheck", func() any { return new(HealthCheckRequest) }, func(srv any, ctx context.Context, req any) (any, error) {
			return srv.(GRPCServer).HealthCheck(ctx, req.(*HealthCheckRequest))
		}),
		unaryMethod("GetSystemStatus", func() any { return new(GetSystemStatusRequest) }, func(srv any, ctx context.Context, req any) (any, error) {
			return srv.(GRPCServer).GetSystemStatus(ctx, req.(*GetSystemStatusRequest))
		}),
		unaryMethod("TriggerReconcile", func() any { return new(TriggerReconcileRequest) }, func(srv any, ctx context.Context, req any) (any, error) {
			return srv.(GRPCServer).TriggerReconcile(ctx, req.(*TriggerReconcileRequest))
		}),
		unaryMethod("StartBackup", func() any { return new(StartBackupRequest) }, func(srv any, ctx context.Context, req any) (any, error) {
			return srv.(GRPCServer).StartBackup(ctx, req.(*StartBackupRequest))
		}),
		unaryMethod("ListBackups", func() any { return new(ListBackupsRequest) }, func(srv any, ctx context.Context, req any) (any, error) {
			return srv.(GRPCServer).ListBackups(ctx, req.(*ListBackupsRequest))
		}),
	},
}

func unaryMethod(name string, newReq func() any, call func(srv any, ctx context.Context, req any) (any, error)) grpc.MethodDesc {
	return grpc.MethodDesc{
		MethodName: name,
		Handler: func(srv any, ctx context.Context, dec func(any) error, interceptor grpc.UnaryServerInterceptor) (any, error) {
			in := newReq()
			if err := dec(in); err != nil {
				return nil, err
			}
			if interceptor == nil {
				return call(srv, ctx, in)
			}
			info := &grpc.UnaryServerInfo{
				Server:     srv,
				FullMethod: "/" + GRPCServiceName + "/" + name,
			}
			return interceptor(ctx, in, info, func(ctx context.Context, req any) (any, error) {
				return call(srv, ctx, req)
			})
		},
	}
}

// RegisterGRPC registers the ops service onto s.
func RegisterGRPC(s *grpc.Server, impl GRPCServer) {
	s.RegisterService(&ServiceDesc, impl)
}

// Ping responds with a liveness payload.
func (s *Service) Ping(ctx context.Context, _ *PingRequest) (*PingResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	return &PingResponse{
		Status:    "ok",
		Service:   s.Name(),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}, nil
}

// HealthCheck checks service readiness and returns the health status.
func (s *Service) HealthCheck(ctx context.Context, _ *HealthCheckRequest) (*HealthCheckResponse, error) {
	if err := s.Health(ctx); err != nil {
		return nil, status.Errorf(codes.Unavailable, "service unhealthy: %v", err)
	}
	return &HealthCheckResponse{
		Status:  "ok",
		Service: s.Name(),
	}, nil
}

func (s *Service) requirePrincipal(ctx context.Context) error {
	if s.signer == nil {
		return nil
	}
	if _, ok := principal.FromContext(ctx); !ok {
		return status.Error(codes.Unauthenticated, "missing principal token")
	}
	return nil
}

// GetSystemStatus is the gRPC skeleton for retrieving system status.
func (s *Service) GetSystemStatus(ctx context.Context, _ *GetSystemStatusRequest) (*GetSystemStatusResponse, error) {
	if err := s.requirePrincipal(ctx); err != nil {
		return nil, err
	}
	return nil, status.Error(codes.Unimplemented, "ops.GetSystemStatus not implemented")
}

// TriggerReconcile is the gRPC skeleton for triggering config reconciliation.
func (s *Service) TriggerReconcile(ctx context.Context, _ *TriggerReconcileRequest) (*TriggerReconcileResponse, error) {
	if err := s.requirePrincipal(ctx); err != nil {
		return nil, err
	}
	return nil, status.Error(codes.Unimplemented, "ops.TriggerReconcile not implemented")
}

// StartBackup is the gRPC skeleton for starting a backup job.
func (s *Service) StartBackup(ctx context.Context, _ *StartBackupRequest) (*BackupJobResponse, error) {
	if err := s.requirePrincipal(ctx); err != nil {
		return nil, err
	}
	return nil, status.Error(codes.Unimplemented, "ops.StartBackup not implemented")
}

// ListBackups is the gRPC skeleton for listing backup jobs.
func (s *Service) ListBackups(ctx context.Context, _ *ListBackupsRequest) (*ListBackupsResponse, error) {
	if err := s.requirePrincipal(ctx); err != nil {
		return nil, err
	}
	return nil, status.Error(codes.Unimplemented, "ops.ListBackups not implemented")
}

func (s *Service) serveGRPC(ctx context.Context) error {
	var (
		lis        net.Listener
		serverOpts []grpc.ServerOption
		err        error
	)
	addr := s.grpcListenAddr
	if strings.HasPrefix(addr, "unix://") || strings.HasPrefix(addr, "/") {
		sockPath := strings.TrimPrefix(addr, "unix://")
		lis, err = grpcx.ListenUnix(sockPath)
	} else {
		tcpAddr := strings.TrimPrefix(addr, "tcp://")
		lis, serverOpts, err = grpcx.ListenTCP(tcpAddr, nil)
	}
	if err != nil {
		return err
	}
	defer func() { _ = lis.Close() }()

	if s.signer != nil {
		serverOpts = append(serverOpts, grpc.UnaryInterceptor(grpcx.UnaryServerInterceptor(s.signer, grpcx.WithAllowAnonymous(true))))
	}
	srv := grpc.NewServer(serverOpts...)
	s.RegisterGRPC(srv)

	errCh := make(chan error, 1)
	go func() {
		s.logger.Info("service gRPC listening", zap.String("service", s.Name()), zap.String("addr", s.grpcListenAddr))
		errCh <- srv.Serve(lis)
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		srv.GracefulStop()
		return <-errCh
	}
}
