package handlers

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
)

func marketingTenant(c *gin.Context) (int64, bool) {
	tenant, ok := middleware.GetTenantID(c)
	if !ok {
		authError(c, http.StatusUnauthorized, "NO_TENANT_CONTEXT")
	}
	return tenant, ok
}

func marketingID(c *gin.Context, name string) (int64, bool) {
	id, err := strconv.ParseInt(c.Param(name), 10, 64)
	if err != nil || id <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return 0, false
	}
	return id, true
}

func marketingNameValid(s string) bool {
	return len(strings.TrimSpace(s)) > 0 && len(s) <= 200
}
