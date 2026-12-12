package syncpatch

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

type classifyVector struct {
	Name   string   `json:"name"`
	Self   []string `json:"self"`
	ICS    string   `json:"ics"`
	Expect *struct {
		Class      string `json:"class"`
		LockReason string `json:"lock_reason"`
		Others     int    `json:"others_count"`
	} `json:"expect"`
}

func loadVectors(t testing.TB) []classifyVector {
	t.Helper()
	raw, err := os.ReadFile("../../../services/workspace/sync/synctypes/testdata/classify_vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Vectors []classifyVector `json:"vectors"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	return f.Vectors
}

// 与 T1（SQL 守卫触发器）/ T2b（ClassifyRow）共用的 55 条向量：原文分类必须与向量一致。
func TestClassifyVectors(t *testing.T) {
	p := NewICalPatcher([]byte("salt"))
	n := 0
	for _, v := range loadVectors(t) {
		if v.Expect == nil || v.ICS == "" {
			continue
		}
		n++
		t.Run(v.Name, func(t *testing.T) {
			got, err := p.Classify(synctypes.KindCalendar, []byte(v.ICS), v.Self)
			if err != nil {
				t.Fatalf("Classify: %v", err)
			}
			if got.Class != v.Expect.Class || got.LockReason != v.Expect.LockReason || got.OthersCount != v.Expect.Others {
				t.Fatalf("got %+v want class=%s lock=%q others=%d", got, v.Expect.Class, v.Expect.LockReason, v.Expect.Others)
			}
		})
	}
	if n < 40 {
		t.Fatalf("only %d vectors exercised", n)
	}
}

func TestClassifyContactsAlwaysPersonal(t *testing.T) {
	got, err := NewICalPatcher(nil).Classify(synctypes.KindContacts, []byte("BEGIN:VCARD\r\nEND:VCARD\r\n"), []string{"me@example.com"})
	if err != nil || got.Class != "personal" || got.LockReason != "" {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestClassifyMalformedIsError(t *testing.T) {
	for _, raw := range []string{"", "not ics", "BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\nEND:VCALENDAR\r\n", "BEGIN:VCALENDAR\r\nEND:VCALENDAR\r\n"} {
		if _, err := NewICalPatcher(nil).Classify(synctypes.KindCalendar, []byte(raw), nil); err == nil {
			t.Errorf("expected error for %q", raw)
		}
	}
}
