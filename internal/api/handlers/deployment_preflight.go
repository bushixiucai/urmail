package handlers

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/agent"
	"github.com/bushixiucai/urmail/internal/agentd"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/onboarding"
	"github.com/bushixiucai/urmail/internal/store"
)

// PreflightResolver abstracts DNS A/PTR lookups for deployment preflight checks.
type PreflightResolver interface {
	LookupA(ctx context.Context, host string) ([]net.IP, error)
	LookupPTR(ctx context.Context, ip string) ([]string, error)
}

// DeploymentPreflightHandler reports host DNS, PTR, TLS, and onboarding readiness.
type DeploymentPreflightHandler struct {
	Pool        *db.Pool
	Store       *store.Queries
	Hostname    string
	AgentSocket string
	Agent       DNSAuthorityAgent
	Resolver    PreflightResolver
}

// Get returns deployment readiness signals for the mail host and tenant domains.
func (h *DeploymentPreflightHandler) Get(c *gin.Context) {
	tenant, ok := marketingTenant(c)
	if !ok {
		return
	}
	hostname := strings.TrimSuffix(strings.TrimSpace(h.Hostname), ".")

	resolver := h.Resolver
	if resolver == nil {
		resolver = onboarding.NewFallbackResolver()
	}

	lookupCtx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()

	aRecords := make([]string, 0)
	var firstIPv4 string
	if hostname != "" {
		if ips, err := resolver.LookupA(lookupCtx, hostname); err == nil {
			for _, ip := range ips {
				s := ip.String()
				aRecords = append(aRecords, s)
				if firstIPv4 == "" && ip.To4() != nil {
					firstIPv4 = s
				}
			}
			if firstIPv4 == "" && len(aRecords) > 0 {
				firstIPv4 = aRecords[0]
			}
		}
	}

	ptrRecords := make([]string, 0)
	if firstIPv4 != "" {
		if ptrs, err := resolver.LookupPTR(lookupCtx, firstIPv4); err == nil {
			ptrRecords = append(ptrRecords, ptrs...)
		}
	}

	tlsReady := false
	agentClient := h.Agent
	if agentClient == nil && h.AgentSocket != "" {
		agentClient = agent.NewClient(h.AgentSocket)
	}
	if agentClient != nil && hostname != "" {
		certCtx, certCancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
		resp, err := agentClient.Do(certCtx, agentd.OpCertificateStatus, agentd.CertificateParams{Domain: hostname})
		certCancel()
		if err == nil && resp != nil {
			var status agentd.CertificateStatus
			if json.Unmarshal([]byte(resp.Stdout), &status) == nil {
				tlsReady = status.Trusted
			}
		}
	}

	var domainsTotal, domainsReady, mailboxesTotal int64
	if h.Pool != nil {
		tx, err := h.Pool.TenantTx(c.Request.Context(), tenant)
		if err == nil {
			defer func() { _ = tx.Rollback(c.Request.Context()) }()
			q := store.NewCompat(tx)
			if domains, listErr := q.ListDomainsByTenant(c.Request.Context(), tenant); listErr == nil {
				domainsTotal = int64(len(domains))
				for _, d := range domains {
					if d.Status == "active" && d.ProvisioningState == "ready" {
						domainsReady++
					}
				}
			}
			if count, countErr := q.CountMailboxesByTenant(c.Request.Context(), tenant); countErr == nil {
				mailboxesTotal = count
			}
		}
	} else if h.Store != nil {
		if domains, listErr := h.Store.ListDomainsByTenant(c.Request.Context(), tenant); listErr == nil {
			domainsTotal = int64(len(domains))
			for _, d := range domains {
				if d.Status == "active" && d.ProvisioningState == "ready" {
					domainsReady++
				}
			}
		}
		if count, countErr := h.Store.CountMailboxesByTenant(c.Request.Context(), tenant); countErr == nil {
			mailboxesTotal = count
		}
	}

	var publicIP, ipv6 string
	for _, s := range aRecords {
		ip := net.ParseIP(s)
		if ip != nil && ip.To4() != nil && publicIP == "" {
			publicIP = s
		} else if ip != nil && ip.To4() == nil && ipv6 == "" {
			ipv6 = s
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"hostname":           hostname,
		"public_ip":          publicIP,
		"ipv6":               ipv6,
		"hostname_a_records": aRecords,
		"hostname_a_ok":      len(aRecords) > 0,
		"ptr_records":        ptrRecords,
		"rdns_ok":            len(ptrRecords) > 0,
		"tls_ready":          tlsReady,
		"tls_cert_ok":        tlsReady,
		"domains_total":      domainsTotal,
		"domain_count":       domainsTotal,
		"domains_ready":      domainsReady,
		"mailboxes_total":    mailboxesTotal,
		"needs_onboarding":   domainsReady == 0,
		"needs_setup":        domainsReady == 0,
	})
}
