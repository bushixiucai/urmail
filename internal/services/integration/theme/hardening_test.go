package theme

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

// corruptRowStore wraps memoryThemeStore and simulates undecodable rows the
// way PGStore reports them: ListThemes yields a disabled_corrupt placeholder,
// GetTheme returns a CorruptThemeError.
type corruptRowStore struct {
	*memoryThemeStore
	corrupt   map[string]string // id -> reason
	marked    map[string]string
	failState map[string]bool // ids whose SetThemeCompatState fails
}

func newCorruptRowStore() *corruptRowStore {
	return &corruptRowStore{
		memoryThemeStore: newMemoryThemeStore(),
		corrupt:          map[string]string{},
		marked:           map[string]string{},
		failState:        map[string]bool{},
	}
}

func (c *corruptRowStore) ListThemes(ctx context.Context) ([]ThemeRecord, error) {
	out, _ := c.memoryThemeStore.ListThemes(ctx)
	for id, reason := range c.corrupt {
		e := &CorruptThemeError{ThemeID: id, Record: ThemeRecord{ID: id, Status: StatusRunning}, Err: errors.New(reason)}
		out = append(out, e.AsRecord())
	}
	return out, nil
}

func (c *corruptRowStore) GetTheme(ctx context.Context, id string) (ThemeRecord, error) {
	if reason, ok := c.corrupt[id]; ok {
		return ThemeRecord{}, &CorruptThemeError{ThemeID: id, Err: errors.New(reason)}
	}
	return c.memoryThemeStore.GetTheme(ctx, id)
}

func (c *corruptRowStore) MarkThemeCorrupt(_ context.Context, id, reason string) error {
	c.marked[id] = reason
	return nil
}

func (c *corruptRowStore) SetThemeCompatState(ctx context.Context, id, status string, rep *contracts.CompatibilityReport, core string, was bool) (ThemeRecord, error) {
	if c.failState[id] {
		return ThemeRecord{}, errors.New("boom")
	}
	return c.memoryThemeStore.SetThemeCompatState(ctx, id, status, rep, core, was)
}

type recordingHooks struct {
	alerts []string
	audits []string
}

func (h *recordingHooks) UpsertAlert(_ context.Context, key, _ string, _ string, _ any) error {
	h.alerts = append(h.alerts, key)
	return nil
}
func (h *recordingHooks) ResolveAlert(context.Context, string) error { return nil }
func (h *recordingHooks) WriteAuditLog(_ context.Context, action, target string, _ any) error {
	h.audits = append(h.audits, action+":"+target)
	return nil
}

func TestReconcileThemesToleratesCorruptRows(t *testing.T) {
	ctx := context.Background()
	store := newCorruptRowStore()
	svc := NewService(store)
	svc.SetCoreVersion("1.0.0")

	pubB64, priv, _ := GeneratePublisherKeypair()
	store.trustedPublishers["studio"] = TrustedPublisherRecord{Publisher: "studio", PublicKeyB64: pubB64}
	good := buildSignedAppTheme(t, "good-theme", "1.0.0", "studio", "^1.0.0", "^1.0.0", "^1.0.0", priv)
	if _, err := svc.InstallPackage(ctx, good, false); err != nil {
		t.Fatalf("install good theme: %v", err)
	}

	store.corrupt["broken-theme"] = "unmarshal manifest: invalid character"
	domainID := int64(9)
	store.assignments[assignmentKey(ScopePlatform, nil)] = ThemeAssignmentRecord{Scope: ScopePlatform, ThemeID: "broken-theme"}
	store.assignments[assignmentKey(ScopeDomain, &domainID)] = ThemeAssignmentRecord{Scope: ScopeDomain, DomainID: &domainID, ThemeID: "broken-theme"}

	hooks := &recordingHooks{}
	res, err := svc.ReconcileThemes(ctx, svc.CoreContracts(), hooks)
	if err != nil {
		t.Fatalf("ReconcileThemes must never fail on corrupt rows: %v", err)
	}
	if len(res.CorruptIDs) != 1 || res.CorruptIDs[0] != "broken-theme" {
		t.Fatalf("expected broken-theme reported corrupt, got %+v", res)
	}
	if _, ok := store.marked["broken-theme"]; !ok {
		t.Fatal("corrupt row must be persisted as disabled_corrupt via CorruptThemeMarker")
	}
	for _, key := range []string{assignmentKey(ScopePlatform, nil), assignmentKey(ScopeDomain, &domainID)} {
		if got := store.assignments[key].ThemeID; got != BuiltinDefaultID {
			t.Fatalf("assignment %s must fall back to builtin-default, got %q", key, got)
		}
	}
	if len(hooks.alerts) != 1 || hooks.alerts[0] != "theme_corrupt:broken-theme" {
		t.Fatalf("expected corrupt alert, got %v", hooks.alerts)
	}
	if len(hooks.audits) != 1 || hooks.audits[0] != "theme.auto_disabled_corrupt:broken-theme" {
		t.Fatalf("expected corrupt audit entry, got %v", hooks.audits)
	}
	if rec, err := svc.GetTheme(ctx, "good-theme"); err != nil || rec.Status == StatusDisabledCorrupt {
		t.Fatalf("healthy theme must be untouched: %+v err=%v", rec, err)
	}
}

