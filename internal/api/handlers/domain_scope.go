package handlers

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
)

func domainAllowed(c *gin.Context, domainID int64) bool {
	return middleware.DomainAllowed(c, domainID)
}

func requireDomainInScope(c *gin.Context, domainID int64) bool {
	if domainAllowed(c, domainID) {
		return true
	}
	authError(c, http.StatusForbidden, "DOMAIN_OUT_OF_SCOPE")
	return false
}

func requireAllDomainsScope(c *gin.Context) bool {
	access := middleware.GetAdminAccess(c)
	if access == nil || access.IsSuperAdmin || access.DomainScope != rbac.DomainScopeSelected {
		return true
	}
	authError(c, http.StatusForbidden, "DOMAIN_OUT_OF_SCOPE")
	return false
}
