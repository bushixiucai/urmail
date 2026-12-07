package org

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Compile-time check that PGStore implements Store.
var _ Store = (*PGStore)(nil)

// PGStore implements Store against PostgreSQL identity.* tables.
type PGStore struct {
	pool *pgxpool.Pool
}

// NewPGStore creates a PostgreSQL-backed org Store.
func NewPGStore(pool *pgxpool.Pool) *PGStore {
	return &PGStore{pool: pool}
}

func (s *PGStore) withTenantTx(ctx context.Context, tenantID int64, fn func(tx pgx.Tx) error) error {
	if s == nil || s.pool == nil {
		return errors.New("org: nil pgx pool")
	}
	if tenantID <= 0 {
		tenantID = DefaultTenantID
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `SELECT set_config('urmail.tenant_id', $1, true)`, strconv.FormatInt(tenantID, 10)); err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func mapPGError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			return ErrConflict
		case "23503":
			return ErrInvalidInput
		}
	}
	return err
}

// ListDepartments returns all departments for tenantID.
func (s *PGStore) ListDepartments(ctx context.Context, tenantID int64) ([]Department, error) {
	if s == nil || s.pool == nil {
		return nil, errors.New("org: nil pgx pool")
	}
	if tenantID <= 0 {
		tenantID = DefaultTenantID
	}
	rows, err := s.pool.Query(ctx,
		`SELECT id, tenant_id, parent_id, name, slug, sort_order, manager_mailbox_id, created_at, updated_at
		 FROM identity.departments
		 WHERE tenant_id = $1
		 ORDER BY sort_order ASC, id ASC`,
		tenantID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Department
	for rows.Next() {
		var d Department
		if err := rows.Scan(&d.ID, &d.TenantID, &d.ParentID, &d.Name, &d.Slug, &d.SortOrder, &d.ManagerMailboxID, &d.CreatedAt, &d.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// GetDepartment fetches a department by ID.
func (s *PGStore) GetDepartment(ctx context.Context, id int64) (*Department, error) {
	if s == nil || s.pool == nil {
		return nil, errors.New("org: nil pgx pool")
	}
	var d Department
	err := s.pool.QueryRow(ctx,
		`SELECT id, tenant_id, parent_id, name, slug, sort_order, manager_mailbox_id, created_at, updated_at
		 FROM identity.departments
		 WHERE id = $1`,
		id,
	).Scan(&d.ID, &d.TenantID, &d.ParentID, &d.Name, &d.Slug, &d.SortOrder, &d.ManagerMailboxID, &d.CreatedAt, &d.UpdatedAt)
	if err != nil {
		return nil, mapPGError(err)
	}
	return &d, nil
}

// CreateDepartment inserts a new department row.
func (s *PGStore) CreateDepartment(ctx context.Context, dept *Department) (*Department, error) {
	var out Department
	err := s.withTenantTx(ctx, dept.TenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`INSERT INTO identity.departments (tenant_id, parent_id, name, slug, sort_order, manager_mailbox_id, created_at, updated_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			 RETURNING id, tenant_id, parent_id, name, slug, sort_order, manager_mailbox_id, created_at, updated_at`,
			dept.TenantID, dept.ParentID, dept.Name, dept.Slug, dept.SortOrder, dept.ManagerMailboxID, dept.CreatedAt, dept.UpdatedAt,
		).Scan(&out.ID, &out.TenantID, &out.ParentID, &out.Name, &out.Slug, &out.SortOrder, &out.ManagerMailboxID, &out.CreatedAt, &out.UpdatedAt)
	})
	if err != nil {
		return nil, mapPGError(err)
	}
	return &out, nil
}

// UpdateDepartment updates an existing department row.
func (s *PGStore) UpdateDepartment(ctx context.Context, dept *Department) (*Department, error) {
	var out Department
	err := s.withTenantTx(ctx, dept.TenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`UPDATE identity.departments
			 SET parent_id = $2, name = $3, slug = $4, sort_order = $5, manager_mailbox_id = $6, updated_at = $7
			 WHERE id = $1
			 RETURNING id, tenant_id, parent_id, name, slug, sort_order, manager_mailbox_id, created_at, updated_at`,
			dept.ID, dept.ParentID, dept.Name, dept.Slug, dept.SortOrder, dept.ManagerMailboxID, dept.UpdatedAt,
		).Scan(&out.ID, &out.TenantID, &out.ParentID, &out.Name, &out.Slug, &out.SortOrder, &out.ManagerMailboxID, &out.CreatedAt, &out.UpdatedAt)
	})
	if err != nil {
		return nil, mapPGError(err)
	}
	return &out, nil
}

