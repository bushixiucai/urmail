package gateway

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/bushixiucai/urmail/internal/platform/principal"
	"github.com/bushixiucai/urmail/internal/platform/problem"
	"github.com/bushixiucai/urmail/internal/platform/ratelimit"
	"github.com/bushixiucai/urmail/internal/services/compliance/grants"
	"github.com/bushixiucai/urmail/internal/services/identity/apikey"
	"github.com/bushixiucai/urmail/internal/services/identity/oauth"
	"github.com/bushixiucai/urmail/internal/services/identity/pat"
	"github.com/bushixiucai/urmail/internal/services/identity/sso"
	"github.com/bushixiucai/urmail/internal/services/integration/marketplace"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/integration/webhook"
	"github.com/bushixiucai/urmail/internal/services/mailbox/external"
	"github.com/bushixiucai/urmail/internal/services/mailbox/openmail"
	"github.com/bushixiucai/urmail/internal/services/mailbox/profile"
	"github.com/bushixiucai/urmail/internal/services/messaging/send"
	opsopenapi "github.com/bushixiucai/urmail/internal/services/ops/openapi"
	"github.com/bushixiucai/urmail/internal/services/provisioning/admin"
)

// IdempotencyBackend persists or caches idempotent POST responses.
type IdempotencyBackend interface {
	Get(ctx context.Context, key string) (status int, body []byte, ok bool)
	Put(ctx context.Context, key string, tenantID int64, status int, body []byte)
}

// PluginAuditor records append-only plugin lifecycle audit entries.
type PluginAuditor interface {
	LogPluginAction(ctx context.Context, actorUserID, tenantID int64, action, pluginID, digest, authMethod, detail string)
}

// OpenAPIDeps holds the domain services mounted under /api/open/v1.
type OpenAPIDeps struct {
	APIKeys              *apikey.Service
	PATs                 *pat.Service
	OAuth                *oauth.Service
	Admin                *admin.Service
	SSO                  *sso.Service
	Send                 *send.Service
	OpenMail             *openmail.Service
	Profiles             *profile.Service
	ExternalOAuth        *external.BYOOAuthManager
	Grants               *grants.Service
	Webhooks             *webhook.Dispatcher
	Plugins              *plugin.Service
	Marketplace          *marketplace.Service
	Ops                  *opsopenapi.Service
	RateLimiter          *ratelimit.DualLimiter
	SessionResolver      func(ctx context.Context, r *http.Request) (*principal.Principal, error)
	StepUpVerifier       func(ctx context.Context, r *http.Request, stepUpToken string) (authMethod string, err error)
	PluginAuditor        PluginAuditor
	CosignVerifier       plugin.CosignVerifier
	AgentExecutor        plugin.AgentPluginExecutor
	PluginConfigCipher   sso.ConfigCipher
	PluginInternalSecret string
	PluginBaseURL        string
	TelegramHTTPClient   *http.Client
	IdempotencyStore     IdempotencyBackend
}

const (
	maxIdempotencyEntries = 10000
	idempotencyTTL        = 24 * time.Hour
)

type idempotencyEntry struct {
	status    int
	body      []byte
	createdAt time.Time
}

type idempotencyStore struct {
	mu      sync.Mutex
	entries map[string]idempotencyEntry
}

func newIdempotencyStore() *idempotencyStore {
	return &idempotencyStore{entries: make(map[string]idempotencyEntry)}
}

func (s *idempotencyStore) Get(_ context.Context, key string) (int, []byte, bool) {
	now := time.Now().UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.entries[key]
	if !ok {
		return 0, nil, false
	}
	if now.Sub(entry.createdAt) >= idempotencyTTL {
		delete(s.entries, key)
		return 0, nil, false
	}
	return entry.status, entry.body, true
}

func (s *idempotencyStore) Put(_ context.Context, key string, _ int64, status int, body []byte) {
	now := time.Now().UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.entries) >= maxIdempotencyEntries {
		for k, v := range s.entries {
			if now.Sub(v.createdAt) >= idempotencyTTL {
				delete(s.entries, k)
			}
		}
		if len(s.entries) >= maxIdempotencyEntries {
			for k := range s.entries {
				delete(s.entries, k)
				break
			}
		}
	}
	s.entries[key] = idempotencyEntry{
		status:    status,
		body:      append([]byte(nil), body...),
		createdAt: now,
	}
}

type responseCaptureWriter struct {
	gin.ResponseWriter
	buf    bytes.Buffer
	status int
}

func (w *responseCaptureWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *responseCaptureWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	w.buf.Write(b)
	return w.ResponseWriter.Write(b)
}

