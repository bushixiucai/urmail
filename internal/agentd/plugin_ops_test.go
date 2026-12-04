package agentd

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPluginInstallRejectsBadIDAndTraversal(t *testing.T) {
	validDigest := "sha256:" + strings.Repeat("a", 64)
	cases := map[string]string{
		"empty":          "",
		"too short":      "a",
		"uppercase":      "TelegramBot",
		"path traversal": "../evil",
		"slash":          "foo/bar",
		"semicolon":      "foo;rm",
		"space":          "foo bar",
		"leading hyphen": "-bad",
	}

	for name, id := range cases {
		t.Run(name, func(t *testing.T) {
			raw, _ := json.Marshal(PluginInstallParams{PluginID: id, Digest: validDigest})
			if _, _, err := PluginInstall(raw); !errors.Is(err, ErrRejected) {
				t.Fatalf("%s: expected ErrRejected, got %v", name, err)
			}
			rawRem, _ := json.Marshal(PluginRemoveParams{PluginID: id})
			if _, _, err := PluginRemove(rawRem); !errors.Is(err, ErrRejected) {
				t.Fatalf("%s remove: expected ErrRejected, got %v", name, err)
			}
		})
	}
}

func TestPluginInstallRejectsBadDigestAndShellMetacharacters(t *testing.T) {
	cases := map[string]string{
		"empty":           "",
		"tag instead":     "ghcr.io/urmail/bot:latest",
		"short sha256":    "sha256:abcd",
		"uppercase hex":   "sha256:" + strings.Repeat("A", 64),
		"semicolon":       "ghcr.io/urmail/bot@sha256:" + strings.Repeat("a", 64) + ";id",
		"backtick":        "ghcr.io/urmail/bot@sha256:" + strings.Repeat("a", 64) + "`id`",
		"dollar subshell": "ghcr.io/urmail/$(whoami)@sha256:" + strings.Repeat("a", 64),
		"newline":         "sha256:" + strings.Repeat("a", 64) + "\nprivileged: true",
		"path traversal":  "ghcr.io/../evil@sha256:" + strings.Repeat("a", 64),
	}

	for name, digest := range cases {
		t.Run(name, func(t *testing.T) {
			raw, _ := json.Marshal(PluginInstallParams{PluginID: "telegram-bot", Digest: digest})
			if _, _, err := PluginInstall(raw); !errors.Is(err, ErrRejected) {
				t.Fatalf("%s: expected ErrRejected, got %v", name, err)
			}
		})
	}
}

func TestPluginInstallRejectsPrivilegedOrUnknownFields(t *testing.T) {
	validDigest := "sha256:" + strings.Repeat("b", 64)
	cases := map[string]string{
		"privileged flag": `{"plugin_id":"telegram-bot","digest":"` + validDigest + `","privileged":true}`,
		"network_mode":    `{"plugin_id":"telegram-bot","digest":"` + validDigest + `","network_mode":"host"}`,
		"host volumes":    `{"plugin_id":"telegram-bot","digest":"` + validDigest + `","volumes":["/:/host"]}`,
		"trailing json":   `{"plugin_id":"telegram-bot","digest":"` + validDigest + `"} {"extra":1}`,
	}

	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if _, _, err := PluginInstall(json.RawMessage(raw)); !errors.Is(err, ErrRejected) {
				t.Fatalf("%s: expected ErrRejected, got %v", name, err)
			}
		})
	}
}

func TestPluginComposeTemplateIsHardenedAndRoundTrips(t *testing.T) {
	tmpRoot := t.TempDir()
	composeDir := filepath.Join(tmpRoot, "plugins.d")
	if err := os.MkdirAll(composeDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	ociDigest := "ghcr.io/urmail/telegram-bot@sha256:" + strings.Repeat("c", 64)
	raw, _ := json.Marshal(PluginInstallParams{
		PluginID: "telegram-bot",
		Digest:   ociDigest,
	})

	out, _, err := pluginInstallToDir(raw, composeDir, []string{tmpRoot})
	if err != nil {
		t.Fatalf("pluginInstallToDir: %v", err)
	}
	if !strings.Contains(out, "installed plugin telegram-bot") {
		t.Fatalf("unexpected output: %q", out)
	}

	target := filepath.Join(composeDir, "telegram-bot.compose.yml")
	contentBytes, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read rendered compose: %v", err)
	}
	content := string(contentBytes)

	if strings.Contains(content, "privileged") || strings.Contains(content, "network_mode") || strings.Contains(content, "volumes:") {
		t.Fatalf("rendered compose must not contain privileged, network_mode, or volumes:\n%s", content)
	}
	if !strings.Contains(content, "no-new-privileges:true") || !strings.Contains(content, "read_only: true") || !strings.Contains(content, ociDigest) {
		t.Fatalf("rendered compose missing expected hardening or image:\n%s", content)
	}

	// Remove should delete the file cleanly and be idempotent.
	remRaw, _ := json.Marshal(PluginRemoveParams{PluginID: "telegram-bot"})
	if _, _, err := pluginRemoveFromDir(remRaw, composeDir, []string{tmpRoot}); err != nil {
		t.Fatalf("pluginRemoveFromDir: %v", err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be removed, stat err=%v", target, err)
	}
	if _, _, err := pluginRemoveFromDir(remRaw, composeDir, []string{tmpRoot}); err != nil {
		t.Fatalf("idempotent pluginRemoveFromDir failed: %v", err)
	}
}
