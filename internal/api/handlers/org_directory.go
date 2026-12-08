package handlers

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
	"github.com/bushixiucai/urmail/internal/services/identity/org"
)

// OrgDirectoryHandler serves organization department, group, and directory
// endpoints for both the admin console and authenticated mailbox users.
type OrgDirectoryHandler struct {
	Service *org.Service
}

// RegisterConsoleRoutes mounts /org/* endpoints onto the console router group.
func (h *OrgDirectoryHandler) RegisterConsoleRoutes(r gin.IRouter, permMiddleware ...gin.HandlerFunc) {
	if r == nil {
		return
	}
	g := r.Group("", permMiddleware...)
	readPerm := middleware.RequirePermission(rbac.PermMailboxesRead, rbac.PermMailboxesWrite)
	writePerm := middleware.RequirePermission(rbac.PermMailboxesWrite)

	g.GET("/org/departments", readPerm, h.ListDepartments)
	g.GET("/org/departments/tree", readPerm, h.GetDepartmentTree)
	g.POST("/org/departments", writePerm, h.CreateDepartment)
	g.PATCH("/org/departments/:id", writePerm, h.UpdateDepartment)
	g.PUT("/org/departments/:id", writePerm, h.UpdateDepartment)
	g.DELETE("/org/departments/:id", writePerm, h.DeleteDepartment)
	g.GET("/org/departments/:id/members", readPerm, h.ListDepartmentMembers)
	g.POST("/org/departments/:id/members", writePerm, h.AssignDepartmentMember)
	g.DELETE("/org/departments/:id/members/:mailbox_id", writePerm, h.RemoveDepartmentMember)

	g.GET("/org/groups", readPerm, h.ListGroups)
	g.POST("/org/groups", writePerm, h.CreateGroup)
	g.PATCH("/org/groups/:id", writePerm, h.UpdateGroup)
	g.PUT("/org/groups/:id", writePerm, h.UpdateGroup)
	g.DELETE("/org/groups/:id", writePerm, h.DeleteGroup)
	g.GET("/org/groups/:id/members", readPerm, h.ListGroupMembers)
	g.POST("/org/groups/:id/members", writePerm, h.AddGroupMember)
	g.DELETE("/org/groups/:id/members/:mailbox_id", writePerm, h.RemoveGroupMember)

	g.GET("/org/directory-settings", readPerm, h.GetDirectorySettings)
	g.PUT("/org/directory-settings", writePerm, h.UpdateDirectorySettings)
}

// RegisterMailboxRoutes mounts /directory/* endpoints onto the mailbox-authenticated router group.
func (h *OrgDirectoryHandler) RegisterMailboxRoutes(r gin.IRouter) {
	if r == nil {
		return
	}
	r.GET("/directory/tree", h.DirectoryTree)
	r.GET("/directory/members", h.DirectoryMembers)
	g := r
	g.GET("/directory/groups", h.DirectoryGroups)
}

func (h *OrgDirectoryHandler) requireService(c *gin.Context) bool {
	if h == nil || h.Service == nil {
		authError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE")
		return false
	}
	return true
}

func writeOrgError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, org.ErrCycleDetected):
		authError(c, http.StatusBadRequest, "ORG_DEPARTMENT_CYCLE")
	case errors.Is(err, org.ErrInvalidAlias):
		authError(c, http.StatusBadRequest, "ORG_INVALID_ALIAS")
	case errors.Is(err, org.ErrInvalidPolicy):
		authError(c, http.StatusBadRequest, "ORG_INVALID_POLICY")
	case errors.Is(err, org.ErrInvalidInput):
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
	case errors.Is(err, org.ErrNotFound):
		authError(c, http.StatusNotFound, "NOT_FOUND")
	case errors.Is(err, org.ErrConflict):
		authError(c, http.StatusConflict, "CONFLICT")
	default:
		authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
	}
}

func parsePositiveID(c *gin.Context, param string) (int64, bool) {
	id, err := strconv.ParseInt(c.Param(param), 10, 64)
	if err != nil || id <= 0 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return 0, false
	}
	return id, true
}

// ListDepartments returns all departments for the console.
func (h *OrgDirectoryHandler) ListDepartments(c *gin.Context) {
	if !requireAllDomainsScope(c) {
		return
	}
	if !h.requireService(c) {
		return
	}
	depts, err := h.Service.ListDepartments(c.Request.Context(), org.DefaultTenantID)
	if err != nil {
		writeOrgError(c, err)
		return
	}
	if depts == nil {
		depts = []org.Department{}
	}
	c.JSON(http.StatusOK, gin.H{"departments": depts})
}

