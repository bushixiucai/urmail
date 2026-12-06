package provisioning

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

// GRPCServiceName is the canonical gRPC service name for provisioning.
const GRPCServiceName = "urmail.v2.ProvisioningService"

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

// ListDomainsRequest is the skeleton request for ListDomains.
type ListDomainsRequest struct {
	PageSize  int32  `json:"page_size,omitempty"`
	PageToken string `json:"page_token,omitempty"`
}

// ListDomainsResponse is the skeleton response for ListDomains.
type ListDomainsResponse struct{}

// CreateDomainRequest is the skeleton request for CreateDomain.
type CreateDomainRequest struct {
	Name string `json:"name"`
}

// DomainResponse is the skeleton response for Domain operations.
type DomainResponse struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// VerifyDomainDNSRequest is the skeleton request for VerifyDomainDNS.
type VerifyDomainDNSRequest struct {
	DomainID int64 `json:"domain_id"`
}

// VerifyDomainDNSResponse is the skeleton response for VerifyDomainDNS.
type VerifyDomainDNSResponse struct {
	DomainID  int64 `json:"domain_id"`
	AllPassed bool  `json:"all_passed"`
}

// ListMailboxesRequest is the skeleton request for ListMailboxes.
type ListMailboxesRequest struct {
	DomainID int64 `json:"domain_id"`
}

// ListMailboxesResponse is the skeleton response for ListMailboxes.
type ListMailboxesResponse struct{}

// CreateMailboxRequest is the skeleton request for CreateMailbox.
type CreateMailboxRequest struct {
	DomainID   int64  `json:"domain_id"`
	LocalPart  string `json:"local_part"`
	QuotaBytes int64  `json:"quota_bytes,omitempty"`
}

// MailboxResponse is the skeleton response for Mailbox operations.
type MailboxResponse struct {
	ID    int64  `json:"id"`
	Email string `json:"email"`
}

// UpdateMailboxQuotaRequest is the skeleton request for UpdateMailboxQuota.
type UpdateMailboxQuotaRequest struct {
	MailboxID  int64 `json:"mailbox_id"`
	QuotaBytes int64 `json:"quota_bytes"`
}

// GRPCServer defines the gRPC contract implemented by provisioning.Service.
type GRPCServer interface {
	Ping(ctx context.Context, req *PingRequest) (*PingResponse, error)
	HealthCheck(ctx context.Context, req *HealthCheckRequest) (*HealthCheckResponse, error)
	ListDomains(ctx context.Context, req *ListDomainsRequest) (*ListDomainsResponse, error)
	CreateDomain(ctx context.Context, req *CreateDomainRequest) (*DomainResponse, error)
	VerifyDomainDNS(ctx context.Context, req *VerifyDomainDNSRequest) (*VerifyDomainDNSResponse, error)
	ListMailboxes(ctx context.Context, req *ListMailboxesRequest) (*ListMailboxesResponse, error)
	CreateMailbox(ctx context.Context, req *CreateMailboxRequest) (*MailboxResponse, error)
	UpdateMailboxQuota(ctx context.Context, req *UpdateMailboxQuotaRequest) (*MailboxResponse, error)
}

// ServiceDesc describes urmail.v2.ProvisioningService for gRPC registration.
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
		unaryMethod("ListDomains", func() any { return new(ListDomainsRequest) }, func(srv any, ctx context.Context, req any) (any, error) {
			return srv.(GRPCServer).ListDomains(ctx, req.(*ListDomainsRequest))
		}),
		unaryMethod("CreateDomain", func() any { return new(CreateDomainRequest) }, func(srv any, ctx context.Context, req any) (any, error) {
			return srv.(GRPCServer).CreateDomain(ctx, req.(*CreateDomainRequest))
		}),
		unaryMethod("VerifyDomainDNS", func() any { return new(VerifyDomainDNSRequest) }, func(srv any, ctx context.Context, req any) (any, error) {
			return srv.(GRPCServer).VerifyDomainDNS(ctx, req.(*VerifyDomainDNSRequest))
		}),
		unaryMethod("ListMailboxes", func() any { return new(ListMailboxesRequest) }, func(srv any, ctx context.Context, req any) (any, error) {
			return srv.(GRPCServer).ListMailboxes(ctx, req.(*ListMailboxesRequest))
		}),
		unaryMethod("CreateMailbox", func() any { return new(CreateMailboxRequest) }, func(srv any, ctx context.Context, req any) (any, error) {
			return srv.(GRPCServer).CreateMailbox(ctx, req.(*CreateMailboxRequest))
		}),
		unaryMethod("UpdateMailboxQuota", func() any { return new(UpdateMailboxQuotaRequest) }, func(srv any, ctx context.Context, req any) (any, error) {
			return srv.(GRPCServer).UpdateMailboxQuota(ctx, req.(*UpdateMailboxQuotaRequest))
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

// RegisterGRPC registers the provisioning service onto s.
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

// ListDomains is the gRPC skeleton for listing domains.
func (s *Service) ListDomains(ctx context.Context, _ *ListDomainsRequest) (*ListDomainsResponse, error) {
	if err := s.requirePrincipal(ctx); err != nil {
		return nil, err
	}
	return nil, status.Error(codes.Unimplemented, "provisioning.ListDomains not implemented")
}

// CreateDomain is the gRPC skeleton for creating a domain.
func (s *Service) CreateDomain(ctx context.Context, _ *CreateDomainRequest) (*DomainResponse, error) {
	if err := s.requirePrincipal(ctx); err != nil {
		return nil, err
	}
	return nil, status.Error(codes.Unimplemented, "provisioning.CreateDomain not implemented")
}

// VerifyDomainDNS is the gRPC skeleton for verifying domain DNS records.
func (s *Service) VerifyDomainDNS(ctx context.Context, _ *VerifyDomainDNSRequest) (*VerifyDomainDNSResponse, error) {
	if err := s.requirePrincipal(ctx); err != nil {
		return nil, err
	}
	return nil, status.Error(codes.Unimplemented, "provisioning.VerifyDomainDNS not implemented")
}

// ListMailboxes is the gRPC skeleton for listing mailboxes.
func (s *Service) ListMailboxes(ctx context.Context, _ *ListMailboxesRequest) (*ListMailboxesResponse, error) {
	if err := s.requirePrincipal(ctx); err != nil {
		return nil, err
	}
	return nil, status.Error(codes.Unimplemented, "provisioning.ListMailboxes not implemented")
}

// CreateMailbox is the gRPC skeleton for creating a mailbox.
func (s *Service) CreateMailbox(ctx context.Context, _ *CreateMailboxRequest) (*MailboxResponse, error) {
	if err := s.requirePrincipal(ctx); err != nil {
		return nil, err
	}
	return nil, status.Error(codes.Unimplemented, "provisioning.CreateMailbox not implemented")
}

// UpdateMailboxQuota is the gRPC skeleton for updating mailbox quota.
func (s *Service) UpdateMailboxQuota(ctx context.Context, _ *UpdateMailboxQuotaRequest) (*MailboxResponse, error) {
	if err := s.requirePrincipal(ctx); err != nil {
		return nil, err
	}
	return nil, status.Error(codes.Unimplemented, "provisioning.UpdateMailboxQuota not implemented")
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
