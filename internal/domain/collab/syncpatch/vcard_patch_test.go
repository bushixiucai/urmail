package syncpatch

import (
	"bytes"
	"errors"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/bushixiucai/urmail/internal/domain/collab"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
	"github.com/bushixiucai/urmail/internal/testsupport/davfixture"
)

func cardSamples(t testing.TB) []davfixture.Sample { return davfixture.MustCorpus("contacts") }

func cardSample(t testing.TB, file string) []byte {
	t.Helper()
	for _, s := range cardSamples(t) {
		if s.File == file {
			return s.Raw
		}
	}
	t.Fatalf("sample %s not found", file)
	return nil
}

// modelOfRaw 经与引擎相同的解析路径取得本地模型（4.0 换成 3.0 版本头）。
func modelOfRaw(t testing.TB, raw []byte) collab.Contact {
	t.Helper()
	c, err := parseVCard(raw)
	if err != nil {
		t.Fatalf("parseVCard: %v", err)
	}
	m, err := c.model()
	if err != nil {
		t.Fatalf("model: %v", err)
	}
	return m
}

func vpatch(t testing.TB, raw []byte, edit func(*collab.Contact)) (synctypes.PatchOutput, error) {
	t.Helper()
	local := modelOfRaw(t, raw)
	if edit != nil {
		edit(&local)
	}
	return NewVCardPatcher().Patch(synctypes.PatchInput{Kind: synctypes.KindContacts, BaseRaw: raw, LocalContact: &local, Now: fixedNow})
}

func mustVPatch(t testing.TB, raw []byte, edit func(*collab.Contact)) synctypes.PatchOutput {
	t.Helper()
	out, err := vpatch(t, raw, edit)
	if err != nil {
		t.Fatalf("Patch: %v", err)
	}
	return out
}

// vlines 返回名片每条逻辑行的原始字节（含折行 / 行尾）。
func vlines(t testing.TB, raw []byte) []string {
	t.Helper()
	c, err := parseVCard(raw)
	if err != nil {
		t.Fatalf("parseVCard: %v", err)
	}
	out := make([]string, 0, len(c.d.lines))
	for _, l := range c.d.lines {
		out = append(out, string(c.d.raw[l.start:l.end]))
	}
	return out
}

func diffLines(a, b []string) (removed, added []string) {
	count := func(ss []string) map[string]int {
		m := map[string]int{}
		for _, s := range ss {
			m[s]++
		}
		return m
	}
	ca, cb := count(a), count(b)
	for s, n := range ca {
		for i := 0; i < n-cb[s]; i++ {
			removed = append(removed, s)
		}
	}
	for s, n := range cb {
		for i := 0; i < n-ca[s]; i++ {
			added = append(added, s)
		}
	}
	return
}

// 语料：无本地修改时 Patch == 基线（逐字节）；不可补丁的样本一律 ErrUnpatchable。
func TestVCardCorpusNoopIsByteIdentical(t *testing.T) {
	patchable := 0
	for _, s := range cardSamples(t) {
		t.Run(s.File, func(t *testing.T) {
			c, perr := parseVCard(s.Raw)
			// vCard 4.0 样本：清单标记为不可补丁（引擎侧 ParseVCard 只收 3.0），但本补丁器原生支持 4.0，见 TestVCardV4RoundTrip。
			if s.File == "card-nextcloud-v4.vcf" {
				return
			}
			if s.Unpatchable || perr != nil {
				local := collab.Contact{DisplayName: "x"}
				if m, err := collab.ParseVCard(string(s.Raw)); err == nil {
					local = m
				}
				_, err := NewVCardPatcher().Patch(synctypes.PatchInput{Kind: synctypes.KindContacts, BaseRaw: s.Raw, LocalContact: &local, Now: fixedNow})
				if !errors.Is(err, synctypes.ErrUnpatchable) {
					t.Fatalf("unpatchable sample must return ErrUnpatchable, got %v", err)
				}
				return
			}
			patchable++
			if why := c.patchable(); why != "" {
				t.Fatalf("patchable sample judged unpatchable: %s", why)
			}
			out := mustVPatch(t, s.Raw, nil)
			if !out.Diff.NoChange || !bytes.Equal(out.Raw, s.Raw) {
				t.Fatalf("noop patch changed bytes")
			}
		})
	}
	if patchable < 12 {
		t.Fatalf("expected a healthy set of patchable samples, got %d", patchable)
	}
}

