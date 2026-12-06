package ai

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
	const secret = "test-ai-secret"
	svc, err := New(Options{PrincipalSecret: secret, Logger: zap.NewNop()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	signer, err := principal.NewHMACSigner("v1", []byte(secret))
	if err != nil {
		t.Fatalf("NewHMACSigner: %v", err)
	}

	lis := grpcx.ListenBufconn(0)
	srv := grpc.NewServer(grpc.UnaryInterceptor(grpcx.UnaryServerInterceptor(signer, grpcx.WithAllowAnonymous(true))))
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
	if pingResp.Status != "ok" || pingResp.Service != "ai" {
		t.Fatalf("unexpected PingResponse: %+v", pingResp)
	}

	var healthResp HealthCheckResponse
	if err := conn.Invoke(ctx, "/"+GRPCServiceName+"/HealthCheck", &HealthCheckRequest{}, &healthResp); err != nil {
		t.Fatalf("HealthCheck: %v", err)
	}
	if healthResp.Status != "ok" || healthResp.Service != "ai" {
		t.Fatalf("unexpected HealthCheckResponse: %+v", healthResp)
	}

	err = conn.Invoke(ctx, "/"+GRPCServiceName+"/SummarizeThread", &SummarizeThreadRequest{}, &SummarizeThreadResponse{})
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("SummarizeThread without principal code = %v, want Unauthenticated", status.Code(err))
	}

	authCtx := principal.WithContext(ctx, principal.Principal{TenantID: 1, MailboxID: 9, SubType: principal.SubTypeMailbox})
	err = conn.Invoke(authCtx, "/"+GRPCServiceName+"/SummarizeThread", &SummarizeThreadRequest{}, &SummarizeThreadResponse{})
	if status.Code(err) != codes.Unimplemented {
		t.Fatalf("SummarizeThread with principal code = %v, want Unimplemented", status.Code(err))
	}
}
