package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	cliauth "github.com/bushixiucai/urmail/internal/cli/auth"
)

func runAuth(ctx context.Context, args []string) error {
	return runAuthWithIO(ctx, args, os.Stdout, nil, nil)
}

func runLogin(ctx context.Context, args []string) error {
	return runAuthWithIO(ctx, append([]string{"login"}, args...), os.Stdout, nil, nil)
}

func runLogout(ctx context.Context, args []string) error {
	return runAuthWithIO(ctx, append([]string{"logout"}, args...), os.Stdout, nil, nil)
}

func runProfile(ctx context.Context, args []string) error {
	return runAuthWithIO(ctx, append([]string{"profile"}, args...), os.Stdout, nil, nil)
}

func runAuthWithIO(
	ctx context.Context,
	args []string,
	out io.Writer,
	store *cliauth.Store,
	client *cliauth.LoginClient,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(args) == 0 {
		return fmt.Errorf("usage: urmailctl auth <login|logout|profile> [OPTIONS]")
	}

	switch args[0] {
	case "login":
		return runAuthLogin(ctx, args[1:], out, store, client)
	case "logout":
		return runAuthLogout(ctx, args[1:], out, store)
	case "profile":
		return runAuthProfile(ctx, args[1:], out, store)
	default:
		return fmt.Errorf("unknown auth subcommand %q (expected login, logout, or profile)", args[0])
	}
}

func resolveAuthStore(store *cliauth.Store, configPath string) (*cliauth.Store, error) {
	if store != nil {
		return store, nil
	}
	return cliauth.NewStore(configPath)
}

