package grpcx

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/bushixiucai/urmail/internal/platform/principal"
)

type echoRequest struct {
	Message string `json:"message"`
}

type echoResponse struct {
	Message     string `json:"message"`
	UserID      int64  `json:"user_id"`
	SubType     string `json:"sub_type"`
	DomainScope string `json:"domain_scope"`
}

type testEchoService interface {
	Echo(ctx context.Context, req *echoRequest) (*echoResponse, error)
	StreamEcho(stream grpc.ServerStream) error
}

type echoServer struct{}

func (s *echoServer) Echo(ctx context.Context, req *echoRequest) (*echoResponse, error) {
	p, _ := principal.FromContext(ctx)
	return &echoResponse{
		Message:     req.Message,
		UserID:      p.UserID,
		SubType:     p.SubType,
		DomainScope: p.DomainScope,
	}, nil
}

func (s *echoServer) StreamEcho(stream grpc.ServerStream) error {
	p, _ := principal.FromContext(stream.Context())
	for {
		var req echoRequest
		err := stream.RecvMsg(&req)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := stream.SendMsg(&echoResponse{
			Message:     req.Message,
			UserID:      p.UserID,
			SubType:     p.SubType,
			DomainScope: p.DomainScope,
		}); err != nil {
			return err
		}
	}
}

var testServiceDesc = grpc.ServiceDesc{
	ServiceName: "urmail.v2.TestEchoService",
	HandlerType: (*testEchoService)(nil),
	Methods: []grpc.MethodDesc{
		{
			MethodName: "Echo",
			Handler: func(srv any, ctx context.Context, dec func(any) error, interceptor grpc.UnaryServerInterceptor) (any, error) {
				in := new(echoRequest)
				if err := dec(in); err != nil {
					return nil, err
				}
				if interceptor == nil {
					return srv.(testEchoService).Echo(ctx, in)
				}
				info := &grpc.UnaryServerInfo{
					Server:     srv,
					FullMethod: "/urmail.v2.TestEchoService/Echo",
				}
				handler := func(ctx context.Context, req any) (any, error) {
					return srv.(testEchoService).Echo(ctx, req.(*echoRequest))
				}
				return interceptor(ctx, in, info, handler)
			},
		},
	},
	Streams: []grpc.StreamDesc{
		{
			StreamName:    "StreamEcho",
			ServerStreams: true,
			ClientStreams: true,
			Handler: func(srv any, stream grpc.ServerStream) error {
				return srv.(testEchoService).StreamEcho(stream)
			},
		},
	},
}

func newTestSigner(t *testing.T, secret string, now time.Time) *principal.HMACSigner {
	t.Helper()
	s, err := principal.NewHMACSigner("kid-1", []byte(secret), principal.WithClock(func() time.Time {
		return now
	}))
	if err != nil {
		t.Fatalf("NewHMACSigner: %v", err)
	}
	return s
}

