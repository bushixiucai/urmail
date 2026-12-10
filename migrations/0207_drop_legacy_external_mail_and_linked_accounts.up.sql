-- 0207_drop_legacy_external_mail_and_linked_accounts.up.sql
-- Drop legacy external-mail tables and mailbox.linked_accounts,
-- and migrate plugin_account_links.external_chat_id into generic preferences/external_subject.

DROP TABLE IF EXISTS mailbox.external_messages CASCADE;
DROP TABLE IF EXISTS mailbox.external_sync_runs CASCADE;
DROP TABLE IF EXISTS mailbox.external_oauth_apps CASCADE;
DROP TABLE IF EXISTS mailbox.linked_accounts CASCADE;

DO $$
BEGIN
    IF EXISTS (
        SELECT 1
        FROM information_schema.columns
        WHERE table_schema = 'integration'
          AND table_name = 'plugin_account_links'
          AND column_name = 'external_chat_id'
    ) THEN
        UPDATE integration.plugin_account_links
        SET preferences = jsonb_set(
                COALESCE(preferences, '{}'::jsonb),
                '{external_chat_id}',
                to_jsonb(external_chat_id),
                true
            ),
            external_subject = CASE
                WHEN COALESCE(TRIM(external_subject), '') = '' THEN external_chat_id::text
                ELSE external_subject
            END
        WHERE external_chat_id IS NOT NULL;

        ALTER TABLE integration.plugin_account_links
            DROP COLUMN IF EXISTS external_chat_id;
    END IF;
END $$;
