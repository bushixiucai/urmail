package plugincallctx

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
	"time"
)

var testSecret = []byte("control-secret-for-tests-0123456789")

func baseClaims() Claims {
	return Claims{PluginID: "app-x", MailboxID: 7, Principal: PrincipalDelegated, RequestID: "r1", Depth: 1, BodySHA256: BodyHash([]byte("body"))}
}

func TestSignVerifyRoundTrip(t *testing.T) {
	now := time.Now()
	tok, err := Sign(testSecret, baseClaims(), now)
	if err != nil {
		t.Fatal(err)
	}
	c, err := Verify(testSecret, tok, now.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if c.PluginID != "app-x" || c.MailboxID != 7 || c.Principal != PrincipalDelegated || c.Depth != 1 || c.BodySHA256 != BodyHash([]byte("body")) {
		t.Fatalf("claims = %+v", c)
	}
	if c.ExpiresAt-c.IssuedAt != int64(MaxLifetime/time.Second) {
		t.Fatalf("lifetime = %d", c.ExpiresAt-c.IssuedAt)
	}

	// 无邮箱的上下文（同步钩子 / 应用级 job）。
	noMbx := Claims{PluginID: "app-x", SyncHook: true, BodySHA256: "abc"}
	tok, err = Sign(testSecret, noMbx, now)
	if err != nil {
		t.Fatal(err)
	}
	if c, err = Verify(testSecret, tok, now); err != nil || !c.SyncHook || c.MailboxID != 0 {
		t.Fatalf("c=%+v err=%v", c, err)
	}
}

func TestSignRejectsInvalidClaims(t *testing.T) {
	now := time.Now()
	bad := []Claims{
		{MailboxID: 7, Principal: PrincipalDelegated, BodySHA256: "x"},  // 缺插件 ID
		{PluginID: "a", MailboxID: 7, Principal: PrincipalDelegated},    // 缺 body 哈希
		{PluginID: "a", MailboxID: 7, BodySHA256: "x"},                  // 有邮箱无 principal
		{PluginID: "a", Principal: PrincipalDelegated, BodySHA256: "x"}, // 有 principal 无邮箱
		{PluginID: "a", MailboxID: -1, BodySHA256: "x"},                 // 负数
	}
	for i, c := range bad {
		if _, err := Sign(testSecret, c, now); err == nil {
			t.Fatalf("case %d: Sign must reject %+v", i, c)
		}
	}
	if _, err := Sign(nil, baseClaims(), now); err == nil {
		t.Fatal("empty secret must be rejected")
	}
}

func TestSignClampsLifetime(t *testing.T) {
	now := time.Now()
	c := baseClaims()
	c.ExpiresAt = now.Add(time.Hour).Unix()
	tok, err := Sign(testSecret, c, now)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Verify(testSecret, tok, now)
	if err != nil || got.ExpiresAt > now.Add(MaxLifetime).Unix() {
		t.Fatalf("exp=%d err=%v", got.ExpiresAt, err)
	}
}

func TestVerifyRejects(t *testing.T) {
	now := time.Now()
	tok, err := Sign(testSecret, baseClaims(), now)
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		t.Fatalf("token shape: %q", tok)
	}

	if _, err := Verify(testSecret, tok, now.Add(MaxLifetime+time.Second)); !errors.Is(err, ErrExpired) {
		t.Fatalf("expired: %v", err)
	}
	// 签发时间在未来（超出时钟偏差）。
	if _, err := Verify(testSecret, tok, now.Add(-time.Minute)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("future iat: %v", err)
	}
	cases := map[string]string{
		"empty":            "",
		"wrong prefix":     "v2." + parts[1] + "." + parts[2],
		"no mac":           "v1." + parts[1],
		"extra part":       tok + ".x",
		"tampered payload": "v1." + parts[1][:len(parts[1])-2] + "AA." + parts[2],
		"tampered mac":     "v1." + parts[1] + "." + parts[2][:len(parts[2])-1] + "0",
		"oversized":        "v1." + strings.Repeat("a", MaxTokenBytes) + ".00",
		"urp_host style":   "urp_host.app-x.9999999999.abcd",
	}
	for name, tk := range cases {
		if _, err := Verify(testSecret, tk, now); err == nil {
			t.Fatalf("%s must be rejected", name)
		}
	}
	if _, err := Verify([]byte("another-secret-another-secret-xx"), tok, now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("wrong secret: %v", err)
	}
	if _, err := Verify(nil, tok, now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty secret: %v", err)
	}
}

func TestDomainSeparation(t *testing.T) {
	// 同一密钥对相同载荷计算的裸 HMAC（无域前缀）不能冒充调用上下文。
	now := time.Now()
	tok, _ := Sign(testSecret, baseClaims(), now)
	parts := strings.Split(tok, ".")
	forged := "v1." + parts[1] + "." + rawHMAC(testSecret, parts[1])
	if _, err := Verify(testSecret, forged, now); err == nil {
		t.Fatal("HMAC without the domain tag must not verify")
	}
}

func rawHMAC(secret []byte, payload string) string {
	m := hmac.New(sha256.New, secret)
	m.Write([]byte(payload))
	return hex.EncodeToString(m.Sum(nil))
}
