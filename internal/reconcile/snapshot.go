package reconcile

import (
	"context"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/bushixiucai/urmail/internal/timeutil"

	"github.com/bushixiucai/urmail/internal/certs"
	"github.com/bushixiucai/urmail/internal/config"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/domain/caddysite"
	domainMail "github.com/bushixiucai/urmail/internal/domain/mail"
	"github.com/bushixiucai/urmail/internal/mail"
	"github.com/bushixiucai/urmail/internal/mail/caddy"
	"github.com/bushixiucai/urmail/internal/mail/dovecot"
	"github.com/bushixiucai/urmail/internal/mail/nginx"
	"github.com/bushixiucai/urmail/internal/mail/nsd"
	"github.com/bushixiucai/urmail/internal/mail/opendkim"
	"github.com/bushixiucai/urmail/internal/mail/postfix"
	"github.com/bushixiucai/urmail/internal/secrets"
	"github.com/bushixiucai/urmail/internal/store"
)

// StoreQuerier abstracts the platform queries needed to assemble snapshots.
type StoreQuerier interface {
	PlatformListTransportSecurity(context.Context) ([]store.PlatformListTransportSecurityRow, error)
	PlatformListDNSSecurity(context.Context) ([]store.PlatformListDNSSecurityRow, error)
	PlatformListSpamDeliveryPolicies(context.Context) ([]store.PlatformListSpamDeliveryPoliciesRow, error)
	PlatformListManagedDNS(context.Context) ([]store.PlatformListManagedDNSRow, error)
	PlatformListDomains(ctx context.Context) ([]store.PlatformListDomainsRow, error)
	PlatformListMailboxes(ctx context.Context) ([]store.PlatformListMailboxesRow, error)
	PlatformListAliases(ctx context.Context) ([]store.PlatformListAliasesRow, error)
	PlatformListDKIMDomains(ctx context.Context) ([]store.PlatformListDKIMDomainsRow, error)
}

type customSiteQuerier interface {
	PlatformListEnabledCaddySites(context.Context) ([]store.PlatformListEnabledCaddySitesRow, error)
	PlatformListCaddySiteRoutesBySite(context.Context, int64) ([]store.PlatformListCaddySiteRoutesBySiteRow, error)
}

type pluginRouteQuerier interface {
	ListEnabledPluginRoutes(context.Context) ([]nginx.PluginRoute, error)
}

// LoadCustomSites loads all enabled or maintenance-mode Caddy custom sites under platform scope.
func LoadCustomSites(ctx context.Context, q StoreQuerier) ([]nginx.CustomSiteConfig, error) {
	return loadCustomSites(isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform}), q)
}

// LoadPluginRoutes loads all routes declared by enabled, operator-approved plugins under platform scope.
func LoadPluginRoutes(ctx context.Context, q StoreQuerier) ([]nginx.PluginRoute, error) {
	prq, ok := q.(pluginRouteQuerier)
	if !ok {
		return nil, nil
	}
	return prq.ListEnabledPluginRoutes(isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform}))
}

