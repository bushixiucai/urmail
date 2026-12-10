package theme

import (
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// This file implements the theme stylesheet gatekeeper. It is a real lexical
// scan (CSS Syntax Level 3 tokenization with comment stripping and escape
// decoding) followed by a structural pass that enforces selector scoping, so
// that escape tricks such as `@\69mport` or `url(\68ttps://...)` cannot bypass
// the checks. The very same implementation runs at install time and at serve
// time (see SanitizeThemeCSS callers).

const (
	// ThemeSkinScopeSelector is the attribute selector every top-level style rule
	// of a theme stylesheet must be rooted at.
	ThemeSkinScopeSelector = `[data-urmail-skin="active"]`

	cssScopeAttrName  = "data-urmail-skin"
	cssScopeAttrValue = "active"

	maxThemeCSSBytes  = 2 << 20 // 2 MiB per stylesheet
	maxThemeCSSTokens = 400000
	maxCSSRuleDepth   = 16
)

// ErrThemeCSS is the sentinel wrapped by every SanitizeThemeCSS rejection. It
// also matches ErrSkinScriptForbidden for backward compatibility.
var ErrThemeCSS = fmt.Errorf("%w: theme CSS rejected", ErrSkinScriptForbidden)

func cssReject(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrThemeCSS, fmt.Sprintf(format, args...))
}

// ---------------------------------------------------------------------------
// Tokenizer
// ---------------------------------------------------------------------------

type cssTokType int

const (
	ctIdent cssTokType = iota
	ctFunction
	ctAtKeyword
	ctHash
	ctString
	ctURL
	ctNumber
	ctDelim
	ctWS
	ctColon
	ctSemicolon
	ctComma
	ctLBracket
	ctRBracket
	ctLParen
	ctRParen
	ctLBrace
	ctRBrace
	ctCDO
	ctCDC
)

type cssToken struct {
	typ cssTokType
	val string // decoded value (escapes resolved)
}

func (t cssToken) isDelim(s string) bool { return t.typ == ctDelim && t.val == s }

type cssLexer struct {
	r   []rune
	pos int
}

func (l *cssLexer) at(i int) rune {
	if i < 0 || i >= len(l.r) {
		return -1
	}
	return l.r[i]
}

func isCSSDigit(c rune) bool { return c >= '0' && c <= '9' }
func isCSSHex(c rune) bool {
	return isCSSDigit(c) || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}
func isCSSNameStart(c rune) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' || c >= 0x80
}
func isCSSNameChar(c rune) bool { return isCSSNameStart(c) || isCSSDigit(c) || c == '-' }
func isCSSWS(c rune) bool       { return c == ' ' || c == '\t' || c == '\n' }
func validCSSEscape(a, b rune) bool {
	return a == '\\' && b != '\n' && b != -1
}

func (l *cssLexer) wouldStartIdent(i int) bool {
	c0, c1, c2 := l.at(i), l.at(i+1), l.at(i+2)
	switch {
	case c0 == '-':
		return isCSSNameStart(c1) || c1 == '-' || validCSSEscape(c1, c2)
	case isCSSNameStart(c0):
		return true
	case c0 == '\\':
		return validCSSEscape(c0, c1)
	}
	return false
}

func (l *cssLexer) wouldStartNumber(i int) bool {
	c0, c1, c2 := l.at(i), l.at(i+1), l.at(i+2)
	switch {
	case c0 == '+' || c0 == '-':
		return isCSSDigit(c1) || (c1 == '.' && isCSSDigit(c2))
	case c0 == '.':
		return isCSSDigit(c1)
	}
	return isCSSDigit(c0)
}

// consumeEscape consumes an escape; the leading backslash is already consumed.
func (l *cssLexer) consumeEscape() rune {
	c := l.at(l.pos)
	if c == -1 {
		return utf8.RuneError
	}
	if isCSSHex(c) {
		n := 0
		cp := 0
		for n < 6 && isCSSHex(l.at(l.pos)) {
			d, _ := strconv.ParseInt(string(l.at(l.pos)), 16, 32)
			cp = cp*16 + int(d)
			l.pos++
			n++
		}
		if isCSSWS(l.at(l.pos)) {
			l.pos++
		}
		if cp == 0 || cp > 0x10FFFF || (cp >= 0xD800 && cp <= 0xDFFF) {
			return utf8.RuneError
		}
		return rune(cp)
	}
	l.pos++
	return c
}

