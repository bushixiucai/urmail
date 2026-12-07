// Package org implements organization departments, groups, and directory
// visibility management for the urMail workspace platform.
package org

import (
	"context"
	"errors"
	"time"
)

const (
	// DefaultTenantID is the single built-in tenant ID used by the platform.
	DefaultTenantID int64 = 1

	// VisibilityAll allows any active mailbox to see all other active mailboxes.
	VisibilityAll = "all"
	// VisibilityDomain restricts directory visibility to mailboxes on the same domain.
	VisibilityDomain = "domain"
	// VisibilityDepartment restricts directory visibility to mailboxes sharing at least one department.
	VisibilityDepartment = "department"

	// GroupRoleMember is the default role for a group member.
	GroupRoleMember = "member"
	// GroupRoleOwner is the owner role for a group member.
	GroupRoleOwner = "owner"
)

// Sentinel errors returned by the org service and store.
var (
	ErrNilStore      = errors.New("org: store must not be nil")
	ErrInvalidInput  = errors.New("org: invalid input")
	ErrNotFound      = errors.New("org: not found")
	ErrConflict      = errors.New("org: resource already exists")
	ErrCycleDetected = errors.New("org: department parent cycle detected")
	ErrInvalidAlias  = errors.New("org: invalid group alias email")
	ErrInvalidPolicy = errors.New("org: invalid directory visibility policy")
)