func loadCustomSites(ctx context.Context, q StoreQuerier) ([]nginx.CustomSiteConfig, error) {
	csq, ok := q.(customSiteQuerier)
	if !ok {
		return nil, nil
	}
	rows, err := csq.PlatformListEnabledCaddySites(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]nginx.CustomSiteConfig, 0, len(rows))
	for _, r := range rows {
		var headersUp, headersDown map[string]string
		if len(r.ExtraHeadersUp) > 0 {
			_ = json.Unmarshal(r.ExtraHeadersUp, &headersUp)
		}
		if len(r.ExtraHeadersDown) > 0 {
			_ = json.Unmarshal(r.ExtraHeadersDown, &headersDown)
		}
		routeRows, err := csq.PlatformListCaddySiteRoutesBySite(ctx, r.ID)
		if err != nil {
			return nil, err
		}
		routes := make([]nginx.CustomSiteRouteConfig, 0, len(routeRows))
		for _, rr := range routeRows {
			var opts struct {
				PreserveHost       bool `json:"preserve_host"`
				InsecureSkipVerify bool `json:"insecure_skip_verify"`
				RedirectCode       int  `json:"redirect_code"`
			}
			if len(rr.Options) > 0 {
				_ = json.Unmarshal(rr.Options, &opts)
			}
			routes = append(routes, nginx.CustomSiteRouteConfig{
				PathPattern:        rr.PathPattern,
				StripPrefix:        rr.StripPrefix,
				RouteType:          rr.RouteType,
				Target:             rr.Target,
				PreserveHost:       opts.PreserveHost,
				InsecureSkipVerify: opts.InsecureSkipVerify,
				RedirectCode:       opts.RedirectCode,
			})
		}
		var secCfg caddysite.SecurityConfig
		if len(r.SecurityConfig) > 0 {
			_ = json.Unmarshal(r.SecurityConfig, &secCfg)
		}
		var proxyCfg caddysite.ProxyConfig
		if len(r.ProxyConfig) > 0 {
			_ = json.Unmarshal(r.ProxyConfig, &proxyCfg)
		}
		var wafCfg caddysite.WAFConfig
		if len(r.WafConfig) > 0 {
			_ = json.Unmarshal(r.WafConfig, &wafCfg)
		}
		var redirects []caddysite.RedirectRule
		if len(r.RedirectRules) > 0 {
			_ = json.Unmarshal(r.RedirectRules, &redirects)
		}
		out = append(out, nginx.CustomSiteConfig{
			SiteKey:               r.SiteKey,
			Domain:                r.Domain,
			Aliases:               r.Aliases,
			RedirectAliases:       r.RedirectAliases,
			Enabled:               r.Enabled,
			Mode:                  r.Mode,
			StaticSPAFallback:     r.StaticSpaFallback,
			StaticBrowse:          r.StaticBrowse,
			StaticIndexFiles:      r.StaticIndexFiles,
			UpstreamURL:           r.UpstreamUrl,
			PreserveHost:          r.PreserveHost,
			InsecureSkipVerify:    r.InsecureSkipVerify,
			ExtraHeadersUp:        headersUp,
			ExtraHeadersDown:      headersDown,
			TLSMode:               r.TlsMode,
			TLSCertFile:           r.CertPath,
			TLSKeyFile:            r.KeyPath,
			CustomDirectives:      r.CustomDirectives,
			ForceHTTPS:            r.ForceHttps,
			HSTSEnabled:           r.HstsEnabled,
			HSTSMaxAge:            int(r.HstsMaxAge),
			HSTSIncludeSubdomains: r.HstsIncludeSubdomains,
			CompressionEnabled:    r.CompressionEnabled,
			DisabledBehavior:      r.DisabledBehavior,
			MaintenanceHTML:       r.MaintenanceHtml,
			AccessLogEnabled:      r.AccessLogEnabled,
			SecurityConfig:        secCfg,
			ProxyConfig:           proxyCfg,
			WAFConfig:             wafCfg,
			RedirectRules:         redirects,
			Routes:                routes,
		})
	}
	return out, nil
}

