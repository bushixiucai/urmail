package eas

// pm-eas-sqlite-impl-1 storage semantics tests: the SQLite mirror must hold
// the exact contract behaviors the PG store provides — CAS generation
// consume/replay, guarded snapshot drop (ErrGenerationSuperseded),
// delete-all+insert item snapshots, device/ping/folder state with
// four-tuple tenant binding (cross-tenant reads fail closed). Runs on a
// real sqlitedb handle with the production migration chain.

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/bushixiucai/urmail/internal/sqlitedb"
	"github.com/bushixiucai/urmail/migrations_sqlite"
)

func easTestStore(t *testing.T) (*sqliteStore, Session, Session) {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "eas.db")
	h, err := sqlitedb.Open(ctx, path)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })
	if err := sqlitedb.Migrate(ctx, h, migrations_sqlite.FS, "."); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	st := newSQLiteStore(h)
	if err := st.pragmaCheck(ctx); err != nil {
		t.Fatalf("pragma: %v", err)
	}
	seed := []string{
		`INSERT INTO brands(slug,name) VALUES('eas-syn','EAS Synthetic Brand')`,
		`INSERT INTO tenants(brand_id,name,slug,status) VALUES(1,'EAS Syn Tenant','eas-syn','active')`,
		`INSERT INTO domains(tenant_id,fqdn,verification_token,verified_at,status) VALUES(1,'eas-syn.example.test','t1',1,'active')`,
		`UPDATE domains SET provisioning_state='ready' WHERE id=1`,
		`INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash,status) VALUES(1,1,'alpha','alpha@eas-syn.example.test','h','active')`,
		// second tenant for the four-tuple isolation assertion
		`INSERT INTO tenants(brand_id,name,slug,status) VALUES(1,'EAS Syn Tenant 2','eas-syn-2','active')`,
		`INSERT INTO domains(tenant_id,fqdn,verification_token,verified_at,status) VALUES(2,'eas-syn2.example.test','t2',1,'active')`,
		`UPDATE domains SET provisioning_state='ready' WHERE id=2`,
		`INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash,status) VALUES(2,2,'beta','beta@eas-syn2.example.test','h','active')`,
	}
	for _, stmt := range seed {
		if _, err := h.ExecContext(t.Context(), stmt); err != nil {
			t.Fatalf("seed %q: %v", stmt, err)
		}
	}
	s1 := Session{TenantID: 1, MailboxID: 1}
	s2 := Session{TenantID: 2, MailboxID: 2}
	return st, s1, s2
}

func TestSQLiteSyncStoreGenerationCASAndGuard(t *testing.T) {
	ctx := context.Background()
	st, s, other := easTestStore(t)
	dev, folder := "devA", "f1"

	if _, err := st.loadCollectionState(ctx, s, dev, folder); !errors.Is(err, ErrNotFound) {
		t.Fatalf("empty load = %v, want ErrNotFound", err)
	}
	// initial snapshot (epoch 1, seq 0)
	if err := st.saveCollectionState(ctx, s, dev, folder, collectionState{Epoch: 1, ChangeSeq: 0, UIDValidity: 77}); err != nil {
		t.Fatalf("initial save: %v", err)
	}
	got, err := st.loadCollectionState(ctx, s, dev, folder)
	if err != nil || got.Epoch != 1 || got.ChangeSeq != 0 || got.UIDValidity != 77 {
		t.Fatalf("load = %+v err=%v", got, err)
	}

	// CAS consume: replay of the same key after consumption → 0 rows
	ok, err := st.claimSyncGeneration(ctx, s, dev, folder, 1, 0, 2)
	if err != nil || !ok {
		t.Fatalf("first claim = %v/%v, want true", ok, err)
	}
	ok, err = st.claimSyncGeneration(ctx, s, dev, folder, 1, 0, 2)
	if err != nil || ok {
		t.Fatalf("replay claim = %v/%v, want false (already consumed)", ok, err)
	}
	ok, err = st.claimSyncGeneration(ctx, s, dev, folder, 9, 0, 3)
	if err != nil || ok {
		t.Fatalf("wrong-epoch claim = %v/%v, want false", ok, err)
	}

	// guarded snapshot: matching guard lands, stale guard is dropped
	if err := st.saveCollectionState(ctx, s, dev, folder, collectionState{Epoch: 1, ChangeSeq: 2, UIDValidity: 77}); err != nil {
		t.Fatalf("unguarded save: %v", err)
	}
	if err := st.saveCollectionStateGuarded(ctx, s, dev, folder, collectionState{Epoch: 1, ChangeSeq: 2, UIDValidity: 77},
		collectionState{Epoch: 1, ChangeSeq: 2}); err != nil {
		t.Fatalf("guarded save (own guard): %v", err)
	}
	if err := st.saveCollectionStateGuarded(ctx, s, dev, folder, collectionState{Epoch: 5, ChangeSeq: 9, UIDValidity: 1},
		collectionState{Epoch: 1, ChangeSeq: 0}); !errors.Is(err, ErrGenerationSuperseded) {
		t.Fatalf("stale guard must be ErrGenerationSuperseded, got %v", err)
	}
	got, _ = st.loadCollectionState(ctx, s, dev, folder)
	if got.Epoch != 1 || got.ChangeSeq != 2 {
		t.Fatalf("post-guard state = %+v, stale snapshot must not land", got)
	}

	// four-tuple isolation: another tenant's mailbox cannot see the state
	if _, err := st.loadCollectionState(ctx, other, dev, folder); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-tenant load = %v, want ErrNotFound", err)
	}
}

