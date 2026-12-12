package syncpatch

import (
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/domain/collab"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
	"github.com/bushixiucai/urmail/internal/testsupport/davfixture"
)

func sampleRaw(t testing.TB, file string) []byte {
	t.Helper()
	for _, s := range calSamples(t) {
		if s.File == file {
			return s.Raw
		}
	}
	t.Fatalf("no sample %s", file)
	return nil
}

type patched struct {
	base, local, got collab.Event
	raw, baseRaw     []byte
	out              synctypes.PatchOutput
}

// patchSample 读取语料样本、对基线模型施加 mutate，并执行 Patch。
func patchSample(t testing.TB, file, class string, self []string, mutate func(*collab.Event)) (patched, error) {
	t.Helper()
	raw := sampleRaw(t, file)
	base := parseOne(t, raw)
	local := base
	local.Attendees = append([]string(nil), base.Attendees...)
	local.ReminderMinutes = append([]int(nil), base.ReminderMinutes...)
	local.Overrides = append([]collab.OccurrenceOverride(nil), base.Overrides...)
	if base.AttendeeStatus != nil {
		local.AttendeeStatus = map[string]string{}
		for k, v := range base.AttendeeStatus {
			local.AttendeeStatus[k] = v
		}
	}
	mutate(&local)
	out, err := NewICalPatcher([]byte("salt")).Patch(patchIn(raw, local, class, self))
	if err != nil {
		return patched{}, err
	}
	norm, nerr := collab.NormalizeEvent(local)
	if nerr != nil {
		t.Fatalf("local invalid: %v", nerr)
	}
	return patched{base: base, local: norm, got: parseOne(t, out.Raw), raw: out.Raw, baseRaw: raw, out: out}, nil
}

func mustPatch(t testing.TB, file, class string, self []string, mutate func(*collab.Event)) patched {
	t.Helper()
	p, err := patchSample(t, file, class, self, mutate)
	if err != nil {
		t.Fatalf("Patch(%s): %v", file, err)
	}
	want := p.local
	want.Description = normalizeNewlines(want.Description)
	if m := modelMismatch(p.got, want); m != "" && m != "attendees" {
		t.Fatalf("round trip mismatch in %s\n%s", m, p.raw)
	}
	return p
}

// unfold 展开折行，便于按逻辑行断言。
func unfold(raw []byte) string {
	return strings.ReplaceAll(strings.ReplaceAll(string(raw), "\r\n ", ""), "\n ", "")
}

func lineValue(raw []byte, name string) string {
	d, err := parseDoc(raw)
	if err != nil {
		return ""
	}
	if evs := d.events(); len(evs) > 0 {
		if refs := d.propsNamed(evs[0], name); len(refs) > 0 {
			return d.lines[refs[0]].text
		}
	}
	return ""
}

