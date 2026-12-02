package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadRequiresDatabaseURLs(t *testing.T) {
	dir := t.TempDir()
	envFile := filepath.Join(dir, "urmaild.env")
	if err := os.WriteFile(envFile, []byte("URMAIL_LISTEN_ADDR=127.0.0.1:9000\n"), 0o600); err != nil {
		t.Fatalf("write env file: %v", err)
	}

	t.Setenv("URMAIL_ENV_FILE", envFile)
	t.Setenv("URMAIL_DATABASE_URL", "")
	t.Setenv("URMAIL_DATABASE_URL_PLATFORM", "")

	_, err := Load()
	if err == nil {
		t.Fatal("a configuration without database URLs must fail")
	}
	if !strings.Contains(err.Error(), "URMAIL_DATABASE_URL") {
		t.Fatalf("the error should name the missing variables, got %v", err)
	}
}

func TestLoadAppliesDefaults(t *testing.T) {
	t.Setenv("URMAIL_POLICY_ENABLED", "true")
	dir := t.TempDir()
	envFile := filepath.Join(dir, "urmaild.env")
	content := "URMAIL_DATABASE_URL=postgres://app@localhost/urmail\n" +
		"URMAIL_DATABASE_URL_PLATFORM=postgres://platform@localhost/urmail\n" +
		"URMAIL_QUOTE_HMAC_KEY=quote-secret-from-file\n"
	if err := os.WriteFile(envFile, []byte(content), 0o600); err != nil {
		t.Fatalf("write env file: %v", err)
	}

	t.Setenv("URMAIL_ENV_FILE", envFile)
	t.Setenv("URMAIL_STORAGE_ROOT", "")
	t.Setenv("URMAIL_AGENT_SOCKET", "")
	t.Setenv("URMAIL_LISTEN_ADDR", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("load config: %v", err)
	}

	if cfg.ListenAddr != "127.0.0.1:8080" {
		t.Fatalf("unexpected listen address %q", cfg.ListenAddr)
	}
	if cfg.StorageRoot != "/var/mail" {
		t.Fatalf("unexpected storage root %q", cfg.StorageRoot)
	}
	if cfg.AgentSocket != "/run/urmail/agent.sock" {
		t.Fatalf("unexpected agent socket %q", cfg.AgentSocket)
	}
	if cfg.Locale != "zh-CN" {
		t.Fatalf("unexpected locale %q", cfg.Locale)
	}
	if cfg.QuoteHMACKey != "quote-secret-from-file" {
		t.Fatalf("quote HMAC key was not loaded, got %q", cfg.QuoteHMACKey)
	}
	if cfg.WebmailNative {
		t.Fatal("URMAIL_WEBMAIL_NATIVE must default to false")
	}
	if cfg.IMAPAddr != "127.0.0.1:993" {
		t.Fatalf("unexpected IMAP address %q", cfg.IMAPAddr)
	}
}

func TestLoadWebmailNativeFlag(t *testing.T) {
	t.Setenv("URMAIL_POLICY_ENABLED", "true")
	dir := t.TempDir()
	envFile := filepath.Join(dir, "urmaild.env")
	content := "URMAIL_DATABASE_URL=postgres://app@localhost/urmail\n" +
		"URMAIL_DATABASE_URL_PLATFORM=postgres://platform@localhost/urmail\n" +
		"URMAIL_QUOTE_HMAC_KEY=quote-secret\n" +
		"URMAIL_WEBMAIL_NATIVE=true\n" +
		"URMAIL_IMAP_ADDR=127.0.0.1:1993\n"
	if err := os.WriteFile(envFile, []byte(content), 0o600); err != nil {
		t.Fatalf("write env file: %v", err)
	}
	t.Setenv("URMAIL_ENV_FILE", envFile)
	t.Setenv("URMAIL_WEBMAIL_NATIVE", "true")
	t.Setenv("URMAIL_IMAP_ADDR", "127.0.0.1:1993")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	if !cfg.WebmailNative {
		t.Fatal("expected URMAIL_WEBMAIL_NATIVE=true")
	}
	if cfg.IMAPAddr != "127.0.0.1:1993" {
		t.Fatalf("unexpected IMAP address %q", cfg.IMAPAddr)
	}
}

