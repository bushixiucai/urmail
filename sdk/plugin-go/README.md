# `github.com/urApps-app/urmail/sdk/plugin-go`

Go `wasip1` Plugin Development Kit (PDK) for building urMail.cn `.urplug` WebAssembly plugins running in `urmail-plugin-host`.

## Requirements

- Go 1.24+
- `urmailctl` CLI for packaging and signing `.urplug` archives

## Quickstart

### 1. Initialize your plugin module

```bash
mkdir my-plugin && cd my-plugin
go mod init example.com/my-plugin
go get github.com/urApps-app/urmail/sdk/plugin-go
```

### 2. Write `main.go`

```go
//go:build wasip1

package main

import (
	"encoding/base64"
	"encoding/json"
	"net/http"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
)

//export handle_http
func handleHTTP() int32 {
	var req plugingo.HTTPRequest
	if err := plugingo.InputJSON(&req); err != nil {
		return plugingo.OutputJSON(plugingo.HTTPResponse{
			Status:  http.StatusBadRequest,
			BodyB64: base64.StdEncoding.EncodeToString([]byte(`{"error":"invalid request"}`)),
		})
	}

	plugingo.Log("info", "received plugin HTTP request", map[string]any{
		"method": req.Method,
		"path":   req.Path,
	})

	payload, _ := json.Marshal(map[string]any{
		"ok":   true,
		"path": req.Path,
		"now":  plugingo.NowUnix(),
	})

	return plugingo.OutputJSON(plugingo.HTTPResponse{
		Status:  http.StatusOK,
		Headers: map[string]string{"Content-Type": "application/json"},
		BodyB64: base64.StdEncoding.EncodeToString(payload),
	})
}

func main() {}
```

### 3. Build, Pack, and Install

```bash
GOOS=wasip1 GOARCH=wasm go build -o plugin.wasm .

# Pack (add --key <privkey> for production)
urmailctl plugin pack --dir . --out my-plugin-1.0.0.urplug

# Local dev install
URMAIL_EXTENSION_DEV_MODE=1 urmailctl plugin install --allow-unsigned my-plugin-1.0.0.urplug
```

## Available Host Functions

| Helper | Host Function | Description |
| :--- | :--- | :--- |
| `HostAPICall` | `host_api_call` | Call `/api/plugin/v1/*` on `urmail-gateway` with host-injected plugin OAuth token |
| `DoHTTPRequest` | `http_request` | Outbound HTTP(S) through SSRF-guarded `allowed_hosts` proxy |
| `KVGet` / `KVPut` / `KVDelete` / `KVList` | `kv_*` | Plugin-scoped persistent key-value store |
| `MailIMAPOp` | `mail_imap_op` | Restricted, SSRF-guarded IMAP operations |
| `MailSMTPSend` | `mail_smtp_send` | Restricted, SSRF-guarded SMTP send |
| `Log` | `log` | Emit structured logs to `urmail-plugin-host` |
| `NowUnix` | `now_unix` | Current Unix timestamp in seconds |
| `RandomBytes` | `random_bytes` | Cryptographically secure random bytes |

See [DEVELOPER_GUIDE.md](../DEVELOPER_GUIDE.md) for Manifest v3 schema, signing, and security guidelines.
