package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPluginCLIInstallListRemove(t *testing.T) {
	dir := t.TempDir()
	digest := "ghcr.io/urmail/telegram-bot@sha256:" + strings.Repeat("d", 64)

	var out bytes.Buffer
	if err := runPluginWithWriter(context.Background(), []string{"install", "--out-dir", dir, digest}, &out); err != nil {
		t.Fatalf("install failed: %v", err)
	}
	if !strings.Contains(out.String(), "installed plugin telegram-bot") {
		t.Fatalf("unexpected install output: %q", out.String())
	}

	composePath := filepath.Join(dir, "telegram-bot.compose.yml")
	data, err := os.ReadFile(composePath)
	if err != nil {
		t.Fatalf("read compose override: %v", err)
	}
	if !strings.Contains(string(data), digest) || strings.Contains(string(data), "privileged:") {
		t.Fatalf("unexpected compose content:\n%s", string(data))
	}

	out.Reset()
	if err := runPluginWithWriter(context.Background(), []string{"list", "--out-dir", dir}, &out); err != nil {
		t.Fatalf("list failed: %v", err)
	}
	if strings.TrimSpace(out.String()) != "telegram-bot" {
		t.Fatalf("expected telegram-bot in list output, got %q", out.String())
	}

	out.Reset()
	if err := runPluginWithWriter(context.Background(), []string{"remove", "--out-dir", dir, "telegram-bot"}, &out); err != nil {
		t.Fatalf("remove failed: %v", err)
	}
	if _, err := os.Stat(composePath); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be deleted, stat err=%v", composePath, err)
	}
}

func TestPluginCLIRejectsInvalidDigestAndID(t *testing.T) {
	dir := t.TempDir()

	cases := [][]string{
		{"install", "--out-dir", dir, "ghcr.io/urmail/telegram-bot:latest"},
		{"install", "--out-dir", dir, "ghcr.io/urmail/telegram-bot@sha256:short"},
		{"install", "--out-dir", dir, "--id", "../evil", "ghcr.io/urmail/telegram-bot@sha256:" + strings.Repeat("e", 64)},
		{"remove", "--out-dir", dir, "../evil"},
		{"unknown"},
	}

	for _, args := range cases {
		var out bytes.Buffer
		if err := runPluginWithWriter(context.Background(), args, &out); err == nil {
			t.Fatalf("expected error for args %v, got nil", args)
		}
	}
}