// Department represents an organizational unit in identity.departments.
type Department struct {
	ID               int64     `json:"id"`
	TenantID         int64     `json:"tenant_id"`
	ParentID         *int64    `json:"parent_id,omitempty"`
	Name             string    `json:"name"`
	Slug             string    `json:"slug"`
	SortOrder        int32     `json:"sort_order"`
	ManagerMailboxID *int64    `json:"manager_mailbox_id,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

// DepartmentNode represents a department in a hierarchical tree.
type DepartmentNode struct {
	Department
	MemberCount int               `json:"member_count"`
	Children    []*DepartmentNode `json:"children,omitempty"`
}

// DepartmentMember represents a mailbox membership in identity.department_members.
type DepartmentMember struct {
	DepartmentID int64     `json:"department_id"`
	MailboxID    int64     `json:"mailbox_id"`
	Address      string    `json:"address,omitempty"`
	DisplayName  string    `json:"display_name,omitempty"`
	IsPrimary    bool      `json:"is_primary"`
	Title        string    `json:"title"`
	CreatedAt    time.Time `json:"created_at"`
}

// CreateDepartmentInput holds parameters for creating a department.
type CreateDepartmentInput struct {
	TenantID         int64  `json:"tenant_id"`
	ParentID         *int64 `json:"parent_id"`
	Name             string `json:"name"`
	Slug             string `json:"slug"`
	SortOrder        int32  `json:"sort_order"`
	ManagerMailboxID *int64 `json:"manager_mailbox_id"`
}

// UpdateDepartmentInput holds parameters for updating an existing department.
type UpdateDepartmentInput struct {
	ParentID         *int64  `json:"parent_id"`
	ClearParent      bool    `json:"clear_parent"`
	Name             *string `json:"name"`
	Slug             *string `json:"slug"`
	SortOrder        *int32  `json:"sort_order"`
	ManagerMailboxID *int64  `json:"manager_mailbox_id"`
	ClearManager     bool    `json:"clear_manager"`
}

// AssignDepartmentMemberInput holds parameters for assigning a mailbox to a department.
type AssignDepartmentMemberInput struct {
	DepartmentID int64  `json:"department_id"`
	MailboxID    int64  `json:"mailbox_id"`
	IsPrimary    *bool  `json:"is_primary"`
	Title        string `json:"title"`
}

// Group represents an organizational or distribution group in identity.groups.
type Group struct {
	ID          int64     `json:"id"`
	TenantID    int64     `json:"tenant_id"`
	Name        string    `json:"name"`
	Slug        string    `json:"slug"`
	Description string    `json:"description"`
	AliasEmail  *string   `json:"alias_email,omitempty"`
	DomainID    *int64    `json:"domain_id,omitempty"`
	SyncAlias   bool      `json:"sync_alias"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// GroupMember represents a mailbox membership in identity.group_members.
type GroupMember struct {
	GroupID     int64     `json:"group_id"`
	MailboxID   int64     `json:"mailbox_id"`
	Address     string    `json:"address,omitempty"`
	DisplayName string    `json:"display_name,omitempty"`
	Role        string    `json:"role"`
	CreatedAt   time.Time `json:"created_at"`
}

// CreateGroupInput holds parameters for creating a group.
type CreateGroupInput struct {
	TenantID    int64   `json:"tenant_id"`
	Name        string  `json:"name"`
	Slug        string  `json:"slug"`
	Description string  `json:"description"`
	AliasEmail  *string `json:"alias_email"`
	DomainID    *int64  `json:"domain_id"`
	SyncAlias   bool    `json:"sync_alias"`
}

// UpdateGroupInput holds parameters for updating a group.
type UpdateGroupInput struct {
	Name        *string `json:"name"`
	Slug        *string `json:"slug"`
	Description *string `json:"description"`
	AliasEmail  *string `json:"alias_email"`
	ClearAlias  bool    `json:"clear_alias"`
	DomainID    *int64  `json:"domain_id"`
	ClearDomain bool    `json:"clear_domain"`
	SyncAlias   *bool   `json:"sync_alias"`
}

// AddGroupMemberInput holds parameters for adding a mailbox to a group.
type AddGroupMemberInput struct {
	GroupID   int64  `json:"group_id"`
	MailboxID int64  `json:"mailbox_id"`
	Role      string `json:"role"`
}

// DirectorySettings represents the global directory visibility configuration.
type DirectorySettings struct {
	VisibilityPolicy string    `json:"visibility_policy"`
	UpdatedAt        time.Time `json:"updated_at"`
}

// DirectoryMember represents an active mailbox entry visible in the directory.
type DirectoryMember struct {
	MailboxID     int64   `json:"mailbox_id"`
	DomainID      int64   `json:"domain_id"`
	Address       string  `json:"address"`
	Email         string  `json:"email,omitempty"`
	DisplayName   string  `json:"display_name"`
	DepartmentIDs []int64 `json:"department_ids,omitempty"`
	Title         string  `json:"title,omitempty"`
}

// Store defines the persistence contract for the org service.
type Store interface {
	ListDepartments(ctx context.Context, tenantID int64) ([]Department, error)
	GetDepartment(ctx context.Context, id int64) (*Department, error)
	CreateDepartment(ctx context.Context, dept *Department) (*Department, error)
	UpdateDepartment(ctx context.Context, dept *Department) (*Department, error)
	DeleteDepartment(ctx context.Context, id int64) error
	ListDepartmentMembers(ctx context.Context, departmentID int64) ([]DepartmentMember, error)
	UpsertDepartmentMember(ctx context.Context, member *DepartmentMember) (*DepartmentMember, error)
	DeleteDepartmentMember(ctx context.Context, departmentID, mailboxID int64) error
	CountDepartmentMembers(ctx context.Context, tenantID int64) (map[int64]int, error)

	ListGroups(ctx context.Context, tenantID int64) ([]Group, error)
	GetGroup(ctx context.Context, id int64) (*Group, error)
	CreateGroup(ctx context.Context, grp *Group) (*Group, error)
	UpdateGroup(ctx context.Context, grp *Group) (*Group, error)
	DeleteGroup(ctx context.Context, id int64) error
	ListGroupMembers(ctx context.Context, groupID int64) ([]GroupMember, error)
	UpsertGroupMember(ctx context.Context, member *GroupMember) (*GroupMember, error)
	DeleteGroupMember(ctx context.Context, groupID, mailboxID int64) error

	GetDirectorySettings(ctx context.Context) (*DirectorySettings, error)
	UpdateDirectorySettings(ctx context.Context, policy string, updatedAt time.Time) (*DirectorySettings, error)
	GetMailboxSummary(ctx context.Context, mailboxID int64) (*DirectoryMember, error)
	ListActiveDirectoryMembers(ctx context.Context, tenantID int64, departmentID, groupID *int64, query string) ([]DirectoryMember, error)
}
