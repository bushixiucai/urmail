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
				Email:            "super@example.com",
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
	if in.MailboxID == 999 {
		return AdminRecord{}, errMailboxNotFound
	}
	email := in.Email
	if in.MailboxID > 0 && email == "" {
		email = "mailbox-admin@example.com"
	}
	for _, a := range m.admins {
		if a.Email == email || (in.MailboxID > 0 && a.MailboxID == in.MailboxID) {
			return AdminRecord{}, errAdminExists
		}
	}
	id := m.nextID
	m.nextID++
	rec := AdminRecord{
		ID:               id,
		MailboxID:        in.MailboxID,
		Email:            email,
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
		"email":          "new@example.com",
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

func TestAdminsHandlerDomainScopeAndPrivilegeEscalationGuards(t *testing.T) {
	gin.SetMode(gin.TestMode)
	st := newMemoryAdminStore()
	// ID 2: subset admin (domains:read, domain 10 only)
	st.admins[2] = AdminRecord{
		ID:               2,
		Email:            "subset@example.com",
		Status:           "active",
		RolePreset:       rbac.PresetCustom,
		Permissions:      []string{rbac.PermDomainsRead},
		DomainScope:      rbac.DomainScopeSelected,
		AllowedDomainIDs: []int64{10},
	}
	// ID 3: peer with admins:manage
	st.admins[3] = AdminRecord{
		ID:               3,
		Email:            "peer-mgr@example.com",
		Status:           "active",
		RolePreset:       rbac.PresetCustom,
		Permissions:      []string{rbac.PermAdminsManage, rbac.PermDomainsRead},
		DomainScope:      rbac.DomainScopeSelected,
		AllowedDomainIDs: []int64{10},
	}
	// ID 4: admin with unowned permission (system:manage)
	st.admins[4] = AdminRecord{
		ID:               4,
		Email:            "sys@example.com",
		Status:           "active",
		RolePreset:       rbac.PresetCustom,
		Permissions:      []string{rbac.PermSystemManage},
		DomainScope:      rbac.DomainScopeSelected,
		AllowedDomainIDs: []int64{10},
	}
	// ID 5: admin with broader domain scope (all)
	st.admins[5] = AdminRecord{
		ID:               5,
		Email:            "alldom@example.com",
		Status:           "active",
		RolePreset:       rbac.PresetCustom,
		Permissions:      []string{rbac.PermDomainsRead},
		DomainScope:      rbac.DomainScopeAll,
		AllowedDomainIDs: []int64{},
	}
	// ID 6: admin with out-of-scope domain ID (20)
	st.admins[6] = AdminRecord{
		ID:               6,
		Email:            "dom20@example.com",
		Status:           "active",
		RolePreset:       rbac.PresetCustom,
		Permissions:      []string{rbac.PermDomainsRead},
		DomainScope:      rbac.DomainScopeSelected,
		AllowedDomainIDs: []int64{10, 20},
	}
	st.nextID = 7

	h := &AdminsHandler{Store: st}
	caller := &middleware.AdminAccess{
		UserID:           100,
		IsSuperAdmin:     false,
		Permissions:      []string{rbac.PermDomainsRead, rbac.PermMailboxesRead},
		DomainScope:      rbac.DomainScopeSelected,
		AllowedDomainIDs: []int64{10},
	}

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(middleware.ContextUserID, caller.UserID)
		c.Set(middleware.ContextAdminAccess, caller)
		c.Next()
	})
	r.POST("/admins", h.Create)
	r.PATCH("/admins/:id", h.Update)
	r.POST("/admins/:id/reset-password", h.ResetPassword)
	r.POST("/admins/:id/reset-mfa", h.ResetMFA)
	r.POST("/admins/:id/revoke-sessions", h.RevokeSessions)
	r.DELETE("/admins/:id", h.Delete)

	// 1. Domain-scope breakout on Create: domain_scope=all -> 403
	bodyAll, _ := json.Marshal(map[string]any{
		"email":        "breakout-all@example.com",
		"password":     "StrongPassw0rd!!",
		"role_preset":  rbac.PresetCustom,
		"permissions":  []string{rbac.PermDomainsRead},
		"domain_scope": rbac.DomainScopeAll,
	})
	wAll := httptest.NewRecorder()
	r.ServeHTTP(wAll, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/admins", bytes.NewReader(bodyAll)))
	if wAll.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for domain_scope=all breakout on Create, got %d (%s)", wAll.Code, wAll.Body.String())
	}

	// 2. Domain-scope breakout on Create: out-of-scope domain ID 20 -> 403
	bodyOutDom, _ := json.Marshal(map[string]any{
		"email":              "breakout-20@example.com",
		"password":           "StrongPassw0rd!!",
		"role_preset":        rbac.PresetCustom,
		"permissions":        []string{rbac.PermDomainsRead},
		"domain_scope":       rbac.DomainScopeSelected,
		"allowed_domain_ids": []int64{10, 20},
	})
	wOutDom := httptest.NewRecorder()
	r.ServeHTTP(wOutDom, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/admins", bytes.NewReader(bodyOutDom)))
	if wOutDom.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for out-of-scope domain ID on Create, got %d (%s)", wOutDom.Code, wOutDom.Body.String())
	}

	// 3. In-scope Create succeeds -> 201
	bodyOK, _ := json.Marshal(map[string]any{
		"email":              "inscope@example.com",
		"password":           "StrongPassw0rd!!",
		"role_preset":        rbac.PresetCustom,
		"permissions":        []string{rbac.PermDomainsRead},
		"domain_scope":       rbac.DomainScopeSelected,
		"allowed_domain_ids": []int64{10},
	})
	wOK := httptest.NewRecorder()
	r.ServeHTTP(wOK, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/admins", bytes.NewReader(bodyOK)))
	if wOK.Code != http.StatusCreated {
		t.Fatalf("expected 201 for in-scope Create, got %d (%s)", wOK.Code, wOK.Body.String())
	}

	// 4. Non-super-admin cannot modify targets with admins:manage (3), unowned perms (4), domain_scope=all (5), or out-of-scope domain (6)
	for _, targetID := range []string{"3", "4", "5", "6"} {
		for _, tc := range []struct {
			method string
			suffix string
			body   string
		}{
			{http.MethodPatch, "", `{"display_name":"Escalated"}`},
			{http.MethodPost, "/reset-password", `{"password":"StrongPassw0rd!!"}`},
			{http.MethodPost, "/reset-mfa", ``},
			{http.MethodPost, "/revoke-sessions", ``},
			{http.MethodDelete, "", ``},
		} {
			req := httptest.NewRequestWithContext(t.Context(), tc.method, "/admins/"+targetID+tc.suffix, bytes.NewReader([]byte(tc.body)))
			if tc.body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != http.StatusForbidden {
				t.Fatalf("%s /admins/%s%s: expected 403, got %d (%s)", tc.method, targetID, tc.suffix, w.Code, w.Body.String())
			}
		}
	}

	// 5. Domain-scope breakout on Update of subset target (2) -> 403
	updBreakout, _ := json.Marshal(map[string]any{
		"role_preset":        rbac.PresetCustom,
		"permissions":        []string{rbac.PermDomainsRead},
		"domain_scope":       rbac.DomainScopeSelected,
		"allowed_domain_ids": []int64{10, 20},
	})
	wUpdBreak := httptest.NewRecorder()
	r.ServeHTTP(wUpdBreak, httptest.NewRequestWithContext(t.Context(), http.MethodPatch, "/admins/2", bytes.NewReader(updBreakout)))
	if wUpdBreak.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for domain-scope breakout on Update, got %d (%s)", wUpdBreak.Code, wUpdBreak.Body.String())
	}

	// 6. Modifying subset target (2) with in-scope Update succeeds -> 200
	updOK, _ := json.Marshal(map[string]any{"display_name": "Updated Subset"})
	wUpdOK := httptest.NewRecorder()
	r.ServeHTTP(wUpdOK, httptest.NewRequestWithContext(t.Context(), http.MethodPatch, "/admins/2", bytes.NewReader(updOK)))
	if wUpdOK.Code != http.StatusOK {
		t.Fatalf("expected 200 for subset target Update, got %d (%s)", wUpdOK.Code, wUpdOK.Body.String())
	}
}

