package handlers

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/bushixiucai/urmail/internal/timeutil"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	domainMail "github.com/bushixiucai/urmail/internal/domain/mail"
	"github.com/bushixiucai/urmail/internal/mail/validation"
	"github.com/bushixiucai/urmail/internal/store"
)

// DomainStore exposes tenant-scoped domain persistence.
type DomainStore interface {
	RotateDomainChallenge(context.Context, store.RotateDomainChallengeParams) (store.RotateDomainChallengeRow, error)
	VerifyDomainChallenge(context.Context, store.VerifyDomainChallengeParams) (store.VerifyDomainChallengeRow, error)
	ListDomainsByTenant(ctx context.Context, tenantID int64) ([]store.ListDomainsByTenantRow, error)
	GetDomainByID(ctx context.Context, arg store.GetDomainByIDParams) (store.GetDomainByIDRow, error)
	CreateDomain(ctx context.Context, arg store.CreateDomainParams) (store.CreateDomainRow, error)
	UpdateDomainStatus(ctx context.Context, arg store.UpdateDomainStatusParams) (store.UpdateDomainStatusRow, error)
	DeleteDomain(ctx context.Context, arg store.DeleteDomainParams) error
	CountDomainsByTenant(ctx context.Context, tenantID int64) (int64, error)
	UpdateDomainModeStatus(ctx context.Context, arg store.UpdateDomainModeStatusParams) (store.UpdateDomainModeStatusRow, error)
}

// ReconcileTrigger schedules configuration regeneration after a commit.
type ReconcileTrigger interface {
	Trigger()
}

// DNSProvider publishes domain verification records.
type DNSProvider interface {
	EnsureTXT(ctx context.Context, zone, name, value string) error
}

// DomainHandler manages tenant domains and verification.
type DomainHandler struct {
	Verification DomainVerificationRepository
	Store        DomainStore
	Reconcile    ReconcileTrigger
	DNS          DNSProvider
	// Hostname is the MX target advertised in DNS guidance. It is injected
	// from config so a non-default deployment does not publish mail.example.com.
	Hostname string
	// Nameservers are the authoritative NS records advertised for managed domains.
	Nameservers []string
	// DNSManagedZones lists the DNS zones the operator's provider credentials
	// are allowed to maintain after independent tenant ownership proof.
	// This list never authorizes writing an ownership challenge.
	DNSManagedZones []string
	// LookupTXT is the ownership resolver; nil uses the system resolver.
	LookupTXT func(context.Context, string) ([]string, error)
}

func (h *DomainHandler) mxHost() string {
	if h.Hostname != "" {
		return h.Hostname
	}
	return "localhost"
}

// NewDomainHandler serves the tenant management operation.
func NewDomainHandler(s DomainStore, r ReconcileTrigger) *DomainHandler {
	return &DomainHandler{Store: s, Reconcile: r}
}

// DomainResponse is the explicit public shape of a domain. It deliberately
// mirrors only a subset of the store row: the DKIM private key and the
// verification token are server-side data and must never cross the HTTP
// boundary.
//
// FQDN is the canonical wire form (lowercase A-label) used for storage, DNS,
// certificates and the mail maps. DisplayFQDN is the U-label form for user
// display only; no server-side input may be built from it (MAIL-004).
type DomainResponse struct {
	ID                int64           `json:"id"`
	FQDN              string          `json:"fqdn"`
	DisplayFQDN       string          `json:"display_fqdn"`
	Mode              string          `json:"mode"`
	Status            string          `json:"status"`
	Selector          string          `json:"selector"`
	DKIMSelector      string          `json:"dkim_selector"`
	CreatedAt         time.Time       `json:"created_at"`
	VerifiedAt        *time.Time      `json:"verified_at,omitempty"`
	ProvisioningState string          `json:"provisioning_state"`
	LifecycleState    string          `json:"lifecycle_state"`
	DNSSetupMode      string          `json:"dns_setup_mode"`
	DNSHealthStatus   string          `json:"dns_health_status"`
	DNSLastCheckedAt  *time.Time      `json:"dns_last_checked_at,omitempty"`
	DNSHealthDetail   json.RawMessage `json:"dns_health_detail,omitempty"`
}

