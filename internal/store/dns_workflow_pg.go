package store

import (
	"context"

	"github.com/jackc/pgx/v5/pgtype"

	pgstore "github.com/bushixiucai/urmail/internal/store/generated/postgres"
)

// DomainWorkflowFields mirrors the domain workflow projection row.
type DomainWorkflowFields = pgstore.ListDomainsWorkflowFieldsRow

// DomainWorkflowDetail mirrors the single-domain workflow projection row.
type DomainWorkflowDetail = pgstore.GetDomainWorkflowFieldsRow

// PlatformDNSCredential mirrors the masked platform DNS credential row.
type PlatformDNSCredential = pgstore.ListPlatformDNSCredentialsRow

// PlatformDNSCredentialSecret mirrors the full platform DNS credential row.
type PlatformDNSCredentialSecret = pgstore.PlatformDnsCredentials

// PlatformDNSDomainWorkflow mirrors the platform domain workflow row.
type PlatformDNSDomainWorkflow = pgstore.PlatformGetDNSDomainWorkflowRow

// BindDomainDNSCredentialParams binds a domain to a DNS credential.
type BindDomainDNSCredentialParams = pgstore.BindDomainDNSCredentialParams

// SavePlatformDNSCredentialParams saves a platform DNS credential.
type SavePlatformDNSCredentialParams = pgstore.SavePlatformDNSCredentialParams

// DeletePlatformDNSCredentialParams deletes a platform DNS credential.
type DeletePlatformDNSCredentialParams = pgstore.DeletePlatformDNSCredentialParams

// UpdateDomainDNSSetupModeParams updates a domain's DNS setup mode.
type UpdateDomainDNSSetupModeParams = pgstore.UpdateDomainDNSSetupModeParams

// PlatformUpdateDomainDNSHealthParams updates cached domain DNS health.
type PlatformUpdateDomainDNSHealthParams = pgstore.PlatformUpdateDomainDNSHealthParams

// ListDomainsWorkflowFields lists workflow fields for all domains of a tenant.
func (q *Queries) ListDomainsWorkflowFields(ctx context.Context, tenantID int64) ([]DomainWorkflowFields, error) {
	if isSQLiteDBTX(q.db) {
		return nil, ErrPostgreSQLQueryUnavailable
	}
	return pgstore.New(unwrapPGDBTX(q.db)).ListDomainsWorkflowFields(ctx, tenantID)
}

// GetDomainWorkflowFields returns workflow fields for a single domain.
func (q *Queries) GetDomainWorkflowFields(ctx context.Context, tenantID, domainID int64) (DomainWorkflowDetail, error) {
	if isSQLiteDBTX(q.db) {
		return DomainWorkflowDetail{}, ErrPostgreSQLQueryUnavailable
	}
	return pgstore.New(unwrapPGDBTX(q.db)).GetDomainWorkflowFields(ctx, pgstore.GetDomainWorkflowFieldsParams{
		TenantID: tenantID,
		ID:       domainID,
	})
}

// UpdateDomainDNSSetupMode updates the domain's configured DNS setup mode.
func (q *Queries) UpdateDomainDNSSetupMode(ctx context.Context, arg UpdateDomainDNSSetupModeParams) error {
	if isSQLiteDBTX(q.db) {
		return ErrPostgreSQLQueryUnavailable
	}
	return pgstore.New(unwrapPGDBTX(q.db)).UpdateDomainDNSSetupMode(ctx, arg)
}

// ListDomainCredentialLinks returns platform credential links for a domain.
func (q *Queries) ListDomainCredentialLinks(ctx context.Context, tenantID, domainID int64) ([]pgstore.ListDomainCredentialLinksRow, error) {
	if isSQLiteDBTX(q.db) {
		return nil, ErrPostgreSQLQueryUnavailable
	}
	return pgstore.New(unwrapPGDBTX(q.db)).ListDomainCredentialLinks(ctx, pgstore.ListDomainCredentialLinksParams{
		TenantID: tenantID,
		DomainID: domainID,
	})
}