func (l *cssLexer) consumeName() string {
	var sb strings.Builder
	for {
		c := l.at(l.pos)
		switch {
		case isCSSNameChar(c):
			sb.WriteRune(c)
			l.pos++
		case validCSSEscape(c, l.at(l.pos+1)):
			l.pos++
			sb.WriteRune(l.consumeEscape())
		default:
			return sb.String()
		}
	}
}

func (l *cssLexer) consumeNumber() {
	if c := l.at(l.pos); c == '+' || c == '-' {
		l.pos++
	}
	for isCSSDigit(l.at(l.pos)) {
		l.pos++
	}
	if l.at(l.pos) == '.' && isCSSDigit(l.at(l.pos+1)) {
		l.pos++
		for isCSSDigit(l.at(l.pos)) {
			l.pos++
		}
	}
	if c := l.at(l.pos); c == 'e' || c == 'E' {
		n1, n2 := l.at(l.pos+1), l.at(l.pos+2)
		if isCSSDigit(n1) || ((n1 == '+' || n1 == '-') && isCSSDigit(n2)) {
			l.pos += 2
			for isCSSDigit(l.at(l.pos)) {
				l.pos++
			}
		}
	}
}

func (l *cssLexer) consumeString(quote rune) (string, error) {
	var sb strings.Builder
	for {
		c := l.at(l.pos)
		switch {
		case c == -1:
			return "", errors.New("unterminated string")
		case c == quote:
			l.pos++
			return sb.String(), nil
		case c == '\n':
			return "", errors.New("newline inside string")
		case c == '\\':
			n := l.at(l.pos + 1)
			if n == -1 {
				l.pos++
				continue
			}
			if n == '\n' {
				l.pos += 2
				continue
			}
			l.pos++
			sb.WriteRune(l.consumeEscape())
		default:
			sb.WriteRune(c)
			l.pos++
		}
	}
}

// consumeURLToken consumes an unquoted url() body; "url(" is already consumed.
func (l *cssLexer) consumeURLToken() (string, error) {
	for isCSSWS(l.at(l.pos)) {
		l.pos++
	}
	var sb strings.Builder
	for {
		c := l.at(l.pos)
		switch {
		case c == -1:
			return "", errors.New("unterminated url()")
		case c == ')':
			l.pos++
			return sb.String(), nil
		case isCSSWS(c):
			for isCSSWS(l.at(l.pos)) {
				l.pos++
			}
			if l.at(l.pos) == ')' {
				l.pos++
				return sb.String(), nil
			}
			return "", errors.New("malformed url()")
		case c == '"' || c == '\'' || c == '(' || (c >= 0 && c <= 8) || c == 0xB || (c >= 0xE && c <= 0x1F) || c == 0x7F:
			return "", errors.New("malformed url()")
		case c == '\\':
			if !validCSSEscape(c, l.at(l.pos+1)) {
				return "", errors.New("malformed escape in url()")
			}
			l.pos++
			sb.WriteRune(l.consumeEscape())
		default:
			sb.WriteRune(c)
			l.pos++
		}
	}
}

