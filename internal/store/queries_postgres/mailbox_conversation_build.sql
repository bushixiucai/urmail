-- name: ConversationMailboxAddress :one
SELECT m.address FROM mailboxes m
JOIN domains d ON d.tenant_id=m.tenant_id AND d.id=m.domain_id
JOIN tenants t ON t.id=m.tenant_id
WHERE m.tenant_id=$1 AND m.id=$2 AND m.status='active' AND d.status='active' AND t.status='active'
FOR SHARE OF m,d,t;

-- name: ConversationLockMailbox :exec
-- sqllint:ignore-tenant
SELECT pg_advisory_xact_lock(hashtextextended('conversation-index:' || sqlc.arg(mailbox_id)::bigint::text,0));

-- name: ConversationFolderStates :many
SELECT * FROM mailbox_conversation_folders WHERE tenant_id=$1 AND mailbox_id=$2 ORDER BY folder;

-- name: ConversationSetEnabled :execrows
UPDATE mailbox_conversation_folders SET enabled=$4, revision=revision+CASE WHEN enabled AND NOT $4 THEN 1 ELSE 0 END,
min_page_revision=CASE WHEN enabled AND NOT $4 THEN revision+1 ELSE min_page_revision END
WHERE tenant_id=$1 AND mailbox_id=$2 AND folder=$3;

-- name: ConversationForgetFolder :exec
DELETE FROM mailbox_conversation_folders WHERE tenant_id=$1 AND mailbox_id=$2 AND folder=$3;

-- name: ConversationStoreFolder :exec
INSERT INTO mailbox_conversation_folders (tenant_id,mailbox_id,folder,uid_validity,guid,uid_next,message_count,highest_modseq,revision,indexed_at,enabled)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,now(),$10)
ON CONFLICT(tenant_id,mailbox_id,folder) DO UPDATE SET uid_next=excluded.uid_next,
message_count=excluded.message_count, highest_modseq=excluded.highest_modseq,
revision=excluded.revision, indexed_at=now();

-- name: ConversationDeleteMissing :execrows
DELETE FROM mailbox_conversation_messages WHERE tenant_id=$1 AND mailbox_id=$2 AND folder=$3 AND NOT (uid=ANY(sqlc.arg(live_uids)::bigint[]));

-- name: ConversationAddMessages :exec
INSERT INTO mailbox_conversation_messages (tenant_id,mailbox_id,folder,uid_validity,uid,sender_date,arrival_date,subject,sender,size_bytes,flags,message_id,reply_ids)
SELECT sqlc.arg(tenant_id)::bigint,sqlc.arg(mailbox_id)::bigint,sqlc.arg(folder)::text,sqlc.arg(uid_validity)::bigint,
m.uid,m.sender_date,m.arrival_date,m.subject,m.sender,m.size_bytes,m.flags,m.message_id,m.reply_ids
FROM jsonb_to_recordset(sqlc.arg(data)::jsonb) AS m(uid bigint,sender_date timestamptz,arrival_date timestamptz,subject text,sender text,size_bytes bigint,flags text[],message_id text,reply_ids text[]);

-- name: ConversationVisibilityChanged :one
SELECT EXISTS(
 SELECT 1 FROM mailbox_conversation_messages m
 WHERE m.tenant_id=sqlc.arg(tenant_id) AND m.mailbox_id=sqlc.arg(mailbox_id) AND m.folder=sqlc.arg(folder)
 AND m.uid=ANY(sqlc.arg(uids)::bigint[]) AND (('\Deleted'=ANY(m.flags))<>(m.uid=ANY(sqlc.arg(deleted)::bigint[])))
);

-- name: ConversationSyncFlags :exec
UPDATE mailbox_conversation_messages m SET flags=s.flags
FROM jsonb_to_recordset(sqlc.arg(data)::jsonb) AS s(uid bigint,flags text[])
WHERE m.tenant_id=sqlc.arg(tenant_id) AND m.mailbox_id=sqlc.arg(mailbox_id) AND m.folder=sqlc.arg(folder) AND m.uid=s.uid AND m.flags IS DISTINCT FROM s.flags;

-- name: ConversationEdges :many
SELECT folder,uid_validity,uid,conversation_id,message_id,reply_ids FROM mailbox_conversation_messages
WHERE tenant_id=$1 AND mailbox_id=$2 ORDER BY folder,uid;

-- name: ConversationSetGroups :exec
UPDATE mailbox_conversation_messages m SET conversation_id=u.group_id
FROM jsonb_to_recordset(sqlc.arg(data)::jsonb) AS u(folder text,uid bigint,group_id text)
WHERE m.tenant_id=sqlc.arg(tenant_id) AND m.mailbox_id=sqlc.arg(mailbox_id) AND m.folder=u.folder AND m.uid=u.uid;

