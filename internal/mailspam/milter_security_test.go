package mailspam

import (
	"bytes"
	"context"
	"fmt"
	"testing"
)

func TestSessionMacroLimitsPreventUnboundedGrowth(t *testing.T) {
	s := &session{cfg: MilterConfig{}.withDefaults()}
	var buf bytes.Buffer
	for i := 0; i <= maxMacroEntries; i++ {
		pkt := append([]byte{'D', 'C'}, fmt.Sprintf("k%d\x00v\x00", i)...)
		_, err := s.handlePacket(context.Background(), pkt, &buf)
		if i < maxMacroEntries && err != nil {
			t.Fatalf("unexpected error at entry %d: %v", i, err)
		}
		if i == maxMacroEntries && err == nil {
			t.Fatal("expected error when exceeding maxMacroEntries")
		}
	}
}

func TestFinishMessageRecoversHandlerPanic(t *testing.T) {
	s := &session{
		cfg: MilterConfig{}.withDefaults(),
		handler: VerdictFunc(func(context.Context, VerdictRequest) VerdictResponse {
			panic("boom")
		}),
	}
	var buf bytes.Buffer
	err := s.finishMessage(context.Background(), &buf)
	if err == nil {
		t.Fatal("expected error when VerdictHandler panics")
	}
}
