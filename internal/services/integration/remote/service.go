package remote

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
	"github.com/urApps-app/urmail/sdk/plugin-go/remotesig"

	"github.com/bushixiucai/urmail/internal/platform/breaker"
	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/platform/ratelimit"
	"github.com/bushixiucai/urmail/internal/platform/remotehttp"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

// PluginSource 读取应用记录（*plugin.Service 实现）。
type PluginSource interface {
	GetPlugin(ctx context.Context, pluginID string) (plugin.PluginRecord, error)
}

// AuditFunc 写一条审计日志。detail 不得包含请求 / 响应内容、令牌或密钥。
type AuditFunc func(ctx context.Context, actorUserID int64, action, pluginID string, detail map[string]any)

// Config 是 Service 的依赖。
type Config struct {
	Store   *Store
	Keys    *KeyManager
	Client  *remotehttp.Client
	Plugins PluginSource
	Tokens  *TokenSigner
	// CallbackURL 是远程服务回调核心的完整 URL（…/api/plugin/v1/call）；为空时不附带回调凭据。
	CallbackURL string
	// CloudConsent checks whether mailboxID has granted cloud data processing consent for pluginID.
	// When nil, Service falls back to Store.HasCloudConsent.
	CloudConsent func(ctx context.Context, mailboxID int64, pluginID string) (bool, error)
	Audit        AuditFunc
	Now          func() time.Time
}

// 默认限额。
const (
	defaultConcurrency   = 8
	maxConcurrencyCap    = 64
	maxRemoteResponse    = 4 << 20 // 4 MiB：远程 Provider 响应上限（核心再按各契约二次限制）
	maxRemoteRequest     = 2 << 20 // 2 MiB
	busyWait             = 50 * time.Millisecond
	pluginCacheTTL       = 3 * time.Second
	policyCacheTTL       = 3 * time.Second
	breakerThreshold     = 5
	breakerOpenFor       = 30 * time.Second
	maxStatWriters       = 8
	credentialTokenFails = 10
)