func (s *Service) registerOpenAPI(openV1 *gin.RouterGroup, deps *OpenAPIDeps) {
	// Public OAuth 2.1 endpoints (token exchange, dynamic client registration, revoke).
	if deps.OAuth != nil {
		oauthPub := openV1.Group("/oauth")
		oauthPub.POST("/register", func(c *gin.Context) {
			var req oauth.DynamicClientRegistrationRequest
			if err := c.ShouldBindJSON(&req); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			resp, err := deps.OAuth.RegisterDynamicClient(c.Request.Context(), req)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusCreated, resp)
		})
		oauthPub.POST("/token", func(c *gin.Context) {
			var req struct {
				GrantType    string   `json:"grant_type" form:"grant_type"`
				Code         string   `json:"code" form:"code"`
				RedirectURI  string   `json:"redirect_uri" form:"redirect_uri"`
				ClientID     string   `json:"client_id" form:"client_id"`
				ClientSecret string   `json:"client_secret" form:"client_secret"`
				CodeVerifier string   `json:"code_verifier" form:"code_verifier"`
				RefreshToken string   `json:"refresh_token" form:"refresh_token"`
				DeviceCode   string   `json:"device_code" form:"device_code"`
				DeviceID     string   `json:"device_id" form:"device_id"`
				TenantID     int64    `json:"tenant_id" form:"tenant_id"`
				Scopes       []string `json:"scopes"`
			}
			if err := c.ShouldBind(&req); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			var (
				pair *oauth.TokenPair
				err  error
			)
			switch req.GrantType {
			case "authorization_code":
				pair, err = deps.OAuth.ExchangeAuthorizationCode(c.Request.Context(), oauth.AuthorizationCodeTokenRequest{
					ClientID:     req.ClientID,
					Code:         req.Code,
					RedirectURI:  req.RedirectURI,
					CodeVerifier: req.CodeVerifier,
				})
			case "client_credentials":
				pair, err = deps.OAuth.ClientCredentials(c.Request.Context(), oauth.ClientCredentialsRequest{
					ClientID:     req.ClientID,
					ClientSecret: req.ClientSecret,
					TenantID:     req.TenantID,
					Scopes:       req.Scopes,
				})
			case "refresh_token":
				pair, err = deps.OAuth.RefreshToken(c.Request.Context(), oauth.RefreshTokenRequest{
					ClientID:     req.ClientID,
					RefreshToken: req.RefreshToken,
				})
			case oauth.GrantDeviceCode:
				pair, err = deps.OAuth.PollDeviceToken(c.Request.Context(), oauth.DeviceTokenRequest{
					ClientID:     req.ClientID,
					ClientSecret: req.ClientSecret,
					DeviceCode:   req.DeviceCode,
					DeviceID:     req.DeviceID,
				})
			default:
				problem.Write(c, problem.BadRequest("UNSUPPORTED_GRANT_TYPE", "Bad Request", "unsupported grant_type"))
				return
			}
			if err != nil {
				switch {
				case errors.Is(err, oauth.ErrAuthorizationPending),
					errors.Is(err, oauth.ErrSlowDown),
					errors.Is(err, oauth.ErrAccessDenied),
					errors.Is(err, oauth.ErrExpiredToken):
					c.JSON(http.StatusBadRequest, gin.H{
						"error":             err.Error(),
						"error_description": err.Error(),
					})
					return
				}
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, pair)
		})
		oauthPub.POST("/revoke", func(c *gin.Context) {
			var req struct {
				Token string `json:"token"`
			}
			if err := c.ShouldBindJSON(&req); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			if err := deps.OAuth.RevokeToken(c.Request.Context(), req.Token); err != nil {
				writeDomainError(c, err)
				return
			}
			c.Status(http.StatusNoContent)
		})
		oauthPub.POST("/device/code", func(c *gin.Context) {
			if deps.OAuth != nil {
				var req struct {
					ClientID string   `json:"client_id" form:"client_id"`
					Scope    string   `json:"scope" form:"scope"`
					Scopes   []string `json:"scopes"`
					SubType  string   `json:"sub_type" form:"sub_type"`
					DeviceID string   `json:"device_id" form:"device_id"`
				}
				if err := c.ShouldBind(&req); err != nil {
					problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
					return
				}
				scopes := req.Scopes
				if len(scopes) == 0 && strings.TrimSpace(req.Scope) != "" {
					scopes = strings.Fields(req.Scope)
				}
				verificationURI := "/oauth/device"
				if s.oauthBrowser != nil {
					verificationURI = s.oauthBrowser.resolveIssuer(c) + "/oauth/device"
				}
				resp, err := deps.OAuth.StartDeviceAuthorization(c.Request.Context(), oauth.DeviceAuthorizationRequest{
					ClientID:        strings.TrimSpace(req.ClientID),
					Scopes:          scopes,
					SubType:         strings.TrimSpace(req.SubType),
					DeviceID:        strings.TrimSpace(req.DeviceID),
					VerificationURI: verificationURI,
				})
				if err != nil {
					writeDomainError(c, err)
					return
				}
				c.JSON(http.StatusOK, resp)
				return
			}
			if s.oauthBrowser != nil {
				s.oauthBrowser.HandleDeviceCode(c)
				return
			}
			problem.Write(c, problem.New(http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Service Unavailable", "device flow unavailable"))
		})
	}

	authed := openV1.Group("")
	authed.Use(s.authenticateOpenAPI(deps))
	if deps.RateLimiter != nil {
		authed.Use(deps.RateLimiter.GinMiddleware(func(c *gin.Context) (string, string) {
			p, _ := principal.FromContext(c.Request.Context())
			cred := p.JTI
			if cred == "" {
				cred = p.AuthType + ":" + strconv.FormatInt(p.UserID, 10)
			}
			tenant := strconv.FormatInt(p.TenantID, 10)
			return cred, tenant
		}))
	}
	var idemBackend IdempotencyBackend = newIdempotencyStore()
	if deps.IdempotencyStore != nil {
		idemBackend = deps.IdempotencyStore
	}
	authed.Use(idempotencyMiddleware(idemBackend))

	// Provisioning & Admin routes.
	if deps.Admin != nil {
		authed.GET("/domains", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			tenantID := p.TenantID
			if raw := strings.TrimSpace(c.Query("tenant_id")); raw != "" {
				if parsed, err := strconv.ParseInt(raw, 10, 64); err == nil && parsed > 0 {
					tenantID = parsed
				}
			}
			limit, _ := strconv.Atoi(c.Query("limit"))
			res, err := deps.Admin.ListDomains(c.Request.Context(), p, tenantID, admin.PageRequest{
				Cursor: c.Query("cursor"),
				Limit:  limit,
			})
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, res)
		})
		authed.POST("/domains", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			var in admin.CreateDomainInput
			if err := c.ShouldBindJSON(&in); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			d, err := deps.Admin.CreateDomain(c.Request.Context(), p, in)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusCreated, d)
		})
		authed.GET("/mailboxes", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			tenantID := p.TenantID
			if raw := strings.TrimSpace(c.Query("tenant_id")); raw != "" {
				if parsed, err := strconv.ParseInt(raw, 10, 64); err == nil && parsed > 0 {
					tenantID = parsed
				}
			}
			limit, _ := strconv.Atoi(c.Query("limit"))
			res, err := deps.Admin.ListMailboxes(c.Request.Context(), p, tenantID, admin.PageRequest{
				Cursor: c.Query("cursor"),
				Limit:  limit,
			})
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, res)
		})
		authed.POST("/mailboxes", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			var in admin.CreateMailboxInput
			if err := c.ShouldBindJSON(&in); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			m, err := deps.Admin.CreateMailbox(c.Request.Context(), p, in)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusCreated, m)
		})
		authed.GET("/aliases", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			tenantID := p.TenantID
			if raw := strings.TrimSpace(c.Query("tenant_id")); raw != "" {
				if parsed, err := strconv.ParseInt(raw, 10, 64); err == nil && parsed > 0 {
					tenantID = parsed
				}
			}
			limit, _ := strconv.Atoi(c.Query("limit"))
			res, err := deps.Admin.ListAliases(c.Request.Context(), p, tenantID, admin.PageRequest{
				Cursor: c.Query("cursor"),
				Limit:  limit,
			})
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, res)
		})
		authed.POST("/aliases", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			var in admin.CreateAliasInput
			if err := c.ShouldBindJSON(&in); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			a, err := deps.Admin.CreateAlias(c.Request.Context(), p, in)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusCreated, a)
		})
		authed.POST("/directory/sync", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			var in admin.SyncDirectoryInput
			if err := c.ShouldBindJSON(&in); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			res, err := deps.Admin.SyncDirectory(c.Request.Context(), p, in)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, res)
		})
	}

	// Messaging Send route.
	if deps.Send != nil {
		authed.POST("/messages/send", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			var req send.Request
			if err := c.ShouldBindJSON(&req); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			res, err := deps.Send.Send(c.Request.Context(), p, req)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusAccepted, res)
		})
	}

	// OpenMail routes (PAT / OAuth / Compliance-granted Admin).
	if deps.OpenMail != nil {
		authed.GET("/mailboxes/:mailbox_id/folders", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			mbID, ok := parseIDParam(c, "mailbox_id")
			if !ok {
				return
			}
			folders, err := deps.OpenMail.ListFolders(c.Request.Context(), p, mbID)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"folders": folders})
		})
		authed.GET("/mailboxes/:mailbox_id/messages/:message_id", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			mbID, ok := parseIDParam(c, "mailbox_id")
			if !ok {
				return
			}
			msgID, ok := parseIDParam(c, "message_id")
			if !ok {
				return
			}
			msg, err := deps.OpenMail.GetMessage(c.Request.Context(), p, mbID, msgID)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, msg)
		})
	}

	// Compliance read grants.
	if deps.Grants != nil {
		authed.POST("/compliance/grants", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || (!p.HasScope("compliance:write") && !p.HasScope("compliance:read")) {
				writeForbidden(c)
				return
			}
			var req grants.RequestAndApproveParams
			if err := c.ShouldBindJSON(&req); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			req.TenantID = effectiveTenantID(p)
			req.ApprovedByUserID = p.UserID
			req.GrantedToUserID = p.UserID
			g, err := deps.Grants.RequestAndApprove(c.Request.Context(), req)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusCreated, g)
		})
	}

	// API Keys & PATs management.
	if deps.APIKeys != nil {
		authed.GET("/api-keys", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("api_keys:read") {
				writeForbidden(c)
				return
			}
			var tid *int64
			if p.Role != "platform_admin" {
				t := effectiveTenantID(p)
				tid = &t
			} else if raw := strings.TrimSpace(c.Query("tenant_id")); raw != "" {
				parsed, err := strconv.ParseInt(raw, 10, 64)
				if err != nil || parsed <= 0 {
					problem.Write(c, problem.BadRequest("INVALID_ID", "Bad Request", "invalid tenant_id"))
					return
				}
				tid = &parsed
			}
			items, err := deps.APIKeys.List(c.Request.Context(), tid)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"api_keys": mapAPIKeysJSON(items)})
		})
		authed.POST("/api-keys", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("api_keys:write") {
				writeForbidden(c)
				return
			}
			var req struct {
				Name          string   `json:"name"`
				ScopeLevel    string   `json:"scope_level"`
				TenantID      *int64   `json:"tenant_id"`
				Scopes        []string `json:"scopes"`
				IPAllowlist   []string `json:"ip_allowlist"`
				ExpiresAt     string   `json:"expires_at"`
				ExpiresInDays int      `json:"expires_in_days"`
			}
			if err := c.ShouldBindJSON(&req); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			for _, rawScope := range req.Scopes {
				s := strings.TrimSpace(rawScope)
				if s == "tenants:read" || s == "tenants:write" || !p.HasScope(s) {
					writeForbidden(c)
					return
				}
			}
			scopeLevel := apikey.ScopeLevel(strings.TrimSpace(req.ScopeLevel))
			tenantID := req.TenantID
			if p.Role != "platform_admin" {
				scopeLevel = apikey.ScopeLevelTenant
				t := effectiveTenantID(p)
				tenantID = &t
			} else {
				if scopeLevel == "" {
					if tenantID != nil && *tenantID > 0 {
						scopeLevel = apikey.ScopeLevelTenant
					} else {
						scopeLevel = apikey.ScopeLevelPlatform
					}
				}
				switch scopeLevel {
				case apikey.ScopeLevelPlatform:
					tenantID = nil
				case apikey.ScopeLevelTenant:
					if tenantID == nil || *tenantID <= 0 {
						t := effectiveTenantID(p)
						tenantID = &t
					}
				}
			}
			var allowlist []netip.Prefix
			for _, raw := range req.IPAllowlist {
				pfx, err := netip.ParsePrefix(strings.TrimSpace(raw))
				if err != nil {
					problem.Write(c, problem.BadRequest("INVALID_CIDR", "Bad Request", err.Error()))
					return
				}
				allowlist = append(allowlist, pfx)
			}
			expiresAt, err := parseExpiration(req.ExpiresAt, req.ExpiresInDays)
			if err != nil {
				problem.Write(c, problem.BadRequest("INVALID_EXPIRES_AT", "Bad Request", err.Error()))
				return
			}
			createdBy := p.UserID
			if createdBy <= 0 {
				createdBy = 1
			}
			res, err := deps.APIKeys.Create(c.Request.Context(), apikey.CreateParams{
				TenantID:        tenantID,
				CreatedByUserID: createdBy,
				Name:            req.Name,
				ScopeLevel:      scopeLevel,
				Scopes:          req.Scopes,
				IPAllowlist:     allowlist,
				ExpiresAt:       expiresAt,
			})
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusCreated, gin.H{
				"api_key": mapAPIKeyJSON(res.Key),
				"token":   res.Plaintext,
			})
		})
		authed.DELETE("/api-keys/:id", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("api_keys:write") {
				writeForbidden(c)
				return
			}
			id, ok := parseIDParam(c, "id")
			if !ok {
				return
			}
			var err error
			if p.Role == "platform_admin" {
				err = deps.APIKeys.Revoke(c.Request.Context(), id)
			} else {
				err = deps.APIKeys.RevokeForTenant(c.Request.Context(), effectiveTenantID(p), id)
			}
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.Status(http.StatusNoContent)
		})
	}

	if deps.PATs != nil {
		authed.GET("/pats", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !p.HasScope("pats:read") {
				writeForbidden(c)
				return
			}
			var tenantID int64
			switch p.Role {
			case "mailbox_user":
				if p.TenantID <= 0 || p.MailboxID <= 0 {
					writeForbidden(c)
					return
				}
				tenantID = p.TenantID
			case "admin":
				if p.TenantID <= 0 {
					writeForbidden(c)
					return
				}
				tenantID = p.TenantID
			case "platform_admin":
				tenantID = p.TenantID
				if raw := strings.TrimSpace(c.Query("tenant_id")); raw != "" {
					parsed, err := strconv.ParseInt(raw, 10, 64)
					if err != nil || parsed <= 0 {
						problem.Write(c, problem.BadRequest("INVALID_ID", "Bad Request", "invalid tenant_id"))
						return
					}
					tenantID = parsed
				}
			default:
				writeForbidden(c)
				return
			}
			items, err := deps.PATs.List(c.Request.Context(), tenantID)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			if p.Role == "mailbox_user" {
				filtered := make([]*pat.PAT, 0, len(items))
				for _, item := range items {
					if item != nil && item.MailboxID == p.MailboxID {
						filtered = append(filtered, item)
					}
				}
				items = filtered
			}
			c.JSON(http.StatusOK, gin.H{"pats": mapPATsJSON(items)})
		})
		authed.POST("/pats", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !p.HasScope("pats:write") {
				writeForbidden(c)
				return
			}
			if p.Role != "platform_admin" && p.Role != "admin" && p.Role != "mailbox_user" {
				writeForbidden(c)
				return
			}
			var req struct {
				TenantID      int64    `json:"tenant_id"`
				MailboxID     int64    `json:"mailbox_id"`
				Name          string   `json:"name"`
				Scopes        []string `json:"scopes"`
				ExpiresAt     string   `json:"expires_at"`
				ExpiresInDays int      `json:"expires_in_days"`
			}
			if err := c.ShouldBindJSON(&req); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			var tenantID, mailboxID, userID int64
			switch p.Role {
			case "mailbox_user":
				if p.TenantID <= 0 || p.MailboxID <= 0 {
					writeForbidden(c)
					return
				}
				tenantID = p.TenantID
				mailboxID = p.MailboxID
				userID = p.UserID
			case "admin":
				if p.TenantID <= 0 {
					writeForbidden(c)
					return
				}
				tenantID = p.TenantID
				mailboxID = p.MailboxID
				if mailboxID <= 0 {
					mailboxID = req.MailboxID
				}
				userID = p.UserID
			case "platform_admin":
				tenantID = p.TenantID
				if tenantID <= 0 {
					tenantID = req.TenantID
				}
				mailboxID = p.MailboxID
				if mailboxID <= 0 {
					mailboxID = req.MailboxID
				}
				userID = p.UserID
			}
			if userID <= 0 {
				userID = 1
			}
			expiresAt, err := parseExpiration(req.ExpiresAt, req.ExpiresInDays)
			if err != nil {
				problem.Write(c, problem.BadRequest("INVALID_EXPIRES_AT", "Bad Request", err.Error()))
				return
			}
			res, err := deps.PATs.Create(c.Request.Context(), pat.CreateParams{
				TenantID:  tenantID,
				MailboxID: mailboxID,
				UserID:    userID,
				Name:      req.Name,
				Scopes:    req.Scopes,
				ExpiresAt: expiresAt,
			})
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusCreated, gin.H{
				"pat":   mapPATJSON(res.Token),
				"token": res.Plaintext,
			})
		})
		authed.DELETE("/pats/:id", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !p.HasScope("pats:write") {
				writeForbidden(c)
				return
			}
			id, ok := parseIDParam(c, "id")
			if !ok {
				return
			}
			var err error
			switch p.Role {
			case "mailbox_user":
				if p.TenantID <= 0 || p.MailboxID <= 0 {
					writeForbidden(c)
					return
				}
				err = deps.PATs.RevokeForMailbox(c.Request.Context(), p.TenantID, p.MailboxID, id)
			case "admin":
				if p.TenantID <= 0 {
					writeForbidden(c)
					return
				}
				err = deps.PATs.RevokeForTenant(c.Request.Context(), p.TenantID, id)
			case "platform_admin":
				err = deps.PATs.Revoke(c.Request.Context(), id)
			default:
				writeForbidden(c)
				return
			}
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.Status(http.StatusNoContent)
		})
	}

	// Webhook endpoints & replay.
	if deps.Webhooks != nil {
		authed.GET("/webhooks", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			tenantID, ok := resolveAdminTenantID(c, p, "webhooks:read")
			if !ok {
				return
			}
			items, err := deps.Webhooks.ListEndpoints(c.Request.Context(), tenantID)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"webhooks": mapWebhooksJSON(items)})
		})
		authed.POST("/webhooks", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			tenantID, ok := resolveAdminTenantID(c, p, "webhooks:write")
			if !ok {
				return
			}
			var req struct {
				URL        string   `json:"url"`
				EventTypes []string `json:"event_types"`
			}
			if err := c.ShouldBindJSON(&req); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			secret := randomWebhookSecret()
			ep, err := deps.Webhooks.CreateEndpoint(c.Request.Context(), tenantID, req.URL, req.EventTypes, secret)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusCreated, gin.H{
				"endpoint": mapWebhookJSON(ep),
				"secret":   secret,
			})
		})
		authed.PATCH("/webhooks/:id", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			tenantID, ok := resolveAdminTenantID(c, p, "webhooks:write")
			if !ok {
				return
			}
			id, ok := parseIDParam(c, "id")
			if !ok {
				return
			}
			var req struct {
				Enabled *bool `json:"enabled"`
			}
			if err := c.ShouldBindJSON(&req); err != nil || req.Enabled == nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", "enabled boolean is required"))
				return
			}
			ep, err := deps.Webhooks.UpdateEndpointEnabled(c.Request.Context(), tenantID, id, *req.Enabled)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"endpoint": mapWebhookJSON(ep)})
		})
		authed.DELETE("/webhooks/:id", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			tenantID, ok := resolveAdminTenantID(c, p, "webhooks:write")
			if !ok {
				return
			}
			id, ok := parseIDParam(c, "id")
			if !ok {
				return
			}
			if err := deps.Webhooks.DeleteEndpoint(c.Request.Context(), tenantID, id); err != nil {
				writeDomainError(c, err)
				return
			}
			c.Status(http.StatusNoContent)
		})
		authed.POST("/webhooks/deliveries/:delivery_id/replay", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			tenantID, ok := resolveAdminTenantID(c, p, "webhooks:write")
			if !ok {
				return
			}
			delID, ok := parseIDParam(c, "delivery_id")
			if !ok {
				return
			}
			if err := deps.Webhooks.Replay(c.Request.Context(), tenantID, delID); err != nil {
				writeDomainError(c, err)
				return
			}
			c.Status(http.StatusAccepted)
		})
		authed.GET("/webhooks/:id/deliveries", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			tenantID, ok := resolveAdminTenantID(c, p, "webhooks:read")
			if !ok {
				return
			}
			endpointID, ok := parseIDParam(c, "id")
			if !ok {
				return
			}
			limit, _ := strconv.Atoi(c.Query("limit"))
			items, nextCursor, hasMore, err := deps.Webhooks.ListDeliveries(c.Request.Context(), tenantID, endpointID, c.Query("cursor"), limit)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			out := make([]gin.H, 0, len(items))
			for _, d := range items {
				out = append(out, gin.H{
					"id":              d.ID,
					"tenant_id":       d.TenantID,
					"endpoint_id":     d.EndpointID,
					"event_id":        d.EventID,
					"event_type":      d.EventType,
					"attempt":         d.Attempt,
					"status":          d.Status,
					"http_status":     d.HTTPStatus,
					"error":           d.Error,
					"next_retry_at":   d.NextRetryAt,
					"first_failed_at": d.FirstFailedAt,
					"created_at":      d.CreatedAt,
					"delivered_at":    d.DeliveredAt,
				})
			}
			c.JSON(http.StatusOK, gin.H{
				"items": out,
				"page_info": gin.H{
					"next_cursor": nextCursor,
					"has_more":    hasMore,
				},
			})
		})
	}

	// SSO metadata / LDAP sync.
	if deps.SSO != nil {
		authed.GET("/sso/providers", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			tenantID, ok := resolveAdminTenantID(c, p, "sso:read")
			if !ok {
				return
			}
			items, err := deps.SSO.ListProviders(c.Request.Context(), tenantID)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"providers": mapSSOProvidersJSON(items)})
		})
		authed.GET("/sso/saml/metadata", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			tenantID, ok := resolveAdminTenantID(c, p, "sso:read")
			if !ok {
				return
			}
			providerID, ok := parseIDQuery(c, "provider_id")
			if !ok {
				return
			}
			meta, err := deps.SSO.GenerateSPMetadata(c.Request.Context(), tenantID, providerID)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.Data(http.StatusOK, "application/samlmetadata+xml", []byte(meta))
		})
		authed.POST("/sso/providers", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			tenantID, ok := resolveAdminTenantID(c, p, "sso:write")
			if !ok {
				return
			}
			var req struct {
				Name     string          `json:"name"`
				Protocol sso.Protocol    `json:"protocol"`
				Enabled  *bool           `json:"enabled"`
				Config   json.RawMessage `json:"config"`
			}
			if err := c.ShouldBindJSON(&req); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			enabled := true
			if req.Enabled != nil {
				enabled = *req.Enabled
			}
			var cfg any = map[string]any{}
			if len(req.Config) > 0 {
				var parsed any
				if err := json.Unmarshal(req.Config, &parsed); err != nil {
					problem.Write(c, problem.BadRequest("INVALID_CONFIG", "Bad Request", err.Error()))
					return
				}
				cfg = parsed
			}
			prov, err := deps.SSO.RegisterProvider(c.Request.Context(), tenantID, req.Name, req.Protocol, enabled, cfg)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusCreated, gin.H{"provider": mapSSOProviderJSON(*prov)})
		})
		authed.PATCH("/sso/providers/:id", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			tenantID, ok := resolveAdminTenantID(c, p, "sso:write")
			if !ok {
				return
			}
			id, ok := parseIDParam(c, "id")
			if !ok {
				return
			}
			var req struct {
				Name    string          `json:"name"`
				Enabled *bool           `json:"enabled"`
				Config  json.RawMessage `json:"config"`
			}
			if err := c.ShouldBindJSON(&req); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			var cfg any
			if len(req.Config) > 0 {
				var parsed any
				if err := json.Unmarshal(req.Config, &parsed); err != nil {
					problem.Write(c, problem.BadRequest("INVALID_CONFIG", "Bad Request", err.Error()))
					return
				}
				cfg = parsed
			}
			prov, err := deps.SSO.UpdateProviderConfig(c.Request.Context(), tenantID, id, req.Name, req.Enabled, cfg)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"provider": mapSSOProviderJSON(*prov)})
		})
		authed.DELETE("/sso/providers/:id", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			tenantID, ok := resolveAdminTenantID(c, p, "sso:write")
			if !ok {
				return
			}
			id, ok := parseIDParam(c, "id")
			if !ok {
				return
			}
			if err := deps.SSO.DeleteProvider(c.Request.Context(), tenantID, id); err != nil {
				writeDomainError(c, err)
				return
			}
			c.Status(http.StatusNoContent)
		})
		authed.POST("/sso/providers/:id/sync", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			tenantID, ok := resolveAdminTenantID(c, p, "sso:write")
			if !ok {
				return
			}
			id, ok := parseIDParam(c, "id")
			if !ok {
				return
			}
			run, err := deps.SSO.SyncDirectory(c.Request.Context(), tenantID, id)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"run": run})
		})
		authed.GET("/sso/providers/:id/sync-runs", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			tenantID, ok := resolveAdminTenantID(c, p, "sso:read")
			if !ok {
				return
			}
			id, ok := parseIDParam(c, "id")
			if !ok {
				return
			}
			limit, _ := strconv.Atoi(c.Query("limit"))
			runs, err := deps.SSO.ListLDAPSyncRuns(c.Request.Context(), tenantID, id, limit)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"runs": runs})
		})
	}

	// OAuth 2.1 management (platform settings, client approval, user authorizations).
	if deps.OAuth != nil {
		authed.GET("/oauth/settings", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("oauth:read") {
				writeForbidden(c)
				return
			}
			cfg, err := deps.OAuth.GetSettings(c.Request.Context())
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, cfg)
		})
		authed.PATCH("/oauth/settings", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("oauth:write") {
				writeForbidden(c)
				return
			}
			var req struct {
				DynamicRegistrationEnabled bool `json:"dynamic_registration_enabled"`
				RequireOperatorApproval    bool `json:"require_operator_approval"`
			}
			if err := c.ShouldBindJSON(&req); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			cfg, err := deps.OAuth.UpdateSettings(c.Request.Context(), req.DynamicRegistrationEnabled, req.RequireOperatorApproval)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, cfg)
		})
		authed.GET("/oauth/clients", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("oauth:read") {
				writeForbidden(c)
				return
			}
			var tid *int64
			if p.Role != "platform_admin" {
				t := effectiveTenantID(p)
				tid = &t
			} else if raw := strings.TrimSpace(c.Query("tenant_id")); raw != "" {
				parsed, err := strconv.ParseInt(raw, 10, 64)
				if err != nil || parsed <= 0 {
					problem.Write(c, problem.BadRequest("INVALID_ID", "Bad Request", "invalid tenant_id"))
					return
				}
				tid = &parsed
			}
			clients, err := deps.OAuth.ListClients(c.Request.Context(), tid)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"clients": clients})
		})
		authed.PATCH("/oauth/clients/:client_id", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("oauth:write") {
				writeForbidden(c)
				return
			}
			clientID := strings.TrimSpace(c.Param("client_id"))
			var req struct {
				Approved bool `json:"approved"`
			}
			if err := c.ShouldBindJSON(&req); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			client, err := deps.OAuth.SetClientApproved(c.Request.Context(), clientID, req.Approved)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"client": client})
		})
		authed.DELETE("/oauth/clients/:client_id", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("oauth:write") {
				writeForbidden(c)
				return
			}
			clientID := strings.TrimSpace(c.Param("client_id"))
			if err := deps.OAuth.RevokeClient(c.Request.Context(), clientID); err != nil {
				writeDomainError(c, err)
				return
			}
			c.Status(http.StatusNoContent)
		})
		authed.POST("/oauth/authorize", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if p.TenantID <= 0 {
				writeForbidden(c)
				return
			}
			var req oauth.AuthorizeRequest
			if err := c.ShouldBindJSON(&req); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			req.TenantID = p.TenantID
			if strings.TrimSpace(req.SubType) == "" {
				if p.SubType != "" {
					req.SubType = p.SubType
				} else if isAdminRole(p) && p.UserID > 0 && p.MailboxID <= 0 {
					req.SubType = oauth.SubTypeAdmin
				} else {
					req.SubType = oauth.SubTypeMailbox
				}
			}
			if req.SubType == oauth.SubTypeAdmin {
				if !isAdminRole(p) || p.UserID <= 0 {
					writeForbidden(c)
					return
				}
				req.UserID = p.UserID
				req.MailboxID = 0
				req.AdminPermissions = p.Scopes
				req.IsSuperAdmin = p.IsSuperAdmin
				req.DomainScope = p.DomainScope
				req.AllowedDomainIDs = p.AllowedDomainIDs
			} else {
				if p.MailboxID <= 0 && p.AccountProfileID <= 0 {
					writeForbidden(c)
					return
				}
				req.MailboxID = p.MailboxID
				req.AccountProfileID = p.AccountProfileID
				req.UserID = 0
			}
			res, err := deps.OAuth.Authorize(c.Request.Context(), req)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, res)
		})
		authed.POST("/oauth/device/approve", func(c *gin.Context) {
			if deps.OAuth != nil {
				p, _ := principal.FromContext(c.Request.Context())
				var req struct {
					UserCode string `json:"user_code"`
					Approved *bool  `json:"approved"`
					Deny     bool   `json:"deny"`
					DeviceID string `json:"device_id"`
				}
				if err := c.ShouldBindJSON(&req); err != nil {
					problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
					return
				}
				userCode := strings.ToUpper(strings.TrimSpace(req.UserCode))
				if userCode == "" {
					problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", "user_code is required"))
					return
				}
				deny := req.Deny || (req.Approved != nil && !*req.Approved)
				subType := p.SubType
				if subType == "" {
					if p.MailboxID > 0 {
						subType = oauth.SubTypeMailbox
					} else {
						subType = oauth.SubTypeAdmin
					}
				}
				err := deps.OAuth.ApproveDeviceCode(c.Request.Context(), oauth.ApproveDeviceCodeRequest{
					UserCode:         userCode,
					TenantID:         effectiveTenantID(p),
					SubType:          subType,
					UserID:           p.UserID,
					MailboxID:        p.MailboxID,
					AccountProfileID: p.AccountProfileID,
					DeviceID:         strings.TrimSpace(req.DeviceID),
					IsSuperAdmin:     p.IsSuperAdmin,
					DomainScope:      p.DomainScope,
					AllowedDomainIDs: p.AllowedDomainIDs,
					AdminPermissions: p.Scopes,
					Deny:             deny,
				})
				if err != nil {
					writeDomainError(c, err)
					return
				}
				status := "approved"
				if deny {
					status = "denied"
				}
				c.JSON(http.StatusOK, gin.H{
					"status":    status,
					"user_code": userCode,
				})
				return
			}
			if s.oauthBrowser != nil {
				s.oauthBrowser.HandleDeviceApprove(c)
				return
			}
			problem.Write(c, problem.New(http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Service Unavailable", "device flow unavailable"))
		})
		authed.DELETE("/oauth/devices/:device_id", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if p.TenantID <= 0 {
				writeForbidden(c)
				return
			}
			deviceID := strings.TrimSpace(c.Param("device_id"))
			if deviceID == "" {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", "device_id is required"))
				return
			}
			revoked, err := deps.OAuth.RevokeDeviceTokens(c.Request.Context(), p.TenantID, deviceID)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"device_id": deviceID, "revoked": revoked})
		})
		authed.GET("/profile/linked-accounts", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			profileID := p.AccountProfileID
			if profileID <= 0 {
				profileID = p.MailboxID
			}
			if p.TenantID <= 0 || profileID <= 0 {
				writeForbidden(c)
				return
			}
			if deps.Profiles == nil {
				c.JSON(http.StatusOK, gin.H{"linked_accounts": []any{}})
				return
			}
			items, err := deps.Profiles.ListLinkedAccountsForProfile(c.Request.Context(), p, profileID)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"linked_accounts": items})
		})
		authed.POST("/profile/linked-accounts", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			profileID := p.AccountProfileID
			if profileID <= 0 {
				profileID = p.MailboxID
			}
			if p.TenantID <= 0 || profileID <= 0 {
				writeForbidden(c)
				return
			}
			if deps.Profiles == nil {
				problem.Write(c, problem.New(http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Service Unavailable", "profile service unavailable"))
				return
			}
			var req profile.LinkExternalAccountInput
			if err := c.ShouldBindJSON(&req); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			req.AccountProfileID = profileID
			acc, err := deps.Profiles.LinkExternalAccount(c.Request.Context(), p, req)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusCreated, gin.H{"linked_account": acc})
		})
		authed.GET("/admin/external-oauth-apps", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("oauth:read") {
				writeForbidden(c)
				return
			}
			if deps.ExternalOAuth == nil {
				c.JSON(http.StatusOK, gin.H{"apps": []any{}})
				return
			}
			apps, err := deps.ExternalOAuth.ListApps(c.Request.Context(), p.TenantID)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"apps": apps})
		})
		authed.PUT("/admin/external-oauth-apps", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("oauth:write") {
				writeForbidden(c)
				return
			}
			if deps.ExternalOAuth == nil {
				problem.Write(c, problem.New(http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Service Unavailable", "external oauth manager unavailable"))
				return
			}
			var req external.SaveOAuthAppRequest
			if err := c.ShouldBindJSON(&req); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			app, err := deps.ExternalOAuth.SaveApp(c.Request.Context(), p.TenantID, req)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"app": app})
		})
		authed.GET("/oauth/authorizations", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if p.TenantID <= 0 {
				writeForbidden(c)
				return
			}
			var mbPtr *int64
			if p.MailboxID > 0 {
				mb := p.MailboxID
				mbPtr = &mb
			}
			items, err := deps.OAuth.ListUserAuthorizations(c.Request.Context(), p.TenantID, p.UserID, mbPtr)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"authorizations": items})
		})
		authed.DELETE("/oauth/authorizations/:client_id", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if p.TenantID <= 0 {
				writeForbidden(c)
				return
			}
			clientID := strings.TrimSpace(c.Param("client_id"))
			if err := deps.OAuth.RevokeUserAuthorization(c.Request.Context(), p.TenantID, p.UserID, clientID); err != nil {
				writeDomainError(c, err)
				return
			}
			c.Status(http.StatusNoContent)
		})
	}

	// Plugins & Marketplace.
	if deps.Plugins != nil {
		authed.GET("/plugins", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("plugins:read") {
				writeForbidden(c)
				return
			}
			allPlugins, err := deps.Plugins.ListPlugins(c.Request.Context())
			if err != nil {
				writeDomainError(c, err)
				return
			}
			tenantID := effectiveTenantID(p)
			if p.Role == "platform_admin" {
				if raw := strings.TrimSpace(c.Query("tenant_id")); raw != "" {
					if parsed, parseErr := strconv.ParseInt(raw, 10, 64); parseErr == nil && parsed > 0 {
						tenantID = parsed
					}
				}
			}
			tenantBindings := make(map[string]plugin.TenantPluginRecord)
			if tenantID > 0 {
				tItems, tErr := deps.Plugins.ListTenantPlugins(c.Request.Context(), tenantID)
				if tErr != nil {
					writeDomainError(c, tErr)
					return
				}
				for _, tp := range tItems {
					tenantBindings[tp.PluginID] = tp
				}
			}
			out := make([]gin.H, 0, len(allPlugins))
			for _, pl := range allPlugins {
				if bm, ok := plugin.BuiltInManifest(pl.ID); ok {
					pl.Manifest = bm
				}
				item := gin.H{
					"id":                   pl.ID,
					"plugin_id":            pl.ID,
					"version":              pl.Version,
					"image_digest":         pl.ImageDigest,
					"manifest":             pl.Manifest,
					"approved_by_operator": pl.ApprovedByOperator,
					"enabled":              pl.Enabled,
					"installed_at":         pl.InstalledAt,
				}
				if tb, ok := tenantBindings[pl.ID]; ok {
					item["tenant_enabled"] = tb.Enabled
					item["oauth_client_id"] = tb.OAuthClientID
					item["config"] = tb.Config
				} else {
					item["tenant_enabled"] = false
				}
				out = append(out, item)
			}
			c.JSON(http.StatusOK, gin.H{"plugins": out})
		})
		authed.POST("/plugins", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("plugins:write") {
				writeForbidden(c)
				return
			}
			authMethod, ok := requireStepUp(c, deps)
			if !ok {
				return
			}
			var req struct {
				PluginID    string          `json:"plugin_id"`
				Version     string          `json:"version"`
				Digest      string          `json:"digest"`
				Manifest    plugin.Manifest `json:"manifest"`
				ImageDigest string          `json:"image_digest"`
			}
			if err := c.ShouldBindJSON(&req); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			manifest := req.Manifest
			digest := strings.TrimSpace(req.ImageDigest)
			if digest == "" {
				digest = strings.TrimSpace(req.Digest)
			}
			if strings.TrimSpace(manifest.ID) == "" && strings.TrimSpace(req.PluginID) != "" {
				manifest.ID = strings.TrimSpace(req.PluginID)
				if manifest.Version == "" {
					manifest.Version = strings.TrimSpace(req.Version)
				}
				if deps.Marketplace != nil {
					if entry, found := deps.Marketplace.FindVerifiedEntry(c.Request.Context(), manifest.ID); found {
						if manifest.Version == "" {
							manifest.Version = entry.Version
						}
						if len(manifest.Scopes) == 0 {
							manifest.Scopes = entry.Scopes
						}
						if digest == "" {
							digest = entry.Digest
						}
					}
				}
			}
			if manifest.ID != "" && len(bytes.TrimSpace(manifest.ConfigSchema)) == 0 {
				if builtinManifest, ok := plugin.BuiltInManifest(manifest.ID); ok {
					manifest = builtinManifest
				}
			}
			if deps.CosignVerifier != nil && digest != "" {
				if err := deps.CosignVerifier.Verify(c.Request.Context(), digest); err != nil {
					writeDomainError(c, err)
					return
				}
			}
			if deps.AgentExecutor != nil {
				if err := deps.AgentExecutor.InstallPlugin(c.Request.Context(), manifest.ID, digest); err != nil {
					writeDomainError(c, err)
					return
				}
			}
			rec, err := deps.Plugins.InstallPlugin(c.Request.Context(), manifest, digest)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			if deps.PluginAuditor != nil {
				deps.PluginAuditor.LogPluginAction(c.Request.Context(), p.UserID, p.TenantID, "install", rec.ID, rec.ImageDigest, authMethod, "")
			}
			c.JSON(http.StatusCreated, gin.H{"plugin": rec})
		})
		authed.POST("/plugins/:id/approve", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("plugins:write") {
				writeForbidden(c)
				return
			}
			pluginID := strings.TrimSpace(c.Param("id"))
			if pluginID == "" {
				problem.Write(c, problem.BadRequest("INVALID_ID", "Bad Request", "invalid plugin id"))
				return
			}
			var req struct {
				Enabled *bool `json:"enabled"`
			}
			_ = c.ShouldBindJSON(&req)
			enable := true
			if req.Enabled != nil {
				enable = *req.Enabled
			}
			rec, err := deps.Plugins.ApprovePlugin(c.Request.Context(), pluginID, enable)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			if deps.PluginAuditor != nil {
				deps.PluginAuditor.LogPluginAction(c.Request.Context(), p.UserID, p.TenantID, "approve", rec.ID, rec.ImageDigest, "", "")
			}
			c.JSON(http.StatusOK, gin.H{"plugin": rec})
		})
		authed.DELETE("/plugins/:id", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("plugins:write") {
				writeForbidden(c)
				return
			}
			pluginID := strings.TrimSpace(c.Param("id"))
			if pluginID == "" {
				problem.Write(c, problem.BadRequest("INVALID_ID", "Bad Request", "invalid plugin id"))
				return
			}
			authMethod, ok := requireStepUp(c, deps)
			if !ok {
				return
			}
			if deps.AgentExecutor != nil {
				if err := deps.AgentExecutor.RemovePlugin(c.Request.Context(), pluginID); err != nil {
					writeDomainError(c, err)
					return
				}
			}
			if err := deps.Plugins.UninstallPlugin(c.Request.Context(), pluginID); err != nil {
				writeDomainError(c, err)
				return
			}
			if deps.PluginAuditor != nil {
				deps.PluginAuditor.LogPluginAction(c.Request.Context(), p.UserID, p.TenantID, "uninstall", pluginID, "", authMethod, "")
			}
			c.Status(http.StatusNoContent)
		})
		authed.PATCH("/plugins/:id", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("plugins:write") {
				writeForbidden(c)
				return
			}
			pluginID := strings.TrimSpace(c.Param("id"))
			if pluginID == "" {
				problem.Write(c, problem.BadRequest("INVALID_ID", "Bad Request", "invalid plugin id"))
				return
			}
			var req struct {
				TenantID *int64          `json:"tenant_id"`
				Approved *bool           `json:"approved"`
				Enabled  *bool           `json:"enabled"`
				Config   json.RawMessage `json:"config"`
			}
			if err := c.ShouldBindJSON(&req); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			if isAdminRole(p) && req.Approved != nil {
				enable := true
				if req.Enabled != nil {
					enable = *req.Enabled
				}
				rec, err := deps.Plugins.ApprovePlugin(c.Request.Context(), pluginID, enable)
				if err != nil {
					writeDomainError(c, err)
					return
				}
				c.JSON(http.StatusOK, gin.H{"plugin": rec})
				return
			}
			tenantID := effectiveTenantID(p)
			if p.Role == "platform_admin" && req.TenantID != nil && *req.TenantID > 0 {
				tenantID = *req.TenantID
			}
			if req.Enabled != nil {
				if *req.Enabled {
					rec, err := deps.Plugins.EnableForTenant(c.Request.Context(), tenantID, pluginID, req.Config)
					if err != nil {
						writeDomainError(c, err)
						return
					}
					c.JSON(http.StatusOK, gin.H{"plugin": rec})
					return
				}
				if err := deps.Plugins.DisableForTenant(c.Request.Context(), tenantID, pluginID); err != nil {
					writeDomainError(c, err)
					return
				}
				c.JSON(http.StatusOK, gin.H{
					"plugin_id": pluginID,
					"tenant_id": tenantID,
					"enabled":   false,
				})
				return
			}
			if len(req.Config) > 0 {
				rec, err := deps.Plugins.ConfigureForTenant(c.Request.Context(), tenantID, pluginID, req.Config)
				if err != nil {
					writeDomainError(c, err)
					return
				}
				c.JSON(http.StatusOK, gin.H{"plugin": rec})
				return
			}
			problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", "enabled or config is required"))
		})
		authed.GET("/plugins/:id/platform-config", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("plugins:read") {
				writeForbidden(c)
				return
			}
			pluginID := strings.TrimSpace(c.Param("id"))
			if pluginID == "" {
				problem.Write(c, problem.BadRequest("INVALID_ID", "Bad Request", "invalid plugin id"))
				return
			}
			if _, err := deps.Plugins.GetPlugin(c.Request.Context(), pluginID); err != nil {
				writeDomainError(c, err)
				return
			}
			cfg, err := loadPlatformBotConfig(c.Request.Context(), deps, pluginID)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, maskedPlatformBotConfig(cfg))
		})
		authed.PUT("/plugins/:id/platform-config", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("plugins:write") {
				writeForbidden(c)
				return
			}
			pluginID := strings.TrimSpace(c.Param("id"))
			if pluginID == "" {
				problem.Write(c, problem.BadRequest("INVALID_ID", "Bad Request", "invalid plugin id"))
				return
			}
			if _, err := deps.Plugins.GetPlugin(c.Request.Context(), pluginID); err != nil {
				writeDomainError(c, err)
				return
			}
			if deps.PluginConfigCipher == nil {
				problem.Write(c, problem.New(http.StatusInternalServerError, "INTERNAL_ERROR", "Internal Server Error", "plugin config cipher not configured"))
				return
			}
			var req struct {
				BotToken      string  `json:"bot_token"`
				ClearBotToken bool    `json:"clear_bot_token"`
				BotUsername   string  `json:"bot_username"`
				Mode          string  `json:"mode"`
				WebhookURL    string  `json:"webhook_url"`
				APIBaseURL    string  `json:"api_base_url"`
				MiniAppURL    string  `json:"mini_app_url"`
				OpsChatIDs    []int64 `json:"ops_chat_ids"`
				WebhookSecret string  `json:"webhook_secret"`
			}
			if err := c.ShouldBindJSON(&req); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}

			existing, err := loadPlatformBotConfig(c.Request.Context(), deps, pluginID)
			if err != nil {
				writeDomainError(c, err)
				return
			}

			mode := strings.TrimSpace(req.Mode)
			if mode == "" {
				mode = existing.Mode
			}
			if mode == "" {
				mode = "webhook"
			}
			if mode != "webhook" && mode != "polling" {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", "mode must be webhook or polling"))
				return
			}

			apiBaseURL := strings.TrimRight(strings.TrimSpace(req.APIBaseURL), "/")
			if apiBaseURL == "" {
				apiBaseURL = existing.APIBaseURL
			}
			if apiBaseURL == "" {
				apiBaseURL = defaultTelegramAPIBaseURL
			}
			if parsed, err := url.Parse(apiBaseURL); err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", "api_base_url must be a valid http or https URL"))
				return
			}

			webhookURL := strings.TrimSpace(req.WebhookURL)
			if webhookURL != "" {
				if parsed, err := url.Parse(webhookURL); err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
					problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", "webhook_url must be a valid http or https URL"))
					return
				}
			}

			miniAppURL := strings.TrimSpace(req.MiniAppURL)
			if miniAppURL != "" {
				if parsed, err := url.Parse(miniAppURL); err != nil || parsed.Scheme != "https" || parsed.Host == "" {
					problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", "mini_app_url must be a valid https URL"))
					return
				}
			}

			botToken := existing.BotToken
			if req.ClearBotToken {
				botToken = ""
			} else if tok := strings.TrimSpace(req.BotToken); tok != "" {
				botToken = tok
			}

			webhookSecret := strings.TrimSpace(req.WebhookSecret)
			if webhookSecret == "" {
				webhookSecret = existing.WebhookSecret
			}
			if webhookSecret == "" {
				webhookSecret = randomHexSecret()
			}

			botUsername := strings.TrimSpace(req.BotUsername)
			if botUsername == "" {
				botUsername = existing.BotUsername
			}

			opsChatIDs := req.OpsChatIDs
			if opsChatIDs == nil {
				opsChatIDs = existing.OpsChatIDs
			}
			if opsChatIDs == nil {
				opsChatIDs = []int64{}
			}

			updated := PlatformBotConfig{
				BotToken:      botToken,
				BotUsername:   botUsername,
				Mode:          mode,
				WebhookURL:    webhookURL,
				WebhookSecret: webhookSecret,
				APIBaseURL:    apiBaseURL,
				MiniAppURL:    miniAppURL,
				OpsChatIDs:    opsChatIDs,
			}
			if err := savePlatformBotConfig(c.Request.Context(), deps, pluginID, updated); err != nil {
				writeDomainError(c, err)
				return
			}
			reloadPluginContainer(c.Request.Context(), deps)
			c.JSON(http.StatusOK, maskedPlatformBotConfig(updated))
		})
		authed.POST("/plugins/:id/test", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("plugins:write") {
				writeForbidden(c)
				return
			}
			pluginID := strings.TrimSpace(c.Param("id"))
			if pluginID == "" {
				problem.Write(c, problem.BadRequest("INVALID_ID", "Bad Request", "invalid plugin id"))
				return
			}
			if _, err := deps.Plugins.GetPlugin(c.Request.Context(), pluginID); err != nil {
				writeDomainError(c, err)
				return
			}
			cfg, err := loadPlatformBotConfig(c.Request.Context(), deps, pluginID)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			if strings.TrimSpace(cfg.BotToken) == "" {
				problem.Write(c, problem.BadRequest("BOT_TOKEN_MISSING", "Bad Request", "bot_token is not configured"))
				return
			}
			apiBase := strings.TrimRight(strings.TrimSpace(cfg.APIBaseURL), "/")
			if apiBase == "" {
				apiBase = defaultTelegramAPIBaseURL
			}
			mode := strings.TrimSpace(cfg.Mode)
			if mode == "" {
				mode = "webhook"
			}

			var getMeResp struct {
				OK          bool   `json:"ok"`
				Description string `json:"description"`
				Result      struct {
					Username string `json:"username"`
				} `json:"result"`
			}
			if err := callTelegramAPI(c.Request.Context(), deps.TelegramHTTPClient, http.MethodGet, fmt.Sprintf("%s/bot%s/getMe", apiBase, cfg.BotToken), nil, &getMeResp); err != nil {
				problem.Write(c, problem.New(http.StatusBadGateway, "TELEGRAM_API_ERROR", "Bad Gateway", err.Error()))
				return
			}
			if !getMeResp.OK {
				msg := strings.TrimSpace(getMeResp.Description)
				if msg == "" {
					msg = "telegram getMe returned ok=false"
				}
				problem.Write(c, problem.New(http.StatusBadGateway, "TELEGRAM_API_ERROR", "Bad Gateway", msg))
				return
			}
			cfg.BotUsername = getMeResp.Result.Username

			webhookSynced := false
			if mode == "webhook" && strings.TrimSpace(cfg.WebhookURL) != "" {
				if cfg.WebhookSecret == "" {
					cfg.WebhookSecret = randomHexSecret()
				}
				var setResp struct {
					OK          bool   `json:"ok"`
					Description string `json:"description"`
				}
				payload := map[string]any{
					"url":             strings.TrimSpace(cfg.WebhookURL),
					"secret_token":    cfg.WebhookSecret,
					"allowed_updates": []string{"message", "callback_query"},
				}
				if err := callTelegramAPI(c.Request.Context(), deps.TelegramHTTPClient, http.MethodPost, fmt.Sprintf("%s/bot%s/setWebhook", apiBase, cfg.BotToken), payload, &setResp); err != nil {
					problem.Write(c, problem.New(http.StatusBadGateway, "TELEGRAM_API_ERROR", "Bad Gateway", err.Error()))
					return
				}
				if !setResp.OK {
					msg := strings.TrimSpace(setResp.Description)
					if msg == "" {
						msg = "telegram setWebhook returned ok=false"
					}
					problem.Write(c, problem.New(http.StatusBadGateway, "TELEGRAM_API_ERROR", "Bad Gateway", msg))
					return
				}
				webhookSynced = true
			} else if mode == "polling" {
				var delResp struct {
					OK          bool   `json:"ok"`
					Description string `json:"description"`
				}
				if err := callTelegramAPI(c.Request.Context(), deps.TelegramHTTPClient, http.MethodPost, fmt.Sprintf("%s/bot%s/deleteWebhook", apiBase, cfg.BotToken), map[string]any{}, &delResp); err != nil {
					problem.Write(c, problem.New(http.StatusBadGateway, "TELEGRAM_API_ERROR", "Bad Gateway", err.Error()))
					return
				}
				if !delResp.OK {
					msg := strings.TrimSpace(delResp.Description)
					if msg == "" {
						msg = "telegram deleteWebhook returned ok=false"
					}
					problem.Write(c, problem.New(http.StatusBadGateway, "TELEGRAM_API_ERROR", "Bad Gateway", msg))
					return
				}
				webhookSynced = true
			}

			if err := savePlatformBotConfig(c.Request.Context(), deps, pluginID, cfg); err != nil {
				writeDomainError(c, err)
				return
			}
			commandsSynced := false
			if callTelegramAPI(c.Request.Context(), deps.TelegramHTTPClient, http.MethodPost, fmt.Sprintf("%s/bot%s/setMyCommands", apiBase, cfg.BotToken), map[string]any{
				"commands": []map[string]string{
					{"command": "start", "description": "主菜单与工作台"},
					{"command": "inbox", "description": "查看收件箱最近邮件"},
					{"command": "mailboxes", "description": "管理已绑定邮箱"},
					{"command": "bind", "description": "绑定邮箱或管理员账号"},
					{"command": "unbind", "description": "解除邮箱或面板绑定"},
					{"command": "help", "description": "显示帮助说明"},
				},
			}, nil) == nil {
				commandsSynced = true
			}
			menuButtonSynced := false
			effectiveMiniApp := strings.TrimSpace(cfg.MiniAppURL)
			if effectiveMiniApp == "" && c.Request.Host != "" {
				effectiveMiniApp = "https://" + c.Request.Host + "/tg-app"
			}
			if strings.HasPrefix(effectiveMiniApp, "https://") {
				if callTelegramAPI(c.Request.Context(), deps.TelegramHTTPClient, http.MethodPost, fmt.Sprintf("%s/bot%s/setChatMenuButton", apiBase, cfg.BotToken), map[string]any{
					"menu_button": map[string]any{
						"type": "web_app",
						"text": "urMail",
						"web_app": map[string]string{
							"url": effectiveMiniApp,
						},
					},
				}, nil) == nil {
					menuButtonSynced = true
				}
			}
			reloadPluginContainer(c.Request.Context(), deps)
			c.JSON(http.StatusOK, gin.H{
				"ok":                 true,
				"bot_username":       cfg.BotUsername,
				"mode":               mode,
				"webhook_synced":     webhookSynced,
				"commands_synced":    commandsSynced,
				"menu_button_synced": menuButtonSynced,
			})
		})
	}
	if deps.Marketplace != nil {
		authed.GET("/marketplace/catalog", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("plugins:read") {
				writeForbidden(c)
				return
			}
			tenantIDStr := strconv.FormatInt(effectiveTenantID(p), 10)
			if p.Role == "platform_admin" {
				if raw := strings.TrimSpace(c.Query("tenant_id")); raw != "" {
					parsed, err := strconv.ParseInt(raw, 10, 64)
					if err != nil || parsed <= 0 {
						problem.Write(c, problem.BadRequest("INVALID_ID", "Bad Request", "invalid tenant_id"))
						return
					}
					tenantIDStr = strconv.FormatInt(parsed, 10)
				}
			}
			items, err := deps.Marketplace.ListCatalog(c.Request.Context(), tenantIDStr)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"items": items})
		})
		authed.GET("/marketplace/indexes", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("plugins:read") {
				writeForbidden(c)
				return
			}
			items, err := deps.Marketplace.ListRemoteIndexes(c.Request.Context())
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"indexes": items})
		})
		authed.POST("/marketplace/indexes", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("plugins:write") {
				writeForbidden(c)
				return
			}
			var req struct {
				Name         string `json:"name"`
				IndexURL     string `json:"index_url"`
				PublicKeyB64 string `json:"public_key_b64"`
			}
			if err := c.ShouldBindJSON(&req); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			sub, err := deps.Marketplace.AddRemoteIndex(c.Request.Context(), req.Name, req.IndexURL, req.PublicKeyB64)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusCreated, gin.H{"index": sub})
		})
		authed.POST("/marketplace/indexes/:id/refresh", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("plugins:write") {
				writeForbidden(c)
				return
			}
			id, ok := parseIDParam(c, "id")
			if !ok {
				return
			}
			sub, err := deps.Marketplace.RefreshRemoteIndex(c.Request.Context(), id)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"index": sub})
		})
		authed.DELETE("/marketplace/indexes/:id", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("plugins:write") {
				writeForbidden(c)
				return
			}
			id, ok := parseIDParam(c, "id")
			if !ok {
				return
			}
			if err := deps.Marketplace.DeleteRemoteIndex(c.Request.Context(), id); err != nil {
				writeDomainError(c, err)
				return
			}
			c.Status(http.StatusNoContent)
		})
	}

	// Ops & Migration Open API.
	if deps.Ops != nil {
		authed.GET("/ops/health", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("ops:read") {
				writeForbidden(c)
				return
			}
			res, err := deps.Ops.GetHealthAndQueues(c.Request.Context(), p)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, res)
		})
		authed.POST("/ops/backups", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("ops:write") {
				writeForbidden(c)
				return
			}
			var in opsopenapi.TriggerBackupInput
			_ = c.ShouldBindJSON(&in)
			res, err := deps.Ops.TriggerBackup(c.Request.Context(), p, in)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusAccepted, res)
		})
		authed.GET("/ops/backups/:backup_id", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("ops:read") {
				writeForbidden(c)
				return
			}
			id, ok := parseIDParam(c, "backup_id")
			if !ok {
				return
			}
			res, err := deps.Ops.GetBackupStatus(c.Request.Context(), p, id)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, res)
		})
		authed.GET("/ops/alerts", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("ops:read") {
				writeForbidden(c)
				return
			}
			limit, _ := strconv.Atoi(c.Query("limit"))
			res, err := deps.Ops.ListAlerts(c.Request.Context(), p, opsopenapi.ListAlertsFilter{
				Cursor: c.Query("cursor"),
				Limit:  limit,
			})
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, res)
		})
		authed.POST("/migrations", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("ops:write") {
				writeForbidden(c)
				return
			}
			var in opsopenapi.CreateMigrationJobInput
			if err := c.ShouldBindJSON(&in); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			res, err := deps.Ops.CreateMigrationJob(c.Request.Context(), p, in)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusAccepted, res)
		})
		authed.GET("/migrations/:job_id", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("ops:read") {
				writeForbidden(c)
				return
			}
			id, ok := parseIDParam(c, "job_id")
			if !ok {
				return
			}
			res, err := deps.Ops.GetMigrationJob(c.Request.Context(), p, effectiveTenantID(p), id)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, res)
		})
		authed.POST("/migrations/:job_id/cancel", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("ops:write") {
				writeForbidden(c)
				return
			}
			id, ok := parseIDParam(c, "job_id")
			if !ok {
				return
			}
			res, err := deps.Ops.CancelMigrationJob(c.Request.Context(), p, effectiveTenantID(p), id)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, res)
		})
	}
}