// DNSGuidanceResponse is the copy-paste DNS record set returned when a domain
// is created or inspected. Every value here is public; the DKIM entry is the
// published public-key TXT record, never the private key.
type DNSGuidanceResponse struct {
	MX                string   `json:"mx"`
	SPF               string   `json:"spf"`
	DKIM              string   `json:"dkim"`
	DMARC             string   `json:"dmarc"`
	Autoconfig        string   `json:"autoconfig"`
	Autodiscover      string   `json:"autodiscover"`
	Nameservers       []string `json:"nameservers,omitempty"`
	VerificationName  string   `json:"verification_name,omitempty"`
	VerificationValue string   `json:"verification_value,omitempty"`
}

// ComputeLifecycleState maps underlying status, provisioning_state, and DNS health
// into the unified 5-state lifecycle presented in the console.
func ComputeLifecycleState(status, provisioningState, dnsHealthStatus string) string {
	switch status {
	case "disabled":
		return "disabled"
	case "pending_dns":
		return "pending_dns"
	case "active":
		switch provisioningState {
		case "blocked":
			return "attention"
		case "ready":
			if dnsHealthStatus == "drifted" {
				return "attention"
			}
			return "ready"
		default:
			return "configuring"
		}
	default:
		return "pending_dns"
	}
}

func newDomainResponse(id int64, fqdn, mode, status, selector string, createdAt time.Time, provisioning ...string) DomainResponse {
	state := "pending"
	if len(provisioning) > 0 && provisioning[0] != "" {
		state = provisioning[0]
	}
	setupMode := "manual"
	if mode == "managed" {
		setupMode = "managed"
	}
	return DomainResponse{
		ProvisioningState: state,
		LifecycleState:    ComputeLifecycleState(status, state, "unknown"),
		DNSSetupMode:      setupMode,
		DNSHealthStatus:   "unknown",
		ID:                id,
		FQDN:              fqdn,
		DisplayFQDN:       displayFQDN(fqdn),
		Mode:              mode,
		Status:            status,
		Selector:          selector,
		DKIMSelector:      selector,
		CreatedAt:         createdAt,
	}
}

func enrichDomainResponse(resp *DomainResponse, verifiedAt int64, wf *store.DomainWorkflowFields) {
	if verifiedAt > 0 {
		t := timeutil.FromMicro(verifiedAt)
		resp.VerifiedAt = &t
	}
	if wf != nil {
		if wf.DnsSetupMode != "" {
			resp.DNSSetupMode = wf.DnsSetupMode
		}
		if wf.DnsHealthStatus != "" {
			resp.DNSHealthStatus = wf.DnsHealthStatus
		}
		if wf.DnsLastCheckedAt > 0 {
			t := timeutil.FromMicro(wf.DnsLastCheckedAt)
			resp.DNSLastCheckedAt = &t
		}
		if len(wf.DnsHealthDetail) > 0 {
			resp.DNSHealthDetail = wf.DnsHealthDetail
		}
	}
	resp.LifecycleState = ComputeLifecycleState(resp.Status, resp.ProvisioningState, resp.DNSHealthStatus)
}

// displayFQDN renders a stored A-label as its U-label form. A row that no
// longer passes the IDNA boundary (legacy or hand-edited data) falls back to
// the stored value so one bad row cannot fail a list or update response.
func displayFQDN(fqdn string) string {
	display, err := validation.DomainToUnicode(fqdn)
	if err != nil || display == "" {
		return fqdn
	}
	return display
}

func (h *DomainHandler) buildDNSGuidance(fqdn, dkimTXT, verifToken, status, mode string) DNSGuidanceResponse {
	host := strings.TrimSuffix(h.mxHost(), ".")
	g := DNSGuidanceResponse{
		MX:           fmt.Sprintf("10 %s.", host),
		SPF:          "v=spf1 mx -all",
		DKIM:         dkimTXT,
		DMARC:        fmt.Sprintf("v=DMARC1; p=quarantine; rua=mailto:postmaster@%s", fqdn),
		Autoconfig:   host,
		Autodiscover: host,
	}
	if mode == "managed" && len(h.Nameservers) > 0 {
		g.Nameservers = append([]string(nil), h.Nameservers...)
	}
	if status != "active" && verifToken != "" {
		g.VerificationName = "_urmail-verify." + fqdn
		g.VerificationValue = verifToken
	}
	return g
}