// BindDomainDNSCredential binds a domain credential and optionally auto-verifies the domain.
func (q *Queries) BindDomainDNSCredential(ctx context.Context, arg BindDomainDNSCredentialParams) (int64, error) {
	if isSQLiteDBTX(q.db) {
		return 0, ErrPostgreSQLQueryUnavailable
	}
	return pgstore.New(unwrapPGDBTX(q.db)).BindDomainDNSCredential(ctx, arg)
}

// ListPlatformDNSCredentials lists masked platform DNS credentials.
func (q *Queries) ListPlatformDNSCredentials(ctx context.Context, tenantID int64) ([]PlatformDNSCredential, error) {
	if isSQLiteDBTX(q.db) {
		return nil, ErrPostgreSQLQueryUnavailable
	}
	return pgstore.New(unwrapPGDBTX(q.db)).ListPlatformDNSCredentials(ctx, tenantID)
}

// SavePlatformDNSCredential creates or updates a platform DNS credential.
func (q *Queries) SavePlatformDNSCredential(ctx context.Context, arg SavePlatformDNSCredentialParams) (int64, error) {
	if isSQLiteDBTX(q.db) {
		return 0, ErrPostgreSQLQueryUnavailable
	}
	return pgstore.New(unwrapPGDBTX(q.db)).SavePlatformDNSCredential(ctx, arg)
}

// DeletePlatformDNSCredential deletes a platform DNS credential.
func (q *Queries) DeletePlatformDNSCredential(ctx context.Context, arg DeletePlatformDNSCredentialParams) error {
	if isSQLiteDBTX(q.db) {
		return ErrPostgreSQLQueryUnavailable
	}
	return pgstore.New(unwrapPGDBTX(q.db)).DeletePlatformDNSCredential(ctx, arg)
}

// PlatformGetPlatformDNSCredential loads an encrypted platform DNS credential.
func (q *Queries) PlatformGetPlatformDNSCredential(ctx context.Context, tenantID, id int64) (PlatformDNSCredentialSecret, error) {
	if isSQLiteDBTX(q.db) {
		return PlatformDNSCredentialSecret{}, ErrPostgreSQLQueryUnavailable
	}
	return pgstore.New(unwrapPGDBTX(q.db)).PlatformGetPlatformDNSCredential(ctx, pgstore.PlatformGetPlatformDNSCredentialParams{
		TenantID: tenantID,
		ID:       id,
	})
}

// PlatformGetDNSDomainWorkflow loads domain workflow metadata for platform checks.
func (q *Queries) PlatformGetDNSDomainWorkflow(ctx context.Context, tenantID, domainID int64) (PlatformDNSDomainWorkflow, error) {
	if isSQLiteDBTX(q.db) {
		return PlatformDNSDomainWorkflow{}, ErrPostgreSQLQueryUnavailable
	}
	return pgstore.New(unwrapPGDBTX(q.db)).PlatformGetDNSDomainWorkflow(ctx, pgstore.PlatformGetDNSDomainWorkflowParams{
		TenantID: tenantID,
		ID:       domainID,
	})
}

// PlatformUpdateDomainDNSHealth persists live DNS health check results.
func (q *Queries) PlatformUpdateDomainDNSHealth(ctx context.Context, arg PlatformUpdateDomainDNSHealthParams) error {
	if isSQLiteDBTX(q.db) {
		return ErrPostgreSQLQueryUnavailable
	}
	return pgstore.New(unwrapPGDBTX(q.db)).PlatformUpdateDomainDNSHealth(ctx, arg)
}

// PlatformListReadyDomainsForHealthCheck lists ready domains due for DNS drift patrol.
func (q *Queries) PlatformListReadyDomainsForHealthCheck(ctx context.Context, limit int32) ([]pgstore.PlatformListReadyDomainsForHealthCheckRow, error) {
	if isSQLiteDBTX(q.db) {
		return nil, ErrPostgreSQLQueryUnavailable
	}
	return pgstore.New(unwrapPGDBTX(q.db)).PlatformListReadyDomainsForHealthCheck(ctx, limit)
}

var _ = pgtype.Int8{}
