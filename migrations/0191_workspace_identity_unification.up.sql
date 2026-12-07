-- W1 Identity Unification & Cold-Start Setup State (W-04 / W-05 / W-16)
ALTER TABLE identity.admin_profiles
    ADD COLUMN IF NOT EXISTS mailbox_id BIGINT REFERENCES public.mailboxes(id) ON DELETE SET NULL;

CREATE UNIQUE INDEX IF NOT EXISTS idx_admin_profiles_mailbox_id
    ON identity.admin_profiles (mailbox_id)
    WHERE mailbox_id IS NOT NULL;

-- Bind existing administrators to active mailboxes matching their email address.
UPDATE identity.admin_profiles ap
SET mailbox_id = m.id,
    updated_at = now()
FROM public.users u
JOIN public.mailboxes m
  ON lower(m.address) = lower(u.email)
 AND m.status = 'active'
WHERE ap.user_id = u.id
  AND ap.mailbox_id IS NULL;

-- Track fresh-install cold-start initialization state (/setup).
CREATE TABLE IF NOT EXISTS identity.setup_state (
    id SMALLINT PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    initialized BOOLEAN NOT NULL DEFAULT false,
    primary_domain TEXT,
    initial_admin_email TEXT,
    initialized_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- If the instance already has active domains or admins, mark setup as initialized
-- so /setup remains permanently closed on existing deployments.
INSERT INTO identity.setup_state (id, initialized, primary_domain, initial_admin_email, initialized_at)
SELECT 1,
       true,
       (SELECT name FROM public.domains ORDER BY id ASC LIMIT 1),
       (SELECT email FROM public.users ORDER BY id ASC LIMIT 1),
       now()
WHERE EXISTS (SELECT 1 FROM public.domains)
   OR EXISTS (SELECT 1 FROM identity.admin_profiles)
ON CONFLICT (id) DO NOTHING;

DO $$
DECLARE
    role_name text;
BEGIN
    FOREACH role_name IN ARRAY ARRAY['urmail_platform', 'urmail_app', 'urmail_svc_identity', 'urmail_identity']
    LOOP
        IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = role_name) THEN
            EXECUTE format('GRANT USAGE ON SCHEMA identity TO %I', role_name);
            EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON identity.setup_state TO %I', role_name);
        END IF;
    END LOOP;
END
$$;
