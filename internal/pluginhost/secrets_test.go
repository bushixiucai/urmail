package pluginhost

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

func TestResolveScopedSecret(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, nil))
	env := map[string]string{}
	getenv := func(k string) string { return env[k] }
	primary := "TEST_SCOPED_PRIMARY_" + strings.ReplaceAll(t.Name(), "/", "_")
	legacy := "TEST_SCOPED_LEGACY"

	// Neither set: empty, no fallback, no warning.
	if v, fb := ResolveScopedSecret(getenv, primary, legacy, logger); v != "" || fb || buf.Len() != 0 {
		t.Fatalf("unset: v=%q fb=%v log=%q", v, fb, buf.String())
	}

	// Legacy only: falls back and warns exactly once.
	env[legacy] = " legacy-secret "
	for i := 0; i < 3; i++ {
		v, fb := ResolveScopedSecret(getenv, primary, legacy, logger)
		if v != "legacy-secret" || !fb {
			t.Fatalf("fallback: v=%q fb=%v", v, fb)
		}
	}
	if n := strings.Count(buf.String(), "falling back to legacy secret"); n != 1 {
		t.Fatalf("warn count = %d, want 1; log=%q", n, buf.String())
	}

	// Primary wins and is not reported as a fallback.
	env[primary] = "scoped-secret"
	if v, fb := ResolveScopedSecret(getenv, primary, legacy, logger); v != "scoped-secret" || fb {
		t.Fatalf("primary: v=%q fb=%v", v, fb)
	}
}
