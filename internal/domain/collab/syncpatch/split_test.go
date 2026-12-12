package syncpatch

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/domain/collab"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

func TestSplitThisAndFutureWithUntil(t *testing.T) {
	raw := sampleRaw(t, "cal-google-recurring-exdate.ics")
	base := parseOne(t, raw)
	from := time.Date(2026, 12, 21, 2, 0, 0, 0, time.UTC) // 周一 10:00 CST
	edited := base
	edited.Summary = "New series"
	edited.StartsAt, edited.EndsAt = from, from.Add(30*time.Minute)
	out, err := NewICalPatcher(nil).Split(synctypes.SplitInput{BaseRaw: raw, Edited: edited, FromInstance: from.Format(time.RFC3339), NewUID: "new-uid-1@urmail", Now: fixedNow})
	if err != nil {
		t.Fatal(err)
	}
	trunc, created := parseOne(t, out.TruncatedRaw), parseOne(t, out.CreatedRaw)
	if trunc.UID != base.UID || created.UID != "new-uid-1@urmail" {
		t.Fatalf("uids %q %q", trunc.UID, created.UID)
	}
	tr, tex := splitRule(trunc.RRule)
	if !strings.Contains(tr, "UNTIL=20261221T015959Z") || strings.Contains(tr, "COUNT") || strings.Join(tex, ",") != "20261214T020000Z" {
		t.Fatalf("truncated rule %q", trunc.RRule)
	}
	if lineValue(out.TruncatedRaw, "SEQUENCE") != "SEQUENCE:4" || !out.TruncatedDiff.SequenceBumped {
		t.Fatalf("%s %+v", lineValue(out.TruncatedRaw, "SEQUENCE"), out.TruncatedDiff)
	}
	cr, cex := splitRule(created.RRule)
	if !strings.Contains(cr, "UNTIL=20270331T020000Z") || strings.Join(cex, ",") != "20261228T020000Z" {
		t.Fatalf("created rule %q", created.RRule)
	}
	if created.Summary != "New series" || !created.StartsAt.Equal(from) || !created.EndsAt.Equal(from.Add(30*time.Minute)) {
		t.Fatalf("%+v", created)
	}
	if lineValue(out.CreatedRaw, "SEQUENCE") != "SEQUENCE:0" {
		t.Fatalf("%s", lineValue(out.CreatedRaw, "SEQUENCE"))
	}
	if !strings.Contains(string(out.CreatedRaw), "BEGIN:VTIMEZONE") || !strings.Contains(string(out.CreatedRaw), "DTSTART;TZID=Asia/Shanghai:20261221T100000") {
		t.Fatalf("created lost timezone form:\n%s", out.CreatedRaw)
	}
	// 旧系列原文除 RRULE / EXDATE / DTSTAMP / LAST-MODIFIED / SEQUENCE 外逐字节保持。
	a := restLines(t, raw, "RRULE", "EXDATE", "DTSTAMP", "LAST-MODIFIED", "SEQUENCE")
	b := restLines(t, out.TruncatedRaw, "RRULE", "EXDATE", "DTSTAMP", "LAST-MODIFIED", "SEQUENCE")
	if strings.Join(a, "\x00") != strings.Join(b, "\x00") {
		t.Fatal("truncated series changed unrelated lines")
	}
}

