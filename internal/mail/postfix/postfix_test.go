package postfix_test

import (
	"errors"
	"flag"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bushixiucai/urmail/internal/mail/postfix"
)

var update = flag.Bool("update", false, "update golden files")

func defaultNodeConfig() postfix.NodeConfig {
	return postfix.NodeConfig{
		Hostname:       "mail.example.test",
		PrimaryDomain:  "example.com",
		StorageRoot:    "/var/mail",
		TLSCertFile:    "/var/mail/ssl/mail.example.test.cert",
		TLSKeyFile:     "/var/mail/ssl/mail.example.test.key",
		PolicyEnabled:  false,
		PolicySocket:   "private/policy",
		ArchiveEnabled: false,
		ArchiveSocket:  "private/urmail-archive",
	}
}

// TestPureFunctionConstraint guarantees that the postfix package does not import
// database/sql or os/exec.
func TestPureFunctionConstraint(t *testing.T) {
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, ".", nil, parser.ImportsOnly) //nolint:staticcheck // Source-only import policy intentionally includes all build variants.
	if err != nil {
		t.Fatalf("parse postfix package: %v", err)
	}

	disallowed := map[string]bool{
		"database/sql": true,
		"os/exec":      true,
		"os":           true,
	}

	for _, pkg := range pkgs {
		for filename, file := range pkg.Files {
			if strings.HasSuffix(filename, "_test.go") {
				continue
			}
			for _, imp := range file.Imports {
				path := strings.Trim(imp.Path.Value, `"`)
				if disallowed[path] {
					t.Errorf("file %s imports disallowed package %s (generator must be pure)", filename, path)
				}
			}
		}
	}
}

