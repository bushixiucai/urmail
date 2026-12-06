package integration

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

// GRPCServiceName is the canonical gRPC service name for integration.
const GRPCServiceName = "urmail.v2.IntegrationService"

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

// ListWebhooksRequest is the skeleton request for ListWebhooks.
type ListWebhooksRequest struct{}

// ListWebhooksResponse is the skeleton response for ListWebhooks.
type ListWebhooksResponse struct{}

// ReplayWebhookDeliveryRequest is the skeleton request for ReplayWebhookDelivery.
type ReplayWebhookDeliveryRequest struct {
	DeliveryID int64 `json:"delivery_id"`
}

// ReplayWebhookDeliveryResponse is the skeleton response for ReplayWebhookDelivery.
type ReplayWebhookDeliveryResponse struct {
	Queued bool `json:"queued"`
}

// ListPluginsRequest is the skeleton request for ListPlugins.
type ListPluginsRequest struct{}

// ListPluginsResponse is the skeleton response for ListPlugins.
type ListPluginsResponse struct{}

// InvokeSMTPHookRequest is the skeleton request for InvokeSMTPHook.
type InvokeSMTPHookRequest struct {
	Stage      string   `json:"stage"`
	Sender     string   `json:"sender"`
	Recipients []string `json:"recipients"`
	ClientIP   string   `json:"client_ip,omitempty"`
}

// InvokeSMTPHookResponse is the skeleton response for InvokeSMTPHook.
type InvokeSMTPHookResponse struct {
	Action string `json:"action"`
	Reason string `json:"reason,omitempty"`
}

// GRPCServer defines the gRPC contract implemented by integration.Service.
type GRPCServer interface {
	Ping(ctx context.Context, req *PingRequest) (*PingResponse, error)
	HealthCheck(ctx context.Context, req *HealthCheckRequest) (*HealthCheckResponse, error)
	ListWebhooks(ctx context.Context, req *ListWebhooksRequest) (*ListWebhooksResponse, error)
	ReplayWebhookDelivery(ctx context.Context, req *ReplayWebhookDeliveryRequest) (*ReplayWebhookDeliveryResponse, error)
	ListPlugins(ctx context.Context, req *ListPluginsRequest) (*ListPluginsResponse, error)
	InvokeSMTPHook(ctx context.Context, req *InvokeSMTPHookRequest) (*InvokeSMTPHookResponse, error)
}

// ServiceDesc describes urmail.v2.IntegrationService for gRPC registration.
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
		unaryMethod("ListWebhooks", func() any { return new(ListWebhooksRequest) }, func(srv any, ctx context.Context, req any) (any, error) {
			return srv.(GRPCServer).ListWebhooks(ctx, req.(*ListWebhooksRequest))
		}),
		unaryMethod("ReplayWebhookDelivery", func() any { return new(ReplayWebhookDeliveryRequest) }, func(srv any, ctx context.Context, req any) (any, error) {
			return srv.(GRPCServer).ReplayWebhookDelivery(ctx, req.(*ReplayWebhookDeliveryRequest))
		}),
		unaryMethod("ListPlugins", func() any { return new(ListPluginsRequest) }, func(srv any, ctx context.Context, req any) (any, error) {
			return srv.(GRPCServer).ListPlugins(ctx, req.(*ListPluginsRequest))
		}),
		unaryMethod("InvokeSMTPHook", func() any { return new(InvokeSMTPHookRequest) }, func(srv any, ctx context.Context, req any) (any, error) {
			return srv.(GRPCServer).InvokeSMTPHook(ctx, req.(*InvokeSMTPHookRequest))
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

// RegisterGRPC registers the integration service onto s.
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

// ListWebhooks is the gRPC skeleton for listing webhook endpoints.
func (s *Service) ListWebhooks(ctx context.Context, _ *ListWebhooksRequest) (*ListWebhooksResponse, error) {
	if err := s.requirePrincipal(ctx); err != nil {
		return nil, err
	}
	return nil, status.Error(codes.Unimplemented, "integration.ListWebhooks not implemented")
}

// ReplayWebhookDelivery is the gRPC skeleton for replaying a webhook delivery.
func (s *Service) ReplayWebhookDelivery(ctx context.Context, _ *ReplayWebhookDeliveryRequest) (*ReplayWebhookDeliveryResponse, error) {
	if err := s.requirePrincipal(ctx); err != nil {
		return nil, err
	}
	return nil, status.Error(codes.Unimplemented, "integration.ReplayWebhookDelivery not implemented")
}

// ListPlugins is the gRPC skeleton for listing installed plugins.
func (s *Service) ListPlugins(ctx context.Context, _ *ListPluginsRequest) (*ListPluginsResponse, error) {
	if err := s.requirePrincipal(ctx); err != nil {
		return nil, err
	}
	return nil, status.Error(codes.Unimplemented, "integration.ListPlugins not implemented")
}

// InvokeSMTPHook is the gRPC skeleton for synchronous SMTP plugin hook calls.
func (s *Service) InvokeSMTPHook(ctx context.Context, _ *InvokeSMTPHookRequest) (*InvokeSMTPHookResponse, error) {
	if err := s.requirePrincipal(ctx); err != nil {
		return nil, err
	}
	return nil, status.Error(codes.Unimplemented, "integration.InvokeSMTPHook not implemented")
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
