// Package contracts defines core compatibility contracts, SemVer range
// matching, lifecycle transition validation (D-E15), and permission diffing
// for urMail.cn plugins and themes.
package contracts

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// SemVer represents a parsed Semantic Versioning 2.0.0 version.
type SemVer struct {
	Major int
	Minor int
	Patch int
	Pre   string
	Build string
	Raw   string
}

// ParseSemVer parses a semantic version string, tolerating an optional leading
// "v" and optional minor/patch segments (e.g. "1", "1.2", "1.2.3-rc.1+build").
func ParseSemVer(s string) (SemVer, error) {
	raw := s
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return SemVer{}, errors.New("empty semver string")
	}

	v := strings.TrimPrefix(trimmed, "v")
	if v == "" {
		return SemVer{}, fmt.Errorf("invalid semver %q", raw)
	}

	var build string
	if idx := strings.IndexByte(v, '+'); idx >= 0 {
		build = v[idx+1:]
		v = v[:idx]
		if !isValidIdentifiers(build, false) {
			return SemVer{}, fmt.Errorf("invalid build metadata in %q", raw)
		}
	}

	var pre string
	if idx := strings.IndexByte(v, '-'); idx >= 0 {
		pre = v[idx+1:]
		v = v[:idx]
		if !isValidIdentifiers(pre, true) {
			return SemVer{}, fmt.Errorf("invalid prerelease in %q", raw)
		}
	}

	parts := strings.Split(v, ".")
	if len(parts) < 1 || len(parts) > 3 {
		return SemVer{}, fmt.Errorf("invalid semver core in %q", raw)
	}

	nums := make([]int, 3)
	for i, part := range parts {
		n, err := parseSemVerInt(part)
		if err != nil {
			return SemVer{}, fmt.Errorf("invalid semver number %q in %q: %w", part, raw, err)
		}
		nums[i] = n
	}

	return SemVer{
		Major: nums[0],
		Minor: nums[1],
		Patch: nums[2],
		Pre:   pre,
		Build: build,
		Raw:   raw,
	}, nil
}

func parseSemVerInt(s string) (int, error) {
	if s == "" {
		return 0, errors.New("empty numeric segment")
	}
	if len(s) > 1 && s[0] == '0' {
		return 0, errors.New("leading zero not allowed")
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, errors.New("non-digit character")
		}
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, err
	}
	return n, nil
}

func isValidIdentifiers(s string, checkLeadingZero bool) bool {
	if s == "" {
		return false
	}
	parts := strings.Split(s, ".")
	for _, p := range parts {
		if p == "" {
			return false
		}
		allDigits := true
		for i := 0; i < len(p); i++ {
			c := p[i]
			isDigit := c >= '0' && c <= '9'
			isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '-'
			if !isDigit && !isAlpha {
				return false
			}
			if !isDigit {
				allDigits = false
			}
		}
		if checkLeadingZero && allDigits && len(p) > 1 && p[0] == '0' {
			return false
		}
	}
	return true
}

// CompareSemVer compares two SemVer values according to SemVer 2.0.0 precedence
// rules, returning -1 if a < b, 0 if a == b, and 1 if a > b. Build metadata is
// ignored.
func CompareSemVer(a, b SemVer) int {
	if a.Major != b.Major {
		return cmpInt(a.Major, b.Major)
	}
	if a.Minor != b.Minor {
		return cmpInt(a.Minor, b.Minor)
	}
	if a.Patch != b.Patch {
		return cmpInt(a.Patch, b.Patch)
	}

	if a.Pre == "" && b.Pre == "" {
		return 0
	}
	if a.Pre == "" {
		return 1
	}
	if b.Pre == "" {
		return -1
	}

	aParts := strings.Split(a.Pre, ".")
	bParts := strings.Split(b.Pre, ".")
	limit := min(len(aParts), len(bParts))

	for i := 0; i < limit; i++ {
		if c := comparePreIdentifier(aParts[i], bParts[i]); c != 0 {
			return c
		}
	}
	return cmpInt(len(aParts), len(bParts))
}