func runAuthLogin(
	ctx context.Context,
	args []string,
	out io.Writer,
	store *cliauth.Store,
	client *cliauth.LoginClient,
) error {
	flags := flag.NewFlagSet("auth login", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	serverFlag := flags.String("server", "", "urMail server base URL (defaults to URMAIL_SERVER_URL)")
	profileFlag := flags.String("profile", "default", "profile name")
	subTypeFlag := flags.String("sub-type", "", "subject type: admin or mailbox")
	clientIDFlag := flags.String("client-id", cliauth.DefaultClientID, "OAuth client ID")
	scopeFlag := flags.String("scope", "", "OAuth scopes")
	deviceFlag := flags.Bool("device", false, "use RFC 8628 Device Flow")
	tokenFlag := flags.String("token", "", "static urk_ or urp_ token")
	configFlag := flags.String("config", "", "path to profiles.json")
	jsonOut := flags.Bool("json", false, "output JSON")
	if err := flags.Parse(args); err != nil {
		return err
	}

	serverURL := strings.TrimSpace(*serverFlag)
	if serverURL == "" {
		serverURL = strings.TrimSpace(os.Getenv("URMAIL_SERVER_URL"))
	}
	if serverURL == "" {
		return fmt.Errorf("server URL is required (--server or URMAIL_SERVER_URL)")
	}

	st, err := resolveAuthStore(store, *configFlag)
	if err != nil {
		return err
	}

	promptOut := out
	if *jsonOut {
		promptOut = os.Stderr
	}
	if client == nil {
		client = &cliauth.LoginClient{Out: promptOut}
	} else if client.Out == nil {
		client.Out = promptOut
	}

	prof, err := client.Login(ctx, cliauth.LoginOptions{
		ServerURL:     serverURL,
		ProfileName:   *profileFlag,
		SubType:       *subTypeFlag,
		ClientID:      *clientIDFlag,
		Scope:         *scopeFlag,
		UseDeviceFlow: *deviceFlag,
		StaticToken:   *tokenFlag,
		Activate:      true,
	})
	if err != nil {
		return err
	}

	if err := st.Save(prof); err != nil {
		return err
	}

	masked := prof.Masked()
	if *jsonOut {
		return writeAuthJSON(out, masked)
	}
	_, err = fmt.Fprintf(out, "Logged in to %s as profile %q (auth_type=%s, sub_type=%s)\n",
		masked.ServerURL, masked.Name, masked.AuthType, masked.SubType)
	return err
}

func runAuthLogout(
	ctx context.Context,
	args []string,
	out io.Writer,
	store *cliauth.Store,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	flags := flag.NewFlagSet("auth logout", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	profileFlag := flags.String("profile", "", "profile name (defaults to active profile)")
	configFlag := flags.String("config", "", "path to profiles.json")
	jsonOut := flags.Bool("json", false, "output JSON")
	if err := flags.Parse(args); err != nil {
		return err
	}

	st, err := resolveAuthStore(store, *configFlag)
	if err != nil {
		return err
	}

	target := strings.TrimSpace(*profileFlag)
	if target == "" && flags.NArg() > 0 {
		target = strings.TrimSpace(flags.Arg(0))
	}
	if target == "" {
		active, err := st.Load("")
		if err != nil {
			return err
		}
		target = active.Name
	}

	if err := st.Delete(target); err != nil {
		return err
	}
	if *jsonOut {
		return writeAuthJSON(out, map[string]any{
			"logged_out": target,
		})
	}
	_, err = fmt.Fprintf(out, "Logged out profile %q\n", target)
	return err
}

func runAuthProfile(
	ctx context.Context,
	args []string,
	out io.Writer,
	store *cliauth.Store,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(args) == 0 {
		return fmt.Errorf("usage: urmailctl auth profile <list|use|delete> [OPTIONS]")
	}

	switch args[0] {
	case "list":
		return runAuthProfileList(args[1:], out, store)
	case "use":
		return runAuthProfileUse(args[1:], out, store)
	case "delete":
		return runAuthProfileDelete(args[1:], out, store)
	default:
		return fmt.Errorf("unknown profile subcommand %q (expected list, use, or delete)", args[0])
	}
}

func runAuthProfileList(args []string, out io.Writer, store *cliauth.Store) error {
	flags := flag.NewFlagSet("auth profile list", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	configFlag := flags.String("config", "", "path to profiles.json")
	jsonOut := flags.Bool("json", false, "output JSON")
	if err := flags.Parse(args); err != nil {
		return err
	}

	st, err := resolveAuthStore(store, *configFlag)
	if err != nil {
		return err
	}
	profiles, err := st.List()
	if err != nil {
		return err
	}
	if *jsonOut {
		return writeAuthJSON(out, profiles)
	}
	if len(profiles) == 0 {
		_, err := fmt.Fprintln(out, "No profiles configured.")
		return err
	}

	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "NAME\tACTIVE\tSERVER\tSUB_TYPE\tAUTH_TYPE\tTOKEN\tEXPIRES_AT")
	for _, p := range profiles {
		active := "-"
		if p.Active {
			active = "*"
		}
		tok := p.AccessToken
		if tok == "" {
			tok = p.StaticToken
		}
		exp := "-"
		if p.ExpiresAt != nil {
			exp = p.ExpiresAt.UTC().Format(time.RFC3339)
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			p.Name, active, p.ServerURL, p.SubType, p.AuthType, tok, exp)
	}
	return tw.Flush()
}

func runAuthProfileUse(args []string, out io.Writer, store *cliauth.Store) error {
	flags := flag.NewFlagSet("auth profile use", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	profileFlag := flags.String("profile", "", "profile name")
	configFlag := flags.String("config", "", "path to profiles.json")
	jsonOut := flags.Bool("json", false, "output JSON")
	if err := flags.Parse(args); err != nil {
		return err
	}

	target := strings.TrimSpace(*profileFlag)
	if target == "" && flags.NArg() > 0 {
		target = strings.TrimSpace(flags.Arg(0))
	}
	if target == "" {
		return fmt.Errorf("usage: urmailctl auth profile use <name>")
	}

	st, err := resolveAuthStore(store, *configFlag)
	if err != nil {
		return err
	}
	prof, err := st.Use(target)
	if err != nil {
		return err
	}
	if *jsonOut {
		return writeAuthJSON(out, prof.Masked())
	}
	_, err = fmt.Fprintf(out, "Switched active profile to %q (%s)\n", prof.Name, prof.ServerURL)
	return err
}

func runAuthProfileDelete(args []string, out io.Writer, store *cliauth.Store) error {
	flags := flag.NewFlagSet("auth profile delete", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	profileFlag := flags.String("profile", "", "profile name")
	configFlag := flags.String("config", "", "path to profiles.json")
	jsonOut := flags.Bool("json", false, "output JSON")
	if err := flags.Parse(args); err != nil {
		return err
	}

	target := strings.TrimSpace(*profileFlag)
	if target == "" && flags.NArg() > 0 {
		target = strings.TrimSpace(flags.Arg(0))
	}
	if target == "" {
		return fmt.Errorf("usage: urmailctl auth profile delete <name>")
	}

	st, err := resolveAuthStore(store, *configFlag)
	if err != nil {
		return err
	}
	if err := st.Delete(target); err != nil {
		return err
	}
	if *jsonOut {
		return writeAuthJSON(out, map[string]any{
			"deleted": target,
		})
	}
	_, err = fmt.Fprintf(out, "Deleted profile %q\n", target)
	return err
}

func writeAuthJSON(out io.Writer, v any) error {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
