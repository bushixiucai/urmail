//go:build integration_dav

package davadapter_test

// 真实 CalDAV 服务器（Radicale / Nextcloud / SabreDAV 等）夜间集成测试。仅在 `-tags integration_dav` 下编译，
// 默认 CI 不运行。
//
//	URMAIL_DAV_TEST_URL   日历集合 URL（https://…/，必须是一个专供测试、可清空的集合）
//	URMAIL_DAV_TEST_USER  / URMAIL_DAV_TEST_PASS  Basic 凭据
//	URMAIL_DAV_TEST_INSECURE=1  接受自签名证书（本地容器）；同时绕过 SSRF 回环拦截（Deps.HTTP 替换了拨号器）
//
// 例（Radicale）：
//
//	docker run --rm -p 5232:5232 -v radicale-data:/data tomsquest/docker-radicale
//	URMAIL_DAV_TEST_URL=https://127.0.0.1:5233/alice/cal/ URMAIL_DAV_TEST_USER=alice URMAIL_DAV_TEST_PASS=pw \
//	URMAIL_DAV_TEST_INSECURE=1 go test -tags integration_dav -run RealServer ./internal/services/workspace/sync/davadapter/
//
// 覆盖：Describe（能力 / 游标档位 / 调度探测）、创建（If-None-Match: *）、读回基线、更新（If-Match）、
// 陈旧 If-Match → 412、删除幂等、游标往返（none / ctag / sync-token 视服务器能力而定）、字节级往返。

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/services/workspace/sync/davadapter"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

