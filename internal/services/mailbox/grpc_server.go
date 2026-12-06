package mailbox

import (
	"context"
	"errors"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/bushixiucai/urmail/internal/platform/grpcx"
	"github.com/bushixiucai/urmail/internal/platform/principal"
	"github.com/bushixiucai/urmail/internal/services/mailbox/provider"
	"github.com/bushixiucai/urmail/internal/webmail"
)

// GRPCServiceName is the canonical gRPC service name for the mailbox service.
const GRPCServiceName = "urmail.v2.MailboxService"

// Ensure grpcx's JSON codec is linked when mailbox gRPC handlers are used.
var _ = grpcx.JSONCodecName

// PingRequest is the request payload for Ping.
type PingRequest struct {
	Payload string `json:"payload,omitempty"`
}

// PingResponse is the response payload for Ping.
type PingResponse struct {
	Service string `json:"service"`
	Payload string `json:"payload,omitempty"`
}

// HealthCheckRequest is the request payload for HealthCheck.
type HealthCheckRequest struct{}

// HealthCheckResponse is the response payload for HealthCheck.
type HealthCheckResponse struct {
	Status  string `json:"status"`
	Service string `json:"service"`
}

// ListFoldersResponse wraps the folder slice for gRPC JSON serialization.
type ListFoldersResponse struct {
	Folders []provider.Folder `json:"folders"`
}

// MailboxGRPCServer defines the unary RPC contract for MailboxServiceDesc.
type MailboxGRPCServer interface {
	Ping(ctx context.Context, req *PingRequest) (*PingResponse, error)
	HealthCheck(ctx context.Context, req *HealthCheckRequest) (*HealthCheckResponse, error)
	ListFolders(ctx context.Context, req *provider.ListFoldersRequest) (*ListFoldersResponse, error)
	ListMessages(ctx context.Context, req *provider.ListMessagesRequest) (*provider.ListMessagesResult, error)
	GetMessage(ctx context.Context, req *provider.GetMessageRequest) (*provider.MessageDetail, error)
	SendMessage(ctx context.Context, req *provider.SendMessageRequest) (*provider.SendMessageResult, error)
	SyncDelta(ctx context.Context, req *provider.SyncDeltaRequest) (*provider.SyncDeltaResult, error)
}

type grpcServer struct {
	svc *Service
}

// MailboxServiceDesc is the gRPC service descriptor registered with grpc.Server.
var MailboxServiceDesc = grpc.ServiceDesc{
	ServiceName: GRPCServiceName,
	HandlerType: (*MailboxGRPCServer)(nil),
	Methods: []grpc.MethodDesc{
		unaryMethodDesc("Ping", func(s MailboxGRPCServer, ctx context.Context, req *PingRequest) (any, error) {
			return s.Ping(ctx, req)
		}),
		unaryMethodDesc("HealthCheck", func(s MailboxGRPCServer, ctx context.Context, req *HealthCheckRequest) (any, error) {
			return s.HealthCheck(ctx, req)
		}),
		unaryMethodDesc("ListFolders", func(s MailboxGRPCServer, ctx context.Context, req *provider.ListFoldersRequest) (any, error) {
			return s.ListFolders(ctx, req)
		}),
		unaryMethodDesc("ListMessages", func(s MailboxGRPCServer, ctx context.Context, req *provider.ListMessagesRequest) (any, error) {
			return s.ListMessages(ctx, req)
		}),
		unaryMethodDesc("GetMessage", func(s MailboxGRPCServer, ctx context.Context, req *provider.GetMessageRequest) (any, error) {
			return s.GetMessage(ctx, req)
		}),
		unaryMethodDesc("SendMessage", func(s MailboxGRPCServer, ctx context.Context, req *provider.SendMessageRequest) (any, error) {
			return s.SendMessage(ctx, req)
		}),
		unaryMethodDesc("SyncDelta", func(s MailboxGRPCServer, ctx context.Context, req *provider.SyncDeltaRequest) (any, error) {
			return s.SyncDelta(ctx, req)
		}),
	},
}

func unaryMethodDesc[Req any](name string, fn func(MailboxGRPCServer, context.Context, *Req) (any, error)) grpc.MethodDesc {
	fullMethod := "/" + GRPCServiceName + "/" + name
	return grpc.MethodDesc{
		MethodName: name,
		Handler: func(srv any, ctx context.Context, dec func(any) error, interceptor grpc.UnaryServerInterceptor) (any, error) {
			in := new(Req)
			if err := dec(in); err != nil {
				return nil, status.Errorf(codes.InvalidArgument, "decode %s: %v", name, err)
			}
			server := srv.(MailboxGRPCServer)
			if interceptor == nil {
				return fn(server, ctx, in)
			}
			info := &grpc.UnaryServerInfo{
				Server:     srv,
				FullMethod: fullMethod,
			}
			return interceptor(ctx, in, info, func(ctx context.Context, req any) (any, error) {
				return fn(server, ctx, req.(*Req))
			})
		},
	}
}

