package syncpatch

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/domain/collab"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

// FuzzPatchICal：任意（可能畸形的）ICS 原文 + 任意本地改动文本，补丁器不得 panic，
// 且「成功」的输出必须仍能被 collab 解析、保持原 UID，并且不引入多余 VEVENT（注入防护）。
//
//	go test -run '^$' -fuzz FuzzPatchICal -fuzztime 30s ./internal/domain/collab/syncpatch/
func FuzzPatchICal(f *testing.F) {
	for _, s := range calSamples(f) {
		f.Add(s.Raw, "Edited summary", "line1\r\nATTENDEE:mailto:evil@example.com", int64(3600), "personal")
		f.Add(s.Raw, "", "", int64(0), "organizer")
	}
	f.Add([]byte("BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\nUID:x\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"), "s\x00\x01", "d", int64(-5), "attendee")
	p := NewICalPatcher([]byte("fuzz-salt"))
	f.Fuzz(func(t *testing.T, raw []byte, summary, desc string, shift int64, class string) {
		if len(raw) > 64<<10 {
			return
		}
		switch class {
		case "personal", "organizer", "attendee":
		default:
			class = "personal"
		}
		base, err := collab.ParseICalendar(string(raw))
		if err != nil {
			// 畸形输入：Classify / Patch 也只能返回错误，不能 panic。
			_, _ = p.Classify(synctypes.KindCalendar, raw, []string{"a@b.c"})
			return
		}
		local := base
		local.Summary = summary
		local.Description = desc
		if shift%7200 != 0 || shift == 0 {
			d := time.Duration(shift%7200) * time.Second
			local.StartsAt = base.StartsAt.Add(d)
			local.EndsAt = base.EndsAt.Add(d)
		}
		out, err := p.Patch(synctypes.PatchInput{Kind: synctypes.KindCalendar, BaseRaw: raw, BaseEvent: &base, LocalEvent: &local,
			Class: class, Self: []string{"alice@fixture.example"}, Now: fixedNow})
		if err != nil {
			return
		}
		got, err := collab.ParseICalendar(string(out.Raw))
		if err != nil {
			t.Fatalf("patched output does not parse: %v\n%s", err, out.Raw)
		}
		if got.UID != base.UID {
			t.Fatalf("uid changed %q -> %q", base.UID, got.UID)
		}
		if out.Diff.NoChange && !bytes.Equal(out.Raw, raw) {
			t.Fatal("NoChange but bytes differ")
		}
		if d, err := parseDoc(out.Raw); err == nil {
			if n0, n1 := len(mustDoc(t, raw).events()), len(d.events()); n1 > n0 {
				t.Fatalf("event count grew %d -> %d (injection?)", n0, n1)
			}
		}
	})
}

func mustDoc(t *testing.T, raw []byte) *doc {
	d, err := parseDoc(raw)
	if err != nil {
		t.Skip()
	}
	return d
}

// FuzzClassify：Classify / parseDoc 对任意字节不得 panic；错误只能是普通 error。
func FuzzClassify(f *testing.F) {
	for _, s := range calSamples(f) {
		f.Add(s.Raw)
	}
	p := NewICalPatcher(nil)
	f.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > 64<<10 {
			return
		}
		_, err := p.Classify(synctypes.KindCalendar, raw, []string{"alice@fixture.example"})
		_ = errors.Is(err, synctypes.ErrUnpatchable)
		_ = p.ParseScheduleStatus(raw)
	})
}
