package org

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"
)

// Service implements business logic for organization departments, groups,
// and directory visibility.
type Service struct {
	store Store
	now   func() time.Time
}

// NewService creates a new org Service backed by store.
func NewService(store Store) (*Service, error) {
	if store == nil {
		return nil, ErrNilStore
	}
	return &Service{
		store: store,
		now:   func() time.Time { return time.Now().UTC() },
	}, nil
}

// ListDepartments returns all departments for the tenant ordered by sort_order and id.
func (s *Service) ListDepartments(ctx context.Context, tenantID int64) ([]Department, error) {
	if tenantID <= 0 {
		tenantID = DefaultTenantID
	}
	depts, err := s.store.ListDepartments(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	sort.Slice(depts, func(i, j int) bool {
		if depts[i].SortOrder != depts[j].SortOrder {
			return depts[i].SortOrder < depts[j].SortOrder
		}
		return depts[i].ID < depts[j].ID
	})
	return depts, nil
}

// GetDepartmentTree returns the hierarchical department tree with member counts.
func (s *Service) GetDepartmentTree(ctx context.Context, tenantID int64) ([]*DepartmentNode, error) {
	if tenantID <= 0 {
		tenantID = DefaultTenantID
	}
	depts, err := s.ListDepartments(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	counts, err := s.store.CountDepartmentMembers(ctx, tenantID)
	if err != nil {
		return nil, err
	}

	nodes := make(map[int64]*DepartmentNode, len(depts))
	for _, d := range depts {
		nodes[d.ID] = &DepartmentNode{
			Department:  d,
			MemberCount: counts[d.ID],
		}
	}

	var roots []*DepartmentNode
	for _, d := range depts {
		node := nodes[d.ID]
		if d.ParentID != nil {
			if parent, ok := nodes[*d.ParentID]; ok {
				parent.Children = append(parent.Children, node)
				continue
			}
		}
		roots = append(roots, node)
	}
	return roots, nil
}

// GetDepartment fetches a single department by ID.
func (s *Service) GetDepartment(ctx context.Context, id int64) (*Department, error) {
	if id <= 0 {
		return nil, ErrInvalidInput
	}
	return s.store.GetDepartment(ctx, id)
}

// CreateDepartment validates and creates a new department.
func (s *Service) CreateDepartment(ctx context.Context, input CreateDepartmentInput) (*Department, error) {
	tenantID := input.TenantID
	if tenantID <= 0 {
		tenantID = DefaultTenantID
	}
	name := strings.TrimSpace(input.Name)
	if name == "" || strings.ContainsAny(name, "\r\n\x00") {
		return nil, fmt.Errorf("%w: department name is required", ErrInvalidInput)
	}
	slug := normalizeSlug(input.Slug)
	if slug == "" {
		slug = normalizeSlug(name)
	}
	if slug == "" {
		return nil, fmt.Errorf("%w: department slug is required", ErrInvalidInput)
	}
	if input.ParentID != nil {
		if *input.ParentID <= 0 {
			return nil, fmt.Errorf("%w: invalid parent_id", ErrInvalidInput)
		}
		if _, err := s.store.GetDepartment(ctx, *input.ParentID); err != nil {
			return nil, err
		}
	}
	if input.ManagerMailboxID != nil && *input.ManagerMailboxID <= 0 {
		return nil, fmt.Errorf("%w: invalid manager_mailbox_id", ErrInvalidInput)
	}

	now := s.now()
	dept := &Department{
		TenantID:         tenantID,
		ParentID:         input.ParentID,
		Name:             name,
		Slug:             slug,
		SortOrder:        input.SortOrder,
		ManagerMailboxID: input.ManagerMailboxID,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	return s.store.CreateDepartment(ctx, dept)
}

// UpdateDepartment updates a department, enforcing parent_id cycle prevention.
func (s *Service) UpdateDepartment(ctx context.Context, id int64, input UpdateDepartmentInput) (*Department, error) {
	if id <= 0 {
		return nil, ErrInvalidInput
	}
	existing, err := s.store.GetDepartment(ctx, id)
	if err != nil {
		return nil, err
	}

	updated := *existing
	if input.Name != nil {
		name := strings.TrimSpace(*input.Name)
		if name == "" || strings.ContainsAny(name, "\r\n\x00") {
			return nil, fmt.Errorf("%w: department name cannot be empty", ErrInvalidInput)
		}
		updated.Name = name
	}
	if input.Slug != nil {
		slug := normalizeSlug(*input.Slug)
		if slug == "" {
			return nil, fmt.Errorf("%w: department slug cannot be empty", ErrInvalidInput)
		}
		updated.Slug = slug
	}
	if input.SortOrder != nil {
		updated.SortOrder = *input.SortOrder
	}
	if input.ClearManager {
		updated.ManagerMailboxID = nil
	} else if input.ManagerMailboxID != nil {
		if *input.ManagerMailboxID <= 0 {
			return nil, fmt.Errorf("%w: invalid manager_mailbox_id", ErrInvalidInput)
		}
		val := *input.ManagerMailboxID
		updated.ManagerMailboxID = &val
	}

	if input.ClearParent {
		updated.ParentID = nil
	} else if input.ParentID != nil {
		targetParentID := *input.ParentID
		if targetParentID <= 0 {
			return nil, fmt.Errorf("%w: invalid parent_id", ErrInvalidInput)
		}
		if err := s.detectDepartmentCycle(ctx, existing.TenantID, id, targetParentID); err != nil {
			return nil, err
		}
		updated.ParentID = &targetParentID
	}

	updated.UpdatedAt = s.now()
	return s.store.UpdateDepartment(ctx, &updated)
}

func (s *Service) detectDepartmentCycle(ctx context.Context, tenantID, deptID, parentID int64) error {
	if deptID == parentID {
		return ErrCycleDetected
	}
	all, err := s.store.ListDepartments(ctx, tenantID)
	if err != nil {
		return err
	}
	byID := make(map[int64]Department, len(all))
	for _, d := range all {
		byID[d.ID] = d
	}
	if _, ok := byID[parentID]; !ok {
		return fmt.Errorf("%w: parent department %d", ErrNotFound, parentID)
	}

	visited := map[int64]bool{deptID: true}
	curr := parentID
	for {
		if visited[curr] {
			return ErrCycleDetected
		}
		visited[curr] = true
		d, ok := byID[curr]
		if !ok || d.ParentID == nil {
			break
		}
		curr = *d.ParentID
	}
	return nil
}

// DeleteDepartment removes a department by ID.
func (s *Service) DeleteDepartment(ctx context.Context, id int64) error {
	if id <= 0 {
		return ErrInvalidInput
	}
	return s.store.DeleteDepartment(ctx, id)
}

// ListDepartmentMembers lists all members assigned to a department.
func (s *Service) ListDepartmentMembers(ctx context.Context, departmentID int64) ([]DepartmentMember, error) {
	if departmentID <= 0 {
		return nil, ErrInvalidInput
	}
	if _, err := s.store.GetDepartment(ctx, departmentID); err != nil {
		return nil, err
	}
	return s.store.ListDepartmentMembers(ctx, departmentID)
}

// AssignDepartmentMember assigns or updates a mailbox's membership in a department.
func (s *Service) AssignDepartmentMember(ctx context.Context, input AssignDepartmentMemberInput) (*DepartmentMember, error) {
	if input.DepartmentID <= 0 || input.MailboxID <= 0 {
		return nil, ErrInvalidInput
	}
	if _, err := s.store.GetDepartment(ctx, input.DepartmentID); err != nil {
		return nil, err
	}
	title := strings.TrimSpace(input.Title)
	if strings.ContainsAny(title, "\r\n\x00") {
		return nil, fmt.Errorf("%w: invalid member title", ErrInvalidInput)
	}
	isPrimary := true
	if input.IsPrimary != nil {
		isPrimary = *input.IsPrimary
	}
	member := &DepartmentMember{
		DepartmentID: input.DepartmentID,
		MailboxID:    input.MailboxID,
		IsPrimary:    isPrimary,
		Title:        title,
		CreatedAt:    s.now(),
	}
	return s.store.UpsertDepartmentMember(ctx, member)
}

// RemoveDepartmentMember removes a mailbox from a department.
func (s *Service) RemoveDepartmentMember(ctx context.Context, departmentID, mailboxID int64) error {
	if departmentID <= 0 || mailboxID <= 0 {
		return ErrInvalidInput
	}
	return s.store.DeleteDepartmentMember(ctx, departmentID, mailboxID)
}

// ListGroups returns all groups for the tenant.
func (s *Service) ListGroups(ctx context.Context, tenantID int64) ([]Group, error) {
	if tenantID <= 0 {
		tenantID = DefaultTenantID
	}
	return s.store.ListGroups(ctx, tenantID)
}

// GetGroup fetches a single group by ID.
func (s *Service) GetGroup(ctx context.Context, id int64) (*Group, error) {
	if id <= 0 {
		return nil, ErrInvalidInput
	}
	return s.store.GetGroup(ctx, id)
}

// CreateGroup validates and creates a new group.
func (s *Service) CreateGroup(ctx context.Context, input CreateGroupInput) (*Group, error) {
	tenantID := input.TenantID
	if tenantID <= 0 {
		tenantID = DefaultTenantID
	}
	name := strings.TrimSpace(input.Name)
	if name == "" || strings.ContainsAny(name, "\r\n\x00") {
		return nil, fmt.Errorf("%w: group name is required", ErrInvalidInput)
	}
	slug := normalizeSlug(input.Slug)
	if slug == "" {
		slug = normalizeSlug(name)
	}
	if slug == "" {
		return nil, fmt.Errorf("%w: group slug is required", ErrInvalidInput)
	}
	aliasEmail, err := normalizeAndValidateAlias(input.AliasEmail)
	if err != nil {
		return nil, err
	}
	if input.SyncAlias && aliasEmail == nil {
		return nil, fmt.Errorf("%w: alias_email is required when sync_alias is enabled", ErrInvalidAlias)
	}
	if input.DomainID != nil && *input.DomainID <= 0 {
		return nil, fmt.Errorf("%w: invalid domain_id", ErrInvalidInput)
	}

	now := s.now()
	grp := &Group{
		TenantID:    tenantID,
		Name:        name,
		Slug:        slug,
		Description: strings.TrimSpace(input.Description),
		AliasEmail:  aliasEmail,
		DomainID:    input.DomainID,
		SyncAlias:   input.SyncAlias,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	return s.store.CreateGroup(ctx, grp)
}

// UpdateGroup validates and updates an existing group.
func (s *Service) UpdateGroup(ctx context.Context, id int64, input UpdateGroupInput) (*Group, error) {
	if id <= 0 {
		return nil, ErrInvalidInput
	}
	existing, err := s.store.GetGroup(ctx, id)
	if err != nil {
		return nil, err
	}

	updated := *existing
	if input.Name != nil {
		name := strings.TrimSpace(*input.Name)
		if name == "" || strings.ContainsAny(name, "\r\n\x00") {
			return nil, fmt.Errorf("%w: group name cannot be empty", ErrInvalidInput)
		}
		updated.Name = name
	}
	if input.Slug != nil {
		slug := normalizeSlug(*input.Slug)
		if slug == "" {
			return nil, fmt.Errorf("%w: group slug cannot be empty", ErrInvalidInput)
		}
		updated.Slug = slug
	}
	if input.Description != nil {
		updated.Description = strings.TrimSpace(*input.Description)
	}
	if input.ClearAlias {
		updated.AliasEmail = nil
	} else if input.AliasEmail != nil {
		alias, err := normalizeAndValidateAlias(input.AliasEmail)
		if err != nil {
			return nil, err
		}
		updated.AliasEmail = alias
	}
	if input.ClearDomain {
		updated.DomainID = nil
	} else if input.DomainID != nil {
		if *input.DomainID <= 0 {
			return nil, fmt.Errorf("%w: invalid domain_id", ErrInvalidInput)
		}
		dom := *input.DomainID
		updated.DomainID = &dom
	}
	if input.SyncAlias != nil {
		updated.SyncAlias = *input.SyncAlias
	}
	if updated.SyncAlias && updated.AliasEmail == nil {
		return nil, fmt.Errorf("%w: alias_email is required when sync_alias is enabled", ErrInvalidAlias)
	}

	updated.UpdatedAt = s.now()
	return s.store.UpdateGroup(ctx, &updated)
}

// DeleteGroup removes a group by ID.
func (s *Service) DeleteGroup(ctx context.Context, id int64) error {
	if id <= 0 {
		return ErrInvalidInput
	}
	return s.store.DeleteGroup(ctx, id)
}

// ListGroupMembers lists all members of a group.
func (s *Service) ListGroupMembers(ctx context.Context, groupID int64) ([]GroupMember, error) {
	if groupID <= 0 {
		return nil, ErrInvalidInput
	}
	if _, err := s.store.GetGroup(ctx, groupID); err != nil {
		return nil, err
	}
	return s.store.ListGroupMembers(ctx, groupID)
}

// AddGroupMember adds or updates a mailbox's membership in a group.
func (s *Service) AddGroupMember(ctx context.Context, input AddGroupMemberInput) (*GroupMember, error) {
	if input.GroupID <= 0 || input.MailboxID <= 0 {
		return nil, ErrInvalidInput
	}
	if _, err := s.store.GetGroup(ctx, input.GroupID); err != nil {
		return nil, err
	}
	role := strings.TrimSpace(strings.ToLower(input.Role))
	if role == "" {
		role = GroupRoleMember
	}
	if role != GroupRoleMember && role != GroupRoleOwner {
		return nil, fmt.Errorf("%w: role must be member or owner", ErrInvalidInput)
	}
	member := &GroupMember{
		GroupID:   input.GroupID,
		MailboxID: input.MailboxID,
		Role:      role,
		CreatedAt: s.now(),
	}
	return s.store.UpsertGroupMember(ctx, member)
}

// RemoveGroupMember removes a mailbox from a group.
func (s *Service) RemoveGroupMember(ctx context.Context, groupID, mailboxID int64) error {
	if groupID <= 0 || mailboxID <= 0 {
		return ErrInvalidInput
	}
	return s.store.DeleteGroupMember(ctx, groupID, mailboxID)
}

// GetDirectorySettings returns the current directory visibility policy.
func (s *Service) GetDirectorySettings(ctx context.Context) (*DirectorySettings, error) {
	return s.store.GetDirectorySettings(ctx)
}

// UpdateDirectorySettings updates the directory visibility policy.
func (s *Service) UpdateDirectorySettings(ctx context.Context, policy string) (*DirectorySettings, error) {
	p := strings.TrimSpace(strings.ToLower(policy))
	switch p {
	case VisibilityAll, VisibilityDomain, VisibilityDepartment:
	default:
		return nil, fmt.Errorf("%w: %q", ErrInvalidPolicy, policy)
	}
	return s.store.UpdateDirectorySettings(ctx, p, s.now())
}

// ListVisibleDirectoryMembers returns active directory members visible to viewerMailboxID
// according to the configured visibility_policy and optional filters.
func (s *Service) ListVisibleDirectoryMembers(
	ctx context.Context,
	viewerMailboxID int64,
	departmentID, groupID *int64,
	query string,
) ([]DirectoryMember, error) {
	if viewerMailboxID <= 0 {
		return nil, ErrInvalidInput
	}
	settings, err := s.store.GetDirectorySettings(ctx)
	if err != nil {
		return nil, err
	}
	viewer, err := s.store.GetMailboxSummary(ctx, viewerMailboxID)
	if err != nil {
		return nil, err
	}
	candidates, err := s.store.ListActiveDirectoryMembers(ctx, DefaultTenantID, departmentID, groupID, strings.TrimSpace(query))
	if err != nil {
		return nil, err
	}

	switch settings.VisibilityPolicy {
	case VisibilityAll:
		return candidates, nil
	case VisibilityDomain:
		filtered := make([]DirectoryMember, 0, len(candidates))
		for _, m := range candidates {
			if m.DomainID == viewer.DomainID {
				filtered = append(filtered, m)
			}
		}
		return filtered, nil
	case VisibilityDepartment:
		viewerDepts := make(map[int64]struct{}, len(viewer.DepartmentIDs))
		for _, dID := range viewer.DepartmentIDs {
			viewerDepts[dID] = struct{}{}
		}
		filtered := make([]DirectoryMember, 0, len(candidates))
		for _, m := range candidates {
			if sharesDepartment(viewerDepts, m.DepartmentIDs) {
				filtered = append(filtered, m)
			}
		}
		return filtered, nil
	default:
		return nil, fmt.Errorf("%w: %q", ErrInvalidPolicy, settings.VisibilityPolicy)
	}
}

func sharesDepartment(viewerDepts map[int64]struct{}, memberDepts []int64) bool {
	if len(viewerDepts) == 0 || len(memberDepts) == 0 {
		return false
	}
	for _, dID := range memberDepts {
		if _, ok := viewerDepts[dID]; ok {
			return true
		}
	}
	return false
}

func normalizeAndValidateAlias(raw *string) (*string, error) {
	if raw == nil {
		return nil, nil //nolint:nilnil // nil means no alias configured
	}
	val := strings.TrimSpace(strings.ToLower(*raw))
	if val == "" {
		return nil, nil //nolint:nilnil // empty string clears alias
	}
	if strings.ContainsAny(val, " \t\r\n\x00,") {
		return nil, ErrInvalidAlias
	}
	parts := strings.Split(val, "@")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" || !strings.Contains(parts[1], ".") {
		return nil, ErrInvalidAlias
	}
	return &val, nil
}

func normalizeSlug(raw string) string {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" {
		return ""
	}
	var b strings.Builder
	lastDash := false
	for _, r := range s {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			lastDash = false
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
			lastDash = false
		case !lastDash && b.Len() > 0:
			b.WriteByte('-')
			lastDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}
