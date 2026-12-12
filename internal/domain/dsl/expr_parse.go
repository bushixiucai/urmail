package dsl

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// 受限表达式（设计 §5.6「交互」）。
//
// 语法（只有函数调用与路径取值，没有运算符、循环、递归、赋值与任意标识符调用）：
//
//	expr    := literal | path | call
//	literal := number | string | true | false | null
//	number  := ['-'] digits ['.' digits]            （无指数；至多 20 个字符）
//	string  := '…' | "…"                            （转义仅 \\ \' \" \n \t）
//	path    := root { '.' name | '[' index ']' | '[' string ']' }
//	root    := state | row | input | user | data | ctx | '$' '.' <上述之一>
//	call    := fname '(' [ expr { ',' expr } ] ')'
//
// 解析是手写的递归下降，不使用正则，因此没有回溯风险；长度、深度、节点数与调用参数数都有硬上限。
// Go 与 TypeScript 两侧实现必须保持逐字一致，并共用 sdk/dsl/fixtures/expressions.json。

// 表达式上限。
const (
	// MaxExprBytes 是表达式源文本的 UTF-8 字节上限。
	MaxExprBytes = 2048
	// MaxExprDepth 是调用嵌套深度上限。
	MaxExprDepth = 8
	// MaxExprNodes 是 AST 节点数上限。
	MaxExprNodes = 128
	// MaxExprArgs 是单次调用的参数数上限。
	MaxExprArgs = 8
	// MaxExprPathSegments 是路径段数上限（不含根）。
	MaxExprPathSegments = 8
	// MaxExprSteps 是求值步数上限。
	MaxExprSteps = 1000
	// MaxExprStringBytes 是任一字符串求值结果（含中间结果）的 UTF-8 字节上限。
	MaxExprStringBytes = 4096
	// MaxExprIndex 是路径下标上限。
	MaxExprIndex = 9999
	// maxNumberLiteralLen 是数字字面量的字符数上限。
	maxNumberLiteralLen = 20
)

// 表达式错误码。
const (
	ErrExprSyntax          = "EXPR_SYNTAX"
	ErrExprTooLong         = "EXPR_TOO_LONG"
	ErrExprTooDeep         = "EXPR_TOO_DEEP"
	ErrExprTooComplex      = "EXPR_TOO_COMPLEX"
	ErrExprUnknownFunction = "EXPR_UNKNOWN_FUNCTION"
	ErrExprArity           = "EXPR_ARITY"
	ErrExprUnknownRoot     = "EXPR_UNKNOWN_ROOT"
	ErrExprForbiddenKey    = "EXPR_FORBIDDEN_KEY"
	ErrExprType            = "EXPR_TYPE"
	ErrExprRange           = "EXPR_RANGE"
	ErrExprDivZero         = "EXPR_DIV_ZERO"
	ErrExprInvalidDate     = "EXPR_INVALID_DATE"
	ErrExprResultTooLarge  = "EXPR_RESULT_TOO_LARGE"
)

// ExprError 是表达式解析 / 求值错误。Code 是稳定的机器码（与 TS 侧一致），Pos 是源文本中的大致位置（不参与一致性比对）。
type ExprError struct {
	Code    string
	Message string
	Pos     int
}

func (e *ExprError) Error() string {
	if e.Pos >= 0 {
		return fmt.Sprintf("%s: %s (at %d)", e.Code, e.Message, e.Pos)
	}
	return e.Code + ": " + e.Message
}

// ExprErrorCode 返回 err 对应的表达式错误码；不是 *ExprError 时返回空串。
func ExprErrorCode(err error) string {
	if e, ok := err.(*ExprError); ok { //nolint:errorlint // 仅本包构造
		return e.Code
	}
	return ""
}

func exprErr(code string, pos int, format string, args ...any) *ExprError {
	return &ExprError{Code: code, Message: fmt.Sprintf(format, args...), Pos: pos}
}

// 表达式作用域根（白名单）。表达式只能从这些根取值；`$` 是作用域整体的别名（`$.state.x` ≡ `state.x`）。
const (
	RootState = "state" // 视图本地状态
	RootRow   = "row"   // 当前行（list / table / board / timeline / detail 的条目作用域）
	RootInput = "input" // 视图入参、表单值或动作载荷
	RootUser  = "user"  // 当前成员（mailbox、display_name、tz 等，由渲染器注入）
	RootData  = "data"  // 已声明数据源的结果：data.<source>.items / .value / .count
	RootCtx   = "ctx"   // 插槽上下文（ui-contract.json 中该插槽的 context 字段）
)

