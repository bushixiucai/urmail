-- Revert unified account profiles and linked mail accounts.

DROP POLICY IF EXISTS linked_accounts_isolation ON mailbox.linked_accounts;
DROP TABLE IF EXISTS mailbox.linked_accounts;

DROP POLICY IF EXISTS account_profiles_isolation ON mailbox.account_profiles;
DROP TABLE IF EXISTS mailbox.account_profiles;
