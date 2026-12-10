-- Use a typed identity: a package named 'notes' is independent of the built-in app.
ALTER TABLE integration.plugin_visibility_policies RENAME TO app_access_policies;
ALTER TABLE integration.app_access_policies
    DROP CONSTRAINT fk_plugin_visibility_policies_plugin,
    DROP CONSTRAINT plugin_visibility_policies_pkey;
ALTER TABLE integration.app_access_policies RENAME COLUMN plugin_id TO app_id;
ALTER TABLE integration.app_access_policies
    ADD COLUMN app_kind text NOT NULL DEFAULT 'plugin'
        CHECK (app_kind IN ('builtin', 'plugin', 'ai_task')),
    ADD COLUMN plugin_ref text GENERATED ALWAYS AS
        (CASE WHEN app_kind = 'plugin' THEN app_id END) STORED
        REFERENCES integration.plugins(id) ON DELETE CASCADE,
    ADD COLUMN deny_all boolean NOT NULL DEFAULT false,
    ADD COLUMN denied_domain_ids bigint[] NOT NULL DEFAULT '{}',
    ADD COLUMN denied_department_ids bigint[] NOT NULL DEFAULT '{}',
    ADD COLUMN denied_group_ids bigint[] NOT NULL DEFAULT '{}',
    ADD PRIMARY KEY (app_kind, app_id),
    ADD CHECK (app_kind <> 'builtin' OR app_id IN ('tasks','notes'));
-- In v4 a missing visibility row granted every member within the install scope access.
-- Materialize that behavior only for installed and enabled packages.
INSERT INTO integration.app_access_policies (app_kind, app_id, visibility_mode)
SELECT 'plugin', id, 'all' FROM integration.plugins WHERE enabled
ON CONFLICT (app_kind, app_id) DO NOTHING;

-- On a re-upgrade, resume the typed policies and original built-in tables.
-- Only v5-owned policy identities are archived. Keep v4 operator edits to
-- plugin visibility and its conservative projections in the live table.
DO $restore$
DECLARE tab text;
BEGIN
    IF to_regclass('urmail_app_access_0213_rollback.policies') IS NULL THEN
        RETURN;
    END IF;
    INSERT INTO integration.app_access_policies
        (app_kind, app_id, visibility_mode, domain_ids, department_ids, group_ids,
         deny_all, denied_domain_ids, denied_department_ids, denied_group_ids, updated_at)
    SELECT app_kind, app_id, visibility_mode, domain_ids, department_ids, group_ids,
           deny_all, denied_domain_ids, denied_department_ids, denied_group_ids, updated_at
    FROM urmail_app_access_0213_rollback.policies;
    FOREACH tab IN ARRAY ARRAY['tasks','note_spaces','notes','note_revisions','note_comments','note_attachments'] LOOP
        IF to_regclass('urmail_app_access_0213_rollback.' || tab) IS NOT NULL THEN
            EXECUTE format('DROP VIEW workspace.%I',tab);
            EXECUTE format('ALTER TABLE urmail_app_access_0213_rollback.%I SET SCHEMA workspace',tab);
        END IF;
    END LOOP;
    DROP TABLE urmail_app_access_0213_rollback.policies;
    DROP SCHEMA urmail_app_access_0213_rollback;
END $restore$;