func (s *Service) authenticateOpenAPI(deps *OpenAPIDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		authHeader := strings.TrimSpace(c.GetHeader("Authorization"))
		const bearerPrefix = "Bearer "
		if authHeader == "" && deps.SessionResolver != nil && strings.TrimSpace(c.GetHeader("Cookie")) != "" {
			sp, err := deps.SessionResolver(c.Request.Context(), c.Request)
			if err != nil || sp == nil {
				problem.Write(c, problem.Unauthorized("UNAUTHORIZED", "Unauthorized", "invalid or expired session"))
				c.Abort()
				return
			}
			now := time.Now().UTC()
			p := *sp
			if p.IssuedAt == 0 {
				p.IssuedAt = now.Unix()
			}
			if p.ExpiresAt == 0 {
				p.ExpiresAt = now.Add(principal.DefaultTTL).Unix()
			}
			if p.JTI == "" {
				p.JTI = uuid.NewString()
			}
			if s.signer != nil {
				if signed, err := s.signer.Sign(p); err == nil {
					c.Request.Header.Set("X-UrMail-Principal", signed)
				}
			}
			ctx := principal.WithContext(c.Request.Context(), p)
			c.Request = c.Request.WithContext(ctx)
			c.Next()
			return
		}
		if !strings.HasPrefix(authHeader, bearerPrefix) {
			problem.Write(c, problem.Unauthorized("UNAUTHORIZED", "Unauthorized", "missing bearer token"))
			c.Abort()
			return
		}
		rawToken := strings.TrimSpace(strings.TrimPrefix(authHeader, bearerPrefix))
		if rawToken == "" {
			problem.Write(c, problem.Unauthorized("UNAUTHORIZED", "Unauthorized", "empty bearer token"))
			c.Abort()
			return
		}

		var p principal.Principal
		switch {
		case strings.HasPrefix(rawToken, "urk_"):
			if deps.APIKeys == nil {
				problem.Write(c, problem.Unauthorized("UNAUTHORIZED", "Unauthorized", "api key auth unavailable"))
				c.Abort()
				return
			}
			key, err := deps.APIKeys.Verify(c.Request.Context(), rawToken)
			if err != nil {
				problem.Write(c, problem.Unauthorized("INVALID_API_KEY", "Unauthorized", err.Error()))
				c.Abort()
				return
			}
			if clientIP, parseErr := netip.ParseAddr(c.ClientIP()); parseErr == nil {
				if !key.IsIPAllowed(clientIP) {
					problem.Write(c, problem.Forbidden("IP_NOT_ALLOWED", "Forbidden", "client IP not in API key allowlist"))
					c.Abort()
					return
				}
			}
			var tenantID int64
			role := "platform_admin"
			if key.TenantID != nil {
				tenantID = *key.TenantID
				role = "admin"
			}
			p = principal.Principal{
				TenantID: tenantID,
				UserID:   key.CreatedByUserID,
				Role:     role,
				Scopes:   key.Scopes,
				AuthType: "api_key",
				JTI:      "urk:" + key.Prefix,
			}

		case strings.HasPrefix(rawToken, "urp_"):
			if deps.PATs == nil {
				problem.Write(c, problem.Unauthorized("UNAUTHORIZED", "Unauthorized", "PAT auth unavailable"))
				c.Abort()
				return
			}
			tok, err := deps.PATs.Verify(c.Request.Context(), rawToken)
			if err != nil {
				problem.Write(c, problem.Unauthorized("INVALID_PAT", "Unauthorized", err.Error()))
				c.Abort()
				return
			}
			p = principal.Principal{
				TenantID:  tok.TenantID,
				UserID:    tok.UserID,
				MailboxID: tok.MailboxID,
				Role:      "mailbox_user",
				Scopes:    tok.Scopes,
				AuthType:  "pat",
				JTI:       "urp:" + tok.Prefix,
			}

		default:
			var oauthErr error
			if deps.OAuth != nil {
				info, err := deps.OAuth.VerifyAccessToken(c.Request.Context(), rawToken)
				if err == nil {
					p = principal.Principal{
						TenantID:         info.TenantID,
						UserID:           info.UserID,
						MailboxID:        info.MailboxID,
						SubType:          info.SubType,
						AccountProfileID: info.AccountProfileID,
						IsSuperAdmin:     info.IsSuperAdmin,
						DomainScope:      info.DomainScope,
						AllowedDomainIDs: info.AllowedDomainIDs,
						Role:             "oauth_app",
						Scopes:           info.Scopes,
						AuthType:         "oauth",
						JTI:              "oauth:" + info.ClientID,
					}
					break
				}
				oauthErr = err
			}
			if deps.SessionResolver != nil {
				sp, serr := deps.SessionResolver(c.Request.Context(), c.Request)
				if serr == nil && sp != nil {
					p = *sp
					break
				}
			}
			if oauthErr != nil {
				problem.Write(c, problem.Unauthorized("INVALID_TOKEN", "Unauthorized", "invalid or expired token"))
			} else {
				problem.Write(c, problem.Unauthorized("UNAUTHORIZED", "Unauthorized", "invalid or expired token"))
			}
			c.Abort()
			return
		}

		now := time.Now().UTC()
		if p.IssuedAt == 0 {
			p.IssuedAt = now.Unix()
		}
		if p.ExpiresAt == 0 {
			p.ExpiresAt = now.Add(principal.DefaultTTL).Unix()
		}
		if p.JTI == "" {
			p.JTI = uuid.NewString()
		}
		if s.signer != nil {
			signed, err := s.signer.Sign(p)
			if err == nil {
				c.Request.Header.Set("X-UrMail-Principal", signed)
			}
		}
		ctx := principal.WithContext(c.Request.Context(), p)
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}
}

