# `@urmail/plugin-ui-sdk`

Zero-dependency TypeScript `postMessage` bridge client for urMail.cn plugin UI panels running inside opaque-origin `<iframe sandbox="allow-scripts allow-forms">` containers.

## Quickstart

### 1. Create a UI Panel (`ui/index.html`)

```ts
import {
  createPluginUIBridge,
  type WorkspaceContext,
} from "@urmail/plugin-ui-sdk";

const bridge = createPluginUIBridge({ timeoutMs: 15_000 });

async function init() {
  // 1. Read workspace context (plugin_id, slot, mailbox_email, locale, theme_mode, granted_scopes)
  const ctx = await bridge.getContext<WorkspaceContext>();
  const locale = await bridge.getLocale();

  // 2. Apply host theme CSS custom properties inside the iframe
  const tokens = await bridge.getThemeTokens();
  for (const [prop, value] of Object.entries(tokens)) {
    document.documentElement.style.setProperty(prop, value);
  }

  // 3. Call your plugin's WASM backend via /api/v1/mailbox/plugins/:pluginId/rpc/*
  const data = await bridge.rpc<{ ok: boolean }>("GET", "status");

  // 4. Resize the iframe to fit content (clamped to 120..2000 px by host)
  await bridge.resize(document.body.scrollHeight);

  // 5. Show a localized toast notification via the host shell
  await bridge.notify("success", "plugin.my_plugin.loaded", {
    locale,
    mailbox: ctx.mailbox_email,
  });
}

void init();
```

## API Reference

- `createPluginUIBridge(options?)`: Creates a `PluginUIBridge` instance.
- `bridge.rpc<T>(method, path, body?)`: Proxies `GET | POST | PUT | PATCH | DELETE` to your plugin backend.
- `bridge.getContext<T>()`: Returns slot context (`WorkspaceContext`).
- `bridge.getLocale()`: Convenience helper returning `ctx.locale` (falls back to `navigator.language` or `"en"`).
- `bridge.getThemeTokens()`: Returns active CSS custom properties (`--vellum-*`, `--brand-*`, etc.).
- `bridge.emitAction(type, payload?)`: Emits an action event to the host slot handler.
- `bridge.resize(height)`: Requests iframe height adjustment (host clamps to `120–2000` px).
- `bridge.notify(level, messageKey, params?)`: Displays a host toast (`"info" | "success" | "warning" | "error"`).
- `bridge.destroy()`: Removes the `message` listener and rejects pending calls.

## Workspace Slot IDs (`WorkspaceSlotID`)

- `"workspace.app@1"`
- `"workspace.sidebar.nav@1"`
- `"workspace.mail.message.toolbar@1"`
- `"workspace.mail.message.banner@1"`
- `"workspace.mail.compose.toolbar@1"`
- `"workspace.settings.nav@1"`
- `"console.plugin.settings@1"`

See [DEVELOPER_GUIDE.md](../DEVELOPER_GUIDE.md) for iframe sandbox security rules and Manifest v3 `ui_slots` configuration.
