package theme

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"strings"
	"testing"
)

func TestSanitizeThemeCSSAccepts(t *testing.T) {
	const s = `[data-urmail-skin="active"]`
	good := map[string]string{
		"scoped rule":        s + ` .card { color: red; }`,
		"unquoted attr":      `[data-urmail-skin=active] .x{color:red}`,
		"root scoped":        `:root[data-urmail-skin="active"] { --um-ground: #fff; }`,
		"root class scoped":  `:root.dark[data-urmail-skin="active"], ` + s + `.dark, ` + s + ` .dark { --a: 1; }`,
		"selector list":      s + ` a, ` + s + ` b > c ~ d { margin: 0 }`,
		"relative url":       s + ` .a { background: url(img/bg.png); }`,
		"quoted rel url":     s + ` .a { background: url("img/bg.png?v=1#x"); }`,
		"fragment url":       s + ` .a { mask: url(#m); }`,
		"data png":           s + ` .a { background: url(data:image/png;base64,AAAA); }`,
		"data font":          `@font-face { font-family: X; src: url(data:font/woff2;base64,AAAA) format("woff2"); }`,
		"local font face":    `@font-face { font-family: X; src: local("Inter"), url("fonts/inter.woff2") format("woff2"); }`,
		"media":              `@media (min-width: 600px) { ` + s + ` .a { color: red } }`,
		"supports":           `@supports (display: grid) { ` + s + ` .a { display: grid } }`,
		"layer block":        `@layer theme { ` + s + ` .a { color: red } }`,
		"layer statement":    `@layer reset, theme;`,
		"container":          `@container (min-width: 10px) { ` + s + ` .a { color: red } }`,
		"keyframes":          `@keyframes spin { from { opacity: 0 } 50% { opacity: .5 } to { opacity: 1 } }`,
		"vendor keyframes":   `@-webkit-keyframes spin { from { opacity: 0 } to { opacity: 1 } }`,
		"charset":            `@charset "utf-8"; ` + s + ` a{color:red}`,
		"comments":           `/* hello */ ` + s + ` /* x */ a { color: red; /* c */ }`,
		"custom prop braces": s + ` { --x: { a: b }; color: red }`,
		"has presence":       s + ` .a:has([data-x]) { color: red }`,
		"stray semicolon":    s + ` a { color: red };`,
		"data attr prefix":   s + ` [data-slot="card"] { color: red }`,
		"string with url":    s + ` a::before { content: "url(https://x)"; }`,
		"empty":              ``,
		"attr no url":        s + ` a::before { content: attr(title); }`,
		"image-set local":    s + ` a { background: image-set("a.png" 1x, url(b.png) 2x); }`,
		"escaped scope":      `[data-urmail-skin="\61 ctive"] a { color: red }`,
	}
	for name, css := range good {
		t.Run(name, func(t *testing.T) {
			if err := SanitizeThemeCSS([]byte(css)); err != nil {
				t.Fatalf("expected accept, got %v", err)
			}
		})
	}
}

