package handlers

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"go.uber.org/zap"

	"github.com/bushixiucai/urmail/internal/agent"
	"github.com/bushixiucai/urmail/internal/agentd"
	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/domain/caddysite"
	"github.com/bushixiucai/urmail/internal/store"
)

// SystemCertificateHandler manages unified ACME settings and TLS certificates
// for super_admin operators.
type SystemCertificateHandler struct {
	Store       *store.Queries
	AppPool     *db.Pool
	Secrets     SecretsBox
	AgentSocket string
	Reconcile   ReconcileTrigger
	PrimaryHost string
	AdminEmail  string
}

func runCommittedTenantTx(ctx context.Context, pool *db.Pool, fallback *store.Queries, tenant int64, fn func(*store.Queries) error) error {
	if pool == nil {
		return fn(fallback)
	}
	tx, err := pool.TenantTx(ctx, tenant)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(db.Queries(tx)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func certTimePtr(us int64) *time.Time {
	if us <= 0 {
		return nil
	}
	t := time.UnixMicro(us).UTC()
	return &t
}

func (h *SystemCertificateHandler) agentClient() *agent.Client {
	if strings.TrimSpace(h.AgentSocket) == "" {
		return nil
	}
	return agent.NewClient(h.AgentSocket)
}

// GetACMESettings returns the platform ACME settings (masking EAB HMAC).
func (h *SystemCertificateHandler) GetACMESettings(c *gin.Context) {
	tenant, ok := marketingTenant(c)
	if !ok {
		return
	}
	q := requestStore(c, h.Store)
	row, err := q.GetACMESettings(c.Request.Context(), tenant)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			c.JSON(http.StatusOK, gin.H{
				"ca_preset":         "letsencrypt",
				"directory_url":     "",
				"contact_email":     h.AdminEmail,
				"eab_kid":           "",
				"has_eab_hmac":      false,
				"renew_before_days": 30,
				"default_challenge": "auto",
			})
			return
		}
		authError(c, http.StatusInternalServerError, "ACME_SETTINGS_LOAD_FAILED")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"ca_preset":         row.CaPreset,
		"directory_url":     row.DirectoryUrl,
		"contact_email":     row.ContactEmail,
		"eab_kid":           row.EabKid,
		"has_eab_hmac":      row.EabHmacEnc.Valid && row.EabHmacEnc.String != "",
		"renew_before_days": row.RenewBeforeDays,
		"default_challenge": row.DefaultChallenge,
		"updated_at":        certTimePtr(row.UpdatedAt),
	})
}

