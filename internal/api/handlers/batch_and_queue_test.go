package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/bushixiucai/urmail/internal/agentd"
	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
	"github.com/bushixiucai/urmail/internal/store"
)

type stubVault struct {
	deleted [][2]int64
}

func (v *stubVault) DeleteMailbox(tenantID, mailboxID int64) {
	v.deleted = append(v.deleted, [2]int64{tenantID, mailboxID})
}

type fakeBatchMailboxStore struct {
	mailboxes   map[int64]store.Mailboxes
	heldIDs     []int64
	deletedIDs  []int64
	updatedStat map[int64]string
	updatedQuot map[int64]int64
}

func (f *fakeBatchMailboxStore) ListMailboxesByTenant(context.Context, int64) ([]store.ListMailboxesByTenantRow, error) {
	return nil, nil
}

func (f *fakeBatchMailboxStore) GetMailboxByID(_ context.Context, arg store.GetMailboxByIDParams) (store.GetMailboxByIDRow, error) {
	mb, ok := f.mailboxes[arg.ID]
	if !ok {
		return store.GetMailboxByIDRow{}, errors.New("not found")
	}
	return store.GetMailboxByIDRow{
		ID: mb.ID, TenantID: mb.TenantID, DomainID: mb.DomainID, LocalPart: mb.LocalPart, Address: mb.Address,
		DisplayName: mb.DisplayName, PasswordHash: mb.PasswordHash, QuotaBytes: mb.QuotaBytes, Status: mb.Status,
		SendEnabled: mb.SendEnabled, SieveScript: mb.SieveScript, CreatedAt: mb.CreatedAt, BytesUsed: mb.BytesUsed,
		UsageMeasuredAt: mb.UsageMeasuredAt, UsageError: mb.UsageError, PasswordVersion: mb.PasswordVersion,
		PasswordRevokePending: mb.PasswordRevokePending, SieveMode: mb.SieveMode,
	}, nil
}

func (f *fakeBatchMailboxStore) GetDomainByID(context.Context, store.GetDomainByIDParams) (store.GetDomainByIDRow, error) {
	return store.GetDomainByIDRow{}, errors.New("not implemented")
}

func (f *fakeBatchMailboxStore) CreateMailbox(context.Context, store.CreateMailboxParams) (store.CreateMailboxRow, error) {
	return store.CreateMailboxRow{}, errors.New("not implemented")
}

func (f *fakeBatchMailboxStore) UpdateMailboxPassword(context.Context, store.UpdateMailboxPasswordParams) (store.UpdateMailboxPasswordRow, error) {
	return store.UpdateMailboxPasswordRow{}, errors.New("not implemented")
}

func (f *fakeBatchMailboxStore) UpdateMailboxQuota(_ context.Context, arg store.UpdateMailboxQuotaParams) (store.UpdateMailboxQuotaRow, error) {
	if f.updatedQuot == nil {
		f.updatedQuot = make(map[int64]int64)
	}
	f.updatedQuot[arg.ID] = arg.QuotaBytes
	mb := f.mailboxes[arg.ID]
	return store.UpdateMailboxQuotaRow{
		ID: mb.ID, TenantID: mb.TenantID, DomainID: mb.DomainID, LocalPart: mb.LocalPart, Address: mb.Address,
		DisplayName: mb.DisplayName, PasswordHash: mb.PasswordHash, QuotaBytes: mb.QuotaBytes, Status: mb.Status,
		SendEnabled: mb.SendEnabled, SieveScript: mb.SieveScript, CreatedAt: mb.CreatedAt, BytesUsed: mb.BytesUsed,
		UsageMeasuredAt: mb.UsageMeasuredAt, UsageError: mb.UsageError, PasswordVersion: mb.PasswordVersion,
		PasswordRevokePending: mb.PasswordRevokePending, SieveMode: mb.SieveMode,
	}, nil
}