func idempotencyMiddleware(store IdempotencyBackend) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Method != http.MethodPost {
			c.Next()
			return
		}
		key := strings.TrimSpace(c.GetHeader("Idempotency-Key"))
		if key == "" {
			c.Next()
			return
		}
		p, _ := principal.FromContext(c.Request.Context())
		cacheKey := strconv.FormatInt(p.TenantID, 10) + "|" + strconv.FormatInt(p.UserID, 10) + "|" + c.FullPath() + "|" + key

		if status, body, ok := store.Get(c.Request.Context(), cacheKey); ok {
			c.Data(status, "application/json; charset=utf-8", body)
			c.Abort()
			return
		}

		cw := &responseCaptureWriter{ResponseWriter: c.Writer}
		c.Writer = cw
		c.Next()

		if cw.status >= 200 && cw.status < 300 {
			store.Put(c.Request.Context(), cacheKey, p.TenantID, cw.status, cw.buf.Bytes())
		}
	}
}

func (s *Service) tryResolvePrincipal(c *gin.Context) (principal.Principal, bool) {
	if s.openAPI == nil {
		return principal.Principal{}, false
	}
	authHeader := strings.TrimSpace(c.GetHeader("Authorization"))
	const bearerPrefix = "Bearer "
	if authHeader == "" && s.openAPI.SessionResolver != nil && strings.TrimSpace(c.GetHeader("Cookie")) != "" {
		if sp, err := s.openAPI.SessionResolver(c.Request.Context(), c.Request); err == nil && sp != nil {
			return *sp, true
		}
		return principal.Principal{}, false
	}
	if !strings.HasPrefix(authHeader, bearerPrefix) {
		return principal.Principal{}, false
	}
	rawToken := strings.TrimSpace(strings.TrimPrefix(authHeader, bearerPrefix))
	if rawToken == "" {
		return principal.Principal{}, false
	}
	switch {
	case strings.HasPrefix(rawToken, "urk_") && s.openAPI.APIKeys != nil:
		if key, err := s.openAPI.APIKeys.Verify(c.Request.Context(), rawToken); err == nil {
			var tid int64
			role := "platform_admin"
			if key.TenantID != nil {
				tid = *key.TenantID
				role = "admin"
			}
			return principal.Principal{TenantID: tid, UserID: key.CreatedByUserID, Role: role, AuthType: "api_key"}, true
		}
	case strings.HasPrefix(rawToken, "urp_") && s.openAPI.PATs != nil:
		if tok, err := s.openAPI.PATs.Verify(c.Request.Context(), rawToken); err == nil {
			return principal.Principal{TenantID: tok.TenantID, UserID: tok.UserID, MailboxID: tok.MailboxID, Role: "mailbox_user", AuthType: "pat"}, true
		}
	default:
		if s.openAPI.OAuth != nil {
			if info, err := s.openAPI.OAuth.VerifyAccessToken(c.Request.Context(), rawToken); err == nil {
				return principal.Principal{
					TenantID:         info.TenantID,
					UserID:           info.UserID,
					MailboxID:        info.MailboxID,
					SubType:          info.SubType,
					AccountProfileID: info.AccountProfileID,
					IsSuperAdmin:     info.IsSuperAdmin,
					DomainScope:      info.DomainScope,
					AllowedDomainIDs: info.AllowedDomainIDs,
					Scopes:           info.Scopes,
					Role:             "oauth_app",
					AuthType:         "oauth",
					JTI:              "oauth:" + info.ClientID,
				}, true
			}
		}
		if s.openAPI.SessionResolver != nil {
			if sp, err := s.openAPI.SessionResolver(c.Request.Context(), c.Request); err == nil && sp != nil {
				return *sp, true
			}
		}
	}
	return principal.Principal{}, false
}

