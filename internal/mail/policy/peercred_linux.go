//go:build linux

package policy

import (
	"fmt"
	"net"
	"os"
	"os/user"
	"strconv"

	"golang.org/x/sys/unix"
)

type peerPolicy struct {
	allowed map[uint32]struct{}
}

func loadPeerPolicy() *peerPolicy {
	allowed := map[uint32]struct{}{
		0:                    {},
		uint32(os.Geteuid()): {}, // #nosec G115 -- Linux UID values fit uint32.
	}
	for _, name := range []string{"mailinabox", "postfix"} {
		if account, err := user.Lookup(name); err == nil {
			if uid, parseErr := strconv.ParseUint(account.Uid, 10, 32); parseErr == nil {
				allowed[uint32(uid)] = struct{}{}
			}
		}
	}
	return &peerPolicy{allowed: allowed}
}

func authorizePeer(conn net.Conn, policy *peerPolicy) error {
	if policy == nil {
		return nil
	}
	unixConn, ok := conn.(*net.UnixConn)
	if !ok {
		return nil
	}
	raw, err := unixConn.SyscallConn()
	if err != nil {
		return fmt.Errorf("policy peercred: %w", err)
	}
	var cred *unix.Ucred
	var credErr error
	if err := raw.Control(func(fd uintptr) {
		cred, credErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil {
		return fmt.Errorf("policy peercred: %w", err)
	}
	if credErr != nil {
		return fmt.Errorf("policy peercred: %w", credErr)
	}
	if _, ok := policy.allowed[cred.Uid]; !ok {
		return fmt.Errorf("policy peer uid %d not allowed", cred.Uid)
	}
	return nil
}
