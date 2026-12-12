package catalog

// 前向兼容测试（M0「Catalog 容错测试」，设计 §5.14）。
//
// 结论（由本文件中的测试固化）：
//   - Index / CatalogItem / ReleaseEntry / CatalogCompatibility 均使用 encoding/json 的默认
//     非严格解析，签名后的索引中出现未知的顶层数组（如 packs）、顶层对象/标量
//     （如 future_field）、条目内与 release 内的未知字段时，旧解析一律忽略；
//   - 验签针对的是「原始字节」的 sha256 摘要（canonicalIndexDigest(rawIndex)），不是对
//     解码后的结构体重新序列化，所以未知字段天然参与签名摘要：发布者签名后篡改任何
//     未知字段都会验签失败；同一 sequence 下仅改动未知字段同样会被「序号复用」拦截；
//   - 缓存的是验签通过的原始字节（UpdateSourceSync 写入 rawIndex），未知字段不会在缓存
//     往返中丢失，也就不会让后续重新验签失败。

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

// futureIndexMap 返回一个带有大量「未来字段」的合法索引（以 map 形式便于任意注入）。
func futureIndexMap(seq int64, expires *time.Time) map[string]any {
	base := baseIndex(seq, expires)
	raw, _ := json.Marshal(base)
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		panic(err)
	}
	// 顶层：未知数组、未知对象、未知标量、未知 null。
	m["packs"] = []any{
		map[string]any{
			"id": "contracts.demo", "kind": "contract-pack", "version": "1.0.0",
			"digest":       "sha256:" + "ab12cd34ef56ab12cd34ef56ab12cd34ef56ab12cd34ef56ab12cd34ef56ab12",
			"download_url": "https://catalog.example.com/demo.urpack",
			"nested":       map[string]any{"a": []any{1, 2, 3}},
		},
	}
	m["future_field"] = map[string]any{"enabled": true, "weights": []any{0.5, 1}}
	m["future_scalar"] = "x"
	m["future_null"] = nil
	m["retired_release_digests"] = []any{
		map[string]any{"section": "plugins", "id": "old", "version": "0.1.0", "digest": "sha256:" + "00"},
	}
	// 条目 / release / compatibility 内的未知字段。
	plugins := m["plugins"].([]any)
	item := plugins[0].(map[string]any)
	item["future_item_field"] = []any{"a", "b"}
	rel := item["releases"].([]any)[0].(map[string]any)
	rel["future_release_field"] = map[string]any{"k": "v"}
	rel["compatibility"].(map[string]any)["future_compat_field"] = "^9.0.0"
	return m
}

func publishMap(t *testing.T, env *freshnessEnv, m map[string]any) []byte {
	t.Helper()
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	env.publishRaw(raw)
	return raw
}

// 未知字段不影响解析、验签、防回滚；缓存保持验签通过的原始字节。
func TestSyncIgnoresUnknownIndexFields(t *testing.T) {
	env := newFreshnessEnv(t)
	raw := publishMap(t, env, futureIndexMap(5, inDays(30)))

	idx, err := env.sync()
	if err != nil {
		t.Fatalf("index with unknown arrays/fields must sync: %v", err)
	}
	if idx.Sequence != 5 || idx.ExpiresAt == nil || idx.Publisher != "urmail-official" {
		t.Fatalf("known fields must decode intact: %+v", idx)
	}
	if len(idx.Plugins) != 1 || idx.Plugins[0].ID != "demo" || len(idx.Plugins[0].Releases) != 1 {
		t.Fatalf("known plugin entries must decode intact: %+v", idx.Plugins)
	}
	if got := idx.Plugins[0].Releases[0].Compatibility; got == nil || got.CoreSDK != "^2.0.0" {
		t.Fatalf("known compatibility must decode intact: %+v", got)
	}

	// 缓存逐字节等于验签通过的原始索引：未知字段未丢失，再次验签仍可通过。
	stored, err := env.st.GetSource(context.Background(), env.src.ID)
	if err != nil {
		t.Fatal(err)
	}
	if string(stored.CachedIndex) != string(raw) {
		t.Fatal("cached index must be the exact signature-verified bytes (unknown fields preserved)")
	}
	if err := VerifyIndex(stored.CachedIndex, env.sig, env.src.PublicKeyB64); err != nil {
		t.Fatalf("cached bytes must still verify against the detached signature: %v", err)
	}
	if seq := env.cachedSequence(); seq != 5 {
		t.Fatalf("IndexSequenceOf must ignore unknown fields, got %d", seq)
	}

	// 更新发现不受未知字段影响。
	core := contracts.CurrentCoreContracts("1.3.2")
	ups, err := env.svc.AvailableUpdates(context.Background(),
		[]InstalledSummary{{ID: "demo", Kind: KindPlugin, Version: "1.0.0"}}, core, "")
	if err != nil || len(ups) != 1 || ups[0].Release.Version != "1.1.0" {
		t.Fatalf("update discovery must work with unknown fields: %+v err=%v", ups, err)
	}
}

