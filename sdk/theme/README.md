# `@urmail/theme-sdk`

Zero-dependency TypeScript SDK for building urMail.cn `.urtheme` Webmail/Workspace themes, invoking plugin capabilities, hosting plugin UI iframes, and registering fatal boot fallback.

## Quickstart

### Skin Theme (`theme_type: "skin"`)

A skin theme requires only `manifest.json` and `tokens.json`:

```json
// manifest.json
{
  "schema_version": 1,
  "kind": "theme",
  "theme_type": "skin",
  "id": "my-skin",
  "name": "My Skin",
  "version": "1.0.0",
  "publisher": "acme-corp",
  "license": "Apache-2.0",
  "compatibility": {
    "webmail_api": "^1.1.0",
    "theme_sdk": "^1.0.0",
    "urmail_version": "*"
  }
}
```

```json
// tokens.json
{
  "light": {
    "--vellum-ground": "#f8fafc",
    "--vellum-surface": "#ffffff",
    "--vellum-ink": "#0f172a",
    "--vellum-cta": "#0284c7"
  },
  "dark": {
    "--vellum-ground": "#0f172a",
    "--vellum-surface": "#1e293b",
    "--vellum-ink": "#f8fafc",
    "--vellum-cta": "#38bdf8"
  }
}
```

### App Theme (`theme_type: "app"`)

```ts
import {
  bootstrapTheme,
  createCapabilityClient,
  createPluginBridgeHost,
  installThemeFatalFallback,
} from "@urmail/theme-sdk";

// 1. Auto-redirect to ?fallback_theme=1 if a fatal boot error occurs
const removeFallback = installThemeFatalFallback({
  onFallback: (err) => console.error("Theme boot failed:", err),
});

async function main() {
  // 2. Fetch active theme config, tokens, ui_slots, and capabilities
  const boot = await bootstrapTheme();

  // 3. Call a plugin capability (e.g. ai.assistant@1)
  const aiClient = createCapabilityClient("ai.assistant@1");
  const summary = await aiClient.post<{ summary: string }>("summarize", {
    message_id: "123",
  });

  // 4. Host a plugin UI iframe using createPluginBridgeHost(iframeEl, { ... })
  void summary;
  void createPluginBridgeHost;
}

main().catch(() => {
  // Handled by installThemeFatalFallback
});
```

### Pack, Sign, and Assign

```bash
urmailctl theme pack --dir ./my-theme --out my-theme-1.0.0.urtheme --key /path/to/ed25519-priv.key
urmailctl theme install my-theme-1.0.0.urtheme
urmailctl theme assign --scope platform my-skin
```

See [DEVELOPER_GUIDE.md](../DEVELOPER_GUIDE.md) for signing, security checklist, and `urmail-catalog` submission.
