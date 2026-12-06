// Package auth implements OAuth 2.1 login flows and profile storage for the urmailctl CLI.
package auth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func jsonResponse(status int, v any) *http.Response {
	b, _ := json.Marshal(v)
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(bytes.NewReader(b)),
	}
}

func TestStorePermissionsAndMultiProfile(t *testing.T) {
	tmpDir := t.TempDir()
	storePath := filepath.Join(tmpDir, "cfg", "urmail", "profiles.json")

	store, err := NewStore(storePath)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	exp := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	if err := store.Save(Profile{
		Name:         "prod-admin",
		ServerURL:    "https://mail.example.com/",
		SubType:      SubTypeAdmin,
		AuthType:     AuthTypeOAuth,
		AccessToken:  "access-secret-token-123456",
		RefreshToken: "refresh-secret-token-abcdef",
		ExpiresAt:    &exp,
		Active:       true,
	}); err != nil {
		t.Fatalf("Save prod-admin: %v", err)
	}

	// Verify 0700 directory and 0600 file permissions.
	dirInfo, err := os.Stat(filepath.Dir(storePath))
	if err != nil {
		t.Fatalf("stat config dir: %v", err)
	}
	if perm := dirInfo.Mode().Perm(); perm != 0o700 {
		t.Fatalf("config dir perm = %04o, want 0700", perm)
	}
	fileInfo, err := os.Stat(storePath)
	if err != nil {
		t.Fatalf("stat profiles.json: %v", err)
	}
	if perm := fileInfo.Mode().Perm(); perm != 0o600 {
		t.Fatalf("profiles.json perm = %04o, want 0600", perm)
	}

	// Save a second profile as active; first profile must be deactivated.
	if err := store.Save(Profile{
		Name:        "staging-bot",
		ServerURL:   "https://staging.example.com",
		SubType:     SubTypeMailbox,
		AuthType:    AuthTypeURP,
		StaticToken: "urp_supersecretstaticvalue9876",
		Active:      true,
	}); err != nil {
		t.Fatalf("Save staging-bot: %v", err)
	}

	active, err := store.Load("")
	if err != nil {
		t.Fatalf("Load active: %v", err)
	}
	if active.Name != "staging-bot" || !active.Active {
		t.Fatalf("expected staging-bot active, got %+v", active)
	}

	// Switch back to prod-admin via Use.
	switched, err := store.Use("prod-admin")
	if err != nil {
		t.Fatalf("Use prod-admin: %v", err)
	}
	if switched.Name != "prod-admin" || !switched.Active {
		t.Fatalf("expected prod-admin active after Use, got %+v", switched)
	}

	// List must return masked tokens and never expose raw secrets.
	listed, err := store.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(listed) != 2 {
		t.Fatalf("expected 2 profiles, got %d", len(listed))
	}
	for _, mp := range listed {
		if strings.Contains(mp.AccessToken, "secret-token") ||
			strings.Contains(mp.RefreshToken, "secret-token") ||
			strings.Contains(mp.StaticToken, "supersecret") {
			t.Fatalf("List leaked raw secret: %+v", mp)
		}
		if mp.Name == "prod-admin" && !mp.Active {
			t.Fatalf("expected prod-admin active in List")
		}
		if mp.Name == "staging-bot" && mp.Active {
			t.Fatalf("expected staging-bot inactive in List")
		}
	}

	// Delete staging-bot and verify Load returns ErrProfileNotFound.
	if err := store.Delete("staging-bot"); err != nil {
		t.Fatalf("Delete staging-bot: %v", err)
	}
	if _, err := store.Load("staging-bot"); !errors.Is(err, ErrProfileNotFound) {
		t.Fatalf("expected ErrProfileNotFound, got %v", err)
	}
}