func parseExpiration(expiresAtRaw string, expiresInDays int) (*time.Time, error) {
	trimmed := strings.TrimSpace(expiresAtRaw)
	if trimmed != "" {
		t, err := time.Parse(time.RFC3339, trimmed)
		if err != nil {
			return nil, err
		}
		return &t, nil
	}
	if expiresInDays > 0 {
		t := time.Now().UTC().Add(time.Duration(expiresInDays) * 24 * time.Hour)
		return &t, nil
	}
	return nil, nil
}

func isAdminRole(p principal.Principal) bool {
	return p.Role == "platform_admin" || p.Role == "admin"
}

func effectiveTenantID(p principal.Principal) int64 {
	if p.TenantID > 0 {
		return p.TenantID
	}
	return 1
}

func writeForbidden(c *gin.Context) {
	problem.Write(c, problem.Forbidden("FORBIDDEN", "Forbidden", "insufficient permissions"))
}

func resolveAdminTenantID(c *gin.Context, p principal.Principal, requiredScope string) (int64, bool) {
	if !isAdminRole(p) || !p.HasScope(requiredScope) {
		writeForbidden(c)
		return 0, false
	}
	tenantID := effectiveTenantID(p)
	if raw := strings.TrimSpace(c.Query("tenant_id")); raw != "" {
		parsed, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || parsed <= 0 {
			problem.Write(c, problem.BadRequest("INVALID_ID", "Bad Request", "invalid tenant_id"))
			return 0, false
		}
		if p.Role != "platform_admin" && p.TenantID > 0 && parsed != p.TenantID {
			writeForbidden(c)
			return 0, false
		}
		tenantID = parsed
	}
	return tenantID, true
}

