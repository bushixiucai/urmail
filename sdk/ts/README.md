# urMail Open API TypeScript 客户端（`sdk/ts`）

urMail **Open API**（`/api/open/v1`）的 TypeScript 客户端，面向「外部程序调用 urMail」的场景（API Key `urk_*`、个人访问令牌 `urp_*`、OAuth 令牌均作为 Bearer 使用）。

> 这**不是**插件 / 主题开发 SDK。插件前端与主题的开发见 [`../DEVELOPER_GUIDE.md`](../DEVELOPER_GUIDE.md)（运行时包为 `@urmail/sdk`、`@urmail/hooks`、`@urmail/ui`、`@urmail/i18n`，位于 `web/packages/`）。

## 用法

```ts
import { UrMailClient } from "./src/client";

const client = new UrMailClient({
  baseUrl: "https://<mail-host>/api/open/v1",
  bearerToken: "<bearer-token>",
});

const data = await client.get<unknown>("/meta");
```

- `UrMailClient`：`get` / `post` / `patch` / `delete` / `request`；`RequestOptions` 支持 `idempotencyKey`、`ifMatch`、`headers`、`query`、`signal`；非 2xx 响应以 `ProblemError`（RFC 9457）抛出。
- `client.v2`（`src/v2.ts`）：OAuth 设备授权、客户端同步、设备注册等 helper。

权威接口定义以服务端 OpenAPI 描述为准；请不要把本客户端当作接口清单。
