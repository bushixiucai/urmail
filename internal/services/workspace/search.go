package workspace

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/store"
)

// SearchQuery selects result types and sources within a bounded request.
type SearchQuery struct {
	Query   string   `json:"query"`
	Sources []string `json:"sources,omitempty"`
	Types   []string `json:"types,omitempty"`
	Limit   int32    `json:"limit,omitempty"`
}

// Normalize validates the query and applies the default result limit.
func (q *SearchQuery) Normalize() error {
	q.Query = strings.TrimSpace(q.Query)
	if q.Query == "" || len(q.Query) > 1024 || len(q.Sources) > 64 || len(q.Types) > 64 || q.Limit < 0 || q.Limit > 50 {
		return ErrInvalidInput
	}
	if q.Limit == 0 {
		q.Limit = 10
	}
	return nil
}

// SearchItem links an authorized result to its workspace view.
type SearchItem struct {
	ID    string `json:"id"`
	Type  string `json:"type"`
	Title string `json:"title"`
	Link  string `json:"link"`
}

// SearchGroup reports the items or availability of one source.
type SearchGroup struct {
	Source string       `json:"source"`
	Items  []SearchItem `json:"items"`
	Status string       `json:"status"`
}

// SearchSource defines a source with its current mailbox access check.
type SearchSource struct {
	ID        string
	Authorize func(context.Context) (bool, error)
	Run       func(context.Context, SearchQuery) ([]SearchItem, error)
}

// Search publishes each authorized source as soon as it completes. Providers
// never write to the HTTP connection; late results cannot mutate a response.
func Search(ctx context.Context, q SearchQuery, sources []SearchSource, emit func(SearchGroup) error) error {
	if err := q.Normalize(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
	defer cancel()
	type completion struct {
		source  string
		allowed bool
		group   SearchGroup
	}
	done := make(chan completion, 2*len(sources))
	pending := map[string]bool{}
	for _, source := range sources {
		if len(q.Sources) > 0 && !slices.Contains(q.Sources, source.ID) {
			continue
		}
		pending[source.ID] = source.Authorize == nil
		go func() {
			if source.Authorize != nil {
				allowed, err := source.Authorize(ctx)
				if err != nil || !allowed {
					done <- completion{source: source.ID}
					return
				}
				done <- completion{source: source.ID, allowed: true}
			}
			items, err := source.Run(ctx, q)
			group := SearchGroup{Source: source.ID, Status: "ok", Items: []SearchItem{}}
			switch {
			case errors.Is(err, ErrForbidden):
				group.Source = ""
			case ctx.Err() != nil:
				group.Status = "timeout"
			case err != nil:
				group.Status = "unavailable"
			default:
				for _, item := range items {
					if len(q.Types) > 0 && !slices.Contains(q.Types, item.Type) {
						continue
					}
					if item.ID == "" || item.Type == "" || item.Title == "" || item.Link == "" || !ValidLink(item.Link) {
						continue
					}
					group.Items = append(group.Items, item)
					if len(group.Items) >= int(q.Limit) {
						break
					}
				}
			}
			done <- completion{source: source.ID, group: group}
		}()
	}
	accept := func(result completion) error {
		if result.allowed {
			pending[result.source] = true
			return nil
		}
		delete(pending, result.source)
		if result.group.Source != "" {
			return emit(result.group)
		}
		return nil
	}
	for len(pending) > 0 {
		select {
		case result := <-done:
			if err := accept(result); err != nil {
				return err
			}
		case <-ctx.Done():
			for len(done) > 0 {
				if err := accept(<-done); err != nil {
					return err
				}
			}
			for source, allowed := range pending {
				if allowed {
					if err := emit(SearchGroup{Source: source, Status: "timeout", Items: []SearchItem{}}); err != nil {
						return err
					}
				}
			}
			return nil
		}
	}

	return nil
}

// SearchDatabase searches records visible to one mailbox in a built-in application.
func SearchDatabase(ctx context.Context, pool *db.Pool, tenantID, mailboxID int64, app string, q SearchQuery) ([]SearchItem, error) {
	result := []SearchItem{}
	err := db.WithServiceTenantTx(ctx, pool, tenantID, 0, mailboxID, func(tx pgx.Tx) error {
		qs := store.New(tx)
		switch app {
		case "contacts":
			rows, err := qs.WorkspaceSearchContacts(ctx, store.WorkspaceSearchContactsParams{TenantID: tenantID, MailboxID: mailboxID, Term: q.Query, PageLimit: q.Limit})
			if err != nil {
				return err
			}
			for _, r := range rows {
				id := strconv.FormatInt(r.ID, 10)
				result = append(result, SearchItem{ID: id, Type: "contact", Title: r.DisplayName, Link: "/workspace/contacts?tab=personal&contact=" + id})
			}
		case "calendar":
			rows, err := qs.WorkspaceSearchCalendar(ctx, store.WorkspaceSearchCalendarParams{TenantID: tenantID, MailboxID: mailboxID, Term: q.Query, PageLimit: q.Limit})
			if err != nil {
				return err
			}
			for _, r := range rows {
				id := strconv.FormatInt(r.ID, 10)
				result = append(result, SearchItem{ID: id, Type: "event", Title: r.Summary, Link: "/workspace/calendar?event=" + id + "&date=" + time.Unix(r.StartsAt, 0).UTC().Format(time.DateOnly)})
			}
		case "tasks", "notes":
			rows, err := qs.WorkspaceSearchCollaboration(ctx, store.WorkspaceSearchCollaborationParams{TenantID: tenantID, MailboxID: mailboxID, AppID: app, Term: q.Query, PageLimit: q.Limit})
			if err != nil {
				return err
			}
			for _, r := range rows {
				id := strconv.FormatInt(r.ID, 10)
				kind := strings.TrimSuffix(app, "s")
				link := "/workspace/" + app + "?" + kind + "=" + id
				if r.SpaceID > 0 {
					link += "&space=" + strconv.FormatInt(r.SpaceID, 10)
				}
				result = append(result, SearchItem{ID: id, Type: kind, Title: r.Title, Link: link})
			}
		default:
			return ErrInvalidInput
		}
		return nil
	})
	return result, err
}
