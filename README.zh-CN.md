<div align="center">

# urMail

**开源自托管、以邮箱为身份的团队工作台**

[![Release](https://img.shields.io/github/v/release/urApps-app/urmail?style=flat-square&color=2563eb)](https://github.com/urApps-app/urmail/releases)
[![License](https://img.shields.io/badge/license-AGPL--3.0-0f172a?style=flat-square)](LICENSE)
[![PostgreSQL](https://img.shields.io/badge/PostgreSQL-16-336791?style=flat-square&logo=postgresql&logoColor=white)](https://www.postgresql.org/)
[![Docker Compose](https://img.shields.io/badge/Docker-Compose-2496ed?style=flat-square&logo=docker&logoColor=white)](docker-compose.yml)
[![WASM Plugins](https://img.shields.io/badge/Plugins-WASM%20(.urplug)-7c3aed?style=flat-square)](sdk/DEVELOPER_GUIDE.md)

[English](README.md) · **简体中文** · [Releases](https://github.com/urApps-app/urmail/releases) · [更新日志](CHANGELOG.md) · [开发者文档](sdk/DEVELOPER_GUIDE.md)

</div>

---

**urMail** 将企业级多域名邮件系统（**Postfix** + **Dovecot** + **Caddy**）与现代团队协作工作台（**邮件**、**日历**、**组织通讯录**、**任务**、**笔记**）及彻底解耦的 **WASM 插件与完整主题生态**融为一体，基于 **PostgreSQL 16 + Docker Compose** 单栈交付与运行。

## 核心特性

| 模块 | 核心能力 |
| --- | --- |
| **统一邮箱身份体系** | 邮箱账号是 `/workspace` 与 `/console` 的唯一身份（管理员通过 `identity.admin_profiles` 授权），支持单源 MFA、高敏操作 Step-Up 校验与确定性 Dovecot Master-User 认证。 |
| **团队工作台（`/workspace`）** | 高性能索引会话邮件（38,000+ 封邮箱实测、即时无阻塞已读同步、沙箱化 HTML 读信）、4 视图 **日历**（含 RSVP 邀请）、**组织架构与通讯录**、**任务** 与 Markdown **笔记**。 |
| **可自定义首页与零卡顿体验** | 首页支持 `@dnd-kit` 画布拖拽排序、`1x1` / `2x1` 尺寸切换、独立配置弹窗与草稿批量保存；内置缓存式 `zh-CN` / `en` 语言切换与零卡顿亮暗色模式一键切换。 |
| **单平台多域名控制台（`/console`）** | 统一管理多个自有域名，内置 5 套预设角色模板与 15 个功能域细粒度 RBAC（含 `appearance:*`、`plugins:*`）、按域名范围隔离、PostgreSQL RLS、Caddy 站点与 ACME DNS-01 及内置 SSO/LDAP。 |
| **WASM 插件生态（`.urplug`）** | 运行于独立 `urmail-plugin-host`（`wazero`），与核心零耦合，支持可选生命周期钩子（`on_activate`、`on_deactivate`、`on_uninstall`）、托管 `/_plugin-sdk/plugin-ui-sdk.js`、不透明源 `<iframe>` 插槽、通用 OAuth 回调与自管理多语言元数据。 |
| **WordPress 风格完整主题（`.urtheme`）** | 单一完整主题模型（`assets/*.css` + 包内自管 `i18n/*.json`），提供覆盖首页 / 邮件 / 写信 / 日历 / 任务 / 笔记 / 通讯录 / 登录页的 8 视图实时外观定制器与 Ed25519 签名官方目录。 |
| **Open API 与加密异地备份** | 提供 `/api/open/v1` REST API（`urk_` API Key、`urp_` PAT、OAuth 2.1、Standard Webhooks）、`age` 加密四件套 S3 备份（`pg_dump`、配置、Maildir、Postfix 队列）及可选 Prometheus + Grafana 监控栈。 |

## 系统架构

```mermaid
flowchart LR
  User["浏览器 / 邮件客户端"] --> Caddy["Caddy（TLS / Web 站点 / 静态资源）"]
  Caddy --> Gateway["urmail-gateway（/api/v1, /api/open/v1）"]
  Gateway --> Core["urmaild（工作台 / 控制台 / 配置调谐）"]
  Gateway --> PluginHost["urmail-plugin-host（wazero .urplug WASM）"]
  Core --> PG["PostgreSQL 16（唯一事实源 + RLS）"]
  Core --> Agent["urmaild-agent（Unix Socket 特权运维）"]
  Agent --> MailStack["Postfix / Dovecot / Milter"]
  MailStack --> PG
```

## 官方扩展与签名目录

| 仓库 | ID | 类型 | 说明 |
| --- | --- | --- | --- |
| [urApps-app/urmail-theme-frost](https://github.com/urApps-app/urmail-theme-frost) | `frost` | 完整主题 | 冬日磨砂玻璃质感主题，内置 3 套风格变体，完整适配工作台与邮件界面 |
| [urApps-app/urmail-plugin-external-mail](https://github.com/urApps-app/urmail-plugin-external-mail) | `external-mail` | WASM 插件 | 外部邮箱聚合同步，支持 Gmail API、Microsoft Graph API 与通用 IMAP/SMTP |
| [urApps-app/urmail-plugin-ai](https://github.com/urApps-app/urmail-plugin-ai) | `urmail-ai` | WASM 插件 | 隐私优先的 AI 邮件助手，支持阅读摘要、辅助撰写与钓鱼风险分析 |
| [urApps-app/urmail-plugin-telegram-bot](https://github.com/urApps-app/urmail-plugin-telegram-bot) | `telegram-bot` | WASM 插件 | 实时邮件通知、Push 2FA 审批、Telegram Mini App 与运维状态告警 |
| [urApps-app/urmail-catalog](https://github.com/urApps-app/urmail-catalog) | `urmail-official-catalog` | 官方签名目录 | 基于 Ed25519 签名的官方插件与主题目录索引 |

## 快速部署（全新 Linux 服务器）

```bash
git clone https://github.com/urApps-app/urmail.git /opt/urmail
cd /opt/urmail
sudo ./install.sh \
  --domain mail.example.com \
  --primary-domain example.com \
  --admin-email admin@example.com
```

初始管理员密码仅写入 `<data-root>/config/.initial-admin-password`（权限 `0600`）。

<details>
<summary>查看 <code>install.sh</code> 自动完成的配置项</summary>

- 在 Debian/Ubuntu 上自动安装缺失的 Docker >= 24 与 Compose v2.20+。
- 内存低于 2 GiB 且无 swap 时自动创建宿主机 swapfile。
- 内存低于 1 GiB 时自动关闭 `observability` 监控栈（可通过 `--with-observability` 强制开启）。
- 支持通过 Cloudflare API 自动创建或更新 `A` 记录（`--cloudflare-token <token>`，`proxied=false`）。
- 自动生成 `.env`、数据库角色密码、`master.key`、`metrics.token` 与引导 SAN TLS 证书。
- 自动分配随机 HTTPS 管理端口（`URMAIL_ADMIN_IP_PORT`）用于 IP 直连访问（可通过 `--admin-ip-port none` 关闭）。
- 构建 `urmaild`、启动全部服务、初始化管理员与主域名，并在 DNS 解析生效后自动签发 ACME 证书。

</details>

## 配置与升级

```bash
git pull --ff-only
sudo ./upgrade.sh
```

<details>
<summary>常用 <code>.env</code> 环境变量说明</summary>

| 变量 | 说明 |
| --- | --- |
| `URMAIL_APP_NAME` | 界面展示品牌名及 MFA TOTP 签发者名称（默认 `urMail`）。 |
| `URMAIL_MYHOSTNAME` | 邮件服务器 FQDN（例如 `mail.example.com`）。 |
| `URMAIL_PRIMARY_DOMAIN` | 平台主域名（例如 `example.com`）。 |
| `URMAIL_ADMIN_IP_PORT` | 可选 IP 直连 HTTPS 端口（`https://<ip>:<port>`）。 |
| `COMPOSE_PROFILES` | 设为 `observability` 和/或 `plugins`，启用 Grafana/Prometheus/Alertmanager 与入站 Milter。 |

</details>

## 本地开发

| 命令 | 说明 |
| --- | --- |
| `make build` | 编译前端（`web/dist`）与嵌入静态资源的 Go 二进制 |
| `make test` | 运行全部 Go 单元测试 |
| `make lint` | 运行 `golangci-lint` + `eslint` + `prettier` |
| `make i18n-check` | 校验 `zh-CN` 与 `en` 词典键一致性 |
| `make migrate` | 执行 PostgreSQL 数据库迁移 |
| `make sqlc` | 重新生成 PostgreSQL `sqlc` 查询代码 |

## 文档、安全与开源协议

- [更新日志](CHANGELOG.md) · [插件与主题开发指南](sdk/DEVELOPER_GUIDE.md) · [贡献指南](CONTRIBUTING.md) · [行为准则](CODE_OF_CONDUCT.md)
- 如发现安全漏洞，请遵循 [SECURITY.md](SECURITY.md) 私密上报。
- 本项目基于 [AGPL-3.0](LICENSE) 协议开源。
