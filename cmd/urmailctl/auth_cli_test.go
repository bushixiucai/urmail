package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cliauth "github.com/bushixiucai/urmail/internal/cli/auth"
)

type cliRoundTripFunc func(*http.Request) (*http.Response, error)

func (f cliRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func cliJSONResponse(status int, v any) *http.Response {
	b, _ := json.Marshal(v)
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(bytes.NewReader(b)),
	}
}

func TestAuthCLIValidation(t *testing.T) {
	t.Setenv("URMAIL_SERVER_URL", "")
	var out bytes.Buffer

	if err := runAuthWithIO(context.Background(), nil, &out, nil, nil); err == nil || !strings.Contains(err.Error(), "usage:") {
		t.Fatalf("expected usage error, got %v", err)
	}
	if err := runAuthWithIO(context.Background(), []string{"bogus"}, &out, nil, nil); err == nil || !strings.Contains(err.Error(), "unknown auth subcommand") {
		t.Fatalf("expected unknown subcommand error, got %v", err)
	}
	if err := runAuthWithIO(context.Background(), []string{"login"}, &out, nil, nil); err == nil || !strings.Contains(err.Error(), "server URL is required") {
		t.Fatalf("expected missing server URL error, got %v", err)
	}
	if err := runAuthWithIO(context.Background(), []string{"profile"}, &out, nil, nil); err == nil || !strings.Contains(err.Error(), "usage:") {
		t.Fatalf("expected profile usage error, got %v", err)
	}
	if err := runAuthWithIO(context.Background(), []string{"profile", "unknown"}, &out, nil, nil); err == nil || !strings.Contains(err.Error(), "unknown profile subcommand") {
		t.Fatalf("expected unknown profile subcommand error, got %v", err)
	}
}

func TestAuthCLITokenAndProfileLifecycle(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "profiles.json")
	store, err := cliauth.NewStore(storePath)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	ctx := context.Background()
	var out bytes.Buffer

	// Login with urk_ static token.
	if err := runAuthWithIO(ctx, []string{
		"login",
		"--server", "https://mail.example.com",
		"--profile", "admin-ci",
		"--token", "urk_live_secret_token_9999",
	}, &out, store, nil); err != nil {
		t.Fatalf("auth login urk: %v", err)
	}
	if strings.Contains(out.String(), "secret_token_9999") {
		t.Fatalf("login output leaked raw token: %s", out.String())
	}

	// Login with urp_ static token on second profile.
	out.Reset()
	if err := runAuthWithIO(ctx, []string{
		"login",
		"--server", "https://mail2.example.com",
		"--profile", "user-pat",
		"--token", "urp_live_pat_secret_8888",
	}, &out, store, nil); err != nil {
		t.Fatalf("auth login urp: %v", err)
	}

	// List profiles in table format and verify masking.
	out.Reset()
	if err := runAuthWithIO(ctx, []string{"profile", "list"}, &out, store, nil); err != nil {
		t.Fatalf("auth profile list: %v", err)
	}
	listOut := out.String()
	if !strings.Contains(listOut, "admin-ci") || !strings.Contains(listOut, "user-pat") {
		t.Fatalf("expected both profiles in list output:\n%s", listOut)
	}
	if strings.Contains(listOut, "secret_token_9999") || strings.Contains(listOut, "pat_secret_8888") {
		t.Fatalf("profile list leaked raw token:\n%s", listOut)
	}

	// Switch active profile to admin-ci.
	out.Reset()
	if err := runAuthWithIO(ctx, []string{"profile", "use", "admin-ci"}, &out, store, nil); err != nil {
		t.Fatalf("auth profile use: %v", err)
	}
	active, err := store.Load("")
	if err != nil || active.Name != "admin-ci" {
		t.Fatalf("expected admin-ci active, got %+v (err=%v)", active, err)
	}

	// Logout active profile (admin-ci).
	out.Reset()
	if err := runAuthWithIO(ctx, []string{"logout"}, &out, store, nil); err != nil {
		t.Fatalf("auth logout: %v", err)
	}
	if _, err := store.Load("admin-ci"); err == nil {
		t.Fatal("expected admin-ci to be deleted after logout")
	}

	// Delete remaining profile via profile delete.
	out.Reset()
	if err := runAuthWithIO(ctx, []string{"profile", "delete", "user-pat"}, &out, store, nil); err != nil {
		t.Fatalf("auth profile delete: %v", err)
	}
	remaining, err := store.List()
	if err != nil {
		t.Fatalf("store.List: %v", err)
	}
	if len(remaining) != 0 {
		t.Fatalf("expected 0 remaining profiles, got %d", len(remaining))
	}
}

func TestAuthCLIDeviceLoginJSON(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "profiles.json")
	store, err := cliauth.NewStore(storePath)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	polls := 0
	rt := cliRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/api/open/v1/oauth/device/code" {
			return cliJSONResponse(http.StatusOK, map[string]any{
				"device_code":      "dev-cli-1",
				"user_code":        "WXYZ-1234",
				"verification_uri": "https://mail.example.com/oauth/device",
				"expires_in":       300,
				"interval":         1,
			}), nil
		}
		polls++
		if polls == 1 {
			return cliJSONResponse(http.StatusBadRequest, map[string]any{
				"error": "authorization_pending",
			}), nil
		}
		return cliJSONResponse(http.StatusOK, map[string]any{
			"token_type":    "Bearer",
			"access_token":  "at-cli-device-secret-1111",
			"refresh_token": "rt-cli-device-secret-2222",
			"expires_in":    1800,
			"sub_type":      "mailbox",
		}), nil
	})

	var out bytes.Buffer
	client := &cliauth.LoginClient{
		HTTPClient: &http.Client{Transport: rt},
		Sleep:      func(context.Context, time.Duration) error { return nil },
		Out:        io.Discard, // keep JSON stdout clean in test
	}

	if err := runAuthWithIO(context.Background(), []string{
		"login",
		"--server", "https://mail.example.com",
		"--profile", "dev-box",
		"--device",
		"--json",
	}, &out, store, client); err != nil {
		t.Fatalf("auth login --device --json: %v", err)
	}

	var masked cliauth.MaskedProfile
	if err := json.Unmarshal(out.Bytes(), &masked); err != nil {
		t.Fatalf("decode json output: %v\nraw=%s", err, out.String())
	}
	if masked.Name != "dev-box" || masked.AuthType != cliauth.AuthTypeOAuth || masked.SubType != cliauth.SubTypeMailbox || !masked.Active {
		t.Fatalf("unexpected masked profile: %+v", masked)
	}
	if strings.Contains(masked.AccessToken, "secret-1111") {
		t.Fatalf("json output leaked access_token: %s", masked.AccessToken)
	}
}