// UpdateACMESettings validates and persists ACME configuration.
func (h *SystemCertificateHandler) UpdateACMESettings(c *gin.Context) {
	tenant, ok := marketingTenant(c)
	if !ok {
		return
	}
	var input struct {
		CAPreset         string `json:"ca_preset"`
		DirectoryURL     string `json:"directory_url"`
		ContactEmail     string `json:"contact_email"`
		EABKid           string `json:"eab_kid"`
		EABHMAC          string `json:"eab_hmac"`
		RenewBeforeDays  int32  `json:"renew_before_days"`
		DefaultChallenge string `json:"default_challenge"`
	}
	if c.ShouldBindJSON(&input) != nil {
		authError(c, http.StatusBadRequest, "INVALID_INPUT")
		return
	}
	switch input.CAPreset {
	case "letsencrypt", "letsencrypt_staging", "zerossl", "custom":
	default:
		authError(c, http.StatusBadRequest, "ACME_CA_PRESET_INVALID")
		return
	}
	if input.CAPreset == "custom" && !strings.HasPrefix(strings.TrimSpace(input.DirectoryURL), "https://") {
		authError(c, http.StatusBadRequest, "ACME_DIRECTORY_URL_INVALID")
		return
	}
	if input.RenewBeforeDays < 1 || input.RenewBeforeDays > 60 {
		authError(c, http.StatusBadRequest, "ACME_RENEW_DAYS_INVALID")
		return
	}
	switch input.DefaultChallenge {
	case "auto", "http01", "dns01":
	default:
		authError(c, http.StatusBadRequest, "ACME_CHALLENGE_INVALID")
		return
	}

	var eabHMACEnc pgtype.Text
	if trimmedHMAC := strings.TrimSpace(input.EABHMAC); trimmedHMAC != "" {
		if h.Secrets == nil {
			authError(c, http.StatusInternalServerError, "SECRETS_UNAVAILABLE")
			return
		}
		enc, err := h.Secrets.EncryptString(trimmedHMAC)
		if err != nil {
			authError(c, http.StatusInternalServerError, "ACME_SECRET_ENCRYPT_FAILED")
			return
		}
		eabHMACEnc = pgtype.Text{String: enc, Valid: true}
	}

	var updatedBy pgtype.Int8
	if access := middleware.GetAdminAccess(c); access != nil && access.UserID > 0 {
		updatedBy = pgtype.Int8{Int64: access.UserID, Valid: true}
	}

	row, err := requestStore(c, h.Store).UpsertACMESettings(c.Request.Context(), store.UpsertACMESettingsParams{
		TenantID:         tenant,
		CaPreset:         input.CAPreset,
		DirectoryUrl:     strings.TrimSpace(input.DirectoryURL),
		ContactEmail:     strings.TrimSpace(input.ContactEmail),
		EabKid:           strings.TrimSpace(input.EABKid),
		EabHmacEnc:       eabHMACEnc,
		RenewBeforeDays:  input.RenewBeforeDays,
		DefaultChallenge: input.DefaultChallenge,
		UpdatedBy:        updatedBy,
	})
	if err != nil {
		authError(c, http.StatusInternalServerError, "ACME_SETTINGS_SAVE_FAILED")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"ca_preset":         row.CaPreset,
		"directory_url":     row.DirectoryUrl,
		"contact_email":     row.ContactEmail,
		"eab_kid":           row.EabKid,
		"has_eab_hmac":      row.EabHmacEnc.Valid && row.EabHmacEnc.String != "",
		"renew_before_days": row.RenewBeforeDays,
		"default_challenge": row.DefaultChallenge,
		"updated_at":        certTimePtr(row.UpdatedAt),
	})
}

