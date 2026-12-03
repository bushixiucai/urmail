//go:build !linux

package policy

import "net"

type peerPolicy struct{}

func loadPeerPolicy() *peerPolicy { return &peerPolicy{} }

func authorizePeer(_ net.Conn, _ *peerPolicy) error { return nil }
