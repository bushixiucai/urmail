package provisioning

import (
	"context"
	"testing"
	"time"

	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/bushixiucai/urmail/internal/platform/grpcx"
	"github.com/bushixiucai/urmail/internal/platform/principal"
)

func TestGRPCServerPingHealthAndSkeleton(t *testing.T) {
	const secret = "test-provisioning-secret"
	svc, err := New(Options{
		PrincipalSecret: secret,
		Logger:          zap.NewNop(),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	signer, err := principal.NewHMACSigner("v1", []byte(secret))
	if err != nil {
		t.Fatalf("NewHMACSigner: %v", err)
	}

	lis := grpcx.ListenBufconn(0)
	srv := grpc.NewServer(
		grpc.UnaryInterceptor(grpcx.UnaryServerInterceptor(signer, grpcx.WithAllowAnonymous(true))),
	)
	svc.RegisterGRPC(srv)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)

	conn, err := grpcx.DialBufconn(lis, grpc.WithUnaryInterceptor(grpcx.UnaryClientInterceptor(signer)))
	if err != nil {
		t.Fatalf("DialBufconn: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	var pingResp PingResponse
	if err := conn.Invoke(ctx, "/"+GRPCServiceName+"/Ping", &PingRequest{}, &pingResp); err != nil {
		t.Fatalf("Ping: %v", err)
	}
	if pingResp.Status != "ok" || pingResp.Service != "provisioning" {
		t.Fatalf("unexpected PingResponse: %+v", pingResp)
	}

	var healthResp HealthCheckResponse
	if err := conn.Invoke(ctx, "/"+GRPCServiceName+"/HealthCheck", &HealthCheckRequest{}, &healthResp); err != nil {
		t.Fatalf("HealthCheck: %v", err)
	}
	if healthResp.Status != "ok" || healthResp.Service != "provisioning" {
		t.Fatalf("unexpected HealthCheckResponse: %+v", healthResp)
	}

	// Calling business RPC without principal should return Unauthenticated.
	err = conn.Invoke(ctx, "/"+GRPCServiceName+"/ListDomains", &ListDomainsRequest{}, &ListDomainsResponse{})
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("ListDomains without principal code = %v, want Unauthenticated", status.Code(err))
	}

	// Calling business RPC with principal should reach skeleton (Unimplemented).
	authCtx := principal.WithContext(ctx, principal.Principal{TenantID: 1, UserID: 2, SubType: principal.SubTypeAdmin})
	err = conn.Invoke(authCtx, "/"+GRPCServiceName+"/ListDomains", &ListDomainsRequest{}, &ListDomainsResponse{})
	if status.Code(err) != codes.Unimplemented {
		t.Fatalf("ListDomains with principal code = %v, want Unimplemented", status.Code(err))
	}
}
