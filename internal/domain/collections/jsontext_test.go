package collections

import "testing"

// M1-E 渗透测试回归：jsonb 无法存储、或会让校验与存储不一致的 JSON 文本必须被拒绝。
func TestCheckJSONTextRejectsUnstorableInput(t *testing.T) {
	bad := map[string]string{
		"escaped NUL":           `{"a":"x\u0000y"}`,
		"escaped NUL in key":    `{"a\u0000":1}`,
		"lone high surrogate":   `{"a":"\ud800"}`,
		"lone low surrogate":    `{"a":"\udc00"}`,
		"reversed pair":         `{"a":"\udc00\ud800"}`,
		"high then plain":       `{"a":"\ud83dx"}`,
		"high at end":           `{"a":"abc\ud83d"}`,
		"uppercase hex":         `{"a":"\uD800"}`,
		"invalid utf8":          "{\"a\":\"\xff\"}",
		"invalid utf8 in key":   "{\"\xc3\":1}",
		"escaped backslash+NUL": `{"a":"\\\u0000"}`,
	}
	for name, raw := range bad {
		if err := checkJSONText([]byte(raw)); err == nil {
			t.Errorf("%s: accepted %q", name, raw)
		}
	}
	good := map[string]string{
		"valid pair":            `{"a":"\ud83d\ude00"}`,
		"escaped backslash u":   `{"a":"\\u0000"}`, // 字面量反斜杠 + u0000，不是 NUL
		"plain unicode":         `{"a":"日本語😀"}`,
		"other escapes":         `{"a":"\n\t\"\/\u00e9"}`,
		"truncated not our job": `{"a":"\u12`,
	}
	for name, raw := range good {
		if err := checkJSONText([]byte(raw)); err != nil {
			t.Errorf("%s: rejected %q: %v", name, raw, err)
		}
	}
}