// 防回滚 / 过期 / 序号复用 / 摘要缺失 在含未知字段的索引上同样生效。
func TestAntiRollbackStillEnforcedWithUnknownFields(t *testing.T) {
	t.Run("sequence rollback", func(t *testing.T) {
		env := newFreshnessEnv(t)
		publishMap(t, env, futureIndexMap(9, inDays(30)))
		if _, err := env.sync(); err != nil {
			t.Fatalf("seq 9: %v", err)
		}
		publishMap(t, env, futureIndexMap(8, inDays(30)))
		if _, err := env.sync(); !errors.Is(err, ErrIndexRollback) {
			t.Fatalf("lower sequence must be a rollback, got %v", err)
		}
		// 同序号同内容 = 幂等重同步；更高序号放行。
		publishMap(t, env, futureIndexMap(9, inDays(30)))
		if _, err := env.sync(); err != nil {
			t.Fatalf("idempotent re-sync: %v", err)
		}
		publishMap(t, env, futureIndexMap(10, inDays(30)))
		if _, err := env.sync(); err != nil {
			t.Fatalf("newer sequence: %v", err)
		}
	})

	t.Run("expired", func(t *testing.T) {
		env := newFreshnessEnv(t)
		publishMap(t, env, futureIndexMap(3, inDays(1)))
		env.setNow(freshnessNow.Add(48 * time.Hour))
		if _, err := env.sync(); !errors.Is(err, ErrIndexExpired) {
			t.Fatalf("expired index with unknown fields must be rejected, got %v", err)
		}
	})

	t.Run("missing digest", func(t *testing.T) {
		env := newFreshnessEnv(t)
		m := futureIndexMap(3, inDays(30))
		rel := m["plugins"].([]any)[0].(map[string]any)["releases"].([]any)[0].(map[string]any)
		rel["digest"] = ""
		publishMap(t, env, m)
		if _, err := env.sync(); !errors.Is(err, ErrDigestMissing) {
			t.Fatalf("release without digest must be rejected, got %v", err)
		}
	})

	t.Run("partial freshness metadata", func(t *testing.T) {
		env := newFreshnessEnv(t)
		m := futureIndexMap(3, inDays(30))
		delete(m, "expires_at")
		publishMap(t, env, m)
		if _, err := env.sync(); !errors.Is(err, ErrInvalidIndex) {
			t.Fatalf("sequence without expires_at must stay invalid, got %v", err)
		}
	})
}