// TestGoldenCases covers standard mail, policy and archive configurations.
func TestGoldenCases(t *testing.T) {
	cases := []struct {
		name string
		node postfix.NodeConfig
		snap postfix.Snapshot
	}{
		{
			name: "archive_on",
			node: func() postfix.NodeConfig {
				cfg := defaultNodeConfig()
				cfg.ArchiveEnabled = true
				cfg.ArchiveHMACKey = []byte("0123456789abcdef0123456789abcdef")
				return cfg
			}(),
			snap: postfix.Snapshot{Domains: []postfix.Domain{{FQDN: "example.com", Status: "active"}}, Mailboxes: []postfix.Mailbox{{ID: 11, TenantID: 7, Address: "alice@example.com", Status: "active"}}},
		},
		{
			name: "empty",
			node: defaultNodeConfig(),
			snap: postfix.Snapshot{},
		},
		{
			name: "single_tenant",
			node: defaultNodeConfig(),
			snap: postfix.Snapshot{
				Domains: []postfix.Domain{
					{FQDN: "example.com", Status: "active"},
				},
				Mailboxes: []postfix.Mailbox{
					{Address: "alice@example.com", Status: "active"},
					{Address: "bob@example.com", Status: "active"},
				},
				Aliases: []postfix.Alias{
					{Domain: "example.com", LocalPart: "info", Target: "alice@example.com", Kind: "alias"},
				},
			},
		},
		{
			name: "multi_tenant",
			node: defaultNodeConfig(),
			snap: postfix.Snapshot{
				Domains: []postfix.Domain{
					{FQDN: "tenant-c.org", Status: "active"},
					{FQDN: "tenant-a.com", Status: "active"},
					{FQDN: "tenant-b.net", Status: "active"},
				},
				Mailboxes: []postfix.Mailbox{
					{Address: "admin@tenant-b.net", Status: "active"},
					{Address: "user@tenant-a.com", Status: "active"},
					{Address: "root@tenant-c.org", Status: "active"},
					{Address: "admin@tenant-a.com", Status: "active"},
				},
				Aliases: []postfix.Alias{
					{Domain: "tenant-a.com", LocalPart: "contact", Target: "admin@tenant-a.com", Kind: "alias"},
					{Domain: "tenant-b.net", LocalPart: "support", Target: "admin@tenant-b.net", Kind: "alias"},
				},
			},
		},
		{
			name: "catchall",
			node: defaultNodeConfig(),
			snap: postfix.Snapshot{
				Domains: []postfix.Domain{
					{FQDN: "example.com", Status: "active"},
				},
				Mailboxes: []postfix.Mailbox{
					{Address: "admin@example.com", Status: "active"},
					{Address: "staff@example.com", Status: "active"},
				},
				Aliases: []postfix.Alias{
					{Domain: "example.com", LocalPart: "admin-alias", Target: "admin@example.com", Kind: "alias"},
					{Domain: "example.com", LocalPart: "forwarder", Target: "external@gmail.com", Kind: "forward"},
					{Domain: "example.com", LocalPart: "", Target: "staff@example.com", Kind: "catchall"},
				},
			},
		},
		{
			name: "policy_on",
			node: func() postfix.NodeConfig {
				n := defaultNodeConfig()
				n.PolicyEnabled = true
				n.PolicySocket = "private/urmail-policy"
				return n
			}(),
			snap: postfix.Snapshot{
				Domains: []postfix.Domain{
					{FQDN: "example.com", Status: "active"},
				},
				Mailboxes: []postfix.Mailbox{
					{Address: "user@example.com", Status: "active"},
				},
			},
		},
		{
			name: "policy_off",
			node: func() postfix.NodeConfig {
				n := defaultNodeConfig()
				n.PolicyEnabled = false
				return n
			}(),
			snap: postfix.Snapshot{
				Domains: []postfix.Domain{
					{FQDN: "example.com", Status: "active"},
				},
				Mailboxes: []postfix.Mailbox{
					{Address: "user@example.com", Status: "active"},
				},
			},
		},
		{
			// Compose shape (URMAIL_RENDERED_CONFIG_DIR contract): the Postfix
			// config_dir lives under the render root, so every file-map
			// reference must point at the rendered mount surface.
			name: "compose_rendered_config",
			node: func() postfix.NodeConfig {
				n := defaultNodeConfig()
				n.ConfigDir = "/srv/urmail/config/postfix"
				return n
			}(),
			snap: postfix.Snapshot{
				Domains: []postfix.Domain{
					{FQDN: "example.com", Status: "active"},
				},
				Mailboxes: []postfix.Mailbox{
					{Address: "user@example.com", Status: "active"},
				},
			},
		},
	}

	expectedFiles := []struct {
		key      string
		filename string
	}{
		{postfix.FileMainCF, "main.cf"},
		{postfix.FileSpamHeaderChecks, "spam-header-checks"},
		{postfix.FileMasterCF, "master.cf"},
		{postfix.FileVirtualMailboxMap, "virtual_mailbox.map"},
		{postfix.FileVirtualAliasMap, "virtual_alias.map"},
		{postfix.FileSenderLoginMap, "sender_login.map"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := postfix.Generate(tc.node, tc.snap)
			if err != nil {
				t.Fatalf("Generate failed: %v", err)
			}

			files := append([]struct {
				key      string
				filename string
			}(nil), expectedFiles...)
			if tc.node.ArchiveEnabled {
				files = append(files, struct {
					key      string
					filename string
				}{postfix.FileArchiveBCCMap, "archive_bcc.map"}, struct {
					key      string
					filename string
				}{postfix.FileArchiveTransportMap, "archive_transport.map"}, struct {
					key      string
					filename string
				}{postfix.FileArchiveDenyMap, "archive_deny.map"})
			}
			if len(out) != len(files) {
				t.Fatalf("expected %d files, got %d", len(files), len(out))
			}

			goldenDir := filepath.Join("testdata", "golden", tc.name)
			if *update {
				if err := os.MkdirAll(goldenDir, 0o755); err != nil {
					t.Fatalf("mkdir %s: %v", goldenDir, err)
				}
			}

			for _, ef := range files {
				content, ok := out[ef.key]
				if !ok {
					t.Errorf("missing output key %q", ef.key)
					continue
				}

				// Common structure checks
				if !strings.HasSuffix(content, "\n") {
					t.Errorf("%s does not end with newline", ef.key)
				}
				if !strings.HasPrefix(content, "# Generated by urmaild. DO NOT EDIT.\n") {
					t.Errorf("%s missing header banner", ef.key)
				}

				goldenFile := filepath.Join(goldenDir, ef.filename)
				if *update {
					if err := os.WriteFile(goldenFile, []byte(content), 0o644); err != nil {
						t.Fatalf("write golden file %s: %v", goldenFile, err)
					}
				} else {
					expected, err := os.ReadFile(goldenFile)
					if err != nil {
						t.Fatalf("read golden file %s: %v (run with -update to generate)", goldenFile, err)
					}
					if string(expected) != content {
						t.Errorf("content mismatch in %s for case %s:\n--- Expected ---\n%s\n--- Got ---\n%s", ef.filename, tc.name, string(expected), content)
					}
				}
			}
		})
	}
}

