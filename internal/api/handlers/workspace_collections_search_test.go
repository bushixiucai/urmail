package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	dc "github.com/bushixiucai/urmail/internal/domain/collections"
	collectionsvc "github.com/bushixiucai/urmail/internal/services/integration/collections"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/testdb"
	"github.com/bushixiucai/urmail/internal/webmail"
)

type collectionsSearchAccess struct{ scopes map[string]bool }

func (a *collectionsSearchAccess) IsEnabled(context.Context, string, string, int64, int64) (bool, error) {
	return true, nil
}

func (a *collectionsSearchAccess) HasDelegatedScopes(_ context.Context, _, _ int64, _ string, scopes []string) (bool, error) {
	return len(scopes) == 1 && a.scopes[scopes[0]], nil
}

// 统一搜索接入声明式集合：只返回调用方可见的记录，需要 collections:read 委托 scope，
// 搜索词不进入访问日志与审计日志。
func TestWorkspaceSearchIncludesVisibleCollectionRecordsPG(t *testing.T) {
	ctx := t.Context()
	platform, _ := testdb.OpenMigrated(t)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := platform.Pool.Exec(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	id := func(q string, args ...any) int64 {
		t.Helper()
		var v int64
		if err := platform.Pool.QueryRow(ctx, q, args...).Scan(&v); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return v
	}
	brand := id("INSERT INTO brands(slug,name) VALUES('cs','CS') RETURNING id")
	tenant := id("INSERT INTO tenants(id,brand_id,name,slug,status) OVERRIDING SYSTEM VALUE VALUES($1,$2,'CS','cs','active') RETURNING id", plugin.BuiltinTenantID, brand)
	d := id("INSERT INTO domains(tenant_id,fqdn,status,verification_token,verified_at) VALUES($1,'a.test','active','x',now()) RETURNING id", tenant)
	m1 := id("INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash) VALUES($1,$2,'one','one@a.test','x') RETURNING id", tenant, d)
	m2 := id("INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash) VALUES($1,$2,'two','two@a.test','x') RETURNING id", tenant, d)
	exec(`INSERT INTO integration.plugins(id,version,image_digest,manifest,enabled,status,domain_scope,approved_scopes,approved_by_operator)
		VALUES('crm','1.0.0','sha256:' || repeat('a',64),'{}',true,'running','all',ARRAY[]::text[],true)`)
	if _, err := plugin.NewPGWorkspaceAccessStore(platform.Pool).SetAppPolicy(ctx, plugin.AppPlugin, plugin.VisibilityPolicy{PluginID: "crm", VisibilityMode: plugin.VisibilityAll}); err != nil {
		t.Fatal(err)
	}

	svc := collectionsvc.NewService(platform.Pool)
	coll, err := dc.ParseDeclaration(dc.Declaration{
		Name: "deals", SchemaVersion: 1,
		Schema:     json.RawMessage(`{"type":"object","required":["title"],"properties":{"title":{"type":"string","maxLength":100,"searchable":true},"note":{"type":"string"}}}`),
		Visibility: []dc.Visibility{dc.VisibilityOwner, dc.VisibilityApp},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.Reconcile(ctx, tenant, "crm", "1.0.0", []*dc.Collection{coll}); err != nil {
		t.Fatal(err)
	}
	term := "zebra-needle-5521"
	insert := func(mailbox int64, req string, vis dc.Visibility, title string) {
		t.Helper()
		_, err := svc.Insert(ctx, collectionsvc.Caller{TenantID: tenant, AppID: "crm", MailboxID: mailbox}, collectionsvc.InsertInput{
			RequestID: req, Collection: "deals", Visibility: vis, Data: json.RawMessage(`{"title":"` + title + `"}`),
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	insert(m1, "a", dc.VisibilityOwner, "private "+term)
	insert(m1, "b", dc.VisibilityApp, "shared "+term)
	insert(m2, "c", dc.VisibilityOwner, "other private "+term)

	access := &collectionsSearchAccess{scopes: map[string]bool{}}
	h := WorkspacePlatformHandler{PlatformPool: platform, Access: access}
	var accessLog, audit bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&audit, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	search := func(mailbox int64) string {
		t.Helper()
		gin.SetMode(gin.TestMode)
		r := gin.New()
		r.Use(gin.LoggerWithWriter(&accessLog))
		r.Use(func(c *gin.Context) {
			c.Set(middleware.ContextMailboxSession, webmail.Session{TenantID: tenant, MailboxID: mailbox, Address: "m@a.test"})
			c.Next()
		})
		h.RegisterMemberRoutes(r.Group("/api/v1"))
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/workspace/search", strings.NewReader(`{"query":"`+term+`","sources":["collections"]}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/x-ndjson")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != 200 {
			t.Fatalf("search: status %d", w.Code)
		}
		return w.Body.String()
	}

	titles := func(out string) []string {
		var got []string
		for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
			if line == "" {
				continue
			}
			var g struct {
				Items []struct{ Title, Type string } `json:"items"`
			}
			if err := json.Unmarshal([]byte(line), &g); err != nil {
				t.Fatalf("decode %q: %v", line, err)
			}
			for _, it := range g.Items {
				if it.Type != "record" {
					t.Fatalf("unexpected item type %q", it.Type)
				}
				got = append(got, it.Title)
			}
		}
		sort.Strings(got)
		return got
	}
	if got := titles(search(m1)); len(got) != 0 {
		t.Fatalf("without the collections:read delegation nothing may be returned: %v", got)
	}
	access.scopes["collections:read"] = true
	if got := titles(search(m1)); strings.Join(got, "|") != "private "+term+"|shared "+term {
		t.Fatalf("m1 must see its own private record and the shared one only: %v", got)
	}
	if got := titles(search(m2)); strings.Join(got, "|") != "other private "+term+"|shared "+term {
		t.Fatalf("m2 must see its own private record and the shared one only: %v", got)
	}
	if strings.Contains(audit.String(), term) || strings.Contains(accessLog.String(), term) {
		t.Fatal("the search term must not be logged")
	}
}
