package plugin

import (
	"context"
	"errors"
	"testing"
)

func TestIsValidVisibilityMode(t *testing.T) {
	for _, mode := range []string{VisibilityAll, VisibilityDomains, VisibilityDepartments, VisibilityGroups, VisibilityCustom} {
		if !IsValidVisibilityMode(mode) {
			t.Fatalf("expected %q to be valid", mode)
		}
	}
	for _, bad := range []string{"", "none", "domain", "department", "group", "ALL"} {
		if IsValidVisibilityMode(bad) {
			t.Fatalf("expected %q to be invalid", bad)
		}
	}
}

func TestIsPluginVisibleToMailbox(t *testing.T) {
	tests := []struct {
		name     string
		policy   VisibilityPolicy
		domainID int64
		deptIDs  []int64
		groupIDs []int64
		want     bool
	}{
		{
			name:     "empty mode defaults to all",
			policy:   VisibilityPolicy{PluginID: "p1"},
			domainID: 1,
			want:     true,
		},
		{
			name:     "all mode always visible",
			policy:   VisibilityPolicy{PluginID: "p1", VisibilityMode: VisibilityAll},
			domainID: 0,
			want:     true,
		},
		{
			name:     "domains mode matches domain",
			policy:   VisibilityPolicy{PluginID: "p1", VisibilityMode: VisibilityDomains, DomainIDs: []int64{10, 20}},
			domainID: 20,
			want:     true,
		},
		{
			name:     "domains mode rejects non-matching domain",
			policy:   VisibilityPolicy{PluginID: "p1", VisibilityMode: VisibilityDomains, DomainIDs: []int64{10, 20}},
			domainID: 30,
			want:     false,
		},
		{
			name:     "domains mode rejects zero domain",
			policy:   VisibilityPolicy{PluginID: "p1", VisibilityMode: VisibilityDomains, DomainIDs: []int64{0, 10}},
			domainID: 0,
			want:     false,
		},
		{
			name:    "departments mode matches any department",
			policy:  VisibilityPolicy{PluginID: "p1", VisibilityMode: VisibilityDepartments, DepartmentIDs: []int64{5, 6}},
			deptIDs: []int64{1, 6},
			want:    true,
		},
		{
			name:    "departments mode rejects when no match",
			policy:  VisibilityPolicy{PluginID: "p1", VisibilityMode: VisibilityDepartments, DepartmentIDs: []int64{5, 6}},
			deptIDs: []int64{1, 2},
			want:    false,
		},
		{
			name:     "groups mode matches any group",
			policy:   VisibilityPolicy{PluginID: "p1", VisibilityMode: VisibilityGroups, GroupIDs: []int64{9}},
			groupIDs: []int64{3, 9},
			want:     true,
		},
		{
			name:     "groups mode rejects empty group memberships",
			policy:   VisibilityPolicy{PluginID: "p1", VisibilityMode: VisibilityGroups, GroupIDs: []int64{9}},
			groupIDs: nil,
			want:     false,
		},
		{
			name: "custom mode matches domain",
			policy: VisibilityPolicy{
				PluginID:       "p1",
				VisibilityMode: VisibilityCustom,
				DomainIDs:      []int64{42},
				DepartmentIDs:  []int64{100},
				GroupIDs:       []int64{200},
			},
			domainID: 42,
			want:     true,
		},
		{
			name: "custom mode matches department",
			policy: VisibilityPolicy{
				PluginID:       "p1",
				VisibilityMode: VisibilityCustom,
				DomainIDs:      []int64{42},
				DepartmentIDs:  []int64{100},
				GroupIDs:       []int64{200},
			},
			domainID: 1,
			deptIDs:  []int64{100},
			want:     true,
		},
		{
			name: "custom mode matches group",
			policy: VisibilityPolicy{
				PluginID:       "p1",
				VisibilityMode: VisibilityCustom,
				DomainIDs:      []int64{42},
				DepartmentIDs:  []int64{100},
				GroupIDs:       []int64{200},
			},
			domainID: 1,
			deptIDs:  []int64{2},
			groupIDs: []int64{200},
			want:     true,
		},
		{
			name: "custom mode rejects when none match",
			policy: VisibilityPolicy{
				PluginID:       "p1",
				VisibilityMode: VisibilityCustom,
				DomainIDs:      []int64{42},
				DepartmentIDs:  []int64{100},
				GroupIDs:       []int64{200},
			},
			domainID: 1,
			deptIDs:  []int64{2},
			groupIDs: []int64{3},
			want:     false,
		},
		{
			name:     "unknown mode is denied",
			policy:   VisibilityPolicy{PluginID: "p1", VisibilityMode: "unknown"},
			domainID: 1,
			want:     false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := IsPluginVisibleToMailbox(tc.policy, tc.domainID, tc.deptIDs, tc.groupIDs)
			if got != tc.want {
				t.Fatalf("IsPluginVisibleToMailbox() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestPGWorkspaceAccessStoreNilGuards(t *testing.T) {
	ctx := context.Background()
	store := NewPGWorkspaceAccessStore(nil)

	if _, err := store.GetVisibilityPolicy(ctx, "p1"); !errors.Is(err, ErrNilStore) {
		t.Fatalf("expected ErrNilStore, got %v", err)
	}
	if _, err := store.SetVisibilityPolicy(ctx, VisibilityPolicy{PluginID: "p1", VisibilityMode: VisibilityAll}); !errors.Is(err, ErrNilStore) {
		t.Fatalf("expected ErrNilStore, got %v", err)
	}
	if _, err := store.ListMailboxGrants(ctx, 1, 1); !errors.Is(err, ErrNilStore) {
		t.Fatalf("expected ErrNilStore, got %v", err)
	}
	if _, err := store.GrantScopes(ctx, 1, 1, "p1", []string{"mail:read"}); !errors.Is(err, ErrNilStore) {
		t.Fatalf("expected ErrNilStore, got %v", err)
	}
	if err := store.RevokeGrant(ctx, 1, 1, "p1"); !errors.Is(err, ErrNilStore) {
		t.Fatalf("expected ErrNilStore, got %v", err)
	}
	if _, err := store.HasDelegatedScopes(ctx, 1, 1, "p1", []string{"mail:read"}); !errors.Is(err, ErrNilStore) {
		t.Fatalf("expected ErrNilStore, got %v", err)
	}
}

func TestNormalizeHelpers(t *testing.T) {
	ids := normalizeIDSlice([]int64{0, -1, 5, 3, 5, 9})
	if len(ids) != 3 || ids[0] != 5 || ids[1] != 3 || ids[2] != 9 {
		t.Fatalf("unexpected normalized IDs: %v", ids)
	}
	if empty := normalizeIDSlice(nil); empty == nil || len(empty) != 0 {
		t.Fatalf("expected non-nil empty ID slice, got %#v", empty)
	}

	scopes := normalizeScopeSlice([]string{"", " mail:read ", "mail:send", "mail:read"})
	if len(scopes) != 2 || scopes[0] != "mail:read" || scopes[1] != "mail:send" {
		t.Fatalf("unexpected normalized scopes: %v", scopes)
	}
	if empty := normalizeScopeSlice(nil); empty == nil || len(empty) != 0 {
		t.Fatalf("expected non-nil empty scope slice, got %#v", empty)
	}
}