func TestSQLiteSyncStoreItemsLifecycle(t *testing.T) {
	ctx := context.Background()
	st, s, _ := easTestStore(t)
	dev, folder := "devA", "f1"
	if err := st.saveCollectionState(ctx, s, dev, folder, collectionState{Epoch: 1, ChangeSeq: 0, UIDValidity: 5}); err != nil {
		t.Fatalf("state: %v", err)
	}
	items, err := st.loadItems(ctx, s, dev, folder)
	if err != nil || len(items) != 0 {
		t.Fatalf("empty items = %v/%v", items, err)
	}
	if err := st.replaceItems(ctx, s, dev, folder, map[string]itemRow{
		"101": {ItemID: "101", Fingerprint: "fp-a"},
		"102": {ItemID: "102", Fingerprint: "fp-b"},
	}); err != nil {
		t.Fatalf("replace: %v", err)
	}
	items, _ = st.loadItems(ctx, s, dev, folder)
	if len(items) != 2 || items["102"].Fingerprint != "fp-b" {
		t.Fatalf("items after replace = %+v", items)
	}
	// delete-all+insert semantics: a replace rewrites the set
	if err := st.replaceItems(ctx, s, dev, folder, map[string]itemRow{
		"102": {ItemID: "102", Fingerprint: "fp-b2"},
	}); err != nil {
		t.Fatalf("replace 2: %v", err)
	}
	items, _ = st.loadItems(ctx, s, dev, folder)
	if len(items) != 1 || items["102"].Fingerprint != "fp-b2" {
		t.Fatalf("items after rewrite = %+v (delete-all+insert required)", items)
	}
	if err := st.deleteItems(ctx, s, dev, folder, []string{"102"}); err != nil {
		t.Fatalf("delete: %v", err)
	}
	items, _ = st.loadItems(ctx, s, dev, folder)
	if len(items) != 0 {
		t.Fatalf("items after delete = %+v", items)
	}
}

func TestSQLiteSyncStoreDevicesAndFolders(t *testing.T) {
	ctx := context.Background()
	st, s, other := easTestStore(t)
	dev := "devA"

	if _, err := st.getDevice(ctx, s, dev); !errors.Is(err, ErrNotFound) {
		t.Fatalf("empty device = %v, want ErrNotFound", err)
	}
	if err := st.upsertDevice(ctx, s, Device{DeviceID: dev, ProtocolVersion: "16.1", UserAgent: "synthetic"}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if err := st.upsertDevice(ctx, s, Device{DeviceID: dev, ProtocolVersion: "16.1", UserAgent: "synthetic-2"}); err != nil {
		t.Fatalf("upsert 2: %v", err)
	}
	d, err := st.getDevice(ctx, s, dev)
	if err != nil || d.UserAgent != "synthetic-2" || d.PolicyKey != 0 || d.Provisioned {
		t.Fatalf("device = %+v err=%v", d, err)
	}
	if err := st.setPolicyKey(ctx, s, dev, 42, true); err != nil {
		t.Fatalf("set policy: %v", err)
	}
	d, _ = st.getDevice(ctx, s, dev)
	if d.PolicyKey != 42 || !d.Provisioned {
		t.Fatalf("policy = %+v", d)
	}
	if _, err := st.getDevice(ctx, other, dev); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-tenant device = %v, want ErrNotFound", err)
	}

	// ping config: defaults then a registered heartbeat/folder set
	hb, fj, err := st.getPingConfig(ctx, s, dev)
	if err != nil || hb != 0 || fj != "[]" {
		t.Fatalf("ping defaults = %v/%v/%v", hb, fj, err)
	}
	if err := st.setPingConfig(ctx, s, dev, 300, `["f1","f2"]`); err != nil {
		t.Fatalf("set ping: %v", err)
	}
	hb, fj, err = st.getPingConfig(ctx, s, dev)
	if err != nil || hb != 300 || fj != `["f1","f2"]` {
		t.Fatalf("ping after set = %v/%v/%v", hb, fj, err)
	}
	if _, _, err := st.getPingConfig(ctx, other, dev); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-tenant ping = %v, want ErrNotFound", err)
	}

	// folder snapshot: replace is atomic delete-all+insert, ordered by id
	if snap, err := st.loadFolderSnapshot(ctx, s, dev); err != nil || len(snap) != 0 {
		t.Fatalf("empty snapshot = %v/%v", snap, err)
	}
	if err := st.replaceFolderSnapshot(ctx, s, dev, []Folder{
		{ID: "f1", ParentID: "", DisplayName: "Inbox", Type: 2, Class: "Email"},
		{ID: "f2", ParentID: "", DisplayName: "Archive", Type: 2, Class: "Email"},
	}, 7); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	snap, err := st.loadFolderSnapshot(ctx, s, dev)
	if err != nil || len(snap) != 2 || snap[0].ID != "f1" || snap[1].Class != "Email" {
		t.Fatalf("snapshot = %+v err=%v", snap, err)
	}
	if err := st.replaceFolderSnapshot(ctx, s, dev, []Folder{
		{ID: "f3", ParentID: "", DisplayName: "Sent", Type: 2, Class: "Email"},
	}, 9); err != nil {
		t.Fatalf("snapshot 2: %v", err)
	}
	snap, _ = st.loadFolderSnapshot(ctx, s, dev)
	if len(snap) != 1 || snap[0].ID != "f3" {
		t.Fatalf("snapshot after replace = %+v (delete-all+insert required)", snap)
	}
	otherSnap, otherErr := st.loadFolderSnapshot(ctx, other, dev)
	if otherErr != nil || len(otherSnap) != 0 {
		t.Fatalf("cross-tenant snapshot = %+v err=%v, want empty success", otherSnap, otherErr)
	}
}
