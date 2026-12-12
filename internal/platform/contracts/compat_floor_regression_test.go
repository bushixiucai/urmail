package contracts

import "testing"

func TestHistoricalCore260UsesHostABI300(t *testing.T) {
	core260 := CurrentCoreContracts("2.6.0")
	if core260.PluginHostABI != "3.0.0" {
		t.Fatalf("2.6.0 PluginHostABI = %q, want 3.0.0", core260.PluginHostABI)
	}
	if core260.CoreSDK != "3.0.0" {
		t.Fatalf("2.6.0 CoreSDK = %q, want 3.0.0", core260.CoreSDK)
	}
	if core260.DSL != "" {
		t.Fatalf("2.6.0 DSL = %q, want empty", core260.DSL)
	}

	// An app requiring Host ABI >=3.1.0 must be rejected when targeting 2.6.0,
	// and accepted when targeting 2.7.0.
	req := PluginCompatInput{
		ManifestSchema: 5,
		UrmailVersion:  ">=2.6.0 <3.0.0",
		HostABI:        ">=3.1.0 <4.0.0",
		CoreSDK:        "^3.0.0",
	}
	rep260 := EvaluatePlugin(core260, req)
	if rep260.Compatible {
		t.Fatalf("app requiring host_abi >=3.1.0 must be incompatible with 2.6.0: %+v", rep260)
	}
	rep270 := EvaluatePlugin(CurrentCoreContracts("2.7.0"), req)
	if !rep270.Compatible {
		t.Fatalf("app requiring host_abi >=3.1.0 must be compatible with 2.7.0: %+v", rep270)
	}
}

func TestRangeExcludesBelowNarrowAndORRanges(t *testing.T) {
	cases := []struct {
		constraint string
		min        string
		want       bool
	}{
		{">=2.6.1 <2.6.3 || >=2.7.0", "2.7.0", false},
		{">2.6.999 <2.7.0 || >=2.7.0", "2.7.0", false},
		{">=2.6.1000 <2.6.1005 || >=2.7.0", "2.7.0", false},
		{"=2.6.2 || >=2.7.0", "2.7.0", false},
		{"~2.6.5 || ^2.7.0", "2.7.0", false},
		{">=2.7.0 <3.0.0", "2.7.0", true},
		{"^2.7.0", "2.7.0", true},
		{">=2.7.0 <2.8.0 || >=2.9.0 <3.0.0", "2.7.0", true},
		{">2.6.0 <2.6.1 || >=2.7.0", "2.7.0", true},  // empty release interval below 2.7.0
		{">2.6.0 <2.6.2 || >=2.7.0", "2.7.0", false}, // matches 2.6.1
		{"*", "2.7.0", false},
	}
	for _, tc := range cases {
		got, err := RangeExcludesBelow(tc.constraint, tc.min)
		if err != nil {
			t.Fatalf("RangeExcludesBelow(%q, %q): err=%v", tc.constraint, tc.min, err)
		}
		if got != tc.want {
			t.Errorf("RangeExcludesBelow(%q, %q) = %v, want %v", tc.constraint, tc.min, got, tc.want)
		}
	}
}