func realServer(t *testing.T) synctypes.SpokeAdapter {
	t.Helper()
	url := os.Getenv("URMAIL_DAV_TEST_URL")
	user, pass := os.Getenv("URMAIL_DAV_TEST_USER"), os.Getenv("URMAIL_DAV_TEST_PASS")
	if url == "" || user == "" {
		t.Skip("URMAIL_DAV_TEST_URL / _USER / _PASS not set")
	}
	deps := davadapter.Deps{
		Credentials: func(context.Context, synctypes.LinkRef) (davadapter.Credentials, error) {
			return davadapter.Credentials{Username: user, Password: pass}, nil
		},
		Salt: func(int64) []byte { return []byte("integration-salt") },
	}
	if os.Getenv("URMAIL_DAV_TEST_INSECURE") == "1" {
		deps.HTTP = &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}} //nolint:gosec // 仅本地测试容器
	}
	ad, err := davadapter.NewFactory(deps).Open(t.Context(), synctypes.LinkRef{
		SourceID: 1, CollectionID: 1, Owner: synctypes.Owner{TenantID: 1, MailboxID: 1},
		Kind: synctypes.KindCalendar, Endpoint: url, Direction: "both",
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return ad
}

func icsReal(uid, summary string) []byte {
	return []byte(strings.Join([]string{"BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:-//urMail integration//EN", "BEGIN:VEVENT",
		"UID:" + uid, "DTSTAMP:20261201T100000Z", "DTSTART:20261215T090000Z", "DTEND:20261215T100000Z", "SUMMARY:" + summary,
		"X-URMAIL-TEST:keep-me", "BEGIN:VALARM", "ACTION:DISPLAY", "TRIGGER:-PT15M", "DESCRIPTION:r", "END:VALARM",
		"END:VEVENT", "END:VCALENDAR", ""}, "\r\n"))
}

func listAll(t *testing.T, ad synctypes.SpokeAdapter, cursor string) (map[string]string, synctypes.Delta) {
	t.Helper()
	items := map[string]string{}
	var last synctypes.Delta
	for range 200 {
		d, err := ad.Changes(t.Context(), cursor, 50)
		if err != nil {
			t.Fatalf("Changes(%q): %v", cursor, err)
		}
		for _, it := range d.Items {
			items[it.Key] = it.ETag
		}
		last, cursor = d, d.NextCursor
		if !d.HasMore {
			return items, last
		}
	}
	t.Fatal("listing did not terminate")
	return nil, last
}

func TestRealServerDescribeAndRoundTrip(t *testing.T) {
	ad := realServer(t)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()

	caps, err := ad.Describe(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("capabilities: write=%v cursor=%s maxItem=%d sched=%s", caps.CanWrite, caps.CursorKind, caps.MaxItemBytes, caps.Scheduling.Upstream)
	if !caps.CanWrite {
		t.Skip("test collection is read-only for this account")
	}
	if caps.Scheduling.ScheduleStatusInContent || caps.Scheduling.SuppressNotifications {
		t.Fatalf("direct DAV never claims in-content status / notification suppression: %+v", caps.Scheduling)
	}

	// 创建：If-None-Match: *，随机资源名；读回内容作为基线。
	name := fmt.Sprintf("urmail-it-%d.ics", time.Now().UnixNano())
	uid := fmt.Sprintf("it-%d@urmail", time.Now().UnixNano())
	want := icsReal(uid, "Integration")
	created, err := ad.Upsert(ctx, synctypes.UpsertOp{Key: name, Content: want, IfNoneMatch: true, RequestID: "it-1"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if created.Key != name || created.Status != "created" {
		t.Fatalf("create result %+v", created)
	}
	t.Cleanup(func() { _, _ = ad.Delete(context.Background(), synctypes.DeleteOp{Key: name, RequestID: "it-cleanup"}) })

	// 重复创建同一资源名：412 → 同 UID 视为重放成功（幂等），不产生第二份。
	if _, err := ad.Upsert(ctx, synctypes.UpsertOp{Key: name, Content: want, IfNoneMatch: true, RequestID: "it-1"}); err != nil {
		t.Fatalf("replayed create must be idempotent: %v", err)
	}

	// 字节级往返：服务器可能规范化，但 UID / SUMMARY / VALARM / X- 属性必须还在。
	got, err := ad.Fetch(ctx, []string{name})
	if err != nil || len(got) != 1 {
		t.Fatalf("fetch: %v %d", err, len(got))
	}
	for _, must := range []string{"UID:" + uid, "SUMMARY:Integration", "X-URMAIL-TEST:keep-me", "BEGIN:VALARM"} {
		if !bytes.Contains(got[0].Content, []byte(must)) {
			t.Fatalf("server dropped %q:\n%s", must, got[0].Content)
		}
	}

	// 更新：If-Match 当前 ETag。
	upd, err := ad.Upsert(ctx, synctypes.UpsertOp{Key: name, IfMatch: got[0].ETag, Content: icsReal(uid, "Integration v2"), RequestID: "it-2"})
	if err != nil || upd.Status == "" {
		t.Fatalf("update: %v %+v", err, upd)
	}
	// 陈旧 ETag：必须 412 → PRECONDITION_FAILED（或服务器无条件接受则放行，但不得返回其它错误码）。
	_, err = ad.Upsert(ctx, synctypes.UpsertOp{Key: name, IfMatch: got[0].ETag, Content: icsReal(uid, "Integration v3"), RequestID: "it-3"})
	if err != nil && !strings.Contains(err.Error(), "PRECONDITION_FAILED") {
		t.Fatalf("stale If-Match: unexpected error %v", err)
	}

	// 列表 / 游标往返：先全量，再用返回的游标增量，不应出现无关条目。
	items, d := listAll(t, ad, "")
	if _, ok := items[name]; !ok {
		t.Fatalf("created item not listed: %v", items)
	}
	if d.NextCursor != "" {
		if _, d2 := listAll(t, ad, d.NextCursor); d2.CursorReset {
			t.Fatalf("a fresh cursor must not be reset")
		}
	}

	// 删除：幂等。
	cur, _ := ad.Fetch(ctx, []string{name})
	etag := ""
	if len(cur) == 1 {
		etag = cur[0].ETag
	}
	if res, err := ad.Delete(ctx, synctypes.DeleteOp{Key: name, IfMatch: etag, RequestID: "it-4"}); err != nil || res.Status != "deleted" {
		t.Fatalf("delete: %v %+v", err, res)
	}
	if res, err := ad.Delete(ctx, synctypes.DeleteOp{Key: name, RequestID: "it-4"}); err != nil || res.Status != "already_deleted" {
		t.Fatalf("second delete must be idempotent: %v %+v", err, res)
	}
}

// Nextcloud / iCloud 等会对不含 UID 冲突检查的重复 UID 返回 no-uid-conflict：映射为 REJECTED，而不是被当成瞬时错误重试。
func TestRealServerDuplicateUIDIsRejectedNotRetried(t *testing.T) {
	ad := realServer(t)
	caps, err := ad.Describe(t.Context())
	if err != nil || !caps.CanWrite {
		t.Skip("read-only or unreachable")
	}
	uid := fmt.Sprintf("dup-%d@urmail", time.Now().UnixNano())
	a := fmt.Sprintf("urmail-it-a-%d.ics", time.Now().UnixNano())
	b := fmt.Sprintf("urmail-it-b-%d.ics", time.Now().UnixNano())
	if _, err := ad.Upsert(t.Context(), synctypes.UpsertOp{Key: a, Content: icsReal(uid, "A"), IfNoneMatch: true, RequestID: "d-1"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = ad.Delete(context.Background(), synctypes.DeleteOp{Key: a, RequestID: "c-a"})
		_, _ = ad.Delete(context.Background(), synctypes.DeleteOp{Key: b, RequestID: "c-b"})
	})
	_, err = ad.Upsert(t.Context(), synctypes.UpsertOp{Key: b, Content: icsReal(uid, "B"), IfNoneMatch: true, RequestID: "d-2"})
	if err == nil {
		t.Log("server allows duplicate UIDs across resources (no uid-conflict enforcement)")
		return
	}
	var ae *synctypes.AdapterError
	if !asErr(err, &ae) || ae.Code != synctypes.ErrRejected {
		t.Fatalf("expected REJECTED, got %v", err)
	}
}

func asErr(err error, target **synctypes.AdapterError) bool {
	ae, ok := err.(*synctypes.AdapterError)
	if ok {
		*target = ae
	}
	return ok
}
