package syncpatch

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/domain/collab"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
	"github.com/bushixiucai/urmail/internal/testsupport/davfixture"
)

var fixedNow = time.Date(2026, 12, 5, 10, 11, 12, 0, time.UTC)

func calSamples(t testing.TB) []davfixture.Sample {
	t.Helper()
	return davfixture.MustCorpus("calendar")
}

// selfFor 取样本里 ORGANIZER 的地址作为「本人」（没有则为空）：这样个人 / 组织者类样本都能走到补丁路径。
func selfFor(raw []byte) []string {
	d, err := parseDoc(raw)
	if err != nil {
		return nil
	}
	for _, ev := range d.events() {
		for _, i := range d.propsNamed(ev, "ORGANIZER") {
			return []string{normAddr(d.lines[i].value)}
		}
	}
	return nil
}

// restLines 返回去掉指定属性名之后，其余每条逻辑行的原始字节（含折行 / 行尾）。
func restLines(t testing.TB, raw []byte, skip ...string) []string {
	t.Helper()
	d, err := parseDoc(raw)
	if err != nil {
		t.Fatalf("parseDoc: %v", err)
	}
	skipSet := map[string]bool{}
	for _, s := range skip {
		skipSet[s] = true
	}
	var out []string
	for _, l := range d.lines {
		if skipSet[l.name] {
			continue
		}
		out = append(out, string(d.raw[l.start:l.end]))
	}
	return out
}

func patchIn(base []byte, local collab.Event, class string, self []string) synctypes.PatchInput {
	ev, _ := collab.ParseICalendar(string(base))
	return synctypes.PatchInput{Kind: synctypes.KindCalendar, BaseRaw: base, BaseEvent: &ev, LocalEvent: &local,
		Class: class, Self: self, Now: fixedNow}
}

func parseOne(t testing.TB, raw []byte) collab.Event {
	t.Helper()
	ev, err := collab.ParseICalendar(string(raw))
	if err != nil {
		t.Fatalf("ParseICalendar: %v\n%s", err, raw)
	}
	return ev
}

// 恒等补丁：本地 == 基线 ⇒ NoChange 且原文逐字节相同（对语料里所有可补丁样本）。
func TestCorpusIdentityPatchIsByteIdentical(t *testing.T) {
	p := NewICalPatcher([]byte("salt"))
	n := 0
	for _, s := range calSamples(t) {
		if s.Unpatchable || !s.Parseable || s.HasTag("rdate") {
			continue
		}

		t.Run(s.File, func(t *testing.T) {
			self := selfFor(s.Raw)
			cls, err := p.Classify(synctypes.KindCalendar, s.Raw, self)
			if err != nil {
				t.Fatalf("Classify: %v", err)
			}
			class := cls.Class
			if class == "foreign" {
				class = "personal"
			}
			base := parseOne(t, s.Raw)
			out, err := p.Patch(patchIn(s.Raw, base, class, self))
			if err != nil {
				t.Fatalf("Patch: %v", err)
			}
			if !out.Diff.NoChange || !bytes.Equal(out.Raw, s.Raw) {
				t.Fatalf("identity patch changed bytes (NoChange=%v)", out.Diff.NoChange)
			}
		})
		n++
	}
	if n < 35 {
		t.Fatalf("only %d samples exercised", n)
	}
}

// 仅改 SUMMARY：除 SUMMARY / DTSTAMP / LAST-MODIFIED 外的每一行字节都必须保持不变（会议链接、附件、X- 属性、VALARM 全保留）。
func TestCorpusSummaryEditPreservesEverythingElse(t *testing.T) {
	p := NewICalPatcher([]byte("salt"))
	for _, s := range calSamples(t) {
		if s.Unpatchable || !s.Parseable || s.HasTag("rdate") {
			continue
		}

		t.Run(s.File, func(t *testing.T) {
			self := selfFor(s.Raw)
			cls, err := p.Classify(synctypes.KindCalendar, s.Raw, self)
			if err != nil {
				t.Fatal(err)
			}
			if cls.Class == "foreign" || cls.Class == "attendee" {
				t.Skip("not writable by owner")
			}
			base := parseOne(t, s.Raw)
			local := base
			local.Summary = base.Summary + " 编辑 ; , \\ edited"
			out, err := p.Patch(patchIn(s.Raw, local, cls.Class, self))
			if err != nil {
				t.Fatalf("Patch: %v", err)
			}
			got := parseOne(t, out.Raw)
			if got.Summary != local.Summary {
				t.Fatalf("summary %q != %q", got.Summary, local.Summary)
			}
			want := base
			want.Summary = local.Summary
			if m := modelMismatch(got, want); m != "" {
				t.Fatalf("collateral damage in %s", m)
			}
			a := restLines(t, s.Raw, "SUMMARY", "DTSTAMP", "LAST-MODIFIED")
			b := restLines(t, out.Raw, "SUMMARY", "DTSTAMP", "LAST-MODIFIED")
			if strings.Join(a, "\x00") != strings.Join(b, "\x00") {
				t.Fatalf("unrelated lines changed")
			}
			if out.Diff.Significant || out.Diff.SequenceBumped {
				t.Fatalf("summary edit must not be significant: %+v", out.Diff)
			}
			if len(out.Diff.Fields) != 1 || out.Diff.Fields[0] != "summary" {
				t.Fatalf("fields %v", out.Diff.Fields)
			}
		})
	}
}

// 结构上无法无损补丁（以及不可解析）的样本：Patch 必须返回 ErrUnpatchable，Classify 要么报错要么锁 UNPATCHABLE。
func TestCorpusUnpatchableSamples(t *testing.T) {
	p := NewICalPatcher([]byte("salt"))
	n := 0
	for _, s := range calSamples(t) {
		if !s.Unpatchable && !s.HasTag("rdate") {
			continue
		}
		n++

		t.Run(s.File, func(t *testing.T) {
			ev := collab.Event{Summary: "x", StartsAt: fixedNow, EndsAt: fixedNow.Add(time.Hour), Timezone: "UTC"}
			if s.Parseable && !s.HasTag("windows-tz") && !s.HasTag("multi-uid") {
				ev = parseOne(t, s.Raw)
			}
			ev.Summary = "changed"
			_, err := p.Patch(patchIn(s.Raw, ev, "personal", nil))
			if !errors.Is(err, synctypes.ErrUnpatchable) {
				t.Fatalf("expected ErrUnpatchable, got %v", err)
			}
			cls, err := p.Classify(synctypes.KindCalendar, s.Raw, nil)
			if err == nil && cls.LockReason == "" {
				t.Fatalf("Classify must lock or fail: %+v", cls)
			}
		})
	}
	if n < 6 {
		t.Fatalf("unpatchable samples exercised: %d", n)
	}
}

// 语料里每个样本 Classify 都不应 panic；可解析样本给出确定的分类。
func TestCorpusClassifyDoesNotPanic(t *testing.T) {
	p := NewICalPatcher(nil)
	for _, s := range calSamples(t) {
		cls, err := p.Classify(synctypes.KindCalendar, s.Raw, []string{"me@example.com"})
		if s.Parseable && err != nil && !s.HasTag("windows-tz") {
			t.Errorf("%s: %v", s.File, err)
		}
		_ = cls
	}
}