// List serves the tenant management operation.
func (h *DomainHandler) List(c *gin.Context) {
	q := requestStore(c, h.Store)
	tenantID, ok := middleware.GetTenantID(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": gin.H{"code": "UNAUTHORIZED"}})
		return
	}

	domains, err := q.ListDomainsByTenant(c.Request.Context(), tenantID)
	if err != nil {
		if respondConstraintError(c, err) {
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "DB_ERROR"}})
		return
	}

	var wfByID map[int64]store.DomainWorkflowFields
	if sq, ok := q.(*store.Queries); ok {
		if rows, wfErr := sq.ListDomainsWorkflowFields(c.Request.Context(), tenantID); wfErr == nil {
			wfByID = make(map[int64]store.DomainWorkflowFields, len(rows))
			for _, r := range rows {
				wfByID[r.ID] = r
			}
		}
	}

	items := make([]DomainResponse, 0, len(domains))
	p := parsePageParams(c, 20)
	lifecycleFilter := strings.TrimSpace(c.Query("lifecycle"))
	setupModeFilter := strings.TrimSpace(c.Query("setup_mode"))
	for _, d := range domains {
		if !domainAllowed(c, d.ID) {
			continue
		}
		item := newDomainResponse(d.ID, d.Fqdn, d.Mode, d.Status, d.DkimSelector, timeutil.FromMicro(d.CreatedAt), d.ProvisioningState)
		var wfPtr *store.DomainWorkflowFields
		if wf, found := wfByID[d.ID]; found {
			wfPtr = &wf
		}
		enrichDomainResponse(&item, d.VerifiedAt, wfPtr)
		if lifecycleFilter != "" && lifecycleFilter != "all" && item.LifecycleState != lifecycleFilter {
			continue
		}
		if setupModeFilter != "" && setupModeFilter != "all" && item.DNSSetupMode != setupModeFilter {
			continue
		}
		if p.Query != "" {
			if !strings.Contains(strings.ToLower(item.FQDN), p.Query) &&
				!strings.Contains(strings.ToLower(item.DisplayFQDN), p.Query) {
				continue
			}
		}
		items = append(items, item)
	}

	paged, total := slicePage(items, p.Page, p.PageSize)
	c.JSON(http.StatusOK, gin.H{
		"domains":   paged,
		"total":     total,
		"page":      p.Page,
		"page_size": p.PageSize,
	})
}

// Get returns a single domain along with dynamically computed DNS guidance.
func (h *DomainHandler) Get(c *gin.Context) {
	q := requestStore(c, h.Store)
	tenantID, ok := middleware.GetTenantID(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": gin.H{"code": "UNAUTHORIZED"}})
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_ID"}})
		return
	}
	if !requireDomainInScope(c, id) {
		return
	}
	d, err := q.GetDomainByID(c.Request.Context(), store.GetDomainByIDParams{TenantID: tenantID, ID: id})
	if err != nil {
		if respondConstraintError(c, err) {
			return
		}
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "DOMAIN_NOT_FOUND"}})
		return
	}
	item := newDomainResponse(d.ID, d.Fqdn, d.Mode, d.Status, d.DkimSelector, timeutil.FromMicro(d.CreatedAt), d.ProvisioningState)
	if sq, ok := q.(*store.Queries); ok {
		if wf, wfErr := sq.GetDomainWorkflowFields(c.Request.Context(), store.GetDomainWorkflowFieldsParams{TenantID: tenantID, ID: d.ID}); wfErr == nil {
			wfCopy := store.DomainWorkflowFields(wf)
			enrichDomainResponse(&item, d.VerifiedAt, &wfCopy)
		} else {
			enrichDomainResponse(&item, d.VerifiedAt, nil)
		}
	} else {
		enrichDomainResponse(&item, d.VerifiedAt, nil)
	}

	dkimTXT := ""
	if d.DkimPrivateKey.Valid && d.DkimPrivateKey.String != "" {
		if txt, keyErr := domainMail.PublicKeyTXT(d.DkimPrivateKey.String); keyErr == nil {
			dkimTXT = txt
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"domain":       item,
		"dns_guidance": h.buildDNSGuidance(d.Fqdn, dkimTXT, d.VerificationToken, d.Status, d.Mode),
	})
}

// CreateDomainRequest defines the tenant management contract.
type CreateDomainRequest struct {
	FQDN         string `json:"fqdn" binding:"required"`
	Mode         string `json:"mode"`           // managed or delegated (default)
	DNSSetupMode string `json:"dns_setup_mode"` // provider, manual, or managed
}