// TestDeterminism ensures repeated runs on identical snapshot produce byte-for-byte identical output.
func TestDeterminism(t *testing.T) {
	node := defaultNodeConfig()
	snap := postfix.Snapshot{
		Domains: []postfix.Domain{
			{FQDN: "z.com", Status: "active"},
			{FQDN: "a.com", Status: "active"},
			{FQDN: "m.com", Status: "active"},
		},
		Mailboxes: []postfix.Mailbox{
			{Address: "z@z.com", Status: "active"},
			{Address: "a@a.com", Status: "active"},
			{Address: "b@a.com", Status: "active"},
		},
		Aliases: []postfix.Alias{
			{Domain: "z.com", LocalPart: "info", Target: "z@z.com", Kind: "alias"},
			{Domain: "a.com", LocalPart: "", Target: "a@a.com", Kind: "catchall"},
			{Domain: "a.com", LocalPart: "contact", Target: "b@a.com", Kind: "alias"},
		},
	}

	out1, err := postfix.Generate(node, snap)
	if err != nil {
		t.Fatalf("first generate: %v", err)
	}

	out2, err := postfix.Generate(node, snap)
	if err != nil {
		t.Fatalf("second generate: %v", err)
	}

	for k, v1 := range out1 {
		v2 := out2[k]
		if v1 != v2 {
			t.Errorf("output %s is not deterministic", k)
		}
	}
}

