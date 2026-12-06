package identity

import (
	"context"
	"errors"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/bushixiucai/urmail/internal/platform/grpcx"
	"github.com/bushixiucai/urmail/internal/platform/principal"
	"github.com/bushixiucai/urmail/internal/services/identity/oauth"
)

// IdentityServiceName is the fully-qualified gRPC service name for IdentityService.
const IdentityServiceName = "urmail.v2.IdentityService"

// HealthRequest checks the health of the identity service.
type HealthRequest struct{}

// HealthResponse reports the identity service health status.
type HealthResponse struct {
	Status  string `json:"status"`
	Service string `json:"service"`
}

// ResolvePrincipalRequest resolves a bearer OAuth token (or existing context Principal)
// into a structured internal Principal and optional signed token.
type ResolvePrincipalRequest struct {
	Token string `json:"token,omitempty"`
}

// ResolvePrincipalResponse returns the resolved internal Principal and optional signed token.
type ResolvePrincipalResponse struct {
	Principal      principal.Principal `json:"principal"`
	PrincipalToken string              `json:"principal_token,omitempty"`
}

// IntrospectTokenRequest introspects a bearer OAuth access token.
type IntrospectTokenRequest struct {
	Token string `json:"token"`
}

// IntrospectTokenResponse returns RFC 7662-style introspection metadata.
type IntrospectTokenResponse struct {
	Active           bool     `json:"active"`
	ClientID         string   `json:"client_id,omitempty"`
	TenantID         int64    `json:"tenant_id,omitempty"`
	SubType          string   `json:"sub_type,omitempty"`
	UserID           int64    `json:"user_id,omitempty"`
	MailboxID        int64    `json:"mailbox_id,omitempty"`
	AccountProfileID int64    `json:"account_profile_id,omitempty"`
	DeviceID         string   `json:"device_id,omitempty"`
	IsSuperAdmin     bool     `json:"is_super_admin,omitempty"`
	DomainScope      string   `json:"domain_scope,omitempty"`
	AllowedDomainIDs []int64  `json:"allowed_domain_ids,omitempty"`
	Scopes           []string `json:"scopes,omitempty"`
	ExpiresAt        int64    `json:"expires_at,omitempty"`
}

// RevokeDeviceTokensRequest revokes all OAuth tokens and refresh families bound to a device.
type RevokeDeviceTokensRequest struct {
	TenantID int64  `json:"tenant_id"`
	DeviceID string `json:"device_id"`
}

// RevokeDeviceTokensResponse returns the number of revoked token records.
type RevokeDeviceTokensResponse struct {
	RevokedCount int64 `json:"revoked_count"`
}

// IdentityGRPCServer defines the gRPC server contract for IdentityService.
type IdentityGRPCServer interface {
	GRPCHealth(ctx context.Context, req *HealthRequest) (*HealthResponse, error)
	ResolvePrincipal(ctx context.Context, req *ResolvePrincipalRequest) (*ResolvePrincipalResponse, error)
	IntrospectToken(ctx context.Context, req *IntrospectTokenRequest) (*IntrospectTokenResponse, error)
	RevokeDeviceTokens(ctx context.Context, req *RevokeDeviceTokensRequest) (*RevokeDeviceTokensResponse, error)
}

// RegisterGRPC registers the IdentityService gRPC handlers on srv.
func (s *Service) RegisterGRPC(srv *grpc.Server) {
	if s == nil || srv == nil {
		return
	}
	srv.RegisterService(&IdentityServiceDesc, s)
}

// GRPCHealth handles IdentityService/Health RPCs.
func (s *Service) GRPCHealth(ctx context.Context, _ *HealthRequest) (*HealthResponse, error) {
	if err := s.Health(ctx); err != nil {
		return nil, status.Errorf(codes.Unavailable, "identity health check failed: %v", err)
	}
	return &HealthResponse{
		Status:  "ok",
		Service: s.Name(),
	}, nil
}

