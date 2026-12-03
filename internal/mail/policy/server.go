package policy

import (
	"bufio"
	"context"
	"errors"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
)

// Server runs the unix socket policy listener.
type Server struct {
	SocketPath string
	Service    *Service
	listener   net.Listener
	peerPolicy *peerPolicy
}

// NewServer builds a policy server.
func NewServer(socketPath string, svc *Service) *Server {
	return &Server{
		SocketPath: socketPath,
		Service:    svc,
		peerPolicy: loadPeerPolicy(),
	}
}

// Start starts listening on the unix socket.
func (s *Server) Start(ctx context.Context) error {
	if err := os.MkdirAll(filepath.Dir(s.SocketPath), 0o750); err != nil {
		return err
	}
	_ = os.Remove(s.SocketPath)
	l, err := (&net.ListenConfig{}).Listen(ctx, "unix", s.SocketPath)
	if err != nil {
		return err
	}
	s.listener = l

	// Never fall back to world-writable 0666: restrict to 0660 and chgrp to the
	// shared mail group (urmail-mail in Compose, postfix on host/systemd) when
	// resolvable.
	sockDir := filepath.Dir(s.SocketPath)
	for _, groupName := range []string{"urmail-mail", "postfix"} {
		if group, err := user.LookupGroup(groupName); err == nil {
			if gid, err := strconv.Atoi(group.Gid); err == nil {
				_ = os.Chown(sockDir, -1, gid)
				_ = os.Chmod(sockDir, 0o750)
				if os.Chown(s.SocketPath, -1, gid) == nil {
					break
				}
			}
		}
	}
	if err := os.Chmod(s.SocketPath, 0o660); err != nil {
		_ = s.Close()
		return err
	}

	go func() {
		<-ctx.Done()
		_ = s.Close()
	}()

	for {
		conn, err := l.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			continue
		}
		go s.handleConn(ctx, conn)
	}
}

func (s *Server) handleConn(ctx context.Context, conn net.Conn) {
	defer func() { _ = conn.Close() }()
	if err := authorizePeer(conn, s.peerPolicy); err != nil {
		return
	}
	r := bufio.NewReader(conn)

	for {
		req, err := ReadRequest(r)
		if err != nil || req == nil {
			return
		}
		decision := s.Service.Evaluate(ctx, req)
		decisionsTotal.WithLabelValues(string(decision.Action)).Inc()
		if err := WriteDecision(conn, decision); err != nil {
			return
		}
	}
}

// Close stops listening and removes the socket.
func (s *Server) Close() error {
	if s.listener != nil {
		_ = s.listener.Close()
	}
	return os.Remove(s.SocketPath)
}
