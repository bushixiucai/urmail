package dovecot_test

import (
	"strings"
	"testing"

	"github.com/bushixiucai/urmail/internal/mail/dovecot"
)

func TestMasterUserDisabledBackwardCompatible(t *testing.T) {
	base := defaultNodeConfig()
	baseOut, err := dovecot.Generate(base)
	if err != nil {
		t.Fatalf("Generate base failed: %v", err)
	}

	// Even if optional master fields are populated, MasterUserEnabled=false must
	// produce the exact same byte-for-byte output as before.
	disabled := base
	disabled.MasterUserEnabled = false
	disabled.MasterUserFile = "/etc/dovecot/custom/master-users"
	disabled.MasterUserName = "custom-master"
	disabled.MasterUserPasswordHash = "{SHA512-CRYPT}$6$hash"
	disabledOut, err := dovecot.Generate(disabled)
	if err != nil {
		t.Fatalf("Generate disabled failed: %v", err)
	}

	if len(disabledOut) != len(baseOut) {
		t.Fatalf("expected %d files, got %d", len(baseOut), len(disabledOut))
	}
	for k, want := range baseOut {
		got, ok := disabledOut[k]
		if !ok {
			t.Fatalf("missing key %s", k)
		}
		if got != want {
			t.Errorf("file %s differs when MasterUserEnabled=false", k)
		}
	}
	if _, ok := disabledOut[dovecot.FileMasterUsers]; ok {
		t.Errorf("did not expect %s when MasterUserEnabled=false", dovecot.FileMasterUsers)
	}
}

func TestMasterUserEnabledDefaults(t *testing.T) {
	node := defaultNodeConfig()
	node.MasterUserEnabled = true

	out, err := dovecot.Generate(node)
	if err != nil {
		t.Fatalf("Generate failed: %v", err)
	}

	conf := out[dovecot.FileDovecotConf]
	if !strings.Contains(conf, "auth_master_user_separator = *\n") {
		t.Errorf("dovecot.conf missing auth_master_user_separator = *:\n%s", conf)
	}

	sqlConf := out[dovecot.FileDovecotSQL]
	wantBlock := strings.Join([]string{
		"passdb {",
		"  driver = passwd-file",
		"  args = username_format=%u /etc/dovecot/conf.d/urmail/master-users",
		"  master = yes",
		"  pass = yes",
		"  override_fields = allow_nets=127.0.0.1/32,::1/128",
		"}",
	}, "\n")
	if !strings.Contains(sqlConf, wantBlock) {
		t.Errorf("dovecot-sql.conf.ext missing master passdb block:\n%s", sqlConf)
	}

	masterIdx := strings.Index(sqlConf, "driver = passwd-file")
	sqlIdx := strings.Index(sqlConf, "driver = sql")
	if masterIdx < 0 || sqlIdx < 0 || masterIdx >= sqlIdx {
		t.Errorf("master passdb must precede sql passdb (masterIdx=%d, sqlIdx=%d)", masterIdx, sqlIdx)
	}

	if _, ok := out[dovecot.FileMasterUsers]; ok {
		t.Errorf("did not expect %s when MasterUserPasswordHash is empty", dovecot.FileMasterUsers)
	}
}

