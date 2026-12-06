package store

import (
	"context"

	"github.com/jackc/pgx/v5/pgtype"

	pgstore "github.com/bushixiucai/urmail/internal/store/generated/postgres"
)

// ACMESettings aliases the generated PostgreSQL ACME settings row type.
type (
	ACMESettings                         = pgstore.AcmeSettings
	UpsertACMESettingsParams             = pgstore.UpsertACMESettingsParams
	TLSCertificate                       = pgstore.TlsCertificates
	TLSCertificateListItem               = pgstore.ListTLSCertificatesRow
	UpsertTLSCertificateParams           = pgstore.UpsertTLSCertificateParams
	UpsertTLSCertificateRow              = pgstore.UpsertTLSCertificateRow
	UpdateTLSCertificateStatusParams     = pgstore.UpdateTLSCertificateStatusParams
	PlatformUpdateTLSCertificateParams   = pgstore.PlatformUpdateTLSCertificateStatusParams
	CaddySite                            = pgstore.CaddySites
	CaddySiteRoute                       = pgstore.CaddySiteRoutes
	CreateCaddySiteParams                = pgstore.CreateCaddySiteParams
	UpdateCaddySiteParams                = pgstore.UpdateCaddySiteParams
	UpdateCaddySiteDNSHealthParams       = pgstore.UpdateCaddySiteDNSHealthParams
	InsertCaddySiteRouteParams           = pgstore.InsertCaddySiteRouteParams
	PlatformListEnabledCaddySitesRow     = pgstore.PlatformListEnabledCaddySitesRow
	PlatformListCaddySiteRoutesBySiteRow = pgstore.CaddySiteRoutes
)

func (q *Queries) GetACMESettings(ctx context.Context, tenantID int64) (ACMESettings, error) {
	if isSQLiteDBTX(q.db) {
		return ACMESettings{}, ErrPostgreSQLQueryUnavailable
	}
	return pgstore.New(unwrapPGDBTX(q.db)).GetACMESettings(ctx, tenantID)
}

func (q *Queries) UpsertACMESettings(ctx context.Context, arg UpsertACMESettingsParams) (ACMESettings, error) {
	if isSQLiteDBTX(q.db) {
		return ACMESettings{}, ErrPostgreSQLQueryUnavailable
	}
	return pgstore.New(unwrapPGDBTX(q.db)).UpsertACMESettings(ctx, arg)
}

func (q *Queries) PlatformGetACMESettings(ctx context.Context, tenantID int64) (ACMESettings, error) {
	if isSQLiteDBTX(q.db) {
		return ACMESettings{}, ErrPostgreSQLQueryUnavailable
	}
	return pgstore.New(unwrapPGDBTX(q.db)).PlatformGetACMESettings(ctx, tenantID)
}

func (q *Queries) ListTLSCertificates(ctx context.Context, tenantID int64) ([]TLSCertificateListItem, error) {
	if isSQLiteDBTX(q.db) {
		return nil, ErrPostgreSQLQueryUnavailable
	}
	return pgstore.New(unwrapPGDBTX(q.db)).ListTLSCertificates(ctx, tenantID)
}

func (q *Queries) GetTLSCertificate(ctx context.Context, tenantID, id int64) (TLSCertificate, error) {
	if isSQLiteDBTX(q.db) {
		return TLSCertificate{}, ErrPostgreSQLQueryUnavailable
	}
	return pgstore.New(unwrapPGDBTX(q.db)).GetTLSCertificate(ctx, pgstore.GetTLSCertificateParams{
		TenantID: tenantID,
		ID:       id,
	})
}

func (q *Queries) UpsertTLSCertificate(ctx context.Context, arg UpsertTLSCertificateParams) (UpsertTLSCertificateRow, error) {
	if isSQLiteDBTX(q.db) {
		return UpsertTLSCertificateRow{}, ErrPostgreSQLQueryUnavailable
	}
	return pgstore.New(unwrapPGDBTX(q.db)).UpsertTLSCertificate(ctx, arg)
}

func (q *Queries) UpdateTLSCertificateStatus(ctx context.Context, arg UpdateTLSCertificateStatusParams) error {
	if isSQLiteDBTX(q.db) {
		return ErrPostgreSQLQueryUnavailable
	}
	return pgstore.New(unwrapPGDBTX(q.db)).UpdateTLSCertificateStatus(ctx, arg)
}

