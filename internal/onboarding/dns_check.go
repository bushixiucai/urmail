package onboarding

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/bushixiucai/urmail/internal/dnsprovider"
	"github.com/bushixiucai/urmail/internal/store"
)

// DNSRecordCheck describes the live verification state of a single expected DNS record.
type DNSRecordCheck struct {
	Key      string   `json:"key"`  // "verification", "ns", "mx", "spf", "dkim", "dmarc", "autoconfig", "autodiscover"
	Type     string   `json:"type"` // "TXT", "MX", "CNAME", "NS"
	Name     string   `json:"name"`
	Expected string   `json:"expected"`
	Observed []string `json:"observed"`
	Required bool     `json:"required"`
	Status   string   `json:"status"` // "ok", "missing", "mismatch", "conflict"
	FixHint  string   `json:"fix_hint,omitempty"`
}

// DNSCheckResult summarizes the live DNS health of a domain.
type DNSCheckResult struct {
	Domain           string           `json:"domain"`
	HealthStatus     string           `json:"health_status"` // "healthy", "warning", "drifted"
	CheckedAt        time.Time        `json:"checked_at"`
	Records          []DNSRecordCheck `json:"records"`
	AdvisoryWarnings []string         `json:"advisory_warnings"`
}

// DiscoveredRecord represents a public DNS record discovered for managed-mode import.
type DiscoveredRecord struct {
	Type     string `json:"type"`
	Name     string `json:"name"`
	Value    string `json:"value"`
	Priority int    `json:"priority,omitempty"`
	TTL      int    `json:"ttl,omitempty"`
}

func workflowToDomainRow(d store.PlatformDNSDomainWorkflow) store.PlatformDNSDomainRow {
	var verifiedAt int64
	if d.VerifiedAt > 0 {
		verifiedAt = time.UnixMicro(d.VerifiedAt).Unix()
		if verifiedAt == 0 {
			verifiedAt = 1
		}
	}
	return store.PlatformDNSDomainRow{
		ID:                d.ID,
		TenantID:          d.TenantID,
		Fqdn:              d.Fqdn,
		Mode:              d.Mode,
		Status:            d.Status,
		VerifiedAt:        verifiedAt,
		ProvisioningState: d.ProvisioningState,
		DnsExplicit:       d.DnsExplicit,
		DkimSelector:      d.DkimSelector,
		DkimPrivateKey:    d.DkimPrivateKey,
		MxHost:            d.MxHost,
	}
}

// CheckDomainDNS probes live public DNS for a domain and compares it against the
// desired records produced by DomainDigest.
func CheckDomainDNS(ctx context.Context, resolver Resolver, d store.PlatformDNSDomainWorkflow, hostname string, nameservers []string) (DNSCheckResult, error) {
	return checkDomainDNSWithService(ctx, nil, resolver, d, hostname, nameservers)
}

// CheckDomainDNS probes live public DNS for a domain including enabled transport
// security (MTA-STS / TLS-RPT) records when available.
func (s *Service) CheckDomainDNS(ctx context.Context, resolver Resolver, d store.PlatformDNSDomainWorkflow, nameservers []string) (DNSCheckResult, error) {
	return checkDomainDNSWithService(ctx, s, resolver, d, s.Hostname, nameservers)
}

