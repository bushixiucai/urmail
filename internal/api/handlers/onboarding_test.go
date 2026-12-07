package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
	"github.com/bushixiucai/urmail/internal/store"
)

type onboardingStoreStub struct {
	gotTenant int64
	tasks     []store.OnboardingTasks
}

func (s *onboardingStoreStub) ListOnboardingTasksByTenant(_ context.Context, tenantID int64) ([]store.OnboardingTasks, error) {
	s.gotTenant = tenantID
	return s.tasks, nil
}

func TestOnboardingListUsesAuthenticatedTenant(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stub := &onboardingStoreStub{tasks: []store.OnboardingTasks{{ID: 7, TenantID: 41, Status: "pending"}}}
	router := gin.New()
	router.GET("/tasks", func(c *gin.Context) {
		c.Set(middleware.ContextTenantID, int64(41))
		(&OnboardingHandler{Store: stub}).List(c)
	})
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/tasks", nil))
	if w.Code != http.StatusOK || stub.gotTenant != 41 {
		t.Fatalf("status=%d tenant=%d body=%s", w.Code, stub.gotTenant, w.Body.String())
	}
}

func TestOnboardingListRejectsMissingTenant(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stub := &onboardingStoreStub{}
	router := gin.New()
	router.GET("/tasks", (&OnboardingHandler{Store: stub}).List)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/tasks", nil))
	if w.Code != http.StatusUnauthorized || stub.gotTenant != 0 {
		t.Fatalf("status=%d tenant=%d body=%s", w.Code, stub.gotTenant, w.Body.String())
	}
}

func TestOnboardingListFiltersByDomainScope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stub := &onboardingStoreStub{
		tasks: []store.OnboardingTasks{
			{ID: 1, TenantID: 41, DomainID: pgtype.Int8{Int64: 10, Valid: true}, Status: "pending", Step: "dns"},
			{ID: 2, TenantID: 41, DomainID: pgtype.Int8{Int64: 20, Valid: true}, Status: "pending", Step: "tls"},
		},
	}
	router := gin.New()
	router.GET("/tasks", func(c *gin.Context) {
		c.Set(middleware.ContextTenantID, int64(41))
		c.Set(middleware.ContextAdminAccess, &middleware.AdminAccess{
			UserID:           9,
			IsSuperAdmin:     false,
			Permissions:      []string{rbac.PermDomainsRead},
			DomainScope:      rbac.DomainScopeSelected,
			AllowedDomainIDs: []int64{10},
		})
		(&OnboardingHandler{Store: stub}).List(c)
	})
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/tasks", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if !strings.Contains(body, `"domain_id":10`) || strings.Contains(body, `"domain_id":20`) {
		t.Fatalf("expected only domain_id 10 in onboarding tasks, got: %s", body)
	}
}