func parseIDParam(c *gin.Context, name string) (int64, bool) {
	v, err := strconv.ParseInt(c.Param(name), 10, 64)
	if err != nil || v <= 0 {
		problem.Write(c, problem.BadRequest("INVALID_ID", "Bad Request", "invalid "+name))
		return 0, false
	}
	return v, true
}

func parseIDQuery(c *gin.Context, name string) (int64, bool) {
	v, err := strconv.ParseInt(c.Query(name), 10, 64)
	if err != nil || v <= 0 {
		problem.Write(c, problem.BadRequest("INVALID_ID", "Bad Request", "invalid "+name))
		return 0, false
	}
	return v, true
}

func writeDomainError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, principal.ErrTenantMismatch),
		errors.Is(err, principal.ErrPlatformRequired),
		errors.Is(err, admin.ErrForbiddenScope),
		errors.Is(err, opsopenapi.ErrForbiddenScope),
		errors.Is(err, apikey.ErrForbiddenScope),
		errors.Is(err, oauth.ErrInvalidScope),
		errors.Is(err, oauth.ErrClientNotApproved),
		errors.Is(err, oauth.ErrClientRevoked),
		errors.Is(err, openmail.ErrForbiddenMailboxAccess),
		errors.Is(err, openmail.ErrComplianceGrantRequired),
		errors.Is(err, openmail.ErrWriteDeniedForAPIKey),
		errors.Is(err, send.ErrUnauthorized),
		errors.Is(err, grants.ErrGrantNotFound):
		problem.Write(c, problem.Forbidden("FORBIDDEN", "Forbidden", err.Error()))
	case errors.Is(err, admin.ErrNotFound),
		errors.Is(err, openmail.ErrNotFound),
		errors.Is(err, apikey.ErrNotFound),
		errors.Is(err, pat.ErrNotFound),
		errors.Is(err, oauth.ErrNotFound),
		errors.Is(err, opsopenapi.ErrNotFound),
		errors.Is(err, plugin.ErrPluginNotFound),
		errors.Is(err, webhook.ErrEndpointNotFound),
		errors.Is(err, webhook.ErrDeliveryNotFound):
		problem.Write(c, problem.NotFound("NOT_FOUND", "Not Found", err.Error()))
	case errors.Is(err, admin.ErrETagMismatch),
		errors.Is(err, admin.ErrConflict),
		errors.Is(err, opsopenapi.ErrConflict),
		errors.Is(err, plugin.ErrTenantNotEnabled):
		problem.Write(c, problem.Conflict("CONFLICT", "Conflict", err.Error()))
	case errors.Is(err, admin.ErrInvalidInput),
		errors.Is(err, opsopenapi.ErrInvalidInput),
		errors.Is(err, apikey.ErrInvalidInput),
		errors.Is(err, pat.ErrInvalidInput),
		errors.Is(err, oauth.ErrInvalidInput),
		errors.Is(err, oauth.ErrInvalidClient),
		errors.Is(err, oauth.ErrInvalidGrant),
		errors.Is(err, oauth.ErrInvalidRedirectURI),
		errors.Is(err, oauth.ErrUnsupportedGrantType),
		errors.Is(err, oauth.ErrPKCERequired),
		errors.Is(err, oauth.ErrUnsupportedChallengeMethod),
		errors.Is(err, oauth.ErrAuthorizationPending),
		errors.Is(err, oauth.ErrSlowDown),
		errors.Is(err, oauth.ErrAccessDenied),
		errors.Is(err, oauth.ErrExpiredToken),
		errors.Is(err, grants.ErrInvalidInput),
		errors.Is(err, openmail.ErrInvalidInput),
		errors.Is(err, send.ErrInvalidRequest),
		errors.Is(err, send.ErrSuppressedRecipient),
		errors.Is(err, send.ErrDailyQuotaExceeded),
		errors.Is(err, send.ErrRateLimitExceeded),
		errors.Is(err, send.ErrUnauthorizedSender),
		errors.Is(err, plugin.ErrInvalidManifest),
		errors.Is(err, plugin.ErrInvalidDigest),
		errors.Is(err, plugin.ErrInvalidConfig),
		errors.Is(err, plugin.ErrInvalidTenantID),
		errors.Is(err, plugin.ErrPluginNotApproved),
		errors.Is(err, plugin.ErrPluginNotEnabled),
		errors.Is(err, plugin.ErrCosignVerificationFailed),
		errors.Is(err, marketplace.ErrInvalidTenantID),
		errors.Is(err, marketplace.ErrInvalidIndex),
		errors.Is(err, marketplace.ErrInvalidPublicKey),
		errors.Is(err, marketplace.ErrInvalidSignature),
		errors.Is(err, marketplace.ErrIndexExpired):
		problem.Write(c, problem.BadRequest("BAD_REQUEST", "Bad Request", err.Error()))
	case errors.Is(err, plugin.ErrAgentUnavailable):
		problem.Write(c, problem.New(http.StatusServiceUnavailable, "AGENT_UNAVAILABLE", "Service Unavailable", err.Error()))
	default:
		problem.Write(c, problem.New(http.StatusInternalServerError, "INTERNAL_ERROR", "Internal Server Error", "internal server error"))
	}
}

