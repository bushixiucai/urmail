// Command sqllint checks sqlc query files to ensure every non-exempt query
// references tenant_id for multi-tenant isolation.
package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const ignoreTenantDirective = "-- sqllint:ignore-tenant"

var (
	nameLinePattern = regexp.MustCompile(`^--\s*name:\s*(\S+)`)
	tenantIDPattern = regexp.MustCompile(`(?i)\btenant_id\b`)
)

// Violation describes a query that failed the tenant_id lint rule.
type Violation struct {
	File      string
	Line      int
	QueryName string
	Reason    string
}

func (v Violation) String() string {
	return fmt.Sprintf("%s:%d: query %s: %s", v.File, v.Line, v.QueryName, v.Reason)
}

type queryBlock struct {
	name      string
	startLine int
	lines     []string
}

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	var dirs []string
	explicit := len(args) > 0
	if explicit {
		dirs = args
	} else {
		dirs = []string{
			filepath.Join("internal", "store", "queries"),
			filepath.Join("internal", "store", "queries_postgres"),
		}
	}

	violations, err := lintDirs(dirs, explicit)
	if err != nil {
		fmt.Fprintf(os.Stderr, "sqllint: %v\n", err)
		return 2
	}

	for _, v := range violations {
		fmt.Fprintln(os.Stderr, v.String())
	}

	if len(violations) > 0 {
		fmt.Fprintf(os.Stderr, "sqllint: found %d violation(s)\n", len(violations))
		return 1
	}

	return 0
}

func lintDirs(dirs []string, requireExisting bool) ([]Violation, error) {
	var violations []Violation

	for _, dir := range dirs {
		info, err := os.Stat(dir) //nolint:gosec // CLI tool inspects user-specified SQL directories
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && !requireExisting {
				continue
			}
			return nil, fmt.Errorf("stat %s: %w", dir, err)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("%s is not a directory", dir)
		}

		var sqlFiles []string
		err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error { //nolint:gosec // CLI tool walks user-specified SQL directories
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				return nil
			}
			if filepath.Ext(d.Name()) != ".sql" {
				return nil
			}
			if strings.HasPrefix(d.Name(), "platform_") {
				return nil
			}
			sqlFiles = append(sqlFiles, path)
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("walk %s: %w", dir, err)
		}

		sort.Strings(sqlFiles)
		for _, file := range sqlFiles {
			fileViolations, err := lintFile(file)
			if err != nil {
				return nil, err
			}
			violations = append(violations, fileViolations...)
		}
	}

	return violations, nil
}

func lintFile(path string) ([]Violation, error) {
	data, err := os.ReadFile(path) //nolint:gosec // CLI tool reads SQL files from walked directories
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}

	blocks := parseQueryBlocks(string(data))
	var violations []Violation
	for _, b := range blocks {
		if hasIgnoreDirective(b.lines) {
			continue
		}
		sqlBody := stripLineComments(b.lines)
		if strings.TrimSpace(sqlBody) == "" {
			continue
		}
		if !tenantIDPattern.MatchString(sqlBody) {
			violations = append(violations, Violation{
				File:      path,
				Line:      b.startLine,
				QueryName: b.name,
				Reason:    "query must reference tenant_id (or add '-- sqllint:ignore-tenant' if intentionally global)",
			})
		}
	}
	return violations, nil
}

func parseQueryBlocks(content string) []queryBlock {
	rawLines := strings.Split(content, "\n")
	var blocks []queryBlock
	var current *queryBlock

	for i, raw := range rawLines {
		lineNum := i + 1
		trimmed := strings.TrimSpace(raw)
		if m := nameLinePattern.FindStringSubmatch(trimmed); m != nil {
			if current != nil {
				blocks = append(blocks, *current)
			}
			current = &queryBlock{
				name:      m[1],
				startLine: lineNum,
				lines:     []string{raw},
			}
			continue
		}
		if current != nil {
			current.lines = append(current.lines, raw)
		}
	}
	if current != nil {
		blocks = append(blocks, *current)
	}
	return blocks
}

func hasIgnoreDirective(lines []string) bool {
	for _, line := range lines {
		if strings.Contains(strings.ToLower(line), ignoreTenantDirective) {
			return true
		}
	}
	return false
}

func stripLineComments(lines []string) string {
	var b strings.Builder
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "--") {
			continue
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String()
}
