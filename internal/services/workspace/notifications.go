package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/store"
)

// MemberAppAccess checks the current audience separately from member grants.
type MemberAppAccess interface {
	IsEnabled(context.Context, string, string, int64, int64) (bool, error)
	HasDelegatedScopes(context.Context, int64, int64, string, []string) (bool, error)
}

// Notifications manages mailbox-owned notifications and channel preferences.
type Notifications struct {
	Pool   *db.Pool
	Access MemberAppAccess
}

// NewNotification identifies an event and its localized presentation.
type NewNotification struct {
	SourceApp     string          `json:"source_app"`
	TypeID        string          `json:"type_id"`
	EventKey      string          `json:"event_key"`
	TitleKey      string          `json:"title_key"`
	BodyKey       string          `json:"body_key,omitempty"`
	Params        json.RawMessage `json:"params"`
	ExpiresAt     *time.Time      `json:"expires_at,omitempty"`
	Link          string          `json:"link,omitempty"`
	SuppressInApp bool            `json:"-"`
}

// NotificationPreference describes one mailbox notification preference and its channel display metadata.
type NotificationPreference struct {
	SourceApp    string `json:"source_app"`
	TypeID       string `json:"type_id"`
	Channel      string `json:"channel"`
	ChannelLabel string `json:"channel_label,omitempty"`
	Enabled      bool   `json:"enabled"`
	Mandatory    bool   `json:"mandatory"`
}

// Notification contains the saved notification visible to its owner.
type Notification struct {
	ID          int64           `json:"id"`
	SourceApp   string          `json:"source_app"`
	TypeID      string          `json:"type_id"`
	TitleKey    string          `json:"title_key"`
	BodyKey     string          `json:"body_key,omitempty"`
	Params      json.RawMessage `json:"params"`
	Link        string          `json:"link,omitempty"`
	CreatedUnix int64           `json:"created_unix"`
	ReadUnix    int64           `json:"read_unix,omitempty"`
}

// ValidLink reports whether a link targets an allowed local workspace route.
func ValidLink(link string) bool {
	if link == "" {
		return true
	}
	u, err := url.ParseRequestURI(link)
	return err == nil && !u.IsAbs() && u.Host == "" && strings.HasPrefix(u.Path, "/workspace/") && !strings.ContainsAny(u.Path, "\\\r\n") && !strings.Contains(u.Path, "/../") && !strings.HasSuffix(u.Path, "/..")
}

func (s Notifications) allowed(ctx context.Context, tenantID, mailboxID int64, source string) (bool, error) {
	if s.Access == nil || tenantID <= 0 || mailboxID <= 0 {
		return false, ErrForbidden
	}
	kind, id, ok := strings.Cut(source, ":")
	if !ok || id == "" {
		return false, nil
	}
	switch kind {
	case "core":
		// Security alerts are a core account function. Mail is always on and
		// checks the same mailbox principal and membership.
		if id == "security" {
			id = "mail"
		}
		return s.Access.IsEnabled(ctx, plugin.AppBuiltin, id, tenantID, mailboxID)
	case "plugin":
		return s.Access.IsEnabled(ctx, plugin.AppPlugin, id, tenantID, mailboxID)
	default:
		return false, nil
	}
}

func (s Notifications) visibleSources(ctx context.Context, tenantID, mailboxID int64) ([]string, error) {
	var ids []string
	err := db.WithServiceTenantTx(ctx, s.Pool, tenantID, 0, mailboxID, func(tx pgx.Tx) error {
		var err error
		ids, err = store.New(tx).WorkspaceNotificationSourceIDs(ctx)
		return err
	})
	if err != nil {
		return nil, err
	}
	allowed := make([]string, 0, len(ids))
	for _, source := range ids {
		if source == "core:mail" {
			continue
		}
		ok, err := s.allowed(ctx, tenantID, mailboxID, source)
		if err != nil {
			return nil, err
		}
		if ok {
			allowed = append(allowed, source)
		}
	}
	return allowed, nil
}

