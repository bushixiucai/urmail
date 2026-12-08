package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/store"
)

type batchAliasStore struct {
	shapeFakeAliasStore
	listAliasesErr   error
	listMailboxesErr error
	aliases          []store.ListAliasesByTenantRow
	mailboxes        []store.ListMailboxesByTenantRow
	byID             map[int64]store.GetAliasByIDRow
	cycleTargets     map[string]bool
	updatedIDs       []int64
}

func (f *batchAliasStore) ListAliasesByTenant(_ context.Context, _ int64) ([]store.ListAliasesByTenantRow, error) {
	if f.listAliasesErr != nil {
		return nil, f.listAliasesErr
	}
	return f.aliases, nil
}

func (f *batchAliasStore) ListMailboxesByTenant(_ context.Context, _ int64) ([]store.ListMailboxesByTenantRow, error) {
	if f.listMailboxesErr != nil {
		return nil, f.listMailboxesErr
	}
	return f.mailboxes, nil
}

func (f *batchAliasStore) GetAliasByID(_ context.Context, arg store.GetAliasByIDParams) (store.GetAliasByIDRow, error) {
	row, ok := f.byID[arg.ID]
	if !ok {
		return store.GetAliasByIDRow{}, errors.New("not found")
	}
	return row, nil
}

func (f *batchAliasStore) AliasWouldCycle(_ context.Context, arg store.AliasWouldCycleParams) (bool, error) {
	return f.cycleTargets[arg.LocalPart+"@"+arg.Domain+"->"+arg.Target], nil
}

func (f *batchAliasStore) UpdateAlias(_ context.Context, arg store.UpdateAliasParams) (store.MailboxAliases, error) {
	f.updatedIDs = append(f.updatedIDs, arg.ID)
	return store.MailboxAliases{
		ID:        arg.ID,
		TenantID:  arg.TenantID,
		LocalPart: arg.LocalPart,
		Target:    arg.Target,
		Kind:      arg.Kind,
		Active:    arg.Active,
	}, nil
}

func TestAliasCreateReturnsDBErrorOnListFailure(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*batchAliasStore)
	}{
		{
			name:  "list_aliases_error",
			setup: func(s *batchAliasStore) { s.listAliasesErr = errors.New("db down") },
		},
		{
			name:  "list_mailboxes_error",
			setup: func(s *batchAliasStore) { s.listMailboxesErr = errors.New("db down") },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := &batchAliasStore{
				shapeFakeAliasStore: shapeFakeAliasStore{
					domain: store.GetDomainByIDRow{ID: 3, TenantID: shapeTenantID, Fqdn: "example.com", Status: "active"},
				},
			}
			tc.setup(fake)
			h := NewAliasHandler(fake, nil)
			router := newShapeRouter(shapeTenantID, func(g *gin.RouterGroup) {
				g.POST("/aliases", h.Create)
			})
			code, raw, _ := shapeRequest(t, router, http.MethodPost, "/api/v1/aliases",
				`{"domain_id":3,"local_part":"sales","target":"user@example.com","kind":"alias"}`)
			if code != http.StatusInternalServerError {
				t.Fatalf("status = %d body %s; want 500", code, raw)
			}
		})
	}
}

func TestAliasBatchEnableValidatesGraphAndCrossTenantCycles(t *testing.T) {
	fake := &batchAliasStore{
		shapeFakeAliasStore: shapeFakeAliasStore{
			domain: store.GetDomainByIDRow{ID: 3, TenantID: shapeTenantID, Fqdn: "example.com", Status: "active"},
		},
		aliases: []store.ListAliasesByTenantRow{
			{ID: 1, DomainID: 3, DomainFqdn: "example.com", LocalPart: "a", Target: "b@example.com", Kind: "alias", Active: true},
		},
		mailboxes: []store.ListMailboxesByTenantRow{
			{ID: 10, DomainID: 3, LocalPart: "user", Address: "user@example.com", Status: "active"},
		},
		byID: map[int64]store.GetAliasByIDRow{
			// ID 2 forms a local cycle with active alias ID 1 (a -> b -> a).
			2: {ID: 2, TenantID: shapeTenantID, DomainID: 3, DomainFqdn: "example.com", LocalPart: "b", Target: "a@example.com", Kind: "alias", Active: false},
			// ID 3 triggers cross-tenant cycle via AliasWouldCycle.
			3: {ID: 3, TenantID: shapeTenantID, DomainID: 3, DomainFqdn: "example.com", LocalPart: "cross", Target: "ext@other.test", Kind: "forward", Active: false},
			// ID 4 is valid and should be enabled.
			4: {ID: 4, TenantID: shapeTenantID, DomainID: 3, DomainFqdn: "example.com", LocalPart: "ok", Target: "user@example.com", Kind: "alias", Active: false},
		},
		cycleTargets: map[string]bool{
			"cross@example.com->ext@other.test": true,
		},
	}

	h := NewAliasHandler(fake, nil)
	router := newShapeRouter(shapeTenantID, func(g *gin.RouterGroup) {
		g.POST("/aliases/batch", h.Batch)
	})
	code, raw, _ := shapeRequest(t, router, http.MethodPost, "/api/v1/aliases/batch",
		`{"action":"enable","ids":[2,3,4]}`)
	if code != http.StatusOK {
		t.Fatalf("status = %d body %s; want 200", code, raw)
	}
	var resp struct {
		Affected   int     `json:"affected"`
		SkippedIDs []int64 `json:"skipped_ids"`
	}
	if err := json.Unmarshal([]byte(raw), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Affected != 1 {
		t.Fatalf("affected = %d; want 1 (body: %s)", resp.Affected, raw)
	}
	if len(resp.SkippedIDs) != 2 || resp.SkippedIDs[0] != 2 || resp.SkippedIDs[1] != 3 {
		t.Fatalf("skipped_ids = %v; want [2 3]", resp.SkippedIDs)
	}
	if len(fake.updatedIDs) != 1 || fake.updatedIDs[0] != 4 {
		t.Fatalf("updatedIDs = %v; want [4]", fake.updatedIDs)
	}
}