func comparePreIdentifier(a, b string) int {
	if a == b {
		return 0
	}
	aNum, aIsNum := parseDigitsOnly(a)
	bNum, bIsNum := parseDigitsOnly(b)
	switch {
	case aIsNum && bIsNum:
		return cmpInt(aNum, bNum)
	case aIsNum:
		return -1
	case bIsNum:
		return 1
	case a < b:
		return -1
	default:
		return 1
	}
}

func parseDigitsOnly(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, false
	}
	return n, true
}

func cmpInt(a, b int) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

type comparatorOp int

const (
	opEq comparatorOp = iota
	opGE
	opLE
	opGT
	opLT
	opAny
)

type comparator struct {
	op  comparatorOp
	ver SemVer
}

func (c comparator) match(v SemVer) bool {
	if c.op == opAny {
		return true
	}
	cmp := CompareSemVer(v, c.ver)
	switch c.op {
	case opEq:
		return cmp == 0
	case opGE:
		return cmp >= 0
	case opLE:
		return cmp <= 0
	case opGT:
		return cmp > 0
	case opLT:
		return cmp < 0
	default:
		return false
	}
}

// ValidateRange checks whether a SemVer constraint expression is syntactically valid.
func ValidateRange(constraint string) error {
	_, err := parseRange(constraint)
	return err
}

// MatchRange evaluates whether ver satisfies the SemVer constraint expression.
// Supported syntax: exact ("1.2.0", "=1.2.0"), comparators (">=", "<=", ">", "<"),
// caret ("^1.2.0"), tilde ("~1.2.0"), wildcard ("*"), space/comma-separated AND
// clauses, and "||" OR clauses.
func MatchRange(ver, constraint string) (bool, error) {
	v, err := ParseSemVer(ver)
	if err != nil {
		return false, fmt.Errorf("invalid version %q: %w", ver, err)
	}
	orGroups, err := parseRange(constraint)
	if err != nil {
		return false, err
	}

	for _, andGroup := range orGroups {
		matched := true
		for _, comp := range andGroup {
			if !comp.match(v) {
				matched = false
				break
			}
		}
		if matched {
			return true, nil
		}
	}
	return false, nil
}

func parseRange(constraint string) ([][]comparator, error) {
	trimmed := strings.TrimSpace(constraint)
	if trimmed == "" {
		return nil, errors.New("empty version constraint")
	}

	rawOr := strings.Split(trimmed, "||")
	orGroups := make([][]comparator, 0, len(rawOr))
	for _, group := range rawOr {
		group = strings.TrimSpace(group)
		if group == "" {
			return nil, fmt.Errorf("empty OR clause in constraint %q", constraint)
		}
		tokens := splitAndTokens(group)
		if len(tokens) == 0 {
			return nil, fmt.Errorf("empty AND clause in constraint %q", constraint)
		}
		var comps []comparator
		for _, tok := range tokens {
			parsed, err := parseTokenComparators(tok)
			if err != nil {
				return nil, fmt.Errorf("invalid constraint token %q in %q: %w", tok, constraint, err)
			}
			comps = append(comps, parsed...)
		}
		orGroups = append(orGroups, comps)
	}
	return orGroups, nil
}

func splitAndTokens(group string) []string {
	// Normalize commas to spaces, then merge standalone operators (e.g. ">= 1.0.0")
	// with their following version token.
	normalized := strings.ReplaceAll(group, ",", " ")
	fields := strings.Fields(normalized)
	tokens := make([]string, 0, len(fields))
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		if isStandaloneOp(f) && i+1 < len(fields) {
			tokens = append(tokens, f+fields[i+1])
			i++
			continue
		}
		tokens = append(tokens, f)
	}
	return tokens
}

func isStandaloneOp(s string) bool {
	switch s {
	case ">=", "<=", ">", "<", "=", "^", "~":
		return true
	default:
		return false
	}
}

