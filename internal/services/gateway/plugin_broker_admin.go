package gateway

import (
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/platform/principal"
	"github.com/bushixiucai/urmail/internal/platform/problem"
	"github.com/bushixiucai/urmail/internal/services/integration/appext"
)

// 能力绑定的管理员接口（M1-C，EX-14）：管理员批准「调用方 → 提供方 + 能力」后，调用方才能经 core:broker@1
// 调用该能力。批准 / 撤销需要超级管理员 + Step-Up，并写入审计（只记应用 ID 与能力 ID，不含任何载荷）。

// registerPluginBrokerAdminRoutes 在 /api/open/v1 的已认证路由组上挂载能力绑定接口。
func registerPluginBrokerAdminRoutes(authed *gin.RouterGroup, deps *OpenAPIDeps) {
	authed.GET("/plugins/capability-bindings", func(c *gin.Context) {
		p, _ := principal.FromContext(c.Request.Context())
		if !isAdminRole(p) || !p.HasScope("plugins:read") {
			writeForbidden(c)
			return
		}
		if deps.PluginExt == nil || deps.Plugins == nil {
			problem.Write(c, problem.New(http.StatusServiceUnavailable, "BROKER_UNAVAILABLE", "Service Unavailable", "capability broker is not configured"))
			return
		}
		bindings, err := deps.PluginExt.bindings.List(c.Request.Context(), appext.BindingFilter{
			CallerPluginID:   strings.TrimSpace(c.Query("caller")),
			ProviderPluginID: strings.TrimSpace(c.Query("provider")),
			Status:           strings.TrimSpace(c.Query("status")),
		})
		if err != nil {
			problem.Write(c, problem.New(http.StatusInternalServerError, "INTERNAL_ERROR", "Internal Server Error", "list bindings failed"))
			return
		}
		if bindings == nil {
			bindings = []appext.Binding{}
		}
		all, err := deps.Plugins.ListPlugins(c.Request.Context())
		if err != nil {
			writeDomainError(c, err)
			return
		}
		type requirement struct {
			Caller     string `json:"caller_plugin_id"`
			Capability string `json:"capability"`
			Provider   string `json:"provider_plugin_id,omitempty"`
			// Status：approved（已批准）/ unbound（有提供方但尚未批准）/ provider_missing（没有已安装的提供方）。
			Status string `json:"status"`
		}
		requirements := []requirement{}
		for _, caller := range all {
			if caller.Manifest.SchemaVersion != contracts.AppPlatformManifestVersion {
				continue
			}
			for _, capID := range caller.Manifest.Requires {
				r := requirement{Caller: caller.ID, Capability: capID, Status: "provider_missing"}
				for _, prov := range all {
					if prov.ID != caller.ID && slices.Contains(prov.Manifest.Provides, capID) && contracts.HasCapabilityNamespace(capID, prov.ID) {
						r.Provider, r.Status = prov.ID, "unbound"
					}
				}
				for _, b := range bindings {
					if b.CallerPluginID == caller.ID && b.Capability == capID && b.Status == appext.BindingApproved && b.ProviderPluginID == r.Provider {
						r.Status = "approved"
					}
				}
				requirements = append(requirements, r)
			}
		}
		c.JSON(http.StatusOK, gin.H{"bindings": bindings, "requirements": requirements})
	})

	authed.POST("/plugins/capability-bindings", func(c *gin.Context) {
		p, _ := principal.FromContext(c.Request.Context())
		if !requirePluginSuperAdmin(c, p) {
			return
		}
		authMethod, ok := requireStepUp(c, deps)
		if !ok {
			return
		}
		if deps.PluginExt == nil {
			problem.Write(c, problem.New(http.StatusServiceUnavailable, "BROKER_UNAVAILABLE", "Service Unavailable", "capability broker is not configured"))
			return
		}
		var req struct {
			CallerPluginID   string `json:"caller_plugin_id" binding:"required"`
			ProviderPluginID string `json:"provider_plugin_id" binding:"required"`
			Capability       string `json:"capability" binding:"required"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", "caller_plugin_id, provider_plugin_id and capability are required"))
			return
		}
		b, err := deps.PluginExt.broker.ApproveBinding(c.Request.Context(), p.UserID,
			strings.TrimSpace(req.CallerPluginID), strings.TrimSpace(req.ProviderPluginID), strings.TrimSpace(req.Capability))
		if err != nil {
			writeBrokerAdminError(c, err)
			return
		}
		if deps.PluginAuditor != nil {
			deps.PluginAuditor.LogPluginAction(c.Request.Context(), p.UserID, p.TenantID, "capability_binding_approve",
				b.CallerPluginID, "", authMethod, b.Capability+" -> "+b.ProviderPluginID)
		}
		c.JSON(http.StatusCreated, gin.H{"binding": b})
	})

	authed.DELETE("/plugins/capability-bindings/:id", func(c *gin.Context) {
		p, _ := principal.FromContext(c.Request.Context())
		if !requirePluginSuperAdmin(c, p) {
			return
		}
		authMethod, ok := requireStepUp(c, deps)
		if !ok {
			return
		}
		if deps.PluginExt == nil {
			problem.Write(c, problem.New(http.StatusServiceUnavailable, "BROKER_UNAVAILABLE", "Service Unavailable", "capability broker is not configured"))
			return
		}
		id, err := strconv.ParseInt(strings.TrimSpace(c.Param("id")), 10, 64)
		if err != nil || id <= 0 {
			problem.Write(c, problem.BadRequest("INVALID_ID", "Bad Request", "invalid binding id"))
			return
		}
		b, err := deps.PluginExt.broker.RevokeBinding(c.Request.Context(), p.UserID, id)
		if err != nil {
			writeBrokerAdminError(c, err)
			return
		}
		if deps.PluginAuditor != nil {
			deps.PluginAuditor.LogPluginAction(c.Request.Context(), p.UserID, p.TenantID, "capability_binding_revoke",
				b.CallerPluginID, "", authMethod, b.Capability+" -> "+b.ProviderPluginID)
		}
		c.JSON(http.StatusOK, gin.H{"binding": b})
	})
}

func writeBrokerAdminError(c *gin.Context, err error) {
	var e *appext.Error
	if errors.As(err, &e) {
		status := http.StatusBadRequest
		switch e.Code {
		case appext.CodeNotFound:
			status = http.StatusNotFound
		case appext.CodeCapabilityUnavailable, appext.CodeCapabilityNotRequired:
			status = http.StatusUnprocessableEntity
		}
		problem.Write(c, problem.New(status, e.Code, http.StatusText(status), e.Message).WithI18n(e.MessageKey, nil))
		return
	}
	problem.Write(c, problem.New(http.StatusInternalServerError, "INTERNAL_ERROR", "Internal Server Error", "capability binding operation failed"))
}
