-- name: WorkspaceSearchCalendar :many
SELECT e.id, e.summary, extract(epoch FROM e.starts_at)::bigint AS starts_at
FROM mailbox_events e JOIN mailbox_calendars c ON (c.tenant_id,c.mailbox_id,c.id)=(e.tenant_id,e.mailbox_id,e.calendar_id)
WHERE e.tenant_id=$1 AND e.mailbox_id=$2 AND e.deleted_at IS NULL AND c.deleted_at IS NULL
    AND strpos(lower(e.summary || ' ' || e.description || ' ' || e.location), lower(sqlc.arg(term)::text)) > 0
ORDER BY e.updated_at DESC, e.id DESC LIMIT sqlc.arg(page_limit)::int;

-- name: WorkspaceSearchContacts :many
SELECT c.id, c.display_name, c.emails
FROM mailbox_contacts c JOIN mailbox_addressbooks a ON (a.tenant_id,a.mailbox_id,a.id)=(c.tenant_id,c.mailbox_id,c.addressbook_id)
WHERE c.tenant_id=$1 AND c.mailbox_id=$2 AND c.deleted_at IS NULL AND a.deleted_at IS NULL
    AND strpos(lower(c.display_name || ' ' || c.given_name || ' ' || c.family_name || ' ' || c.emails::text), lower(sqlc.arg(term)::text)) > 0
ORDER BY c.display_name,c.id LIMIT sqlc.arg(page_limit)::int;

-- name: WorkspaceSearchCollaboration :many
WITH owned AS (
  SELECT t.id, t.title, t.description AS body, t.creator_mailbox_id AS owner_id, t.scope_type AS scope, t.scope_id, t.updated_at, 0::bigint AS space_id
  FROM workspace.tasks t WHERE sqlc.arg(app_id)::text='tasks' AND t.tenant_id=sqlc.arg(tenant_id)
  UNION ALL
  SELECT n.id,n.title,n.content_md,s.owner_mailbox_id,s.visibility,s.scope_id,n.updated_at,n.space_id
  FROM workspace.notes n JOIN workspace.note_spaces s ON s.id=n.space_id AND s.tenant_id=n.tenant_id
  WHERE sqlc.arg(app_id)::text='notes' AND n.tenant_id=sqlc.arg(tenant_id)
)
SELECT o.id,o.title,o.space_id FROM owned o
WHERE strpos(lower(o.title || ' ' || o.body),lower(sqlc.arg(term)::text)) > 0 AND (
    (o.scope='personal' AND o.owner_id=sqlc.arg(mailbox_id)::bigint)
    OR (o.scope='team' AND EXISTS (SELECT 1 FROM public.mailboxes m WHERE m.tenant_id=sqlc.arg(tenant_id) AND m.id=sqlc.arg(mailbox_id) AND m.status='active'))
    OR (o.scope='department' AND EXISTS (SELECT 1 FROM identity.department_members dm JOIN identity.departments d ON d.id=dm.department_id
        WHERE d.tenant_id=sqlc.arg(tenant_id) AND dm.department_id=o.scope_id AND dm.mailbox_id=sqlc.arg(mailbox_id)))
    OR (o.scope='group' AND EXISTS (SELECT 1 FROM identity.group_members gm JOIN identity.groups g ON g.id=gm.group_id
        WHERE g.tenant_id=sqlc.arg(tenant_id) AND gm.group_id=o.scope_id AND gm.mailbox_id=sqlc.arg(mailbox_id))))
ORDER BY o.updated_at DESC, o.id DESC LIMIT sqlc.arg(page_limit)::int;
