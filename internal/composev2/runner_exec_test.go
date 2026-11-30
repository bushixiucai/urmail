package composev2

// Tests for the constrained exec runner: fixed argv templates, zero
// passthrough, project lock, service charset guard, fail-closed ps parsing.
// Every test injects a recording executor — real Docker is NEVER invoked.

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
)

type recordingExec struct {
	mu    sync.Mutex
	calls [][]string
	names []string
	outFn func(name string, args []string) (string, error)
}

func (e *recordingExec) CombinedOutput(_ context.Context, name string, args ...string) ([]byte, error) {
	e.mu.Lock()
	e.calls = append(e.calls, args)
	e.names = append(e.names, name)
	e.mu.Unlock()
	if e.outFn == nil {
		return []byte("{}"), nil
	}
	s, err := e.outFn(name, args)
	return []byte(s), err
}

func (e *recordingExec) callCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.calls)
}

func (e *recordingExec) lastCall() (string, []string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.calls) == 0 {
		return "", nil
	}
	return e.names[len(e.names)-1], e.calls[len(e.calls)-1]
}

func TestConstrainedExecRunnerPSArgvTemplate(t *testing.T) {
	ex := &recordingExec{outFn: func(string, []string) (string, error) {
		return `{"Service":"urmaild","State":"running"}` + "\n", nil
	}}
	r := &ConstrainedExecRunner{Project: SyntheticProject, ComposeDir: "/tmp/isolated", ComposeFile: "/tmp/isolated/compose.yaml", Exec: ex}
	st, err := r.PS(SyntheticProject)
	if err != nil {
		t.Fatalf("ps failed: %v", err)
	}
	if st["urmaild"] != "running" {
		t.Fatalf("state=%v want urmaild running", st)
	}
	name, args := ex.lastCall()
	if name != "docker" {
		t.Fatalf("binary=%q want docker", name)
	}
	want := []string{"compose", "--project-name", SyntheticProject, "--file", "/tmp/isolated/compose.yaml", "--project-directory", "/tmp/isolated", "ps", "--format", "json", "--all"}
	if strings.Join(args, " ") != strings.Join(want, " ") {
		t.Fatalf("argv=%v want %v", args, want)
	}
}

func TestConstrainedExecRunnerStopStartTemplates(t *testing.T) {
	ex := &recordingExec{}
	r := &ConstrainedExecRunner{Project: SyntheticProject, ComposeFile: "/tmp/verified/compose.yaml", Exec: ex}
	if err := r.Stop(SyntheticProject, []string{"urmaild", "postfix"}); err != nil {
		t.Fatalf("stop failed: %v", err)
	}
	_, args := ex.lastCall()
	want := []string{"compose", "--project-name", SyntheticProject, "--file", "/tmp/verified/compose.yaml", "stop", "urmaild", "postfix"}
	if strings.Join(args, " ") != strings.Join(want, " ") {
		t.Fatalf("stop argv=%v want %v", args, want)
	}
	if err := r.Start(SyntheticProject, []string{"urmaild"}); err != nil {
		t.Fatalf("start failed: %v", err)
	}
	_, args = ex.lastCall()
	want = []string{"compose", "--project-name", SyntheticProject, "--file", "/tmp/verified/compose.yaml", "start", "urmaild"}
	if strings.Join(args, " ") != strings.Join(want, " ") {
		t.Fatalf("start argv=%v want %v", args, want)
	}
}

func TestConstrainedExecRunnerProjectMismatchZeroExec(t *testing.T) {
	ex := &recordingExec{}
	r := &ConstrainedExecRunner{Project: SyntheticProject, ComposeFile: "/tmp/verified/compose.yaml", Exec: ex}
	if _, err := r.PS("other-project"); !errors.Is(err, ErrRunnerProjectMismatch) {
		t.Fatalf("ps other-project err=%v want ErrRunnerProjectMismatch", err)
	}
	if err := r.Stop("other-project", []string{"urmaild"}); !errors.Is(err, ErrRunnerProjectMismatch) {
		t.Fatalf("stop other-project err=%v want ErrRunnerProjectMismatch", err)
	}
	if ex.callCount() != 0 {
		t.Fatalf("project mismatch executed %d times", ex.callCount())
	}
}

