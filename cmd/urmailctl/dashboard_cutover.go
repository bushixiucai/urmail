package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/bushixiucai/urmail/internal/mail/caddy"
	"github.com/bushixiucai/urmail/internal/mail/nginx"
)

const (
	dashHost           = "box.urmail.cn"
	dashDir            = "/root/p4-cutover/checkout"
	dashProxy          = "/home/user-data/config/caddy/Caddyfile"
	dashMount          = "/srv/urmail/data/config/caddy/Caddyfile"
	dashDB             = "/home/user-data/db/urmail.sqlite"
	dashOldSHA         = "4f9bc0d0193650915d0847ef291436461ffd5b75"
	dashNewSHA         = "ba6fbf6c40d8ae3a97de7d393558de171a4a01cc"
	dashOldID          = "sha256:04b630fd310791c230eca75f8baa24f7ca8c317c66e0f4d0cfa441499f9a1348"
	dashNewID          = "sha256:8e4d6c677d875a542a4c2991846a59996c0366ae9a06b1f0fa768c669c000e99"
	dashOldProxyDigest = "7b44ef80eaa573dd7ea9747a21b7f8084be46151c47ece5bc63621d63ab6add8"
	dashOldTag         = "urmail-local:4f9bc0d0-ver"
	dashNewTag         = "urmail-local:ba6fbf6c-ver"
	dashApp            = "urmail-urmaild-1"
	dashCaddy          = "urmail-caddy-1"
	dashOverride       = dashDir + "/compose.override.yaml"
)

// Only this non-secret description goes into the signed host receipt.
type dashboardCutoverPlan struct {
	ProxyDirID       dashboardFileID                    `json:"proxy_dir_id"`
	OverrideDirID    dashboardFileID                    `json:"override_dir_id"`
	StartupID        dashboardFileID                    `json:"startup_file_id"`
	Host             string                             `json:"host"`
	BaselineSHA      string                             `json:"baseline_sha"`
	BaselineImageID  string                             `json:"baseline_image_id"`
	CandidateSHA     string                             `json:"candidate_sha"`
	CandidateImageID string                             `json:"candidate_image_id"`
	Schema           int                                `json:"sqlite_schema"`
	CaddyBefore      string                             `json:"caddy_before_sha256"`
	CaddyAfter       string                             `json:"caddy_after_sha256"`
	LiveCaddyBefore  string                             `json:"live_caddy_before_sha256"`
	LiveCaddyAfter   string                             `json:"live_caddy_after_sha256"`
	OverrideBefore   string                             `json:"override_before_sha256"`
	OverrideAfter    string                             `json:"override_after_sha256"`
	ServiceBefore    map[string]string                  `json:"compose_hashes_before"`
	ServiceAfter     map[string]string                  `json:"compose_hashes_after"`
	Containers       map[string]dashboardContainerState `json:"containers"`
}

type dashboardContainerState struct {
	ID    string `json:"id"`
	State string `json:"state"`
}

type dashboardInputs struct {
	plan     dashboardCutoverPlan
	caddy    []byte
	override []byte
}

func dashboardDigest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func dashboardSHA(s string) bool {
	_, err := hex.DecodeString(s)
	return len(s) == 64 && err == nil
}

func dashboardFile(path string) ([]byte, os.FileInfo, error) {
	dir, err := dashOpenDirectory(filepath.Dir(path))
	if err != nil {
		return nil, nil, err
	}
	defer dir.Close()
	return dashReadAt(dir, filepath.Base(path))
}

