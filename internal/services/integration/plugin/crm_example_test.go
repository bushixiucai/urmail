package plugin_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

// crmExamplePath 指向仓库内的 CRM 参考应用清单（sdk/examples/declarative-crm）。
func crmExamplePath() string {
	return filepath.Join("..", "..", "..", "..", "sdk", "examples", "declarative-crm", "manifest.json")
}

// TestCRMExampleManifestIsValid 保证参考清单随 DSL / 清单校验器演进始终可导入。
func TestCRMExampleManifestIsValid(t *testing.T) {
	raw, err := os.ReadFile(crmExamplePath())
	if err != nil {
		t.Fatal(err)
	}
	m, issues := plugin.ValidateDeclarativeManifest(raw)
	if len(issues) > 0 {
		for _, is := range issues {
			t.Errorf("%s: [%s] %s", is.Path, is.Code, is.Message)
		}
		t.FailNow()
	}
	if m.ID != "local.crm" || !m.IsDeclarative() {
		t.Fatalf("unexpected manifest identity %q runtime=%q", m.ID, m.Runtime)
	}
	if _, err := plugin.DeclarativeDigest(raw); err != nil {
		t.Fatalf("digest: %v", err)
	}

	// 三个集合、挂入插槽的视图与提醒都在。
	if len(m.Collections) != 3 {
		t.Fatalf("collections = %d", len(m.Collections))
	}
	slotViews := m.DeclarativeSlotViews()
	slots := make([]string, 0, len(slotViews))
	for _, sv := range slotViews {
		slots = append(slots, sv.Slot+":"+sv.ViewID)
	}
	slices.Sort(slots)
	want := []string{
		"contacts.card:contact_card",
		"mail.message.toolbar:customer_from_mail",
		"mail.message.toolbar:deal_from_mail",
		"mail.reading.sidebar:mail_card",
	}
	if !slices.Equal(slots, want) {
		t.Fatalf("slot views = %v, want %v", slots, want)
	}
	if len(m.Reminders) != 1 || m.Reminders[0].DateField != "next_followup" {
		t.Fatalf("reminders = %+v", m.Reminders)
	}
}
