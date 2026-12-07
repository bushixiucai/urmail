package handlers

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/timeutil"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/store"
)

// Explicit adapter belongs only in tests: production must never fall back to a
// bare DomainStore when the short-transaction capability has not been wired.
type domainStoreProbeFake struct{ store DomainStore }

func (f domainStoreProbeFake) ReadVerification(ctx context.Context, a ProbeActor, id int64) (store.GetDomainByIDRow, error) {
	return f.store.GetDomainByID(ctx, store.GetDomainByIDParams{TenantID: a.TenantID, ID: id})
}
func (f domainStoreProbeFake) CompleteVerification(ctx context.Context, a ProbeActor, s store.GetDomainByIDRow) (store.VerifyDomainChallengeRow, error) {
	return f.store.VerifyDomainChallenge(ctx, store.VerifyDomainChallengeParams{TenantID: a.TenantID, ID: s.ID, VerificationToken: s.VerificationToken})
}

func probeRouter(handler gin.HandlerFunc) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(middleware.ContextTenantID, int64(1))
		c.Set(middleware.ContextUserID, int64(2))
		c.Next()
	})
	r.POST("/", handler)
	return r
}

type blockedDomainProbe struct {
	domainStoreProbeFake
	completeErr error
	writes      int
}

func (f *blockedDomainProbe) CompleteVerification(ctx context.Context, a ProbeActor, s store.GetDomainByIDRow) (store.VerifyDomainChallengeRow, error) {
	if f.completeErr != nil {
		return store.VerifyDomainChallengeRow{}, f.completeErr
	}
	f.writes++
	return f.domainStoreProbeFake.CompleteVerification(ctx, a, s)
}
func TestDomainVerifyRejectsConcurrentVersionOrAuthorizationChange(t *testing.T) {
	for _, change := range []error{nil, ErrProbeChanged, ErrProbeForbidden} {
		fake := &shapeFakeDomainStore{byID: store.GetDomainByIDRow{ID: 1, TenantID: 1, Fqdn: "example.test", VerificationToken: "proof", Status: "pending_dns", VerificationIssuedAt: timeutil.Micro(time.Now().Add(-time.Minute)), VerificationExpiresAt: timeutil.Micro(time.Now().Add(time.Hour))}}
		repo := &blockedDomainProbe{domainStoreProbeFake: domainStoreProbeFake{fake}}
		entered, release := make(chan struct{}), make(chan struct{})
		h := &DomainHandler{Verification: repo, LookupTXT: func(ctx context.Context, _ string) ([]string, error) {
			if _, ok := ctx.Deadline(); !ok {
				t.Error("no DNS deadline")
			}
			close(entered)
			<-release
			return []string{"proof"}, nil
		}}
		r := probeRouter(func(c *gin.Context) { c.Params = gin.Params{{Key: "id", Value: "1"}}; h.Verify(c) })
		done := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", nil))
			done <- w
		}()
		<-entered
		repo.completeErr = change
		close(release)
		w := <-done
		want := 200
		if errors.Is(change, ErrProbeChanged) {
			want = 409
		}
		if errors.Is(change, ErrProbeForbidden) {
			want = 403
		}
		if w.Code != want {
			t.Fatalf("status=%d want=%d %s", w.Code, want, w.Body.String())
		}
		if change != nil && repo.writes != 0 {
			t.Fatal("stale DNS result written")
		}
	}
}
func TestProbesFailClosedWithoutCapability(t *testing.T) {
	for _, h := range []gin.HandlerFunc{(&DomainHandler{}).Verify} {
		r := probeRouter(h)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", nil))
		if w.Code != 503 {
			t.Fatalf("unwired status=%d", w.Code)
		}
	}
}
