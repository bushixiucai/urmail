package sso

import (
	"context"
	"encoding/xml"
	"fmt"
	"time"
)

const samlAssertionReplayTTL = 24 * time.Hour

// SAMLConfig holds decrypted configuration for a SAML 2.0 provider.
type SAMLConfig struct {
	SPEntityID           string `json:"sp_entity_id"`
	ACSURL               string `json:"acs_url"`
	IdPEntityID          string `json:"idp_entity_id"`       //nolint:revive // public API field name kept for compatibility
	IdPSSOURL            string `json:"idp_sso_url"`         //nolint:revive // public API field name kept for compatibility
	IdPCertificatePEM    string `json:"idp_certificate_pem"` //nolint:revive // public API field name kept for compatibility
	WantAssertionsSigned bool   `json:"want_assertions_signed"`
}

// SAMLAssertion represents a verified SAML 2.0 assertion extracted from a SAMLResponse.
type SAMLAssertion struct {
	AssertionID  string
	Issuer       string
	Audience     string
	Subject      string
	Email        string
	DisplayName  string
	NotBefore    time.Time
	NotOnOrAfter time.Time
	// TenantID, when non-zero, must match the authenticating tenant.
	TenantID int64
}

// SAMLAssertionVerifier validates signatures and extracts assertion fields from a SAMLResponse.
type SAMLAssertionVerifier interface {
	VerifyResponse(ctx context.Context, cfg SAMLConfig, samlResponseB64 string) (*SAMLAssertion, error)
}

type samlEntityDescriptor struct {
	XMLName         xml.Name            `xml:"urn:oasis:names:tc:SAML:2.0:metadata EntityDescriptor"`
	EntityID        string              `xml:"entityID,attr"`
	SPSSODescriptor samlSPSSODescriptor `xml:"SPSSODescriptor"`
}

type samlSPSSODescriptor struct {
	AuthnRequestsSigned        bool                     `xml:"AuthnRequestsSigned,attr"`
	WantAssertionsSigned       bool                     `xml:"WantAssertionsSigned,attr"`
	ProtocolSupportEnumeration string                   `xml:"protocolSupportEnumeration,attr"`
	NameIDFormat               string                   `xml:"NameIDFormat"`
	AssertionConsumerService   samlAssertionConsumerSvc `xml:"AssertionConsumerService"`
}

type samlAssertionConsumerSvc struct {
	Binding   string `xml:"Binding,attr"`
	Location  string `xml:"Location,attr"`
	Index     int    `xml:"index,attr"`
	IsDefault bool   `xml:"isDefault,attr"`
}

// GenerateSPMetadata produces a valid SAML 2.0 EntityDescriptor XML document for the tenant's provider.
func (s *Service) GenerateSPMetadata(ctx context.Context, tenantID, providerID int64) ([]byte, error) {
	p, err := s.requireProvider(ctx, tenantID, providerID, ProtocolSAML, false)
	if err != nil {
		return nil, err
	}

	var cfg SAMLConfig
	if err := s.decryptConfig(p, &cfg); err != nil {
		return nil, err
	}
	if cfg.SPEntityID == "" || cfg.ACSURL == "" {
		return nil, fmt.Errorf("%w: sp_entity_id and acs_url are required", ErrInvalidInput)
	}

	doc := samlEntityDescriptor{
		EntityID: cfg.SPEntityID,
		SPSSODescriptor: samlSPSSODescriptor{
			AuthnRequestsSigned:        false,
			WantAssertionsSigned:       cfg.WantAssertionsSigned,
			ProtocolSupportEnumeration: "urn:oasis:names:tc:SAML:2.0:protocol",
			NameIDFormat:               "urn:oasis:names:tc:SAML:1.1:nameid-format:emailAddress",
			AssertionConsumerService: samlAssertionConsumerSvc{
				Binding:   "urn:oasis:names:tc:SAML:2.0:bindings:HTTP-POST",
				Location:  cfg.ACSURL,
				Index:     0,
				IsDefault: true,
			},
		},
	}

	out, err := xml.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	return append([]byte(xml.Header), out...), nil
}

// ValidateSAMLResponse verifies a SAML 2.0 response, enforces assertion ID anti-replay,
// checks audience, validity window, and tenant isolation, and binds the subject to the tenant.
func (s *Service) ValidateSAMLResponse(ctx context.Context, tenantID, providerID int64, samlResponseB64 string) (*LoginResult, error) {
	if s.samlVerifier == nil {
		return nil, fmt.Errorf("%w: saml verifier", ErrNilDependency)
	}
	if samlResponseB64 == "" {
		return nil, fmt.Errorf("%w: saml response is required", ErrInvalidInput)
	}

	p, err := s.requireProvider(ctx, tenantID, providerID, ProtocolSAML, true)
	if err != nil {
		return nil, err
	}

	var cfg SAMLConfig
	if err := s.decryptConfig(p, &cfg); err != nil {
		return nil, err
	}

	assertion, err := s.samlVerifier.VerifyResponse(ctx, cfg, samlResponseB64)
	if err != nil {
		return nil, err
	}
	if assertion == nil || assertion.AssertionID == "" || assertion.Subject == "" {
		return nil, ErrInvalidSAMLResponse
	}
	if assertion.TenantID != 0 && assertion.TenantID != tenantID {
		return nil, ErrTenantMismatch
	}
	if cfg.SPEntityID != "" && assertion.Audience != cfg.SPEntityID {
		return nil, ErrSAMLAudienceMismatch
	}

	now := s.now().UTC()
	if !assertion.NotBefore.IsZero() && now.Before(assertion.NotBefore) {
		return nil, ErrSAMLAssertionExpired
	}
	if !assertion.NotOnOrAfter.IsZero() && !now.Before(assertion.NotOnOrAfter) {
		return nil, ErrSAMLAssertionExpired
	}

	if err := s.recordSAMLAssertionID(tenantID, providerID, assertion.AssertionID, assertion.NotOnOrAfter); err != nil {
		return nil, err
	}

	return s.resolveOrBindIdentity(ctx, tenantID, providerID, assertion.Subject, assertion.Email, assertion.DisplayName)
}

func (s *Service) recordSAMLAssertionID(tenantID, providerID int64, assertionID string, notOnOrAfter time.Time) error {
	now := s.now().UTC()
	expiry := notOnOrAfter
	if expiry.IsZero() {
		expiry = now.Add(samlAssertionReplayTTL)
	}
	key := fmt.Sprintf("%d:%d:%s", tenantID, providerID, assertionID)

	s.mu.Lock()
	defer s.mu.Unlock()

	for k, exp := range s.seenSAMLAssertions {
		if now.After(exp) {
			delete(s.seenSAMLAssertions, k)
		}
	}
	if _, exists := s.seenSAMLAssertions[key]; exists {
		return ErrSAMLAssertionReplayed
	}
	s.seenSAMLAssertions[key] = expiry
	return nil
}