// TestErrorPaths tests the error paths without golden files.
func TestErrorPaths(t *testing.T) {
	node := defaultNodeConfig()

	t.Run("invalid_config_hostname", func(t *testing.T) {
		badNode := node
		badNode.Hostname = "invalid_hostname"
		_, err := postfix.Generate(badNode, postfix.Snapshot{})
		if err == nil || !strings.Contains(err.Error(), postfix.ErrInvalidConfig.Error()) {
			t.Errorf("expected ErrInvalidConfig, got %v", err)
		}
	})

	t.Run("invalid_status_domain", func(t *testing.T) {
		snap := postfix.Snapshot{
			Domains: []postfix.Domain{
				{FQDN: "example.com", Status: "disabled"},
			},
		}
		_, err := postfix.Generate(node, snap)
		if err == nil || !strings.Contains(err.Error(), postfix.ErrInvalidStatus.Error()) {
			t.Errorf("expected ErrInvalidStatus, got %v", err)
		}
	})

	t.Run("invalid_status_mailbox", func(t *testing.T) {
		snap := postfix.Snapshot{
			Domains: []postfix.Domain{
				{FQDN: "example.com", Status: "active"},
			},
			Mailboxes: []postfix.Mailbox{
				{Address: "user@example.com", Status: "suspended"},
			},
		}
		_, err := postfix.Generate(node, snap)
		if err == nil || !strings.Contains(err.Error(), postfix.ErrInvalidStatus.Error()) {
			t.Errorf("expected ErrInvalidStatus, got %v", err)
		}
	})

	t.Run("alias_conflict_duplicate_alias", func(t *testing.T) {
		snap := postfix.Snapshot{
			Domains: []postfix.Domain{
				{FQDN: "example.com", Status: "active"},
			},
			Mailboxes: []postfix.Mailbox{
				{Address: "user@example.com", Status: "active"},
			},
			Aliases: []postfix.Alias{
				{Domain: "example.com", LocalPart: "info", Target: "user@example.com", Kind: "alias"},
				{Domain: "example.com", LocalPart: "info", Target: "ext@other.com", Kind: "forward"},
			},
		}
		_, err := postfix.Generate(node, snap)
		if err == nil || !strings.Contains(err.Error(), postfix.ErrAliasConflict.Error()) {
			t.Errorf("expected ErrAliasConflict, got %v", err)
		}
	})

	t.Run("alias_conflict_with_mailbox", func(t *testing.T) {
		snap := postfix.Snapshot{
			Domains: []postfix.Domain{
				{FQDN: "example.com", Status: "active"},
			},
			Mailboxes: []postfix.Mailbox{
				{Address: "info@example.com", Status: "active"},
			},
			Aliases: []postfix.Alias{
				{Domain: "example.com", LocalPart: "info", Target: "other@example.com", Kind: "alias"},
			},
		}
		_, err := postfix.Generate(node, snap)
		if err == nil || !strings.Contains(err.Error(), postfix.ErrAliasConflict.Error()) {
			t.Errorf("expected ErrAliasConflict, got %v", err)
		}
	})

	t.Run("alias_cycle_direct_and_chain", func(t *testing.T) {
		// A -> B -> C -> A
		snap := postfix.Snapshot{
			Domains: []postfix.Domain{
				{FQDN: "example.com", Status: "active"},
			},
			Aliases: []postfix.Alias{
				{Domain: "example.com", LocalPart: "a", Target: "b@example.com", Kind: "alias"},
				{Domain: "example.com", LocalPart: "b", Target: "c@example.com", Kind: "alias"},
				{Domain: "example.com", LocalPart: "c", Target: "a@example.com", Kind: "alias"},
			},
		}
		_, err := postfix.Generate(node, snap)
		if err == nil || !strings.Contains(err.Error(), postfix.ErrAliasCycle.Error()) {
			t.Errorf("expected ErrAliasCycle, got %v", err)
		}
	})

	t.Run("alias_self_loop", func(t *testing.T) {
		snap := postfix.Snapshot{
			Domains: []postfix.Domain{
				{FQDN: "example.com", Status: "active"},
			},
			Aliases: []postfix.Alias{
				{Domain: "example.com", LocalPart: "self", Target: "self@example.com", Kind: "alias"},
			},
		}
		_, err := postfix.Generate(node, snap)
		if err == nil || !strings.Contains(err.Error(), postfix.ErrAliasCycle.Error()) {
			t.Errorf("expected ErrAliasCycle, got %v", err)
		}
	})

	// MAIL-01 follow-up: a render failure must name the offending alias so an
	// operator can locate the row immediately.
	t.Run("invalid_target_error_names_alias_coordinates", func(t *testing.T) {
		snap := postfix.Snapshot{
			Domains: []postfix.Domain{
				{FQDN: "example.com", Status: "active"},
			},
			Aliases: []postfix.Alias{
				{Domain: "example.com", LocalPart: "poison", Target: "a*b@outside.test", Kind: "alias"},
			},
		}
		_, err := postfix.Generate(node, snap)
		if err == nil || !errors.Is(err, postfix.ErrInvalidTarget) {
			t.Fatalf("expected ErrInvalidTarget, got %v", err)
		}
		for _, want := range []string{"poison", "example.com"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error %q does not name alias coordinate %q", err, want)
			}
		}
	})

	t.Run("invalid_catchall_local_part", func(t *testing.T) {
		snap := postfix.Snapshot{
			Domains: []postfix.Domain{
				{FQDN: "example.com", Status: "active"},
			},
			Aliases: []postfix.Alias{
				{Domain: "example.com", LocalPart: "notempty", Target: "target@example.com", Kind: "catchall"},
			},
		}
		_, err := postfix.Generate(node, snap)
		if err == nil || !strings.Contains(err.Error(), postfix.ErrInvalidAlias.Error()) {
			t.Errorf("expected ErrInvalidAlias, got %v", err)
		}
	})

	t.Run("empty_tls_cert_file", func(t *testing.T) {
		badNode := node
		badNode.TLSCertFile = ""
		_, err := postfix.Generate(badNode, postfix.Snapshot{})
		if err == nil || !strings.Contains(err.Error(), postfix.ErrInvalidConfig.Error()) {
			t.Errorf("expected ErrInvalidConfig, got %v", err)
		}
	})

	t.Run("empty_tls_key_file", func(t *testing.T) {
		badNode := node
		badNode.TLSKeyFile = "  "
		_, err := postfix.Generate(badNode, postfix.Snapshot{})
		if err == nil || !strings.Contains(err.Error(), postfix.ErrInvalidConfig.Error()) {
			t.Errorf("expected ErrInvalidConfig, got %v", err)
		}
	})
}

