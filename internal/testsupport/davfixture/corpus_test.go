package davfixture

import (
	"strings"
	"testing"

	"github.com/bushixiucai/urmail/internal/domain/collab"
)

func TestCorpusSizeAndShape(t *testing.T) {
	all := MustCorpus("")
	if len(all) < 60 {
		t.Fatalf("corpus has %d samples, want >= 60", len(all))
	}
	cal, con := MustCorpus(KindCalendar), MustCorpus(KindContacts)
	if len(cal)+len(con) != len(all) || len(cal) < 30 || len(con) < 15 {
		t.Fatalf("calendar=%d contacts=%d total=%d", len(cal), len(con), len(all))
	}
	vendors := map[string]int{}
	files := map[string]bool{}
	for _, s := range all {
		vendors[s.Vendor]++
		if files[s.File] {
			t.Fatalf("duplicate sample %s", s.File)
		}
		files[s.File] = true
		if len(s.Raw) == 0 || s.Vendor == "" || (!s.Parseable && s.Note == "") {
			t.Fatalf("sample %s incomplete: raw=%d note=%q vendor=%q", s.File, len(s.Raw), s.Note, s.Vendor)
		}
		if (s.Kind == KindCalendar) != strings.HasSuffix(s.File, ".ics") || (s.Kind == KindContacts) != strings.HasSuffix(s.File, ".vcf") {
			t.Fatalf("sample %s kind %s does not match the extension", s.File, s.Kind)
		}
		if !s.Parseable && !s.Unpatchable {
			t.Fatalf("sample %s: unparseable samples must also be unpatchable", s.File)
		}
	}
	for _, v := range []string{"google", "icloud", "nextcloud", "radicale", "outlook", "thunderbird", "edge"} {
		if vendors[v] == 0 {
			t.Errorf("no samples from vendor %s", v)
		}
	}
	// 关键边界场景必须被覆盖。
	for _, tag := range []string{"fold", "cjk", "x-prop", "organizer", "recurring", "tz", "malformed", "injection", "photo", "vcard4", "vcard21", "schedule-status", "readonly-item", "too-many-attendees"} {
		found := false
		for _, s := range all {
			if s.HasTag(tag) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("no sample tagged %q", tag)
		}
	}
}

func TestCorpusParseableFlagMatchesCollab(t *testing.T) {
	for _, s := range MustCorpus("") {
		var err error
		if s.Kind == KindCalendar {
			_, err = collab.ParseCalendar(string(s.Raw))
		} else {
			_, err = collab.ParseVCard(string(s.Raw))
		}
		if (err == nil) != s.Parseable {
			t.Errorf("%s: manifest parseable=%v but collab says err=%v", s.File, s.Parseable, err)
		}
	}
}

func TestCorpusReturnsCopies(t *testing.T) {
	a := MustCorpus(KindCalendar)
	a[0].Raw[0] = 'X'
	b := MustCorpus(KindCalendar)
	if b[0].Raw[0] == 'X' {
		t.Fatal("Corpus must return independent copies")
	}
	it := b[0].Item()
	it.Raw[0] = 'Y'
	if MustCorpus(KindCalendar)[0].Raw[0] == 'Y' {
		t.Fatal("Item must copy Raw")
	}
}

func TestCorpusRoundTripsThroughFixture(t *testing.T) {
	fx := New(t)
	for _, s := range MustCorpus("") {
		fx.Seed(s.Kind, s.Item())
	}
	for _, s := range MustCorpus("") {
		path := calCollPath
		if s.Kind == KindContacts {
			path = abCollPath
		}
		r := do(t, fx, "GET", path+s.File, nil, "")
		if r.code != 200 || r.body != string(s.Raw) {
			t.Errorf("%s: GET %d, byte-identical=%v", s.File, r.code, r.body == string(s.Raw))
		}
	}
	// 夹具列出的条目数量与语料一致。
	if got := len(fx.Items(KindCalendar)) + len(fx.Items(KindContacts)); got != len(MustCorpus("")) {
		t.Fatalf("fixture holds %d items", got)
	}
}

func TestCorpusReadOnlyItemSamplesAreReadOnly(t *testing.T) {
	fx := New(t)
	n := 0
	for _, s := range MustCorpus("") {
		if !s.HasTag("readonly-item") {
			continue
		}
		n++
		it := s.Item()
		it.ReadOnly = true
		fx.Seed(s.Kind, it)
		path := calCollPath
		if s.Kind == KindContacts {
			path = abCollPath
		}
		if r := do(t, fx, "PUT", path+s.File, nil, string(s.Raw)); r.code != 403 {
			t.Errorf("%s: PUT %d", s.File, r.code)
		}
	}
	if n == 0 {
		t.Fatal("no readonly-item samples")
	}
}
