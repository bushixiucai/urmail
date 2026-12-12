package synctypes

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

// 前端（web/src/features/workspace/sync/sync-api.ts buildSyncConsent）与后端共享同一个摘要定义；
// 任何一侧改动条目 id 或域前缀都必须同时改版本号。这里钉死 m5-v1 的摘要，防止悄悄漂移。
const wantM5V1Digest = "644b6ca72110ce313d2ae550ab2ca2de8239ce3b0b3f2f08d84f1e2af9936b8c"

func TestConsentDigestDefinition(t *testing.T) {
	sum := sha256.Sum256([]byte("urmail.sync.consent:m5-v1:scope,delete_default,undo_10m,trash_30d,notify_attendees"))
	want := hex.EncodeToString(sum[:])
	got, ok := ConsentDigest(ConsentVersionM5V1)
	if !ok || got != want || got != wantM5V1Digest {
		t.Fatalf("digest = %q ok=%v, want %q (pinned %q)", got, ok, want, wantM5V1Digest)
	}
	if _, ok := ConsentDigest("m5-v0"); ok {
		t.Fatal("unknown version must not have a digest")
	}
}

func TestValidConsent(t *testing.T) {
	good, _ := ConsentDigest(ConsentVersionM5V1)
	cases := []struct {
		name, version, sha string
		ok                 bool
	}{
		{"exact", ConsentVersionM5V1, good, true},
		{"uppercase hex", ConsentVersionM5V1, strings.ToUpper(good), true},
		{"unknown version", "m5-v2", good, false},
		{"empty version", "", good, false},
		{"wrong digest", ConsentVersionM5V1, strings.Repeat("a", 64), false},
		{"truncated", ConsentVersionM5V1, good[:63], false},
		{"extended", ConsentVersionM5V1, good + "0", false},
		{"empty digest", ConsentVersionM5V1, "", false},
	}
	for _, c := range cases {
		if got := ValidConsent(c.version, c.sha); got != c.ok {
			t.Errorf("%s: ValidConsent = %v, want %v", c.name, got, c.ok)
		}
	}
	if rec := ConsentRecord(ConsentVersionM5V1, strings.ToUpper(good)); rec != "m5-v1:sha256:"+good {
		t.Fatalf("record = %q", rec)
	}
}

func TestConsentItemsReturnsCopy(t *testing.T) {
	items := ConsentItems(ConsentVersionM5V1)
	if len(items) != 5 {
		t.Fatalf("items = %v", items)
	}
	items[0] = "tampered"
	if ConsentItems(ConsentVersionM5V1)[0] != "scope" {
		t.Fatal("ConsentItems must return a copy")
	}
	if ConsentItems("nope") != nil {
		t.Fatal("unknown version has no items")
	}
}
