package grpcx

import (
	"context"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/bushixiucai/urmail/internal/platform/principal"
)

// PrincipalMetadataKey is the gRPC metadata key used to propagate signed
// internal Principal tokens across service boundaries.
const PrincipalMetadataKey = "x-urmail-principal"

type interceptorConfig struct {
	allowAnonymous bool
	now            func() time.Time
}

// InterceptorOption configures server-side Principal verification interceptors.
type InterceptorOption func(*interceptorConfig)

// WithAllowAnonymous allows RPCs without an x-urmail-principal metadata header
// to proceed without a Principal in the context.
func WithAllowAnonymous(allow bool) InterceptorOption {
	return func(c *interceptorConfig) {
		c.allowAnonymous = allow
	}
}

// WithClock overrides the clock used by server interceptors when verifying
// Principal token timestamps.
func WithClock(now func() time.Time) InterceptorOption {
	return func(c *interceptorConfig) {
		if now != nil {
			c.now = now
		}
	}
}

func newInterceptorConfig(opts []InterceptorOption) interceptorConfig {
	cfg := interceptorConfig{
		now: time.Now,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return cfg
}

// UnaryClientInterceptor signs the Principal from ctx (if present) and attaches
// it to outgoing gRPC metadata under PrincipalMetadataKey.
func UnaryClientInterceptor(signer principal.Signer) grpc.UnaryClientInterceptor {
	return func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
		ctx, err := attachPrincipalMetadata(ctx, signer)
		if err != nil {
			return err
		}
		return invoker(ctx, method, req, reply, cc, opts...)
	}
}

// StreamClientInterceptor signs the Principal from ctx (if present) and attaches
// it to outgoing gRPC stream metadata under PrincipalMetadataKey.
func StreamClientInterceptor(signer principal.Signer) grpc.StreamClientInterceptor {
	return func(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, streamer grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
		ctx, err := attachPrincipalMetadata(ctx, signer)
		if err != nil {
			return nil, err
		}
		return streamer(ctx, desc, cc, method, opts...)
	}
}

func attachPrincipalMetadata(ctx context.Context, signer principal.Signer) (context.Context, error) {
	if signer == nil {
		return ctx, nil
	}
	p, ok := principal.FromContext(ctx)
	if !ok {
		return ctx, nil
	}
	token, err := signer.Sign(p)
	if err != nil {
		return ctx, status.Errorf(codes.Internal, "sign principal: %v", err)
	}
	return metadata.AppendToOutgoingContext(ctx, PrincipalMetadataKey, token), nil
}

// UnaryServerInterceptor verifies the incoming x-urmail-principal metadata token
// and injects the verified Principal into the handler context.
func UnaryServerInterceptor(signer principal.Signer, opts ...InterceptorOption) grpc.UnaryServerInterceptor {
	cfg := newInterceptorConfig(opts)
	return func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		nextCtx, err := verifyPrincipalContext(ctx, signer, cfg)
		if err != nil {
			return nil, err
		}
		return handler(nextCtx, req)
	}
}

// StreamServerInterceptor verifies the incoming x-urmail-principal metadata token
// and wraps the ServerStream so ss.Context() carries the verified Principal.
func StreamServerInterceptor(signer principal.Signer, opts ...InterceptorOption) grpc.StreamServerInterceptor {
	cfg := newInterceptorConfig(opts)
	return func(srv any, ss grpc.ServerStream, _ *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		nextCtx, err := verifyPrincipalContext(ss.Context(), signer, cfg)
		if err != nil {
			return err
		}
		return handler(srv, &wrappedServerStream{
			ServerStream: ss,
			ctx:          nextCtx,
		})
	}
}

func verifyPrincipalContext(ctx context.Context, signer principal.Signer, cfg interceptorConfig) (context.Context, error) {
	if signer == nil {
		return nil, status.Error(codes.Internal, "principal signer is not configured")
	}
	md, ok := metadata.FromIncomingContext(ctx)
	var values []string
	if ok {
		values = md.Get(PrincipalMetadataKey)
	}
	if len(values) == 0 || values[0] == "" {
		if cfg.allowAnonymous {
			return ctx, nil
		}
		return nil, status.Error(codes.Unauthenticated, "missing principal token")
	}

	p, err := signer.Verify(values[0], cfg.now())
	if err != nil {
		return nil, status.Errorf(codes.Unauthenticated, "invalid principal token: %v", err)
	}
	return principal.WithContext(ctx, p), nil
}

type wrappedServerStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (w *wrappedServerStream) Context() context.Context {
	return w.ctx
}