func tokenizeCSS(src string) ([]cssToken, error) {
	if !utf8.ValidString(src) {
		return nil, errors.New("stylesheet is not valid UTF-8")
	}
	src = strings.TrimPrefix(src, "\uFEFF")
	src = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\f", "\n", "\x00", "\uFFFD").Replace(src)
	l := &cssLexer{r: []rune(src)}
	var toks []cssToken
	emit := func(t cssTokType, v string) { toks = append(toks, cssToken{typ: t, val: v}) }

	for l.pos < len(l.r) {
		if len(toks) > maxThemeCSSTokens {
			return nil, errors.New("stylesheet has too many tokens")
		}
		c := l.r[l.pos]
		switch {
		case c == '/' && l.at(l.pos+1) == '*':
			end := -1
			for i := l.pos + 2; i+1 < len(l.r); i++ {
				if l.r[i] == '*' && l.r[i+1] == '/' {
					end = i
					break
				}
			}
			if end < 0 {
				return nil, errors.New("unterminated comment")
			}
			l.pos = end + 2
			// A comment separates tokens exactly like whitespace does.
			emit(ctWS, " ")
		case isCSSWS(c):
			for isCSSWS(l.at(l.pos)) {
				l.pos++
			}
			emit(ctWS, " ")
		case c == '"' || c == '\'':
			l.pos++
			s, err := l.consumeString(c)
			if err != nil {
				return nil, err
			}
			emit(ctString, s)
		case c == '#':
			if isCSSNameChar(l.at(l.pos+1)) || validCSSEscape(l.at(l.pos+1), l.at(l.pos+2)) {
				l.pos++
				emit(ctHash, l.consumeName())
			} else {
				l.pos++
				emit(ctDelim, "#")
			}
		case c == '(':
			l.pos++
			emit(ctLParen, "(")
		case c == ')':
			l.pos++
			emit(ctRParen, ")")
		case c == ',':
			l.pos++
			emit(ctComma, ",")
		case c == ':':
			l.pos++
			emit(ctColon, ":")
		case c == ';':
			l.pos++
			emit(ctSemicolon, ";")
		case c == '[':
			l.pos++
			emit(ctLBracket, "[")
		case c == ']':
			l.pos++
			emit(ctRBracket, "]")
		case c == '{':
			l.pos++
			emit(ctLBrace, "{")
		case c == '}':
			l.pos++
			emit(ctRBrace, "}")
		case c == '<' && l.at(l.pos+1) == '!' && l.at(l.pos+2) == '-' && l.at(l.pos+3) == '-':
			l.pos += 4
			emit(ctCDO, "<!--")
		case c == '-' && l.at(l.pos+1) == '-' && l.at(l.pos+2) == '>':
			l.pos += 3
			emit(ctCDC, "-->")
		case c == '@':
			if l.wouldStartIdent(l.pos + 1) {
				l.pos++
				emit(ctAtKeyword, l.consumeName())
			} else {
				l.pos++
				emit(ctDelim, "@")
			}
		case (c == '+' || c == '-' || c == '.' || isCSSDigit(c)) && l.wouldStartNumber(l.pos):
			l.consumeNumber()
			if l.wouldStartIdent(l.pos) {
				l.consumeName()
			} else if l.at(l.pos) == '%' {
				l.pos++
			}
			emit(ctNumber, "")
		case c == '\\' && !validCSSEscape(c, l.at(l.pos+1)):
			return nil, errors.New("invalid escape sequence")
		case isCSSNameStart(c) || c == '\\' || (c == '-' && l.wouldStartIdent(l.pos)):
			name := l.consumeName()
			if l.at(l.pos) != '(' {
				emit(ctIdent, name)
				continue
			}
			l.pos++
			if strings.EqualFold(name, "url") {
				save := l.pos
				p := l.pos
				for isCSSWS(l.at(p)) {
					p++
				}
				if q := l.at(p); q == '"' || q == '\'' {
					l.pos = save
					emit(ctFunction, name)
					continue
				}
				u, err := l.consumeURLToken()
				if err != nil {
					return nil, err
				}
				emit(ctURL, u)
				continue
			}
			emit(ctFunction, name)
		default:
			l.pos++
			emit(ctDelim, string(c))
		}
	}
	return toks, nil
}

// matchBrackets pairs every ( [ { token with its closing token. Unbalanced
// input is rejected rather than interpreted leniently.
func matchBrackets(toks []cssToken) ([]int, error) {
	match := make([]int, len(toks))
	for i := range match {
		match[i] = -1
	}
	type open struct {
		idx  int
		want cssTokType
	}
	var stack []open
	for i, t := range toks {
		switch t.typ {
		case ctLParen, ctFunction:
			stack = append(stack, open{i, ctRParen})
		case ctLBracket:
			stack = append(stack, open{i, ctRBracket})
		case ctLBrace:
			stack = append(stack, open{i, ctRBrace})
		case ctRParen, ctRBracket, ctRBrace:
			if len(stack) == 0 || stack[len(stack)-1].want != t.typ {
				return nil, errors.New("unbalanced brackets")
			}
			o := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			match[o.idx] = i
			match[i] = o.idx
		}
		if len(stack) > 256 {
			return nil, errors.New("brackets nested too deeply")
		}
	}
	if len(stack) != 0 {
		return nil, errors.New("unbalanced brackets")
	}
	return match, nil
}

// ---------------------------------------------------------------------------
// URL policy
// ---------------------------------------------------------------------------

