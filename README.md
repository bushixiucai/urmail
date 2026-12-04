# urMail

Self-hosted, multi-tenant mail SaaS platform packaged as a single **PostgreSQL 16 + Docker Compose** stack (`urmaild`, `urmail-agent`, `urmail-signer`, `postfix`, `dovecot`, `caddy`, `postgres`), with an optional `observability` profile (`prometheus`, `alertmanager`, `grafana`, `node-exporter`).

> **v1.0.0 Production Scope**: Official production support targets **Docker Compose with PostgreSQL 16**. Experimental SQLite single-engine tooling and `reverse-migrate` utilities remain internal/experimental and are not supported for v1.0.0 production deployments.

## Highlights

- **Multi-Tenant & White-Label**: PostgreSQL Row-Level Security (RLS), custom brand hosts, per-tenant quota/aliases/DKIM/DMARC/Sieve management, and MFA.
- **Vellum Webmail v2**: Fast indexed conversation threading (tested on 38,000+ message mailboxes), instant non-blocking read marking with inline PG flag sync, sanitized HTML iframe rendering, 3-pane Contacts & tenant directory, and 4-view Calendar with RSVP invites.
- **Encrypted Offsite Backups**: `age`-encrypted 4-artifact complete backups (`pg_dump`, config, Maildir, Postfix queue) to S3-compatible storage with pre-upgrade fresh-backup preflight checks.

## Quick Start (Fresh Linux Server)

```bash
git clone https://github.com/bushixiucai/urmail.git /opt/urmail
cd /opt/urmail
sudo ./install.sh \
  --domain mail.example.com \
  --primary-domain example.com \
  --admin-email admin@example.com
```

What `install.sh` automates:
- Installs Docker >= 24 & Compose v2.20+ on Debian/Ubuntu if missing.
- Creates a host swapfile when RAM < 2 GiB and no swap exists.
- Auto-disables the `observability` profile when RAM < 1 GiB (override with `--with-observability`).
- Optionally upserts the `A` record via Cloudflare API (`--cloudflare-token <token>`, `proxied=false`).
- Generates `.env`, database role passwords, `master.key`, `metrics.token`, and a bootstrap SAN TLS certificate.
- Picks a dedicated random HTTPS port (`URMAIL_ADMIN_IP_PORT`) for direct IP access (`--admin-ip-port none` to disable).
- Builds `urmaild`, starts the stack, bootstraps the initial admin & primary domain, and requests an ACME certificate once DNS resolves to the server IP.

The initial admin password is written only to `<data-root>/config/.initial-admin-password` (`chmod 0600`).

## Configuration (`.env`)

Copy `.env.example` to `.env` if configuring manually:

- `URMAIL_APP_NAME`: Brand name shown in the UI and MFA TOTP issuer (default: `urMail`).
- `URMAIL_MYHOSTNAME`: Mail server FQDN (e.g. `mail.example.com`).
- `URMAIL_PRIMARY_DOMAIN`: Primary mail domain (e.g. `example.com`).
- `URMAIL_ADMIN_IP_PORT`: Optional HTTPS port for direct IP access (`https://<ip>:<port>`).
- `COMPOSE_PROFILES`: Set to `observability` to run Grafana, Prometheus, Alertmanager, and `node-exporter`.

## Upgrades

```bash
git pull --ff-only
sudo ./upgrade.sh
```

## Development

```bash
make build      # Build web UI + Go binaries
make test       # Run test suite
make lint       # Run golangci-lint + eslint + prettier
make i18n-check # Verify zh-CN / en locale key parity
```