// Create serves the tenant management operation.
func (h *DomainHandler) Create(c *gin.Context) {
	if !requireAllDomainsScope(c) {
		return
	}
	q := requestStore(c, h.Store)
	tenantID, ok := middleware.GetTenantID(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": gin.H{"code": "UNAUTHORIZED"}})
		return
	}

	var req CreateDomainRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}

	// MAIL-004: normalize at the boundary instead of rejecting Unicode input.
	// Every accepted spelling of one domain (U-label, A-label, mixed case,
	// trailing dot, alternate label separators) becomes the same lowercase
	// A-label, so the domains.fqdn unique key can only ever hold one row.
	// A full address is not a domain and must never be split here.
	fqdn, err := validation.NormalizeDomain(req.FQDN)
	if err != nil || strings.Contains(req.FQDN, "@") {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": gin.H{"code": "INVALID_FQDN", "message": "domain.invalid_fqdn"},
		})
		return
	}

	mode := req.Mode
	if mode == "" {
		mode = "delegated"
	}
	if mode != "managed" && mode != "delegated" {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}

	if !quotaCheck(c, requestStore[QuotaStore](c, nil), tenantID, "domain") {
		return
	}

	// Generate random verification token
	tokenBytes := make([]byte, 16)
	if _, err := rand.Read(tokenBytes); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "INTERNAL_ERROR"}})
		return
	}
	verifToken := hex.EncodeToString(tokenBytes)

	// Generate the DKIM keypair before inserting so the private key is
	// persisted together with the domain. Dropping the key would strand the
	// DNS TXT record published in the guidance below.
	dkim, err := domainMail.GenerateDKIMKeypair("mail")
	if err != nil {
		if respondConstraintError(c, err) {
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "INTERNAL_ERROR"}})
		return
	}

	domain, err := q.CreateDomain(c.Request.Context(), store.CreateDomainParams{
		TenantID:          tenantID,
		Fqdn:              fqdn,
		Mode:              mode,
		Status:            "pending_dns",
		VerificationToken: verifToken,
		TlsMode:           "letsencrypt",
		DkimSelector:      dkim.Selector,
		DkimPrivateKey:    pgtype.Text{String: dkim.PrivateKey, Valid: true},
	})
	if err != nil {
		if respondConstraintError(c, err) {
			return
		}
		c.JSON(http.StatusConflict, gin.H{
			"error": gin.H{"code": "DOMAIN_CONFLICT", "message": "domain.already_exists"},
		})
		return
	}

	setupMode := req.DNSSetupMode
	if mode == "managed" {
		setupMode = "managed"
	} else if setupMode != "provider" && setupMode != "manual" {
		setupMode = "manual"
	}
	if sq, ok := q.(*store.Queries); ok && setupMode != "manual" {
		_ = sq.UpdateDomainDNSSetupMode(c.Request.Context(), store.UpdateDomainDNSSetupModeParams{
			TenantID:     tenantID,
			ID:           domain.ID,
			DnsSetupMode: setupMode,
		})
	}

	// A platform DNS credential cannot prove the requesting tenant owns a
	// domain. Never publish the ownership challenge on the tenant's behalf.
	// Automatic record maintenance can begin only after independent proof.
	dnsAuto := false

	// Trigger async reconcile pipeline
	if h.Reconcile != nil {
		middleware.AfterCommit(c, h.Reconcile.Trigger)
	}

	respDomain := newDomainResponse(
		domain.ID, domain.Fqdn, domain.Mode, domain.Status, domain.DkimSelector, timeutil.FromMicro(domain.CreatedAt), domain.ProvisioningState,
	)
	respDomain.DNSSetupMode = setupMode

	c.JSON(http.StatusCreated, gin.H{
		"domain":       respDomain,
		"dns_auto":     dnsAuto,
		"dns_guidance": h.buildDNSGuidance(fqdn, dkim.DNSTXT, verifToken, domain.Status, domain.Mode),
	})
}

// DomainVerificationHandler checks TXT ownership without unrestricted DB access. A
// pending_dns domain is not rendered into Postfix/NSD/nginx until this
// succeeds, so a tenant cannot claim a domain it does not control.
type DomainVerificationHandler struct {
	Verification DomainVerificationRepository
	Reconcile    ReconcileTrigger
	LookupTXT    func(context.Context, string) ([]string, error)
}