-- name: ConversationDropOldGroups :exec
WITH removed AS MATERIALIZED (
 SELECT r.folder,r.uid_validity,r.conversation_id FROM mailbox_conversation_rows r WHERE r.tenant_id=$1 AND r.mailbox_id=$2 AND (sqlc.narg(groups)::text[] IS NULL OR r.conversation_id=ANY(sqlc.narg(groups)::text[]))
 EXCEPT
 SELECT m.folder,m.uid_validity,m.conversation_id FROM mailbox_conversation_messages m WHERE m.tenant_id=$1 AND m.mailbox_id=$2 AND NOT ('\Deleted'=ANY(m.flags)) AND (sqlc.narg(groups)::text[] IS NULL OR m.conversation_id=ANY(sqlc.narg(groups)::text[]))
)
DELETE FROM mailbox_conversation_rows a USING removed d
WHERE a.tenant_id=$1 AND a.mailbox_id=$2 AND (a.folder,a.uid_validity,a.conversation_id)=(d.folder,d.uid_validity,d.conversation_id);

-- name: ConversationBuildGroups :exec
INSERT INTO mailbox_conversation_rows AS a (tenant_id,mailbox_id,folder,uid_validity,conversation_id,start_revision,member_count,unread_count,latest_uid,earliest_uid,latest_date,earliest_date,latest_arrival,earliest_arrival,representative_subject,representative_sender,representative_size)
SELECT m.tenant_id,m.mailbox_id,m.folder,m.uid_validity,m.conversation_id,f.revision,count(*),
count(*) FILTER(WHERE NOT ('\Seen'=ANY(m.flags))),
(array_agg(m.uid ORDER BY m.sender_date DESC NULLS LAST,m.uid DESC))[1],
(array_agg(m.uid ORDER BY m.sender_date ASC NULLS LAST,m.uid ASC))[1],
max(m.sender_date),min(m.sender_date),max(m.arrival_date),min(m.arrival_date),
(array_agg(m.subject ORDER BY m.sender_date DESC NULLS LAST,m.uid DESC))[1],
(array_agg(m.sender ORDER BY m.sender_date DESC NULLS LAST,m.uid DESC))[1],
(array_agg(m.size_bytes ORDER BY m.sender_date DESC NULLS LAST,m.uid DESC))[1]
FROM mailbox_conversation_messages m JOIN mailbox_conversation_folders f ON f.tenant_id=m.tenant_id AND f.mailbox_id=m.mailbox_id AND f.folder=m.folder AND f.uid_validity=m.uid_validity WHERE m.tenant_id=$1 AND m.mailbox_id=$2 AND NOT ('\Deleted'=ANY(m.flags)) AND (sqlc.narg(groups)::text[] IS NULL OR m.conversation_id=ANY(sqlc.narg(groups)::text[]))
GROUP BY m.tenant_id,m.mailbox_id,m.folder,m.uid_validity,m.conversation_id,f.revision
ON CONFLICT(tenant_id,mailbox_id,folder,uid_validity,conversation_id) DO UPDATE SET
member_count=excluded.member_count,unread_count=excluded.unread_count,latest_uid=excluded.latest_uid,earliest_uid=excluded.earliest_uid,
latest_date=excluded.latest_date,earliest_date=excluded.earliest_date,latest_arrival=excluded.latest_arrival,earliest_arrival=excluded.earliest_arrival, representative_subject=excluded.representative_subject, representative_sender=excluded.representative_sender, representative_size=excluded.representative_size
WHERE (a.member_count,a.unread_count,a.latest_uid,a.earliest_uid,a.latest_date,a.earliest_date,a.latest_arrival,a.earliest_arrival)
 IS DISTINCT FROM (excluded.member_count,excluded.unread_count,excluded.latest_uid,excluded.earliest_uid,excluded.latest_date,excluded.earliest_date,excluded.latest_arrival,excluded.earliest_arrival);

-- name: ConversationCountFolders :exec
UPDATE mailbox_conversation_folders f SET row_count=s.groups, visible_count=s.visible
FROM (
 SELECT p.folder, count(a.conversation_id) AS groups, coalesce(sum(a.member_count),0)::bigint AS visible
 FROM mailbox_conversation_folders p LEFT JOIN mailbox_conversation_rows a
 ON a.tenant_id=p.tenant_id AND a.mailbox_id=p.mailbox_id AND a.folder=p.folder AND a.uid_validity=p.uid_validity
 WHERE p.tenant_id=$1 AND p.mailbox_id=$2 GROUP BY p.folder
) s WHERE f.tenant_id=$1 AND f.mailbox_id=$2 AND f.folder=s.folder
AND (f.row_count,f.visible_count) IS DISTINCT FROM (s.groups,s.visible);

