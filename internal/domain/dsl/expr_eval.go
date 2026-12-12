package dsl

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// maxSafeNumber 是求值允许的数字绝对值上限（JS 与 Go 的 float64 在该范围内格式化结果一致）。
const maxSafeNumber = 1e15

// EvalExpr 在作用域 scope 内求值表达式。now() 使用系统时钟。
//
// scope 只接受 JSON 形态的值（nil / bool / 数字 / string / []any / map[string]any，以及常见的
// []string、[]map[string]any、map[string]string 与各整数类型）；根键必须是白名单之一
// （state、row、input、user、data、ctx），其它键被忽略。路径缺失一律得到 nil（不报错）。
func EvalExpr(expr string, scope map[string]any) (any, error) {
	return EvalExprAt(expr, scope, time.Now())
}

// EvalExprAt 与 EvalExpr 相同，但 now() 取给定时间（用于确定性测试与服务端固定快照）。
func EvalExprAt(expr string, scope map[string]any, now time.Time) (any, error) {
	n, perr := parseExpr(expr)
	if perr != nil {
		return nil, perr
	}
	ev := &evaluator{scope: scope, now: now.UTC()}
	v, err := ev.eval(n)
	if err != nil {
		return nil, err
	}
	return v, nil
}

type evaluator struct {
	scope map[string]any
	now   time.Time
	steps int
}

func (e *evaluator) step(pos int) *ExprError {
	e.steps++
	if e.steps > MaxExprSteps {
		return exprErr(ErrExprTooComplex, pos, "evaluation exceeds %d steps", MaxExprSteps)
	}
	return nil
}

func (e *evaluator) eval(n *exprNode) (any, *ExprError) {
	if err := e.step(n.pos); err != nil {
		return nil, err
	}
	switch n.kind {
	case exprLit:
		return n.lit, nil
	case exprPath:
		return e.path(n)
	default:
		return e.call(n)
	}
}

func (e *evaluator) path(n *exprNode) (any, *ExprError) {
	if !exprRoots[n.root] {
		return nil, exprErr(ErrExprUnknownRoot, n.pos, "unknown root %q", n.root)
	}
	cur, ok := e.scope[n.root]
	if !ok {
		return nil, nil
	}
	cur, err := normalize(cur, n.pos)
	if err != nil {
		return nil, err
	}
	for _, s := range n.segs {
		switch c := cur.(type) {
		case map[string]any:
			if s.isIdx {
				return nil, nil
			}
			next, ok := c[s.key]
			if !ok {
				return nil, nil
			}
			cur, err = normalize(next, n.pos)
		case []any:
			if !s.isIdx || s.idx >= len(c) {
				return nil, nil
			}
			cur, err = normalize(c[s.idx], n.pos)
		default:
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
	}
	return cur, nil
}

// normalize 把作用域里的值规整为 nil / bool / float64 / string / []any / map[string]any。
func normalize(v any, pos int) (any, *ExprError) {
	switch x := v.(type) {
	case nil, bool, string, []any, map[string]any:
		return x, nil
	case float64:
		return finite(x, pos)
	case float32:
		return finite(float64(x), pos)
	case int:
		return finite(float64(x), pos)
	case int8:
		return float64(x), nil
	case int16:
		return float64(x), nil
	case int32:
		return float64(x), nil
	case int64:
		return finite(float64(x), pos)
	case uint:
		return finite(float64(x), pos)
	case uint8:
		return float64(x), nil
	case uint16:
		return float64(x), nil
	case uint32:
		return float64(x), nil
	case uint64:
		return finite(float64(x), pos)
	case json.Number:
		f, err := x.Float64()
		if err != nil {
			return nil, exprErr(ErrExprType, pos, "invalid number in scope")
		}
		return finite(f, pos)
	case []string:
		out := make([]any, len(x))
		for i, s := range x {
			out[i] = s
		}
		return out, nil
	case []map[string]any:
		out := make([]any, len(x))
		for i, m := range x {
			out[i] = m
		}
		return out, nil
	case map[string]string:
		out := make(map[string]any, len(x))
		for k, s := range x {
			out[k] = s
		}
		return out, nil
	default:
		return nil, exprErr(ErrExprType, pos, "unsupported value type %T in scope", v)
	}
}

func finite(f float64, pos int) (any, *ExprError) {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return nil, exprErr(ErrExprRange, pos, "non-finite number")
	}
	if f == 0 {
		f = 0
	}
	return f, nil
}