func TestAdminsCreate_WithMailboxID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := newMemoryAdminStore()
	h := &AdminsHandler{Store: store}
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(middleware.ContextUserID, int64(1))
		c.Set(middleware.ContextAdminAccess, &middleware.AdminAccess{
			UserID:       1,
			IsSuperAdmin: true,
			Permissions:  rbac.AllPermissions(),
			DomainScope:  rbac.DomainScopeAll,
		})
		c.Next()
	})
	r.POST("/admins", h.Create)

	// 1. Grant admin role directly to an existing mailbox_id without email/password
	body, _ := json.Marshal(map[string]any{
		"mailbox_id":  42,
		"role_preset": rbac.PresetMailAdmin,
	})
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/admins", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201 when creating admin from mailbox_id, got %d: %s", w.Code, w.Body.String())
	}
	var resp struct {
		Admin AdminRecord `json:"admin"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	if resp.Admin.MailboxID != 42 || resp.Admin.RolePreset != rbac.PresetMailAdmin {
		t.Fatalf("unexpected admin record: %+v", resp.Admin)
	}

	// 2. Non-existent mailbox_id -> 404
	missingBody, _ := json.Marshal(map[string]any{
		"mailbox_id":  999,
		"role_preset": rbac.PresetMailAdmin,
	})
	reqMissing := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/admins", bytes.NewReader(missingBody))
	reqMissing.Header.Set("Content-Type", "application/json")
	wMissing := httptest.NewRecorder()
	r.ServeHTTP(wMissing, reqMissing)
	if wMissing.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for missing mailbox_id, got %d: %s", wMissing.Code, wMissing.Body.String())
	}
}
