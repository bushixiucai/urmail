# `@urmail/plugin-ui-sdk`

零依赖的 TypeScript `postMessage` 桥客户端，供运行在不透明源沙箱 `<iframe sandbox="allow-scripts allow-forms">` 中的 urMail 插件界面使用（`frontend.render_mode: "sandboxed_iframe"`，页面资源放在 `.urplug` 的 `ui/` 目录）。

> 适用场景：低信任、需要强隔离的插件界面。若插件界面需要深度融入工作台（Region、Hook、主题模板），请使用同源 ESM（`render_mode: "esm"`，由超管批准后在 `/workspace/*` 执行），见 [`../DEVELOPER_GUIDE.md`](../DEVELOPER_GUIDE.md) §7。
> 插件 Manifest 只支持 v4；iframe 与 ESM 的信任模型、`/_plugin/<id>/…` 路由与认证 RPC 桥的区别均在开发者指南中说明。

## 快速开始

```ts
import {
  createPluginUIBridge,
  type WorkspaceContext,
} from "@urmail/plugin-ui-sdk";

const bridge = createPluginUIBridge({ timeoutMs: 15_000 });

async function init() {
  // 1. 读取宿主上下文（plugin_id、mailbox_email、locale、theme_mode、granted_scopes 等）
  const ctx = await bridge.getContext<WorkspaceContext>();
  const locale = await bridge.getLocale();

  // 2. 把宿主主题的 CSS 自定义属性应用到 iframe 内
  const tokens = await bridge.getThemeTokens();
  for (const [prop, value] of Object.entries(tokens)) {
    document.documentElement.style.setProperty(prop, value);
  }

  // 3. 通过认证 RPC 桥调用插件后端：/api/v1/mailbox/plugins/:pluginId/rpc/*
  const data = await bridge.rpc<{ ok: boolean }>("GET", "status");

  // 4. 让宿主调整 iframe 高度（宿主限制在 120–2000 px）
  await bridge.resize(document.body.scrollHeight);

  // 5. 通过宿主显示本地化 toast
  await bridge.notify("success", "plugin.my_plugin.loaded", {
    locale,
    mailbox: ctx.mailbox_email,
  });
  void data;
}

void init();
```

## API

- `createPluginUIBridge(options?)`：创建 `PluginUIBridge`。
- `bridge.rpc<T>(method, path, body?)`：把 `GET | POST | PUT | PATCH | DELETE` 代理到插件后端的 `handle_http`。宿主会校验邮箱会话与域范围，并向插件注入 `X-Urmail-*` 身份头；插件收到的 `HTTPRequest.Path` 是 `/<path>`。
- `bridge.getContext<T>()`：返回 `WorkspaceContext`。
- `bridge.getLocale()`：返回 `ctx.locale`（回退 `navigator.language` 或 `"en"`）。
- `bridge.getTranslations(locale?)`：取得宿主加载的该插件文案（`plugin:<id>` textdomain）。
- `bridge.getThemeTokens()` / `bridge.syncThemeTokens()` / `bridge.onThemeChanged(cb)`：读取、同步、订阅宿主主题的 `--um-*` 等 CSS 变量；`applyThemeTokens`、`injectBaseStyles`、`createTranslator` 为配套工具函数。
- `bridge.emitAction(type, payload?)`：向宿主发出动作事件。
- `bridge.resize(height)`：请求调整 iframe 高度。
- `bridge.notify(level, messageKey, params?)`：显示宿主 toast（`"info" | "success" | "warning" | "error"`）。
- `bridge.destroy()`：移除 `message` 监听并拒绝未完成调用。

## 安全约束

- iframe 为不透明源，访问不到宿主 DOM、Cookie 与存储；宿主按来源、消息类型与插件已批准的权限校验每条消息。
- 请使用 `--um-*` 主题变量与稳定的 UI 契约（[`../UI_CONTRACT.md`](../UI_CONTRACT.md)）；不要依赖核心内部 DOM 结构。
- 更多安全与发布要求见 [`../DEVELOPER_GUIDE.md`](../DEVELOPER_GUIDE.md)。