func TestPatchFields(t *testing.T) {
	alice := []string{"alice@fixture.example"}
	t.Run("description-set-and-clear", func(t *testing.T) {
		p := mustPatch(t, "cal-google-simple.ics", "personal", nil, func(e *collab.Event) { e.Description = "line1\nline2, x; y \\ z" })
		if p.got.Description != "line1\nline2, x; y \\ z" {
			t.Fatalf("%q", p.got.Description)
		}
		if !strings.Contains(string(p.raw), `DESCRIPTION:line1\nline2\, x\; y \\ z`) {
			t.Fatalf("escaping: %s", p.raw)
		}
		q, err := NewICalPatcher(nil).Patch(patchIn(p.raw, p.base, "personal", nil))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(q.Raw), "DESCRIPTION") {
			t.Fatalf("description not removed")
		}
	})
	t.Run("location", func(t *testing.T) {
		p := mustPatch(t, "cal-google-simple.ics", "personal", nil, func(e *collab.Event) { e.Location = "会议室 A" })
		if p.got.Location != "会议室 A" {
			t.Fatal(p.got.Location)
		}
	})
	t.Run("status-cancel-is-significant", func(t *testing.T) {
		p := mustPatch(t, "cal-google-organizer-attendees.ics", "organizer", alice, func(e *collab.Event) { e.Status = "cancelled" })
		if p.got.Status != "cancelled" || !p.out.Diff.Significant || !p.out.Diff.SequenceBumped {
			t.Fatalf("%+v", p.out.Diff)
		}
		if lineValue(p.raw, "SEQUENCE") != "SEQUENCE:2" {
			t.Fatalf("sequence: %q", lineValue(p.raw, "SEQUENCE"))
		}
	})
	t.Run("time-shift-utc-keeps-form", func(t *testing.T) {
		p := mustPatch(t, "cal-google-simple.ics", "personal", nil, func(e *collab.Event) {
			e.StartsAt, e.EndsAt = e.StartsAt.Add(2*time.Hour), e.EndsAt.Add(3*time.Hour)
		})
		if !p.out.Diff.Significant || !strings.HasSuffix(lineValue(p.raw, "DTSTART"), "Z") {
			t.Fatalf("%+v %s", p.out.Diff, lineValue(p.raw, "DTSTART"))
		}
	})
	t.Run("time-shift-tzid-keeps-tzid-and-params", func(t *testing.T) {
		p := mustPatch(t, "cal-icloud-timed-tz.ics", "personal", nil, func(e *collab.Event) {
			e.StartsAt, e.EndsAt = e.StartsAt.Add(time.Hour), e.EndsAt.Add(time.Hour)
		})
		if lineValue(p.raw, "DTSTART") != "DTSTART;TZID=Asia/Shanghai:20261215T163000" || lineValue(p.raw, "DTEND") != "DTEND;TZID=Asia/Shanghai:20261215T173000" {
			t.Fatalf("%s | %s", lineValue(p.raw, "DTSTART"), lineValue(p.raw, "DTEND"))
		}
		if !strings.Contains(string(p.raw), "X-APPLE-CREATOR-IDENTITY:com.apple.mobilecal\r\n") {
			t.Fatal("x-prop lost")
		}
	})
	t.Run("duration-form-is-kept", func(t *testing.T) {
		p := mustPatch(t, "cal-radicale-duration.ics", "personal", nil, func(e *collab.Event) { e.EndsAt = e.EndsAt.Add(30 * time.Minute) })
		if lineValue(p.raw, "DURATION") != "DURATION:PT2H" || lineValue(p.raw, "DTEND") != "" {
			t.Fatalf("%s", p.raw)
		}
		// 只平移开始（时长不变）：DURATION 行不动。
		q := mustPatch(t, "cal-radicale-duration.ics", "personal", nil, func(e *collab.Event) {
			e.StartsAt, e.EndsAt = e.StartsAt.Add(time.Hour), e.EndsAt.Add(time.Hour)
		})
		if lineValue(q.raw, "DURATION") != "DURATION:PT1H30M" {
			t.Fatalf("%s", q.raw)
		}
	})
	t.Run("allday-shift-and-floating", func(t *testing.T) {
		p := mustPatch(t, "cal-google-allday.ics", "personal", nil, func(e *collab.Event) {
			e.StartsAt, e.EndsAt = e.StartsAt.AddDate(0, 0, 1), e.EndsAt.AddDate(0, 0, 2)
		})
		if lineValue(p.raw, "DTSTART") != "DTSTART;VALUE=DATE:20261225" || lineValue(p.raw, "DTEND") != "DTEND;VALUE=DATE:20261227" {
			t.Fatalf("%s", p.raw)
		}
		q := mustPatch(t, "cal-radicale-floating.ics", "personal", nil, func(e *collab.Event) { e.StartsAt = e.StartsAt.Add(-time.Hour) })
		if lineValue(q.raw, "DTSTART") != "DTSTART:20261216T080000" {
			t.Fatalf("%s", q.raw)
		}
		r := mustPatch(t, "cal-radicale-allday-nodtend.ics", "personal", nil, func(e *collab.Event) { e.EndsAt = e.EndsAt.AddDate(0, 0, 2) })
		if lineValue(r.raw, "DTEND") != "DTEND;VALUE=DATE:20261222" {
			t.Fatalf("%s", r.raw)
		}
	})
	t.Run("allday-toggle-and-timezone-change", func(t *testing.T) {
		p := mustPatch(t, "cal-google-simple.ics", "personal", nil, func(e *collab.Event) {
			loc, _ := time.LoadLocation("Asia/Shanghai")
			d := e.StartsAt.In(loc)
			e.Timezone = "Asia/Shanghai"
			e.AllDay = true
			e.StartsAt = time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, loc)
			e.EndsAt = e.StartsAt.AddDate(0, 0, 1)
		})
		if !p.got.AllDay || p.got.Timezone != "Asia/Shanghai" || !strings.Contains(string(p.raw), "X-WR-TIMEZONE:Asia/Shanghai") {
			t.Fatalf("%s", p.raw)
		}
		q := mustPatch(t, "cal-icloud-timed-tz.ics", "personal", nil, func(e *collab.Event) { e.Timezone = "UTC" })
		if q.got.Timezone != "UTC" || !strings.HasSuffix(lineValue(q.raw, "DTSTART"), "Z") {
			t.Fatalf("%s", q.raw)
		}
		r := mustPatch(t, "cal-icloud-timed-tz.ics", "personal", nil, func(e *collab.Event) { e.Timezone = "America/New_York" })
		if r.got.Timezone != "America/New_York" || !r.got.StartsAt.Equal(r.base.StartsAt) {
			t.Fatalf("%s", r.raw)
		}
	})
	t.Run("rrule-and-exdate", func(t *testing.T) {
		p := mustPatch(t, "cal-google-recurring-exdate.ics", "personal", nil, func(e *collab.Event) {
			e.RRule = "FREQ=WEEKLY;BYDAY=MO,WE;UNTIL=20270331T020000Z;EXDATE=20261214T020000Z,20261228T020000Z,20261221T020000Z"
		})
		if strings.Count(string(p.raw), "EXDATE") != 1 {
			t.Fatalf("exdate lines: %s", p.raw)
		}
		q := mustPatch(t, "cal-google-recurring-exdate.ics", "personal", nil, func(e *collab.Event) { e.RRule = "FREQ=DAILY;COUNT=5" })
		if strings.Contains(string(q.raw), "EXDATE") || lineValue(q.raw, "RRULE") != "RRULE:FREQ=DAILY;COUNT=5" {
			t.Fatalf("%s", q.raw)
		}
		r := mustPatch(t, "cal-google-recurring-exdate.ics", "personal", nil, func(e *collab.Event) { e.RRule = "" })
		if strings.Contains(string(r.raw), "RRULE") || strings.Contains(string(r.raw), "EXDATE") {
			t.Fatalf("%s", r.raw)
		}
	})
	t.Run("reminders-keep-foreign-alarms", func(t *testing.T) {
		p := mustPatch(t, "cal-icloud-alarms.ics", "personal", nil, func(e *collab.Event) { e.ReminderMinutes = []int{10} })
		if !strings.Contains(string(p.raw), "ACTION:AUDIO") || !strings.Contains(string(p.raw), "X-APPLE-DEFAULT-ALARM:TRUE") {
			t.Fatalf("audio alarm lost:\n%s", p.raw)
		}
		if len(p.got.ReminderMinutes) != 1 || p.got.ReminderMinutes[0] != 10 {
			t.Fatalf("%v", p.got.ReminderMinutes)
		}
		q := mustPatch(t, "cal-google-reminders.ics", "personal", nil, func(e *collab.Event) { e.ReminderMinutes = []int{30, 60} })
		if strings.Count(string(q.raw), "BEGIN:VALARM") != 2 || !strings.Contains(string(q.raw), "TRIGGER:-P0DT0H30M0S") {
			t.Fatalf("%s", q.raw)
		}
	})
	t.Run("organizer-attendees-add-remove", func(t *testing.T) {
		p := mustPatch(t, "cal-google-organizer-attendees.ics", "organizer", alice, func(e *collab.Event) {
			e.Attendees = []string{"alice@fixture.example", "bob@example.org", "dave@example.com"}
		})
		if got := strings.Join(p.out.Diff.AddedAttendees, ","); got != "dave@example.com" || strings.Join(p.out.Diff.RemovedAttendees, ",") != "carol@example.net" {
			t.Fatalf("%+v", p.out.Diff)
		}
		if !strings.Contains(unfold(p.raw), "ATTENDEE;CUTYPE=INDIVIDUAL;ROLE=REQ-PARTICIPANT;PARTSTAT=NEEDS-ACTION;RSVP=TRUE:mailto:dave@example.com") {
			t.Fatalf("%s", p.raw)
		}
		if strings.Contains(string(p.raw), "carol@example.net") {
			t.Fatal("carol not removed")
		}
		// Bob 的行（含 CN / X-NUM-GUESTS 参数）逐字节保留。
		if !strings.Contains(string(p.raw), "CN=Bob Example;X-NUM-GUESTS=0:mailto:bob@example.org\r\n") {
			t.Fatal("bob line changed")
		}
		if p.out.Diff.Significant || p.out.Diff.SequenceBumped {
			t.Fatalf("attendee change is not a sequence bump: %+v", p.out.Diff)
		}
	})
	t.Run("personal-gains-attendees-gets-organizer", func(t *testing.T) {
		p := mustPatch(t, "cal-google-simple.ics", "organizer", alice, func(e *collab.Event) { e.Attendees = []string{"bob@example.org"} })
		if !strings.Contains(string(p.raw), "ORGANIZER:mailto:alice@fixture.example") {
			t.Fatalf("%s", p.raw)
		}
	})
	t.Run("attendee-class-own-partstat-only", func(t *testing.T) {
		p := mustPatch(t, "cal-google-attendee-only.ics", "attendee", alice, func(e *collab.Event) {
			e.AttendeeStatus = map[string]string{"bob@example.org": "accepted", "alice@fixture.example": "declined"}
		})
		if p.out.Diff.OwnPartStat != "declined" || p.out.Diff.SequenceBumped || p.out.Diff.Significant {
			t.Fatalf("%+v", p.out.Diff)
		}
		if lineValue(p.raw, "SEQUENCE") != "SEQUENCE:2" {
			t.Fatalf("attendee must never bump SEQUENCE: %s", lineValue(p.raw, "SEQUENCE"))
		}
		if !strings.Contains(unfold(p.raw), "PARTSTAT=DECLINED;RSVP=TRUE;CN=Alice Example:mailto:alice@fixture.example") {
			t.Fatalf("%s", p.raw)
		}
		// 参会人类不得改标题 / 时间 / 参会人。
		for name, mut := range map[string]func(*collab.Event){
			"summary":   func(e *collab.Event) { e.Summary = "hijack" },
			"time":      func(e *collab.Event) { e.StartsAt = e.StartsAt.Add(time.Hour); e.EndsAt = e.EndsAt.Add(time.Hour) },
			"attendees": func(e *collab.Event) { e.Attendees = append(e.Attendees, "mallory@example.com") },
		} {
			if _, err := patchSample(t, "cal-google-attendee-only.ics", "attendee", alice, mut); !errors.Is(err, synctypes.ErrUnpatchable) {
				t.Errorf("%s: expected ErrUnpatchable, got %v", name, err)
			}
		}
	})
	t.Run("foreign-and-contacts-are-refused", func(t *testing.T) {
		if _, err := patchSample(t, "cal-google-foreign.ics", "foreign", nil, func(e *collab.Event) { e.Summary = "x" }); !errors.Is(err, synctypes.ErrUnpatchable) {
			t.Fatalf("foreign: %v", err)
		}
		in := patchIn(sampleRaw(t, "cal-google-simple.ics"), parseOne(t, sampleRaw(t, "cal-google-simple.ics")), "personal", nil)
		in.Kind = synctypes.KindContacts
		if _, err := NewICalPatcher(nil).Patch(in); !errors.Is(err, synctypes.ErrUnpatchable) {
			t.Fatalf("contacts: %v", err)
		}
	})
}

