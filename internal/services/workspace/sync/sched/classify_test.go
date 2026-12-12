package sched

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

type vecFile struct {
	Vectors []struct {
		Name string `json:"name"`
		Self []string
		Row  *struct {
			Organizer string   `json:"organizer"`
			Attendees []string `json:"attendees"`
			Overrides int      `json:"overrides"`
		} `json:"row"`
		ExpectRow *struct {
			Class      string `json:"class"`
			LockReason string `json:"lock_reason"`
			Others     int    `json:"others_count"`
			Affecting  bool   `json:"affecting"`
		} `json:"expect_row"`
	} `json:"vectors"`
}

// TestClassifyRowVectors 用 T0 的共享向量校验 ClassifyRow（与 SQL workspace.sync_event_class 同一份结论）。
func TestClassifyRowVectors(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "synctypes", "testdata", "classify_vectors.json"))
	if err != nil {
		t.Fatal(err)
	}
	var f vecFile
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, v := range f.Vectors {
		if v.Row == nil || v.ExpectRow == nil {
			continue
		}
		checked++
		got := ClassifyRow(RowFacts{Organizer: v.Row.Organizer, Attendees: v.Row.Attendees, Overrides: v.Row.Overrides}, v.Self)
		if got.Class != v.ExpectRow.Class || got.LockReason != v.ExpectRow.LockReason || got.OthersCount != v.ExpectRow.Others {
			t.Errorf("%s: got %+v want %+v", v.Name, got, *v.ExpectRow)
		}
		if (got.OthersCount > 0) != v.ExpectRow.Affecting {
			t.Errorf("%s: affecting mismatch", v.Name)
		}
	}
	if checked < 40 {
		t.Fatalf("only %d row vectors checked", checked)
	}
}
