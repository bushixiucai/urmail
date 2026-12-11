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