func TestReconcileThemesToleratesPerThemeErrors(t *testing.T) {
	ctx := context.Background()
	store := newCorruptRowStore()
	svc := NewService(store)
	svc.SetCoreVersion("1.0.0")
	pubB64, priv, _ := GeneratePublisherKeypair()
	store.trustedPublishers["studio"] = TrustedPublisherRecord{Publisher: "studio", PublicKeyB64: pubB64}
	for _, id := range []string{"aaa-theme", "bbb-theme"} {
		if _, err := svc.InstallPackage(ctx, buildSignedAppTheme(t, id, "1.0.0", "studio", "^1.0.0", "^1.0.0", "^1.0.0", priv), false); err != nil {
			t.Fatal(err)
		}
		if err := svc.AssignTheme(ctx, ScopeDomain, ptr(int64(len(id))), id); err != nil {
			t.Fatal(err)
		}
	}
	// Core 2.x makes both incompatible; state persistence fails for one of them.
	coreV2 := contracts.CurrentCoreContracts("2.0.0")
	coreV2.WebmailAPI = "2.0.0"
	store.failState["aaa-theme"] = true

	res, err := svc.ReconcileThemes(ctx, coreV2, nil)
	if err != nil {
		t.Fatalf("per-theme failures must not be fatal: %v", err)
	}
	if len(res.Errors) != 1 || !strings.Contains(res.Errors[0], "aaa-theme") {
		t.Fatalf("expected the aaa-theme failure to be reported, got %v", res.Errors)
	}
	if len(res.DisabledIDs) != 1 || res.DisabledIDs[0] != "bbb-theme" {
		t.Fatalf("bbb-theme must still be disabled after aaa-theme failed, got %+v", res)
	}
}

func ptr[T any](v T) *T { return &v }

func TestResolveThemeForDomainCorruptThemeFallsBack(t *testing.T) {
	ctx := context.Background()
	store := newCorruptRowStore()
	svc := NewService(store)
	if err := svc.EnsureBuiltinThemes(ctx); err != nil {
		t.Fatal(err)
	}
	store.corrupt["broken-theme"] = "bad json"
	store.assignments[assignmentKey(ScopePlatform, nil)] = ThemeAssignmentRecord{Scope: ScopePlatform, ThemeID: "broken-theme"}

	res, err := svc.ResolveThemeForDomain(ctx, 0, false)
	if err != nil {
		t.Fatalf("corrupt assigned theme must fall back, not error: %v", err)
	}
	if res.ID != BuiltinDefaultID || !res.Fallback {
		t.Fatalf("expected builtin-default fallback, got %+v", res)
	}
	if err := svc.AssignTheme(ctx, ScopePlatform, nil, "broken-theme"); !errors.Is(err, ErrThemeCorrupt) {
		t.Fatalf("assigning a corrupt theme must fail with ErrThemeCorrupt, got %v", err)
	}
}

