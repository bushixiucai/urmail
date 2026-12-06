package compliance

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

// GRPCServiceName is the canonical gRPC service name for compliance.
const GRPCServiceName = "urmail.v2.ComplianceService"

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

// AppendAuditLogRequest is the skeleton request for AppendAuditLog.
type AppendAuditLogRequest struct {
	Action     string `json:"action"`
	TargetType string `json:"target_type"`
	TargetID   string `json:"target_id"`
	DetailJSON string `json:"detail_json,omitempty"`
}

// AuditLogEntryResponse is the skeleton response for AppendAuditLog.
type AuditLogEntryResponse struct {
	ID          int64  `json:"id"`
	ActorUserID int64  `json:"actor_user_id"`
	Action      string `json:"action"`
	TargetType  string `json:"target_type"`
	TargetID    string `json:"target_id"`
}

// ListAuditLogsRequest is the skeleton request for ListAuditLogs.
type ListAuditLogsRequest struct {
	Action string `json:"action,omitempty"`
}

// ListAuditLogsResponse is the skeleton response for ListAuditLogs.
type ListAuditLogsResponse struct{}

// SearchArchiveRequest is the skeleton request for SearchArchive.
type SearchArchiveRequest struct {
	Query    string `json:"query"`
	DomainID int64  `json:"domain_id,omitempty"`
}

// SearchArchiveResponse is the skeleton response for SearchArchive.
type SearchArchiveResponse struct{}

// RecallMessageRequest is the skeleton request for RecallMessage.
type RecallMessageRequest struct {
	MessageID string `json:"message_id"`
	Reason    string `json:"reason,omitempty"`
}

// RecallMessageResponse is the skeleton response for RecallMessage.
type RecallMessageResponse struct {
	Recalled          bool  `json:"recalled"`
	AffectedMailboxes int32 `json:"affected_mailboxes"`
}

// GRPCServer defines the gRPC contract implemented by compliance.Service.
type GRPCServer interface {
	Ping(ctx context.Context, req *PingRequest) (*PingResponse, error)
	HealthCheck(ctx context.Context, req *HealthCheckRequest) (*HealthCheckResponse, error)
	AppendAuditLog(ctx context.Context, req *AppendAuditLogRequest) (*AuditLogEntryResponse, error)
	ListAuditLogs(ctx context.Context, req *ListAuditLogsRequest) (*ListAuditLogsResponse, error)
	SearchArchive(ctx context.Context, req *SearchArchiveRequest) (*SearchArchiveResponse, error)
	RecallMessage(ctx context.Context, req *RecallMessageRequest) (*RecallMessageResponse, error)
}

// ServiceDesc describes urmail.v2.ComplianceService for gRPC registration.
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
		unaryMethod("AppendAuditLog", func() any { return new(AppendAuditLogRequest) }, func(srv any, ctx context.Context, req any) (any, error) {
			return srv.(GRPCServer).AppendAuditLog(ctx, req.(*AppendAuditLogRequest))
		}),
		unaryMethod("ListAuditLogs", func() any { return new(ListAuditLogsRequest) }, func(srv any, ctx context.Context, req any) (any, error) {
			return srv.(GRPCServer).ListAuditLogs(ctx, req.(*ListAuditLogsRequest))
		}),
		unaryMethod("SearchArchive", func() any { return new(SearchArchiveRequest) }, func(srv any, ctx context.Context, req any) (any, error) {
			return srv.(GRPCServer).SearchArchive(ctx, req.(*SearchArchiveRequest))
		}),
		unaryMethod("RecallMessage", func() any { return new(RecallMessageRequest) }, func(srv any, ctx context.Context, req any) (any, error) {
			return srv.(GRPCServer).RecallMessage(ctx, req.(*RecallMessageRequest))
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

// RegisterGRPC registers the compliance service onto s.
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

// AppendAuditLog is the gRPC skeleton for appending an immutable audit log entry.
func (s *Service) AppendAuditLog(ctx context.Context, _ *AppendAuditLogRequest) (*AuditLogEntryResponse, error) {
	if err := s.requirePrincipal(ctx); err != nil {
		return nil, err
	}
	return nil, status.Error(codes.Unimplemented, "compliance.AppendAuditLog not implemented")
}

// ListAuditLogs is the gRPC skeleton for listing audit logs.
func (s *Service) ListAuditLogs(ctx context.Context, _ *ListAuditLogsRequest) (*ListAuditLogsResponse, error) {
	if err := s.requirePrincipal(ctx); err != nil {
		return nil, err
	}
	return nil, status.Error(codes.Unimplemented, "compliance.ListAuditLogs not implemented")
}

// SearchArchive is the gRPC skeleton for searching the email archive.
func (s *Service) SearchArchive(ctx context.Context, _ *SearchArchiveRequest) (*SearchArchiveResponse, error) {
	if err := s.requirePrincipal(ctx); err != nil {
		return nil, err
	}
	return nil, status.Error(codes.Unimplemented, "compliance.SearchArchive not implemented")
}

// RecallMessage is the gRPC skeleton for recalling a delivered message.
func (s *Service) RecallMessage(ctx context.Context, _ *RecallMessageRequest) (*RecallMessageResponse, error) {
	if err := s.requirePrincipal(ctx); err != nil {
		return nil, err
	}
	return nil, status.Error(codes.Unimplemented, "compliance.RecallMessage not implemented")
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