func TestPatchSequenceAndStampRules(t *testing.T) {
	alice := []string{"alice@fixture.example"}
	// 组织者改标题：不递增 SEQUENCE；DTSTAMP / LAST-MODIFIED 取 Now。
	p := mustPatch(t, "cal-google-organizer-attendees.ics", "organizer", alice, func(e *collab.Event) { e.Summary = "Renamed" })
	if lineValue(p.raw, "SEQUENCE") != "SEQUENCE:1" || lineValue(p.raw, "DTSTAMP") != "DTSTAMP:20261205T101112Z" || lineValue(p.raw, "LAST-MODIFIED") != "LAST-MODIFIED:20261205T101112Z" {
		t.Fatalf("%s", p.raw)
	}
	// 改时间：+1。
	q := mustPatch(t, "cal-google-organizer-attendees.ics", "organizer", alice, func(e *collab.Event) { e.StartsAt = e.StartsAt.Add(time.Hour); e.EndsAt = e.EndsAt.Add(time.Hour) })
	if lineValue(q.raw, "SEQUENCE") != "SEQUENCE:2" || !q.out.Diff.SequenceBumped {
		t.Fatalf("%s", q.raw)
	}
	// 没有 SEQUENCE 行时补 SEQUENCE:1。
	r := mustPatch(t, "cal-radicale-minimal.ics", "personal", nil, func(e *collab.Event) { e.StartsAt = e.StartsAt.Add(time.Hour); e.EndsAt = e.EndsAt.Add(time.Hour) })
	if lineValue(r.raw, "SEQUENCE") != "SEQUENCE:1" {
		t.Fatalf("%s", r.raw)
	}
}

