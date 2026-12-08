package agentd

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bushixiucai/urmail/internal/config"
)

func newComposeApplyTestManager(t *testing.T, probeErr error) (*ApplyManager, *[]string, string) {
	t.Helper()
	tree := t.TempDir()
	renderDir := "/srv/urmail/config"
	cfg := &config.Config{
		MyHostname:         "box.example.com",
		PrimaryDomain:      "example.com",
		StorageRoot:        "/srv/urmail/data",
		DatabaseURLDovecot: "postgres://urmail_dovecot:secret@pg:5432/urmail?sslmode=disable",
		ListenAddr:         "127.0.0.1:8080",
		PublicIPv4:         "192.0.2.1",
		Nameservers:        []string{"ns1.example.com"},
		RenderedConfigDir:  renderDir,
		AgentStateRoot:     filepath.Join(tree, "state"),
	}
	m, err := NewTestApplyManager(tree, cfg)
	if err != nil {
		t.Fatal(err)
	}
	var ran []string
	m.run = func(_ context.Context, name string, args ...string) error {
		cmdLine := name + " " + strings.Join(args, " ")
		ran = append(ran, cmdLine)
		if filepath.Base(name) == "systemctl" {
			t.Fatalf("compose mode must never invoke systemctl: %s", cmdLine)
		}
		if filepath.Base(name) == "sievec" && len(args) > 0 {
			svbinPath := m.target(args[len(args)-1])
			if err := os.WriteFile(svbinPath, []byte("svbin"), 0o600); err != nil {
				return err
			}
		}
		if filepath.Base(name) == "postmap" && len(args) > 0 {
			dbPath := m.target(args[len(args)-1] + ".db")
			if err := os.WriteFile(dbPath, []byte("db"), 0o600); err != nil {
				return err
			}
		}
		return nil
	}
	m.readinessProbe = func(context.Context) error {
		return probeErr
	}
	return m, &ran, renderDir
}

func TestComposeApplyWritesReloadStampsWithoutSystemctl(t *testing.T) {
	m, ran, renderDir := newComposeApplyTestManager(t, nil)
	gen, _, err := m.Apply(json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("compose Apply failed: %v", err)
	}
	if gen == "" {
		t.Fatal("expected non-empty generation")
	}
	for _, svc := range []string{"postfix", "dovecot", "caddy"} {
		stampPath := m.target(filepath.Join(renderDir, svc, ".reload-stamp"))
		data, err := os.ReadFile(stampPath)
		if err != nil {
			t.Fatalf("missing reload stamp for %s (%s): %v", svc, stampPath, err)
		}
		if !strings.HasPrefix(string(data), gen+" ") {
			t.Fatalf("reload stamp for %s = %q, want prefix %q", svc, string(data), gen+" ")
		}
	}
	var sawDoveconf, sawPostfixCheck, sawPostmap bool
	for _, cmd := range *ran {
		if strings.Contains(cmd, "doveconf") {
			sawDoveconf = true
		}
		if strings.Contains(cmd, "postfix") && strings.Contains(cmd, "check") {
			sawPostfixCheck = true
		}
		if strings.Contains(cmd, "postmap") {
			sawPostmap = true
		}
	}
	if !sawDoveconf || !sawPostfixCheck || !sawPostmap {
		t.Fatalf("expected doveconf, postfix check, and postmap in compose apply; ran=%v", *ran)
	}
}

func TestComposeApplyRollbackWritesReloadStampsWithoutSystemctl(t *testing.T) {
	probeErr := errors.New("imaps probe failed")
	m, _, renderDir := newComposeApplyTestManager(t, probeErr)
	var probeCalled bool
	m.readinessProbe = func(context.Context) error {
		probeCalled = true
		return probeErr
	}
	_, _, err := m.Apply(json.RawMessage(`{}`))
	if err == nil {
		t.Fatal("expected Apply to fail when readinessProbe fails")
	}
	if !probeCalled {
		t.Fatal("expected readinessProbe to be called before rollback")
	}
	for _, svc := range []string{"postfix", "dovecot", "caddy"} {
		stampPath := m.target(filepath.Join(renderDir, svc, ".reload-stamp"))
		data, readErr := os.ReadFile(stampPath)
		if readErr != nil {
			t.Fatalf("missing rollback reload stamp for %s (%s): %v", svc, stampPath, readErr)
		}
		if !strings.HasPrefix(string(data), "rollback ") {
			t.Fatalf("rollback reload stamp for %s = %q, want prefix %q", svc, string(data), "rollback ")
		}
	}
}

func TestComposeRuntimeReadinessSkipsSystemctlAndRunsMailProbe(t *testing.T) {
	m, ran, _ := newComposeApplyTestManager(t, nil)
	var probeCalled bool
	m.readinessProbe = func(context.Context) error {
		probeCalled = true
		return nil
	}
	if err := m.CheckRuntimeReadiness(context.Background()); err != nil {
		t.Fatalf("CheckRuntimeReadiness failed: %v", err)
	}
	if !probeCalled {
		t.Fatal("expected readinessProbe to be called")
	}
	if len(*ran) != 0 {
		t.Fatalf("expected no external commands during compose runtime readiness, ran=%v", *ran)
	}

	wantErr := errors.New("smtp25 readiness failed")
	m.readinessProbe = func(context.Context) error {
		return wantErr
	}
	if err := m.CheckRuntimeReadiness(context.Background()); !errors.Is(err, wantErr) {
		t.Fatalf("expected %v when readinessProbe fails, got %v", wantErr, err)
	}
}

func TestComposeApplyRendersDKIMKeysWithPrivatePermissions(t *testing.T) {
	m, _, renderDir := newComposeApplyTestManager(t, nil)
	rsaKey, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	privPEM := string(pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(rsaKey),
	}))
	snapBytes, err := json.Marshal(map[string]any{
		"postfix": map[string]any{
			"Domains": []map[string]any{{"FQDN": "example.com", "Status": "active"}},
		},
		"dkim": map[string]any{
			"Domains": []map[string]any{
				{"Domain": "example.com", "Selector": "mail", "PrivateKey": privPEM},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.Apply(snapBytes); err != nil {
		t.Fatalf("compose Apply with DKIM failed: %v", err)
	}
	keyPath := m.target(filepath.Join(renderDir, "dkim", "keys", "example.com", "mail.private"))
	info, err := os.Stat(keyPath)
	if err != nil {
		t.Fatalf("stat rendered DKIM key: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("DKIM key mode = %o, want 0600", got)
	}
	for _, dir := range []string{filepath.Dir(keyPath), filepath.Dir(filepath.Dir(keyPath))} {
		dinfo, err := os.Stat(dir)
		if err != nil {
			t.Fatalf("stat DKIM dir %s: %v", dir, err)
		}
		if got := dinfo.Mode().Perm(); got != 0o700 {
			t.Fatalf("DKIM dir %s mode = %o, want 0700", dir, got)
		}
	}
	selPath := m.target(filepath.Join(renderDir, "dkim", "keys", "selectors.json"))
	selData, err := os.ReadFile(selPath)
	if err != nil {
		t.Fatalf("read selectors.json: %v", err)
	}
	if string(selData) != "{\"example.com\":\"mail\"}\n" {
		t.Fatalf("selectors.json = %q, want %q", string(selData), "{\"example.com\":\"mail\"}\n")
	}
}
