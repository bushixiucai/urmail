package davfixture

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/domain/collab"
	"github.com/bushixiucai/urmail/internal/services/workspace/davsource"
)

// 本文件把真实的只读镜像客户端 davsource.Client 指向夹具，作为夹具与现有实现的回归联调：
// 既验证夹具的协议行为足以让真实客户端工作，也记录各故障下真实客户端的反应。

func fetch(t *testing.T, fx *Server, kind string) ([]davsource.Item, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	user, pass := fx.Credentials()
	return davsource.Client{HTTP: fx.HTTPClient()}.Fetch(ctx, davsource.Collection{Kind: kind, URL: fx.CollectionURL(kind), Username: user, Password: pass})
}

func seedCorpus(fx *Server) (calWant, conWant int) {
	for _, s := range MustCorpus("") {
		fx.Seed(s.Kind, s.Item())
		switch s.Kind {
		case KindCalendar:
			if _, err := collab.ParseICalendar(string(s.Raw)); err == nil {
				calWant++
			}
		default:
			if _, err := collab.ParseVCard(string(s.Raw)); err == nil {
				conWant++
			}
		}
	}
	return calWant, conWant
}

func TestDavsourceClientAgainstFixtureHappyPath(t *testing.T) {
	fx := New(t, WithCredentials("alice", "secret"))
	// 只种可被只读客户端接受的样本：任何不可解析的样本会让整个快照 ErrIncomplete（这是客户端的设计）。
	cal, con := 0, 0
	for _, s := range MustCorpus("") {
		if !s.Parseable {
			continue
		}
		if s.Kind == KindCalendar {
			if _, err := collab.ParseICalendar(string(s.Raw)); err != nil {
				continue
			}
			cal++
		} else {
			con++
		}
		fx.Seed(s.Kind, s.Item())
	}
	items, err := fetch(t, fx, KindCalendar)
	if err != nil || len(items) != cal || cal < 20 {
		t.Fatalf("calendar fetch: err=%v items=%d want=%d", err, len(items), cal)
	}
	for _, it := range items {
		if it.Event == nil || it.Key == "" || len(it.Digest) != 64 {
			t.Fatalf("bad item %+v", it)
		}
	}
	items, err = fetch(t, fx, KindContacts)
	if err != nil || len(items) != con || con < 10 {
		t.Fatalf("contacts fetch: err=%v items=%d want=%d", err, len(items), con)
	}
	// 凭据被夹具真实校验。
	bad := davsource.Collection{Kind: KindCalendar, URL: fx.CollectionURL(KindCalendar), Username: "alice", Password: "nope"}
	if _, err := (davsource.Client{HTTP: fx.HTTPClient()}).Fetch(context.Background(), bad); !errors.Is(err, davsource.ErrForbidden) {
		t.Fatalf("wrong credentials: %v", err)
	}
	// 请求日志从不含口令。
	for _, rq := range fx.Requests() {
		if rq.User != "" && rq.User != "alice" {
			t.Fatalf("recorded user %q", rq.User)
		}
	}
}

func TestDavsourceClientUnparseableSampleFailsWholeSnapshot(t *testing.T) {
	fx := New(t)
	seedCorpus(fx)
	if _, err := fetch(t, fx, KindCalendar); !errors.Is(err, davsource.ErrIncomplete) {
		t.Fatalf("a snapshot containing a malformed event must not be accepted as complete: %v", err)
	}
}

func TestDavsourceClientFaultReactions(t *testing.T) {
	seed := func(fx *Server) {
		for i := 0; i < 3; i++ {
			fx.Seed(KindCalendar, Item{Key: "e" + itoa(i) + ".ics", Raw: ics("u"+itoa(i), "s"+itoa(i))})
		}
	}
	cases := []struct {
		name string
		arm  func(*Faults)
		want error
	}{
		{"401", func(f *Faults) { f.Status(401, On("REPORT")) }, davsource.ErrForbidden},
		{"403", func(f *Faults) { f.Status(403, On("REPORT")) }, davsource.ErrForbidden},
		{"429", func(f *Faults) { f.RetryAfter(3*time.Second, On("REPORT")) }, davsource.ErrUnavailable},
		{"500", func(f *Faults) { f.Status(500, On("REPORT")) }, davsource.ErrUnavailable},
		{"cross-host redirect not followed", func(f *Faults) { f.Redirect(true, On("REPORT")) }, davsource.ErrUnavailable},
		{"same-host redirect not followed", func(f *Faults) { f.Redirect(false, On("REPORT")) }, davsource.ErrUnavailable},
		{"lost response", func(f *Faults) { f.Timeout(false, On("REPORT")) }, davsource.ErrUnavailable},
		{"truncated body", func(f *Faults) { f.Truncate(200, On("REPORT")) }, davsource.ErrIncomplete},
		{"oversize body", func(f *Faults) { f.Oversize(17<<20, On("REPORT")) }, davsource.ErrIncomplete},
		{"foreign href", func(f *Faults) { f.BadHref(On("REPORT")) }, davsource.ErrIncomplete},
		{"duplicate href", func(f *Faults) { f.DupHref(On("REPORT")) }, davsource.ErrIncomplete},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx := New(t)
			seed(fx)
			tc.arm(fx.Fault())
			items, err := fetch(t, fx, KindCalendar)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err=%v items=%d, want %v", err, len(items), tc.want)
			}
			if items != nil {
				t.Fatal("a failed fetch must not yield a partial list")
			}
		})
	}
	t.Run("dropped items are invisible to the client", func(t *testing.T) {
		// 「看起来完整的残缺列表」：真实只读客户端无法察觉——夹具借此验证写入侧引擎不能据此推导删除。
		fx := New(t)
		seed(fx)
		fx.Fault().DropItems(1, On("REPORT"), Times(1))
		items, err := fetch(t, fx, KindCalendar)
		if err != nil || len(items) != 2 {
			t.Fatalf("err=%v items=%d", err, len(items))
		}
	})
}
