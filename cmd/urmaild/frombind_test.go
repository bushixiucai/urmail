package main

import (
	"testing"

	"github.com/bushixiucai/urmail/internal/config"
)

func TestFrombindSenderLoginMapPath(t *testing.T) {
	composeCfg := &config.Config{RenderedConfigDir: "/srv/urmail/config"}
	if got := frombindSenderLoginMapPath(composeCfg); got != "/srv/urmail/config/postfix/urmail/sender_login.map" {
		t.Fatalf("compose frombindSenderLoginMapPath = %q, want /srv/urmail/config/postfix/urmail/sender_login.map", got)
	}

	hostCfg := &config.Config{}
	if got := frombindSenderLoginMapPath(hostCfg); got != "/etc/postfix/urmail/sender_login.map" {
		t.Fatalf("host frombindSenderLoginMapPath = %q, want /etc/postfix/urmail/sender_login.map", got)
	}

	if got := frombindSenderLoginMapPath(nil); got != "/etc/postfix/urmail/sender_login.map" {
		t.Fatalf("nil frombindSenderLoginMapPath = %q, want /etc/postfix/urmail/sender_login.map", got)
	}
}
