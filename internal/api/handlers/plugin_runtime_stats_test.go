package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/testdb"
)

func TestPluginRuntimeStats(t *testing.T) {
	platform, _ := testdb.OpenMigrated(t)
	ctx := t.Context()
	var brand int64
	if err := platform.Pool.QueryRow(ctx, "INSERT INTO brands(slug,name) VALUES('rs','RS') RETURNING id").Scan(&brand); err != nil {
		t.Fatal(err)
	}
	if _, err := platform.Pool.Exec(ctx, "INSERT INTO tenants(id,brand_id,name,slug,status) OVERRIDING SYSTEM VALUE VALUES(1,$1,'RS','rs','active')", brand); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"rs-app", "rs-other"} {
		if _, err := platform.Pool.Exec(ctx, `INSERT INTO integration.plugins(id,version,image_digest,manifest,enabled,status,domain_scope)
			VALUES($1,'1.0.0','sha256:' || repeat('a',64),'{}',true,'running','all')`, id); err != nil {
			t.Fatal(err)
		}
	}
	mustExec := func(sql string, args ...any) {
		t.Helper()
		if _, err := platform.Pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	job := `INSERT INTO integration.plugin_jobs (tenant_id, plugin_id, export_name, schedule_kind, status, run_at, attempt, max_attempts, last_error_code, finished_at)
		VALUES (1, $1, $2, 'at', $3, now(), $4, 5, $5, CASE WHEN $3 IN ('failed','succeeded') THEN now() ELSE NULL END)`
	mustExec(job, "rs-app", "sync", "queued", 0, nil)
	mustExec(job, "rs-app", "sync", "queued", 0, nil)
	mustExec(job, "rs-app", "sync", "running", 1, nil)
	mustExec(job, "rs-app", "sync", "failed", 5, "HANDLER_FAILED")
	mustExec(job, "rs-app", "sync", "succeeded", 1, nil)
	mustExec(job, "rs-other", "sync", "queued", 0, nil) // 其他应用的任务不得计入
	act := `INSERT INTO integration.plugin_broker_activity (tenant_id, kind, plugin_id, target_plugin_id, subject, outcome, duration_ms)
		VALUES (1, $1, $2, $3, 'cap:x.y@1', $4, $5)`
	mustExec(act, "capability_call", "rs-app", "rs-other", "ok", 10)
	mustExec(act, "capability_call", "rs-app", "rs-other", "CALL_TIMEOUT", 30)
	mustExec(act, "capability_call", "rs-other", "rs-app", "ok", 20)
	mustExec(act, "event_publish", "rs-app", nil, "ok", 4)
	mustExec(`INSERT INTO integration.plugin_broker_activity (tenant_id, kind, plugin_id, subject, outcome, occurred_at)
		VALUES (1, 'event_publish', 'rs-app', 'old', 'ok', now() - interval '3 days')`) // 窗口外

	h := &PluginRuntimeStatsHandler{PlatformPool: platform}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/plugins/:id/runtime-stats", h.Get)
	get := func(id string) (int, runtimeStatsResponse, string) {
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/plugins/"+id+"/runtime-stats", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		var out runtimeStatsResponse
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out, w.Body.String()
	}

	code, out, body := get("rs-app")
	if code != http.StatusOK {
		t.Fatalf("get: %d %s", code, body)
	}
	if out.Jobs.Queued != 2 || out.Jobs.Running != 1 || out.Jobs.Failed != 1 || out.Jobs.Failed24h != 1 || out.Jobs.Succeeded24h != 1 {
		t.Fatalf("jobs: %+v", out.Jobs)
	}
	if out.Jobs.OldestQueuedAt == nil || len(out.Jobs.RecentFailures) != 1 || out.Jobs.RecentFailures[0].ErrorCode != "HANDLER_FAILED" {
		t.Fatalf("jobs detail: %+v", out.Jobs)
	}
	got := map[string]runtimeActivityRow{}
	for _, row := range out.Activity {
		got[row.Kind+"/"+row.Direction] = row
	}
	if r := got["capability_call/outgoing"]; r.Total != 2 || r.Failed != 1 || r.AvgMS != 20 {
		t.Fatalf("outgoing calls: %+v", got)
	}
	if r := got["capability_call/incoming"]; r.Total != 1 || r.Failed != 0 {
		t.Fatalf("incoming calls: %+v", got)
	}
	if r := got["event_publish/outgoing"]; r.Total != 1 {
		t.Fatalf("publish should ignore rows outside the window: %+v", got)
	}

	// 其他应用只看到自己的任务；未知应用 404。
	if code, out, body = get("rs-other"); code != http.StatusOK || out.Jobs.Queued != 1 {
		t.Fatalf("other: %d %s", code, body)
	}
	if code, _, _ = get("ghost"); code != http.StatusNotFound {
		t.Fatalf("unknown plugin: %d", code)
	}
}
