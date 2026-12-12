package davfixture

import (
	"strings"
	"testing"
)

const (
	bob   = "bob@remote.example"
	carol = "carol@remote.example"
	me    = "alice@fixture.example"
)

// meeting 构造由 alice（夹具的「本人」）组织的会议。
func meeting(uid, summary, start string, attendees ...string) []byte {
	extra := make([]string, 0, 2+len(attendees))
	extra = append(extra, "ORGANIZER;CN=Alice:mailto:"+me, "SEQUENCE:0")
	for _, a := range attendees {
		extra = append(extra, "ATTENDEE;PARTSTAT=NEEDS-ACTION;RSVP=TRUE:mailto:"+a)
	}
	raw := string(ics(uid, summary, extra...))
	if start != "" {
		raw = strings.Replace(raw, "DTSTART:20261215T090000Z", "DTSTART:"+start, 1)
	}
	return []byte(raw)
}

// invited 构造外部组织者邀请 alice 的会议。
func invited(uid, summary, partstat string) []byte {
	return ics(uid, summary, "ORGANIZER:mailto:boss@remote.example", "SEQUENCE:0",
		"ATTENDEE;PARTSTAT="+partstat+":mailto:"+me, "ATTENDEE;PARTSTAT=ACCEPTED:mailto:boss@remote.example")
}

func msgsOf(fx *Server, method, to string) []ITIPMessage {
	var out []ITIPMessage
	for _, m := range fx.ITIPLog() {
		if (method == "" || m.Method == method) && (to == "" || m.To == to) {
			out = append(out, m)
		}
	}
	return out
}

func readBack(t *testing.T, fx *Server, key string) string {
	t.Helper()
	r := do(t, fx, "GET", calCollPath+key, nil, "")
	if r.code != 200 {
		t.Fatalf("GET %s: %d", key, r.code)
	}
	return r.body
}

func TestSchedulingModeMatrix(t *testing.T) {
	cases := []struct {
		mode       SchedMode
		declares   bool
		schedules  bool
		writesStat bool
	}{
		{SchedAuto, true, true, true},
		{SchedNone, false, false, false},
		{SchedLiar, false, true, true},
		{SchedSilent, true, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.mode.String(), func(t *testing.T) {
			fx := New(t, WithScheduling(tc.mode))
			if fx.SchedMode() != tc.mode {
				t.Fatal("SchedMode accessor")
			}
			do(t, fx, "PUT", calCollPath+"m.ics", nil, string(meeting("m1", "Sync", "", bob, carol)))
			dav := do(t, fx, "OPTIONS", calCollPath, nil, "").header.Get("DAV")
			if got := strings.Contains(dav, "calendar-auto-schedule"); got != tc.declares {
				t.Fatalf("declares=%v want %v (%q)", got, tc.declares, dav)
			}
			reqs := msgsOf(fx, "REQUEST", "")
			if got := len(reqs) == 2; got != tc.schedules {
				t.Fatalf("schedules=%v want %v: %+v", got, tc.schedules, reqs)
			}
			body := readBack(t, fx, "m.ics")
			if got := strings.Contains(body, "SCHEDULE-STATUS=1.1"); got != tc.writesStat {
				t.Fatalf("SCHEDULE-STATUS present=%v want %v\n%s", got, tc.writesStat, body)
			}
			if tc.schedules {
				for _, m := range reqs {
					if m.From != me || m.UID != "m1" || m.Key != "m.ics" || m.FromHash != AddressHash(nil, me) || m.ToHash != AddressHash(nil, m.To) {
						t.Fatalf("iTIP record %+v", m)
					}
				}
			}
		})
	}
}