func TestPKCEAndStateGeneration(t *testing.T) {
	pkce, err := GeneratePKCE()
	if err != nil {
		t.Fatalf("GeneratePKCE: %v", err)
	}
	if pkce.Method != "S256" {
		t.Fatalf("method = %q, want S256", pkce.Method)
	}
	if len(pkce.CodeVerifier) < 43 {
		t.Fatalf("verifier too short: %d", len(pkce.CodeVerifier))
	}
	sum := sha256.Sum256([]byte(pkce.CodeVerifier))
	wantChallenge := base64.RawURLEncoding.EncodeToString(sum[:])
	if pkce.CodeChallenge != wantChallenge {
		t.Fatalf("challenge mismatch: got %q, want %q", pkce.CodeChallenge, wantChallenge)
	}

	s1, err := GenerateState()
	if err != nil {
		t.Fatalf("GenerateState 1: %v", err)
	}
	s2, err := GenerateState()
	if err != nil {
		t.Fatalf("GenerateState 2: %v", err)
	}
	if s1 == "" || s2 == "" || s1 == s2 {
		t.Fatalf("expected distinct non-empty states, got %q and %q", s1, s2)
	}
}

func TestHeadlessDetection(t *testing.T) {
	if IsHeadless(func(string) string { return "" }) {
		t.Fatal("expected non-headless when SSH env vars are empty")
	}
	if !IsHeadless(func(k string) string {
		if k == "SSH_CONNECTION" {
			return "10.0.0.1 12345 10.0.0.2 22"
		}
		return ""
	}) {
		t.Fatal("expected headless when SSH_CONNECTION is set")
	}
	if !IsHeadless(func(k string) string {
		if k == "SSH_TTY" {
			return "/dev/pts/0"
		}
		return ""
	}) {
		t.Fatal("expected headless when SSH_TTY is set")
	}
}

func TestDeviceFlowPollingStateMachine(t *testing.T) {
	var (
		pollCount int
		sleeps    []time.Duration
		outBuf    bytes.Buffer
	)
	fixedNow := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

	rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/api/open/v1/oauth/device/code":
			return jsonResponse(http.StatusOK, map[string]any{
				"device_code":               "dev-code-123",
				"user_code":                 "ABCD-EFGH",
				"verification_uri":          "https://mail.example.com/oauth/device",
				"verification_uri_complete": "https://mail.example.com/oauth/device?user_code=ABCD-EFGH",
				"expires_in":                600,
				"interval":                  2,
			}), nil
		case "/api/open/v1/oauth/token":
			bodyBytes, _ := io.ReadAll(req.Body)
			vals, _ := url.ParseQuery(string(bodyBytes))
			if vals.Get("grant_type") != GrantDeviceCode || vals.Get("device_code") != "dev-code-123" {
				t.Fatalf("unexpected token poll form: %v", vals)
			}
			pollCount++
			switch pollCount {
			case 1:
				return jsonResponse(http.StatusBadRequest, map[string]any{
					"error": "authorization_pending",
				}), nil
			case 2:
				return jsonResponse(http.StatusBadRequest, map[string]any{
					"error": "slow_down",
				}), nil
			case 3:
				return jsonResponse(http.StatusOK, map[string]any{
					"token_type":    "Bearer",
					"access_token":  "at-device-xyz",
					"refresh_token": "rt-device-xyz",
					"expires_in":    3600,
					"sub_type":      "admin",
				}), nil
			default:
				t.Fatalf("unexpected poll count %d", pollCount)
				return nil, errors.New("unexpected poll count")
			}
		default:
			t.Fatalf("unexpected path %s", req.URL.Path)
			return nil, errors.New("unexpected path")
		}
	})

	client := &LoginClient{
		HTTPClient: &http.Client{Transport: rt},
		Sleep: func(_ context.Context, d time.Duration) error {
			sleeps = append(sleeps, d)
			return nil
		},
		Getenv: func(k string) string {
			if k == "SSH_TTY" {
				return "/dev/pts/1" // triggers automatic device flow
			}
			return ""
		},
		Now: func() time.Time { return fixedNow },
		Out: &outBuf,
	}

	prof, err := client.Login(context.Background(), LoginOptions{
		ServerURL:   "https://mail.example.com",
		ProfileName: "ssh-admin",
		Scope:       "openmail:read",
		Activate:    true,
	})
	if err != nil {
		t.Fatalf("DeviceFlow Login: %v", err)
	}

	if pollCount != 3 {
		t.Fatalf("pollCount = %d, want 3", pollCount)
	}
	if len(sleeps) != 3 || sleeps[0] != 2*time.Second || sleeps[1] != 2*time.Second || sleeps[2] != 7*time.Second {
		t.Fatalf("unexpected sleep intervals (expected +5s after slow_down): %v", sleeps)
	}
	if prof.AuthType != AuthTypeOAuth || prof.AccessToken != "at-device-xyz" || prof.RefreshToken != "rt-device-xyz" {
		t.Fatalf("unexpected profile: %+v", prof)
	}
	if prof.ExpiresAt == nil || !prof.ExpiresAt.Equal(fixedNow.Add(3600*time.Second)) {
		t.Fatalf("unexpected ExpiresAt: %v", prof.ExpiresAt)
	}
	if !strings.Contains(outBuf.String(), "ABCD-EFGH") || !strings.Contains(outBuf.String(), "https://mail.example.com/oauth/device") {
		t.Fatalf("expected verification_uri and user_code in output, got:\n%s", outBuf.String())
	}
}

