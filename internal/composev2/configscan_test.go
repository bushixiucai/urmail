package composev2

// Compose config scan tests: socket ban, writer restart "no", fail-closed
// structural uncertainty.

import (
	"strings"
	"testing"
)

const scanIsolatedConfig = `name: urmail-v2iso
services:
  urmaild:
    image: urmail-local:snapshot
    restart: "no"
    volumes:
      - ./data/mail:/home/user-data/mail
  postfix:
    image: urmail-local:snapshot
    restart: "no"
    volumes:
      - ./data/config:/srv/urmail/config
  dovecot:
    image: urmail-local:snapshot
    restart: "no"
  pg:
    image: pg16
    restart: unless-stopped
networks:
  isolated:
    driver: bridge
`

func TestScanComposeConfigIsolatedPasses(t *testing.T) {
	res, err := ScanComposeConfigForWriters([]byte(scanIsolatedConfig), []string{"urmaild", "postfix", "dovecot"})
	if err != nil {
		t.Fatalf("scan error: %v", err)
	}
	if !res.OK() {
		t.Fatalf("isolated config must pass, violations=%v", res.Violations)
	}
	if len(res.Services) != 4 {
		t.Fatalf("services=%v want 4", res.Services)
	}
}

func TestScanComposeConfigSocketMountRefused(t *testing.T) {
	withSocket := strings.Replace(scanIsolatedConfig,
		"- ./data/config:/srv/urmail/config",
		"- /var/run/docker.sock:/var/run/docker.sock", 1)
	res, err := ScanComposeConfigForWriters([]byte(withSocket), []string{"urmaild", "postfix", "dovecot"})
	if err != nil {
		t.Fatalf("scan error: %v", err)
	}
	if res.OK() {
		t.Fatal("docker.sock mount must be refused")
	}
	found := false
	for _, v := range res.Violations {
		if v.Kind == "socket" {
			found = true
		}
	}
	if !found {
		t.Fatalf("socket violation missing: %v", res.Violations)
	}
}

func TestScanComposeConfigWriterRestartPolicyRefused(t *testing.T) {
	bad := strings.Replace(scanIsolatedConfig, `restart: "no"`, "restart: unless-stopped", 1)
	res, err := ScanComposeConfigForWriters([]byte(bad), []string{"urmaild", "postfix", "dovecot"})
	if err != nil {
		t.Fatalf("scan error: %v", err)
	}
	if res.OK() {
		t.Fatal("writer unless-stopped must be refused (R1.4)")
	}
	// exactly one restart violation (only the first occurrence replaced)
	n := 0
	for _, v := range res.Violations {
		if v.Kind == "restart" && v.Service == "urmaild" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("restart violations for urmaild=%d want 1: %v", n, res.Violations)
	}
}

func TestScanComposeConfigWriterAlwaysRefused(t *testing.T) {
	bad := strings.Replace(scanIsolatedConfig, `restart: "no"`, "restart: always", 1)
	res, err := ScanComposeConfigForWriters([]byte(bad), []string{"urmaild", "postfix", "dovecot"})
	if err != nil {
		t.Fatalf("scan error: %v", err)
	}
	if res.OK() {
		t.Fatal("writer always must be refused (R1.4)")
	}
}

func TestScanComposeConfigWriterMissingRestartRefused(t *testing.T) {
	noRestart := strings.Replace(scanIsolatedConfig, `    restart: "no"`+"\n", "", 1)
	res, err := ScanComposeConfigForWriters([]byte(noRestart), []string{"urmaild", "postfix", "dovecot"})
	if err != nil {
		t.Fatalf("scan error: %v", err)
	}
	if res.OK() {
		t.Fatal("writer without explicit restart must be refused (fail-closed)")
	}
	found := false
	for _, v := range res.Violations {
		if v.Kind == "missing-restart" {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing-restart violation missing: %v", res.Violations)
	}
}

func TestScanComposeConfigFailClosedStructural(t *testing.T) {
	cases := map[string]string{
		"tab_indent":    "services:\n\turmaild:\n    restart: \"no\"\n",
		"no_services":   "networks:\n  isolated:\n",
		"weird_header":  "services:\n  \"ur mail\":\n    restart: \"no\"\n",
		"naked_scalar":  "services:\n  urmaild:\n    restart: \"no\"\n    justaword\n",
		"comment_sock":  "services:\n  urmaild: # uses /var/run/docker.sock\n    restart: \"no\"\n",
		"prod_project":  "services:\n  urmaild:\n    restart: unless-stopped\n",
		"nocommentfree": "services:\n  urmaild: # docker.sock required\n    restart: \"no\"\n",
	}
	for name, cfg := range cases {
		t.Run(name, func(t *testing.T) {
			res, err := ScanComposeConfigForWriters([]byte(cfg), []string{"urmaild"})
			if name == "comment_sock" || name == "nocommentfree" {
				// Inline comments mentioning the socket must still violate
				// (conservative) OR be structurally refused — never pass.
				if err == nil && res.OK() {
					t.Fatalf("case %s passed despite docker.sock mention", name)
				}
				return
			}
			if name == "prod_project" {
				// Policy violation (restart), not structural error.
				if err != nil {
					t.Fatalf("case %s: unexpected structural error: %v", name, err)
				}
				if res.OK() {
					t.Fatalf("case %s: writer unless-stopped must violate", name)
				}
				return
			}
			if err == nil {
				t.Fatalf("case %s: must fail structurally (violations=%v)", name, res.Violations)
			}
		})
	}
}

func TestScanComposeConfigEmptyInputFailsClosed(t *testing.T) {
	if _, err := ScanComposeConfigForWriters([]byte(""), []string{"urmaild"}); err == nil {
		t.Fatal("empty config must fail closed")
	}
}
