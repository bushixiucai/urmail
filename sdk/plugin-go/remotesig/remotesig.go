// Package remotesig 实现 urMail「远程 Provider」出站请求的 Ed25519 签名与验签（M3）。
//
// 核心（urmaild）向应用声明的远程 HTTPS 服务发起调用时，会为每个请求附加下列头，
// 远程服务用应用公钥验证后才应处理请求：
//
//	X-Urmail-Key-Id          签名密钥 ID（支持轮换：轮换宽限期内核心可能使用新旧两把密钥之一）
//	X-Urmail-App             应用 ID（必须等于你的应用，防止跨应用重放）
//	X-Urmail-Timestamp       Unix 秒
//	X-Urmail-Nonce           16~64 字符的 base64url 随机串，60 秒窗口内唯一
//	X-Urmail-Content-SHA256  请求体 SHA-256（十六进制小写）
//	X-Urmail-Signature       Ed25519 签名（base64url，无填充）
//
// 被签名的规范字符串（以 "\n" 连接，无尾部换行）：
//
//	urmail-remote-v1
//	<METHOD 大写>
//	<请求目标：路径，若有查询串则带 ?query>
//	<app id>
//	<key id>
//	<timestamp>
//	<nonce>
//	<body sha256 hex>
//
// 验签方必须：校验 key id 已知、app id 匹配、|now-timestamp| ≤ 60s、body 摘要与实际请求体一致、
// 签名有效，并在窗口内拒绝重复 nonce。本包的 Verifier 全部实现了这些步骤。
package remotesig

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 请求头名称。
const (
	HeaderKeyID         = "X-Urmail-Key-Id"
	HeaderApp           = "X-Urmail-App"
	HeaderTimestamp     = "X-Urmail-Timestamp"
	HeaderNonce         = "X-Urmail-Nonce"
	HeaderContentSHA256 = "X-Urmail-Content-SHA256"
	HeaderSignature     = "X-Urmail-Signature"
)

const (
	// Version 是规范字符串的域分离前缀。
	Version = "urmail-remote-v1"
	// MaxWindow 是允许的最大时间窗口（重放窗口 ≤ 60 秒）。
	MaxWindow = 60 * time.Second
	// DefaultMaxBodyBytes 是 VerifyRequest 读取请求体的默认上限。
	DefaultMaxBodyBytes int64 = 8 << 20

	minNonceLen   = 16
	maxNonceLen   = 64
	maxNonceCache = 100000
)

// 验签错误。对外响应时统一回 401，不要把具体原因回显给调用方。
var (
	ErrMissingHeader = errors.New("remotesig: missing or malformed signature header")
	ErrUnknownKey    = errors.New("remotesig: unknown key id")
	ErrAppMismatch   = errors.New("remotesig: app id mismatch")
	ErrStale         = errors.New("remotesig: timestamp outside the replay window")
	ErrBodyMismatch  = errors.New("remotesig: body digest mismatch")
	ErrBadSignature  = errors.New("remotesig: signature verification failed")
	ErrReplay        = errors.New("remotesig: nonce was already used")
	ErrBodyTooLarge  = errors.New("remotesig: request body too large")
)

// SignInput 是签名输入。
type SignInput struct {
	Method string
	// Target 是请求目标：URL 的路径（带转义）与可选 ?query，例如 "/urmail/v1/provider"。
	Target    string
	AppID     string
	KeyID     string
	Timestamp time.Time
	// Nonce 为空时自动生成 16 字节随机数。
	Nonce string
	Body  []byte
}