var (
	cssSafeDataURL = regexp.MustCompile(`(?i)^data:(?:font/(?:woff2?|ttf|otf|sfnt)|application/(?:font-woff2?|x-font-ttf|x-font-otf|vnd\.ms-fontobject)|image/(?:png|jpe?g|webp|gif|avif|x-icon|vnd\.microsoft\.icon))(?:;[a-z0-9._=+-]+)*,`)
	cssURLScheme   = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.\-]*:`)
)

// cssURLFunctions are functions whose string arguments are fetched as URLs.
var cssURLFunctions = map[string]bool{
	"url": true, "src": true, "image": true, "image-set": true, "-webkit-image-set": true,
	"cross-fade": true, "-webkit-cross-fade": true, "paint": true,
}

// checkCSSURL enforces that a CSS URL is either an allow-listed data: URL, a
// pure fragment reference, or a package-relative path.
func checkCSSURL(raw string) error {
	// URL parsers strip ASCII tab/newline anywhere; normalise before judging.
	s := strings.NewReplacer("\t", "", "\n", "", "\r", "").Replace(raw)
	s = strings.TrimSpace(s)
	if s == "" || strings.HasPrefix(s, "#") {
		return nil
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7F {
			return cssReject("url(%q) contains control characters", raw)
		}
	}
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "data:") {
		if !cssSafeDataURL.MatchString(s) {
			return cssReject("unsafe data: url() is forbidden (only png/jpeg/webp/gif/avif/ico images and woff/woff2/ttf/otf fonts are allowed)")
		}
		return nil
	}
	if strings.HasPrefix(s, "//") || strings.HasPrefix(s, "\\") || strings.HasPrefix(s, "/") {
		return cssReject("external or absolute url(%q) is forbidden; use package-relative paths", raw)
	}
	if cssURLScheme.MatchString(s) {
		return cssReject("external or unsafe url(%q) is forbidden; only data: and package-relative urls are allowed", raw)
	}
	if strings.Contains(s, "\\") {
		return cssReject("url(%q) must not contain backslashes", raw)
	}
	pathPart := s
	if i := strings.IndexAny(pathPart, "?#"); i >= 0 {
		pathPart = pathPart[:i]
	}
	decoded, err := url.PathUnescape(pathPart)
	if err != nil {
		return cssReject("url(%q) has invalid percent-encoding", raw)
	}
	for _, cand := range []string{pathPart, decoded} {
		if strings.Contains(cand, "\\") {
			return cssReject("url(%q) must not contain backslashes", raw)
		}
		for _, seg := range strings.Split(cand, "/") {
			if seg == ".." {
				return cssReject("url(%q) must not traverse out of the package", raw)
			}
		}
		if cssURLScheme.MatchString(cand) || strings.HasPrefix(cand, "/") {
			return cssReject("external or unsafe url(%q) is forbidden", raw)
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Flat token checks (position independent, defence in depth)
// ---------------------------------------------------------------------------

var cssForbiddenIdents = map[string]bool{
	"behavior": true, "-ms-behavior": true, "-moz-binding": true,
}

func checkCSSFlat(toks []cssToken, match []int) error {
	for i, t := range toks {
		switch t.typ {
		case ctAtKeyword:
			switch strings.ToLower(t.val) {
			case "import":
				return cssReject("@import is forbidden")
			case "namespace":
				return cssReject("@namespace is forbidden")
			}
		case ctIdent:
			if cssForbiddenIdents[strings.ToLower(t.val)] {
				return cssReject("%s is forbidden", strings.ToLower(t.val))
			}
		case ctURL:
			if err := checkCSSURL(t.val); err != nil {
				return err
			}
		case ctFunction:
			name := strings.ToLower(t.val)
			switch {
			case name == "expression":
				return cssReject("expression() is forbidden")
			case cssURLFunctions[name]:
				end := match[i]
				for j := i + 1; j < end; j++ {
					switch toks[j].typ {
					case ctString:
						if err := checkCSSURL(toks[j].val); err != nil {
							return err
						}
					case ctFunction:
						// var()/env()/attr() could smuggle an external URL string in.
						switch strings.ToLower(toks[j].val) {
						case "var", "env", "attr":
							return cssReject("%s() inside %s() is forbidden", strings.ToLower(toks[j].val), name)
						}
					}
				}
			case name == "attr":
				if err := checkCSSAttrFunc(toks, match, i); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func checkCSSAttrFunc(toks []cssToken, match []int, i int) error {
	for j := i + 1; j < match[i]; j++ {
		if (toks[j].typ == ctIdent || toks[j].typ == ctFunction) && cssURLFunctions[strings.ToLower(toks[j].val)] {
			return cssReject("attr() with a url type is forbidden")
		}
	}
	// attr() combined with a URL function in the same declaration.
	lo := i
	for lo > 0 && toks[lo-1].typ != ctSemicolon && toks[lo-1].typ != ctLBrace && toks[lo-1].typ != ctRBrace {
		lo--
	}
	hi := i
	for hi < len(toks) && toks[hi].typ != ctSemicolon && toks[hi].typ != ctLBrace && toks[hi].typ != ctRBrace {
		hi++
	}
	for j := lo; j < hi; j++ {
		if toks[j].typ == ctURL || (toks[j].typ == ctFunction && cssURLFunctions[strings.ToLower(toks[j].val)]) {
			return cssReject("attr() combined with url()/image-set() in one declaration is forbidden")
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Structural pass: at-rule allow-list and selector scoping
// ---------------------------------------------------------------------------

type cssParser struct {
	toks  []cssToken
	match []int

	// Global-name namespace (empty namePrefix disables the check).
	themeID      string
	namePrefix   string
	enforceNames bool
}

func (p *cssParser) skipWS(i, end int) int {
	for i < end && p.toks[i].typ == ctWS {
		i++
	}
	return i
}

// preludeEnd scans a rule prelude starting at i and returns the index of the
// terminating "{" or ";" (or end when neither is present).
func (p *cssParser) preludeEnd(i, end int) int {
	for i < end {
		switch p.toks[i].typ {
		case ctLBrace, ctSemicolon:
			return i
		case ctLParen, ctFunction, ctLBracket:
			i = p.match[i] + 1
		case ctRBrace, ctRParen, ctRBracket:
			return i
		default:
			i++
		}
	}
	return end
}

func (p *cssParser) parseRuleList(start, end, depth int, keyframes bool) error {
	if depth > maxCSSRuleDepth {
		return cssReject("at-rules nested too deeply")
	}
	i := start
	for {
		i = p.skipWS(i, end)
		for i < end && (p.toks[i].typ == ctCDO || p.toks[i].typ == ctCDC || p.toks[i].typ == ctSemicolon) {
			i = p.skipWS(i+1, end)
		}
		if i >= end {
			return nil
		}
		t := p.toks[i]
		if t.typ == ctAtKeyword {
			next, err := p.parseAtRule(i, end, depth, keyframes)
			if err != nil {
				return err
			}
			i = next
			continue
		}
		pe := p.preludeEnd(i, end)
		if pe >= end || p.toks[pe].typ != ctLBrace {
			return cssReject("malformed rule near %q", p.describe(i))
		}
		prelude := p.toks[i:pe]
		if keyframes {
			if err := validateKeyframeSelector(prelude); err != nil {
				return err
			}
		} else if err := validateSelectorList(prelude); err != nil {
			return err
		}
		if err := p.checkDeclBlock(pe+1, p.match[pe]); err != nil {
			return err
		}
		i = p.match[pe] + 1
	}
}

func (p *cssParser) describe(i int) string {
	var sb strings.Builder
	for j := i; j < len(p.toks) && j < i+6; j++ {
		sb.WriteString(p.toks[j].val)
		sb.WriteByte(' ')
	}
	return strings.TrimSpace(sb.String())
}

func (p *cssParser) parseAtRule(i, end, depth int, keyframes bool) (int, error) {
	name := strings.ToLower(p.toks[i].val)
	pe := p.preludeEnd(i+1, end)
	statement := pe >= end || p.toks[pe].typ == ctSemicolon
	if pe < end && (p.toks[pe].typ == ctRBrace || p.toks[pe].typ == ctRParen || p.toks[pe].typ == ctRBracket) {
		return 0, cssReject("malformed @%s rule", name)
	}
	after := pe + 1
	if !statement {
		after = p.match[pe] + 1
	}
	if keyframes {
		return 0, cssReject("@%s is not allowed inside @keyframes", name)
	}
	switch name {
	case "charset":
		if !statement {
			return 0, cssReject("malformed @charset")
		}
	case "layer":
		if !statement {
			if err := p.parseRuleList(pe+1, p.match[pe], depth+1, false); err != nil {
				return 0, err
			}
		}
	case "media", "supports", "container":
		if statement {
			return 0, cssReject("@%s requires a block", name)
		}
		if err := p.parseRuleList(pe+1, p.match[pe], depth+1, false); err != nil {
			return 0, err
		}
	case "keyframes", "-webkit-keyframes", "-moz-keyframes":
		if statement {
			return 0, cssReject("@%s requires a block", name)
		}
		if err := p.checkKeyframesName(p.toks[i+1 : pe]); err != nil {
			return 0, err
		}
		if err := p.parseRuleList(pe+1, p.match[pe], depth+1, true); err != nil {
			return 0, err
		}
	case "font-face":
		if statement {
			return 0, cssReject("@font-face requires a block")
		}
		if err := p.checkDeclBlock(pe+1, p.match[pe]); err != nil {
			return 0, err
		}
		if err := p.checkFontFaceFamilies(pe+1, p.match[pe]); err != nil {
			return 0, err
		}
	default:
		return 0, cssReject("@%s is not allowed in theme CSS", name)
	}
	return after, nil
}

// checkDeclBlock verifies that a block contains only declarations: nested style
// rules and nested at-rules are rejected because they would bypass selector
// scoping (custom-property values may legally contain braces).
func (p *cssParser) checkDeclBlock(start, end int) error {
	i := start
	for i < end {
		i = p.skipWS(i, end)
		if i >= end {
			return nil
		}
		if p.toks[i].typ == ctAtKeyword {
			return cssReject("nested @%s inside a rule block is not supported", strings.ToLower(p.toks[i].val))
		}
		custom := p.toks[i].typ == ctIdent && strings.HasPrefix(p.toks[i].val, "--")
		for i < end && p.toks[i].typ != ctSemicolon {
			switch p.toks[i].typ {
			case ctLParen, ctFunction, ctLBracket:
				i = p.match[i] + 1
				continue
			case ctLBrace:
				if !custom {
					return cssReject("nested style rules are not supported; write the full scoped selector instead")
				}
				i = p.match[i] + 1
				continue
			}
			i++
		}
		i++ // skip ';'
	}
	return nil
}

func validateKeyframeSelector(prelude []cssToken) error {
	for _, t := range prelude {
		switch t.typ {
		case ctWS, ctComma, ctNumber:
		case ctIdent:
			if v := strings.ToLower(t.val); v != "from" && v != "to" {
				return cssReject("invalid keyframe selector %q", t.val)
			}
		default:
			return cssReject("invalid keyframe selector")
		}
	}
	return nil
}

var cssBlockedAttrNames = map[string]bool{
	"value": true, "href": true, "src": true, "srcset": true, "action": true,
	"formaction": true, "poster": true, "cite": true, "data": true,
}

func trimWS(toks []cssToken) []cssToken {
	for len(toks) > 0 && toks[0].typ == ctWS {
		toks = toks[1:]
	}
	for len(toks) > 0 && toks[len(toks)-1].typ == ctWS {
		toks = toks[:len(toks)-1]
	}
	return toks
}

// validateSelectorList enforces that every complex selector of a style rule is
// rooted at the theme scope attribute and does not use value-probing selectors.
func validateSelectorList(prelude []cssToken) error {
	prelude = trimWS(prelude)
	if len(prelude) == 0 {
		return cssReject("empty selector")
	}
	// Bracket structure is guaranteed balanced by matchBrackets.
	depth := 0
	start := 0
	var parts [][]cssToken
	for i, t := range prelude {
		switch t.typ {
		case ctLParen, ctFunction, ctLBracket:
			depth++
		case ctRParen, ctRBracket:
			depth--
		case ctComma:
			if depth == 0 {
				parts = append(parts, prelude[start:i])
				start = i + 1
			}
		}
	}
	parts = append(parts, prelude[start:])
	for _, part := range parts {
		if err := validateComplexSelector(trimWS(part)); err != nil {
			return err
		}
	}
	return nil
}

// isScopeAttr reports whether toks (the content between [ and ]) is exactly
// data-urmail-skin="active".
func isScopeAttr(toks []cssToken) bool {
	toks = trimWS(toks)
	if len(toks) != 3 {
		return false
	}
	return toks[0].typ == ctIdent && strings.EqualFold(toks[0].val, cssScopeAttrName) &&
		toks[1].isDelim("=") &&
		(toks[2].typ == ctString || toks[2].typ == ctIdent) && toks[2].val == cssScopeAttrValue
}

func validateComplexSelector(sel []cssToken) error {
	if len(sel) == 0 {
		return cssReject("empty selector")
	}
	// First compound selector: everything up to the first top-level combinator.
	depth := 0
	firstEnd := len(sel)
	scoped := false
scan:
	for i := 0; i < len(sel); i++ {
		t := sel[i]
		switch t.typ {
		case ctLParen, ctFunction:
			depth++
		case ctRParen:
			depth--
		case ctLBracket:
			if depth == 0 {
				end := i + 1
				for end < len(sel) && sel[end].typ != ctRBracket {
					end++
				}
				if end < len(sel) && isScopeAttr(sel[i+1:end]) {
					scoped = true
				}
			}
			depth++
		case ctRBracket:
			depth--
		case ctWS:
			if depth == 0 {
				firstEnd = i
				break scan
			}
		case ctDelim:
			if depth == 0 && (t.val == ">" || t.val == "+" || t.val == "~") {
				firstEnd = i
				break scan
			}
		}
	}
	if !scoped {
		return cssReject("selector %q must start with %s (or :root%s)", renderSelector(sel), ThemeSkinScopeSelector, ThemeSkinScopeSelector)
	}
	// Sibling combinators directly after the scope root would style elements
	// outside the skin subtree.
	if firstEnd < len(sel) {
		j := firstEnd
		for j < len(sel) && sel[j].typ == ctWS {
			j++
		}
		if j < len(sel) && (sel[j].isDelim("+") || sel[j].isDelim("~")) {
			return cssReject("selector %q must not use sibling combinators on the skin scope root", renderSelector(sel))
		}
	}
	return validateSelectorTokens(sel)
}

func renderSelector(sel []cssToken) string {
	var sb strings.Builder
	for _, t := range sel {
		switch t.typ {
		case ctString:
			sb.WriteString(strconv.Quote(t.val))
		case ctFunction:
			sb.WriteString(t.val + "(")
		case ctHash:
			sb.WriteString("#" + t.val)
		case ctNumber:
			sb.WriteString("#")
		default:
			sb.WriteString(t.val)
		}
	}
	return sb.String()
}

// validateSelectorTokens rejects value-probing attribute selectors anywhere in
// the selector and attribute-value matching inside :has().
func validateSelectorTokens(sel []cssToken) error {
	hasMatch, err := matchBrackets(sel)
	if err != nil {
		return cssReject("malformed selector %q", renderSelector(sel))
	}
	for i, t := range sel {
		switch {
		case t.typ == ctLBracket:
			end := hasMatch[i]
			inner := trimWS(sel[i+1 : end])
			name := ""
			for k := 0; k < len(inner); k++ {
				if inner[k].typ == ctIdent {
					name = strings.ToLower(inner[k].val)
					// namespace prefix "ns|attr"
					if k+2 < len(inner) && inner[k+1].isDelim("|") && inner[k+2].typ == ctIdent {
						name = strings.ToLower(inner[k+2].val)
					}
					break
				}
			}
			if cssBlockedAttrNames[name] {
				return cssReject("attribute selector [%s] is forbidden (value probing)", name)
			}
		case t.typ == ctFunction && strings.EqualFold(t.val, "has"):
			end := hasMatch[i]
			for j := i + 1; j < end; j++ {
				if sel[j].typ != ctLBracket {
					continue
				}
				for k := j + 1; k < hasMatch[j]; k++ {
					if sel[k].isDelim("=") {
						return cssReject(":has() with attribute value selectors is forbidden")
					}
				}
			}
		}
	}
	return nil
}

// SanitizeThemeCSS is the single gatekeeper for theme stylesheets. It rejects
// anything that could load external resources, execute script-like constructs,
// or restyle the UI outside the active skin scope. It runs at package install
// time and again whenever a stylesheet is served.
func SanitizeThemeCSS(data []byte) error {
	return sanitizeThemeCSS(data, "", false)
}

// enforceThemeCSSNamespace selects what happens to a theme stylesheet whose
// global names are not namespaced (see SanitizeThemeCSSForTheme): true rejects
// it, false only logs a warning. Frost (the official theme) declares no
// @keyframes/@font-face at all, so the strict mode is safe to ship.
const enforceThemeCSSNamespace = true

// ThemeCSSNamePrefix returns the prefix (e.g. "frost-") that every @keyframes
// name and @font-face family declared by theme themeID must start with. It is
// empty when themeID has no usable characters.
func ThemeCSSNamePrefix(themeID string) string {
	var sb strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(themeID)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_':
			sb.WriteRune(r)
		default:
			sb.WriteByte('-')
		}
	}
	id := strings.Trim(sb.String(), "-_")
	if id == "" {
		return ""
	}
	return id + "-"
}

// SanitizeThemeCSSForTheme runs SanitizeThemeCSS and additionally enforces the
// global-name namespace: @keyframes names and @font-face font-family values are
// global to the whole document, so a theme may only declare names starting with
// ThemeCSSNamePrefix(themeID); otherwise it could replace core animations or
// fonts. With an empty themeID only the plain rules apply.
func SanitizeThemeCSSForTheme(data []byte, themeID string) error {
	return sanitizeThemeCSS(data, themeID, enforceThemeCSSNamespace)
}

func sanitizeThemeCSS(data []byte, themeID string, enforceNames bool) error {
	if len(data) > maxThemeCSSBytes {
		return cssReject("stylesheet exceeds %d bytes", maxThemeCSSBytes)
	}
	toks, err := tokenizeCSS(string(data))
	if err != nil {
		return cssReject("%v", err)
	}
	match, err := matchBrackets(toks)
	if err != nil {
		return cssReject("%v", err)
	}
	if err := checkCSSFlat(toks, match); err != nil {
		return err
	}
	p := &cssParser{toks: toks, match: match, themeID: themeID, namePrefix: ThemeCSSNamePrefix(themeID), enforceNames: enforceNames}
	return p.parseRuleList(0, len(toks), 0, false)
}

// checkGlobalName validates one globally scoped name (kind is "@keyframes" or
// "@font-face font-family") against the theme namespace prefix. Violations are
// rejected or only logged depending on the enforcement mode.
func (p *cssParser) checkGlobalName(kind, name string) error {
	if p.namePrefix == "" || strings.HasPrefix(strings.ToLower(name), p.namePrefix) {
		return nil
	}
	if p.enforceNames {
		return cssReject("%s name %q must start with the theme prefix %q (names are global to the page)", kind, name, p.namePrefix)
	}
	slog.Warn("theme CSS declares a global name outside its namespace",
		"theme_id", p.themeID, "kind", kind, "name", name, "required_prefix", p.namePrefix)
	return nil
}

// checkKeyframesName validates the prelude of a @keyframes rule (toks i+1..pe).
func (p *cssParser) checkKeyframesName(prelude []cssToken) error {
	if p.namePrefix == "" {
		return nil
	}
	prelude = trimWS(prelude)
	if len(prelude) != 1 || (prelude[0].typ != ctIdent && prelude[0].typ != ctString) {
		return cssReject("malformed @keyframes name")
	}
	return p.checkGlobalName("@keyframes", prelude[0].val)
}

// checkFontFaceFamilies validates every font-family descriptor inside the
// @font-face block spanning start..end.
func (p *cssParser) checkFontFaceFamilies(start, end int) error {
	if p.namePrefix == "" {
		return nil
	}
	i := start
	for i < end {
		// Locate the declaration [i, semi).
		semi := i
		for semi < end && p.toks[semi].typ != ctSemicolon {
			switch p.toks[semi].typ {
			case ctLParen, ctFunction, ctLBracket, ctLBrace:
				semi = p.match[semi] + 1
				continue
			}
			semi++
		}
		decl := trimWS(p.toks[i:min(semi, end)])
		i = semi + 1
		if len(decl) < 2 || decl[0].typ != ctIdent || !strings.EqualFold(decl[0].val, "font-family") {
			continue
		}
		rest := trimWS(decl[1:])
		if len(rest) == 0 || rest[0].typ != ctColon {
			continue
		}
		value := trimWS(rest[1:])
		var parts []string
		for _, t := range value {
			switch t.typ {
			case ctWS:
			case ctIdent, ctString:
				parts = append(parts, t.val)
			default:
				return cssReject("malformed @font-face font-family")
			}
		}
		if len(parts) == 0 {
			return cssReject("malformed @font-face font-family")
		}
		if err := p.checkGlobalName("@font-face font-family", strings.Join(parts, " ")); err != nil {
			return err
		}
	}
	return nil
}
