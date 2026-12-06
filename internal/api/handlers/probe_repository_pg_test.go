package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/testdb"
)

func TestProbeRepositoriesReleaseRealTransactionsAndRevalidate(t *testing.T) {
	ctx := context.Background()
	p, err := db.OpenPlatform(ctx, testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	var brandID, tenantID, uid int64
	if err = p.QueryRow(ctx, "INSERT INTO brands(slug,name) VALUES('probe-brand','Probe Brand') RETURNING id").Scan(&brandID); err != nil {
		t.Fatal(err)
	}
	if err = p.QueryRow(ctx, "INSERT INTO tenants(brand_id,name,slug,status) VALUES($1,'Probe Tenant','probe-tenant','active') RETURNING id", brandID).Scan(&tenantID); err != nil {
		t.Fatal(err)
	}
	if err = p.QueryRow(ctx, "INSERT INTO users(email,password_hash,status) VALUES('probe-owner@example.test','hash','active') RETURNING id").Scan(&uid); err != nil {
		t.Fatal(err)
	}
	if _, err = p.Exec(ctx, "INSERT INTO user_tenant_roles(tenant_id,user_id,role) VALUES($1,$2,'owner')", tenantID, uid); err != nil {
		t.Fatal(err)
	}
	actor := ProbeActor{TenantID: tenantID, UserID: uid}
	app, err := db.OpenApp(ctx, p.Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	domainRepo := NewDomainVerificationRepository(app)
	var domainID int64
	if err = p.QueryRow(ctx, "INSERT INTO domains(tenant_id,fqdn,status,verification_token) VALUES($1,'probe.example.test','pending_dns','proof') RETURNING id", actor.TenantID).Scan(&domainID); err != nil {
		t.Fatal(err)
	}

	assertReleased := func() {
		t.Helper()
		if n := app.Stat().AcquiredConns(); n != 0 {
			t.Fatalf("app connections held during network: %d", n)
		}
		if n := p.Stat().AcquiredConns(); n != 0 {
			t.Fatalf("platform connections held during network: %d", n)
		}
		var active int
		if e := p.QueryRow(ctx, "SELECT count(*) FROM pg_stat_activity WHERE datname=current_database() AND pid<>pg_backend_pid() AND xact_start IS NOT NULL").Scan(&active); e != nil {
			t.Fatal(e)
		}
		if active != 0 {
			t.Fatalf("transactions still active during network: %d", active)
		}
		tx, e := app.UserTx(ctx, actor.TenantID, actor.UserID)
		if e != nil {
			t.Fatal(e)
		}
		var locked bool
		if e = tx.QueryRow(ctx, "SELECT pg_try_advisory_xact_lock($1)", actor.TenantID).Scan(&locked); e != nil {
			t.Fatal(e)
		}
		_ = tx.Rollback(ctx)
		if !locked {
			t.Fatal("probe retained tenant lock across network")
		}
	}
	for _, kind := range []string{"domain"} {
		for _, change := range []string{"none", "version", "authorization"} {
			t.Run(kind+"/"+change, func(t *testing.T) {
				if _, e := p.Exec(ctx, "UPDATE user_tenant_roles SET role='owner' WHERE tenant_id=$1 AND user_id=$2", actor.TenantID, actor.UserID); e != nil {
					t.Fatal(e)
				}
				var auditBefore int
				if e := p.QueryRow(ctx, "SELECT count(*) FROM audit_logs WHERE tenant_id=$1", actor.TenantID).Scan(&auditBefore); e != nil {
					t.Fatal(e)
				}
				entered, release := make(chan struct{}), make(chan struct{})
				network := func(c context.Context) {
					if deadline, ok := c.Deadline(); !ok || time.Until(deadline) > 10*time.Second {
						t.Error("network timeout missing")
					}
					close(entered)
					<-release
				}
				var handler gin.HandlerFunc
				if _, e := p.Exec(ctx, "UPDATE domains SET status='pending_dns',verified_at=NULL,verification_token='proof' WHERE tenant_id=$1 AND id=$2", actor.TenantID, domainID); e != nil {
					t.Fatal(e)
				}
				h := &DomainHandler{Verification: domainRepo, LookupTXT: func(c context.Context, _ string) ([]string, error) { network(c); return []string{"proof"}, nil }}
				handler = func(c *gin.Context) {
					c.Params = gin.Params{{Key: "id", Value: strconv.FormatInt(domainID, 10)}}
					h.Verify(c)
				}
				r := gin.New()
				r.Use(func(c *gin.Context) {
					c.Set(middleware.ContextTenantID, actor.TenantID)
					c.Set(middleware.ContextUserID, actor.UserID)
					c.Next()
				})
				r.POST("/", handler)
				done := make(chan *httptest.ResponseRecorder, 1)
				go func() {
					w := httptest.NewRecorder()
					r.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", strings.NewReader(`{"provider":"ollama","endpoint":"http://127.0.0.1:11434","model":"test"}`)))
					done <- w
				}()
				<-entered
				assertReleased()
				switch change {
				case "version":
					var e error
					_, e = p.Exec(ctx, "UPDATE domains SET verification_token='rotated' WHERE tenant_id=$1 AND id=$2", actor.TenantID, domainID)
					if e != nil {
						t.Fatal(e)
					}
				case "authorization":
					if _, e := p.Exec(ctx, "UPDATE user_tenant_roles SET role='member' WHERE tenant_id=$1 AND user_id=$2", actor.TenantID, actor.UserID); e != nil {
						t.Fatal(e)
					}
				}
				close(release)
				w := <-done
				want := 200
				if change == "version" {
					want = 409
				}
				if change == "authorization" {
					want = 403
				}
				if w.Code != want {
					t.Fatalf("status=%d want=%d body=%s", w.Code, want, w.Body.String())
				}
				var auditAfter int
				if e := p.QueryRow(ctx, "SELECT count(*) FROM audit_logs WHERE tenant_id=$1", actor.TenantID).Scan(&auditAfter); e != nil {
					t.Fatal(e)
				}
				wantAudit := auditBefore
				if change == "none" {
					wantAudit++
				}
				if auditAfter != wantAudit {
					t.Fatalf("audit count=%d want=%d", auditAfter, wantAudit)
				}
				if change != "none" {
					row, e := store.New(p).GetDomainByID(ctx, store.GetDomainByIDParams{TenantID: actor.TenantID, ID: domainID})
					if e != nil {
						t.Fatal(e)
					}
					if row.Status == "active" {
						t.Fatal("stale DNS activated domain")
					}
				}
			})
		}
	}
	// The callback receives the same bounded context as begin/role/commit,
	// rather than accidentally capturing the unbounded request context.
	if e := (probeRepository{pool: p}).transaction(ctx, actor, func(boundedCtx context.Context, _ *store.Queries) error {
		deadline, ok := boundedCtx.Deadline()
		if !ok || time.Until(deadline) > 3*time.Second {
			t.Error("query phase did not receive three-second transaction budget")
		}
		return nil
	}); e != nil {
		t.Fatal(e)
	}
}
