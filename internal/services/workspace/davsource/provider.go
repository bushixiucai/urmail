package davsource

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/collab"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

// ProviderCaller invokes a manifest-declared source through the WASM host.
type ProviderCaller interface {
	Call(context.Context, string, plugingo.ProviderRequest) (plugingo.ProviderResponse, error)
}

// ProviderSource identifies a signed collection declaration available to a member.
type ProviderSource struct {
	PluginID string `json:"plugin_id"`
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Name     string `json:"name,omitempty"`
}

func (p ProviderSource) endpoint() string { return "provider://" + p.PluginID + "/" + p.ID }

func parseProviderEndpoint(kind, endpoint string) (ProviderSource, bool) {
	address, ok := strings.CutPrefix(endpoint, "provider://")
	app, id, pair := strings.Cut(address, "/")
	if !ok || !pair || app == "" || id == "" || strings.Contains(id, "/") {
		return ProviderSource{}, false
	}
	return ProviderSource{Kind: kind, PluginID: app, ID: id}, true
}

func (s Service) providerAllowed(ctx context.Context, owner collab.Principal, binding ProviderSource, rec plugin.PluginRecord) (bool, error) {
	if binding.Kind != Calendar && binding.Kind != Contacts {
		return false, nil
	}
	decl := contracts.SourceProvider{ID: binding.ID, Kind: binding.Kind}
	scope := "source." + binding.Kind + ":read"
	if !rec.ApprovedByOperator || rec.Manifest.Providers == nil || !rec.Manifest.Providers.Declares(decl.Contract(), decl.ID) ||
		!slices.Contains(rec.ApprovedScopes, scope) || !slices.Contains(rec.Manifest.DelegatedScopes, scope) {
		return false, nil
	}
	access := plugin.NewPGWorkspaceAccessStore(s.Pool.Pool)
	enabled, err := access.IsEnabled(ctx, plugin.AppPlugin, rec.ID, owner.TenantID, owner.MailboxID)
	if err != nil || !enabled {
		return false, err
	}
	return access.HasDelegatedScopes(ctx, owner.TenantID, owner.MailboxID, rec.ID, []string{scope})
}

func (s Service) checkProvider(ctx context.Context, owner collab.Principal, binding ProviderSource) error {
	record, err := plugin.NewPGStore(s.Pool.Pool).GetPlugin(ctx, binding.PluginID)
	if errors.Is(err, plugin.ErrPluginNotFound) {
		return ErrForbidden
	}
	if err != nil {
		return err
	}
	allowed, err := s.providerAllowed(ctx, owner, binding, record)
	if err == nil && !allowed {
		return ErrForbidden
	}
	return err
}

// Providers lists the source collections this mailbox may bind.
func (s Service) Providers(ctx context.Context, owner collab.Principal) ([]ProviderSource, error) {
	if s.Pool == nil {
		return nil, db.ErrNilPool
	}
	records, err := plugin.NewPGStore(s.Pool.Pool).ListPlugins(ctx)
	if err != nil {
		return nil, err
	}
	sources := []ProviderSource{}
	for _, rec := range records {
		if rec.Manifest.Providers == nil {
			continue
		}
		for _, decl := range rec.Manifest.Providers.Sources {
			binding := ProviderSource{PluginID: rec.ID, ID: decl.ID, Kind: decl.Kind, Name: rec.Manifest.Name}
			allowed, err := s.providerAllowed(ctx, owner, binding, rec)
			if err != nil {
				return nil, err
			}
			if allowed {
				sources = append(sources, binding)
			}
		}
	}
	return sources, nil
}

// BindProvider mirrors the declared collection for this mailbox. The provider
// owns upstream credentials and receives only the authenticated mailbox ID.
func (s Service) BindProvider(ctx context.Context, owner collab.Principal, name string, binding ProviderSource) (Source, error) {
	if s.Pool == nil {
		return Source{}, db.ErrNilPool
	}
	if !validName(name) || binding.PluginID == "" || binding.ID == "" || binding.Kind != Calendar && binding.Kind != Contacts {
		return Source{}, ErrInvalid
	}
	snapshot, err := s.providerSnapshot(ctx, owner, binding)
	if err != nil {
		return Source{}, err
	}
	return s.storeBinding(ctx, owner, Source{Name: strings.TrimSpace(name), Kind: binding.Kind, Endpoint: binding.endpoint()}, "", snapshot)
}

// snapshot returns an explicitly complete list of stable keys and RFC 5545 or
// RFC 6350/2426 documents. An incomplete or malformed reply leaves the previous
// mirror intact. SOURCE_FORBIDDEN signals that the upstream binding was revoked.
func (s Service) providerSnapshot(ctx context.Context, owner collab.Principal, binding ProviderSource) ([]Item, error) {
	if err := s.checkProvider(ctx, owner, binding); err != nil {
		return nil, err
	}
	if s.Provider == nil {
		return nil, ErrUnavailable
	}
	decl := contracts.SourceProvider{ID: binding.ID, Kind: binding.Kind}
	out, err := s.Provider.Call(ctx, binding.PluginID, plugingo.ProviderRequest{
		Contract: decl.Contract(), ID: binding.ID, Operation: "snapshot", MailboxID: owner.MailboxID, Payload: json.RawMessage(`{}`),
	})
	if err != nil {
		return nil, ErrUnavailable
	}
	if !out.OK {
		if out.Error == "SOURCE_FORBIDDEN" {
			return nil, ErrForbidden
		}
		return nil, ErrUnavailable
	}
	var snapshot struct {
		Complete bool `json:"complete"`
		Items    []struct {
			Key     string `json:"key"`
			Content string `json:"content"`
		} `json:"items"`
	}
	if len(out.Data) > maxReportBytes || json.Unmarshal(out.Data, &snapshot) != nil || !snapshot.Complete || snapshot.Items == nil || len(snapshot.Items) > maxReportItems {
		return nil, ErrIncomplete
	}
	seen := make(map[string]bool, len(snapshot.Items))
	items := make([]Item, 0, len(snapshot.Items))
	for _, raw := range snapshot.Items {
		if strings.TrimSpace(raw.Key) == "" || len(raw.Key) > 2048 || strings.ContainsAny(raw.Key, "\r\n\x00") || seen[raw.Key] {
			return nil, ErrIncomplete
		}
		seen[raw.Key] = true
		item, err := parseItem(binding.Kind, raw.Key, raw.Content)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	if err := s.checkProvider(ctx, owner, binding); err != nil {
		return nil, err
	}
	return items, nil
}

// ReconcileGrants removes revoked local mirrors before a workspace or device
// read. This does not contact providers, and preserves protocol tombstones.
func (s Service) ReconcileGrants(ctx context.Context, owner collab.Principal) error {
	if s.Pool == nil {
		return db.ErrNilPool
	}
	rows, err := s.Pool.Query(ctx, `SELECT id,kind,endpoint FROM workspace.dav_sources WHERE tenant_id=$1 AND mailbox_id=$2 AND revoked_at IS NULL AND endpoint LIKE 'provider://%'`, owner.TenantID, owner.MailboxID)
	if err != nil {
		return err
	}
	sources, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Source, error) {
		var source Source
		err := row.Scan(&source.ID, &source.Kind, &source.Endpoint)
		return source, err
	})
	if err != nil {
		return err
	}
	for _, source := range sources {
		binding, ok := parseProviderEndpoint(source.Kind, source.Endpoint)
		if !ok {
			return ErrInvalid
		}
		err := s.checkProvider(ctx, owner, binding)
		if errors.Is(err, ErrForbidden) {
			err = s.Revoke(ctx, owner, source.ID)
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}