// Render the candidate's actual primary-site Caddy block and splice just that
// block into the pinned live config. Other sites and site-wide directives
// never pass through a parser or formatter.
func dashboardProxyConfig(old []byte) ([]byte, error) {
	start := []byte("  handle /dashboard/* {\n")
	site := []byte(dashHost + " {\n")
	host, siteEnd, i, offset := -1, -1, -1, 0
	for line := range bytes.Lines(old) {
		switch {
		case bytes.Equal(line, site):
			if host >= 0 {
				return nil, errors.New("duplicate primary Caddy site")
			}
			host = offset
		case host >= 0 && siteEnd < 0 && bytes.Equal(bytes.TrimSuffix(line, []byte("\n")), []byte("}")):
			siteEnd = offset
		case host >= 0 && siteEnd < 0 && bytes.Equal(line, start):
			if i >= 0 {
				return nil, errors.New("duplicate dashboard block in primary site")
			}
			i = offset
		}
		offset += len(line)
	}
	if host < 0 || siteEnd < 0 || i < 0 {
		return nil, errors.New("expected one dashboard block in the exact primary Caddy site")
	}
	end := bytes.Index(old[i:siteEnd], []byte("\n  }\n"))
	if end < 0 {
		return nil, errors.New("incomplete dashboard block in primary Caddy site")
	}
	end += i + len("\n  }\n")
	fields := strings.Fields(string(old[i:end]))
	const expected = "handle /dashboard/* { forward_auth %s { uri /api/v1/auth/check copy_headers X-URMAIL-Mailbox>X-WEBAUTH-USER X-WEBAUTH-ROLE } reverse_proxy 127.0.0.1:3000 }"
	if len(fields) < 5 || (fields[4] != "127.0.0.1:8080" && fields[4] != "urmaild:8080") ||
		strings.Join(fields, " ") != fmt.Sprintf(expected, fields[4]) {
		return nil, errors.New("unexpected existing dashboard authentication block")
	}
	files, err := caddy.Generate(nginx.Snapshot{Domains: []nginx.DomainConfig{{FQDN: dashHost}}, GrafanaHostname: dashHost, AuthProxyTarget: fields[4]})
	if err != nil {
		return nil, err
	}
	_, block, ok := strings.Cut(files[caddy.FileName], "  redir /dashboard /dashboard/ 301\n")
	if !ok {
		return nil, errors.New("candidate dashboard redirect not found")
	}
	block, _, ok = strings.Cut(block, "  handle /internal/* {\n")
	if !ok || !strings.HasPrefix(block, "  @dashboardPage {\n") || !strings.HasSuffix(block, "  }\n") {
		return nil, errors.New("unexpected rendered dashboard route boundaries")
	}
	return bytes.Join([][]byte{old[:i], []byte(block), old[end:]}, nil), nil
}

// Only add an explicit image to the observed urmaild block. Refuse an
// unexpected YAML layout; Compose subsequently validates both effective models.
func dashboardOverrideConfig(old []byte) ([]byte, error) {
	const services = "services:\n"
	const app = "  urmaild:\n"
	if bytes.Count(old, []byte(app)) != 1 || bytes.Count(old, []byte(services)) != 1 {
		return nil, errors.New("unexpected Compose override layout")
	}
	i := bytes.Index(old, []byte(app))
	before := string(old[:i])
	if i != 0 && old[i-1] != '\n' {
		return nil, errors.New("unexpected urmaild indentation")
	}
	n := strings.LastIndex(before, services)
	if n < 0 || (n > 0 && before[n-1] != '\n') {
		return nil, errors.New("urmaild outside Compose services")
	}
	for _, line := range strings.Split(before[n+len(services):], "\n") {
		if line != "" && !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "#") {
			return nil, errors.New("urmaild outside Compose services")
		}
	}
	pos := i + len(app)
	for _, line := range strings.Split(string(old[pos:]), "\n") {
		trim := strings.TrimSpace(line)
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		if !strings.HasPrefix(line, "    ") {
			break
		}
		if strings.HasPrefix(line, "    image:") {
			return nil, errors.New("unexpected pre-existing urmaild image override")
		}
	}
	return bytes.Join([][]byte{old[:pos], []byte("    image: " + dashNewTag + "\n"), old[pos:]}, nil), nil
}