func TestConstrainedExecRunnerBadServiceRejected(t *testing.T) {
	ex := &recordingExec{}
	r := &ConstrainedExecRunner{Project: SyntheticProject, ComposeFile: "/tmp/verified/compose.yaml", Exec: ex}
	for _, bad := range []string{"", "a;b", "x y", "$(id)", "../escape", "-p", "--dangerous"} {
		if err := r.Stop(SyntheticProject, []string{bad}); !errors.Is(err, ErrRunnerBadService) {
			t.Fatalf("stop service=%q err=%v want ErrRunnerBadService", bad, err)
		}
	}
	if ex.callCount() != 0 {
		t.Fatalf("bad service executed %d times", ex.callCount())
	}
	// A legitimate name passes the guard.
	if err := r.Stop(SyntheticProject, []string{"urmaild"}); err != nil {
		t.Fatalf("legitimate service rejected: %v", err)
	}
}

func TestConstrainedExecRunnerEmptyServicesRejected(t *testing.T) {
	ex := &recordingExec{}
	r := &ConstrainedExecRunner{Project: SyntheticProject, ComposeFile: "/tmp/verified/compose.yaml", Exec: ex}
	if err := r.Stop(SyntheticProject, nil); err == nil {
		t.Fatal("stop without services must be rejected")
	}
	if ex.callCount() != 0 {
		t.Fatalf("empty services executed %d times", ex.callCount())
	}
}

func TestConstrainedExecRunnerPSFailClosedParsing(t *testing.T) {
	cases := []struct {
		name string
		out  string
		eErr error
	}{
		{name: "empty_output", out: ""},
		{name: "missing_fields", out: `{"Service":"","State":"running"}` + "\n"},
		{name: "trailing_junk", out: `{"Service":"a","State":"x"}` + "\nnot json\n"},
		{name: "exec_error", out: "some output", eErr: errors.New("exit status 1")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ex := &recordingExec{outFn: func(string, []string) (string, error) {
				return tc.out, tc.eErr
			}}
			r := &ConstrainedExecRunner{Project: SyntheticProject, ComposeFile: "/tmp/verified/compose.yaml", Exec: ex}
			if _, err := r.PS(SyntheticProject); err == nil {
				t.Fatalf("case %s: ps must fail closed", tc.name)
			}
		})
	}
}

func TestConstrainedExecRunnerExecErrorSurfaces(t *testing.T) {
	ex := &recordingExec{outFn: func(string, []string) (string, error) {
		return "boom", errors.New("exit status 42")
	}}
	r := &ConstrainedExecRunner{Project: SyntheticProject, ComposeFile: "/tmp/verified/compose.yaml", Exec: ex}
	err := r.Start(SyntheticProject, []string{"urmaild"})
	if err == nil || !strings.Contains(err.Error(), "exit status 42") || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("start exec error not surfaced: %v", err)
	}
}

func TestConstrainedExecRunnerPinsVerifiedFile(t *testing.T) {
	ex := &recordingExec{}
	r := &ConstrainedExecRunner{Project: SyntheticProject, Exec: ex} // no ComposeFile
	if err := r.Stop(SyntheticProject, []string{"urmaild"}); !errors.Is(err, ErrComposeFileRequired) {
		t.Fatalf("stop without pinned file err=%v want ErrComposeFileRequired", err)
	}
	if _, err := r.PS(SyntheticProject); !errors.Is(err, ErrComposeFileRequired) {
		t.Fatalf("ps without pinned file err=%v want ErrComposeFileRequired", err)
	}
	if err := r.Start(SyntheticProject, []string{"urmaild"}); !errors.Is(err, ErrComposeFileRequired) {
		t.Fatalf("start without pinned file err=%v want ErrComposeFileRequired", err)
	}
	if ex.callCount() != 0 {
		t.Fatalf("unpinned runner executed %d times", ex.callCount())
	}
	// Relative path refused: the pinned file must be absolute.
	r2 := &ConstrainedExecRunner{Project: SyntheticProject, ComposeFile: "relative/compose.yaml", Exec: ex}
	if err := r2.Stop(SyntheticProject, []string{"urmaild"}); err == nil || !strings.Contains(err.Error(), "absolute") {
		t.Fatalf("relative pinned file err=%v want absolute-path refusal", err)
	}
	if ex.callCount() != 0 {
		t.Fatalf("relative-pin runner executed %d times", ex.callCount())
	}
}
