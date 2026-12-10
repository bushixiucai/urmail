-- Preserve the effective pre-upgrade policy. Previously, a disabled domain
-- policy with no allowlist implicitly followed the platform.
ALTER TABLE integration.appearance_settings ALTER COLUMN user_choice_enabled DROP NOT NULL;
UPDATE integration.appearance_settings SET user_choice_enabled=NULL
WHERE scope='domain' AND NOT user_choice_enabled AND cardinality(user_choice_theme_ids)=0;

-- Remove the retired extension layout only at the top level. An unrelated
-- theme configuration can legitimately use the same key inside "custom".
ALTER TABLE integration.theme_options ADD COLUMN legacy_extension_layout jsonb;
UPDATE integration.theme_options
SET legacy_extension_layout =
      CASE WHEN options ? 'extension_layout' THEN jsonb_build_object('options',options->'extension_layout') ELSE '{}'::jsonb END
      || CASE WHEN options_draft ? 'extension_layout' THEN jsonb_build_object('draft',options_draft->'extension_layout') ELSE '{}'::jsonb END,
    options = options - 'extension_layout',
    options_draft = options_draft - 'extension_layout'
WHERE options ? 'extension_layout' OR options_draft ? 'extension_layout';
