package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
	"github.com/bushixiucai/urmail/internal/services/identity/org"
	"github.com/bushixiucai/urmail/internal/webmail"
)

type stubOrgStore struct {
	nextDeptID   int64
	nextGroupID  int64
	depts        map[int64]org.Department
	deptMembers  map[int64]map[int64]org.DepartmentMember
	groups       map[int64]org.Group
	groupMembers map[int64]map[int64]org.GroupMember
	settings     org.DirectorySettings
	mailboxes    map[int64]org.DirectoryMember
}

func newStubOrgStore() *stubOrgStore {
	return &stubOrgStore{
		nextDeptID:   1,
		nextGroupID:  1,
		depts:        make(map[int64]org.Department),
		deptMembers:  make(map[int64]map[int64]org.DepartmentMember),
		groups:       make(map[int64]org.Group),
		groupMembers: make(map[int64]map[int64]org.GroupMember),
		settings: org.DirectorySettings{
			VisibilityPolicy: org.VisibilityAll,
			UpdatedAt:        time.Now().UTC(),
		},
		mailboxes: map[int64]org.DirectoryMember{
			1: {MailboxID: 1, DomainID: 1, Address: "alice@one.test", DisplayName: "Alice"},
			2: {MailboxID: 2, DomainID: 1, Address: "bob@one.test", DisplayName: "Bob"},
			3: {MailboxID: 3, DomainID: 2, Address: "carol@two.test", DisplayName: "Carol"},
		},
	}
}

func (s *stubOrgStore) ListDepartments(_ context.Context, tenantID int64) ([]org.Department, error) {
	var out []org.Department
	for _, d := range s.depts {
		if d.TenantID == tenantID {
			out = append(out, d)
		}
	}
	return out, nil
}

func (s *stubOrgStore) GetDepartment(_ context.Context, id int64) (*org.Department, error) {
	d, ok := s.depts[id]
	if !ok {
		return nil, org.ErrNotFound
	}
	cp := d
	return &cp, nil
}

func (s *stubOrgStore) CreateDepartment(_ context.Context, dept *org.Department) (*org.Department, error) {
	cp := *dept
	cp.ID = s.nextDeptID
	s.nextDeptID++
	s.depts[cp.ID] = cp
	return &cp, nil
}

func (s *stubOrgStore) UpdateDepartment(_ context.Context, dept *org.Department) (*org.Department, error) {
	if _, ok := s.depts[dept.ID]; !ok {
		return nil, org.ErrNotFound
	}
	cp := *dept
	s.depts[cp.ID] = cp
	return &cp, nil
}

func (s *stubOrgStore) DeleteDepartment(_ context.Context, id int64) error {
	if _, ok := s.depts[id]; !ok {
		return org.ErrNotFound
	}
	delete(s.depts, id)
	delete(s.deptMembers, id)
	return nil
}

func (s *stubOrgStore) ListDepartmentMembers(_ context.Context, departmentID int64) ([]org.DepartmentMember, error) {
	out := make([]org.DepartmentMember, 0, len(s.deptMembers[departmentID]))
	for _, m := range s.deptMembers[departmentID] {
		out = append(out, m)
	}
	return out, nil
}

func (s *stubOrgStore) UpsertDepartmentMember(_ context.Context, member *org.DepartmentMember) (*org.DepartmentMember, error) {
	if s.deptMembers[member.DepartmentID] == nil {
		s.deptMembers[member.DepartmentID] = make(map[int64]org.DepartmentMember)
	}
	cp := *member
	s.deptMembers[member.DepartmentID][member.MailboxID] = cp
	return &cp, nil
}

func (s *stubOrgStore) DeleteDepartmentMember(_ context.Context, departmentID, mailboxID int64) error {
	if _, ok := s.deptMembers[departmentID][mailboxID]; !ok {
		return org.ErrNotFound
	}
	delete(s.deptMembers[departmentID], mailboxID)
	return nil
}

func (s *stubOrgStore) CountDepartmentMembers(_ context.Context, _ int64) (map[int64]int, error) {
	counts := make(map[int64]int)
	for id, m := range s.deptMembers {
		counts[id] = len(m)
	}
	return counts, nil
}