// ListCertificates lists all managed TLS certificates without exposing private keys.
func (h *SystemCertificateHandler) ListCertificates(c *gin.Context) {
	tenant, ok := marketingTenant(c)
	if !ok {
		return
	}
	usageFilter := strings.TrimSpace(c.Query("usage"))
	rows, err := requestStore(c, h.Store).ListTLSCertificates(c.Request.Context(), tenant)
	if err != nil {
		authError(c, http.StatusInternalServerError, "CERTIFICATES_LIST_FAILED")
		return
	}
	items := make([]gin.H, 0, len(rows))
	seen := make(map[string]struct{}, len(rows))
	for _, r := range rows {
		seen[strings.ToLower(r.PrimaryDomain)+"|"+r.Usage] = struct{}{}
		if usageFilter != "" && r.Usage != usageFilter {
			continue
		}
		var credID *int64
		if r.PlatformCredentialID.Valid {
			v := r.PlatformCredentialID.Int64
			credID = &v
		}
		items = append(items, gin.H{
			"id":                     r.ID,
			"managed_by":             "db",
			"name":                   r.Name,
			"usage":                  r.Usage,
			"primary_domain":         r.PrimaryDomain,
			"sans":                   r.Sans,
			"source":                 r.Source,
			"platform_credential_id": credID,
			"issuer":                 r.Issuer,
			"not_before":             certTimePtr(r.NotBefore),
			"not_after":              certTimePtr(r.NotAfter),
			"status":                 r.Status,
			"auto_renew":             r.AutoRenew,
			"last_error":             r.LastError,
			"last_renewed_at":        certTimePtr(r.LastRenewedAt),
			"cert_path":              r.CertPath,
			"created_at":             certTimePtr(r.CreatedAt),
			"updated_at":             certTimePtr(r.UpdatedAt),
		})
	}

	if client := h.agentClient(); client != nil {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
		resp, agentErr := client.Do(ctx, agentd.OpCertificateInventory, struct{}{})
		cancel()
		if agentErr == nil && resp != nil && resp.Stdout != "" {
			var inv struct {
				Certificates []struct {
					Name          string     `json:"name"`
					Usage         string     `json:"usage"`
					PrimaryDomain string     `json:"primary_domain"`
					SANs          []string   `json:"sans"`
					Source        string     `json:"source"`
					Issuer        string     `json:"issuer"`
					NotBefore     *time.Time `json:"not_before"`
					NotAfter      *time.Time `json:"not_after"`
					Status        string     `json:"status"`
					CertPath      string     `json:"cert_path"`
				} `json:"certificates"`
			}
			if json.Unmarshal([]byte(resp.Stdout), &inv) == nil {
				for _, dc := range inv.Certificates {
					key := strings.ToLower(dc.PrimaryDomain) + "|" + dc.Usage
					if _, dup := seen[key]; dup {
						continue
					}
					if usageFilter != "" && dc.Usage != usageFilter {
						continue
					}
					items = append(items, gin.H{
						"id":             0,
						"managed_by":     "system",
						"name":           dc.Name,
						"usage":          dc.Usage,
						"primary_domain": dc.PrimaryDomain,
						"sans":           dc.SANs,
						"source":         dc.Source,
						"issuer":         dc.Issuer,
						"not_before":     dc.NotBefore,
						"not_after":      dc.NotAfter,
						"status":         dc.Status,
						"auto_renew":     true,
						"last_error":     "",
						"cert_path":      dc.CertPath,
					})
				}
			}
		}
	}

	pp := parsePageParams(c, 50)
	if pp.Query != "" {
		filtered := make([]gin.H, 0, len(items))
		for _, item := range items {
			domain, _ := item["primary_domain"].(string)
			name, _ := item["name"].(string)
			issuer, _ := item["issuer"].(string)
			if strings.Contains(strings.ToLower(domain), pp.Query) ||
				strings.Contains(strings.ToLower(name), pp.Query) ||
				strings.Contains(strings.ToLower(issuer), pp.Query) {
				filtered = append(filtered, item)
			}
		}
		items = filtered
	}
	paged, total := slicePage(items, pp.Page, pp.PageSize)
	c.JSON(http.StatusOK, gin.H{
		"certificates": paged,
		"total":        total,
		"page":         pp.Page,
		"page_size":    pp.PageSize,
	})
}