// AssembleConfigContext builds the complete ConfigContext for all mail services
// by querying the database store and combining it with node-level runtime config.
func AssembleConfigContext(ctx context.Context, cfg *config.Config, q StoreQuerier, publicIPv4 string, nameservers []string) (*mail.ConfigContext, error) {
	// Configuration assembly is a trusted background/operator path over
	// platform-owned rows; user HTTP requests never call it.
	ctx = isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
	domains, err := q.PlatformListDomains(ctx)
	if err != nil {
		return nil, fmt.Errorf("list domains for snapshot: %w", err)
	}

	mailboxes, err := q.PlatformListMailboxes(ctx)
	if err != nil {
		return nil, fmt.Errorf("list mailboxes for snapshot: %w", err)
	}

	aliases, err := q.PlatformListAliases(ctx)
	if err != nil {
		return nil, fmt.Errorf("list aliases for snapshot: %w", err)
	}

	dkimRows, err := q.PlatformListDKIMDomains(ctx)
	if err != nil {
		return nil, fmt.Errorf("list DKIM domains for snapshot: %w", err)
	}
	dkimDomains := make([]opendkim.DomainKey, 0, len(dkimRows))
	dkimByDomain := make(map[string]opendkim.DomainKey, len(dkimRows))
	for _, row := range dkimRows {
		if !row.DkimPrivateKey.Valid || row.DkimPrivateKey.String == "" {
			continue
		}
		dkimDomains = append(dkimDomains, opendkim.DomainKey{
			Domain:     row.Fqdn,
			Selector:   row.DkimSelector,
			PrivateKey: row.DkimPrivateKey.String,
		})
		dkimByDomain[strings.ToLower(row.Fqdn)] = opendkim.DomainKey{
			Domain:     row.Fqdn,
			Selector:   row.DkimSelector,
			PrivateKey: row.DkimPrivateKey.String,
		}
	}

	spamRows, err := q.PlatformListSpamDeliveryPolicies(ctx)
	if err != nil {
		return nil, fmt.Errorf("list private spam delivery policies: %w", err)
	}
	if len(spamRows) > 10000 {
		return nil, fmt.Errorf("private spam delivery policy limit exceeded")
	}
	spamPolicies := make([]dovecot.SpamPolicy, 0, len(spamRows))
	for _, r := range spamRows {
		spamPolicies = append(spamPolicies, dovecot.SpamPolicy{MailboxAddress: r.MailboxAddress, Scope: r.Scope, SenderAddress: r.SenderAddress, SenderDomain: r.SenderDomain, List: r.List})
	}

	hostname := cfg.MyHostname
	if hostname == "" {
		hostname = "box." + cfg.PrimaryDomain
	}
	storageRoot := cfg.StorageRoot
	if storageRoot == "" {
		storageRoot = "/var/mail"
	}
	stateRoot := "/var/lib/urmail-agent"
	if strings.TrimSpace(cfg.AgentStateRoot) != "" {
		stateRoot = filepath.Clean(strings.TrimSpace(cfg.AgentStateRoot))
	}
	certFile := filepath.Join(stateRoot, "certs", "mail", hostname+".cert")
	keyFile := filepath.Join(stateRoot, "certs", "mail", hostname+".key")

	// 1. Postfix Snapshot
	pfDomains := make([]postfix.Domain, 0, len(domains))
	for _, d := range domains {
		pfDomains = append(pfDomains, postfix.Domain{
			FQDN:   d.Fqdn,
			Status: d.Status,
		})
	}

	pfMailboxes := make([]postfix.Mailbox, 0, len(mailboxes))
	for _, m := range mailboxes {
		pfMailboxes = append(pfMailboxes, postfix.Mailbox{
			ID: m.ID, TenantID: m.TenantID,
			Address: m.Address,
			Status:  m.Status,
		})
	}

	pfAliases := make([]postfix.Alias, 0, len(aliases))
	for _, a := range aliases {
		pfAliases = append(pfAliases, postfix.Alias{
			Domain:       a.Domain,
			LocalPart:    a.LocalPart,
			Target:       a.Target,
			Kind:         a.Kind,
			SenderLogins: a.SenderLogins,
		})
	}

	pfSnap := postfix.Snapshot{
		Domains:   pfDomains,
		Mailboxes: pfMailboxes,
		Aliases:   pfAliases,
	}

	// 2. NSD Snapshot. Delegated domains are DNS-hosted elsewhere and must
	// not be rendered as managed zones. The SOA serial is derived from the
	// domain row's updated_at (YYYYMMDDNN), never hardcoded.
	managedRows, err := q.PlatformListManagedDNS(ctx)
	if err != nil {
		return nil, fmt.Errorf("list confirmed managed DNS: %w", err)
	}
	managedRecords := map[string][]nsd.Record{}
	for _, row := range managedRows {
		var records []nsd.Record
		if json.Unmarshal(row.Records, &records) != nil {
			return nil, fmt.Errorf("invalid confirmed managed DNS records")
		}
		managedRecords[row.Fqdn] = records
	}
	nsdZones := make([]nsd.Zone, 0, len(domains))
	for _, d := range domains {
		if d.Mode == "delegated" || (d.ProvisioningState == "pending" && !d.DnsExplicit) {
			continue
		}
		updated := time.Now().UTC()
		if d.UpdatedAt != 0 {
			updated = timeutil.FromMicro(d.UpdatedAt).UTC()
		}
		var records []nsd.Record
		if d.DnsExplicit {
			var found bool
			records, found = managedRecords[d.Fqdn]
			if !found {
				return nil, fmt.Errorf("confirmed DNS zone missing")
			}
		}
		if dk, ok := dkimByDomain[strings.ToLower(d.Fqdn)]; ok && !d.DnsExplicit {
			txt, err := domainMail.PublicKeyTXT(dk.PrivateKey)
			if err != nil {
				return nil, fmt.Errorf("derive DKIM public key for %s: %w", d.Fqdn, err)
			}
			records = append(records, nsd.Record{
				Name:  dk.Selector + "._domainkey",
				Type:  "TXT",
				Value: txt,
			})
		}
		nsdZones = append(nsdZones, nsd.Zone{
			Domain:   d.Fqdn,
			Mode:     "managed",
			Serial:   ZoneSerial(updated),
			Records:  records,
			Explicit: d.DnsExplicit,
		})
	}

	if err := attachDNSSecurity(ctx, q, nsdZones); err != nil {
		return nil, err
	}
	// 3. Nginx Snapshot
	nginxDomains := make([]nginx.DomainConfig, 0, len(domains))
	for _, d := range domains {
		domainCert := filepath.Join(certs.DomainCertDir, d.Fqdn+".cert")
		domainKey := filepath.Join(certs.DomainCertDir, d.Fqdn+".key")
		// Do not emit a server block whose certificate does not exist yet:
		// nginx -t would fail and block every other tenant's configuration.
		// The certificate worker (F3) adds the block after issuance.
		if _, err := os.Stat(domainCert); err != nil {
			continue
		}
		if _, err := os.Stat(domainKey); err != nil {
			continue
		}
		nginxDomains = append(nginxDomains, nginx.DomainConfig{
			FQDN:              d.Fqdn,
			TLSCertFile:       domainCert,
			TLSKeyFile:        domainKey,
			ClientMaxBodySize: "128M",
			EnableWebmail:     true,
		})
	}

	if err := attachTransportSecurity(ctx, q, nsdZones, &nginxDomains, hostname); err != nil {
		return nil, err
	}
	if len(nameservers) == 0 {
		nameservers = []string{"ns1." + cfg.PrimaryDomain}
	}
	if publicIPv4 == "" {
		publicIPv4 = "127.0.0.1"
	}
	dovecotDB := cfg.DatabaseURLDovecot
	if dovecotDB == "" {
		// Development fallbacks; production sets URMAIL_DATABASE_URL_DOVECOT.
		dovecotDB = cfg.DatabaseURLPlatform
	}
	if dovecotDB == "" {
		dovecotDB = cfg.DatabaseURL
	}

	var masterBox *secrets.Box
	if cfg.MasterKeyPath != "" {
		if b, keyErr := secrets.Load(cfg.MasterKeyPath); keyErr == nil {
			masterBox = b
		} else if cfg.ArchiveEnabled {
			return nil, fmt.Errorf("load master key for archive signing: %w", keyErr)
		}
	} else if cfg.ArchiveEnabled {
		if _, keyErr := secrets.Load(cfg.MasterKeyPath); keyErr != nil {
			return nil, fmt.Errorf("load master key for archive signing: %w", keyErr)
		}
	}

	var archiveHMACKey []byte
	if cfg.ArchiveEnabled && masterBox != nil {
		archiveHMACKey = masterBox.DeriveKey(domainMail.ArchiveHMACKeyLabel)
	}

	dovecotNode := dovecot.NodeConfig{
		SpamPolicies:  spamPolicies,
		V80Preserve:   cfg.PostfixV80Preserve,
		Hostname:      hostname,
		PrimaryDomain: cfg.PrimaryDomain,
		StorageRoot:   storageRoot,
		TLSCertFile:   certFile,
		TLSKeyFile:    keyFile,
		DatabaseURL:   dovecotDB,
		MailUID:       cfg.MailUser,
		MailGID:       cfg.MailGroup,
		AuthEngine:    cfg.AuthEngineName(),
	}
	if masterSecret := deriveDovecotMasterSecret(masterBox); masterSecret != "" {
		masterUserName := strings.TrimSpace(os.Getenv("URMAIL_DOVECOT_MASTER_USER"))
		if masterUserName == "" {
			masterUserName = defaultDovecotMasterUser
		}
		dovecotNode.MasterUserEnabled = true
		dovecotNode.MasterUserName = masterUserName
		dovecotNode.MasterUserPasswordHash = dovecotSHA512Hash(masterSecret)
	}

	result := &mail.ConfigContext{
		PostfixNode: postfix.NodeConfig{
			Hostname:                 hostname,
			PrimaryDomain:            cfg.PrimaryDomain,
			StorageRoot:              storageRoot,
			TLSCertFile:              certFile,
			TLSKeyFile:               keyFile,
			PolicyEnabled:            cfg.PolicyEnabled,
			V80Preserve:              cfg.PostfixV80Preserve,
			PreserveExternalOpenDKIM: cfg.PreserveExternalOpenDKIM,
			PolicySocket:             cfg.PolicySocket,
			ArchiveEnabled:           cfg.ArchiveEnabled,
			ArchiveHMACKey:           archiveHMACKey,
			ReceiveAuthMilterAddr:    cfg.ReceiveAuthMilterListen,
		},
		PostfixSnap: pfSnap,

		DovecotNode: dovecotNode,

		NSDNode: nsd.NodeConfig{
			ListenAddresses: cfg.DNSListenAddresses,
			Hostname:        hostname,
			PrimaryDomain:   cfg.PrimaryDomain,
			PublicIPv4:      publicIPv4,
			Nameservers:     nameservers,
		},
		NSDSnap: nsd.Snapshot{Zones: nsdZones},

		RenderRoot:      cfg.RenderedConfigDir,
		GrafanaHostname: cfg.GrafanaHostname,
		AuthProxyTarget: cfg.AuthProxyTarget,
		AdminIPPort:     cfg.AdminIPPort,
		NginxNode: nginx.NodeConfig{
			PrimaryDomain: cfg.PrimaryDomain,
			StorageRoot:   storageRoot,
			// nginx backends are validated to carry an explicit scheme.
			BackendHTTP:    withHTTPScheme(cfg.ListenAddr),
			WebmailBackend: webmailBackend(cfg),
		},
		NginxSnap: nginx.Snapshot{Domains: nginxDomains},

		DKIM: opendkim.Snapshot{Domains: dkimDomains},
	}
	if cfg.RenderedConfigDir != "" && !strings.EqualFold(strings.TrimSpace(os.Getenv("URMAIL_STATIC_FRONTEND")), "false") {
		result.CaddyRender = caddy.RenderConfig{
			StaticFrontend: true,
			DefaultLanding: strings.TrimSpace(os.Getenv("URMAIL_DEFAULT_LANDING")),
			ConsoleHost:    strings.TrimSpace(os.Getenv("URMAIL_CONSOLE_HOST")),
			WebmailHost:    strings.TrimSpace(os.Getenv("URMAIL_WEBMAIL_HOST")),
		}
	}
	if customSites, err := loadCustomSites(ctx, q); err != nil {
		return nil, err
	} else if len(customSites) > 0 {
		result.NginxSnap.CustomSites = customSites
	}
	if pluginRoutes, err := LoadPluginRoutes(ctx, q); err != nil {
		return nil, err
	} else if len(pluginRoutes) > 0 {
		result.NginxSnap.PluginRoutes = pluginRoutes
	}
	if err := reserveZoneSerials(ctx, q, result.NSDNode, &result.NSDSnap); err != nil {
		return nil, err
	}
	return result, nil
}

