package contracts

import "testing"

func TestParseSemVer(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    SemVer
		wantErr bool
	}{
		{
			name:  "standard",
			input: "1.2.3",
			want:  SemVer{Major: 1, Minor: 2, Patch: 3, Raw: "1.2.3"},
		},
		{
			name:  "leading v",
			input: "v2.0.1",
			want:  SemVer{Major: 2, Minor: 0, Patch: 1, Raw: "v2.0.1"},
		},
		{
			name:  "prerelease and build",
			input: "1.0.0-alpha.1+exp.sha.5114f85",
			want:  SemVer{Major: 1, Minor: 0, Patch: 0, Pre: "alpha.1", Build: "exp.sha.5114f85", Raw: "1.0.0-alpha.1+exp.sha.5114f85"},
		},
		{
			name:  "major minor",
			input: "1.2",
			want:  SemVer{Major: 1, Minor: 2, Patch: 0, Raw: "1.2"},
		},
		{
			name:  "major only",
			input: "3",
			want:  SemVer{Major: 3, Minor: 0, Patch: 0, Raw: "3"},
		},
		{name: "empty", input: "", wantErr: true},
		{name: "v only", input: "v", wantErr: true},
		{name: "too many parts", input: "1.2.3.4", wantErr: true},
		{name: "leading zero", input: "01.2.3", wantErr: true},
		{name: "negative", input: "-1.2.3", wantErr: true},
		{name: "empty prerelease", input: "1.2.3-", wantErr: true},
		{name: "empty build", input: "1.2.3+", wantErr: true},
		{name: "prerelease leading zero numeric", input: "1.2.3-01", wantErr: true},
		{name: "non numeric", input: "1.2.a", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseSemVer(tc.input)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q, got %+v", tc.input, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error for %q: %v", tc.input, err)
			}
			if got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestCompareSemVer(t *testing.T) {
	// Precedence chain from SemVer 2.0.0 spec section 11.
	ordered := []string{
		"1.0.0-alpha",
		"1.0.0-alpha.1",
		"1.0.0-alpha.beta",
		"1.0.0-beta",
		"1.0.0-beta.2",
		"1.0.0-beta.11",
		"1.0.0-rc.1",
		"1.0.0",
		"1.0.1",
		"1.1.0",
		"2.0.0",
	}

	for i := 0; i < len(ordered); i++ {
		a, err := ParseSemVer(ordered[i])
		if err != nil {
			t.Fatalf("parse %q: %v", ordered[i], err)
		}
		if cmp := CompareSemVer(a, a); cmp != 0 {
			t.Fatalf("CompareSemVer(%q, %q) = %d, want 0", ordered[i], ordered[i], cmp)
		}
		for j := i + 1; j < len(ordered); j++ {
			b, err := ParseSemVer(ordered[j])
			if err != nil {
				t.Fatalf("parse %q: %v", ordered[j], err)
			}
			if cmp := CompareSemVer(a, b); cmp != -1 {
				t.Fatalf("CompareSemVer(%q, %q) = %d, want -1", ordered[i], ordered[j], cmp)
			}
			if cmp := CompareSemVer(b, a); cmp != 1 {
				t.Fatalf("CompareSemVer(%q, %q) = %d, want 1", ordered[j], ordered[i], cmp)
			}
		}
	}

	// Build metadata must be ignored in precedence.
	v1, _ := ParseSemVer("1.0.0+build.1")
	v2, _ := ParseSemVer("1.0.0+build.2")
	if cmp := CompareSemVer(v1, v2); cmp != 0 {
		t.Fatalf("build metadata should be ignored, got %d", cmp)
	}
}

func TestMatchRangeAndValidateRange(t *testing.T) {
	tests := []struct {
		ver        string
		constraint string
		want       bool
		wantErr    bool
	}{
		{"1.2.0", "1.2.0", true, false},
		{"1.2.0", "=1.2.0", true, false},
		{"1.2.1", "=1.2.0", false, false},
		{"1.5.0", ">=1.0.0 <2.0.0", true, false},
		{"2.0.0", ">=1.0.0 <2.0.0", false, false},
		{"1.5.0", ">= 1.0.0, <= 1.5.0", true, false},
		{"1.5.1", ">= 1.0.0, <= 1.5.0", false, false},
		{"1.2.3", ">1.2.2 <1.2.4", true, false},
		{"1.2.3", "^1.2.0", true, false},
		{"1.9.9", "^1.2.0", true, false},
		{"2.0.0", "^1.2.0", false, false},
		{"0.2.5", "^0.2.3", true, false},
		{"0.3.0", "^0.2.3", false, false},
		{"0.0.3", "^0.0.3", true, false},
		{"0.0.4", "^0.0.3", false, false},
		{"1.2.9", "~1.2.3", true, false},
		{"1.3.0", "~1.2.3", false, false},
		{"1.5.0", "~1", true, false},
		{"2.0.0", "~1", false, false},
		{"9.9.9", "*", true, false},
		{"1.4.2", "1.4.*", true, false},
		{"1.5.0", "1.4.*", false, false},
		{"2.1.0", "^1.0.0 || ^2.0.0", true, false},
		{"3.0.0", "^1.0.0 || ^2.0.0", false, false},
		{"1.0.0", "", false, true},
		{"1.0.0", "^1.0.0 || ", false, true},
		{"invalid", "^1.0.0", false, true},
		{"1.0.0", ">=bad", false, true},
	}

	for _, tc := range tests {
		got, err := MatchRange(tc.ver, tc.constraint)
		if tc.wantErr {
			if err == nil {
				t.Fatalf("MatchRange(%q, %q) expected error, got %v", tc.ver, tc.constraint, got)
			}
			continue
		}
		if err != nil {
			t.Fatalf("MatchRange(%q, %q) unexpected error: %v", tc.ver, tc.constraint, err)
		}
		if got != tc.want {
			t.Fatalf("MatchRange(%q, %q) = %v, want %v", tc.ver, tc.constraint, got, tc.want)
		}
		if err := ValidateRange(tc.constraint); err != nil {
			t.Fatalf("ValidateRange(%q) unexpected error: %v", tc.constraint, err)
		}
	}

	if err := ValidateRange(""); err == nil {
		t.Fatal("ValidateRange(\"\") expected error")
	}
	if err := ValidateRange("1.0.0 || "); err == nil {
		t.Fatal("ValidateRange(\"1.0.0 || \") expected error")
	}
}
