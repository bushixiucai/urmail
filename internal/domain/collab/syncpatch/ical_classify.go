package syncpatch

import (
	"strings"

	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

// 锁因稳定码（与 classify_vectors.json 一致）。
const (
	LockDelegated        = "DELEGATED"
	LockResource         = "RESOURCE_ATTENDEE"
	LockTooManyAttendees = "TOO_MANY_ATTENDEES"
	LockTooManyOverrides = "TOO_MANY_OVERRIDES"
	LockForeign          = "FOREIGN"
	LockUnpatchable      = "UNPATCHABLE"
)

// 分类与补丁的上限。
const (
	maxOthers    = 19
	maxOverrides = 50
)

// analysis 是对文档结构的一次检查结果。
type analysis struct {
	events    []*comp
	master    *comp
	overrides []*comp
	uid       string
	why       string // 非空 = 无法无损补丁的原因（稳定标签，不含内容）
}

var singletonProps = []string{"UID", "DTSTAMP", "DTSTART", "DTEND", "DURATION", "SUMMARY", "DESCRIPTION", "LOCATION",
	"STATUS", "RRULE", "SEQUENCE", "ORGANIZER", "RECURRENCE-ID", "LAST-MODIFIED"}

// analyze 判定文档是否可被属性级补丁无损编辑，并定位主事件与覆盖例外。
func analyze(d *doc) analysis {
	a := analysis{events: d.events()}
	fail := func(why string) analysis {
		if a.why == "" {
			a.why = why
		}
		return a
	}
	if len(a.events) == 0 {
		return fail("no-vevent")
	}
	for _, k := range d.root.kids {
		switch k.name {
		case "VEVENT", "VTIMEZONE":
		default:
			return fail("non-event-component")
		}
	}
	for _, i := range d.root.props {
		if d.lines[i].name == "X-WR-TIMEZONE" {
			if _, err := loadLoc(d.lines[i].value); err != nil {
				return fail("unknown-timezone")
			}
		}
	}
	for _, ev := range a.events {
		for _, k := range ev.kids {
			if k.name != "VALARM" || len(k.kids) != 0 {
				return fail("nested-component")
			}
		}
		for _, name := range singletonProps {
			if len(d.propsNamed(ev, name)) > 1 {
				return fail("duplicate-property")
			}
		}
		uids := d.propsNamed(ev, "UID")
		if len(uids) != 1 {
			return fail("missing-uid")
		}
		uid := d.lines[uids[0]].value
		if a.uid == "" {
			a.uid = uid
		} else if uid != a.uid {
			return fail("multiple-uids")
		}
		if len(d.propsNamed(ev, "DTSTART")) != 1 {
			return fail("missing-dtstart")
		}
		if len(d.propsNamed(ev, "RDATE")) > 0 || len(d.propsNamed(ev, "EXRULE")) > 0 {
			return fail("rdate")
		}
		if len(d.propsNamed(ev, "DTEND")) > 0 && len(d.propsNamed(ev, "DURATION")) > 0 {
			return fail("dtend-and-duration")
		}
		if ri := d.propsNamed(ev, "RECURRENCE-ID"); len(ri) > 0 {
			if _, ok := paramGet(splitParams(d.lines[ri[0]].params), "RANGE"); ok {
				return fail("recurrence-range")
			}
			a.overrides = append(a.overrides, ev)
		} else {
			if a.master != nil {
				return fail("multiple-masters")
			}
			a.master = ev
		}
		for _, name := range []string{"DTSTART", "DTEND", "RECURRENCE-ID", "EXDATE", "X-WR-TIMEZONE"} {
			for _, i := range d.propsNamed(ev, name) {
				l := d.lines[i]
				if name == "X-WR-TIMEZONE" {
					if _, err := loadLoc(l.value); err != nil {
						return fail("unknown-timezone")
					}
					continue
				}
				if p, ok := paramGet(splitParams(l.params), "TZID"); ok {
					if _, err := loadLoc(p.unquoted()); err != nil {
						return fail("unknown-timezone")
					}
				}
			}
		}
		if org := d.propsNamed(ev, "ORGANIZER"); len(org) == 1 {
			if !strings.HasPrefix(strings.ToLower(d.lines[org[0]].value), "mailto:") {
				return fail("non-mailto-organizer")
			}
		}
	}
	if a.master == nil {
		return fail("no-master")
	}
	return a
}

// classifyDoc 按原文对事件分类（§15.2.1）。比较一律大小写不敏感、去 mailto:、整串相等。
func classifyDoc(d *doc, self []string) synctypes.Classification {
	selfSet := map[string]bool{}
	for _, s := range self {
		if s = normAddr(s); s != "" {
			selfSet[s] = true
		}
	}
	a := analyze(d)
	evs := a.events
	master := a.master
	if master == nil && len(evs) > 0 {
		master = evs[0]
	}
	organizer := ""
	attendees := map[string]bool{}
	if master != nil {
		for _, i := range d.propsNamed(master, "ORGANIZER") {
			organizer = normAddr(d.lines[i].value)
			break
		}
		for _, i := range d.propsNamed(master, "ATTENDEE") {
			if addr := normAddr(d.lines[i].value); addr != "" {
				attendees[addr] = true
			}
		}
	}
	delegated, resource := false, false
	overrides := 0
	for _, ev := range evs {
		if len(d.propsNamed(ev, "RECURRENCE-ID")) > 0 {
			overrides++
		}
		for _, i := range d.propsNamed(ev, "ATTENDEE") {
			ps := splitParams(d.lines[i].params)
			if _, ok := paramGet(ps, "DELEGATED-FROM"); ok {
				delegated = true
			}
			if _, ok := paramGet(ps, "DELEGATED-TO"); ok {
				delegated = true
			}
			if p, ok := paramGet(ps, "CUTYPE"); ok {
				switch strings.ToUpper(p.unquoted()) {
				case "ROOM", "RESOURCE", "GROUP":
					resource = true
				}
			}
		}
		for _, i := range d.propsNamed(ev, "ORGANIZER") {
			if p, ok := paramGet(splitParams(d.lines[i].params), "SENT-BY"); ok && selfSet[normAddr(p.unquoted())] {
				delegated = true
			}
		}
	}
	participants := map[string]bool{}
	for addr := range attendees {
		if !selfSet[addr] {
			participants[addr] = true
		}
	}
	if organizer != "" && !selfSet[organizer] {
		participants[organizer] = true
	}
	selfInAttendees := false
	for addr := range attendees {
		if selfSet[addr] {
			selfInAttendees = true
		}
	}
	var class string
	switch {
	case organizer == "" && len(attendees) == 0:
		class = "personal"
	case organizer == "":
		class = "foreign"
	case selfSet[organizer]:
		class = "personal"
		if len(participants) > 0 {
			class = "organizer"
		}
	case selfInAttendees:
		class = "attendee"
	default:
		class = "foreign"
	}
	out := synctypes.Classification{Class: class, OthersCount: len(participants)}
	switch {
	case delegated:
		out.LockReason = LockDelegated
	case resource:
		out.LockReason = LockResource
	case len(participants) > maxOthers:
		out.LockReason = LockTooManyAttendees
	case overrides > maxOverrides:
		out.LockReason = LockTooManyOverrides
	case class == "foreign":
		out.LockReason = LockForeign
	case a.why != "":
		out.LockReason = LockUnpatchable
	}
	return out
}
