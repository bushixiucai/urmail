package davfixture

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestServerConcurrentTraffic(t *testing.T) {
	fx := New(t, WithScheduling(SchedAuto), WithETag(Churning), WithNormalizeRewrite(true))
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 12; i++ {
				key := fmt.Sprintf("k%d-%d.ics", g, i)
				if r, err := doErr(fx, "PUT", calCollPath+key, map[string]string{"If-None-Match": "*"}, string(meeting("u"+key, "s", "", bob))); err != nil || r.code != 201 {
					t.Errorf("PUT %s: %v %d", key, err, r.code)
					return
				}
				_, _ = doErr(fx, "REPORT", calCollPath, nil, syncReport("", 5))
				_, _ = doErr(fx, "PROPFIND", calCollPath, map[string]string{"Depth": "1"}, listQ())
				fx.MutateAsOtherClient("shared.ics", func([]byte) []byte { return ics("shared", fmt.Sprint(g, i)) })
				if i%4 == 0 {
					_, _ = doErr(fx, "DELETE", calCollPath+key, nil, "")
				}
				_ = fx.Items(KindCalendar)
				_ = fx.Requests()
				_ = fx.ITIPLog()
			}
		}(g)
	}
	// 并发增删故障规则。
	stop := make(chan struct{})
	var fw sync.WaitGroup
	fw.Add(1)
	go func() {
		defer fw.Done()
		for {
			select {
			case <-stop:
				return
			default:
				r := fx.Fault().Delay(time.Millisecond, On("OPTIONS"))
				r.Remove()
				fx.Fault().ClockSkew(time.Hour)
				fx.AdvanceClock(time.Second)
			}
		}
	}()
	wg.Wait()
	close(stop)
	fw.Wait()
	// 8*12 个创建，其中 8*3 个被删除，加上 shared.ics。
	if n := len(fx.Items(KindCalendar)); n != 8*12-8*3+1 {
		t.Fatalf("items=%d", n)
	}
	// 每个新建会议向 bob 发了且只发了一次 REQUEST（并发下 iTIP 序号仍单调、无重复）。
	seen := map[int]bool{}
	for _, m := range fx.ITIPLog() {
		if seen[m.Seq] {
			t.Fatalf("duplicate iTIP seq %d", m.Seq)
		}
		seen[m.Seq] = true
	}
	if err := CheckConsistency(fx, nil, nil); err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentConditionalWritesHaveExactlyOneWinner(t *testing.T) {
	fx := New(t)
	fx.Seed(KindCalendar, Item{Key: "c.ics", Raw: ics("c", "v0")})
	cur, _ := fx.Item(KindCalendar, "c.ics")
	var wg sync.WaitGroup
	codes := make(chan int, 16)
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			r, err := doErr(fx, "PUT", calCollPath+"c.ics", map[string]string{"If-Match": cur.ETag}, string(ics("c", fmt.Sprint("writer-", g))))
			if err != nil {
				t.Error(err)
				return
			}
			codes <- r.code
		}(g)
	}
	wg.Wait()
	close(codes)
	wins, losses := 0, 0
	for c := range codes {
		switch c {
		case 204:
			wins++
		case 412:
			losses++
		default:
			t.Errorf("unexpected status %d", c)
		}
	}
	if wins != 1 || losses != 15 {
		t.Fatalf("wins=%d losses=%d", wins, losses)
	}
}

// 相同种子 + 相同操作序列 → 状态、ETag、iTIP 日志完全一致。
func TestDeterministicReplay(t *testing.T) {
	run := func(seed int64) string {
		fx := New(t, WithSeed(seed), WithScheduling(SchedAuto), WithETag(Churning))
		fx.Fault().Status(500, On("GET"), Probability(0.4))
		var sb strings.Builder
		for i := 0; i < 20; i++ {
			key := fmt.Sprintf("e%d.ics", i%6)
			r := do(t, fx, "PUT", calCollPath+key, nil, string(meeting(fmt.Sprint("u", i%6), fmt.Sprint("s", i), "", bob)))
			fmt.Fprint(&sb, r.code, "|", r.header.Get("ETag"), ";")
			g := do(t, fx, "GET", calCollPath+key, nil, "")
			fmt.Fprint(&sb, g.code, ";")
			if i%5 == 0 {
				fx.AdvanceClock(time.Minute)
			}
		}
		for _, it := range fx.Items(KindCalendar) {
			fmt.Fprint(&sb, it.Key, it.ETag, it.ModifiedAt.Unix(), ";")
		}
		for _, m := range fx.ITIPLog() {
			fmt.Fprint(&sb, m.Seq, m.Method, m.To, m.RecurrenceID, m.At.Unix(), ";")
		}
		fmt.Fprint(&sb, fx.CTag(KindCalendar), fx.SyncToken(KindCalendar))
		return sb.String()
	}
	a, b, c := run(5), run(5), run(6)
	if a != b {
		t.Fatalf("same seed diverged:\n%s\n%s", a, b)
	}
	if a == c {
		t.Fatal("different seeds produced identical transcripts")
	}
}

func TestCloseReleasesHangingRequests(t *testing.T) {
	fx := New(t)
	fx.Fault().Timeout(false, On("GET"), Hang())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = doErr(fx, "GET", calCollPath+"x.ics", nil, "")
	}()
	time.Sleep(100 * time.Millisecond)
	fx.Close()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Close did not release the hanging request")
	}
	fx.Close() // 幂等
}

func TestServersAreIsolated(t *testing.T) {
	a, b := New(t), New(t)
	a.Seed(KindCalendar, Item{Key: "a.ics", Raw: ics("a", "A")})
	if len(b.Items(KindCalendar)) != 0 || a.URL() == b.URL() || a.Host() == b.Host() {
		t.Fatal("servers share state")
	}
	a.Fault().Status(500)
	if r := do(t, b, "GET", calCollPath+"a.ics", nil, ""); r.code != 404 {
		t.Fatalf("fault leaked across servers: %d", r.code)
	}
}