func (f *fakeBatchMailboxStore) UpdateMailboxSettings(_ context.Context, arg store.UpdateMailboxSettingsParams) (store.UpdateMailboxSettingsRow, error) {
	if f.updatedStat == nil {
		f.updatedStat = make(map[int64]string)
	}
	f.updatedStat[arg.ID] = arg.Status
	return store.UpdateMailboxSettingsRow{ID: arg.ID, Status: arg.Status}, nil
}

func (f *fakeBatchMailboxStore) DeleteMailbox(_ context.Context, arg store.DeleteMailboxParams) error {
	f.deletedIDs = append(f.deletedIDs, arg.ID)
	return nil
}

func (f *fakeBatchMailboxStore) CountMailboxesByTenant(context.Context, int64) (int64, error) {
	return int64(len(f.mailboxes)), nil
}

func (f *fakeBatchMailboxStore) ListMailboxesWithLegalHold(context.Context, int64) ([]pgtype.Int8, error) {
	out := make([]pgtype.Int8, 0, len(f.heldIDs))
	for _, id := range f.heldIDs {
		out = append(out, pgtype.Int8{Int64: id, Valid: true})
	}
	return out, nil
}

type fakeBatchAliasStore struct {
	aliases    map[int64]store.GetAliasByIDRow
	updatedAct map[int64]bool
	deletedIDs []int64
}

func (f *fakeBatchAliasStore) ListAliasesByTenant(context.Context, int64) ([]store.ListAliasesByTenantRow, error) {
	return nil, nil
}

func (f *fakeBatchAliasStore) ListMailboxesByTenant(context.Context, int64) ([]store.ListMailboxesByTenantRow, error) {
	return nil, nil
}

func (f *fakeBatchAliasStore) GetDomainByID(context.Context, store.GetDomainByIDParams) (store.GetDomainByIDRow, error) {
	return store.GetDomainByIDRow{}, errors.New("not implemented")
}

func (f *fakeBatchAliasStore) CreateAlias(context.Context, store.CreateAliasParams) (store.CreateAliasRow, error) {
	return store.CreateAliasRow{}, errors.New("not implemented")
}

func (f *fakeBatchAliasStore) DeleteAlias(_ context.Context, arg store.DeleteAliasParams) error {
	f.deletedIDs = append(f.deletedIDs, arg.ID)
	return nil
}

func (f *fakeBatchAliasStore) AliasWouldCycle(context.Context, store.AliasWouldCycleParams) (bool, error) {
	return false, nil
}

func (f *fakeBatchAliasStore) GetAliasByID(_ context.Context, arg store.GetAliasByIDParams) (store.GetAliasByIDRow, error) {
	a, ok := f.aliases[arg.ID]
	if !ok {
		return store.GetAliasByIDRow{}, errors.New("not found")
	}
	return a, nil
}

func (f *fakeBatchAliasStore) UpdateAlias(_ context.Context, arg store.UpdateAliasParams) (store.MailboxAliases, error) {
	if f.updatedAct == nil {
		f.updatedAct = make(map[int64]bool)
	}
	f.updatedAct[arg.ID] = arg.Active
	return store.MailboxAliases{ID: arg.ID, Active: arg.Active}, nil
}

type stubQueueController struct {
	snap       agentd.QueueSnapshot
	snapErr    error
	flushErr   error
	deleteErr  error
	flushedIDs []string
	deletedIDs []string
}

func (s *stubQueueController) QueueSnapshot(context.Context) (agentd.QueueSnapshot, error) {
	return s.snap, s.snapErr
}

func (s *stubQueueController) FlushQueue(_ context.Context, queueID string) error {
	if s.flushErr != nil {
		return s.flushErr
	}
	s.flushedIDs = append(s.flushedIDs, queueID)
	return nil
}

func (s *stubQueueController) DeleteQueueEntry(_ context.Context, queueID string) error {
	if s.deleteErr != nil {
		return s.deleteErr
	}
	s.deletedIDs = append(s.deletedIDs, queueID)
	return nil
}

