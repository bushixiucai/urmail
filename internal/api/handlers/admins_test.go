package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
)

type memoryAdminStore struct {
	admins map[int64]AdminRecord
	nextID int64
}

func newMemoryAdminStore() *memoryAdminStore {
	return &memoryAdminStore{
		nextID: 2,
		admins: map[int64]AdminRecord{
			1: {
				ID:               1,
				Email:            "super@urmail.cn",
				DisplayName:      "Super Admin",
				Status:           "active",
				RolePreset:       rbac.PresetSuperAdmin,
				IsSuperAdmin:     true,
				Permissions:      rbac.AllPermissions(),
				DomainScope:      rbac.DomainScopeAll,
				AllowedDomainIDs: []int64{},
				CreatedAt:        time.Now(),
			},
		},
	}
}

func (m *memoryAdminStore) ListAdmins(_ context.Context, _ bool) ([]AdminRecord, []AdminDomainOption, error) {
	out := make([]AdminRecord, 0, len(m.admins))
	for _, a := range m.admins {
		out = append(out, a)
	}
	return out, []AdminDomainOption{{ID: 10, FQDN: "example.com", Status: "active"}}, nil
}

func (m *memoryAdminStore) CreateAdmin(_ context.Context, in AdminCreateInput) (AdminRecord, error) {
	for _, a := range m.admins {
		if a.Email == in.Email {
			return AdminRecord{}, errAdminExists
		}
	}
	id := m.nextID
	m.nextID++
	rec := AdminRecord{
		ID:               id,
		Email:            in.Email,
		DisplayName:      in.DisplayName,
		Status:           "active",
		RolePreset:       in.RolePreset,
		IsSuperAdmin:     in.IsSuperAdmin,
		Permissions:      in.Permissions,
		DomainScope:      in.DomainScope,
		AllowedDomainIDs: in.AllowedDomainIDs,
		CreatedAt:        time.Now(),
	}
	m.admins[id] = rec
	return rec, nil
}

func (m *memoryAdminStore) UpdateAdmin(_ context.Context, targetID int64, in AdminUpdateInput) (AdminRecord, error) {
	rec, ok := m.admins[targetID]
	if !ok {
		return AdminRecord{}, errAdminNotFound
	}
	activeSupers := 0
	for _, a := range m.admins {
		if a.IsSuperAdmin && a.Status == "active" {
			activeSupers++
		}
	}
	nextSuper := rec.IsSuperAdmin
	if in.IsSuperAdmin != nil {
		nextSuper = *in.IsSuperAdmin
	}
	nextStatus := rec.Status
	if in.Status != nil {
		nextStatus = *in.Status
	}
	if rec.IsSuperAdmin && rec.Status == "active" && (!nextSuper || nextStatus != "active") && activeSupers <= 1 {
		return AdminRecord{}, errLastSuperAdminProtected
	}
	rec.IsSuperAdmin = nextSuper
	rec.Status = nextStatus
	if in.RolePreset != nil {
		rec.RolePreset = *in.RolePreset
	}
	if in.Permissions != nil {
		rec.Permissions = *in.Permissions
	}
	if in.DomainScope != nil {
		rec.DomainScope = *in.DomainScope
	}
	if in.AllowedDomainIDs != nil {
		rec.AllowedDomainIDs = *in.AllowedDomainIDs
	}
	m.admins[targetID] = rec
	return rec, nil
}

func (m *memoryAdminStore) ResetAdminPassword(_ context.Context, targetID int64, _ string) error {
	if _, ok := m.admins[targetID]; !ok {
		return errAdminNotFound
	}
	return nil
}

func (m *memoryAdminStore) ResetAdminMFA(_ context.Context, targetID int64) error {
	if _, ok := m.admins[targetID]; !ok {
		return errAdminNotFound
	}
	return nil
}

func (m *memoryAdminStore) RevokeAdminSessions(_ context.Context, targetID int64) error {
	if _, ok := m.admins[targetID]; !ok {
		return errAdminNotFound
	}
	return nil
}