-- name: ConversationCountMembers :one
SELECT count(*) FROM mailbox_conversation_messages WHERE tenant_id=$1 AND mailbox_id=$2 AND folder=$3;

-- name: ConversationAdvanceOtherFolders :exec
UPDATE mailbox_conversation_folders SET revision=revision+1
WHERE tenant_id=$1 AND mailbox_id=$2 AND NOT (folder=ANY(sqlc.arg(touched)::text[]));

-- name: ConversationInvalidatePages :exec
UPDATE mailbox_conversation_folders SET min_page_revision=revision WHERE tenant_id=$1 AND mailbox_id=$2;

-- name: ConversationExpireHistory :exec
DELETE FROM mailbox_conversation_row_history WHERE tenant_id=$1 AND mailbox_id=$2 AND expires_at<=now();

-- name: ConversationHasExpiredHistory :one
SELECT EXISTS(SELECT 1 FROM mailbox_conversation_row_history h WHERE h.tenant_id=$1 AND h.mailbox_id=$2 AND expires_at<=now()) OR EXISTS (SELECT 1 FROM mailbox_conversation_header_stage s WHERE s.tenant_id=$1 AND s.mailbox_id=$2 AND staged_at<now()-interval '7 days');

-- name: ConversationStageHeaders :exec
INSERT INTO mailbox_conversation_header_stage(tenant_id,mailbox_id,folder,guid,uid_validity,uid,header)
SELECT sqlc.arg(tenant_id)::bigint,sqlc.arg(mailbox_id)::bigint,sqlc.arg(folder)::text,sqlc.arg(guid)::text,sqlc.arg(uid_validity)::bigint,
 (j->>'uid')::bigint,j FROM jsonb_array_elements(sqlc.arg(data)::jsonb) j
ON CONFLICT DO NOTHING;

-- name: ConversationStagedRanges :many
SELECT c.folder,c.guid,c.uid_validity,min(c.uid)::bigint AS first_uid,max(c.uid)::bigint AS last_uid
FROM (SELECT folder,guid,uid_validity,uid,uid-row_number() OVER(PARTITION BY folder,guid,uid_validity ORDER BY uid) AS island
 FROM mailbox_conversation_header_stage WHERE tenant_id=$1 AND mailbox_id=$2) c
GROUP BY c.folder,c.guid,c.uid_validity,c.island ORDER BY c.folder,c.guid,c.uid_validity,first_uid;

-- name: ConversationPublishStaged :execrows
INSERT INTO mailbox_conversation_messages(tenant_id,mailbox_id,folder,uid_validity,uid,sender_date,arrival_date,subject,sender,size_bytes,flags,message_id,reply_ids)
SELECT s.tenant_id,s.mailbox_id,s.folder,s.uid_validity,s.uid,h.sender_date,h.arrival_date,h.subject,h.sender,h.size_bytes,'{}'::text[],h.message_id,h.reply_ids
FROM mailbox_conversation_header_stage s,
LATERAL jsonb_to_record(s.header) h(sender_date timestamptz,arrival_date timestamptz,subject text,sender text,size_bytes bigint,message_id text,reply_ids text[])
WHERE s.tenant_id=sqlc.arg(tenant_id) AND s.mailbox_id=sqlc.arg(mailbox_id) AND s.folder=sqlc.arg(folder)
AND s.guid=sqlc.arg(guid) AND s.uid_validity=sqlc.arg(uid_validity) AND s.uid=ANY(sqlc.arg(uids)::bigint[]);

-- name: ConversationClearStaged :exec
DELETE FROM mailbox_conversation_header_stage WHERE tenant_id=$1 AND mailbox_id=$2 AND folder=$3;

-- name: ConversationExpireStage :exec
DELETE FROM mailbox_conversation_header_stage WHERE tenant_id=$1 AND mailbox_id=$2 AND staged_at<now()-interval '7 days';

-- name: ConversationFlagStates :many
SELECT uid,conversation_id,flags FROM mailbox_conversation_messages
WHERE tenant_id=$1 AND mailbox_id=$2 AND folder=$3 AND uid_validity=$4 AND uid=ANY(sqlc.arg(uids)::bigint[]);

-- name: ConversationAdjustUnreadCounts :execrows
UPDATE mailbox_conversation_rows r SET unread_count=r.unread_count+d.delta
FROM jsonb_to_recordset(sqlc.arg(data)::jsonb) AS d(conversation_id text,delta bigint)
WHERE r.tenant_id=sqlc.arg(tenant_id) AND r.mailbox_id=sqlc.arg(mailbox_id)
AND r.folder=sqlc.arg(folder) AND r.uid_validity=sqlc.arg(uid_validity) AND r.conversation_id=d.conversation_id;
