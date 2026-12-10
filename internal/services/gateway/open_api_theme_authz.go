package gateway

import (
	"github.com/bushixiucai/urmail/internal/platform/principal"
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
)

// themeAssignAllowed reports whether the principal may assign a theme at the
// given scope. Principals that are not domain-restricted (super admins, and admins
// whose domain scope is "all" or unset; see isSelectedDomainAdmin, the single
// definition shared with every domain-scoped handler) may assign at platform scope
// or for any domain. Every other principal (selected-domain admins and any unknown
// scope value) is default-denied except for domains in its allow-list.
func themeAssignAllowed(p principal.Principal, scope string, domainID *int64) bool {
	if !isSelectedDomainAdmin(p) {
		return true
	}
	if scope != theme.ScopeDomain || domainID == nil {
		return false
	}
	for _, id := range p.AllowedDomainIDs {
		if id == *domainID {
			return true
		}
	}
	return false
}
