package store

// Compatibility type aliases for PostgreSQL sqlc structs.
type (
	ACMESettings                         = AcmeSettings
	TLSCertificate                       = TlsCertificates
	TLSCertificateListItem               = ListTLSCertificatesRow
	PlatformUpdateTLSCertificateParams   = PlatformUpdateTLSCertificateStatusParams
	CaddySite                            = CaddySites
	CaddySiteRoute                       = CaddySiteRoutes
	PlatformListCaddySiteRoutesBySiteRow = CaddySiteRoutes
)