// BodySHA256 返回请求体的十六进制小写 SHA-256。
func BodySHA256(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// CanonicalString 返回被签名的规范字符串。
func CanonicalString(method, target, appID, keyID string, ts int64, nonce, bodySHA256 string) string {
	return strings.Join([]string{
		Version,
		strings.ToUpper(method),
		target,
		appID,
		keyID,
		strconv.FormatInt(ts, 10),
		nonce,
		bodySHA256,
	}, "\n")
}

// NewNonce 生成 16 字节随机 nonce（base64url，22 字符）。
func NewNonce() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

// Sign 为请求生成签名头。
func Sign(priv ed25519.PrivateKey, in SignInput) (http.Header, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return nil, errors.New("remotesig: invalid private key")
	}
	if in.AppID == "" || in.KeyID == "" || in.Method == "" || !strings.HasPrefix(in.Target, "/") {
		return nil, errors.New("remotesig: method, target, app id and key id are required")
	}
	nonce := in.Nonce
	if nonce == "" {
		var err error
		if nonce, err = NewNonce(); err != nil {
			return nil, err
		}
	}
	if !validNonce(nonce) {
		return nil, errors.New("remotesig: invalid nonce")
	}
	ts := in.Timestamp.Unix()
	digest := BodySHA256(in.Body)
	msg := CanonicalString(in.Method, in.Target, in.AppID, in.KeyID, ts, nonce, digest)
	sig := ed25519.Sign(priv, []byte(msg))
	h := http.Header{}
	h.Set(HeaderKeyID, in.KeyID)
	h.Set(HeaderApp, in.AppID)
	h.Set(HeaderTimestamp, strconv.FormatInt(ts, 10))
	h.Set(HeaderNonce, nonce)
	h.Set(HeaderContentSHA256, digest)
	h.Set(HeaderSignature, base64.RawURLEncoding.EncodeToString(sig))
	return h, nil
}

