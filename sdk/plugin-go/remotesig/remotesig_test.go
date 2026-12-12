package remotesig

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

type vectorFile struct {
	Description string   `json:"description"`
	SeedHex     string   `json:"seed_hex"`
	PublicKey   string   `json:"public_key_base64"`
	Vectors     []vector `json:"vectors"`
}

type vector struct {
	Name      string `json:"name"`
	Method    string `json:"method"`
	Target    string `json:"target"`
	AppID     string `json:"app_id"`
	KeyID     string `json:"key_id"`
	Timestamp int64  `json:"timestamp"`
	Nonce     string `json:"nonce"`
	Body      string `json:"body"`
	Canonical string `json:"canonical"`
	Signature string `json:"signature"`
}

const vectorSeedHex = "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f"

func vectorKey(t testing.TB) ed25519.PrivateKey {
	seed, err := hex.DecodeString(vectorSeedHex)
	if err != nil {
		t.Fatal(err)
	}
	return ed25519.NewKeyFromSeed(seed)
}

func buildVectors(t testing.TB) vectorFile {
	priv := vectorKey(t)
	f := vectorFile{
		Description: "urmail-remote-v1 signing test vectors. The private key is derived from seed_hex and is for tests only.",
		SeedHex:     vectorSeedHex,
		PublicKey:   base64.StdEncoding.EncodeToString(priv.Public().(ed25519.PublicKey)),
	}
	ins := []vector{
		{Name: "basic-post", Method: "POST", Target: "/urmail/v1/provider", AppID: "com.example.crm", KeyID: "k1", Timestamp: 1767225600, Nonce: "AAAAAAAAAAAAAAAAAAAAAA", Body: `{"v":1,"op":"list"}`},
		{Name: "empty-body-get", Method: "GET", Target: "/urmail/v1/ping", AppID: "com.example.crm", KeyID: "k1", Timestamp: 1767225601, Nonce: "bm9uY2UtMDEyMzQ1Njc4OQ", Body: ""},
		{Name: "query-and-unicode-body", Method: "post", Target: "/hook/a%20b?x=1&y=2", AppID: "app.two", KeyID: "2026-01", Timestamp: 1767225602, Nonce: "abcdefghijklmnopqrstuvwx-_", Body: `{"text":"你好, urMail"}`},
	}
	for _, in := range ins {
		hdr, err := Sign(priv, SignInput{Method: in.Method, Target: in.Target, AppID: in.AppID, KeyID: in.KeyID, Timestamp: time.Unix(in.Timestamp, 0), Nonce: in.Nonce, Body: []byte(in.Body)})
		if err != nil {
			t.Fatal(err)
		}
		in.Canonical = CanonicalString(in.Method, in.Target, in.AppID, in.KeyID, in.Timestamp, in.Nonce, BodySHA256([]byte(in.Body)))
		in.Signature = hdr.Get(HeaderSignature)
		f.Vectors = append(f.Vectors, in)
	}
	return f
}

