package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bushixiucai/urmail/internal/i18n"
)

func tokensOf(text string) map[string]struct{} {
	tokens := map[string]struct{}{}
	Tokenize(ResolveConstPrefixes(text), tokens)
	return tokens
}

func TestCheckConsistencyReportsMissingAndUnknownKeys(t *testing.T) {
	catalogs := map[string]map[string]string{
		"en":    {"a": "A", "b": "B"},
		"zh-CN": {"a": "甲", "c": "丙"},
	}
	reference := []string{"a", "b", "c"}

	problems := CheckConsistency([]string{"en", "zh-CN"}, catalogs, reference)
	joined := strings.Join(problems, "\n")

	for _, want := range []string{
		`en: missing key "c"`,
		`zh-CN: missing key "b"`,
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("expected problem %q in:\n%s", want, joined)
		}
	}
	if len(problems) != 2 {
		t.Errorf("expected 2 problems, got %d:\n%s", len(problems), joined)
	}
}

func TestCheckConsistencyAcceptsMatchingLocales(t *testing.T) {
	catalogs := map[string]map[string]string{
		"en":    {"a": "A"},
		"zh-CN": {"a": "甲"},
	}
	if problems := CheckConsistency([]string{"en", "zh-CN"}, catalogs, []string{"a"}); len(problems) != 0 {
		t.Fatalf("unexpected problems: %v", problems)
	}
}

func TestTokenizeMatchesDelimitedKeysOnly(t *testing.T) {
	tokens := tokensOf(`
		t("page.dns.state.draft", "Draft");
		label: 'nav.home',
		const x = ` + "`workspace.home.title`" + `;
		// see settings.theme.title.
		call(a.b.c:d)
	`)

	for _, want := range []string{"page.dns.state.draft", "nav.home", "workspace.home.title", "settings.theme.title"} {
		if _, ok := tokens[want]; !ok {
			t.Errorf("expected token %q", want)
		}
	}
	// A longer key must not keep its prefix alive and vice versa.
	if _, ok := tokens["page.dns.state"]; ok {
		t.Error("prefix of a quoted key must not be a token")
	}
}

func TestResolveConstPrefixesExpandsSameFileConstants(t *testing.T) {
	source := `
const KEY_PREFIX = "platform.offsite";
const OTHER: string = "other";
t(` + "`${KEY_PREFIX}.title`" + `);
t(` + "`${other_unknown}.title`" + `);
t(` + "`${OTHER}.help`" + `);
`
	tokens := tokensOf(source)
	for _, want := range []string{"platform.offsite.title", "other.help"} {
		if _, ok := tokens[want]; !ok {
			t.Errorf("expected resolved token %q", want)
		}
	}
	if _, ok := tokens["unknown.title"]; ok {
		t.Error("constants declared elsewhere must stay unresolved")
	}
}

