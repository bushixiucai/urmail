DROP FUNCTION IF EXISTS urmail_bind_domain_dns_credential(bigint, bigint, text, text, text, text, bigint, boolean);
DROP FUNCTION IF EXISTS urmail_delete_platform_dns_credential(bigint, bigint);
DROP FUNCTION IF EXISTS urmail_save_platform_dns_credential(bigint, text, text, text);

ALTER TABLE domains
    DROP COLUMN IF EXISTS dns_health_detail,
    DROP COLUMN IF EXISTS dns_last_checked_at,
    DROP COLUMN IF EXISTS dns_health_status,
    DROP COLUMN IF EXISTS dns_setup_mode;

ALTER TABLE dns_credentials
    DROP COLUMN IF EXISTS platform_credential_id;

DROP TABLE IF EXISTS platform_dns_credentials;
