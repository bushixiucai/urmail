package db

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bushixiucai/urmail/internal/db/isolation"
)

// ServiceName identifies one of the v2 stateful PostgreSQL service schemas.
type ServiceName string

// Supported v2 stateful PostgreSQL service names.
const (
	ServiceIdentity     ServiceName = "identity"
	ServiceProvisioning ServiceName = "provisioning"
	ServiceMailbox      ServiceName = "mailbox"
	ServiceMessaging    ServiceName = "messaging"
	ServiceAI           ServiceName = "ai"
	ServiceCompliance   ServiceName = "compliance"
	ServiceIntegration  ServiceName = "integration"
	ServiceOps          ServiceName = "ops"
)

// ErrUnsupportedService is returned when an unknown or empty ServiceName is used.
var ErrUnsupportedService = errors.New("db: unsupported service")

// ErrNilPool is returned when a database helper is called with a nil *Pool.
var ErrNilPool = errors.New("db: nil pool")

var serviceSpecs = map[ServiceName]struct {
	schema string
	role   string
}{
	ServiceIdentity:     {schema: "identity", role: "urmail_svc_identity"},
	ServiceProvisioning: {schema: "provisioning", role: "urmail_svc_provisioning"},
	ServiceMailbox:      {schema: "mailbox", role: "urmail_svc_mailbox"},
	ServiceMessaging:    {schema: "messaging", role: "urmail_svc_messaging"},
	ServiceAI:           {schema: "ai", role: "urmail_svc_ai"},
	ServiceCompliance:   {schema: "compliance", role: "urmail_svc_compliance"},
	ServiceIntegration:  {schema: "integration", role: "urmail_svc_integration"},
	ServiceOps:          {schema: "ops", role: "urmail_svc_ops"},
}

// ServiceSchema returns the PostgreSQL schema name for svc.
func ServiceSchema(svc ServiceName) (string, error) {
	spec, ok := serviceSpecs[svc]
	if !ok {
		return "", fmt.Errorf("%w: %q", ErrUnsupportedService, svc)
	}
	return spec.schema, nil
}

// ServiceRole returns the PostgreSQL role name for svc.
func ServiceRole(svc ServiceName) (string, error) {
	spec, ok := serviceSpecs[svc]
	if !ok {
		return "", fmt.Errorf("%w: %q", ErrUnsupportedService, svc)
	}
	return spec.role, nil
}

// NewServicePool creates a tenant-scoped connection pool pinned to svc's
// PostgreSQL role and search_path (<schema>,public).
func NewServicePool(ctx context.Context, connString string, svc ServiceName) (*Pool, error) {
	schema, err := ServiceSchema(svc)
	if err != nil {
		return nil, err
	}
	role, err := ServiceRole(svc)
	if err != nil {
		return nil, err
	}

	config, err := pgxpool.ParseConfig(connString)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}

	searchPath := schema + ",public"
	config.ConnConfig.RuntimeParams["role"] = role
	config.ConnConfig.RuntimeParams["search_path"] = searchPath
	config.ConnConfig.RuntimeParams["application_name"] = "urmail-" + string(svc)

	setRoleSQL := fmt.Sprintf("SET ROLE %s", pgx.Identifier{role}.Sanitize())
	setSearchPathSQL := fmt.Sprintf("SET search_path TO %s, public", pgx.Identifier{schema}.Sanitize())
	config.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
		if _, err := conn.Exec(ctx, setRoleSQL); err != nil {
			return fmt.Errorf("pin service role %s: %w", role, err)
		}
		if _, err := conn.Exec(ctx, setSearchPathSQL); err != nil {
			return fmt.Errorf("pin service search_path %s: %w", searchPath, err)
		}
		return nil
	}

	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return nil, fmt.Errorf("open service database pool (%s): %w", svc, err)
	}

	pooled := &Pool{Pool: pool, scope: isolation.ScopeTenant}
	if err := pooled.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping service database (%s): %w", svc, err)
	}
	return pooled, nil
}

// WithServiceTenantTx runs fn inside a tenant-scoped transaction on pool.
// It enforces SET LOCAL urmail.tenant_id (and urmail.user_id / urmail.mailbox_id
// when > 0) and commits on nil error or rolls back otherwise.
func WithServiceTenantTx(ctx context.Context, pool *Pool, tenantID, userID, mailboxID int64, fn func(pgx.Tx) error) error {
	if pool == nil || pool.Pool == nil {
		return ErrNilPool
	}
	if fn == nil {
		return errors.New("db: nil transaction callback")
	}
	if tenantID <= 0 {
		return ErrNoTenant
	}

	tx, err := pool.scopedTx(ctx, tenantID, userID, mailboxID)
	if err != nil {
		return err
	}
	defer func() {
		_ = tx.Rollback(ctx)
	}()

	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit service tenant transaction: %w", err)
	}
	return nil
}
