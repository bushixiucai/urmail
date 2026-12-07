package store

type (
	// DomainWorkflowFields aliases sqlc ListDomainsWorkflowFieldsRow.
	DomainWorkflowFields = ListDomainsWorkflowFieldsRow
	// DomainWorkflowDetail aliases sqlc GetDomainWorkflowFieldsRow.
	DomainWorkflowDetail = GetDomainWorkflowFieldsRow
	// PlatformDNSCredential aliases sqlc ListPlatformDNSCredentialsRow.
	PlatformDNSCredential = ListPlatformDNSCredentialsRow
	// PlatformDNSCredentialSecret aliases sqlc PlatformDnsCredentials.
	PlatformDNSCredentialSecret = PlatformDnsCredentials
	// PlatformDNSDomainWorkflow aliases sqlc PlatformGetDNSDomainWorkflowRow.
	PlatformDNSDomainWorkflow = PlatformGetDNSDomainWorkflowRow
)