// ZoneSerial derives an NSD SOA serial from a timestamp in the YYYYMMDDNN
// form: the UTC date plus a two-digit intra-day sequence (96 fifteen-minute
// buckets). Buckets keep serials increasing within a day without a shared
// counter, and a domain edit moves updated_at and therefore the serial.
func ZoneSerial(t time.Time) uint32 {
	date := t.Format("20060102")
	bucket := (t.Hour()*60 + t.Minute()) / 15 // 0..95
	if bucket < 0 {
		bucket = 0
	}
	if bucket > 98 {
		bucket = 98
	}
	n, err := strconv.ParseUint(fmt.Sprintf("%s%02d", date, bucket+1), 10, 32)
	if err != nil {
		return 1
	}
	return uint32(n)
}

func webmailBackend(cfg *config.Config) string {
	if cfg.RoundcubeEnabled {
		return "http://127.0.0.1:8888"
	}
	return ""
}

// ApplyParams deliberately excludes paths, node configuration and file bodies.
// The caller can only supply bounded domain data consumed by pure generators.
type ApplyParams struct {
	SpamPolicies []dovecot.SpamPolicy `json:"spam_policies,omitempty"`
	Postfix      postfix.Snapshot     `json:"postfix"`
	DNS          nsd.Snapshot         `json:"dns"`
	DKIM         opendkim.Snapshot    `json:"dkim"`
}

