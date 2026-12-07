-- Backfill mailboxes for existing console administrators whose domain exists
-- and bind identity.admin_profiles.mailbox_id where missing.
SELECT set_config('urmail.tenant_id', '1', true);

-- 1. Link existing mailboxes matching admin email addresses.
UPDATE identity.admin_profiles ap
SET mailbox_id = m.id,
    updated_at = now()
FROM public.users u
JOIN public.mailboxes m
  ON lower(m.address) = lower(u.email)
WHERE ap.user_id = u.id
  AND ap.mailbox_id IS NULL;

-- 2. Provision mailboxes for remaining admins whose email domain exists in public.domains.
INSERT INTO public.mailboxes (
    tenant_id,
    domain_id,
    local_part,
    address,
    display_name,
    password_hash,
    status,
    quota_bytes,
    user_id
)
SELECT
    1,
    d.id,
    split_part(lower(u.email), '@', 1),
    lower(u.email),
    u.display_name,
    u.password_hash,
    'active',
    0,
    u.id
FROM identity.admin_profiles ap
JOIN public.users u
  ON u.id = ap.user_id
JOIN public.domains d
  ON lower(d.fqdn) = split_part(lower(u.email), '@', 2)
WHERE ap.mailbox_id IS NULL
  AND u.email LIKE '%@%'
  AND split_part(lower(u.email), '@', 1) <> ''
ON CONFLICT DO NOTHING;

-- 3. Bind newly provisioned mailboxes to identity.admin_profiles.
UPDATE identity.admin_profiles ap
SET mailbox_id = m.id,
    updated_at = now()
FROM public.users u
JOIN public.mailboxes m
  ON lower(m.address) = lower(u.email)
WHERE ap.user_id = u.id
  AND ap.mailbox_id IS NULL;
