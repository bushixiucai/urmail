# urMail

Self-hosted, open-source (**AGPL-3.0**) **mailbox-identity team workspace** built on a **PostgreSQL 16 + Docker Compose** mail suite (`urmaild`, `urmail-gateway`, `urmail-plugin-host`, `urmail-agent`, `urmail-signer`, `postfix`, `dovecot`, `caddy`, `postgres`), with an optional `observability` profile (`prometheus`, `alertmanager`, `grafana`, `node-exporter`) and `plugins` profile (`urmail-milter-inbound`).

> **Current Release**: **v1.1.0** — Official production support targets **Docker Compose with PostgreSQL 16** (`install.sh` / `upgrade.sh`).

## Highlights

- **Unified Mailbox-Identity Team Workspace (`/workspace`)**:
  - **Single Mailbox Identity & Unified Auth**: Mailbox accounts are the sole user identity across Mail, Workspace, and Console (`identity.admin_profiles` RBAC for admins), backed by single-source MFA, Step-Up verification for sensitive admin actions, and deterministic Dovecot Master-User authentication.
  - **Customizable Home Dashboard**: Canvas drag-and-drop widget editing (`@dnd-kit`) with quick resize (`1x1` / `2x1`), per-widget configuration modal, show/hide & restore, and batch saving — supporting both built-in core widgets and plugin-provided rich declarative or sandboxed iframe widgets.
  - **Core Built-in Apps**: Fast indexed conversation-threaded **Mail** (tested on 38,000+ message mailboxes, instant non-blocking read marking with inline PG flag sync, sanitized HTML iframe reader), 4-view **Calendar** with RSVP invites, **Organization Directory & Contacts** (department tree + groups), **Tasks**, and Markdown **Notes**.
  - **Instant Theme & Language Switching**: Built-in `zh-CN` / `en` localization and Light / Dark / System mode switching with one-click controls in both `/console` and `/workspace`.
- **Single-Platform Multi-Domain Console & Granular RBAC (`/console`)**:
  - Unified admin console managing multiple owned domains, 5 built-in role presets (`super_admin`, `mail_admin`, `ops_admin`, `security_auditor`, `marketing_admin`) + custom RBAC across 15 domains (including `appearance:*` and `plugins:*`), optional per-domain scoping (`all` / `selected`), PostgreSQL Row-Level Security (RLS), Caddy Web Sites with ACME DNS-01, and built-in SSO/LDAP.
- **Decoupled WASM Plugin & Complete Theme Ecosystem**:
  - **Signed `.urplug` WASM Plugins**: Run in `urmail-plugin-host` (`wazero`) with zero core coupling, optional WASM lifecycle hooks (`on_activate`, `on_deactivate`, `on_uninstall`), hosted `/_plugin-sdk/plugin-ui-sdk.js`, opaque-origin sandboxed `<iframe>` slots with `postMessage` Host Bridge, generic OAuth callback handling, and self-contained `i18n` + multi-language `name` / `description` / `readme`.
  - **WordPress-Style Complete `.urtheme` Themes**: Single complete theme model (`assets/*.css` + self-contained `i18n/*.json`), live 8-view Workspace Appearance Customizer (Home, Mail, Compose, Calendar, Tasks, Notes, Contacts, Login), and signed official catalog (`urmail-catalog`).
  - **Open API & Developer SDKs**: `/api/open/v1` REST API (`urk_` API keys, `urp_` PATs, OAuth 2.1, Standard Webhooks) and SDKs under [`sdk/`](sdk/DEVELOPER_GUIDE.md) (`sdk/go`, `sdk/plugin-go`, `sdk/plugin-ui`, `sdk/theme`).
- **Encrypted Offsite Backups & Observability**:
  - `age`-encrypted 4-artifact backups (`pg_dump`, config, Maildir, Postfix queue) to S3-compatible storage with pre-upgrade verification and optional `observability` stack (`prometheus`, `alertmanager`, `grafana`, `node-exporter`).

## Official Extensions & Catalog

| Repository | ID | Kind | Description |
| --- | --- | --- | --- |
| [urApps-app/urmail-theme-frost](https://github.com/urApps-app/urmail-theme-frost) | `frost` | Complete Theme | Winter glassmorphism theme with 3 style variations and Workspace/Webmail support |
| [urApps-app/urmail-plugin-external-mail](https://github.com/urApps-app/urmail-plugin-external-mail) | `external-mail` | WASM Plugin | External mailbox aggregation via Gmail API, Microsoft Graph API, and IMAP/SMTP |
| [urApps-app/urmail-plugin-ai](https://github.com/urApps-app/urmail-plugin-ai) | `urmail-ai` | WASM Plugin | Privacy-first AI mail assistant (reading summary, compose assist, phishing risk check) |
| [urApps-app/urmail-plugin-telegram-bot](https://github.com/urApps-app/urmail-plugin-telegram-bot) | `telegram-bot` | WASM Plugin | Real-time mail notifications, Push 2FA approvals, Telegram Mini App & ops alerts |
| [urApps-app/urmail-catalog](https://github.com/urApps-app/urmail-catalog) | `urmail-official-catalog` | Signed Catalog | Ed25519-signed official catalog index for plugins and themes |

## Quick Start (Fresh Linux Server)

```bash
git clone https://github.com/urApps-app/urmail.git /opt/urmail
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
- `COMPOSE_PROFILES`: Set to `observability` (and/or `plugins`) to run Grafana, Prometheus, Alertmanager, `node-exporter`, and inbound milter.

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

## Documentation & Governance

- [Changelog](CHANGELOG.md)
- [Extension & Theme Developer Guide](sdk/DEVELOPER_GUIDE.md)
- [Contributing](CONTRIBUTING.md)
- [Security Policy](SECURITY.md)
- [Code of Conduct](CODE_OF_CONDUCT.md)
- License: [AGPL-3.0](LICENSE)
