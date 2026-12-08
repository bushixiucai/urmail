package gateway

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/platform/principal"
	"github.com/bushixiucai/urmail/internal/platform/problem"
	"github.com/bushixiucai/urmail/internal/platform/ratelimit"
	"github.com/bushixiucai/urmail/internal/services/compliance/grants"
	"github.com/bushixiucai/urmail/internal/services/identity/apikey"
	"github.com/bushixiucai/urmail/internal/services/identity/oauth"
	"github.com/bushixiucai/urmail/internal/services/identity/pat"
	"github.com/bushixiucai/urmail/internal/services/identity/sso"
	"github.com/bushixiucai/urmail/internal/services/integration/catalog"
	"github.com/bushixiucai/urmail/internal/services/integration/marketplace"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
	"github.com/bushixiucai/urmail/internal/services/integration/webhook"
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
	Grants               *grants.Service
	Webhooks             *webhook.Dispatcher
	Plugins              *plugin.Service
	Themes               *theme.Service
	ThemeStore           theme.Store
	Catalog              *catalog.Service
	BundledPluginsDir    string
	Marketplace          *marketplace.Service
	Ops                  *opsopenapi.Service
	RateLimiter          *ratelimit.DualLimiter
	SessionResolver      func(ctx context.Context, r *http.Request) (*principal.Principal, error)
	AdminScopeResolver   func(ctx context.Context, userID int64) (isSuperAdmin bool, domainScope string, allowedDomainIDs []int64, err error)
	StepUpVerifier       func(ctx context.Context, r *http.Request, stepUpToken string) (authMethod string, err error)
	PluginAuditor        PluginAuditor
	PluginConfigCipher   sso.ConfigCipher
	PluginConfigPepper   string
	PluginHostBaseURL    string
	PluginHostHTTPClient *http.Client
	PluginHost           *PluginHostDeps
	PluginHostControl    *PluginHostControlDeps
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
				Scope        string   `json:"scope" form:"scope"`
				Scopes       []string `json:"scopes"`
			}
			if err := c.ShouldBind(&req); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			if req.ClientID == "" || req.ClientSecret == "" {
				if basicID, basicSecret, ok := c.Request.BasicAuth(); ok {
					if req.ClientID == "" {
						req.ClientID = basicID
					}
					if req.ClientSecret == "" {
						req.ClientSecret = basicSecret
					}
				}
			}
			if len(req.Scopes) == 0 && strings.TrimSpace(req.Scope) != "" {
				req.Scopes = strings.Fields(req.Scope)
			}
			var (
				pair *oauth.TokenPair
				err  error
			)
			switch req.GrantType {
			case "authorization_code":
				pair, err = deps.OAuth.ExchangeAuthorizationCode(c.Request.Context(), oauth.AuthorizationCodeTokenRequest{
					ClientID:     req.ClientID,
					ClientSecret: req.ClientSecret,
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
					ClientSecret: req.ClientSecret,
					RefreshToken: req.RefreshToken,
					Scopes:       req.Scopes,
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
			} else if isSelectedDomainAdmin(p) {
				allowedMailboxes, err := allowedMailboxSetForPrincipal(c.Request.Context(), deps.Admin, p, tenantID)
				if err != nil {
					writeDomainError(c, err)
					return
				}
				filtered := make([]*pat.PAT, 0, len(items))
				for _, item := range items {
					if item != nil && allowedMailboxes[item.MailboxID] {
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
			if len(req.Scopes) == 0 {
				problem.Write(c, problem.BadRequest("INVALID_SCOPES", "Bad Request", "scopes must not be empty"))
				return
			}
			cleanScopes := make([]string, 0, len(req.Scopes))
			for _, rawScope := range req.Scopes {
				s := strings.TrimSpace(rawScope)
				if s == "" || s == "*" {
					problem.Write(c, problem.BadRequest("INVALID_SCOPES", "Bad Request", "invalid or wildcard scope"))
					return
				}
				if !p.HasScope(s) {
					problem.Write(c, problem.Forbidden("FORBIDDEN_SCOPE", "Forbidden", "cannot grant scope not held by caller"))
					return
				}
				if p.Role == "mailbox_user" && !isMailboxSafePATScope(s) {
					problem.Write(c, problem.Forbidden("FORBIDDEN_SCOPE", "Forbidden", "scope not allowed for mailbox_user"))
					return
				}
				cleanScopes = append(cleanScopes, s)
			}
			req.Scopes = cleanScopes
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
			if isSelectedDomainAdmin(p) {
				allowedMailboxes, err := allowedMailboxSetForPrincipal(c.Request.Context(), deps.Admin, p, tenantID)
				if err != nil {
					writeDomainError(c, err)
					return
				}
				if mailboxID <= 0 || !allowedMailboxes[mailboxID] {
					writeForbidden(c)
					return
				}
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
				if isSelectedDomainAdmin(p) {
					allowedMailboxes, listErr := allowedMailboxSetForPrincipal(c.Request.Context(), deps.Admin, p, p.TenantID)
					if listErr != nil {
						writeDomainError(c, listErr)
						return
					}
					items, listErr := deps.PATs.List(c.Request.Context(), p.TenantID)
					if listErr != nil {
						writeDomainError(c, listErr)
						return
					}
					var target *pat.PAT
					for _, item := range items {
						if item != nil && item.ID == id {
							target = item
							break
						}
					}
					if target == nil {
						writeDomainError(c, pat.ErrNotFound)
						return
					}
					if !allowedMailboxes[target.MailboxID] {
						writeForbidden(c)
						return
					}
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
			c.Data(http.StatusOK, "application/samlmetadata+xml", meta)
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
				switch {
				case p.SubType != "":
					req.SubType = p.SubType
				case isAdminRole(p) && p.UserID > 0 && p.MailboxID <= 0:
					req.SubType = oauth.SubTypeAdmin
				default:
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
			forwardExternalMailPluginCall(c, deps, p, http.MethodGet, "/v1/external/oauth/apps", nil)
		})
		authed.PUT("/admin/external-oauth-apps", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("oauth:write") {
				writeForbidden(c)
				return
			}
			rawBody, err := io.ReadAll(io.LimitReader(c.Request.Body, 1<<20))
			if err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			forwardExternalMailPluginCall(c, deps, p, http.MethodPut, "/v1/external/oauth/apps", rawBody)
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

	// Plugins & Marketplace (WASM v2 generic endpoints).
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
			out := make([]gin.H, 0, len(allPlugins))
			for _, pl := range allPlugins {
				if v2, err := deps.Plugins.GetPlugin(c.Request.Context(), pl.ID); err == nil {
					pl = v2
				}
				var maskedCfg map[string]any
				if plain, decErr := deps.Plugins.GetPluginConfigDecrypted(c.Request.Context(), pl.ID, deps.PluginConfigPepper); decErr == nil && len(plain) > 0 {
					if maskedRaw, _, mErr := plugin.MaskConfigSecrets(pl.Manifest.ConfigSchema, plain); mErr == nil {
						_ = json.Unmarshal(maskedRaw, &maskedCfg)
					}
				} else if deps.PluginHost != nil && deps.PluginHost.Store != nil {
					if selfCfg, sErr := deps.PluginHost.Store.GetPluginConfig(c.Request.Context(), pl.ID); sErr == nil && selfCfg.Config != nil {
						if raw, mErr := json.Marshal(selfCfg.Config); mErr == nil {
							if maskedRaw, _, maskErr := plugin.MaskConfigSecrets(pl.Manifest.ConfigSchema, raw); maskErr == nil {
								_ = json.Unmarshal(maskedRaw, &maskedCfg)
							}
						}
					}
				}
				if maskedCfg == nil {
					maskedCfg = map[string]any{}
				}
				item := gin.H{
					"id":                          pl.ID,
					"plugin_id":                   pl.ID,
					"version":                     pl.Version,
					"active_version":              pl.ActiveVersion,
					"publisher":                   pl.Publisher,
					"image_digest":                pl.ImageDigest,
					"manifest":                    pl.Manifest,
					"config":                      maskedCfg,
					"approved_by_operator":        pl.ApprovedByOperator,
					"enabled":                     pl.Enabled,
					"approved_scopes":             pl.ApprovedScopes,
					"approved_hosts":              pl.ApprovedHosts,
					"approved_host_capabilities":  pl.ApprovedHostCapabilities,
					"status":                      pl.Status,
					"last_error":                  pl.LastError,
					"incompatible_reason":         pl.IncompatibleReason,
					"checked_core_version":        pl.CheckedCoreVersion,
					"was_enabled_before_incompat": pl.WasEnabledBeforeIncompat,
					"domain_scope":                pl.DomainScope,
					"auto_update":                 pl.AutoUpdate,
					"install_source":              pl.InstallSource,
					"warning_untested":            pl.WarningUntested,
					"installed_at":                pl.InstalledAt,
					"updated_at":                  pl.UpdatedAt,
				}
				if len(pl.Manifest.UserSettingsSchema) > 0 {
					item["user_settings_schema"] = pl.Manifest.UserSettingsSchema
				}
				if pl.Manifest.NavPlacement != "" {
					item["nav_placement"] = pl.Manifest.NavPlacement
				}
				if len(pl.Manifest.ConsoleMenus) > 0 {
					item["console_menus"] = pl.Manifest.ConsoleMenus
				}
				if len(pl.Manifest.CommandActions) > 0 {
					item["command_actions"] = pl.Manifest.CommandActions
				}
				if len(pl.Manifest.HomeWidgets) > 0 {
					item["home_widgets"] = pl.Manifest.HomeWidgets
				}
				if pl.PendingPermissionDiff != nil {
					item["permission_diff"] = pl.PendingPermissionDiff
				}
				out = append(out, item)
			}
			c.JSON(http.StatusOK, gin.H{"plugins": out, "dev_mode": plugin.IsExtensionDevMode()})
		})

		authed.POST("/plugins/inspect", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("plugins:write") {
				writeForbidden(c)
				return
			}
			if deps.Plugins == nil {
				problem.Write(c, problem.New(http.StatusServiceUnavailable, "PLUGIN_UNAVAILABLE", "Service Unavailable", "plugin service is not configured"))
				return
			}
			var req struct {
				PackageB64 string `json:"package_b64"`
			}
			if err := c.ShouldBindJSON(&req); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			if strings.TrimSpace(req.PackageB64) == "" {
				problem.Write(c, problem.BadRequest("PACKAGE_REQUIRED", "Bad Request", "package_b64 is required"))
				return
			}
			archiveBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(req.PackageB64))
			if err != nil {
				problem.Write(c, problem.BadRequest("INVALID_PACKAGE", "Bad Request", "invalid base64 package_b64"))
				return
			}
			res, err := deps.Plugins.InspectPackage(c.Request.Context(), archiveBytes)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, res)
		})

		authed.POST("/plugins", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !isSuperAdmin(p) || !p.HasScope("plugins:write") {
				writeForbidden(c)
				return
			}
			authMethod, ok := requireStepUp(c, deps)
			if !ok {
				return
			}
			var req struct {
				PackageB64           string   `json:"package_b64"`
				AllowUnsigned        bool     `json:"allow_unsigned"`
				ForceInstallDisabled bool     `json:"force_install_disabled"`
				AutoEnable           bool     `json:"auto_enable"`
				ApprovedScopes       []string `json:"approved_scopes"`
				ApprovedHosts        []string `json:"approved_hosts"`
			}
			if err := c.ShouldBindJSON(&req); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			if req.AllowUnsigned {
				problem.Write(c, problem.Forbidden("FORBIDDEN", "Forbidden", "unsigned packages are not permitted via web console upload; use urmailctl plugin install --allow-unsigned in development mode"))
				return
			}
			if strings.TrimSpace(req.PackageB64) == "" {
				problem.Write(c, problem.BadRequest("PACKAGE_REQUIRED", "Bad Request", "package_b64 is required"))
				return
			}
			archiveBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(req.PackageB64))
			if err != nil {
				problem.Write(c, problem.BadRequest("INVALID_PACKAGE", "Bad Request", "invalid base64 package_b64"))
				return
			}
			pkg, err := deps.Plugins.InstallPackageWithOptions(c.Request.Context(), archiveBytes, plugin.InstallPackageOptions{
				AllowUnsigned:        req.AllowUnsigned,
				ForceInstallDisabled: req.ForceInstallDisabled,
				InstallSource:        "upload",
			})
			if err != nil {
				writeDomainError(c, err)
				return
			}
			if deps.PluginAuditor != nil {
				deps.PluginAuditor.LogPluginAction(c.Request.Context(), p.UserID, p.TenantID, "install", pkg.PluginID, pkg.Digest, authMethod, "")
			}
			if req.AutoEnable {
				rec, enabled, enableErr := autoEnableInstalledPlugin(c.Request.Context(), deps, p, pkg, req.ApprovedScopes, req.ApprovedHosts, authMethod)
				resp := gin.H{"plugin": rec, "package": pkg, "enabled": enabled}
				if enableErr != "" {
					resp["enable_error"] = enableErr
				}
				c.JSON(http.StatusCreated, resp)
				return
			}
			c.JSON(http.StatusCreated, gin.H{"package": pkg})
		})

		authed.POST("/plugins/:id/enable", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("plugins:write") {
				writeForbidden(c)
				return
			}
			authMethod, ok := requireStepUp(c, deps)
			if !ok {
				return
			}
			pluginID := strings.TrimSpace(c.Param("id"))
			if pluginID == "" {
				problem.Write(c, problem.BadRequest("INVALID_ID", "Bad Request", "invalid plugin id"))
				return
			}
			var req struct {
				ApprovedScopes           []string              `json:"approved_scopes"`
				ApprovedHosts            []string              `json:"approved_hosts"`
				ApprovedHostCapabilities []string              `json:"approved_host_capabilities"`
				ApprovedHooks            []plugin.HookManifest `json:"approved_hooks"`
			}
			_ = c.ShouldBindJSON(&req)
			rec, err := deps.Plugins.EnablePluginWithOptions(c.Request.Context(), pluginID, plugin.EnablePluginOptions{
				ApprovedScopes:           req.ApprovedScopes,
				ApprovedHosts:            req.ApprovedHosts,
				ApprovedHostCapabilities: req.ApprovedHostCapabilities,
				ApprovedHooks:            req.ApprovedHooks,
			})
			if err != nil {
				writeDomainError(c, err)
				return
			}
			if deps.PluginAuditor != nil {
				deps.PluginAuditor.LogPluginAction(c.Request.Context(), p.UserID, p.TenantID, "enable", rec.ID, rec.ActiveVersion, authMethod, "")
			}
			c.JSON(http.StatusOK, gin.H{"plugin": rec})
		})

		authed.POST("/plugins/:id/restore", func(c *gin.Context) {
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
			pl, err := deps.Plugins.GetPlugin(c.Request.Context(), pluginID)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			var req struct {
				ApproveExpanded          bool     `json:"approve_expanded"`
				ApprovedScopes           []string `json:"approved_scopes"`
				ApprovedHosts            []string `json:"approved_hosts"`
				ApprovedHostCapabilities []string `json:"approved_host_capabilities"`
			}
			if c.Request.Body != nil && c.Request.ContentLength != 0 {
				if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
					problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
					return
				}
			}
			var authMethod string
			switch pl.Status {
			case plugin.StatusPendingReapproval:
				var ok bool
				authMethod, ok = requireStepUp(c, deps)
				if !ok {
					return
				}
				if !req.ApproveExpanded {
					problem.Write(c, problem.BadRequest("REAPPROVAL_REQUIRED", "Bad Request", "approve_expanded=true is required to restore plugin with expanded permissions"))
					return
				}
			case plugin.StatusReadyToRestore:
				// One-click restore permitted without step-up when no permissions expanded.
			}
			approvedScopes := req.ApprovedScopes
			if len(approvedScopes) == 0 {
				seen := make(map[string]struct{}, len(pl.Manifest.Scopes)+len(pl.Manifest.DelegatedScopes))
				for _, sc := range pl.Manifest.Scopes {
					if _, exists := seen[sc]; !exists {
						seen[sc] = struct{}{}
						approvedScopes = append(approvedScopes, sc)
					}
				}
				for _, sc := range pl.Manifest.DelegatedScopes {
					if _, exists := seen[sc]; !exists {
						seen[sc] = struct{}{}
						approvedScopes = append(approvedScopes, sc)
					}
				}
			}
			approvedHosts := req.ApprovedHosts
			if len(approvedHosts) == 0 {
				approvedHosts = pl.Manifest.AllowedHosts
			}
			approvedHostCaps := req.ApprovedHostCapabilities
			if len(approvedHostCaps) == 0 {
				approvedHostCaps = pl.Manifest.EffectiveHostCapabilities()
			}
			rec, err := deps.Plugins.RestorePlugin(c.Request.Context(), pluginID, req.ApproveExpanded, approvedScopes, approvedHosts, approvedHostCaps)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			if deps.PluginAuditor != nil {
				deps.PluginAuditor.LogPluginAction(c.Request.Context(), p.UserID, p.TenantID, "restore", rec.ID, rec.ActiveVersion, authMethod, "")
			}
			c.JSON(http.StatusOK, gin.H{"plugin": rec})
		})

		authed.GET("/plugins/safe-mode", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("plugins:read") {
				writeForbidden(c)
				return
			}
			stages, err := deps.Plugins.ListHookStageSafeModes(c.Request.Context())
			if err != nil {
				writeDomainError(c, err)
				return
			}
			if stages == nil {
				stages = []plugin.HookStageSafeModeRecord{}
			}
			c.JSON(http.StatusOK, gin.H{"stages": stages})
		})

		authed.POST("/plugins/safe-mode/:stage/ack", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("plugins:write") {
				writeForbidden(c)
				return
			}
			authMethod, ok := requireStepUp(c, deps)
			if !ok {
				return
			}
			stage := strings.TrimSpace(c.Param("stage"))
			if stage == "" {
				problem.Write(c, problem.BadRequest("INVALID_STAGE", "Bad Request", "stage is required"))
				return
			}
			if err := deps.Plugins.AckHookStageSafeMode(c.Request.Context(), stage, p.UserID); err != nil {
				writeDomainError(c, err)
				return
			}
			if deps.PluginAuditor != nil {
				deps.PluginAuditor.LogPluginAction(c.Request.Context(), p.UserID, p.TenantID, "safe_mode_ack", stage, "", authMethod, "")
			}
			c.JSON(http.StatusOK, gin.H{"stage": stage, "acked": true})
		})

		authed.POST("/plugins/:id/disable", func(c *gin.Context) {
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
			rec, err := deps.Plugins.DisablePlugin(c.Request.Context(), pluginID)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			if deps.PluginAuditor != nil {
				deps.PluginAuditor.LogPluginAction(c.Request.Context(), p.UserID, p.TenantID, "disable", rec.ID, rec.ActiveVersion, "", "")
			}
			c.JSON(http.StatusOK, gin.H{"plugin": rec})
		})

		authed.POST("/plugins/:id/approve", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("plugins:write") {
				writeForbidden(c)
				return
			}
			authMethod, ok := requireStepUp(c, deps)
			if !ok {
				return
			}
			pluginID := strings.TrimSpace(c.Param("id"))
			if pluginID == "" {
				problem.Write(c, problem.BadRequest("INVALID_ID", "Bad Request", "invalid plugin id"))
				return
			}
			var req struct {
				Enabled        *bool    `json:"enabled"`
				ApprovedScopes []string `json:"approved_scopes"`
				ApprovedHosts  []string `json:"approved_hosts"`
			}
			_ = c.ShouldBindJSON(&req)
			enable := true
			if req.Enabled != nil {
				enable = *req.Enabled
			}
			var (
				rec plugin.PluginRecord
				err error
			)
			if enable {
				rec, err = deps.Plugins.EnablePlugin(c.Request.Context(), pluginID, req.ApprovedScopes, req.ApprovedHosts)
			} else {
				rec, err = deps.Plugins.DisablePlugin(c.Request.Context(), pluginID)
			}
			if errors.Is(err, plugin.ErrV2StoreUnsupported) {
				rec, err = deps.Plugins.ApprovePlugin(c.Request.Context(), pluginID, enable)
			}
			if err != nil {
				writeDomainError(c, err)
				return
			}
			if deps.PluginAuditor != nil {
				deps.PluginAuditor.LogPluginAction(c.Request.Context(), p.UserID, p.TenantID, "approve", rec.ID, rec.ImageDigest, authMethod, "")
			}
			c.JSON(http.StatusOK, gin.H{"plugin": rec})
		})

		authed.GET("/plugins/:id/packages", func(c *gin.Context) {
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
			pkgs, err := deps.Plugins.ListPackages(c.Request.Context(), pluginID)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"packages": pkgs})
		})

		authed.POST("/plugins/:id/rollback", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("plugins:write") {
				writeForbidden(c)
				return
			}
			authMethod, ok := requireStepUp(c, deps)
			if !ok {
				return
			}
			pluginID := strings.TrimSpace(c.Param("id"))
			if pluginID == "" {
				problem.Write(c, problem.BadRequest("INVALID_ID", "Bad Request", "invalid plugin id"))
				return
			}
			var req struct {
				Version string `json:"version" binding:"required"`
			}
			if err := c.ShouldBindJSON(&req); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			rec, err := deps.Plugins.RollbackPlugin(c.Request.Context(), pluginID, strings.TrimSpace(req.Version))
			if err != nil {
				writeDomainError(c, err)
				return
			}
			if deps.PluginAuditor != nil {
				deps.PluginAuditor.LogPluginAction(c.Request.Context(), p.UserID, p.TenantID, "rollback", rec.ID, rec.ActiveVersion, authMethod, "")
			}
			c.JSON(http.StatusOK, gin.H{"plugin": rec})
		})

		authed.GET("/plugins/:id/status", func(c *gin.Context) {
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
			rec, err := deps.Plugins.GetPlugin(c.Request.Context(), pluginID)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{
				"plugin_id":       rec.ID,
				"active_version":  rec.ActiveVersion,
				"enabled":         rec.Enabled,
				"status":          rec.Status,
				"last_error":      rec.LastError,
				"approved_scopes": rec.ApprovedScopes,
				"approved_hosts":  rec.ApprovedHosts,
			})
		})

		authed.GET("/plugins/:id/config", func(c *gin.Context) {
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
			rec, err := deps.Plugins.GetPlugin(c.Request.Context(), pluginID)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			plainCfg, decErr := deps.Plugins.GetPluginConfigDecrypted(c.Request.Context(), pluginID, deps.PluginConfigPepper)
			if decErr != nil {
				plainCfg = json.RawMessage(`{}`)
				if deps.PluginHost != nil && deps.PluginHost.Store != nil {
					if selfCfg, sErr := deps.PluginHost.Store.GetPluginConfig(c.Request.Context(), pluginID); sErr == nil && selfCfg.Config != nil {
						if raw, mErr := json.Marshal(selfCfg.Config); mErr == nil {
							plainCfg = raw
							decErr = nil
						}
					}
				}
			}
			masked, configured, err := plugin.MaskConfigSecrets(rec.Manifest.ConfigSchema, plainCfg)
			if err != nil {
				masked = json.RawMessage(`{}`)
				configured = map[string]bool{}
			}
			resp := gin.H{
				"plugin_id":          pluginID,
				"config":             masked,
				"configured_secrets": configured,
			}
			if decErr != nil {
				resp["decryption_reset_required"] = true
			}
			c.JSON(http.StatusOK, resp)
		})

		authed.PUT("/plugins/:id/config", func(c *gin.Context) {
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
			rawBody, err := io.ReadAll(io.LimitReader(c.Request.Body, 1<<20))
			if err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			masked, configured, err := deps.Plugins.UpdatePluginConfig(c.Request.Context(), pluginID, deps.PluginConfigPepper, rawBody)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			if deps.PluginAuditor != nil {
				deps.PluginAuditor.LogPluginAction(c.Request.Context(), p.UserID, p.TenantID, "config_update", pluginID, "", "", "")
			}
			c.JSON(http.StatusOK, gin.H{
				"plugin_id":          pluginID,
				"config":             masked,
				"configured_secrets": configured,
			})
		})

		authed.POST("/plugins/:id/actions/:action_id", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("plugins:write") {
				writeForbidden(c)
				return
			}
			pluginID := strings.TrimSpace(c.Param("id"))
			actionID := strings.TrimSpace(c.Param("action_id"))
			if pluginID == "" || actionID == "" {
				problem.Write(c, problem.BadRequest("INVALID_ID", "Bad Request", "invalid plugin or action id"))
				return
			}
			rec, err := deps.Plugins.GetPlugin(c.Request.Context(), pluginID)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			actionDeclared := false
			for _, act := range rec.Manifest.Actions {
				if act.ID == actionID {
					actionDeclared = true
					break
				}
			}
			if !actionDeclared {
				problem.Write(c, problem.NotFound("ACTION_NOT_FOUND", "Not Found", "plugin action not declared in manifest"))
				return
			}
			rawBody, _ := io.ReadAll(io.LimitReader(c.Request.Body, 256<<10))
			if len(bytes.TrimSpace(rawBody)) == 0 {
				rawBody = []byte(`{}`)
			}
			result, statusCode, err := forwardPluginActionToHost(c.Request.Context(), deps, pluginID, actionID, rawBody)
			if err != nil {
				problem.Write(c, problem.New(http.StatusBadGateway, "PLUGIN_HOST_ERROR", "Bad Gateway", err.Error()))
				return
			}
			if deps.PluginAuditor != nil {
				deps.PluginAuditor.LogPluginAction(c.Request.Context(), p.UserID, p.TenantID, "action:"+actionID, pluginID, "", "", "")
			}
			c.Data(statusCode, "application/json; charset=utf-8", result)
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
			purgeData := parseBoolQuery(c.Query("purge_data"))
			if err := deps.Plugins.UninstallPluginWithOptions(c.Request.Context(), pluginID, plugin.UninstallOptions{PurgeData: purgeData}); err != nil {
				writeDomainError(c, err)
				return
			}
			if deps.PluginAuditor != nil {
				deps.PluginAuditor.LogPluginAction(c.Request.Context(), p.UserID, p.TenantID, "uninstall", pluginID, "", authMethod, "")
			}
			c.Status(http.StatusNoContent)
		})

		authed.GET("/plugins/trusted-publishers", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("plugins:read") {
				writeForbidden(c)
				return
			}
			pubs, err := deps.Plugins.ListTrustedPublishers(c.Request.Context())
			if err != nil {
				writeDomainError(c, err)
				return
			}
			if pubs == nil {
				pubs = []plugin.TrustedPublisherRecord{}
			}
			c.JSON(http.StatusOK, gin.H{"publishers": pubs})
		})

		authed.POST("/plugins/trusted-publishers", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !isSuperAdmin(p) || !p.HasScope("plugins:write") {
				writeForbidden(c)
				return
			}
			authMethod, ok := requireStepUp(c, deps)
			if !ok {
				return
			}
			var req struct {
				Publisher    string `json:"publisher" binding:"required"`
				PublicKeyB64 string `json:"public_key_b64" binding:"required"`
			}
			if err := c.ShouldBindJSON(&req); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			rec, err := deps.Plugins.AddTrustedPublisherWithActor(c.Request.Context(), req.Publisher, req.PublicKeyB64, false, &p.UserID)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			if deps.PluginAuditor != nil {
				deps.PluginAuditor.LogPluginAction(c.Request.Context(), p.UserID, p.TenantID, "trusted_publisher_add", rec.Publisher, rec.PublicKeyB64, authMethod, "")
			}
			c.JSON(http.StatusCreated, gin.H{"publisher": rec})
		})

		authed.POST("/plugins/trusted-publishers/:publisher/revoke", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !isSuperAdmin(p) || !p.HasScope("plugins:write") {
				writeForbidden(c)
				return
			}
			authMethod, ok := requireStepUp(c, deps)
			if !ok {
				return
			}
			publisher := strings.TrimSpace(c.Param("publisher"))
			if publisher == "" {
				problem.Write(c, problem.BadRequest("INVALID_PUBLISHER", "Bad Request", "publisher is required"))
				return
			}
			disabledIDs, err := deps.Plugins.RevokeTrustedPublisher(c.Request.Context(), publisher)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			if disabledIDs == nil {
				disabledIDs = []string{}
			}
			if deps.PluginAuditor != nil {
				deps.PluginAuditor.LogPluginAction(c.Request.Context(), p.UserID, p.TenantID, "trusted_publisher_revoke", publisher, "", authMethod, "")
			}
			c.JSON(http.StatusOK, gin.H{"publisher": publisher, "revoked": true, "disabled_plugins": disabledIDs})
		})

		authed.GET("/catalog/entries", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || (!p.HasScope("plugins:read") && !p.HasScope("appearance:read")) {
				writeForbidden(c)
				return
			}
			if deps.Catalog == nil {
				problem.Write(c, problem.New(http.StatusServiceUnavailable, "CATALOG_UNAVAILABLE", "Service Unavailable", "catalog service is not configured"))
				return
			}
			kindFilter := strings.TrimSpace(c.DefaultQuery("kind", "all"))
			if kindFilter != "all" && kindFilter != catalog.KindPlugin && kindFilter != catalog.KindTheme {
				problem.Write(c, problem.BadRequest("INVALID_KIND", "Bad Request", "kind must be plugin, theme, or all"))
				return
			}

			installedPlugins := make(map[string]plugin.PluginRecord)
			if deps.Plugins != nil && (kindFilter == "all" || kindFilter == catalog.KindPlugin) {
				list, err := deps.Plugins.ListPlugins(c.Request.Context())
				if err != nil {
					writeDomainError(c, err)
					return
				}
				for _, pl := range list {
					installedPlugins[pl.ID] = pl
				}
			}
			installedThemes := make(map[string]theme.ThemeRecord)
			if deps.Themes != nil && (kindFilter == "all" || kindFilter == catalog.KindTheme) {
				list, err := deps.Themes.ListThemes(c.Request.Context())
				if err != nil {
					writeDomainError(c, err)
					return
				}
				for _, th := range list {
					installedThemes[th.ID] = th
				}
			}

			sources, err := deps.Catalog.ListSources(c.Request.Context())
			if err != nil {
				writeDomainError(c, err)
				return
			}
			core := contracts.CurrentCoreContracts(normalizeCoreVersion(s.coreVersion))
			entries := make([]catalogEntryItem, 0)
			for _, src := range sources {
				if !src.Enabled {
					continue
				}
				idx, idxErr := loadVerifiedCatalogIndex(c.Request.Context(), deps.Catalog, src)
				if idxErr != nil || idx == nil {
					continue
				}
				if kindFilter == "all" || kindFilter == catalog.KindPlugin {
					for _, item := range idx.Plugins {
						item.Kind = catalog.KindPlugin
						pl, isInst := installedPlugins[item.ID]
						var instVer string
						var incompat bool
						if isInst {
							instVer = pl.Version
							incompat = pl.Status == plugin.StatusDisabledIncompatible
						}
						entries = append(entries, buildCatalogEntryItem(src, catalog.KindPlugin, item, isInst, instVer, incompat, core))
					}
				}
				if kindFilter == "all" || kindFilter == catalog.KindTheme {
					for _, item := range idx.Themes {
						item.Kind = catalog.KindTheme
						th, isInst := installedThemes[item.ID]
						var instVer string
						var incompat bool
						if isInst {
							instVer = th.ActiveVersion
							incompat = th.Status == theme.StatusDisabledIncompatible
						}
						entries = append(entries, buildCatalogEntryItem(src, catalog.KindTheme, item, isInst, instVer, incompat, core))
					}
				}
			}
			c.JSON(http.StatusOK, gin.H{
				"entries":        entries,
				"last_synced_at": latestCatalogSyncedAt(sources),
			})
		})

		authed.POST("/catalog/sync-all", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || (!p.HasScope("plugins:write") && !p.HasScope("appearance:write")) {
				writeForbidden(c)
				return
			}
			if deps.Catalog == nil {
				problem.Write(c, problem.New(http.StatusServiceUnavailable, "CATALOG_UNAVAILABLE", "Service Unavailable", "catalog service is not configured"))
				return
			}
			sources, err := deps.Catalog.ListSources(c.Request.Context())
			if err != nil {
				writeDomainError(c, err)
				return
			}
			synced := 0
			failed := 0
			syncErrors := make([]gin.H, 0)
			for _, src := range sources {
				if !src.Enabled {
					continue
				}
				if _, syncErr := deps.Catalog.SyncSource(c.Request.Context(), src.ID); syncErr != nil {
					failed++
					syncErrors = append(syncErrors, gin.H{
						"source_id": src.ID,
						"name":      src.Name,
						"error":     syncErr.Error(),
					})
					continue
				}
				synced++
			}
			updatedSources, listErr := deps.Catalog.ListSources(c.Request.Context())
			lastSynced := ""
			if listErr == nil {
				lastSynced = latestCatalogSyncedAt(updatedSources)
			} else {
				lastSynced = latestCatalogSyncedAt(sources)
			}
			c.JSON(http.StatusOK, gin.H{
				"synced":         synced,
				"failed":         failed,
				"errors":         syncErrors,
				"last_synced_at": lastSynced,
			})
		})

		authed.POST("/plugins/install-from-catalog", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !isSuperAdmin(p) || !p.HasScope("plugins:write") {
				writeForbidden(c)
				return
			}
			authMethod, ok := requireStepUp(c, deps)
			if !ok {
				return
			}
			if deps.Catalog == nil {
				problem.Write(c, problem.New(http.StatusServiceUnavailable, "CATALOG_UNAVAILABLE", "Service Unavailable", "catalog service is not configured"))
				return
			}
			if deps.Plugins == nil {
				problem.Write(c, problem.New(http.StatusServiceUnavailable, "PLUGIN_UNAVAILABLE", "Service Unavailable", "plugin service is not configured"))
				return
			}
			var req struct {
				catalogInstallRequest
				AutoEnable     bool     `json:"auto_enable"`
				ApprovedScopes []string `json:"approved_scopes"`
				ApprovedHosts  []string `json:"approved_hosts"`
			}
			if err := c.ShouldBindJSON(&req); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			rel, ok := resolveCatalogReleaseForRequest(c, deps.Catalog, req.catalogInstallRequest, catalog.KindPlugin)
			if !ok {
				return
			}
			archiveBytes, err := deps.Catalog.DownloadRelease(c.Request.Context(), rel)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			pkg, err := deps.Plugins.InstallPackageWithOptions(c.Request.Context(), archiveBytes, plugin.InstallPackageOptions{
				AllowUnsigned:   false,
				InstallSource:   "catalog",
				RejectDowngrade: true,
			})
			if err != nil {
				writeDomainError(c, err)
				return
			}
			if deps.PluginAuditor != nil {
				deps.PluginAuditor.LogPluginAction(c.Request.Context(), p.UserID, p.TenantID, "install_from_catalog", pkg.PluginID, pkg.Digest, authMethod, pkg.Version)
			}
			if req.AutoEnable {
				rec, enabled, enableErr := autoEnableInstalledPlugin(c.Request.Context(), deps, p, pkg, req.ApprovedScopes, req.ApprovedHosts, authMethod)
				resp := gin.H{"plugin": rec, "package": pkg, "enabled": enabled}
				if enableErr != "" {
					resp["enable_error"] = enableErr
				}
				c.JSON(http.StatusCreated, resp)
				return
			}
			rec, err := deps.Plugins.GetPlugin(c.Request.Context(), pkg.PluginID)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusCreated, gin.H{"plugin": rec, "package": pkg})
		})

		authed.POST("/themes/install-from-catalog", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !isSuperAdmin(p) || (!p.HasScope("appearance:write") && !p.HasScope("plugins:write")) {
				writeForbidden(c)
				return
			}
			authMethod, ok := requireStepUp(c, deps)
			if !ok {
				return
			}
			if deps.Catalog == nil {
				problem.Write(c, problem.New(http.StatusServiceUnavailable, "CATALOG_UNAVAILABLE", "Service Unavailable", "catalog service is not configured"))
				return
			}
			if deps.Themes == nil {
				problem.Write(c, problem.New(http.StatusServiceUnavailable, "THEME_UNAVAILABLE", "Service Unavailable", "theme service is not configured"))
				return
			}
			var req catalogInstallRequest
			if err := c.ShouldBindJSON(&req); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			rel, ok := resolveCatalogReleaseForRequest(c, deps.Catalog, req, catalog.KindTheme)
			if !ok {
				return
			}
			archiveBytes, err := deps.Catalog.DownloadRelease(c.Request.Context(), rel)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			pkg, err := deps.Themes.InstallPackageWithOptions(c.Request.Context(), archiveBytes, theme.InstallPackageOptions{
				AllowUnsigned:   false,
				InstallSource:   "catalog",
				RejectDowngrade: true,
			})
			if err != nil {
				writeDomainError(c, err)
				return
			}
			if deps.PluginAuditor != nil {
				deps.PluginAuditor.LogPluginAction(c.Request.Context(), p.UserID, p.TenantID, "theme_install_from_catalog", pkg.ThemeID, pkg.Digest, authMethod, pkg.Version)
			}
			rec, err := deps.Themes.GetTheme(c.Request.Context(), pkg.ThemeID)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusCreated, gin.H{"theme": rec, "package": pkg})
		})

		authed.GET("/plugins/catalog-sources", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("plugins:read") {
				writeForbidden(c)
				return
			}
			if deps.Catalog == nil {
				problem.Write(c, problem.New(http.StatusServiceUnavailable, "CATALOG_UNAVAILABLE", "Service Unavailable", "catalog service is not configured"))
				return
			}
			sources, err := deps.Catalog.ListSources(c.Request.Context())
			if err != nil {
				writeDomainError(c, err)
				return
			}
			if sources == nil {
				sources = []catalog.SourceRecord{}
			}
			c.JSON(http.StatusOK, gin.H{"sources": sources})
		})

		authed.POST("/plugins/catalog-sources", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("plugins:write") {
				writeForbidden(c)
				return
			}
			authMethod, ok := requireStepUp(c, deps)
			if !ok {
				return
			}
			if deps.Catalog == nil {
				problem.Write(c, problem.New(http.StatusServiceUnavailable, "CATALOG_UNAVAILABLE", "Service Unavailable", "catalog service is not configured"))
				return
			}
			var req struct {
				Name         string `json:"name" binding:"required"`
				IndexURL     string `json:"index_url" binding:"required"`
				Publisher    string `json:"publisher" binding:"required"`
				PublicKeyB64 string `json:"public_key_b64" binding:"required"`
				Enabled      *bool  `json:"enabled"`
			}
			if err := c.ShouldBindJSON(&req); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			enabled := true
			if req.Enabled != nil {
				enabled = *req.Enabled
			}
			src, err := deps.Catalog.AddSource(c.Request.Context(), catalog.SourceRecord{
				Name:         req.Name,
				IndexURL:     req.IndexURL,
				Publisher:    req.Publisher,
				PublicKeyB64: req.PublicKeyB64,
				Enabled:      enabled,
			})
			if err != nil {
				writeDomainError(c, err)
				return
			}
			if deps.PluginAuditor != nil {
				deps.PluginAuditor.LogPluginAction(c.Request.Context(), p.UserID, p.TenantID, "catalog_source_add", strconv.FormatInt(src.ID, 10), "", authMethod, src.Name)
			}
			c.JSON(http.StatusCreated, gin.H{"source": src})
		})

		authed.DELETE("/plugins/catalog-sources/:id", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("plugins:write") {
				writeForbidden(c)
				return
			}
			authMethod, ok := requireStepUp(c, deps)
			if !ok {
				return
			}
			if deps.Catalog == nil {
				problem.Write(c, problem.New(http.StatusServiceUnavailable, "CATALOG_UNAVAILABLE", "Service Unavailable", "catalog service is not configured"))
				return
			}
			id, err := strconv.ParseInt(strings.TrimSpace(c.Param("id")), 10, 64)
			if err != nil || id <= 0 {
				problem.Write(c, problem.BadRequest("INVALID_ID", "Bad Request", "invalid catalog source id"))
				return
			}
			if err := deps.Catalog.DeleteSource(c.Request.Context(), id); err != nil {
				writeDomainError(c, err)
				return
			}
			if deps.PluginAuditor != nil {
				deps.PluginAuditor.LogPluginAction(c.Request.Context(), p.UserID, p.TenantID, "catalog_source_delete", strconv.FormatInt(id, 10), "", authMethod, "")
			}
			c.Status(http.StatusNoContent)
		})

		authed.POST("/plugins/catalog-sources/:id/sync", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || (!p.HasScope("plugins:write") && !p.HasScope("appearance:write")) {
				writeForbidden(c)
				return
			}
			if deps.Catalog == nil {
				problem.Write(c, problem.New(http.StatusServiceUnavailable, "CATALOG_UNAVAILABLE", "Service Unavailable", "catalog service is not configured"))
				return
			}
			id, err := strconv.ParseInt(strings.TrimSpace(c.Param("id")), 10, 64)
			if err != nil || id <= 0 {
				problem.Write(c, problem.BadRequest("INVALID_ID", "Bad Request", "invalid catalog source id"))
				return
			}
			idx, err := deps.Catalog.SyncSource(c.Request.Context(), id)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"source_id": id, "index": idx})
		})

		authed.GET("/plugins/catalog-updates", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("plugins:read") {
				writeForbidden(c)
				return
			}
			if deps.Catalog == nil {
				problem.Write(c, problem.New(http.StatusServiceUnavailable, "CATALOG_UNAVAILABLE", "Service Unavailable", "catalog service is not configured"))
				return
			}
			allPlugins, err := deps.Plugins.ListPlugins(c.Request.Context())
			if err != nil {
				writeDomainError(c, err)
				return
			}
			installed := make([]catalog.InstalledSummary, 0, len(allPlugins))
			for _, pl := range allPlugins {
				perms := pl.Manifest.PermissionSnapshot()
				installed = append(installed, catalog.InstalledSummary{
					ID:           pl.ID,
					Kind:         catalog.KindPlugin,
					Version:      pl.Version,
					Incompatible: pl.Status == plugin.StatusDisabledIncompatible,
					Permissions:  &perms,
				})
			}
			if deps.Themes != nil {
				if allThemes, err := deps.Themes.ListThemes(c.Request.Context()); err == nil {
					for _, th := range allThemes {
						if th.IsBuiltin || theme.IsBuiltinThemeID(th.ID) {
							continue
						}
						installed = append(installed, catalog.InstalledSummary{
							ID:           th.ID,
							Kind:         catalog.KindTheme,
							Version:      th.ActiveVersion,
							Incompatible: th.Status == theme.StatusDisabledIncompatible,
						})
					}
				}
			}
			bundledDir := strings.TrimSpace(deps.BundledPluginsDir)
			if bundledDir == "" {
				bundledDir = catalog.DefaultBundledDir
			}
			core := contracts.CurrentCoreContracts(normalizeCoreVersion(s.coreVersion))
			updates, err := deps.Catalog.AvailableUpdates(c.Request.Context(), installed, core, bundledDir)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			if updates == nil {
				updates = []catalog.AvailableUpdate{}
			}
			c.JSON(http.StatusOK, gin.H{"updates": updates})
		})

		authed.POST("/plugins/:id/auto-update", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("plugins:write") {
				writeForbidden(c)
				return
			}
			if _, ok := requireStepUp(c, deps); !ok {
				return
			}
			pluginID := strings.TrimSpace(c.Param("id"))
			if pluginID == "" {
				problem.Write(c, problem.BadRequest("INVALID_ID", "Bad Request", "invalid plugin id"))
				return
			}
			var req struct {
				AutoUpdate bool `json:"auto_update"`
			}
			if err := c.ShouldBindJSON(&req); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			rec, err := deps.Plugins.SetPluginAutoUpdate(c.Request.Context(), pluginID, req.AutoUpdate)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"plugin": rec})
		})

		authed.POST("/plugins/:id/upgrade-from-catalog", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !isSuperAdmin(p) || !p.HasScope("plugins:write") {
				writeForbidden(c)
				return
			}
			authMethod, ok := requireStepUp(c, deps)
			if !ok {
				return
			}
			if deps.Catalog == nil {
				problem.Write(c, problem.New(http.StatusServiceUnavailable, "CATALOG_UNAVAILABLE", "Service Unavailable", "catalog service is not configured"))
				return
			}
			pluginID := strings.TrimSpace(c.Param("id"))
			if pluginID == "" {
				problem.Write(c, problem.BadRequest("INVALID_ID", "Bad Request", "invalid plugin id"))
				return
			}
			pl, err := deps.Plugins.GetPlugin(c.Request.Context(), pluginID)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			bundledDir := strings.TrimSpace(deps.BundledPluginsDir)
			if bundledDir == "" {
				bundledDir = catalog.DefaultBundledDir
			}
			core := contracts.CurrentCoreContracts(normalizeCoreVersion(s.coreVersion))
			updates, err := deps.Catalog.AvailableUpdates(c.Request.Context(), []catalog.InstalledSummary{{
				ID:           pl.ID,
				Kind:         catalog.KindPlugin,
				Version:      pl.Version,
				Incompatible: pl.Status == plugin.StatusDisabledIncompatible,
			}}, core, bundledDir)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			if len(updates) == 0 {
				problem.Write(c, problem.NotFound("UPDATE_NOT_FOUND", "Not Found", "no compatible catalog update available for plugin"))
				return
			}
			archiveBytes, err := deps.Catalog.DownloadRelease(c.Request.Context(), updates[0].Release)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			pkg, err := deps.Plugins.InstallPackageWithOptions(c.Request.Context(), archiveBytes, plugin.InstallPackageOptions{
				AllowUnsigned:   false,
				InstallSource:   "catalog",
				RejectDowngrade: true,
			})
			if err != nil {
				writeDomainError(c, err)
				return
			}
			if deps.PluginAuditor != nil {
				deps.PluginAuditor.LogPluginAction(c.Request.Context(), p.UserID, p.TenantID, "upgrade_from_catalog", pl.ID, pkg.Digest, authMethod, pkg.Version)
			}
			updated, err := deps.Plugins.GetPlugin(c.Request.Context(), pluginID)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"plugin": updated})
		})

		authed.POST("/themes/:id/upgrade-from-catalog", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !isSuperAdmin(p) || (!p.HasScope("plugins:write") && !p.HasScope("appearance:write")) {
				writeForbidden(c)
				return
			}
			authMethod, ok := requireStepUp(c, deps)
			if !ok {
				return
			}
			if deps.Catalog == nil || deps.Themes == nil {
				problem.Write(c, problem.New(http.StatusServiceUnavailable, "CATALOG_UNAVAILABLE", "Service Unavailable", "catalog or theme service is not configured"))
				return
			}
			themeID := strings.TrimSpace(c.Param("id"))
			if themeID == "" {
				problem.Write(c, problem.BadRequest("INVALID_ID", "Bad Request", "invalid theme id"))
				return
			}
			th, err := deps.Themes.GetTheme(c.Request.Context(), themeID)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			bundledDir := strings.TrimSpace(deps.BundledPluginsDir)
			if bundledDir == "" {
				bundledDir = catalog.DefaultBundledDir
			}
			core := contracts.CurrentCoreContracts(normalizeCoreVersion(s.coreVersion))
			updates, err := deps.Catalog.AvailableUpdates(c.Request.Context(), []catalog.InstalledSummary{{
				ID:           th.ID,
				Kind:         catalog.KindTheme,
				Version:      th.ActiveVersion,
				Incompatible: th.Status == theme.StatusDisabledIncompatible,
			}}, core, bundledDir)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			if len(updates) == 0 {
				problem.Write(c, problem.NotFound("UPDATE_NOT_FOUND", "Not Found", "no compatible catalog update available for theme"))
				return
			}
			archiveBytes, err := deps.Catalog.DownloadRelease(c.Request.Context(), updates[0].Release)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			pkg, err := deps.Themes.InstallPackageWithOptions(c.Request.Context(), archiveBytes, theme.InstallPackageOptions{
				AllowUnsigned:   false,
				InstallSource:   "catalog",
				RejectDowngrade: true,
			})
			if err != nil {
				writeDomainError(c, err)
				return
			}
			if deps.PluginAuditor != nil {
				deps.PluginAuditor.LogPluginAction(c.Request.Context(), p.UserID, p.TenantID, "theme_upgrade_from_catalog", th.ID, pkg.Digest, authMethod, pkg.Version)
			}
			updated, err := deps.Themes.GetTheme(c.Request.Context(), themeID)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"theme": updated})
		})

		authed.PUT("/plugins/:id/domain-scope", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("plugins:write") {
				writeForbidden(c)
				return
			}
			authMethod, ok := requireStepUp(c, deps)
			if !ok {
				return
			}
			pluginID := strings.TrimSpace(c.Param("id"))
			if pluginID == "" {
				problem.Write(c, problem.BadRequest("INVALID_ID", "Bad Request", "invalid plugin id"))
				return
			}
			var req struct {
				DomainScope string  `json:"domain_scope"`
				DomainIDs   []int64 `json:"domain_ids"`
			}
			if err := c.ShouldBindJSON(&req); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			rec, err := deps.Plugins.SetPluginDomainScope(c.Request.Context(), pluginID, strings.TrimSpace(req.DomainScope), req.DomainIDs)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			if deps.PluginAuditor != nil {
				deps.PluginAuditor.LogPluginAction(c.Request.Context(), p.UserID, p.TenantID, "domain_scope_update", rec.ID, rec.ActiveVersion, authMethod, rec.DomainScope)
			}
			c.JSON(http.StatusOK, gin.H{"plugin": rec})
		})

		authed.GET("/plugins/capabilities", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("plugins:read") {
				writeForbidden(c)
				return
			}
			var domainID int64
			if rawDom := strings.TrimSpace(c.Query("domain_id")); rawDom != "" {
				parsed, err := strconv.ParseInt(rawDom, 10, 64)
				if err != nil || parsed < 0 {
					problem.Write(c, problem.BadRequest("INVALID_DOMAIN_ID", "Bad Request", "invalid domain_id"))
					return
				}
				domainID = parsed
			}
			providers, err := deps.Plugins.ListCapabilityProviders(c.Request.Context(), strings.TrimSpace(c.Query("capability")), domainID)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			if providers == nil {
				providers = []plugin.CapabilityProviderRecord{}
			}
			c.JSON(http.StatusOK, gin.H{"providers": providers})
		})

		authed.PUT("/plugins/capabilities/:capability/default", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("plugins:write") {
				writeForbidden(c)
				return
			}
			capability := strings.TrimSpace(c.Param("capability"))
			if capability == "" {
				problem.Write(c, problem.BadRequest("INVALID_CAPABILITY", "Bad Request", "capability is required"))
				return
			}
			var req struct {
				PluginID string `json:"plugin_id"`
			}
			if err := c.ShouldBindJSON(&req); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			pluginID := strings.TrimSpace(req.PluginID)
			if err := deps.Plugins.SetDefaultCapabilityProvider(c.Request.Context(), capability, pluginID); err != nil {
				writeDomainError(c, err)
				return
			}
			if deps.PluginAuditor != nil {
				deps.PluginAuditor.LogPluginAction(c.Request.Context(), p.UserID, p.TenantID, "capability_default_set", pluginID, "", "", capability)
			}
			c.JSON(http.StatusOK, gin.H{"capability": capability, "plugin_id": pluginID})
		})
	}
	if deps.Themes != nil || deps.Plugins != nil {
		authed.GET("/themes", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("plugins:read") {
				writeForbidden(c)
				return
			}
			if deps.Themes == nil {
				problem.Write(c, problem.New(http.StatusServiceUnavailable, "THEME_UNAVAILABLE", "Service Unavailable", "theme service is not configured"))
				return
			}
			themes, err := deps.Themes.ListThemes(c.Request.Context())
			if err != nil {
				writeDomainError(c, err)
				return
			}
			if themes == nil {
				themes = []theme.ThemeRecord{}
			}
			c.JSON(http.StatusOK, gin.H{"themes": themes})
		})

		authed.POST("/themes/inspect", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || (!p.HasScope("appearance:write") && !p.HasScope("plugins:write")) {
				writeForbidden(c)
				return
			}
			if deps.Themes == nil {
				problem.Write(c, problem.New(http.StatusServiceUnavailable, "THEME_UNAVAILABLE", "Service Unavailable", "theme service is not configured"))
				return
			}
			var req struct {
				PackageB64 string `json:"package_b64"`
			}
			if err := c.ShouldBindJSON(&req); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			if strings.TrimSpace(req.PackageB64) == "" {
				problem.Write(c, problem.BadRequest("INVALID_PACKAGE", "Bad Request", "package_b64 is required"))
				return
			}
			archiveBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(req.PackageB64))
			if err != nil {
				problem.Write(c, problem.BadRequest("INVALID_PACKAGE", "Bad Request", "invalid base64 package_b64"))
				return
			}
			res, err := deps.Themes.InspectPackage(c.Request.Context(), archiveBytes)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, res)
		})

		authed.POST("/themes", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !isSuperAdmin(p) || !p.HasScope("appearance:write") {
				writeForbidden(c)
				return
			}
			authMethod, ok := requireStepUp(c, deps)
			if !ok {
				return
			}
			if deps.Themes == nil {
				problem.Write(c, problem.New(http.StatusServiceUnavailable, "THEME_UNAVAILABLE", "Service Unavailable", "theme service is not configured"))
				return
			}
			var req struct {
				PackageB64    string `json:"package_b64"`
				AllowUnsigned bool   `json:"allow_unsigned"`
			}
			if err := c.ShouldBindJSON(&req); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			if req.AllowUnsigned {
				problem.Write(c, problem.Forbidden("FORBIDDEN", "Forbidden", "unsigned theme packages are not permitted via HTTP upload; use urmailctl in development mode"))
				return
			}
			if strings.TrimSpace(req.PackageB64) == "" {
				problem.Write(c, problem.BadRequest("INVALID_PACKAGE", "Bad Request", "package_b64 is required"))
				return
			}
			archiveBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(req.PackageB64))
			if err != nil {
				problem.Write(c, problem.BadRequest("INVALID_PACKAGE", "Bad Request", "invalid base64 package_b64"))
				return
			}
			pkg, err := deps.Themes.InstallPackageWithOptions(c.Request.Context(), archiveBytes, theme.InstallPackageOptions{
				AllowUnsigned: false,
				InstallSource: "upload",
			})
			if err != nil {
				writeDomainError(c, err)
				return
			}
			if deps.PluginAuditor != nil {
				deps.PluginAuditor.LogPluginAction(c.Request.Context(), p.UserID, p.TenantID, "theme_install", pkg.ThemeID, pkg.Digest, authMethod, pkg.Version)
			}
			resp := gin.H{"package": pkg}
			if rec, getErr := deps.Themes.GetTheme(c.Request.Context(), pkg.ThemeID); getErr == nil {
				resp["theme"] = rec
			}
			c.JSON(http.StatusCreated, resp)
		})

		authed.DELETE("/themes/:id", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("appearance:write") {
				writeForbidden(c)
				return
			}
			themeID := strings.TrimSpace(c.Param("id"))
			if themeID == "" {
				problem.Write(c, problem.BadRequest("INVALID_ID", "Bad Request", "invalid theme id"))
				return
			}
			authMethod, ok := requireStepUp(c, deps)
			if !ok {
				return
			}
			if deps.Themes == nil {
				problem.Write(c, problem.New(http.StatusServiceUnavailable, "THEME_UNAVAILABLE", "Service Unavailable", "theme service is not configured"))
				return
			}
			if theme.IsBuiltinThemeID(themeID) {
				problem.Write(c, problem.Forbidden("FORBIDDEN", "Forbidden", theme.ErrBuiltinThemeImmutable.Error()))
				return
			}
			purgeData := parseBoolQuery(c.Query("purge_data"))
			if err := deps.Themes.DeleteThemeWithOptions(c.Request.Context(), themeID, purgeData); err != nil {
				writeDomainError(c, err)
				return
			}
			if deps.PluginAuditor != nil {
				deps.PluginAuditor.LogPluginAction(c.Request.Context(), p.UserID, p.TenantID, "theme_delete", themeID, "", authMethod, "")
			}
			c.Status(http.StatusNoContent)
		})

		authed.GET("/themes/:id/packages", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || (!p.HasScope("appearance:read") && !p.HasScope("appearance:write") && !p.HasScope("plugins:read")) {
				writeForbidden(c)
				return
			}
			themeID := strings.TrimSpace(c.Param("id"))
			if themeID == "" {
				problem.Write(c, problem.BadRequest("INVALID_ID", "Bad Request", "invalid theme id"))
				return
			}
			if deps.Themes == nil {
				problem.Write(c, problem.New(http.StatusServiceUnavailable, "THEME_UNAVAILABLE", "Service Unavailable", "theme service is not configured"))
				return
			}
			pkgs, err := deps.Themes.ListThemePackages(c.Request.Context(), themeID)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			if pkgs == nil {
				pkgs = []theme.ThemePackageRecord{}
			}
			c.JSON(http.StatusOK, gin.H{"packages": pkgs})
		})

		authed.POST("/themes/:id/rollback", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || (!p.HasScope("appearance:write") && !p.HasScope("plugins:write")) {
				writeForbidden(c)
				return
			}
			authMethod, ok := requireStepUp(c, deps)
			if !ok {
				return
			}
			themeID := strings.TrimSpace(c.Param("id"))
			if themeID == "" {
				problem.Write(c, problem.BadRequest("INVALID_ID", "Bad Request", "invalid theme id"))
				return
			}
			if deps.Themes == nil {
				problem.Write(c, problem.New(http.StatusServiceUnavailable, "THEME_UNAVAILABLE", "Service Unavailable", "theme service is not configured"))
				return
			}
			var req struct {
				Version string `json:"version" binding:"required"`
			}
			if err := c.ShouldBindJSON(&req); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			rec, err := deps.Themes.RollbackTheme(c.Request.Context(), themeID, strings.TrimSpace(req.Version))
			if err != nil {
				writeDomainError(c, err)
				return
			}
			if deps.PluginAuditor != nil {
				deps.PluginAuditor.LogPluginAction(c.Request.Context(), p.UserID, p.TenantID, "theme_rollback", rec.ID, rec.ActiveVersion, authMethod, "")
			}
			c.JSON(http.StatusOK, gin.H{"theme": rec})
		})

		authed.GET("/themes/assignments", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("appearance:read") {
				writeForbidden(c)
				return
			}
			if deps.Themes == nil {
				problem.Write(c, problem.New(http.StatusServiceUnavailable, "THEME_UNAVAILABLE", "Service Unavailable", "theme service is not configured"))
				return
			}
			tStore := deps.ThemeStore
			if tStore == nil && s.platformPool != nil {
				tStore = theme.NewPGStore(s.platformPool)
			}
			var (
				assignments []theme.ThemeAssignmentRecord
				err         error
			)
			if tStore != nil {
				assignments, err = tStore.ListThemeAssignments(c.Request.Context())
				if err != nil {
					writeDomainError(c, err)
					return
				}
			}
			if assignments == nil {
				assignments = []theme.ThemeAssignmentRecord{}
			}
			c.JSON(http.StatusOK, gin.H{"assignments": assignments})
		})

		authed.POST("/themes/:id/assign", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("appearance:write") {
				writeForbidden(c)
				return
			}
			themeID := strings.TrimSpace(c.Param("id"))
			if themeID == "" {
				problem.Write(c, problem.BadRequest("INVALID_ID", "Bad Request", "invalid theme id"))
				return
			}
			authMethod, ok := requireStepUp(c, deps)
			if !ok {
				return
			}
			if deps.Themes == nil {
				problem.Write(c, problem.New(http.StatusServiceUnavailable, "THEME_UNAVAILABLE", "Service Unavailable", "theme service is not configured"))
				return
			}
			var req struct {
				Scope    string `json:"scope" binding:"required"`
				DomainID *int64 `json:"domain_id"`
			}
			if err := c.ShouldBindJSON(&req); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			scope := strings.TrimSpace(req.Scope)
			if isSelectedDomainAdmin(p) {
				allowed := false
				if scope == theme.ScopeDomain && req.DomainID != nil {
					for _, id := range p.AllowedDomainIDs {
						if id == *req.DomainID {
							allowed = true
							break
						}
					}
				}
				if !allowed {
					writeForbidden(c)
					return
				}
			}
			if err := deps.Themes.AssignTheme(c.Request.Context(), scope, req.DomainID, themeID); err != nil {
				writeDomainError(c, err)
				return
			}
			detail := "scope=" + scope
			if req.DomainID != nil {
				detail += " domain_id=" + strconv.FormatInt(*req.DomainID, 10)
			}
			if deps.PluginAuditor != nil {
				deps.PluginAuditor.LogPluginAction(c.Request.Context(), p.UserID, p.TenantID, "theme_assign", themeID, "", authMethod, detail)
			}
			c.JSON(http.StatusOK, gin.H{
				"scope":     scope,
				"domain_id": req.DomainID,
				"theme_id":  themeID,
			})
		})

		authed.POST("/themes/:id/auto-update", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("appearance:write") {
				writeForbidden(c)
				return
			}
			themeID := strings.TrimSpace(c.Param("id"))
			if themeID == "" {
				problem.Write(c, problem.BadRequest("INVALID_ID", "Bad Request", "invalid theme id"))
				return
			}
			if deps.Themes == nil {
				problem.Write(c, problem.New(http.StatusServiceUnavailable, "THEME_UNAVAILABLE", "Service Unavailable", "theme service is not configured"))
				return
			}
			var req struct {
				AutoUpdate bool `json:"auto_update"`
			}
			if err := c.ShouldBindJSON(&req); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			rec, err := deps.Themes.SetThemeAutoUpdate(c.Request.Context(), themeID, req.AutoUpdate)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"theme": rec})
		})
	}
	if deps.Marketplace != nil {
		authed.GET("/marketplace/catalog", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("plugins:read") {
				writeForbidden(c)
				return
			}
			items, err := deps.Marketplace.ListCatalog(c.Request.Context(), "1")
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"items": items})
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
		p, prob := resolveOpenAPIPrincipal(c, deps)
		if prob != nil {
			problem.Write(c, *prob)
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
			if signed, err := s.signer.Sign(p); err == nil {
				c.Request.Header.Set("X-UrMail-Principal", signed)
			}
		}
		ctx := principal.WithContext(c.Request.Context(), p)
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}
}

