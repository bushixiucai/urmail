package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/platform/plugincallctx"
	"github.com/bushixiucai/urmail/internal/platform/ratelimit"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/integration/remote"
)

// PluginRemoteIdentity 描述远程服务回调令牌携带的调用来源。
type PluginRemoteIdentity struct {
	ServiceID string
	Kind      string // remote.TokenKindCall | remote.TokenKindCred
	CredID    string
	MailboxID int64
	RequestID string
	Depth     int
}

// PluginRemoteTokenVerifier 验证 urp_rmt. 令牌（*remote.Service 实现）。
type PluginRemoteTokenVerifier interface {
	VerifyToken(ctx context.Context, token string) (remote.TokenClaims, error)
}

// PluginRemoteTokenExchanger 用回调凭据换取短期令牌（*remote.Service 实现）。
type PluginRemoteTokenExchanger interface {
	ExchangeCredential(ctx context.Context, credID, secret string) (token string, expiresIn time.Duration, err error)
}

// authenticateRemote 把 urp_rmt. 令牌解析为应用身份。令牌之外，每次都复核应用当前状态：
// 已启用 + 管理员批准 + 官方发布者 + 持有 remote.service:use 批准 + 清单仍声明该服务。
// 令牌 scope 只能收窄、不能放宽应用的已批准 scope。
func (a *oauthPluginAuthenticator) authenticateRemote(ctx context.Context, token string) (PluginIdentity, error) {
	if a.remote == nil {
		return PluginIdentity{}, ErrPluginUnauthorized
	}
	cl, err := a.remote.VerifyToken(ctx, token)
	if err != nil {
		if !errors.Is(err, remote.ErrTokenInvalid) {
			slog.Warn("remote token verification failed", "err", err)
		}
		return PluginIdentity{}, ErrPluginUnauthorized
	}
	pl, err := a.plugins.GetPlugin(ctx, cl.PluginID)
	if err != nil || !pl.Enabled || !pl.ApprovedByOperator || pl.Publisher != plugin.OfficialPublisher {
		return PluginIdentity{}, ErrPluginUnauthorized
	}
	if !slices.Contains(pl.ApprovedScopes, contracts.ScopeRemoteService) || pl.Manifest.Providers == nil {
		return PluginIdentity{}, ErrPluginUnauthorized
	}
	if _, ok := pl.Manifest.Providers.RemoteServiceByID(cl.ServiceID); !ok {
		return PluginIdentity{}, ErrPluginUnauthorized
	}
	scopes := slices.Clone(pl.ApprovedScopes)
	if len(cl.Scopes) > 0 {
		scopes = slices.DeleteFunc(scopes, func(s string) bool { return !slices.Contains(cl.Scopes, s) })
	}
	return PluginIdentity{
		PluginID:                 pl.ID,
		ApprovedScopes:           scopes,
		ApprovedHostCapabilities: slices.Clone(pl.ApprovedHostCapabilities),
		Remote: &PluginRemoteIdentity{
			ServiceID: cl.ServiceID, Kind: cl.Kind, CredID: cl.CredID,
			MailboxID: cl.MailboxID, RequestID: cl.RequestID, Depth: cl.Depth,
		},
	}, nil
}

// resolveCallContext 决定 /call 的核心调用上下文来源：
//   - 普通应用身份：X-Urmail-Call-Context 签名头（verifyCallContext，行为不变）；
//   - 远程 call 令牌：由令牌合成等价声明（核心签发、绑定邮箱 / 请求 ID），并拒绝再带头；
//   - 远程 cred 令牌：无核心上下文（等同应用自己的 client_credentials 令牌，app_service / app_initiated）。
func (h *pluginHostHandler) resolveCallContext(c *gin.Context, ident PluginIdentity, body []byte, reqMailboxID int64) (plugincallctx.Claims, bool, *PluginCallError) {
	if ident.Remote == nil {
		return h.verifyCallContext(c, ident, body)
	}
	// 远程身份不得携带调用上下文头：上下文只能来自令牌本身，防止拼接 / 提权。
	if strings.TrimSpace(c.GetHeader(plugincallctx.Header)) != "" {
		return plugincallctx.Claims{}, false, pluginCallForbidden("call context header is not allowed for remote tokens")
	}
	if ident.Remote.Kind != remote.TokenKindCall {
		return plugincallctx.Claims{}, false, nil
	}
	if ident.Remote.MailboxID == 0 && reqMailboxID != 0 {
		// 无邮箱的 call 令牌只代表「应用服务」主体，不能被用来冒充任意邮箱的 app_initiated 调用。
		return plugincallctx.Claims{}, false, pluginCallForbidden("call token is not bound to a mailbox")
	}
	cl := plugincallctx.Claims{PluginID: ident.PluginID, MailboxID: ident.Remote.MailboxID,
		RequestID: ident.Remote.RequestID, Depth: ident.Remote.Depth}
	if cl.MailboxID > 0 {
		cl.Principal = plugincallctx.PrincipalDelegated
	}
	return cl, cl.MailboxID > 0, nil
}

// remoteTokenFailures 限制来源 IP 的失败换取次数（成功不计）。
var remoteTokenFailures = newRemoteTokenFailures()

func newRemoteTokenFailures() *ratelimit.FixedWindow {
	return ratelimit.NewFixedWindow(30, time.Minute)
}

type remoteTokenRequest struct {
	CredentialID string `json:"credential_id"`
	Secret       string `json:"secret"`
}

// exchangeRemoteToken 实现 POST /api/plugin/v1/remote/token：回调凭据 → 15 分钟内短期令牌。
// 无需 Bearer；按来源 IP 与凭据 ID 双重限速失败尝试。
func (h *pluginHostHandler) exchangeRemoteToken(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if h.deps.RemoteTokens == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "not_found"})
		return
	}
	ipKey := "ip:" + c.ClientIP()
	if ok, _ := remoteTokenFailures.Peek(ipKey); !ok {
		c.JSON(http.StatusTooManyRequests, gin.H{"error": "rate_limited"})
		return
	}
	var req remoteTokenRequest
	dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 4096))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_request"})
		return
	}
	tok, ttl, err := h.deps.RemoteTokens.ExchangeCredential(c.Request.Context(), strings.TrimSpace(req.CredentialID), req.Secret)
	switch {
	case err == nil:
		c.JSON(http.StatusOK, gin.H{"access_token": tok, "token_type": "Bearer", "expires_in": int(ttl / time.Second)})
	case errors.Is(err, remote.ErrRateLimited):
		c.JSON(http.StatusTooManyRequests, gin.H{"error": "rate_limited"})
	case errors.Is(err, remote.ErrTokenInvalid):
		remoteTokenFailures.Hit(ipKey)
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid_credential"})
	default:
		slog.Warn("remote credential exchange failed", "err", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal"})
	}
}