func TestThemeDeliverable(t *testing.T) {
	svc := NewService(newMemoryThemeStore())
	svc.SetCoreVersion("1.0.0")
	ok := ThemeRecord{ID: "ok-theme", Status: StatusRunning, Manifest: ThemeManifest{SchemaVersion: 2, Compatibility: &ThemeCompatibilityManifest{WebmailAPI: "^1.0.0", UrmailVersion: "*"}}}
	if !svc.ThemeDeliverable(ok) {
		t.Fatal("compatible running theme must be deliverable")
	}
	for _, st := range []string{StatusDisabledCorrupt, StatusDisabledIncompatible} {
		bad := ok
		bad.Status = st
		if svc.ThemeDeliverable(bad) {
			t.Fatalf("%s theme must not be deliverable", st)
		}
	}
	future := ok
	future.Manifest.Compatibility = &ThemeCompatibilityManifest{WebmailAPI: "^1.0.0", UrmailVersion: "*", UIContract: contracts.CurrentUIContract + 1}
	if svc.ThemeDeliverable(future) {
		t.Fatal("theme requiring a newer ui_contract must not be deliverable")
	}
	if !svc.ThemeDeliverable(ThemeRecord{ID: BuiltinDefaultID}) {
		t.Fatal("built-in theme is always deliverable")
	}
}

func buildThemeWithUIContract(t *testing.T, id, version string, uiContract int, css string, priv ed25519.PrivateKey) []byte {
	t.Helper()
	m := ThemeManifest{
		SchemaVersion: 2, Kind: "theme", ID: id, Name: id, Version: version, Publisher: "studio",
		Compatibility: &ThemeCompatibilityManifest{WebmailAPI: "^1.0.0", UrmailVersion: "*", UIContract: uiContract},
		Stylesheets:   []string{"assets/theme.css"},
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	b, _, _, err := PackThemeArchive(ThemeArchive{
		ManifestRaw: raw,
		AssetFiles:  map[string][]byte{"theme.css": []byte(css)},
	}, priv)
	if err != nil {
		t.Fatalf("PackThemeArchive: %v", err)
	}
	return b
}

func TestInstallRejectsNewerUIContract(t *testing.T) {
	ctx := context.Background()
	store := newMemoryThemeStore()
	svc := NewService(store)
	svc.SetCoreVersion("1.0.0")
	pubB64, priv, _ := GeneratePublisherKeypair()
	store.trustedPublishers["studio"] = TrustedPublisherRecord{Publisher: "studio", PublicKeyB64: pubB64}
	css := `[data-urmail-skin="active"] a{color:red}`

	if _, err := svc.InstallPackage(ctx, buildThemeWithUIContract(t, "ui-ok", "1.0.0", 1, css, priv), false); err != nil {
		t.Fatalf("ui_contract=1 must install: %v", err)
	}
	if _, err := svc.InstallPackage(ctx, buildThemeWithUIContract(t, "ui-undeclared", "1.0.0", 0, css, priv), false); err != nil {
		t.Fatalf("undeclared ui_contract must install: %v", err)
	}
	_, err := svc.InstallPackage(ctx, buildThemeWithUIContract(t, "ui-future", "1.0.0", contracts.CurrentUIContract+1, css, priv), false)
	var compat *ThemeCompatibilityError
	if !errors.As(err, &compat) {
		t.Fatalf("expected ThemeCompatibilityError for future ui_contract, got %v", err)
	}
	found := false
	for _, f := range compat.Report.FailedContracts {
		if f.Kind == "ui_contract" {
			found = true
		}
	}
	if !found {
		t.Fatalf("report must mention ui_contract: %+v", compat.Report)
	}
}

func TestParseManifestUIContract(t *testing.T) {
	base := `{"schema_version": 2,"kind":"theme","id":"a-theme","version":"1.0.0","compatibility":{"webmail_api":"^1.0.0","ui_contract":%s}}`
	m, err := ParseThemeManifest([]byte(fmt.Sprintf(base, "2")))
	if err != nil {
		t.Fatalf("ui_contract=2 must parse (unknown fields are rejected, this one is declared): %v", err)
	}
	if m.EffectiveCompatibility().UIContract != 2 {
		t.Fatalf("EffectiveCompatibility must carry ui_contract, got %+v", m.EffectiveCompatibility())
	}
	if _, err := ParseThemeManifest([]byte(fmt.Sprintf(base, "-1"))); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("negative ui_contract must be invalid, got %v", err)
	}
	if _, err := ParseThemeManifest([]byte(fmt.Sprintf(base, `"1"`))); err == nil {
		t.Fatal("string ui_contract must be rejected")
	}
}

