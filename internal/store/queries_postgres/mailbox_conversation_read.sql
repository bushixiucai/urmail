-- name: ConversationReadLongSort :one
SELECT (
    EXISTS (
        SELECT 1 FROM mailbox_conversation_rows r
        WHERE r.tenant_id=sqlc.arg(tenant_id) AND r.mailbox_id=sqlc.arg(mailbox_id)
          AND r.folder=sqlc.arg(folder) AND r.uid_validity=sqlc.arg(uid_validity)
          AND (length(lower(r.representative_subject))>256 OR length(lower(r.representative_sender))>256)
    )
    OR (sqlc.arg(history)::boolean AND EXISTS (
        SELECT 1 FROM mailbox_conversation_row_history h
        WHERE h.tenant_id=sqlc.arg(tenant_id) AND h.mailbox_id=sqlc.arg(mailbox_id)
          AND h.folder=sqlc.arg(folder) AND h.uid_validity=sqlc.arg(uid_validity)
          AND (length(lower(h.representative_subject))>256 OR length(lower(h.representative_sender))>256)
          AND h.expires_at>now()
    ))
)::boolean AS long_values;

-- name: ConversationReadFilteredCounts :one
SELECT count(DISTINCT conversation_id)::bigint AS group_count,
       count(*)::bigint AS message_count
FROM mailbox_conversation_messages
WHERE tenant_id=sqlc.arg(tenant_id) AND mailbox_id=sqlc.arg(mailbox_id)
  AND folder=sqlc.arg(folder) AND uid_validity=sqlc.arg(uid_validity)
  AND NOT ('\Deleted'=ANY(flags)) AND uid=ANY(sqlc.arg(matches)::bigint[]);

-- name: ConversationReadSelectedUIDs :many
SELECT conversation_id,uid
FROM mailbox_conversation_messages
WHERE tenant_id=sqlc.arg(tenant_id) AND mailbox_id=sqlc.arg(mailbox_id)
  AND folder=sqlc.arg(folder) AND uid_validity=sqlc.arg(uid_validity)
  AND NOT ('\Deleted'=ANY(flags))
  AND conversation_id=ANY(sqlc.arg(groups)::text[])
  AND (NOT sqlc.arg(filtered)::boolean OR uid=ANY(sqlc.arg(matches)::bigint[]))
ORDER BY uid LIMIT sqlc.arg(row_limit)::int;

-- name: ConversationReadAnchor :one
SELECT conversation_id
FROM mailbox_conversation_messages
WHERE tenant_id=sqlc.arg(tenant_id) AND mailbox_id=sqlc.arg(mailbox_id)
  AND folder=sqlc.arg(folder) AND uid_validity=sqlc.arg(uid_validity)
  AND NOT ('\Deleted'=ANY(flags))
  AND uid=sqlc.arg(uid);

-- name: ConversationReadMemberCounts :one
SELECT coalesce(sum(member_count),0)::bigint AS total,
       coalesce(sum(unread_count) FILTER (WHERE folder=sqlc.arg(origin)),0)::bigint AS unread
FROM mailbox_conversation_rows m
WHERE m.tenant_id=sqlc.arg(tenant_id) AND m.mailbox_id=sqlc.arg(mailbox_id)
  AND m.conversation_id=sqlc.arg(conversation_id)
 AND (m.folder,m.uid_validity) IN (SELECT unnest(sqlc.arg(folders)::text[]),unnest(sqlc.arg(validities)::bigint[]));

-- name: ConversationReadMemberDate :one
SELECT m.member_date
FROM mailbox_conversation_messages m
WHERE m.tenant_id=sqlc.arg(tenant_id) AND m.mailbox_id=sqlc.arg(mailbox_id)
  AND m.conversation_id=sqlc.arg(conversation_id)
 AND (m.folder,m.uid_validity) IN (SELECT unnest(sqlc.arg(folders)::text[]),unnest(sqlc.arg(validities)::bigint[]))
  AND NOT ('\Deleted'=ANY(m.flags)) AND m.folder=sqlc.arg(point_folder) AND m.uid=sqlc.arg(point_uid);

-- name: ConversationReadOlderCount :one
SELECT count(*)::bigint
FROM mailbox_conversation_messages m
WHERE m.tenant_id=sqlc.arg(tenant_id) AND m.mailbox_id=sqlc.arg(mailbox_id)
  AND m.conversation_id=sqlc.arg(conversation_id)
 AND (m.folder,m.uid_validity) IN (SELECT unnest(sqlc.arg(folders)::text[]),unnest(sqlc.arg(validities)::bigint[]))
  AND NOT ('\Deleted'=ANY(m.flags))
  AND (m.member_date,m.folder,m.uid) < (sqlc.arg(point_date)::timestamptz,sqlc.arg(point_folder)::text,sqlc.arg(point_uid)::bigint);

-- name: ConversationReadWindow :many
-- Each directional branch remains an index range scan even with a generic plan.
WITH visible AS NOT MATERIALIZED (
    SELECT m.folder, m.uid, m.member_date
    FROM mailbox_conversation_messages m
    WHERE m.tenant_id=sqlc.arg(tenant_id) AND m.mailbox_id=sqlc.arg(mailbox_id)
      AND m.conversation_id=sqlc.arg(conversation_id)
      AND (m.folder, m.uid_validity) IN (SELECT unnest(sqlc.arg(folders)::text[]), unnest(sqlc.arg(validities)::bigint[]))
      AND NOT ('\Deleted'=ANY(m.flags))
)
SELECT w.folder, w.uid, w.member_date
FROM (
    (SELECT folder, uid, member_date FROM visible
     WHERE sqlc.arg(direction)::text='Earlier'
       AND (member_date, folder, uid) < (sqlc.arg(point_date)::timestamptz, sqlc.arg(point_folder)::text, sqlc.arg(point_uid)::bigint)
     ORDER BY member_date DESC, folder DESC, uid DESC LIMIT sqlc.arg(row_limit)::int)
    UNION ALL
    (SELECT folder, uid, member_date FROM visible
     WHERE sqlc.arg(direction)::text='Later'
       AND (member_date, folder, uid) > (sqlc.arg(point_date)::timestamptz, sqlc.arg(point_folder)::text, sqlc.arg(point_uid)::bigint)
     ORDER BY member_date ASC, folder ASC, uid ASC LIMIT sqlc.arg(row_limit)::int)
    UNION ALL
    (SELECT folder, uid, member_date FROM visible
     WHERE sqlc.arg(direction)::text='AtOrAfter'
       AND (member_date, folder, uid) >= (sqlc.arg(point_date)::timestamptz, sqlc.arg(point_folder)::text, sqlc.arg(point_uid)::bigint)
     ORDER BY member_date ASC, folder ASC, uid ASC LIMIT sqlc.arg(row_limit)::int)
) w
ORDER BY w.member_date, w.folder, w.uid;
