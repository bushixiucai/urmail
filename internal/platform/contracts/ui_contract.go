package contracts

import (
	"errors"
	"fmt"
)

// CurrentUIContract is the version of the core UI contract (the set of
// data-um-* attributes and --um-* custom properties that extensions may rely
// on). Extensions declare the minimum contract they need through
// compatibility.ui_contract; a declaration greater than this value means the
// extension was built against a newer core and must not be loaded.
const CurrentUIContract = 2

// DefaultUIContract is the contract version assumed when an extension does not
// declare compatibility.ui_contract.
const DefaultUIContract = 1

// ErrUIContractIncompatible is returned by EvaluateUIContract when an extension
// requires a newer UI contract than this core provides.
var ErrUIContractIncompatible = errors.New("contracts: extension requires a newer ui_contract than this core provides")

// ErrUIContractInvalid is returned by ValidateUIContract for non-positive declarations.
var ErrUIContractInvalid = errors.New("contracts: ui_contract must be a positive integer")

// NormalizeUIContract maps an undeclared (zero) ui_contract to DefaultUIContract.
// Negative values are returned unchanged so callers can reject them with
// ValidateUIContract.
func NormalizeUIContract(declared int) int {
	if declared == 0 {
		return DefaultUIContract
	}
	return declared
}

// ValidateUIContract checks that a declared ui_contract value is well formed.
// Zero (undeclared) is accepted and treated as DefaultUIContract.
func ValidateUIContract(declared int) error {
	if declared < 0 {
		return fmt.Errorf("%w: got %d", ErrUIContractInvalid, declared)
	}
	return nil
}

// EvaluateUIContract reports whether the extension minimum contract version
// (minimum, where 0 means undeclared and is treated as DefaultUIContract) is
// satisfied by CurrentUIContract. It is shared by theme and plugin manifest
// evaluation.
func EvaluateUIContract(minimum int) error {
	if err := ValidateUIContract(minimum); err != nil {
		return err
	}
	required := NormalizeUIContract(minimum)
	if required > CurrentUIContract {
		return fmt.Errorf("%w: requires %d, core provides %d", ErrUIContractIncompatible, required, CurrentUIContract)
	}
	return nil
}
