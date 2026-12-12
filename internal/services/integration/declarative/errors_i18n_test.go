package declarative

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// 数据面对外的每个错误码都必须在 zh-CN 与 en 里有 error.<CODE> 文案（前端按 error.<CODE> 翻译）。
func TestEveryErrorCodeHasLocaleText(t *testing.T) {
	src, err := os.ReadFile("errors.go")
	if err != nil {
		t.Fatal(err)
	}
	codes := regexp.MustCompile(`(?m)^\s*Code\w+\s*=\s*"([A-Z][A-Z0-9_]+)"`).FindAllStringSubmatch(string(src), -1)
	if len(codes) < 10 {
		t.Fatalf("found only %d codes in errors.go; the pattern is stale", len(codes))
	}
	extra := []string{"INVALID_PLUGIN_ID", "REQUEST_BODY_TOO_LARGE"} // runtime.go / handlers 里直接写出的码
	for _, locale := range []string{"en.json", "zh-CN.json"} {
		raw, err := os.ReadFile(filepath.Join("..", "..", "..", "i18n", "locales", locale))
		if err != nil {
			t.Fatal(err)
		}
		var msgs map[string]string
		if err := json.Unmarshal(raw, &msgs); err != nil {
			t.Fatal(err)
		}
		check := func(code string) {
			if msgs["error."+code] == "" {
				t.Errorf("%s: missing error.%s", locale, code)
			}
		}
		for _, c := range codes {
			check(c[1])
		}
		for _, c := range extra {
			check(c)
		}
	}
}
