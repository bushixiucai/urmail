package contracts

import (
	"errors"
	"testing"
)

func TestValidateDeclarativeFloor(t *testing.T) {
	for _, tc := range []struct {
		rng string
		ok  bool
	}{
		{">=2.7.0", true},
		{">=2.8.0", true},
		{"^2.7.0", true},
		{">=3.0.0", true},
		{">=2.6.0", false}, // 低于统一发版下限
		{">=2.0.0", false},
		{"*", false},
		{"", false},
		{"not-a-range", false},
	} {
		err := ValidateDeclarativeFloor(tc.rng)
		if tc.ok && err != nil {
			t.Errorf("%q: unexpected error %v", tc.rng, err)
		}
		if !tc.ok && err == nil {
			t.Errorf("%q: expected an error", tc.rng)
		}
	}
	if err := ValidateDeclarativeFloor(">=2.6.0"); !errors.Is(err, ErrDeclarativeFloor) {
		t.Fatalf("want ErrDeclarativeFloor, got %v", err)
	}
	// 两条下限相互独立：NewFieldsMinCoreVersion 保持 2.7.0。
	if NewFieldsMinCoreVersion != "2.7.0" || DeclarativeMinCoreVersion != "2.7.0" {
		t.Fatalf("floors drifted: %s / %s", NewFieldsMinCoreVersion, DeclarativeMinCoreVersion)
	}
}

func TestPermissionDiffDeclarativeFields(t *testing.T) {
	old := PermissionSnapshot{Collections: []string{"a"}, DeclarativeOps: []string{"op:x:collection.insert:a"}}
	next := PermissionSnapshot{Collections: []string{"a", "b"}, DeclarativeOps: []string{"op:x:collection.insert:a", "reminder:r1"}}
	d := ComputePermissionDiff(old, next)
	if len(d.AddedCollections) != 1 || d.AddedCollections[0] != "b" || len(d.AddedDeclarativeOps) != 1 || d.AddedDeclarativeOps[0] != "reminder:r1" {
		t.Fatalf("diff = %+v", d)
	}
	if !d.HasExpansion() {
		t.Fatal("new collections / ops must count as expansion")
	}
	if ComputePermissionDiff(next, next).HasExpansion() {
		t.Fatal("identical snapshots must not expand")
	}
}
