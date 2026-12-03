-- Unpublished immutable header batches survive collector interruption. The
-- application role has no access, including within the owning mailbox.
CREATE TABLE mailbox_conversation_header_stage (
 tenant_id bigint NOT NULL, mailbox_id bigint NOT NULL, folder text NOT NULL, guid text NOT NULL,
 uid_validity bigint NOT NULL, uid bigint NOT NULL, header jsonb NOT NULL, staged_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(tenant_id,mailbox_id,folder,guid,uid_validity,uid),
 FOREIGN KEY(tenant_id,mailbox_id) REFERENCES mailboxes(tenant_id,id) ON DELETE CASCADE
);
CREATE TABLE mailbox_conversation_folders (
 tenant_id bigint NOT NULL, mailbox_id bigint NOT NULL, folder text NOT NULL,
 uid_validity bigint NOT NULL CHECK(uid_validity BETWEEN 1 AND 4294967295),
 guid text NOT NULL, uid_next bigint NOT NULL CHECK(uid_next BETWEEN 1 AND 4294967295),
 message_count bigint NOT NULL CHECK(message_count >= 0),
 highest_modseq bigint NOT NULL CHECK(highest_modseq > 0),
 revision bigint NOT NULL CHECK(revision > 0), min_page_revision bigint NOT NULL DEFAULT 1, indexed_at timestamptz NOT NULL,
 row_count bigint NOT NULL DEFAULT 0, visible_count bigint NOT NULL DEFAULT 0,
 enabled boolean NOT NULL DEFAULT false,
 PRIMARY KEY (tenant_id, mailbox_id, folder),
 UNIQUE (tenant_id, mailbox_id, folder, uid_validity),
 FOREIGN KEY (tenant_id, mailbox_id) REFERENCES mailboxes(tenant_id,id) ON DELETE CASCADE
);
CREATE TABLE mailbox_conversation_messages (
 tenant_id bigint NOT NULL, mailbox_id bigint NOT NULL, folder text NOT NULL,
 uid_validity bigint NOT NULL, uid bigint NOT NULL CHECK(uid BETWEEN 1 AND 4294967295),
 conversation_id text NOT NULL DEFAULT '', sender_date timestamptz, arrival_date timestamptz NOT NULL,
 member_date timestamptz GENERATED ALWAYS AS (COALESCE(sender_date,arrival_date)) STORED,
 subject text NOT NULL, sender text NOT NULL, size_bytes bigint NOT NULL CHECK(size_bytes >= 0),
 flags text[] NOT NULL, message_id text NOT NULL, reply_ids text[] NOT NULL,
 PRIMARY KEY (tenant_id, mailbox_id, folder, uid_validity, uid),
 FOREIGN KEY (tenant_id, mailbox_id, folder, uid_validity)
 REFERENCES mailbox_conversation_folders(tenant_id,mailbox_id,folder,uid_validity) ON DELETE CASCADE
);
CREATE INDEX mailbox_conversation_members_idx ON mailbox_conversation_messages
 (tenant_id,mailbox_id,conversation_id,folder,uid_validity,uid);

CREATE INDEX mailbox_conversation_member_time_idx ON mailbox_conversation_messages
 (tenant_id,mailbox_id,conversation_id,member_date,folder,uid)
 WHERE NOT ('\Deleted'=ANY(flags));

