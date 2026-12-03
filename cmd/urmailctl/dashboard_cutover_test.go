package main

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestDashboardCutoverPreservesLiveConfig(t *testing.T) {
	before := "another.example.test {\n  respond 404\n}\n\nbox.urmail.cn {\n  encode gzip\n  redir /dashboard /dashboard/ 301\n"
	after := "  reverse_proxy 127.0.0.1:8080\n}\n\ntransport.example.test {\n  respond 404\n}\n"
	old := "  handle /dashboard/* {\n    forward_auth 127.0.0.1:8080 {\n      uri      /api/v1/auth/check\n      copy_headers X-URMAIL-Mailbox>X-WEBAUTH-USER X-WEBAUTH-ROLE\n    }\n    reverse_proxy 127.0.0.1:3000\n  }\n"
	base := before + old + after
	out, err := dashboardProxyConfig([]byte(base))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(out, []byte(before)) || !bytes.HasSuffix(out, []byte(after)) || bytes.Count(out, []byte("forward_auth 127.0.0.1:8080")) != 1 || !bytes.Contains(out, []byte("  @dashboardPage {\n")) {
		t.Fatal("incorrect proxy splice")
	}
	for _, bad := range []string{
		before + old + old + after,
		strings.Replace(base, "      uri      /api/v1/auth/check", "      uri /other", 1),
		strings.Replace(base, "    forward_auth 127.0.0.1:8080", "    forward_auth external.test", 1),
		strings.Replace(base, "  handle /dashboard/* {", "}\nwrong.example.test {\n  handle /dashboard/* {", 1),
	} {
		if _, err := dashboardProxyConfig([]byte(bad)); err == nil {
			t.Fatal("accepted unexpected proxy layout")
		}
	}
	override := "services:\n  urmaild:\n    ports:\n      - 8080:8080\n  signer:\n    image: old\n"
	updated, err := dashboardOverrideConfig([]byte(override))
	if err != nil {
		t.Fatal(err)
	}
	if string(updated) != strings.Replace(override, "  urmaild:\n", "  urmaild:\n    image: "+dashNewTag+"\n", 1) {
		t.Fatal("override changed outside urmaild.image")
	}
	for _, bad := range []string{string(updated), strings.Replace(override, "  urmaild:", "  cache:", 1), override + "  urmaild:\n", "services:\n  other: {}\nvolumes:\n  urmaild:\n"} {
		if _, err := dashboardOverrideConfig([]byte(bad)); err == nil {
			t.Fatal("accepted unexpected override layout")
		}
	}
}

