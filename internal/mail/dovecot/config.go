// Package dovecot generates canonical Dovecot configuration.
package dovecot

// NodeConfig holds the node-level configuration required for Dovecot generation.
type NodeConfig struct {
	SpamPolicies              []SpamPolicy // Private delivery policies in the configuration snapshot.
	Hostname                  string       // myhostname (RFC 1123)
	PrimaryDomain             string       // platform primary domain (RFC 1123)
	StorageRoot               string       // URMAIL_STORAGE_ROOT (e.g. /var/mail)
	TLSCertFile               string       // path to TLS certificate
	TLSKeyFile                string       // path to TLS private key
	V80Preserve               bool         // Preserve the measured spampd-to-LMTP loopback chain.
	DatabaseURL               string       // deprecated: the PG DSN no longer reaches db.conf (S6 snapshot)
	MailUID                   string       // UID for vmail user (default "mail")
	MailGID                   string       // GID for vmail group (default "mail")
	AuthDBPath                string       // read-only SQLite auth snapshot (design §5)
	AuthEngine                string       // "sqlite" renders the snapshot; empty keeps the PostgreSQL DSN
	IncludePrefix             string       // absolute config root for !include lines (default /etc/dovecot)
	MasterUserEnabled         bool         // enable Dovecot master user authentication for internal webmail proxy
	MasterUserFile            string       // path to master-users passwd-file (default /etc/dovecot/conf.d/urmail/master-users)
	MasterUserName            string       // master user login name (default "urmail-master")
	MasterUserPasswordHash    string       // optional pre-hashed password for master-users passwd-file
	AuthPolicyServerURL       string       // opt-in Dovecot auth_policy_server_url for auth.before_login@1
	AuthPolicyServerAPIHeader string       // optional Dovecot auth_policy_server_api_header
}

// Snapshot represents the database snapshot needed for Dovecot configuration.
// Note: Since userdb & passdb dynamically query PostgreSQL via urmail_dovecot,
// Dovecot configuration files themselves do not need to inline every mailbox/domain.
type Snapshot struct{}