// ResolvePrincipal resolves an OAuth access token into an internal Principal.
func (s *Service) ResolvePrincipal(ctx context.Context, req *ResolvePrincipalRequest) (*ResolvePrincipalResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "request must not be nil")
	}
	var p principal.Principal
	token := strings.TrimSpace(req.Token)
	if token == "" {
		existing, ok := principal.FromContext(ctx)
		if !ok {
			return nil, status.Error(codes.Unauthenticated, "token or principal context is required")
		}
		p = existing
	} else {
		if s.oauth == nil {
			return nil, status.Error(codes.FailedPrecondition, "oauth service is not configured")
		}
		info, err := s.oauth.VerifyAccessToken(ctx, token)
		if err != nil {
			if errors.Is(err, oauth.ErrInvalidToken) || errors.Is(err, oauth.ErrTokenRevoked) || errors.Is(err, oauth.ErrTokenExpired) {
				return nil, status.Errorf(codes.Unauthenticated, "invalid access token: %v", err)
			}
			return nil, status.Errorf(codes.Internal, "verify access token: %v", err)
		}
		p = principal.Principal{
			TenantID:         info.TenantID,
			UserID:           info.UserID,
			MailboxID:        info.MailboxID,
			SubType:          info.SubType,
			AccountProfileID: info.AccountProfileID,
			IsSuperAdmin:     info.IsSuperAdmin,
			DomainScope:      info.DomainScope,
			AllowedDomainIDs: append([]int64(nil), info.AllowedDomainIDs...),
			Scopes:           append([]string(nil), info.Scopes...),
			AuthType:         principal.AuthTypeOAuth,
		}
	}

	var signed string
	if s.signer != nil {
		var err error
		signed, err = s.signer.Sign(p)
		if err != nil {
			return nil, status.Errorf(codes.Internal, "sign principal: %v", err)
		}
	}

	return &ResolvePrincipalResponse{
		Principal:      p,
		PrincipalToken: signed,
	}, nil
}

// IntrospectToken introspects an OAuth access token.
func (s *Service) IntrospectToken(ctx context.Context, req *IntrospectTokenRequest) (*IntrospectTokenResponse, error) {
	if req == nil || strings.TrimSpace(req.Token) == "" {
		return &IntrospectTokenResponse{Active: false}, nil
	}
	if s.oauth == nil {
		return nil, status.Error(codes.FailedPrecondition, "oauth service is not configured")
	}
	info, err := s.oauth.VerifyAccessToken(ctx, req.Token)
	if err != nil {
		if errors.Is(err, oauth.ErrInvalidToken) || errors.Is(err, oauth.ErrTokenRevoked) || errors.Is(err, oauth.ErrTokenExpired) {
			return &IntrospectTokenResponse{Active: false}, nil
		}
		return nil, status.Errorf(codes.Internal, "introspect token: %v", err)
	}
	return &IntrospectTokenResponse{
		Active:           true,
		ClientID:         info.ClientID,
		TenantID:         info.TenantID,
		SubType:          info.SubType,
		UserID:           info.UserID,
		MailboxID:        info.MailboxID,
		AccountProfileID: info.AccountProfileID,
		DeviceID:         info.DeviceID,
		IsSuperAdmin:     info.IsSuperAdmin,
		DomainScope:      info.DomainScope,
		AllowedDomainIDs: append([]int64(nil), info.AllowedDomainIDs...),
		Scopes:           append([]string(nil), info.Scopes...),
		ExpiresAt:        info.ExpiresAt.Unix(),
	}, nil
}

// RevokeDeviceTokens revokes all OAuth tokens and refresh families bound to a device.
func (s *Service) RevokeDeviceTokens(ctx context.Context, req *RevokeDeviceTokensRequest) (*RevokeDeviceTokensResponse, error) {
	if req == nil || strings.TrimSpace(req.DeviceID) == "" {
		return nil, status.Error(codes.InvalidArgument, "device_id is required")
	}
	if s.oauth == nil {
		return nil, status.Error(codes.FailedPrecondition, "oauth service is not configured")
	}
	tenantID := req.TenantID
	if tenantID <= 0 {
		tenantID = 1
	}
	count, err := s.oauth.RevokeDeviceTokens(ctx, tenantID, req.DeviceID)
	if err != nil {
		if errors.Is(err, oauth.ErrInvalidInput) {
			return nil, status.Errorf(codes.InvalidArgument, "%v", err)
		}
		return nil, status.Errorf(codes.Internal, "revoke device tokens: %v", err)
	}
	return &RevokeDeviceTokensResponse{RevokedCount: count}, nil
}