func (s *stubOrgStore) ListGroups(_ context.Context, tenantID int64) ([]org.Group, error) {
	var out []org.Group
	for _, g := range s.groups {
		if g.TenantID == tenantID {
			out = append(out, g)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (s *stubOrgStore) GetGroup(_ context.Context, id int64) (*org.Group, error) {
	g, ok := s.groups[id]
	if !ok {
		return nil, org.ErrNotFound
	}
	cp := g
	return &cp, nil
}

func (s *stubOrgStore) CreateGroup(_ context.Context, grp *org.Group) (*org.Group, error) {
	cp := *grp
	cp.ID = s.nextGroupID
	s.nextGroupID++
	s.groups[cp.ID] = cp
	return &cp, nil
}

func (s *stubOrgStore) UpdateGroup(_ context.Context, grp *org.Group) (*org.Group, error) {
	if _, ok := s.groups[grp.ID]; !ok {
		return nil, org.ErrNotFound
	}
	cp := *grp
	s.groups[cp.ID] = cp
	return &cp, nil
}

func (s *stubOrgStore) DeleteGroup(_ context.Context, id int64) error {
	if _, ok := s.groups[id]; !ok {
		return org.ErrNotFound
	}
	delete(s.groups, id)
	delete(s.groupMembers, id)
	return nil
}

func (s *stubOrgStore) ListGroupMembers(_ context.Context, groupID int64) ([]org.GroupMember, error) {
	out := make([]org.GroupMember, 0, len(s.groupMembers[groupID]))
	for _, m := range s.groupMembers[groupID] {
		out = append(out, m)
	}
	return out, nil
}

func (s *stubOrgStore) UpsertGroupMember(_ context.Context, member *org.GroupMember) (*org.GroupMember, error) {
	if s.groupMembers[member.GroupID] == nil {
		s.groupMembers[member.GroupID] = make(map[int64]org.GroupMember)
	}
	cp := *member
	s.groupMembers[member.GroupID][member.MailboxID] = cp
	return &cp, nil
}

func (s *stubOrgStore) DeleteGroupMember(_ context.Context, groupID, mailboxID int64) error {
	if _, ok := s.groupMembers[groupID][mailboxID]; !ok {
		return org.ErrNotFound
	}
	delete(s.groupMembers[groupID], mailboxID)
	return nil
}

func (s *stubOrgStore) GetDirectorySettings(_ context.Context) (*org.DirectorySettings, error) {
	cp := s.settings
	return &cp, nil
}

func (s *stubOrgStore) UpdateDirectorySettings(_ context.Context, policy string, updatedAt time.Time) (*org.DirectorySettings, error) {
	s.settings = org.DirectorySettings{VisibilityPolicy: policy, UpdatedAt: updatedAt}
	cp := s.settings
	return &cp, nil
}

func (s *stubOrgStore) GetMailboxSummary(_ context.Context, mailboxID int64) (*org.DirectoryMember, error) {
	mb, ok := s.mailboxes[mailboxID]
	if !ok {
		return nil, org.ErrNotFound
	}
	for deptID, members := range s.deptMembers {
		if _, ok := members[mailboxID]; ok {
			mb.DepartmentIDs = append(mb.DepartmentIDs, deptID)
		}
	}
	return &mb, nil
}

func (s *stubOrgStore) ListActiveDirectoryMembers(_ context.Context, _ int64, departmentID, groupID *int64, query string) ([]org.DirectoryMember, error) {
	q := strings.ToLower(strings.TrimSpace(query))
	var out []org.DirectoryMember
	for _, mb := range s.mailboxes {
		if departmentID != nil {
			if _, ok := s.deptMembers[*departmentID][mb.MailboxID]; !ok {
				continue
			}
		}
		if groupID != nil {
			if _, ok := s.groupMembers[*groupID][mb.MailboxID]; !ok {
				continue
			}
		}
		if q != "" && !strings.Contains(strings.ToLower(mb.Address), q) && !strings.Contains(strings.ToLower(mb.DisplayName), q) {
			continue
		}
		for deptID, members := range s.deptMembers {
			if _, ok := members[mb.MailboxID]; ok {
				mb.DepartmentIDs = append(mb.DepartmentIDs, deptID)
			}
		}
		out = append(out, mb)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Address < out[j].Address })
	return out, nil
}

func TestOrgDirectoryConsoleAndMailboxRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	st := newStubOrgStore()
	svc, err := org.NewService(st)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	h := &OrgDirectoryHandler{Service: svc}

	// Console router with dynamic perms header for testing RBAC
	r := gin.New()
	console := r.Group("/api/v1/console")
	h.RegisterConsoleRoutes(console, func(c *gin.Context) {
		raw := c.GetHeader("X-Test-Perms")
		var perms []string
		if raw != "" {
			perms = strings.Split(raw, ",")
		}
		c.Set(middleware.ContextUserID, int64(1))
		c.Set(middleware.ContextAdminAccess, &middleware.AdminAccess{
			UserID:      1,
			Permissions: perms,
		})
		c.Next()
	})

	// Mailbox router with optional X-Test-Mailbox-ID header
	mbGroup := r.Group("/api/v1/mailbox")
	mbGroup.Use(func(c *gin.Context) {
		if c.GetHeader("X-Test-Mailbox-ID") == "1" {
			c.Set(middleware.ContextMailboxSession, webmail.Session{
				TenantID:  1,
				MailboxID: 1,
				Address:   "alice@one.test",
			})
		}
		c.Next()
	})
	h.RegisterMailboxRoutes(mbGroup)

	// 1. RBAC enforcement on console routes
	reqDenied := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/console/org/departments", bytes.NewBufferString(`{"name":"Eng"}`))
	reqDenied.Header.Set("X-Test-Perms", rbac.PermMailboxesRead)
	wDenied := httptest.NewRecorder()
	r.ServeHTTP(wDenied, reqDenied)
	if wDenied.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for read-only perm on POST department, got %d", wDenied.Code)
	}

	// 2. Create department with write perm
	reqCreate := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/console/org/departments", bytes.NewBufferString(`{"name":"Engineering"}`))
	reqCreate.Header.Set("X-Test-Perms", rbac.PermMailboxesWrite)
	wCreate := httptest.NewRecorder()
	r.ServeHTTP(wCreate, reqCreate)
	if wCreate.Code != http.StatusCreated {
		t.Fatalf("expected 201 creating department, got %d body=%s", wCreate.Code, wCreate.Body.String())
	}

	// 3. Cycle detection over HTTP
	reqCycle := httptest.NewRequestWithContext(t.Context(), http.MethodPatch, "/api/v1/console/org/departments/1", bytes.NewBufferString(`{"parent_id":1}`))
	reqCycle.Header.Set("X-Test-Perms", rbac.PermMailboxesWrite)
	wCycle := httptest.NewRecorder()
	r.ServeHTTP(wCycle, reqCycle)
	if wCycle.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on self-parent cycle, got %d body=%s", wCycle.Code, wCycle.Body.String())
	}

	// 4. Update directory settings to "domain"
	reqSettings := httptest.NewRequestWithContext(t.Context(), http.MethodPut, "/api/v1/console/org/directory-settings", bytes.NewBufferString(`{"visibility_policy":"domain"}`))
	reqSettings.Header.Set("X-Test-Perms", rbac.PermMailboxesWrite)
	wSettings := httptest.NewRecorder()
	r.ServeHTTP(wSettings, reqSettings)
	if wSettings.Code != http.StatusOK {
		t.Fatalf("expected 200 updating directory settings, got %d body=%s", wSettings.Code, wSettings.Body.String())
	}

	// 5. Mailbox /directory/members requires mailbox session
	reqUnauth := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/mailbox/directory/members", nil)
	wUnauth := httptest.NewRecorder()
	r.ServeHTTP(wUnauth, reqUnauth)
	if wUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without mailbox session, got %d", wUnauth.Code)
	}

	// 6. Mailbox /directory/members enforces domain visibility policy (only domain 1: Alice & Bob)
	reqMembers := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/mailbox/directory/members", nil)
	reqMembers.Header.Set("X-Test-Mailbox-ID", "1")
	wMembers := httptest.NewRecorder()
	r.ServeHTTP(wMembers, reqMembers)
	if wMembers.Code != http.StatusOK {
		t.Fatalf("expected 200 on /directory/members, got %d body=%s", wMembers.Code, wMembers.Body.String())
	}
	var resp struct {
		Members []org.DirectoryMember `json:"members"`
	}
	if err := json.Unmarshal(wMembers.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode members response: %v", err)
	}
	if len(resp.Members) != 2 {
		t.Fatalf("expected 2 domain-visible members, got %d: %+v", len(resp.Members), resp.Members)
	}

	// 7. Mailbox /directory/tree and /directory/groups return 200
	for _, path := range []string{"/api/v1/mailbox/directory/tree", "/api/v1/mailbox/directory/groups"} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
		req.Header.Set("X-Test-Mailbox-ID", "1")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200 on %s, got %d body=%s", path, w.Code, w.Body.String())
		}
	}
}

