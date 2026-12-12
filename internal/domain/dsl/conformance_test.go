package dsl

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

// 一致性测试：消费 sdk/dsl/fixtures 下与 TypeScript 实现共用的夹具。

const fixturesDir = "../../../sdk/dsl/fixtures"

type fixtureContext struct {
	Collections map[string]struct {
		Fields map[string]struct {
			Type    string `json:"type"`
			Indexed bool   `json:"indexed"`
		} `json:"fields"`
	} `json:"collections"`
	Providers map[string]struct {
		Ops []string `json:"ops"`
	} `json:"providers"`
	Slots     []string `json:"slots"`
	Exports   []string `json:"exports"`
	UIActions []string `json:"ui_actions"`
	Resources []string `json:"resources"`
}

func loadContext(t *testing.T) ValidateOptions {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(fixturesDir, "context.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fc fixtureContext
	if err := json.Unmarshal(raw, &fc); err != nil {
		t.Fatal(err)
	}
	opts := ValidateOptions{
		KnownCollections:  map[string]CollectionInfo{},
		Providers:         map[string]ProviderInfo{},
		AllowedSlots:      fc.Slots,
		KnownExports:      map[string]bool{},
		KnownUIActions:    map[string]bool{},
		ApprovedResources: map[string]bool{},
	}
	for name, c := range fc.Collections {
		ci := CollectionInfo{Fields: map[string]FieldInfo{}}
		for f, fi := range c.Fields {
			ci.Fields[f] = FieldInfo{Type: fi.Type, Indexed: fi.Indexed}
		}
		opts.KnownCollections[name] = ci
	}
	for name, p := range fc.Providers {
		opts.Providers[name] = ProviderInfo{Ops: p.Ops}
	}
	for _, e := range fc.Exports {
		opts.KnownExports[e] = true
	}
	for _, e := range fc.UIActions {
		opts.KnownUIActions[e] = true
	}
	for _, r := range fc.Resources {
		opts.ApprovedResources[r] = true
	}
	return opts
}

type docFixture struct {
	Description string          `json:"description"`
	Doc         json.RawMessage `json:"doc"`
	Raw         *string         `json:"raw"`
	Gen         map[string]any  `json:"gen"`
	Options     map[string]any  `json:"options"`
	Expect      []struct {
		Code string  `json:"code"`
		Path *string `json:"path"`
	} `json:"expect"`
}

func genDoc(t *testing.T, g map[string]any) []byte {
	t.Helper()
	num := func(k string) int { f, _ := g[k].(float64); return int(f) }
	switch g["kind"] {
	case "deep_stack":
		var node any = map[string]any{"type": "text", "value": "leaf"}
		for i := 1; i < num("depth"); i++ {
			node = map[string]any{"type": "stack", "children": []any{node}}
		}
		b, _ := json.Marshal(map[string]any{"dsl": 1, "root": node})
		return b
	case "nest_json":
		d := num("depth")
		return []byte(`{"dsl":1,"root":{"type":"stack","children":[]},"x":` + strings.Repeat("[", d) + strings.Repeat("]", d) + `}`)
	case "many_nodes":
		withExpr, _ := g["expr"].(bool)
		count := num("count")
		var groups []any
		var cur []any
		for i := 0; i < count; i++ {
			var val any = "t"
			if withExpr {
				val = map[string]any{"$expr": "state.a"}
			}
			cur = append(cur, map[string]any{"type": "text", "value": val})
			if len(cur) == 40 {
				groups = append(groups, map[string]any{"type": "stack", "children": cur})
				cur = nil
			}
		}
		if len(cur) > 0 {
			groups = append(groups, map[string]any{"type": "stack", "children": cur})
		}
		d := map[string]any{"dsl": 1, "root": map[string]any{"type": "stack", "children": groups}}
		if withExpr {
			d["state"] = map[string]any{"a": 1}
		}
		b, _ := json.Marshal(d)
		return b
	case "big_text":
		b, _ := json.Marshal(map[string]any{"dsl": 1, "root": map[string]any{"type": "text", "value": strings.Repeat("a", num("length"))}})
		return b
	}
	t.Fatalf("unknown generator %v", g["kind"])
	return nil
}

func applyOptions(opts ValidateOptions, o map[string]any) ValidateOptions {
	for k, v := range o {
		switch k {
		case "skip_ref_checks":
			opts.SkipRefChecks, _ = v.(bool)
		case "max_nodes":
			opts.MaxNodes = int(v.(float64))
		case "max_depth":
			opts.MaxDepth = int(v.(float64))
		case "max_bytes":
			opts.MaxBytes = int(v.(float64))
		case "max_exprs":
			opts.MaxExprs = int(v.(float64))
		}
	}
	return opts
}

func TestDocumentFixtures(t *testing.T) {
	base := loadContext(t)
	files, err := filepath.Glob(filepath.Join(fixturesDir, "documents", "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no document fixtures: %v", err)
	}
	for _, file := range files {
		name := strings.TrimSuffix(filepath.Base(file), ".json")
		t.Run(name, func(t *testing.T) {
			raw, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			var fx docFixture
			if err := json.Unmarshal(raw, &fx); err != nil {
				t.Fatal(err)
			}
			var doc []byte
			switch {
			case fx.Raw != nil:
				doc = []byte(*fx.Raw)
			case fx.Gen != nil:
				doc = genDoc(t, fx.Gen)
			default:
				doc = fx.Doc
			}
			issues := ValidateDocument(doc, applyOptions(base, fx.Options))
			gotCodes := make([]string, 0, len(issues))
			for _, i := range issues {
				gotCodes = append(gotCodes, i.Code)
			}
			wantCodes := make([]string, 0, len(fx.Expect))
			for _, e := range fx.Expect {
				wantCodes = append(wantCodes, e.Code)
			}
			sort.Strings(gotCodes)
			sort.Strings(wantCodes)
			if !reflect.DeepEqual(gotCodes, wantCodes) {
				t.Fatalf("%s\ncodes: got %v want %v\nissues: %v", fx.Description, gotCodes, wantCodes, issues)
			}
			for _, e := range fx.Expect {
				if e.Path == nil {
					continue
				}
				found := false
				for _, i := range issues {
					if i.Code == e.Code && i.Path == *e.Path {
						found = true
					}
				}
				if !found {
					t.Errorf("%s: expected %s at %q, got %v", fx.Description, e.Code, *e.Path, issues)
				}
			}
		})
	}
}

// ---- 表达式 ----

type exprFixture struct {
	Description string         `json:"description"`
	Now         string         `json:"now"`
	Scope       map[string]any `json:"scope"`
	Cases       []struct {
		Name      string         `json:"name"`
		Expr      string         `json:"expr"`
		Value     any            `json:"value"`
		Error     string         `json:"error"`
		Phase     string         `json:"phase"`
		ExprGen   map[string]any `json:"expr_gen"`
		ScopeGen  map[string]any `json:"scope_gen"`
		HasValue  bool           `json:"-"`
		RawFields map[string]json.RawMessage
	} `json:"cases"`
}

func genExpr(g map[string]any) string {
	if tree, ok := g["tree"].(map[string]any); ok {
		fn := tree["fn"].(string)
		fan := int(tree["fanout"].(float64))
		depth := int(tree["depth"].(float64))
		leaf := tree["leaf"].(string)
		var build func(d int) string
		build = func(d int) string {
			if d == 0 {
				return leaf
			}
			parts := make([]string, fan)
			for i := range parts {
				parts[i] = build(d - 1)
			}
			return fn + "(" + strings.Join(parts, ",") + ")"
		}
		return build(depth)
	}
	return g["prefix"].(string) + strings.Repeat(g["fill"].(string), int(g["count"].(float64))) + g["suffix"].(string)
}

func TestExpressionFixtures(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(fixturesDir, "expressions.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fx exprFixture
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}
	// 区分「value 为 null」与「没有 value」。
	var rawCases struct {
		Cases []map[string]json.RawMessage `json:"cases"`
	}
	if err := json.Unmarshal(raw, &rawCases); err != nil {
		t.Fatal(err)
	}
	now, err := time.Parse(time.RFC3339, fx.Now)
	if err != nil {
		t.Fatal(err)
	}
	for i, c := range fx.Cases {
		_, hasValue := rawCases.Cases[i]["value"]
		t.Run(c.Name, func(t *testing.T) {
			expr := c.Expr
			if c.ExprGen != nil {
				expr = genExpr(c.ExprGen)
			}
			scope := map[string]any{}
			for k, v := range fx.Scope {
				scope[k] = v
			}
			for root, m := range c.ScopeGen {
				copyRoot := map[string]any{}
				if orig, ok := scope[root].(map[string]any); ok {
					for k, v := range orig {
						copyRoot[k] = v
					}
				}
				for k, spec := range m.(map[string]any) {
					s := spec.(map[string]any)
					copyRoot[k] = strings.Repeat(s["fill"].(string), int(s["count"].(float64)))
				}
				scope[root] = copyRoot
			}
			vErr := ValidateExpr(expr)
			got, eErr := EvalExprAt(expr, scope, now)
			if c.Error != "" {
				if ExprErrorCode(eErr) != c.Error {
					t.Fatalf("EvalExpr(%q) error = %v, want %s", truncate(expr), eErr, c.Error)
				}
				if c.Phase == "validate" {
					if ExprErrorCode(vErr) != c.Error {
						t.Fatalf("ValidateExpr(%q) = %v, want %s", truncate(expr), vErr, c.Error)
					}
				} else if vErr != nil {
					t.Fatalf("ValidateExpr(%q) must accept a runtime-only error case, got %v", truncate(expr), vErr)
				}
				return
			}
			if !hasValue {
				t.Fatal("fixture case needs value or error")
			}
			if vErr != nil || eErr != nil {
				t.Fatalf("%q: validate=%v eval=%v", truncate(expr), vErr, eErr)
			}
			if !jsonEqual(got, c.Value) {
				t.Fatalf("%q = %#v, want %#v", truncate(expr), got, c.Value)
			}
		})
	}
}

func truncate(s string) string {
	if len(s) > 120 {
		return s[:120] + "…"
	}
	return s
}

func jsonEqual(a, b any) bool {
	ab, _ := json.Marshal(a)
	bb, _ := json.Marshal(b)
	return string(ab) == string(bb)
}
