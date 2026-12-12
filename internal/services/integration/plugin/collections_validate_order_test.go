package plugin

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/bushixiucai/urmail/internal/domain/collections"
)

// fakeValidatingReconciler is a reconciler that supports dry-run validation, like
// collections.PluginReconciler in production.
type fakeValidatingReconciler struct {
	fakeCollectionReconciler
	store    Store
	ctx      context.Context
	pluginID string

	// enabledWhenReconciled records the plugin state at the moment the
	// mutating reconcile ran; reconciles counts those calls.
	enabledWhenReconciled bool
	reconciles            int
}

func (f *fakeValidatingReconciler) ValidateCollections(context.Context, string, string, []*collections.Collection) error {
	return f.err
}

func (f *fakeValidatingReconciler) ReconcileCollections(ctx context.Context, appID, appVersion string, decls []*collections.Collection) error {
	f.reconciles++
	if f.store != nil {
		if rec, err := f.store.GetPlugin(f.ctx, f.pluginID); err == nil {
			f.enabledWhenReconciled = rec.Enabled
		}
	}
	return f.fakeCollectionReconciler.ReconcileCollections(ctx, appID, appVersion, decls)
}

// A reconciler with dry-run support must be validated before any state changes
// and reconciled exactly once, after the change has been persisted.
func TestEnableValidatesBeforePersistingAndReconcilesAfter(t *testing.T) {
	store := newMemoryStore()
	svc, err := NewService(store, &fakeBinder{})
	if err != nil {
		t.Fatal(err)
	}
	svc.SetCoreVersion("2.7.0")
	rec := &fakeValidatingReconciler{store: store, ctx: context.Background(), pluginID: "col-app"}
	svc.SetCollectionReconciler(rec)
	ctx := context.Background()
	if _, err = svc.InstallPlugin(ctx, collectionsManifest(), "sha256:"+strings.Repeat("a", 64)); err != nil {
		t.Fatalf("InstallPlugin: %v", err)
	}

	rec.err = &collections.Error{Code: collections.CodeBreakingChange, Message: "field removed"}
	_, err = svc.EnablePluginWithOptions(ctx, "col-app", EnablePluginOptions{ApprovedScopes: []string{"mail:read"}})
	var ce *collections.Error
	if err == nil || !errors.As(err, &ce) || ce.Code != collections.CodeBreakingChange {
		t.Fatalf("a failed validation must reject enabling with the collection error: %v", err)
	}
	if rec.reconciles != 0 {
		t.Fatalf("a rejected enable must not mutate collection definitions, reconciles = %d", rec.reconciles)
	}
	if got, _ := svc.store.GetPlugin(ctx, "col-app"); got.Enabled {
		t.Fatal("plugin must stay disabled after a failed validation")
	}

	rec.err = nil
	if _, err = svc.EnablePluginWithOptions(ctx, "col-app", EnablePluginOptions{ApprovedScopes: []string{"mail:read"}}); err != nil {
		t.Fatalf("EnablePluginWithOptions: %v", err)
	}
	if rec.reconciles != 1 || !rec.enabledWhenReconciled {
		t.Fatalf("reconciles = %d, enabled at reconcile = %v; want exactly one reconcile after enabling", rec.reconciles, rec.enabledWhenReconciled)
	}
	if rec.decls != 1 || rec.calls[0] != "col-app@1.0.0" {
		t.Fatalf("reconcile calls = %v decls=%d", rec.calls, rec.decls)
	}
}