func TestMailboxBatch(t *testing.T) {
	gin.SetMode(gin.TestMode)

	newStore := func() *fakeBatchMailboxStore {
		return &fakeBatchMailboxStore{
			mailboxes: map[int64]store.Mailboxes{
				1: {ID: 1, TenantID: 1, DomainID: 10, Status: "active", SendEnabled: true},
				2: {ID: 2, TenantID: 1, DomainID: 10, Status: "active", SendEnabled: true},
				3: {ID: 3, TenantID: 1, DomainID: 20, Status: "active", SendEnabled: true},
			},
			heldIDs: []int64{2},
		}
	}

	t.Run("requires tenant context", func(t *testing.T) {
		h := &MailboxHandler{Store: newStore()}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/mailboxes/batch", bytes.NewBufferString(`{"action":"enable","ids":[1]}`))
		h.Batch(c)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401, got %d", w.Code)
		}
	})

	invalidBodies := []struct {
		name string
		body string
	}{
		{"empty json", `{}`},
		{"empty ids", `{"action":"enable","ids":[]}`},
		{"unknown action", `{"action":"archive","ids":[1]}`},
		{"set_quota missing quota_bytes", `{"action":"set_quota","ids":[1]}`},
		{"set_quota below -1", `{"action":"set_quota","ids":[1],"quota_bytes":-2}`},
		{"malformed json", `{`},
	}
	for _, tc := range invalidBodies {
		t.Run("invalid payload: "+tc.name, func(t *testing.T) {
			h := &MailboxHandler{Store: newStore()}
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/mailboxes/batch", bytes.NewBufferString(tc.body))
			c.Set(middleware.ContextTenantID, int64(1))
			h.Batch(c)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
			}
		})
	}

	t.Run("domain_scope rejection", func(t *testing.T) {
		h := &MailboxHandler{Store: newStore()}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/mailboxes/batch", bytes.NewBufferString(`{"action":"disable","ids":[1,3]}`))
		c.Set(middleware.ContextTenantID, int64(1))
		c.Set(middleware.ContextAdminAccess, &middleware.AdminAccess{
			DomainScope:      rbac.DomainScopeSelected,
			AllowedDomainIDs: []int64{10},
		})
		h.Batch(c)
		if w.Code != http.StatusForbidden {
			t.Fatalf("expected 403, got %d: %s", w.Code, w.Body.String())
		}
	})

	t.Run("valid disable and set_quota", func(t *testing.T) {
		st := newStore()
		h := &MailboxHandler{Store: st}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/mailboxes/batch", bytes.NewBufferString(`{"action":"disable","ids":[1,999]}`))
		c.Set(middleware.ContextTenantID, int64(1))
		h.Batch(c)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
		}
		var resp struct {
			Affected   int     `json:"affected"`
			SkippedIDs []int64 `json:"skipped_ids"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Affected != 1 || !reflect.DeepEqual(resp.SkippedIDs, []int64{999}) {
			t.Fatalf("unexpected response: %+v", resp)
		}
		if st.updatedStat[1] != "disabled" {
			t.Fatalf("expected mailbox 1 disabled, got %q", st.updatedStat[1])
		}

		w2 := httptest.NewRecorder()
		c2, _ := gin.CreateTestContext(w2)
		c2.Request = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/mailboxes/batch", bytes.NewBufferString(`{"action":"set_quota","ids":[1],"quota_bytes":1048576}`))
		c2.Set(middleware.ContextTenantID, int64(1))
		h.Batch(c2)
		if w2.Code != http.StatusOK || st.updatedQuot[1] != 1048576 {
			t.Fatalf("set_quota failed: code=%d quota=%d", w2.Code, st.updatedQuot[1])
		}
	})

	t.Run("valid delete skips legal hold and clears vault", func(t *testing.T) {
		st := newStore()
		vault := &stubVault{}
		h := &MailboxHandler{Store: st, Vault: vault}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/mailboxes/batch", bytes.NewBufferString(`{"action":"delete","ids":[1,2]}`))
		c.Set(middleware.ContextTenantID, int64(1))
		h.Batch(c)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
		}
		var resp struct {
			Affected   int     `json:"affected"`
			SkippedIDs []int64 `json:"skipped_ids"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Affected != 1 || !reflect.DeepEqual(resp.SkippedIDs, []int64{2}) {
			t.Fatalf("unexpected delete response: %+v", resp)
		}
		if !reflect.DeepEqual(st.deletedIDs, []int64{1}) || !reflect.DeepEqual(vault.deleted, [][2]int64{{1, 1}}) {
			t.Fatalf("unexpected deletions: store=%v vault=%v", st.deletedIDs, vault.deleted)
		}
	})
}