func parseTokenComparators(tok string) ([]comparator, error) {
	if tok == "*" || tok == "x" || tok == "X" {
		return []comparator{{op: opAny}}, nil
	}

	switch {
	case strings.HasPrefix(tok, ">="):
		return parseSingleComparator(opGE, tok[2:])
	case strings.HasPrefix(tok, "<="):
		return parseSingleComparator(opLE, tok[2:])
	case strings.HasPrefix(tok, ">"):
		return parseSingleComparator(opGT, tok[1:])
	case strings.HasPrefix(tok, "<"):
		return parseSingleComparator(opLT, tok[1:])
	case strings.HasPrefix(tok, "="):
		return parseSingleComparator(opEq, tok[1:])
	case strings.HasPrefix(tok, "^"):
		return expandCaret(tok[1:])
	case strings.HasPrefix(tok, "~"):
		return expandTilde(tok[1:])
	default:
		if strings.ContainsAny(tok, "*xX") {
			return expandWildcard(tok)
		}
		return parseSingleComparator(opEq, tok)
	}
}

func parseSingleComparator(op comparatorOp, verStr string) ([]comparator, error) {
	v, err := ParseSemVer(verStr)
	if err != nil {
		return nil, err
	}
	return []comparator{{op: op, ver: v}}, nil
}

func expandCaret(verStr string) ([]comparator, error) {
	v, err := ParseSemVer(verStr)
	if err != nil {
		return nil, err
	}
	partsCount := corePartCount(verStr)
	var upper SemVer
	switch {
	case v.Major > 0 || partsCount == 1:
		upper = SemVer{Major: v.Major + 1}
	case v.Minor > 0 || partsCount == 2:
		upper = SemVer{Major: 0, Minor: v.Minor + 1}
	default:
		upper = SemVer{Major: 0, Minor: 0, Patch: v.Patch + 1}
	}
	return []comparator{
		{op: opGE, ver: v},
		{op: opLT, ver: upper},
	}, nil
}

func expandTilde(verStr string) ([]comparator, error) {
	v, err := ParseSemVer(verStr)
	if err != nil {
		return nil, err
	}
	partsCount := corePartCount(verStr)
	var upper SemVer
	if partsCount == 1 {
		upper = SemVer{Major: v.Major + 1}
	} else {
		upper = SemVer{Major: v.Major, Minor: v.Minor + 1}
	}
	return []comparator{
		{op: opGE, ver: v},
		{op: opLT, ver: upper},
	}, nil
}

func expandWildcard(tok string) ([]comparator, error) {
	core := strings.TrimPrefix(tok, "v")
	parts := strings.Split(core, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return nil, fmt.Errorf("invalid wildcard %q", tok)
	}
	isWild := func(s string) bool { return s == "*" || s == "x" || s == "X" }

	if isWild(parts[0]) {
		return []comparator{{op: opAny}}, nil
	}
	major, err := parseSemVerInt(parts[0])
	if err != nil {
		return nil, err
	}
	if isWild(parts[1]) {
		return []comparator{
			{op: opGE, ver: SemVer{Major: major}},
			{op: opLT, ver: SemVer{Major: major + 1}},
		}, nil
	}
	minor, err := parseSemVerInt(parts[1])
	if err != nil {
		return nil, err
	}
	if len(parts) == 3 && isWild(parts[2]) {
		return []comparator{
			{op: opGE, ver: SemVer{Major: major, Minor: minor}},
			{op: opLT, ver: SemVer{Major: major, Minor: minor + 1}},
		}, nil
	}
	return nil, fmt.Errorf("invalid wildcard %q", tok)
}

func corePartCount(verStr string) int {
	s := strings.TrimPrefix(strings.TrimSpace(verStr), "v")
	if idx := strings.IndexAny(s, "-+"); idx >= 0 {
		s = s[:idx]
	}
	return len(strings.Split(s, "."))
}
