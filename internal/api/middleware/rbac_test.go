package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/domain/rbac"
)

type stubAdminStore struct {
	access   *AdminAccess
	tenantID int64
}

func (s *stubAdminStore) LoadAdminAccess(_ context.Context, _ int64) (*AdminAccess, error) {
	return s.access, nil
}

func (s *stubAdminStore) LoadAdminAccessByMailboxID(_ context.Context, mailboxID int64) (*AdminAccess, error) {
	if s.access != nil && s.access.MailboxID == mailboxID {
		return s.access, nil
	}
	return nil, nil //nolint:nilnil // contract: nil,nil means non-admin
}

func (s *stubAdminStore) PrimaryTenantID(_ context.Context) (int64, error) {
	return s.tenantID, nil
}

func TestRequirePermissionAndDomainAllowed(t *testing.T) {
	gin.SetMode(gin.TestMode)

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(ContextUserID, int64(7))
		c.Next()
	})
	r.Use(AttachAdminAccess(&stubAdminStore{
		tenantID: 1,
		access: &AdminAccess{
			UserID:           7,
			RolePreset:       rbac.PresetMailAdmin,
			IsSuperAdmin:     false,
			Permissions:      []string{rbac.PermDomainsRead, rbac.PermMailboxesWrite},
			DomainScope:      rbac.DomainScopeSelected,
			AllowedDomainIDs: []int64{10},
		},
	}))
	r.GET("/domains", RequirePermission(rbac.PermDomainsRead, rbac.PermDomainsWrite), func(c *gin.Context) {
		tid, _ := GetTenantID(c)
		if tid != 1 {
			t.Fatalf("expected primary tenant 1, got %d", tid)
		}
		if !DomainAllowed(c, 10) || DomainAllowed(c, 20) {
			t.Fatal("unexpected domain scope evaluation")
		}
		c.Status(http.StatusOK)
	})
	r.POST("/admins", RequirePermission(rbac.PermAdminsManage), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/domains", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 for domains:read, got %d", w.Code)
	}

	req2 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/admins", nil)
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req2)
	if w2.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for admins:manage, got %d", w2.Code)
	}
}