// Verify forwards only the narrow verification capability and network dependencies.
func (h *DomainHandler) Verify(c *gin.Context) {
	verifier := DomainVerificationHandler{Verification: h.Verification, Reconcile: h.Reconcile, LookupTXT: h.LookupTXT}
	verifier.Verify(c)
}

// Verify resolves ownership outside transactions and applies only current results.
func (h *DomainVerificationHandler) Verify(c *gin.Context) {
	if h.Verification == nil {
		authError(c, 503, "DB_ERROR")
		return
	}
	if _, active := middleware.QueriesFromCtx(c); active {
		authError(c, 503, "PROBE_TRANSACTION_ACTIVE")
		return
	}
	tenantID, ok := middleware.GetTenantID(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": gin.H{"code": "UNAUTHORIZED"}})
		return
	}

	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		if respondConstraintError(c, err) {
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_ID"}})
		return
	}
	if !requireDomainInScope(c, id) {
		return
	}
	uid, _ := middleware.GetUserID(c)
	actor := ProbeActor{TenantID: tenantID, UserID: uid}
	domain, err := h.Verification.ReadVerification(c.Request.Context(), actor, id)
	if errors.Is(err, ErrProbeForbidden) {
		authError(c, 403, "FORBIDDEN")
		return
	}
	if err != nil {
		if respondConstraintError(c, err) {
			return
		}
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "DOMAIN_NOT_FOUND"}})
		return
	}
	if domain.Status == "active" {
		c.JSON(http.StatusOK, gin.H{"domain": newDomainResponse(domain.ID, domain.Fqdn, domain.Mode, domain.Status, domain.DkimSelector, timeutil.FromMicro(domain.CreatedAt), domain.ProvisioningState)})
		return
	}
	// Challenge expiry is independent of domain creation. A renewed challenge
	// can recover an old domain without deleting retained mailbox data.
	now := time.Now().UTC()
	if domain.VerificationIssuedAt == 0 || domain.VerificationExpiresAt == 0 || !now.Before(timeutil.FromMicro(domain.VerificationExpiresAt)) || timeutil.FromMicro(domain.VerificationIssuedAt).After(now.Add(time.Minute)) {
		c.JSON(http.StatusGone, gin.H{"error": gin.H{"code": "DOMAIN_CHALLENGE_EXPIRED", "message": "domain.challenge_expired"}})
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	lookup := h.LookupTXT
	if lookup == nil {
		lookup = net.DefaultResolver.LookupTXT
	}
	records, err := lookup(ctx, "_urmail-verify."+domain.Fqdn)
	if err != nil {
		if respondConstraintError(c, err) {
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{
			"error": gin.H{"code": "DOMAIN_VERIFICATION_FAILED", "message": "domain.verification_failed"},
		})
		return
	}
	verified := false
	for _, record := range records {
		if strings.TrimSpace(record) == domain.VerificationToken {
			verified = true
			break
		}
	}
	if !verified {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": gin.H{"code": "DOMAIN_NOT_VERIFIED", "message": "domain.verification_required"},
		})
		return
	}

	updated, err := h.Verification.CompleteVerification(c.Request.Context(), actor, domain)
	if errors.Is(err, ErrProbeForbidden) {
		authError(c, 403, "FORBIDDEN")
		return
	}
	if errors.Is(err, ErrProbeChanged) || errors.Is(err, pgx.ErrNoRows) {
		c.JSON(http.StatusConflict, gin.H{"error": gin.H{"code": "DOMAIN_CHALLENGE_CHANGED", "message": "domain.challenge_changed"}})
		return
	}
	if err != nil {
		if respondConstraintError(c, err) {
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "DB_ERROR"}})
		return
	}
	if h.Reconcile != nil {
		middleware.AfterCommit(c, h.Reconcile.Trigger)
	}
	c.JSON(http.StatusOK, gin.H{"domain": newDomainResponse(updated.ID, updated.Fqdn, updated.Mode, updated.Status, updated.DkimSelector, timeutil.FromMicro(updated.CreatedAt), updated.ProvisioningState)})
}