func TestDashboardCutoverConfigAndContainerDrift(t *testing.T) {
	approved := map[string]dashboardContainerState{dashApp: {"old", "running"}, "urmail-m8-cutover-pg": {"pg", "running"}, dashCaddy: {"proxy", "running"}}
	for _, app := range []string{"new", ""} {
		now := map[string]dashboardContainerState{"urmail-m8-cutover-pg": {"pg", "running"}, dashCaddy: {"proxy", "running"}}
		if app != "" {
			now[dashApp] = dashboardContainerState{app, "running"}
		}
		if err := dashboardOtherContainers(approved, now); err != nil {
			t.Fatal(err)
		}
		now["urmail-m8-cutover-pg"] = dashboardContainerState{"different", "running"}
		if err := dashboardOtherContainers(approved, now); err == nil {
			t.Fatal("lost non-project PG identity")
		}
		delete(now, "urmail-m8-cutover-pg")
		if err := dashboardOtherContainers(approved, now); err == nil {
			t.Fatal("missing non-project PG")
		}
		now["urmail-m8-cutover-pg"] = approved["urmail-m8-cutover-pg"]
		now["unrelated"] = dashboardContainerState{"extra", "created"}
		if err := dashboardOtherContainers(approved, now); err == nil {
			t.Fatal("new container missed")
		}
	}
	a, err := dashboardJSONDigest([]byte(`{"a":{"n":1},"b":false}`))
	if err != nil {
		t.Fatal(err)
	}
	b, err := dashboardJSONDigest([]byte(`{ "b":false, "a":{"n":1} }`))
	if err != nil || a != b {
		t.Fatal("unstable Caddy hash")
	}
	if _, err := dashboardJSONDigest([]byte(`{"a":1}{}`)); err == nil {
		t.Fatal("additional JSON ignored")
	}
	c, err := dashboardJSONDigest([]byte(`{"a":{"n":2},"b":false}`))
	if err != nil || a == c {
		t.Fatal("Caddy runtime drift missed")
	}

	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stage, err := os.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer stage.Close()
	if err := stage.Chmod(0700); err != nil {
		t.Fatal(err)
	}
	target, err := dashDirectoryID(dir)
	if err != nil {
		t.Fatal(err)
	}
	replace := func(path, old string, data []byte) error {
		return dashPublish(path, old, data, target, stage, 1, dashboardFileID{})
	}
	path := filepath.Join(dir, "Caddyfile")
	old, newBytes := []byte("old\n"), []byte("new\n")
	if err := os.WriteFile(path, old, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := replace(path, dashboardDigest([]byte("changed")), newBytes); err == nil {
		t.Fatal("ignored stale precondition")
	}
	if b, err := os.ReadFile(path); err != nil || !bytes.Equal(b, old) {
		t.Fatal("unexpected write on refusal")
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := replace(path, dashboardDigest(old), newBytes); err != nil {
		t.Fatal(err)
	}
	bb, after, err := dashboardFile(path)
	if err != nil || !bytes.Equal(bb, newBytes) || os.SameFile(before, after) || after.Mode().Perm() != before.Mode().Perm() {
		t.Fatal("replacement was not atomic or mode-preserving")
	}
	if err := replace(path, dashboardDigest(old), old); err == nil {
		t.Fatal("old file unexpectedly restored")
	}
}

func TestDashboardCutoverForwardOnlyRetries(t *testing.T) {
	fail := errors.New("injected fail")
	for _, tc := range []struct {
		name   string
		q      dashboardProgress
		failAt string
		want   []string
	}{
		{"fresh", dashboardProgress{}, "", []string{"inspect", "override", "start", "health", "inspect", "caddy", "reload", "verify"}},
		{"resume_override", dashboardProgress{overrideNew: true}, "", []string{"inspect", "start", "health", "inspect", "caddy", "reload", "verify"}},
		{"resume_health", dashboardProgress{overrideNew: true, appNew: true}, "", []string{"inspect", "health", "inspect", "caddy", "reload", "verify"}},
		{"resume_reload", dashboardProgress{overrideNew: true, appNew: true, proxyNew: true}, "", []string{"inspect", "health", "inspect", "reload", "verify"}},
		{"already_complete", dashboardProgress{overrideNew: true, appNew: true, proxyNew: true, liveNew: true}, "", []string{"inspect", "health", "inspect", "verify"}},
		{"reject_drift", dashboardProgress{}, "inspect", []string{"inspect"}},
		{"start_error", dashboardProgress{}, "start", []string{"inspect", "override", "start"}},
		{"health_error", dashboardProgress{}, "health", []string{"inspect", "override", "start", "health"}},
		{"reload_error", dashboardProgress{}, "reload", []string{"inspect", "override", "start", "health", "inspect", "caddy", "reload"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			q := tc.q
			step := func(name string) error {
				got = append(got, name)
				if name == tc.failAt {
					return fail
				}
				return nil
			}
			steps := dashboardSteps{
				syncStartup: func(context.Context, dashboardCutoverPlan) error { return nil },
				inspect:     func(context.Context, dashboardCutoverPlan) (dashboardProgress, error) { return q, step("inspect") },
				persist: func(path, old string, newBytes []byte) error {
					switch path {
					case dashOverride:
						q.overrideNew = true
						return step("override")
					case dashProxy:
						q.proxyNew = true
						return step("caddy")
					}
					t.Fatal("unexpected file write")
					return nil
				},
				start:       func(context.Context) error { q.appNew = true; return step("start") },
				waitHealthy: func(context.Context) error { return step("health") },
				reload:      func(context.Context, dashboardCutoverPlan) error { q.liveNew = true; return step("reload") },
				verify:      func(context.Context, dashboardCutoverPlan) error { return step("verify") },
			}
			err := advanceDashboardCutover(t.Context(), dashboardCutoverPlan{}, steps)
			if (tc.failAt != "" && !errors.Is(err, fail)) || (tc.failAt == "" && err != nil) || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("steps=%v err=%v", got, err)
			}
		})
	}
}

func TestDashboardCutoverSelectsExactSiteAmongSuffixHosts(t *testing.T) {
	mta := "mta-sts.box.urmail.cn {\n  respond /mta-sts.txt 200\n}\n"
	foreign := "metrics.box.urmail.cn {\n  handle /dashboard/* {\n    respond 404\n  }\n}\n"
	site := "box.urmail.cn {\n  redir /dashboard /dashboard/ 301\n"
	route := "  handle /dashboard/* {\n    forward_auth 127.0.0.1:8080 {\n      uri      /api/v1/auth/check\n      copy_headers X-URMAIL-Mailbox>X-WEBAUTH-USER X-WEBAUTH-ROLE\n    }\n    reverse_proxy 127.0.0.1:3000\n  }\n"
	finish := "  reverse_proxy 127.0.0.1:8080\n}\n"
	src := mta + foreign + site + route + finish + mta
	got, err := dashboardProxyConfig([]byte(src))
	if err != nil || !bytes.HasPrefix(got, []byte(mta+foreign+site)) || !bytes.HasSuffix(got, []byte(finish+mta)) {
		t.Fatalf("sibling site changed: %v", err)
	}
	for _, bad := range []string{foreign + mta, src + site + route + finish, site + route + route + finish} {
		if _, err := dashboardProxyConfig([]byte(bad)); err == nil {
			t.Fatal("ambiguous or missing primary route accepted")
		}
	}
}

func TestDashboardQueryCaddyUnixSocket(t *testing.T) {
	sockDir, err := os.MkdirTemp("/tmp", "urmail-caddy-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sockPath := filepath.Join(sockDir, "admin.sock")
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	defer func() { _ = ln.Close() }()

	srv := &http.Server{
		ReadHeaderTimeout: 5 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/config/" {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write([]byte(`{"apps":{"http":{"servers":{"srv0":{"listen":[":443"]}}}}}`))
		}),
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	body, err := dashboardQueryCaddyUnixSocket(t.Context(), sockPath)
	if err != nil {
		t.Fatalf("dashboardQueryCaddyUnixSocket: %v", err)
	}
	digest, err := dashboardJSONDigest(body)
	if err != nil || digest == "" {
		t.Fatalf("dashboardJSONDigest = %q, err=%v", digest, err)
	}
}