func checkDomainDNSWithService(ctx context.Context, svc *Service, resolver Resolver, d store.PlatformDNSDomainWorkflow, hostname string, nameservers []string) (DNSCheckResult, error) {
	if resolver == nil {
		resolver = NewFallbackResolver()
	}
	fqdn := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(d.Fqdn), "."))
	result := DNSCheckResult{
		Domain:           fqdn,
		HealthStatus:     "healthy",
		CheckedAt:        time.Now().UTC(),
		Records:          []DNSRecordCheck{},
		AdvisoryWarnings: []string{},
	}

	if d.Status == "pending_dns" && strings.TrimSpace(d.VerificationToken) != "" {
		result.Records = append(result.Records, checkVerificationRecord(ctx, resolver, fqdn, d.VerificationToken))
	}

	if d.Mode == "managed" {
		result.Records = append(result.Records, checkNSRecords(ctx, resolver, fqdn, nameservers))
	}

	row := workflowToDomainRow(d)
	if d.Status == "pending_dns" && d.DkimPrivateKey.Valid {
		// Allow previewing mail DNS readiness prior to ownership activation.
		row.Status = "active"
		if row.VerifiedAt == 0 {
			row.VerifiedAt = 1
		}
	}

	var desired []dnsprovider.Record
	var err error
	if svc != nil && svc.Pool != nil {
		_, desired, err = svc.domainDigest(ctx, row)
	} else {
		_, desired, err = DomainDigest(row, hostname)
	}
	if err != nil {
		if d.Status == "pending_dns" && !d.DkimPrivateKey.Valid {
			result.HealthStatus = computeHealthStatus(result.Records)
			return result, nil
		}
		return result, err
	}

	for _, r := range desired {
		switch r.Type {
		case dnsprovider.RecordTypeMX:
			result.Records = append(result.Records, checkMXRecord(ctx, resolver, r))
		case dnsprovider.RecordTypeCNAME:
			check := checkCNAMERecord(ctx, resolver, r)
			result.Records = append(result.Records, check)
			if check.Status != "ok" {
				result.AdvisoryWarnings = append(result.AdvisoryWarnings, advisoryKey(check.Key, check.Status))
			}
		case dnsprovider.RecordTypeTXT:
			lowerVal := strings.ToLower(strings.TrimSpace(r.Value))
			switch {
			case strings.HasPrefix(lowerVal, "v=spf1"):
				result.Records = append(result.Records, checkSPFRecord(ctx, resolver, r))
			case strings.HasPrefix(lowerVal, "v=dmarc1"):
				check := checkDMARCRecord(ctx, resolver, r)
				result.Records = append(result.Records, check)
				if check.Status != "ok" {
					result.AdvisoryWarnings = append(result.AdvisoryWarnings, advisoryKey(check.Key, check.Status))
				}
			case strings.HasPrefix(lowerVal, "v=stsv1"):
				check := checkOptionalTXTRecord(ctx, resolver, r, "mta_sts_policy", "v=stsv1")
				result.Records = append(result.Records, check)
				if check.Status != "ok" {
					result.AdvisoryWarnings = append(result.AdvisoryWarnings, advisoryKey(check.Key, check.Status))
				}
			case strings.HasPrefix(lowerVal, "v=tlsrptv1"):
				check := checkOptionalTXTRecord(ctx, resolver, r, "tls_rpt", "v=tlsrptv1")
				result.Records = append(result.Records, check)
				if check.Status != "ok" {
					result.AdvisoryWarnings = append(result.AdvisoryWarnings, advisoryKey(check.Key, check.Status))
				}
			default:
				result.Records = append(result.Records, checkDKIMRecord(ctx, resolver, r))
			}
		}
	}

	result.HealthStatus = computeHealthStatus(result.Records)
	return result, nil
}

func advisoryKey(key, status string) string {
	if status == "missing" {
		return key + "_missing"
	}
	return key + "_" + status
}

func computeHealthStatus(records []DNSRecordCheck) string {
	hasWarning := false
	for _, r := range records {
		if r.Status == "ok" {
			continue
		}
		if r.Required {
			return "drifted"
		}
		hasWarning = true
	}
	if hasWarning {
		return "warning"
	}
	return "healthy"
}

func checkVerificationRecord(ctx context.Context, resolver Resolver, fqdn, token string) DNSRecordCheck {
	name := "_urmail-verify." + fqdn
	check := DNSRecordCheck{
		Key:      "verification",
		Type:     "TXT",
		Name:     name,
		Expected: token,
		Observed: []string{},
		Required: true,
		Status:   "missing",
	}
	values, err := resolver.LookupTXT(ctx, name)
	if err != nil || len(values) == 0 {
		check.FixHint = "add_txt_verification"
		return check
	}
	check.Observed = values
	for _, v := range values {
		if strings.TrimSpace(v) == token {
			check.Status = "ok"
			return check
		}
	}
	check.Status = "mismatch"
	check.FixHint = "update_txt_verification"
	return check
}

