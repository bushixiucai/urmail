package postfix_test

import (
	"strings"
	"testing"

	"github.com/bushixiucai/urmail/internal/mail/postfix"
)

// TestReceiveAuthSlotDefaultOff covers the MAIL-002 receive-auth capture
// wiring contract: with the address unset the rendered chain must stay
// byte-identical to the pre-slot output (no dead endpoint may be referenced),
// and the non_smtpd_milters chain must never carry the capture slot.
func TestReceiveAuthSlotDefaultOff(t *testing.T) {
	node := defaultNodeConfig()
	out, err := postfix.Generate(node, postfix.Snapshot{
		Domains:   []postfix.Domain{{FQDN: "example.com", Status: "active"}},
		Mailboxes: []postfix.Mailbox{{Address: "alice@example.com", Status: "active"}},
	})
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	mainCF := out["main.cf"]
	if strings.Contains(mainCF, "11339") {
		t.Fatalf("default render must not reference the capture endpoint: %s", mainCF)
	}
	if !strings.Contains(mainCF, "smtpd_milters = inet:127.0.0.1:12301\n") {
		t.Fatalf("default chain changed: %s", mainCF)
	}
}

// TestReceiveAuthSlotAppendsAfterSigningChain verifies the enabled variant:
// the capture slot re-enters AFTER the DKIM/DMARC milters on smtpd_milters
// only, across the default and both preserve variants.
func TestReceiveAuthSlotAppendsAfterSigningChain(t *testing.T) {
	cases := []struct {
		name string
		mut  func(*postfix.NodeConfig)
		want string
	}{
		{"default", func(n *postfix.NodeConfig) {}, "smtpd_milters = inet:127.0.0.1:12301, inet:127.0.0.1:11339\n"},
		{"compose-no-duplicate", func(n *postfix.NodeConfig) { n.ConfigDir = "/srv/urmail/config/postfix" }, "smtpd_milters = inet:127.0.0.1:12301, inet:127.0.0.1:11339\n"},
		{"v80-preserve", func(n *postfix.NodeConfig) { n.V80Preserve = true; n.PolicyEnabled = true }, "smtpd_milters = inet:127.0.0.1:12301, inet:127.0.0.1:8893, inet:127.0.0.1:11339\n"},
		{"v80-preserve-external", func(n *postfix.NodeConfig) {
			n.V80Preserve = true
			n.PreserveExternalOpenDKIM = true
			n.PolicyEnabled = true
		}, "smtpd_milters = inet:127.0.0.1:8891, inet:127.0.0.1:8893, inet:127.0.0.1:11339\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			node := defaultNodeConfig()
			node.ReceiveAuthMilterAddr = "127.0.0.1:11339"
			tc.mut(&node)
			out, err := postfix.Generate(node, postfix.Snapshot{
				Domains:   []postfix.Domain{{FQDN: "example.com", Status: "active"}},
				Mailboxes: []postfix.Mailbox{{Address: "alice@example.com", Status: "active"}},
			})
			if err != nil {
				t.Fatalf("generate: %v", err)
			}
			mainCF := out["main.cf"]
			if !strings.Contains(mainCF, tc.want) {
				t.Fatalf("smtpd_milters slot missing:\n%s", mainCF)
			}
			for _, line := range strings.Split(mainCF, "\n") {
				if strings.HasPrefix(line, "non_smtpd_milters") && strings.Contains(line, "11339") {
					t.Fatalf("non_smtpd_milters must not carry the capture slot: %s", line)
				}
			}
		})
	}
}

// TestReceiveAuthSlotIllegalAddressRejected: the render must REJECT (error,
// no output) any non-loopback or malformed capture address — never silently
// degrade to a slot-less chain or render a wildcard/LAN endpoint.
func TestReceiveAuthSlotIllegalAddressRejected(t *testing.T) {
	for _, addr := range []string{"10.0.0.5:11339", "0.0.0.0:11339", "example.com:11339", "127.0.0.1:0", "127.0.0.1:abc"} {
		node := defaultNodeConfig()
		node.ReceiveAuthMilterAddr = addr
		out, err := postfix.Generate(node, postfix.Snapshot{
			Domains:   []postfix.Domain{{FQDN: "example.com", Status: "active"}},
			Mailboxes: []postfix.Mailbox{{Address: "alice@example.com", Status: "active"}},
		})
		if err == nil {
			t.Fatalf("address %q must fail the render", addr)
		}
		if out != nil {
			t.Fatalf("rejected render must not produce output for %q", addr)
		}
		if !strings.Contains(err.Error(), "invalid node configuration") {
			t.Fatalf("unexpected error for %q: %v", addr, err)
		}
	}
}