CREATE TABLE mailbox_conversation_rows (
 tenant_id bigint NOT NULL, mailbox_id bigint NOT NULL, folder text NOT NULL,
 uid_validity bigint NOT NULL, conversation_id text NOT NULL, start_revision bigint NOT NULL, member_count bigint NOT NULL,
 unread_count bigint NOT NULL, latest_uid bigint NOT NULL, earliest_uid bigint NOT NULL,
 latest_date timestamptz, earliest_date timestamptz,
 date_key_desc timestamptz GENERATED ALWAYS AS (COALESCE(latest_date,'-infinity'::timestamptz)) STORED,
 date_key_asc timestamptz GENERATED ALWAYS AS (COALESCE(latest_date,'infinity'::timestamptz)) STORED,
 latest_arrival timestamptz NOT NULL, earliest_arrival timestamptz NOT NULL,
 representative_subject text NOT NULL, representative_sender text NOT NULL, representative_size bigint NOT NULL,
 subject_key text GENERATED ALWAYS AS (left(lower(representative_subject),256)) STORED,
 sender_key text GENERATED ALWAYS AS (left(lower(representative_sender),256)) STORED,
 PRIMARY KEY(tenant_id,mailbox_id,folder,uid_validity,conversation_id),
 FOREIGN KEY (tenant_id,mailbox_id,folder,uid_validity)
 REFERENCES mailbox_conversation_folders(tenant_id,mailbox_id,folder,uid_validity) ON DELETE CASCADE
);
-- An open page may keep its old order for a short time. History contains
-- only ordering keys; the reader still checks live IMAP authorization.
CREATE TABLE mailbox_conversation_row_history (
 tenant_id bigint NOT NULL, mailbox_id bigint NOT NULL, folder text NOT NULL,
 uid_validity bigint NOT NULL, conversation_id text NOT NULL,
 start_revision bigint NOT NULL, end_revision bigint NOT NULL,
 expires_at timestamptz NOT NULL,
 latest_date timestamptz, latest_arrival timestamptz NOT NULL,
 date_key_desc timestamptz GENERATED ALWAYS AS (COALESCE(latest_date,'-infinity'::timestamptz)) STORED,
 date_key_asc timestamptz GENERATED ALWAYS AS (COALESCE(latest_date,'infinity'::timestamptz)) STORED,
 representative_subject text NOT NULL, representative_sender text NOT NULL, representative_size bigint NOT NULL,
 subject_key text GENERATED ALWAYS AS (left(lower(representative_subject),256)) STORED,
 sender_key text GENERATED ALWAYS AS (left(lower(representative_sender),256)) STORED,
 PRIMARY KEY (tenant_id,mailbox_id,folder,uid_validity,conversation_id,start_revision),
 FOREIGN KEY (tenant_id,mailbox_id,folder,uid_validity)
 REFERENCES mailbox_conversation_folders(tenant_id,mailbox_id,folder,uid_validity) ON DELETE CASCADE,
 CHECK(start_revision<=end_revision)
);
CREATE INDEX mailbox_conversation_history_expiry ON mailbox_conversation_row_history(tenant_id,mailbox_id,expires_at);

CREATE INDEX mailbox_conversation_newest_idx ON mailbox_conversation_rows
 (tenant_id,mailbox_id,folder,uid_validity,date_key_desc DESC,conversation_id DESC);
CREATE INDEX mailbox_conversation_oldest_idx ON mailbox_conversation_rows
 (tenant_id,mailbox_id,folder,uid_validity,date_key_asc ASC,conversation_id ASC);
CREATE INDEX mailbox_conversation_arrival_idx ON mailbox_conversation_rows
 (tenant_id,mailbox_id,folder,uid_validity,latest_arrival DESC,conversation_id DESC);
CREATE INDEX mailbox_conversation_subject_idx ON mailbox_conversation_rows
 (tenant_id,mailbox_id,folder,uid_validity,subject_key,conversation_id ASC);
CREATE INDEX mailbox_conversation_sender_idx ON mailbox_conversation_rows
 (tenant_id,mailbox_id,folder,uid_validity,sender_key,conversation_id ASC);
CREATE INDEX mailbox_conversation_size_idx ON mailbox_conversation_rows
 (tenant_id,mailbox_id,folder,uid_validity,representative_size,conversation_id ASC);
CREATE INDEX mailbox_conversation_long_text_keys_idx ON mailbox_conversation_rows
 (tenant_id,mailbox_id,folder,uid_validity)
 WHERE length(lower(representative_subject))>256 OR length(lower(representative_sender))>256;
CREATE INDEX mailbox_conversation_history_newest_idx ON mailbox_conversation_row_history
 (tenant_id,mailbox_id,folder,uid_validity,date_key_desc DESC,conversation_id DESC);
CREATE INDEX mailbox_conversation_history_oldest_idx ON mailbox_conversation_row_history
 (tenant_id,mailbox_id,folder,uid_validity,date_key_asc ASC,conversation_id ASC);
