package dsl

import (
	"encoding/json"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/domain/collections"
	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

func TestSupportsDSL(t *testing.T) {
	cases := []struct {
		rng  string
		want bool
	}{
		{"", true}, {"  ", true}, {">=1", true}, {">=1 <2", true}, {"^1.0.0", true}, {"1.x", true}, {"*", true},
		{">=2", false}, {"^2.0.0", false}, {">1.0.0", false}, {"<1.0.0", false}, {"not a range", false}, {">=1.1.0", false},
	}
	for _, c := range cases {
		if got := SupportsDSL(c.rng); got != c.want {
			t.Errorf("SupportsDSL(%q) = %v, want %v", c.rng, got, c.want)
		}
	}
}

func TestCurrentDSLMatchesContracts(t *testing.T) {
	sv, err := contracts.ParseSemVer(contracts.CurrentDSL)
	if err != nil {
		t.Fatal(err)
	}
	if sv.Major != CurrentDSL {
		t.Fatalf("contracts.CurrentDSL = %s, but the document major version is %d", contracts.CurrentDSL, CurrentDSL)
	}
}

func TestIsDegradable(t *testing.T) {
	if IsDegradable(nil) {
		t.Fatal("no issues is not a degraded document")
	}
	only := []Issue{{Code: CodeUnknownNode}, {Code: CodeUnknownNode}}
	if !IsDegradable(only) {
		t.Fatal("unknown nodes alone must be degradable")
	}
	mixed := []Issue{{Code: CodeUnknownNode}, {Code: CodeUnknownNode}, {Code: CodeMissingProp}}
	if IsDegradable(mixed) {
		t.Fatal("other issues are not degradable")
	}
}

func readFixtureDocs(t *testing.T, prefix string) map[string]docFixture {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(fixturesDir, "documents", prefix+"*.json"))
	out := map[string]docFixture{}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var fx docFixture
		if err := json.Unmarshal(raw, &fx); err != nil {
			t.Fatal(err)
		}
		out[filepath.Base(f)] = fx
	}
	return out
}

// 每个节点类型、动作类型、数据源类型与表单字段类型都必须至少有一个合法夹具。
func TestEveryPrimitiveHasValidFixture(t *testing.T) {
	nodes, actions, kinds, fields := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	var walk func(v any, inData bool)
	walk = func(v any, inData bool) {
		switch x := v.(type) {
		case map[string]any:
			if t, ok := x["type"].(string); ok {
				if nodeTypes[t] {
					nodes[t] = true
				}
				for _, a := range ActionTypes() {
					if a == t {
						actions[t] = true
					}
				}
				if _, ok := x["name"]; ok {
					fields[t] = true
				}
			}
			if k, ok := x["kind"].(string); ok {
				kinds[k] = true
			}
			for _, e := range x {
				walk(e, inData)
			}
		case []any:
			for _, e := range x {
				walk(e, inData)
			}
		}
	}
	for _, fx := range readFixtureDocs(t, "valid-") {
		if fx.Doc != nil {
			var d any
			_ = json.Unmarshal(fx.Doc, &d)
			walk(d, false)
		}
	}
	for _, n := range NodeTypes() {
		if !nodes[n] {
			t.Errorf("no valid fixture exercises node type %q", n)
		}
	}
	for _, a := range ActionTypes() {
		if !actions[a] {
			t.Errorf("no valid fixture exercises action type %q", a)
		}
	}
	for _, k := range []string{"collection", "provider", "workspace", "static"} {
		if !kinds[k] {
			t.Errorf("no valid fixture exercises data source kind %q", k)
		}
	}
	for _, f := range enumFieldType {
		if !fields[f] {
			t.Errorf("no valid fixture exercises form field type %q", f)
		}
	}
}