func TestSubmissionMilterOverrideRemainsOneArgument(t *testing.T) {
	for _, preserve := range []bool{false, true} {
		for _, external := range []bool{false, true} {
			node := defaultNodeConfig()
			node.V80Preserve = preserve
			node.PolicyEnabled = true
			node.PreserveExternalOpenDKIM = external
			files, err := postfix.Generate(node, postfix.Snapshot{})
			if err != nil {
				t.Fatal(err)
			}
			overrides := 0
			for _, line := range strings.Split(files[postfix.FileMasterCF], "\n") {
				if !strings.Contains(line, "-o smtpd_milters=") {
					continue
				}
				overrides++
				if len(strings.Fields(line)) != 2 {
					t.Fatalf("milter list split into extra smtpd arguments: %q", line)
				}
			}
			if overrides != 2 {
				t.Fatalf("submission/smtps override count=%d", overrides)
			}
		}
	}
}

func TestInboundPluginMilterAddr(t *testing.T) {
	t.Run("omitted_by_default", func(t *testing.T) {
		files, err := postfix.Generate(defaultNodeConfig(), postfix.Snapshot{})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(files[postfix.FileMainCF], "12303") {
			t.Fatalf("unexpected inbound plugin milter in main.cf:\n%s", files[postfix.FileMainCF])
		}
	})

	t.Run("node_config_adds_to_port25_smtpd_milters_only", func(t *testing.T) {
		node := defaultNodeConfig()
		node.InboundPluginMilterAddr = "127.0.0.1:12303"
		files, err := postfix.Generate(node, postfix.Snapshot{})
		if err != nil {
			t.Fatal(err)
		}
		mainCF := files[postfix.FileMainCF]
		if !strings.Contains(mainCF, "smtpd_milters = inet:127.0.0.1:12301, inet:127.0.0.1:12303\n") {
			t.Fatalf("main.cf missing inbound plugin milter in smtpd_milters:\n%s", mainCF)
		}
		if !strings.Contains(mainCF, "non_smtpd_milters = inet:127.0.0.1:12301\n") {
			t.Fatalf("non_smtpd_milters should not include inbound plugin milter:\n%s", mainCF)
		}
		if strings.Contains(files[postfix.FileMasterCF], "12303") {
			t.Fatalf("submission/smtps master.cf overrides should not include inbound plugin milter:\n%s", files[postfix.FileMasterCF])
		}
	})

	t.Run("snapshot_config_also_supported", func(t *testing.T) {
		snap := postfix.Snapshot{InboundPluginMilterAddr: "inet:127.0.0.1:12303"}
		files, err := postfix.Generate(defaultNodeConfig(), snap)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(files[postfix.FileMainCF], "smtpd_milters = inet:127.0.0.1:12301, inet:127.0.0.1:12303\n") {
			t.Fatalf("main.cf missing inbound plugin milter from snapshot:\n%s", files[postfix.FileMainCF])
		}
	})
}