// 仅改一个字段：被改行之外的全部原始字节（含 CRLF、折行、X- 属性、PRODID、UID）不变。
func TestVCardSingleFieldEditKeepsOtherBytes(t *testing.T) {
	cases := []struct {
		file    string
		edit    func(*collab.Contact)
		changed int // 期望变化的行数（不含 REV）
		check   func(t *testing.T, got collab.Contact)
	}{
		{"card-google-multi.vcf", func(c *collab.Contact) { c.JobTitle = "Staff Engineer" }, 1, func(t *testing.T, g collab.Contact) {
			if g.JobTitle != "Staff Engineer" {
				t.Fatal("title")
			}
		}},
		{"card-google-multi.vcf", func(c *collab.Contact) { c.Note = "new, note; with\nbreak" }, 1, nil},
		{"card-google-multi.vcf", func(c *collab.Contact) { c.Birthday = "1986-04-18" }, 1, nil},
		{"card-google-multi.vcf", func(c *collab.Contact) { c.Organization, c.Department = "Other Corp", "" }, 1, nil},
		{"card-google-multi.vcf", func(c *collab.Contact) { c.DisplayName = "Robert Example" }, 1, nil},
		{"card-google-multi.vcf", func(c *collab.Contact) { c.GivenName = "Robert" }, 1, nil},
		{"card-icloud-grouped.vcf", func(c *collab.Contact) { c.GivenName = "Caroline" }, 1, nil},
		{"card-edge-multi-adr-folded-note.vcf", func(c *collab.Contact) { c.JobTitle = "Boss" }, 0, nil}, // TITLE 是新增行
		{"card-edge-unknown-x-props.vcf", func(c *collab.Contact) { c.DisplayName = "Renamed" }, 1, nil},
		{"card-google-photo.vcf", func(c *collab.Contact) { c.FamilyName = "Pic" }, 1, nil},
	}
	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			raw := cardSample(t, tc.file)
			out := mustVPatch(t, raw, tc.edit)
			if out.Diff.NoChange || len(out.Diff.Fields) == 0 {
				t.Fatalf("diff = %+v", out.Diff)
			}
			rem, add := diffLines(vlines(t, raw), vlines(t, out.Raw))
			want := tc.changed
			if want == 0 {
				if len(rem) != 0 || len(add) != 1 {
					t.Fatalf("expected one added line, removed=%q added=%q", rem, add)
				}
			} else if len(rem) != want || len(add) != want {
				t.Fatalf("expected %d changed line(s), removed=%q added=%q", want, rem, add)
			}
			got := modelOfRaw(t, out.Raw)
			local := modelOfRaw(t, raw)
			tc.edit(&local)
			local, _ = collab.NormalizeContact(local)
			got.VcardExtra, local.VcardExtra = nil, nil
			if !reflect.DeepEqual(got, local) {
				t.Fatalf("model mismatch\n got %+v\nwant %+v", got, local)
			}
			if tc.check != nil {
				tc.check(t, got)
			}
			// CRLF 保持。
			if bytes.Contains(raw, []byte("\r\n")) && bytes.Contains(bytes.ReplaceAll(out.Raw, []byte("\r\n"), nil), []byte("\n")) {
				t.Fatal("bare LF introduced into a CRLF card")
			}
		})
	}
}

func TestVCardFoldedNotePreservedWhenOtherFieldChanges(t *testing.T) {
	raw := cardSample(t, "card-edge-multi-adr-folded-note.vcf")
	out := mustVPatch(t, raw, func(c *collab.Contact) { c.DisplayName = "Wide Renamed" })
	for _, l := range vlines(t, raw) {
		if strings.HasPrefix(l, "NOTE") && !bytes.Contains(out.Raw, []byte(l)) {
			t.Fatal("NOTE bytes changed")
		}
	}
}

