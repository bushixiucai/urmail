package dovecot_test

import (
	"strings"
	"testing"

	"github.com/bushixiucai/urmail/internal/mail/dovecot"
)

// TestComposeDovecotLogsToSharedFile is the Compose mail log regression for
// the dovecot side: with the compose IncludePrefix injected the rendered
// dovecot.conf must point all log streams at /var/log/urmail/mail.log; host
// renders keep the syslog default.
func TestComposeDovecotLogsToSharedFile(t *testing.T) {
	compose := dovecot.NodeConfig{
		Hostname:      "box.example.test",
		PrimaryDomain: "example.test",
		StorageRoot:   "/srv/urmail/data/mail",
		TLSCertFile:   "/certs/mail.cert",
		TLSKeyFile:    "/certs/mail.key",
		DatabaseURL:   "host=127.0.0.1 dbname=urmail user=urmail_dovecot sslmode=disable",
		IncludePrefix: "/srv/urmail/config/dovecot",
	}
	files, err := dovecot.Generate(compose)
	if err != nil {
		t.Fatal(err)
	}
	conf := files[dovecot.FileDovecotConf]
	for _, want := range []string{"log_path = /var/log/urmail/mail.log", "info_log_path = /var/log/urmail/mail.log", "debug_log_path = /var/log/urmail/mail.log"} {
		if !strings.Contains(conf, want) {
			t.Fatalf("compose dovecot.conf missing %q:\n%s", want, conf)
		}
	}

	host := compose
	host.IncludePrefix = ""
	files, err = dovecot.Generate(host)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(files[dovecot.FileDovecotConf], "log_path") {
		t.Fatalf("host dovecot.conf must keep the syslog default:\n%s", files[dovecot.FileDovecotConf])
	}
}