func TestSchedulingOrganizerLifecycle(t *testing.T) {
	fx := New(t, WithScheduling(SchedAuto))
	do(t, fx, "PUT", calCollPath+"m.ics", nil, string(meeting("m1", "v1", "", bob)))
	if n := len(msgsOf(fx, "REQUEST", bob)); n != 1 {
		t.Fatalf("initial REQUEST: %d", n)
	}
	// 读回内容原样再写：既不改变也不重发。
	back := readBack(t, fx, "m.ics")
	do(t, fx, "PUT", calCollPath+"m.ics", nil, back)
	if n := len(fx.ITIPLog()); n != 1 {
		t.Fatalf("re-PUT of read-back content sent %d messages", n)
	}
	// 修改：新参会人得到 REQUEST，已有参会人（NotifyAll）也得到更新。
	do(t, fx, "PUT", calCollPath+"m.ics", nil, string(meeting("m1", "v2", "", bob, carol)))
	if len(msgsOf(fx, "REQUEST", bob)) != 2 || len(msgsOf(fx, "REQUEST", carol)) != 1 {
		t.Fatalf("after update: %+v", fx.ITIPLog())
	}
	// 去掉参会人 → 该参会人 CANCEL。
	do(t, fx, "PUT", calCollPath+"m.ics", nil, string(meeting("m1", "v2", "", bob)))
	if c := msgsOf(fx, "CANCEL", carol); len(c) != 1 {
		t.Fatalf("removed attendee must get CANCEL: %+v", fx.ITIPLog())
	}
	if len(msgsOf(fx, "CANCEL", bob)) != 0 {
		t.Fatal("remaining attendee must not be canceled")
	}
	// 删除 → 余下参会人 CANCEL。
	if r := do(t, fx, "DELETE", calCollPath+"m.ics", nil, ""); r.code != 204 {
		t.Fatalf("delete: %d", r.code)
	}
	if len(msgsOf(fx, "CANCEL", bob)) != 1 {
		t.Fatalf("delete must CANCEL: %+v", fx.ITIPLog())
	}
	// 序号单调递增。
	for i, m := range fx.ITIPLog() {
		if m.Seq != i+1 {
			t.Fatalf("ITIP seq %d at index %d", m.Seq, i)
		}
	}
}

func TestSchedulingNotifySignificantOnly(t *testing.T) {
	fx := New(t, WithScheduling(SchedAuto), WithNotifyPolicy(NotifySignificant))
	do(t, fx, "PUT", calCollPath+"m.ics", nil, string(meeting("m1", "v1", "", bob)))
	do(t, fx, "PUT", calCollPath+"m.ics", nil, string(meeting("m1", "only title", "", bob)))
	if n := len(msgsOf(fx, "REQUEST", bob)); n != 1 {
		t.Fatalf("non-significant edit must not notify: %d", n)
	}
	do(t, fx, "PUT", calCollPath+"m.ics", nil, string(meeting("m1", "only title", "20261216T090000Z", bob)))
	if n := len(msgsOf(fx, "REQUEST", bob)); n != 2 {
		t.Fatalf("DTSTART change must notify: %d", n)
	}
}

func TestSchedulingScheduleAgentAndStatuses(t *testing.T) {
	body := func(extraAtt ...string) string {
		extra := append([]string{"ORGANIZER:mailto:" + me, "SEQUENCE:0"}, extraAtt...)
		return string(ics("m1", "x", extra...))
	}
	att := []string{
		"ATTENDEE;SCHEDULE-AGENT=CLIENT:mailto:client@remote.example",
		"ATTENDEE;SCHEDULE-AGENT=NONE:mailto:none@remote.example",
		"ATTENDEE:mailto:server@remote.example",
		"ATTENDEE:mailto:local@fixture.example",
		"ATTENDEE:mailto:ghost@nowhere.invalid",
	}
	fx := New(t, WithScheduling(SchedAuto), WithLocalUsers("local@fixture.example"), WithUndeliverable("ghost@nowhere.invalid"))
	do(t, fx, "PUT", calCollPath+"m.ics", nil, body(att...))
	if len(msgsOf(fx, "REQUEST", "client@remote.example"))+len(msgsOf(fx, "REQUEST", "none@remote.example")) != 0 {
		t.Fatalf("SCHEDULE-AGENT=CLIENT/NONE attendees must not be scheduled: %+v", fx.ITIPLog())
	}
	if len(msgsOf(fx, "REQUEST", "server@remote.example")) != 1 || len(msgsOf(fx, "REQUEST", "local@fixture.example")) != 1 {
		t.Fatalf("server-scheduled attendees: %+v", fx.ITIPLog())
	}
	if len(msgsOf(fx, "REQUEST", "ghost@nowhere.invalid")) != 0 {
		t.Fatal("undeliverable attendee must not produce a message")
	}
	rb := readBack(t, fx, "m.ics")
	for _, want := range []string{"SCHEDULE-STATUS=1.1:mailto:server@remote.example", "SCHEDULE-STATUS=1.2:mailto:local@fixture.example", "SCHEDULE-STATUS=3.7:mailto:ghost@nowhere.invalid"} {
		if !strings.Contains(strings.ReplaceAll(rb, "\r\n ", ""), want) {
			t.Fatalf("read-back lacks %q:\n%s", want, rb)
		}
	}
	if strings.Contains(rb, "SCHEDULE-STATUS=1.1:mailto:client@") {
		t.Fatal("client-scheduled attendee must carry no status")
	}

	// 不遵守 SCHEDULE-AGENT 的服务器：照样调度。
	fx2 := New(t, WithScheduling(SchedAuto), WithHonorScheduleAgent(false))
	do(t, fx2, "PUT", calCollPath+"m.ics", nil, body(att[0]))
	if len(msgsOf(fx2, "REQUEST", "client@remote.example")) != 1 {
		t.Fatal("honorAgent=false must schedule SCHEDULE-AGENT=CLIENT attendees")
	}
}