func TestAliasBatch(t *testing.T) {
	gin.SetMode(gin.TestMode)

	newStore := func() *fakeBatchAliasStore {
		return &fakeBatchAliasStore{
			aliases: map[int64]store.GetAliasByIDRow{
				1: {ID: 1, DomainID: 10, DomainFqdn: "alpha.test", LocalPart: "sales", Target: "a@alpha.test", Kind: "forward"},
				2: {ID: 2, DomainID: 20, DomainFqdn: "beta.test", LocalPart: "info", Target: "b@beta.test", Kind: "forward"},
			},
		}
	}

	t.Run("missing store returns 503", func(t *testing.T) {
		h := &AliasHandler{}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/aliases/batch", bytes.NewBufferString(`{"action":"enable","ids":[1]}`))
		c.Set(middleware.ContextTenantID, int64(1))
		h.Batch(c)
		if w.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503, got %d", w.Code)
		}
	})

	t.Run("invalid payloads return 400", func(t *testing.T) {
		for _, body := range []string{`{}`, `{"action":"enable","ids":[]}`, `{"action":"set_quota","ids":[1]}`, `{`} {
			h := &AliasHandler{}
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/aliases/batch", bytes.NewBufferString(body))
			c.Set(middleware.ContextTenantID, int64(1))
			c.Set(middleware.ContextQueries, newStore())
			h.Batch(c)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("body=%s expected 400, got %d", body, w.Code)
			}
		}
	})

	t.Run("domain_scope rejection", func(t *testing.T) {
		h := &AliasHandler{}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/aliases/batch", bytes.NewBufferString(`{"action":"disable","ids":[2]}`))
		c.Set(middleware.ContextTenantID, int64(1))
		c.Set(middleware.ContextQueries, newStore())
		c.Set(middleware.ContextAdminAccess, &middleware.AdminAccess{
			DomainScope:      rbac.DomainScopeSelected,
			AllowedDomainIDs: []int64{10},
		})
		h.Batch(c)
		if w.Code != http.StatusForbidden {
			t.Fatalf("expected 403, got %d", w.Code)
		}
	})

	t.Run("valid enable and delete", func(t *testing.T) {
		st := newStore()
		h := &AliasHandler{}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/aliases/batch", bytes.NewBufferString(`{"action":"enable","ids":[1,404]}`))
		c.Set(middleware.ContextTenantID, int64(1))
		c.Set(middleware.ContextQueries, st)
		h.Batch(c)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
		}
		var resp struct {
			Affected   int     `json:"affected"`
			SkippedIDs []int64 `json:"skipped_ids"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Affected != 1 || !reflect.DeepEqual(resp.SkippedIDs, []int64{404}) || !st.updatedAct[1] {
			t.Fatalf("unexpected enable result: %+v updated=%v", resp, st.updatedAct)
		}

		w2 := httptest.NewRecorder()
		c2, _ := gin.CreateTestContext(w2)
		c2.Request = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/aliases/batch", bytes.NewBufferString(`{"action":"delete","ids":[1]}`))
		c2.Set(middleware.ContextTenantID, int64(1))
		c2.Set(middleware.ContextQueries, st)
		h.Batch(c2)
		if w2.Code != http.StatusOK || !reflect.DeepEqual(st.deletedIDs, []int64{1}) {
			t.Fatalf("delete failed: code=%d deleted=%v", w2.Code, st.deletedIDs)
		}
	})
}

func TestDeliveryFlushQueueAndDeleteQueueEntry(t *testing.T) {
	gin.SetMode(gin.TestMode)

	platformDB := &consoleSearchDBTX{
		domains: []store.ListDomainsByTenantRow{
			{ID: 10, TenantID: 1, Fqdn: "allowed.test"},
			{ID: 20, TenantID: 1, Fqdn: "other.test"},
		},
	}
	snap := agentd.QueueSnapshot{
		Entries: []agentd.QueueEntry{
			{QueueID: "Q_ALLOW", Sender: "user@allowed.test", Recipients: []agentd.QueueRecipient{{Address: "rcpt@allowed.test"}}},
			{QueueID: "Q_OTHER", Sender: "user@other.test", Recipients: []agentd.QueueRecipient{{Address: "rcpt@other.test"}}},
		},
	}

	t.Run("FlushQueue valid unscoped and invalid json", func(t *testing.T) {
		ctrl := &stubQueueController{snap: snap}
		h := &DeliveryHandler{Queue: ctrl}

		wBad := httptest.NewRecorder()
		cBad, _ := gin.CreateTestContext(wBad)
		cBad.Request = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/delivery/queue/flush", bytes.NewBufferString(`{`))
		cBad.Set(middleware.ContextTenantID, int64(1))
		h.FlushQueue(cBad)
		if wBad.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d", wBad.Code)
		}

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/delivery/queue/flush", bytes.NewBufferString(`{"queue_id":" Q_ALLOW "}`))
		c.Set(middleware.ContextTenantID, int64(1))
		h.FlushQueue(c)
		if w.Code != http.StatusOK || !reflect.DeepEqual(ctrl.flushedIDs, []string{"Q_ALLOW"}) {
			t.Fatalf("expected 200 and flushed Q_ALLOW, got code=%d flushed=%v", w.Code, ctrl.flushedIDs)
		}
	})

	t.Run("FlushQueue domain_scope rejection and allowance", func(t *testing.T) {
		ctrl := &stubQueueController{snap: snap}
		h := &DeliveryHandler{Queue: ctrl, Platform: store.New(platformDB)}
		scopedAccess := &middleware.AdminAccess{
			DomainScope:      rbac.DomainScopeSelected,
			AllowedDomainIDs: []int64{10},
		}

		// Empty queue_id is forbidden for scoped admins.
		wEmpty := httptest.NewRecorder()
		cEmpty, _ := gin.CreateTestContext(wEmpty)
		cEmpty.Request = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/delivery/queue/flush", nil)
		cEmpty.Set(middleware.ContextTenantID, int64(1))
		cEmpty.Set(middleware.ContextAdminAccess, scopedAccess)
		h.FlushQueue(cEmpty)
		if wEmpty.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for unscoped flush, got %d", wEmpty.Code)
		}

		// Out-of-scope queue_id is forbidden.
		wOther := httptest.NewRecorder()
		cOther, _ := gin.CreateTestContext(wOther)
		cOther.Request = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/delivery/queue/flush", bytes.NewBufferString(`{"queue_id":"Q_OTHER"}`))
		cOther.Set(middleware.ContextTenantID, int64(1))
		cOther.Set(middleware.ContextAdminAccess, scopedAccess)
		h.FlushQueue(cOther)
		if wOther.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for out-of-scope queue_id, got %d", wOther.Code)
		}

		// In-scope queue_id succeeds.
		wAllow := httptest.NewRecorder()
		cAllow, _ := gin.CreateTestContext(wAllow)
		cAllow.Request = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/delivery/queue/flush", bytes.NewBufferString(`{"queue_id":"Q_ALLOW"}`))
		cAllow.Set(middleware.ContextTenantID, int64(1))
		cAllow.Set(middleware.ContextAdminAccess, scopedAccess)
		h.FlushQueue(cAllow)
		if wAllow.Code != http.StatusOK {
			t.Fatalf("expected 200 for in-scope queue_id, got %d: %s", wAllow.Code, wAllow.Body.String())
		}
	})

	t.Run("FlushQueue agent unavailability", func(t *testing.T) {
		h := &DeliveryHandler{Queue: nil, AgentSocket: ""}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/delivery/queue/flush", nil)
		c.Set(middleware.ContextTenantID, int64(1))
		h.FlushQueue(c)
		if w.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503 when agent socket empty, got %d", w.Code)
		}

		hErr := &DeliveryHandler{Queue: &stubQueueController{flushErr: errors.New("agent down")}}
		wErr := httptest.NewRecorder()
		cErr, _ := gin.CreateTestContext(wErr)
		cErr.Request = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/delivery/queue/flush", nil)
		cErr.Set(middleware.ContextTenantID, int64(1))
		hErr.FlushQueue(cErr)
		if wErr.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503 when FlushQueue fails, got %d", wErr.Code)
		}
	})

	t.Run("DeleteQueueEntry validation, domain_scope, and agent unavailability", func(t *testing.T) {
		ctrl := &stubQueueController{snap: snap}
		h := &DeliveryHandler{Queue: ctrl, Platform: store.New(platformDB)}

		// Empty queue_id param -> 400
		wEmpty := httptest.NewRecorder()
		cEmpty, _ := gin.CreateTestContext(wEmpty)
		cEmpty.Request = httptest.NewRequestWithContext(t.Context(), http.MethodDelete, "/api/v1/delivery/queue/", nil)
		cEmpty.Set(middleware.ContextTenantID, int64(1))
		h.DeleteQueueEntry(cEmpty)
		if wEmpty.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for empty queue_id, got %d", wEmpty.Code)
		}

		// Out-of-scope queue_id -> 403
		wOther := httptest.NewRecorder()
		cOther, _ := gin.CreateTestContext(wOther)
		cOther.Request = httptest.NewRequestWithContext(t.Context(), http.MethodDelete, "/api/v1/delivery/queue/Q_OTHER", nil)
		cOther.Params = gin.Params{{Key: "queue_id", Value: "Q_OTHER"}}
		cOther.Set(middleware.ContextTenantID, int64(1))
		cOther.Set(middleware.ContextAdminAccess, &middleware.AdminAccess{
			DomainScope:      rbac.DomainScopeSelected,
			AllowedDomainIDs: []int64{10},
		})
		h.DeleteQueueEntry(cOther)
		if wOther.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for out-of-scope queue_id, got %d", wOther.Code)
		}

		// In-scope queue_id -> 200
		wAllow := httptest.NewRecorder()
		cAllow, _ := gin.CreateTestContext(wAllow)
		cAllow.Request = httptest.NewRequestWithContext(t.Context(), http.MethodDelete, "/api/v1/delivery/queue/Q_ALLOW", nil)
		cAllow.Params = gin.Params{{Key: "queue_id", Value: "Q_ALLOW"}}
		cAllow.Set(middleware.ContextTenantID, int64(1))
		cAllow.Set(middleware.ContextAdminAccess, &middleware.AdminAccess{
			DomainScope:      rbac.DomainScopeSelected,
			AllowedDomainIDs: []int64{10},
		})
		h.DeleteQueueEntry(cAllow)
		if wAllow.Code != http.StatusOK || !reflect.DeepEqual(ctrl.deletedIDs, []string{"Q_ALLOW"}) {
			t.Fatalf("expected 200 and deleted Q_ALLOW, got code=%d deleted=%v", wAllow.Code, ctrl.deletedIDs)
		}

		// Agent unavailable -> 503
		hNoAgent := &DeliveryHandler{Queue: nil, AgentSocket: ""}
		wNoAgent := httptest.NewRecorder()
		cNoAgent, _ := gin.CreateTestContext(wNoAgent)
		cNoAgent.Request = httptest.NewRequestWithContext(t.Context(), http.MethodDelete, "/api/v1/delivery/queue/Q_ALLOW", nil)
		cNoAgent.Params = gin.Params{{Key: "queue_id", Value: "Q_ALLOW"}}
		cNoAgent.Set(middleware.ContextTenantID, int64(1))
		hNoAgent.DeleteQueueEntry(cNoAgent)
		if wNoAgent.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503 when agent unavailable, got %d", wNoAgent.Code)
		}
	})
}