func (m *memoryAdminStore) DeleteAdmin(_ context.Context, targetID int64) error {
	rec, ok := m.admins[targetID]
	if !ok {
		return errAdminNotFound
	}
	if rec.IsSuperAdmin && rec.Status == "active" {
		activeSupers := 0
		for _, a := range m.admins {
			if a.IsSuperAdmin && a.Status == "active" {
				activeSupers++
			}
		}
		if activeSupers <= 1 {
			return errLastSuperAdminProtected
		}
	}
	delete(m.admins, targetID)
	return nil
}

func TestAdminsHandlerGuards(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := newMemoryAdminStore()
	h := &AdminsHandler{Store: store}

	caller := &middleware.AdminAccess{
		UserID:       1,
		IsSuperAdmin: true,
		Permissions:  rbac.AllPermissions(),
		DomainScope:  rbac.DomainScopeAll,
	}

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(middleware.ContextUserID, caller.UserID)
		c.Set(middleware.ContextAdminAccess, caller)
		c.Next()
	})
	r.GET("/admins", h.List)
	r.POST("/admins", h.Create)
	r.PATCH("/admins/:id", h.Update)
	r.DELETE("/admins/:id", h.Delete)

	// Cannot demote last active super admin
	body, _ := json.Marshal(map[string]any{"is_super_admin": false, "role_preset": "mail_admin", "permissions": []string{"domains:read"}})
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPatch, "/admins/1", bytes.NewReader(body))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409 when demoting last super admin, got %d (%s)", w.Code, w.Body.String())
	}

	// Cannot delete self
	reqDel := httptest.NewRequestWithContext(t.Context(), http.MethodDelete, "/admins/1", nil)
	wDel := httptest.NewRecorder()
	r.ServeHTTP(wDel, reqDel)
	if wDel.Code != http.StatusConflict {
		t.Fatalf("expected 409 when deleting self, got %d", wDel.Code)
	}

	// Non-super admin cannot grant super admin or unowned permissions
	caller = &middleware.AdminAccess{
		UserID:       2,
		IsSuperAdmin: false,
		Permissions:  []string{rbac.PermDomainsRead},
		DomainScope:  rbac.DomainScopeAll,
	}
	escBody, _ := json.Marshal(map[string]any{
		"email":          "new@urmail.cn",
		"password":       "StrongPassw0rd!!",
		"role_preset":    "super_admin",
		"is_super_admin": true,
	})
	reqEsc := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/admins", bytes.NewReader(escBody))
	wEsc := httptest.NewRecorder()
	r.ServeHTTP(wEsc, reqEsc)
	if wEsc.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for privilege escalation, got %d (%s)", wEsc.Code, wEsc.Body.String())
	}
}

func TestAdminsHandlerNonSuperCannotModifySuperAdmin(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := newMemoryAdminStore()
	h := &AdminsHandler{Store: store}

	caller := &middleware.AdminAccess{
		UserID:       2,
		IsSuperAdmin: false,
		Permissions:  []string{rbac.PermAdminsManage},
		DomainScope:  rbac.DomainScopeAll,
	}

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(middleware.ContextUserID, caller.UserID)
		c.Set(middleware.ContextAdminAccess, caller)
		c.Next()
	})
	r.PATCH("/admins/:id", h.Update)
	r.POST("/admins/:id/reset-password", h.ResetPassword)
	r.POST("/admins/:id/reset-mfa", h.ResetMFA)
	r.POST("/admins/:id/revoke-sessions", h.RevokeSessions)
	r.DELETE("/admins/:id", h.Delete)

	cases := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPatch, "/admins/1", `{"display_name":"Hacked"}`},
		{http.MethodPost, "/admins/1/reset-password", `{"password":"StrongPassw0rd!!"}`},
		{http.MethodPost, "/admins/1/reset-mfa", ``},
		{http.MethodPost, "/admins/1/revoke-sessions", ``},
		{http.MethodDelete, "/admins/1", ``},
	}
	for _, tc := range cases {
		var bodyReader *bytes.Reader
		if tc.body != "" {
			bodyReader = bytes.NewReader([]byte(tc.body))
		} else {
			bodyReader = bytes.NewReader(nil)
		}
		req := httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, bodyReader)
		if tc.body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Fatalf("%s %s: expected 403 when non-super_admin targets super_admin, got %d (%s)", tc.method, tc.path, w.Code, w.Body.String())
		}
	}
}
