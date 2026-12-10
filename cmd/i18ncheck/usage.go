package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// constStringPattern matches a `const NAME = "literal"` declaration (TypeScript,
// optionally annotated with `: string`, or Go).
var constStringPattern = regexp.MustCompile(`(?m)\bconst\s+([A-Za-z_][A-Za-z0-9_]*)\s*(?::\s*string\s*)?=\s*"([^"\n]*)"`)

// ResolveConstPrefixes rewrites `${NAME}` interpolations of same-file string
// constants into their literal value, so that a template such as
// `${KEY_PREFIX}.title` is seen as the key it builds. Only constants declared
// in the same file are resolved; anything else stays dynamic and belongs in
// the allowlist.
func ResolveConstPrefixes(text string) string {
	matches := constStringPattern.FindAllStringSubmatch(text, -1)
	if len(matches) == 0 || !strings.Contains(text, "${") {
		return text
	}
	for _, match := range matches {
		text = strings.ReplaceAll(text, "${"+match[1]+"}", match[2])
	}
	return text
}

// DefaultScanDirs are the roots, relative to the repository root, that may
// consume catalog keys.
var DefaultScanDirs = []string{"web/src", "web/packages", "internal", "cmd", "migrations"}

// DefaultScanExtensions are the source file types searched for key usage.
var DefaultScanExtensions = []string{".ts", ".tsx", ".js", ".jsx", ".go", ".sql"}

var skipDirs = map[string]bool{
	"node_modules": true,
	"dist":         true,
	"locales":      true,
	"testdata":     true,
	"__tests__":    true,
	".git":         true,
}

// isTestFile reports whether a file only exercises keys instead of consuming
// them. Test fixtures must not keep an otherwise dead key alive.
func isTestFile(name string) bool {
	if strings.HasSuffix(name, "_test.go") {
		return true
	}
	return strings.Contains(name, ".test.") || strings.Contains(name, ".spec.")
}

// isKeyChar reports whether c can be part of a catalog key.
func isKeyChar(c byte) bool {
	switch {
	case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		return true
	}
	return c == '_' || c == '-' || c == '.' || c == ':'
}

// Tokenize splits source text into maximal runs of key characters and adds
// each run (and the run stripped of leading/trailing punctuation) to out.
// An exact catalog key therefore matches only when it is delimited by
// non-key characters, so "page.dns.state" never keeps "page.dns.state.draft"
// alive and a quoted key keeps the key alive wherever it is quoted.
func Tokenize(text string, out map[string]struct{}) {
	start := -1
	flush := func(end int) {
		if start < 0 {
			return
		}
		run := text[start:end]
		out[run] = struct{}{}
		trimmed := strings.Trim(run, ".-:")
		if trimmed != run && trimmed != "" {
			out[trimmed] = struct{}{}
		}
		start = -1
	}
	for i := 0; i < len(text); i++ {
		if isKeyChar(text[i]) {
			if start < 0 {
				start = i
			}
			continue
		}
		flush(i)
	}
	flush(len(text))
}