func TestPatchOverrides(t *testing.T) {
	file := "cal-google-recurring-override.ics"
	// 改已有覆盖的标题。
	p := mustPatch(t, file, "personal", nil, func(e *collab.Event) {
		e.Overrides = append([]collab.OccurrenceOverride(nil), e.Overrides...)
		e.Overrides[0].Summary = "Retro (renamed)"
	})
	if len(p.got.Overrides) != 1 || p.got.Overrides[0].Summary != "Retro (renamed)" {
		t.Fatalf("%s", p.raw)
	}
	// 新增一个只改地点的覆盖（模板取自主事件，UID 一致）。
	q := mustPatch(t, file, "personal", nil, func(e *collab.Event) {
		first := e.StartsAt.AddDate(0, 0, 7)
		e.Overrides = append(append([]collab.OccurrenceOverride(nil), e.Overrides...), collab.OccurrenceOverride{
			RecurrenceID: first, Summary: e.Summary, Location: "Room 9", StartsAt: first, EndsAt: first.Add(time.Hour), Status: "confirmed"})
	})
	if len(q.got.Overrides) != 2 || strings.Count(string(q.raw), "UID:g-ovr-1@google.com") != 3 {
		t.Fatalf("%s", q.raw)
	}
	// 取消某个实例（覆盖 + STATUS:CANCELLED）。
	c := mustPatch(t, file, "personal", nil, func(e *collab.Event) {
		first := e.StartsAt.AddDate(0, 0, 21)
		e.Overrides = append(append([]collab.OccurrenceOverride(nil), e.Overrides...), collab.OccurrenceOverride{
			RecurrenceID: first, Summary: e.Summary, StartsAt: first, EndsAt: first.Add(time.Hour), Status: "cancelled"})
	})
	if !strings.Contains(string(c.raw), "STATUS:CANCELLED") {
		t.Fatalf("%s", c.raw)
	}
	// 删除覆盖。
	d := mustPatch(t, file, "personal", nil, func(e *collab.Event) { e.Overrides = nil })
	if len(d.got.Overrides) != 0 || strings.Count(string(d.raw), "BEGIN:VEVENT") != 1 {
		t.Fatalf("%s", d.raw)
	}
}