func TestSplitCountRecomputedAndOverridesMigrated(t *testing.T) {
	raw := sampleRaw(t, "cal-google-recurring-override.ics")
	base := parseOne(t, raw)
	from := time.Date(2026, 12, 22, 2, 0, 0, 0, time.UTC)
	edited := base
	edited.Overrides = nil
	edited.Summary = "Retro v2"
	edited.StartsAt, edited.EndsAt = from, from.Add(time.Hour)
	out, err := NewICalPatcher(nil).Split(synctypes.SplitInput{BaseRaw: raw, Edited: edited, FromInstance: from.Format(time.RFC3339), Now: fixedNow})
	if err != nil {
		t.Fatal(err)
	}
	trunc, created := parseOne(t, out.TruncatedRaw), parseOne(t, out.CreatedRaw)
	if len(trunc.Overrides) != 0 || !strings.Contains(trunc.RRule, "UNTIL=20261222T015959Z") || strings.Contains(trunc.RRule, "COUNT") {
		t.Fatalf("truncated: %+v", trunc)
	}
	if !strings.Contains(created.RRule, "COUNT=8") {
		t.Fatalf("COUNT not recomputed: %q", created.RRule)
	}
	if len(created.Overrides) != 1 || created.Overrides[0].Summary != "Retro (moved)" {
		t.Fatalf("override not migrated: %+v", created.Overrides)
	}
	if !uuidUID.MatchString(created.UID) || created.UID == trunc.UID {
		t.Fatalf("new uid %q", created.UID)
	}
}

func TestSplitMovedSeriesShiftsOverrides(t *testing.T) {
	raw := sampleRaw(t, "cal-google-recurring-override.ics")
	base := parseOne(t, raw)
	from := time.Date(2026, 12, 15, 2, 0, 0, 0, time.UTC)
	edited := base
	edited.Overrides = nil
	edited.StartsAt, edited.EndsAt = from.Add(time.Hour), from.Add(2*time.Hour)
	out, err := NewICalPatcher(nil).Split(synctypes.SplitInput{BaseRaw: raw, Edited: edited, FromInstance: from.Format(time.RFC3339), Now: fixedNow})
	if err != nil {
		t.Fatal(err)
	}
	created := parseOne(t, out.CreatedRaw)
	if len(created.Overrides) != 1 || !created.Overrides[0].RecurrenceID.Equal(time.Date(2026, 12, 22, 3, 0, 0, 0, time.UTC)) {
		t.Fatalf("%+v", created.Overrides)
	}
	trunc := parseOne(t, out.TruncatedRaw)
	if len(trunc.Overrides) != 0 {
		t.Fatalf("%+v", trunc.Overrides)
	}
}

func TestSplitRefusals(t *testing.T) {
	p := NewICalPatcher(nil)
	rec := sampleRaw(t, "cal-google-recurring-override.ics")
	base := parseOne(t, rec)
	cases := map[string]synctypes.SplitInput{
		"at-series-start": {BaseRaw: rec, Edited: base, FromInstance: base.StartsAt.Format(time.RFC3339)},
		"bad-instance":    {BaseRaw: rec, Edited: base, FromInstance: "nope"},
		"not-recurring":   {BaseRaw: sampleRaw(t, "cal-google-simple.ics"), Edited: parseOne(t, sampleRaw(t, "cal-google-simple.ics")), FromInstance: "2026-12-15T09:00:00Z"},
		"unpatchable":     {BaseRaw: sampleRaw(t, "cal-edge-rdate.ics"), Edited: base, FromInstance: "2026-12-30T09:00:00Z"},
		"attendee-class":  {BaseRaw: sampleRaw(t, "cal-google-attendee-only.ics"), Edited: base, FromInstance: "2026-12-30T09:00:00Z", Self: []string{"alice@fixture.example"}},
	}
	for name, in := range cases {
		in.Now = fixedNow
		if _, err := p.Split(in); !errors.Is(err, synctypes.ErrUnpatchable) {
			t.Errorf("%s: expected ErrUnpatchable, got %v", name, err)
		}
	}
	// 覆盖超过 50：Classify 即锁 TOO_MANY_OVERRIDES，Split 也拒绝。
	for _, v := range loadVectors(t) {
		if v.Name != "personal-with-51-overrides-locked" {
			continue
		}
		in := synctypes.SplitInput{BaseRaw: []byte(v.ICS), Edited: collab.Event{Summary: "x", StartsAt: fixedNow, EndsAt: fixedNow.Add(time.Hour)}, FromInstance: "2027-01-05T09:00:00Z", Self: v.Self, Now: fixedNow}
		if _, err := p.Split(in); !errors.Is(err, synctypes.ErrUnpatchable) {
			t.Fatalf("51 overrides: %v", err)
		}
	}
}
