// Package problem implements RFC 9457 Problem Details for HTTP APIs.
package problem

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/gin-gonic/gin"
)

// ContentType is the media type for RFC 9457 Problem Details JSON responses.
const ContentType = "application/problem+json"

// Problem represents an RFC 9457 Problem Details payload with urMail extensions.
type Problem struct {
	Type       string         `json:"type"`
	Title      string         `json:"title"`
	Status     int            `json:"status"`
	Detail     string         `json:"detail,omitempty"`
	Instance   string         `json:"instance,omitempty"`
	Code       string         `json:"code,omitempty"`
	I18nKey    string         `json:"i18n_key,omitempty"`
	I18nParams map[string]any `json:"i18n_params,omitempty"`
	RequestID  string         `json:"request_id,omitempty"`
}

// Error implements the error interface.
func (p Problem) Error() string {
	if p.Detail != "" {
		return fmt.Sprintf("%d %s: %s", p.Status, p.Title, p.Detail)
	}
	return fmt.Sprintf("%d %s", p.Status, p.Title)
}

// WithI18n attaches a localized message key and parameters to the Problem.
func (p Problem) WithI18n(key string, params map[string]any) Problem {
	p.I18nKey = key
	p.I18nParams = params
	return p
}

// WithInstance sets the RFC 9457 instance URI reference.
func (p Problem) WithInstance(instance string) Problem {
	p.Instance = instance
	return p
}

// WithRequestID sets the correlation request ID.
func (p Problem) WithRequestID(requestID string) Problem {
	p.RequestID = requestID
	return p
}

// WithType overrides the RFC 9457 type URI reference.
func (p Problem) WithType(problemType string) Problem {
	p.Type = problemType
	return p
}

// New constructs a Problem with the given status, machine code, title, and detail.
func New(status int, code, title, detail string) Problem {
	return Problem{
		Type:   "about:blank",
		Title:  title,
		Status: status,
		Detail: detail,
		Code:   code,
	}
}

// BadRequest constructs a 400 Bad Request Problem.
func BadRequest(code, title, detail string) Problem {
	return New(http.StatusBadRequest, code, title, detail)
}

// Unauthorized constructs a 401 Unauthorized Problem.
func Unauthorized(code, title, detail string) Problem {
	return New(http.StatusUnauthorized, code, title, detail)
}

// Forbidden constructs a 403 Forbidden Problem.
func Forbidden(code, title, detail string) Problem {
	return New(http.StatusForbidden, code, title, detail)
}

// NotFound constructs a 404 Not Found Problem.
func NotFound(code, title, detail string) Problem {
	return New(http.StatusNotFound, code, title, detail)
}

// Conflict constructs a 409 Conflict Problem.
func Conflict(code, title, detail string) Problem {
	return New(http.StatusConflict, code, title, detail)
}

// TooManyRequests constructs a 429 Too Many Requests Problem.
func TooManyRequests(code, title, detail string) Problem {
	return New(http.StatusTooManyRequests, code, title, detail)
}

// InternalError constructs a 500 Internal Server Error Problem.
func InternalError(code, title, detail string) Problem {
	return New(http.StatusInternalServerError, code, title, detail)
}

// Write serializes p as application/problem+json and writes it to c.
func Write(c *gin.Context, p Problem) {
	if p.Status == 0 {
		p.Status = http.StatusInternalServerError
	}
	if p.Type == "" {
		p.Type = "about:blank"
	}
	if p.RequestID == "" {
		if rid := c.GetString("request_id"); rid != "" {
			p.RequestID = rid
		} else if rid := c.Writer.Header().Get("X-Request-Id"); rid != "" {
			p.RequestID = rid
		}
	}

	body, err := json.Marshal(p)
	if err != nil {
		c.Data(http.StatusInternalServerError, ContentType, []byte(`{"type":"about:blank","title":"Internal Server Error","status":500}`))
		return
	}
	c.Data(p.Status, ContentType, body)
}
