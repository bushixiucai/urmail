package handlers

import (
	"errors"

	"github.com/gin-gonic/gin"
)

func respondProbeError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, ErrProbeForbidden):
		authError(c, 403, "FORBIDDEN")
	case errors.Is(err, ErrProbeChanged):
		authError(c, 409, "PROBE_CONFIGURATION_CHANGED")
	default:
		authError(c, 503, "DB_ERROR")
	}
}
