package sso

import (
	"context"
	"errors"
	"fmt"
)

// LDAPConfig holds decrypted configuration for an LDAP directory sync provider.
type LDAPConfig struct {
	Host                 string `json:"host"`
	Port                 int    `json:"port"`
	UseTLS               bool   `json:"use_tls"`
	BindDN               string `json:"bind_dn"`
	BindPassword         string `json:"bind_password"`
	BaseDN               string `json:"base_dn"`
	UserFilter           string `json:"user_filter"`
	EmailAttribute       string `json:"email_attribute"`
	SubjectAttribute     string `json:"subject_attribute"`
	DisplayNameAttribute string `json:"display_name_attribute"`
	DisabledAttribute    string `json:"disabled_attribute"`
}

// LDAPUser represents a directory user returned by LDAPDirectoryClient.
type LDAPUser struct {
	ExternalSubject string
	Email           string
	DisplayName     string
	Disabled        bool
}

// LDAPDirectoryClient fetches directory entries from an LDAP server.
type LDAPDirectoryClient interface {
	ListUsers(ctx context.Context, cfg LDAPConfig) ([]LDAPUser, error)
}

// SyncDirectory synchronizes users and disabled state from the tenant's LDAP directory.
// Provisioned and updated users are explicitly kept on app-specific passwords for IMAP/SMTP.
func (s *Service) SyncDirectory(ctx context.Context, tenantID, providerID int64) (*LDAPSyncRun, error) {
	if s.ldapClient == nil {
		return nil, fmt.Errorf("%w: ldap client", ErrNilDependency)
	}

	p, err := s.requireProvider(ctx, tenantID, providerID, ProtocolLDAP, true)
	if err != nil {
		return nil, err
	}

	var cfg LDAPConfig
	if err := s.decryptConfig(p, &cfg); err != nil {
		return nil, err
	}

	startedAt := s.now().UTC()
	run := LDAPSyncRun{
		TenantID:   tenantID,
		ProviderID: providerID,
		Status:     "running",
		StartedAt:  startedAt,
	}

	users, err := s.ldapClient.ListUsers(ctx, cfg)
	if err != nil {
		finished := s.now().UTC()
		run.Status = "failed"
		run.Error = err.Error()
		run.FinishedAt = &finished
		_, _ = s.store.RecordLDAPSyncRun(ctx, tenantID, run)
		return nil, err
	}

	for _, u := range users {
		if u.ExternalSubject == "" {
			continue
		}
		existing, lookupErr := s.store.GetIdentity(ctx, tenantID, providerID, u.ExternalSubject)
		if lookupErr != nil && !errors.Is(lookupErr, ErrNotFound) {
			finished := s.now().UTC()
			run.Status = "failed"
			run.Error = lookupErr.Error()
			run.FinishedAt = &finished
			_, _ = s.store.RecordLDAPSyncRun(ctx, tenantID, run)
			return nil, lookupErr
		}

		if u.Disabled {
			if existing != nil {
				if existing.TenantID != tenantID {
					return nil, ErrTenantMismatch
				}
				if err := s.provisioner.DisableUser(ctx, tenantID, existing.UserID); err != nil {
					finished := s.now().UTC()
					run.Status = "failed"
					run.Error = err.Error()
					run.FinishedAt = &finished
					_, _ = s.store.RecordLDAPSyncRun(ctx, tenantID, run)
					return nil, err
				}
				run.UsersDisabled++
			}
			continue
		}

		if existing != nil {
			if existing.TenantID != tenantID {
				return nil, ErrTenantMismatch
			}
			// Explicitly keep IMAP/SMTP on app-specific passwords.
			if err := s.provisioner.SetAppPasswordOnly(ctx, tenantID, existing.UserID, true); err != nil {
				finished := s.now().UTC()
				run.Status = "failed"
				run.Error = err.Error()
				run.FinishedAt = &finished
				_, _ = s.store.RecordLDAPSyncRun(ctx, tenantID, run)
				return nil, err
			}
			run.UsersUpdated++
			continue
		}

		userID, mailboxID, created, err := s.provisioner.ResolveOrProvisionUser(ctx, tenantID, u.Email, u.DisplayName)
		if err != nil {
			finished := s.now().UTC()
			run.Status = "failed"
			run.Error = err.Error()
			run.FinishedAt = &finished
			_, _ = s.store.RecordLDAPSyncRun(ctx, tenantID, run)
			return nil, err
		}
		if _, err := s.store.BindIdentity(ctx, tenantID, providerID, u.ExternalSubject, userID, mailboxID); err != nil {
			finished := s.now().UTC()
			run.Status = "failed"
			run.Error = err.Error()
			run.FinishedAt = &finished
			_, _ = s.store.RecordLDAPSyncRun(ctx, tenantID, run)
			return nil, err
		}
		// Explicitly keep IMAP/SMTP on app-specific passwords.
		if err := s.provisioner.SetAppPasswordOnly(ctx, tenantID, userID, true); err != nil {
			finished := s.now().UTC()
			run.Status = "failed"
			run.Error = err.Error()
			run.FinishedAt = &finished
			_, _ = s.store.RecordLDAPSyncRun(ctx, tenantID, run)
			return nil, err
		}
		if created {
			run.UsersCreated++
		} else {
			run.UsersUpdated++
		}
	}

	finished := s.now().UTC()
	run.Status = "succeeded"
	run.FinishedAt = &finished
	return s.store.RecordLDAPSyncRun(ctx, tenantID, run)
}
