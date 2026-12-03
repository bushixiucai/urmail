package handlers

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	domainMail "github.com/bushixiucai/urmail/internal/domain/mail"
	storepg "github.com/bushixiucai/urmail/internal/store/generated/postgres"
)

type createAppPasswordRequest struct {
	Name   string `json:"name" binding:"required"`
	Scopes string `json:"scopes"`
}

type mailboxAppPasswordView struct {
	ID         int64   `json:"id"`
	Name       string  `json:"name"`
	Prefix     string  `json:"prefix"`
	Scopes     string  `json:"scopes"`
	LastUsedAt *string `json:"last_used_at,omitempty"`
	ExpiresAt  *string `json:"expires_at,omitempty"`
	RevokedAt  *string `json:"revoked_at,omitempty"`
	CreatedAt  string  `json:"created_at"`
}

func formatPGTimePtr(ts pgtype.Timestamptz) *string {
	if !ts.Valid {
		return nil
	}
	s := ts.Time.UTC().Format(time.RFC3339)
	return &s
}

func normalizeAppPasswordScopes(raw string) (string, bool) {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" {
		return "mail,dav,eas", true
	}
	parts := strings.Split(s, ",")
	seen := make(map[string]bool)
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		token := strings.TrimSpace(p)
		if token == "" {
			continue
		}
		if token != "mail" && token != "dav" && token != "eas" {
			return "", false
		}
		if !seen[token] {
			seen[token] = true
			out = append(out, token)
		}
	}
	if len(out) == 0 {
		return "", false
	}
	return strings.Join(out, ","), true
}

func generateAppPasswordToken() (prefix string, fullSecret string, err error) {
	prefixBytes := make([]byte, 5)
	if _, err := rand.Read(prefixBytes); err != nil {
		return "", "", err
	}
	secretBytes := make([]byte, 12)
	if _, err := rand.Read(secretBytes); err != nil {
		return "", "", err
	}
	prefix = hex.EncodeToString(prefixBytes)
	fullSecret = "urma_" + prefix + "_" + hex.EncodeToString(secretBytes)
	return prefix, fullSecret, nil
}

// ListMailboxAppPasswords lists revocable client app passwords for the authenticated mailbox.
func (h *MailboxNativeHandler) ListMailboxAppPasswords(c *gin.Context) {
	if !h.requireEnabled(c) {
		return
	}
	if h.Pool == nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	session, ok := middleware.GetMailboxSession(c)
	if !ok || session.TenantID <= 0 || session.MailboxID <= 0 {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}
	var rows []storepg.PlatformListMailboxAppPasswordsRow
	if err := runMailboxPlatformTx(c.Request.Context(), h.Pool, func(tx pgx.Tx) error {
		var err error
		rows, err = storepg.New(tx).PlatformListMailboxAppPasswords(c.Request.Context(), storepg.PlatformListMailboxAppPasswordsParams{
			TenantID:  session.TenantID,
			MailboxID: session.MailboxID,
		})
		return err
	}); err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	out := make([]mailboxAppPasswordView, 0, len(rows))
	for _, r := range rows {
		out = append(out, mailboxAppPasswordView{
			ID:         r.ID,
			Name:       r.Name,
			Prefix:     "urma_" + r.Prefix,
			Scopes:     r.Scopes,
			LastUsedAt: formatPGTimePtr(r.LastUsedAt),
			ExpiresAt:  formatPGTimePtr(r.ExpiresAt),
			RevokedAt:  formatPGTimePtr(r.RevokedAt),
			CreatedAt:  r.CreatedAt.Time.UTC().Format(time.RFC3339),
		})
	}
	c.JSON(http.StatusOK, gin.H{"app_passwords": out})
}

// CreateMailboxAppPassword generates a SHA512-CRYPT client app password and returns the secret once.
func (h *MailboxNativeHandler) CreateMailboxAppPassword(c *gin.Context) {
	if !h.requireEnabled(c) {
		return
	}
	if h.Pool == nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	var req createAppPasswordRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > 120 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	scopes, ok := normalizeAppPasswordScopes(req.Scopes)
	if !ok {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	session, ok := middleware.GetMailboxSession(c)
	if !ok || session.TenantID <= 0 || session.MailboxID <= 0 {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}

	prefix, plaintext, err := generateAppPasswordToken()
	if err != nil {
		authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
		return
	}
	hash, err := domainMail.HashPassword(plaintext)
	if err != nil {
		authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
		return
	}

	var created storepg.PlatformCreateMailboxAppPasswordRow
	if err := runMailboxPlatformTx(c.Request.Context(), h.Pool, func(tx pgx.Tx) error {
		var err error
		created, err = storepg.New(tx).PlatformCreateMailboxAppPassword(c.Request.Context(), storepg.PlatformCreateMailboxAppPasswordParams{
			TenantID:     session.TenantID,
			MailboxID:    session.MailboxID,
			Name:         name,
			Prefix:       prefix,
			PasswordHash: hash,
			Scopes:       scopes,
			ExpiresAt:    pgtype.Timestamptz{Valid: false},
		})
		return err
	}); err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}

	c.JSON(http.StatusCreated, gin.H{
		"app_password": mailboxAppPasswordView{
			ID:        created.ID,
			Name:      created.Name,
			Prefix:    "urma_" + created.Prefix,
			Scopes:    created.Scopes,
			CreatedAt: created.CreatedAt.Time.UTC().Format(time.RFC3339),
		},
		"secret": plaintext,
	})
}

// RevokeMailboxAppPassword revokes an existing client app password.
func (h *MailboxNativeHandler) RevokeMailboxAppPassword(c *gin.Context) {
	if !h.requireEnabled(c) {
		return
	}
	if h.Pool == nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	session, ok := middleware.GetMailboxSession(c)
	if !ok || session.TenantID <= 0 || session.MailboxID <= 0 {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}
	var affected int64
	if err := runMailboxPlatformTx(c.Request.Context(), h.Pool, func(tx pgx.Tx) error {
		var err error
		affected, err = storepg.New(tx).PlatformRevokeMailboxAppPassword(c.Request.Context(), storepg.PlatformRevokeMailboxAppPasswordParams{
			TenantID:  session.TenantID,
			MailboxID: session.MailboxID,
			ID:        id,
		})
		return err
	}); err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	if affected == 0 {
		authError(c, http.StatusNotFound, "APP_PASSWORD_NOT_FOUND")
		return
	}
	c.JSON(http.StatusOK, gin.H{"revoked": true})
}
