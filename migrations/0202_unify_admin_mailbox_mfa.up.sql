-- Idempotently synchronize MFA state between linked console admin users
-- (public.users) and their bound mailboxes (public.mailboxes).
SELECT set_config('urmail.tenant_id', '1', true);

-- 1. Backfill mailbox MFA from admin user MFA where admin has MFA enabled
--    and the linked mailbox does not.
UPDATE public.mailboxes m
SET mfa_enabled = true,
    mfa_secret = u.mfa_secret,
    mfa_recovery_codes = COALESCE(u.mfa_recovery_codes, '[]'::jsonb)
FROM identity.admin_profiles ap
JOIN public.users u
  ON u.id = ap.user_id
WHERE ap.mailbox_id = m.id
  AND ap.mailbox_id IS NOT NULL
  AND u.mfa_enabled = true
  AND m.mfa_enabled = false;

-- 2. Backfill admin user MFA from linked mailbox MFA where mailbox has MFA
--    enabled and the linked admin user does not.
UPDATE public.users u
SET mfa_enabled = true,
    mfa_secret = m.mfa_secret,
    mfa_recovery_codes = COALESCE(m.mfa_recovery_codes, '[]'::jsonb)
FROM identity.admin_profiles ap
JOIN public.mailboxes m
  ON m.id = ap.mailbox_id
WHERE ap.user_id = u.id
  AND ap.mailbox_id IS NOT NULL
  AND m.mfa_enabled = true
  AND u.mfa_enabled = false;
