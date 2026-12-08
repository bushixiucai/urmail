package agentd

import (
	"bytes"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bushixiucai/urmail/internal/secrets"
)

func TestRenderDovecotMasterUserFromEnv(t *testing.T) {
	t.Setenv("URMAIL_DOVECOT_MASTER_SECRET", "agent-env-master-secret")
	t.Setenv("URMAIL_DOVECOT_MASTER_USER", "")

	m := testManager(t)
	var params ApplyParams
	if err := json.Unmarshal(emptyApply(), &params); err != nil {
		t.Fatal(err)
	}
	files, err := m.render(params)
	if err != nil {
		t.Fatalf("render: %v", err)
	}

	sum := sha512.Sum512([]byte("agent-env-master-secret"))
	wantHash := "{SHA512}" + base64.StdEncoding.EncodeToString(sum[:])
	wantLine := "urmail-master:" + wantHash

	var dovecotConf, masterUsers string
	for path, body := range files {
		if strings.HasSuffix(path, "dovecot.conf") {
			dovecotConf = body
		}
		if strings.HasSuffix(path, "/conf.d/urmail/master-users") {
			masterUsers = body
		}
	}
	if !strings.Contains(dovecotConf, "auth_master_user_separator = *") {
		t.Fatalf("expected auth_master_user_separator = * in dovecot.conf, got:\n%s", dovecotConf)
	}
	if !strings.Contains(masterUsers, wantLine) {
		t.Fatalf("expected %q in conf.d/urmail/master-users, got:\n%s", wantLine, masterUsers)
	}
}

func TestRenderDovecotMasterUserFromMasterKeyPath(t *testing.T) {
	t.Setenv("URMAIL_DOVECOT_MASTER_SECRET", "")
	t.Setenv("URMAIL_DOVECOT_MASTER_USER", "custom-master")

	keyPath := filepath.Join(t.TempDir(), "master.key")
	if err := os.WriteFile(keyPath, bytes.Repeat([]byte{0x42}, 32), 0o600); err != nil {
		t.Fatalf("write master key: %v", err)
	}

	box, err := secrets.Load(keyPath)
	if err != nil {
		t.Fatalf("secrets.Load: %v", err)
	}
	secret := hex.EncodeToString(box.DeriveKey(dovecotMasterKeyLabel))
	sum := sha512.Sum512([]byte(secret))
	wantLine := "custom-master:{SHA512}" + base64.StdEncoding.EncodeToString(sum[:])

	m := testManager(t)
	m.cfg.MasterKeyPath = keyPath
	m.cfg.ArchiveEnabled = false

	var params ApplyParams
	if err := json.Unmarshal(emptyApply(), &params); err != nil {
		t.Fatal(err)
	}
	files, err := m.render(params)
	if err != nil {
		t.Fatalf("render: %v", err)
	}

	var dovecotConf, masterUsers string
	for path, body := range files {
		if strings.HasSuffix(path, "dovecot.conf") {
			dovecotConf = body
		}
		if strings.HasSuffix(path, "/conf.d/urmail/master-users") {
			masterUsers = body
		}
	}
	if !strings.Contains(dovecotConf, "auth_master_user_separator = *") {
		t.Fatalf("expected auth_master_user_separator = * in dovecot.conf, got:\n%s", dovecotConf)
	}
	if !strings.Contains(masterUsers, wantLine) {
		t.Fatalf("expected %q in conf.d/urmail/master-users, got:\n%s", wantLine, masterUsers)
	}
}

func TestRenderDovecotMasterUserMissingKeyOnlyFailsWhenArchiveEnabled(t *testing.T) {
	t.Setenv("URMAIL_DOVECOT_MASTER_SECRET", "")

	var params ApplyParams
	if err := json.Unmarshal(emptyApply(), &params); err != nil {
		t.Fatal(err)
	}

	m := testManager(t)
	m.cfg.MasterKeyPath = filepath.Join(t.TempDir(), "missing.key")
	m.cfg.ArchiveEnabled = false
	if _, err := m.render(params); err != nil {
		t.Fatalf("expected render to succeed when ArchiveEnabled=false, got: %v", err)
	}

	m.cfg.ArchiveEnabled = true
	if _, err := m.render(params); err == nil {
		t.Fatal("expected render to fail when ArchiveEnabled=true and MasterKeyPath is missing")
	}
}

func TestRuntimeModeDovecotMasterUsers(t *testing.T) {
	for _, path := range []string{
		"/etc/dovecot/conf.d/urmail/master-users",
		"/srv/urmail/render/dovecot/conf.d/urmail/master-users",
	} {
		if got := runtimeMode(path); got != 0640 {
			t.Fatalf("runtimeMode(%q) = %04o, want 0640", path, got)
		}
	}
}