// GetDepartmentTree returns the hierarchical department tree for the console.
func (h *OrgDirectoryHandler) GetDepartmentTree(c *gin.Context) {
	if !requireAllDomainsScope(c) {
		return
	}
	if !h.requireService(c) {
		return
	}
	tree, err := h.Service.GetDepartmentTree(c.Request.Context(), org.DefaultTenantID)
	if err != nil {
		writeOrgError(c, err)
		return
	}
	if tree == nil {
		tree = []*org.DepartmentNode{}
	}
	c.JSON(http.StatusOK, gin.H{"tree": tree})
}

// CreateDepartment creates a new department.
func (h *OrgDirectoryHandler) CreateDepartment(c *gin.Context) {
	if !requireAllDomainsScope(c) {
		return
	}
	if !h.requireService(c) {
		return
	}
	var req org.CreateDepartmentInput
	if err := c.ShouldBindJSON(&req); err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	dept, err := h.Service.CreateDepartment(c.Request.Context(), req)
	if err != nil {
		writeOrgError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"department": dept})
}

// UpdateDepartment updates an existing department.
func (h *OrgDirectoryHandler) UpdateDepartment(c *gin.Context) {
	if !requireAllDomainsScope(c) {
		return
	}
	if !h.requireService(c) {
		return
	}
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	var req org.UpdateDepartmentInput
	if err := c.ShouldBindJSON(&req); err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	dept, err := h.Service.UpdateDepartment(c.Request.Context(), id, req)
	if err != nil {
		writeOrgError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"department": dept})
}

// DeleteDepartment deletes a department by ID.
func (h *OrgDirectoryHandler) DeleteDepartment(c *gin.Context) {
	if !requireAllDomainsScope(c) {
		return
	}
	if !h.requireService(c) {
		return
	}
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	if err := h.Service.DeleteDepartment(c.Request.Context(), id); err != nil {
		writeOrgError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"deleted": true})
}

// ListDepartmentMembers lists members of a department.
func (h *OrgDirectoryHandler) ListDepartmentMembers(c *gin.Context) {
	if !requireAllDomainsScope(c) {
		return
	}
	if !h.requireService(c) {
		return
	}
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	members, err := h.Service.ListDepartmentMembers(c.Request.Context(), id)
	if err != nil {
		writeOrgError(c, err)
		return
	}
	if members == nil {
		members = []org.DepartmentMember{}
	}
	c.JSON(http.StatusOK, gin.H{"members": members})
}

type assignDepartmentMemberReq struct {
	MailboxID int64  `json:"mailbox_id"`
	IsPrimary *bool  `json:"is_primary"`
	Title     string `json:"title"`
}

// AssignDepartmentMember assigns a mailbox to a department.
func (h *OrgDirectoryHandler) AssignDepartmentMember(c *gin.Context) {
	if !requireAllDomainsScope(c) {
		return
	}
	if !h.requireService(c) {
		return
	}
	deptID, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	var req assignDepartmentMemberReq
	if err := c.ShouldBindJSON(&req); err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	member, err := h.Service.AssignDepartmentMember(c.Request.Context(), org.AssignDepartmentMemberInput{
		DepartmentID: deptID,
		MailboxID:    req.MailboxID,
		IsPrimary:    req.IsPrimary,
		Title:        req.Title,
	})
	if err != nil {
		writeOrgError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"member": member})
}

// RemoveDepartmentMember removes a mailbox from a department.
func (h *OrgDirectoryHandler) RemoveDepartmentMember(c *gin.Context) {
	if !requireAllDomainsScope(c) {
		return
	}
	if !h.requireService(c) {
		return
	}
	deptID, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	mailboxID, ok := parsePositiveID(c, "mailbox_id")
	if !ok {
		return
	}
	if err := h.Service.RemoveDepartmentMember(c.Request.Context(), deptID, mailboxID); err != nil {
		writeOrgError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"deleted": true})
}

// ListGroups lists all organization groups.
func (h *OrgDirectoryHandler) ListGroups(c *gin.Context) {
	if !requireAllDomainsScope(c) {
		return
	}
	if !h.requireService(c) {
		return
	}
	groups, err := h.Service.ListGroups(c.Request.Context(), org.DefaultTenantID)
	if err != nil {
		writeOrgError(c, err)
		return
	}
	if groups == nil {
		groups = []org.Group{}
	}
	c.JSON(http.StatusOK, gin.H{"groups": groups})
}

// CreateGroup creates a new organization group.
func (h *OrgDirectoryHandler) CreateGroup(c *gin.Context) {
	if !requireAllDomainsScope(c) {
		return
	}
	if !h.requireService(c) {
		return
	}
	var req org.CreateGroupInput
	if err := c.ShouldBindJSON(&req); err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	grp, err := h.Service.CreateGroup(c.Request.Context(), req)
	if err != nil {
		writeOrgError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"group": grp})
}

