// Package sieve legacy_import parses historical Roundcube ManageSieve scripts
// into structured urMail Rules for lossless migration to managed mode.
package sieve

import (
	"regexp"
	"strings"
)

var (
	reLegacyHeader = regexp.MustCompile(`^header\s+:(contains|is|matches)\s+"(from|to|cc|subject)"\s+"((?:\\.|[^"\\])*)"$`)
	reLegacyQuoted = regexp.MustCompile(`"((?:\\.|[^"\\])*)"`)
)

// LegacyImportResult describes the outcome of parsing a legacy_v80 Sieve file.
type LegacyImportResult struct {
	Rules    Rules    `json:"rules"`
	Lossless bool     `json:"lossless"`
	Warnings []string `json:"warnings,omitempty"`
}

func unescapeSieveString(s string) string {
	return strings.NewReplacer(`\"`, `"`, `\\`, `\`).Replace(s)
}

// ParseLegacyRoundcube parses standard Roundcube ManageSieve scripts into
// structured Rules. When unsupported constructs appear, Lossless is false and
// Warnings lists the unrecognized statements while preserving any recognized rules.
func ParseLegacyRoundcube(script string) LegacyImportResult {
	res := LegacyImportResult{Lossless: true}
	norm := strings.ReplaceAll(script, "\r\n", "\n")
	lines := strings.Split(norm, "\n")

	var inBlock bool
	var blockConds []RuleCondition
	var blockMatchType string
	var blockBody []string

	flushBlock := func() {
		defer func() {
			inBlock = false
			blockConds = nil
			blockMatchType = ""
			blockBody = nil
		}()
		if len(blockConds) == 0 {
			return
		}
		rule := Rule{
			Conditions: blockConds,
			MatchType:  blockMatchType,
			Action:     "keep",
		}
		hasExplicitFileinto := false
		hasKeep := false
		var redirectTarget string
		redirectCopy := false
		unrecognized := false

		for _, stmt := range blockBody {
			s := strings.TrimSpace(strings.TrimSuffix(stmt, ";"))
			if s == "" || strings.HasPrefix(s, "#") {
				continue
			}
			switch {
			case s == "keep":
				hasKeep = true
			case s == "stop":
				// Handled by rule.Continue default false.
			case s == "discard":
				rule.Action = "discard"
			case strings.HasPrefix(s, "redirect "):
				m := reLegacyQuoted.FindStringSubmatch(s)
				if len(m) == 2 {
					target := strings.ToLower(strings.TrimSpace(unescapeSieveString(m[1])))
					if forwardingTargetValid(target) {
						redirectTarget = target
						redirectCopy = strings.Contains(s, ":copy")
					} else {
						unrecognized = true
					}
				} else {
					unrecognized = true
				}
			case strings.HasPrefix(s, "fileinto "):
				m := reLegacyQuoted.FindStringSubmatch(s)
				if len(m) == 2 {
					folder := unescapeSieveString(m[1])
					if folderValid(folder) {
						rule.Action = "fileinto"
						rule.Folder = folder
						hasExplicitFileinto = true
					} else {
						unrecognized = true
					}
				} else {
					unrecognized = true
				}
			case strings.HasPrefix(s, "setflag ") || strings.HasPrefix(s, "addflag "):
				switch {
				case strings.Contains(s, `\\Seen`) || strings.Contains(s, `\Seen`):
					rule.MarkRead = true
				case strings.Contains(s, `\\Flagged`) || strings.Contains(s, `\Flagged`):
					rule.Star = true
				default:
					unrecognized = true
				}
			default:
				unrecognized = true
			}
		}

		if unrecognized {
			res.Lossless = false
			res.Warnings = append(res.Warnings, "unsupported_sieve_statement")
			return
		}

		// Pure catch-all forwarding (if true { redirect ...; keep; }) maps cleanly
		// to global Forwarding when no folder/flag/keep-only side effects conflict.
		if len(blockConds) == 1 && blockConds[0].Header == "always" && redirectTarget != "" && !hasExplicitFileinto && !rule.MarkRead && !rule.Star && res.Rules.Forwarding == nil {
			res.Rules.Forwarding = &Forwarding{
				Enabled:  true,
				Target:   redirectTarget,
				KeepCopy: redirectCopy || hasKeep,
			}
			return
		}

		if redirectTarget != "" {
			rule.ForwardTo = redirectTarget
			if !hasExplicitFileinto && !redirectCopy && !hasKeep {
				// Pure redirect without keep/fileinto in a conditional rule -> keep_copy=false
				// isn't possible in Rule.ForwardTo (uses :copy), so if !redirectCopy && !hasKeep,
				// mark non-lossless if it's a conditional drop-after-forward.
				if len(blockConds) != 1 || blockConds[0].Header != "always" {
					res.Lossless = false
					res.Warnings = append(res.Warnings, "conditional_redirect_without_keep")
				}
			}
		}
		res.Rules.Rules = append(res.Rules.Rules, rule)
	}

	for _, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "require ") {
			continue
		}
		if !inBlock {
			if strings.HasPrefix(line, "if ") {
				condExpr := strings.TrimSpace(strings.TrimPrefix(line, "if "))
				if strings.HasSuffix(condExpr, "{") {
					condExpr = strings.TrimSpace(strings.TrimSuffix(condExpr, "{"))
				}
				conds, matchType, ok := parseLegacyCondition(condExpr)
				if !ok {
					res.Lossless = false
					res.Warnings = append(res.Warnings, "unsupported_sieve_condition")
					continue
				}
				inBlock = true
				blockConds = conds
				blockMatchType = matchType
				continue
			}
			if line == "{" {
				continue
			}
			res.Lossless = false
			res.Warnings = append(res.Warnings, "unsupported_top_level_statement")
			continue
		}

		if line == "{" {
			continue
		}
		if line == "}" {
			flushBlock()
			continue
		}
		blockBody = append(blockBody, line)
	}

	if inBlock {
		res.Lossless = false
		res.Warnings = append(res.Warnings, "unclosed_sieve_block")
	}
	return res
}

func parseLegacyCondition(expr string) ([]RuleCondition, string, bool) {
	expr = strings.TrimSpace(expr)
	if expr == "true" {
		return []RuleCondition{{Header: "always"}}, "all", true
	}
	if m := reLegacyHeader.FindStringSubmatch(expr); len(m) == 4 {
		return []RuleCondition{{
			Header: m[2],
			Match:  m[1],
			Value:  unescapeSieveString(m[3]),
		}}, "all", true
	}
	if strings.HasPrefix(expr, "allof") || strings.HasPrefix(expr, "anyof") {
		matchType := "all"
		rest := strings.TrimPrefix(expr, "allof")
		if strings.HasPrefix(expr, "anyof") {
			matchType = "any"
			rest = strings.TrimPrefix(expr, "anyof")
		}
		rest = strings.TrimSpace(rest)
		if !strings.HasPrefix(rest, "(") || !strings.HasSuffix(rest, ")") {
			return nil, "", false
		}
		inner := rest[1 : len(rest)-1]
		parts := splitTopLevelComma(inner)
		if len(parts) == 0 || len(parts) > 10 {
			return nil, "", false
		}
		conds := make([]RuleCondition, 0, len(parts))
		for _, p := range parts {
			m := reLegacyHeader.FindStringSubmatch(strings.TrimSpace(p))
			if len(m) != 4 {
				return nil, "", false
			}
			conds = append(conds, RuleCondition{
				Header: m[2],
				Match:  m[1],
				Value:  unescapeSieveString(m[3]),
			})
		}
		return conds, matchType, true
	}
	return nil, "", false
}

func splitTopLevelComma(s string) []string {
	var parts []string
	var cur strings.Builder
	inQuote := false
	escaped := false
	for _, r := range s {
		if escaped {
			cur.WriteRune(r)
			escaped = false
			continue
		}
		if r == '\\' && inQuote {
			cur.WriteRune(r)
			escaped = true
			continue
		}
		if r == '"' {
			inQuote = !inQuote
			cur.WriteRune(r)
			continue
		}
		if r == ',' && !inQuote {
			parts = append(parts, cur.String())
			cur.Reset()
			continue
		}
		cur.WriteRune(r)
	}
	if cur.Len() > 0 {
		parts = append(parts, cur.String())
	}
	return parts
}