// Keep the local socket, project, directory and Compose file order fixed.
// In preview, only the middle override is read from stdin. No expanded
// service environments or Docker credentials are printed or retained.
func dashCommand(ctx context.Context, stdin []byte, binary string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Dir = dashDir
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "HOME=/root", "LANG=C", "LC_ALL=C", "COMPOSE_REMOVE_ORPHANS=0"}
	cmd.Stdin = bytes.NewReader(stdin)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%s operation failed: %w", filepath.Base(binary), err)
	}
	return out, nil
}
func dashDocker(ctx context.Context, stdin []byte, args ...string) ([]byte, error) {
	return dashCommand(ctx, stdin, "/usr/bin/docker", append([]string{"--host", "unix:///var/run/docker.sock"}, args...)...)
}
func dashCompose(ctx context.Context, preview []byte, args ...string) ([]byte, error) {
	override := dashOverride
	if preview != nil {
		override = "-"
	}
	files := []string{"compose", "--project-directory", dashDir, "-p", "urmail", "-f", dashDir + "/compose.yaml", "-f", override, "-f", dashDir + "/compose.observability.override.yaml"}
	return dashDocker(ctx, preview, append(files, args...)...)
}
func dashboardInventory(ctx context.Context) (map[string]dashboardContainerState, error) {
	out, err := dashDocker(ctx, nil, "ps", "-a", "--no-trunc", "--format", "{{.Names}} {{.ID}} {{.State}}")
	if err != nil {
		return nil, err
	}
	inventory := map[string]dashboardContainerState{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		x := strings.Fields(line)
		if len(x) != 3 || !dashboardSHA(x[1]) || inventory[x[0]].ID != "" {
			return nil, errors.New("unexpected host container inventory")
		}
		inventory[x[0]] = dashboardContainerState{x[1], x[2]}
	}
	return inventory, nil
}
func dashboardComposeHashes(ctx context.Context, preview []byte, tag string) (map[string]string, error) {
	out, err := dashCompose(ctx, preview, "config", "--images", "urmaild")
	if err != nil {
		return nil, err
	}
	// Compose includes dependencies in --images. The running container hash
	// and the image-only patch separately bind this tag to urmaild.
	if !slices.Contains(strings.Fields(string(out)), tag) {
		return nil, fmt.Errorf("Compose urmaild image differs from %s", tag)
	}
	out, err = dashCompose(ctx, preview, "config", "--hash", "*")
	if err != nil {
		return nil, err
	}
	model := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		x := strings.Fields(line)
		if len(x) != 2 || !dashboardSHA(x[1]) || model[x[0]] != "" {
			return nil, errors.New("unexpected Compose service hash")
		}
		model[x[0]] = x[1]
	}
	return model, nil
}
func dashSchema(ctx context.Context) error {
	db, err := openBackupLedgerReadOnly(dashDB)
	if err != nil {
		return errors.New("cannot open existing SQLite WAL ledger read-only")
	}
	defer db.Close()
	var v int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&v); err != nil || v != 8 {
		return errors.New("expected current SQLite schema 8")
	}
	return nil
}
func dashboardHealth(ctx context.Context, version string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:8080/api/v1/healthz", nil)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var health struct {
		Status, Version, Mode string
		Quarantined           bool `json:"quarantined"`
		Held                  bool `json:"workers_held"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 16384)).Decode(&health) != nil || health.Status != "ok" || health.Version != version || health.Mode != "production" || health.Quarantined || health.Held {
		return errors.New("urmaild health does not match the pinned healthy production version")
	}
	return nil
}
func dashDockerValue(ctx context.Context, want string, args ...string) error {
	value, err := dashDocker(ctx, nil, args...)
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(value)) != want {
		return errors.New("live Docker identity differs from the pinned deployment")
	}
	return nil
}
func dashboardPreview(ctx context.Context) (dashboardInputs, error) {
	var in dashboardInputs
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		return in, errors.New("dashboard deployment requires the approved Linux host")
	}
	host, err := dashCommand(ctx, nil, "/bin/hostname", "-f")
	if err != nil || strings.TrimSpace(string(host)) != dashHost {
		return in, errors.New("dashboard deployment host mismatch")
	}
	old, _, err := dashboardFile(dashProxy)
	if err != nil {
		return in, err
	}
	if dashboardDigest(old) != dashOldProxyDigest {
		return in, errors.New("existing Caddyfile differs from the frozen baseline")
	}
	in.caddy, err = dashboardProxyConfig(old)
	if err != nil {
		return in, err
	}
	config, _, err := dashboardFile(dashOverride)
	if err != nil {
		return in, err
	}
	in.override, err = dashboardOverrideConfig(config)
	if err != nil {
		return in, err
	}
	p := &in.plan
	p.Host, p.BaselineSHA, p.BaselineImageID, p.CandidateSHA, p.CandidateImageID, p.Schema = dashHost, dashOldSHA, dashOldID, dashNewSHA, dashNewID, 8
	p.CaddyBefore, p.CaddyAfter, p.OverrideBefore, p.OverrideAfter = dashboardDigest(old), dashboardDigest(in.caddy), dashboardDigest(config), dashboardDigest(in.override)
	p.Containers, err = dashboardInventory(ctx)
	if err != nil {
		return in, err
	}
	running := 0
	for _, c := range p.Containers {
		if c.State == "running" {
			running++
		}
	}
	if running != 9 || p.Containers[dashCaddy].State != "running" || p.Containers[dashApp].State != "running" || p.Containers["urmail-m8-cutover-pg"].State != "running" {
		return in, errors.New("production container set differs from the approved nine running containers")
	}
	p.ServiceBefore, err = dashboardComposeHashes(ctx, nil, dashOldTag)
	if err != nil {
		return in, err
	}
	p.ServiceAfter, err = dashboardComposeHashes(ctx, in.override, dashNewTag)
	if err != nil {
		return in, err
	}
	if len(p.ServiceBefore) != len(p.ServiceAfter) || p.ServiceBefore["urmaild"] == "" || p.ServiceAfter["urmaild"] == "" || p.ServiceBefore["urmaild"] == p.ServiceAfter["urmaild"] {
		return in, errors.New("expected only the urmaild service model to change")
	}
	for name, h := range p.ServiceBefore {
		if name != "urmaild" && p.ServiceAfter[name] != h {
			return in, errors.New("another Compose service would change")
		}
	}
	for _, ref := range []struct{ tag, id string }{{dashOldTag, dashOldID}, {dashNewTag, dashNewID}} {
		if err := dashDockerValue(ctx, ref.id, "image", "inspect", "--format", "{{.Id}}", ref.tag); err != nil {
			return in, err
		}
	}
	appID, proxyID := p.Containers[dashApp].ID, p.Containers[dashCaddy].ID
	p.OverrideDirID, err = dashDirectoryID(dashDir)
	if err != nil {
		return in, err
	}
	p.ProxyDirID, err = dashMatchMountDir(ctx, proxyID, filepath.Dir(dashMount), filepath.Dir(dashProxy))
	if err != nil {
		return in, err
	}
	p.StartupID, err = dashCaddyStartup(ctx, *p)
	if err != nil {
		return in, err
	}
	_, original, err := dashboardFile(dashProxy)
	if err != nil || dashFileID(original) != p.StartupID {
		return in, errors.New("Caddy startup bind differs from the current baseline file")
	}
	if err := dashStageDevice(p.ProxyDirID, p.OverrideDirID); err != nil {
		return in, err
	}
	if err := dashDockerValue(ctx, p.ServiceBefore["urmaild"], "inspect", "--type", "container", "--format", dashServiceHash, appID); err != nil {
		return in, err
	}
	if err := dashDockerValue(ctx, dashOldID+" "+dashOldTag+" urmail urmaild", "inspect", "--type", "container", "--format", dashAppFormat, appID); err != nil {
		return in, err
	}
	const mounts = `{{range .Mounts}}{{if eq .Destination "/srv/urmail/data/config/caddy"}}{{.Type}} {{.Source}}{{end}}{{end}}`
	if err := dashDockerValue(ctx, "bind "+filepath.Dir(dashProxy), "inspect", "--type", "container", "--format", mounts, proxyID); err != nil {
		return in, err
	}
	if err := dashDockerValue(ctx, dashOldProxyDigest+"  "+dashMount, "exec", proxyID, "sha256sum", dashMount); err != nil {
		return in, err
	}
	if _, err := dashDocker(ctx, in.caddy, "exec", "-i", proxyID, "caddy", "validate", "--config", "-", "--adapter", "caddyfile"); err != nil {
		return in, fmt.Errorf("candidate Caddy config validation: %w", err)
	}
	p.LiveCaddyBefore, err = dashboardAdapt(ctx, proxyID, old)
	if err != nil {
		return in, err
	}
	p.LiveCaddyAfter, err = dashboardAdapt(ctx, proxyID, in.caddy)
	if err != nil {
		return in, err
	}
	active, err := dashboardActiveProxy(ctx, proxyID)
	if err != nil {
		return in, err
	}
	if active != p.LiveCaddyBefore || p.LiveCaddyBefore == p.LiveCaddyAfter {
		return in, errors.New("active Caddy config differs from verified preflight model")
	}
	if err := dashboardDatabaseMount(ctx, appID); err != nil {
		return in, err
	}
	if err := dashboardHealth(ctx, "4f9bc0d0-ver"); err != nil {
		return in, err
	}
	if err := dashSchema(ctx); err != nil {
		return in, err
	}
	return in, nil
}

const dashAppFormat = `{{.Image}} {{.Config.Image}} {{index .Config.Labels "com.docker.compose.project"}} {{index .Config.Labels "com.docker.compose.service"}}`

func prepareDashboardCutover(ctx context.Context) (dashboardCutoverPlan, error) {
	in, err := dashboardPreview(ctx)
	if err != nil {
		return dashboardCutoverPlan{}, err
	}
	return in.plan, nil
}

const dashServiceHash = `{{index .Config.Labels "com.docker.compose.config-hash"}}`

func dashboardJSONDigest(data []byte) (string, error) {
	// Caddy's admin API may order object keys differently from its adapter.
	var obj map[string]any
	if len(data) > 8<<20 {
		return "", errors.New("Caddy configuration exceeds limit")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&obj); err != nil || obj == nil {
		return "", errors.New("invalid Caddy configuration response")
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return "", errors.New("unexpected data after Caddy configuration")
	}
	b, err := json.Marshal(obj)
	if err != nil {
		return "", err
	}
	return dashboardDigest(b), nil
}
func dashboardAdapt(ctx context.Context, proxyID string, config []byte) (string, error) {
	out, err := dashDocker(ctx, config, "exec", "-i", proxyID, "caddy", "adapt", "--config", "-", "--adapter", "caddyfile")
	if err != nil {
		return "", fmt.Errorf("adapt candidate Caddyfile: %w", err)
	}
	return dashboardJSONDigest(out)
}
func dashboardActiveProxy(ctx context.Context, proxyID string) (string, error) {
	const containerSockDir = "/run/urmail-caddy"
	out, err := dashDocker(ctx, nil, "inspect", "--type", "container", "--format", "{{json .Mounts}}", proxyID)
	if err != nil {
		return "", fmt.Errorf("inspect Caddy mounts: %w", err)
	}
	var mounts []struct{ Source, Destination, Type string }
	if json.Unmarshal(out, &mounts) != nil {
		return "", errors.New("unexpected Docker mount metadata for Caddy")
	}
	match, source, kind := "", "", ""
	for _, m := range mounts {
		if m.Destination != containerSockDir && !strings.HasPrefix(containerSockDir, strings.TrimSuffix(m.Destination, "/")+"/") {
			continue
		}
		if len(m.Destination) > len(match) {
			match, source, kind = m.Destination, m.Source, m.Type
		}
	}
	if match == "" || kind != "bind" || source == "" {
		return "", errors.New("Caddy admin socket bind mount not found")
	}
	sockPath := filepath.Join(source, strings.TrimPrefix(containerSockDir, match), "admin.sock")
	body, err := dashboardQueryCaddyUnixSocket(ctx, sockPath)
	if err != nil {
		return "", fmt.Errorf("inspect active Caddy config via unix socket: %w", err)
	}
	return dashboardJSONDigest(body)
}

func dashboardQueryCaddyUnixSocket(ctx context.Context, sockPath string) ([]byte, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, "http://localhost/config/", nil)
	if err != nil {
		return nil, err
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	client := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			DialContext: func(dialCtx context.Context, _, _ string) (net.Conn, error) {
				return dialer.DialContext(dialCtx, "unix", sockPath)
			},
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 4<<20))
}
func dashboardDatabaseMount(ctx context.Context, appID string) error {
	// Inspect bind mount metadata only. Confirm the host-side schema probe
	// and the application both address the same SQLite file.
	const containerDB = "/srv/urmail/data/db/urmail.sqlite"
	out, err := dashDocker(ctx, nil, "inspect", "--type", "container", "--format", "{{json .Mounts}}", appID)
	if err != nil {
		return err
	}
	var mounts []struct{ Source, Destination, Type string }
	if json.Unmarshal(out, &mounts) != nil {
		return errors.New("unexpected Docker mount metadata")
	}
	match, source, kind := "", "", ""
	for _, m := range mounts {
		if m.Destination != containerDB && !strings.HasPrefix(containerDB, strings.TrimSuffix(m.Destination, "/")+"/") {
			continue
		}
		if len(m.Destination) > len(match) {
			match, source, kind = m.Destination, m.Source, m.Type
		}
	}
	if match == "" || kind != "bind" || filepath.Join(source, strings.TrimPrefix(containerDB, match)) != dashDB {
		return errors.New("approved host SQLite database differs from the current app mount")
	}
	return nil
}
func dashboardOtherContainers(approved, now map[string]dashboardContainerState) error {
	for name, c := range approved {
		if name != dashApp && now[name] != c {
			return fmt.Errorf("non-target container changed: %s", name)
		}
	}
	for name := range now {
		if name != dashApp && approved[name].ID == "" {
			return fmt.Errorf("new non-target container: %s", name)
		}
	}
	return nil
}

type dashboardProgress struct {
	nextOverride, nextProxy                []byte
	overrideNew, proxyNew, liveNew, appNew bool
}

func dashboardInspectProgress(ctx context.Context, p dashboardCutoverPlan) (dashboardProgress, error) {
	var progress dashboardProgress
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		return progress, errors.New("approved Linux deployment host required")
	}
	host, err := dashCommand(ctx, nil, "/bin/hostname", "-f")
	if err != nil || strings.TrimSpace(string(host)) != dashHost {
		return progress, errors.New("dashboard deployment host mismatch")
	}
	if p.Host != dashHost || p.BaselineSHA != dashOldSHA || p.CandidateSHA != dashNewSHA || p.BaselineImageID != dashOldID || p.CandidateImageID != dashNewID || p.Schema != 8 || p.CaddyBefore != dashOldProxyDigest {
		return progress, errors.New("unexpected signed dashboard target")
	}
	if err := dashSchema(ctx); err != nil {
		return progress, err
	}
	for _, ref := range []struct{ tag, id string }{{dashOldTag, dashOldID}, {dashNewTag, dashNewID}} {
		if err := dashDockerValue(ctx, ref.id, "image", "inspect", "--format", "{{.Id}}", ref.tag); err != nil {
			return progress, err
		}
	}
	now, err := dashboardInventory(ctx)
	if err != nil {
		return progress, err
	}
	if err := dashboardOtherContainers(p.Containers, now); err != nil {
		return progress, err
	}
	proxyID := p.Containers[dashCaddy].ID
	if !dashboardSHA(proxyID) || !dashboardSHA(p.Containers[dashApp].ID) {
		return progress, errors.New("invalid signed container identity")
	}
	proxyDir, err := dashMatchMountDir(ctx, proxyID, filepath.Dir(dashMount), filepath.Dir(dashProxy))
	if err != nil || proxyDir != p.ProxyDirID {
		return progress, errors.New("Caddy deployment directory changed")
	}
	composeDir, err := dashDirectoryID(dashDir)
	if err != nil || composeDir != p.OverrideDirID {
		return progress, errors.New("Compose deployment directory changed")
	}
	live, err := dashboardActiveProxy(ctx, proxyID)
	if err != nil {
		return progress, err
	}
	switch live {
	case p.LiveCaddyBefore:
	case p.LiveCaddyAfter:
		progress.liveNew = true
	default:
		return progress, errors.New("active Caddy config drifted")
	}
	old, _, err := dashboardFile(dashProxy)
	if err != nil {
		return progress, err
	}
	oldSum := dashboardDigest(old)
	if err := dashDockerValue(ctx, oldSum+"  "+dashMount, "exec", proxyID, "sha256sum", dashMount); err != nil {
		return progress, err
	}
	switch oldSum {
	case p.CaddyBefore:
		progress.nextProxy, err = dashboardProxyConfig(old)
	case p.CaddyAfter:
		progress.proxyNew = true
		progress.nextProxy = old
	default:
		return progress, errors.New("on-disk Caddy config drifted")
	}
	if err != nil || dashboardDigest(progress.nextProxy) != p.CaddyAfter {
		return progress, errors.New("candidate Caddy config differs from the signed plan")
	}
	if _, err := dashDocker(ctx, progress.nextProxy, "exec", "-i", proxyID, "caddy", "validate", "--config", "-", "--adapter", "caddyfile"); err != nil {
		return progress, fmt.Errorf("candidate Caddy validation: %w", err)
	}
	model, err := dashboardAdapt(ctx, proxyID, progress.nextProxy)
	if err != nil || model != p.LiveCaddyAfter {
		return progress, errors.New("candidate Caddy model differs from the signed plan")
	}
	current, _, err := dashboardFile(dashOverride)
	if err != nil {
		return progress, err
	}
	switch dashboardDigest(current) {
	case p.OverrideBefore:
		progress.nextOverride, err = dashboardOverrideConfig(current)
	case p.OverrideAfter:
		progress.overrideNew = true
		progress.nextOverride = current
	default:
		return progress, errors.New("on-disk Compose override drifted")
	}
	if err != nil || dashboardDigest(progress.nextOverride) != p.OverrideAfter {
		return progress, errors.New("candidate override differs from the signed plan")
	}
	tag, hashes := dashOldTag, p.ServiceBefore
	if progress.overrideNew {
		tag, hashes = dashNewTag, p.ServiceAfter
	}
	currentHashes, err := dashboardComposeHashes(ctx, nil, tag)
	if err != nil || !reflect.DeepEqual(currentHashes, hashes) {
		return progress, errors.New("effective Compose model differs from the signed plan")
	}
	if !progress.overrideNew {
		after, err := dashboardComposeHashes(ctx, progress.nextOverride, dashNewTag)
		if err != nil || !reflect.DeepEqual(after, p.ServiceAfter) {
			return progress, errors.New("planned service config drifted")
		}
	}
	app := now[dashApp]
	candidateInstalled := false
	switch app.ID {
	case p.Containers[dashApp].ID:
		if app.State != "running" && !progress.overrideNew {
			return progress, errors.New("baseline urmaild is not running before the override")
		}
		if err := dashDockerValue(ctx, dashOldID+" "+dashOldTag+" urmail urmaild", "inspect", "--type", "container", "--format", dashAppFormat, app.ID); err != nil {
			return progress, err
		}
		if err := dashDockerValue(ctx, p.ServiceBefore["urmaild"], "inspect", "--type", "container", "--format", dashServiceHash, app.ID); err != nil {
			return progress, err
		}
		if app.State == "running" {
			if err := dashboardHealth(ctx, "4f9bc0d0-ver"); err != nil {
				return progress, err
			}
		}
	case "":
		if !progress.overrideNew {
			return progress, errors.New("baseline container missing before override")
		}
	default:
		if !progress.overrideNew {
			return progress, errors.New("unexpected replacement before override")
		}
		if err := dashDockerValue(ctx, dashNewID+" "+dashNewTag+" urmail urmaild", "inspect", "--type", "container", "--format", dashAppFormat, app.ID); err != nil {
			return progress, err
		}
		if err := dashDockerValue(ctx, p.ServiceAfter["urmaild"], "inspect", "--type", "container", "--format", dashServiceHash, app.ID); err != nil {
			return progress, err
		}
		candidateInstalled = true
		progress.appNew = app.State == "running"
	}
	if app.ID != "" {
		if err := dashboardDatabaseMount(ctx, app.ID); err != nil {
			return progress, err
		}
	}
	if progress.liveNew && !progress.proxyNew || progress.proxyNew && !candidateInstalled {
		return progress, errors.New("dashboard deployment stages conflict; preserve state for forward repair")
	}
	return progress, nil
}

// The signed host entry calls this while continuously holding its operation
// lock. Each completed transition is recognizable from the same signed plan
// after interruption. No failure path reinstalls the old image or config.
func applyDashboardCutover(ctx context.Context, approved dashboardCutoverPlan) error {
	err := advanceDashboardCutover(ctx, approved, dashboardSteps{
		inspect: dashboardInspectProgress,
		persist: func(path, before string, after []byte) error {
			switch path {
			case dashProxy:
				return persistDashboardProxy(ctx, approved, after)
			case dashOverride:
				return dashPublishProduction(dashOverride, before, after, approved.OverrideDirID)
			default:
				return errors.New("unexpected deployment path")
			}
		},
		syncStartup: syncDashboardStartup,
		start:       startDashboardContainer,
		waitHealthy: waitDashboardContainer,
		reload:      reloadDashboardCaddy,
		verify:      verifyDashboardCutover,
	})
	if err != nil {
		return err
	}
	return finishDashboardStartup(approved)
}

type dashboardSteps struct {
	syncStartup func(context.Context, dashboardCutoverPlan) error
	inspect     func(context.Context, dashboardCutoverPlan) (dashboardProgress, error)
	persist     func(path, before string, after []byte) error
	start       func(context.Context) error
	waitHealthy func(context.Context) error
	reload      func(context.Context, dashboardCutoverPlan) error
	verify      func(context.Context, dashboardCutoverPlan) error
}

func startDashboardContainer(ctx context.Context) error {
	_, err := dashCompose(ctx, nil, "up", "-d", "--no-deps", "--no-build", "--pull", "never", "urmaild")
	return err
}
func waitDashboardContainer(ctx context.Context) error {
	wait, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	for dashboardHealth(wait, "ba6fbf6c-ver") != nil {
		select {
		case <-wait.Done():
			return wait.Err()
		case <-time.After(time.Second):
		}
	}
	return nil
}
func reloadDashboardCaddy(ctx context.Context, p dashboardCutoverPlan) error {
	id := p.Containers[dashCaddy].ID
	if err := dashDockerValue(ctx, p.CaddyAfter+"  "+dashMount, "exec", id, "sha256sum", dashMount); err != nil {
		return err
	}
	_, err := dashDocker(ctx, nil, "exec", id, "caddy", "reload", "--config", dashMount, "--adapter", "caddyfile")
	return err
}

func advanceDashboardCutover(ctx context.Context, approved dashboardCutoverPlan, steps dashboardSteps) error {
	q, err := steps.inspect(ctx, approved)
	if err != nil {
		return err
	}
	if !q.overrideNew {
		if err := steps.persist(dashOverride, approved.OverrideBefore, q.nextOverride); err != nil {
			return fmt.Errorf("persist urmaild override: %w", err)
		}
	}
	if !q.appNew {
		if err := steps.start(ctx); err != nil {
			return fmt.Errorf("replace urmaild with pinned image: %w", err)
		}
	}
	if err := steps.waitHealthy(ctx); err != nil {
		return fmt.Errorf("candidate health check: %w", err)
	}
	q, err = steps.inspect(ctx, approved)
	if err != nil {
		return err
	}
	if !q.appNew || !q.overrideNew {
		return errors.New("candidate health response did not come from the expected deployment")
	}
	if !q.proxyNew {
		if err := steps.persist(dashProxy, approved.CaddyBefore, q.nextProxy); err != nil {
			return fmt.Errorf("persist validated Caddyfile: %w", err)
		}
	}
	if err := steps.syncStartup(ctx, approved); err != nil {
		return fmt.Errorf("synchronize Caddy startup file: %w", err)
	}
	if !q.liveNew {
		if err := steps.reload(ctx, approved); err != nil {
			return fmt.Errorf("load persisted Caddy config: %w", err)
		}
	}
	return steps.verify(ctx, approved)
}

// Recheck current runtime state without mutating Compose, Caddy or SQLite.
func verifyDashboardCutover(ctx context.Context, approved dashboardCutoverPlan) error {
	q, err := dashboardInspectProgress(ctx, approved)
	if err != nil {
		return err
	}
	if !q.appNew || !q.overrideNew || !q.proxyNew || !q.liveNew {
		return errors.New("dashboard cutover is incomplete")
	}
	if err := dashDockerValue(ctx, approved.CaddyAfter+"  "+dashStartupConfig, "exec", approved.Containers[dashCaddy].ID, "sha256sum", dashStartupConfig); err != nil {
		return err
	}
	return dashboardHealth(ctx, "ba6fbf6c-ver")
}