// funcSpec 描述一个纯函数的参数个数；lazy 表示参数由函数自行求值（短路）。
type funcSpec struct {
	min, max int
	lazy     bool
	fn       func(e *evaluator, n *exprNode, args []any) (any, *ExprError)
}

var exprFuncs map[string]funcSpec

func init() {
	exprFuncs = map[string]funcSpec{
		"eq":            {2, 2, false, fnEq},
		"ne":            {2, 2, false, fnNe},
		"lt":            {2, 2, false, fnCmp("lt")},
		"lte":           {2, 2, false, fnCmp("lte")},
		"gt":            {2, 2, false, fnCmp("gt")},
		"gte":           {2, 2, false, fnCmp("gte")},
		"and":           {2, MaxExprArgs, true, fnAnd},
		"or":            {2, MaxExprArgs, true, fnOr},
		"not":           {1, 1, false, fnNot},
		"if":            {3, 3, true, fnIf},
		"coalesce":      {2, MaxExprArgs, true, fnCoalesce},
		"concat":        {1, MaxExprArgs, false, fnConcat},
		"upper":         {1, 1, false, fnUpper},
		"lower":         {1, 1, false, fnLower},
		"trim":          {1, 1, false, fnTrim},
		"len":           {1, 1, false, fnLen},
		"contains":      {2, 2, false, fnContains},
		"starts_with":   {2, 2, false, fnStartsWith},
		"is_empty":      {1, 1, false, fnIsEmpty},
		"add":           {2, 2, false, fnArith("add")},
		"sub":           {2, 2, false, fnArith("sub")},
		"mul":           {2, 2, false, fnArith("mul")},
		"div":           {2, 2, false, fnArith("div")},
		"format_number": {1, 3, false, fnFormatNumber},
		"format_date":   {1, 3, false, fnFormatDate},
		"now":           {0, 0, false, fnNow},
	}
}

func (e *evaluator) call(n *exprNode) (any, *ExprError) {
	spec := exprFuncs[n.fn]
	if spec.lazy {
		return spec.fn(e, n, nil)
	}
	args := make([]any, len(n.args))
	for i, a := range n.args {
		v, err := e.eval(a)
		if err != nil {
			return nil, err
		}
		args[i] = v
	}
	return spec.fn(e, n, args)
}

// ---- 类型辅助 ----

func typeName(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case float64:
		return "number"
	case string:
		return "string"
	case []any:
		return "array"
	default:
		return "object"
	}
}

func isScalar(v any) bool {
	switch v.(type) {
	case nil, bool, float64, string:
		return true
	}
	return false
}

func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case float64:
		return x != 0
	case string:
		return x != ""
	case []any:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	}
	return false
}

func typeErr(n *exprNode, format string, args ...any) *ExprError {
	return exprErr(ErrExprType, n.pos, format, args...)
}

// stringArg 取字符串参数；nil 视为空串。
func stringArg(n *exprNode, name string, v any) (string, *ExprError) {
	switch x := v.(type) {
	case nil:
		return "", nil
	case string:
		return x, nil
	}
	return "", typeErr(n, "%s expects a string, got %s", name, typeName(v))
}

func numberArg(n *exprNode, name string, v any) (float64, *ExprError) {
	if x, ok := v.(float64); ok {
		return x, nil
	}
	return 0, typeErr(n, "%s expects a number, got %s", name, typeName(v))
}

// ---- 比较 ----

func scalarEq(a, b any) bool {
	switch x := a.(type) {
	case nil:
		return b == nil
	case bool:
		y, ok := b.(bool)
		return ok && x == y
	case float64:
		y, ok := b.(float64)
		return ok && x == y
	case string:
		y, ok := b.(string)
		return ok && x == y
	}
	return false
}

func fnEq(_ *evaluator, n *exprNode, a []any) (any, *ExprError) {
	if !isScalar(a[0]) || !isScalar(a[1]) {
		return nil, typeErr(n, "eq compares scalars and null only")
	}
	return scalarEq(a[0], a[1]), nil
}

