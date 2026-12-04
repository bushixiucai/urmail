-- Read-only mailserver views for Dovecot/Postfix over public tables.
CREATE SCHEMA IF NOT EXISTS mailserver;

CREATE OR REPLACE VIEW mailserver.active_domains AS
SELECT
    d.id,
    d.tenant_id,
    d.fqdn,
    d.mode,
    d.status,
    d.provisioning_state,
    d.dns_explicit,
    d.mx_host,
    d.tls_mode,
    d.verified_at,
    d.created_at
FROM public.domains d
JOIN public.tenants t ON t.id = d.tenant_id
WHERE d.status = 'active'
  AND t.status = 'active';

CREATE OR REPLACE VIEW mailserver.active_mailboxes AS
SELECT
    m.id,
    m.tenant_id,
    m.domain_id,
    d.fqdn,
    m.local_part,
    m.address,
    m.display_name,
    m.password_hash,
    m.quota_bytes,
    m.bytes_used,
    m.send_enabled,
    m.mfa_enabled,
    m.sieve_mode,
    m.password_version,
    m.status,
    m.created_at
FROM public.mailboxes m
JOIN public.domains d ON d.id = m.domain_id AND d.tenant_id = m.tenant_id
JOIN public.tenants t ON t.id = m.tenant_id
WHERE m.status = 'active'
  AND d.status = 'active'
  AND t.status = 'active';

CREATE OR REPLACE VIEW mailserver.active_aliases AS
SELECT
    a.id,
    a.tenant_id,
    a.domain_id,
    d.fqdn AS domain,
    a.local_part,
    a.target,
    a.kind,
    a.sender_logins,
    a.active,
    a.created_at
FROM public.mailbox_aliases a
JOIN public.domains d ON d.id = a.domain_id AND d.tenant_id = a.tenant_id
JOIN public.tenants t ON t.id = a.tenant_id
WHERE a.active = true
  AND d.status = 'active'
  AND t.status = 'active';

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_dovecot') THEN
        GRANT USAGE ON SCHEMA mailserver TO urmail_dovecot;
        GRANT SELECT ON mailserver.active_mailboxes, mailserver.active_domains, mailserver.active_aliases TO urmail_dovecot;
    END IF;
END
$$;