func resolveOpenAPIPrincipal(c *gin.Context, deps *OpenAPIDeps) (principal.Principal, *problem.Problem) {
	if deps == nil {
		prob := problem.Unauthorized("UNAUTHORIZED", "Unauthorized", "authentication unavailable")
		return principal.Principal{}, &prob
	}
	authHeader := strings.TrimSpace(c.GetHeader("Authorization"))
	const bearerPrefix = "Bearer "
	if authHeader == "" && deps.SessionResolver != nil && strings.TrimSpace(c.GetHeader("Cookie")) != "" {
		sp, err := deps.SessionResolver(c.Request.Context(), c.Request)
		if err != nil || sp == nil {
			prob := problem.Unauthorized("UNAUTHORIZED", "Unauthorized", "invalid or expired session")
			return principal.Principal{}, &prob
		}
		if csrfProb := validateGatewayCSRF(c); csrfProb != nil {
			return principal.Principal{}, csrfProb
		}
		return *sp, nil
	}
	if !strings.HasPrefix(authHeader, bearerPrefix) {
		prob := problem.Unauthorized("UNAUTHORIZED", "Unauthorized", "missing bearer token")
		return principal.Principal{}, &prob
	}
	rawToken := strings.TrimSpace(strings.TrimPrefix(authHeader, bearerPrefix))
	if rawToken == "" {
		prob := problem.Unauthorized("UNAUTHORIZED", "Unauthorized", "empty bearer token")
		return principal.Principal{}, &prob
	}

	switch {
	case strings.HasPrefix(rawToken, "urk_"):
		if deps.APIKeys == nil {
			prob := problem.Unauthorized("UNAUTHORIZED", "Unauthorized", "api key auth unavailable")
			return principal.Principal{}, &prob
		}
		key, err := deps.APIKeys.Verify(c.Request.Context(), rawToken)
		if err != nil {
			prob := problem.Unauthorized("INVALID_API_KEY", "Unauthorized", err.Error())
			return principal.Principal{}, &prob
		}
		if clientIP, parseErr := netip.ParseAddr(c.ClientIP()); parseErr == nil {
			if !key.IsIPAllowed(clientIP) {
				prob := problem.Forbidden("IP_NOT_ALLOWED", "Forbidden", "client IP not in API key allowlist")
				return principal.Principal{}, &prob
			}
		}
		var tenantID int64
		role := "platform_admin"
		if key.TenantID != nil {
			tenantID = *key.TenantID
			role = "admin"
		}
		p := principal.Principal{
			TenantID: tenantID,
			UserID:   key.CreatedByUserID,
			Role:     role,
			Scopes:   key.Scopes,
			AuthType: "api_key",
			JTI:      "urk:" + key.Prefix,
		}
		if deps.AdminScopeResolver != nil && key.CreatedByUserID > 0 {
			isSuperAdmin, domainScope, allowedIDs, resErr := deps.AdminScopeResolver(c.Request.Context(), key.CreatedByUserID)
			if resErr != nil {
				prob := problem.Unauthorized("INVALID_API_KEY", "Unauthorized", "api key owner inactive or unavailable")
				return principal.Principal{}, &prob
			}
			p.IsSuperAdmin = isSuperAdmin
			p.DomainScope = domainScope
			p.AllowedDomainIDs = allowedIDs
		}
		return p, nil

	case strings.HasPrefix(rawToken, "urp_"):
		if deps.PATs == nil {
			prob := problem.Unauthorized("UNAUTHORIZED", "Unauthorized", "PAT auth unavailable")
			return principal.Principal{}, &prob
		}
		tok, err := deps.PATs.Verify(c.Request.Context(), rawToken)
		if err != nil {
			prob := problem.Unauthorized("INVALID_PAT", "Unauthorized", err.Error())
			return principal.Principal{}, &prob
		}
		return principal.Principal{
			TenantID:  tok.TenantID,
			UserID:    tok.UserID,
			MailboxID: tok.MailboxID,
			Role:      "mailbox_user",
			Scopes:    tok.Scopes,
			AuthType:  "pat",
			JTI:       "urp:" + tok.Prefix,
		}, nil

	default:
		var oauthErr error
		if deps.OAuth != nil {
			info, err := deps.OAuth.VerifyAccessToken(c.Request.Context(), rawToken)
			if err == nil {
				return principal.Principal{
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
				}, nil
			}
			oauthErr = err
		}
		if deps.SessionResolver != nil {
			sp, serr := deps.SessionResolver(c.Request.Context(), c.Request)
			if serr == nil && sp != nil {
				return *sp, nil
			}
		}
		if oauthErr != nil {
			prob := problem.Unauthorized("INVALID_TOKEN", "Unauthorized", "invalid or expired token")
			return principal.Principal{}, &prob
		}
		prob := problem.Unauthorized("UNAUTHORIZED", "Unauthorized", "invalid or expired token")
		return principal.Principal{}, &prob
	}
}