func fnNe(_ *evaluator, n *exprNode, a []any) (any, *ExprError) {
	if !isScalar(a[0]) || !isScalar(a[1]) {
		return nil, typeErr(n, "ne compares scalars and null only")
	}
	return !scalarEq(a[0], a[1]), nil
}

func fnCmp(op string) func(*evaluator, *exprNode, []any) (any, *ExprError) {
	return func(_ *evaluator, n *exprNode, a []any) (any, *ExprError) {
		if a[0] == nil || a[1] == nil {
			return false, nil
		}
		var c int
		switch x := a[0].(type) {
		case float64:
			y, ok := a[1].(float64)
			if !ok {
				return nil, typeErr(n, "%s cannot compare number with %s", op, typeName(a[1]))
			}
			switch {
			case x < y:
				c = -1
			case x > y:
				c = 1
			}
		case string:
			y, ok := a[1].(string)
			if !ok {
				return nil, typeErr(n, "%s cannot compare string with %s", op, typeName(a[1]))
			}
			c = strings.Compare(x, y) // UTF-8 字节序 == 码点序
		default:
			return nil, typeErr(n, "%s compares numbers or strings only", op)
		}
		switch op {
		case "lt":
			return c < 0, nil
		case "lte":
			return c <= 0, nil
		case "gt":
			return c > 0, nil
		default:
			return c >= 0, nil
		}
	}
}

// ---- 逻辑（短路） ----

func fnAnd(e *evaluator, n *exprNode, _ []any) (any, *ExprError) {
	for _, a := range n.args {
		v, err := e.eval(a)
		if err != nil {
			return nil, err
		}
		if !truthy(v) {
			return false, nil
		}
	}
	return true, nil
}

func fnOr(e *evaluator, n *exprNode, _ []any) (any, *ExprError) {
	for _, a := range n.args {
		v, err := e.eval(a)
		if err != nil {
			return nil, err
		}
		if truthy(v) {
			return true, nil
		}
	}
	return false, nil
}

func fnNot(_ *evaluator, _ *exprNode, a []any) (any, *ExprError) { return !truthy(a[0]), nil }

func fnIf(e *evaluator, n *exprNode, _ []any) (any, *ExprError) {
	c, err := e.eval(n.args[0])
	if err != nil {
		return nil, err
	}
	if truthy(c) {
		return e.eval(n.args[1])
	}
	return e.eval(n.args[2])
}

func fnCoalesce(e *evaluator, n *exprNode, _ []any) (any, *ExprError) {
	var last any
	for _, a := range n.args {
		v, err := e.eval(a)
		if err != nil {
			return nil, err
		}
		if v != nil {
			return v, nil
		}
		last = v
	}
	return last, nil
}

// ---- 字符串 ----

// numToString 是数字的规范文本：整数无小数点；其余为最短十进制表示（不使用指数）。
// 绝对值 ≥ 1e15，或非零且 < 1e-6 的数没有跨语言一致的无指数表示，一律报 EXPR_RANGE。
func numToString(n *exprNode, f float64) (string, *ExprError) {
	if f == 0 {
		return "0", nil
	}
	if a := math.Abs(f); a >= maxSafeNumber || a < 1e-6 {
		return "", exprErr(ErrExprRange, n.pos, "number cannot be converted to text (|n| must be below 1e15 and, if non-zero, at least 1e-6)")
	}
	return strconv.FormatFloat(f, 'f', -1, 64), nil
}

func toText(n *exprNode, v any) (string, *ExprError) {
	switch x := v.(type) {
	case nil:
		return "", nil
	case string:
		return x, nil
	case bool:
		if x {
			return "true", nil
		}
		return "false", nil
	case float64:
		return numToString(n, x)
	}
	return "", typeErr(n, "concat accepts scalars only, got %s", typeName(v))
}

func fnConcat(_ *evaluator, n *exprNode, a []any) (any, *ExprError) {
	var sb strings.Builder
	for _, v := range a {
		s, err := toText(n, v)
		if err != nil {
			return nil, err
		}
		sb.WriteString(s)
		if sb.Len() > MaxExprStringBytes {
			return nil, exprErr(ErrExprResultTooLarge, n.pos, "string result exceeds %d bytes", MaxExprStringBytes)
		}
	}
	return sb.String(), nil
}

