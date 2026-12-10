-- A disabled domain with an empty list would inherit the platform on old
-- cores. A base entry is inert while choice is disabled and preserves the lock.
UPDATE integration.appearance_settings SET user_choice_theme_ids=ARRAY['builtin-default']
WHERE scope='domain' AND NOT user_choice_enabled AND cardinality(user_choice_theme_ids)=0;
UPDATE integration.appearance_settings SET user_choice_enabled=false WHERE user_choice_enabled IS NULL;
ALTER TABLE integration.appearance_settings ALTER COLUMN user_choice_enabled SET NOT NULL;

-- A discarded draft stays discarded. Restore only the removed fields on
-- records that still exist and keep all edits to branding or theme options.
UPDATE integration.theme_options
SET options = CASE WHEN legacy_extension_layout ? 'options'
      THEN options || jsonb_build_object('extension_layout',legacy_extension_layout->'options') ELSE options END,
    options_draft = CASE WHEN options_draft IS NOT NULL AND legacy_extension_layout ? 'draft'
      THEN options_draft || jsonb_build_object('extension_layout',legacy_extension_layout->'draft') ELSE options_draft END
WHERE legacy_extension_layout IS NOT NULL;
ALTER TABLE integration.theme_options DROP COLUMN legacy_extension_layout;