func TestParseAllowlist(t *testing.T) {
	entries, err := ParseAllowlist(`
# comment
exact.key
prefix.*            # trailing comment
error.* @code
`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(entries) != 3 {
		t.Fatalf("expected 3 entries, got %d", len(entries))
	}
	if entries[0].Prefix || entries[0].Pattern != "exact.key" {
		t.Errorf("unexpected exact entry: %+v", entries[0])
	}
	if !entries[1].Prefix || entries[1].Pattern != "prefix." || entries[1].Code {
		t.Errorf("unexpected prefix entry: %+v", entries[1])
	}
	if !entries[2].Prefix || !entries[2].Code || entries[2].Pattern != "error." {
		t.Errorf("unexpected code entry: %+v", entries[2])
	}
}

func TestParseAllowlistRejectsMalformedEntries(t *testing.T) {
	for _, bad := range []string{
		"a.*.b",          // wildcard in the middle
		"*",              // empty prefix
		"a.b @code",      // @code needs a prefix entry
		"a.* extra",      // unknown option
		"a.* @code more", // too many fields
	} {
		if _, err := ParseAllowlist(bad); err == nil {
			t.Errorf("expected an error for %q", bad)
		}
	}
}

func TestFindUnusedFlagsOnlyDeadKeys(t *testing.T) {
	keys := []string{
		"nav.home",             // used literally
		"status.active",        // covered by prefix
		"error.KNOWN_CODE",     // covered by @code and the code is emitted
		"error.DEAD_CODE",      // @code but never emitted
		"plugin.acme.name",     // used by nobody
		"ai.admin.title",       // used by nobody
		"appearance.dark",      // exact allowlist
		"appearance.dark_mode", // must not be covered by the exact entry
	}
	tokens := tokensOf(`
		t("nav.home");
		t(` + "`status.${s}`" + `);
		throw new ApiError("KNOWN_CODE");
	`)
	entries, err := ParseAllowlist("status.*\nerror.* @code\nappearance.dark\n")
	if err != nil {
		t.Fatal(err)
	}

	problems := FindUnused(keys, tokens, entries)
	joined := strings.Join(problems, "\n")

	for _, dead := range []string{"error.DEAD_CODE", "plugin.acme.name", "ai.admin.title", "appearance.dark_mode"} {
		if !strings.Contains(joined, `"`+dead+`"`) {
			t.Errorf("expected %q to be reported:\n%s", dead, joined)
		}
	}
	for _, alive := range []string{"nav.home", "status.active", "error.KNOWN_CODE", `"appearance.dark"`} {
		if strings.Contains(joined, `unused key "`+strings.Trim(alive, `"`)+`"`) {
			t.Errorf("%q must not be reported:\n%s", alive, joined)
		}
	}
	if len(problems) != 4 {
		t.Errorf("expected 4 problems, got %d:\n%s", len(problems), joined)
	}
}

func TestFindUnusedReportsStaleAllowlistEntries(t *testing.T) {
	entries, err := ParseAllowlist("gone.*\nlive.*\nexact.gone\n")
	if err != nil {
		t.Fatal(err)
	}
	problems := FindUnused([]string{"live.one"}, map[string]struct{}{}, entries)
	joined := strings.Join(problems, "\n")

	if !strings.Contains(joined, `stale allowlist entry "gone.*"`) {
		t.Errorf("expected the stale prefix entry:\n%s", joined)
	}
	if !strings.Contains(joined, `stale allowlist entry "exact.gone"`) {
		t.Errorf("expected the stale exact entry:\n%s", joined)
	}
	if strings.Contains(joined, `"live.*"`) {
		t.Errorf("a covering entry must not be reported stale:\n%s", joined)
	}
}

func TestScanUsageSkipsTestsAndVendoredDirs(t *testing.T) {
	root := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("web/src/page.tsx", `t("used.in.source")`)
	write("web/src/page.test.tsx", `t("used.only.in.test")`)
	write("web/src/node_modules/dep/index.js", `"vendored.key"`)
	write("internal/svc/svc.go", `const k = "used.in.go"`)
	write("internal/svc/svc_test.go", `const k = "used.only.in.go.test"`)
	write("internal/i18n/locales/en.json", `{"locale.key": "x"}`)
	write("cmd/i18ncheck/main.go", `// example.key.in.checker`)

	tokens, err := ScanUsage(root, DefaultScanDirs, DefaultScanExtensions)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"used.in.source", "used.in.go"} {
		if _, ok := tokens[want]; !ok {
			t.Errorf("expected %q to be found", want)
		}
	}
	for _, unwanted := range []string{"used.only.in.test", "vendored.key", "used.only.in.go.test", "locale.key", "example.key.in.checker"} {
		if _, ok := tokens[unwanted]; ok {
			t.Errorf("%q must not count as usage", unwanted)
		}
	}
}

// TestRepositoryCatalogHasNoDeadKeys runs the guard against the real
// repository so `go test ./...` fails as soon as a key becomes dead.
func TestRepositoryCatalogHasNoDeadKeys(t *testing.T) {
	root := filepath.Join("..", "..")
	if _, err := os.Stat(filepath.Join(root, "web", "src")); err != nil {
		t.Skip("web sources are not available")
	}
	entries, err := loadAllowlist("dynamic-prefixes.txt")
	if err != nil {
		t.Fatal(err)
	}
	tokens, err := ScanUsage(root, DefaultScanDirs, DefaultScanExtensions)
	if err != nil {
		t.Fatal(err)
	}
	keys := repositoryKeys(t)
	if problems := FindUnused(keys, tokens, entries); len(problems) > 0 {
		t.Fatalf("catalog has %d problem(s), first: %s", len(problems), problems[0])
	}
}

func repositoryKeys(t *testing.T) []string {
	t.Helper()
	store, err := i18n.NewStore()
	if err != nil {
		t.Fatalf("load catalog: %v", err)
	}
	return store.Keys()
}
