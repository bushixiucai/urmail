package remote

import (
	"errors"
	"testing"
	"time"
)

// 没有主密钥时绝不生成 / 解封签名私钥（fail-closed，不降级为明文落库）。
func TestKeyManagerWithoutMasterKeyFailsClosed(t *testing.T) {
	m := NewKeyManager(nil, nil)
	if _, _, _, err := m.generate(time.Now()); !errors.Is(err, ErrNoMasterKey) {
		t.Fatalf("generate without master key: %v", err)
	}
	if _, err := m.openPrivate("plaintext-looking-seed"); !errors.Is(err, ErrNoMasterKey) {
		t.Fatalf("openPrivate without master key: %v", err)
	}
}
