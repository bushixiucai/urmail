// Package sieve compiles a bounded structured rule set, never arbitrary code.
package sieve

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/bushixiucai/urmail/internal/mail/validation"
)

// ErrInvalidRules indicates an unsafe or malformed rule set.
var ErrInvalidRules = errors.New("invalid structured sieve rules")

const sourcePrefix = "# urmail-rules:"

// RuleCondition is one header match condition within a compound rule.
type RuleCondition struct {
	Header string `json:"header"`
	Match  string `json:"match"`
	Value  string `json:"value"`
}

var labelKeywordPattern = regexp.MustCompile(`^\$urmail_l_[a-z0-9]{1,16}$`)

// Rule is one bounded header condition (or compound conditions) and delivery action.
type Rule struct {
	Disabled       bool            `json:"disabled,omitempty"`
	Header         string          `json:"header,omitempty"`
	Match          string          `json:"match,omitempty"`
	Value          string          `json:"value,omitempty"`
	Conditions     []RuleCondition `json:"conditions,omitempty"`
	MatchType      string          `json:"match_type,omitempty"` // "all" or "any"
	Action         string          `json:"action"`
	Folder         string          `json:"folder,omitempty"`
	MarkRead       bool            `json:"mark_read,omitempty"`
	Star           bool            `json:"star,omitempty"`
	Labels         []string        `json:"labels,omitempty"`
	ForwardTo      string          `json:"forward_to,omitempty"`
	ForwardTargets []string        `json:"forward_targets,omitempty"`
	Continue       bool            `json:"continue,omitempty"`
}

func ruleForwardTargets(r Rule) []string {
	var out []string
	seen := make(map[string]struct{})
	add := func(raw string) {
		if raw == "" || raw != strings.ToLower(strings.TrimSpace(raw)) {
			if raw != "" {
				out = append(out, raw)
			}
			return
		}
		if _, ok := seen[raw]; ok {
			return
		}
		seen[raw] = struct{}{}
		out = append(out, raw)
	}
	add(r.ForwardTo)
	for _, t := range r.ForwardTargets {
		add(t)
	}
	return out
}

// Vacation is a finite or user-controlled automatic reply schedule.
type Vacation struct {
	Enabled    bool      `json:"enabled"`
	Subject    string    `json:"subject"`
	Message    string    `json:"message"`
	Days       int       `json:"days"`
	From       time.Time `json:"from"`
	Until      time.Time `json:"until"`
	Indefinite bool      `json:"indefinite,omitempty"`
}

// Forwarding is an explicit keep-and-forward or forward-only instruction.
// It is a pointer so scripts written before forwarding existed keep their
// canonical form byte-for-byte and still Decode.
type Forwarding struct {
	Enabled  bool   `json:"enabled"`
	Target   string `json:"target"`
	KeepCopy bool   `json:"keep_copy"`
}

// Rules contains the complete user-confirmed mailbox policy.
type Rules struct {
	Rules             []Rule       `json:"rules"`
	Forwarding        *Forwarding  `json:"forwarding,omitempty"`
	ForwardingTargets []Forwarding `json:"forwarding_targets,omitempty"`
	Vacation          Vacation     `json:"vacation"`
}

// forwardingTargetValid accepts one concrete mailbox address as target.
func forwardingTargetValid(target string) bool {
	if len(target) < 3 || len(target) > 254 || target != strings.ToLower(target) {
		return false
	}
	local, domain, ok := strings.Cut(target, "@")
	if !ok || strings.Contains(domain, "@") || len(local) == 0 || len(local) > 64 {
		return false
	}
	return validation.LocalPartRegex.MatchString(local) && validation.IsValidHostname(domain)
}

