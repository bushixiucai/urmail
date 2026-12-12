package sched

import "crypto/sha256"

// 收件人地址哈希盐的共享约定（T2b 调度闸 / 账本 与 T3a ical 补丁器 ParseScheduleStatus 必须同一盐，否则
// 「上游发出了哪些邀请」的证据无法与账本逐收件人对上，单一发送方保证会失效）：
//
//	key  = sha256("urmail.sync.addr-hash.secret.v1\x00" + secret)           // AddrHashKey
//	salt = HMAC-SHA256(key, "urmail.sync.addr-hash.v1|" + <tenantID>)       // TenantSalt / SaltFor
//	hash = sha256(salt || 小写地址)                                         // 由调用方完成
//
// secret 是实例级秘密（router 里即 pluginHostControlSecret(opts)，与 ical 补丁器同源）。
// 任何需要计算收件人哈希的组件（含 davadapter 的 Patcher）都应通过 SaltFunc 取得租户盐，而不是各自再实现一遍派生。

// AddrHashKey 由实例级秘密派生地址哈希主密钥（用于 TenantSalt）。secret 为空时返回 nil。
func AddrHashKey(secret string) []byte {
	if secret == "" {
		return nil
	}
	k := sha256.Sum256([]byte("urmail.sync.addr-hash.secret.v1\x00" + secret))
	return k[:]
}

// SaltFunc 返回「租户 → 地址哈希盐」函数；secret 为空时返回 nil（调用方应视为调度不可用）。
func SaltFunc(secret string) func(tenantID int64) []byte {
	key := AddrHashKey(secret)
	if key == nil {
		return nil
	}
	return func(tenantID int64) []byte { return TenantSalt(key, tenantID) }
}