var exprRoots = map[string]bool{RootState: true, RootRow: true, RootInput: true, RootUser: true, RootData: true, RootCtx: true}

type exprKind uint8

const (
	exprLit exprKind = iota
	exprPath
	exprCall
)

type pathSeg struct {
	key   string
	idx   int
	isIdx bool
}

type exprNode struct {
	kind exprKind
	lit  any // nil / bool / float64 / string
	root string
	segs []pathSeg
	fn   string
	args []*exprNode
	pos  int
}

type tokKind uint8

const (
	tokEOF tokKind = iota
	tokIdent
	tokNumber
	tokString
	tokPunct
)

type token struct {
	kind tokKind
	text string
	pos  int
}

type exprParser struct {
	src   string
	toks  []token
	i     int
	nodes int
}

func isIdentStart(r rune) bool {
	return r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
}

func isDigit(r rune) bool { return r >= '0' && r <= '9' }

func isIdentPart(r rune) bool { return isIdentStart(r) || isDigit(r) }

// lex 把源文本切成记号；只接受 ASCII（字符串字面量内允许任意非控制字符）。
func lex(src string) ([]token, *ExprError) {
	var toks []token
	rs := []rune(src)
	i := 0
	bytePos := func(ri int) int { return len(string(rs[:ri])) }
	for i < len(rs) {
		r := rs[i]
		switch {
		case r == ' ' || r == '\t' || r == '\n' || r == '\r':
			i++
		case r == '(' || r == ')' || r == ',' || r == '.' || r == '[' || r == ']':
			toks = append(toks, token{tokPunct, string(r), i})
			i++
		case r == '$':
			toks = append(toks, token{tokIdent, "$", i})
			i++
		case isIdentStart(r):
			j := i
			for j < len(rs) && isIdentPart(rs[j]) {
				j++
			}
			toks = append(toks, token{tokIdent, string(rs[i:j]), i})
			i = j
		case isDigit(r) || (r == '-' && i+1 < len(rs) && isDigit(rs[i+1])):
			j := i
			if r == '-' {
				j++
			}
			for j < len(rs) && isDigit(rs[j]) {
				j++
			}
			if j < len(rs) && rs[j] == '.' && j+1 < len(rs) && isDigit(rs[j+1]) {
				j++
				for j < len(rs) && isDigit(rs[j]) {
					j++
				}
			}
			if j-i > maxNumberLiteralLen {
				return nil, exprErr(ErrExprSyntax, bytePos(i), "number literal is too long")
			}
			toks = append(toks, token{tokNumber, string(rs[i:j]), i})
			i = j
		case r == '\'' || r == '"':
			quote := r
			var sb strings.Builder
			j := i + 1
			closed := false
			for j < len(rs) {
				c := rs[j]
				if c == quote {
					closed = true
					j++
					break
				}
				if c < 0x20 || c == 0x7f {
					return nil, exprErr(ErrExprSyntax, bytePos(j), "control character in string literal")
				}
				if c == '\\' {
					j++
					if j >= len(rs) {
						break
					}
					switch rs[j] {
					case '\\', '\'', '"':
						sb.WriteRune(rs[j])
					case 'n':
						sb.WriteByte('\n')
					case 't':
						sb.WriteByte('\t')
					default:
						return nil, exprErr(ErrExprSyntax, bytePos(j), "unsupported escape sequence")
					}
					j++
					continue
				}
				sb.WriteRune(c)
				j++
			}
			if !closed {
				return nil, exprErr(ErrExprSyntax, bytePos(i), "unterminated string literal")
			}
			if sb.Len() > MaxExprStringBytes {
				return nil, exprErr(ErrExprResultTooLarge, bytePos(i), "string literal exceeds %d bytes", MaxExprStringBytes)
			}
			toks = append(toks, token{tokString, sb.String(), i})
			i = j
		default:
			return nil, exprErr(ErrExprSyntax, bytePos(i), "unexpected character %q", r)
		}
	}
	toks = append(toks, token{tokEOF, "", len(rs)})
	return toks, nil
}