func TestEnvironmentOverridesTheFile(t *testing.T) {
	t.Setenv("URMAIL_POLICY_ENABLED", "true")
	dir := t.TempDir()
	envFile := filepath.Join(dir, "urmaild.env")
	content := "URMAIL_DATABASE_URL=postgres://app@localhost/urmail\n" +
		"URMAIL_DATABASE_URL_PLATFORM=postgres://platform@localhost/urmail\n" +
		"URMAIL_QUOTE_HMAC_KEY=quote-secret-from-file\n" +
		"URMAIL_LISTEN_ADDR=127.0.0.1:1111\n"
	if err := os.WriteFile(envFile, []byte(content), 0o600); err != nil {
		t.Fatalf("write env file: %v", err)
	}

	t.Setenv("URMAIL_ENV_FILE", envFile)
	t.Setenv("URMAIL_LISTEN_ADDR", "127.0.0.1:2222")
	t.Setenv("URMAIL_QUOTE_HMAC_KEY", "quote-secret-from-env")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	if cfg.ListenAddr != "127.0.0.1:2222" {
		t.Fatalf("the environment must win, got %q", cfg.ListenAddr)
	}
	if cfg.QuoteHMACKey != "quote-secret-from-env" {
		t.Fatalf("the environment should override the quote key file value")
	}
}

func TestLoadEnvFileHandlesCommentsAndQuotes(t *testing.T) {
	dir := t.TempDir()
	envFile := filepath.Join(dir, "urmaild.env")
	content := "# a comment\n" +
		"\n" +
		"export QUOTED=\"a value\"\n" +
		"SINGLE='another value'\n" +
		"MALFORMED\n"
	if err := os.WriteFile(envFile, []byte(content), 0o600); err != nil {
		t.Fatalf("write env file: %v", err)
	}

	values, err := LoadEnvFile(envFile)
	if err != nil {
		t.Fatalf("load env file: %v", err)
	}

	if values["QUOTED"] != "a value" {
		t.Fatalf("unexpected QUOTED value %q", values["QUOTED"])
	}
	if values["SINGLE"] != "another value" {
		t.Fatalf("unexpected SINGLE value %q", values["SINGLE"])
	}
	if _, ok := values["MALFORMED"]; ok {
		t.Fatal("a malformed line must be skipped")
	}
}

func TestMissingEnvFileIsNotAnError(t *testing.T) {
	t.Setenv("URMAIL_POLICY_ENABLED", "true")
	t.Setenv("URMAIL_ENV_FILE", filepath.Join(t.TempDir(), "does-not-exist"))
	t.Setenv("URMAIL_DATABASE_URL", "postgres://app@localhost/urmail")
	t.Setenv("URMAIL_DATABASE_URL_PLATFORM", "postgres://platform@localhost/urmail")

	if _, err := Load(); err != nil {
		t.Fatalf("a missing env file must not fail the load: %v", err)
	}
}
func TestLoadMailConfig(t *testing.T) {
	dir := t.TempDir()
	envFile := filepath.Join(dir, "urmaild.env")
	content := "URMAIL_DATABASE_URL=postgres://app@localhost/urmail\n" +
		"URMAIL_DATABASE_URL_PLATFORM=postgres://platform@localhost/urmail\n" +
		"URMAIL_MYHOSTNAME=mail.example.com\n" +
		"URMAIL_POLICY_ENABLED=true\n" +
		"URMAIL_ARCHIVE_ENABLED=1\n"
	if err := os.WriteFile(envFile, []byte(content), 0o600); err != nil {
		t.Fatalf("write env file: %v", err)
	}

	t.Setenv("URMAIL_ENV_FILE", envFile)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("load config: %v", err)
	}

	if cfg.MyHostname != "mail.example.com" {
		t.Errorf("expected MyHostname 'mail.example.com', got %q", cfg.MyHostname)
	}
	if !cfg.PolicyEnabled {
		t.Errorf("expected PolicyEnabled true, got false")
	}
	if !cfg.ArchiveEnabled {
		t.Errorf("expected ArchiveEnabled true, got false")
	}
}