func TestSchedulingAttendeeRepliesAndPolicies(t *testing.T) {
	t.Run("partstat change sends REPLY", func(t *testing.T) {
		fx := New(t, WithScheduling(SchedAuto))
		fx.Seed(KindCalendar, Item{Key: "i.ics", Raw: invited("i1", "Board", "NEEDS-ACTION")})
		r := do(t, fx, "PUT", calCollPath+"i.ics", nil, string(invited("i1", "Board", "ACCEPTED")))
		if r.code != 204 {
			t.Fatalf("accept: %d %s", r.code, r.body)
		}
		rep := msgsOf(fx, "REPLY", "boss@remote.example")
		if len(rep) != 1 || rep[0].PartStat != "ACCEPTED" || rep[0].From != me {
			t.Fatalf("REPLY: %+v", fx.ITIPLog())
		}
		// 再次写入同样的 PARTSTAT：不再回复。
		do(t, fx, "PUT", calCollPath+"i.ics", nil, string(invited("i1", "Board", "ACCEPTED")))
		if len(msgsOf(fx, "REPLY", "")) != 1 {
			t.Fatalf("unchanged PARTSTAT replied again: %+v", fx.ITIPLog())
		}
	})
	t.Run("Schedule-Reply F suppresses", func(t *testing.T) {
		fx := New(t, WithScheduling(SchedAuto))
		fx.Seed(KindCalendar, Item{Key: "i.ics", Raw: invited("i1", "Board", "NEEDS-ACTION")})
		do(t, fx, "PUT", calCollPath+"i.ics", map[string]string{"Schedule-Reply": "F"}, string(invited("i1", "Board", "TENTATIVE")))
		if len(fx.ITIPLog()) != 0 {
			t.Fatalf("Schedule-Reply: F ignored: %+v", fx.ITIPLog())
		}
		fx2 := New(t, WithScheduling(SchedAuto), WithHonorScheduleReply(false))
		fx2.Seed(KindCalendar, Item{Key: "i.ics", Raw: invited("i1", "Board", "NEEDS-ACTION")})
		do(t, fx2, "PUT", calCollPath+"i.ics", map[string]string{"Schedule-Reply": "F"}, string(invited("i1", "Board", "TENTATIVE")))
		if len(msgsOf(fx2, "REPLY", "")) != 1 {
			t.Fatal("a server ignoring Schedule-Reply must still reply")
		}
	})
	t.Run("delete as attendee sends DECLINED", func(t *testing.T) {
		fx := New(t, WithScheduling(SchedAuto))
		fx.Seed(KindCalendar, Item{Key: "i.ics", Raw: invited("i1", "Board", "ACCEPTED")})
		if r := do(t, fx, "DELETE", calCollPath+"i.ics", nil, ""); r.code != 204 {
			t.Fatalf("delete: %d", r.code)
		}
		rep := msgsOf(fx, "REPLY", "boss@remote.example")
		if len(rep) != 1 || rep[0].PartStat != "DECLINED" {
			t.Fatalf("DECLINED REPLY: %+v", fx.ITIPLog())
		}
		fx3 := New(t, WithScheduling(SchedAuto))
		fx3.Seed(KindCalendar, Item{Key: "i.ics", Raw: invited("i1", "Board", "ACCEPTED")})
		do(t, fx3, "DELETE", calCollPath+"i.ics", map[string]string{"Schedule-Reply": "F"}, "")
		if len(fx3.ITIPLog()) != 0 {
			t.Fatal("Schedule-Reply: F on DELETE ignored")
		}
	})
	t.Run("reject non-partstat edit", func(t *testing.T) {
		fx := New(t, WithScheduling(SchedAuto), WithAttendeeEditPolicy(RejectNonPartstat))
		fx.Seed(KindCalendar, Item{Key: "i.ics", Raw: invited("i1", "Board", "NEEDS-ACTION")})
		r := do(t, fx, "PUT", calCollPath+"i.ics", nil, string(invited("i1", "Hijacked title", "ACCEPTED")))
		if r.code != 403 || !strings.Contains(r.body, "allowed-attendee-scheduling-object-change") {
			t.Fatalf("expected 403: %d %s", r.code, r.body)
		}
		if it, _ := fx.Item(KindCalendar, "i.ics"); !strings.Contains(string(it.Raw), "SUMMARY:Board") {
			t.Fatal("rejected edit must not persist")
		}
	})
	t.Run("accept then overwrite", func(t *testing.T) {
		fx := New(t, WithScheduling(SchedAuto), WithAttendeeEditPolicy(AcceptThenOverwrite))
		fx.Seed(KindCalendar, Item{Key: "i.ics", Raw: invited("i1", "Board", "NEEDS-ACTION")})
		r := do(t, fx, "PUT", calCollPath+"i.ics", nil, string(invited("i1", "Hijacked title", "ACCEPTED")))
		if r.code != 204 && r.code != 201 {
			t.Fatalf("expected success: %d %s", r.code, r.body)
		}
		it, _ := fx.Item(KindCalendar, "i.ics")
		s := string(it.Raw)
		if !strings.Contains(s, "SUMMARY:Board") || strings.Contains(s, "Hijacked") || !strings.Contains(s, "PARTSTAT=ACCEPTED:mailto:"+me) {
			t.Fatalf("overwrite semantics:\n%s", s)
		}
		// 仅 PARTSTAT 被采纳 → 仍然回复了组织者。
		if len(msgsOf(fx, "REPLY", "boss@remote.example")) != 1 {
			t.Fatalf("REPLY: %+v", fx.ITIPLog())
		}
	})
}

