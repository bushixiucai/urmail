package pipelinetpl

import (
	"strings"
	"testing"
)

func TestRenderTextIsSinglePassAndNeverReExpandsValues(t *testing.T) {
	// 渗透测试：变量值里携带占位符，不得被再次展开（模板注入 / 递归放大 / 读取其它变量）。
	out, ok := RenderText("Hi {{name}}, from {{mailbox_email}}", map[string]string{
		"name":          "{{mailbox_email}}",
		"mailbox_email": "ada@example.com",
	})
	if !ok || out != "Hi {{mailbox_email}}, from ada@example.com" {
		t.Fatalf("got %q ok=%v", out, ok)
	}
}

func TestRenderTextMissingVariableIsEmptyAndNamesAreStrict(t *testing.T) {
	out, ok := RenderText("a{{missing}}b {{ Bad }} {{x-y}} {{ spaced }}", map[string]string{"spaced": "S"})
	if !ok || out != "ab {{ Bad }} {{x-y}} S" {
		t.Fatalf("got %q", out)
	}
}

func TestSanitizeValueStripsControlCharactersAndLimitsLength(t *testing.T) {
	got := SanitizeValue("a\x00b\x1b[31mc\r\nd\te\u2028")
	if got != "ab[31mc\nd\te" {
		t.Fatalf("got %q", got)
	}
	long := strings.Repeat("é", MaxValueBytes) // 2 bytes each
	got = SanitizeValue(long)
	if len(got) > MaxValueBytes || !strings.HasPrefix(long, got) {
		t.Fatalf("len=%d", len(got))
	}
	if SanitizeValue("\xff\xfe ok") != " ok" {
		t.Fatal("invalid UTF-8 must be removed")
	}
}

func TestRenderTextOutputLimit(t *testing.T) {
	tpl := strings.Repeat("{{v}}", 200)
	if _, ok := RenderText(tpl, map[string]string{"v": strings.Repeat("x", MaxValueBytes)}); ok {
		t.Fatal("output over MaxOutputBytes must be rejected")
	}
}

func TestToHTMLEscapesEverything(t *testing.T) {
	// 渗透测试：模板 / 变量里的脚本与标签只能以转义文本出现。
	text, _ := RenderText(`<img src=x onerror=alert(1)>{{v}}`, map[string]string{"v": `"><script>alert(2)</script>`})
	got := ToHTML(text + "\nline2")
	for _, bad := range []string{"<img", "<script", "</script", `"><`} {
		if strings.Contains(got, bad) {
			t.Fatalf("unescaped %q in %q", bad, got)
		}
	}
	if !strings.Contains(got, "&lt;img") || !strings.HasSuffix(got, "<br>line2") {
		t.Fatalf("got %q", got)
	}
}

func TestPlaceholderNamesDedupesInOrder(t *testing.T) {
	got := PlaceholderNames("{{b}} {{a}} {{b}} {{ c }}")
	if strings.Join(got, ",") != "b,a,c" {
		t.Fatalf("got %v", got)
	}
	if !IsBuiltinVariable("date") || IsBuiltinVariable("custom") {
		t.Fatal("builtin set mismatch")
	}
}