func TestOrgDirectoryDomainScopeAndVisibilityFiltering(t *testing.T) {
	gin.SetMode(gin.TestMode)
	st := newStubOrgStore()
	svc, err := org.NewService(st)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	h := &OrgDirectoryHandler{Service: svc}

	ctx := t.Context()
	deptOne, _ := svc.CreateDepartment(ctx, org.CreateDepartmentInput{Name: "DomOneEng"})
	deptTwo, _ := svc.CreateDepartment(ctx, org.CreateDepartmentInput{Name: "DomTwoSales"})
	_, _ = svc.AssignDepartmentMember(ctx, org.AssignDepartmentMemberInput{DepartmentID: deptOne.ID, MailboxID: 1})
	_, _ = svc.AssignDepartmentMember(ctx, org.AssignDepartmentMemberInput{DepartmentID: deptTwo.ID, MailboxID: 3})

	dom1 := int64(1)
	dom2 := int64(2)
	grpOne, _ := svc.CreateGroup(ctx, org.CreateGroupInput{Name: "DomOneGroup", DomainID: &dom1})
	grpTwo, _ := svc.CreateGroup(ctx, org.CreateGroupInput{Name: "DomTwoGroup", DomainID: &dom2})
	_, _ = svc.AddGroupMember(ctx, org.AddGroupMemberInput{GroupID: grpOne.ID, MailboxID: 1, Role: "member"})
	_, _ = svc.AddGroupMember(ctx, org.AddGroupMemberInput{GroupID: grpTwo.ID, MailboxID: 3, Role: "member"})

	r := gin.New()
	console := r.Group("/api/v1/console")
	h.RegisterConsoleRoutes(console, func(c *gin.Context) {
		c.Set(middleware.ContextUserID, int64(1))
		c.Set(middleware.ContextAdminAccess, &middleware.AdminAccess{
			UserID:      1,
			Permissions: []string{rbac.PermMailboxesRead, rbac.PermMailboxesWrite},
			DomainScope: c.GetHeader("X-Test-Domain-Scope"),
		})
		c.Next()
	})
	mbGroup := r.Group("/api/v1/mailbox")
	mbGroup.Use(func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, webmail.Session{
			TenantID:  1,
			MailboxID: 1,
			Address:   "alice@one.test",
		})
		c.Next()
	})
	h.RegisterMailboxRoutes(mbGroup)

	// Console read endpoints reject domain_scope=selected with 403.
	for _, path := range []string{
		"/api/v1/console/org/departments",
		"/api/v1/console/org/departments/tree",
		"/api/v1/console/org/departments/1/members",
		"/api/v1/console/org/groups",
		"/api/v1/console/org/groups/1/members",
		"/api/v1/console/org/directory-settings",
	} {
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, path, nil)
		req.Header.Set("X-Test-Domain-Scope", rbac.DomainScopeSelected)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Fatalf("GET %s with selected domain_scope = %d, want 403", path, w.Code)
		}
	}

	// VisibilityDomain filters out DomTwoSales and DomTwoGroup.
	_, _ = svc.UpdateDirectorySettings(ctx, org.VisibilityDomain)
	wTree := httptest.NewRecorder()
	r.ServeHTTP(wTree, httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/mailbox/directory/tree", nil))
	if wTree.Code != http.StatusOK {
		t.Fatalf("GET /directory/tree = %d", wTree.Code)
	}
	var treeResp struct {
		Tree []*org.DepartmentNode `json:"tree"`
	}
	if err := json.Unmarshal(wTree.Body.Bytes(), &treeResp); err != nil {
		t.Fatal(err)
	}
	if len(treeResp.Tree) != 1 || treeResp.Tree[0].ID != deptOne.ID {
		t.Fatalf("expected only deptOne in domain-scoped tree, got %+v", treeResp.Tree)
	}

	wGroups := httptest.NewRecorder()
	r.ServeHTTP(wGroups, httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/mailbox/directory/groups", nil))
	if wGroups.Code != http.StatusOK {
		t.Fatalf("GET /directory/groups = %d", wGroups.Code)
	}
	var grpResp struct {
		Groups []org.Group `json:"groups"`
	}
	if err := json.Unmarshal(wGroups.Body.Bytes(), &grpResp); err != nil {
		t.Fatal(err)
	}
	if len(grpResp.Groups) != 1 || grpResp.Groups[0].ID != grpOne.ID {
		t.Fatalf("expected only grpOne in domain-scoped groups, got %+v", grpResp.Groups)
	}

	// VisibilityDepartment filters tree & groups to viewer's department.
	_, _ = svc.UpdateDirectorySettings(ctx, org.VisibilityDepartment)
	wTreeDept := httptest.NewRecorder()
	r.ServeHTTP(wTreeDept, httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/mailbox/directory/tree", nil))
	if err := json.Unmarshal(wTreeDept.Body.Bytes(), &treeResp); err != nil {
		t.Fatal(err)
	}
	if len(treeResp.Tree) != 1 || treeResp.Tree[0].ID != deptOne.ID {
		t.Fatalf("expected only deptOne in department-scoped tree, got %+v", treeResp.Tree)
	}
	wGroupsDept := httptest.NewRecorder()
	r.ServeHTTP(wGroupsDept, httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/mailbox/directory/groups", nil))
	if err := json.Unmarshal(wGroupsDept.Body.Bytes(), &grpResp); err != nil {
		t.Fatal(err)
	}
	if len(grpResp.Groups) != 1 || grpResp.Groups[0].ID != grpOne.ID {
		t.Fatalf("expected only grpOne in department-scoped groups, got %+v", grpResp.Groups)
	}
}
