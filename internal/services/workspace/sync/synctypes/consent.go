package synctypes

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"strings"
)

// 开启「允许回写」的同意文本版本（设计 §17.1、C.5 登记）。
//
// 同意的是哪一版说明，由 {version, sha256} 记录：前端把同意对话框里的五条说明各对应一个稳定 id，
// sha256 对「urmail.sync.consent:<version>:<id1,id2,…>」计算，与界面语言无关。
// 后端是该哈希的权威：只接受已知版本、且摘要与服务端计算值一致的同意；
// 通过校验的同意以 "<version>:sha256:<hex>" 存入 workspace.dav_sources.writable_consent。
const (
	// ConsentVersionM5V1 是 2.7.0 的同意文本版本。
	ConsentVersionM5V1 = "m5-v1"
	consentDomain      = "urmail.sync.consent"
)

// consentVersions 是服务端认可的同意文本版本及其条目 id 列表（有序；改动任何一项即须新增版本号）。
var consentVersions = map[string][]string{
	ConsentVersionM5V1: {"scope", "delete_default", "undo_10m", "trash_30d", "notify_attendees"},
}

// ConsentItems 返回某版本同意文本的条目 id 列表（未知版本返回 nil；返回副本）。
func ConsentItems(version string) []string {
	items := consentVersions[version]
	if items == nil {
		return nil
	}
	return append([]string(nil), items...)
}

// ConsentDigest 返回某版本同意文本的期望 sha256（小写十六进制）；未知版本 ok=false。
func ConsentDigest(version string) (digest string, ok bool) {
	items, found := consentVersions[version]
	if !found {
		return "", false
	}
	sum := sha256.Sum256([]byte(consentDomain + ":" + version + ":" + strings.Join(items, ",")))
	return hex.EncodeToString(sum[:]), true
}

// ValidConsent 校验客户端提交的 {version, sha256}：版本已知，且摘要与服务端计算值一致（不区分十六进制大小写）。
func ValidConsent(version, sha256Hex string) bool {
	want, ok := ConsentDigest(version)
	if !ok {
		return false
	}
	got := strings.ToLower(strings.TrimSpace(sha256Hex))
	return len(got) == len(want) && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

// ConsentRecord 返回写入 writable_consent 的规范形态 "<version>:sha256:<hex>"。
func ConsentRecord(version, sha256Hex string) string {
	return version + ":sha256:" + strings.ToLower(strings.TrimSpace(sha256Hex))
}
