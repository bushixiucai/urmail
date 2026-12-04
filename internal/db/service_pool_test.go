package db

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestServiceSchemaAndRole(t *testing.T) {
	tests := []struct {
		svc    ServiceName
		schema string
		role   string
	}{
		{ServiceIdentity, "identity", "urmail_svc_identity"},
		{ServiceProvisioning, "provisioning", "urmail_svc_provisioning"},
		{ServiceMailbox, "mailbox", "urmail_svc_mailbox"},
		{ServiceMessaging, "messaging", "urmail_svc_messaging"},
		{ServiceAI, "ai", "urmail_svc_ai"},
		{ServiceCompliance, "compliance", "urmail_svc_compliance"},
		{ServiceIntegration, "integration", "urmail_svc_integration"},
		{ServiceOps, "ops", "urmail_svc_ops"},
	}

	for _, tc := range tests {
		schema, err := ServiceSchema(tc.svc)
		if err != nil {
			t.Fatalf("ServiceSchema(%q) unexpected error: %v", tc.svc, err)
		}
		if schema != tc.schema {
			t.Fatalf("ServiceSchema(%q) = %q, want %q", tc.svc, schema, tc.schema)
		}

		role, err := ServiceRole(tc.svc)
		if err != nil {
			t.Fatalf("ServiceRole(%q) unexpected error: %v", tc.svc, err)
		}
		if role != tc.role {
			t.Fatalf("ServiceRole(%q) = %q, want %q", tc.svc, role, tc.role)
		}
	}
}

func TestServiceRejectsInvalidService(t *testing.T) {
	ctx := context.Background()
	for _, invalid := range []ServiceName{"", "mailserver", "unknown", "public", "IDENTITY"} {
		if _, err := ServiceSchema(invalid); !errors.Is(err, ErrUnsupportedService) {
			t.Fatalf("ServiceSchema(%q) error = %v, want ErrUnsupportedService", invalid, err)
		}
		if _, err := ServiceRole(invalid); !errors.Is(err, ErrUnsupportedService) {
			t.Fatalf("ServiceRole(%q) error = %v, want ErrUnsupportedService", invalid, err)
		}
		if _, err := NewServicePool(ctx, "postgres://localhost/urmail", invalid); !errors.Is(err, ErrUnsupportedService) {
			t.Fatalf("NewServicePool(%q) error = %v, want ErrUnsupportedService", invalid, err)
		}
	}
}

func TestWithServiceTenantTxValidation(t *testing.T) {
	ctx := context.Background()

	if err := WithServiceTenantTx(ctx, nil, 1, 0, 0, func(pgx.Tx) error { return nil }); !errors.Is(err, ErrNilPool) {
		t.Fatalf("nil pool error = %v, want ErrNilPool", err)
	}

	emptyWrapper := &Pool{}
	if err := WithServiceTenantTx(ctx, emptyWrapper, 1, 0, 0, func(pgx.Tx) error { return nil }); !errors.Is(err, ErrNilPool) {
		t.Fatalf("nil inner pgxpool error = %v, want ErrNilPool", err)
	}

	nonNilWrapper := &Pool{Pool: new(pgxpool.Pool)}
	for _, badTenant := range []int64{0, -1, -42} {
		if err := WithServiceTenantTx(ctx, nonNilWrapper, badTenant, 0, 0, func(pgx.Tx) error { return nil }); !errors.Is(err, ErrNoTenant) {
			t.Fatalf("WithServiceTenantTx(%d) error = %v, want ErrNoTenant", badTenant, err)
		}
	}
}