// Create accepts a validated core/host event. Callers derive source and recipient
// from the authenticated publisher and its declared notification type.
func (s Notifications) Create(ctx context.Context, tenantID, mailboxID int64, n NewNotification) (int64, error) {
	if n.TypeID == "" || n.EventKey == "" || len(n.EventKey) > 256 || n.TitleKey == "" || len(n.TitleKey) > 256 || len(n.BodyKey) > 256 || !ValidLink(n.Link) {
		return 0, ErrInvalidInput
	}
	if len(n.Params) == 0 {
		n.Params = json.RawMessage("{}")
	}
	if len(n.Params) > 16384 || !json.Valid(n.Params) || !strings.HasPrefix(strings.TrimSpace(string(n.Params)), "{") {
		return 0, ErrInvalidInput
	}
	allowed, err := s.allowed(ctx, tenantID, mailboxID, n.SourceApp)
	if err != nil {
		return 0, err
	}
	if !allowed {
		return 0, ErrForbidden
	}
	var expires int64
	if n.ExpiresAt != nil {
		expires = n.ExpiresAt.Unix()
	}
	suppressInApp := n.SuppressInApp || n.SourceApp == "core:mail"
	var id int64
	err = db.WithServiceTenantTx(ctx, s.Pool, tenantID, 0, mailboxID, func(tx pgx.Tx) error {
		var err error
		if suppressInApp {
			err = tx.QueryRow(ctx, `INSERT INTO workspace.notifications (tenant_id, mailbox_id, source_app, type_id, event_key, title_key, body_key, params, link, inapp, expires_at)
				SELECT $1::bigint, $2::bigint, t.source_app, t.type_id, $5::text,
				       $6::text, $7::text, $8::jsonb, $9::text,
				       false, to_timestamp(NULLIF($10::bigint,0))
				FROM workspace.notification_types t
				WHERE t.source_app=$3::text AND t.type_id=$4::text
				ON CONFLICT (tenant_id, mailbox_id, source_app, type_id, event_key)
				DO UPDATE SET event_key=EXCLUDED.event_key
				RETURNING id`,
				tenantID, mailboxID, n.SourceApp, n.TypeID, n.EventKey, n.TitleKey, n.BodyKey, n.Params, n.Link, expires,
			).Scan(&id)
		} else {
			id, err = store.New(tx).WorkspaceCreateNotification(ctx, store.WorkspaceCreateNotificationParams{TenantID: tenantID, MailboxID: mailboxID, SourceApp: n.SourceApp, TypeID: n.TypeID, EventKey: n.EventKey, TitleKey: n.TitleKey, BodyKey: n.BodyKey, Params: n.Params, Link: n.Link, ExpiresUnix: expires})
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrInvalidInput
		}
		return err
	})
	return id, err
}

// List pages through notifications still visible to their recipient.
func (s Notifications) List(ctx context.Context, tenantID, mailboxID, before int64, limit int32, unread bool) ([]Notification, error) {
	if before < 0 || limit < 1 || limit > 100 {
		return nil, ErrInvalidInput
	}
	sources, err := s.visibleSources(ctx, tenantID, mailboxID)
	if err != nil {
		return nil, err
	}
	visible := make([]Notification, 0, limit)
	for len(visible) < int(limit) {
		var rows []store.WorkspaceListNotificationsRow
		err = db.WithServiceTenantTx(ctx, s.Pool, tenantID, 0, mailboxID, func(tx pgx.Tx) error {
			var err error
			rows, err = store.New(tx).WorkspaceListNotifications(ctx, store.WorkspaceListNotificationsParams{TenantID: tenantID, MailboxID: mailboxID, AllowedSources: sources, BeforeID: before, PageLimit: limit, UnreadOnly: unread})
			return err
		})
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			before = r.ID
			item := Notification{ID: r.ID, SourceApp: r.SourceApp, TypeID: r.TypeID, TitleKey: r.TitleKey, BodyKey: r.BodyKey, Params: r.Params, Link: r.Link, CreatedUnix: r.CreatedUnix, ReadUnix: r.ReadUnix}
			on, err := s.noticeVisible(ctx, tenantID, mailboxID, item)
			if err != nil {
				return nil, err
			}
			if on {
				visible = append(visible, item)
			}
			if len(visible) == int(limit) {
				return visible, nil
			}
		}
		if len(rows) < int(limit) {
			break
		}
	}
	return visible, nil
}