func validateGatewayCSRF(c *gin.Context) *problem.Problem {
	switch c.Request.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return nil
	}
	if strings.EqualFold(strings.TrimSpace(c.GetHeader("Sec-Fetch-Site")), "cross-site") {
		prob := problem.Forbidden("CSRF_CROSS_SITE_DENIED", "Forbidden", "cross-site request denied")
		return &prob
	}
	reqHost := c.Request.Host
	if origin := strings.TrimSpace(c.GetHeader("Origin")); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || !strings.EqualFold(u.Host, reqHost) {
			prob := problem.Forbidden("CSRF_INVALID_ORIGIN", "Forbidden", "invalid request origin")
			return &prob
		}
	} else if referer := strings.TrimSpace(c.GetHeader("Referer")); referer != "" {
		u, err := url.Parse(referer)
		if err != nil || !strings.EqualFold(u.Host, reqHost) {
			prob := problem.Forbidden("CSRF_INVALID_ORIGIN", "Forbidden", "invalid request referer")
			return &prob
		}
	}
	csrfCookie, err := c.Cookie("urmail_csrf")
	if err != nil || strings.TrimSpace(csrfCookie) == "" {
		prob := problem.Forbidden("CSRF_ERROR", "Forbidden", "missing csrf cookie")
		return &prob
	}
	inboundToken := strings.TrimSpace(c.GetHeader("X-CSRF-Token"))
	if inboundToken == "" || subtle.ConstantTimeCompare([]byte(inboundToken), []byte(csrfCookie)) != 1 {
		prob := problem.Forbidden("CSRF_INVALID", "Forbidden", "invalid csrf token")
		return &prob
	}
	return nil
}