// UpdateGroup updates an existing organization group.
func (h *OrgDirectoryHandler) UpdateGroup(c *gin.Context) {
	if !requireAllDomainsScope(c) {
		return
	}
	if !h.requireService(c) {
		return
	}
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	var req org.UpdateGroupInput
	if err := c.ShouldBindJSON(&req); err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	grp, err := h.Service.UpdateGroup(c.Request.Context(), id, req)
	if err != nil {
		writeOrgError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"group": grp})
}

// DeleteGroup deletes an organization group.
func (h *OrgDirectoryHandler) DeleteGroup(c *gin.Context) {
	if !requireAllDomainsScope(c) {
		return
	}
	if !h.requireService(c) {
		return
	}
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	if err := h.Service.DeleteGroup(c.Request.Context(), id); err != nil {
		writeOrgError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"deleted": true})
}

// ListGroupMembers lists members of an organization group.
func (h *OrgDirectoryHandler) ListGroupMembers(c *gin.Context) {
	if !requireAllDomainsScope(c) {
		return
	}
	if !h.requireService(c) {
		return
	}
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	members, err := h.Service.ListGroupMembers(c.Request.Context(), id)
	if err != nil {
		writeOrgError(c, err)
		return
	}
	if members == nil {
		members = []org.GroupMember{}
	}
	c.JSON(http.StatusOK, gin.H{"members": members})
}

type addGroupMemberReq struct {
	MailboxID int64  `json:"mailbox_id"`
	Role      string `json:"role"`
}

// AddGroupMember adds a mailbox to an organization group.
func (h *OrgDirectoryHandler) AddGroupMember(c *gin.Context) {
	if !requireAllDomainsScope(c) {
		return
	}
	if !h.requireService(c) {
		return
	}
	groupID, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	var req addGroupMemberReq
	if err := c.ShouldBindJSON(&req); err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	member, err := h.Service.AddGroupMember(c.Request.Context(), org.AddGroupMemberInput{
		GroupID:   groupID,
		MailboxID: req.MailboxID,
		Role:      req.Role,
	})
	if err != nil {
		writeOrgError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"member": member})
}

// RemoveGroupMember removes a mailbox from an organization group.
func (h *OrgDirectoryHandler) RemoveGroupMember(c *gin.Context) {
	if !requireAllDomainsScope(c) {
		return
	}
	if !h.requireService(c) {
		return
	}
	groupID, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	mailboxID, ok := parsePositiveID(c, "mailbox_id")
	if !ok {
		return
	}
	if err := h.Service.RemoveGroupMember(c.Request.Context(), groupID, mailboxID); err != nil {
		writeOrgError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"deleted": true})
}

// GetDirectorySettings returns the current directory visibility policy.
func (h *OrgDirectoryHandler) GetDirectorySettings(c *gin.Context) {
	if !requireAllDomainsScope(c) {
		return
	}
	if !h.requireService(c) {
		return
	}
	settings, err := h.Service.GetDirectorySettings(c.Request.Context())
	if err != nil {
		writeOrgError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"settings": settings})
}

type updateDirectorySettingsReq struct {
	VisibilityPolicy string `json:"visibility_policy"`
}

// UpdateDirectorySettings updates the directory visibility policy.
func (h *OrgDirectoryHandler) UpdateDirectorySettings(c *gin.Context) {
	if !requireAllDomainsScope(c) {
		return
	}
	if !h.requireService(c) {
		return
	}
	var req updateDirectorySettingsReq
	if err := c.ShouldBindJSON(&req); err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	settings, err := h.Service.UpdateDirectorySettings(c.Request.Context(), req.VisibilityPolicy)
	if err != nil {
		writeOrgError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"settings": settings})
}

// DirectoryTree returns the organization department tree for an authenticated mailbox user.
func (h *OrgDirectoryHandler) DirectoryTree(c *gin.Context) {
	if !h.requireService(c) {
		return
	}
	session, ok := middleware.GetMailboxSession(c)
	if !ok || session.MailboxID <= 0 {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}
	settings, err := h.Service.GetDirectorySettings(c.Request.Context())
	if err != nil {
		writeOrgError(c, err)
		return
	}
	tree, err := h.Service.GetDepartmentTree(c.Request.Context(), org.DefaultTenantID)
	if err != nil {
		writeOrgError(c, err)
		return
	}
	if settings.VisibilityPolicy != org.VisibilityAll {
		members, err := h.Service.ListVisibleDirectoryMembers(c.Request.Context(), session.MailboxID, nil, nil, "")
		if err != nil {
			writeOrgError(c, err)
			return
		}
		visibleDeptIDs := make(map[int64]struct{})
		deptMemberCounts := make(map[int64]int)
		for _, m := range members {
			for _, dID := range m.DepartmentIDs {
				deptMemberCounts[dID]++
				if settings.VisibilityPolicy == org.VisibilityDepartment {
					if m.MailboxID == session.MailboxID {
						visibleDeptIDs[dID] = struct{}{}
					}
				} else {
					visibleDeptIDs[dID] = struct{}{}
				}
			}
		}
		tree = filterDepartmentTree(tree, visibleDeptIDs, deptMemberCounts)
	}
	if tree == nil {
		tree = []*org.DepartmentNode{}
	}
	c.JSON(http.StatusOK, gin.H{"tree": tree})
}

