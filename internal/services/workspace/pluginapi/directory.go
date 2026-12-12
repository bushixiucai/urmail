package pluginapi

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/bushixiucai/urmail/internal/services/identity/org"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

type directoryListIn struct {
	DepartmentID *int64 `json:"department_id"`
	GroupID      *int64 `json:"group_id"`
	Query        string `json:"q"`
	Cursor       int64  `json:"cursor"`
	Limit        int    `json:"limit"`
}

type directoryGetIn struct {
	PersonMailboxID int64 `json:"person_mailbox_id"`
}

func init() {
	register(&OpDef{Name: "directory.people.list", Resource: plugin.WorkspaceResourceDirectory, Scope: "workspace.directory:read", ReadOnly: true, exec: execDirectoryList})
	register(&OpDef{Name: "directory.people.get", Resource: plugin.WorkspaceResourceDirectory, Scope: "workspace.directory:read", ReadOnly: true, exec: execDirectoryGet})
}

// visiblePeople 返回主体可见的目录成员。
//   - 成员委托 / 应用发起：与 UI 完全相同的 ListVisibleDirectoryMembers（按组织的可见性策略）。
//   - 应用服务主体：全部活跃成员 ∩ 批准范围 ∩ 应用安装域名范围。
func (a *API) visiblePeople(ctx context.Context, s *subject, dept, group *int64, query string) ([]org.DirectoryMember, error) {
	if s.caller.Kind != PrincipalAppService {
		if a.d.Org == nil || s.caller.TenantID != org.DefaultTenantID {
			return nil, ErrUnavailable
		}
		return a.d.Org.ListVisibleDirectoryMembers(ctx, s.viewer, dept, group, query)
	}
	if a.d.OrgStore == nil {
		return nil, ErrUnavailable
	}
	all, err := a.d.OrgStore.ListActiveDirectoryMembers(ctx, s.caller.TenantID, dept, group, strings.TrimSpace(query))
	if err != nil {
		return nil, err
	}
	var groupMembers map[int64]struct{}
	if s.grant.RangeKind == RangeGroups {
		groupMembers = map[int64]struct{}{}
		for _, gid := range s.grant.GroupIDs {
			members, err := a.d.OrgStore.ListGroupMembers(ctx, gid)
			if err != nil {
				return nil, err
			}
			for _, m := range members {
				groupMembers[m.MailboxID] = struct{}{}
			}
		}
	}
	out := make([]org.DirectoryMember, 0, len(all))
	for _, m := range all {
		if !s.domainAllowedByInstall(m.DomainID) {
			continue
		}
		in := false
		switch s.grant.RangeKind {
		case RangeAll:
			in = true
		case RangeDomains:
			in = slices.Contains(s.grant.DomainIDs, m.DomainID)
		case RangeDepartments:
			for _, d := range m.DepartmentIDs {
				if slices.Contains(s.grant.DepartmentIDs, d) {
					in = true
					break
				}
			}
		case RangeGroups:
			_, in = groupMembers[m.MailboxID]
		}
		if in {
			out = append(out, m)
		}
	}
	return out, nil
}

func execDirectoryList(ctx context.Context, a *API, s *subject, raw json.RawMessage) (any, resourceRef, error) {
	var in directoryListIn
	if err := decodePayload(raw, &in); err != nil {
		return nil, resourceRef{}, err
	}
	limit, err := a.pageSize(in.Limit)
	if err != nil || in.Cursor < 0 || len([]rune(in.Query)) > maxContactQuery {
		return nil, resourceRef{}, ErrInvalidParams
	}
	people, err := a.visiblePeople(ctx, s, in.DepartmentID, in.GroupID, in.Query)
	if err != nil {
		return nil, resourceRef{}, err
	}
	page, next := pageOf(people, func(m org.DirectoryMember) int64 { return m.MailboxID }, in.Cursor, limit)
	if page == nil {
		page = []org.DirectoryMember{}
	}
	return map[string]any{"items": page, "next_cursor": next}, resourceRef{}, nil
}

func execDirectoryGet(ctx context.Context, a *API, s *subject, raw json.RawMessage) (any, resourceRef, error) {
	var in directoryGetIn
	if err := decodePayload(raw, &in); err != nil {
		return nil, resourceRef{}, err
	}
	if in.PersonMailboxID <= 0 {
		return nil, resourceRef{}, ErrInvalidParams
	}
	people, err := a.visiblePeople(ctx, s, nil, nil, "")
	if err != nil {
		return nil, resourceRef{}, err
	}
	for _, m := range people {
		if m.MailboxID == in.PersonMailboxID {
			return m, resourceRef{}, nil
		}
	}
	// 不区分「不存在」与「不可见」，避免通过该接口探测成员。
	return nil, resourceRef{}, ErrNotFound
}