// DeleteDepartment deletes a department by ID.
func (s *PGStore) DeleteDepartment(ctx context.Context, id int64) error {
	if s == nil || s.pool == nil {
		return errors.New("org: nil pgx pool")
	}
	tag, err := s.pool.Exec(ctx, `DELETE FROM identity.departments WHERE id = $1`, id)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ListDepartmentMembers returns members of departmentID joined with mailbox info.
func (s *PGStore) ListDepartmentMembers(ctx context.Context, departmentID int64) ([]DepartmentMember, error) {
	if s == nil || s.pool == nil {
		return nil, errors.New("org: nil pgx pool")
	}
	rows, err := s.pool.Query(ctx,
		`SELECT dm.department_id, dm.mailbox_id, m.address, COALESCE(m.display_name, ''), dm.is_primary, dm.title, dm.created_at
		 FROM identity.department_members dm
		 JOIN public.mailboxes m ON m.id = dm.mailbox_id
		 WHERE dm.department_id = $1
		 ORDER BY m.address ASC`,
		departmentID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []DepartmentMember
	for rows.Next() {
		var m DepartmentMember
		if err := rows.Scan(&m.DepartmentID, &m.MailboxID, &m.Address, &m.DisplayName, &m.IsPrimary, &m.Title, &m.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// UpsertDepartmentMember inserts or updates a department membership.
func (s *PGStore) UpsertDepartmentMember(ctx context.Context, member *DepartmentMember) (*DepartmentMember, error) {
	var out DepartmentMember
	err := s.withTenantTx(ctx, DefaultTenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`INSERT INTO identity.department_members (department_id, mailbox_id, is_primary, title, created_at)
			 VALUES ($1, $2, $3, $4, $5)
			 ON CONFLICT (department_id, mailbox_id) DO UPDATE
			 SET is_primary = EXCLUDED.is_primary, title = EXCLUDED.title
			 RETURNING department_id, mailbox_id, is_primary, title, created_at`,
			member.DepartmentID, member.MailboxID, member.IsPrimary, member.Title, member.CreatedAt,
		).Scan(&out.DepartmentID, &out.MailboxID, &out.IsPrimary, &out.Title, &out.CreatedAt)
	})
	if err != nil {
		return nil, mapPGError(err)
	}
	return &out, nil
}

// DeleteDepartmentMember removes a mailbox from a department.
func (s *PGStore) DeleteDepartmentMember(ctx context.Context, departmentID, mailboxID int64) error {
	if s == nil || s.pool == nil {
		return errors.New("org: nil pgx pool")
	}
	tag, err := s.pool.Exec(ctx,
		`DELETE FROM identity.department_members WHERE department_id = $1 AND mailbox_id = $2`,
		departmentID, mailboxID,
	)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// CountDepartmentMembers returns active member counts keyed by department ID.
func (s *PGStore) CountDepartmentMembers(ctx context.Context, tenantID int64) (map[int64]int, error) {
	if s == nil || s.pool == nil {
		return nil, errors.New("org: nil pgx pool")
	}
	if tenantID <= 0 {
		tenantID = DefaultTenantID
	}
	rows, err := s.pool.Query(ctx,
		`SELECT dm.department_id, COUNT(*)
		 FROM identity.department_members dm
		 JOIN identity.departments d ON d.id = dm.department_id
		 JOIN public.mailboxes m ON m.id = dm.mailbox_id
		 WHERE d.tenant_id = $1 AND m.status = 'active'
		 GROUP BY dm.department_id`,
		tenantID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	counts := make(map[int64]int)
	for rows.Next() {
		var id int64
		var cnt int
		if err := rows.Scan(&id, &cnt); err != nil {
			return nil, err
		}
		counts[id] = cnt
	}
	return counts, rows.Err()
}

// ListGroups returns all groups for tenantID.
func (s *PGStore) ListGroups(ctx context.Context, tenantID int64) ([]Group, error) {
	if s == nil || s.pool == nil {
		return nil, errors.New("org: nil pgx pool")
	}
	if tenantID <= 0 {
		tenantID = DefaultTenantID
	}
	rows, err := s.pool.Query(ctx,
		`SELECT id, tenant_id, name, slug, description, alias_email, domain_id, sync_alias, created_at, updated_at
		 FROM identity.groups
		 WHERE tenant_id = $1
		 ORDER BY id ASC`,
		tenantID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Group
	for rows.Next() {
		var g Group
		if err := rows.Scan(&g.ID, &g.TenantID, &g.Name, &g.Slug, &g.Description, &g.AliasEmail, &g.DomainID, &g.SyncAlias, &g.CreatedAt, &g.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// GetGroup fetches a group by ID.
func (s *PGStore) GetGroup(ctx context.Context, id int64) (*Group, error) {
	if s == nil || s.pool == nil {
		return nil, errors.New("org: nil pgx pool")
	}
	var g Group
	err := s.pool.QueryRow(ctx,
		`SELECT id, tenant_id, name, slug, description, alias_email, domain_id, sync_alias, created_at, updated_at
		 FROM identity.groups
		 WHERE id = $1`,
		id,
	).Scan(&g.ID, &g.TenantID, &g.Name, &g.Slug, &g.Description, &g.AliasEmail, &g.DomainID, &g.SyncAlias, &g.CreatedAt, &g.UpdatedAt)
	if err != nil {
		return nil, mapPGError(err)
	}
	return &g, nil
}

// CreateGroup inserts a new group row.
func (s *PGStore) CreateGroup(ctx context.Context, grp *Group) (*Group, error) {
	var out Group
	err := s.withTenantTx(ctx, grp.TenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`INSERT INTO identity.groups (tenant_id, name, slug, description, alias_email, domain_id, sync_alias, created_at, updated_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
			 RETURNING id, tenant_id, name, slug, description, alias_email, domain_id, sync_alias, created_at, updated_at`,
			grp.TenantID, grp.Name, grp.Slug, grp.Description, grp.AliasEmail, grp.DomainID, grp.SyncAlias, grp.CreatedAt, grp.UpdatedAt,
		).Scan(&out.ID, &out.TenantID, &out.Name, &out.Slug, &out.Description, &out.AliasEmail, &out.DomainID, &out.SyncAlias, &out.CreatedAt, &out.UpdatedAt)
	})
	if err != nil {
		return nil, mapPGError(err)
	}
	return &out, nil
}

// UpdateGroup updates an existing group row.
func (s *PGStore) UpdateGroup(ctx context.Context, grp *Group) (*Group, error) {
	var out Group
	err := s.withTenantTx(ctx, grp.TenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`UPDATE identity.groups
			 SET name = $2, slug = $3, description = $4, alias_email = $5, domain_id = $6, sync_alias = $7, updated_at = $8
			 WHERE id = $1
			 RETURNING id, tenant_id, name, slug, description, alias_email, domain_id, sync_alias, created_at, updated_at`,
			grp.ID, grp.Name, grp.Slug, grp.Description, grp.AliasEmail, grp.DomainID, grp.SyncAlias, grp.UpdatedAt,
		).Scan(&out.ID, &out.TenantID, &out.Name, &out.Slug, &out.Description, &out.AliasEmail, &out.DomainID, &out.SyncAlias, &out.CreatedAt, &out.UpdatedAt)
	})
	if err != nil {
		return nil, mapPGError(err)
	}
	return &out, nil
}

// DeleteGroup deletes a group by ID.
func (s *PGStore) DeleteGroup(ctx context.Context, id int64) error {
	if s == nil || s.pool == nil {
		return errors.New("org: nil pgx pool")
	}
	tag, err := s.pool.Exec(ctx, `DELETE FROM identity.groups WHERE id = $1`, id)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ListGroupMembers returns members of groupID joined with mailbox info.
func (s *PGStore) ListGroupMembers(ctx context.Context, groupID int64) ([]GroupMember, error) {
	if s == nil || s.pool == nil {
		return nil, errors.New("org: nil pgx pool")
	}
	rows, err := s.pool.Query(ctx,
		`SELECT gm.group_id, gm.mailbox_id, m.address, COALESCE(m.display_name, ''), gm.role, gm.created_at
		 FROM identity.group_members gm
		 JOIN public.mailboxes m ON m.id = gm.mailbox_id
		 WHERE gm.group_id = $1
		 ORDER BY m.address ASC`,
		groupID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []GroupMember
	for rows.Next() {
		var m GroupMember
		if err := rows.Scan(&m.GroupID, &m.MailboxID, &m.Address, &m.DisplayName, &m.Role, &m.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// UpsertGroupMember inserts or updates a group membership.
func (s *PGStore) UpsertGroupMember(ctx context.Context, member *GroupMember) (*GroupMember, error) {
	var out GroupMember
	err := s.withTenantTx(ctx, DefaultTenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`INSERT INTO identity.group_members (group_id, mailbox_id, role, created_at)
			 VALUES ($1, $2, $3, $4)
			 ON CONFLICT (group_id, mailbox_id) DO UPDATE
			 SET role = EXCLUDED.role
			 RETURNING group_id, mailbox_id, role, created_at`,
			member.GroupID, member.MailboxID, member.Role, member.CreatedAt,
		).Scan(&out.GroupID, &out.MailboxID, &out.Role, &out.CreatedAt)
	})
	if err != nil {
		return nil, mapPGError(err)
	}
	return &out, nil
}

// DeleteGroupMember removes a mailbox from a group.
func (s *PGStore) DeleteGroupMember(ctx context.Context, groupID, mailboxID int64) error {
	if s == nil || s.pool == nil {
		return errors.New("org: nil pgx pool")
	}
	tag, err := s.pool.Exec(ctx,
		`DELETE FROM identity.group_members WHERE group_id = $1 AND mailbox_id = $2`,
		groupID, mailboxID,
	)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// GetDirectorySettings returns the singleton directory visibility settings row.
func (s *PGStore) GetDirectorySettings(ctx context.Context) (*DirectorySettings, error) {
	if s == nil || s.pool == nil {
		return nil, errors.New("org: nil pgx pool")
	}
	var out DirectorySettings
	err := s.pool.QueryRow(ctx,
		`SELECT visibility_policy, updated_at FROM identity.directory_settings WHERE id = 1`,
	).Scan(&out.VisibilityPolicy, &out.UpdatedAt)
	if err != nil {
		return nil, mapPGError(err)
	}
	return &out, nil
}

// UpdateDirectorySettings updates the singleton directory visibility settings row.
func (s *PGStore) UpdateDirectorySettings(ctx context.Context, policy string, updatedAt time.Time) (*DirectorySettings, error) {
	var out DirectorySettings
	err := s.withTenantTx(ctx, DefaultTenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`INSERT INTO identity.directory_settings (id, visibility_policy, updated_at)
			 VALUES (1, $1, $2)
			 ON CONFLICT (id) DO UPDATE
			 SET visibility_policy = EXCLUDED.visibility_policy, updated_at = EXCLUDED.updated_at
			 RETURNING visibility_policy, updated_at`,
			policy, updatedAt,
		).Scan(&out.VisibilityPolicy, &out.UpdatedAt)
	})
	if err != nil {
		return nil, mapPGError(err)
	}
	return &out, nil
}

// GetMailboxSummary returns basic mailbox metadata and department memberships for mailboxID.
func (s *PGStore) GetMailboxSummary(ctx context.Context, mailboxID int64) (*DirectoryMember, error) {
	if s == nil || s.pool == nil {
		return nil, errors.New("org: nil pgx pool")
	}
	var m DirectoryMember
	err := s.pool.QueryRow(ctx,
		`SELECT m.id, m.domain_id, m.address, COALESCE(m.display_name, ''),
		        COALESCE((SELECT array_agg(dm.department_id ORDER BY dm.department_id)
		                  FROM identity.department_members dm
		                  WHERE dm.mailbox_id = m.id), ARRAY[]::bigint[])
		 FROM public.mailboxes m
		 WHERE m.id = $1 AND m.status = 'active'`,
		mailboxID,
	).Scan(&m.MailboxID, &m.DomainID, &m.Address, &m.DisplayName, &m.DepartmentIDs)
	if err != nil {
		return nil, mapPGError(err)
	}
	m.Email = m.Address
	return &m, nil
}

// ListActiveDirectoryMembers returns active mailboxes matching optional department, group, and search query.
func (s *PGStore) ListActiveDirectoryMembers(
	ctx context.Context,
	tenantID int64,
	departmentID, groupID *int64,
	query string,
) ([]DirectoryMember, error) {
	if s == nil || s.pool == nil {
		return nil, errors.New("org: nil pgx pool")
	}
	if tenantID <= 0 {
		tenantID = DefaultTenantID
	}
	var deptFilter any
	if departmentID != nil {
		deptFilter = *departmentID
	}
	var groupFilter any
	if groupID != nil {
		groupFilter = *groupID
	}
	rows, err := s.pool.Query(ctx,
		`SELECT m.id, m.domain_id, m.address, COALESCE(m.display_name, ''),
		        COALESCE((SELECT array_agg(dm.department_id ORDER BY dm.department_id)
		                  FROM identity.department_members dm
		                  WHERE dm.mailbox_id = m.id), ARRAY[]::bigint[]),
		        COALESCE((SELECT dm.title
		                  FROM identity.department_members dm
		                  WHERE dm.mailbox_id = m.id
		                  ORDER BY dm.is_primary DESC, dm.department_id ASC
		                  LIMIT 1), '')
		 FROM public.mailboxes m
		 WHERE m.tenant_id = $1
		   AND m.status = 'active'
		   AND ($2::bigint IS NULL OR EXISTS (
		       SELECT 1 FROM identity.department_members dm
		       WHERE dm.mailbox_id = m.id AND dm.department_id = $2
		   ))
		   AND ($3::bigint IS NULL OR EXISTS (
		       SELECT 1 FROM identity.group_members gm
		       WHERE gm.mailbox_id = m.id AND gm.group_id = $3
		   ))
		   AND ($4::text = '' OR m.address ILIKE '%' || $4 || '%' OR COALESCE(m.display_name, '') ILIKE '%' || $4 || '%')
		 ORDER BY m.address ASC`,
		tenantID, deptFilter, groupFilter, query,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []DirectoryMember
	for rows.Next() {
		var m DirectoryMember
		if err := rows.Scan(&m.MailboxID, &m.DomainID, &m.Address, &m.DisplayName, &m.DepartmentIDs, &m.Title); err != nil {
			return nil, err
		}
		m.Email = m.Address
		out = append(out, m)
	}
	return out, rows.Err()
}
