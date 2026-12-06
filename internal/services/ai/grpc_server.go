package ai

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

// GRPCServiceName is the canonical gRPC service name for ai.
const GRPCServiceName = "urmail.v2.AIService"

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

// SummarizeThreadRequest is the skeleton request for SummarizeThread.
type SummarizeThreadRequest struct {
	MailboxID int64  `json:"mailbox_id"`
	ThreadID  string `json:"thread_id"`
	Locale    string `json:"locale,omitempty"`
}

// SummarizeThreadResponse is the skeleton response for SummarizeThread.
type SummarizeThreadResponse struct {
	Summary     string   `json:"summary"`
	ActionItems []string `json:"action_items,omitempty"`
	TokensUsed  int64    `json:"tokens_used"`
}

// DraftReplyRequest is the skeleton request for DraftReply.
type DraftReplyRequest struct {
	MailboxID    int64  `json:"mailbox_id"`
	MessageID    string `json:"message_id"`
	Instructions string `json:"instructions,omitempty"`
	Locale       string `json:"locale,omitempty"`
}

// DraftReplyResponse is the skeleton response for DraftReply.
type DraftReplyResponse struct {
	Subject    string `json:"subject"`
	Body       string `json:"body"`
	TokensUsed int64  `json:"tokens_used"`
}

// ClassifyPhishingRequest is the skeleton request for ClassifyPhishing.
type ClassifyPhishingRequest struct {
	Sender   string `json:"sender"`
	Subject  string `json:"subject"`
	TextBody string `json:"text_body"`
}

// ClassifyPhishingResponse is the skeleton response for ClassifyPhishing.
type ClassifyPhishingResponse struct {
	IsPhishing bool     `json:"is_phishing"`
	Confidence float64  `json:"confidence"`
	Reasons    []string `json:"reasons,omitempty"`
}

// GRPCServer defines the gRPC contract implemented by ai.Service.
type GRPCServer interface {
	Ping(ctx context.Context, req *PingRequest) (*PingResponse, error)
	HealthCheck(ctx context.Context, req *HealthCheckRequest) (*HealthCheckResponse, error)
	SummarizeThread(ctx context.Context, req *SummarizeThreadRequest) (*SummarizeThreadResponse, error)
	DraftReply(ctx context.Context, req *DraftReplyRequest) (*DraftReplyResponse, error)
	ClassifyPhishing(ctx context.Context, req *ClassifyPhishingRequest) (*ClassifyPhishingResponse, error)
}

// ServiceDesc describes urmail.v2.AIService for gRPC registration.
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
		unaryMethod("SummarizeThread", func() any { return new(SummarizeThreadRequest) }, func(srv any, ctx context.Context, req any) (any, error) {
			return srv.(GRPCServer).SummarizeThread(ctx, req.(*SummarizeThreadRequest))
		}),
		unaryMethod("DraftReply", func() any { return new(DraftReplyRequest) }, func(srv any, ctx context.Context, req any) (any, error) {
			return srv.(GRPCServer).DraftReply(ctx, req.(*DraftReplyRequest))
		}),
		unaryMethod("ClassifyPhishing", func() any { return new(ClassifyPhishingRequest) }, func(srv any, ctx context.Context, req any) (any, error) {
			return srv.(GRPCServer).ClassifyPhishing(ctx, req.(*ClassifyPhishingRequest))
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

// RegisterGRPC registers the ai service onto s.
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

// SummarizeThread is the gRPC skeleton for thread summarization.
func (s *Service) SummarizeThread(ctx context.Context, _ *SummarizeThreadRequest) (*SummarizeThreadResponse, error) {
	if err := s.requirePrincipal(ctx); err != nil {
		return nil, err
	}
	return nil, status.Error(codes.Unimplemented, "ai.SummarizeThread not implemented")
}

// DraftReply is the gRPC skeleton for reply drafting.
func (s *Service) DraftReply(ctx context.Context, _ *DraftReplyRequest) (*DraftReplyResponse, error) {
	if err := s.requirePrincipal(ctx); err != nil {
		return nil, err
	}
	return nil, status.Error(codes.Unimplemented, "ai.DraftReply not implemented")
}

// ClassifyPhishing is the gRPC skeleton for phishing classification.
func (s *Service) ClassifyPhishing(ctx context.Context, _ *ClassifyPhishingRequest) (*ClassifyPhishingResponse, error) {
	if err := s.requirePrincipal(ctx); err != nil {
		return nil, err
	}
	return nil, status.Error(codes.Unimplemented, "ai.ClassifyPhishing not implemented")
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
