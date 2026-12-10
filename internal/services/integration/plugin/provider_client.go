package plugin

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

const maxProviderResponseBytes = 8 << 20

// ProviderClient invokes the host's internal RPC after the caller has resolved
// the mailbox principal and authorized the requested Provider.
type ProviderClient struct {
	BaseURL       string
	ControlSecret string
	HTTPClient    *http.Client
}

// Call invokes a declared export with the contract's request deadline.
func (c ProviderClient) Call(ctx context.Context, pluginID string, input plugingo.ProviderRequest) (plugingo.ProviderResponse, error) {
	if !pluginIDPattern.MatchString(pluginID) || contracts.ProviderExport(input.Contract) == "" ||
		input.MailboxID <= 0 || input.ID == "" {
		return plugingo.ProviderResponse{}, fmt.Errorf("invalid provider request")
	}
	base, err := url.Parse(strings.TrimSpace(c.BaseURL))
	if err != nil || base.Hostname() == "" || base.User != nil ||
		(base.Scheme != "http" && base.Scheme != "https") || strings.TrimSpace(c.ControlSecret) == "" {
		return plugingo.ProviderResponse{}, fmt.Errorf("provider host is not configured")
	}
	body, err := json.Marshal(input)
	if err != nil {
		return plugingo.ProviderResponse{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, contracts.ProviderTimeout(input.Contract))
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base.JoinPath("_internal", "providers", pluginID).String(), bytes.NewReader(body))
	if err != nil {
		return plugingo.ProviderResponse{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Internal-Secret", c.ControlSecret)
	client := c.HTTPClient
	if client == nil {
		client = http.DefaultClient
	}
	boundedClient := *client
	boundedClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := boundedClient.Do(req)
	if err != nil {
		return plugingo.ProviderResponse{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return plugingo.ProviderResponse{}, fmt.Errorf("provider host returned status %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxProviderResponseBytes+1))
	if err != nil {
		return plugingo.ProviderResponse{}, err
	}
	if len(raw) > maxProviderResponseBytes {
		return plugingo.ProviderResponse{}, fmt.Errorf("provider response exceeds maximum size")
	}
	var output plugingo.ProviderResponse
	if err := json.Unmarshal(raw, &output); err != nil {
		return plugingo.ProviderResponse{}, err
	}
	return output, nil
}
