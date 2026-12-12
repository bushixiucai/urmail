package davfixture

import (
	"sort"

	"github.com/bushixiucai/urmail/internal/domain/collab"
)

// significantProps 是 RFC 5546 §2.1.4 的「重要变更」属性集合。
var significantProps = map[string]bool{"DTSTART": true, "DTEND": true, "DURATION": true, "RRULE": true, "RDATE": true, "EXDATE": true, "STATUS": true}

func strictParse(kind string, raw []byte) bool {
	if kind == KindCalendar {
		_, err := collab.ParseCalendar(string(raw))
		return err == nil
	}
	_, err := collab.ParseVCard(string(raw))
	return err == nil
}

// propFilter 返回 VEVENT 直属属性（已规范化，忽略服务器管理类与 SCHEDULE-STATUS），
// skipSelf 为 true 时再去掉本人的 ATTENDEE 行；onlySignificant 只留重要属性。
func (c *core) compProps(lines []string, ev vevent, skipSelf, onlySignificant bool) []string {
	all := directProps(lines, ev, serverManaged)
	out := all[:0:0]
	for _, p := range all {
		name, _, value := splitProp(p)
		if skipSelf && name == "ATTENDEE" && c.isSelf(normalizeAddress(value)) {
			continue
		}
		if onlySignificant && !significantProps[name] {
			continue
		}
		out = append(out, p)
	}
	return out
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (c *core) statusFor(addr string) string {
	switch {
	case c.cfg.undeliverable[addr]:
		return "3.7"
	case c.cfg.localUsers[addr]:
		return "1.2"
	}
	return "1.1"
}

// scheduledAttendees 返回应由服务器调度的非本人参会人（遵守 SCHEDULE-AGENT 开关）。
func (c *core) othersLocked(ev vevent) []attendee {
	var out []attendee
	for _, a := range ev.attendees {
		if c.isSelf(a.addr) || a.addr == "" {
			continue
		}
		if c.cfg.honorAgent && (a.agent == "CLIENT" || a.agent == "NONE") {
			continue
		}
		out = append(out, a)
	}
	return out
}

func (c *core) selfAttendee(ev vevent) (attendee, bool) {
	for _, a := range ev.attendees {
		if c.isSelf(a.addr) {
			return a, true
		}
	}
	return attendee{}, false
}

func eventMap(events []vevent) map[string]vevent {
	m := make(map[string]vevent, len(events))
	for _, ev := range events {
		if _, dup := m[ev.recurrenceID]; !dup {
			m[ev.recurrenceID] = ev
		}
	}
	return m
}

// scheduleOnPutLocked 实现 PUT 的隐式调度（RFC 6638 §3.2）。返回改写后的正文（写入 SCHEDULE-STATUS /
// 参会人覆盖 / SEQUENCE 改写）、产生的 iTIP 消息与（提供方用的）投递结果。
func (c *core) scheduleOnPutLocked(key string, oldRaw, body []byte, replyF, suppress bool) ([]byte, []ITIPMessage, []scheduleResult, *opError) {
	newLines := unfoldLines(string(body))
	newEvents := parseEvents(newLines)
	var oldLines []string
	var oldByRID map[string]vevent
	if oldRaw != nil {
		oldLines = unfoldLines(string(oldRaw))
		oldByRID = eventMap(parseEvents(oldLines))
	}
	var msgs []ITIPMessage
	var results []scheduleResult
	status := map[int]string{} // 逻辑行下标 → 要写入的 SCHEDULE-STATUS
	bumpSeq := map[int]int{}   // 事件下标 → 目标 SEQUENCE
	overwrite := false
	for i, ev := range newEvents {
		old, hadOld := oldByRID[ev.recurrenceID]
		selfOrganizer := ev.organizer != "" && c.isSelf(ev.organizer)
		others := c.othersLocked(ev)
		switch {
		case selfOrganizer && len(ev.attendees) > 0:
			changed := !hadOld || !equalStrings(c.compProps(newLines, ev, false, false), c.compProps(oldLines, old, false, false))
			significant := !hadOld || !equalStrings(c.compProps(newLines, ev, false, true), c.compProps(oldLines, old, false, true))
			oldSet := map[string]attendee{}
			if hadOld {
				for _, a := range old.attendees {
					oldSet[a.addr] = a
				}
			}
			nowSet := map[string]bool{}
			for _, a := range ev.attendees {
				nowSet[a.addr] = true
			}
			if suppress {
				continue
			}
			for _, a := range others {
				if c.cfg.undeliverable[a.addr] {
					if c.cfg.sched.writesStatus() {
						status[a.idx] = "3.7"
						results = append(results, scheduleResult{a.addr, "3.7"})
					}
					continue
				}
				_, existed := oldSet[a.addr]
				send := !existed || (changed && (c.cfg.notify == NotifyAll || significant))
				if !send {
					continue
				}
				msgs = append(msgs, ITIPMessage{Method: "REQUEST", UID: ev.uid, Sequence: ev.sequence, RecurrenceID: ev.recurrenceID,
					From: ev.organizer, To: a.addr, Key: key})
				if c.cfg.sched.writesStatus() {
					code := c.statusFor(a.addr)
					status[a.idx] = code
					results = append(results, scheduleResult{a.addr, code})
				}
			}
			if hadOld {
				for _, a := range old.attendees {
					if c.isSelf(a.addr) || nowSet[a.addr] || c.cfg.undeliverable[a.addr] ||
						(c.cfg.honorAgent && (a.agent == "CLIENT" || a.agent == "NONE")) {
						continue
					}
					msgs = append(msgs, ITIPMessage{Method: "CANCEL", UID: ev.uid, Sequence: ev.sequence, RecurrenceID: ev.recurrenceID,
						From: ev.organizer, To: a.addr, Key: key})
				}
			}
			if c.cfg.rewriteSeq && hadOld && changed {
				bumpSeq[i] = ev.sequence + 1
			}
		case ev.organizer != "" && !selfOrganizer:
			me, isAtt := c.selfAttendee(ev)
			if !isAtt || !hadOld {
				continue
			}
			oldMe, _ := c.selfAttendee(old)
			if !equalStrings(c.compProps(newLines, ev, true, false), c.compProps(oldLines, old, true, false)) {
				if c.cfg.attendeePolicy == RejectNonPartstat {
					return nil, nil, nil, &opError{code: opAttendeeEdit}
				}
				overwrite = true
			}
			if me.partstat != "" && me.partstat != oldMe.partstat && !suppress && (!replyF || !c.cfg.honorReply) {
				msgs = append(msgs, ITIPMessage{Method: "REPLY", UID: ev.uid, Sequence: ev.sequence, RecurrenceID: ev.recurrenceID,
					From: me.addr, To: ev.organizer, Key: key, PartStat: me.partstat})
			}
		}
	}
	lines := newLines
	if overwrite {
		lines = overwriteAttendeeEdit(c, oldLines, newLines)
		newEvents = parseEvents(lines)
	}
	for idx, code := range status {
		name, params, value := splitProp(lines[idx])
		lines[idx] = joinProp(name, setParam(params, "SCHEDULE-STATUS", code), value)
	}
	if len(bumpSeq) > 0 {
		order := make([]int, 0, len(bumpSeq))
		for i := range bumpSeq {
			order = append(order, i)
		}
		sort.Sort(sort.Reverse(sort.IntSlice(order)))
		for _, i := range order {
			lines = setEventSequence(lines, newEvents[i], bumpSeq[i])
		}
	}
	sort.SliceStable(msgs, func(i, j int) bool { return msgs[i].Method < msgs[j].Method })
	return joinLines(lines), msgs, results, nil
}

// overwriteAttendeeEdit 实现 AcceptThenOverwrite：保留旧文档，仅采纳新文档里本人的 PARTSTAT。
func overwriteAttendeeEdit(c *core, oldLines, newLines []string) []string {
	out := append([]string(nil), oldLines...)
	newByRID := eventMap(parseEvents(newLines))
	for _, oldEv := range parseEvents(out) {
		nev, ok := newByRID[oldEv.recurrenceID]
		if !ok {
			continue
		}
		me, ok1 := c.selfAttendee(nev)
		mine, ok2 := c.selfAttendee(oldEv)
		if !ok1 || !ok2 {
			continue
		}
		name, params, value := splitProp(out[mine.idx])
		out[mine.idx] = joinProp(name, setParam(params, "PARTSTAT", me.partstat), value)
	}
	return out
}

// scheduleOnDeleteLocked 实现 DELETE 的隐式调度：组织者删除 → CANCEL；参会人删除 → REPLY(DECLINED)。
func (c *core) scheduleOnDeleteLocked(key string, oldRaw []byte, replyF, suppress bool) []ITIPMessage {
	if suppress {
		return nil
	}
	lines := unfoldLines(string(oldRaw))
	events := parseEvents(lines)
	if len(events) == 0 {
		return nil
	}
	master := events[0]
	for _, ev := range events {
		if ev.recurrenceID == "" {
			master = ev
			break
		}
	}
	var msgs []ITIPMessage
	switch {
	case master.organizer != "" && c.isSelf(master.organizer):
		for _, a := range c.othersLocked(master) {
			if c.cfg.undeliverable[a.addr] {
				continue
			}
			msgs = append(msgs, ITIPMessage{Method: "CANCEL", UID: master.uid, Sequence: master.sequence,
				From: master.organizer, To: a.addr, Key: key})
		}
	case master.organizer != "":
		if me, ok := c.selfAttendee(master); ok && (!replyF || !c.cfg.honorReply) && !c.cfg.undeliverable[master.organizer] {
			msgs = append(msgs, ITIPMessage{Method: "REPLY", UID: master.uid, Sequence: master.sequence,
				From: me.addr, To: master.organizer, Key: key, PartStat: "DECLINED"})
		}
	}
	return msgs
}
