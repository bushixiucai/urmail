package syncpatch

import (
	"bytes"
	"strings"
)

// editor 在不触碰未改动字节的前提下，对 doc 做「替换行 / 删除行 / 在某行之前插入行」的批量编辑。
// 渲染时：未被编辑的行输出其原始字节区间（保留折行、行尾与一切细节），被替换 / 新增的行用文档主导行尾重新折行。
type editor struct {
	d      *doc
	repl   map[int]string   // 行下标 → 新的逻辑行
	del    map[int]bool     // 删除的行（含被替换以外的整行）
	before map[int][]string // 在第 i 行之前插入的逻辑行
}

func newEditor(d *doc) *editor {
	return &editor{d: d, repl: map[int]string{}, del: map[int]bool{}, before: map[int][]string{}}
}

func (e *editor) replace(i int, text string) { e.repl[i] = text }
func (e *editor) remove(i int)               { e.del[i] = true }
func (e *editor) insertBefore(i int, lines ...string) {
	e.before[i] = append(e.before[i], lines...)
}

// removeComp 删除整个组件（BEGIN..END 之间的全部行；换行行也一并删除）。
func (e *editor) removeComp(c *comp) {
	for i := c.begin; i <= c.end; i++ {
		e.del[i] = true
	}
}

// propInsertPoint 返回新属性应插入的行下标：第一个子组件的 BEGIN（属性须在子组件之前），否则 END 行。
func propInsertPoint(c *comp) int {
	if len(c.kids) > 0 {
		return c.kids[0].begin
	}
	return c.end
}

func (e *editor) render() []byte {
	var out bytes.Buffer
	pendingEOL := false
	emit := func(s string) {
		if pendingEOL {
			out.WriteString(e.d.eol)
			pendingEOL = false
		}
		out.WriteString(s)
	}
	for i := range e.d.lines {
		for _, t := range e.before[i] {
			emit(foldLogical(t, e.d.eol))
		}
		if e.del[i] {
			continue
		}
		if t, ok := e.repl[i]; ok {
			emit(foldLogical(t, e.d.eol))
			continue
		}
		l := e.d.lines[i]
		seg := e.d.raw[l.start:l.end]
		if pendingEOL {
			out.WriteString(e.d.eol)
			pendingEOL = false
		}
		out.Write(seg)
		if !bytes.HasSuffix(seg, []byte("\n")) {
			pendingEOL = true
		}
	}
	// 末尾若没有行尾且没有后续输出，保持原样（不凭空添加）。
	return out.Bytes()
}

// propView 是一条属性的只读视图。
type propView struct{ name, params, value string }

// propStore 抽象「一个组件的属性集合」：既可以是已存在于 doc 中的组件（经 editor 改写），
// 也可以是内存里尚未插入的新组件（覆盖例外的模板）。字段补丁逻辑只依赖该接口。
type propStore interface {
	find(name string) []int
	get(ref int) propView
	replace(ref int, text string)
	remove(ref int)
	add(text string)
}

// docStore 是 doc 中某个组件的 propStore。
type docStore struct {
	e *editor
	c *comp
}

func (s docStore) find(name string) []int {
	var out []int
	for _, i := range s.c.props {
		if s.e.d.lines[i].name == name && !s.e.del[i] {
			out = append(out, i)
		}
	}
	return out
}

func (s docStore) get(ref int) propView {
	l := s.e.d.lines[ref]
	return propView{l.name, l.params, l.value}
}
func (s docStore) replace(ref int, text string) { s.e.replace(ref, text) }
func (s docStore) remove(ref int)               { s.e.remove(ref) }
func (s docStore) add(text string)              { s.e.insertBefore(propInsertPoint(s.c), text) }

// memStore 是内存里的属性列表（新建覆盖例外时用）。
type memStore struct {
	items []memItem
}

type memItem struct {
	v       propView
	deleted bool
}

func parseLogical(text string) (propView, bool) {
	l := icsLine{text: text}
	if splitContentLine(&l) != nil {
		return propView{}, false
	}
	return propView{l.name, l.params, l.value}, true
}

func (s *memStore) find(name string) []int {
	var out []int
	for i, it := range s.items {
		if it.v.name == name && !it.deleted {
			out = append(out, i)
		}
	}
	return out
}
func (s *memStore) get(ref int) propView { return s.items[ref].v }
func (s *memStore) replace(ref int, text string) {
	if v, ok := parseLogical(text); ok {
		s.items[ref].v = v
	}
}
func (s *memStore) remove(ref int) { s.items[ref].deleted = true }
func (s *memStore) add(text string) {
	if v, ok := parseLogical(text); ok {
		s.items = append(s.items, memItem{v: v})
	}
}

func (s *memStore) lines() []string {
	var out []string
	for _, it := range s.items {
		if it.deleted {
			continue
		}
		out = append(out, mkLine(it.v.name, it.v.params, it.v.value))
	}
	return out
}

func lowerSet(in []string) map[string]bool {
	out := map[string]bool{}
	for _, s := range in {
		if s = normAddr(s); s != "" {
			out[s] = true
		}
	}
	return out
}

func containsFold(list []string, s string) bool {
	for _, x := range list {
		if strings.EqualFold(x, s) {
			return true
		}
	}
	return false
}