// IssueCertificate creates or updates a TLS certificate record and issues it via agentd.
func (h *SystemCertificateHandler) IssueCertificate(c *gin.Context) {
	tenant, ok := marketingTenant(c)
	if !ok {
		return
	}
	var input struct {
		Name                 string   `json:"name"`
		Usage                string   `json:"usage"`
		PrimaryDomain        string   `json:"primary_domain"`
		SANs                 []string `json:"sans"`
		Challenge            string   `json:"challenge"` // http01 | dns01
		PlatformCredentialID *int64   `json:"platform_credential_id"`
		AutoRenew            *bool    `json:"auto_renew"`
	}
	if c.ShouldBindJSON(&input) != nil {
		authError(c, http.StatusBadRequest, "INVALID_INPUT")
		return
	}
	primary := caddysite.NormalizeFQDN(input.PrimaryDomain)
	if primary == "" {
		authError(c, http.StatusBadRequest, "CERTIFICATE_DOMAIN_INVALID")
		return
	}
	if strings.HasPrefix(primary, "*.") {
		if err := caddysite.ValidateFQDN(strings.TrimPrefix(primary, "*.")); err != nil {
			authError(c, http.StatusBadRequest, "CERTIFICATE_DOMAIN_INVALID")
			return
		}
		if input.Challenge != "dns01" {
			authError(c, http.StatusBadRequest, "WILDCARD_REQUIRES_DNS01")
			return
		}
	} else if err := caddysite.ValidateFQDN(primary); err != nil {
		authError(c, http.StatusBadRequest, "CERTIFICATE_DOMAIN_INVALID")
		return
	}

	usage := strings.TrimSpace(input.Usage)
	if usage == "" {
		if strings.HasPrefix(primary, "*.") {
			usage = "wildcard"
		} else {
			usage = "web"
		}
	}
	switch usage {
	case "panel", "mail", "web", "wildcard", "custom":
	default:
		authError(c, http.StatusBadRequest, "CERTIFICATE_USAGE_INVALID")
		return
	}

	source := "acme_http01"
	var credID pgtype.Int8
	if input.Challenge == "dns01" {
		source = "acme_dns01"
		if input.PlatformCredentialID == nil || *input.PlatformCredentialID <= 0 {
			authError(c, http.StatusBadRequest, "DNS01_CREDENTIAL_REQUIRED")
			return
		}
		credID = pgtype.Int8{Int64: *input.PlatformCredentialID, Valid: true}
	}

	sans := make([]string, 0, len(input.SANs)+1)
	sans = append(sans, primary)
	for _, s := range input.SANs {
		ns := caddysite.NormalizeFQDN(s)
		if ns != "" && ns != primary {
			sans = append(sans, ns)
		}
	}
	name := strings.TrimSpace(input.Name)
	if name == "" {
		name = primary
	}
	autoRenew := true
	if input.AutoRenew != nil {
		autoRenew = *input.AutoRenew
	}

	var row store.UpsertTLSCertificateRow
	err := runCommittedTenantTx(c.Request.Context(), h.AppPool, requestStore(c, h.Store), tenant, func(q *store.Queries) error {
		var txErr error
		row, txErr = q.UpsertTLSCertificate(c.Request.Context(), store.UpsertTLSCertificateParams{
			TenantID:             tenant,
			Name:                 name,
			Usage:                usage,
			PrimaryDomain:        primary,
			Sans:                 sans,
			Source:               source,
			PlatformCredentialID: credID,
			Status:               "pending",
			AutoRenew:            autoRenew,
		})
		return txErr
	})
	if err != nil {
		authError(c, http.StatusInternalServerError, "CERTIFICATE_SAVE_FAILED")
		return
	}

	if client := h.agentClient(); client != nil {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 3*time.Minute)
		_, agentErr := client.Do(ctx, agentd.OpCertificateManage, map[string]any{
			"action":         "issue",
			"certificate_id": row.ID,
		})
		cancel()
		if agentErr != nil {
			zap.L().Warn("agent cert.manage issue failed", zap.Int64("certificate_id", row.ID), zap.Error(agentErr))
			authError(c, http.StatusBadGateway, "CERTIFICATE_ISSUE_FAILED")
			return
		}
		if h.Reconcile != nil {
			h.Reconcile.Trigger()
		}
	}
	c.JSON(http.StatusOK, gin.H{"id": row.ID, "status": "issued"})
}

