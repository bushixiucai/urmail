ALTER TABLE identity.oauth_tokens
  DROP CONSTRAINT IF EXISTS oauth_tokens_subject_check;

ALTER TABLE identity.oauth_tokens
  ADD CONSTRAINT oauth_tokens_subject_check
  CHECK (
    (sub_type = 'mailbox'::text AND (mailbox_id IS NOT NULL OR account_profile_id IS NOT NULL))
    OR (sub_type = 'admin'::text AND user_id IS NOT NULL)
  );
