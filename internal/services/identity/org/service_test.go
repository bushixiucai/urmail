package org

import (
	"context"
	"errors"
	"sort"
	"strings"
	"testing"
	"time"
)

type memoryStore struct {
	nextDeptID   int64
	nextGroupID  int64
	depts        map[int64]Department
	deptMembers  map[int64]map[int64]DepartmentMember
	groups       map[int64]Group
	groupMembers map[int64]map[int64]GroupMember
	settings     DirectorySettings
	mailboxes    map[int64]DirectoryMember
}

func newMemoryStore() *memoryStore {
	return &memoryStore{
		nextDeptID:   1,
		nextGroupID:  1,
		depts:        make(map[int64]Department),
		deptMembers:  make(map[int64]map[int64]DepartmentMember),
		groups:       make(map[int64]Group),
		groupMembers: make(map[int64]map[int64]GroupMember),
		settings: DirectorySettings{
			VisibilityPolicy: VisibilityAll,
			UpdatedAt:        time.Now().UTC(),
		},
		mailboxes: make(map[int64]DirectoryMember),
	}
}

func (m *memoryStore) addMailbox(id, domainID int64, address, displayName string) {
	m.mailboxes[id] = DirectoryMember{
		MailboxID:   id,
		DomainID:    domainID,
		Address:     address,
		DisplayName: displayName,
	}
}

func (m *memoryStore) ListDepartments(_ context.Context, tenantID int64) ([]Department, error) {
	var out []Department
	for _, d := range m.depts {
		if d.TenantID == tenantID {
			out = append(out, d)
		}
	}
	return out, nil
}

func (m *memoryStore) GetDepartment(_ context.Context, id int64) (*Department, error) {
	d, ok := m.depts[id]
	if !ok {
		return nil, ErrNotFound
	}
	cp := d
	return &cp, nil
}

func (m *memoryStore) CreateDepartment(_ context.Context, dept *Department) (*Department, error) {
	for _, existing := range m.depts {
		if existing.TenantID == dept.TenantID && existing.Slug == dept.Slug {
			return nil, ErrConflict
		}
	}
	cp := *dept
	cp.ID = m.nextDeptID
	m.nextDeptID++
	m.depts[cp.ID] = cp
	return &cp, nil
}

func (m *memoryStore) UpdateDepartment(_ context.Context, dept *Department) (*Department, error) {
	if _, ok := m.depts[dept.ID]; !ok {
		return nil, ErrNotFound
	}
	for _, existing := range m.depts {
		if existing.ID != dept.ID && existing.TenantID == dept.TenantID && existing.Slug == dept.Slug {
			return nil, ErrConflict
		}
	}
	cp := *dept
	m.depts[cp.ID] = cp
	return &cp, nil
}

func (m *memoryStore) DeleteDepartment(_ context.Context, id int64) error {
	if _, ok := m.depts[id]; !ok {
		return ErrNotFound
	}
	delete(m.depts, id)
	delete(m.deptMembers, id)
	return nil
}

func (m *memoryStore) ListDepartmentMembers(_ context.Context, departmentID int64) ([]DepartmentMember, error) {
	out := make([]DepartmentMember, 0, len(m.deptMembers[departmentID]))
	for _, mem := range m.deptMembers[departmentID] {
		if mb, ok := m.mailboxes[mem.MailboxID]; ok {
			mem.Address = mb.Address
			mem.DisplayName = mb.DisplayName
		}
		out = append(out, mem)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].MailboxID < out[j].MailboxID })
	return out, nil
}

func (m *memoryStore) UpsertDepartmentMember(_ context.Context, member *DepartmentMember) (*DepartmentMember, error) {
	if _, ok := m.mailboxes[member.MailboxID]; !ok {
		return nil, ErrInvalidInput
	}
	if m.deptMembers[member.DepartmentID] == nil {
		m.deptMembers[member.DepartmentID] = make(map[int64]DepartmentMember)
	}
	cp := *member
	m.deptMembers[member.DepartmentID][member.MailboxID] = cp
	return &cp, nil
}

func (m *memoryStore) DeleteDepartmentMember(_ context.Context, departmentID, mailboxID int64) error {
	members := m.deptMembers[departmentID]
	if members == nil {
		return ErrNotFound
	}
	if _, ok := members[mailboxID]; !ok {
		return ErrNotFound
	}
	delete(members, mailboxID)
	return nil
}

func (m *memoryStore) CountDepartmentMembers(_ context.Context, tenantID int64) (map[int64]int, error) {
	counts := make(map[int64]int)
	for deptID, members := range m.deptMembers {
		if d, ok := m.depts[deptID]; ok && d.TenantID == tenantID {
			counts[deptID] = len(members)
		}
	}
	return counts, nil
}

