package synctypes

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

func loadLocale(t *testing.T, name string) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "i18n", "locales", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]string
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// C.1 T0 验收 7：所有新增错误码 key 在 zh-CN / en 均存在且非空。
func TestAPIErrorCodesHaveLocaleKeys(t *testing.T) {
	zh, en := loadLocale(t, "zh-CN"), loadLocale(t, "en")
	pattern := regexp.MustCompile(`^[A-Z][A-Z0-9_]+$`)
	seen := map[string]bool{}
	for _, code := range APICodes {
		if !pattern.MatchString(code) || seen[code] {
			t.Fatalf("bad or duplicate API code %q", code)
		}
		seen[code] = true
		for lang, m := range map[string]map[string]string{"zh-CN": zh, "en": en} {
			if m["error."+code] == "" {
				t.Errorf("%s lacks error.%s", lang, code)
			}
		}
	}
	// 设计文档 §17.4 + C.0.4 的完整清单（手写，不从被测表生成）。
	for _, code := range []string{
		"SYNC_DISABLED", "SYNC_NOT_CONSENTED", "SYNC_SOURCE_READ_ONLY", "SYNC_BACKLOG_FULL", "SYNC_TOO_LARGE", "SYNC_ITEM_LOCKED",
		"SYNC_AUTH_FAILED", "SYNC_REDIRECT", "SYNC_MASS_DELETE_HOLD", "SYNC_TOPOLOGY_UNSUPPORTED", "TRASH_RESTORE_CONFLICT", "TRASH_EXPIRED",
		"SYNC_CONFIRM_REQUIRED", "SYNC_CONFIRM_STALE", "SYNC_CONFIRM_USED", "SYNC_CONFIRM_EXPIRED", "SYNC_CONFIRM_TOO_EARLY",
		"SYNC_CONFIRM_ACK_REQUIRED", "SYNC_SCHEDULING_MANAGED", "SYNC_SCOPE_UNSUPPORTED", "SYNC_BATCH_TOO_LARGE",
		"SYNC_NOTIFY_RATE_LIMITED", "SYNC_SCHEDULING_LOCKED", "SYNC_UNDO_EXPIRED", "SYNC_RATE_LIMITED",
	} {
		if !seen[code] {
			t.Errorf("APICodes lacks %s", code)
		}
	}
	// READ_ONLY_SOURCE 沿用既有键，不在本任务新增。
	if zh["error.READ_ONLY_SOURCE"] == "" || en["error.READ_ONLY_SOURCE"] == "" {
		t.Error("existing error.READ_ONLY_SOURCE is missing")
	}
}

// 附录 C.0.4 冻结的 HTTP 状态。
func TestFrozenHTTPStatuses(t *testing.T) {
	want := map[string]int{
		"SYNC_CONFIRM_REQUIRED": 428, "SYNC_CONFIRM_STALE": 409, "SYNC_CONFIRM_USED": 409, "SYNC_CONFIRM_EXPIRED": 410,
		"SYNC_CONFIRM_TOO_EARLY": 425, "SYNC_CONFIRM_ACK_REQUIRED": 422, "SYNC_SCHEDULING_MANAGED": 409,
		"SYNC_SCOPE_UNSUPPORTED": 422, "SYNC_BATCH_TOO_LARGE": 422, "SYNC_NOTIFY_RATE_LIMITED": 429,
		"SYNC_SCHEDULING_LOCKED": 423, "SYNC_ITEM_LOCKED": 403, "SYNC_UNDO_EXPIRED": 409, "SYNC_RATE_LIMITED": 429,
		"TRASH_RESTORE_CONFLICT": 409, "TRASH_EXPIRED": 410,
	}
	if len(APIErrorStatus) != len(want) {
		t.Fatalf("APIErrorStatus has %d entries, want %d", len(APIErrorStatus), len(want))
	}
	for code, status := range want {
		if APIErrorStatus[code] != status {
			t.Errorf("%s: status %d, want %d", code, APIErrorStatus[code], status)
		}
	}
}

func TestFrozenRuntimeNames(t *testing.T) {
	for got, want := range map[string]string{
		GUCDAVSourceID: "urmail.dav_source_id", GUCSyncConfirm: "urmail.sync_confirm_id", GUCTrashPurge: "urmail.trash_purge",
		GUCTrashMaint: "urmail.trash_maintenance", GUCTrashActor: "urmail.trash_actor",
		ConstraintSyncConfirmRequired: "sync_confirm_required", ConstraintSyncItemLocked: "sync_item_locked",
		ConstraintSyncSchedulingLocked: "sync_scheduling_locked", ConstraintDAVSourceReadOnly: "dav_sources_readonly",
		EnvSyncWritableEnabled: "URMAIL_SYNC_WRITABLE_ENABLED", EnvSyncContactsWritable: "URMAIL_SYNC_CONTACTS_WRITABLE",
		EnvTrashBackfillRowsPerSec: "URMAIL_TRASH_BACKFILL_ROWS_PER_SEC", HTTPHeaderSyncConfirm: "X-Urmail-Sync-Confirm",
	} {
		if got != want {
			t.Errorf("frozen name %q, want %q", got, want)
		}
	}
}