// 多值属性：整组替换、按值匹配保留参数。
func TestVCardMultiValueKeepsParamsByValue(t *testing.T) {
	raw := cardSample(t, "card-google-multi.vcf")
	out := mustVPatch(t, raw, func(c *collab.Contact) {
		// 删除第一个邮箱，保留第二个；新增一个；改一个电话号码（沿用其参数）。
		c.Emails = []collab.Email{c.Emails[1], {Address: "bob@new.example", Label: "personal"}}
		c.Phones[2].Number = "+1 555 0199"
	})
	s := string(out.Raw)
	if strings.Contains(s, "bob@work.example") {
		t.Fatal("removed email still present")
	}
	if !strings.Contains(s, "EMAIL;TYPE=INTERNET;TYPE=HOME:bob@home.example\r\n") {
		t.Fatalf("kept email lost its original line:\n%s", s)
	}
	if !strings.Contains(s, "TEL;TYPE=CELL:+1 555 0199\r\n") {
		t.Fatalf("edited phone should keep TYPE=CELL:\n%s", s)
	}
	if !strings.Contains(s, "EMAIL;TYPE=INTERNET;X-URMAIL-LABEL=personal:bob@new.example\r\n") {
		t.Fatalf("new email line missing:\n%s", s)
	}
	// 未动的电话行逐字节保留。
	for _, keep := range []string{"TEL;TYPE=WORK:+1 555 0100\r\n", "TEL;TYPE=HOME:+1 555 0101\r\n", "ADR;TYPE=WORK:;;1 Main St;Springfield;IL;62701;USA\r\n"} {
		if !strings.Contains(s, keep) {
			t.Fatalf("lost %q", keep)
		}
	}
}

func TestVCardRelabelRewritesOnlyParams(t *testing.T) {
	raw := cardSample(t, "card-icloud-grouped.vcf")
	out := mustVPatch(t, raw, func(c *collab.Contact) { c.Phones[0].Label = "work" })
	got := modelOfRaw(t, out.Raw)
	if got.Phones[0].Label != "work" || got.Phones[0].Number != "+1 555 0110" {
		t.Fatalf("phone = %+v", got.Phones[0])
	}
	s := string(out.Raw)
	if strings.Contains(strings.ToLower(s), "type=cell") {
		t.Fatalf("old label token must be dropped:\n%s", s)
	}
	if !strings.Contains(s, "VOICE") || !strings.Contains(s, "pref") {
		t.Fatalf("unrelated TYPE tokens must survive:\n%s", s)
	}
}

// 分组属性：删除 itemN.EMAIL 时一并删除其 X-ABLabel 伴随行，其余分组不动。
func TestVCardGroupedPropertyRemovalDropsCompanion(t *testing.T) {
	raw := cardSample(t, "card-icloud-grouped.vcf")
	out := mustVPatch(t, raw, func(c *collab.Contact) { c.Emails = nil; c.DisplayName = "Carol Example" })
	s := string(out.Raw)
	if strings.Contains(s, "item1.") {
		t.Fatalf("companion X-ABLabel of the removed email still present:\n%s", s)
	}
	for _, keep := range []string{"item2.URL;type=pref:https://example.org/carol\r\n", "item2.X-ABLabel:_$!<HomePage>!$_\r\n", "item3.ADR;type=WORK;type=pref:;;3 Apple Way;Cupertino;CA;95014;USA\r\n",
		"item3.X-ABADR:us\r\n", "X-ABUID:11111111-2222-3333-4444-555555555555\\:ABPerson\r\n"} {
		if !strings.Contains(s, keep) {
			t.Fatalf("lost %q in\n%s", keep, s)
		}
	}
}

func TestVCardPhotoKeptAndReplaced(t *testing.T) {
	raw := cardSample(t, "card-google-photo.vcf")
	out := mustVPatch(t, raw, func(c *collab.Contact) { c.Note = "n" })
	if !bytes.Contains(out.Raw, []byte("PHOTO;ENCODING=b;TYPE=PNG:iVBOR")) {
		t.Fatal("PHOTO bytes must survive an unrelated edit")
	}
	jpeg := "data:image/jpeg;base64,/9j/4AAQSkZJRgABAQEASABIAAD/2wBDAAMCAgMCAgMDAwMEAwMEBQgFBQQEBQoHBwYIDAoMDAsKCwsNDhIQDQ4RDgsLEBYQERMUFRUVDA8XGBYUGBIUFRT/2wBDAQMEBAUEBQkFBQkUDQsNFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBT/wAARCAABAAEDASIAAhEBAxEB/8QAFQABAQAAAAAAAAAAAAAAAAAAAAj/xAAUEAEAAAAAAAAAAAAAAAAAAAAA/8QAFAEBAAAAAAAAAAAAAAAAAAAAAP/EABQRAQAAAAAAAAAAAAAAAAAAAAD/2gAMAwEAAhEDEQA/AL+AB//Z"
	out = mustVPatch(t, raw, func(c *collab.Contact) { c.Photo = jpeg })
	if !bytes.Contains(out.Raw, []byte("PHOTO;ENCODING=b;TYPE=JPEG:/9j/")) || bytes.Contains(out.Raw, []byte("TYPE=PNG")) {
		t.Fatalf("photo not replaced:\n%s", out.Raw)
	}
	out = mustVPatch(t, raw, func(c *collab.Contact) { c.Photo = "" })
	if bytes.Contains(out.Raw, []byte("PHOTO")) {
		t.Fatal("photo not removed")
	}
}