func TestSanitizeThemeCSSRejects(t *testing.T) {
	const s = `[data-urmail-skin="active"]`
	bad := map[string]string{
		// @import in all disguises
		"import plain":        `@import "x.css";`,
		"import upper":        `@IMPORT url(x.css);`,
		"import escape":       `@\69mport "x.css";`,
		"import escape hex":   `@\000069mport "x.css";`,
		"import comment":      `/* c */ @import url(x.css);`,
		"namespace":           `@namespace url(http://x);`,
		"import in block":     s + ` a { @import "x"; }`,
		"unknown at-rule":     `@page { margin: 0 }`,
		"scope at-rule":       `@scope (.a) { a { color: red } }`,
		"font-feature-values": `@font-feature-values X { }`,
		// external urls in all disguises
		"url https":            s + ` a { background: url(https://evil.test/x.png) }`,
		"url quoted https":     s + ` a { background: url("https://evil.test/x.png") }`,
		"url escaped scheme":   s + ` a { background: url(\68ttps://evil.test/x.png) }`,
		"url escaped quoted":   s + ` a { background: url("\68ttps://evil.test/x.png") }`,
		"url hex escape":       s + ` a { background: url("\000068ttps://evil.test/x.png") }`,
		"url protocol rel":     s + ` a { background: url(//evil.test/x.png) }`,
		"url protocol rel esc": s + ` a { background: url("\2f/evil.test/x.png") }`,
		"url backslash":        s + ` a { background: url("\\evil.test\\x.png") }`,
		"url javascript":       s + ` a { background: url("javascript:alert(1)") }`,
		"url javascript tab":   s + " a { background: url(\"java\tscript:alert(1)\") }",
		"url javascript upper": s + ` a { background: url(JaVaScRiPt:alert(1)) }`,
		"url absolute path":    s + ` a { background: url(/api/v1/secret) }`,
		"url traversal":        s + ` a { background: url(../../x.png) }`,
		"url traversal enc":    s + ` a { background: url(%2e%2e/x.png) }`,
		"url http":             s + ` a { background: url(http://evil.test) }`,
		"url ftp":              s + ` a { background: url(ftp://evil.test) }`,
		"url blob":             s + ` a { background: url(blob:https://x/y) }`,
		"data svg":             s + ` a { background: url(data:image/svg+xml;base64,AAAA) }`,
		"data html":            s + ` a { background: url(data:text/html,<b>) }`,
		"data js":              s + ` a { background: url(data:application/javascript,alert(1)) }`,
		"data png no comma":    s + ` a { background: url(data:image/png) }`,
		"escaped function":     s + ` a { background: \75rl(https://evil.test/x.png) }`,
		"escaped function q":   s + ` a { background: \75rl("https://evil.test/x.png") }`,
		"uppercase URL":        s + ` a { background: URL(https://evil.test/x.png) }`,
		"comment in url":       s + ` a { background: url(/**/https://evil.test/x.png) }`,
		"bad url token":        s + ` a { background: url(a"b) }`,
		"cursor url":           s + ` a { cursor: url(https://evil.test/c.cur), auto }`,
		"custom prop url":      s + ` { --bg: url(https://evil.test/x.png) }`,
		"list-style url":       s + ` a { list-style-image: url(//evil.test/x.png) }`,
		"font-face external":   `@font-face { font-family: X; src: url(https://evil.test/f.woff2) }`,
		"font-face protocol":   `@font-face { font-family: X; src: url("//evil.test/f.woff2") }`,
		"src() function":       s + ` a { background: src("https://evil.test/x.png") }`,
		"image-set external":   s + ` a { background: image-set("https://evil.test/a.png" 1x) }`,
		"image-set webkit":     s + ` a { background: -webkit-image-set("//evil.test/a.png" 1x) }`,
		"image-set escaped":    s + ` a { background: image-set("\68ttps://evil.test/a.png" 1x) }`,
		"image-set url":        s + ` a { background: image-set(url(https://evil.test/a.png) 1x) }`,
		"image-set var":        s + ` { --u: "https://evil.test/a.png"; background: image-set(var(--u) 1x) }`,
		"image function":       s + ` a { background: image("https://evil.test/a.png") }`,
		"cross-fade":           s + ` a { background: cross-fade(url(https://evil.test/a.png), url(b.png), 50%) }`,
		"attr with url":        s + ` a { background: image-set(attr(data-x) 1x) }`,
		"attr url type":        s + ` a { background: attr(data-x url) }`,
		"attr plus url":        s + ` a { background: url(a.png), attr(data-x) }`,
		// script-ish constructs
		"expression":         s + ` a { width: expression(alert(1)) }`,
		"expression escaped": s + ` a { width: \65xpression(alert(1)) }`,
		"behavior":           s + ` a { behavior: url(x.htc) }`,
		"behavior escaped":   s + ` a { \62 ehavior: x }`,
		"moz-binding":        s + ` a { -moz-binding: url(x) }`,
		// selector scoping
		"bare element":     `header { color: red }`,
		"bare class":       `.card { color: red }`,
		"bare root":        `:root { --a: 1 }`,
		"star":             `* { color: red }`,
		"slot only":        `[data-slot="card"] { color: red }`,
		"body":             `body { margin: 0 }`,
		"second unscoped":  s + ` a, b { color: red }`,
		"scope inside not": `:not(` + s + `) a { color: red }`,
		"scope after desc": `.x ` + s + ` a { color: red }`,
		"wrong value":      `[data-urmail-skin="other"] a { color: red }`,
		"unscoped media":   `@media (min-width: 1px) { header { color: red } }`,
		"unscoped layer":   `@layer x { header { color: red } }`,
		"unscoped support": `@supports (display:grid) { .a { color: red } }`,
		"unscoped contain": `@container (min-width:1px) { .a { color: red } }`,
		"deep unscoped":    `@media (a:b) { @supports (c:d) { .a { color: red } } }`,
		"sibling combo":    s + ` ~ .x { color: red }`,
		"adjacent combo":   s + ` + .x { color: red }`,
		"nested rule":      s + ` a { color: red; .b { color: blue } }`,
		"nested media":     s + ` a { @media (a:b) { color: red } }`,
		"keyframes nested": `@keyframes x { @media (a:b) { from { opacity: 0 } } }`,
		"keyframes junk":   `@keyframes x { .a { opacity: 0 } }`,
		// value-probing selectors
		"attr value":       s + ` input[value^="a"] { color: red }`,
		"attr value esc":   s + ` input[\76 alue^="a"] { color: red }`,
		"attr value upper": s + ` input[VALUE$="a"] { color: red }`,
		"attr href":        s + ` a[href*="evil"] { color: red }`,
		"attr src":         s + ` img[src] { color: red }`,
		"attr ns":          s + ` a[*|href] { color: red }`,
		"has attr value":   s + ` .a:has([data-x="y"]) { color: red }`,
		"has attr prefix":  s + ` .a:has(b[data-x^="y"]) { color: red }`,
		// lexical problems
		"unterminated comment": s + ` a { color: red } /* oops`,
		"unterminated string":  s + ` a { content: "oops }`,
		"newline in string":    s + " a { content: \"oo\nps\" }",
		"unbalanced":           s + ` a { color: red`,
		"stray close":          s + ` a { color: red } }`,
		"invalid escape":       s + " a { color: \\\n }",
		"invalid utf8":         s + " a { content: \"\xff\" }",
		"malformed rule":       s + ` a`,
	}
	for name, css := range bad {
		t.Run(name, func(t *testing.T) {
			err := SanitizeThemeCSS([]byte(css))
			if err == nil {
				t.Fatalf("expected rejection for %q", css)
			}
			if !errors.Is(err, ErrThemeCSS) || !errors.Is(err, ErrSkinScriptForbidden) || !errors.Is(err, ErrInvalidPackage) {
				t.Fatalf("rejection must wrap ErrThemeCSS/ErrSkinScriptForbidden/ErrInvalidPackage, got %v", err)
			}
		})
	}
}

