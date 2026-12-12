package davfixture

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/bushixiucai/urmail/internal/webmail"
)

func invitation(method, uid string, seq int, to ...string) webmail.Outgoing {
	cal := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//urmail//EN\r\nMETHOD:" + method + "\r\nBEGIN:VEVENT\r\nUID:" + uid +
		"\r\nSEQUENCE:" + itoa(seq) + "\r\nDTSTAMP:20261201T100000Z\r\nDTSTART:20261215T090000Z\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
	return webmail.Outgoing{
		From: "Alice <" + me + ">", To: to, Subject: "Invitation",
		Attachments: []webmail.OutgoingAttachment{{Filename: "invite.ics", ContentType: `text/calendar; method=` + method + `; charset=UTF-8`, Content: []byte(cal)}},
	}
}

func TestIMIPSinkRecordsInvitations(t *testing.T) {
	sink := NewIMIPSink()
	sub, err := sink.Send(context.Background(), me, "", invitation("REQUEST", "u1", 2, "Bob <"+bob+">", carol))
	if err != nil || len(sub.Raw) == 0 {
		t.Fatalf("send: %v raw=%d", err, len(sub.Raw))
	}
	sent := sink.Sent()
	if len(sent) != 2 || sent[0].Method != "REQUEST" || sent[0].UID != "u1" || sent[0].Sequence != 2 || sent[0].From != me ||
		sent[0].To != bob || sent[1].To != carol || sent[0].Seq != 1 || sent[1].Seq != 2 {
		t.Fatalf("sent: %+v", sent)
	}
	if sent[0].ToHash != AddressHash(nil, bob) || sent[0].FromHash != AddressHash(nil, "mailto:"+me) {
		t.Fatal("address hashes")
	}
	if len(sink.Outgoing()) != 1 || sink.Attempts() != 1 {
		t.Fatal("outgoing/attempts")
	}
	// 盐隔离：不同盐得到不同哈希。
	sink2 := NewIMIPSink()
	sink2.SetSalt([]byte("other-tenant"))
	_, _ = sink2.Send(context.Background(), me, "", invitation("CANCEL", "u1", 3, bob))
	if sink2.Sent()[0].ToHash == sent[0].ToHash {
		t.Fatal("salt not applied")
	}
	sink.Reset()
	if len(sink.Sent()) != 0 || sink.Attempts() != 0 {
		t.Fatal("reset")
	}
}

func TestIMIPSinkExtractsFromRawAndText(t *testing.T) {
	sink := NewIMIPSink()
	cal := "BEGIN:VCALENDAR\r\nMETHOD:REPLY\r\nBEGIN:VEVENT\r\nUID:r1\r\nSEQUENCE:4\r\nRECURRENCE-ID:20261216T090000Z\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
	_, _ = sink.Send(context.Background(), me, "", webmail.Outgoing{To: []string{bob}, Raw: []byte("Subject: x\r\n\r\n" + cal)})
	_, _ = sink.Send(context.Background(), me, "", webmail.Outgoing{To: []string{bob}, Text: cal})
	for _, m := range sink.Sent() {
		if m.Method != "REPLY" || m.UID != "r1" || m.Sequence != 4 || m.RecurrenceID != "20261216T090000Z" {
			t.Fatalf("extraction: %+v", m)
		}
	}
	// 普通邮件：方法为空，不被当作 iTIP。
	sink.Reset()
	_, _ = sink.Send(context.Background(), me, "", webmail.Outgoing{To: []string{bob}, Subject: "hi", Text: "hello"})
	if m := sink.Sent(); len(m) != 1 || m[0].Method != "" || m[0].UID != "" {
		t.Fatalf("plain mail: %+v", m)
	}
}

func TestIMIPSinkFailureInjection(t *testing.T) {
	sink := NewIMIPSink()
	boom := errors.New("smtp down")
	sink.FailNext(2, boom)
	for i := 0; i < 2; i++ {
		if _, err := sink.Send(context.Background(), me, "", invitation("REQUEST", "u", 0, bob)); !errors.Is(err, boom) {
			t.Fatalf("failure %d: %v", i, err)
		}
	}
	if len(sink.Sent()) != 0 || sink.Attempts() != 2 {
		t.Fatalf("failed sends must not be recorded: %d, attempts=%d", len(sink.Sent()), sink.Attempts())
	}
	sink.UncertainNext(1, nil)
	_, err := sink.Send(context.Background(), me, "", invitation("REQUEST", "u", 0, bob))
	if !errors.Is(err, webmail.ErrSubmitUncertain) {
		t.Fatalf("uncertain: %v", err)
	}
	if len(sink.Sent()) != 1 {
		t.Fatal("an uncertain send is recorded: the mail did go out")
	}
	if _, err := sink.Send(context.Background(), me, "", invitation("REQUEST", "u", 1, bob)); err != nil {
		t.Fatalf("recovered: %v", err)
	}
}

