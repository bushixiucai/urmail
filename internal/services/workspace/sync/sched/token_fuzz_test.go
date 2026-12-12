package sched

import (
	"encoding/base64"
	"testing"
)

// FuzzConfirmTokenMaterial：任意令牌 / UID / RID / op 组合下的哈希派生不得 panic，
// 且输出长度固定为 32 字节（sha256）。
//
//	go test -run '^$' -fuzz FuzzConfirmTokenMaterial -fuzztime 30s ./internal/services/workspace/sync/sched/
func FuzzConfirmTokenMaterial(f *testing.F) {
	f.Add("tok", "uid@x", "", "update")
	f.Add("", "", "", "")
	f.Add(string(make([]byte, 64)), "uid\x00evil", "RID\r\nINJECT", "create")
	f.Add(base64.RawURLEncoding.EncodeToString(make([]byte, 32)), "a@b.c", "20260101T000000Z", "delete")
	f.Fuzz(func(t *testing.T, token, uid, rid, op string) {
		if len(token) > 8<<10 || len(uid) > 4<<10 || len(rid) > 4<<10 {
			return
		}
		h := rowTokenHash(token, uid, rid, Op(op))
		if len(h) != 32 {
			t.Fatalf("hash len=%d", len(h))
		}
		_ = DeriveUID(token, 0)
		_ = DeriveUID(token, 1)
	})
}