func TestSanitizeThemeCSSErrorMessagesAreActionable(t *testing.T) {
	err := SanitizeThemeCSS([]byte(`header { color: red }`))
	if err == nil || !strings.Contains(err.Error(), `[data-urmail-skin="active"]`) || !strings.Contains(err.Error(), "header") {
		t.Fatalf("scope error should name the selector and required prefix, got %v", err)
	}
	err = SanitizeThemeCSS([]byte(`[data-urmail-skin="active"] a { background: url(https://evil.test/x.png) }`))
	if err == nil || !strings.Contains(err.Error(), "https://evil.test/x.png") {
		t.Fatalf("url error should name the url, got %v", err)
	}
}

func TestSanitizeThemeCSSSizeLimit(t *testing.T) {
	big := strings.Repeat("a", maxThemeCSSBytes+1)
	if err := SanitizeThemeCSS([]byte(big)); err == nil {
		t.Fatal("expected oversize stylesheet to be rejected")
	}
}

func TestSanitizeThemeCSSEscapedScopeCannotForgeBraces(t *testing.T) {
	// "\7d" is an identifier character, not "}" -- it must not close the block
	// and let an unscoped rule slip through.
	css := `[data-urmail-skin="active"] a { color: red\7d header{color:blue} }`
	// Whatever the verdict, an unscoped `header` rule must never be accepted
	// as a top-level rule; here it stays inside the declaration value and the
	// stylesheet is rejected as a nested rule.
	if err := SanitizeThemeCSS([]byte(css)); err == nil {
		t.Fatal("escaped brace must not smuggle a nested/unscoped rule")
	}
}

func TestThemeCSSNamePrefix(t *testing.T) {
	for id, want := range map[string]string{
		"frost":        "frost-",
		"My_Theme.2":   "my_theme-2-",
		"  Nordic  ":   "nordic-",
		"":             "",
		"---":          "",
		"a/b":          "a-b-",
		"theme-id-001": "theme-id-001-",
	} {
		if got := ThemeCSSNamePrefix(id); got != want {
			t.Errorf("ThemeCSSNamePrefix(%q) = %q, want %q", id, got, want)
		}
	}
}

