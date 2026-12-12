package collections_test

import (
	"encoding/json"
	"testing"

	dc "github.com/bushixiucai/urmail/internal/domain/collections"
	"github.com/bushixiucai/urmail/internal/services/integration/collections"
)

// 生命周期对账适配器：无声明为空操作；声明后可用；不再声明则退役（数据保留）。
func TestPluginReconcilerLifecycle(t *testing.T) {
	h := newHarness(t)
	r := collections.PluginReconciler{Service: h.svc, TenantID: h.tenant}

	if err := r.ReconcileCollections(h.ctx, appA, "1.0.0", nil); err != nil {
		t.Fatalf("an app without collections must reconcile as a no-op: %v", err)
	}
	var defs int
	if err := h.platform.Pool.QueryRow(h.ctx, `SELECT count(*) FROM integration.collection_defs WHERE app_id = $1`, appA).Scan(&defs); err != nil || defs != 0 {
		t.Fatalf("no-op reconcile wrote %d defs (%v)", defs, err)
	}

	c, err := dc.ParseDeclaration(dc.Declaration{
		Name: "tasks", SchemaVersion: 1, Schema: json.RawMessage(tasksSchema),
		Indexes: []dc.IndexDecl{{Name: "by_amount", Fields: []string{"amount"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = r.ReconcileCollections(h.ctx, appA, "1.0.0", []*dc.Collection{c}); err != nil {
		t.Fatal(err)
	}
	rec := h.mustInsert(appA, h.m1, "lc-1", `{"title":"keep","status":"open"}`, dc.VisibilityOwner, nil)

	if err = r.ReconcileCollections(h.ctx, appA, "1.1.0", nil); err != nil {
		t.Fatal(err)
	}
	_, err = h.svc.Get(h.ctx, h.caller(appA, h.m1), "tasks", rec.ID)
	expectCode(t, err, dc.CodeRetired)

	// 重新声明后数据仍在。
	if err = r.ReconcileCollections(h.ctx, appA, "1.2.0", []*dc.Collection{c}); err != nil {
		t.Fatal(err)
	}
	if got, err := h.svc.Get(h.ctx, h.caller(appA, h.m1), "tasks", rec.ID); err != nil || got.ID != rec.ID {
		t.Fatalf("data must survive retire / re-declare: %v", err)
	}
}
