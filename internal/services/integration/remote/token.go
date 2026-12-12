package remote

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

// 回调令牌（remote → core，经 POST /api/plugin/v1/call）。
//
// 令牌是 HMAC-SHA256 签名的短期令牌，前缀 urp_rmt.，两种来源：
//   - call：核心调用远程服务时自动附带，绑定「应用 + 服务 + 调用主体邮箱 + 请求 ID」，最长 120 秒；
//     核心把它当作等价于 X-Urmail-Call-Context 的「核心发起」声明（成员委托主体，邮箱由核心而非应用断言）；
//   - cred：远程服务用回调凭据（client_id + secret）换取，最长 15 分钟，主体为 app_service / app_initiated，
//     与应用自己的 OAuth client_credentials 令牌语义一致，但可单独撤销、单独限定 scope。
//
// 两种令牌都携带服务凭据代数（epoch）：撤销 / 轮换时代数递增，所有旧令牌立即失效；
// cred 令牌还携带凭据 ID，每次使用都会复核该凭据未被撤销 / 未过期。
const (
	//nolint:gosec // G101: public token format prefix, not a hardcoded credential.
	TokenPrefix = "urp_rmt."

	TokenKindCall = "call"
	TokenKindCred = "cred"

	// MaxCallTokenTTL / MaxCredTokenTTL 是两种令牌的最长有效期。
	MaxCallTokenTTL = 120 * time.Second
	MaxCredTokenTTL = 15 * time.Minute

	tokenDomain   = "urmail-remote-token-v1\n"
	maxTokenBytes = 2048
)

// ErrToken 表示令牌格式 / 签名 / 有效期不合法（对外一律视为未授权，不区分原因）。
var ErrToken = errors.New("remote: invalid token")

// TokenClaims 是令牌载荷。
type TokenClaims struct {
	Version   int      `json:"v"`
	PluginID  string   `json:"pid"`
	ServiceID string   `json:"svc"`
	Kind      string   `json:"knd"`
	CredID    string   `json:"cid,omitempty"`
	Epoch     int      `json:"ep"`
	MailboxID int64    `json:"mbx,omitempty"`
	RequestID string   `json:"rid,omitempty"`
	Depth     int      `json:"dep,omitempty"`
	Scopes    []string `json:"scp,omitempty"` // 非空时把应用已批准 scope 收窄为其子集
	IssuedAt  int64    `json:"iat"`
	ExpiresAt int64    `json:"exp"`
}

// TokenSigner 签发 / 验证令牌。
type TokenSigner struct {
	secret []byte
}

// NewTokenSigner 创建签名器；secret 至少 16 字节。
func NewTokenSigner(secret []byte) (*TokenSigner, error) {
	if len(secret) < 16 {
		return nil, errors.New("remote: token secret is too short")
	}
	return &TokenSigner{secret: append([]byte(nil), secret...)}, nil
}

func (t *TokenSigner) mac(payload string) string {
	m := hmac.New(sha256.New, t.secret)
	m.Write([]byte(tokenDomain))
	m.Write([]byte(payload))
	return hex.EncodeToString(m.Sum(nil))
}

// Sign 签发令牌。ExpiresAt 超过对应 Kind 的上限时被截断。
func (t *TokenSigner) Sign(c TokenClaims, now time.Time) (string, error) {
	c.Version = 1
	if c.IssuedAt == 0 {
		c.IssuedAt = now.Unix()
	}
	limit := MaxCallTokenTTL
	switch c.Kind {
	case TokenKindCall:
	case TokenKindCred:
		limit = MaxCredTokenTTL
	default:
		return "", ErrToken
	}
	maxExp := c.IssuedAt + int64(limit/time.Second)
	if c.ExpiresAt == 0 || c.ExpiresAt > maxExp {
		c.ExpiresAt = maxExp
	}
	if c.PluginID == "" || c.ServiceID == "" || c.Epoch < 1 || c.ExpiresAt <= c.IssuedAt {
		return "", ErrToken
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(raw)
	return TokenPrefix + payload + "." + t.mac(payload), nil
}

// Parse 验证签名与有效期（不查数据库）。
func (t *TokenSigner) Parse(token string, now time.Time) (TokenClaims, error) {
	if !strings.HasPrefix(token, TokenPrefix) || len(token) > maxTokenBytes {
		return TokenClaims{}, ErrToken
	}
	rest := strings.TrimPrefix(token, TokenPrefix)
	dot := strings.LastIndexByte(rest, '.')
	if dot <= 0 {
		return TokenClaims{}, ErrToken
	}
	payload, sig := rest[:dot], rest[dot+1:]
	if subtle.ConstantTimeCompare([]byte(sig), []byte(t.mac(payload))) != 1 {
		return TokenClaims{}, ErrToken
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return TokenClaims{}, ErrToken
	}
	var c TokenClaims
	if err := json.Unmarshal(raw, &c); err != nil || c.Version != 1 {
		return TokenClaims{}, ErrToken
	}
	limit := MaxCallTokenTTL
	if c.Kind == TokenKindCred {
		limit = MaxCredTokenTTL
	} else if c.Kind != TokenKindCall {
		return TokenClaims{}, ErrToken
	}
	nowU := now.Unix()
	if c.PluginID == "" || c.ServiceID == "" || c.Epoch < 1 ||
		nowU >= c.ExpiresAt || c.IssuedAt > nowU+5 || c.ExpiresAt-c.IssuedAt > int64(limit/time.Second) {
		return TokenClaims{}, ErrToken
	}
	if c.Kind == TokenKindCred && c.CredID == "" {
		return TokenClaims{}, ErrToken
	}
	return c, nil
}
