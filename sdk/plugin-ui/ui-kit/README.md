# `@urmail/plugin-ui-kit`

官方 UI Kit：框架无关的自定义元素 + 主题 Token 同步，让 iframe 页面与工作台观感一致。零依赖（仅依赖同仓库的 `@urmail/plugin-ui-sdk` 桥客户端），元素使用 Shadow DOM，只读取 UI 契约中 `plugin-page` 范围的 `--um-*` 变量（见 [`../../UI_CONTRACT.md`](../../UI_CONTRACT.md)）。

## 元素

| 元素 | 属性 / 插槽 | 事件 |
| --- | --- | --- |
| `<ur-button>` | `variant`（`primary` / `outline` / `ghost` / `danger`）、`size="sm"`、`disabled`、`loading`、`type="submit"` | 原生 `click` |
| `<ur-card>` | `heading`；插槽 `header` / 默认 / `footer` | — |
| `<ur-list>` / `<ur-list-item>` | item：`interactive`、`selected`、`disabled`、`value` | `ur-select`（`detail.value`） |
| `<ur-input>` | `label`、`placeholder`、`value`、`type`、`name`、`hint`、`invalid`、`disabled`、`required` | `input`、`change`；`el.value` |
| `<ur-badge>` | `tone`（`neutral` / `info` / `success` / `warning` / `danger`） | — |
| `<ur-empty>` | `heading`、`description`；插槽 `action` / 默认（图标） | — |

## 最小示例

```html
<ur-card heading="Contact">
  <ur-input id="note" label="Note" placeholder="Say something"></ur-input>
  <ur-button slot="footer" id="save" variant="primary">Save</ur-button>
</ur-card>
```

```ts
import { createPluginUIBridge } from "@urmail/plugin-ui-sdk";
import { initUIKit } from "@urmail/plugin-ui-kit";

const bridge = createPluginUIBridge();
await initUIKit({ bridge }); // 定义元素 + 同步并持续跟随宿主主题 Token

document.getElementById("save")!.addEventListener("click", async () => {
  // data.write 必须在用户手势（点击 / 按键）内调用；删除与批量写入会触发宿主确认框。
  await bridge.dataWrite({
    target: "collections",
    op: "insert",
    payload: { collection: "notes", data: { text: (document.getElementById("note") as HTMLInputElement).value } },
  });
  await bridge.notify("success", "my_app.saved");
});
```

`initUIKit()` 的行为：注入 `/_plugin-sdk/ui-base.css`、调用 `defineURElements()`、通过桥接 `getThemeTokens` 把宿主 Token 设置为 `document.documentElement` 上的 CSS 变量，并订阅 `themeChanged`（明暗、品牌、皮肤切换）。`defineURElements()` 可单独使用且幂等。