func TestDevelopmentModeRequiresLoopback(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:8080", "[::]:8080", "example.com:8080"} {
		cfg := Config{DevMode: true, ListenAddr: addr, DatabaseURL: "app", DatabaseURLPlatform: "platform"}
		if err := cfg.validate(); err == nil {
			t.Fatalf("accepted public development listener %s", addr)
		}
	}
	cfg := Config{DevMode: true, ListenAddr: "127.0.0.1:8080", DatabaseURL: "app", DatabaseURLPlatform: "platform"}
	if err := cfg.validate(); err != nil {
		t.Fatal(err)
	}
}

// CFG-01: production must not boot without the SaaS policy service; only
// development is exempt.
func TestProductionRequiresPolicyEnabled(t *testing.T) {
	prod := Config{ListenAddr: "127.0.0.1:8080", DatabaseURL: "app", DatabaseURLPlatform: "platform"}
	if err := prod.validate(); err == nil {
		t.Fatal("accepted production configuration without URMAIL_POLICY_ENABLED")
	}
	prod.PolicyEnabled = true
	if err := prod.validate(); err != nil {
		t.Fatal(err)
	}
}

func TestDNSListenersExcludeWildcardResolverStubAndDeduplicate(t *testing.T) {
	for _, input := range []string{"0.0.0.0", "::", "127.0.0.53", "127.0.0.54", "192.0.2.1:53", "fe80::1%eth0", "224.0.0.1", "192.0.2.1\nserver: evil"} {
		if _, err := resolveDNSListenAddresses(input); err == nil {
			t.Errorf("unsafe DNS override accepted %q", input)
		}
	}
	addresses, err := resolveDNSListenAddresses("192.168.1.2,127.0.0.1,2001:db8::1,192.168.1.2")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(addresses, ",") != "127.0.0.1,192.168.1.2,2001:db8::1" {
		t.Fatalf("listeners %v", addresses)
	}
	automatic, err := resolveDNSListenAddresses("")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(automatic, ","), "127.0.0.1") {
		t.Fatal("automatic loopback missing")
	}
	for _, address := range automatic {
		if address == "0.0.0.0" || address == "::" || address == "127.0.0.53" || address == "127.0.0.54" {
			t.Fatalf("automatic unsafe listener %s", address)
		}
	}
}

func unsetEnvForTest(t *testing.T, keys ...string) {
	t.Helper()
	for _, key := range keys {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatalf("unsetenv %s: %v", key, err)
		}
	}
}

func TestLoadSQLiteSingleEngineContract(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "urmail.sqlite")
	envFile := filepath.Join(dir, "urmaild.env")
	if err := os.WriteFile(envFile, []byte("URMAIL_SQLITE_PATH="+dbPath+"\nURMAIL_POLICY_ENABLED=true\n"), 0o600); err != nil {
		t.Fatalf("write env file: %v", err)
	}

	t.Setenv("URMAIL_ENV_FILE", envFile)
	unsetEnvForTest(t,
		"URMAIL_DB_ENGINE",
		"URMAIL_SQLITE_PATH",
		"URMAIL_DATABASE_URL",
		"URMAIL_DATABASE_URL_PLATFORM",
		"URMAIL_DATABASE_URL_MIGRATE",
		"URMAIL_DATABASE_URL_DOVECOT",
	)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("valid SQLite config rejected: %v", err)
	}
	if !cfg.IsSQLite() || cfg.SQLitePath != dbPath {
		t.Fatalf("unexpected SQLite config: isSQLite=%v path=%q", cfg.IsSQLite(), cfg.SQLitePath)
	}

	// Mixing any PostgreSQL URL with SQLite must fail.
	for _, key := range []string{
		"URMAIL_DATABASE_URL",
		"URMAIL_DATABASE_URL_PLATFORM",
		"URMAIL_DATABASE_URL_MIGRATE",
		"URMAIL_DATABASE_URL_DOVECOT",
	} {
		t.Run("reject_mixed_"+key, func(t *testing.T) {
			t.Setenv(key, "postgres://user@localhost/urmail")
			if _, err := Load(); err == nil || !strings.Contains(err.Error(), "single-engine") {
				t.Fatalf("expected single-engine rejection for %s, got %v", key, err)
			}
		})
	}

	// Explicit sqlite engine without path must fail.
	t.Run("reject_missing_sqlite_path", func(t *testing.T) {
		missingEnv := filepath.Join(dir, "missing-path.env")
		if err := os.WriteFile(missingEnv, []byte("URMAIL_DB_ENGINE=sqlite\nURMAIL_POLICY_ENABLED=true\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("URMAIL_ENV_FILE", missingEnv)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "URMAIL_SQLITE_PATH") {
			t.Fatalf("expected missing URMAIL_SQLITE_PATH error, got %v", err)
		}
	})

	// Explicit postgres engine with SQLite path must fail.
	t.Run("reject_postgres_with_sqlite_path", func(t *testing.T) {
		t.Setenv("URMAIL_ENV_FILE", envFile)
		t.Setenv("URMAIL_DB_ENGINE", "postgres")
		t.Setenv("URMAIL_DATABASE_URL", "postgres://app@localhost/urmail")
		t.Setenv("URMAIL_DATABASE_URL_PLATFORM", "postgres://platform@localhost/urmail")
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "single-engine") {
			t.Fatalf("expected postgres+sqlite rejection, got %v", err)
		}
	})

	// Unknown DB engine must fail.
	t.Run("reject_unknown_engine", func(t *testing.T) {
		t.Setenv("URMAIL_ENV_FILE", envFile)
		t.Setenv("URMAIL_DB_ENGINE", "mysql")
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "URMAIL_DB_ENGINE") {
			t.Fatalf("expected unknown engine rejection, got %v", err)
		}
	})
}