func TestSanitizeThemeCSSForTheme_GlobalNamespace(t *testing.T) {
	const scope = `[data-urmail-skin="active"]`
	accept := map[string]string{
		"prefixed keyframes":      `@keyframes frost-spin { from { opacity: 0 } to { opacity: 1 } }`,
		"prefixed vendor kf":      `@-webkit-keyframes frost-spin { from { opacity: 0 } to { opacity: 1 } }`,
		"prefixed keyframes str":  `@keyframes "frost-fade" { from { opacity: 0 } to { opacity: 1 } }`,
		"prefixed in media":       `@media (min-width: 1px) { @keyframes frost-in { from { opacity: 0 } } }`,
		"prefixed font ident":     `@font-face { font-family: frost-sans; src: url("fonts/a.woff2") format("woff2"); }`,
		"prefixed font string":    `@font-face { font-family: "frost-sans"; src: url("fonts/a.woff2"); }`,
		"prefixed font multiword": `@font-face { font-family: frost-ui sans; src: url("fonts/a.woff2"); }`,
		"case-insensitive prefix": `@keyframes Frost-Spin { from { opacity: 0 } }`,
		"no globals":              scope + ` a { color: red }`,
		"font-family usage":       scope + ` a { font-family: Inter, sans-serif; animation: spin 1s }`,
	}
	for name, css := range accept {
		if err := sanitizeThemeCSS([]byte(css), "frost", true); err != nil {
			t.Errorf("%s: unexpected rejection: %v", name, err)
		}
	}
	reject := map[string]string{
		"core keyframes":       `@keyframes spin { from { opacity: 0 } to { opacity: 1 } }`,
		"vendor core keyframe": `@-webkit-keyframes spin { from { opacity: 0 } }`,
		"other theme prefix":   `@keyframes nordic-spin { from { opacity: 0 } }`,
		"bare prefix word":     `@keyframes frostbite { from { opacity: 0 } }`,
		"core keyframes media": `@media (min-width: 1px) { @keyframes spin { from { opacity: 0 } } }`,
		"escaped name":         `@keyframes \73pin { from { opacity: 0 } }`,
		"core font":            `@font-face { font-family: Inter; src: url("fonts/a.woff2"); }`,
		"frost word no hyphen": `@font-face { font-family: "Frost Sans"; src: url("fonts/a.woff2"); }`,
		"core font string":     `@font-face { font-family: "Inter"; src: url("fonts/a.woff2"); }`,
		"second family":        `@font-face { font-family: frost-a; font-family: Inter; src: url("fonts/a.woff2"); }`,
		"family list":          `@font-face { font-family: frost-a, Inter; src: url("fonts/a.woff2"); }`,
		"family var":           `@font-face { font-family: var(--x); src: url("fonts/a.woff2"); }`,
	}
	for name, css := range reject {
		err := sanitizeThemeCSS([]byte(css), "frost", true)
		if err == nil {
			t.Errorf("%s: expected rejection", name)
			continue
		}
		if !errors.Is(err, ErrThemeCSS) {
			t.Errorf("%s: error must wrap ErrThemeCSS: %v", name, err)
		}
	}

	// The error is actionable: it names the offending name and the prefix.
	err := sanitizeThemeCSS([]byte(`@keyframes spin { from { opacity: 0 } }`), "frost", true)
	if err == nil || !strings.Contains(err.Error(), `"spin"`) || !strings.Contains(err.Error(), `"frost-"`) {
		t.Errorf("error must mention name and prefix, got %v", err)
	}

	// Without a theme identity the plain gatekeeper rules apply (no namespace).
	if err := SanitizeThemeCSS([]byte(`@keyframes spin { from { opacity: 0 } }`)); err != nil {
		t.Errorf("SanitizeThemeCSS must stay namespace-agnostic: %v", err)
	}
	if err := SanitizeThemeCSSForTheme([]byte(`@keyframes spin { from { opacity: 0 } }`), ""); err != nil {
		t.Errorf("empty theme id must skip the namespace rule: %v", err)
	}
}

func TestSanitizeThemeCSSForTheme_WarnModeDoesNotReject(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(prev)

	css := `@keyframes spin { from { opacity: 0 } } @font-face { font-family: Inter; src: url("fonts/a.woff2"); }`
	if err := sanitizeThemeCSS([]byte(css), "frost", false); err != nil {
		t.Fatalf("warn mode must not reject: %v", err)
	}
	logged := buf.String()
	if !strings.Contains(logged, "spin") || !strings.Contains(logged, "Inter") || !strings.Contains(logged, "frost-") {
		t.Fatalf("warn mode must log both violations, got %q", logged)
	}
	// Structural violations are still rejected in warn mode.
	if err := sanitizeThemeCSS([]byte(`header { display: none }`), "frost", false); err == nil {
		t.Fatal("warn mode must keep the other CSS rules strict")
	}
}

func TestEnforceThemeCSSNamespaceDefaultsToReject(t *testing.T) {
	if !enforceThemeCSSNamespace {
		t.Fatal("namespace enforcement is expected to be strict for this release")
	}
	if err := SanitizeThemeCSSForTheme([]byte(`@keyframes spin { from { opacity: 0 } }`), "frost"); err == nil {
		t.Fatal("SanitizeThemeCSSForTheme must reject unprefixed keyframes")
	}
}

// The official Frost stylesheet must satisfy the strict namespace rule.
func TestFrostThemeCSSSatisfiesNamespaceRule(t *testing.T) {
	raw, err := os.ReadFile("../../../../../themes/frost/assets/theme.css")
	if err != nil {
		t.Skipf("frost stylesheet not available: %v", err)
	}
	if err := SanitizeThemeCSSForTheme(raw, "frost"); err != nil {
		t.Fatalf("frost theme.css must pass the strict gatekeeper: %v", err)
	}
}
