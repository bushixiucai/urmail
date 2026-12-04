package gateway

import (
	"bytes"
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
	Plugins     *plugin.Service
	Marketplace *marketplace.Service
	Ops         *opsopenapi.Service
	RateLimiter *ratelimit.DualLimiter
}

type idempotencyEntry struct {
	status int
	body   []byte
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
			var req grants.RequestAndApproveParams
			if err := c.ShouldBindJSON(&req); err != nil {
				problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", err.Error()))
				return
			}
			if p.TenantID > 0 {
				req.TenantID = p.TenantID
			}
			g, err := deps.Grants.RequestAndApprove(c.Request.Context(), req)
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusCreated, g)
		})
	}

	// Webhook replay.
	if deps.Webhooks != nil {
		authed.POST("/webhooks/deliveries/:delivery_id/replay", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			delID, ok := parseIDParam(c, "delivery_id")
			if !ok {
				return
			}
			if err := deps.Webhooks.Replay(c.Request.Context(), p.TenantID, delID); err != nil {
				writeDomainError(c, err)
				return
			}
			c.Status(http.StatusAccepted)
		})
	}

	// SSO metadata / LDAP sync.
	if deps.SSO != nil {
		authed.GET("/sso/saml/metadata", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			providerID, ok := parseIDQuery(c, "provider_id")
			if !ok {
				return
			}
			meta, err := deps.SSO.GenerateSPMetadata(c.Request.Context(), p.TenantID, providerID)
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
			if p.TenantID > 0 {
				items, err := deps.Plugins.ListTenantPlugins(c.Request.Context(), p.TenantID)
				if err != nil {
					writeDomainError(c, err)
					return
				}
				c.JSON(http.StatusOK, gin.H{"plugins": items})
				return
			}
			items, err := deps.Plugins.ListPlugins(c.Request.Context())
			if err != nil {
				writeDomainError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"plugins": items})
		})
	}
	if deps.Marketplace != nil {
		authed.GET("/marketplace/catalog", func(c *gin.Context) {
			p, _ := principal.FromContext(c.Request.Context())
			items, err := deps.Marketplace.ListCatalog(c.Request.Context(), strconv.FormatInt(p.TenantID, 10))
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
			if deps.OAuth == nil {
				problem.Write(c, problem.Unauthorized("UNAUTHORIZED", "Unauthorized", "oauth auth unavailable"))
				c.Abort()
				return
			}
			info, err := deps.OAuth.VerifyAccessToken(c.Request.Context(), rawToken)
			if err != nil {
				problem.Write(c, problem.Unauthorized("INVALID_TOKEN", "Unauthorized", err.Error()))
				c.Abort()
				return
			}
			p = principal.Principal{
				TenantID:  info.TenantID,
				UserID:    info.UserID,
				MailboxID: info.MailboxID,
				Role:      "oauth_app",
				Scopes:    info.Scopes,
				AuthType:  "oauth",
				JTI:       "oauth:" + info.ClientID,
			}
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
		cacheKey := strconv.FormatInt(p.TenantID, 10) + "|" + c.FullPath() + "|" + key

		store.mu.Lock()
		if entry, ok := store.entries[cacheKey]; ok {
			store.mu.Unlock()
			c.Data(entry.status, "application/json; charset=utf-8", entry.body)
			c.Abort()
			return
		}
		store.mu.Unlock()

		cw := &responseCaptureWriter{ResponseWriter: c.Writer}
		c.Writer = cw
		c.Next()

		if cw.status >= 200 && cw.status < 300 {
			store.mu.Lock()
			store.entries[cacheKey] = idempotencyEntry{
				status: cw.status,
				body:   append([]byte(nil), cw.buf.Bytes()...),
			}
			store.mu.Unlock()
		}
	}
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
		errors.Is(err, openmail.ErrForbiddenMailboxAccess),
		errors.Is(err, openmail.ErrComplianceGrantRequired),
		errors.Is(err, openmail.ErrWriteDeniedForAPIKey),
		errors.Is(err, send.ErrUnauthorized),
		errors.Is(err, grants.ErrGrantNotFound):
		problem.Write(c, problem.Forbidden("FORBIDDEN", "Forbidden", err.Error()))
	case errors.Is(err, admin.ErrNotFound),
		errors.Is(err, openmail.ErrNotFound):
		problem.Write(c, problem.NotFound("NOT_FOUND", "Not Found", err.Error()))
	case errors.Is(err, admin.ErrETagMismatch),
		errors.Is(err, admin.ErrConflict):
		problem.Write(c, problem.Conflict("CONFLICT", "Conflict", err.Error()))
	default:
		problem.Write(c, problem.BadRequest("BAD_REQUEST", "Bad Request", err.Error()))
	}
}