CREATE INDEX mailbox_conversation_history_arrival_idx ON mailbox_conversation_row_history
 (tenant_id,mailbox_id,folder,uid_validity,latest_arrival DESC,conversation_id DESC);
CREATE INDEX mailbox_conversation_history_subject_idx ON mailbox_conversation_row_history
 (tenant_id,mailbox_id,folder,uid_validity,subject_key,conversation_id ASC);
CREATE INDEX mailbox_conversation_history_sender_idx ON mailbox_conversation_row_history
 (tenant_id,mailbox_id,folder,uid_validity,sender_key,conversation_id ASC);
CREATE INDEX mailbox_conversation_history_size_idx ON mailbox_conversation_row_history
 (tenant_id,mailbox_id,folder,uid_validity,representative_size,conversation_id ASC);
CREATE INDEX mailbox_conversation_history_long_text_keys_idx ON mailbox_conversation_row_history
 (tenant_id,mailbox_id,folder,uid_validity)
 WHERE length(lower(representative_subject))>256 OR length(lower(representative_sender))>256;

CREATE FUNCTION conversation_keep_sort_keys() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE published bigint;
BEGIN
 IF TG_OP='UPDATE' AND
 (OLD.latest_date,OLD.latest_arrival,OLD.representative_subject,OLD.representative_sender,OLD.representative_size)
 IS NOT DISTINCT FROM
 (NEW.latest_date,NEW.latest_arrival,NEW.representative_subject,NEW.representative_sender,NEW.representative_size) THEN
  NEW.start_revision:=OLD.start_revision;
  RETURN NEW;
 END IF;
 SELECT revision INTO published FROM mailbox_conversation_folders WHERE
 tenant_id=OLD.tenant_id AND mailbox_id=OLD.mailbox_id AND folder=OLD.folder AND uid_validity=OLD.uid_validity;
 -- Cascading folder/owner deletion removes history too.
 IF FOUND AND published>OLD.start_revision THEN
  INSERT INTO mailbox_conversation_row_history(tenant_id,mailbox_id,folder,uid_validity,conversation_id,start_revision,end_revision,expires_at,latest_date,latest_arrival,representative_subject,representative_sender,representative_size)
  VALUES(OLD.tenant_id,OLD.mailbox_id,OLD.folder,OLD.uid_validity,OLD.conversation_id,
   OLD.start_revision,published-1,clock_timestamp()+interval '5 minutes',OLD.latest_date,
   OLD.latest_arrival,OLD.representative_subject,OLD.representative_sender,OLD.representative_size);
 END IF;
 IF TG_OP='DELETE' THEN RETURN OLD; END IF;
 NEW.start_revision:=published;
 RETURN NEW;
END;
$$;
CREATE TRIGGER conversation_track_sort_keys BEFORE UPDATE OR DELETE ON mailbox_conversation_rows
 FOR EACH ROW EXECUTE FUNCTION conversation_keep_sort_keys();

DO $$
DECLARE tbl text;
BEGIN
 FOREACH tbl IN ARRAY ARRAY['mailbox_conversation_folders','mailbox_conversation_messages','mailbox_conversation_rows','mailbox_conversation_row_history','mailbox_conversation_header_stage'] LOOP
  EXECUTE format('ALTER TABLE %I OWNER TO urmail_platform', tbl);
  EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', tbl);
  EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', tbl);
  EXECUTE format('CREATE POLICY mailbox_owner ON %I USING (
   tenant_id=NULLIF(current_setting(''urmail.tenant_id'',true),'''')::bigint AND
   mailbox_id=NULLIF(current_setting(''urmail.mailbox_id'',true),'''')::bigint)
   WITH CHECK (tenant_id=NULLIF(current_setting(''urmail.tenant_id'',true),'''')::bigint AND
   mailbox_id=NULLIF(current_setting(''urmail.mailbox_id'',true),'''')::bigint)', tbl);
  IF tbl <> 'mailbox_conversation_header_stage' THEN
   EXECUTE format('GRANT SELECT ON %I TO urmail_app', tbl);
  ELSE
   EXECUTE format('REVOKE ALL ON %I FROM urmail_app', tbl);
  END IF;
 END LOOP;
END $$;
