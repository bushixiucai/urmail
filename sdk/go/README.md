# urMail Open API Go 客户端（`sdk/go`）

Go 包 `urmail`：urMail **Open API**（`/api/open/v1`）的轻量 HTTP 客户端，面向「外部程序调用 urMail」的场景（API Key `urk_*`、个人访问令牌 `urp_*`、OAuth 令牌均作为 Bearer 使用）。

> 这**不是**插件 / 主题开发 SDK。开发插件见 [`../plugin-go`](../plugin-go/README.md)，开发主题与前端扩展见 [`../DEVELOPER_GUIDE.md`](../DEVELOPER_GUIDE.md)。

## 用法

```go
client, err := urmail.NewClient("https://<mail-host>/api/open/v1", "<bearer-token>")
if err != nil {
	return err
}

meta, err := client.GetMeta(ctx)
```

- `NewClient(baseURL, bearerToken, opts...)`：`baseURL` 指向 Open API 根（含 `/api/open/v1`）。
- 通用方法：`Get` / `Post` / `Patch` / `Delete` / `Do`，请求选项 `WithHeader`、`WithQuery`、`WithIfMatch` 等；错误以 RFC 9457 `problem+json` 解析。
- 分页：`NewPager`。
- `v2_client.go` 提供 OAuth 设备授权、客户端同步、设备注册等 helper。

权威接口定义以服务端 OpenAPI 描述为准；请不要把本客户端当作接口清单。
