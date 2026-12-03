package postfix_test

import (
	"strings"
	"testing"

	"github.com/bushixiucai/urmail/internal/mail/postfix"
)

// composeNode is the post-cutover topology: rendered config dir injected,
// no preserved legacy stack, policy service enabled.
func composeNode() postfix.NodeConfig {
	n := defaultNodeConfig()
	n.ConfigDir = "/srv/urmail/config/postfix"
	n.PolicyEnabled = true
	n.PolicySocket = "/srv/urmail/config/run/policy.sock"
	return n
}

// TestComposeSubmissionHasSignerAndFromBindMilters verifies that Compose
// submission (587) and smtps (465) emit the fail-closed DKIM signer (12301)
// and frombind (12302) milter chain without legacy 8893.
func TestComposeSubmissionHasSignerAndFromBindMilters(t *testing.T) {
	out, err := postfix.Generate(composeNode(), sampleSnapshot())
	if err != nil {
		t.Fatal(err)
	}
	master := out[postfix.FileMasterCF]
	if strings.Count(master, "-o smtpd_milters=inet:127.0.0.1:12301,inet:127.0.0.1:12302") != 2 {
		t.Fatalf("compose master.cf missing submission/smtps signer+frombind milters:\n%s", master)
	}
	if strings.Count(master, "-o milter_default_action=tempfail") != 2 {
		t.Fatalf("compose master.cf missing submission/smtps fail-closed action:\n%s", master)
	}
	if strings.Contains(master, "8893") {
		t.Fatalf("compose master.cf must not reference legacy 8893:\n%s", master)
	}
	// The policy check must not appear in any master.cf shape: a -o value
	// cannot contain spaces (the space form broke the parser itself) and the
	// comma form parsed as an unknown restriction. The global main.cf check
	// covers every smtpd service instead.
	if strings.Contains(master, "check_policy_service") {
		t.Fatalf("compose master.cf carries a policy check:\n%s", master)
	}
	if !strings.Contains(master, "submission inet") || !strings.Contains(master, "smtps") {
		t.Fatalf("compose master.cf lost the submission services:\n%s", master)
	}

	// The v80 preserve shape keeps the fail-closed chain: its milters are
	// live host services (post-cutover evidence: 8891/8893 listening).
	v80 := defaultNodeConfig()
	v80.V80Preserve = true
	v80.PolicyEnabled = true
	v80.PolicySocket = "private/policy"
	out, err = postfix.Generate(v80, sampleSnapshot())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(out[postfix.FileMasterCF], "-o milter_default_action=tempfail") != 2 {
		t.Fatalf("v80 master.cf lost the submission/smtps fail-closed overrides:\n%s", out[postfix.FileMasterCF])
	}

	// Host shape (no config dir) keeps the historical override as well;
	// with the policy service enabled it also keeps both policy checks.
	hostEnabled := defaultNodeConfig()
	hostEnabled.PolicyEnabled = true
	hostEnabled.PolicySocket = "private/policy"
	out, err = postfix.Generate(hostEnabled, sampleSnapshot())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(out[postfix.FileMasterCF], "-o milter_default_action=tempfail") != 2 {
		t.Fatalf("host master.cf lost the submission/smtps overrides:\n%s", out[postfix.FileMasterCF])
	}
	for _, shape := range []struct{ name, master string }{
		{"v80", func() string {
			n := defaultNodeConfig()
			n.V80Preserve = true
			n.PolicyEnabled = true
			n.PolicySocket = "private/policy"
			out, err := postfix.Generate(n, sampleSnapshot())
			if err != nil {
				t.Fatal(err)
			}
			return out[postfix.FileMasterCF]
		}()},
		{"host", out[postfix.FileMasterCF]},
	} {
		if strings.Contains(shape.master, "smtpd_data_restrictions") {
			t.Fatalf("%s master.cf still carries a data-restrictions override:\n%s", shape.name, shape.master)
		}
	}
}

// TestComposePostfixLogsToSharedFile is the Compose mail log regression: the
// container has no syslog, so the rendered main.cf must route mail logging to
// the shared /var/log/urmail/mail.log; the host deployment keeps the syslog
// path unchanged.
func TestComposePostfixLogsToSharedFile(t *testing.T) {
	out, err := postfix.Generate(composeNode(), sampleSnapshot())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out[postfix.FileMainCF], "maillog_file = /var/log/urmail/mail.log") {
		t.Fatalf("compose main.cf missing maillog_file:\n%s", out[postfix.FileMainCF])
	}
	out, err = postfix.Generate(defaultNodeConfig(), sampleSnapshot())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out[postfix.FileMainCF], "maillog_file") {
		t.Fatalf("host main.cf must keep the syslog default:\n%s", out[postfix.FileMainCF])
	}
}