func asciiMap(s string, upper bool) string {
	b := []byte(s)
	for i, c := range b {
		if upper && c >= 'a' && c <= 'z' {
			b[i] = c - 32
		} else if !upper && c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}

func fnUpper(_ *evaluator, n *exprNode, a []any) (any, *ExprError) {
	s, err := stringArg(n, "upper", a[0])
	if err != nil {
		return nil, err
	}
	return asciiMap(s, true), nil
}

func fnLower(_ *evaluator, n *exprNode, a []any) (any, *ExprError) {
	s, err := stringArg(n, "lower", a[0])
	if err != nil {
		return nil, err
	}
	return asciiMap(s, false), nil
}

func isASCIISpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }

func fnTrim(_ *evaluator, n *exprNode, a []any) (any, *ExprError) {
	s, err := stringArg(n, "trim", a[0])
	if err != nil {
		return nil, err
	}
	i, j := 0, len(s)
	for i < j && isASCIISpace(s[i]) {
		i++
	}
	for j > i && isASCIISpace(s[j-1]) {
		j--
	}
	return s[i:j], nil
}

func fnLen(_ *evaluator, n *exprNode, a []any) (any, *ExprError) {
	switch x := a[0].(type) {
	case nil:
		return 0.0, nil
	case string:
		return float64(utf8.RuneCountInString(x)), nil
	case []any:
		return float64(len(x)), nil
	case map[string]any:
		return float64(len(x)), nil
	}
	return nil, typeErr(n, "len expects a string, array, object or null, got %s", typeName(a[0]))
}

func fnContains(_ *evaluator, n *exprNode, a []any) (any, *ExprError) {
	switch h := a[0].(type) {
	case nil:
		return false, nil
	case string:
		needle, ok := a[1].(string)
		if !ok {
			if a[1] == nil {
				return false, nil
			}
			return nil, typeErr(n, "contains on a string expects a string needle, got %s", typeName(a[1]))
		}
		return strings.Contains(h, needle), nil
	case []any:
		if !isScalar(a[1]) {
			return nil, typeErr(n, "contains on an array expects a scalar needle")
		}
		for _, it := range h {
			if scalarEq(it, a[1]) {
				return true, nil
			}
		}
		return false, nil
	}
	return nil, typeErr(n, "contains expects a string, array or null, got %s", typeName(a[0]))
}

func fnStartsWith(_ *evaluator, n *exprNode, a []any) (any, *ExprError) {
	s, err := stringArg(n, "starts_with", a[0])
	if err != nil {
		return nil, err
	}
	p, err := stringArg(n, "starts_with", a[1])
	if err != nil {
		return nil, err
	}
	return strings.HasPrefix(s, p), nil
}

func fnIsEmpty(_ *evaluator, _ *exprNode, a []any) (any, *ExprError) {
	switch x := a[0].(type) {
	case nil:
		return true, nil
	case string:
		return x == "", nil
	case []any:
		return len(x) == 0, nil
	case map[string]any:
		return len(x) == 0, nil
	}
	return false, nil
}

// ---- 算术 ----

func fnArith(op string) func(*evaluator, *exprNode, []any) (any, *ExprError) {
	return func(_ *evaluator, n *exprNode, a []any) (any, *ExprError) {
		x, err := numberArg(n, op, a[0])
		if err != nil {
			return nil, err
		}
		y, err := numberArg(n, op, a[1])
		if err != nil {
			return nil, err
		}
		var r float64
		switch op {
		case "add":
			r = x + y
		case "sub":
			r = x - y
		case "mul":
			r = x * y
		default:
			if y == 0 {
				return nil, exprErr(ErrExprDivZero, n.pos, "division by zero")
			}
			r = x / y
		}
		if math.IsNaN(r) || math.IsInf(r, 0) || math.Abs(r) >= maxSafeNumber {
			return nil, exprErr(ErrExprRange, n.pos, "numeric result is out of range")
		}
		if r == 0 {
			r = 0
		}
		return r, nil
	}
}

// ---- 格式化 ----

func fnNow(e *evaluator, _ *exprNode, _ []any) (any, *ExprError) {
	return e.now.Format("2006-01-02T15:04:05.000Z"), nil
}