func TestBufconn_JSONCodecAndPrincipalPropagation(t *testing.T) {
	fixedNow := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	signer := newTestSigner(t, "shared-secret", fixedNow)
	wrongSigner := newTestSigner(t, "wrong-secret", fixedNow)

	lis := ListenBufconn(0)
	srv := grpc.NewServer(
		grpc.UnaryInterceptor(UnaryServerInterceptor(signer, WithClock(func() time.Time { return fixedNow }))),
		grpc.StreamInterceptor(StreamServerInterceptor(signer, WithClock(func() time.Time { return fixedNow }))),
	)
	srv.RegisterService(&testServiceDesc, &echoServer{})
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)

	// Valid client with Principal in context.
	conn, err := DialBufconn(
		lis,
		grpc.WithUnaryInterceptor(UnaryClientInterceptor(signer)),
		grpc.WithStreamInterceptor(StreamClientInterceptor(signer)),
	)
	if err != nil {
		t.Fatalf("DialBufconn: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	ctx := principal.WithContext(context.Background(), principal.Principal{
		TenantID:    1,
		UserID:      99,
		SubType:     principal.SubTypeAdmin,
		DomainScope: "all",
	})

	var resp echoResponse
	if err := conn.Invoke(ctx, "/urmail.v2.TestEchoService/Echo", &echoRequest{Message: "hello"}, &resp); err != nil {
		t.Fatalf("Invoke Echo: %v", err)
	}
	if resp.Message != "hello" || resp.UserID != 99 || resp.SubType != principal.SubTypeAdmin || resp.DomainScope != "all" {
		t.Fatalf("unexpected unary response: %+v", resp)
	}

	// Stream propagation.
	stream, err := conn.NewStream(ctx, &testServiceDesc.Streams[0], "/urmail.v2.TestEchoService/StreamEcho")
	if err != nil {
		t.Fatalf("NewStream: %v", err)
	}
	if err := stream.SendMsg(&echoRequest{Message: "ping"}); err != nil {
		t.Fatalf("SendMsg: %v", err)
	}
	if err := stream.CloseSend(); err != nil {
		t.Fatalf("CloseSend: %v", err)
	}
	var sResp echoResponse
	if err := stream.RecvMsg(&sResp); err != nil {
		t.Fatalf("RecvMsg: %v", err)
	}
	if sResp.Message != "ping" || sResp.UserID != 99 || sResp.SubType != principal.SubTypeAdmin {
		t.Fatalf("unexpected stream response: %+v", sResp)
	}

	// Missing principal must be rejected with Unauthenticated.
	if err := conn.Invoke(context.Background(), "/urmail.v2.TestEchoService/Echo", &echoRequest{Message: "anon"}, &resp); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("expected Unauthenticated for missing principal, got %v", err)
	}

	// Invalid signature must be rejected with Unauthenticated.
	badConn, err := DialBufconn(lis, grpc.WithUnaryInterceptor(UnaryClientInterceptor(wrongSigner)))
	if err != nil {
		t.Fatalf("DialBufconn badConn: %v", err)
	}
	t.Cleanup(func() { _ = badConn.Close() })

	if err := badConn.Invoke(ctx, "/urmail.v2.TestEchoService/Echo", &echoRequest{Message: "forged"}, &resp); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("expected Unauthenticated for wrong signer, got %v", err)
	}
}

func TestUnixSocket_Transport(t *testing.T) {
	fixedNow := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	signer := newTestSigner(t, "unix-secret", fixedNow)
	tmpDir, err := os.MkdirTemp("/tmp", "ugx-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmpDir) })
	sockPath := filepath.Join(tmpDir, "t.sock")

	lis, err := ListenUnix(sockPath)
	if err != nil {
		t.Fatalf("ListenUnix: %v", err)
	}
	srv := grpc.NewServer(
		grpc.UnaryInterceptor(UnaryServerInterceptor(signer, WithClock(func() time.Time { return fixedNow }))),
	)
	srv.RegisterService(&testServiceDesc, &echoServer{})
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)

	conn, err := DialUnix(sockPath, grpc.WithUnaryInterceptor(UnaryClientInterceptor(signer)))
	if err != nil {
		t.Fatalf("DialUnix: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	ctx := principal.WithContext(context.Background(), principal.Principal{
		TenantID:  1,
		MailboxID: 501,
		SubType:   principal.SubTypeMailbox,
	})
	var resp echoResponse
	if err := conn.Invoke(ctx, "/urmail.v2.TestEchoService/Echo", &echoRequest{Message: "unix-ok"}, &resp); err != nil {
		if strings.Contains(err.Error(), "operation not permitted") {
			t.Skipf("sandbox blocks unix socket connect: %v", err)
		}
		t.Fatalf("Invoke over unix: %v", err)
	}
	if resp.Message != "unix-ok" || resp.SubType != principal.SubTypeMailbox {
		t.Fatalf("unexpected unix response: %+v", resp)
	}
}