// UPDATE_VECTORS=1 go test ./remotesig -run TestVectorsUpToDate 重新生成向量文件。
func TestVectorsUpToDate(t *testing.T) {
	want, _ := json.MarshalIndent(buildVectors(t), "", "  ")
	want = append(want, '\n')
	const path = "testdata/remote_signature_vectors.json"
	if os.Getenv("UPDATE_VECTORS") == "1" {
		if err := os.WriteFile(path, want, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s is stale; run UPDATE_VECTORS=1 go test", path)
	}
}

// 校验向量文件本身：外部语言实现可以用同一份文件。
func TestVectorsVerify(t *testing.T) {
	raw, err := os.ReadFile("testdata/remote_signature_vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var f vectorFile
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	pub, err := ParsePublicKey(f.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range f.Vectors {
		if got := CanonicalString(v.Method, v.Target, v.AppID, v.KeyID, v.Timestamp, v.Nonce, BodySHA256([]byte(v.Body))); got != v.Canonical {
			t.Errorf("%s: canonical mismatch\n%q\n%q", v.Name, got, v.Canonical)
		}
		sig, _ := base64.RawURLEncoding.DecodeString(v.Signature)
		if !ed25519.Verify(pub, []byte(v.Canonical), sig) {
			t.Errorf("%s: signature does not verify", v.Name)
		}
	}
}

type fixture struct {
	priv ed25519.PrivateKey
	v    *Verifier
	now  time.Time
}

func newFixture(t *testing.T) *fixture {
	priv := vectorKey(t)
	f := &fixture{priv: priv, now: time.Unix(1767225600, 0)}
	f.v = &Verifier{
		AppID: "com.example.crm",
		Keys:  StaticKeys(map[string]ed25519.PublicKey{"k1": priv.Public().(ed25519.PublicKey)}),
		Now:   func() time.Time { return f.now },
	}
	return f
}

func (f *fixture) sign(t *testing.T, body string) http.Header {
	h, err := Sign(f.priv, SignInput{Method: "POST", Target: "/urmail/v1/provider", AppID: "com.example.crm", KeyID: "k1", Timestamp: f.now, Body: []byte(body)})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestVerifyRoundTrip(t *testing.T) {
	f := newFixture(t)
	h := f.sign(t, `{"a":1}`)
	res, err := f.v.Verify("POST", "/urmail/v1/provider", h, []byte(`{"a":1}`))
	if err != nil || res.KeyID != "k1" || res.AppID != "com.example.crm" {
		t.Fatalf("unexpected: %+v %v", res, err)
	}
}

func TestVerifyRejects(t *testing.T) {
	f := newFixture(t)
	body := `{"a":1}`
	check := func(name string, want error, mutate func(h http.Header, method, target *string, body *string)) {
		t.Helper()
		h := f.sign(t, body)
		method, target, b := "POST", "/urmail/v1/provider", body
		mutate(h, &method, &target, &b)
		// 每个子用例使用全新的验签器，避免 nonce 相互影响。
		v := &Verifier{AppID: f.v.AppID, Keys: f.v.Keys, Now: f.v.Now}
		if _, err := v.Verify(method, target, h, []byte(b)); !errors.Is(err, want) {
			t.Errorf("%s: err = %v, want %v", name, err, want)
		}
	}
	check("tampered body", ErrBodyMismatch, func(h http.Header, _, _ *string, b *string) { *b = `{"a":2}` })
	check("tampered body with fixed digest", ErrBadSignature, func(h http.Header, _, _ *string, b *string) {
		*b = `{"a":2}`
		h.Set(HeaderContentSHA256, BodySHA256([]byte(*b)))
	})
	check("tampered path", ErrBadSignature, func(h http.Header, _, target *string, _ *string) { *target = "/urmail/v1/other" })
	check("tampered query", ErrBadSignature, func(h http.Header, _, target *string, _ *string) { *target += "?x=1" })
	check("tampered method", ErrBadSignature, func(h http.Header, method, _ *string, _ *string) { *method = "PUT" })
	check("tampered timestamp", ErrBadSignature, func(h http.Header, _, _ *string, _ *string) {
		h.Set(HeaderTimestamp, strconv.FormatInt(f.now.Unix()+1, 10))
	})
	check("tampered nonce", ErrBadSignature, func(h http.Header, _, _ *string, _ *string) { h.Set(HeaderNonce, "BBBBBBBBBBBBBBBBBBBBBB") })
	check("tampered key id swap", ErrUnknownKey, func(h http.Header, _, _ *string, _ *string) { h.Set(HeaderKeyID, "k2") })
	check("other app", ErrAppMismatch, func(h http.Header, _, _ *string, _ *string) { h.Set(HeaderApp, "com.evil") })
	check("bad signature bytes", ErrBadSignature, func(h http.Header, _, _ *string, _ *string) {
		sig, _ := base64.RawURLEncoding.DecodeString(h.Get(HeaderSignature))
		sig[0] ^= 1
		h.Set(HeaderSignature, base64.RawURLEncoding.EncodeToString(sig))
	})
	check("truncated signature", ErrMissingHeader, func(h http.Header, _, _ *string, _ *string) { h.Set(HeaderSignature, "abc") })
	for _, name := range []string{HeaderKeyID, HeaderApp, HeaderTimestamp, HeaderNonce, HeaderContentSHA256, HeaderSignature} {
		name := name
		check("missing "+name, ErrMissingHeader, func(h http.Header, _, _ *string, _ *string) { h.Del(name) })
	}
	check("lowercase method", ErrBadSignature, func(h http.Header, method, _ *string, _ *string) { *method = "post" })
	for _, name := range []string{HeaderKeyID, HeaderApp, HeaderTimestamp, HeaderNonce, HeaderContentSHA256, HeaderSignature} {
		name := name
		check("duplicated "+name, ErrMissingHeader, func(h http.Header, _, _ *string, _ *string) { h.Add(name, h.Get(name)) })
	}
	check("short nonce", ErrMissingHeader, func(h http.Header, _, _ *string, _ *string) { h.Set(HeaderNonce, "abc") })
	check("non-numeric timestamp", ErrMissingHeader, func(h http.Header, _, _ *string, _ *string) { h.Set(HeaderTimestamp, "yesterday") })
}

func TestVerifyWindowAndReplay(t *testing.T) {
	f := newFixture(t)
	h := f.sign(t, "x")
	if _, err := f.v.Verify("POST", "/urmail/v1/provider", h, []byte("x")); err != nil {
		t.Fatal(err)
	}
	// 同一 nonce 重放。
	if _, err := f.v.Verify("POST", "/urmail/v1/provider", h, []byte("x")); !errors.Is(err, ErrReplay) {
		t.Fatalf("replay err = %v", err)
	}
	// 过期 / 未来。
	for _, delta := range []time.Duration{61 * time.Second, -61 * time.Second, 24 * time.Hour} {
		f2 := newFixture(t)
		h := f2.sign(t, "x")
		f2.now = f2.now.Add(delta)
		if _, err := f2.v.Verify("POST", "/urmail/v1/provider", h, []byte("x")); !errors.Is(err, ErrStale) {
			t.Errorf("delta %s: err = %v, want ErrStale", delta, err)
		}
	}
	// 窗口内偏差可接受；窗口配置被 MaxWindow 封顶。
	f3 := newFixture(t)
	f3.v.Window = time.Hour
	h3 := f3.sign(t, "x")
	f3.now = f3.now.Add(59 * time.Second)
	if _, err := f3.v.Verify("POST", "/urmail/v1/provider", h3, []byte("x")); err != nil {
		t.Fatalf("within window: %v", err)
	}
	f4 := newFixture(t)
	f4.v.Window = time.Hour
	h4 := f4.sign(t, "x")
	f4.now = f4.now.Add(2 * time.Minute)
	if _, err := f4.v.Verify("POST", "/urmail/v1/provider", h4, []byte("x")); !errors.Is(err, ErrStale) {
		t.Fatalf("window must be capped at 60s, got %v", err)
	}
}

func TestInvalidSignatureDoesNotConsumeNonce(t *testing.T) {
	f := newFixture(t)
	h := f.sign(t, "x")
	bad := h.Clone()
	sig, _ := base64.RawURLEncoding.DecodeString(bad.Get(HeaderSignature))
	sig[1] ^= 1
	bad.Set(HeaderSignature, base64.RawURLEncoding.EncodeToString(sig))
	if _, err := f.v.Verify("POST", "/urmail/v1/provider", bad, []byte("x")); !errors.Is(err, ErrBadSignature) {
		t.Fatal(err)
	}
	if _, err := f.v.Verify("POST", "/urmail/v1/provider", h, []byte("x")); err != nil {
		t.Fatalf("genuine request must still pass: %v", err)
	}
}

func TestKeyRotationOverlap(t *testing.T) {
	f := newFixture(t)
	seed2 := bytes.Repeat([]byte{7}, ed25519.SeedSize)
	priv2 := ed25519.NewKeyFromSeed(seed2)
	f.v.Keys = StaticKeys(map[string]ed25519.PublicKey{
		"k1": f.priv.Public().(ed25519.PublicKey),
		"k2": priv2.Public().(ed25519.PublicKey),
	})
	for _, c := range []struct {
		key  ed25519.PrivateKey
		id   string
		fail bool
	}{{f.priv, "k1", false}, {priv2, "k2", false}, {priv2, "k1", true}, {f.priv, "k2", true}} {
		h, _ := Sign(c.key, SignInput{Method: "POST", Target: "/x", AppID: "com.example.crm", KeyID: c.id, Timestamp: f.now})
		_, err := f.v.Verify("POST", "/x", h, nil)
		if c.fail != (err != nil) {
			t.Errorf("key %s: err=%v fail=%v", c.id, err, c.fail)
		}
	}
}

func TestVerifyRequestRestoresBodyAndLimits(t *testing.T) {
	f := newFixture(t)
	body := strings.Repeat("a", 100)
	r := httptest.NewRequest("POST", "/urmail/v1/provider", strings.NewReader(body))
	for k, vs := range f.sign(t, body) {
		r.Header[k] = vs
	}
	got, _, err := f.v.VerifyRequest(r)
	if err != nil || string(got) != body {
		t.Fatalf("VerifyRequest: %v", err)
	}
	again := make([]byte, 200)
	n, _ := r.Body.Read(again)
	if string(again[:n]) != body {
		t.Fatal("body was not restored")
	}
	f.v.MaxBodyBytes = 10
	r2 := httptest.NewRequest("POST", "/urmail/v1/provider", strings.NewReader(body))
	if _, _, err := f.v.VerifyRequest(r2); !errors.Is(err, ErrBodyTooLarge) {
		t.Fatalf("err = %v", err)
	}
}

func TestSignInputValidation(t *testing.T) {
	priv := vectorKey(t)
	for _, in := range []SignInput{
		{Target: "/x", AppID: "a", KeyID: "k"},
		{Method: "POST", Target: "x", AppID: "a", KeyID: "k"},
		{Method: "POST", Target: "/x", KeyID: "k"},
		{Method: "POST", Target: "/x", AppID: "a"},
		{Method: "POST", Target: "/x", AppID: "a", KeyID: "k", Nonce: "short"},
	} {
		if _, err := Sign(priv, in); err == nil {
			t.Errorf("Sign(%+v) must fail", in)
		}
	}
	if _, err := Sign(nil, SignInput{Method: "POST", Target: "/x", AppID: "a", KeyID: "k"}); err == nil {
		t.Error("nil key must fail")
	}
}

func TestParsePublicKey(t *testing.T) {
	pub := vectorKey(t).Public().(ed25519.PublicKey)
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		got, err := ParsePublicKey(enc.EncodeToString(pub))
		if err != nil || !bytes.Equal(got, pub) {
			t.Errorf("ParsePublicKey: %v", err)
		}
	}
	for _, bad := range []string{"", "abc", base64.StdEncoding.EncodeToString([]byte("short"))} {
		if _, err := ParsePublicKey(bad); err == nil {
			t.Errorf("ParsePublicKey(%q) must fail", bad)
		}
	}
}
