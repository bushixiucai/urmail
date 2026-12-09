package sieve

import (
	"strings"
	"testing"
)

func TestParseLegacyRoundcubeProductionScripts(t *testing.T) {
	// 1. tiger.sieve: pure catch-all copy forward to Gmail
	tigerScript := "require [\"copy\"];\r\n# rule:[grok bot]\r\nif true\r\n{\r\n\tredirect :copy \"bushixiucai@gmail.com\";\r\n\tkeep;\r\n}\r\n"
	res := ParseLegacyRoundcube(tigerScript)
	if !res.Lossless {
		t.Fatalf("expected tiger.sieve lossless, warnings=%v", res.Warnings)
	}
	if res.Rules.Forwarding == nil || !res.Rules.Forwarding.Enabled || res.Rules.Forwarding.Target != "bushixiucai@gmail.com" || !res.Rules.Forwarding.KeepCopy {
		t.Fatalf("unexpected forwarding parsed: %+v", res.Rules.Forwarding)
	}
	compiled, err := Compile(res.Rules)
	if err != nil {
		t.Fatalf("Compile(tiger): %v", err)
	}
	if _, err := Decode(compiled); err != nil {
		t.Fatalf("Decode(tiger): %v", err)
	}

	// 2. harvey.sieve: redirect + fileinto Archive + setflag \Seen
	harveyScript := "require [\"fileinto\",\"imap4flags\"];\r\n# rule:[ALL]\r\nif true\r\n{\r\n\tredirect \"alice@example.com\";\r\n\tfileinto \"Archive\";\r\n\tsetflag \"\\\\Seen\";\r\n}\r\n"
	res2 := ParseLegacyRoundcube(harveyScript)
	if !res2.Lossless || len(res2.Rules.Rules) != 1 {
		t.Fatalf("expected harvey.sieve lossless with 1 rule, got %+v", res2)
	}
	r := res2.Rules.Rules[0]
	if r.Action != "fileinto" || r.Folder != "Archive" || !r.MarkRead || r.ForwardTo != "alice@example.com" {
		t.Fatalf("unexpected harvey rule: %+v", r)
	}
	compiled2, err := Compile(res2.Rules)
	if err != nil {
		t.Fatalf("Compile(harvey): %v", err)
	}
	if !strings.Contains(compiled2, `addflag "\\Seen";`) || !strings.Contains(compiled2, `redirect :copy "alice@example.com";`) || !strings.Contains(compiled2, `fileinto :create "Archive";`) {
		t.Fatalf("compiled harvey missing actions:\n%s", compiled2)
	}
	if _, err := Decode(compiled2); err != nil {
		t.Fatalf("Decode(harvey): %v", err)
	}
}

func TestParseLegacyRoundcubeFlagsUnsupportedScript(t *testing.T) {
	unsupported := "require [\"vacation\"];\naddheader \"X-Custom\" \"1\";\n"
	res := ParseLegacyRoundcube(unsupported)
	if res.Lossless || len(res.Warnings) == 0 {
		t.Fatalf("expected non-lossless warning for unsupported script, got %+v", res)
	}
}

func TestExtendedRuleConditionsAndIndefiniteVacation(t *testing.T) {
	rules := Rules{
		Rules: []Rule{{
			MatchType: "all",
			Conditions: []RuleCondition{
				{Header: "subaddress", Match: "is", Value: "digest"},
				{Header: "size", Match: "over", Value: "102400"},
				{Header: "subject", Match: "not_contains", Value: "urgent"},
			},
			Action:    "fileinto",
			Folder:    "Newsletters",
			MarkRead:  true,
			Star:      true,
			Labels:    []string{"$urmail_l_7"},
			ForwardTo: "ops@example.test",
		}},
		Vacation: Vacation{
			Enabled:    true,
			Subject:    "Away",
			Message:    "Be back soon.",
			Days:       3,
			Indefinite: true,
		},
	}
	script, err := Compile(rules)
	if err != nil {
		t.Fatalf("Compile extended rules: %v", err)
	}
	for _, want := range []string{
		`"subaddress"`,
		`envelope :detail :is "to" "digest"`,
		`size :over 102400`,
		`not header :contains "subject" "urgent"`,
		`addflag "$urmail_l_7";`,
		`redirect :copy "ops@example.test";`,
		`vacation :days 3`,
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("compiled script missing %q:\n%s", want, script)
		}
	}
	if strings.Contains(script, `:value "lt" "iso8601"`) {
		t.Fatalf("indefinite vacation must not emit upper-bound date:\n%s", script)
	}
	if _, err := Decode(script); err != nil {
		t.Fatalf("Decode extended rules: %v", err)
	}
}

func TestParseLegacyRoundcubeProductionPatternsLossless(t *testing.T) {
	scripts := map[string]string{
		"tiger":       "require [\"copy\"];\r\n# rule:[grok bot]\r\nif true\r\n{\r\n\tredirect :copy \"bushixiucai@gmail.com\";\r\n\tkeep;\r\n}\r\n",
		"wuri":        "require [\"imap4flags\"];\r\n# rule:[ALL]\r\nif true\r\n{\r\n\tredirect \"tiger@urmail.cn\";\r\n\tsetflag \"\\\\Seen\";\r\n}\r\n",
		"kenton":      "require [\"copy\",\"fileinto\",\"imap4flags\"];\r\n# rule:[ALL]\r\nif true\r\n{\r\n\tsetflag \"\\\\Seen\";\r\n\tredirect \"tiger@urmail.cn\";\r\n\tfileinto :copy \"to\";\r\n}\r\n",
		"harvey":      "require [\"fileinto\",\"imap4flags\"];\r\n# rule:[ALL]\r\nif true\r\n{\r\n\tredirect \"tiger@urmail.cn\";\r\n\tfileinto \"Archive\";\r\n\tsetflag \"\\\\Seen\";\r\n}\r\n",
		"mp":          "require [\"copy\",\"fileinto\"];\r\n# rule:[ALL]\r\nif true\r\n{\r\n\tfileinto :copy \"Archive\";\r\n\tredirect \"tiger@urmail.cn\";\r\n}\r\n",
		"yournetwork": "require [\"copy\",\"fileinto\",\"imap4flags\"];\r\n# rule:[ALL]\r\nif true\r\n{\r\n\tfileinto :copy \"Archive\";\r\n\tredirect \"tiger@urmail.cn\";\r\n\tsetflag \"\\\\Seen\";\r\n}\r\n",
	}
	for name, raw := range scripts {
		res := ParseLegacyRoundcube(raw)
		if !res.Lossless || len(res.Warnings) > 0 {
			t.Fatalf("%s: expected lossless parse, got lossless=%v warnings=%v", name, res.Lossless, res.Warnings)
		}
		if _, err := Compile(res.Rules); err != nil {
			t.Fatalf("%s: Compile failed: %v", name, err)
		}
		if name == "tiger" {
			if res.Rules.Forwarding == nil || !res.Rules.Forwarding.Enabled || res.Rules.Forwarding.Target != "bushixiucai@gmail.com" || !res.Rules.Forwarding.KeepCopy {
				t.Fatalf("tiger forwarding mismatch: %+v", res.Rules.Forwarding)
			}
		}
	}
}
