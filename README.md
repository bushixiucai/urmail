<div align="center">

# urMail

**Open-source, self-hosted, mailbox-identity team workspace**

[![Release](https://img.shields.io/github/v/release/urApps-app/urmail?style=flat-square&color=2563eb)](https://github.com/urApps-app/urmail/releases)
[![License](https://img.shields.io/badge/license-AGPL--3.0-0f172a?style=flat-square)](LICENSE)
[![PostgreSQL](https://img.shields.io/badge/PostgreSQL-16-336791?style=flat-square&logo=postgresql&logoColor=white)](https://www.postgresql.org/)
[![Docker Compose](https://img.shields.io/badge/Docker-Compose-2496ed?style=flat-square&logo=docker&logoColor=white)](docker-compose.yml)
[![WASM Plugins](https://img.shields.io/badge/Plugins-WASM%20(.urplug)-7c3aed?style=flat-square)](sdk/DEVELOPER_GUIDE.md)

**English** · [简体中文](README.zh-CN.md) · [Releases](https://github.com/urApps-app/urmail/releases) · [Changelog](CHANGELOG.md) · [Developer Guide](sdk/DEVELOPER_GUIDE.md)

</div>

---

**urMail** unifies an enterprise multi-domain mail server (**Postfix** + **Dovecot** + **Caddy**) with a modern team workspace (**Mail**, **Calendar**, **Directory**, **Tasks**, **Notes**) and a decoupled **WASM plugin & complete-theme ecosystem** — delivered as a single **PostgreSQL 16 + Docker Compose** stack.

## Core Capabilities

| Area | Highlights |
| --- | --- |
| **Unified Mailbox Identity** | Mailbox accounts are the single identity across `/workspace` and `/console` (`identity.admin_profiles` RBAC), with single-source MFA, Step-Up verification for sensitive actions, and deterministic Dovecot Master-User auth. |
| **Team Workspace (`/workspace`)** | Conversation-threaded **Mail** (tested on 38,000+ messages, instant read marking, sanitized HTML reader), 4-view **Calendar** with RSVP, **Org Directory & Contacts**, **Tasks**, and Markdown **Notes**. |
| **Customizable Home & Instant UX** | Canvas drag-and-drop home widgets (`@dnd-kit`) with `1x1` / `2x1` sizing, per-widget config modals, cached `zh-CN` / `en` switching, and zero-lag Light / Dark / System mode toggles. |
| **Multi-Domain Console (`/console`)** | Single-platform management for multiple owned domains, 5 preset admin roles + custom RBAC across 15 domains (`appearance:*`, `plugins:*`), optional per-domain scoping, PostgreSQL RLS, Caddy Web Sites + ACME DNS-01, and built-in SSO/LDAP. |
| **WASM Plugins (`.urplug`)** | Sandboxed in `urmail-plugin-host` (`wazero`) with zero core coupling, optional lifecycle hooks (`on_activate`, `on_deactivate`, `on_uninstall`), hosted `/_plugin-sdk/plugin-ui-sdk.js`, opaque-origin `<iframe>` slots + `postMessage` bridge, and self-contained `i18n`. |
| **Complete Themes (`.urtheme`)** | WordPress-style single complete-theme model (`assets/*.css` + self-contained `i18n/*.json`), live 8-view Workspace Customizer (Home, Mail, Compose, Calendar, Tasks, Notes, Contacts, Login), and Ed25519-signed catalog updates. |
| **Open API & Encrypted Backups** | `/api/open/v1` REST API (`urk_` API keys, `urp_` PATs, OAuth 2.1, Standard Webhooks), `age`-encrypted 4-artifact S3 backups (`pg_dump`, config, Maildir, Postfix queue), and optional Prometheus + Grafana observability. |

## Architecture

```mermaid
flowchart LR
  User["Browser / Mail Client"] --> Caddy["Caddy (TLS, Sites, Static Web)"]
  Caddy --> Gateway["urmail-gateway (/api/v1, /api/open/v1)"]
  Gateway --> Core["urmaild (Workspace, Console, Reconcile)"]
  Gateway --> PluginHost["urmail-plugin-host (wazero .urplug WASM)"]
  Core --> PG["PostgreSQL 16 (Single Source of Truth + RLS)"]
  Core --> Agent["urmaild-agent (Unix Socket Privileged Ops)"]
  Agent --> MailStack["Postfix / Dovecot / Milter"]
  MailStack --> PG
```

## Official Ecosystem

| Extension | ID | Type | Description |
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

The initial admin password is written only to `<data-root>/config/.initial-admin-password` (`chmod 0600`).

<details>
<summary>What <code>install.sh</code> automates</summary>

- Installs Docker >= 24 & Compose v2.20+ on Debian/Ubuntu if missing.
- Creates a host swapfile when RAM < 2 GiB and no swap exists.
- Auto-disables the `observability` profile when RAM < 1 GiB (override with `--with-observability`).
- Optionally upserts the `A` record via Cloudflare API (`--cloudflare-token <token>`, `proxied=false`).
- Generates `.env`, database role passwords, `master.key`, `metrics.token`, and a bootstrap SAN TLS certificate.
- Picks a dedicated random HTTPS port (`URMAIL_ADMIN_IP_PORT`) for direct IP access (`--admin-ip-port none` to disable).
- Builds `urmaild`, starts the stack, bootstraps the initial admin & primary domain, and requests an ACME certificate once DNS resolves to the server IP.

</details>

## Configuration & Upgrades

```bash
git pull --ff-only
sudo ./upgrade.sh
```

<details>
<summary>Common <code>.env</code> configuration variables</summary>

| Variable | Description |
| --- | --- |
| `URMAIL_APP_NAME` | Brand name shown in the UI and MFA TOTP issuer (default: `urMail`). |
| `URMAIL_MYHOSTNAME` | Mail server FQDN (e.g. `mail.example.com`). |
| `URMAIL_PRIMARY_DOMAIN` | Primary mail domain (e.g. `example.com`). |
| `URMAIL_ADMIN_IP_PORT` | Optional HTTPS port for direct IP access (`https://<ip>:<port>`). |
| `COMPOSE_PROFILES` | Set to `observability` and/or `plugins` to enable Grafana/Prometheus/Alertmanager and inbound milter. |

</details>

## Development

| Command | Purpose |
| --- | --- |
| `make build` | Build frontend (`web/dist`) + Go binaries with embedded assets |
| `make test` | Run full Go test suite |
| `make lint` | Run `golangci-lint` + `eslint` + `prettier` |
| `make i18n-check` | Verify `zh-CN` / `en` locale key parity |
| `make migrate` | Apply PostgreSQL migrations |
| `make sqlc` | Regenerate PostgreSQL sqlc queries |

## Documentation, Security & License

- [Changelog](CHANGELOG.md) · [Extension & Theme Developer Guide](sdk/DEVELOPER_GUIDE.md) · [Contributing](CONTRIBUTING.md) · [Code of Conduct](CODE_OF_CONDUCT.md)
- Please report security vulnerabilities privately as described in [SECURITY.md](SECURITY.md).
- Licensed under [AGPL-3.0](LICENSE).