// ScanUsage collects every key-like token found in the non-test source
// files below the given directories of root.
func ScanUsage(root string, dirs, exts []string) (map[string]struct{}, error) {
	extSet := make(map[string]bool, len(exts))
	for _, ext := range exts {
		extSet[ext] = true
	}

	tokens := make(map[string]struct{}, 1<<16)
	sourceRoot, err := os.OpenRoot(root)
	if err != nil {
		if os.IsNotExist(err) {
			return tokens, nil
		}
		return nil, err
	}
	defer func() { _ = sourceRoot.Close() }()
	sources := sourceRoot.FS()
	for _, dir := range dirs {
		base := filepath.ToSlash(filepath.Clean(dir))
		if _, err := fs.Stat(sources, base); err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		err := fs.WalkDir(sources, base, func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() {
				if skipDirs[entry.Name()] {
					return fs.SkipDir
				}
				// The checker's own sources quote example keys in comments.
				if path == "cmd/i18ncheck" {
					return fs.SkipDir
				}
				return nil
			}
			if !extSet[filepath.Ext(entry.Name())] || isTestFile(entry.Name()) {
				return nil
			}
			raw, err := sourceRoot.ReadFile(filepath.FromSlash(path))
			if err != nil {
				return fmt.Errorf("read %s: %w", path, err)
			}
			Tokenize(ResolveConstPrefixes(string(raw)), tokens)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return tokens, nil
}

// AllowEntry is one line of the dynamic allowlist.
//
// Syntax (one entry per line, "#" starts a comment):
//
//	exact.key              the key is assembled from a closed set of values
//	prefix.*               every key below the prefix is chosen at runtime
//	prefix.* @code         like prefix.*, but the suffix must also appear as
//	                       a token in the source (e.g. API error codes)
type AllowEntry struct {
	Pattern string
	Prefix  bool
	Code    bool
	Line    int
}

// Raw returns the entry as written in the allowlist.
func (e AllowEntry) Raw() string {
	pattern := e.Pattern
	if e.Prefix {
		pattern += "*"
	}
	if e.Code {
		pattern += " @code"
	}
	return pattern
}

// ParseAllowlist parses the allowlist text.
func ParseAllowlist(text string) ([]AllowEntry, error) {
	var entries []AllowEntry
	for index, line := range strings.Split(text, "\n") {
		if cut := strings.Index(line, "#"); cut >= 0 {
			line = line[:cut]
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		entry := AllowEntry{Line: index + 1}
		if len(fields) > 2 || (len(fields) == 2 && fields[1] != "@code") {
			return nil, fmt.Errorf("line %d: invalid allowlist entry %q", entry.Line, strings.TrimSpace(line))
		}
		entry.Pattern = fields[0]
		entry.Code = len(fields) == 2
		if strings.HasSuffix(entry.Pattern, "*") {
			entry.Prefix = true
			entry.Pattern = strings.TrimSuffix(entry.Pattern, "*")
		}
		if strings.Contains(entry.Pattern, "*") || entry.Pattern == "" {
			return nil, fmt.Errorf("line %d: pattern %q must be an exact key or end with a single '*'", entry.Line, fields[0])
		}
		if entry.Code && !entry.Prefix {
			return nil, fmt.Errorf("line %d: @code requires a prefix entry", entry.Line)
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

// matches reports whether the entry covers key.
func (e AllowEntry) matches(key string, tokens map[string]struct{}) bool {
	if !e.Prefix {
		return key == e.Pattern
	}
	if !strings.HasPrefix(key, e.Pattern) {
		return false
	}
	if !e.Code {
		return true
	}
	_, ok := tokens[strings.TrimPrefix(key, e.Pattern)]
	return ok
}

// FindUnused returns one problem line per catalog key that nothing uses, and
// one per allowlist entry that covers no key at all (a stale entry hides
// nothing but misleads the next reader).
func FindUnused(keys []string, tokens map[string]struct{}, entries []AllowEntry) []string {
	covered := make([]bool, len(entries))
	var unused []string

	for _, key := range keys {
		allowed := false
		for i, entry := range entries {
			// Coverage ignores @code so a stale-entry check sees the prefix.
			if entry.Prefix && strings.HasPrefix(key, entry.Pattern) || !entry.Prefix && key == entry.Pattern {
				covered[i] = true
			}
			if !allowed && entry.matches(key, tokens) {
				allowed = true
			}
		}
		if allowed {
			continue
		}
		if _, ok := tokens[key]; ok {
			continue
		}
		unused = append(unused, key)
	}

	sort.Strings(unused)
	problems := make([]string, 0, len(unused))
	for _, key := range unused {
		problems = append(problems, fmt.Sprintf("unused key %q: no source references it (delete it, or add it to cmd/i18ncheck/dynamic-prefixes.txt if it is assembled at runtime)", key))
	}
	for i, entry := range entries {
		if !covered[i] {
			problems = append(problems, fmt.Sprintf("stale allowlist entry %q (line %d) matches no catalog key", entry.Raw(), entry.Line))
		}
	}
	return problems
}