func literal(value string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\r", " ", "\n", " ").Replace(value) + `"`
}

func folderValid(value string) bool {
	if len(value) == 0 || len(value) > 128 || strings.ContainsAny(value, "\x00\r\n\\") || strings.HasPrefix(value, "/") {
		return false
	}
	for _, part := range strings.Split(value, "/") {
		if part == ".." || part == "." || part == "" {
			return false
		}
	}
	return true
}

func validateCondition(c RuleCondition) error {
	switch c.Header {
	case "subject", "from", "to", "cc", "subaddress", "body":
		switch c.Match {
		case "contains", "not_contains", "is", "is_not", "matches":
		default:
			return ErrInvalidRules
		}
		if len(c.Value) == 0 || len(c.Value) > 2000 || strings.ContainsRune(c.Value, 0) {
			return ErrInvalidRules
		}
		return nil
	case "has_attachment":
		if c.Match != "" && c.Match != "is" && c.Match != "is_not" {
			return ErrInvalidRules
		}
		return nil
	case "size":
		if c.Match != "over" && c.Match != "under" {
			return ErrInvalidRules
		}
		n, err := strconv.ParseInt(strings.TrimSpace(c.Value), 10, 64)
		if err != nil || n <= 0 || n > 1<<30 {
			return ErrInvalidRules
		}
		return nil
	case "always":
		return nil
	default:
		return ErrInvalidRules
	}
}

func effectiveConditions(rule Rule) ([]RuleCondition, string, error) {
	if len(rule.Conditions) > 0 {
		if len(rule.Conditions) > 10 {
			return nil, "", ErrInvalidRules
		}
		matchType := rule.MatchType
		if matchType == "" {
			matchType = "all"
		}
		if matchType != "all" && matchType != "any" {
			return nil, "", ErrInvalidRules
		}
		for _, c := range rule.Conditions {
			if err := validateCondition(c); err != nil {
				return nil, "", err
			}
		}
		return rule.Conditions, matchType, nil
	}

	single := RuleCondition{
		Header: rule.Header,
		Match:  rule.Match,
		Value:  rule.Value,
	}
	if err := validateCondition(single); err != nil {
		return nil, "", err
	}
	return []RuleCondition{single}, "all", nil
}

func renderSingleExpr(c RuleCondition) string {
	switch c.Header {
	case "always":
		return "true"
	case "size":
		n, _ := strconv.ParseInt(strings.TrimSpace(c.Value), 10, 64)
		return fmt.Sprintf("size :%s %d", c.Match, n)
	case "has_attachment":
		want := c.Value == "" || c.Value == "true" || c.Value == "1" || c.Value == "yes"
		if want == (c.Match == "is_not") {
			return `not header :contains "Content-Type" "multipart/mixed"`
		}
		return `header :contains "Content-Type" "multipart/mixed"`
	case "body":
		switch c.Match {
		case "not_contains":
			return fmt.Sprintf("not body :text :contains %s", literal(c.Value))
		case "is_not":
			return fmt.Sprintf("not body :text :is %s", literal(c.Value))
		default:
			return fmt.Sprintf("body :text :%s %s", c.Match, literal(c.Value))
		}
	case "subaddress":
		switch c.Match {
		case "not_contains":
			return fmt.Sprintf(`not envelope :detail :contains "to" %s`, literal(c.Value))
		case "is_not":
			return fmt.Sprintf(`not envelope :detail :is "to" %s`, literal(c.Value))
		case "matches":
			return fmt.Sprintf(`envelope :detail :matches "to" %s`, literal(c.Value))
		default:
			return fmt.Sprintf(`envelope :detail :%s "to" %s`, c.Match, literal(c.Value))
		}
	default:
		switch c.Match {
		case "not_contains":
			return fmt.Sprintf("not header :contains %s %s", literal(c.Header), literal(c.Value))
		case "is_not":
			return fmt.Sprintf("not header :is %s %s", literal(c.Header), literal(c.Value))
		default:
			return fmt.Sprintf("header :%s %s %s", c.Match, literal(c.Header), literal(c.Value))
		}
	}
}

func renderCondition(conds []RuleCondition, matchType string) string {
	if len(conds) == 1 {
		return fmt.Sprintf("if %s {", renderSingleExpr(conds[0]))
	}
	parts := make([]string, len(conds))
	for i, c := range conds {
		parts[i] = renderSingleExpr(c)
	}
	if matchType == "any" {
		return fmt.Sprintf("if anyof (%s) {", strings.Join(parts, ", "))
	}
	return fmt.Sprintf("if allof (%s) {", strings.Join(parts, ", "))
}

// Compile emits a canonical Sieve program without arbitrary extensions.
func Compile(rules Rules) (string, error) {
	if len(rules.Rules) > 50 {
		return "", ErrInvalidRules
	}
	raw, err := json.Marshal(rules)
	if err != nil || len(raw) > 32768 {
		return "", ErrInvalidRules
	}
	if len(rules.ForwardingTargets) > 5 {
		return "", ErrInvalidRules
	}
	needsCopy := (rules.Forwarding != nil && rules.Forwarding.Enabled && rules.Forwarding.KeepCopy)
	needsSubaddress, needsBody := false, false
	for _, f := range rules.ForwardingTargets {
		if f.Enabled && f.KeepCopy {
			needsCopy = true
		}
	}

	type compiledRule struct {
		rule      Rule
		conds     []RuleCondition
		matchType string
	}
	compiled := make([]compiledRule, len(rules.Rules))
	for i, rule := range rules.Rules {
		conds, matchType, err := effectiveConditions(rule)
		if err != nil {
			return "", err
		}
		for _, c := range conds {
			needsSubaddress = needsSubaddress || c.Header == "subaddress"
			needsBody = needsBody || c.Header == "body"
		}
		if rule.Action != "fileinto" && rule.Action != "keep" && rule.Action != "discard" {
			return "", ErrInvalidRules
		}
		if rule.Action == "fileinto" && !folderValid(rule.Folder) {
			return "", ErrInvalidRules
		}
		if len(rule.Labels) > 8 {
			return "", ErrInvalidRules
		}
		for _, kw := range rule.Labels {
			if !labelKeywordPattern.MatchString(kw) {
				return "", ErrInvalidRules
			}
		}
		fwdTargets := ruleForwardTargets(rule)
		if len(fwdTargets) > 5 {
			return "", ErrInvalidRules
		}
		for _, target := range fwdTargets {
			if !forwardingTargetValid(target) {
				return "", ErrInvalidRules
			}
			needsCopy = true
		}
		if rule.Continue && rule.Action == "fileinto" {
			needsCopy = true
		}
		compiled[i] = compiledRule{rule: rule, conds: conds, matchType: matchType}
	}

	var out strings.Builder
	out.WriteString(sourcePrefix + base64.RawStdEncoding.EncodeToString(raw) + "\n")
	out.WriteString("require [\"fileinto\",\"mailbox\",\"vacation\",\"envelope\",\"date\",\"relational\",\"imap4flags\"")
	if needsSubaddress {
		out.WriteString(",\"subaddress\"")
	}
	if needsBody {
		out.WriteString(",\"body\"")
	}
	out.WriteString("];\n")
	if needsCopy {
		out.WriteString("require \"copy\";\n")
	}

	// 1. Discard rules: explicit discard terminates the script immediately.
	for _, cr := range compiled {
		if cr.rule.Action != "discard" || cr.rule.Disabled {
			continue
		}
		out.WriteString(renderCondition(cr.conds, cr.matchType) + "\n")
		out.WriteString("  discard; stop;\n")
		out.WriteString("}\n")
	}

	// 2. Global forwarding: executed if not discarded.
	if f := rules.Forwarding; f != nil && f.Enabled {
		if !forwardingTargetValid(f.Target) {
			return "", ErrInvalidRules
		}
		if f.KeepCopy {
			fmt.Fprintf(&out, "redirect :copy %s;\n", literal(f.Target))
		} else {
			fmt.Fprintf(&out, "redirect %s; stop;\n", literal(f.Target))
		}
	}
	for _, f := range rules.ForwardingTargets {
		if !f.Enabled {
			continue
		}
		if !forwardingTargetValid(f.Target) {
			return "", ErrInvalidRules
		}
		if f.KeepCopy {
			fmt.Fprintf(&out, "redirect :copy %s;\n", literal(f.Target))
		} else {
			fmt.Fprintf(&out, "redirect %s; stop;\n", literal(f.Target))
		}
	}

	// 3. Non-spam vacation: reply executed if not spam and within active window.
	v := rules.Vacation
	if v.Enabled {
		if v.Days < 1 || v.Days > 30 || len(v.Subject) == 0 || len(v.Subject) > 200 || len(v.Message) == 0 || len(v.Message) > 8192 || strings.ContainsRune(v.Message, 0) || strings.ContainsAny(v.Subject, "\x00\r\n") {
			return "", ErrInvalidRules
		}
		if !v.Indefinite {
			if v.From.IsZero() || v.Until.IsZero() || !v.Until.After(v.From) || v.Until.Sub(v.From) > 366*24*time.Hour {
				return "", ErrInvalidRules
			}
		}
		digest := sha256.Sum256([]byte(v.Subject + "\n" + v.Message))
		handle := hex.EncodeToString(digest[:])
		var guards []string
		guards = append(guards, `not hasflag "urmail_spam"`)
		if !v.From.IsZero() {
			guards = append(guards, fmt.Sprintf(`currentdate :zone "+0000" :value "ge" "iso8601" %s`, literal(v.From.UTC().Format("2006-01-02T15:04:05-0700"))))
		}
		if !v.Indefinite {
			guards = append(guards, fmt.Sprintf(`currentdate :zone "+0000" :value "lt" "iso8601" %s`, literal(v.Until.UTC().Format("2006-01-02T15:04:05-0700"))))
		}
		guards = append(guards,
			`not anyof (exists "List-Id",exists "List-Help",exists "List-Subscribe",exists "List-Unsubscribe",exists "List-Post",exists "List-Owner",exists "List-Archive")`,
			`not header :is "Precedence" ["bulk","list","junk"]`,
			`not allof (exists "Auto-Submitted", not header :is "Auto-Submitted" "no")`,
			`not envelope :is "from" ""`,
		)
		fmt.Fprintf(&out, "if allof (%s) {\n", strings.Join(guards, ", "))
		fmt.Fprintf(&out, "  vacation :days %d :subject %s :handle %s %s;\n}\n", v.Days, literal(v.Subject), literal(handle), literal(v.Message))
	}

	// 4. Folder rules and keep rules: fileinto does NOT stop or cancel global forwarding/vacation.
	for _, cr := range compiled {
		if cr.rule.Action == "discard" || cr.rule.Disabled {
			continue
		}
		out.WriteString(renderCondition(cr.conds, cr.matchType) + "\n")
		if cr.rule.MarkRead {
			out.WriteString("  addflag \"\\\\Seen\";\n")
		}
		if cr.rule.Star {
			out.WriteString("  addflag \"\\\\Flagged\";\n")
		}
		for _, kw := range cr.rule.Labels {
			fmt.Fprintf(&out, "  addflag %s;\n", literal(kw))
		}
		for _, target := range ruleForwardTargets(cr.rule) {
			fmt.Fprintf(&out, "  redirect :copy %s;\n", literal(target))
		}
		switch cr.rule.Action {
		case "fileinto":
			if cr.rule.Continue {
				fmt.Fprintf(&out, "  fileinto :copy :create %s;\n", literal(cr.rule.Folder))
			} else {
				fmt.Fprintf(&out, "  fileinto :create %s; stop;\n", literal(cr.rule.Folder))
			}
		case "keep":
			if cr.rule.Continue {
				out.WriteString("  keep;\n")
			} else {
				out.WriteString("  keep; stop;\n")
			}
		default:
			return "", ErrInvalidRules
		}
		out.WriteString("}\n")
	}

	return out.String(), nil
}

// legacyCompile formats rules in the historical pre-I25 format for backward compatibility in Decode.
func legacyCompile(rules Rules) string {
	raw, err := json.Marshal(rules)
	if err != nil || len(raw) > 32768 {
		return ""
	}
	var out strings.Builder
	out.WriteString(sourcePrefix + base64.RawStdEncoding.EncodeToString(raw) + "\n")
	out.WriteString("require [\"fileinto\",\"mailbox\",\"vacation\",\"envelope\",\"date\",\"relational\"];\n")
	if rules.Forwarding != nil && rules.Forwarding.Enabled && rules.Forwarding.KeepCopy {
		out.WriteString("require \"copy\";\n")
	}
	for _, rule := range rules.Rules {
		if rule.Disabled {
			continue
		}
		fmt.Fprintf(&out, "if header :%s %s %s {\n", rule.Match, literal(rule.Header), literal(rule.Value))
		switch rule.Action {
		case "fileinto":
			fmt.Fprintf(&out, "  fileinto :create %s; stop;\n", literal(rule.Folder))
		case "keep":
			out.WriteString("  keep; stop;\n")
		case "discard":
			out.WriteString("  discard; stop;\n")
		}
		out.WriteString("}\n")
	}
	if f := rules.Forwarding; f != nil && f.Enabled {
		if f.KeepCopy {
			fmt.Fprintf(&out, "redirect :copy %s;\n", literal(f.Target))
		} else {
			fmt.Fprintf(&out, "redirect %s; stop;\n", literal(f.Target))
		}
	}
	v := rules.Vacation
	if v.Enabled {
		digest := sha256.Sum256([]byte(v.Subject + "\n" + v.Message))
		handle := hex.EncodeToString(digest[:])
		fmt.Fprintf(&out, "if allof (currentdate :zone \"+0000\" :value \"ge\" \"iso8601\" %s, currentdate :zone \"+0000\" :value \"lt\" \"iso8601\" %s, not anyof (exists \"List-Id\",exists \"List-Help\",exists \"List-Subscribe\",exists \"List-Unsubscribe\",exists \"List-Post\",exists \"List-Owner\",exists \"List-Archive\"), not header :is \"Precedence\" [\"bulk\",\"list\",\"junk\"], not allof (exists \"Auto-Submitted\", not header :is \"Auto-Submitted\" \"no\"), not envelope :is \"from\" \"\") {\n", literal(v.From.UTC().Format("2006-01-02T15:04:05-0700")), literal(v.Until.UTC().Format("2006-01-02T15:04:05-0700")))
		fmt.Fprintf(&out, "  vacation :days %d :subject %s :handle %s %s;\n}\n", v.Days, literal(v.Subject), literal(handle), literal(v.Message))
	}
	return out.String()
}

// Decode verifies that the stored source and the compiled script agree exactly.
func Decode(script string) (Rules, error) {
	var rules Rules
	if len(script) > 131072 {
		return rules, ErrInvalidRules
	}
	first, _, ok := strings.Cut(script, "\n")
	if !ok || !strings.HasPrefix(first, sourcePrefix) {
		return rules, ErrInvalidRules
	}
	raw, err := base64.RawStdEncoding.DecodeString(strings.TrimPrefix(first, sourcePrefix))
	if err != nil || len(raw) > 32768 {
		return rules, ErrInvalidRules
	}
	if json.Unmarshal(raw, &rules) != nil {
		return rules, ErrInvalidRules
	}
	canonical, err := Compile(rules)
	if err == nil {
		if canonical == script {
			return rules, nil
		}
		if rules.Forwarding != nil && rules.Forwarding.Enabled && rules.Forwarding.KeepCopy && strings.Replace(canonical, "require \"copy\";\n", "", 1) == script {
			return rules, nil
		}
	}
	legacy := legacyCompile(rules)
	if legacy != "" {
		if legacy == script {
			return rules, nil
		}
		if rules.Forwarding != nil && rules.Forwarding.Enabled && rules.Forwarding.KeepCopy && strings.Replace(legacy, "require \"copy\";\n", "", 1) == script {
			return rules, nil
		}
	}
	return rules, ErrInvalidRules
}

// Digest identifies one exact desired program for typed activation.
func Digest(script string) string {
	hash := sha256.Sum256([]byte(script))
	return hex.EncodeToString(hash[:])
}