// RegisterGRPC registers MailboxServiceDesc on srv.
func (s *Service) RegisterGRPC(srv *grpc.Server) {
	if srv == nil {
		return
	}
	srv.RegisterService(&MailboxServiceDesc, &grpcServer{svc: s})
}

func (g *grpcServer) Ping(ctx context.Context, req *PingRequest) (*PingResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	return &PingResponse{
		Service: g.svc.Name(),
		Payload: req.Payload,
	}, nil
}

func (g *grpcServer) HealthCheck(ctx context.Context, _ *HealthCheckRequest) (*HealthCheckResponse, error) {
	if err := g.svc.Health(ctx); err != nil {
		return nil, status.Errorf(codes.Unavailable, "mailbox unhealthy: %v", err)
	}
	return &HealthCheckResponse{
		Status:  "ok",
		Service: g.svc.Name(),
	}, nil
}

func (g *grpcServer) ListFolders(ctx context.Context, req *provider.ListFoldersRequest) (*ListFoldersResponse, error) {
	p, err := authorizeMailboxRPC(ctx, req.MailboxID)
	if err != nil {
		return nil, err
	}
	if g.svc.provider == nil {
		return nil, status.Error(codes.Unimplemented, "mail provider not configured")
	}
	r := *req
	if r.MailboxID == 0 {
		r.MailboxID = p.MailboxID
	}
	folders, err := g.svc.provider.ListFolders(ctx, r)
	if err != nil {
		return nil, mapGRPCError(err)
	}
	return &ListFoldersResponse{Folders: folders}, nil
}

func (g *grpcServer) ListMessages(ctx context.Context, req *provider.ListMessagesRequest) (*provider.ListMessagesResult, error) {
	p, err := authorizeMailboxRPC(ctx, req.MailboxID)
	if err != nil {
		return nil, err
	}
	if g.svc.provider == nil {
		return nil, status.Error(codes.Unimplemented, "mail provider not configured")
	}
	r := *req
	if r.MailboxID == 0 {
		r.MailboxID = p.MailboxID
	}
	res, err := g.svc.provider.ListMessages(ctx, r)
	if err != nil {
		return nil, mapGRPCError(err)
	}
	return res, nil
}

func (g *grpcServer) GetMessage(ctx context.Context, req *provider.GetMessageRequest) (*provider.MessageDetail, error) {
	p, err := authorizeMailboxRPC(ctx, req.MailboxID)
	if err != nil {
		return nil, err
	}
	if g.svc.provider == nil {
		return nil, status.Error(codes.Unimplemented, "mail provider not configured")
	}
	r := *req
	if r.MailboxID == 0 {
		r.MailboxID = p.MailboxID
	}
	res, err := g.svc.provider.GetMessage(ctx, r)
	if err != nil {
		return nil, mapGRPCError(err)
	}
	return res, nil
}

func (g *grpcServer) SendMessage(ctx context.Context, req *provider.SendMessageRequest) (*provider.SendMessageResult, error) {
	p, err := authorizeMailboxRPC(ctx, req.MailboxID)
	if err != nil {
		return nil, err
	}
	if g.svc.provider == nil {
		return nil, status.Error(codes.Unimplemented, "mail provider not configured")
	}
	r := *req
	if r.MailboxID == 0 {
		r.MailboxID = p.MailboxID
	}
	res, err := g.svc.provider.SendMessage(ctx, r)
	if err != nil {
		return nil, mapGRPCError(err)
	}
	return res, nil
}

func (g *grpcServer) SyncDelta(ctx context.Context, req *provider.SyncDeltaRequest) (*provider.SyncDeltaResult, error) {
	p, err := authorizeMailboxRPC(ctx, req.MailboxID)
	if err != nil {
		return nil, err
	}
	if g.svc.provider == nil {
		return nil, status.Error(codes.Unimplemented, "mail provider not configured")
	}
	r := *req
	if r.MailboxID == 0 {
		r.MailboxID = p.MailboxID
	}
	res, err := g.svc.provider.SyncDelta(ctx, r)
	if err != nil {
		return nil, mapGRPCError(err)
	}
	return res, nil
}