// UploadCertificate validates a PEM certificate + private key pair, stores it
// encrypted, and installs it to disk via agentd.
func (h *SystemCertificateHandler) UploadCertificate(c *gin.Context) {
	tenant, ok := marketingTenant(c)
	if !ok {
		return
	}
	var input struct {
		Name    string `json:"name"`
		Usage   string `json:"usage"`
		CertPEM string `json:"cert_pem"`
		KeyPEM  string `json:"key_pem"`
	}
	if c.ShouldBindJSON(&input) != nil || h.Secrets == nil {
		authError(c, http.StatusBadRequest, "INVALID_INPUT")
		return
	}
	certPEM := strings.TrimSpace(input.CertPEM)
	keyPEM := strings.TrimSpace(input.KeyPEM)
	if _, err := tls.X509KeyPair([]byte(certPEM), []byte(keyPEM)); err != nil {
		authError(c, http.StatusBadRequest, "CERTIFICATE_KEY_PAIR_INVALID")
		return
	}
	block, _ := pem.Decode([]byte(certPEM))
	if block == nil {
		authError(c, http.StatusBadRequest, "CERTIFICATE_PEM_INVALID")
		return
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		authError(c, http.StatusBadRequest, "CERTIFICATE_PEM_INVALID")
		return
	}
	primary := caddysite.NormalizeFQDN(leaf.Subject.CommonName)
	if primary == "" && len(leaf.DNSNames) > 0 {
		primary = caddysite.NormalizeFQDN(leaf.DNSNames[0])
	}
	if primary == "" {
		authError(c, http.StatusBadRequest, "CERTIFICATE_DOMAIN_MISSING")
		return
	}
	usage := strings.TrimSpace(input.Usage)
	if usage == "" {
		usage = "custom"
	}
	switch usage {
	case "panel", "mail", "web", "wildcard", "custom":
	default:
		authError(c, http.StatusBadRequest, "CERTIFICATE_USAGE_INVALID")
		return
	}
	name := strings.TrimSpace(input.Name)
	if name == "" {
		name = primary
	}
	encKey, err := h.Secrets.EncryptString(keyPEM)
	if err != nil {
		authError(c, http.StatusInternalServerError, "CERTIFICATE_ENCRYPT_FAILED")
		return
	}
	status := "active"
	if time.Now().After(leaf.NotAfter) {
		status = "expired"
	}
	sans := make([]string, 0, len(leaf.DNSNames))
	for _, n := range leaf.DNSNames {
		if nn := caddysite.NormalizeFQDN(n); nn != "" {
			sans = append(sans, nn)
		}
	}
	var row store.UpsertTLSCertificateRow
	err = runCommittedTenantTx(c.Request.Context(), h.AppPool, requestStore(c, h.Store), tenant, func(q *store.Queries) error {
		var txErr error
		row, txErr = q.UpsertTLSCertificate(c.Request.Context(), store.UpsertTLSCertificateParams{
			TenantID:      tenant,
			Name:          name,
			Usage:         usage,
			PrimaryDomain: primary,
			Sans:          sans,
			Source:        "uploaded",
			Issuer:        leaf.Issuer.CommonName,
			NotBefore:     leaf.NotBefore.UTC().UnixMicro(),
			NotAfter:      leaf.NotAfter.UTC().UnixMicro(),
			Status:        status,
			AutoRenew:     false,
			CertPem:       certPEM,
			KeyPemEnc:     pgtype.Text{String: encKey, Valid: true},
		})
		return txErr
	})
	if err != nil {
		authError(c, http.StatusInternalServerError, "CERTIFICATE_SAVE_FAILED")
		return
	}
	if client := h.agentClient(); client != nil {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
		_, agentErr := client.Do(ctx, agentd.OpCertificateManage, map[string]any{
			"action":         "upload",
			"certificate_id": row.ID,
		})
		cancel()
		if agentErr != nil {
			zap.L().Warn("agent cert.manage upload failed", zap.Int64("certificate_id", row.ID), zap.Error(agentErr))
			authError(c, http.StatusBadGateway, "CERTIFICATE_INSTALL_FAILED")
			return
		}
		if h.Reconcile != nil {
			h.Reconcile.Trigger()
		}
	}
	c.JSON(http.StatusOK, gin.H{"id": row.ID, "primary_domain": primary, "status": status})
}