func TestComposeStartupLegacyDefaultNeedsExistingFileAndNoPostgres(t *testing.T) {
	dir := t.TempDir()
	legacy := filepath.Join(dir, "urmail.sqlite")
	t.Setenv("URMAIL_ENV_FILE", filepath.Join(dir, "missing.env"))
	t.Setenv("URMAIL_POLICY_ENABLED", "true")
	unsetEnvForTest(t, "DB_ENGINE", "URMAIL_DB_ENGINE", "URMAIL_SQLITE_PATH", "URMAIL_DATABASE_URL",
		"URMAIL_DATABASE_URL_PLATFORM", "URMAIL_DATABASE_URL_DOVECOT", "URMAIL_DATABASE_URL_MIGRATE")
	if _, err := LoadForComposeStartup(legacy); err == nil {
		t.Fatal("new installation accepted without PostgreSQL configuration")
	}
	if err := os.WriteFile(legacy, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadForComposeStartup(legacy); err == nil || !strings.Contains(err.Error(), "requires explicit SQLite configuration") {
		t.Fatalf("existing SQLite without an explicit override should fail closed, got %v", err)
	}
	t.Setenv("URMAIL_DB_ENGINE", "sqlite")
	cfg, err := LoadForComposeStartup(legacy)
	if err != nil || !cfg.IsSQLite() || cfg.SQLitePath != legacy {
		t.Fatalf("explicit legacy SQLite selection = %v, sqlite = %v", err, cfg != nil && cfg.IsSQLite())
	}
	t.Setenv("URMAIL_DB_ENGINE", "")
	t.Setenv("URMAIL_DATABASE_URL", "postgres://app@pg/fixture")
	if _, err := LoadForComposeStartup(legacy); err == nil {
		t.Fatal("partial PostgreSQL configuration fell back to SQLite")
	}
	t.Setenv("URMAIL_DATABASE_URL_PLATFORM", "postgres://platform@pg/fixture")
	for _, engine := range []string{"sqlite", "postgres"} {
		t.Setenv("URMAIL_DB_ENGINE", engine)
		if _, err := LoadForComposeStartup(legacy); err == nil || !strings.Contains(err.Error(), "mounted SQLite database") {
			t.Fatalf("PostgreSQL plus mounted source should be refused; engine %q, err %v", engine, err)
		}
	}
	t.Setenv("URMAIL_DB_ENGINE", "postgres")
	cfg, err = LoadForComposeStartup(filepath.Join(dir, "independent", "urmail.sqlite"))
	if err != nil || cfg.IsSQLite() || cfg.SQLitePath != "" {
		t.Fatal("separate PostgreSQL target was refused")
	}
}
