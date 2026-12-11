-- Accounts are mailbox-primary: a console administrator and its mailbox are one
-- account, the mailbox credential is the password, and an administrator without a
-- hosted mailbox cannot sign in. This migration converges existing data onto that model.
--
--   1. bind email-shaped administrators to the active mailbox with the same address;
--   2. backfill mailboxes.user_id from the binding (it was left at the default 0);
--   3. make the mailbox MFA authoritative for bound pairs, and never drop protection
--      that only one side had;
--   4. remove administrator rows that have no active mailbox (they could never sign in).
--      Only rows that can hold console access (admin profile, platform admin or tenant
--      role) are removed; inert rows with no privileges are left alone.
--
-- Passwords are not touched here: the two stores use different hash schemes, so the
-- derived users.password_hash is refreshed from the verified plaintext on the next
-- successful sign-in or password change.

DO $$
DECLARE
    t record;
    u record;
    bound integer := 0;
    removed integer := 0;
    disabled integer := 0;
BEGIN
    FOR t IN SELECT id FROM public.tenants ORDER BY id LOOP
        PERFORM set_config('urmail.tenant_id', t.id::text, true);

        -- 1. bind by address
        UPDATE identity.admin_profiles ap
        SET mailbox_id = pick.mid, updated_at = now()
        FROM (
            SELECT DISTINCT ON (m.id) m.id AS mid, us.id AS uid
            FROM public.users us
            JOIN public.mailboxes m
              ON lower(m.address) = lower(us.email)
             AND m.status = 'active'
             AND m.tenant_id = t.id
            ORDER BY m.id, us.id
        ) pick
        WHERE ap.user_id = pick.uid
          AND ap.mailbox_id IS NULL
          AND NOT EXISTS (SELECT 1 FROM identity.admin_profiles x WHERE x.mailbox_id = pick.mid);
        GET DIAGNOSTICS bound = ROW_COUNT;

        -- 2. backfill the owner link
        UPDATE public.mailboxes m
        SET user_id = ap.user_id, updated_at = now()
        FROM identity.admin_profiles ap
        WHERE ap.mailbox_id = m.id
          AND m.tenant_id = t.id
          AND (m.user_id IS NULL OR m.user_id = 0);

        -- 3a. mailbox MFA is authoritative
        UPDATE public.users us
        SET mfa_enabled = true,
            mfa_secret = m.mfa_secret,
            mfa_recovery_codes = COALESCE(m.mfa_recovery_codes, '[]'::jsonb)
        FROM identity.admin_profiles ap
        JOIN public.mailboxes m ON m.id = ap.mailbox_id
        WHERE ap.user_id = us.id
          AND m.tenant_id = t.id
          AND m.mfa_enabled = true
          AND m.mfa_secret IS NOT NULL
          AND (us.mfa_enabled = false OR us.mfa_secret IS DISTINCT FROM m.mfa_secret);

        -- 3b. never drop protection only the administrator row had
        UPDATE public.mailboxes m
        SET mfa_enabled = true,
            mfa_secret = us.mfa_secret,
            mfa_recovery_codes = COALESCE(us.mfa_recovery_codes, '[]'::jsonb)
        FROM identity.admin_profiles ap
        JOIN public.users us ON us.id = ap.user_id
        WHERE ap.mailbox_id = m.id
          AND m.tenant_id = t.id
          AND us.mfa_enabled = true
          AND us.mfa_secret IS NOT NULL
          AND m.mfa_enabled = false;
    END LOOP;

    -- 4. administrators with no active mailbox can never sign in
    FOR u IN
        SELECT us.id
        FROM public.users us
        WHERE NOT EXISTS (
            SELECT 1
            FROM identity.admin_profiles ap
            JOIN public.mailboxes m ON m.id = ap.mailbox_id
            WHERE ap.user_id = us.id AND m.status = 'active'
        )
          AND (
              EXISTS (SELECT 1 FROM identity.admin_profiles ap WHERE ap.user_id = us.id)
              OR EXISTS (SELECT 1 FROM public.platform_admins pa WHERE pa.user_id = us.id)
              OR EXISTS (SELECT 1 FROM public.user_tenant_roles r WHERE r.user_id = us.id)
          )
    LOOP
        BEGIN
            DELETE FROM public.users WHERE id = u.id;
            removed := removed + 1;
        EXCEPTION WHEN OTHERS THEN
            -- Referenced by history that must be kept: keep the row, but unusable.
            UPDATE public.users SET status = 'disabled' WHERE id = u.id;
            disabled := disabled + 1;
        END;
    END LOOP;

    RAISE NOTICE 'account_mailbox_primary: removed % mailbox-less administrator row(s), disabled %', removed, disabled;
END $$;
