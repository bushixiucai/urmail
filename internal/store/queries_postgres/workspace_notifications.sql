-- name: WorkspaceCreateNotification :one
INSERT INTO workspace.notifications (tenant_id, mailbox_id, source_app, type_id, event_key, title_key, body_key, params, link, inapp, expires_at)
SELECT sqlc.arg(tenant_id)::bigint, sqlc.arg(mailbox_id)::bigint, t.source_app, t.type_id, sqlc.arg(event_key)::text,
       sqlc.arg(title_key)::text, sqlc.arg(body_key)::text, sqlc.arg(params)::jsonb, sqlc.arg(link)::text,
       t.mandatory_inapp OR COALESCE(p.enabled, t.default_inapp), to_timestamp(NULLIF(sqlc.arg(expires_unix)::bigint,0))
FROM workspace.notification_types t
LEFT JOIN workspace.notification_preferences p ON p.source_app=t.source_app AND p.type_id=t.type_id
    AND p.tenant_id=sqlc.arg(tenant_id) AND p.mailbox_id=sqlc.arg(mailbox_id) AND p.channel='inapp'
WHERE t.source_app=sqlc.arg(source_app)::text AND t.type_id=sqlc.arg(type_id)::text
ON CONFLICT (tenant_id, mailbox_id, source_app, type_id, event_key)
DO UPDATE SET event_key=EXCLUDED.event_key
RETURNING id;

-- name: WorkspaceListNotifications :many
SELECT id, source_app, type_id, title_key, body_key, params, link,
       extract(epoch FROM created_at)::bigint AS created_unix,
       COALESCE(extract(epoch FROM read_at)::bigint, 0)::bigint AS read_unix
FROM workspace.notifications
WHERE tenant_id=sqlc.arg(tenant_id) AND mailbox_id=sqlc.arg(mailbox_id) AND inapp AND source_app=ANY(sqlc.arg(allowed_sources)::text[])
    AND (expires_at IS NULL OR expires_at > now())
    AND (sqlc.arg(before_id)::bigint=0 OR id < sqlc.arg(before_id))
    AND (NOT sqlc.arg(unread_only)::boolean OR read_at IS NULL)
ORDER BY id DESC LIMIT sqlc.arg(page_limit)::int;

-- name: WorkspaceMarkNotificationRead :execrows
UPDATE workspace.notifications SET read_at=COALESCE(read_at, now())
WHERE tenant_id=sqlc.arg(tenant_id) AND mailbox_id=sqlc.arg(mailbox_id) AND id=sqlc.arg(id) AND source_app=ANY(sqlc.arg(allowed_sources)::text[]) AND inapp AND (expires_at IS NULL OR expires_at > now());

-- name: WorkspaceSetNotificationPreference :execrows
INSERT INTO workspace.notification_preferences(tenant_id, mailbox_id, source_app, type_id, channel, enabled)
SELECT sqlc.arg(tenant_id)::bigint, sqlc.arg(mailbox_id)::bigint, source_app, type_id, sqlc.arg(channel)::text, sqlc.arg(enabled)::boolean
FROM workspace.notification_types
WHERE source_app=sqlc.arg(source_app)::text AND type_id=sqlc.arg(type_id)::text
    AND (NOT mandatory_inapp OR sqlc.arg(channel) <> 'inapp' OR sqlc.arg(enabled))
ON CONFLICT (tenant_id, mailbox_id, source_app, type_id, channel) DO UPDATE SET enabled=EXCLUDED.enabled;

-- name: WorkspaceNotificationPreferences :many
SELECT t.source_app, t.type_id, 'inapp'::text AS channel,
    (t.mandatory_inapp OR COALESCE(p.enabled,t.default_inapp))::boolean AS enabled, t.mandatory_inapp AS mandatory
FROM workspace.notification_types t LEFT JOIN workspace.notification_preferences p ON
    p.tenant_id=sqlc.arg(tenant_id) AND p.mailbox_id=sqlc.arg(mailbox_id) AND p.source_app=t.source_app AND p.type_id=t.type_id AND p.channel='inapp'
UNION ALL
SELECT source_app,type_id,channel,enabled,false FROM workspace.notification_preferences
WHERE tenant_id=sqlc.arg(tenant_id) AND mailbox_id=sqlc.arg(mailbox_id) AND channel <> 'inapp'
ORDER BY 1,2,3;

-- name: WorkspaceNotificationSourceIDs :many
-- sqllint:ignore-tenant
-- Notification type definitions are platform-wide. Member preference rows are scoped separately.
SELECT DISTINCT source_app FROM workspace.notification_types ORDER BY source_app;

-- name: WorkspaceSetNotificationPolicy :execrows
-- sqllint:ignore-tenant
UPDATE workspace.notification_types
SET default_inapp=sqlc.arg(default_inapp), mandatory_inapp=sqlc.arg(mandatory_inapp)
WHERE source_app=sqlc.arg(source_app) AND type_id=sqlc.arg(type_id);

-- name: WorkspaceRegisterNotificationType :exec
-- sqllint:ignore-tenant
INSERT INTO workspace.notification_types (source_app,type_id,default_inapp)
VALUES ($1,$2,$3) ON CONFLICT (source_app,type_id) DO NOTHING;
