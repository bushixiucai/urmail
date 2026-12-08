package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/services/identity/org"
	"github.com/bushixiucai/urmail/internal/webmail"
)

func TestOrgDirectoryTree_VisibilityDepartmentAndMemberCount(t *testing.T) {
	gin.SetMode(gin.TestMode)
	st := newStubOrgStore()
	st.settings.VisibilityPolicy = org.VisibilityDepartment
	st.depts[1] = org.Department{ID: 1, TenantID: 1, Name: "Engineering", SortOrder: 1}
	st.depts[2] = org.Department{ID: 2, TenantID: 1, Name: "Finance", SortOrder: 2}
	st.deptMembers[1] = map[int64]org.DepartmentMember{
		1: {DepartmentID: 1, MailboxID: 1},
		2: {DepartmentID: 1, MailboxID: 2},
	}
	st.deptMembers[2] = map[int64]org.DepartmentMember{
		2: {DepartmentID: 2, MailboxID: 2},
		3: {DepartmentID: 2, MailboxID: 3},
	}

	svc, err := org.NewService(st)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	h := &OrgDirectoryHandler{Service: svc}
	r := gin.New()
	r.GET("/directory/tree", func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, webmail.Session{TenantID: 1, MailboxID: 1, Address: "alice@one.test"})
		h.DirectoryTree(c)
	})

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/directory/tree", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}

	var resp struct {
		Tree []*org.DepartmentNode `json:"tree"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(resp.Tree) != 1 || resp.Tree[0].ID != 1 {
		t.Fatalf("expected only viewer's department (1), got %+v", resp.Tree)
	}
	if resp.Tree[0].MemberCount != 2 {
		t.Fatalf("expected visible MemberCount=2 for dept 1, got %d", resp.Tree[0].MemberCount)
	}
}