// RenewCertificate triggers immediate renewal of a managed ACME certificate.
func (h *SystemCertificateHandler) RenewCertificate(c *gin.Context) {
	tenant, ok := marketingTenant(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_ID")
		return
	}
	var row store.TLSCertificate
	err = runCommittedTenantTx(c.Request.Context(), h.AppPool, requestStore(c, h.Store), tenant, func(q *store.Queries) error {
		var txErr error
		row, txErr = q.GetTLSCertificate(c.Request.Context(), store.GetTLSCertificateParams{TenantID: tenant, ID: id})
		return txErr
	})
	if err != nil {
		authError(c, http.StatusNotFound, "CERTIFICATE_NOT_FOUND")
		return
	}
	if row.Source == "uploaded" {
		authError(c, http.StatusBadRequest, "UPLOADED_CERTIFICATE_CANNOT_RENEW")
		return
	}
	client := h.agentClient()
	if client == nil {
		authError(c, http.StatusServiceUnavailable, "AGENT_UNAVAILABLE")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 3*time.Minute)
	_, agentErr := client.Do(ctx, agentd.OpCertificateManage, map[string]any{
		"action":         "renew",
		"certificate_id": row.ID,
	})
	cancel()
	if agentErr != nil {
		zap.L().Warn("agent cert.manage renew failed", zap.Int64("certificate_id", row.ID), zap.Error(agentErr))
		authError(c, http.StatusBadGateway, "CERTIFICATE_RENEW_FAILED")
		return
	}
	if h.Reconcile != nil {
		h.Reconcile.Trigger()
	}
	c.JSON(http.StatusOK, gin.H{"id": row.ID, "status": "renewed"})
}

// RenewDomainCertificate triggers renewal of a system-managed panel or mail-domain certificate.
func (h *SystemCertificateHandler) RenewDomainCertificate(c *gin.Context) {
	var input struct {
		Domain string `json:"domain"`
	}
	if c.ShouldBindJSON(&input) != nil {
		authError(c, http.StatusBadRequest, "INVALID_INPUT")
		return
	}
	domain := caddysite.NormalizeFQDN(input.Domain)
	if err := caddysite.ValidateFQDN(domain); err != nil {
		authError(c, http.StatusBadRequest, "CERTIFICATE_DOMAIN_INVALID")
		return
	}
	client := h.agentClient()
	if client == nil {
		authError(c, http.StatusServiceUnavailable, "AGENT_UNAVAILABLE")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 3*time.Minute)
	_, agentErr := client.Do(ctx, agentd.OpCertificateIssue, agentd.CertificateParams{Domain: domain})
	cancel()
	if agentErr != nil {
		authError(c, http.StatusBadGateway, "CERTIFICATE_RENEW_FAILED")
		return
	}
	if h.Reconcile != nil {
		middleware.AfterCommit(c, h.Reconcile.Trigger)
	}
	c.JSON(http.StatusOK, gin.H{"domain": domain, "status": "renewed"})
}

// DeleteCertificate removes an unreferenced TLS certificate.
func (h *SystemCertificateHandler) DeleteCertificate(c *gin.Context) {
	tenant, ok := marketingTenant(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_ID")
		return
	}
	q := requestStore(c, h.Store)
	cnt, err := q.CountCaddySitesUsingCertificate(c.Request.Context(), store.CountCaddySitesUsingCertificateParams{TenantID: tenant, CertificateID: pgtype.Int8{Int64: id, Valid: true}})
	if err != nil {
		authError(c, http.StatusInternalServerError, "CERTIFICATE_DELETE_FAILED")
		return
	}
	if cnt > 0 {
		authError(c, http.StatusConflict, "CERTIFICATE_IN_USE")
		return
	}
	if err := q.DeleteTLSCertificate(c.Request.Context(), store.DeleteTLSCertificateParams{TenantID: tenant, ID: id}); err != nil {
		authError(c, http.StatusInternalServerError, "CERTIFICATE_DELETE_FAILED")
		return
	}
	if client := h.agentClient(); client != nil {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
		_, _ = client.Do(ctx, agentd.OpCertificateManage, map[string]any{
			"action":         "delete",
			"certificate_id": id,
		})
		cancel()
	}
	c.JSON(http.StatusOK, gin.H{"deleted": true})
}