func authorizeMailboxRPC(ctx context.Context, reqMailboxID int64) (principal.Principal, error) {
	p, ok := principal.FromContext(ctx)
	if !ok {
		return principal.Principal{}, status.Error(codes.Unauthenticated, "missing principal in context")
	}
	if p.TenantID <= 0 || p.MailboxID <= 0 {
		return principal.Principal{}, status.Error(codes.Unauthenticated, "mailbox principal required")
	}
	if p.UserID != 0 || p.Role == principal.RolePlatformAdmin {
		return principal.Principal{}, status.Error(codes.PermissionDenied, "non-mailbox principal denied")
	}
	if p.SubType != "" && p.SubType != principal.SubTypeMailbox {
		return principal.Principal{}, status.Error(codes.PermissionDenied, "mailbox sub_type required")
	}
	if reqMailboxID > 0 && reqMailboxID != p.MailboxID {
		return principal.Principal{}, status.Error(codes.PermissionDenied, "cross-mailbox access denied")
	}
	return p, nil
}

func mapGRPCError(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, provider.ErrUnauthorized):
		return status.Error(codes.Unauthenticated, err.Error())
	case errors.Is(err, provider.ErrForbiddenMailboxAccess), errors.Is(err, webmail.ErrMasterDialDenied):
		return status.Error(codes.PermissionDenied, err.Error())
	case errors.Is(err, provider.ErrInvalidInput):
		return status.Error(codes.InvalidArgument, err.Error())
	case errors.Is(err, provider.ErrNotFound):
		return status.Error(codes.NotFound, err.Error())
	case errors.Is(err, provider.ErrUnsupported):
		return status.Error(codes.Unimplemented, err.Error())
	default:
		return status.Error(codes.Internal, err.Error())
	}
}

// GRPCClient provides typed unary client calls against MailboxServiceDesc.
type GRPCClient struct {
	cc grpc.ClientConnInterface
}

// NewGRPCClient wraps cc for calling MailboxService RPCs.
func NewGRPCClient(cc grpc.ClientConnInterface) *GRPCClient {
	return &GRPCClient{cc: cc}
}

func (c *GRPCClient) Ping(ctx context.Context, req *PingRequest, opts ...grpc.CallOption) (*PingResponse, error) {
	out := new(PingResponse)
	if err := c.cc.Invoke(ctx, "/"+GRPCServiceName+"/Ping", req, out, opts...); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *GRPCClient) HealthCheck(ctx context.Context, req *HealthCheckRequest, opts ...grpc.CallOption) (*HealthCheckResponse, error) {
	out := new(HealthCheckResponse)
	if err := c.cc.Invoke(ctx, "/"+GRPCServiceName+"/HealthCheck", req, out, opts...); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *GRPCClient) ListFolders(ctx context.Context, req *provider.ListFoldersRequest, opts ...grpc.CallOption) (*ListFoldersResponse, error) {
	out := new(ListFoldersResponse)
	if err := c.cc.Invoke(ctx, "/"+GRPCServiceName+"/ListFolders", req, out, opts...); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *GRPCClient) ListMessages(ctx context.Context, req *provider.ListMessagesRequest, opts ...grpc.CallOption) (*provider.ListMessagesResult, error) {
	out := new(provider.ListMessagesResult)
	if err := c.cc.Invoke(ctx, "/"+GRPCServiceName+"/ListMessages", req, out, opts...); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *GRPCClient) GetMessage(ctx context.Context, req *provider.GetMessageRequest, opts ...grpc.CallOption) (*provider.MessageDetail, error) {
	out := new(provider.MessageDetail)
	if err := c.cc.Invoke(ctx, "/"+GRPCServiceName+"/GetMessage", req, out, opts...); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *GRPCClient) SendMessage(ctx context.Context, req *provider.SendMessageRequest, opts ...grpc.CallOption) (*provider.SendMessageResult, error) {
	out := new(provider.SendMessageResult)
	if err := c.cc.Invoke(ctx, "/"+GRPCServiceName+"/SendMessage", req, out, opts...); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *GRPCClient) SyncDelta(ctx context.Context, req *provider.SyncDeltaRequest, opts ...grpc.CallOption) (*provider.SyncDeltaResult, error) {
	out := new(provider.SyncDeltaResult)
	if err := c.cc.Invoke(ctx, "/"+GRPCServiceName+"/SyncDelta", req, out, opts...); err != nil {
		return nil, err
	}
	return out, nil
}