// IdentityServiceDesc is the gRPC ServiceDesc for urmail.v2.IdentityService.
var IdentityServiceDesc = grpc.ServiceDesc{
	ServiceName: IdentityServiceName,
	HandlerType: (*IdentityGRPCServer)(nil),
	Methods: []grpc.MethodDesc{
		{
			MethodName: "Health",
			Handler: unaryHandler(IdentityServiceName+"/Health", func(srv IdentityGRPCServer, ctx context.Context, req *HealthRequest) (*HealthResponse, error) {
				return srv.GRPCHealth(ctx, req)
			}),
		},
		{
			MethodName: "ResolvePrincipal",
			Handler: unaryHandler(IdentityServiceName+"/ResolvePrincipal", func(srv IdentityGRPCServer, ctx context.Context, req *ResolvePrincipalRequest) (*ResolvePrincipalResponse, error) {
				return srv.ResolvePrincipal(ctx, req)
			}),
		},
		{
			MethodName: "IntrospectToken",
			Handler: unaryHandler(IdentityServiceName+"/IntrospectToken", func(srv IdentityGRPCServer, ctx context.Context, req *IntrospectTokenRequest) (*IntrospectTokenResponse, error) {
				return srv.IntrospectToken(ctx, req)
			}),
		},
		{
			MethodName: "RevokeDeviceTokens",
			Handler: unaryHandler(IdentityServiceName+"/RevokeDeviceTokens", func(srv IdentityGRPCServer, ctx context.Context, req *RevokeDeviceTokensRequest) (*RevokeDeviceTokensResponse, error) {
				return srv.RevokeDeviceTokens(ctx, req)
			}),
		},
	},
}

func unaryHandler[Req any, Resp any](fullMethod string, fn func(IdentityGRPCServer, context.Context, *Req) (*Resp, error)) func(any, context.Context, func(any) error, grpc.UnaryServerInterceptor) (any, error) {
	return func(srv any, ctx context.Context, dec func(any) error, interceptor grpc.UnaryServerInterceptor) (any, error) {
		in := new(Req)
		if err := dec(in); err != nil {
			return nil, err
		}
		if interceptor == nil {
			return fn(srv.(IdentityGRPCServer), ctx, in)
		}
		info := &grpc.UnaryServerInfo{
			Server:     srv,
			FullMethod: "/" + fullMethod,
		}
		handler := func(ctx context.Context, req any) (any, error) {
			return fn(srv.(IdentityGRPCServer), ctx, req.(*Req))
		}
		return interceptor(ctx, in, info, handler)
	}
}

// Client is a gRPC client wrapper for urmail.v2.IdentityService.
type Client struct {
	cc grpc.ClientConnInterface
}

// NewClient constructs an IdentityService gRPC client.
func NewClient(cc grpc.ClientConnInterface) *Client {
	return &Client{cc: cc}
}

func (c *Client) invoke(ctx context.Context, method string, req, resp any, opts ...grpc.CallOption) error {
	callOpts := append([]grpc.CallOption{grpc.CallContentSubtype(grpcx.JSONCodecName)}, opts...)
	return c.cc.Invoke(ctx, "/"+IdentityServiceName+"/"+method, req, resp, callOpts...)
}

// Health calls IdentityService/Health.
func (c *Client) Health(ctx context.Context, req *HealthRequest, opts ...grpc.CallOption) (*HealthResponse, error) {
	if req == nil {
		req = &HealthRequest{}
	}
	var resp HealthResponse
	if err := c.invoke(ctx, "Health", req, &resp, opts...); err != nil {
		return nil, err
	}
	return &resp, nil
}

// ResolvePrincipal calls IdentityService/ResolvePrincipal.
func (c *Client) ResolvePrincipal(ctx context.Context, req *ResolvePrincipalRequest, opts ...grpc.CallOption) (*ResolvePrincipalResponse, error) {
	var resp ResolvePrincipalResponse
	if err := c.invoke(ctx, "ResolvePrincipal", req, &resp, opts...); err != nil {
		return nil, err
	}
	return &resp, nil
}

// IntrospectToken calls IdentityService/IntrospectToken.
func (c *Client) IntrospectToken(ctx context.Context, req *IntrospectTokenRequest, opts ...grpc.CallOption) (*IntrospectTokenResponse, error) {
	var resp IntrospectTokenResponse
	if err := c.invoke(ctx, "IntrospectToken", req, &resp, opts...); err != nil {
		return nil, err
	}
	return &resp, nil
}

// RevokeDeviceTokens calls IdentityService/RevokeDeviceTokens.
func (c *Client) RevokeDeviceTokens(ctx context.Context, req *RevokeDeviceTokensRequest, opts ...grpc.CallOption) (*RevokeDeviceTokensResponse, error) {
	var resp RevokeDeviceTokensResponse
	if err := c.invoke(ctx, "RevokeDeviceTokens", req, &resp, opts...); err != nil {
		return nil, err
	}
	return &resp, nil
}
