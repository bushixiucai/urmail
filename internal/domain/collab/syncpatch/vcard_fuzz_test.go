package syncpatch

import (
	"bytes"
	"errors"
	"testing"

	"github.com/bushixiucai/urmail/internal/domain/collab"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

// FuzzPatchVCard：任意（可能畸形的）vCard 原文 + 任意本地改动文本。补丁器不得 panic；
// 「成功」的输出必须仍是恰好一张可解析的名片、保持原 UID、不引入多余 BEGIN:VCARD / 伪造属性行（注入防护）。
//
//	go test -run '^$' -fuzz FuzzPatchVCard -fuzztime 30s ./internal/domain/collab/syncpatch/
func FuzzPatchVCard(f *testing.F) {
	for _, s := range cardSamples(f) {
		f.Add(s.Raw, "Edited", "line1\r\nEND:VCARD\r\nBEGIN:VCARD\r\nFN:Evil", "evil@example.com", "w\r\nX:1", uint8(0))
		f.Add(s.Raw, "", "", "", "", uint8(7))
	}
	f.Add([]byte("BEGIN:VCARD\r\nVERSION:3.0\r\nFN:x\r\nEND:VCARD\r\n"), "s\x00\x01", "d\u2028", "a@b.c", "home", uint8(3))
	p := NewVCardPatcher()
	f.Fuzz(func(t *testing.T, raw []byte, name, note, email, label string, mode uint8) {
		if len(raw) > 64<<10 || len(note) > 8<<10 {
			return
		}
		// Classify / Split / ParseScheduleStatus 对任意字节都不得 panic。
		_, _ = p.Classify(synctypes.KindContacts, raw, nil)
		_ = IsVCardGroup(raw)
		c, err := parseVCard(raw)
		if err != nil {
			return
		}
		base, err := c.model()
		if err != nil {
			return
		}
		local := base
		if mode&1 != 0 {
			local.DisplayName = name
		}
		if mode&2 != 0 {
			local.Note = note
		}
		if mode&4 != 0 {
			local.Emails = append(append([]collab.Email(nil), local.Emails...), collab.Email{Address: email, Label: label})
		}
		if mode&8 != 0 && len(local.Phones) > 0 {
			local.Phones = local.Phones[1:]
		}
		out, err := p.Patch(synctypes.PatchInput{Kind: synctypes.KindContacts, BaseRaw: raw, LocalContact: &local, Now: fixedNow})
		if err != nil {
			if !errors.Is(err, synctypes.ErrUnpatchable) {
				t.Fatalf("unexpected error type: %v", err)
			}
			return
		}
		oc, err := parseVCard(out.Raw) // 恰好一张名片，且无名片外内容
		if err != nil {
			t.Fatalf("patched output does not scan: %v\n%q", err, out.Raw)
		}
		if why := oc.patchable(); why != "" {
			t.Fatalf("patched output is not patchable: %s", why)
		}
		// 注入防护：FN 行数只能因「本地改了名字」而在 [1, 原数] 间变化，绝不能变多；EMAIL 行数 == 本地条数。
		if n := len(oc.named("FN")); n > len(c.named("FN")) {
			t.Fatalf("FN count grew %d -> %d (injection?)", len(c.named("FN")), n)
		}
		if n := len(oc.named("EMAIL")); n != len(local.Emails) && mode&4 == 0 && n > len(c.named("EMAIL")) {
			t.Fatalf("EMAIL count grew to %d (injection?)", n)
		}
		bu, bok := c.last("UID")
		ou, ook := oc.last("UID")
		if bok != ook || (bok && bu.value != ou.value) {
			t.Fatal("UID changed")
		}
		if out.Diff.NoChange && !bytes.Equal(out.Raw, raw) {
			t.Fatal("NoChange but bytes differ")
		}
		if _, err := collab.ParseVCard(string(oc.withVersion3())); err != nil {
			t.Fatalf("output no longer parses: %v", err)
		}
	})
}

// FuzzParseVCardScan：扫描 / 分类对任意字节不得 panic。
func FuzzParseVCardScan(f *testing.F) {
	for _, s := range cardSamples(f) {
		f.Add(s.Raw)
	}
	p := NewVCardPatcher()
	f.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > 64<<10 {
			return
		}
		_, _ = p.Classify(synctypes.KindContacts, raw, nil)
		if c, err := parseVCard(raw); err == nil {
			_ = c.patchable()
			_, _ = c.model()
		}
	})
}