// 无法补丁 → ErrUnpatchable（锁只读）：2.1、QP、PHOTO URI、缺 END、缺 VERSION、缺 FN、分组。
func TestVCardUnpatchableSamples(t *testing.T) {
	why := map[string]string{
		"card-edge-no-end.vcf":           "malformed",
		"card-edge-no-version.vcf":       whyVersion,
		"card-edge-no-fn.vcf":            whyNoFN,
		"card-edge-photo-uri.vcf":        whyPhotoURI,
		"card-edge-quoted-printable.vcf": whyVersion, // 2.1
		"card-outlook-v21.vcf":           whyVersion,
		"card-nextcloud-group.vcf":       whyGroup,
		"card-nextcloud-kind-group4.vcf": whyGroup,
	}
	for file, want := range why {
		t.Run(file, func(t *testing.T) {
			raw := cardSample(t, file)
			local := collab.Contact{DisplayName: "x"}
			_, err := NewVCardPatcher().Patch(synctypes.PatchInput{Kind: synctypes.KindContacts, BaseRaw: raw, LocalContact: &local, Now: fixedNow})
			if !errors.Is(err, synctypes.ErrUnpatchable) || !strings.Contains(err.Error(), want) {
				t.Fatalf("want ErrUnpatchable(%s), got %v", want, err)
			}
		})
	}
}

func TestVCardClassify(t *testing.T) {
	p := NewVCardPatcher()
	for file, want := range map[string]string{
		"card-nextcloud-group.vcf":       "GROUP",
		"card-nextcloud-kind-group4.vcf": "GROUP",
		"card-edge-no-fn.vcf":            "UNPATCHABLE",
		"card-edge-no-version.vcf":       "UNPATCHABLE",
		"card-google-simple.vcf":         "",
		"card-nextcloud-v4.vcf":          "",
	} {
		c, err := p.Classify(synctypes.KindContacts, cardSample(t, file), nil)
		if err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		if c.Class != "personal" || c.LockReason != want {
			t.Fatalf("%s: got %+v want lock %q", file, c, want)
		}
	}
	if _, err := p.Classify(synctypes.KindContacts, cardSample(t, "card-edge-no-end.vcf"), nil); err == nil {
		t.Fatal("unscannable card must error")
	}
	if !IsVCardGroup(cardSample(t, "card-nextcloud-group.vcf")) || IsVCardGroup(cardSample(t, "card-google-simple.vcf")) {
		t.Fatal("IsVCardGroup")
	}
}

// vCard 4.0：版本头保持 4.0；未改部分（TEL VALUE=uri、KIND、REV 之外的行）逐字节一致；REV 随编辑刷新。
func TestVCardV4RoundTrip(t *testing.T) {
	raw := cardSample(t, "card-nextcloud-v4.vcf")
	if c, _ := parseVCard(raw); c.version != "4.0" || c.patchable() != "" {
		t.Fatalf("v4 sample must be patchable, got %q", c.patchable())
	}
	out := mustVPatch(t, raw, nil)
	if !out.Diff.NoChange || !bytes.Equal(out.Raw, raw) {
		t.Fatal("v4 noop must be byte identical")
	}
	out = mustVPatch(t, raw, func(c *collab.Contact) {
		c.Emails = append(c.Emails, collab.Email{Address: "dora@new.example", Label: "work"})
		c.Note = "hello"
	})
	s := string(out.Raw)
	if !strings.Contains(s, "VERSION:4.0\r\n") || !strings.Contains(s, "TEL;VALUE=uri;TYPE=cell:tel:+86-138-0000-1111\r\n") ||
		!strings.Contains(s, "EMAIL;TYPE=work;PREF=1:dora@work.example\r\n") || !strings.Contains(s, "KIND:individual\r\n") {
		t.Fatalf("unchanged v4 lines altered:\n%s", s)
	}
	if !strings.Contains(s, "EMAIL;TYPE=WORK;X-URMAIL-LABEL=work:dora@new.example\r\n") || strings.Contains(s, "INTERNET") {
		t.Fatalf("new v4 email line wrong (no TYPE=INTERNET in 4.0):\n%s", s)
	}
	if !strings.Contains(s, "REV;VALUE=TIMESTAMP:20261205T101112Z\r\n") || strings.Contains(s, "20261201T100000Z") {
		t.Fatalf("REV not refreshed:\n%s", s)
	}
	// 4.0 的 PHOTO 用 data: URI 写回。
	png := "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGNgAAACAAAB4iG8MwAAAABJRU5ErkJggg=="
	out = mustVPatch(t, raw, func(c *collab.Contact) { c.Photo = png })
	if !strings.Contains(string(out.Raw), "PHOTO:data:image/png;base64,iVBOR") {
		t.Fatalf("v4 photo form:\n%s", out.Raw)
	}
}

