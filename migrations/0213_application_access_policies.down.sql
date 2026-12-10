-- v4 has no built-in or AI task policy identity. Retain these exact rows
-- outside its namespaces until v5 can enforce them again.
CREATE SCHEMA urmail_app_access_0213_rollback;
REVOKE ALL ON SCHEMA urmail_app_access_0213_rollback FROM PUBLIC;
CREATE TABLE urmail_app_access_0213_rollback.policies AS
    SELECT app_kind, app_id, visibility_mode, domain_ids, department_ids, group_ids,
           deny_all, denied_domain_ids, denied_department_ids, denied_group_ids, updated_at
    FROM integration.app_access_policies WHERE app_kind IN ('builtin','ai_task');

-- The old application reads workspace tables directly without a member-policy
-- check. A restricted built-in is unavailable during rollback. Empty read-only
-- views keep its old list endpoints usable and leave unrelated apps writable.
DO $guard$
DECLARE
    tab text;
    role_name text;
    restricted_app record;
BEGIN
    FOR restricted_app IN
        SELECT app_kind, app_id FROM urmail_app_access_0213_rollback.policies
        WHERE visibility_mode <> 'all' OR deny_all OR cardinality(denied_domain_ids) > 0
           OR cardinality(denied_department_ids) > 0 OR cardinality(denied_group_ids) > 0
    LOOP
        IF restricted_app.app_kind = 'ai_task' THEN
            -- The official v4 AI application has no per-task gate.
            UPDATE integration.plugins SET enabled=false WHERE id='urmail-ai' AND enabled;
            CONTINUE;
        END IF;
        FOREACH tab IN ARRAY CASE restricted_app.app_id
            WHEN 'tasks' THEN ARRAY['tasks']
            WHEN 'notes' THEN ARRAY['note_spaces','notes','note_revisions','note_comments','note_attachments']
        END LOOP
            EXECUTE format('ALTER TABLE workspace.%I SET SCHEMA urmail_app_access_0213_rollback',tab);
            EXECUTE format('CREATE VIEW workspace.%I AS SELECT * FROM urmail_app_access_0213_rollback.%I LIMIT 0',tab,tab);
            FOREACH role_name IN ARRAY ARRAY['urmail_app','urmail_platform','urmail_svc_workspace'] LOOP
                IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname=role_name) THEN
                    EXECUTE format('GRANT SELECT ON workspace.%I TO %I',tab,role_name);
                END IF;
            END LOOP;
        END LOOP;
    END LOOP;
END $guard$;

-- A v4 allow-list cannot express negative rules. Keep affected packages closed.
UPDATE integration.app_access_policies
SET visibility_mode = 'custom', domain_ids = '{}', department_ids = '{}', group_ids = '{}'
WHERE app_kind = 'plugin' AND
      (deny_all OR cardinality(denied_domain_ids) > 0 OR
       cardinality(denied_department_ids) > 0 OR cardinality(denied_group_ids) > 0);
-- Missing rows would otherwise reopen packages installed under v5 on downgrade.
INSERT INTO integration.app_access_policies (app_kind, app_id, visibility_mode)
SELECT 'plugin', id, 'custom' FROM integration.plugins
ON CONFLICT (app_kind, app_id) DO NOTHING;
DELETE FROM integration.app_access_policies WHERE app_kind <> 'plugin';
ALTER TABLE integration.app_access_policies
    DROP CONSTRAINT app_access_policies_pkey,
    DROP COLUMN plugin_ref, DROP COLUMN app_kind,
    DROP COLUMN deny_all, DROP COLUMN denied_domain_ids,
    DROP COLUMN denied_department_ids, DROP COLUMN denied_group_ids;
ALTER TABLE integration.app_access_policies RENAME COLUMN app_id TO plugin_id;
ALTER TABLE integration.app_access_policies RENAME TO plugin_visibility_policies;
ALTER TABLE integration.plugin_visibility_policies
    ADD PRIMARY KEY (plugin_id),
    ADD CONSTRAINT fk_plugin_visibility_policies_plugin
        FOREIGN KEY (plugin_id) REFERENCES integration.plugins(id) ON DELETE CASCADE;
