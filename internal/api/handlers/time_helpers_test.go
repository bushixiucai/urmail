package handlers

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/timeutil"
)

func TestMicroTimeHelpersAndDTOSerialization(t *testing.T) {
	if got := microTimePtr(0); got != nil {
		t.Fatalf("microTimePtr(0) = %v, want nil", got)
	}
	ts := time.Date(2026, 12, 5, 4, 0, 0, 0, time.UTC)
	micro := timeutil.Micro(ts)
	if got := microTime(micro); !got.Equal(ts) {
		t.Fatalf("microTime(%d) = %v, want %v", micro, got, ts)
	}
	ptr := microTimePtr(micro)
	if ptr == nil || !ptr.Equal(ts) {
		t.Fatalf("microTimePtr(%d) = %v, want %v", micro, ptr, ts)
	}

	dto := announcementDTO(store.Announcements{
		ID:          1,
		Title:       []byte(`{"en":"Hi"}`),
		Body:        []byte(`{"en":"Body"}`),
		State:       "draft",
		PublishedAt: 0,
		EndsAt:      0,
		CreatedAt:   micro,
	})
	raw, err := json.Marshal(dto)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["published_at"] != nil {
		t.Fatalf("published_at = %#v, want nil", decoded["published_at"])
	}
	if decoded["ends_at"] != nil {
		t.Fatalf("ends_at = %#v, want nil", decoded["ends_at"])
	}
	createdStr, ok := decoded["created_at"].(string)
	if !ok || createdStr != "2026-12-05T04:00:00Z" {
		t.Fatalf("created_at = %#v, want 2026-12-05T04:00:00Z", decoded["created_at"])
	}
}