// 注入防护：用户文本里的换行 / 控制字符不能变成新的属性行。
func TestPatchInjectionDefense(t *testing.T) {
	evil := "x\r\nATTENDEE:mailto:evil@example.com\r\nEND:VEVENT\r\nBEGIN:VEVENT"
	p := mustPatch(t, "cal-google-simple.ics", "personal", nil, func(e *collab.Event) { e.Summary = evil; e.Description = evil; e.Location = evil })
	d, err := parseDoc(p.raw)
	if err != nil || len(d.events()) != 1 || len(d.propsNamed(d.events()[0], "ATTENDEE")) != 0 || len(p.got.Attendees) != 0 {
		t.Fatalf("injection succeeded:\n%s", p.raw)
	}
	for _, bad := range []string{"a\x00b", "a\x07b", "a\x1bb", "a\u2028b"} {
		_, err := patchSample(t, "cal-google-simple.ics", "personal", nil, func(e *collab.Event) { e.Description = bad })
		if !errors.Is(err, synctypes.ErrUnpatchable) {
			t.Errorf("%q: expected ErrUnpatchable, got %v", bad, err)
		}
	}
	// 注入式参会人地址。
	for _, addr := range []string{"a@b.com\r\nX:1", "a@b.com;ROLE=CHAIR", "a b@c.com", "a@b.com:evil", "\"x\"@b.com"} {
		_, err := patchSample(t, "cal-google-organizer-attendees.ics", "organizer", []string{"alice@fixture.example"}, func(e *collab.Event) {
			e.Attendees = append(e.Attendees, addr)
		})
		if err == nil {
			t.Errorf("attendee %q accepted", addr)
		}
	}
}

