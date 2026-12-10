// Command i18ncheck verifies the message catalog.
//
// It enforces two properties:
//
//  1. Every locale has exactly the same set of keys. The backend renders
//     messages from the same catalog the frontend downloads, so a key that
//     exists in one locale but not another would show up as a raw identifier
//     to a reader in that language.
//  2. No key is dead. A key is "used" when its exact text appears in the
//     non-test source of the web frontend, the Go backend, or the SQL files,
//     or when it is covered by an explicit entry of the dynamic allowlist
//     (dynamic-prefixes.txt) for keys that are assembled at runtime.
//
// The unused-key guard replaces the old hard-coded blacklist of plugin
// prefixes: the core catalog may only hold keys the core actually consumes,
// whatever feature they once belonged to.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"

	"github.com/bushixiucai/urmail/internal/i18n"
)

func main() {
	root := flag.String("root", ".", "repository root to scan for key usage")
	allowlistPath := flag.String("allowlist", "", "dynamic prefix allowlist (default <root>/cmd/i18ncheck/dynamic-prefixes.txt)")
	flag.Parse()

	store, err := i18n.NewStore()
	if err != nil {
		fmt.Fprintf(os.Stderr, "i18ncheck: %v\n", err)
		os.Exit(1)
	}

	locales := store.Locales()
	if len(locales) == 0 {
		fmt.Fprintln(os.Stderr, "i18ncheck: no locales found")
		os.Exit(1)
	}

	catalogs := make(map[string]map[string]string, len(locales))
	for _, locale := range locales {
		catalogs[locale] = store.Raw(locale)
	}
	reference := store.Keys()

	problems := CheckConsistency(locales, catalogs, reference)

	path := *allowlistPath
	if path == "" {
		path = filepath.Join(*root, "cmd", "i18ncheck", "dynamic-prefixes.txt")
	}
	entries, err := loadAllowlist(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "i18ncheck: %v\n", err)
		os.Exit(1)
	}

	tokens, err := ScanUsage(*root, DefaultScanDirs, DefaultScanExtensions)
	if err != nil {
		fmt.Fprintf(os.Stderr, "i18ncheck: scan: %v\n", err)
		os.Exit(1)
	}
	problems = append(problems, FindUnused(reference, tokens, entries)...)

	if len(problems) > 0 {
		for _, problem := range problems {
			fmt.Println(problem)
		}
		fmt.Fprintf(os.Stderr, "i18ncheck: failed; %d key(s) checked, %d problem(s)\n", len(reference), len(problems))
		os.Exit(1)
	}

	fmt.Printf("i18ncheck: %d locales, %d keys, all consistent and in use\n", len(locales), len(reference))
}

func loadAllowlist(path string) ([]AllowEntry, error) {
	file, err := os.Open(path) // #nosec G304 -- The operator selects the local allowlist file.
	if err != nil {
		return nil, fmt.Errorf("open allowlist: %w", err)
	}
	defer func() { _ = file.Close() }()
	return readAllowlist(file, path)
}

func readAllowlist(r io.Reader, name string) ([]AllowEntry, error) {
	raw, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("read allowlist %s: %w", name, err)
	}
	entries, err := ParseAllowlist(string(raw))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return entries, nil
}

// CheckConsistency reports keys that are missing from, or unknown to, a
// locale relative to the union of all locales (reference).
func CheckConsistency(locales []string, catalogs map[string]map[string]string, reference []string) []string {
	referenceSet := make(map[string]bool, len(reference))
	for _, key := range reference {
		referenceSet[key] = true
	}

	var problems []string
	for _, locale := range locales {
		messages := catalogs[locale]

		var missing, extra []string
		for _, key := range reference {
			if _, ok := messages[key]; !ok {
				missing = append(missing, key)
			}
		}
		for key := range messages {
			if !referenceSet[key] {
				extra = append(extra, key)
			}
		}
		sort.Strings(missing)
		sort.Strings(extra)
		problems = slices.Grow(problems, len(missing)+len(extra))

		for _, key := range missing {
			problems = append(problems, fmt.Sprintf("%s: missing key %q", locale, key))
		}
		for _, key := range extra {
			problems = append(problems, fmt.Sprintf("%s: unknown key %q", locale, key))
		}
	}
	return problems
}
