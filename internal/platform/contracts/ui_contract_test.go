package contracts

import (
	"errors"
	"testing"
)

func TestEvaluateUIContract(t *testing.T) {
	cases := []struct {
		name    string
		min     int
		wantErr error
	}{
		{"undeclared defaults to 1", 0, nil},
		{"exact", CurrentUIContract, nil},
		{"newer than core", CurrentUIContract + 1, ErrUIContractIncompatible},
		{"negative is invalid", -1, ErrUIContractInvalid},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := EvaluateUIContract(tc.min)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("EvaluateUIContract(%d) = %v, want %v", tc.min, err, tc.wantErr)
			}
		})
	}
}

func TestEvaluateThemeUIContract(t *testing.T) {
	core := CoreContracts{UrmailVersion: "1.0.0", WebmailAPI: "1.0.0", ThemeSDK: "1.0.0"}
	ok := EvaluateTheme(core, ThemeCompatInput{UrmailVersion: "*", WebmailAPI: "*", UIContract: CurrentUIContract})
	for _, f := range ok.FailedContracts {
		if f.Kind == "ui_contract" {
			t.Fatalf("unexpected ui_contract failure: %+v", f)
		}
	}
	bad := EvaluateTheme(core, ThemeCompatInput{UrmailVersion: "*", WebmailAPI: "*", UIContract: CurrentUIContract + 1})
	if bad.Compatible {
		t.Fatal("theme requiring a newer ui_contract must be incompatible")
	}
	found := false
	for _, f := range bad.FailedContracts {
		if f.Kind == "ui_contract" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected ui_contract failure, got %+v", bad.FailedContracts)
	}
}
