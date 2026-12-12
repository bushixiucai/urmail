package contracts

import "testing"

func TestCurrentCoreContracts(t *testing.T) {
	c := CurrentCoreContracts("2.7.0")
	if c.UrmailVersion != "2.7.0" {
		t.Fatalf("UrmailVersion = %q, want 2.7.0", c.UrmailVersion)
	}
	if c.PluginHostABI != CurrentPluginHostABI ||
		c.PluginHostAPI != CurrentPluginHostAPI ||
		c.WebmailAPI != CurrentWebmailAPI ||
		c.CoreSDK != CurrentCoreSDK {
		t.Fatalf("unexpected core version constants: %+v", c)
	}

	if got := c.Hooks["message.before_store@1"]; got.HostedBy != "smtp.inbound@1" || got.State != StateActive {
		t.Fatalf("unexpected message.before_store@1 entry: %+v", got)
	}

	if _, exists := c.Hooks["mail.message.render_meta@1"]; exists {
		t.Fatal("current core advertises the retired render hook")
	}
	if historical := CurrentCoreContracts("1.3.0").Hooks["mail.message.render_meta@1"]; historical.Mode != HookModeFilter || historical.State != StateDeprecated || historical.ReplacedBy != "ui.action@1" {
		t.Fatalf("historical render hook: %+v", historical)
	}
	// 5 个既有阶段 + M4 的 attachment.scan@1。
	if len(c.Hooks) != 6 {
		t.Fatalf("len(Hooks) = %d, want 6", len(c.Hooks))
	}
	if len(c.Capabilities) != 3 {
		t.Fatalf("len(Capabilities) = %d, want 3", len(c.Capabilities))
	}
	for _, id := range []string{"ai.assistant@1", "mail.source@1", "approval.channel@1"} {
		got, ok := c.Capabilities[id]
		if !ok || got.Kind != "capability" || got.State != StateActive || got.Cardinality != CardinalityMulti {
			t.Fatalf("unexpected capability %s: %+v", id, got)
		}
	}
	for _, id := range []string{"smtp.inbound@1", "smtp.submission@1", "message.before_store@1", "auth.before_login@1", "mail.compose.before_send@1"} {
		entry, exists := c.Hooks[id]
		if !exists || entry.Kind != "hook" || entry.Mode != HookModeStage || entry.State != StateActive {
			t.Fatalf("unexpected hook %s: %+v", id, entry)
		}
	}
	if len(c.Events) != 16 {
		t.Fatalf("len(Events) = %d, want 16", len(c.Events))
	}
	// 4 个既有宿主能力 + 4 个 M0 占位能力（core:workspace / collections / jobs / broker）。
	if len(c.HostCapabilities) != 8 {
		t.Fatalf("len(HostCapabilities) = %d, want 8", len(c.HostCapabilities))
	}
	for _, id := range PlaceholderHostCapabilities() {
		got, ok := c.HostCapabilities[id]
		if !ok || !got.Placeholder || got.State != StateActive {
			t.Fatalf("placeholder host capability %s: %+v", id, got)
		}
	}
	if legacy := CurrentCoreContracts("1.2.0"); len(legacy.HostCapabilities) != 4 {
		t.Fatalf("historical core must not advertise the M0 placeholders: %d", len(legacy.HostCapabilities))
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
	if len(c.WebmailFeatures) != 1 {
		t.Fatalf("len(WebmailFeatures) = %d, want 1", len(c.WebmailFeatures))
	}
	if got := c.WebmailFeatures["webmail.layout@1"]; got.Kind != "webmail_feature" || got.State != StateActive {
		t.Fatalf("unexpected webmail.layout@1 entry: %+v", got)
	}
}

func TestBackendHookContractID(t *testing.T) {
	cases := []struct{ input, want string }{
		{"mail.message.render_meta", "mail.message.render_meta@1"},
		{"mail.message.render_meta@1", "mail.message.render_meta@1"},
		{"  smtp.inbound ", "smtp.inbound@1"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := BackendHookContractID(tc.input); got != tc.want {
			t.Fatalf("BackendHookContractID(%q) = %q, want %q", tc.input, got, tc.want)
		}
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
		delete(next.Events, "backup.failed.v1")

		if err := ValidateLifecycleTransition(prev, next); err == nil {
			t.Fatal("expected D-E15 error when deleting contract in minor bump")
		}
	})

	t.Run("major bump rejects removing active contract", func(t *testing.T) {
		prev := CurrentCoreContracts("1.2.0")
		next := CurrentCoreContracts("2.0.0")
		delete(next.Hooks, "smtp.inbound@1")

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
		prev.Capabilities["ai.assistant@1"] = ContractEntry{
			ID:         "ai.assistant@1",
			Kind:       "capability",
			Version:    "1",
			State:      StateDeprecated,
			ReplacedBy: "ai.assistant@2",
		}

		next := CurrentCoreContracts("2.0.0")

		if err := ValidateLifecycleTransition(prev, next); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}

func TestNormalizeCoreVersion(t *testing.T) {
	embedded := CoreVersion()
	if embedded == "" || embedded == "1.0.0" {
		t.Fatalf("CoreVersion() = %q, expected embedded SemVer from VERSION", embedded)
	}
	cases := map[string]string{
		"":           embedded,
		"  ":         embedded,
		"dev":        embedded,
		"snapshot":   embedded,
		"abc1234":    embedded,
		"0c036979":   embedded,
		"45861939":   embedded,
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

func TestRunningCoreContractsAndValidation(t *testing.T) {
	running := RunningCoreContracts()
	if running.UrmailVersion != CoreVersion() {
		t.Fatalf("RunningCoreContracts().UrmailVersion = %q, want %q", running.UrmailVersion, CoreVersion())
	}
	if err := ValidateRunningContracts(running); err != nil {
		t.Fatalf("ValidateRunningContracts(RunningCoreContracts()) failed: %v", err)
	}
	if err := ValidateRunningContracts(CurrentCoreContracts("1.0.0")); err == nil {
		t.Fatal("ValidateRunningContracts(1.0.0) should reject mismatched/below-floor contracts")
	}
	if _, err := ContractsForVersion("0c036979"); err == nil {
		t.Fatal("ContractsForVersion(git sha) should return error")
	}
	if _, err := ContractsForVersion(""); err == nil {
		t.Fatal("ContractsForVersion(empty) should return error")
	}
	got, err := ContractsForVersion("v2.7.0")
	if err != nil || got.UrmailVersion != "2.7.0" {
		t.Fatalf("ContractsForVersion(v2.7.0) = (%q, %v), want (2.7.0, nil)", got.UrmailVersion, err)
	}
}