func isSelectedDomainAdmin(p principal.Principal) bool {
	return !p.IsSuperAdmin && strings.EqualFold(strings.TrimSpace(p.DomainScope), "selected")
}

func allowedMailboxSetForPrincipal(ctx context.Context, adminSvc *admin.Service, p principal.Principal, tenantID int64) (map[int64]bool, error) {
	if adminSvc == nil {
		return nil, admin.ErrForbidden
	}
	lookupP := p
	lookupP.Scopes = append(append([]string(nil), p.Scopes...), admin.ScopeMailboxesRead)
	allowed := make(map[int64]bool)
	var cursor string
	for {
		res, err := adminSvc.ListMailboxes(ctx, lookupP, tenantID, admin.PageRequest{Cursor: cursor, Limit: 200})
		if err != nil {
			return nil, err
		}
		for _, mb := range res.Items {
			allowed[mb.ID] = true
		}
		if !res.Page.HasMore || res.Page.NextCursor == "" {
			break
		}
		cursor = res.Page.NextCursor
	}
	return allowed, nil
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
	p, prob := resolveOpenAPIPrincipal(c, s.openAPI)
	if prob != nil {
		return principal.Principal{}, false
	}
	return p, true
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
	//nolint:nilnil // nil time and nil error indicates no expiration was requested
	return nil, nil
}

