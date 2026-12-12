package appext

import (
	"testing"
	"time"
)

func mustCron(t *testing.T, expr, tz string) *CronSchedule {
	t.Helper()
	s, err := ParseCron(expr, tz)
	if err != nil {
		t.Fatalf("ParseCron(%q, %q): %v", expr, tz, err)
	}
	return s
}

func TestCronNext(t *testing.T) {
	utc := func(s string) time.Time {
		v, err := time.Parse("2006-01-02 15:04", s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	cases := []struct {
		expr, from, want string
	}{
		{"*/15 * * * *", "2026-03-01 10:07", "2026-03-01 10:15"},
		{"0 9 * * *", "2026-03-01 09:00", "2026-03-02 09:00"}, // 严格晚于 from
		{"30 2 29 2 *", "2026-03-01 00:00", "2028-02-29 02:30"},
		{"0 0 * * mon", "2026-03-01 00:00", "2026-03-02 00:00"}, // 2026-03-01 是周日
		{"0 12 1,15 * *", "2026-03-02 00:00", "2026-03-15 12:00"},
		{"5-10/2 * * * *", "2026-03-01 10:00", "2026-03-01 10:05"},
		{"0 0 * jan-mar *", "2026-04-01 00:00", "2027-01-01 00:00"},
		{"0 8 * * 7", "2026-03-01 09:00", "2026-03-08 08:00"}, // 7 = 周日
		// 日与周都被限定时取「或」：每月 13 日或周五。
		{"0 0 13 * fri", "2026-03-01 00:00", "2026-03-06 00:00"},
	}
	for _, c := range cases {
		got, ok := mustCron(t, c.expr, "").Next(utc(c.from))
		if !ok || !got.Equal(utc(c.want)) {
			t.Errorf("%q after %s = %v (ok=%v), want %s", c.expr, c.from, got, ok, c.want)
		}
	}
}

func TestCronTimeZone(t *testing.T) {
	s := mustCron(t, "0 9 * * *", "Asia/Shanghai")
	from := time.Date(2026, 3, 1, 0, 30, 0, 0, time.UTC) // 08:30 上海
	got, ok := s.Next(from)
	if !ok || !got.Equal(time.Date(2026, 3, 1, 1, 0, 0, 0, time.UTC)) {
		t.Fatalf("Next = %v (ok=%v), want 2026-03-01T01:00Z (09:00 Shanghai)", got, ok)
	}
	if s.Location().String() != "Asia/Shanghai" {
		t.Fatalf("location = %s", s.Location())
	}
}

func TestCronRejectsInvalid(t *testing.T) {
	for _, expr := range []string{
		"", "* * * *", "* * * * * *", "60 * * * *", "* 24 * * *", "* * 0 * *", "* * 32 * *", "* * * 13 *",
		"* * * * 8", "*/0 * * * *", "5-1 * * * *", "a * * * *", "@daily", "*/x * * * *",
	} {
		if _, err := ParseCron(expr, ""); err == nil {
			t.Errorf("ParseCron(%q) unexpectedly succeeded", expr)
		}
	}
	if _, err := ParseCron("* * * * *", "Mars/Olympus"); err == nil {
		t.Error("unknown time zone must be rejected")
	}
	// 永远不会触发的日期（2 月 31 日）不能让 Next 死循环。
	if _, ok := mustCron(t, "0 0 31 2 *", "").Next(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)); ok {
		t.Error("Feb 31 must never fire")
	}
}
