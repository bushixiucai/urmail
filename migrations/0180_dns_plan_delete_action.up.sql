ALTER TABLE dns_record_actions DROP CONSTRAINT IF EXISTS dns_record_actions_kind_check;
ALTER TABLE dns_record_actions ADD CONSTRAINT dns_record_actions_kind_check CHECK (kind IN ('create', 'update', 'delete'));