// 每个节点类型至少有一个非法夹具（未知必选属性或结构问题）。
func TestInvalidFixturesCoverIssueCodes(t *testing.T) {
	seen := map[string]bool{}
	for _, fx := range readFixtureDocs(t, "invalid-") {
		for _, e := range fx.Expect {
			seen[e.Code] = true
		}
	}
	// 所有对外承诺的问题码都应至少有一个夹具覆盖（部分码只能由规模夹具触发，已含在内）。
	for _, code := range []string{
		CodeInvalidJSON, CodeTooLarge, CodeTooDeep, CodeTooManyNodes, CodeTooManyExprs, CodeStringTooLong,
		CodeInvalidVersion, CodeUnsupportedVersion, CodeUnknownNode, CodeUnknownAction, CodeMissingProp, CodeInvalidProp,
		CodeTooMany, CodeDuplicateID, CodeForbiddenKey, CodeForbiddenProp, CodeInvalidExpr, CodeExprScope,
		CodeUnknownSource, CodeUnknownState, CodeUnknownForm, CodeUnknownCollection, CodeUnknownField, CodeFieldNotIndexed,
		CodeUnknownProvider, CodeUnknownProviderOp, CodeUnknownInvoke, CodeUnknownSlot, CodeUnknownResource,
		CodeUnsafeURL, CodeLinkUnmarked, CodeRemoteImage, CodeMarkdownUnsafe,
	} {
		if !seen[code] {
			t.Errorf("no invalid fixture expects %s", code)
		}
	}
}

