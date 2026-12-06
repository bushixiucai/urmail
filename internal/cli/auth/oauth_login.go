package auth

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// OAuth client and grant type constants for urmailctl login.
const (
	DefaultClientID    = "urmailctl"
	GrantDeviceCode    = "urn:ietf:params:oauth:grant-type:device_code"
	GrantAuthCode      = "authorization_code"
	pkceMethodS256     = "S256"
	defaultPollSeconds = 5
)

// Sentinel errors returned by LoginClient.
var (
	ErrDeviceCodeExpired = errors.New("auth: device code expired")
	ErrAccessDenied      = errors.New("auth: access denied")
	ErrStateMismatch     = errors.New("auth: oauth state mismatch")
	ErrInvalidTokenInput = errors.New("auth: static token must start with urk_ or urp_")
)

// PKCE holds an RFC 7636 PKCE verifier/challenge pair.
type PKCE struct {
	CodeVerifier  string
	CodeChallenge string
	Method        string
}

// GeneratePKCE creates a cryptographically random code_verifier and its S256 code_challenge.
func GeneratePKCE() (PKCE, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return PKCE{}, fmt.Errorf("generate pkce verifier: %w", err)
	}
	verifier := base64.RawURLEncoding.EncodeToString(buf)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	return PKCE{
		CodeVerifier:  verifier,
		CodeChallenge: challenge,
		Method:        pkceMethodS256,
	}, nil
}