func (m *memoryStore) ListGroups(_ context.Context, tenantID int64) ([]Group, error) {
	var out []Group
	for _, g := range m.groups {
		if g.TenantID == tenantID {
			out = append(out, g)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (m *memoryStore) GetGroup(_ context.Context, id int64) (*Group, error) {
	g, ok := m.groups[id]
	if !ok {
		return nil, ErrNotFound
	}
	cp := g
	return &cp, nil
}

func (m *memoryStore) CreateGroup(_ context.Context, grp *Group) (*Group, error) {
	for _, existing := range m.groups {
		if existing.TenantID == grp.TenantID && existing.Slug == grp.Slug {
			return nil, ErrConflict
		}
		if grp.AliasEmail != nil && existing.AliasEmail != nil && strings.EqualFold(*existing.AliasEmail, *grp.AliasEmail) {
			return nil, ErrConflict
		}
	}
	cp := *grp
	cp.ID = m.nextGroupID
	m.nextGroupID++
	m.groups[cp.ID] = cp
	return &cp, nil
}

func (m *memoryStore) UpdateGroup(_ context.Context, grp *Group) (*Group, error) {
	if _, ok := m.groups[grp.ID]; !ok {
		return nil, ErrNotFound
	}
	for _, existing := range m.groups {
		if existing.ID == grp.ID {
			continue
		}
		if existing.TenantID == grp.TenantID && existing.Slug == grp.Slug {
			return nil, ErrConflict
		}
		if grp.AliasEmail != nil && existing.AliasEmail != nil && strings.EqualFold(*existing.AliasEmail, *grp.AliasEmail) {
			return nil, ErrConflict
		}
	}
	cp := *grp
	m.groups[cp.ID] = cp
	return &cp, nil
}

func (m *memoryStore) DeleteGroup(_ context.Context, id int64) error {
	if _, ok := m.groups[id]; !ok {
		return ErrNotFound
	}
	delete(m.groups, id)
	delete(m.groupMembers, id)
	return nil
}

func (m *memoryStore) ListGroupMembers(_ context.Context, groupID int64) ([]GroupMember, error) {
	out := make([]GroupMember, 0, len(m.groupMembers[groupID]))
	for _, mem := range m.groupMembers[groupID] {
		if mb, ok := m.mailboxes[mem.MailboxID]; ok {
			mem.Address = mb.Address
			mem.DisplayName = mb.DisplayName
		}
		out = append(out, mem)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].MailboxID < out[j].MailboxID })
	return out, nil
}

func (m *memoryStore) UpsertGroupMember(_ context.Context, member *GroupMember) (*GroupMember, error) {
	if _, ok := m.mailboxes[member.MailboxID]; !ok {
		return nil, ErrInvalidInput
	}
	if m.groupMembers[member.GroupID] == nil {
		m.groupMembers[member.GroupID] = make(map[int64]GroupMember)
	}
	cp := *member
	m.groupMembers[member.GroupID][member.MailboxID] = cp
	return &cp, nil
}

func (m *memoryStore) DeleteGroupMember(_ context.Context, groupID, mailboxID int64) error {
	members := m.groupMembers[groupID]
	if members == nil {
		return ErrNotFound
	}
	if _, ok := members[mailboxID]; !ok {
		return ErrNotFound
	}
	delete(members, mailboxID)
	return nil
}

func (m *memoryStore) GetDirectorySettings(_ context.Context) (*DirectorySettings, error) {
	cp := m.settings
	return &cp, nil
}

func (m *memoryStore) UpdateDirectorySettings(_ context.Context, policy string, updatedAt time.Time) (*DirectorySettings, error) {
	m.settings = DirectorySettings{
		VisibilityPolicy: policy,
		UpdatedAt:        updatedAt,
	}
	cp := m.settings
	return &cp, nil
}

func (m *memoryStore) mailboxDeptIDs(mailboxID int64) ([]int64, string) {
	var ids []int64
	var primaryTitle string
	for deptID, members := range m.deptMembers {
		if mem, ok := members[mailboxID]; ok {
			ids = append(ids, deptID)
			if mem.IsPrimary || primaryTitle == "" {
				primaryTitle = mem.Title
			}
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids, primaryTitle
}

func (m *memoryStore) GetMailboxSummary(_ context.Context, mailboxID int64) (*DirectoryMember, error) {
	mb, ok := m.mailboxes[mailboxID]
	if !ok {
		return nil, ErrNotFound
	}
	depts, title := m.mailboxDeptIDs(mailboxID)
	mb.DepartmentIDs = depts
	mb.Title = title
	return &mb, nil
}

func (m *memoryStore) ListActiveDirectoryMembers(_ context.Context, _ int64, departmentID, groupID *int64, query string) ([]DirectoryMember, error) {
	q := strings.ToLower(strings.TrimSpace(query))
	var out []DirectoryMember
	for _, mb := range m.mailboxes {
		if departmentID != nil {
			if _, ok := m.deptMembers[*departmentID][mb.MailboxID]; !ok {
				continue
			}
		}
		if groupID != nil {
			if _, ok := m.groupMembers[*groupID][mb.MailboxID]; !ok {
				continue
			}
		}
		if q != "" && !strings.Contains(strings.ToLower(mb.Address), q) && !strings.Contains(strings.ToLower(mb.DisplayName), q) {
			continue
		}
		depts, title := m.mailboxDeptIDs(mb.MailboxID)
		mb.DepartmentIDs = depts
		mb.Title = title
		out = append(out, mb)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Address < out[j].Address })
	return out, nil
}

func TestDepartmentCyclePreventionAndTree(t *testing.T) {
	ctx := context.Background()
	st := newMemoryStore()
	st.addMailbox(10, 1, "lead@example.com", "Lead")
	svc, err := NewService(st)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	eng, err := svc.CreateDepartment(ctx, CreateDepartmentInput{
		Name:      "Engineering",
		SortOrder: 1,
	})
	if err != nil {
		t.Fatalf("create eng: %v", err)
	}
	platform, err := svc.CreateDepartment(ctx, CreateDepartmentInput{
		Name:      "Platform",
		ParentID:  &eng.ID,
		SortOrder: 2,
	})
	if err != nil {
		t.Fatalf("create platform: %v", err)
	}
	infra, err := svc.CreateDepartment(ctx, CreateDepartmentInput{
		Name:      "Infra",
		ParentID:  &platform.ID,
		SortOrder: 3,
	})
	if err != nil {
		t.Fatalf("create infra: %v", err)
	}

	// Self-parent loop
	if _, err := svc.UpdateDepartment(ctx, eng.ID, UpdateDepartmentInput{ParentID: &eng.ID}); !errors.Is(err, ErrCycleDetected) {
		t.Fatalf("expected ErrCycleDetected on self-parent, got %v", err)
	}

	// 3-node ancestor loop: eng.parent = infra
	if _, err := svc.UpdateDepartment(ctx, eng.ID, UpdateDepartmentInput{ParentID: &infra.ID}); !errors.Is(err, ErrCycleDetected) {
		t.Fatalf("expected ErrCycleDetected on ancestor loop, got %v", err)
	}

	// Assign member & verify tree
	if _, err := svc.AssignDepartmentMember(ctx, AssignDepartmentMemberInput{
		DepartmentID: infra.ID,
		MailboxID:    10,
		Title:        "Staff SRE",
	}); err != nil {
		t.Fatalf("assign member: %v", err)
	}
	tree, err := svc.GetDepartmentTree(ctx, DefaultTenantID)
	if err != nil {
		t.Fatalf("GetDepartmentTree: %v", err)
	}
	if len(tree) != 1 || len(tree[0].Children) != 1 || len(tree[0].Children[0].Children) != 1 {
		t.Fatalf("unexpected tree shape: %+v", tree)
	}
	if tree[0].Children[0].Children[0].MemberCount != 1 {
		t.Fatalf("expected infra member count 1, got %d", tree[0].Children[0].Children[0].MemberCount)
	}

	// Remove member
	if err := svc.RemoveDepartmentMember(ctx, infra.ID, 10); err != nil {
		t.Fatalf("remove member: %v", err)
	}
	members, err := svc.ListDepartmentMembers(ctx, infra.ID)
	if err != nil || len(members) != 0 {
		t.Fatalf("expected 0 members, got %d (err=%v)", len(members), err)
	}
}

func TestGroupAliasValidationAndMembership(t *testing.T) {
	ctx := context.Background()
	st := newMemoryStore()
	st.addMailbox(1, 1, "alice@example.com", "Alice")
	svc, err := NewService(st)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	// Invalid alias email
	badAlias := "not-an-email"
	if _, err := svc.CreateGroup(ctx, CreateGroupInput{
		Name:       "Bad",
		AliasEmail: &badAlias,
	}); !errors.Is(err, ErrInvalidAlias) {
		t.Fatalf("expected ErrInvalidAlias, got %v", err)
	}

	// sync_alias=true without alias_email
	if _, err := svc.CreateGroup(ctx, CreateGroupInput{
		Name:      "NoAliasSync",
		SyncAlias: true,
	}); !errors.Is(err, ErrInvalidAlias) {
		t.Fatalf("expected ErrInvalidAlias when sync_alias=true and alias_email=nil, got %v", err)
	}

	// Valid group
	alias := "Eng@Example.com"
	domID := int64(1)
	grp, err := svc.CreateGroup(ctx, CreateGroupInput{
		Name:       "Engineering All",
		AliasEmail: &alias,
		DomainID:   &domID,
		SyncAlias:  true,
	})
	if err != nil {
		t.Fatalf("create valid group: %v", err)
	}
	if grp.AliasEmail == nil || *grp.AliasEmail != "eng@example.com" {
		t.Fatalf("expected normalized lowercase alias, got %v", grp.AliasEmail)
	}

	// Invalid role rejected
	if _, err := svc.AddGroupMember(ctx, AddGroupMemberInput{
		GroupID:   grp.ID,
		MailboxID: 1,
		Role:      "superboss",
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for invalid role, got %v", err)
	}

	if _, err := svc.AddGroupMember(ctx, AddGroupMemberInput{
		GroupID:   grp.ID,
		MailboxID: 1,
		Role:      GroupRoleOwner,
	}); err != nil {
		t.Fatalf("AddGroupMember: %v", err)
	}
	members, err := svc.ListGroupMembers(ctx, grp.ID)
	if err != nil || len(members) != 1 || members[0].Role != GroupRoleOwner {
		t.Fatalf("unexpected group members: %+v (err=%v)", members, err)
	}
}

func TestDirectoryVisibilityPolicies(t *testing.T) {
	ctx := context.Background()
	st := newMemoryStore()
	// Viewer: Alice (domain 1, dept Eng)
	// Bob: domain 1, dept Eng
	// Carol: domain 1, dept Sales
	// Dave: domain 2, dept Eng
	st.addMailbox(1, 1, "alice@one.test", "Alice")
	st.addMailbox(2, 1, "bob@one.test", "Bob")
	st.addMailbox(3, 1, "carol@one.test", "Carol")
	st.addMailbox(4, 2, "dave@two.test", "Dave")

	svc, err := NewService(st)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	eng, _ := svc.CreateDepartment(ctx, CreateDepartmentInput{Name: "Eng"})
	sales, _ := svc.CreateDepartment(ctx, CreateDepartmentInput{Name: "Sales"})
	_, _ = svc.AssignDepartmentMember(ctx, AssignDepartmentMemberInput{DepartmentID: eng.ID, MailboxID: 1})
	_, _ = svc.AssignDepartmentMember(ctx, AssignDepartmentMemberInput{DepartmentID: eng.ID, MailboxID: 2})
	_, _ = svc.AssignDepartmentMember(ctx, AssignDepartmentMemberInput{DepartmentID: sales.ID, MailboxID: 3})
	_, _ = svc.AssignDepartmentMember(ctx, AssignDepartmentMemberInput{DepartmentID: eng.ID, MailboxID: 4})

	// 1. Policy: all
	allMembers, err := svc.ListVisibleDirectoryMembers(ctx, 1, nil, nil, "")
	if err != nil || len(allMembers) != 4 {
		t.Fatalf("policy=all: expected 4 members, got %d (err=%v)", len(allMembers), err)
	}

	// 2. Policy: domain (only domain 1: Alice, Bob, Carol)
	if _, err := svc.UpdateDirectorySettings(ctx, VisibilityDomain); err != nil {
		t.Fatalf("UpdateDirectorySettings(domain): %v", err)
	}
	domMembers, err := svc.ListVisibleDirectoryMembers(ctx, 1, nil, nil, "")
	if err != nil || len(domMembers) != 3 {
		t.Fatalf("policy=domain: expected 3 members, got %d (err=%v)", len(domMembers), err)
	}
	for _, m := range domMembers {
		if m.DomainID != 1 {
			t.Fatalf("policy=domain leaked member from domain %d", m.DomainID)
		}
	}

	// 3. Policy: department (only dept Eng: Alice, Bob, Dave)
	if _, err := svc.UpdateDirectorySettings(ctx, VisibilityDepartment); err != nil {
		t.Fatalf("UpdateDirectorySettings(department): %v", err)
	}
	deptMembers, err := svc.ListVisibleDirectoryMembers(ctx, 1, nil, nil, "")
	if err != nil || len(deptMembers) != 3 {
		t.Fatalf("policy=department: expected 3 members, got %d (err=%v)", len(deptMembers), err)
	}
	for _, m := range deptMembers {
		if m.MailboxID == 3 {
			t.Fatalf("policy=department leaked Carol from Sales")
		}
	}

	// 4. Invalid policy rejected
	if _, err := svc.UpdateDirectorySettings(ctx, "invalid"); !errors.Is(err, ErrInvalidPolicy) {
		t.Fatalf("expected ErrInvalidPolicy, got %v", err)
	}
}