func TestMasterUserEnabledWithPasswordHashAndCustomSettings(t *testing.T) {
	node := defaultNodeConfig()
	node.MasterUserEnabled = true
	node.IncludePrefix = "/etc/dovecot-custom"
	node.MasterUserName = "proxy-master"
	node.MasterUserPasswordHash = "{SHA512-CRYPT}$6$rounds=5000$salt$hash"

	out, err := dovecot.Generate(node)
	if err != nil {
		t.Fatalf("Generate failed: %v", err)
	}

	sqlConf := out[dovecot.FileDovecotSQL]
	if !strings.Contains(sqlConf, "args = username_format=%u /etc/dovecot-custom/conf.d/urmail/master-users\n") {
		t.Errorf("expected IncludePrefix-scoped default MasterUserFile in dovecot-sql.conf.ext:\n%s", sqlConf)
	}

	masterUsers, ok := out[dovecot.FileMasterUsers]
	if !ok {
		t.Fatalf("expected %s to be generated", dovecot.FileMasterUsers)
	}
	wantLine := "proxy-master:{SHA512-CRYPT}$6$rounds=5000$salt$hash\n"
	if !strings.Contains(masterUsers, wantLine) {
		t.Errorf("unexpected master-users content:\n%s", masterUsers)
	}

	// Explicit MasterUserFile overrides IncludePrefix default.
	node.MasterUserFile = "/run/secrets/master-users"
	out2, err := dovecot.Generate(node)
	if err != nil {
		t.Fatalf("Generate with explicit MasterUserFile failed: %v", err)
	}
	if !strings.Contains(out2[dovecot.FileDovecotSQL], "args = username_format=%u /run/secrets/master-users\n") {
		t.Errorf("expected explicit MasterUserFile in dovecot-sql.conf.ext:\n%s", out2[dovecot.FileDovecotSQL])
	}
}

func TestMasterUserValidationErrors(t *testing.T) {
	base := defaultNodeConfig()
	base.MasterUserEnabled = true

	cases := []struct {
		name string
		edit func(*dovecot.NodeConfig)
	}{
		{
			name: "relative_master_file",
			edit: func(n *dovecot.NodeConfig) { n.MasterUserFile = "relative/master-users" },
		},
		{
			name: "master_name_with_separator",
			edit: func(n *dovecot.NodeConfig) { n.MasterUserName = "bad*user" },
		},
		{
			name: "master_name_with_colon",
			edit: func(n *dovecot.NodeConfig) { n.MasterUserName = "bad:user" },
		},
		{
			name: "master_hash_with_colon",
			edit: func(n *dovecot.NodeConfig) { n.MasterUserPasswordHash = "{PLAIN}abc:def" },
		},
		{
			name: "master_hash_with_newline",
			edit: func(n *dovecot.NodeConfig) { n.MasterUserPasswordHash = "{PLAIN}abc\ndef" },
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base
			tc.edit(&cfg)
			if _, err := dovecot.Generate(cfg); err == nil {
				t.Errorf("expected validation error for %s, got nil", tc.name)
			}
		})
	}
}

func TestMasterUserGlobalACLs(t *testing.T) {
	disabled := defaultNodeConfig()
	disabled.MasterUserEnabled = false
	outDisabled, err := dovecot.Generate(disabled)
	if err != nil {
		t.Fatalf("Generate(disabled): %v", err)
	}
	if strings.Contains(outDisabled[dovecot.FileGlobalACL], "user=") {
		t.Fatalf("expected no master-user ACL when disabled, got:\n%s", outDisabled[dovecot.FileGlobalACL])
	}

	enabledDefault := defaultNodeConfig()
	enabledDefault.MasterUserEnabled = true
	enabledDefault.MasterUserName = ""
	outDefault, err := dovecot.Generate(enabledDefault)
	if err != nil {
		t.Fatalf("Generate(enabledDefault): %v", err)
	}
	if !strings.Contains(outDefault[dovecot.FileGlobalACL], "* user=urmail-master lrwstipekxa\n") {
		t.Fatalf("expected default master-user ACL, got:\n%s", outDefault[dovecot.FileGlobalACL])
	}

	enabledCustom := defaultNodeConfig()
	enabledCustom.MasterUserEnabled = true
	enabledCustom.MasterUserName = "custom-master"
	outCustom, err := dovecot.Generate(enabledCustom)
	if err != nil {
		t.Fatalf("Generate(enabledCustom): %v", err)
	}
	if !strings.Contains(outCustom[dovecot.FileGlobalACL], "* user=custom-master lrwstipekxa\n") {
		t.Fatalf("expected custom master-user ACL, got:\n%s", outCustom[dovecot.FileGlobalACL])
	}
}
