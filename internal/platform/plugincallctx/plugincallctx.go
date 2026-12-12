// Package plugincallctx 实现「核心签名的调用上下文」（EX-31）。
//
// 核心发起的应用调用（Provider 调度 / 事件 / jobs / broker）由 urmail-plugin-host 在转发
// host_call 到网关 `POST /api/plugin/v1/call` 时，附带短时签名头 `X-Urmail-Call-Context`，
// 其中的邮箱 ID 来自核心对插件宿主的调用（ProviderRequest.MailboxID 等，经 hook / control
// 密钥鉴权），而不是应用自行断言。网关验签后才把调用视为「成员委托」主体。
//
// 不引入新密钥类：签名密钥复用 URMAIL_PLUGIN_HOST_CONTROL_SECRET（插件宿主与网关都已持有，
// 用于 /api/plugin/v1/_host/* 控制面）。签名带域分离前缀，且绑定插件 ID、请求体摘要与过期时间，
// 因此不能被重放到其它应用、其它请求体或过期后使用。
package plugincallctx

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Header 是承载签名上下文的 HTTP 头。
const Header = "X-Urmail-Call-Context"

const (
	tokenPrefix = "v1."
	// domainTag 提供域分离，避免与 urp_host. 令牌等其它基于同一密钥的 HMAC 互相混用。
	domainTag = "urmail-call-context-v1\n"
	// MaxLifetime 是上下文允许的最长有效期。
	MaxLifetime = 60 * time.Second
	// clockSkew 是 iat 允许的时钟偏差。
	clockSkew = 5 * time.Second
	// MaxTokenBytes 限制头长度，防止滥用。
	MaxTokenBytes = 2048
)

// PrincipalDelegated 是 Claims.Principal 的取值：邮箱由核心注入的成员委托调用。
const PrincipalDelegated = "delegated"

// 校验错误（调用方只需区分「无效」，不得向应用泄露具体原因）。
var (
	ErrInvalid = errors.New("plugincallctx: invalid call context")
	ErrExpired = errors.New("plugincallctx: call context expired")
)

// Claims 是签名上下文的内容。
type Claims struct {
	Version  int    `json:"v"`
	PluginID string `json:"pid"`
	// MailboxID 为 0 表示核心发起但无邮箱主体（如应用级 job）。
	MailboxID int64 `json:"mbx,omitempty"`
	// Principal 取值 PrincipalDelegated（MailboxID > 0）或空。
	Principal string `json:"prn,omitempty"`
	RequestID string `json:"rid,omitempty"`
	SyncHook  bool   `json:"syn,omitempty"`
	Depth     int    `json:"dep,omitempty"`
	// BodySHA256 是转发请求体的十六进制 SHA-256，防止把签名挪用到别的请求。
	BodySHA256 string `json:"bsh"`
	IssuedAt   int64  `json:"iat"`
	ExpiresAt  int64  `json:"exp"`
}

// BodyHash 返回请求体的十六进制 SHA-256。
func BodyHash(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func mac(secret []byte, payload string) string {
	m := hmac.New(sha256.New, secret)
	m.Write([]byte(domainTag))
	m.Write([]byte(payload))
	return hex.EncodeToString(m.Sum(nil))
}

// Sign 生成 `v1.<payload>.<mac>` 令牌。ExpiresAt 为 0 时默认 now+MaxLifetime；超过 MaxLifetime 时被截断。
func Sign(secret []byte, c Claims, now time.Time) (string, error) {
	if len(secret) == 0 {
		return "", errors.New("plugincallctx: empty signing secret")
	}
	if strings.TrimSpace(c.PluginID) == "" || c.BodySHA256 == "" {
		return "", errors.New("plugincallctx: plugin id and body hash are required")
	}
	if (c.MailboxID > 0) != (c.Principal == PrincipalDelegated) || c.MailboxID < 0 {
		return "", errors.New("plugincallctx: principal and mailbox id disagree")
	}
	c.Version = 1
	c.IssuedAt = now.Unix()
	if c.ExpiresAt == 0 || c.ExpiresAt > now.Add(MaxLifetime).Unix() {
		c.ExpiresAt = now.Add(MaxLifetime).Unix()
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(raw)
	return tokenPrefix + payload + "." + mac(secret, payload), nil
}

// Verify 校验令牌并返回 Claims。任何格式 / 签名 / 版本 / 时间窗问题都返回 ErrInvalid 或 ErrExpired。
// 调用方还必须自行比对 PluginID 与 BodySHA256。
func Verify(secret []byte, token string, now time.Time) (Claims, error) {
	var c Claims
	if len(secret) == 0 || len(token) == 0 || len(token) > MaxTokenBytes || !strings.HasPrefix(token, tokenPrefix) {
		return c, ErrInvalid
	}
	rest := token[len(tokenPrefix):]
	payload, sig, ok := strings.Cut(rest, ".")
	if !ok || payload == "" || sig == "" || strings.Contains(sig, ".") {
		return c, ErrInvalid
	}
	if subtle.ConstantTimeCompare([]byte(sig), []byte(mac(secret, payload))) != 1 {
		return c, ErrInvalid
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil || json.Unmarshal(raw, &c) != nil {
		return Claims{}, ErrInvalid
	}
	if c.Version != 1 || strings.TrimSpace(c.PluginID) == "" || c.BodySHA256 == "" ||
		c.MailboxID < 0 || c.Depth < 0 || (c.MailboxID > 0) != (c.Principal == PrincipalDelegated) ||
		(c.Principal != "" && c.Principal != PrincipalDelegated) {
		return Claims{}, ErrInvalid
	}
	iat, exp := time.Unix(c.IssuedAt, 0), time.Unix(c.ExpiresAt, 0)
	if iat.After(now.Add(clockSkew)) || exp.Sub(iat) > MaxLifetime || !exp.After(iat) {
		return Claims{}, ErrInvalid
	}
	if !now.Before(exp) {
		return Claims{}, ErrExpired
	}
	return c, nil
}
