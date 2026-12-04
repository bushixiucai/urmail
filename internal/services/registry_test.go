package services_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"go.uber.org/zap"

	"github.com/bushixiucai/urmail/internal/platform/principal"
	"github.com/bushixiucai/urmail/internal/platform/problem"
	"github.com/bushixiucai/urmail/internal/services"
	"github.com/bushixiucai/urmail/internal/services/gateway"
)

func TestRegistryAllServices(t *testing.T) {
	expected := []string{
		"gateway",
		"identity",
		"provisioning",
		"mailbox",
		"messaging",
		"ai",
		"compliance",
		"integration",
		"ops",
	}

	got := services.Names()
	if len(got) != len(expected) {
		t.Fatalf("Names() len = %d, want %d", len(got), len(expected))
	}
	for i, name := range expected {
		if got[i] != name {
			t.Fatalf("Names()[%d] = %q, want %q", i, got[i], name)
		}
		if _, ok := services.Lookup(name); !ok {
			t.Fatalf("Lookup(%q) = false, want true", name)
		}

		svc, err := services.New(name, services.Config{
			ServiceName: name,
			ListenAddr:  "127.0.0.1:0",
			Logger:      zap.NewNop(),
		})
		if err != nil {
			t.Fatalf("New(%q) error = %v", name, err)
		}
		if svc.Name() != name {
			t.Fatalf("svc.Name() = %q, want %q", svc.Name(), name)
		}
		if err := svc.Health(context.Background()); err != nil {
			t.Fatalf("svc.Health() error = %v", err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() {
			done <- svc.Run(ctx)
		}()
		time.Sleep(25 * time.Millisecond)
		cancel()

		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("%s Run() error = %v", name, err)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s Run() did not exit on context cancel", name)
		}
	}
}

func TestRegistryUnknownService(t *testing.T) {
	_, err := services.New("nonexistent", services.Config{})
	if !errors.Is(err, services.ErrUnknownService) {
		t.Fatalf("New(nonexistent) error = %v, want ErrUnknownService", err)
	}
}

func TestGatewayRoutes(t *testing.T) {
	const secret = "test-principal-secret"
	svc, err := services.New("gateway", services.Config{
		PrincipalSecret: secret,
		Logger:          zap.NewNop(),
	})
	if err != nil {
		t.Fatalf("New(gateway) error = %v", err)
	}
	gw, ok := svc.(*gateway.Service)
	if !ok {
		t.Fatalf("expected *gateway.Service, got %T", svc)
	}
	router := gw.Router()

	for _, path := range []string{"/healthz", "/readyz", "/api/open/v1/meta"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200 (body: %s)", path, rec.Code, rec.Body.String())
		}
	}

	signer, err := principal.NewHMACSigner("v1", []byte(secret))
	if err != nil {
		t.Fatalf("NewHMACSigner error = %v", err)
	}
	tok, err := signer.Sign(principal.Principal{
		TenantID: 42,
		UserID:   7,
		AuthType: principal.AuthTypeAPIKey,
	})
	if err != nil {
		t.Fatalf("Sign error = %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/open/v1/meta", nil)
	req.Header.Set("X-UrMail-Principal", tok)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/open/v1/meta with principal status = %d, want 200", rec.Code)
	}
	var meta map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &meta); err != nil {
		t.Fatalf("unmarshal meta: %v", err)
	}
	if meta["tenant_id"] != float64(42) {
		t.Fatalf("meta[tenant_id] = %v, want 42", meta["tenant_id"])
	}

	badReq := httptest.NewRequest(http.MethodGet, "/api/open/v1/meta", nil)
	badReq.Header.Set("X-UrMail-Principal", "invalid.token.here")
	badRec := httptest.NewRecorder()
	router.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /api/open/v1/meta with invalid principal status = %d, want 401", badRec.Code)
	}
	if ct := badRec.Header().Get("Content-Type"); ct != problem.ContentType {
		t.Fatalf("Content-Type = %q, want %q", ct, problem.ContentType)
	}

	notFoundReq := httptest.NewRequest(http.MethodGet, "/unknown", nil)
	notFoundRec := httptest.NewRecorder()
	router.ServeHTTP(notFoundRec, notFoundReq)
	if notFoundRec.Code != http.StatusNotFound {
		t.Fatalf("GET /unknown status = %d, want 404", notFoundRec.Code)
	}
}
