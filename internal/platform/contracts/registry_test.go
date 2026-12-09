package contracts

import "testing"

func TestCurrentCoreContracts(t *testing.T) {
	c := CurrentCoreContracts("1.0.0")
	if c.UrmailVersion != "1.0.0" {
		t.Fatalf("UrmailVersion = %q, want 1.0.0", c.UrmailVersion)
	}
	if c.PluginHostABI != CurrentPluginHostABI ||
		c.PluginHostAPI != CurrentPluginHostAPI ||
		c.WebmailAPI != CurrentWebmailAPI ||
		c.ThemeSDK != CurrentThemeSDK {
		t.Fatalf("unexpected core version constants: %+v", c)
	}

	if got := c.Hooks["message.before_store@1"]; got.HostedBy != "smtp.inbound@1" || got.State != StateActive {
		t.Fatalf("unexpected message.before_store@1 entry: %+v", got)
	}
	if got := c.Capabilities["ai.assistant@1"]; got.Cardinality != CardinalitySingle {
		t.Fatalf("unexpected ai.assistant@1 entry: %+v", got)
	}
	if got := c.Capabilities["mail.source@1"]; got.Cardinality != CardinalityMulti {
		t.Fatalf("unexpected mail.source@1 entry: %+v", got)
	}
	if got := c.UISlots["console.plugin.settings@1"]; got.ScopedTo != "console.plugin.detail" {
		t.Fatalf("unexpected console.plugin.settings@1 entry: %+v", got)
	}

	if len(c.Hooks) != 6 {
		t.Fatalf("len(Hooks) = %d, want 6", len(c.Hooks))
	}
	if len(c.Capabilities) != 7 {
		t.Fatalf("len(Capabilities) = %d, want 7", len(c.Capabilities))
	}
	for _, capID := range []string{"calendar.source@1", "contacts.source@1", "attachment.source@1"} {
		if got := c.Capabilities[capID]; got.Cardinality != CardinalityMulti || got.State != StateActive {
			t.Fatalf("unexpected %s entry: %+v", capID, got)
		}
	}
	if len(c.Events) != 16 {
		t.Fatalf("len(Events) = %d, want 16", len(c.Events))
	}
	if len(c.HostCapabilities) != 4 {
		t.Fatalf("len(HostCapabilities) = %d, want 4", len(c.HostCapabilities))
	}
	if len(c.UISlots) != 20 {
		t.Fatalf("len(UISlots) = %d, want 20", len(c.UISlots))
	}
	activeWorkspaceSlots := []string{
		"workspace.app@1",
		"workspace.sidebar.nav@1",
		"workspace.mail.message.toolbar@1",
		"workspace.mail.message.banner@1",
		"workspace.mail.compose.toolbar@1",
		"workspace.settings.nav@1",
		"console.menu@1",
		"workspace.home.widget@1",
		"workspace.command.action@1",
		"workspace.mail.reading.sidebar@1",
		"workspace.calendar.event.toolbar@1",
		"workspace.contacts.detail.panel@1",
		"workspace.tasks.item.action@1",
		"workspace.notes.editor.toolbar@1",
	}
	for _, id := range activeWorkspaceSlots {
		got, ok := c.UISlots[id]
		if !ok {
			t.Fatalf("missing workspace slot %q", id)
		}
		if got.Kind != "ui_slot" || got.Version != "1" || got.State != StateActive {
			t.Fatalf("unexpected %s entry: %+v", id, got)
		}
	}
	for _, id := range []string{"mail.compose.before_send@1", "mail.message.render_meta@1"} {
		got, ok := c.Hooks[id]
		if !ok || got.Kind != "hook" || got.State != StateActive {
			t.Fatalf("unexpected hook %s: %+v", id, got)
		}
	}
	for _, id := range []string{
		"calendar.event.created.v1",
		"calendar.event.updated.v1",
		"task.created.v1",
		"task.completed.v1",
		"note.updated.v1",
		"contact.updated.v1",
	} {
		got, ok := c.Events[id]
		if !ok || got.Kind != "event" || got.State != StateActive {
			t.Fatalf("unexpected event %s: %+v", id, got)
		}
	}
	deprecatedWebmailSlots := map[string]string{
		"webmail.sidebar.nav@1":     "workspace.sidebar.nav@1",
		"webmail.message.toolbar@1": "workspace.mail.message.toolbar@1",
		"webmail.message.banner@1":  "workspace.mail.message.banner@1",
		"webmail.compose.toolbar@1": "workspace.mail.compose.toolbar@1",
		"webmail.settings.nav@1":    "workspace.settings.nav@1",
	}
	for id, wantReplacedBy := range deprecatedWebmailSlots {
		got, ok := c.UISlots[id]
		if !ok {
			t.Fatalf("missing deprecated webmail slot %q", id)
		}
		if got.State != StateDeprecated || got.ReplacedBy != wantReplacedBy {
			t.Fatalf("unexpected deprecated slot %s: %+v, want replaced_by=%q", id, got, wantReplacedBy)
		}
	}
	if len(c.WebmailFeatures) != 1 {
		t.Fatalf("len(WebmailFeatures) = %d, want 1", len(c.WebmailFeatures))
	}
	if got := c.WebmailFeatures["webmail.layout@1"]; got.Kind != "webmail_feature" || got.State != StateActive {
		t.Fatalf("unexpected webmail.layout@1 entry: %+v", got)
	}
}

