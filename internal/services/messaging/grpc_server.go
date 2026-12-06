package messaging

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

// GRPCServiceName is the canonical gRPC service name for messaging.
const GRPCServiceName = "urmail.v2.MessagingService"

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

// SendTransactionalRequest is the skeleton request for SendTransactional.
type SendTransactionalRequest struct {
	From           string   `json:"from"`
	To             []string `json:"to"`
	Subject        string   `json:"subject"`
	TextBody       string   `json:"text_body,omitempty"`
	HTMLBody       string   `json:"html_body,omitempty"`
	IdempotencyKey string   `json:"idempotency_key,omitempty"`
}

// SendTransactionalResponse is the skeleton response for SendTransactional.
type SendTransactionalResponse struct {
	MessageID string `json:"message_id"`
	Status    string `json:"status"`
}

// ListDeliveryEventsRequest is the skeleton request for ListDeliveryEvents.
type ListDeliveryEventsRequest struct {
	DomainID int64 `json:"domain_id"`
}

// ListDeliveryEventsResponse is the skeleton response for ListDeliveryEvents.
type ListDeliveryEventsResponse struct{}

// AddSuppressionRequest is the skeleton request for AddSuppression.
type AddSuppressionRequest struct {
	Email  string `json:"email"`
	Reason string `json:"reason"`
}

// SuppressionEntryResponse is the skeleton response for AddSuppression.
type SuppressionEntryResponse struct {
	ID     int64  `json:"id"`
	Email  string `json:"email"`
	Reason string `json:"reason"`
}

// CheckSuppressionRequest is the skeleton request for CheckSuppression.
type CheckSuppressionRequest struct {
	Email string `json:"email"`
}

// CheckSuppressionResponse is the skeleton response for CheckSuppression.
type CheckSuppressionResponse struct {
	Suppressed bool   `json:"suppressed"`
	Reason     string `json:"reason"`
}

// GRPCServer defines the gRPC contract implemented by messaging.Service.
type GRPCServer interface {
	Ping(ctx context.Context, req *PingRequest) (*PingResponse, error)
	HealthCheck(ctx context.Context, req *HealthCheckRequest) (*HealthCheckResponse, error)
	SendTransactional(ctx context.Context, req *SendTransactionalRequest) (*SendTransactionalResponse, error)
	ListDeliveryEvents(ctx context.Context, req *ListDeliveryEventsRequest) (*ListDeliveryEventsResponse, error)
	AddSuppression(ctx context.Context, req *AddSuppressionRequest) (*SuppressionEntryResponse, error)
	CheckSuppression(ctx context.Context, req *CheckSuppressionRequest) (*CheckSuppressionResponse, error)
}

// ServiceDesc describes urmail.v2.MessagingService for gRPC registration.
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
		unaryMethod("SendTransactional", func() any { return new(SendTransactionalRequest) }, func(srv any, ctx context.Context, req any) (any, error) {
			return srv.(GRPCServer).SendTransactional(ctx, req.(*SendTransactionalRequest))
		}),
		unaryMethod("ListDeliveryEvents", func() any { return new(ListDeliveryEventsRequest) }, func(srv any, ctx context.Context, req any) (any, error) {
			return srv.(GRPCServer).ListDeliveryEvents(ctx, req.(*ListDeliveryEventsRequest))
		}),
		unaryMethod("AddSuppression", func() any { return new(AddSuppressionRequest) }, func(srv any, ctx context.Context, req any) (any, error) {
			return srv.(GRPCServer).AddSuppression(ctx, req.(*AddSuppressionRequest))
		}),
		unaryMethod("CheckSuppression", func() any { return new(CheckSuppressionRequest) }, func(srv any, ctx context.Context, req any) (any, error) {
			return srv.(GRPCServer).CheckSuppression(ctx, req.(*CheckSuppressionRequest))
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

// RegisterGRPC registers the messaging service onto s.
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

// SendTransactional is the gRPC skeleton for sending transactional email.
func (s *Service) SendTransactional(ctx context.Context, _ *SendTransactionalRequest) (*SendTransactionalResponse, error) {
	if err := s.requirePrincipal(ctx); err != nil {
		return nil, err
	}
	return nil, status.Error(codes.Unimplemented, "messaging.SendTransactional not implemented")
}

// ListDeliveryEvents is the gRPC skeleton for listing delivery events.
func (s *Service) ListDeliveryEvents(ctx context.Context, _ *ListDeliveryEventsRequest) (*ListDeliveryEventsResponse, error) {
	if err := s.requirePrincipal(ctx); err != nil {
		return nil, err
	}
	return nil, status.Error(codes.Unimplemented, "messaging.ListDeliveryEvents not implemented")
}

// AddSuppression is the gRPC skeleton for adding a suppression entry.
func (s *Service) AddSuppression(ctx context.Context, _ *AddSuppressionRequest) (*SuppressionEntryResponse, error) {
	if err := s.requirePrincipal(ctx); err != nil {
		return nil, err
	}
	return nil, status.Error(codes.Unimplemented, "messaging.AddSuppression not implemented")
}

// CheckSuppression is the gRPC skeleton for checking a suppression entry.
func (s *Service) CheckSuppression(ctx context.Context, _ *CheckSuppressionRequest) (*CheckSuppressionResponse, error) {
	if err := s.requirePrincipal(ctx); err != nil {
		return nil, err
	}
	return nil, status.Error(codes.Unimplemented, "messaging.CheckSuppression not implemented")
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
