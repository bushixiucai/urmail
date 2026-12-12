package davsource

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/collab"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/store"
)

// Secrets seals credentials before storage and opens them for refresh.
type Secrets interface {
	EncryptString(string) (string, error)
	DecryptString(string) (string, error)
}

// Service manages mailbox-owned external collection mirrors.
type Service struct {
	Pool     *db.Pool
	Secrets  Secrets
	Client   Client
	Provider ProviderCaller
}

// Source describes a mirror without its encrypted credentials.
type Source struct {
	ID           int64      `json:"id"`
	Kind         string     `json:"kind"`
	Name         string     `json:"name"`
	Endpoint     string     `json:"endpoint"`
	CollectionID int64      `json:"collection_id"`
	LastSyncedAt *time.Time `json:"last_synced_at,omitempty"`
}

type credentials struct {
	Username string
	Password string
}

type sourceItem struct {
	key, digest string
	resource    int64
}

// ErrSuperseded reports a refresh overtaken by another refresh or revocation.
var ErrSuperseded = errors.New("DAV refresh was superseded")

// List returns the active mirrors owned by a mailbox.
func (s Service) List(ctx context.Context, owner collab.Principal) ([]Source, error) {
	if s.Pool == nil {
		return nil, db.ErrNilPool
	}
	tx, err := s.Pool.MailboxTx(ctx, owner.TenantID, owner.MailboxID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	rows, err := tx.Query(ctx, `SELECT id,kind,name,endpoint,collection_id,last_synced_at FROM workspace.dav_sources
         WHERE tenant_id=$1 AND mailbox_id=$2 AND revoked_at IS NULL AND collection_id IS NOT NULL ORDER BY id`, owner.TenantID, owner.MailboxID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	sources := []Source{}
	for rows.Next() {
		var item Source
		if err := rows.Scan(&item.ID, &item.Kind, &item.Name, &item.Endpoint, &item.CollectionID, &item.LastSyncedAt); err != nil {
			return nil, err
		}
		sources = append(sources, item)
	}
	return sources, rows.Err()
}

// Bind verifies a DAV source before storing its encrypted credentials and mirror.
func (s Service) Bind(ctx context.Context, owner collab.Principal, name string, endpoint Collection) (Source, error) {
	if s.Pool == nil || s.Secrets == nil {
		return Source{}, db.ErrNilPool
	}
	endpoint.URL = strings.TrimSpace(endpoint.URL)
	if !validName(name) || len(endpoint.URL) > 2048 {
		return Source{}, ErrInvalid
	}
	base, err := collectionURL(endpoint)
	if err != nil {
		return Source{}, err
	}
	endpoint.URL = base.String()
	items, err := s.Client.Fetch(ctx, endpoint)
	if err != nil {
		return Source{}, err
	}
	credJSON, err := json.Marshal(credentials{Username: endpoint.Username, Password: endpoint.Password}) // #nosec G117 -- The payload is encrypted below before storage.
	if err != nil {
		return Source{}, err
	}
	sealed, err := s.Secrets.EncryptString(string(credJSON))
	if err != nil {
		return Source{}, err
	}
	return s.storeBinding(ctx, owner, Source{Kind: endpoint.Kind, Name: strings.TrimSpace(name), Endpoint: endpoint.URL}, sealed, items)
}

func validName(name string) bool {
	name = strings.TrimSpace(name)
	return name != "" && utf8.RuneCountInString(name) <= 200 && !strings.ContainsAny(name, "\r\n\x00")
}

func (s Service) storeBinding(ctx context.Context, owner collab.Principal, item Source, sealed string, items []Item) (Source, error) {
	tx, err := s.Pool.MailboxTx(ctx, owner.TenantID, owner.MailboxID)
	if err != nil {
		return Source{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	collaboration := collab.Service{Q: store.New(tx)}
	if item.Kind == Calendar {
		if _, err := collaboration.EnsureCalendar(ctx, owner, "Default", "UTC"); err != nil {
			return Source{}, err
		}
	} else if _, err := collaboration.EnsureAddressbook(ctx, owner, "Contacts"); err != nil {
		return Source{}, err
	}
	err = tx.QueryRow(ctx, `INSERT INTO workspace.dav_sources(tenant_id,mailbox_id,kind,name,endpoint,credentials)
		VALUES ($1,$2,$3,$4,$5,$6) RETURNING id`, owner.TenantID, owner.MailboxID, item.Kind, item.Name, item.Endpoint, sealed).Scan(&item.ID)
	if err != nil {
		return Source{}, err
	}
	if err := setWriter(ctx, tx, item.ID); err != nil {
		return Source{}, err
	}
	if item.Kind == Calendar {
		err = tx.QueryRow(ctx, `WITH added AS (INSERT INTO public.mailbox_calendars(tenant_id,mailbox_id,name)
			VALUES ($1,$2,$3) RETURNING id,tenant_id,mailbox_id,version),
			logged AS (INSERT INTO public.mailbox_changes(tenant_id,mailbox_id,resource_type,resource_id,version)
			SELECT tenant_id,mailbox_id,'calendar',id,version FROM added)
			SELECT id FROM added`, owner.TenantID, owner.MailboxID, item.Name).Scan(&item.CollectionID)
	} else {
		err = tx.QueryRow(ctx, `WITH added AS (INSERT INTO public.mailbox_addressbooks(tenant_id,mailbox_id,name)
			VALUES ($1,$2,$3) RETURNING id,tenant_id,mailbox_id,version),
			logged AS (INSERT INTO public.mailbox_changes(tenant_id,mailbox_id,resource_type,resource_id,version)
			SELECT tenant_id,mailbox_id,'addressbook',id,version FROM added)
			SELECT id FROM added`, owner.TenantID, owner.MailboxID, item.Name).Scan(&item.CollectionID)
	}
	if err != nil {
		return Source{}, err
	}
	if _, err := tx.Exec(ctx, `UPDATE workspace.dav_sources SET collection_id=$2 WHERE id=$1`, item.ID, item.CollectionID); err != nil {
		return Source{}, err
	}
	if err := applySnapshot(ctx, tx, owner, item, items); err != nil {
		return Source{}, err
	}
	if err := markSynced(ctx, tx, &item); err != nil {
		return Source{}, err
	}
	return item, tx.Commit(ctx)
}

// Refresh updates a mailbox mirror from its upstream source.
func (s Service) Refresh(ctx context.Context, owner collab.Principal, id int64) error {
	return s.refresh(ctx, owner, id, false, false)
}

// RefreshMember allows a member to refresh a binding under the workspace recovery policy.
// RefreshMember honors the member session's extension recovery mode.
func (s Service) RefreshMember(ctx context.Context, owner collab.Principal, id int64, safeMode bool) error {
	return s.refresh(ctx, owner, id, false, safeMode)
}

func (s Service) refresh(ctx context.Context, owner collab.Principal, id int64, onlyDue, safeMode bool) error {
	if s.Pool == nil {
		return db.ErrNilPool
	}
	var item Source
	var sealed string
	var generation int64
	// Claim the next generation before making the network call so that a
	// slower response cannot overwrite a newer refresh or a revocation.
	claim, err := s.Pool.MailboxTx(ctx, owner.TenantID, owner.MailboxID)
	if err != nil {
		return err
	}
	defer func() { _ = claim.Rollback(ctx) }()
	err = claim.QueryRow(ctx, `UPDATE workspace.dav_sources SET generation=generation+1,next_sync_at=now()+interval '5 minutes'
		WHERE id=$1 AND tenant_id=$2 AND mailbox_id=$3 AND revoked_at IS NULL AND (NOT $4::bool OR next_sync_at <= now())
		  AND (NOT $5::bool OR endpoint NOT LIKE 'provider://%')
		  AND direction='pull' AND sync_state NOT IN ('paused','suspended')
		  AND EXISTS (SELECT 1 FROM public.mailboxes m WHERE m.tenant_id=$2 AND m.id=$3 AND m.status='active')
		RETURNING id,kind,name,endpoint,collection_id,credentials,generation`, id, owner.TenantID, owner.MailboxID, onlyDue, safeMode).
		Scan(&item.ID, &item.Kind, &item.Name, &item.Endpoint, &item.CollectionID, &sealed, &generation)
	if err != nil {
		return err
	}
	if err := claim.Commit(ctx); err != nil {
		return err
	}
	snapshot, err := s.fetchBound(ctx, owner, item, sealed)
	if errors.Is(err, ErrForbidden) {
		if revokeErr := s.revoke(ctx, owner, id, generation); revokeErr != nil && !errors.Is(revokeErr, pgx.ErrNoRows) {
			return revokeErr
		}
	}
	if err != nil {
		return err
	}
	tx, err := s.Pool.MailboxTx(ctx, owner.TenantID, owner.MailboxID)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var actual int64
	err = tx.QueryRow(ctx, `SELECT generation FROM workspace.dav_sources
		WHERE tenant_id=$1 AND mailbox_id=$2 AND id=$3 AND revoked_at IS NULL FOR UPDATE`, owner.TenantID, owner.MailboxID, id).Scan(&actual)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && generation != actual) {
		return ErrSuperseded
	}
	if err != nil {
		return err
	}
	if err := setWriter(ctx, tx, id); err != nil {
		return err
	}
	if err := applySnapshot(ctx, tx, owner, item, snapshot); err != nil {
		return err
	}
	if err := markSynced(ctx, tx, &item); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s Service) fetchBound(ctx context.Context, owner collab.Principal, item Source, sealed string) ([]Item, error) {
	if binding, ok := parseProviderEndpoint(item.Kind, item.Endpoint); ok {
		return s.providerSnapshot(ctx, owner, binding)
	}
	if s.Secrets == nil {
		return nil, db.ErrNilPool
	}
	raw, err := s.Secrets.DecryptString(sealed)
	if err != nil {
		return nil, errors.New("DAV source credentials are unavailable")
	}
	var cred credentials
	if json.Unmarshal([]byte(raw), &cred) != nil {
		return nil, errors.New("DAV source credentials are invalid")
	}
	return s.Client.Fetch(ctx, Collection{Kind: item.Kind, URL: item.Endpoint, Username: cred.Username, Password: cred.Password})
}

// RefreshDue claims only active, due read-only (direction='pull') sources; writable links belong to the sync engine. Each claim advances the next
// attempt timestamp, so multiple workers cannot run the same scheduled pull.
func (s Service) RefreshDue(ctx context.Context) error {
	if s.Pool == nil {
		return db.ErrNilPool
	}
	rows, err := s.Pool.Query(ctx, `SELECT s.id,s.tenant_id,s.mailbox_id FROM workspace.dav_sources s
		JOIN public.mailboxes m ON m.id=s.mailbox_id AND m.tenant_id=s.tenant_id AND m.status='active'
		WHERE s.revoked_at IS NULL AND s.next_sync_at <= now()
		  AND s.direction='pull' AND s.sync_state NOT IN ('paused','suspended') -- 可写 / 双向链路由同步引擎负责（M5）
		ORDER BY s.next_sync_at,s.id LIMIT 8`)
	if err != nil {
		return err
	}
	type dueSource struct {
		id    int64
		owner collab.Principal
	}
	due, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (dueSource, error) {
		var item dueSource
		err := row.Scan(&item.id, &item.owner.TenantID, &item.owner.MailboxID)
		return item, err
	})
	if err != nil {
		return err
	}
	results := make(chan error, len(due))
	for _, item := range due {
		go func() { results <- s.refresh(ctx, item.owner, item.id, true, false) }()
	}
	var result error
	for range due {
		err := <-results
		if err != nil && !errors.Is(err, pgx.ErrNoRows) && !errors.Is(err, ErrSuperseded) && !errors.Is(err, ErrForbidden) {
			result = errors.Join(result, err)
		}
	}
	return result
}

// Revoke removes the mailbox mirror and records its sync tombstones.
func (s Service) Revoke(ctx context.Context, owner collab.Principal, id int64) error {
	return s.revoke(ctx, owner, id, 0)
}

func (s Service) revoke(ctx context.Context, owner collab.Principal, id, generation int64) error {
	if s.Pool == nil {
		return db.ErrNilPool
	}
	tx, err := s.Pool.MailboxTx(ctx, owner.TenantID, owner.MailboxID)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	item := Source{ID: id}
	err = tx.QueryRow(ctx, `UPDATE workspace.dav_sources SET revoked_at=now(),credentials=''
		WHERE id=$1 AND tenant_id=$2 AND mailbox_id=$3 AND revoked_at IS NULL AND ($4=0 OR generation=$4)
		RETURNING kind,collection_id`, id, owner.TenantID, owner.MailboxID, generation).Scan(&item.Kind, &item.CollectionID)
	if err != nil {
		return err
	}
	if err := setWriter(ctx, tx, id); err != nil {
		return err
	}
	if err := applySnapshot(ctx, tx, owner, item, nil); err != nil {
		return err
	}
	if item.Kind == Calendar {
		_, err = tx.Exec(ctx, `WITH removed AS (UPDATE public.mailbox_calendars SET deleted_at=now(),updated_at=now(),version=version+1
			WHERE tenant_id=$1 AND mailbox_id=$2 AND id=$3 AND deleted_at IS NULL RETURNING id,tenant_id,mailbox_id,version)
			INSERT INTO public.mailbox_changes(tenant_id,mailbox_id,resource_type,resource_id,version,deleted)
			SELECT tenant_id,mailbox_id,'calendar',id,version,true FROM removed`, owner.TenantID, owner.MailboxID, item.CollectionID)
	} else {
		_, err = tx.Exec(ctx, `WITH removed AS (UPDATE public.mailbox_addressbooks SET deleted_at=now(),updated_at=now(),version=version+1
			WHERE tenant_id=$1 AND mailbox_id=$2 AND id=$3 AND deleted_at IS NULL RETURNING id,tenant_id,mailbox_id,version)
			INSERT INTO public.mailbox_changes(tenant_id,mailbox_id,resource_type,resource_id,version,deleted)
			SELECT tenant_id,mailbox_id,'addressbook',id,version,true FROM removed`, owner.TenantID, owner.MailboxID, item.CollectionID)
	}
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func setWriter(ctx context.Context, tx pgx.Tx, id int64) error {
	_, err := tx.Exec(ctx, "SELECT set_config('urmail.dav_source_id',$1,true)", fmt.Sprint(id))
	return err
}

func markSynced(ctx context.Context, tx pgx.Tx, item *Source) error {
	return tx.QueryRow(ctx, `UPDATE workspace.dav_sources SET last_synced_at=now(),next_sync_at=now()+interval '5 minutes'
		WHERE id=$1 RETURNING last_synced_at`, item.ID).Scan(&item.LastSyncedAt)
}

func applySnapshot(ctx context.Context, tx pgx.Tx, owner collab.Principal, source Source, snapshot []Item) error {
	rows, err := tx.Query(ctx, `SELECT upstream_path,content_digest,resource_id FROM workspace.dav_source_items
		WHERE tenant_id=$1 AND mailbox_id=$2 AND source_id=$3`, owner.TenantID, owner.MailboxID, source.ID)
	if err != nil {
		return err
	}
	existing := make(map[string]sourceItem, len(snapshot))
	for rows.Next() {
		var entry sourceItem
		if err := rows.Scan(&entry.key, &entry.digest, &entry.resource); err != nil {
			rows.Close()
			return err
		}
		existing[entry.key] = entry
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	q := store.New(tx)
	present := make(map[string]bool, len(snapshot))
	for _, item := range snapshot {
		present[item.Key] = true
	}
	for key, item := range existing {
		if present[key] {
			continue
		}
		if err := removeItem(ctx, q, owner, source.Kind, item.resource); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM workspace.dav_source_items WHERE tenant_id=$1 AND mailbox_id=$2 AND source_id=$3 AND upstream_path=$4`,
			owner.TenantID, owner.MailboxID, source.ID, key); err != nil {
			return err
		}
	}
	for _, item := range snapshot {
		previous := existing[item.Key]
		if previous.digest == item.Digest {
			continue
		}
		id, err := writeItem(ctx, q, owner, source, previous.resource, item)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO workspace.dav_source_items(tenant_id,mailbox_id,source_id,upstream_path,content_digest,resource_id)
			VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT (source_id,upstream_path)
			DO UPDATE SET content_digest=EXCLUDED.content_digest,resource_id=EXCLUDED.resource_id`,
			owner.TenantID, owner.MailboxID, source.ID, item.Key, item.Digest, id)
		if err != nil {
			return err
		}
	}
	return nil
}

func writeItem(ctx context.Context, q *store.Queries, owner collab.Principal, source Source, id int64, item Item) (int64, error) {
	svc := collab.Service{Q: q}
	switch {
	case source.Kind == Calendar && item.Event != nil:
		event := *item.Event
		// The public CalDAV collection aggregates all calendars. Its hrefs and
		// UIDs must therefore distinguish the same upstream UID in two sources.
		event.UID = fmt.Sprintf("dav-%x@urmail", sha256.Sum256([]byte(fmt.Sprintf("%d/%s", source.ID, event.UID))))
		if id == 0 {
			row, err := svc.CreateEvent(ctx, owner, source.CollectionID, event.UID, event)
			return row.ID, err
		}
		row, err := q.PlatformGetEvent(ctx, store.PlatformGetEventParams{TenantID: owner.TenantID, MailboxID: owner.MailboxID, ID: id})
		if err != nil {
			return 0, err
		}
		if row.Uid != event.UID {
			if err := removeItem(ctx, q, owner, source.Kind, id); err != nil {
				return 0, err
			}
			replacement, err := svc.CreateEvent(ctx, owner, source.CollectionID, event.UID, event)
			return replacement.ID, err
		}
		updated, err := svc.UpdateEvent(ctx, owner, id, row.Version, event)
		return updated.ID, err
	case source.Kind == Contacts && item.Contact != nil:
		if id == 0 {
			row, err := svc.CreateContact(ctx, owner, source.CollectionID, *item.Contact)
			return row.ID, err
		}
		row, err := q.PlatformGetContact(ctx, store.PlatformGetContactParams{TenantID: owner.TenantID, MailboxID: owner.MailboxID, ID: id})
		if err != nil {
			return 0, err
		}
		updated, err := svc.UpdateContact(ctx, owner, id, row.Version, *item.Contact)
		return updated.ID, err
	default:
		return 0, ErrInvalid
	}
}

func removeItem(ctx context.Context, q *store.Queries, owner collab.Principal, kind string, id int64) error {
	if kind == Calendar {
		row, err := q.PlatformGetEvent(ctx, store.PlatformGetEventParams{TenantID: owner.TenantID, MailboxID: owner.MailboxID, ID: id})
		if err != nil {
			return err
		}
		_, err = q.PlatformDeleteEvent(ctx, store.PlatformDeleteEventParams{TenantID: owner.TenantID, MailboxID: owner.MailboxID, ID: id, Version: row.Version})
		return err
	}
	row, err := q.PlatformGetContact(ctx, store.PlatformGetContactParams{TenantID: owner.TenantID, MailboxID: owner.MailboxID, ID: id})
	if err != nil {
		return err
	}
	_, err = q.PlatformDeleteContact(ctx, store.PlatformDeleteContactParams{TenantID: owner.TenantID, MailboxID: owner.MailboxID, ID: id, Version: row.Version})
	return err
}
