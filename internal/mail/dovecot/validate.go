package dovecot

import (
	"fmt"
	"strings"

	"github.com/bushixiucai/urmail/internal/mail/validation"
)

// Validate checks the node configuration.
func Validate(node NodeConfig) error {
	if !validation.IsValidHostname(node.Hostname) {
		return fmt.Errorf("%w: invalid hostname %q", ErrInvalidConfig, node.Hostname)
	}
	if !validation.IsValidHostname(node.PrimaryDomain) {
		return fmt.Errorf("%w: invalid primary domain %q", ErrInvalidConfig, node.PrimaryDomain)
	}
	if err := validation.ValidateAbsolutePath(node.StorageRoot); err != nil {
		return fmt.Errorf("%w: storage root: %w", ErrInvalidConfig, err)
	}
	if err := validation.ValidateAbsolutePath(node.TLSCertFile); err != nil {
		return fmt.Errorf("%w: TLS certificate file: %w", ErrInvalidConfig, err)
	}
	if err := validation.ValidateAbsolutePath(node.TLSKeyFile); err != nil {
		return fmt.Errorf("%w: TLS key file: %w", ErrInvalidConfig, err)
	}
	if node.AuthEngine != "sqlite" {
		if err := validation.ValidateDatabaseURL(node.DatabaseURL); err != nil {
			return fmt.Errorf("%w: database URL: %w", ErrInvalidConfig, err)
		}
	}
	if err := validateMasterUser(node); err != nil {
		return err
	}
	if strings.ContainsAny(node.AuthPolicyServerURL, "\r\n") {
		return fmt.Errorf("%w: auth policy server URL contains newline", ErrInvalidConfig)
	}
	if strings.ContainsAny(node.AuthPolicyServerAPIHeader, "\r\n") {
		return fmt.Errorf("%w: auth policy server API header contains newline", ErrInvalidConfig)
	}
	return validateSpamPolicies(node.SpamPolicies)
}

func validateMasterUser(node NodeConfig) error {
	if !node.MasterUserEnabled {
		return nil
	}
	if node.MasterUserFile != "" {
		if err := validation.ValidateAbsolutePath(node.MasterUserFile); err != nil {
			return fmt.Errorf("%w: master user file: %w", ErrInvalidConfig, err)
		}
		if strings.ContainsAny(node.MasterUserFile, "\r\n\t ") {
			return fmt.Errorf("%w: master user file contains whitespace", ErrInvalidConfig)
		}
	}
	if strings.ContainsAny(node.MasterUserName, "*:\r\n\t ") {
		return fmt.Errorf("%w: invalid master user name %q", ErrInvalidConfig, node.MasterUserName)
	}
	if strings.ContainsAny(node.MasterUserPasswordHash, ":\r\n") {
		return fmt.Errorf("%w: master user password hash contains invalid characters", ErrInvalidConfig)
	}
	return nil
}