// 「新增字段是否参与签名摘要」：参与——签名覆盖整份原始字节。
func TestUnknownFieldsParticipateInSignatureDigest(t *testing.T) {
	env := newFreshnessEnv(t)
	m := futureIndexMap(4, inDays(30))
	raw, _ := json.Marshal(m)

	// 1) 摘要对未知字段敏感：仅改动 packs 内容，摘要必变。
	m2 := futureIndexMap(4, inDays(30))
	m2["packs"].([]any)[0].(map[string]any)["version"] = "9.9.9"
	raw2, _ := json.Marshal(m2)
	if canonicalIndexDigest(raw) == canonicalIndexDigest(raw2) {
		t.Fatal("canonical digest must cover unknown fields")
	}

	// 2) 签名后篡改未知字段 → 验签失败（发布者签名保护未知字段）。
	env.publishRaw(raw)
	env.mu.Lock()
	env.raw = raw2 // 沿用 raw 的签名，但正文被改动
	env.mu.Unlock()
	if _, err := env.sync(); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("tampered unknown field must fail verification, got %v", err)
	}

	// 3) 同一 sequence 下仅未知字段不同、且都有合法签名：按「序号复用」拒绝。
	env2 := newFreshnessEnv(t)
	env2.publishRaw(raw)
	if _, err := env2.sync(); err != nil {
		t.Fatalf("first publication: %v", err)
	}
	env2.publishRaw(raw2)
	if _, err := env2.sync(); !errors.Is(err, ErrIndexSequenceReused) {
		t.Fatalf("same sequence with different unknown content must be rejected, got %v", err)
	}

	// 4) 解码后的结构体不包含 packs：说明验签不能依赖结构体重新序列化。
	var idx Index
	if err := json.Unmarshal(raw, &idx); err != nil {
		t.Fatal(err)
	}
	reRaw, _ := json.Marshal(idx)
	if canonicalIndexDigest(reRaw) == canonicalIndexDigest(raw) {
		t.Fatal("re-marshaling the decoded Index must lose unknown fields; signature must therefore be verified on raw bytes")
	}
}

// 与新增字段无关的纯签名用例：Sign/Verify 对任意 JSON 字节均成立。
func TestSignVerifyIndependentOfIndexShape(t *testing.T) {
	env := newFreshnessEnv(t)
	raw := []byte(`{"schema_version":1,"sequence":1,"packs":[1,2,3],"zzz":{"a":null}}`)
	sig, err := SignIndex(raw, env.priv)
	if err != nil {
		t.Fatal(err)
	}
	pub := env.priv.Public().(ed25519.PublicKey)
	if err := VerifyIndex(raw, sig, base64.StdEncoding.EncodeToString(pub)); err != nil {
		t.Fatalf("verify: %v", err)
	}
	if err := VerifyIndex(append([]byte{' '}, raw...), sig, base64.StdEncoding.EncodeToString(pub)); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("any byte change (even whitespace) must fail verification, got %v", err)
	}
}

// 严格类型只发生在「已知字段」上：未知字段可以是任意 JSON 形状，
// 已知字段（如 plugins）若类型错误仍会解析失败——这是预期行为，也用于证明解析并非「什么都吞」。
func TestKnownFieldTypeMismatchStillRejected(t *testing.T) {
	env := newFreshnessEnv(t)
	m := futureIndexMap(2, inDays(30))
	m["plugins"] = map[string]any{"not": "an array"}
	publishMap(t, env, m)
	if _, err := env.sync(); err == nil {
		t.Fatal("a known field with the wrong type must still fail decoding")
	}
}

// 真实发布物回归：若兄弟目录 urmail-catalog 在位，其已签名的 index.json 必须能被
// 官方公钥验签并解析（其中已含未知顶层数组 retired_release_digests，是现成的先例）。
func TestRealOfficialIndexParsesWithUnknownFields(t *testing.T) {
	dir := filepath.Join("..", "..", "..", "..", "..", "urmail-catalog")
	raw, err := os.ReadFile(filepath.Join(dir, "index.json"))
	if err != nil {
		t.Skip("sibling urmail-catalog checkout not present")
	}
	sig, err := os.ReadFile(filepath.Join(dir, "index.json.sig"))
	if err != nil {
		t.Skip("index.json.sig not present")
	}
	const officialPub = "RqJggYE8qjuWH+U+s2BDbM/njdu+53cYUXcSOEdssTg=" // 与 plugin.OfficialPublicKeyB64 一致
	if err := VerifyIndex(raw, string(sig), officialPub); err != nil {
		t.Skipf("local index is not signed by the official key (dev checkout): %v", err)
	}
	var idx Index
	if err := json.Unmarshal(raw, &idx); err != nil {
		t.Fatalf("official index must decode: %v", err)
	}
	if idx.Sequence < 1 || idx.ExpiresAt == nil || len(idx.Plugins) == 0 {
		t.Fatalf("unexpected official index shape: seq=%d plugins=%d", idx.Sequence, len(idx.Plugins))
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		t.Fatal(err)
	}
	if _, ok := top["retired_release_digests"]; ok {
		t.Log("official index already carries the unknown top-level array retired_release_digests and is accepted")
	}
}