func (q *Queries) DeleteTLSCertificate(ctx context.Context, tenantID, id int64) error {
	if isSQLiteDBTX(q.db) {
		return ErrPostgreSQLQueryUnavailable
	}
	return pgstore.New(unwrapPGDBTX(q.db)).DeleteTLSCertificate(ctx, pgstore.DeleteTLSCertificateParams{
		TenantID: tenantID,
		ID:       id,
	})
}

func (q *Queries) CountCaddySitesUsingCertificate(ctx context.Context, tenantID, certID int64) (int64, error) {
	if isSQLiteDBTX(q.db) {
		return 0, ErrPostgreSQLQueryUnavailable
	}
	return pgstore.New(unwrapPGDBTX(q.db)).CountCaddySitesUsingCertificate(ctx, pgstore.CountCaddySitesUsingCertificateParams{
		TenantID:      tenantID,
		CertificateID: pgtype.Int8{Int64: certID, Valid: true},
	})
}

func (q *Queries) PlatformListRenewableTLSCertificates(ctx context.Context) ([]TLSCertificate, error) {
	if isSQLiteDBTX(q.db) {
		return nil, ErrPostgreSQLQueryUnavailable
	}
	return pgstore.New(unwrapPGDBTX(q.db)).PlatformListRenewableTLSCertificates(ctx)
}

func (q *Queries) PlatformGetTLSCertificate(ctx context.Context, id int64) (TLSCertificate, error) {
	if isSQLiteDBTX(q.db) {
		return TLSCertificate{}, ErrPostgreSQLQueryUnavailable
	}
	return pgstore.New(unwrapPGDBTX(q.db)).PlatformGetTLSCertificate(ctx, id)
}

func (q *Queries) PlatformUpdateTLSCertificateStatus(ctx context.Context, arg PlatformUpdateTLSCertificateParams) error {
	if isSQLiteDBTX(q.db) {
		return ErrPostgreSQLQueryUnavailable
	}
	return pgstore.New(unwrapPGDBTX(q.db)).PlatformUpdateTLSCertificateStatus(ctx, arg)
}

func (q *Queries) ListCaddySites(ctx context.Context, tenantID int64) ([]CaddySite, error) {
	if isSQLiteDBTX(q.db) {
		return nil, ErrPostgreSQLQueryUnavailable
	}
	return pgstore.New(unwrapPGDBTX(q.db)).ListCaddySites(ctx, tenantID)
}

func (q *Queries) GetCaddySite(ctx context.Context, tenantID, id int64) (CaddySite, error) {
	if isSQLiteDBTX(q.db) {
		return CaddySite{}, ErrPostgreSQLQueryUnavailable
	}
	return pgstore.New(unwrapPGDBTX(q.db)).GetCaddySite(ctx, pgstore.GetCaddySiteParams{
		TenantID: tenantID,
		ID:       id,
	})
}

func (q *Queries) CreateCaddySite(ctx context.Context, arg CreateCaddySiteParams) (CaddySite, error) {
	if isSQLiteDBTX(q.db) {
		return CaddySite{}, ErrPostgreSQLQueryUnavailable
	}
	return pgstore.New(unwrapPGDBTX(q.db)).CreateCaddySite(ctx, arg)
}

func (q *Queries) UpdateCaddySite(ctx context.Context, arg UpdateCaddySiteParams) (CaddySite, error) {
	if isSQLiteDBTX(q.db) {
		return CaddySite{}, ErrPostgreSQLQueryUnavailable
	}
	return pgstore.New(unwrapPGDBTX(q.db)).UpdateCaddySite(ctx, arg)
}

func (q *Queries) UpdateCaddySiteDNSHealth(ctx context.Context, arg UpdateCaddySiteDNSHealthParams) error {
	if isSQLiteDBTX(q.db) {
		return ErrPostgreSQLQueryUnavailable
	}
	return pgstore.New(unwrapPGDBTX(q.db)).UpdateCaddySiteDNSHealth(ctx, arg)
}

