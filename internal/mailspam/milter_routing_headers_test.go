package mailspam

import (
	"bytes"
	"context"
	"testing"
)

func TestMilterTracksRoutingHeadersBeyondMaxHeaders(t *testing.T) {
	s := &session{}
	var buf bytes.Buffer
	ctx := context.Background()

	// Fill up to maxHeaders with benign headers.
	for i := 0; i < maxHeaders+5; i++ {
		pkt := append([]byte{cmdHeader}, []byte("X-Filler\x00val\x00")...)
		if _, err := s.handlePacket(ctx, pkt, &buf); err != nil {
			t.Fatalf("filler header %d: %v", i, err)
		}
	}

	// Send X-Urmail-Folder and X-Urmail-Tags past maxHeaders.
	for _, h := range []string{"X-Urmail-Folder\x00Inbox\x00", "X-Urmail-Tags\x00vip\x00"} {
		pkt := append([]byte{cmdHeader}, []byte(h)...)
		if _, err := s.handlePacket(ctx, pkt, &buf); err != nil {
			t.Fatalf("routing header: %v", err)
		}
	}

	if s.verdictHeaders[headerNameFolder] != 1 {
		t.Fatalf("expected %s count=1, got %d", headerNameFolder, s.verdictHeaders[headerNameFolder])
	}
	if s.verdictHeaders[headerNameTags] != 1 {
		t.Fatalf("expected %s count=1, got %d", headerNameTags, s.verdictHeaders[headerNameTags])
	}
}
