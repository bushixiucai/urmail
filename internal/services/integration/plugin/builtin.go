package plugin

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/bushixiucai/urmail/internal/services/integration/marketplace"
)

// OfficialTelegramBotDigest is the deterministic OCI digest placeholder for the
// built-in official Telegram Bot container bundled with urMail.cn.
const OfficialTelegramBotDigest = "ghcr.io/urmail/plugin-telegram-bot@sha256:0000000000000000000000000000000000000000000000000000000000000001"

const telegramBotManifestJSON = `{
  "id": "telegram-bot",
  "name": "Telegram Bot",
  "version": "2.0.0",
  "description": "Official urMail.cn Telegram Bot plugin: real-time new email notifications, on-demand AI summaries, quick actions, reply/compose, Push 2FA approvals, admin alerts, and platform ops status.",
  "author": "urMail.cn",
  "license": "AGPL-3.0",
  "runtime": {
    "type": "container",
    "port": 18082,
    "health_path": "/healthz",
    "events_path": "/events"
  },
  "scopes": [
    "mail:read",
    "mail:send",
    "ai:summarize",
    "alerts:read",
    "ops:read"
  ],
  "events": [
    "message.received.v1",
    "auth.login_failed_anomaly.v1",
    "auth.login_challenge.v1",
    "domain.dns_error.v1",
    "quota.warning.v1",
    "bounce_rate.high.v1",
    "backup.failed.v1"
  ],
  "hooks": [],
  "ui_slots": [],
  "platform_config_schema": {
    "$schema": "https://json-schema.org/draft/2020-12/schema",
    "title": "Platform Telegram Bot Configuration",
    "type": "object",
    "additionalProperties": false,
    "properties": {
      "bot_token": {
        "type": "string",
        "title": "Bot Token",
        "description": "Single platform-wide Telegram Bot API token from @BotFather.",
        "format": "password"
      },
      "bot_username": {
        "type": "string",
        "title": "Bot Username",
        "description": "Telegram @username of the bot (auto-populated on connection test)."
      },
      "mode": {
        "type": "string",
        "title": "Update Mode",
        "enum": ["webhook", "polling"],
        "default": "webhook"
      },
      "webhook_url": {
        "type": "string",
        "title": "Webhook URL",
        "description": "Public HTTPS endpoint routed via Caddy to /hooks/telegram/webhook."
      },
      "api_base_url": {
        "type": "string",
        "title": "Telegram API Base URL",
        "description": "Optional custom Telegram Bot API base URL or proxy.",
        "default": "https://api.telegram.org"
      },
      "mini_app_url": {
        "type": "string",
        "title": "Mini App URL",
        "description": "Public HTTPS URL for the Telegram Mini App (defaults to https://<host>/tg-app)."
      },
      "ops_chat_ids": {
        "type": "array",
        "title": "Platform Ops Group Chat IDs",
        "description": "Optional Telegram group chat IDs for platform ops alerts and /ops queries.",
        "items": { "type": "integer" },
        "default": []
      }
    }
  },
  "config_schema": {
    "$schema": "https://json-schema.org/draft/2020-12/schema",
    "title": "Telegram Bot Policy",
    "type": "object",
    "additionalProperties": false,
    "properties": {
      "content_policy": {
        "type": "string",
        "title": "Content Delivery Policy",
        "description": "Controls how much email data may be transmitted through Telegram servers. Defaults to notify_only.",
        "enum": [
          "notify_only",
          "summary",
          "full_body",
          "allow_send"
        ],
        "default": "notify_only"
      },
      "admin_chat_ids": {
        "type": "array",
        "title": "Admin Group Chat IDs",
        "description": "Optional Telegram group chat IDs for admin alerts (DNS errors, quota warnings, bounce rate spikes).",
        "items": {
          "type": "integer"
        },
        "default": []
      },
      "default_filters": {
        "type": "object",
        "title": "Default Notification Filters",
        "additionalProperties": false,
        "properties": {
          "senders": {
            "type": "array",
            "title": "Allowed Senders or @Domains",
            "items": { "type": "string" },
            "default": []
          },
          "folders": {
            "type": "array",
            "title": "Extra Monitored Folders",
            "items": { "type": "string" },
            "default": []
          }
        }
      },
      "notify_anomalous_logins": {
        "type": "boolean",
        "title": "Notify Anomalous Logins",
        "default": true
      },
      "notify_tenant_alerts": {
        "type": "boolean",
        "title": "Notify Admin Alerts",
        "default": true
      }
    }
  }
}`

// BuiltInManifest returns the validated manifest for a built-in official plugin, if any.
func BuiltInManifest(pluginID string) (Manifest, bool) {
	if pluginID != "telegram-bot" {
		return Manifest{}, false
	}
	m, err := ParseManifest([]byte(telegramBotManifestJSON))
	if err != nil {
		return Manifest{}, false
	}
	return m, true
}

// BuiltInMarketplaceCatalog returns the official built-in local catalog entries
// so the Marketplace is populated out-of-the-box without external network calls.
func BuiltInMarketplaceCatalog() []marketplace.IndexEntry {
	m, ok := BuiltInManifest("telegram-bot")
	if !ok {
		return nil
	}
	return []marketplace.IndexEntry{
		{
			ID:          m.ID,
			Kind:        marketplace.KindPlugin,
			Name:        m.Name,
			Description: m.Description,
			Version:     m.Version,
			Image:       "ghcr.io/urmail/plugin-telegram-bot",
			Digest:      OfficialTelegramBotDigest,
			Scopes:      append([]string(nil), m.Scopes...),
			HomepageURL: "https://github.com/bushixiucai/urmail",
			Source:      "local",
		},
	}
}

// LoadManifestFile reads and validates a manifest.json file from disk.
func LoadManifestFile(path string) (Manifest, error) {
	raw, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return Manifest{}, err
	}
	var check map[string]any
	if err := json.Unmarshal(raw, &check); err != nil {
		return Manifest{}, err
	}
	return ParseManifest(raw)
}