var safeCodePattern = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,64}$`)

// Service 是远程 Provider 的运行时：调度、签名、出站、凭据、统计与管理操作。
type Service struct {
	cfg Config

	mu       sync.Mutex
	breakers map[string]*breaker.Breaker
	sems     map[string]chan struct{}
	plugins  map[string]cachedPlugin
	policies map[string]cachedPolicy

	statSlots chan struct{}
	credFails *ratelimit.FixedWindow
}

type cachedPlugin struct {
	rec plugin.PluginRecord
	at  time.Time
}

type cachedPolicy struct {
	pol remotehttp.Policy
	at  time.Time
}

// New 创建服务。
func New(cfg Config) *Service {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Client == nil {
		cfg.Client = &remotehttp.Client{}
	}
	return &Service{
		cfg:       cfg,
		breakers:  make(map[string]*breaker.Breaker),
		sems:      make(map[string]chan struct{}),
		plugins:   make(map[string]cachedPlugin),
		policies:  make(map[string]cachedPolicy),
		statSlots: make(chan struct{}, maxStatWriters),
		credFails: ratelimit.NewFixedWindow(credentialTokenFails, time.Minute),
	}
}

func (s *Service) pluginRecord(ctx context.Context, id string) (plugin.PluginRecord, error) {
	s.mu.Lock()
	if c, ok := s.plugins[id]; ok && s.cfg.Now().Sub(c.at) < pluginCacheTTL {
		s.mu.Unlock()
		return c.rec, nil
	}
	s.mu.Unlock()
	rec, err := s.cfg.Plugins.GetPlugin(ctx, id)
	if err != nil {
		return plugin.PluginRecord{}, err
	}
	s.mu.Lock()
	s.plugins[id] = cachedPlugin{rec: rec, at: s.cfg.Now()}
	s.mu.Unlock()
	return rec, nil
}

func (s *Service) forgetPlugin(id string) {
	s.mu.Lock()
	delete(s.plugins, id)
	delete(s.policies, id)
	s.mu.Unlock()
}

func (s *Service) audit(ctx context.Context, actor int64, action, pluginID string, detail map[string]any) {
	if s.cfg.Audit != nil {
		s.cfg.Audit(ctx, actor, action, pluginID, detail)
	}
}

// ---- 调度 ----

// CallRemote 实现 plugin.RemoteDispatcher：契约（或 MCP 工具）绑定到远程服务时代理调用。
func (s *Service) CallRemote(ctx context.Context, pluginID string, in plugingo.ProviderRequest) (plugingo.ProviderResponse, bool, error) {
	rec, err := s.pluginRecord(ctx, pluginID)
	if err != nil || rec.Manifest.Providers == nil {
		return plugingo.ProviderResponse{}, false, nil
	}
	var decl plugingo.RemoteServiceDecl
	var ok bool
	if in.Contract == plugingo.ProviderMCPTool {
		decl, ok = rec.Manifest.Providers.MCPToolService(in.ID)
	} else {
		decl, ok = rec.Manifest.Providers.RemoteServiceFor(in.Contract)
	}
	if !ok {
		return plugingo.ProviderResponse{}, false, nil
	}
	resp, err := s.invoke(ctx, rec, decl, in)
	return resp, true, err
}

func serviceKey(pluginID, serviceID string) string { return pluginID + "\x00" + serviceID }

func (s *Service) breakerFor(key string) *breaker.Breaker {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.breakers[key]
	if !ok {
		b = breaker.New(breaker.Config{Threshold: breakerThreshold, OpenFor: breakerOpenFor, Now: s.cfg.Now})
		s.breakers[key] = b
	}
	return b
}

func (s *Service) semFor(key string, limit int) chan struct{} {
	if limit <= 0 {
		limit = defaultConcurrency
	}
	if limit > maxConcurrencyCap {
		limit = maxConcurrencyCap
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ch, ok := s.sems[key]
	if !ok || cap(ch) != limit {
		ch = make(chan struct{}, limit)
		s.sems[key] = ch
	}
	return ch
}

// effectiveEndpoint 返回生效端点：管理员覆盖优先，其次清单默认。
func effectiveEndpoint(decl plugingo.RemoteServiceDecl, st ServiceState) string {
	if e := strings.TrimSpace(st.Endpoint); e != "" {
		return e
	}
	return strings.TrimSpace(decl.Endpoint)
}

func (s *Service) policyFor(ctx context.Context, pluginID string) (remotehttp.Policy, error) {
	s.mu.Lock()
	if c, ok := s.policies[pluginID]; ok && s.cfg.Now().Sub(c.at) < policyCacheTTL {
		s.mu.Unlock()
		return c.pol, nil
	}
	s.mu.Unlock()
	entries, err := s.cfg.Store.ListAllow(ctx, pluginID)
	if err != nil {
		return remotehttp.Policy{}, err
	}
	var pol remotehttp.Policy
	for _, e := range entries {
		switch e.Kind {
		case "host":
			if r, err := remotehttp.ParseHostRule(e.Value, e.Ports); err == nil {
				pol.Hosts = append(pol.Hosts, r)
			}
		case "cidr":
			if r, err := remotehttp.ParseCIDRRule(e.Value, e.Ports); err == nil {
				pol.CIDRs = append(pol.CIDRs, r)
			}
		}
	}
	s.mu.Lock()
	s.policies[pluginID] = cachedPolicy{pol: pol, at: s.cfg.Now()}
	s.mu.Unlock()
	return pol, nil
}

func (s *Service) hasCloudConsent(ctx context.Context, mailboxID int64, pluginID string) (bool, error) {
	if s.cfg.CloudConsent != nil {
		return s.cfg.CloudConsent(ctx, mailboxID, pluginID)
	}
	if s.cfg.Store != nil {
		return s.cfg.Store.HasCloudConsent(ctx, mailboxID, pluginID)
	}
	return false, nil
}

func (s *Service) invoke(ctx context.Context, rec plugin.PluginRecord, decl plugingo.RemoteServiceDecl, in plugingo.ProviderRequest) (plugingo.ProviderResponse, error) {
	// Always re-read the live plugin record so disabling the app or revoking
	// remote.service:use takes effect immediately without waiting for cache TTL.
	if fresh, err := s.cfg.Plugins.GetPlugin(ctx, rec.ID); err == nil {
		rec = fresh
	}
	if !rec.Enabled || !rec.ApprovedByOperator {
		return plugingo.ProviderResponse{}, ErrDisabled
	}
	if rec.Publisher != plugin.OfficialPublisher {
		return plugingo.ProviderResponse{}, ErrOfficialOnly
	}
	if !slices.Contains(rec.ApprovedScopes, contracts.ScopeRemoteService) {
		s.stat(rec.ID, decl.ID, statOutcome{err: true, blocked: true, code: CodeUnauthorized})
		return plugingo.ProviderResponse{}, ErrUnauthorized
	}
	denyPublic := false
	if in.MailboxID > 0 {
		hasConsent, err := s.hasCloudConsent(ctx, in.MailboxID, rec.ID)
		if err != nil {
			return plugingo.ProviderResponse{}, fmt.Errorf("remote: check cloud consent: %w", err)
		}
		if decl.Locality == plugingo.RemoteLocalityCloud && !hasConsent {
			s.stat(rec.ID, decl.ID, statOutcome{err: true, blocked: true, code: CodeConsentRequired})
			s.audit(ctx, 0, "plugin.remote.consent_denied", rec.ID, map[string]any{
				"service_id": decl.ID, "locality": decl.Locality, "data_classes": decl.DataClasses, "contract": in.Contract,
			})
			return plugingo.ProviderResponse{}, ErrConsentRequired
		}
		// Even when locality is "local" (or omitted) or an AI task resolved as
		// "local", block public/cloud destinations at dial time unless the
		// member has granted cloud consent.
		denyPublic = !hasConsent
	}
	timeout := contracts.ProviderTimeout(in.Contract)
	if decl.TimeoutMS > 0 {
		timeout = time.Duration(decl.TimeoutMS) * time.Millisecond
	}
	reqBody := plugingo.RemoteRequest{
		Version: 1, AppID: rec.ID, ServiceID: decl.ID, Contract: in.Contract, ID: in.ID,
		Operation: in.Operation, RequestID: in.RequestID, MailboxID: in.MailboxID, Payload: in.Payload,
	}
	raw, err := s.roundTrip(ctx, rec, decl, plugingo.RemoteProviderPath, reqBody, timeout, denyPublic)
	if err != nil {
		if errors.Is(err, ErrConsentRequired) {
			s.audit(ctx, 0, "plugin.remote.consent_denied", rec.ID, map[string]any{
				"service_id": decl.ID, "locality": decl.Locality, "data_classes": decl.DataClasses, "contract": in.Contract,
			})
		}
		return plugingo.ProviderResponse{}, err
	}
	var out plugingo.ProviderResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		s.stat(rec.ID, decl.ID, statOutcome{err: true, code: CodeBadResponse})
		return plugingo.ProviderResponse{}, ErrBadResponse
	}
	// 远程服务返回的错误码 / 消息键不可信：只接受安全字符，否则替换为通用码。
	if out.Error != "" && !safeCodePattern.MatchString(out.Error) {
		out.Error = "REMOTE_ERROR"
	}
	if out.MessageKey != "" && !safeCodePattern.MatchString(out.MessageKey) {
		out.MessageKey = ""
	}
	return out, nil
}

type statOutcome struct {
	ok, err, blocked, timeout, breaker bool
	code                               string
	ms                                 int
}

// roundTrip 完成限流 → 熔断 → 签名 → 出站 → 统计，返回响应体。
func (s *Service) roundTrip(ctx context.Context, rec plugin.PluginRecord, decl plugingo.RemoteServiceDecl, path string,
	body any, timeout time.Duration, denyPublic bool) ([]byte, error) {
	st, _, err := s.cfg.Store.GetService(ctx, rec.ID, decl.ID)
	if err != nil {
		return nil, fmt.Errorf("remote: load service state: %w", err)
	}
	return s.roundTripWithState(ctx, rec, decl, path, body, timeout, st, denyPublic)
}

func (s *Service) roundTripWithState(ctx context.Context, rec plugin.PluginRecord, decl plugingo.RemoteServiceDecl, path string,
	body any, timeout time.Duration, st ServiceState, denyPublic bool) ([]byte, error) {
	var mailboxID int64
	var requestID string
	if rb, ok := body.(plugingo.RemoteRequest); ok {
		mailboxID, requestID = rb.MailboxID, rb.RequestID
	}
	if !contracts.IsSupportedRemoteProtocol(decl.Protocol) {
		return nil, ErrUnsupported
	}
	if !st.Enabled {
		return nil, ErrDisabled
	}
	endpoint := effectiveEndpoint(decl, st)
	if endpoint == "" {
		return nil, ErrNotConfigured
	}
	ep, err := remotehttp.ParseEndpoint(endpoint)
	if err != nil {
		return nil, ErrNotConfigured
	}
	pol, err := s.policyFor(ctx, rec.ID)
	if err != nil {
		return nil, fmt.Errorf("remote: load allowlist: %w", err)
	}
	pol.DenyPublic = denyPublic

	key := serviceKey(rec.ID, decl.ID)
	br := s.breakerFor(key)
	if !br.Allow() {
		s.stat(rec.ID, decl.ID, statOutcome{err: true, breaker: true, code: CodeBreakerOpen})
		return nil, ErrBreakerOpen
	}
	sem := s.semFor(key, decl.MaxConcurrency)
	select {
	case sem <- struct{}{}:
		defer func() { <-sem }()
	case <-time.After(busyWait):
		br.Forget()
		s.stat(rec.ID, decl.ID, statOutcome{err: true, code: CodeBusy})
		return nil, ErrBusy
	case <-ctx.Done():
		br.Forget()
		return nil, ctx.Err()
	}

	// 回调凭据与请求体。
	if rb, ok := body.(plugingo.RemoteRequest); ok && s.cfg.CallbackURL != "" && s.cfg.Tokens != nil {
		now := s.cfg.Now()
		tok, terr := s.cfg.Tokens.Sign(TokenClaims{
			PluginID: rec.ID, ServiceID: decl.ID, Kind: TokenKindCall, Epoch: st.CredentialEpoch,
			MailboxID: mailboxID, RequestID: requestID, ExpiresAt: now.Add(timeout + 30*time.Second).Unix(),
		}, now)
		if terr == nil {
			rb.Callback = &plugingo.RemoteCallback{URL: s.cfg.CallbackURL, Token: tok, ExpiresAt: now.Add(timeout + 30*time.Second).Unix()}
			body = rb
		}
	}
	payload, err := json.Marshal(body)
	if err != nil {
		br.Forget()
		return nil, err
	}
	if len(payload) > maxRemoteRequest {
		br.Forget()
		return nil, remotehttp.ErrRequestTooLarge
	}
	keyID, priv, err := s.cfg.Keys.ActiveSigner(ctx, rec.ID)
	if err != nil {
		br.Forget()
		return nil, fmt.Errorf("%w: %w", ErrNoActiveKey, err)
	}
	target := ep.BasePath + path
	hdr, err := remotesig.Sign(priv, remotesig.SignInput{
		Method: http.MethodPost, Target: target, AppID: rec.ID, KeyID: keyID, Timestamp: s.cfg.Now(), Body: payload,
	})
	if err != nil {
		br.Forget()
		return nil, err
	}
	hdr.Set("Content-Type", "application/json")
	hdr.Set("Accept", "application/json")
	hdr.Set("User-Agent", "urMail-remote/1")

	url, _ := ep.Join(path)
	started := s.cfg.Now()
	resp, err := s.cfg.Client.Do(ctx, pol, remotehttp.Request{
		Method: http.MethodPost, URL: url, Header: hdr, Body: payload,
		Timeout: timeout, MaxResponseBytes: maxRemoteResponse, MaxRequestBytes: maxRemoteRequest,
	})
	ms := int(s.cfg.Now().Sub(started) / time.Millisecond)
	if err != nil {
		return nil, s.finishError(ctx, br, rec.ID, decl.ID, err, ms)
	}
	if resp.Status != http.StatusOK {
		br.Failure()
		s.stat(rec.ID, decl.ID, statOutcome{err: true, code: fmt.Sprintf("HTTP_%d", resp.Status), ms: ms})
		return nil, fmt.Errorf("%w: upstream status %d", errUpstream, resp.Status)
	}
	br.Success()
	s.stat(rec.ID, decl.ID, statOutcome{ok: true, ms: ms})
	return resp.Body, nil
}

var errUpstream = errors.New("remote: upstream error")

func (s *Service) finishError(ctx context.Context, br *breaker.Breaker, pluginID, serviceID string, err error, ms int) error {
	switch {
	case errors.Is(err, remotehttp.ErrBlocked):
		// 被出站策略拒绝是配置 / 攻击问题，不代表远程服务不健康，不计入熔断。
		br.Forget()
		var be *remotehttp.BlockedError
		code := CodeBlocked
		if errors.As(err, &be) {
			if be.Reason == remotehttp.ReasonCloudConsentRequired {
				s.stat(pluginID, serviceID, statOutcome{err: true, blocked: true, code: CodeConsentRequired, ms: ms})
				return ErrConsentRequired
			}
			code = "BLOCKED_" + strings.ToUpper(be.Reason)
		}
		s.stat(pluginID, serviceID, statOutcome{err: true, blocked: true, code: code, ms: ms})
		return ErrBlocked
	case errors.Is(err, remotehttp.ErrResponseTooLarge):
		br.Failure()
		s.stat(pluginID, serviceID, statOutcome{err: true, code: CodeTooLarge, ms: ms})
		return fmt.Errorf("%w: response too large", ErrBadResponse)
	case errors.Is(err, remotehttp.ErrRedirect):
		br.Failure()
		s.stat(pluginID, serviceID, statOutcome{err: true, code: "REDIRECT", ms: ms})
		return fmt.Errorf("%w: redirect refused", errUpstream)
	case errors.Is(err, remotehttp.ErrInvalidEndpoint):
		br.Forget()
		return ErrNotConfigured
	case errors.Is(err, context.Canceled) && ctx.Err() != nil:
		br.Forget() // 调用方取消，与远程健康无关
		return err
	case errors.Is(err, context.DeadlineExceeded):
		br.Failure()
		s.stat(pluginID, serviceID, statOutcome{err: true, timeout: true, code: CodeTimeout, ms: ms})
		return fmt.Errorf("%w: timeout", errUpstream)
	default:
		br.Failure()
		s.stat(pluginID, serviceID, statOutcome{err: true, code: CodeUpstream, ms: ms})
		return fmt.Errorf("%w: %s", errUpstream, "request failed")
	}
}

func (s *Service) stat(pluginID, serviceID string, o statOutcome) {
	select {
	case s.statSlots <- struct{}{}:
	default:
		return // 统计是尽力而为：写入队列满时丢弃，不拖慢调用
	}
	go func() {
		defer func() { <-s.statSlots }()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := s.cfg.Store.AddStat(ctx, StatDelta{
			PluginID: pluginID, ServiceID: serviceID, Bucket: s.cfg.Now(),
			OK: o.ok, Err: o.err, Blocked: o.blocked, Timeout: o.timeout, Breaker: o.breaker,
			DurationMS: o.ms, ErrorCode: o.code,
		}); err != nil {
			slog.Warn("remote: record call stats failed", "plugin_id", pluginID, "service_id", serviceID, "err", err)
		}
	}()
}

// ---- 令牌 ----

// VerifyToken 验证回调令牌并复核服务 / 凭据的当前状态（撤销立即生效）。
func (s *Service) VerifyToken(ctx context.Context, token string) (TokenClaims, error) {
	if s.cfg.Tokens == nil {
		return TokenClaims{}, ErrTokenInvalid
	}
	c, err := s.cfg.Tokens.Parse(token, s.cfg.Now())
	if err != nil {
		return TokenClaims{}, ErrTokenInvalid
	}
	st, _, err := s.cfg.Store.GetService(ctx, c.PluginID, c.ServiceID)
	if err != nil {
		return TokenClaims{}, err
	}
	if !st.Enabled || st.CredentialEpoch != c.Epoch {
		return TokenClaims{}, ErrTokenInvalid
	}
	if c.Kind == TokenKindCred {
		cred, err := s.cfg.Store.GetCredential(ctx, c.CredID)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return TokenClaims{}, ErrTokenInvalid
			}
			return TokenClaims{}, err
		}
		if cred.RevokedAt != nil || !s.cfg.Now().Before(cred.ExpiresAt) || cred.PluginID != c.PluginID || cred.ServiceID != c.ServiceID {
			return TokenClaims{}, ErrTokenInvalid
		}
		go s.cfg.Store.TouchCredential(context.WithoutCancel(ctx), c.CredID)
	}
	return c, nil
}

// IssuedCredential 是新建 / 轮换凭据的结果；Secret 只此一次可见。
type IssuedCredential struct {
	Credential
	Secret string `json:"secret"`
}

// 凭据有效期上限与默认值。
const (
	DefaultCredentialTTL = 90 * 24 * time.Hour
	MaxCredentialTTL     = 365 * 24 * time.Hour
)

// CreateCredential 为服务创建回调凭据。scopes 必须显式给出且是应用已批准 scope 的非空子集：
// 空集合在令牌侧等价于「应用当前及以后被批准的全部 scope」，会让凭据权限随后续批准悄悄放大，因此拒绝创建。
// （2.10 之前创建的空 scope 旧凭据仍按「全部已批准 scope」解释，可撤销 / 轮换后改用显式 scope。）
func (s *Service) CreateCredential(ctx context.Context, pluginID, serviceID, label string, scopes []string, ttl time.Duration, by int64) (IssuedCredential, error) {
	rec, decl, err := s.declaredService(ctx, pluginID, serviceID)
	if err != nil {
		return IssuedCredential{}, err
	}
	_ = decl
	if len(scopes) == 0 {
		return IssuedCredential{}, fmt.Errorf("%w: at least one explicit scope is required", ErrInvalid)
	}
	for _, sc := range scopes {
		if !slices.Contains(rec.ApprovedScopes, sc) {
			return IssuedCredential{}, fmt.Errorf("%w: scope %q is not approved for the application", ErrInvalid, sc)
		}
	}
	if ttl <= 0 {
		ttl = DefaultCredentialTTL
	}
	if ttl > MaxCredentialTTL {
		ttl = MaxCredentialTTL
	}
	var idb [8]byte
	var sb [32]byte
	if _, err := rand.Read(idb[:]); err != nil {
		return IssuedCredential{}, err
	}
	if _, err := rand.Read(sb[:]); err != nil {
		return IssuedCredential{}, err
	}
	now := s.cfg.Now()
	cred := Credential{
		CredID: "rc_" + hex.EncodeToString(idb[:]), PluginID: pluginID, ServiceID: serviceID, Label: label,
		Scopes: slices.Clone(scopes), ExpiresAt: now.Add(ttl), CreatedAt: now,
	}
	if cred.Scopes == nil {
		cred.Scopes = []string{}
	}
	secret := "rs_" + hex.EncodeToString(sb[:])
	if err := s.cfg.Store.CreateCredential(ctx, cred, HashSecret(secret), by); err != nil {
		return IssuedCredential{}, err
	}
	s.audit(ctx, by, "plugin.remote.credential_create", pluginID, map[string]any{
		"service_id": serviceID, "cred_id": cred.CredID, "scopes": cred.Scopes, "expires_at": cred.ExpiresAt.UTC().Format(time.RFC3339),
	})
	return IssuedCredential{Credential: cred, Secret: secret}, nil
}

// RevokeCredential 撤销单个凭据：其已签发的令牌下一次使用即失效。
func (s *Service) RevokeCredential(ctx context.Context, pluginID, credID string, by int64) error {
	ok, err := s.cfg.Store.RevokeCredential(ctx, pluginID, credID)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotFound
	}
	s.audit(ctx, by, "plugin.remote.credential_revoke", pluginID, map[string]any{"cred_id": credID})
	return nil
}

// RevokeAllCredentials 撤销服务全部凭据并递增代数：所有回调令牌（含核心自动附带的 call 令牌）立即失效。
func (s *Service) RevokeAllCredentials(ctx context.Context, pluginID, serviceID string, by int64) (int, error) {
	if _, _, err := s.declaredService(ctx, pluginID, serviceID); err != nil {
		return 0, err
	}
	n, err := s.cfg.Store.RevokeServiceCredentials(ctx, pluginID, serviceID)
	if err != nil {
		return 0, err
	}
	epoch, err := s.cfg.Store.BumpEpoch(ctx, pluginID, serviceID, by)
	if err != nil {
		return 0, err
	}
	s.audit(ctx, by, "plugin.remote.credentials_revoke_all", pluginID, map[string]any{
		"service_id": serviceID, "revoked": n, "credential_epoch": epoch,
	})
	return int(n), nil
}

// ExchangeCredential 用凭据 ID + secret 换取 ≤15 分钟的访问令牌。失败按凭据 ID 限流，
// 且不区分「凭据不存在 / secret 错误 / 已撤销 / 已过期」。
func (s *Service) ExchangeCredential(ctx context.Context, credID, secret string) (token string, expiresIn time.Duration, err error) {
	if ok, _ := s.credFails.Peek(credID); !ok {
		return "", 0, ErrRateLimited
	}
	fail := func() (string, time.Duration, error) {
		s.credFails.Hit(credID)
		return "", 0, ErrTokenInvalid
	}
	if s.cfg.Tokens == nil || len(credID) != 19 || !strings.HasPrefix(credID, "rc_") || !strings.HasPrefix(secret, "rs_") || len(secret) > 128 {
		return fail()
	}
	cred, err := s.cfg.Store.GetCredential(ctx, credID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return fail()
		}
		return "", 0, err
	}
	now := s.cfg.Now()
	if subtle.ConstantTimeCompare([]byte(cred.secretHash), []byte(HashSecret(secret))) != 1 || cred.RevokedAt != nil || !now.Before(cred.ExpiresAt) {
		return fail()
	}
	st, _, err := s.cfg.Store.GetService(ctx, cred.PluginID, cred.ServiceID)
	if err != nil {
		return "", 0, err
	}
	if !st.Enabled {
		return fail()
	}
	exp := now.Add(MaxCredTokenTTL)
	if cred.ExpiresAt.Before(exp) {
		exp = cred.ExpiresAt
	}
	tok, err := s.cfg.Tokens.Sign(TokenClaims{
		PluginID: cred.PluginID, ServiceID: cred.ServiceID, Kind: TokenKindCred, CredID: cred.CredID,
		Epoch: st.CredentialEpoch, Scopes: cred.Scopes, ExpiresAt: exp.Unix(),
	}, now)
	if err != nil {
		return "", 0, err
	}
	return tok, exp.Sub(now), nil
}