// parseExpr 解析表达式为 AST，同时完成静态校验（函数名、参数个数、作用域根、禁用键、规模上限）。
func parseExpr(src string) (*exprNode, *ExprError) {
	if len(src) > MaxExprBytes {
		return nil, exprErr(ErrExprTooLong, 0, "expression exceeds %d bytes", MaxExprBytes)
	}
	if !utf8.ValidString(src) {
		return nil, exprErr(ErrExprSyntax, 0, "expression is not valid UTF-8")
	}
	if strings.TrimSpace(src) == "" {
		return nil, exprErr(ErrExprSyntax, 0, "expression is empty")
	}
	toks, lerr := lex(src)
	if lerr != nil {
		return nil, lerr
	}
	p := &exprParser{src: src, toks: toks}
	n, err := p.parseValue(1)
	if err != nil {
		return nil, err
	}
	if t := p.peek(); t.kind != tokEOF {
		return nil, exprErr(ErrExprSyntax, t.pos, "unexpected token %q", t.text)
	}
	return n, nil
}

// ValidateExpr 静态校验表达式（语法、已知函数与参数个数、作用域根、规模上限）；不需要任何数据。
// 只在运行期才能发现的错误（类型不匹配、除零等）不在此报告。
func ValidateExpr(expr string) error {
	if _, err := parseExpr(expr); err != nil {
		return err
	}
	return nil
}

func (p *exprParser) peek() token { return p.toks[p.i] }

func (p *exprParser) next() token {
	t := p.toks[p.i]
	if t.kind != tokEOF {
		p.i++
	}
	return t
}

func (p *exprParser) expectPunct(s string) *ExprError {
	t := p.next()
	if t.kind != tokPunct || t.text != s {
		return exprErr(ErrExprSyntax, t.pos, "expected %q", s)
	}
	return nil
}

func (p *exprParser) bump(pos int) *ExprError {
	p.nodes++
	if p.nodes > MaxExprNodes {
		return exprErr(ErrExprTooComplex, pos, "expression exceeds %d nodes", MaxExprNodes)
	}
	return nil
}

func (p *exprParser) parseValue(depth int) (*exprNode, *ExprError) {
	if depth > MaxExprDepth {
		return nil, exprErr(ErrExprTooDeep, p.peek().pos, "expression nesting exceeds %d", MaxExprDepth)
	}
	t := p.next()
	if err := p.bump(t.pos); err != nil {
		return nil, err
	}
	switch t.kind {
	case tokNumber:
		f, err := strconv.ParseFloat(t.text, 64)
		if err != nil {
			return nil, exprErr(ErrExprSyntax, t.pos, "invalid number %q", t.text)
		}
		if f == 0 {
			f = 0 // 规范化 -0
		}
		return &exprNode{kind: exprLit, lit: f, pos: t.pos}, nil
	case tokString:
		return &exprNode{kind: exprLit, lit: t.text, pos: t.pos}, nil
	case tokIdent:
		return p.parseIdent(t, depth)
	case tokEOF:
		return nil, exprErr(ErrExprSyntax, t.pos, "unexpected end of expression")
	default:
		return nil, exprErr(ErrExprSyntax, t.pos, "unexpected token %q", t.text)
	}
}