func TestInstallSameVersionDifferentDigestRejected(t *testing.T) {
	ctx := context.Background()
	store := newMemoryThemeStore()
	svc := NewService(store)
	svc.SetCoreVersion("1.0.0")
	pubB64, priv, _ := GeneratePublisherKeypair()
	store.trustedPublishers["studio"] = TrustedPublisherRecord{Publisher: "studio", PublicKeyB64: pubB64}

	cssA := `[data-urmail-skin="active"] a{color:red}`
	cssB := `[data-urmail-skin="active"] a{color:blue}`
	first, err := svc.InstallPackage(ctx, buildThemeWithUIContract(t, "same-ver", "1.0.0", 1, cssA, priv), false)
	if err != nil {
		t.Fatal(err)
	}
	// Idempotent: identical bytes install again.
	again, err := svc.InstallPackage(ctx, buildThemeWithUIContract(t, "same-ver", "1.0.0", 1, cssA, priv), false)
	if err != nil {
		t.Fatalf("same digest must be idempotent: %v", err)
	}
	if again.Digest != first.Digest {
		t.Fatalf("digest changed on idempotent install: %s vs %s", again.Digest, first.Digest)
	}
	// Overwrite attempt with different content under the same version.
	_, err = svc.InstallPackage(ctx, buildThemeWithUIContract(t, "same-ver", "1.0.0", 1, cssB, priv), false)
	if !errors.Is(err, ErrPackageVersionConflict) {
		t.Fatalf("same version + different digest must be rejected, got %v", err)
	}
	stored, _ := store.GetThemePackage(ctx, "same-ver", "1.0.0")
	if stored.Digest != first.Digest {
		t.Fatal("stored package must not have been overwritten")
	}
	// A new version is fine.
	if _, err := svc.InstallPackage(ctx, buildThemeWithUIContract(t, "same-ver", "1.0.1", 1, cssB, priv), false); err != nil {
		t.Fatalf("new version must install: %v", err)
	}
}

func TestInstallRejectsUnscopedCSS(t *testing.T) {
	ctx := context.Background()
	store := newMemoryThemeStore()
	svc := NewService(store)
	svc.SetCoreVersion("1.0.0")
	pubB64, priv, _ := GeneratePublisherKeypair()
	store.trustedPublishers["studio"] = TrustedPublisherRecord{Publisher: "studio", PublicKeyB64: pubB64}
	m := ThemeManifest{SchemaVersion: 2, Kind: "theme", ID: "unscoped", Name: "u", Version: "1.0.0", Publisher: "studio",
		Compatibility: &ThemeCompatibilityManifest{WebmailAPI: "^1.0.0", UrmailVersion: "*"}}
	raw, _ := json.Marshal(m)
	_, _, _, err := PackThemeArchive(ThemeArchive{ManifestRaw: raw, AssetFiles: map[string][]byte{"theme.css": []byte(`header{display:none}`)}}, priv)
	if !errors.Is(err, ErrThemeCSS) {
		t.Fatalf("unscoped CSS must be rejected at pack/install time, got %v", err)
	}
	// A package built elsewhere (raw tar) is rejected by Unpack as well.
	raw2 := rawTarGz(t, map[string][]byte{"manifest.json": raw, "assets/theme.css": []byte(`@import "x.css";`)}, []string{"manifest.json", "assets/theme.css"})
	if _, err := svc.InstallPackage(ctx, raw2, true); !errors.Is(err, ErrThemeCSS) {
		t.Fatalf("raw package with @import must be rejected, got %v", err)
	}
}

