//go:build integration_dav

package davadapter_test

// 真实 CardDAV 服务器（Radicale / Nextcloud / SabreDAV 等）夜间集成测试。仅在 `-tags integration_dav` 下编译，
// 默认 CI 不运行。
//
//	URMAIL_CARDDAV_TEST_URL   通讯录集合 URL（https://…/，必须是一个专供测试、可清空的集合）
//	URMAIL_CARDDAV_TEST_USER  / URMAIL_CARDDAV_TEST_PASS  Basic 凭据
//	URMAIL_DAV_TEST_INSECURE=1  接受自签名证书（本地容器）
//
//	go test -tags integration_dav -run RealCardDAV ./internal/services/workspace/sync/davadapter/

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

func realCardDAV(t *testing.T) synctypes.SpokeAdapter {
	t.Helper()
	url := os.Getenv("URMAIL_CARDDAV_TEST_URL")
	user, pass := os.Getenv("URMAIL_CARDDAV_TEST_USER"), os.Getenv("URMAIL_CARDDAV_TEST_PASS")
	if url == "" || user == "" {
		t.Skip("URMAIL_CARDDAV_TEST_URL / _USER / _PASS not set")
	}
	deps := davadapter.Deps{
		Credentials: func(context.Context, synctypes.LinkRef) (davadapter.Credentials, error) {
			return davadapter.Credentials{Username: user, Password: pass}, nil
		},
	}
	if os.Getenv("URMAIL_DAV_TEST_INSECURE") == "1" {
		deps.HTTP = &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}} //nolint:gosec
	}
	ad, err := davadapter.NewFactory(deps).Open(t.Context(), synctypes.LinkRef{
		SourceID: 1, CollectionID: 1, Owner: synctypes.Owner{TenantID: 1, MailboxID: 1},
		Kind: synctypes.KindContacts, Endpoint: url, Direction: "both",
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return ad
}

func vcfReal(uid, fn string) []byte {
	return []byte(strings.Join([]string{"BEGIN:VCARD", "VERSION:3.0", "UID:" + uid, "FN:" + fn, "N:" + fn + ";;;;",
		"EMAIL;TYPE=INTERNET:live@example.com", "X-URMAIL-TEST:keep-me", "END:VCARD", ""}, "\r\n"))
}

func TestRealCardDAVCreateEditDelete(t *testing.T) {
	ad := realCardDAV(t)
	caps, err := ad.Describe(t.Context())
	if err != nil || !caps.CanWrite || caps.VCardVersion != "3.0" {
		t.Fatalf("Describe: %+v %v", caps, err)
	}
	key := fmt.Sprintf("urmail-%016x.vcf", time.Now().UnixNano()&0xffffffff)
	v1 := vcfReal("live-"+key, "Live One")
	res, err := ad.Upsert(t.Context(), synctypes.UpsertOp{Key: key, IfNoneMatch: true, Content: v1})
	if err != nil || res.Status != "created" || res.ETag == "" {
		t.Fatalf("create: %+v %v", res, err)
	}
	v2 := vcfReal("live-"+key, "Live Two")
	res2, err := ad.Upsert(t.Context(), synctypes.UpsertOp{Key: key, IfMatch: res.ETag, Content: v2})
	if err != nil || res2.Status != "updated" {
		t.Fatalf("update: %+v %v", res2, err)
	}
	if got, err := ad.Fetch(t.Context(), []string{key}); err != nil || len(got) != 1 || !bytes.Contains(got[0].Content, []byte("FN:Live Two")) {
		t.Fatalf("fetch: %+v %v", got, err)
	}
	d, err := ad.Delete(t.Context(), synctypes.DeleteOp{Key: key, IfMatch: res2.ETag})
	if err != nil || d.Status != "deleted" {
		t.Fatalf("delete: %+v %v", d, err)
	}
	d, err = ad.Delete(t.Context(), synctypes.DeleteOp{Key: key, IfMatch: res2.ETag})
	if err != nil || d.Status != "already_deleted" {
		t.Fatalf("idempotent delete: %+v %v", d, err)
	}
}