func isAdminRole(p principal.Principal) bool {
	return p.Role == "platform_admin" || p.Role == "admin"
}

func isSuperAdmin(p principal.Principal) bool {
	return p.IsSuperAdmin || p.Role == "super_admin"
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

type catalogEntryItem struct {
	catalog.CatalogItem
	SourceID         int64  `json:"source_id"`
	SourceName       string `json:"source_name"`
	Installed        bool   `json:"installed"`
	InstalledVersion string `json:"installed_version,omitempty"`
	UpdateAvailable  bool   `json:"update_available"`
	Compatible       bool   `json:"compatible"`
}

type catalogInstallRequest struct {
	SourceID int64  `json:"source_id" binding:"required"`
	ID       string `json:"id" binding:"required"`
	Version  string `json:"version" binding:"required"`
}

func latestCatalogSyncedAt(sources []catalog.SourceRecord) string {
	var latest time.Time
	for _, src := range sources {
		if !src.Enabled || src.LastSyncedAt == nil || src.LastSyncedAt.IsZero() {
			continue
		}
		if latest.IsZero() || src.LastSyncedAt.After(latest) {
			latest = *src.LastSyncedAt
		}
	}
	if latest.IsZero() {
		return ""
	}
	return latest.UTC().Format(time.RFC3339)
}

func loadVerifiedCatalogIndex(ctx context.Context, cat *catalog.Service, src catalog.SourceRecord) (*catalog.Index, error) {
	if len(bytes.TrimSpace(src.CachedIndex)) == 0 {
		return cat.SyncSource(ctx, src.ID)
	}
	var idx catalog.Index
	if err := json.Unmarshal(src.CachedIndex, &idx); err != nil {
		return nil, err
	}
	return &idx, nil
}

func buildCatalogEntryItem(
	src catalog.SourceRecord,
	kind string,
	item catalog.CatalogItem,
	installed bool,
	installedVersion string,
	incompatible bool,
	core contracts.CoreContracts,
) catalogEntryItem {
	compatible := false
	updateAvailable := false
	curVer, curErr := contracts.ParseSemVer(installedVersion)
	hasValidCurrent := curErr == nil

	for _, rel := range item.Releases {
		if !catalog.IsReleaseCompatible(kind, item.ThemeType, rel, core) {
			continue
		}
		compatible = true
		if installed {
			if incompatible {
				updateAvailable = true
			} else if relVer, err := contracts.ParseSemVer(rel.Version); err == nil && hasValidCurrent && contracts.CompareSemVer(relVer, curVer) > 0 {
				updateAvailable = true
			}
		}
	}

	return catalogEntryItem{
		CatalogItem:      item,
		SourceID:         src.ID,
		SourceName:       src.Name,
		Installed:        installed,
		InstalledVersion: installedVersion,
		UpdateAvailable:  updateAvailable,
		Compatible:       compatible,
	}
}

func resolveCatalogReleaseForRequest(
	c *gin.Context,
	cat *catalog.Service,
	req catalogInstallRequest,
	kind string,
) (catalog.ReleaseEntry, bool) {
	id := strings.TrimSpace(req.ID)
	ver := strings.TrimSpace(req.Version)
	if req.SourceID <= 0 || id == "" || ver == "" {
		problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", "source_id, id, and version are required"))
		return catalog.ReleaseEntry{}, false
	}
	src, err := cat.GetSource(c.Request.Context(), req.SourceID)
	if err != nil {
		writeDomainError(c, err)
		return catalog.ReleaseEntry{}, false
	}
	if !src.Enabled {
		problem.Write(c, problem.NotFound("SOURCE_DISABLED", "Not Found", "catalog source is disabled"))
		return catalog.ReleaseEntry{}, false
	}
	idx, err := loadVerifiedCatalogIndex(c.Request.Context(), cat, src)
	if err != nil {
		writeDomainError(c, err)
		return catalog.ReleaseEntry{}, false
	}
	items := idx.Plugins
	if kind == catalog.KindTheme {
		items = idx.Themes
	}
	for _, item := range items {
		if item.ID != id {
			continue
		}
		for _, rel := range item.Releases {
			if rel.Version == ver {
				if strings.TrimSpace(rel.Digest) == "" {
					problem.Write(c, problem.BadRequest("MISSING_DIGEST", "Bad Request", "catalog release is missing sha256 digest"))
					return catalog.ReleaseEntry{}, false
				}
				return rel, true
			}
		}
	}
	problem.Write(c, problem.NotFound("RELEASE_NOT_FOUND", "Not Found", "matching catalog release not found"))
	return catalog.ReleaseEntry{}, false
}

func writeDomainError(c *gin.Context, err error) {
	var compatErr *plugin.CompatibilityError
	if errors.As(err, &compatErr) {
		problem.Write(c, problem.New(
			http.StatusUnprocessableEntity,
			"PLUGIN_INCOMPATIBLE",
			"Unprocessable Entity",
			compatErr.Error(),
		).WithI18n("plugin.incompatible", map[string]any{
			"plugin_id":            compatErr.PluginID,
			"compatibility_report": compatErr.Report,
		}))
		return
	}
	var themeCompatErr *theme.ThemeCompatibilityError
	if errors.As(err, &themeCompatErr) {
		problem.Write(c, problem.New(
			http.StatusUnprocessableEntity,
			"THEME_INCOMPATIBLE",
			"Unprocessable Entity",
			themeCompatErr.Error(),
		).WithI18n("theme.incompatible", map[string]any{
			"theme_id":             themeCompatErr.ThemeID,
			"compatibility_report": themeCompatErr.Report,
		}))
		return
	}
	switch {
	case errors.Is(err, principal.ErrTenantMismatch),
		errors.Is(err, principal.ErrPlatformRequired),
		errors.Is(err, admin.ErrForbidden),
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
		errors.Is(err, grants.ErrGrantNotFound),
		errors.Is(err, plugin.ErrBuiltinPublisherImmutable),
		errors.Is(err, theme.ErrBuiltinThemeImmutable):
		problem.Write(c, problem.Forbidden("FORBIDDEN", "Forbidden", err.Error()))
	case errors.Is(err, admin.ErrNotFound),
		errors.Is(err, openmail.ErrNotFound),
		errors.Is(err, apikey.ErrNotFound),
		errors.Is(err, pat.ErrNotFound),
		errors.Is(err, oauth.ErrNotFound),
		errors.Is(err, opsopenapi.ErrNotFound),
		errors.Is(err, plugin.ErrPluginNotFound),
		errors.Is(err, plugin.ErrSafeModeStageNotFound),
		errors.Is(err, theme.ErrThemeNotFound),
		errors.Is(err, theme.ErrPackageNotFound),
		errors.Is(err, catalog.ErrSourceNotFound),
		errors.Is(err, webhook.ErrEndpointNotFound),
		errors.Is(err, webhook.ErrDeliveryNotFound):
		problem.Write(c, problem.NotFound("NOT_FOUND", "Not Found", err.Error()))
	case errors.Is(err, plugin.ErrDowngradeNotAllowed),
		errors.Is(err, theme.ErrDowngradeNotAllowed):
		problem.Write(c, problem.New(http.StatusConflict, "DOWNGRADE_NOT_ALLOWED", "Conflict", err.Error()))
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
		errors.Is(err, plugin.ErrPackageNotFound),
		errors.Is(err, plugin.ErrInvalidApprovalDecision),
		errors.Is(err, plugin.ErrInvalidDomainScope),
		errors.Is(err, plugin.ErrUntrustedPublisher),
		errors.Is(err, plugin.ErrPackageSignatureInvalid),
		errors.Is(err, theme.ErrInvalidManifest),
		errors.Is(err, theme.ErrInvalidPackage),
		errors.Is(err, theme.ErrPackageSignatureInvalid),
		errors.Is(err, theme.ErrPackageUnsigned),
		errors.Is(err, theme.ErrUntrustedPublisher),
		errors.Is(err, theme.ErrInvalidScope),
		errors.Is(err, theme.ErrSkinScriptForbidden),
		errors.Is(err, catalog.ErrInvalidSource),
		errors.Is(err, catalog.ErrInvalidPublicKey),
		errors.Is(err, catalog.ErrInvalidSignature),
		errors.Is(err, catalog.ErrDigestMismatch),
		errors.Is(err, marketplace.ErrInvalidTenantID),
		errors.Is(err, marketplace.ErrInvalidIndex),
		errors.Is(err, marketplace.ErrInvalidPublicKey),
		errors.Is(err, marketplace.ErrInvalidSignature),
		errors.Is(err, marketplace.ErrIndexExpired):
		problem.Write(c, problem.BadRequest("BAD_REQUEST", "Bad Request", err.Error()))
	case errors.Is(err, catalog.ErrPublisherRevoked):
		problem.Write(c, problem.Forbidden("PUBLISHER_REVOKED", "Forbidden", err.Error()))
	case errors.Is(err, catalog.ErrFetchFailed):
		problem.Write(c, problem.New(http.StatusBadGateway, "CATALOG_FETCH_FAILED", "Bad Gateway", err.Error()))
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
		problem.Write(c, problem.New(http.StatusServiceUnavailable, "STEP_UP_UNAVAILABLE", "Service Unavailable", "step-up verifier is not configured"))
		return "", false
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

const defaultPluginHostBaseURL = "http://127.0.0.1:18082"

func forwardPluginActionToHost(ctx context.Context, deps *OpenAPIDeps, pluginID, actionID string, params []byte) ([]byte, int, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(deps.PluginHostBaseURL), "/")
	if baseURL == "" {
		baseURL = defaultPluginHostBaseURL
	}
	client := deps.PluginHostHTTPClient
	if client == nil {
		client = &http.Client{Timeout: 65 * time.Second}
	}
	payload, err := json.Marshal(map[string]any{
		"action_id": actionID,
		"params":    json.RawMessage(params),
	})
	if err != nil {
		return nil, 0, err
	}
	reqCtx, cancel := context.WithTimeout(ctx, 65*time.Second)
	defer cancel()
	endpoint := fmt.Sprintf("%s/_internal/actions/%s/%s", baseURL, url.PathEscape(pluginID), url.PathEscape(actionID))
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	if sec := strings.TrimSpace(os.Getenv("URMAIL_PLUGIN_INTERNAL_SECRET")); sec != "" {
		req.Header.Set("X-Internal-Secret", sec)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, 0, err
	}
	return body, resp.StatusCode, nil
}

func forwardExternalMailPluginCall(c *gin.Context, deps *OpenAPIDeps, p principal.Principal, method, path string, body []byte) {
	if deps == nil || deps.Plugins == nil {
		problem.Write(c, problem.New(http.StatusServiceUnavailable, "CAPABILITY_UNAVAILABLE", "Service Unavailable", "mail.source@1 capability is unavailable"))
		return
	}
	providers, err := deps.Plugins.ListCapabilityProviders(c.Request.Context(), "mail.source@1", 0)
	if err != nil || len(providers) == 0 {
		problem.Write(c, problem.New(http.StatusServiceUnavailable, "CAPABILITY_UNAVAILABLE", "Service Unavailable", "mail.source@1 capability is unavailable"))
		return
	}
	targetPluginID := providers[0].PluginID

	baseURL := strings.TrimRight(strings.TrimSpace(deps.PluginHostBaseURL), "/")
	if baseURL == "" {
		baseURL = defaultPluginHostBaseURL
	}
	client := deps.PluginHostHTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	var bodyB64 string
	if len(body) > 0 {
		bodyB64 = base64.StdEncoding.EncodeToString(body)
	}
	envelope, err := json.Marshal(plugingo.HTTPRequest{
		Method: method,
		Path:   path,
		Headers: map[string]string{
			"Content-Type": "application/json",
			"X-Tenant-Id":  strconv.FormatInt(p.TenantID, 10),
		},
		BodyB64: bodyB64,
	})
	if err != nil {
		problem.Write(c, problem.New(http.StatusInternalServerError, "INTERNAL_ERROR", "Internal Error", err.Error()))
		return
	}
	reqCtx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, baseURL+"/_internal/call/"+url.PathEscape(targetPluginID), bytes.NewReader(envelope))
	if err != nil {
		problem.Write(c, problem.New(http.StatusInternalServerError, "INTERNAL_ERROR", "Internal Error", err.Error()))
		return
	}
	req.Header.Set("Content-Type", "application/json")
	if sec := strings.TrimSpace(os.Getenv("URMAIL_PLUGIN_INTERNAL_SECRET")); sec != "" {
		req.Header.Set("X-Internal-Secret", sec)
	}
	resp, err := client.Do(req)
	if err != nil {
		problem.Write(c, problem.New(http.StatusServiceUnavailable, "PLUGIN_HOST_UNAVAILABLE", "Service Unavailable", err.Error()))
		return
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		problem.Write(c, problem.New(http.StatusBadGateway, "PLUGIN_HOST_ERROR", "Bad Gateway", err.Error()))
		return
	}
	var pluginResp plugingo.HTTPResponse
	if err := json.Unmarshal(respBody, &pluginResp); err == nil && pluginResp.Status > 0 {
		var decodedBody []byte
		if pluginResp.BodyB64 != "" {
			decodedBody, err = base64.StdEncoding.DecodeString(pluginResp.BodyB64)
			if err != nil {
				problem.Write(c, problem.New(http.StatusBadGateway, "PLUGIN_HOST_ERROR", "Bad Gateway", err.Error()))
				return
			}
		}
		c.Data(pluginResp.Status, "application/json", decodedBody)
		return
	}
	c.Data(resp.StatusCode, "application/json", respBody)
}

func isMailboxSafePATScope(scope string) bool {
	switch scope {
	case "mail:read", "mail:write", "mail:send",
		"calendar:read", "calendar:write",
		"contacts:read", "contacts:write",
		"tasks:read", "tasks:write",
		"notes:read", "notes:write",
		"pats:read", "pats:write",
		"ai:summarize",
		"profile:read", "profile:write":
		return true
	default:
		return false
	}
}

func parseBoolQuery(v string) bool {
	s := strings.TrimSpace(v)
	return strings.EqualFold(s, "true") || s == "1"
}

func autoEnableInstalledPlugin(
	ctx context.Context,
	deps *OpenAPIDeps,
	p principal.Principal,
	pkg plugin.PackageRecord,
	approvedScopes []string,
	approvedHosts []string,
	authMethod string,
) (plugin.PluginRecord, bool, string) {
	scopes := approvedScopes
	if scopes == nil {
		scopes = append(append([]string(nil), pkg.Manifest.Scopes...), pkg.Manifest.DelegatedScopes...)
	}
	hosts := approvedHosts
	if hosts == nil {
		hosts = pkg.Manifest.AllowedHosts
	}
	rec, err := deps.Plugins.EnablePluginWithOptions(ctx, pkg.PluginID, plugin.EnablePluginOptions{
		ApprovedScopes: scopes,
		ApprovedHosts:  hosts,
	})
	if errors.Is(err, plugin.ErrV2StoreUnsupported) {
		rec, err = deps.Plugins.ApprovePlugin(ctx, pkg.PluginID, true)
	}
	if err != nil {
		existing, getErr := deps.Plugins.GetPlugin(ctx, pkg.PluginID)
		if getErr == nil {
			rec = existing
		}
		return rec, false, err.Error()
	}
	if deps.PluginAuditor != nil {
		deps.PluginAuditor.LogPluginAction(ctx, p.UserID, p.TenantID, "enable", rec.ID, rec.ActiveVersion, authMethod, "")
	}
	return rec, true, ""
}