func TestIMIPSinkConcurrent(t *testing.T) {
	sink := NewIMIPSink()
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_, _ = sink.Send(context.Background(), me, "", invitation("REQUEST", "u"+itoa(i), j, bob))
				_ = sink.Sent()
			}
		}(i)
	}
	wg.Wait()
	sent := sink.Sent()
	if len(sent) != 320 {
		t.Fatalf("recorded %d", len(sent))
	}
	seen := map[int]bool{}
	for _, m := range sent {
		if seen[m.Seq] {
			t.Fatalf("duplicate Seq %d", m.Seq)
		}
		seen[m.Seq] = true
	}
}

func TestConsistencyCheck(t *testing.T) {
	fx := New(t, WithScheduling(SchedAuto))
	sink := NewIMIPSink()
	do(t, fx, "PUT", calCollPath+"m.ics", nil, string(meeting("m1", "v1", "", bob)))

	// 服务器已调度 → urMail 不应再发：当前一致。
	changes := []ExpectedChange{{UID: "m1", Sequence: 0, Method: "REQUEST", Recipients: []string{bob}, Want: ExpectOnce}}
	if err := CheckConsistency(fx, sink, changes); err != nil {
		t.Fatalf("consistent state flagged: %v", err)
	}
	// 双发：urMail 也发了同一版本 → 违反单一发送方不变量。
	_, _ = sink.Send(context.Background(), me, "", invitation("REQUEST", "m1", 0, bob))
	err := CheckConsistency(fx, sink, changes)
	if err == nil || !strings.Contains(err.Error(), "duplicate delivery") {
		t.Fatalf("double send not detected: %v", err)
	}
	counts := Counts(fx, sink)
	if len(counts) != 1 || counts[0].ITIP != 1 || counts[0].IMIP != 1 {
		t.Fatalf("counts: %+v", counts)
	}

	// 不同版本、不同收件人互不干扰。
	sink.Reset()
	_, _ = sink.Send(context.Background(), me, "", invitation("REQUEST", "m1", 1, bob))
	_, _ = sink.Send(context.Background(), me, "", invitation("REQUEST", "m1", 0, carol))
	if err := CheckConsistency(fx, sink, nil); err != nil {
		t.Fatalf("distinct versions/recipients flagged: %v", err)
	}
	// ExpectNone / AnySequence / ExpectOnce 缺失。
	if err := CheckConsistency(fx, sink, []ExpectedChange{{UID: "m1", Sequence: AnySequence, Method: "CANCEL", Want: ExpectNone}}); err != nil {
		t.Fatalf("ExpectNone: %v", err)
	}
	if err := CheckConsistency(fx, sink, []ExpectedChange{{UID: "m1", Sequence: AnySequence, Method: "REQUEST", Recipients: []string{carol}, Want: ExpectNone}}); err == nil {
		t.Fatal("ExpectNone must fail when a message exists")
	}
	if err := CheckConsistency(fx, sink, []ExpectedChange{{UID: "m1", Sequence: 9, Method: "REQUEST", Recipients: []string{bob}, Want: ExpectOnce}}); err == nil {
		t.Fatal("ExpectOnce must fail when nothing was sent")
	}
	if err := CheckConsistency(fx, sink, []ExpectedChange{{UID: "m1", Method: "REQUEST", Want: ExpectOnce}}); err == nil {
		t.Fatal("ExpectOnce without recipients is a test bug and must be reported")
	}
	// nil 参数合法。
	if err := CheckConsistency(nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	ConsistencyCheck(t, nil, sink, nil)
}

// 「撒谎」服务器 + 把「不声明」当「不调度」的客户端 → 双发，可被夹具检出。
func TestLiarModeProducesDetectableDoubleSend(t *testing.T) {
	fx := New(t, WithScheduling(SchedLiar))
	sink := NewIMIPSink()
	do(t, fx, "PUT", calCollPath+"m.ics", nil, string(meeting("m1", "v1", "", bob)))
	dav := do(t, fx, "OPTIONS", calCollPath, nil, "").header.Get("DAV")
	if strings.Contains(dav, "calendar-auto-schedule") {
		t.Fatal("liar must not declare scheduling")
	}
	// 天真的客户端据 DAV 头判断「服务器不调度」，自己发 iMIP。
	_, _ = sink.Send(context.Background(), me, "", invitation("REQUEST", "m1", 0, bob))
	if err := CheckConsistency(fx, sink, nil); err == nil {
		t.Fatal("double send under a lying server went undetected")
	}
	// 读回里的 SCHEDULE-STATUS 是真实证据，可用来识别撒谎。
	if !strings.Contains(readBack(t, fx, "m.ics"), "SCHEDULE-STATUS=1.1") {
		t.Fatal("liar mode must expose evidence through SCHEDULE-STATUS")
	}
}