func checkNSRecords(ctx context.Context, resolver Resolver, fqdn string, nameservers []string) DNSRecordCheck {
	expectedList := make([]string, 0, len(nameservers))
	for _, ns := range nameservers {
		clean := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(ns)), ".")
		if clean != "" {
			expectedList = append(expectedList, clean)
		}
	}
	check := DNSRecordCheck{
		Key:      "ns",
		Type:     "NS",
		Name:     fqdn,
		Expected: strings.Join(expectedList, ", "),
		Observed: []string{},
		Required: true,
		Status:   "missing",
	}
	if len(expectedList) == 0 {
		check.Status = "mismatch"
		check.FixHint = "nameservers_not_configured"
		return check
	}
	nsRows, err := resolver.LookupNS(ctx, fqdn)
	if err != nil || len(nsRows) == 0 {
		check.FixHint = "delegate_nameservers"
		return check
	}
	seen := make(map[string]bool, len(nsRows))
	for _, ns := range nsRows {
		host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(ns.Host)), ".")
		if host != "" {
			seen[host] = true
			check.Observed = append(check.Observed, host)
		}
	}
	for _, exp := range expectedList {
		if !seen[exp] {
			check.Status = "mismatch"
			check.FixHint = "delegate_nameservers"
			return check
		}
	}
	check.Status = "ok"
	return check
}

func checkMXRecord(ctx context.Context, resolver Resolver, r dnsprovider.Record) DNSRecordCheck {
	expHost := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(r.Value)), ".")
	check := DNSRecordCheck{
		Key:      "mx",
		Type:     "MX",
		Name:     r.Name,
		Expected: fmt.Sprintf("%d %s", r.Priority, expHost),
		Observed: []string{},
		Required: true,
		Status:   "missing",
	}
	rows, err := resolver.LookupMX(ctx, r.Name)
	if err != nil || len(rows) == 0 {
		check.FixHint = "add_mx_record"
		return check
	}
	for _, mx := range rows {
		host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(mx.Host)), ".")
		check.Observed = append(check.Observed, fmt.Sprintf("%d %s", mx.Pref, host))
	}
	if len(rows) == 1 && strings.EqualFold(strings.TrimSuffix(rows[0].Host, "."), expHost) && int(rows[0].Pref) == r.Priority {
		check.Status = "ok"
		return check
	}
	if len(rows) > 1 {
		check.Status = "conflict"
		check.FixHint = "remove_conflicting_mx"
	} else {
		check.Status = "mismatch"
		check.FixHint = "update_mx_record"
	}
	return check
}

func checkSPFRecord(ctx context.Context, resolver Resolver, r dnsprovider.Record) DNSRecordCheck {
	check := DNSRecordCheck{
		Key:      "spf",
		Type:     "TXT",
		Name:     r.Name,
		Expected: r.Value,
		Observed: []string{},
		Required: true,
		Status:   "missing",
	}
	values, err := resolver.LookupTXT(ctx, r.Name)
	if err != nil {
		check.FixHint = "add_spf_record"
		return check
	}
	spfCount := 0
	matched := false
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if !strings.HasPrefix(strings.ToLower(trimmed), "v=spf1") {
			continue
		}
		spfCount++
		check.Observed = append(check.Observed, trimmed)
		for _, term := range strings.Fields(trimmed) {
			if term == "mx" || term == "+mx" {
				matched = true
			}
		}
	}
	switch {
	case spfCount == 0:
		check.Status = "missing"
		check.FixHint = "add_spf_record"
	case spfCount > 1:
		check.Status = "conflict"
		check.FixHint = "merge_spf_records"
	case matched:
		check.Status = "ok"
	default:
		check.Status = "mismatch"
		check.FixHint = "include_mx_in_spf"
	}
	return check
}

func checkDKIMRecord(ctx context.Context, resolver Resolver, r dnsprovider.Record) DNSRecordCheck {
	check := DNSRecordCheck{
		Key:      "dkim",
		Type:     "TXT",
		Name:     r.Name,
		Expected: r.Value,
		Observed: []string{},
		Required: true,
		Status:   "missing",
	}
	values, err := resolver.LookupTXT(ctx, r.Name)
	if err != nil || len(values) == 0 {
		check.FixHint = "add_dkim_record"
		return check
	}
	check.Observed = values
	dkimCount := 0
	matched := false
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if strings.HasPrefix(strings.ToLower(trimmed), "v=dkim1") {
			dkimCount++
		}
		if trimmed == strings.TrimSpace(r.Value) || dkimEquivalent(trimmed, r.Value) {
			matched = true
		}
	}
	switch {
	case dkimCount > 1:
		check.Status = "conflict"
		check.FixHint = "remove_duplicate_dkim"
	case matched:
		check.Status = "ok"
	case dkimCount == 0 && len(values) == 0:
		check.Status = "missing"
		check.FixHint = "add_dkim_record"
	default:
		check.Status = "mismatch"
		check.FixHint = "update_dkim_record"
	}
	return check
}