// GenerateState creates a random OAuth state parameter.
func GenerateState() (string, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate oauth state: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// IsHeadless reports whether the environment looks like a headless/SSH session.
func IsHeadless(getenv func(string) string) bool {
	if getenv == nil {
		getenv = os.Getenv
	}
	return strings.TrimSpace(getenv("SSH_CONNECTION")) != "" ||
		strings.TrimSpace(getenv("SSH_TTY")) != ""
}

// LoginOptions configures a CLI login attempt.
type LoginOptions struct {
	ServerURL     string
	ProfileName   string
	SubType       string
	ClientID      string
	Scope         string
	UseDeviceFlow bool
	StaticToken   string
	Activate      bool
}

// LoginClient executes OAuth 2.1 Loopback, RFC 8628 Device Flow, or static token login.
type LoginClient struct {
	HTTPClient  *http.Client
	Sleep       func(context.Context, time.Duration) error
	Getenv      func(string) string
	Now         func() time.Time
	Out         io.Writer
	OpenBrowser func(string) error
	Listen      func(network, address string) (net.Listener, error)
}

type deviceCodeResponse struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete,omitempty"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

type tokenEndpointResponse struct {
	TokenType    string   `json:"token_type"`
	AccessToken  string   `json:"access_token"`
	RefreshToken string   `json:"refresh_token,omitempty"`
	ExpiresIn    int64    `json:"expires_in"`
	SubType      string   `json:"sub_type,omitempty"`
	Scopes       []string `json:"scopes,omitempty"`
	Scope        string   `json:"scope,omitempty"`
}

type oauthErrorResponse struct {
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
	Code             string `json:"code"`
	Detail           string `json:"detail"`
}

// Login authenticates according to opts and returns the resulting Profile (without persisting it).
func (c *LoginClient) Login(ctx context.Context, opts LoginOptions) (Profile, error) {
	serverURL := strings.TrimRight(strings.TrimSpace(opts.ServerURL), "/")
	if serverURL == "" {
		return Profile{}, fmt.Errorf("%w: server_url is required", ErrInvalidProfile)
	}
	profileName := strings.TrimSpace(opts.ProfileName)
	if profileName == "" {
		profileName = "default"
	}
	subType := strings.ToLower(strings.TrimSpace(opts.SubType))
	if subType != "" && subType != SubTypeAdmin && subType != SubTypeMailbox {
		return Profile{}, fmt.Errorf("%w: unsupported sub_type %q", ErrInvalidProfile, subType)
	}
	clientID := strings.TrimSpace(opts.ClientID)
	if clientID == "" {
		clientID = DefaultClientID
	}

	if tok := strings.TrimSpace(opts.StaticToken); tok != "" {
		return c.loginStaticToken(serverURL, profileName, subType, tok, opts.Activate)
	}

	if opts.UseDeviceFlow || IsHeadless(c.getenv()) {
		return c.loginDeviceFlow(ctx, serverURL, profileName, subType, clientID, strings.TrimSpace(opts.Scope), opts.Activate)
	}

	return c.loginLoopbackFlow(ctx, serverURL, profileName, subType, clientID, strings.TrimSpace(opts.Scope), opts.Activate)
}

func (c *LoginClient) loginStaticToken(serverURL, profileName, subType, tok string, activate bool) (Profile, error) {
	var authType string
	switch {
	case strings.HasPrefix(tok, "urk_"):
		authType = AuthTypeURK
		if subType == "" {
			subType = SubTypeAdmin
		}
	case strings.HasPrefix(tok, "urp_"):
		authType = AuthTypeURP
		if subType == "" {
			subType = SubTypeMailbox
		}
	default:
		return Profile{}, ErrInvalidTokenInput
	}

	return Profile{
		Name:        profileName,
		ServerURL:   serverURL,
		SubType:     subType,
		AuthType:    authType,
		StaticToken: tok,
		Active:      activate,
	}, nil
}

func (c *LoginClient) loginDeviceFlow(
	ctx context.Context,
	serverURL, profileName, subType, clientID, scope string,
	activate bool,
) (Profile, error) {
	dcResp, err := c.requestDeviceCode(ctx, serverURL, clientID, scope)
	if err != nil {
		return Profile{}, err
	}

	out := c.out()
	_, _ = fmt.Fprintf(out, "Open this URL to authorize:\n  %s\n", dcResp.VerificationURI)
	if dcResp.VerificationURIComplete != "" {
		_, _ = fmt.Fprintf(out, "Or open directly:\n  %s\n", dcResp.VerificationURIComplete)
	}
	_, _ = fmt.Fprintf(out, "Enter user code: %s\n", dcResp.UserCode)

	intervalSec := dcResp.Interval
	if intervalSec <= 0 {
		intervalSec = defaultPollSeconds
	}
	interval := time.Duration(intervalSec) * time.Second

	var deadline time.Time
	if dcResp.ExpiresIn > 0 {
		deadline = c.now().Add(time.Duration(dcResp.ExpiresIn) * time.Second)
	}

	for {
		if !deadline.IsZero() && !c.now().Before(deadline) {
			return Profile{}, ErrDeviceCodeExpired
		}
		if err := c.sleep(ctx, interval); err != nil {
			return Profile{}, err
		}

		tokResp, oauthErr, err := c.pollDeviceTokenOnce(ctx, serverURL, clientID, dcResp.DeviceCode)
		if err != nil {
			return Profile{}, err
		}
		if tokResp != nil {
			return c.profileFromToken(profileName, serverURL, subType, activate, *tokResp), nil
		}

		switch oauthErr.Error {
		case "authorization_pending":
			continue
		case "slow_down":
			interval += 5 * time.Second
			continue
		case "expired_token":
			return Profile{}, ErrDeviceCodeExpired
		case "access_denied":
			return Profile{}, ErrAccessDenied
		default:
			desc := oauthErr.ErrorDescription
			if desc == "" {
				desc = oauthErr.Detail
			}
			if desc != "" {
				return Profile{}, fmt.Errorf("oauth device flow error (%s): %s", oauthErr.Error, desc)
			}
			return Profile{}, fmt.Errorf("oauth device flow error: %s", oauthErr.Error)
		}
	}
}

func (c *LoginClient) requestDeviceCode(ctx context.Context, serverURL, clientID, scope string) (*deviceCodeResponse, error) {
	payload := map[string]string{
		"client_id": clientID,
	}
	if scope != "" {
		payload["scope"] = scope
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal device code request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, serverURL+"/api/open/v1/oauth/device/code", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("build device code request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("request device code: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("read device code response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("device code request failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}

	var dc deviceCodeResponse
	if err := json.Unmarshal(raw, &dc); err != nil {
		return nil, fmt.Errorf("decode device code response: %w", err)
	}
	if strings.TrimSpace(dc.DeviceCode) == "" || strings.TrimSpace(dc.UserCode) == "" {
		return nil, errors.New("device code response missing device_code or user_code")
	}
	return &dc, nil
}

func (c *LoginClient) pollDeviceTokenOnce(
	ctx context.Context,
	serverURL, clientID, deviceCode string,
) (*tokenEndpointResponse, *oauthErrorResponse, error) {
	form := url.Values{}
	form.Set("grant_type", GrantDeviceCode)
	form.Set("device_code", deviceCode)
	form.Set("client_id", clientID)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, serverURL+"/api/open/v1/oauth/token", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, nil, fmt.Errorf("build token poll request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("poll device token: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, nil, fmt.Errorf("read token poll response: %w", err)
	}

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		var tok tokenEndpointResponse
		if err := json.Unmarshal(raw, &tok); err != nil {
			return nil, nil, fmt.Errorf("decode token response: %w", err)
		}
		if strings.TrimSpace(tok.AccessToken) == "" {
			return nil, nil, errors.New("token response missing access_token")
		}
		return &tok, nil, nil
	}

	var oe oauthErrorResponse
	if err := json.Unmarshal(raw, &oe); err == nil {
		if oe.Error == "" && oe.Code != "" {
			oe.Error = strings.ToLower(oe.Code)
		}
		if oe.Error != "" {
			return nil, &oe, nil
		}
	}
	return nil, nil, fmt.Errorf("token poll failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(raw)))
}

func (c *LoginClient) loginLoopbackFlow(
	ctx context.Context,
	serverURL, profileName, subType, clientID, scope string,
	activate bool,
) (Profile, error) {
	pkce, err := GeneratePKCE()
	if err != nil {
		return Profile{}, err
	}
	state, err := GenerateState()
	if err != nil {
		return Profile{}, err
	}

	listenFn := c.Listen
	if listenFn == nil {
		listenFn = net.Listen
	}
	ln, err := listenFn("tcp", "127.0.0.1:0")
	if err != nil {
		return Profile{}, fmt.Errorf("start loopback listener: %w", err)
	}
	defer func() { _ = ln.Close() }()

	redirectURI := fmt.Sprintf("http://%s/callback", ln.Addr().String())

	type callbackResult struct {
		code string
		err  error
	}
	resCh := make(chan callbackResult, 1)

	mux := http.NewServeMux()
	mux.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if errCode := strings.TrimSpace(q.Get("error")); errCode != "" {
			desc := strings.TrimSpace(q.Get("error_description"))
			http.Error(w, "Authorization failed: "+errCode, http.StatusBadRequest)
			if errCode == "access_denied" {
				resCh <- callbackResult{err: ErrAccessDenied}
				return
			}
			resCh <- callbackResult{err: fmt.Errorf("oauth authorize error (%s): %s", errCode, desc)}
			return
		}
		if q.Get("state") != state {
			http.Error(w, "Invalid state parameter", http.StatusBadRequest)
			resCh <- callbackResult{err: ErrStateMismatch}
			return
		}
		code := strings.TrimSpace(q.Get("code"))
		if code == "" {
			http.Error(w, "Missing authorization code", http.StatusBadRequest)
			resCh <- callbackResult{err: errors.New("oauth callback missing code")}
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, "<html><body><h3>Authorization complete. You may close this window.</h3></body></html>")
		resCh <- callbackResult{code: code}
	})

	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		_ = srv.Serve(ln)
	}()
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	authURL := buildAuthorizeURL(serverURL, clientID, redirectURI, scope, subType, state, pkce)
	_, _ = fmt.Fprintf(c.out(), "Open this URL in your browser to authorize:\n  %s\n", authURL)
	if c.OpenBrowser != nil {
		_ = c.OpenBrowser(authURL)
	}

	var code string
	select {
	case <-ctx.Done():
		return Profile{}, ctx.Err()
	case res := <-resCh:
		if res.err != nil {
			return Profile{}, res.err
		}
		code = res.code
	}

	tokResp, err := c.exchangeAuthCode(ctx, serverURL, clientID, code, redirectURI, pkce.CodeVerifier)
	if err != nil {
		return Profile{}, err
	}
	return c.profileFromToken(profileName, serverURL, subType, activate, *tokResp), nil
}