func TestNormalizeThemeID(t *testing.T) {
	for in, want := range map[string]string{
		"builtin-vellum":   "builtin-vellum", // the legacy alias is gone: it is an ordinary id now
		" builtin-vellum ": "builtin-vellum",
		" builtin-default": BuiltinDefaultID,
		"builtin-default":  BuiltinDefaultID,
		"frost":            "frost",
		"":                 "",
		"Builtin-Vellum-X": "Builtin-Vellum-X",
	} {
		if got := NormalizeThemeID(in); got != want {
			t.Errorf("NormalizeThemeID(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestValidateThemeOptionsLimits(t *testing.T) {
	custom := map[string]any{}
	for i := 0; i <= maxCustomOptionKeys; i++ {
		custom[fmt.Sprintf("k%03d", i)] = true
	}
	if _, err := ValidateThemeOptions(ThemeOptionsPayload{Custom: custom}); !errors.Is(err, ErrInvalidAppearance) {
		t.Fatalf("too many custom keys must be rejected, got %v", err)
	}
	// Size cap: tagline strings are individually small, so exceed the cap via custom values.
	big := map[string]any{}
	for i := 0; i < maxCustomOptionKeys; i++ {
		big[fmt.Sprintf("k%03d", i)] = strings.Repeat("a", 256)
	}
	if _, err := ValidateThemeOptions(ThemeOptionsPayload{Custom: big}); err != nil {
		t.Fatalf("under the cap must be accepted: %v", err)
	}
	if MaxThemeOptionsBytes != 64<<10 {
		t.Fatalf("options cap must be 64KiB, got %d", MaxThemeOptionsBytes)
	}
}

func TestValidateThemeOptionsForManifest(t *testing.T) {
	m := ThemeManifest{
		ConfigSchema: json.RawMessage(`{"type":"object","properties":{
			"accent":{"type":"string","enum":["red","blue"]},
			"cols":{"type":"integer","minimum":1,"maximum":4},
			"dense":{"type":"boolean"},
			"title":{"type":"string","maxLength":5}
		}}`),
		TokenBindings: map[string]ThemeTokenBinding{"glow": {CSSVar: "--um-glow"}},
	}
	good := []map[string]any{
		{"accent": "red", "cols": float64(2), "dense": true, "title": "abc"},
		{"glow": "#fff"},
	}
	for _, c := range good {
		if _, err := ValidateThemeOptionsForManifest(ThemeOptionsPayload{Custom: c}, m); err != nil {
			t.Errorf("expected accept for %v: %v", c, err)
		}
	}
	bad := []map[string]any{
		{"undeclared": "x"},
		{"accent": "green"},
		{"accent": true},
		{"cols": float64(9)},
		{"cols": float64(1.5)},
		{"cols": "2"},
		{"dense": "yes"},
		{"title": "toolong"},
	}
	for _, c := range bad {
		if _, err := ValidateThemeOptionsForManifest(ThemeOptionsPayload{Custom: c}, m); !errors.Is(err, ErrInvalidAppearance) {
			t.Errorf("expected rejection for %v, got %v", c, err)
		}
	}
	// No schema and no bindings: custom options are refused outright.
	if _, err := ValidateThemeOptionsForManifest(ThemeOptionsPayload{Custom: map[string]any{"x": "y"}}, ThemeManifest{}); !errors.Is(err, ErrInvalidAppearance) {
		t.Fatalf("custom options without a schema must be rejected, got %v", err)
	}
	if _, err := ValidateThemeOptionsForManifest(ThemeOptionsPayload{Radius: "sharp"}, ThemeManifest{}); err != nil {
		t.Fatalf("standard options need no schema: %v", err)
	}
}

func TestSanitizeSafeVisualURL(t *testing.T) {
	ok := []string{"/api/v1/appearance/assets/" + strings.Repeat("a", 64), "https://cdn.example.com/logo.png", "http://x.example/a.png", "/static/logo.png"}
	for _, u := range ok {
		if got := sanitizeSafeVisualURL(u); got != u {
			t.Errorf("expected %q to pass, got %q", u, got)
		}
	}
	bad := []string{"//evil.test/x.png", "///evil.test/x.png", "/\\evil.test/x.png", "\\\\evil.test\\x", "javascript:alert(1)", "data:image/png;base64,AAAA", "https://x/\"onerror=1", "/a b", "/a\nb", "ftp://x/y", "/a\x00b"}
	for _, u := range bad {
		if got := sanitizeSafeVisualURL(u); got != "" {
			t.Errorf("expected %q rejected, got %q", u, got)
		}
	}
}

func TestSanitizeTokenValueRejectsNewlines(t *testing.T) {
	for _, v := range []string{"red\nbackground:url(x)", "re\rd", "a\u2028b", "a\x00b", "a\x1bb"} {
		if _, ok := sanitizeTokenValue(v); ok {
			t.Errorf("token value %q must be rejected", v)
		}
	}
	for _, v := range []string{"#fff", "rgb(1, 2, 3)", "var(--um-ground)", "0 1px 2px rgba(0,0,0,.1)"} {
		if _, ok := sanitizeTokenValue(v); !ok {
			t.Errorf("token value %q must be accepted", v)
		}
	}
}