func TestVCardNewDefaultsTo30AndRoundTrips(t *testing.T) {
	p := NewVCardPatcher()
	in := collab.Contact{
		DisplayName: "Zed Zhang 张", GivenName: "Zed", FamilyName: "Zhang",
		Emails:       []collab.Email{{Address: "Zed@Example.com", Label: "work"}, {Address: "z2@example.com"}},
		Phones:       []collab.Phone{{Number: "+86 138 0000 0000", Label: "mobile"}},
		Organization: "R&D, Inc.", Department: "Dept;1", JobTitle: "CTO",
		Addresses: []collab.Address{{Street: "1 Main, St", City: "Springfield", Country: "USA", Label: "home"}},
		Birthday:  "1990-01-02", Note: "line1\nline2, with; specials \\",
		VcardExtra: map[string]any{"X-LOCAL": "never-written"},
	}
	out, err := p.New(synctypes.NewInput{Kind: synctypes.KindContacts, Contact: &in, UID: "11111111-2222-4333-8444-555555555555", Now: fixedNow})
	if err != nil {
		t.Fatal(err)
	}
	s := string(out.Raw)
	if !strings.HasPrefix(s, "BEGIN:VCARD\r\nVERSION:3.0\r\nUID:11111111-2222-4333-8444-555555555555\r\n") || !strings.HasSuffix(s, "END:VCARD\r\n") {
		t.Fatalf("shape:\n%s", s)
	}
	if strings.Contains(s, "X-LOCAL") {
		t.Fatal("VcardExtra must not be written back")
	}
	got := modelOfRaw(t, out.Raw)
	want, _ := collab.NormalizeContact(in)
	got.VcardExtra, want.VcardExtra = nil, nil
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip\n got %+v\nwant %+v", got, want)
	}
	if _, err := collab.ParseVCard(s); err != nil {
		t.Fatalf("new card must satisfy the strict 3.0 parser: %v", err)
	}
	for _, line := range strings.Split(strings.TrimSuffix(s, "\r\n"), "\r\n") {
		if len(line) > 75 {
			t.Fatalf("unfolded line %d bytes", len(line))
		}
	}
	// 版本 4.0 + 非法 UID → 自行生成独立随机 UID。
	out, err = p.New(synctypes.NewInput{Kind: synctypes.KindContacts, Contact: &in, UID: "bad\r\nuid", VCardVer: "4.0", Now: fixedNow})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(out.Raw), "BEGIN:VCARD\r\nVERSION:4.0\r\nUID:") || strings.Contains(string(out.Raw), "bad") {
		t.Fatalf("v4 new:\n%s", out.Raw)
	}
	other, _ := p.New(synctypes.NewInput{Kind: synctypes.KindContacts, Contact: &in, VCardVer: "4.0", Now: fixedNow})
	if bytes.Equal(out.Raw, other.Raw) {
		t.Fatal("generated UIDs must be independent")
	}
}