// ReissueChallenge rotates only a pending domain's ownership proof. The
// previous token is invalid immediately, even if its DNS lookup is in flight.
func (h *DomainHandler) ReissueChallenge(c *gin.Context) {
	tenantID, ok := middleware.GetTenantID(c)
	if !ok {
		authError(c, http.StatusUnauthorized, "UNAUTHORIZED")
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_ID")
		return
	}
	if !requireDomainInScope(c, id) {
		return
	}
	var random [32]byte
	if _, err := rand.Read(random[:]); err != nil {
		authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
		return
	}
	challenge, err := requestStore(c, h.Store).RotateDomainChallenge(c.Request.Context(), store.RotateDomainChallengeParams{TenantID: tenantID, ID: id, VerificationToken: hex.EncodeToString(random[:])})
	if errors.Is(err, pgx.ErrNoRows) {
		authError(c, http.StatusConflict, "DOMAIN_CHALLENGE_UNAVAILABLE")
		return
	}
	if err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	c.JSON(http.StatusOK, gin.H{"verification_name": "_urmail-verify." + challenge.Fqdn, "verification_value": challenge.VerificationToken, "issued_at": challenge.VerificationIssuedAt, "expires_at": challenge.VerificationExpiresAt})
}

// Delete serves the tenant management operation.
func (h *DomainHandler) Delete(c *gin.Context) {
	q := requestStore(c, h.Store)
	tenantID, ok := middleware.GetTenantID(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": gin.H{"code": "UNAUTHORIZED"}})
		return
	}

	idStr := c.Param("id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		if respondConstraintError(c, err) {
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_ID"}})
		return
	}
	if !requireDomainInScope(c, id) {
		return
	}

	if err := q.DeleteDomain(c.Request.Context(), store.DeleteDomainParams{
		TenantID: tenantID,
		ID:       id,
	}); err != nil {
		if respondConstraintError(c, err) {
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "DELETE_FAILED"}})
		return
	}

	if h.Reconcile != nil {
		middleware.AfterCommit(c, h.Reconcile.Trigger)
	}

	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// UpdateDomainRequest defines the tenant management contract.
type UpdateDomainRequest struct {
	Mode         string `json:"mode"`
	Status       string `json:"status"`
	DNSSetupMode string `json:"dns_setup_mode"`
}

// Update serves the tenant management operation.
func (h *DomainHandler) Update(c *gin.Context) {
	q := requestStore(c, h.Store)
	tenantID, ok := middleware.GetTenantID(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": gin.H{"code": "UNAUTHORIZED"}})
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		if respondConstraintError(c, err) {
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_ID"}})
		return
	}
	if !requireDomainInScope(c, id) {
		return
	}
	current, err := q.GetDomainByID(c.Request.Context(), store.GetDomainByIDParams{TenantID: tenantID, ID: id})
	if err != nil {
		if respondConstraintError(c, err) {
			return
		}
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "DOMAIN_NOT_FOUND"}})
		return
	}
	var req UpdateDomainRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}
	mode := req.Mode
	if mode == "" {
		mode = current.Mode
	}
	status := req.Status
	if status == "" {
		status = current.Status
	}
	if mode != "managed" && mode != "delegated" {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}
	if status != "pending_dns" && status != "active" && status != "disabled" {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PARAMS"}})
		return
	}
	if status == "active" && current.VerifiedAt == 0 {
		c.JSON(http.StatusConflict, gin.H{"error": gin.H{"code": "DOMAIN_NOT_VERIFIED"}})
		return
	}
	updated, err := q.UpdateDomainModeStatus(c.Request.Context(), store.UpdateDomainModeStatusParams{
		TenantID: tenantID, ID: id, Mode: mode, Status: status,
	})
	if err != nil {
		if respondConstraintError(c, err) {
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "DB_ERROR"}})
		return
	}
	if sq, ok := q.(*store.Queries); ok && (req.DNSSetupMode == "provider" || req.DNSSetupMode == "manual" || req.DNSSetupMode == "managed") {
		_ = sq.UpdateDomainDNSSetupMode(c.Request.Context(), store.UpdateDomainDNSSetupModeParams{
			TenantID:     tenantID,
			ID:           id,
			DnsSetupMode: req.DNSSetupMode,
		})
	}
	if h.Reconcile != nil {
		middleware.AfterCommit(c, h.Reconcile.Trigger)
	}
	resp := newDomainResponse(
		updated.ID, updated.Fqdn, updated.Mode, updated.Status, updated.DkimSelector, timeutil.FromMicro(updated.CreatedAt), updated.ProvisioningState,
	)
	if req.DNSSetupMode != "" {
		resp.DNSSetupMode = req.DNSSetupMode
	}
	c.JSON(http.StatusOK, gin.H{"domain": resp})
}