// 折行与行尾：LF 文档保持 LF；长文本折成 ≤75 字节的物理行；未改动的折行原样保留。
func TestPatchFoldingAndLineEndings(t *testing.T) {
	lf := strings.ReplaceAll(string(sampleRaw(t, "cal-google-simple.ics")), "\r\n", "\n")
	ev := parseOne(t, []byte(lf))
	ev.Summary = "new"
	ev.Description = strings.Repeat("长文本折行测试，", 40)
	out, err := NewICalPatcher(nil).Patch(patchIn([]byte(lf), ev, "personal", nil))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out.Raw), "\r") {
		t.Fatal("LF document gained CRs")
	}
	for _, line := range strings.Split(string(out.Raw), "\n") {
		if len(line) > 75 {
			t.Fatalf("physical line too long (%d): %q", len(line), line)
		}
	}
	if got := parseOne(t, out.Raw); got.Description != ev.Description {
		t.Fatal("folded description lost")
	}
	// 已折行的长属性不被改写时字节保持。
	long := sampleRaw(t, "cal-edge-long-folded.ics")
	e2 := parseOne(t, long)
	e2.Location = "elsewhere"
	o2, err := NewICalPatcher(nil).Patch(patchIn(long, e2, "personal", nil))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(restLines(t, long, "LOCATION", "DTSTAMP", "LAST-MODIFIED"), "") != strings.Join(restLines(t, o2.Raw, "LOCATION", "DTSTAMP", "LAST-MODIFIED"), "") {
		t.Fatal("folded lines changed")
	}
}

func TestScheduleStatusParsing(t *testing.T) {
	salt := []byte("tenant-salt")
	raw := []byte("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VEVENT\r\nUID:u\r\nDTSTART:20261201T090000Z\r\nDTEND:20261201T100000Z\r\nSUMMARY:s\r\nORGANIZER:mailto:me@example.com\r\n" +
		"ATTENDEE;PARTSTAT=NEEDS-ACTION;SCHEDULE-STATUS=1.1:mailto:Bob@Example.com\r\n" +
		"ATTENDEE;SCHEDULE-STATUS=\"3.7\":mailto:carol@example.com\r\n" +
		"ATTENDEE;SCHEDULE-STATUS=evil;CN=x:mailto:dave@example.com\r\n" +
		"ATTENDEE:mailto:erin@example.com\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n")
	got := NewICalPatcher(salt).ParseScheduleStatus(raw)
	if len(got) != 2 {
		t.Fatalf("%v", got)
	}
	if got[davfixture.AddressHash(salt, "bob@example.com")] != "1.1" || got[davfixture.AddressHash(salt, "mailto:CAROL@example.com")] != "3.7" {
		t.Fatalf("%v", got)
	}
	if HashAddress(salt, "MAILTO:Bob@Example.com") != davfixture.AddressHash(salt, "bob@example.com") {
		t.Fatal("hash definition drifted from davfixture")
	}
	if len(NewICalPatcher(salt).ParseScheduleStatus([]byte("garbage"))) != 0 {
		t.Fatal("garbage must yield empty map")
	}
}

var uuidUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}@urmail$`)

func TestNewEvent(t *testing.T) {
	p := NewICalPatcher(nil)
	start := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	ev := collab.Event{Summary: "Kickoff; plan, \\ notes", Description: "a\nb", Location: "HQ", StartsAt: start, EndsAt: start.Add(time.Hour), Timezone: "Asia/Shanghai",
		RRule: "FREQ=WEEKLY;COUNT=3;EXDATE=20261227T090000Z", ReminderMinutes: []int{10, 60}, Attendees: []string{"alice@fixture.example", "bob@example.org"}}
	// 改写过的 UID 不得带到上游。
	out, err := p.New(synctypes.NewInput{Kind: synctypes.KindCalendar, Event: &ev, UID: "dav-0123abcd@urmail", Self: []string{"alice@fixture.example"}, Now: fixedNow})
	if err != nil {
		t.Fatal(err)
	}
	got := parseOne(t, out.Raw)
	if !uuidUID.MatchString(got.UID) {
		t.Fatalf("uid %q", got.UID)
	}
	if modelMismatch(got, mustNormalize(t, ev)) != "" {
		t.Fatalf("round trip\n%s", out.Raw)
	}
	s := unfold(out.Raw)
	for _, want := range []string{"ORGANIZER:mailto:alice@fixture.example\r\n", "ATTENDEE;CUTYPE=INDIVIDUAL;ROLE=REQ-PARTICIPANT;PARTSTAT=NEEDS-ACTION;RSVP=TRUE:mailto:bob@example.org\r\n", "SEQUENCE:0\r\n", "DTSTAMP:20261205T101112Z\r\n"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Join(out.Diff.AddedAttendees, ",") != "bob@example.org" {
		t.Fatalf("%+v", out.Diff)
	}
	// 本地给出的、合规的 UID 原样使用；两次生成的随机 UID 不同。
	o2, err := p.New(synctypes.NewInput{Kind: synctypes.KindCalendar, Event: &ev, UID: "local-123@host", Self: []string{"alice@fixture.example"}, Now: fixedNow})
	if err != nil || parseOne(t, o2.Raw).UID != "local-123@host" {
		t.Fatalf("%v", err)
	}
	o3, _ := p.New(synctypes.NewInput{Kind: synctypes.KindCalendar, Event: &ev, Self: []string{"alice@fixture.example"}, Now: fixedNow})
	o4, _ := p.New(synctypes.NewInput{Kind: synctypes.KindCalendar, Event: &ev, Self: []string{"alice@fixture.example"}, Now: fixedNow})
	if parseOne(t, o3.Raw).UID == parseOne(t, o4.Raw).UID {
		t.Fatal("random UIDs collide")
	}
	// 有参会人却没有本人地址：拒绝（写不出合法的 ORGANIZER）。
	if _, err := p.New(synctypes.NewInput{Kind: synctypes.KindCalendar, Event: &ev, Now: fixedNow}); !errors.Is(err, synctypes.ErrUnpatchable) {
		t.Fatalf("%v", err)
	}
	// 全天 + 覆盖 + 注入。
	d := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	ad := collab.Event{Summary: "evil\r\nATTENDEE:mailto:x@y.z", StartsAt: d, EndsAt: d.AddDate(0, 0, 1), AllDay: true, Timezone: "UTC", RRule: "FREQ=DAILY;COUNT=4",
		Overrides: []collab.OccurrenceOverride{{RecurrenceID: d.AddDate(0, 0, 1), Summary: "moved", StartsAt: d.AddDate(0, 0, 1), EndsAt: d.AddDate(0, 0, 2), AllDay: true, Status: "confirmed"}}}
	o5, err := p.New(synctypes.NewInput{Kind: synctypes.KindCalendar, Event: &ad, Now: fixedNow})
	if err != nil {
		t.Fatal(err)
	}
	g5 := parseOne(t, o5.Raw)
	if len(g5.Attendees) != 0 || len(g5.Overrides) != 1 || !g5.AllDay {
		t.Fatalf("%s", o5.Raw)
	}
}

func mustNormalize(t testing.TB, e collab.Event) collab.Event {
	t.Helper()
	n, err := collab.NormalizeEvent(e)
	if err != nil {
		t.Fatal(err)
	}
	return n
}