func buildAuthorizeURL(serverURL, clientID, redirectURI, scope, subType, state string, pkce PKCE) string {
	q := url.Values{}
	q.Set("response_type", "code")
	q.Set("client_id", clientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("state", state)
	q.Set("code_challenge", pkce.CodeChallenge)
	q.Set("code_challenge_method", pkce.Method)
	if scope != "" {
		q.Set("scope", scope)
	}
	if subType != "" {
		q.Set("sub_type", subType)
	}
	return serverURL + "/oauth/authorize?" + q.Encode()
}

func (c *LoginClient) exchangeAuthCode(
	ctx context.Context,
	serverURL, clientID, code, redirectURI, codeVerifier string,
) (*tokenEndpointResponse, error) {
	form := url.Values{}
	form.Set("grant_type", GrantAuthCode)
	form.Set("code", code)
	form.Set("redirect_uri", redirectURI)
	form.Set("client_id", clientID)
	form.Set("code_verifier", codeVerifier)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, serverURL+"/api/open/v1/oauth/token", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, fmt.Errorf("build token exchange request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("exchange authorization code: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("read token exchange response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("token exchange failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}

	var tok tokenEndpointResponse
	if err := json.Unmarshal(raw, &tok); err != nil {
		return nil, fmt.Errorf("decode token exchange response: %w", err)
	}
	if strings.TrimSpace(tok.AccessToken) == "" {
		return nil, errors.New("token exchange response missing access_token")
	}
	return &tok, nil
}

func (c *LoginClient) profileFromToken(
	profileName, serverURL, requestedSubType string,
	activate bool,
	tok tokenEndpointResponse,
) Profile {
	subType := strings.ToLower(strings.TrimSpace(tok.SubType))
	if subType == "" {
		subType = requestedSubType
	}
	if subType == "" {
		subType = SubTypeAdmin
	}

	var expiresAt *time.Time
	if tok.ExpiresIn > 0 {
		t := c.now().UTC().Add(time.Duration(tok.ExpiresIn) * time.Second)
		expiresAt = &t
	}

	return Profile{
		Name:         profileName,
		ServerURL:    serverURL,
		SubType:      subType,
		AuthType:     AuthTypeOAuth,
		AccessToken:  tok.AccessToken,
		RefreshToken: tok.RefreshToken,
		ExpiresAt:    expiresAt,
		Active:       activate,
	}
}

func (c *LoginClient) httpClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{Timeout: 30 * time.Second}
}

func (c *LoginClient) sleep(ctx context.Context, d time.Duration) error {
	if c.Sleep != nil {
		return c.Sleep(ctx, d)
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (c *LoginClient) getenv() func(string) string {
	if c.Getenv != nil {
		return c.Getenv
	}
	return os.Getenv
}

func (c *LoginClient) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *LoginClient) out() io.Writer {
	if c.Out != nil {
		return c.Out
	}
	return io.Discard
}