func filterDepartmentTree(nodes []*org.DepartmentNode, visibleDeptIDs map[int64]struct{}, deptMemberCounts map[int64]int) []*org.DepartmentNode {
	if len(nodes) == 0 {
		return nil
	}
	out := make([]*org.DepartmentNode, 0, len(nodes))
	for _, n := range nodes {
		filteredChildren := filterDepartmentTree(n.Children, visibleDeptIDs, deptMemberCounts)
		_, selfVisible := visibleDeptIDs[n.ID]
		if !selfVisible && len(filteredChildren) == 0 {
			continue
		}
		cp := *n
		cp.Children = filteredChildren
		if deptMemberCounts != nil {
			cp.MemberCount = deptMemberCounts[n.ID]
		}
		out = append(out, &cp)
	}
	return out
}

// DirectoryMembers returns visible directory members for the authenticated mailbox user.
func (h *OrgDirectoryHandler) DirectoryMembers(c *gin.Context) {
	if !h.requireService(c) {
		return
	}
	session, ok := middleware.GetMailboxSession(c)
	if !ok || session.MailboxID <= 0 {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}

	var deptID *int64
	if raw := c.Query("department_id"); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v <= 0 {
			authError(c, http.StatusBadRequest, "INVALID_PARAMS")
			return
		}
		deptID = &v
	}
	var groupID *int64
	if raw := c.Query("group_id"); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v <= 0 {
			authError(c, http.StatusBadRequest, "INVALID_PARAMS")
			return
		}
		groupID = &v
	}
	query := c.Query("q")
	if query == "" {
		query = c.Query("query")
	}

	members, err := h.Service.ListVisibleDirectoryMembers(c.Request.Context(), session.MailboxID, deptID, groupID, query)
	if err != nil {
		writeOrgError(c, err)
		return
	}
	if members == nil {
		members = []org.DirectoryMember{}
	}
	c.JSON(http.StatusOK, gin.H{"members": members})
}

// DirectoryGroups returns organization groups for the authenticated mailbox user.
func (h *OrgDirectoryHandler) DirectoryGroups(c *gin.Context) {
	if !h.requireService(c) {
		return
	}
	session, ok := middleware.GetMailboxSession(c)
	if !ok || session.MailboxID <= 0 {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}
	settings, err := h.Service.GetDirectorySettings(c.Request.Context())
	if err != nil {
		writeOrgError(c, err)
		return
	}
	groups, err := h.Service.ListGroups(c.Request.Context(), org.DefaultTenantID)
	if err != nil {
		writeOrgError(c, err)
		return
	}
	if settings.VisibilityPolicy != org.VisibilityAll {
		members, err := h.Service.ListVisibleDirectoryMembers(c.Request.Context(), session.MailboxID, nil, nil, "")
		if err != nil {
			writeOrgError(c, err)
			return
		}
		visibleMailboxIDs := make(map[int64]struct{}, len(members))
		var viewerDomainID int64
		for _, m := range members {
			visibleMailboxIDs[m.MailboxID] = struct{}{}
			if m.MailboxID == session.MailboxID {
				viewerDomainID = m.DomainID
			}
		}
		filtered := make([]org.Group, 0, len(groups))
		for _, g := range groups {
			if settings.VisibilityPolicy == org.VisibilityDomain && g.DomainID != nil {
				if viewerDomainID > 0 && *g.DomainID == viewerDomainID {
					filtered = append(filtered, g)
				}
				continue
			}
			gm, err := h.Service.ListGroupMembers(c.Request.Context(), g.ID)
			if err != nil {
				writeOrgError(c, err)
				return
			}
			for _, m := range gm {
				if _, ok := visibleMailboxIDs[m.MailboxID]; ok {
					filtered = append(filtered, g)
					break
				}
			}
		}
		groups = filtered
	}
	if groups == nil {
		groups = []org.Group{}
	}
	c.JSON(http.StatusOK, gin.H{"groups": groups})
}
