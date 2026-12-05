package gateway

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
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
	"github.com/bushixiucai/urmail/internal/services/mailbox/openmail"
	"github.com/bushixiucai/urmail/internal/services/messaging/send"
	opsopenapi "github.com/bushixiucai/urmail/internal/services/ops/openapi"
	"github.com/bushixiucai/urmail/internal/services/provisioning/admin"
)

// OpenAPIDeps holds the domain services mounted under /api/open/v1.
type OpenAPIDeps struct {
	APIKeys     *apikey.Service
	PATs        *pat.Service
	OAuth       *oauth.Service
	Admin       *admin.Service
	SSO         *sso.Service
	Send        *send.Service
	OpenMail    *openmail.Service
	Grants      *grants.Service
	Webhooks    *webhook.Dispatcher
	Plugins         *plugin.Service
	Marketplace     *marketplace.Service
	Ops             *opsopenapi.Service
	RateLimiter     *ratelimit.DualLimiter
	SessionResolver func(ctx context.Context, r *http.Request) (*principal.Principal, error)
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
				GrantType    string   `json:"grant_type"`
				Code         string   `json:"code"`
				RedirectURI  string   `json:"redirect_uri"`
				ClientID     string   `json:"client_id"`
				ClientSecret string   `json:"client_secret"`
				CodeVerifier string   `json:"code_verifier"`
				RefreshToken string   `json:"refresh_token"`
				TenantID     int64    `json:"tenant_id"`
				Scopes       []string `json:"scopes"`
			}
			if err := c.ShouldBindJSON(&req); err != nil {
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
			default:
				problem.Write(c, problem.BadRequest("UNSUPPORTED_GRANT_TYPE", "Bad Request", "unsupported grant_type"))
				return
			}
			if err != nil {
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
	authed.Use(idempotencyMiddleware(newIdempotencyStore()))

	// Provisioning & Tenant Admin routes.
	if deps.Admin != nil {
		authed.GET("/tenants", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			limit, _ := strconv.Atoi(c.Query("limit"))
			res, err := deps.Admin.ListTenants(c.Request.Context(), p, admin.PageRequest{
				Cursor: c.Query("cursor"),
				Limit:  limit,
			})
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, res)
		})
		authed.POST("/tenants", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			var in admin.CreateTenantInput
			if err := c.ShouldBindJSON(&in); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			t, err := deps.Admin.CreateTenant(c.Request.Context(), p, in)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.Header("ETag", t.ETag)
			c.JSON(http.StatusCreated, t)
		})
		authed.GET("/tenants/:id", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			id, ok := parseIDParam(c, "id")
			if !ok {
				return
			}
			t, err := deps.Admin.GetTenant(c.Request.Context(), p, id)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.Header("ETag", t.ETag)
			c.JSON(http.StatusOK, t)
		})
		authed.PATCH("/tenants/:id/quota", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			id, ok := parseIDParam(c, "id")
			if !ok {
				return
			}
			var in admin.UpdateTenantQuotaInput
			if err := c.ShouldBindJSON(&in); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			in.TenantID = id
			if in.ETag == "" {
				in.ETag = c.GetHeader("If-Match")
			}
			t, err := deps.Admin.UpdateTenantQuota(c.Request.Context(), p, in)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.Header("ETag", t.ETag)
			c.JSON(http.StatusOK, t)
		})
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
			if p.Role != "platform_admin" && p.TenantID <= 0 {
				writeForbidden(c)
				return
			}
			var req grants.RequestAndApproveParams
			if err := c.ShouldBindJSON(&req); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			if p.TenantID > 0 {
				req.TenantID = p.TenantID
			}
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
				if p.TenantID <= 0 {
					writeForbidden(c)
					return
				}
				t := p.TenantID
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
			if p.Role != "platform_admin" && p.TenantID <= 0 {
				writeForbidden(c)
				return
			}
			var req struct {
				Name        string   `json:"name"`
				ScopeLevel  string   `json:"scope_level"`
				TenantID    *int64   `json:"tenant_id"`
				Scopes      []string `json:"scopes"`
				IPAllowlist []string `json:"ip_allowlist"`
				ExpiresAt   string   `json:"expires_at"`
			}
			if err := c.ShouldBindJSON(&req); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			scopeLevel := apikey.ScopeLevel(strings.TrimSpace(req.ScopeLevel))
			tenantID := req.TenantID
			if p.Role != "platform_admin" {
				scopeLevel = apikey.ScopeLevelTenant
				t := p.TenantID
				tenantID = &t
			} else if scopeLevel == "" {
				if tenantID != nil && *tenantID > 0 {
					scopeLevel = apikey.ScopeLevelTenant
				} else {
					scopeLevel = apikey.ScopeLevelPlatform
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
			var expiresAt *time.Time
			if strings.TrimSpace(req.ExpiresAt) != "" {
				t, err := time.Parse(time.RFC3339, strings.TrimSpace(req.ExpiresAt))
				if err != nil {
					problem.Write(c, problem.BadRequest("INVALID_EXPIRES_AT", "Bad Request", err.Error()))
					return
				}
				expiresAt = &t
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
				if p.TenantID <= 0 {
					writeForbidden(c)
					return
				}
				err = deps.APIKeys.RevokeForTenant(c.Request.Context(), p.TenantID, id)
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
				TenantID  int64    `json:"tenant_id"`
				MailboxID int64    `json:"mailbox_id"`
				Name      string   `json:"name"`
				Scopes    []string `json:"scopes"`
				ExpiresAt string   `json:"expires_at"`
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
			var expiresAt *time.Time
			if strings.TrimSpace(req.ExpiresAt) != "" {
				t, err := time.Parse(time.RFC3339, strings.TrimSpace(req.ExpiresAt))
				if err != nil {
					problem.Write(c, problem.BadRequest("INVALID_EXPIRES_AT", "Bad Request", err.Error()))
					return
				}
				expiresAt = &t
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
			if !isAdminRole(p) || !p.HasScope("webhooks:read") {
				writeForbidden(c)
				return
			}
			if p.Role == "platform_admin" && p.TenantID <= 0 && strings.TrimSpace(c.Query("tenant_id")) == "" {
				c.JSON(http.StatusOK, gin.H{"webhooks": []any{}})
				return
			}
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
	}

	// SSO metadata / LDAP sync.
	if deps.SSO != nil {
		authed.GET("/sso/providers", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("sso:read") {
				writeForbidden(c)
				return
			}
			if p.Role == "platform_admin" && p.TenantID <= 0 && strings.TrimSpace(c.Query("tenant_id")) == "" {
				c.JSON(http.StatusOK, gin.H{"providers": []any{}})
				return
			}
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
	}

	// Plugins & Marketplace.
	if deps.Plugins != nil {
		authed.GET("/plugins", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("plugins:read") {
				writeForbidden(c)
				return
			}
			if p.TenantID > 0 {
				items, err := deps.Plugins.ListTenantPlugins(c.Request.Context(), p.TenantID)
				if err != nil {
					writeDomainError(c, err)
					return
				}
				c.JSON(http.StatusOK, gin.H{"plugins": items})
				return
			}
			if p.Role != "platform_admin" {
				writeForbidden(c)
				return
			}
			items, err := deps.Plugins.ListPlugins(c.Request.Context())
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"plugins": items})
		})
		authed.POST("/plugins", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if p.Role != "platform_admin" || !p.HasScope("plugins:write") {
				writeForbidden(c)
				return
			}
			var req struct {
				Manifest    plugin.Manifest `json:"manifest"`
				ImageDigest string          `json:"image_digest"`
			}
			if err := c.ShouldBindJSON(&req); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			rec, err := deps.Plugins.InstallPlugin(c.Request.Context(), req.Manifest, req.ImageDigest)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusCreated, gin.H{"plugin": rec})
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
			if p.Role == "platform_admin" && (req.Approved != nil || (p.TenantID <= 0 && req.TenantID == nil)) {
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
			tenantID := p.TenantID
			if p.Role == "platform_admin" && req.TenantID != nil && *req.TenantID > 0 {
				tenantID = *req.TenantID
			}
			if tenantID <= 0 {
				writeForbidden(c)
				return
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
	}
	if deps.Marketplace != nil {
		authed.GET("/marketplace/catalog", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			if !isAdminRole(p) || !p.HasScope("plugins:read") {
				writeForbidden(c)
				return
			}
			tenantIDStr := "0"
			if p.TenantID > 0 {
				tenantIDStr = strconv.FormatInt(p.TenantID, 10)
			} else if p.Role == "platform_admin" {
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
	}

	// Ops & Migration Open API.
	if deps.Ops != nil {
		authed.GET("/ops/health", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			res, err := deps.Ops.GetHealthAndQueues(c.Request.Context(), p)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, res)
		})
		authed.POST("/ops/backups", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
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
			id, ok := parseIDParam(c, "job_id")
			if !ok {
				return
			}
			res, err := deps.Ops.GetMigrationJob(c.Request.Context(), p, p.TenantID, id)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, res)
		})
		authed.POST("/migrations/:job_id/cancel", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			id, ok := parseIDParam(c, "job_id")
			if !ok {
				return
			}
			res, err := deps.Ops.CancelMigrationJob(c.Request.Context(), p, p.TenantID, id)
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
						TenantID:  info.TenantID,
						UserID:    info.UserID,
						MailboxID: info.MailboxID,
						Role:      "oauth_app",
						Scopes:    info.Scopes,
						AuthType:  "oauth",
						JTI:       "oauth:" + info.ClientID,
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

func idempotencyMiddleware(store *idempotencyStore) gin.HandlerFunc {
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
		now := time.Now().UTC()

		store.mu.Lock()
		if entry, ok := store.entries[cacheKey]; ok {
			if now.Sub(entry.createdAt) < idempotencyTTL {
				store.mu.Unlock()
				c.Data(entry.status, "application/json; charset=utf-8", entry.body)
				c.Abort()
				return
			}
			delete(store.entries, cacheKey)
		}
		store.mu.Unlock()

		cw := &responseCaptureWriter{ResponseWriter: c.Writer}
		c.Writer = cw
		c.Next()

		if cw.status >= 200 && cw.status < 300 {
			store.mu.Lock()
			if len(store.entries) >= maxIdempotencyEntries {
				for k, v := range store.entries {
					if now.Sub(v.createdAt) >= idempotencyTTL {
						delete(store.entries, k)
					}
				}
				if len(store.entries) >= maxIdempotencyEntries {
					for k := range store.entries {
						delete(store.entries, k)
						break
					}
				}
			}
			store.entries[cacheKey] = idempotencyEntry{
				status:    cw.status,
				body:      append([]byte(nil), cw.buf.Bytes()...),
				createdAt: now,
			}
			store.mu.Unlock()
		}
	}
}

func isAdminRole(p principal.Principal) bool {
	return p.Role == "platform_admin" || p.Role == "admin"
}

func writeForbidden(c *gin.Context) {
	problem.Write(c, problem.Forbidden("FORBIDDEN", "Forbidden", "insufficient permissions"))
}

func resolveAdminTenantID(c *gin.Context, p principal.Principal, requiredScope string) (int64, bool) {
	if !isAdminRole(p) || !p.HasScope(requiredScope) {
		writeForbidden(c)
		return 0, false
	}
	if p.Role == "platform_admin" {
		tenantID := p.TenantID
		if raw := strings.TrimSpace(c.Query("tenant_id")); raw != "" {
			parsed, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || parsed <= 0 {
				problem.Write(c, problem.BadRequest("INVALID_ID", "Bad Request", "invalid tenant_id"))
				return 0, false
			}
			tenantID = parsed
		}
		if tenantID <= 0 {
			problem.Write(c, problem.BadRequest("INVALID_TENANT_ID", "Bad Request", "tenant_id must be positive"))
			return 0, false
		}
		return tenantID, true
	}
	if p.TenantID <= 0 {
		writeForbidden(c)
		return 0, false
	}
	if raw := strings.TrimSpace(c.Query("tenant_id")); raw != "" {
		if parsed, err := strconv.ParseInt(raw, 10, 64); err == nil && parsed != p.TenantID {
			writeForbidden(c)
			return 0, false
		}
	}
	return p.TenantID, true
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
		errors.Is(err, opsopenapi.ErrConflict):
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
		errors.Is(err, marketplace.ErrInvalidTenantID):
		problem.Write(c, problem.BadRequest("BAD_REQUEST", "Bad Request", err.Error()))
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

func mapSSOProvidersJSON(items []sso.Provider) []gin.H {
	out := make([]gin.H, 0, len(items))
	for _, p := range items {
		out = append(out, gin.H{
			"id":         p.ID,
			"tenant_id":  p.TenantID,
			"name":       p.Name,
			"protocol":   p.Protocol,
			"enabled":    p.Enabled,
			"created_at": p.CreatedAt,
			"updated_at": p.UpdatedAt,
		})
	}
	return out
}
