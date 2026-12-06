package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/principal"
	"github.com/bushixiucai/urmail/internal/services/mcp"
)

type cliProfile struct {
	BaseURL   string   `json:"base_url"`
	Token     string   `json:"token"`
	AccessTok string   `json:"access_token"`
	Scopes    []string `json:"scopes,omitempty"`
	MailboxID int64    `json:"mailbox_id,omitempty"`
	SubType   string   `json:"sub_type,omitempty"`
}

func runMCP(args []string) error {
	if len(args) == 0 {
		printMCPUsage(os.Stderr)
		return errors.New("missing mcp subcommand (expected 'serve')")
	}
	sub := strings.TrimSpace(args[0])
	switch sub {
	case "-h", "--help", "help":
		printMCPUsage(os.Stdout)
		return nil
	case "serve":
		return runMCPServe(args[1:], os.Stdin, os.Stdout)
	default:
		printMCPUsage(os.Stderr)
		return fmt.Errorf("unknown mcp subcommand %q", sub)
	}
}

func runMCPServe(args []string, in io.Reader, out io.Writer) error {
	fs := flag.NewFlagSet("mcp serve", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)

	baseURLFlag := fs.String("base-url", "", "urMail server base URL (env: URMAIL_BASE_URL)")
	tokenFlag := fs.String("token", "", "Bearer token: urp_, urk_, or OAuth token (env: URMAIL_TOKEN)")
	profileFlag := fs.String("profile", strings.TrimSpace(os.Getenv("URMAIL_PROFILE")), "CLI credential profile name (default: default)")
	scopesFlag := fs.String("scopes", "", "Comma-separated scopes (default: mail:read,mail:write)")
	mailboxIDFlag := fs.Int64("mailbox-id", 0, "Mailbox ID for personal mailbox tools")
	adminFlag := fs.Bool("admin", false, "Use admin principal subtype")
	confirmNewFlag := fs.Bool("confirm-new-recipient", true, "Require confirmation before sending to new recipients")
	rateLimitFlag := fs.Int("send-rate-limit", 10, "Max send_message calls per minute per principal")

	if err := fs.Parse(args); err != nil {
		return err
	}

	profileName := strings.TrimSpace(*profileFlag)
	if profileName == "" {
		profileName = "default"
	}
	prof := loadCLIProfile(profileName)

	baseURL := firstNonEmpty(*baseURLFlag, os.Getenv("URMAIL_BASE_URL"), prof.BaseURL)
	token := firstNonEmpty(*tokenFlag, os.Getenv("URMAIL_TOKEN"), prof.Token, prof.AccessTok)

	if strings.TrimSpace(baseURL) == "" {
		return errors.New("missing base URL: set URMAIL_BASE_URL, --base-url, or configure a CLI profile")
	}
	if strings.TrimSpace(token) == "" {
		return errors.New("missing token: set URMAIL_TOKEN, --token, or configure a CLI profile")
	}

	p := buildCLIPrincipal(token, prof, *scopesFlag, *mailboxIDFlag, *adminFlag)
	backend := mcp.NewHTTPBackend(baseURL, token)

	var limiter mcp.SendRateLimiter
	if *rateLimitFlag > 0 {
		limiter = mcp.NewFixedWindowSendRateLimiter(*rateLimitFlag, time.Minute)
	}

	srv := mcp.NewServer(mcp.ServerConfig{
		Backend:                    backend,
		ServerName:                 "urmail-mcp",
		ServerVersion:              version,
		SendRateLimiter:            limiter,
		RequireNewRecipientConfirm: *confirmNewFlag,
		DisableNewRecipientConfirm: !*confirmNewFlag,
	})

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	return srv.ServeStdio(ctx, p, in, out)
}

func buildCLIPrincipal(token string, prof cliProfile, scopesCSV string, mailboxID int64, isAdmin bool) principal.Principal {
	subType := principal.SubTypeMailbox
	authType := principal.AuthTypeOAuth
	switch {
	case strings.HasPrefix(token, "urp_"):
		authType = principal.AuthTypePAT
	case strings.HasPrefix(token, "urk_"):
		authType = principal.AuthTypeAPIKey
	}
	if prof.SubType != "" {
		subType = prof.SubType
	}
	if isAdmin {
		subType = principal.SubTypeAdmin
	}

	mbID := prof.MailboxID
	if mailboxID > 0 {
		mbID = mailboxID
	}
	if subType == principal.SubTypeMailbox && mbID == 0 {
		mbID = 1
	}

	var scopes []string
	if strings.TrimSpace(scopesCSV) != "" {
		for _, part := range strings.Split(scopesCSV, ",") {
			if s := strings.TrimSpace(part); s != "" {
				scopes = append(scopes, s)
			}
		}
	} else if len(prof.Scopes) > 0 {
		scopes = append(scopes, prof.Scopes...)
	} else {
		scopes = []string{"mail:read", "mail:write"}
	}

	return principal.Principal{
		TenantID:  1,
		UserID:    1,
		MailboxID: mbID,
		SubType:   subType,
		AuthType:  authType,
		Scopes:    scopes,
	}
}

func loadCLIProfile(name string) cliProfile {
	for _, path := range cliCredentialCandidatePaths() {
		raw, err := os.ReadFile(path)
		if err != nil || len(raw) == 0 {
			continue
		}
		if prof, ok := parseCLIProfileJSON(raw, name); ok {
			return prof
		}
	}
	return cliProfile{}
}

func parseCLIProfileJSON(raw []byte, name string) (cliProfile, bool) {
	var wrapped struct {
		Profiles map[string]cliProfile `json:"profiles"`
	}
	if err := json.Unmarshal(raw, &wrapped); err == nil && len(wrapped.Profiles) > 0 {
		if p, ok := wrapped.Profiles[name]; ok {
			return p, true
		}
	}

	var byName map[string]cliProfile
	if err := json.Unmarshal(raw, &byName); err == nil {
		if p, ok := byName[name]; ok {
			return p, true
		}
	}

	var flat cliProfile
	if err := json.Unmarshal(raw, &flat); err == nil && (flat.BaseURL != "" || flat.Token != "" || flat.AccessTok != "") {
		return flat, true
	}

	return cliProfile{}, false
}

func cliCredentialCandidatePaths() []string {
	var paths []string
	if dir := strings.TrimSpace(os.Getenv("URMAIL_CONFIG_DIR")); dir != "" {
		paths = append(paths, filepath.Join(dir, "credentials.json"))
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		paths = append(paths,
			filepath.Join(home, ".config", "urmail", "credentials.json"),
			filepath.Join(home, ".urmail", "credentials.json"),
		)
	}
	return paths
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func printMCPUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: urmail mcp serve [--base-url URL] [--token TOKEN] [--profile NAME]")
}