func checkDMARCRecord(ctx context.Context, resolver Resolver, r dnsprovider.Record) DNSRecordCheck {
	check := DNSRecordCheck{
		Key:      "dmarc",
		Type:     "TXT",
		Name:     r.Name,
		Expected: r.Value,
		Observed: []string{},
		Required: false,
		Status:   "missing",
	}
	values, err := resolver.LookupTXT(ctx, r.Name)
	if err != nil {
		check.FixHint = "add_dmarc_record"
		return check
	}
	dmarcCount := 0
	valid := false
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if !strings.HasPrefix(strings.ToLower(trimmed), "v=dmarc1") {
			continue
		}
		dmarcCount++
		check.Observed = append(check.Observed, trimmed)
		if validDMARC(trimmed) {
			valid = true
		}
	}
	switch {
	case dmarcCount == 0:
		check.Status = "missing"
		check.FixHint = "add_dmarc_record"
	case dmarcCount > 1:
		check.Status = "conflict"
		check.FixHint = "remove_duplicate_dmarc"
	case valid:
		check.Status = "ok"
	default:
		check.Status = "mismatch"
		check.FixHint = "strengthen_dmarc_policy"
	}
	return check
}

func checkOptionalTXTRecord(ctx context.Context, resolver Resolver, r dnsprovider.Record, key, prefix string) DNSRecordCheck {
	check := DNSRecordCheck{
		Key:      key,
		Type:     "TXT",
		Name:     r.Name,
		Expected: r.Value,
		Observed: []string{},
		Required: false,
		Status:   "missing",
	}
	values, err := resolver.LookupTXT(ctx, r.Name)
	if err != nil {
		check.FixHint = "add_" + key + "_record"
		return check
	}
	count := 0
	matched := false
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if !strings.HasPrefix(strings.ToLower(trimmed), strings.ToLower(prefix)) {
			continue
		}
		count++
		check.Observed = append(check.Observed, trimmed)
		if trimmed == strings.TrimSpace(r.Value) {
			matched = true
		}
	}
	switch {
	case count == 0:
		check.Status = "missing"
		check.FixHint = "add_" + key + "_record"
	case count > 1:
		check.Status = "conflict"
		check.FixHint = "remove_duplicate_" + key
	case matched:
		check.Status = "ok"
	default:
		check.Status = "mismatch"
		check.FixHint = "update_" + key + "_record"
	}
	return check
}

func checkCNAMERecord(ctx context.Context, resolver Resolver, r dnsprovider.Record) DNSRecordCheck {
	key := "autoconfig"
	lowerName := strings.ToLower(r.Name)
	switch {
	case strings.HasPrefix(lowerName, "autodiscover."):
		key = "autodiscover"
	case strings.HasPrefix(lowerName, "mta-sts."):
		key = "mta_sts"
	}
	expected := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(r.Value)), ".")
	check := DNSRecordCheck{
		Key:      key,
		Type:     "CNAME",
		Name:     r.Name,
		Expected: expected,
		Observed: []string{},
		Required: false,
		Status:   "missing",
	}
	target, err := resolver.LookupCNAME(ctx, r.Name)
	if err != nil {
		check.FixHint = "add_" + key + "_cname"
		return check
	}
	cleanTarget := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(target)), ".")
	cleanName := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(r.Name)), ".")
	if cleanTarget == "" || cleanTarget == cleanName {
		check.FixHint = "add_" + key + "_cname"
		return check
	}
	check.Observed = []string{cleanTarget}
	if cleanTarget == expected {
		check.Status = "ok"
		return check
	}
	check.Status = "mismatch"
	check.FixHint = "update_" + key + "_cname"
	return check
}

type ip4Resolver interface {
	LookupA(context.Context, string) ([]net.IP, error)
}

