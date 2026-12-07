package store

// Compatibility type aliases for PostgreSQL sqlc structs.
type (
	DomainWorkflowFields        = ListDomainsWorkflowFieldsRow
	DomainWorkflowDetail        = GetDomainWorkflowFieldsRow
	PlatformDNSCredential       = ListPlatformDNSCredentialsRow
	PlatformDNSCredentialSecret = PlatformDnsCredentials
	PlatformDNSDomainWorkflow   = PlatformGetDNSDomainWorkflowRow
)
