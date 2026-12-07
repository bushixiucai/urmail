// Package store provides PostgreSQL sqlc queries and compatibility aliases.
package store

type (
	// ACMESettings aliases sqlc AcmeSettings.
	ACMESettings = AcmeSettings
	// TLSCertificate aliases sqlc TlsCertificates.
	TLSCertificate = TlsCertificates
	// TLSCertificateListItem aliases sqlc ListTLSCertificatesRow.
	TLSCertificateListItem = ListTLSCertificatesRow
	// PlatformUpdateTLSCertificateParams aliases sqlc PlatformUpdateTLSCertificateStatusParams.
	PlatformUpdateTLSCertificateParams = PlatformUpdateTLSCertificateStatusParams
	// CaddySite aliases sqlc CaddySites.
	CaddySite = CaddySites
	// CaddySiteRoute aliases sqlc CaddySiteRoutes.
	CaddySiteRoute = CaddySiteRoutes
	// PlatformListCaddySiteRoutesBySiteRow aliases sqlc CaddySiteRoutes.
	PlatformListCaddySiteRoutesBySiteRow = CaddySiteRoutes
)