func (p *exprParser) parseIdent(t token, depth int) (*exprNode, *ExprError) {
	nt := p.peek()
	if nt.kind == tokPunct && nt.text == "(" {
		return p.parseCall(t, depth)
	}
	switch t.text {
	case "true":
		return &exprNode{kind: exprLit, lit: true, pos: t.pos}, nil
	case "false":
		return &exprNode{kind: exprLit, lit: false, pos: t.pos}, nil
	case "null":
		return &exprNode{kind: exprLit, lit: nil, pos: t.pos}, nil
	}
	root := t.text
	if root == "$" {
		// `$` 必须紧跟 `.<根>`。
		if d := p.next(); d.kind != tokPunct || d.text != "." {
			return nil, exprErr(ErrExprSyntax, t.pos, "'$' must be followed by '.<root>'")
		}
		r := p.next()
		if r.kind != tokIdent {
			return nil, exprErr(ErrExprSyntax, r.pos, "expected a root name after '$.'")
		}
		root = r.text
	}
	if !exprRoots[root] {
		return nil, exprErr(ErrExprUnknownRoot, t.pos, "unknown identifier %q (allowed roots: state, row, input, user, data, ctx)", root)
	}
	n := &exprNode{kind: exprPath, root: root, pos: t.pos}
	for {
		nt := p.peek()
		if nt.kind != tokPunct {
			break
		}
		switch nt.text {
		case ".":
			p.next()
			name := p.next()
			if name.kind != tokIdent || name.text == "$" {
				return nil, exprErr(ErrExprSyntax, name.pos, "expected a property name after '.'")
			}
			if err := checkKey(name.text, name.pos); err != nil {
				return nil, err
			}
			n.segs = append(n.segs, pathSeg{key: name.text})
		case "[":
			p.next()
			it := p.next()
			switch it.kind {
			case tokNumber:
				idx, err := strconv.Atoi(it.text)
				if err != nil || idx < 0 || idx > MaxExprIndex {
					return nil, exprErr(ErrExprSyntax, it.pos, "index must be an integer in 0..%d", MaxExprIndex)
				}
				n.segs = append(n.segs, pathSeg{idx: idx, isIdx: true})
			case tokString:
				if err := checkKey(it.text, it.pos); err != nil {
					return nil, err
				}
				n.segs = append(n.segs, pathSeg{key: it.text})
			default:
				return nil, exprErr(ErrExprSyntax, it.pos, "expected an index or a quoted key inside []")
			}
			if err := p.expectPunct("]"); err != nil {
				return nil, err
			}
		default:
			return n, nil
		}
		if len(n.segs) > MaxExprPathSegments {
			return nil, exprErr(ErrExprTooComplex, t.pos, "path exceeds %d segments", MaxExprPathSegments)
		}
		if err := p.bump(t.pos); err != nil {
			return nil, err
		}
	}
	return n, nil
}

// checkKey 拒绝原型污染键与双下划线前缀键。
func checkKey(k string, pos int) *ExprError {
	if k == "" || IsForbiddenKey(k) {
		return exprErr(ErrExprForbiddenKey, pos, "key %q is not allowed", k)
	}
	return nil
}

// IsForbiddenKey 判断键名是否会引发原型污染（__proto__ / constructor / prototype）或带双下划线前缀。
func IsForbiddenKey(k string) bool {
	return k == "__proto__" || k == "constructor" || k == "prototype" || strings.HasPrefix(k, "__")
}

func (p *exprParser) parseCall(name token, depth int) (*exprNode, *ExprError) {
	spec, ok := exprFuncs[name.text]
	if !ok {
		return nil, exprErr(ErrExprUnknownFunction, name.pos, "unknown function %q", name.text)
	}
	p.next() // (
	n := &exprNode{kind: exprCall, fn: name.text, pos: name.pos}
	if nt := p.peek(); nt.kind == tokPunct && nt.text == ")" {
		p.next()
	} else {
		for {
			arg, err := p.parseValue(depth + 1)
			if err != nil {
				return nil, err
			}
			n.args = append(n.args, arg)
			if len(n.args) > MaxExprArgs {
				return nil, exprErr(ErrExprArity, name.pos, "%s accepts at most %d arguments", name.text, MaxExprArgs)
			}
			t := p.next()
			if t.kind == tokPunct && t.text == "," {
				continue
			}
			if t.kind == tokPunct && t.text == ")" {
				break
			}
			return nil, exprErr(ErrExprSyntax, t.pos, "expected ',' or ')'")
		}
	}
	if len(n.args) < spec.min || len(n.args) > spec.max {
		return nil, exprErr(ErrExprArity, name.pos, "%s expects %s argument(s), got %d", name.text, spec.arityText(), len(n.args))
	}
	return n, nil
}

func (s funcSpec) arityText() string {
	if s.min == s.max {
		return strconv.Itoa(s.min)
	}
	return fmt.Sprintf("%d-%d", s.min, s.max)
}

// exprRef 是表达式引用的一个路径：根与首段键（用于校验 state.<k> / data.<source> 是否已声明）。
type exprRef struct {
	root  string
	first string // 首个键段；无或为下标时为空
}

// collectRefs 收集 AST 中的全部路径引用。
func collectRefs(n *exprNode, out *[]exprRef) {
	switch n.kind {
	case exprPath:
		ref := exprRef{root: n.root}
		if len(n.segs) > 0 && !n.segs[0].isIdx {
			ref.first = n.segs[0].key
		}
		*out = append(*out, ref)
	case exprCall:
		for _, a := range n.args {
			collectRefs(a, out)
		}
	}
}