func validNonce(n string) bool {
	if len(n) < minNonceLen || len(n) > maxNonceLen {
		return false
	}
	for i := 0; i < len(n); i++ {
		c := n[i]
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

var signedHeaders = []string{HeaderKeyID, HeaderApp, HeaderTimestamp, HeaderNonce, HeaderContentSHA256, HeaderSignature}

// Verified 是验签成功的结果。
type Verified struct {
	KeyID     string
	AppID     string
	Timestamp time.Time
	Nonce     string
}

// Verifier 验证核心发来的请求。并发安全；一个应用一个实例。
type Verifier struct {
	// AppID 是你的应用 ID；请求头里的 X-Urmail-App 必须与之相等。
	AppID string
	// Keys 按 key id 返回公钥。轮换期间可同时返回新旧两把。
	Keys func(keyID string) (ed25519.PublicKey, bool)
	// Window 是允许的时间偏差，默认且最大 60 秒。
	Window time.Duration
	// Now 可替换时钟（测试用）。
	Now func() time.Time
	// MaxBodyBytes 限制 VerifyRequest 读取的请求体大小，默认 8 MiB。
	MaxBodyBytes int64

	mu        sync.Mutex
	nonces    map[string]time.Time
	lastSweep time.Time
}

// StaticKeys 把固定的 keyID → 公钥表适配为 Verifier.Keys。
func StaticKeys(keys map[string]ed25519.PublicKey) func(string) (ed25519.PublicKey, bool) {
	return func(id string) (ed25519.PublicKey, bool) {
		k, ok := keys[id]
		return k, ok && len(k) == ed25519.PublicKeySize
	}
}

// ParsePublicKey 解析 base64（标准或 URL，带或不带填充）编码的 32 字节 Ed25519 公钥。
func ParsePublicKey(s string) (ed25519.PublicKey, error) {
	s = strings.TrimSpace(s)
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil && len(b) == ed25519.PublicKeySize {
			return ed25519.PublicKey(b), nil
		}
	}
	return nil, errors.New("remotesig: invalid public key")
}

func (v *Verifier) window() time.Duration {
	if v.Window <= 0 || v.Window > MaxWindow {
		return MaxWindow
	}
	return v.Window
}

func (v *Verifier) now() time.Time {
	if v.Now != nil {
		return v.Now()
	}
	return time.Now()
}

// Verify 验证一次请求。method / target 为服务端看到的实际值（target 用 r.URL.RequestURI()）。
func (v *Verifier) Verify(method, target string, h http.Header, body []byte) (*Verified, error) {
	// 签名头只能出现一次：重复值会让「验签方读到的」与「应用其它代码读到的」不一致（头走私）。
	for _, name := range signedHeaders {
		if len(h.Values(name)) > 1 {
			return nil, ErrMissingHeader
		}
	}
	// HTTP 方法区分大小写：核心只会发出大写方法，小写 / 混合写法一律不是合法的已签名请求。
	if method == "" || method != strings.ToUpper(method) {
		return nil, ErrBadSignature
	}
	keyID := h.Get(HeaderKeyID)
	appID := h.Get(HeaderApp)
	tsRaw := h.Get(HeaderTimestamp)
	nonce := h.Get(HeaderNonce)
	digest := strings.ToLower(h.Get(HeaderContentSHA256))
	sigRaw := h.Get(HeaderSignature)
	if keyID == "" || appID == "" || tsRaw == "" || nonce == "" || digest == "" || sigRaw == "" || !validNonce(nonce) {
		return nil, ErrMissingHeader
	}
	ts, err := strconv.ParseInt(tsRaw, 10, 64)
	if err != nil {
		return nil, ErrMissingHeader
	}
	sig, err := base64.RawURLEncoding.DecodeString(sigRaw)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return nil, ErrMissingHeader
	}
	if v.Keys == nil {
		return nil, ErrUnknownKey
	}
	pub, ok := v.Keys(keyID)
	if !ok || len(pub) != ed25519.PublicKeySize {
		return nil, ErrUnknownKey
	}
	if v.AppID == "" || subtle.ConstantTimeCompare([]byte(appID), []byte(v.AppID)) != 1 {
		return nil, ErrAppMismatch
	}
	now := v.now()
	issued := time.Unix(ts, 0)
	if d := now.Sub(issued); d > v.window() || d < -v.window() {
		return nil, ErrStale
	}
	actual := BodySHA256(body)
	if subtle.ConstantTimeCompare([]byte(actual), []byte(digest)) != 1 {
		return nil, ErrBodyMismatch
	}
	msg := CanonicalString(method, target, appID, keyID, ts, nonce, digest)
	if !ed25519.Verify(pub, []byte(msg), sig) {
		return nil, ErrBadSignature
	}
	// 只有签名有效的请求才占用 nonce，避免攻击者用伪造请求塞满缓存。
	if !v.claimNonce(keyID+"\x00"+nonce, now) {
		return nil, ErrReplay
	}
	return &Verified{KeyID: keyID, AppID: appID, Timestamp: issued, Nonce: nonce}, nil
}

func (v *Verifier) claimNonce(key string, now time.Time) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.nonces == nil {
		v.nonces = make(map[string]time.Time)
	}
	if now.Sub(v.lastSweep) > v.window() || len(v.nonces) >= maxNonceCache/2 {
		for k, exp := range v.nonces {
			if now.After(exp) {
				delete(v.nonces, k)
			}
		}
		v.lastSweep = now
	}
	if exp, seen := v.nonces[key]; seen && !now.After(exp) {
		return false
	}
	if len(v.nonces) >= maxNonceCache {
		return false // 缓存被打满时宁可拒绝（fail closed）。
	}
	v.nonces[key] = now.Add(2*v.window() + time.Second)
	return true
}

// VerifyRequest 读取（并限制）请求体后验签，成功时把请求体放回 r.Body 供后续处理器读取。
func (v *Verifier) VerifyRequest(r *http.Request) ([]byte, *Verified, error) {
	limit := v.MaxBodyBytes
	if limit <= 0 {
		limit = DefaultMaxBodyBytes
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		return nil, nil, err
	}
	if int64(len(body)) > limit {
		return nil, nil, ErrBodyTooLarge
	}
	ver, err := v.Verify(r.Method, r.URL.RequestURI(), r.Header, body)
	if err != nil {
		return nil, nil, err
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	return body, ver, nil
}
