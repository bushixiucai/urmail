package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

// NotificationCaller invokes an approved notification provider on the plugin host.
type NotificationCaller interface {
	Call(context.Context, string, plugingo.ProviderRequest) (plugingo.ProviderResponse, error)
}

type notificationDelivery struct {
	id, tenant, mailbox, binding int64
	attempt                      int
	channel, subject             string
	notification                 Notification
}

func channelParts(channel string) (pluginID, providerID string, valid bool) {
	value, ok := strings.CutPrefix(channel, "plugin:")
	if !ok {
		return "", "", false
	}
	id, provider, ok := strings.Cut(value, "/")
	return id, provider, ok && id != "" && provider != "" && !strings.Contains(provider, "/")
}

func (s Notifications) channelAllowed(ctx context.Context, tenantID, mailboxID int64, channel string, bindingID int64) (bool, error) {
	id, provider, ok := channelParts(channel)
	if !ok {
		return false, nil
	}
	on, err := s.allowed(ctx, tenantID, mailboxID, "plugin:"+id)
	if err != nil || !on {
		return false, err
	}
	rec, err := plugin.NewPGStore(s.Pool.Pool).GetPlugin(ctx, id)
	if errors.Is(err, plugin.ErrPluginNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !rec.ApprovedByOperator || rec.Manifest.Providers == nil || !rec.Manifest.Providers.Declares(plugingo.ProviderNotificationChannel, provider) {
		return false, nil
	}
	var active bool
	err = s.Pool.QueryRow(ctx, `SELECT EXISTS(
		SELECT 1 FROM integration.plugin_account_links l JOIN integration.mailbox_plugin_grants g
		ON (g.tenant_id,g.mailbox_id,g.plugin_id)=(l.tenant_id,l.mailbox_id,l.plugin_id)
		WHERE l.tenant_id=$1 AND l.mailbox_id=$2 AND l.plugin_id=$3 AND ($4::bigint=0 OR l.id=$4)
		AND l.revoked_at IS NULL AND g.revoked_at IS NULL AND g.added_to_workspace)`, tenantID, mailboxID, id, bindingID).Scan(&active)
	return active, err
}

func (s Notifications) sourceTypeAllowed(ctx context.Context, tenantID, mailboxID int64, source, typeID string) (bool, error) {
	ok, err := s.allowed(ctx, tenantID, mailboxID, source)
	id, isPlugin := strings.CutPrefix(source, "plugin:")
	if err != nil || !ok || !isPlugin {
		return ok, err
	}
	rec, err := plugin.NewPGStore(s.Pool.Pool).GetPlugin(ctx, id)
	if errors.Is(err, plugin.ErrPluginNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !rec.ApprovedByOperator || rec.Manifest.Providers == nil {
		return false, nil
	}
	for _, decl := range rec.Manifest.Providers.NotificationSources {
		if decl.Type == typeID {
			return true, nil
		}
	}
	return false, nil
}

// CreateFromPlugin resolves the tenant from a real recipient and the source
// from the authenticated publisher. Type defaults come from its signed package.
func (s Notifications) CreateFromPlugin(ctx context.Context, pluginID string, mailboxID int64, n NewNotification) (int64, error) {
	var tenant int64
	err := s.Pool.QueryRow(ctx, `SELECT tenant_id FROM public.mailboxes WHERE id=$1 AND status='active'`, mailboxID).Scan(&tenant)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrForbidden
	}
	if err != nil {
		return 0, err
	}
	n.SourceApp = "plugin:" + pluginID
	allowed, err := s.allowed(ctx, tenant, mailboxID, n.SourceApp)
	if err != nil || !allowed {
		if err == nil {
			err = ErrForbidden
		}
		return 0, err
	}
	rec, err := plugin.NewPGStore(s.Pool.Pool).GetPlugin(ctx, pluginID)
	if err != nil {
		return 0, err
	}
	if !rec.ApprovedByOperator || rec.Manifest.Providers == nil {
		return 0, ErrForbidden
	}
	if len(rec.Manifest.DelegatedScopes) > 0 {
		for _, sc := range rec.Manifest.DelegatedScopes {
			if !slices.Contains(rec.ApprovedScopes, sc) {
				return 0, ErrForbidden
			}
		}
		granted, err := s.Access.HasDelegatedScopes(ctx, tenant, mailboxID, pluginID, rec.Manifest.DelegatedScopes)
		if err != nil {
			return 0, err
		}
		if !granted {
			return 0, ErrForbidden
		}
	} else {
		var activeGrant bool
		err = s.Pool.QueryRow(ctx, `SELECT EXISTS(
			SELECT 1 FROM integration.mailbox_plugin_grants
			WHERE tenant_id=$1 AND mailbox_id=$2 AND plugin_id=$3
			  AND revoked_at IS NULL AND added_to_workspace)`, tenant, mailboxID, pluginID).Scan(&activeGrant)
		if err != nil {
			return 0, err
		}
		if !activeGrant {
			return 0, ErrForbidden
		}
	}
	for _, source := range rec.Manifest.Providers.NotificationSources {
		if source.Type != n.TypeID {
			continue
		}
		_, err = s.Pool.Exec(ctx, `INSERT INTO workspace.notification_types(source_app,type_id,default_inapp)
		VALUES($1,$2,$3) ON CONFLICT DO NOTHING`, n.SourceApp, n.TypeID, slices.Contains(source.DefaultChannels, "inapp"))
		if err != nil {
			return 0, err
		}
		return s.Create(ctx, tenant, mailboxID, n)
	}
	return 0, ErrForbidden
}

// DispatchNotification claims one due job. The attempt number fences late
// workers, and the stable request ID lets providers deduplicate a retried call.
func (s Notifications) DispatchNotification(ctx context.Context, caller NotificationCaller) (bool, error) {
	var d notificationDelivery
	n := &d.notification
	err := s.Pool.QueryRow(ctx, `WITH next AS (
		SELECT id FROM workspace.notification_deliveries WHERE state='pending' AND next_attempt_at<=now()
		AND NOT public.urmail_restore_quarantine_active()
		ORDER BY next_attempt_at,id LIMIT 1 FOR UPDATE SKIP LOCKED
	), claimed AS (
		UPDATE workspace.notification_deliveries d SET attempts=attempts+1,next_attempt_at=now()+interval '30 seconds'
		FROM next WHERE d.id=next.id RETURNING d.*
	) SELECT c.id,c.attempts,c.channel,c.binding_id,n.tenant_id,n.mailbox_id,n.id,n.source_app,n.type_id,n.title_key,n.body_key,n.params,n.link,
		extract(epoch FROM n.created_at)::bigint,l.external_subject FROM claimed c JOIN workspace.notifications n ON n.id=c.notification_id
		JOIN integration.plugin_account_links l ON l.id=c.binding_id`).Scan(&d.id, &d.attempt, &d.channel, &d.binding, &d.tenant, &d.mailbox, &n.ID, &n.SourceApp, &n.TypeID, &n.TitleKey, &n.BodyKey, &n.Params, &n.Link, &n.CreatedUnix, &d.subject)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	state := "sent"
	sent, err := s.deliver(ctx, caller, d)
	if err != nil {
		state = "pending"
		if d.attempt >= 10 {
			state = "failed"
		}
	} else if !sent {
		state = "cancelled" //nolint:misspell // Persist the state defined by migration 0214.
	}
	backoff := min(3600, 5*(1<<min(10, d.attempt-1)))
	_, finishErr := s.Pool.Exec(ctx, `UPDATE workspace.notification_deliveries
		SET state=$3,next_attempt_at=now()+($4::integer*interval '1 second') WHERE id=$1 AND attempts=$2 AND state='pending'`, d.id, d.attempt, state, backoff)
	return true, errors.Join(err, finishErr)
}

func (s Notifications) deliver(ctx context.Context, caller NotificationCaller, d notificationDelivery) (bool, error) {
	n := d.notification
	ok, err := s.sourceTypeAllowed(ctx, d.tenant, d.mailbox, n.SourceApp, n.TypeID)
	if err != nil || !ok {
		return false, err
	}
	ok, err = s.resourceVisible(ctx, d.tenant, d.mailbox, n)
	if err != nil || !ok {
		return false, err
	}
	ok, err = s.channelAllowed(ctx, d.tenant, d.mailbox, d.channel, d.binding)
	if err != nil || !ok {
		return false, err
	}
	requiredScope := ""
	if n.SourceApp == "core:mail" {
		requiredScope = "mail:read"
	}
	var enabled bool
	err = s.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM workspace.notifications n
	JOIN public.mailboxes m ON m.id=n.mailbox_id AND m.tenant_id=n.tenant_id AND m.status='active'
	JOIN workspace.notification_preferences p ON (p.tenant_id,p.mailbox_id,p.source_app,p.type_id)=(n.tenant_id,n.mailbox_id,n.source_app,n.type_id)
	JOIN integration.plugin_account_links l ON l.id=$3 AND l.revoked_at IS NULL
	JOIN integration.mailbox_plugin_grants g ON (g.tenant_id,g.mailbox_id,g.plugin_id)=(l.tenant_id,l.mailbox_id,l.plugin_id)
		AND g.revoked_at IS NULL AND g.added_to_workspace
	WHERE ($4::text='' OR ($4=ANY(l.delegated_scopes) AND $4=ANY(g.granted_scopes))) AND n.id=$1 AND p.channel=$2 AND p.enabled AND (n.expires_at IS NULL OR n.expires_at>now()))`, n.ID, d.channel, d.binding, requiredScope).Scan(&enabled)
	if err != nil || !enabled {
		return false, err
	}
	payload, err := json.Marshal(struct {
		Notification    Notification `json:"notification"`
		BindingID       int64        `json:"binding_id"`
		ExternalSubject string       `json:"external_subject"`
	}{n, d.binding, d.subject})
	if err != nil {
		return false, err
	}
	id, provider, _ := channelParts(d.channel)
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	response, err := caller.Call(ctx, id, plugingo.ProviderRequest{Contract: plugingo.ProviderNotificationChannel, ID: provider, MailboxID: d.mailbox, Operation: "deliver", RequestID: fmt.Sprintf("notify-%d", d.id), Payload: payload})
	if err != nil {
		return false, err
	}
	if !response.OK {
		return false, errors.New("notification provider delivery failed")
	}
	return true, nil
}
