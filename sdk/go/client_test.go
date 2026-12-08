package urmail

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestClientBearerAuthModes(t *testing.T) {
	tokens := []string{
		"urk_live_123456",
		"urp_personal_abcdef",
		"eyJhbGciOiJSUzI1NiJ9.oauth.token",
	}

	for _, tok := range tokens {
		var gotAuth string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAuth = r.Header.Get("Authorization")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"service":"urmail-open-api","version":"v1"}`))
		}))

		client, err := NewClient(srv.URL+"/api/open/v1", tok)
		if err != nil {
			srv.Close()
			t.Fatalf("NewClient: %v", err)
		}

		var meta map[string]string
		if err := client.Get(context.Background(), "/meta", &meta); err != nil {
			srv.Close()
			t.Fatalf("Get /meta: %v", err)
		}
		srv.Close()

		want := "Bearer " + tok
		if gotAuth != want {
			t.Fatalf("Authorization = %q, want %q", gotAuth, want)
		}
		if meta["version"] != "v1" {
			t.Fatalf("unexpected meta: %+v", meta)
		}
	}
}

func TestClientIdempotencyKeyAndIfMatch(t *testing.T) {
	var gotIdemKey, gotIfMatch string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotIdemKey = r.Header.Get("Idempotency-Key")
		gotIfMatch = r.Header.Get("If-Match")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":42,"name":"acme"}`))
	}))
	defer srv.Close()

	client, err := NewClient(srv.URL+"/api/open/v1", "urk_test")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	var out struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	err = client.Post(
		context.Background(),
		"/tenants",
		map[string]string{"name": "acme"},
		&out,
		WithIdempotencyKey("idem-001"),
		WithIfMatch(`"tenant:42:1"`),
	)
	if err != nil {
		t.Fatalf("Post: %v", err)
	}
	if gotIdemKey != "idem-001" {
		t.Fatalf("Idempotency-Key = %q, want idem-001", gotIdemKey)
	}
	if gotIfMatch != `"tenant:42:1"` {
		t.Fatalf("If-Match = %q, want %q", gotIfMatch, `"tenant:42:1"`)
	}
	if out.ID != 42 {
		t.Fatalf("unexpected out: %+v", out)
	}
}

func TestClientProblemErrorDecoding(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(ProblemError{
			Type:      "https://example.com/errors/forbidden",
			Title:     "Forbidden",
			Status:    http.StatusForbidden,
			Detail:    "platform role required",
			Code:      "FORBIDDEN",
			I18nKey:   "errors.forbidden",
			RequestID: "req-xyz-123",
		})
	}))
	defer srv.Close()

	client, err := NewClient(srv.URL+"/api/open/v1", "urp_user")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	err = client.Get(context.Background(), "/ops/health", nil)
	if err == nil {
		t.Fatal("expected error, got nil")
	}

	var prob *ProblemError
	if !errors.As(err, &prob) {
		t.Fatalf("expected *ProblemError, got %T: %v", err, err)
	}
	if prob.Status != http.StatusForbidden || prob.Code != "FORBIDDEN" || prob.RequestID != "req-xyz-123" || prob.I18nKey != "errors.forbidden" {
		t.Fatalf("unexpected ProblemError: %+v", prob)
	}
}

func TestClientCursorPaginationHelper(t *testing.T) {
	type item struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cursor := r.URL.Query().Get("cursor")
		w.Header().Set("Content-Type", "application/json")
		switch cursor {
		case "":
			_, _ = w.Write([]byte(`{"items":[{"id":1,"name":"a"},{"id":2,"name":"b"}],"page_info":{"next_cursor":"c2","has_more":true}}`))
		case "c2":
			_, _ = w.Write([]byte(`{"items":[{"id":3,"name":"c"}],"page_info":{"has_more":false}}`))
		default:
			t.Fatalf("unexpected cursor %q", cursor)
		}
	}))
	defer srv.Close()

	client, err := NewClient(srv.URL+"/api/open/v1", "urk_admin")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	items, err := ListAll(context.Background(), 2, func(ctx context.Context, params PageParams) (Page[item], error) {
		var page Page[item]
		err := client.Get(ctx, "/tenants", &page, WithQuery(params.EncodeQuery()))
		return page, err
	})
	if err != nil {
		t.Fatalf("ListAll: %v", err)
	}
	if len(items) != 3 || items[0].ID != 1 || items[1].ID != 2 || items[2].ID != 3 {
		t.Fatalf("unexpected paginated items: %+v", items)
	}
}
