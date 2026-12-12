package pluginapi

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

// 插件通道无法取得确认令牌：调度守卫拒绝必须映射为冻结的状态码与错误码，且不外泄 PG 细节。
func TestAsErrorMapsSyncGuard(t *testing.T) {
	cases := []struct {
		constraint string
		status     int
		code       string
	}{
		{"sync_confirm_required", 428, "SYNC_CONFIRM_REQUIRED"},
		{"sync_item_locked", http.StatusForbidden, "SYNC_ITEM_LOCKED"},
		{"sync_scheduling_locked", 423, "SYNC_SCHEDULING_LOCKED"},
	}
	for _, tc := range cases {
		e := asError(fmt.Errorf("x: %w", &pgconn.PgError{Code: "42501", ConstraintName: tc.constraint, Detail: "secret@example.test"}))
		if e == nil || e.Status != tc.status || e.Code != tc.code {
			t.Fatalf("%s -> %+v", tc.constraint, e)
		}
		if strings.Contains(e.Error()+e.MessageKey, "@") {
			t.Fatal("detail leaked")
		}
	}
}