type ip6Resolver interface {
	LookupAAAA(context.Context, string) ([]net.IP, error)
}

// DiscoverPublicRecords probes public DNS for common apex and mail-related
// records and returns clean RemoteRecord entries suitable for managed-mode import.
func DiscoverPublicRecords(ctx context.Context, resolver Resolver, fqdn string) ([]dnsprovider.RemoteRecord, error) {
	fqdn = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(fqdn), "."))
	if fqdn == "" {
		return nil, errors.New("DNS_DOMAIN_REQUIRED")
	}
	if resolver == nil {
		resolver = NewFallbackResolver()
	}

	out := make([]dnsprovider.RemoteRecord, 0)
	appendRec := func(rec dnsprovider.Record) {
		out = append(out, dnsprovider.RemoteRecord{
			ID:     fmt.Sprintf("discover:%d", len(out)),
			Record: rec,
		})
	}

	probeIPs := func(name string) {
		if r4, ok := resolver.(ip4Resolver); ok {
			if ips, err := r4.LookupA(ctx, name); err == nil {
				for _, ip := range ips {
					if v4 := ip.To4(); v4 != nil {
						appendRec(dnsprovider.Record{Type: dnsprovider.RecordTypeA, Name: name, Value: v4.String(), TTL: dnsprovider.DefaultTTL})
					}
				}
			}
		}
		if r6, ok := resolver.(ip6Resolver); ok {
			if ips, err := r6.LookupAAAA(ctx, name); err == nil {
				for _, ip := range ips {
					if ip.To4() == nil && ip.To16() != nil {
						appendRec(dnsprovider.Record{Type: dnsprovider.RecordTypeAAAA, Name: name, Value: ip.String(), TTL: dnsprovider.DefaultTTL})
					}
				}
			}
		}
	}

	// 1. Apex @: A, AAAA, MX, TXT
	probeIPs(fqdn)
	if mxs, err := resolver.LookupMX(ctx, fqdn); err == nil {
		for _, mx := range mxs {
			host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(mx.Host)), ".")
			if host != "" {
				appendRec(dnsprovider.Record{Type: dnsprovider.RecordTypeMX, Name: fqdn, Value: host, Priority: int(mx.Pref), TTL: dnsprovider.DefaultTTL})
			}
		}
	}
	if txts, err := resolver.LookupTXT(ctx, fqdn); err == nil {
		for _, txt := range txts {
			if strings.TrimSpace(txt) != "" {
				appendRec(dnsprovider.Record{Type: dnsprovider.RecordTypeTXT, Name: fqdn, Value: txt, TTL: dnsprovider.DefaultTTL})
			}
		}
	}

	// 2. www.<fqdn>: CNAME or A/AAAA
	wwwName := "www." + fqdn
	wwwHasCNAME := false
	if cname, err := resolver.LookupCNAME(ctx, wwwName); err == nil {
		target := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(cname)), ".")
		if target != "" && target != wwwName {
			wwwHasCNAME = true
			appendRec(dnsprovider.Record{Type: dnsprovider.RecordTypeCNAME, Name: wwwName, Value: target, TTL: dnsprovider.DefaultTTL})
		}
	}
	if !wwwHasCNAME {
		probeIPs(wwwName)
	}

	// 3. _dmarc.<fqdn>: TXT
	dmarcName := "_dmarc." + fqdn
	if txts, err := resolver.LookupTXT(ctx, dmarcName); err == nil {
		for _, txt := range txts {
			if strings.TrimSpace(txt) != "" {
				appendRec(dnsprovider.Record{Type: dnsprovider.RecordTypeTXT, Name: dmarcName, Value: txt, TTL: dnsprovider.DefaultTTL})
			}
		}
	}

	// 4. autoconfig.<fqdn> & autodiscover.<fqdn>: CNAME
	for _, sub := range []string{"autoconfig." + fqdn, "autodiscover." + fqdn} {
		if cname, err := resolver.LookupCNAME(ctx, sub); err == nil {
			target := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(cname)), ".")
			if target != "" && target != sub {
				appendRec(dnsprovider.Record{Type: dnsprovider.RecordTypeCNAME, Name: sub, Value: target, TTL: dnsprovider.DefaultTTL})
			}
		}
	}

	return out, nil
}