func TestValidateLifecycleTransition(t *testing.T) {
	t.Run("minor bump allows deprecation and new contracts", func(t *testing.T) {
		prev := CurrentCoreContracts("1.0.0")
		next := CurrentCoreContracts("1.1.0")
		h := next.Hooks["smtp.inbound@1"]
		h.State = StateDeprecated
		h.ReplacedBy = "smtp.inbound@2"
		next.Hooks["smtp.inbound@1"] = h
		next.Hooks["smtp.inbound@2"] = ContractEntry{
			ID:      "smtp.inbound@2",
			Kind:    "hook",
			Version: "2",
			State:   StateActive,
		}

		if err := ValidateLifecycleTransition(prev, next); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("minor bump rejects marking contract removed", func(t *testing.T) {
		prev := CurrentCoreContracts("1.0.0")
		next := CurrentCoreContracts("1.1.0")
		ev := next.Events["backup.failed.v1"]
		ev.State = StateRemoved
		next.Events["backup.failed.v1"] = ev

		if err := ValidateLifecycleTransition(prev, next); err == nil {
			t.Fatal("expected D-E15 error when marking contract removed in minor bump")
		}
	})

	t.Run("minor bump rejects deleting contract", func(t *testing.T) {
		prev := CurrentCoreContracts("1.0.0")
		next := CurrentCoreContracts("1.2.0")
		delete(next.UISlots, "webmail.message.banner@1")

		if err := ValidateLifecycleTransition(prev, next); err == nil {
			t.Fatal("expected D-E15 error when deleting contract in minor bump")
		}
	})

	t.Run("major bump rejects removing active contract", func(t *testing.T) {
		prev := CurrentCoreContracts("1.2.0")
		next := CurrentCoreContracts("2.0.0")
		delete(next.Capabilities, "storage.archive@1")

		if err := ValidateLifecycleTransition(prev, next); err == nil {
			t.Fatal("expected D-E15 error when removing active contract on major bump")
		}
	})

	t.Run("major bump rejects removing deprecated contract without replaced_by", func(t *testing.T) {
		prev := CurrentCoreContracts("1.2.0")
		h := prev.HostCapabilities["net:http@1"]
		h.State = StateDeprecated
		prev.HostCapabilities["net:http@1"] = h

		next := CurrentCoreContracts("2.0.0")
		hc := next.HostCapabilities["net:http@1"]
		hc.State = StateRemoved
		next.HostCapabilities["net:http@1"] = hc

		if err := ValidateLifecycleTransition(prev, next); err == nil {
			t.Fatal("expected D-E15 error when replaced_by is empty")
		}
	})

	t.Run("major bump allows removing deprecated contract with replaced_by", func(t *testing.T) {
		prev := CurrentCoreContracts("1.2.0")
		h := prev.Hooks["smtp.inbound@1"]
		h.State = StateDeprecated
		h.ReplacedBy = "smtp.inbound@2"
		prev.Hooks["smtp.inbound@1"] = h

		next := CurrentCoreContracts("2.0.0")
		nh := next.Hooks["smtp.inbound@1"]
		nh.State = StateRemoved
		next.Hooks["smtp.inbound@1"] = nh

		if err := ValidateLifecycleTransition(prev, next); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("major bump allows deleting deprecated contract with replaced_by", func(t *testing.T) {
		prev := CurrentCoreContracts("1.2.0")
		c := prev.Capabilities["ai.assistant@1"]
		c.State = StateDeprecated
		c.ReplacedBy = "ai.assistant@2"
		prev.Capabilities["ai.assistant@1"] = c

		next := CurrentCoreContracts("2.0.0")
		delete(next.Capabilities, "ai.assistant@1")

		if err := ValidateLifecycleTransition(prev, next); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}

func TestNormalizeCoreVersion(t *testing.T) {
	cases := map[string]string{
		"":           "1.0.0",
		"  ":         "1.0.0",
		"dev":        "1.0.0",
		"snapshot":   "1.0.0",
		"abc1234":    "1.0.0",
		"45861939":   "1.0.0",
		"v1.2.3":     "1.2.3",
		"2.0.0":      "2.0.0",
		" 1.5.0-rc1": "1.5.0-rc1",
	}
	for in, want := range cases {
		if got := NormalizeCoreVersion(in); got != want {
			t.Fatalf("NormalizeCoreVersion(%q) = %q, want %q", in, got, want)
		}
	}
}