func TestCollectionInfoFrom(t *testing.T) {
	c, err := collections.ParseDeclaration(collections.Declaration{
		Name: "deals", SchemaVersion: 1,
		Schema:  json.RawMessage(`{"type":"object","properties":{"title":{"type":"string","maxLength":100},"stage":{"type":"string","maxLength":40},"amount":{"type":"integer"}}}`),
		Indexes: []collections.IndexDecl{{Name: "by_stage", Fields: []string{"stage"}}, {Name: "by_amount", Fields: []string{"amount"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	info := CollectionInfoFrom(c)
	if !info.Fields["stage"].Indexed || !info.Fields["amount"].Indexed || info.Fields["title"].Indexed {
		t.Fatalf("indexed flags: %+v", info.Fields)
	}
	if info.Fields["amount"].Type != "integer" || info.Fields["title"].Type != "string" {
		t.Fatalf("types: %+v", info.Fields)
	}
	opts := ValidateOptions{KnownCollections: map[string]CollectionInfo{"deals": info}}
	doc := `{"dsl":1,"data":{"d":{"kind":"collection","collection":"deals","filter":[{"field":"title","op":"eq","value":"x"}]}},"root":{"type":"text","value":"x"}}`
	issues := ValidateDocument(json.RawMessage(doc), opts)
	if len(issues) != 1 || issues[0].Code != CodeFieldNotIndexed {
		t.Fatalf("filtering by a non-indexed field must be rejected: %v", issues)
	}
	if CollectionInfoFrom(nil).Fields == nil {
		t.Fatal("nil collection must yield an empty info")
	}
}

func TestStrictByDefault(t *testing.T) {
	doc := `{"dsl":1,"slot":"home.widgets","data":{"d":{"kind":"collection","collection":"deals"}},"root":{"type":"text","value":"x"}}`
	issues := ValidateDocument(json.RawMessage(doc), ValidateOptions{})
	codes := make([]string, 0, len(issues))
	for _, i := range issues {
		codes = append(codes, i.Code)
	}
	sort.Strings(codes)
	if strings.Join(codes, ",") != CodeUnknownCollection+","+CodeUnknownSlot {
		t.Fatalf("a zero-value ValidateOptions must be strict: %v", issues)
	}
	if issues := ValidateDocument(json.RawMessage(doc), ValidateOptions{SkipRefChecks: true}); len(issues) != 0 {
		t.Fatalf("SkipRefChecks: %v", issues)
	}
}

func TestOptionLimitsAreClamped(t *testing.T) {
	// 调用方不能把上限调得高于硬上限。
	opts := ValidateOptions{MaxBytes: 1 << 30, MaxNodes: 1 << 30, MaxDepth: 1 << 30, SkipRefChecks: true}
	big := `{"dsl":1,"root":{"type":"text","value":"` + strings.Repeat("a", CeilingMaxBytes+10) + `"}}`
	issues := ValidateDocument(json.RawMessage(big), opts)
	if len(issues) != 1 || issues[0].Code != CodeTooLarge {
		t.Fatalf("hard byte ceiling: %v", issues)
	}
}

// 对抗性输入：任意变异都不得 panic，且耗时有界。
func TestAdversarialDocumentsDoNotPanic(t *testing.T) {
	base := loadContext(t)
	seeds := [][]byte{}
	for _, fx := range readFixtureDocs(t, "valid-") {
		if fx.Doc != nil {
			seeds = append(seeds, fx.Doc)
		}
	}
	rng := rand.New(rand.NewSource(7))
	start := time.Now()
	for i := 0; i < 3000; i++ {
		b := append([]byte(nil), seeds[rng.Intn(len(seeds))]...)
		for j := 0; j < 1+rng.Intn(4); j++ {
			if len(b) == 0 {
				break
			}
			switch rng.Intn(4) {
			case 0:
				b[rng.Intn(len(b))] = byte(rng.Intn(256))
			case 1:
				p := rng.Intn(len(b))
				b = append(b[:p], b[p+1:]...)
			case 2:
				p := rng.Intn(len(b))
				b = append(b[:p], append([]byte(`{"__proto__":[`), b[p:]...)...)
			case 3:
				p := rng.Intn(len(b))
				b = append(b[:p], append([]byte(`"$expr":"`), b[p:]...)...)
			}
		}
		_ = ValidateDocument(b, base)
	}
	if d := time.Since(start); d > 20*time.Second {
		t.Fatalf("validation of mutated documents took %v", d)
	}
}

func TestAdversarialExpressionsDoNotPanic(t *testing.T) {
	rng := rand.New(rand.NewSource(11))
	alphabet := []string{"state", "row", ".", "[", "]", "(", ")", ",", "'", "\"", "\\", "eq", "concat", "1", "-", "$", "__proto__", " ", "x", "null", "true", "format_date", "format_number", "😀", "\x00"}
	scope := map[string]any{"state": map[string]any{"x": []any{1.0, "a", map[string]any{"k": nil}}}, "row": map[string]any{"x": "y"}}
	for i := 0; i < 20000; i++ {
		var sb strings.Builder
		for j := 0; j < 1+rng.Intn(24); j++ {
			sb.WriteString(alphabet[rng.Intn(len(alphabet))])
		}
		_, _ = EvalExpr(sb.String(), scope)
		_ = ValidateExpr(sb.String())
	}
}

// 表达式求值的资源使用与输入规模无关：深度、节点数、结果体积都有硬上限。
func TestExpressionResourceBounds(t *testing.T) {
	deep := strings.Repeat("not(", 100) + "true" + strings.Repeat(")", 100)
	if code := ExprErrorCode(ValidateExpr(deep)); code != ErrExprTooDeep {
		t.Fatalf("deep nesting: %q", code)
	}
	long := "'" + strings.Repeat("a", 100000) + "'"
	if code := ExprErrorCode(ValidateExpr(long)); code != ErrExprTooLong {
		t.Fatalf("long expression: %q", code)
	}
	start := time.Now()
	for i := 0; i < 2000; i++ {
		_, _ = EvalExpr("concat(state.a,state.a,state.a,state.a,state.a,state.a,state.a,state.a)", map[string]any{"state": map[string]any{"a": strings.Repeat("z", 1000)}})
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("evaluation not bounded: %v", d)
	}
}

func TestScopeIsolation(t *testing.T) {
	scope := map[string]any{
		"state":  map[string]any{"a": 1, "__proto__": "evil", "constructor": "evil"},
		"secret": map[string]any{"leak": "x"},
	}
	for _, expr := range []string{"secret.leak", "state.__proto__", "state.constructor", "state['constructor']", "$.secret.leak"} {
		if _, err := EvalExpr(expr, scope); err == nil {
			t.Errorf("%q must be rejected", expr)
		}
	}
	if v, err := EvalExpr("state.a", scope); err != nil || v != 1.0 {
		t.Fatalf("typed scope values: %v %v", v, err)
	}
	// 各种 Go 数值类型与常见切片都被规范化。
	typed := map[string]any{"state": map[string]any{
		"i": int64(7), "u": uint8(3), "f": float32(1.5), "n": json.Number("2.5"),
		"s": []string{"a", "b"}, "m": []map[string]any{{"k": "v"}}, "ms": map[string]string{"k": "v"},
	}}
	for expr, want := range map[string]any{"state.i": 7.0, "state.u": 3.0, "state.f": 1.5, "state.n": 2.5, "state.s[1]": "b", "state.m[0].k": "v", "state.ms.k": "v"} {
		got, err := EvalExpr(expr, typed)
		if err != nil || got != want {
			t.Errorf("%s = %v, %v; want %v", expr, got, err, want)
		}
	}
	if _, err := EvalExpr("state.bad", map[string]any{"state": map[string]any{"bad": struct{}{}}}); ExprErrorCode(err) != ErrExprType {
		t.Fatalf("unsupported scope type: %v", err)
	}
	if _, err := EvalExpr("state.nan", map[string]any{"state": map[string]any{"nan": nanValue()}}); ExprErrorCode(err) != ErrExprRange {
		t.Fatalf("non-finite scope number: %v", err)
	}
}

func nanValue() float64 {
	z := 0.0
	return z / z
}

func TestIssueFormatting(t *testing.T) {
	i := Issue{"/a", "X", "m"}
	if got := i.String(); got != "/a [X] m" {
		t.Fatal(got)
	}
	e := exprErr(ErrExprSyntax, 3, "bad %s", "x")
	if !strings.Contains(e.Error(), "EXPR_SYNTAX") || !strings.Contains(e.Error(), strconv.Itoa(3)) {
		t.Fatal(e.Error())
	}
}

func FuzzValidateDocument(f *testing.F) {
	f.Add([]byte(`{"dsl":1,"root":{"type":"text","value":"x"}}`))
	f.Add([]byte(`{"dsl":1,"state":{"a":1},"root":{"type":"text","value":{"$expr":"state.a"}}}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		_ = ValidateDocument(b, ValidateOptions{SkipRefChecks: true})
		_ = ValidateDocument(b, ValidateOptions{})
	})
}

func FuzzEvalExpr(f *testing.F) {
	f.Add("concat(state.a, 'x')")
	f.Add("format_date(now(), 'datetime', '+08:00')")
	f.Fuzz(func(t *testing.T, s string) {
		_, _ = EvalExpr(s, map[string]any{"state": map[string]any{"a": 1.0}})
		_ = ValidateExpr(s)
	})
}

// Schema（sdk/dsl/dsl.schema.json）必须覆盖校验器认识的每个节点与动作类型，二者不能漂移。
func TestSchemaCoversNodeAndActionTypes(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "sdk", "dsl", "dsl.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Defs map[string]json.RawMessage `json:"$defs"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	for _, n := range NodeTypes() {
		if _, ok := schema.Defs["node_"+n]; !ok {
			t.Errorf("schema 缺少节点定义 node_%s", n)
		}
	}
	for _, a := range ActionTypes() {
		if _, ok := schema.Defs["action_"+a]; !ok {
			t.Errorf("schema 缺少动作定义 action_%s", a)
		}
	}
	nodes, actions := 0, 0
	for k := range schema.Defs {
		switch {
		case strings.HasPrefix(k, "node_"):
			nodes++
		case strings.HasPrefix(k, "action_"):
			actions++
		}
	}
	if nodes != len(NodeTypes()) || actions != len(ActionTypes()) {
		t.Errorf("schema 的节点/动作数量 %d/%d 与校验器 %d/%d 不一致", nodes, actions, len(NodeTypes()), len(ActionTypes()))
	}
}
