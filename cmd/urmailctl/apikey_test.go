package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestRunAPIKeyValidation(t *testing.T) {
	t.Setenv("URMAIL_DATABASE_URL", "")
	t.Setenv("URMAIL_DATABASE_URL_PLATFORM", "")
	t.Setenv("URMAIL_API_KEY_PEPPER", "")
	t.Setenv("URMAIL_PRINCIPAL_SECRET", "")

	var buf bytes.Buffer
	if err := runAPIKeyWithWriter(context.Background(), nil, &buf); err == nil {
		t.Fatal("expected usage error when no subcommand is given")
	}

	if err := runAPIKeyWithWriter(context.Background(), []string{"unknown"}, &buf); err == nil || !strings.Contains(err.Error(), "unknown apikey subcommand") {
		t.Fatalf("expected unknown subcommand error, got %v", err)
	}

	if err := runAPIKeyWithWriter(context.Background(), []string{"create", "--name", "test"}, &buf); err == nil || !strings.Contains(err.Error(), "URMAIL_DATABASE_URL") {
		t.Fatalf("expected missing database url error, got %v", err)
	}

	t.Setenv("URMAIL_DATABASE_URL", "postgres://urmail:urmail@127.0.0.1:5432/urmail?sslmode=disable")
	if err := runAPIKeyWithWriter(context.Background(), []string{"create", "--name", "test"}, &buf); err == nil || !strings.Contains(err.Error(), "URMAIL_API_KEY_PEPPER") {
		t.Fatalf("expected missing pepper error, got %v", err)
	}

	t.Setenv("URMAIL_API_KEY_PEPPER", "pepper-secret")
	if err := runAPIKeyWithWriter(context.Background(), []string{"create", "--name", "test", "--ip-allowlist", "not-a-cidr"}, &buf); err == nil || !strings.Contains(err.Error(), "invalid CIDR") {
		t.Fatalf("expected invalid CIDR error, got %v", err)
	}

	if err := runAPIKeyWithWriter(context.Background(), []string{"create", "--name", "test", "--expires-at", "not-a-time"}, &buf); err == nil || !strings.Contains(err.Error(), "RFC3339") {
		t.Fatalf("expected invalid RFC3339 error, got %v", err)
	}

	if err := runAPIKeyWithWriter(context.Background(), []string{"revoke"}, &buf); err == nil || !strings.Contains(err.Error(), "usage:") {
		t.Fatalf("expected usage error for revoke without id, got %v", err)
	}

	t.Setenv("URMAIL_DATABASE_URL", "postgres://app@127.0.0.1:5432/urmail")
	t.Setenv("URMAIL_DATABASE_URL_PLATFORM", "postgres://platform@127.0.0.1:5432/urmail")
	gotURL, err := resolveAPIKeyDatabaseURL("")
	if err != nil || gotURL != "postgres://platform@127.0.0.1:5432/urmail" {
		t.Fatalf("expected platform DB URL precedence, got %q (err=%v)", gotURL, err)
	}
}