func randomWebhookSecret() string {
	var buf [24]byte
	_, _ = rand.Read(buf[:])
	return "whsec_" + hex.EncodeToString(buf[:])
}

func mapAPIKeyJSON(k *apikey.APIKey) gin.H {
	if k == nil {
		return gin.H{}
	}
	allowlist := make([]string, 0, len(k.IPAllowlist))
	for _, pfx := range k.IPAllowlist {
		allowlist = append(allowlist, pfx.String())
	}
	return gin.H{
		"id":                 k.ID,
		"tenant_id":          k.TenantID,
		"created_by_user_id": k.CreatedByUserID,
		"name":               k.Name,
		"prefix":             k.Prefix,
		"scope_level":        k.ScopeLevel,
		"scopes":             k.Scopes,
		"ip_allowlist":       allowlist,
		"expires_at":         k.ExpiresAt,
		"revoked_at":         k.RevokedAt,
		"last_used_at":       k.LastUsedAt,
		"created_at":         k.CreatedAt,
	}
}

func mapAPIKeysJSON(items []*apikey.APIKey) []gin.H {
	out := make([]gin.H, 0, len(items))
	for _, k := range items {
		out = append(out, mapAPIKeyJSON(k))
	}
	return out
}

func mapPATJSON(p *pat.PAT) gin.H {
	if p == nil {
		return gin.H{}
	}
	return gin.H{
		"id":           p.ID,
		"tenant_id":    p.TenantID,
		"mailbox_id":   p.MailboxID,
		"user_id":      p.UserID,
		"name":         p.Name,
		"prefix":       p.Prefix,
		"scopes":       p.Scopes,
		"expires_at":   p.ExpiresAt,
		"revoked_at":   p.RevokedAt,
		"last_used_at": p.LastUsedAt,
		"created_at":   p.CreatedAt,
	}
}