// BuildApplyParams constructs an ApplyParams from a ConfigContext, ensuring that
// Postfix, DNS, DKIM, and Dovecot SpamPolicies are always complete and consistent.
func BuildApplyParams(ctx *mail.ConfigContext) ApplyParams {
	if ctx == nil {
		return ApplyParams{}
	}
	return ApplyParams{
		Postfix:      ctx.PostfixSnap,
		DNS:          ctx.NSDSnap,
		DKIM:         ctx.DKIM,
		SpamPolicies: ctx.DovecotNode.SpamPolicies,
	}
}

const (
	defaultDovecotMasterUser = "urmail-master"
	dovecotMasterKeyLabel    = "urmail-dovecot-master-user-v1"
)

func deriveDovecotMasterSecret(box *secrets.Box) string {
	if env := strings.TrimSpace(os.Getenv("URMAIL_DOVECOT_MASTER_SECRET")); env != "" {
		return env
	}
	if box == nil {
		return ""
	}
	derived := box.DeriveKey(dovecotMasterKeyLabel)
	if len(derived) == 0 {
		return ""
	}
	return hex.EncodeToString(derived)
}

func dovecotSHA512Hash(secret string) string {
	sum := sha512.Sum512([]byte(secret))
	return "{SHA512}" + base64.StdEncoding.EncodeToString(sum[:])
}
