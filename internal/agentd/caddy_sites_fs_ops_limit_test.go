package agentd

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestSiteFSWrite_RejectsOversizedBase64Payload(t *testing.T) {
	m := &ApplyManager{root: t.TempDir()}
	oversized := strings.Repeat("A", maxRequestLineBytes+1)
	raw, _ := json.Marshal(map[string]any{
		"site_key": "example-com",
		"rel_path": "blob.bin",
		"encoding": "base64",
		"content":  oversized,
	})
	_, _, err := m.SiteFSWrite(raw)
	if !errors.Is(err, ErrRejected) {
		t.Fatalf("expected ErrRejected for oversized base64 payload, got %v", err)
	}
}
