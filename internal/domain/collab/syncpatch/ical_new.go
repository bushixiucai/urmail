package syncpatch

import (
	"strconv"
	"strings"
	"time"

	"github.com/bushixiucai/urmail/internal/domain/collab"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

const newPRODID = "-//urMail//Calendar//EN"

// New 为没有上游基线的本地事件生成一份新的 iCalendar 原文。
//
// UID 取 in.UID；若为空、非法或是只读镜像改写出的 "dav-<sha>@urmail"，则换成独立随机的 "<uuid>@urmail"
// （改写 UID 只在本地有意义，不得带到上游）。有参会人时 ORGANIZER 取 Self[0]，每个新增 ATTENDEE 写
// CUTYPE=INDIVIDUAL;ROLE=REQ-PARTICIPANT;PARTSTAT=NEEDS-ACTION;RSVP=TRUE。
func (p *icalPatcher) New(in synctypes.NewInput) (synctypes.PatchOutput, error) {
	if in.Kind != synctypes.KindCalendar || in.Event == nil {
		return synctypes.PatchOutput{}, errUnpatchable("kind")
	}
	ev, err := collab.NormalizeEvent(*in.Event)
	if err != nil {
		return synctypes.PatchOutput{}, errUnpatchable("event-invalid")
	}
	ev.Description = normalizeNewlines(ev.Description)
	for i := range ev.Overrides {
		ev.Overrides[i].Description = normalizeNewlines(ev.Overrides[i].Description)
	}
	uid := in.UID
	if !validUID(uid) || rewrittenUID(uid) {
		uid = randomUID()
	}
	now := in.Now
	if now.IsZero() {
		now = time.Now()
	}
	raw, err := renderNew(ev, uid, in.Self, now.UTC())
	if err != nil {
		return synctypes.PatchOutput{}, err
	}
	// 回读校验：写出去的内容必须被 collab 还原成同一个事件。
	got, err := collab.ParseICalendar(string(raw))
	if err != nil || modelMismatch(got, ev) != "" {
		return synctypes.PatchOutput{}, errUnpatchable("new-roundtrip")
	}
	self := lowerSet(in.Self)
	var added []string
	for _, a := range ev.Attendees {
		if !self[a] {
			added = append(added, a)
		}
	}
	diff := synctypes.Diff{Fields: []string{"summary", "description", "location", "starts_at", "ends_at", "all_day", "timezone", "rrule", "status", "attendees", "reminders"},
		AddedAttendees: added}
	return synctypes.PatchOutput{Raw: raw, Diff: diff}, nil
}

// modelMismatch 比较两个事件在补丁器关心的字段上是否一致，返回第一个不一致的字段名（一致返回 ""）。
func modelMismatch(got, want collab.Event) string {
	switch {
	case got.Summary != want.Summary:
		return "summary"
	case got.Description != want.Description:
		return "description"
	case got.Location != want.Location:
		return "location"
	case got.Status != want.Status:
		return "status"
	case !got.StartsAt.Equal(want.StartsAt):
		return "starts_at"
	case !got.EndsAt.Equal(want.EndsAt):
		return "ends_at"
	case got.AllDay != want.AllDay:
		return "all_day"
	case got.Timezone != want.Timezone:
		return "timezone"
	case !sameStringSet(got.Attendees, want.Attendees):
		return "attendees"
	case !equalInts(sortedInts(got.ReminderMinutes), sortedInts(want.ReminderMinutes)):
		return "reminders"
	}
	gr, ge := splitRule(got.RRule)
	wr, we := splitRule(want.RRule)
	if gr != wr || !equalStrings(ge, we) {
		return "rrule"
	}
	if len(got.Overrides) != len(want.Overrides) {
		return "overrides"
	}
	wm := map[int64]collab.OccurrenceOverride{}
	for _, o := range want.Overrides {
		wm[o.RecurrenceID.UTC().UnixNano()] = o
	}
	for _, g := range got.Overrides {
		w, ok := wm[g.RecurrenceID.UTC().UnixNano()]
		if !ok || g.Summary != w.Summary || g.Description != w.Description || g.Location != w.Location ||
			!g.StartsAt.Equal(w.StartsAt) || !g.EndsAt.Equal(w.EndsAt) || g.AllDay != w.AllDay || g.Status != w.Status {
			return "overrides"
		}
	}
	return ""
}

func renderNew(ev collab.Event, uid string, selfAddrs []string, now time.Time) ([]byte, error) {
	var selfList []string
	for _, s := range selfAddrs {
		if s = normAddr(s); s != "" {
			selfList = append(selfList, s)
		}
	}
	self := lowerSet(selfAddrs)
	var lines []string
	lines = append(lines, "BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:"+newPRODID)
	escUID, err := escapeText(uid)
	if err != nil {
		return nil, err
	}
	loc, err := loadLoc(ev.Timezone)
	if err != nil {
		return nil, errUnpatchable("unknown-timezone")
	}
	timeLines := func(start, end, rid time.Time, allDay, ridDate bool) []string {
		var out []string
		if !rid.IsZero() {
			if ridDate {
				out = append(out, "RECURRENCE-ID;VALUE=DATE:"+rid.In(loc).Format("20060102"))
			} else {
				out = append(out, "RECURRENCE-ID:"+stampUTC(rid))
			}
		}
		if allDay {
			out = append(out, "DTSTART;VALUE=DATE:"+start.In(loc).Format("20060102"), "DTEND;VALUE=DATE:"+end.In(loc).Format("20060102"))
		} else {
			out = append(out, "DTSTART:"+stampUTC(start), "DTEND:"+stampUTC(end))
		}
		if ev.Timezone != "UTC" {
			out = append(out, "X-WR-TIMEZONE:"+ev.Timezone)
		}
		return out
	}
	text := func(name, v string) ([]string, error) {
		if v == "" {
			return nil, nil
		}
		esc, err := escapeText(v)
		if err != nil {
			return nil, err
		}
		return []string{name + ":" + esc}, nil
	}
	common := func(summary, desc, loc, status string) ([]string, error) {
		var out []string
		for _, f := range []struct{ n, v string }{{"SUMMARY", summary}, {"DESCRIPTION", desc}, {"LOCATION", loc}} {
			l, err := text(f.n, f.v)
			if err != nil {
				return nil, err
			}
			out = append(out, l...)
		}
		return append(out, "STATUS:"+strings.ToUpper(status)), nil
	}

	stamp := stampUTC(now)
	lines = append(lines, "BEGIN:VEVENT", "UID:"+escUID, "DTSTAMP:"+stamp, "CREATED:"+stamp, "LAST-MODIFIED:"+stamp, "SEQUENCE:0")
	lines = append(lines, timeLines(ev.StartsAt, ev.EndsAt, time.Time{}, ev.AllDay, false)...)
	c, err := common(ev.Summary, ev.Description, ev.Location, ev.Status)
	if err != nil {
		return nil, err
	}
	lines = append(lines, c...)
	if ev.RRule != "" {
		rule, ex := splitRule(ev.RRule)
		if !safeRuleText(rule) {
			return nil, errUnpatchable("unsafe-rrule")
		}
		lines = append(lines, "RRULE:"+rule)
		if len(ex) > 0 {
			vals := make([]string, 0, len(ex))
			for _, x := range ex {
				t, err := time.Parse("20060102T150405Z", x)
				if err != nil {
					return nil, errUnpatchable("bad-exdate")
				}
				if ev.AllDay {
					vals = append(vals, t.In(loc).Format("20060102"))
				} else {
					vals = append(vals, stampUTC(t))
				}
			}
			if ev.AllDay {
				lines = append(lines, "EXDATE;VALUE=DATE:"+strings.Join(vals, ","))
			} else {
				lines = append(lines, "EXDATE:"+strings.Join(vals, ","))
			}
		}
	}
	if len(ev.Attendees) > 0 {
		if len(selfList) == 0 {
			return nil, errUnpatchable("no-organizer-address")
		}
		lines = append(lines, "ORGANIZER:mailto:"+selfList[0])
		for _, a := range ev.Attendees {
			if !validEmail(a) {
				return nil, errUnpatchable("bad-attendee")
			}
			lines = append(lines, newAttendeeLine(a, statusOf(ev, a), self[a]))
		}
	}
	for _, m := range ev.ReminderMinutes {
		esc, err := escapeText(ev.Summary)
		if err != nil {
			return nil, err
		}
		lines = append(lines, "BEGIN:VALARM", "TRIGGER:-PT"+strconv.Itoa(m)+"M", "ACTION:DISPLAY", "DESCRIPTION:"+esc, "END:VALARM")
	}
	lines = append(lines, "END:VEVENT")
	for _, o := range ev.Overrides {
		lines = append(lines, "BEGIN:VEVENT", "UID:"+escUID, "DTSTAMP:"+stamp, "SEQUENCE:0")
		lines = append(lines, timeLines(o.StartsAt, o.EndsAt, o.RecurrenceID, o.AllDay, ev.AllDay)...)
		c, err := common(o.Summary, o.Description, o.Location, o.Status)
		if err != nil {
			return nil, err
		}
		lines = append(lines, c...)
		lines = append(lines, "END:VEVENT")
	}
	lines = append(lines, "END:VCALENDAR")
	var b strings.Builder
	for _, l := range lines {
		b.WriteString(foldLogical(l, "\r\n"))
	}
	return []byte(b.String()), nil
}
