package declarative

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestParseDueUsesMemberTimezone(t *testing.T) {
	shanghai := LoadLocation("Asia/Shanghai")
	ny := LoadLocation("America/New_York")
	got, ok := ParseDue("2026-12-12", shanghai)
	if !ok || !got.Equal(time.Date(2026, 12, 12, 1, 0, 0, 0, time.UTC)) {
		t.Fatalf("date in Asia/Shanghai = %v ok=%v, want 2026-12-12T01:00Z (09:00 local)", got, ok)
	}
	got, ok = ParseDue("2026-12-12", ny)
	if !ok || !got.Equal(time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC)) {
		t.Fatalf("date in America/New_York = %v, want 14:00Z", got)
	}
	// 日期时间取绝对时刻，与时区无关。
	got, ok = ParseDue("2026-12-12T03:04:05+08:00", ny)
	if !ok || !got.Equal(time.Date(2026, 12, 11, 19, 4, 5, 0, time.UTC)) {
		t.Fatalf("date-time = %v", got)
	}
	for _, bad := range []string{"", "2026-13-40", "yesterday", "2026-12-12 10:00"} {
		if _, ok := ParseDue(bad, time.UTC); ok {
			t.Fatalf("%q must be rejected", bad)
		}
	}
	if LoadLocation("Not/AZone") != time.UTC || LoadLocation("") != time.UTC {
		t.Fatal("an invalid or empty timezone must fall back to UTC")
	}
	if d := FireTime(time.Date(2026, 12, 12, 1, 0, 0, 0, time.UTC), 24*60); !d.Equal(time.Date(2026, 12, 11, 1, 0, 0, 0, time.UTC)) {
		t.Fatalf("FireTime = %v", d)
	}
}

func TestReminderKeyIsStableAndScoped(t *testing.T) {
	base := ReminderKey("local.crm", "r1", "rec", "2026-12-12", 1)
	if base != ReminderKey("local.crm", "r1", "rec", "2026-12-12", 1) || len(base) > 128 {
		t.Fatalf("key must be stable and short: %q", base)
	}
	for name, other := range map[string]string{
		"app":      ReminderKey("local.other", "r1", "rec", "2026-12-12", 1),
		"reminder": ReminderKey("local.crm", "r2", "rec", "2026-12-12", 1),
		"record":   ReminderKey("local.crm", "r1", "rec2", "2026-12-12", 1),
		"due":      ReminderKey("local.crm", "r1", "rec", "2026-12-13", 1),
		"mailbox":  ReminderKey("local.crm", "r1", "rec", "2026-12-12", 2),
	} {
		if other == base {
			t.Fatalf("changing %s must change the key (a reschedule or another recipient needs its own job)", name)
		}
	}
}

func TestRenderTitleIsPlainEscapedText(t *testing.T) {
	data := map[string]any{"customer": "Ali\x00ce\nBob\u202e", "n": 3.0, "ok": true, "nested": map[string]any{"x": 1}, "list": []any{"a"}}
	got := RenderTitle("跟进：{customer} #{n} {ok} {nested} {list} {missing} {customer", data)
	if strings.ContainsAny(got, "\x00\n\u202e") {
		t.Fatalf("control and bidi-format characters must be stripped: %q", got)
	}
	if !strings.HasPrefix(got, "跟进：AliceBob") || !strings.Contains(got, "#3 true") {
		t.Fatalf("rendered = %q", got)
	}
	if strings.Contains(got, "map[") || strings.Contains(got, "[a]") {
		t.Fatalf("non-scalar values must render as empty: %q", got)
	}
	long := RenderTitle("{customer}", map[string]any{"customer": strings.Repeat("长", 1000)})
	if n := len([]rune(long)); n != maxTitleRunes {
		t.Fatalf("title length = %d runes, want %d", n, maxTitleRunes)
	}
	// 记录内容里的占位符不会被二次展开。
	if got := RenderTitle("{a}", map[string]any{"a": "{b}", "b": "SECRET"}); got != "{b}" {
		t.Fatalf("values must not be re-interpolated: %q", got)
	}
}

func mustDoc(t *testing.T, raw string) *document {
	t.Helper()
	d, err := parseDoc(json.RawMessage(raw))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestDocumentStateAndPointers(t *testing.T) {
	d := mustDoc(t, `{"dsl":1,"state":{"a":"x","b":1},"data":{"s":{"kind":"static","items":[{"type":"submit_form"}]}},
	  "root":{"type":"stack","children":[{"type":"button","on_click":[{"type":"submit_form"}]},{"type":"form","id":"f","fields":[{"name":"n"},{"name":"m"}]}]}}`)

	st, err := d.mergeState(map[string]any{"a": "y"})
	if err != nil || st["a"] != "y" || st["b"] != float64(1) {
		t.Fatalf("mergeState = %v err=%v", st, err)
	}
	for name, bad := range map[string]map[string]any{
		"undeclared": {"zzz": 1},
		"object":     {"a": map[string]any{"$ne": 1}},
		"deep array": {"a": []any{[]any{"x"}}},
		"huge":       {"a": strings.Repeat("x", maxScalarBytes+1)},
	} {
		if _, err := d.mergeState(bad); err == nil {
			t.Fatalf("%s state must be rejected", name)
		}
	}
	tooMany := map[string]any{}
	for i := range maxStateKeys + 1 {
		tooMany[string(rune('a'+i%26))+strings.Repeat("k", i/26)] = 1
	}
	if _, err := d.mergeState(tooMany); err == nil {
		t.Fatal("too many state keys must be rejected")
	}

	if act, ok := d.actionAt("/root/children/0/on_click/0"); !ok || act["type"] != "submit_form" {
		t.Fatalf("actionAt = %v ok=%v", act, ok)
	}
	for _, bad := range []string{"", "root", "/root/children/9", "/root/children/-1/on_click/0", "/root/children/00", "/root/children/0/on_click/0/type", "/nope", "/" + strings.Repeat("a/", 50)} {
		if _, ok := d.actionAt(bad); ok {
			t.Fatalf("pointer %q must not resolve", bad)
		}
	}
	if f, ok := d.formFields("f"); !ok || !f["n"] || !f["m"] || len(f) != 2 {
		t.Fatalf("formFields = %v", f)
	}
	if _, ok := d.formFields("g"); ok {
		t.Fatal("unknown form id")
	}
	if src, ok := d.source("s"); !ok || src["kind"] != "static" {
		t.Fatalf("source = %v", src)
	}
}

func TestPlainObjectRejectsHostileShapes(t *testing.T) {
	if !plainObject(map[string]any{"a": "x", "b": 1.0, "c": nil, "d": []any{"x", 2.0}}) {
		t.Fatal("plain values must pass")
	}
	for name, bad := range map[string]map[string]any{
		"nested object": {"a": map[string]any{"b": 1}},
		"proto key":     {"__proto__": 1},
		"empty key":     {"": 1},
		"long key":      {strings.Repeat("k", 65): 1},
	} {
		if plainObject(bad) {
			t.Fatalf("%s must be rejected", name)
		}
	}
}

func TestFormatBoundWidensDateWindows(t *testing.T) {
	from := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	to := from.Add(10 * time.Minute)
	f, tt := formatBound(from, to, kindDate)
	if f != "2026-12-10" || tt != "2026-12-13" {
		t.Fatalf("date bounds = %s..%s", f, tt)
	}
	f, tt = formatBound(from, to, kindDateTime)
	if f != "2026-12-11T12:00:00Z" || tt != "2026-12-11T12:10:00Z" {
		t.Fatalf("date-time bounds = %s..%s", f, tt)
	}
}
