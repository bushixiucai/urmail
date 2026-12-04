package isolation

import (
	"context"
	"testing"
)

func TestScopeContextRoundtrip(t *testing.T) {
	if _, ok := ScopeFromContext(context.Background()); ok {
		t.Fatal("expected no scope in empty context")
	}
	if _, ok := ScopeFromContext(nil); ok { //nolint:staticcheck // explicit nil ctx test
		t.Fatal("expected no scope in nil context")
	}
	sc := ScopeContext{Scope: ScopeTenant, TenantID: 42, ActorID: 7}
	ctx := WithScope(context.Background(), sc)
	got, ok := ScopeFromContext(ctx)
	if !ok || got != sc {
		t.Fatalf("ScopeFromContext = (%+v, %v), want (%+v, true)", got, ok, sc)
	}
}