func mapPATsJSON(items []*pat.PAT) []gin.H {
	out := make([]gin.H, 0, len(items))
	for _, p := range items {
		out = append(out, mapPATJSON(p))
	}
	return out
}

func mapWebhookJSON(ep webhook.Endpoint) gin.H {
	return gin.H{
		"id":                   ep.ID,
		"tenant_id":            ep.TenantID,
		"url":                  ep.URL,
		"event_types":          ep.EventTypes,
		"enabled":              ep.Enabled,
		"consecutive_failures": ep.ConsecutiveFailures,
		"disabled_reason":      ep.DisabledReason,
		"created_at":           ep.CreatedAt,
		"updated_at":           ep.UpdatedAt,
	}
}

func mapWebhooksJSON(items []webhook.Endpoint) []gin.H {
	out := make([]gin.H, 0, len(items))
	for _, ep := range items {
		out = append(out, mapWebhookJSON(ep))
	}
	return out
}

func requireStepUp(c *gin.Context, deps *OpenAPIDeps) (string, bool) {
	if deps == nil || deps.StepUpVerifier == nil {
		return "", true
	}
	tok := strings.TrimSpace(c.GetHeader("X-UrMail-Step-Up"))
	if tok == "" {
		problem.Write(c, problem.Unauthorized("STEP_UP_REQUIRED", "Unauthorized", "step-up verification is required"))
		return "", false
	}
	authMethod, err := deps.StepUpVerifier(c.Request.Context(), c.Request, tok)
	if err != nil {
		problem.Write(c, problem.Unauthorized("STEP_UP_INVALID", "Unauthorized", err.Error()))
		return "", false
	}
	return authMethod, true
}

func mapSSOProviderJSON(p sso.Provider) gin.H {
	return gin.H{
		"id":         p.ID,
		"tenant_id":  p.TenantID,
		"name":       p.Name,
		"protocol":   p.Protocol,
		"enabled":    p.Enabled,
		"created_at": p.CreatedAt,
		"updated_at": p.UpdatedAt,
	}
}

func mapSSOProvidersJSON(items []sso.Provider) []gin.H {
	out := make([]gin.H, 0, len(items))
	for _, p := range items {
		out = append(out, mapSSOProviderJSON(p))
	}
	return out
}

const (
	defaultTelegramAPIBaseURL = "https://api.telegram.org"
	defaultPluginBaseURL      = "http://127.0.0.1:18082"
)

// PlatformBotConfig holds the platform-wide Telegram Bot configuration
// persisted encrypted in integration.plugins.platform_config_encrypted.
type PlatformBotConfig struct {
	BotToken      string  `json:"bot_token,omitempty"`
	BotUsername   string  `json:"bot_username,omitempty"`
	Mode          string  `json:"mode,omitempty"`
	WebhookURL    string  `json:"webhook_url,omitempty"`
	WebhookSecret string  `json:"webhook_secret,omitempty"`
	APIBaseURL    string  `json:"api_base_url,omitempty"`
	MiniAppURL    string  `json:"mini_app_url,omitempty"`
	OpsChatIDs    []int64 `json:"ops_chat_ids,omitempty"`
}

func loadPlatformBotConfig(ctx context.Context, deps *OpenAPIDeps, pluginID string) (PlatformBotConfig, error) {
	enc, err := deps.Plugins.GetPlatformConfig(ctx, pluginID)
	if err != nil {
		return PlatformBotConfig{}, err
	}
	if strings.TrimSpace(enc) == "" {
		return PlatformBotConfig{
			Mode:       "webhook",
			APIBaseURL: defaultTelegramAPIBaseURL,
			OpsChatIDs: []int64{},
		}, nil
	}
	if deps.PluginConfigCipher == nil {
		return PlatformBotConfig{}, errors.New("plugin config cipher not configured")
	}
	plain, err := deps.PluginConfigCipher.Decrypt(enc)
	if err != nil {
		return PlatformBotConfig{}, fmt.Errorf("decrypt platform config: %w", err)
	}
	var cfg PlatformBotConfig
	if err := json.Unmarshal(plain, &cfg); err != nil {
		return PlatformBotConfig{}, fmt.Errorf("unmarshal platform config: %w", err)
	}
	if cfg.Mode == "" {
		cfg.Mode = "webhook"
	}
	if cfg.APIBaseURL == "" {
		cfg.APIBaseURL = defaultTelegramAPIBaseURL
	}
	if cfg.OpsChatIDs == nil {
		cfg.OpsChatIDs = []int64{}
	}
	return cfg, nil
}

func savePlatformBotConfig(ctx context.Context, deps *OpenAPIDeps, pluginID string, cfg PlatformBotConfig) error {
	if deps.PluginConfigCipher == nil {
		return errors.New("plugin config cipher not configured")
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	enc, err := deps.PluginConfigCipher.Encrypt(raw)
	if err != nil {
		return err
	}
	return deps.Plugins.SavePlatformConfig(ctx, pluginID, enc)
}

func maskedPlatformBotConfig(cfg PlatformBotConfig) gin.H {
	mode := strings.TrimSpace(cfg.Mode)
	if mode == "" {
		mode = "webhook"
	}
	apiBase := strings.TrimSpace(cfg.APIBaseURL)
	if apiBase == "" {
		apiBase = defaultTelegramAPIBaseURL
	}
	opsChatIDs := cfg.OpsChatIDs
	if opsChatIDs == nil {
		opsChatIDs = []int64{}
	}
	return gin.H{
		"bot_token_configured": strings.TrimSpace(cfg.BotToken) != "",
		"bot_token_masked":     maskBotToken(cfg.BotToken),
		"bot_username":         cfg.BotUsername,
		"mode":                 mode,
		"webhook_url":          cfg.WebhookURL,
		"api_base_url":         apiBase,
		"mini_app_url":         cfg.MiniAppURL,
		"ops_chat_ids":         opsChatIDs,
	}
}

func maskBotToken(tok string) string {
	trimmed := strings.TrimSpace(tok)
	if trimmed == "" {
		return ""
	}
	if len(trimmed) <= 8 {
		return "****"
	}
	return trimmed[:4] + "..." + trimmed[len(trimmed)-4:]
}

func randomHexSecret() string {
	var buf [24]byte
	_, _ = rand.Read(buf[:])
	return hex.EncodeToString(buf[:])
}

func reloadPluginContainer(ctx context.Context, deps *OpenAPIDeps) {
	if deps == nil {
		return
	}
	baseURL := strings.TrimRight(strings.TrimSpace(deps.PluginBaseURL), "/")
	if baseURL == "" {
		baseURL = defaultPluginBaseURL
	}
	client := deps.TelegramHTTPClient
	if client == nil {
		client = &http.Client{Timeout: 3 * time.Second}
	}
	reqCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, baseURL+"/internal/reload", nil)
	if err != nil {
		return
	}
	if deps.PluginInternalSecret != "" {
		req.Header.Set("X-UrMail-Plugin-Secret", deps.PluginInternalSecret)
	}
	resp, err := client.Do(req)
	if err != nil {
		return
	}
	_ = resp.Body.Close()
}

func callTelegramAPI(ctx context.Context, client *http.Client, method, endpoint string, body any, out any) error {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if out != nil && len(bytes.TrimSpace(rawResp)) > 0 {
		if err := json.Unmarshal(rawResp, out); err != nil {
			return fmt.Errorf("telegram api status %d: invalid json: %w", resp.StatusCode, err)
		}
	}
	if resp.StatusCode >= 500 {
		return fmt.Errorf("telegram api returned status %d", resp.StatusCode)
	}
	return nil
}