func TestDeviceFlowTerminalErrors(t *testing.T) {
	cases := []struct {
		name      string
		errorCode string
		wantErr   error
	}{
		{name: "expired_token", errorCode: "expired_token", wantErr: ErrDeviceCodeExpired},
		{name: "access_denied", errorCode: "access_denied", wantErr: ErrAccessDenied},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == "/api/open/v1/oauth/device/code" {
					return jsonResponse(http.StatusOK, map[string]any{
						"device_code":      "dev-err",
						"user_code":        "ERR1-2345",
						"verification_uri": "https://mail.example.com/oauth/device",
						"expires_in":       600,
						"interval":         1,
					}), nil
				}
				return jsonResponse(http.StatusBadRequest, map[string]any{
					"error": tc.errorCode,
				}), nil
			})

			client := &LoginClient{
				HTTPClient: &http.Client{Transport: rt},
				Sleep:      func(context.Context, time.Duration) error { return nil },
			}
			_, err := client.Login(context.Background(), LoginOptions{
				ServerURL:     "https://mail.example.com",
				UseDeviceFlow: true,
			})
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("got err %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestStaticTokenLogin(t *testing.T) {
	client := &LoginClient{}

	pURK, err := client.Login(context.Background(), LoginOptions{
		ServerURL:   "https://mail.example.com",
		ProfileName: "ci-key",
		StaticToken: "urk_testkey1234567890",
		Activate:    true,
	})
	if err != nil {
		t.Fatalf("urk login: %v", err)
	}
	if pURK.AuthType != AuthTypeURK || pURK.SubType != SubTypeAdmin || pURK.StaticToken != "urk_testkey1234567890" {
		t.Fatalf("unexpected urk profile: %+v", pURK)
	}

	pURP, err := client.Login(context.Background(), LoginOptions{
		ServerURL:   "https://mail.example.com",
		ProfileName: "pat-user",
		StaticToken: "urp_patsecret12345678",
	})
	if err != nil {
		t.Fatalf("urp login: %v", err)
	}
	if pURP.AuthType != AuthTypeURP || pURP.SubType != SubTypeMailbox {
		t.Fatalf("unexpected urp profile: %+v", pURP)
	}

	if _, err := client.Login(context.Background(), LoginOptions{
		ServerURL:   "https://mail.example.com",
		StaticToken: "invalid-prefix-token",
	}); !errors.Is(err, ErrInvalidTokenInput) {
		t.Fatalf("expected ErrInvalidTokenInput, got %v", err)
	}
}