func (s Notifications) noticeVisible(ctx context.Context, tenantID, mailboxID int64, n Notification) (bool, error) {
	if strings.HasPrefix(n.SourceApp, "plugin:") {
		on, err := s.sourceTypeAllowed(ctx, tenantID, mailboxID, n.SourceApp, n.TypeID)
		if err != nil || !on {
			return false, err
		}
	}
	return s.resourceVisible(ctx, tenantID, mailboxID, n)
}

// MarkRead marks a visible notification as read for its recipient.
func (s Notifications) MarkRead(ctx context.Context, tenantID, mailboxID, id int64) error {
	sources, err := s.visibleSources(ctx, tenantID, mailboxID)
	if err != nil {
		return err
	}
	var item Notification
	err = db.WithServiceTenantTx(ctx, s.Pool, tenantID, 0, mailboxID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT source_app,type_id,params FROM workspace.notifications
			WHERE tenant_id=$1 AND mailbox_id=$2 AND id=$3 AND inapp AND source_app=ANY($4::text[])
			AND (expires_at IS NULL OR expires_at>now())`, tenantID, mailboxID, id, sources).Scan(&item.SourceApp, &item.TypeID, &item.Params)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	on, err := s.noticeVisible(ctx, tenantID, mailboxID, item)
	if err != nil {
		return err
	}
	if !on {
		return ErrNotFound
	}
	return db.WithServiceTenantTx(ctx, s.Pool, tenantID, 0, mailboxID, func(tx pgx.Tx) error {
		n, err := store.New(tx).WorkspaceMarkNotificationRead(ctx, store.WorkspaceMarkNotificationReadParams{TenantID: tenantID, MailboxID: mailboxID, ID: id, AllowedSources: sources})
		if err == nil && n == 0 {
			return ErrNotFound
		}
		return err
	})
}

func humanizeChannelToken(s string) string {
	parts := strings.FieldsFunc(strings.TrimSpace(s), func(r rune) bool {
		return r == '-' || r == '_' || r == '/' || r == ':' || r == '.' || r == ' '
	})
	for i, p := range parts {
		if len(p) > 0 {
			parts[i] = strings.ToUpper(p[:1]) + p[1:]
		}
	}
	return strings.Join(parts, " ")
}

func resolveChannelLabel(pluginID, manifestName, channelID string, channelCount int) string {
	name := strings.TrimSpace(manifestName)
	ch := humanizeChannelToken(channelID)
	if name != "" {
		if channelCount > 1 && ch != "" && !strings.EqualFold(name, ch) {
			return name + " · " + ch
		}
		return name
	}
	if ch != "" {
		return ch
	}
	return humanizeChannelToken(pluginID)
}

// Preferences lists the notification types and channels available to a mailbox.
func (s Notifications) Preferences(ctx context.Context, tenantID, mailboxID int64) ([]NotificationPreference, error) {
	result := []NotificationPreference{}
	if s.Pool == nil || s.Pool.Pool == nil {
		return nil, db.ErrNilPool
	}
	records, _, err := plugin.NewPGStore(s.Pool.Pool).ListPluginsTolerant(ctx)
	if err != nil {
		return nil, err
	}
	type boundChannel struct {
		name  string
		label string
	}
	var channels []boundChannel
	for _, rec := range records {
		if !rec.ApprovedByOperator || rec.Manifest.Providers == nil {
			continue
		}
		source := "plugin:" + rec.ID
		on, err := s.allowed(ctx, tenantID, mailboxID, source)
		if err != nil {
			return nil, err
		}
		if !on {
			continue
		}
		for _, decl := range rec.Manifest.Providers.NotificationSources {
			_, err = s.Pool.Exec(ctx, `INSERT INTO workspace.notification_types(source_app,type_id,default_inapp) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`, source, decl.Type, slices.Contains(decl.DefaultChannels, "inapp"))
			if err != nil {
				return nil, err
			}
		}
		channelCount := len(rec.Manifest.Providers.NotificationChannels)
		for _, decl := range rec.Manifest.Providers.NotificationChannels {
			name := source + "/" + decl.ID
			bound, err := s.channelAllowed(ctx, tenantID, mailboxID, name, 0)
			if err != nil {
				return nil, err
			}
			if bound {
				channels = append(channels, boundChannel{
					name:  name,
					label: resolveChannelLabel(rec.ID, rec.Manifest.Name, decl.ID, channelCount),
				})
			}
		}
	}
	var rows []store.WorkspaceNotificationPreferencesRow
	err = db.WithServiceTenantTx(ctx, s.Pool, tenantID, 0, mailboxID, func(tx pgx.Tx) error {
		var err error
		rows, err = store.New(tx).WorkspaceNotificationPreferences(ctx, store.WorkspaceNotificationPreferencesParams{TenantID: tenantID, MailboxID: mailboxID})
		return err
	})
	if err != nil {
		return nil, err
	}
	values := map[[3]string]bool{}
	for _, row := range rows {
		values[[3]string{row.SourceApp, row.TypeID, row.Channel}] = row.Enabled
	}
	for _, r := range rows {
		if r.Channel != "inapp" || r.SourceApp == "core:mail" {
			continue
		}
		on, err := s.sourceTypeAllowed(ctx, tenantID, mailboxID, r.SourceApp, r.TypeID)
		if err != nil {
			return nil, err
		}
		if !on {
			continue
		}
		result = append(result, NotificationPreference{
			SourceApp: r.SourceApp,
			TypeID:    r.TypeID,
			Channel:   r.Channel,
			Enabled:   r.Enabled,
			Mandatory: r.Mandatory,
		})
		for _, channel := range channels {
			result = append(result, NotificationPreference{
				SourceApp:    r.SourceApp,
				TypeID:       r.TypeID,
				Channel:      channel.name,
				ChannelLabel: channel.label,
				Enabled:      values[[3]string{r.SourceApp, r.TypeID, channel.name}],
			})
		}
	}
	return result, nil
}

// SetPreference changes one mailbox preference after checking channel access.
func (s Notifications) SetPreference(ctx context.Context, tenantID, mailboxID int64, source, typeID, channel string, enabled bool) error {
	if typeID == "" || channel == "" || len(channel) > 128 {
		return ErrInvalidInput
	}
	ok, err := s.allowed(ctx, tenantID, mailboxID, source)
	if err != nil {
		return err
	}
	if !ok {
		return ErrForbidden
	}
	if channel != "inapp" && enabled {
		on, err := s.channelAllowed(ctx, tenantID, mailboxID, channel, 0)
		if err != nil {
			return err
		}
		if !on {
			return ErrForbidden
		}
		if source == "core:mail" {
			pluginID, _, ok := channelParts(channel)
			if !ok {
				return ErrForbidden
			}
			var granted bool
			err = s.Pool.QueryRow(ctx, `SELECT EXISTS(
				SELECT 1 FROM integration.plugin_account_links l
				JOIN integration.mailbox_plugin_grants g
				  ON (g.tenant_id,g.mailbox_id,g.plugin_id)=(l.tenant_id,l.mailbox_id,l.plugin_id)
				WHERE l.tenant_id=$1 AND l.mailbox_id=$2 AND l.plugin_id=$3
				  AND l.revoked_at IS NULL AND g.revoked_at IS NULL AND g.added_to_workspace
				  AND 'mail:read'=ANY(l.delegated_scopes) AND 'mail:read'=ANY(g.granted_scopes))`,
				tenantID, mailboxID, pluginID).Scan(&granted)
			if err != nil {
				return err
			}
			if !granted {
				return ErrForbidden
			}
		}
	}
	return db.WithServiceTenantTx(ctx, s.Pool, tenantID, 0, mailboxID, func(tx pgx.Tx) error {
		n, err := store.New(tx).WorkspaceSetNotificationPreference(ctx, store.WorkspaceSetNotificationPreferenceParams{TenantID: tenantID, MailboxID: mailboxID, SourceApp: source, TypeID: typeID, Channel: channel, Enabled: enabled})
		if err == nil && n == 0 {
			return ErrForbidden
		}
		return err
	})
}

// SetTypePolicy sets the in-app default and mandatory status for a declared type.
func (s Notifications) SetTypePolicy(ctx context.Context, source, typeID string, defaultInapp, mandatory bool) error {
	if mandatory && (source != "core:security" || typeID != "security.alert") {
		return ErrForbidden
	}
	if s.Pool == nil || s.Pool.Pool == nil {
		return db.ErrNilPool
	}
	n, err := store.New(s.Pool).WorkspaceSetNotificationPolicy(ctx, store.WorkspaceSetNotificationPolicyParams{
		SourceApp: source, TypeID: typeID, DefaultInapp: defaultInapp, MandatoryInapp: mandatory})
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}