func TestSchedulingNoneModeStaysSilentAndHonest(t *testing.T) {
	fx := New(t, WithScheduling(SchedNone))
	fx.Seed(KindCalendar, Item{Key: "i.ics", Raw: invited("i1", "Board", "NEEDS-ACTION")})
	do(t, fx, "PUT", calCollPath+"m.ics", nil, string(meeting("m1", "x", "", bob)))
	do(t, fx, "PUT", calCollPath+"i.ics", nil, string(invited("i1", "Board", "ACCEPTED")))
	do(t, fx, "DELETE", calCollPath+"m.ics", nil, "")
	if len(fx.ITIPLog()) != 0 {
		t.Fatalf("none mode scheduled: %+v", fx.ITIPLog())
	}
}

func TestSchedulingRewriteSequence(t *testing.T) {
	fx := New(t, WithScheduling(SchedAuto), WithRewriteSequence(true))
	do(t, fx, "PUT", calCollPath+"m.ics", nil, string(meeting("m1", "v1", "", bob)))
	do(t, fx, "PUT", calCollPath+"m.ics", nil, string(meeting("m1", "v2", "", bob)))
	if body := readBack(t, fx, "m.ics"); !strings.Contains(body, "SEQUENCE:1") {
		t.Fatalf("server did not bump SEQUENCE:\n%s", body)
	}
}

func TestSchedulingPerInstanceITIP(t *testing.T) {
	fx := New(t, WithScheduling(SchedAuto))
	series := string(ics("rec", "Series", "ORGANIZER:mailto:"+me, "SEQUENCE:0", "RRULE:FREQ=DAILY;COUNT=3", "ATTENDEE:mailto:"+bob))
	override := strings.Join([]string{"BEGIN:VEVENT", "UID:rec", "DTSTAMP:20261201T100000Z", "RECURRENCE-ID:20261216T090000Z", "DTSTART:20261216T100000Z",
		"DTEND:20261216T110000Z", "SUMMARY:Moved", "ORGANIZER:mailto:" + me, "SEQUENCE:0", "ATTENDEE:mailto:" + bob, "END:VEVENT"}, "\r\n") + "\r\n"
	full := strings.Replace(series, "END:VCALENDAR", override+"END:VCALENDAR", 1)
	do(t, fx, "PUT", calCollPath+"rec.ics", nil, full)
	rids := map[string]int{}
	for _, m := range msgsOf(fx, "REQUEST", bob) {
		rids[m.RecurrenceID]++
	}
	if len(rids) != 2 || rids[""] != 1 || rids["20261216T090000Z"] != 1 {
		t.Fatalf("per-instance REQUESTs: %+v", fx.ITIPLog())
	}
}

func TestSchedulingReadOnlyAndFaultsDoNotSchedule(t *testing.T) {
	fx := New(t, WithScheduling(SchedAuto))
	fx.Fault().Status(500, On("PUT"), Times(1))
	do(t, fx, "PUT", calCollPath+"m.ics", nil, string(meeting("m1", "v1", "", bob)))
	if len(fx.ITIPLog()) != 0 {
		t.Fatal("a non-applied failure must not schedule")
	}
	// 响应丢失但请求已落地：调度已发生（urMail 因此不能再自己发 iMIP）。
	fx.Fault().Timeout(true, On("PUT"), Times(1))
	_, _ = doErr(fx, "PUT", calCollPath+"m.ics", nil, string(meeting("m1", "v1", "", bob)))
	if len(msgsOf(fx, "REQUEST", bob)) != 1 {
		t.Fatalf("applied-but-lost write must have scheduled: %+v", fx.ITIPLog())
	}
}
