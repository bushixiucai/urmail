# `@urmail/theme-sdk`

urMail 主题相关的零依赖 TypeScript 辅助包。当前导出 `bootstrapTheme()` 以及主题引导载荷（`ThemeBootstrapPayload` 等）的类型定义。

> **编写主题不需要这个包。** 主题的契约（Theme Manifest v2、CSS 作用域与净化规则、`compatibility.ui_contract`、`--um-*` Token、ESM 模板与 Region、打包与发布）统一写在 [`../DEVELOPER_GUIDE.md`](../DEVELOPER_GUIDE.md) §8–§9；稳定的 UI 表面（`data-um-*` 属性、`--um-*` 变量）见 [`../UI_CONTRACT.md`](../UI_CONTRACT.md)。

## 主题包最小结构

```
my-theme/
├─ manifest.json        # Theme Manifest v2
├─ tokens.json          # 可选：{"light": {...}, "dark": {...}}，Token 名为 --um-*
├─ assets/theme.css     # 可选：所有选择器必须限域在 [data-urmail-skin="active"] 下
├─ dist/theme.mjs       # 可选：ESM 模板/Region（需超管批准同源执行）
├─ i18n/en.json …       # 可选：textdomain theme:<id>
└─ preview.png
```

```json
{
  "schema_version": 2,
  "kind": "theme",
  "id": "my-theme",
  "name": "My Theme",
  "version": "1.0.0",
  "publisher": "acme-corp",
  "license": "Apache-2.0",
  "compatibility": { "core_sdk": "^2.0.0", "urmail_version": "*", "ui_contract": 1 },
  "stylesheets": ["assets/theme.css"]
}
```

```css
/* assets/theme.css —— 每条选择器的第一个复合选择器都必须带作用域 */
:root[data-urmail-skin="active"] { --um-radius-md: 4px; }
[data-urmail-skin="active"] [data-um-sidebar] { border-inline-end: 1px solid var(--um-border); }
:root[data-urmail-skin="active"].dark,
[data-urmail-skin="active"] .dark { --um-ground: #0f172a; }
```

不要使用 `@import`、外部 `url()`、`[data-slot=…]`、裸 `header` 等依赖核心内部结构的选择器；这些会被服务端净化器拒绝或在升级时失效。

## 打包、安装与指派

```bash
# 未签名打包到临时目录；生产发布用 --key，见 docs/plugin-release-runbook.md
urmailctl theme pack --dir ./my-theme --out /tmp/my-theme-1.0.0.urtheme

# 仅开发环境
URMAIL_EXTENSION_DEV_MODE=1 urmailctl theme install --allow-unsigned /tmp/my-theme-1.0.0.urtheme
urmailctl theme assign --scope platform my-theme
```

`urmailctl theme pack` 使用与服务端相同的 Manifest 与 CSS 净化校验，本地通过即基本可以安装。完整参考实现：`themes/frost`。

## `bootstrapTheme()`

```ts
import { bootstrapTheme } from "@urmail/theme-sdk";

const boot = await bootstrapTheme();                     // GET /api/v1/mailbox/theme/bootstrap
const preview = await bootstrapTheme({ previewTheme: "my-theme" });   // ?preview_theme=
const fallback = await bootstrapTheme({ fallbackTheme: true });       // ?fallback_theme=1
```

返回主题 ID/版本、合并后的 Token、样式表 URL、`options`、`user_choice` 等。`?fallback_theme=1` 强制使用内置默认主题，`?safe_mode=1`（页面级安全模式）下核心不会下发主题样式表。
