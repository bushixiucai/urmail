package grpcx

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
)

const (
	// DefaultBufconnSize is the default in-memory ring buffer size (1 MiB)
	// used for all-in-one in-process gRPC communication.
	DefaultBufconnSize = 1024 * 1024

	// ModeAllInOne runs all services in one process communicating via bufconn.
	ModeAllInOne = "all-in-one"
	// ModeSplit runs services in separate processes communicating via Unix socket or TCP/mTLS.
	ModeSplit = "split"
)

// TLSConfig configures optional TLS or mutual TLS (mTLS) for TCP transport.
type TLSConfig struct {
	CertFile          string
	KeyFile           string
	CAFile            string
	ServerName        string
	RequireClientCert bool
}

// ListenBufconn creates an in-process bufconn.Listener for all-in-one mode.
func ListenBufconn(bufferSize int) *bufconn.Listener {
	if bufferSize <= 0 {
		bufferSize = DefaultBufconnSize
	}
	return bufconn.Listen(bufferSize)
}

// DialBufconn creates a gRPC client connection to an in-process bufconn.Listener
// configured to use the JSON codec by default.
func DialBufconn(lis *bufconn.Listener, opts ...grpc.DialOption) (*grpc.ClientConn, error) {
	if lis == nil {
		return nil, errors.New("grpcx: nil bufconn listener")
	}
	baseOpts := make([]grpc.DialOption, 0, 3+len(opts))
	baseOpts = append(baseOpts,
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
			return lis.Dial()
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.CallContentSubtype(JSONCodecName)),
	)
	baseOpts = append(baseOpts, opts...)
	return grpc.NewClient("passthrough:///bufnet", baseOpts...)
}

// ListenUnix creates a Unix domain socket listener for split-mode local IPC,
// removing any stale socket file at socketPath first.
func ListenUnix(socketPath string) (net.Listener, error) {
	if socketPath == "" {
		return nil, errors.New("grpcx: empty unix socket path")
	}
	if err := os.MkdirAll(filepath.Dir(socketPath), 0o750); err != nil {
		return nil, fmt.Errorf("grpcx: mkdir socket parent: %w", err)
	}
	if err := os.RemoveAll(socketPath); err != nil {
		return nil, fmt.Errorf("grpcx: remove stale socket: %w", err)
	}
	lis, err := (&net.ListenConfig{}).Listen(context.Background(), "unix", socketPath)
	if err != nil {
		return nil, fmt.Errorf("grpcx: listen unix %s: %w", socketPath, err)
	}
	if err := os.Chmod(socketPath, 0o660); err != nil {
		_ = lis.Close()
		return nil, fmt.Errorf("grpcx: chmod unix socket: %w", err)
	}
	return lis, nil
}

// DialUnix connects to a gRPC server listening on a Unix domain socket.
func DialUnix(socketPath string, opts ...grpc.DialOption) (*grpc.ClientConn, error) {
	if socketPath == "" {
		return nil, errors.New("grpcx: empty unix socket path")
	}
	baseOpts := make([]grpc.DialOption, 0, 3+len(opts))
	baseOpts = append(baseOpts,
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socketPath)
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.CallContentSubtype(JSONCodecName)),
	)
	baseOpts = append(baseOpts, opts...)
	return grpc.NewClient("passthrough:///unix", baseOpts...)
}

// ListenTCP creates a TCP listener and optional TLS/mTLS ServerOption for split mode.
func ListenTCP(addr string, tlsCfg *TLSConfig) (net.Listener, []grpc.ServerOption, error) {
	if addr == "" {
		return nil, nil, errors.New("grpcx: empty TCP address")
	}
	var serverOpts []grpc.ServerOption
	if tlsCfg != nil {
		tc, err := buildServerTLSConfig(tlsCfg)
		if err != nil {
			return nil, nil, err
		}
		serverOpts = append(serverOpts, grpc.Creds(credentials.NewTLS(tc)))
	}
	lis, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", addr)
	if err != nil {
		return nil, nil, fmt.Errorf("grpcx: listen tcp %s: %w", addr, err)
	}
	return lis, serverOpts, nil
}

// DialTCP connects to a gRPC server over TCP with optional TLS/mTLS.
func DialTCP(addr string, tlsCfg *TLSConfig, opts ...grpc.DialOption) (*grpc.ClientConn, error) {
	if addr == "" {
		return nil, errors.New("grpcx: empty TCP address")
	}
	var creds credentials.TransportCredentials
	if tlsCfg != nil {
		tc, err := buildClientTLSConfig(tlsCfg)
		if err != nil {
			return nil, err
		}
		creds = credentials.NewTLS(tc)
	} else {
		creds = insecure.NewCredentials()
	}

	baseOpts := make([]grpc.DialOption, 0, 2+len(opts))
	baseOpts = append(baseOpts,
		grpc.WithTransportCredentials(creds),
		grpc.WithDefaultCallOptions(grpc.CallContentSubtype(JSONCodecName)),
	)
	baseOpts = append(baseOpts, opts...)
	return grpc.NewClient(addr, baseOpts...)
}

func buildServerTLSConfig(cfg *TLSConfig) (*tls.Config, error) {
	if cfg.CertFile == "" || cfg.KeyFile == "" {
		return nil, errors.New("grpcx: server TLS requires CertFile and KeyFile")
	}
	cert, err := tls.LoadX509KeyPair(cfg.CertFile, cfg.KeyFile)
	if err != nil {
		return nil, fmt.Errorf("grpcx: load server keypair: %w", err)
	}
	tc := &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
	}
	if cfg.CAFile != "" {
		pool, err := loadCAPool(cfg.CAFile)
		if err != nil {
			return nil, err
		}
		tc.ClientCAs = pool
		if cfg.RequireClientCert {
			tc.ClientAuth = tls.RequireAndVerifyClientCert
		} else {
			tc.ClientAuth = tls.VerifyClientCertIfGiven
		}
	}
	return tc, nil
}

func buildClientTLSConfig(cfg *TLSConfig) (*tls.Config, error) {
	tc := &tls.Config{
		MinVersion: tls.VersionTLS13,
		ServerName: cfg.ServerName,
	}
	if cfg.CertFile != "" && cfg.KeyFile != "" {
		cert, err := tls.LoadX509KeyPair(cfg.CertFile, cfg.KeyFile)
		if err != nil {
			return nil, fmt.Errorf("grpcx: load client keypair: %w", err)
		}
		tc.Certificates = []tls.Certificate{cert}
	}
	if cfg.CAFile != "" {
		pool, err := loadCAPool(cfg.CAFile)
		if err != nil {
			return nil, err
		}
		tc.RootCAs = pool
	}
	return tc, nil
}

func loadCAPool(caFile string) (*x509.CertPool, error) {
	pemBytes, err := os.ReadFile(caFile) //nolint:gosec // G304: caFile is operator-configured TLS CA certificate path
	if err != nil {
		return nil, fmt.Errorf("grpcx: read CA file: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pemBytes) {
		return nil, errors.New("grpcx: failed to parse CA certificates")
	}
	return pool, nil
}