func (q *Queries) ToggleCaddySiteEnabled(ctx context.Context, tenantID, siteID int64, enabled bool, actorID *int64) (CaddySite, error) {
	if isSQLiteDBTX(q.db) {
		return CaddySite{}, ErrPostgreSQLQueryUnavailable
	}
	var aid pgtype.Int8
	if actorID != nil && *actorID > 0 {
		aid = pgtype.Int8{Int64: *actorID, Valid: true}
	}
	return pgstore.New(unwrapPGDBTX(q.db)).ToggleCaddySiteEnabled(ctx, pgstore.ToggleCaddySiteEnabledParams{
		TenantID:  tenantID,
		ID:        siteID,
		Enabled:   enabled,
		UpdatedBy: aid,
	})
}

func (q *Queries) BindCaddySiteCertificate(ctx context.Context, tenantID, siteID int64, tlsMode string, certID *int64, actorID *int64) (CaddySite, error) {
	if isSQLiteDBTX(q.db) {
		return CaddySite{}, ErrPostgreSQLQueryUnavailable
	}
	var cid, aid pgtype.Int8
	if certID != nil && *certID > 0 {
		cid = pgtype.Int8{Int64: *certID, Valid: true}
	}
	if actorID != nil && *actorID > 0 {
		aid = pgtype.Int8{Int64: *actorID, Valid: true}
	}
	return pgstore.New(unwrapPGDBTX(q.db)).BindCaddySiteCertificate(ctx, pgstore.BindCaddySiteCertificateParams{
		TenantID:      tenantID,
		ID:            siteID,
		TlsMode:       tlsMode,
		CertificateID: cid,
		UpdatedBy:     aid,
	})
}

func (q *Queries) DeleteCaddySite(ctx context.Context, tenantID, id int64) error {
	if isSQLiteDBTX(q.db) {
		return ErrPostgreSQLQueryUnavailable
	}
	return pgstore.New(unwrapPGDBTX(q.db)).DeleteCaddySite(ctx, pgstore.DeleteCaddySiteParams{
		TenantID: tenantID,
		ID:       id,
	})
}

func (q *Queries) ListCaddySiteRoutes(ctx context.Context, tenantID, siteID int64) ([]CaddySiteRoute, error) {
	if isSQLiteDBTX(q.db) {
		return nil, ErrPostgreSQLQueryUnavailable
	}
	return pgstore.New(unwrapPGDBTX(q.db)).ListCaddySiteRoutes(ctx, pgstore.ListCaddySiteRoutesParams{
		TenantID: tenantID,
		SiteID:   siteID,
	})
}

func (q *Queries) DeleteCaddySiteRoutes(ctx context.Context, tenantID, siteID int64) error {
	if isSQLiteDBTX(q.db) {
		return ErrPostgreSQLQueryUnavailable
	}
	return pgstore.New(unwrapPGDBTX(q.db)).DeleteCaddySiteRoutes(ctx, pgstore.DeleteCaddySiteRoutesParams{
		TenantID: tenantID,
		SiteID:   siteID,
	})
}

func (q *Queries) InsertCaddySiteRoute(ctx context.Context, arg InsertCaddySiteRouteParams) (CaddySiteRoute, error) {
	if isSQLiteDBTX(q.db) {
		return CaddySiteRoute{}, ErrPostgreSQLQueryUnavailable
	}
	return pgstore.New(unwrapPGDBTX(q.db)).InsertCaddySiteRoute(ctx, arg)
}

func (q *Queries) PlatformListEnabledCaddySites(ctx context.Context) ([]PlatformListEnabledCaddySitesRow, error) {
	if isSQLiteDBTX(q.db) {
		return nil, ErrPostgreSQLQueryUnavailable
	}
	return pgstore.New(unwrapPGDBTX(q.db)).PlatformListEnabledCaddySites(ctx)
}

func (q *Queries) PlatformListCaddySiteRoutesBySite(ctx context.Context, siteID int64) ([]PlatformListCaddySiteRoutesBySiteRow, error) {
	if isSQLiteDBTX(q.db) {
		return nil, ErrPostgreSQLQueryUnavailable
	}
	return pgstore.New(unwrapPGDBTX(q.db)).PlatformListCaddySiteRoutesBySite(ctx, siteID)
}
