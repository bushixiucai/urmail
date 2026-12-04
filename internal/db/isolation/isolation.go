// Package isolation defines the Scope enum and context carrier used to
// distinguish tenant-scoped, platform-scoped, system, and pre-auth DB calls.
package isolation

import (
	"context"
	"errors"
)

// Scope identifies the authorization boundary required by a database operation.
type Scope string

// Scope constants identify the trusted context a call runs under.
const (
	ScopeTenant   Scope = "tenant"
	ScopePlatform Scope = "platform"
	ScopeSystem   Scope = "system"
	ScopePreAuth  Scope = "pre-auth"
)

var (
	// ErrMissingScope is returned when a method executes without a matching scope.
	ErrMissingScope = errors.New("db isolation: missing or mismatched scope context")

	// ErrMissingTenantScope is returned when a tenant-scoped operation executes
	// without a valid positive TenantID in ScopeTenant context.
	ErrMissingTenantScope = errors.New("db isolation: missing or invalid tenant scope")

	// ErrCrossTenantAccess is returned when a tenant-scoped operation receives a
	// TenantID parameter that differs from the authenticated context TenantID.
	ErrCrossTenantAccess = errors.New("db isolation: cross-tenant access denied")

	// ErrPlatformScopeRequired is returned when a platform-scoped operation is
	// invoked outside ScopePlatform.
	ErrPlatformScopeRequired = errors.New("db isolation: platform scope required")

	// ErrSystemScopeRequired is returned when a system-scoped operation is
	// invoked outside ScopeSystem.
	ErrSystemScopeRequired = errors.New("db isolation: system scope required")

	// ErrPreAuthScopeRequired is returned when a pre-auth-scoped operation is
	// invoked outside ScopePreAuth.
	ErrPreAuthScopeRequired = errors.New("db isolation: pre-auth scope required")
)

type scopeContextKey struct{}

// ScopeContext carries the caller's validated database execution boundary.
type ScopeContext struct {
	Scope    Scope
	TenantID int64
	ActorID  int64
}

// WithScope attaches a ScopeContext to ctx.
func WithScope(ctx context.Context, sc ScopeContext) context.Context {
	return context.WithValue(ctx, scopeContextKey{}, sc)
}

// ScopeFromContext extracts the ScopeContext from ctx if present.
func ScopeFromContext(ctx context.Context) (ScopeContext, bool) {
	if ctx == nil {
		return ScopeContext{}, false
	}
	sc, ok := ctx.Value(scopeContextKey{}).(ScopeContext)
	return sc, ok
}