// 注入与非法字符。
func TestVCardInjectionAndIllegalCharacters(t *testing.T) {
	raw := cardSample(t, "card-google-simple.vcf")
	t.Run("newline injection in note stays inside one NOTE line", func(t *testing.T) {
		evil := "hi\r\nEND:VCARD\r\nBEGIN:VCARD\r\nFN:Evil\r\nEMAIL:evil@x.example"
		out := mustVPatch(t, raw, func(c *collab.Contact) { c.Note = evil })
		c, err := parseVCard(out.Raw)
		if err != nil {
			t.Fatal(err)
		}
		if len(c.named("FN")) != 1 || len(c.named("EMAIL")) != len(modelOfRaw(t, raw).Emails) || len(c.named("NOTE")) != 1 {
			t.Fatalf("injected properties appeared:\n%s", out.Raw)
		}
		if n := strings.Count("\r\n"+string(out.Raw), "\r\nBEGIN:VCARD\r\n"); n != 1 {
			t.Fatalf("extra card delimiters:\n%s", out.Raw)
		}
		if got := modelOfRaw(t, out.Raw).Note; got != strings.ReplaceAll(evil, "\r\n", "\n") {
			t.Fatalf("note round trip = %q", got)
		}
	})
	t.Run("labels and names cannot smuggle lines or params", func(t *testing.T) {
		out := mustVPatch(t, raw, func(c *collab.Contact) {
			c.Emails = []collab.Email{{Address: "ok@example.com", Label: "w\r\nEND:VCARD;X=1:\"x"}}
			c.DisplayName = "A\r\nEND:VCARD"
		})
		c, err := parseVCard(out.Raw)
		if err != nil || len(c.named("FN")) != 1 {
			t.Fatalf("structure broken: %v\n%s", err, out.Raw)
		}
		for _, p := range c.named("EMAIL") {
			if strings.ContainsAny(p.params, "\"") || strings.Contains(p.params, "END") && !strings.Contains(p.params, url.QueryEscape("END")) {
				t.Fatalf("param injection: %q", p.params)
			}
		}
	})
	t.Run("control characters and line separators are refused", func(t *testing.T) {
		for _, bad := range []string{"a\x00b", "a\x07b", "a\u2028b", "a\u2029b", "a\u0085b"} {
			_, err := vpatch(t, raw, func(c *collab.Contact) { c.Note = bad })
			if !errors.Is(err, synctypes.ErrUnpatchable) {
				t.Fatalf("note %q: want ErrUnpatchable, got %v", bad, err)
			}
		}
	})
	t.Run("invalid utf-8 is refused", func(t *testing.T) {
		_, err := vpatch(t, raw, func(c *collab.Contact) { c.Note = "a\xffb" })
		if !errors.Is(err, synctypes.ErrUnpatchable) {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("very long note is folded and still round-trips", func(t *testing.T) {
		note := strings.Repeat("张三 note, ", 460)
		note = strings.TrimSpace(string([]rune(note)[:3900]))
		out := mustVPatch(t, raw, func(c *collab.Contact) { c.Note = note })
		if !utf8.Valid(out.Raw) {
			t.Fatal("fold split a code point")
		}
		for _, line := range strings.Split(strings.TrimSuffix(string(out.Raw), "\r\n"), "\r\n") {
			if len(line) > 75 {
				t.Fatalf("physical line of %d octets", len(line))
			}
		}
		if got := modelOfRaw(t, out.Raw).Note; got != note {
			t.Fatal("long note did not round-trip")
		}
	})
	t.Run("oversized base or result is unpatchable not corrupted", func(t *testing.T) {
		big := append(append([]byte(nil), raw...), bytes.Repeat([]byte("X"), maxVCardBytes)...)
		_, err := NewVCardPatcher().Patch(synctypes.PatchInput{Kind: synctypes.KindContacts, BaseRaw: big, LocalContact: &collab.Contact{DisplayName: "x"}, Now: fixedNow})
		if !errors.Is(err, synctypes.ErrUnpatchable) {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("wrong kind is refused", func(t *testing.T) {
		_, err := NewVCardPatcher().Patch(synctypes.PatchInput{Kind: synctypes.KindCalendar, BaseRaw: raw, LocalContact: &collab.Contact{}})
		if !errors.Is(err, synctypes.ErrUnpatchable) {
			t.Fatal(err)
		}
	})
}

// 组合补丁器：按 Kind 分派，日历行为不变。
func TestCompositePatcherDispatch(t *testing.T) {
	p := New([]byte("salt"))
	c, err := p.Classify(synctypes.KindContacts, cardSample(t, "card-nextcloud-group.vcf"), nil)
	if err != nil || c.LockReason != "GROUP" {
		t.Fatalf("contacts classify = %+v %v", c, err)
	}
	cal := davfixture.MustCorpus("calendar")[0]
	if _, err := p.Classify(synctypes.KindCalendar, cal.Raw, []string{"a@b.c"}); err != nil && !errors.Is(err, synctypes.ErrUnpatchable) {
		// 日历路径应当照常（个别畸形样本返回错误也是 ical 补丁器自己的行为）。
		t.Logf("calendar classify: %v", err)
	}
	local := collab.Contact{DisplayName: "n", Emails: []collab.Email{{Address: "n@example.com"}}}
	out, err := p.New(synctypes.NewInput{Kind: synctypes.KindContacts, Contact: &local, UID: "u-1", Now: fixedNow})
	if err != nil || !bytes.HasPrefix(out.Raw, []byte("BEGIN:VCARD")) {
		t.Fatalf("composite New(contacts) = %v", err)
	}
	if _, err := p.Split(synctypes.SplitInput{}); err == nil {
		t.Log("calendar Split with empty input is rejected by the ical patcher")
	}
}

// 属性测试：对语料里每张可补丁名片，随机挑一个字段做修改，结果必须仍是单张可补丁名片且模型一致；
// 未触及的字段对应的行字节不变。
func TestVCardPropertyEveryFieldEdit(t *testing.T) {
	edits := map[string]func(*collab.Contact){
		"fn":    func(c *collab.Contact) { c.DisplayName += " X" },
		"name":  func(c *collab.Contact) { c.GivenName = "Zed" },
		"email": func(c *collab.Contact) { c.Emails = append(c.Emails, collab.Email{Address: "added@example.com"}) },
		"phone": func(c *collab.Contact) { c.Phones = append(c.Phones, collab.Phone{Number: "12345"}) },
		"org":   func(c *collab.Contact) { c.Organization = "NewOrg" },
		"title": func(c *collab.Contact) { c.JobTitle = "T" },
		"adr":   func(c *collab.Contact) { c.Addresses = append(c.Addresses, collab.Address{City: "Paris"}) },
		"bday":  func(c *collab.Contact) { c.Birthday = "2000-01-01" },
		"note":  func(c *collab.Contact) { c.Note = "n\nm" },
	}
	for _, s := range cardSamples(t) {
		if s.Unpatchable || !s.Parseable {
			continue
		}
		for name, edit := range edits {
			t.Run(s.File+"/"+name, func(t *testing.T) {
				out, err := vpatch(t, s.Raw, edit)
				if err != nil {
					t.Fatalf("patch: %v", err)
				}
				c, err := parseVCard(out.Raw)
				if err != nil || c.patchable() != "" {
					t.Fatalf("result not a patchable card: %v %s", err, c.patchable())
				}
				// 所有 UID / 未知属性行都还在。
				for _, l := range vlines(t, s.Raw) {
					ll := strings.ToUpper(l)
					if strings.HasPrefix(ll, "UID:") || strings.HasPrefix(ll, "X-") || strings.HasPrefix(ll, "PRODID") {
						if !strings.Contains(string(out.Raw), l) {
							t.Fatalf("line %q lost", l)
						}
					}
				}
			})
		}
	}
}

// 重排序 / 「删一个增一个」：最终顺序必须等于本地顺序，旧行参数（TYPE / PREF）沿用。
func TestVCardReorderAndReplaceKeepOrder(t *testing.T) {
	raw := cardSample(t, "card-google-multi.vcf")
	out := mustVPatch(t, raw, func(c *collab.Contact) { c.Phones[0], c.Phones[2] = c.Phones[2], c.Phones[0] })
	got := modelOfRaw(t, out.Raw)
	if got.Phones[0].Number != "+1 555 0102" || got.Phones[2].Number != "+1 555 0100" || got.Phones[0].Label != "cell" {
		t.Fatalf("reorder: %+v", got.Phones)
	}
	out = mustVPatch(t, raw, func(c *collab.Contact) {
		c.Emails = []collab.Email{{Address: "first@new.example"}, c.Emails[1]}
	})
	got = modelOfRaw(t, out.Raw)
	if len(got.Emails) != 2 || got.Emails[0].Address != "first@new.example" || got.Emails[1].Address != "bob@home.example" {
		t.Fatalf("emails: %+v", got.Emails)
	}
}
