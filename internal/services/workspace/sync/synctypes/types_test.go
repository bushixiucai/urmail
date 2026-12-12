package synctypes

import (
	"encoding/json"
	"errors"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// ---- 包约束 ----

// synctypes 只允许依赖标准库与 internal/domain/collab（C.0.3：纯类型与接口，无逻辑）。
func TestPackageHasNoLogicDependencies(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	checked := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, imp := range f.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			isStd := !strings.Contains(strings.SplitN(path, "/", 2)[0], ".")
			if !isStd && path != "github.com/bushixiucai/urmail/internal/domain/collab" {
				t.Errorf("%s imports %q; synctypes may only depend on the standard library and internal/domain/collab", name, path)
			}
		}
		checked++
	}
	if checked == 0 {
		t.Fatal("no source files checked")
	}
}

func TestAdapterErrorContract(t *testing.T) {
	cause := errors.New("boom")
	var err error = &AdapterError{Code: ErrTimeout, Uncertain: true, RetryAfter: time.Second, Cause: cause}
	if err.Error() != "TIMEOUT" {
		t.Fatalf("Error() must expose only the stable code, got %q", err.Error())
	}
	var ae *AdapterError
	if !errors.As(err, &ae) || ae.Code != ErrTimeout || !ae.Uncertain {
		t.Fatalf("errors.As: %+v", ae)
	}
	if !errors.Is(err, cause) {
		t.Fatal("AdapterError must unwrap to its cause")
	}
	for _, s := range []error{ErrUnpatchable, ErrUndoExpired} {
		if !errors.Is(s, s) || !strings.HasPrefix(s.Error(), "sync: ") {
			t.Fatalf("sentinel %v", s)
		}
	}
	wantCodes := []ErrorCode{ErrAuthFailed, ErrWriteForbidden, ErrSourceForbidden, ErrPreconditionFailed, ErrRateLimited,
		ErrTooLarge, ErrRejected, ErrUnsupported, ErrTemporary, ErrTimeout, ErrRedirect, ErrIncomplete, ErrCursorReset}
	seen := map[ErrorCode]bool{}
	for _, c := range wantCodes {
		if c == "" || seen[c] || string(c) != strings.ToUpper(string(c)) {
			t.Fatalf("bad or duplicate error code %q", c)
		}
		seen[c] = true
	}
}

// ---- 分类向量 ----

type vectorFile struct {
	Version        int            `json:"version"`
	Description    string         `json:"description"`
	Semantics      map[string]any `json:"semantics"`
	LockPrecedence []string       `json:"lock_precedence"`
	Limits         struct {
		MaxOthers    int `json:"max_others"`
		MaxOverrides int `json:"max_overrides"`
	} `json:"limits"`
	Vectors []vector `json:"vectors"`
}

type vector struct {
	Name      string      `json:"name"`
	Ref       string      `json:"ref"`
	Note      string      `json:"note"`
	Self      []string    `json:"self"`
	ICS       *string     `json:"ics"`
	Row       *vectorRow  `json:"row"`
	Expect    *expectICS  `json:"expect"`
	ExpectRow *expectedRw `json:"expect_row"`
}

type vectorRow struct {
	Organizer string   `json:"organizer"`
	Attendees []string `json:"attendees"`
	Overrides int      `json:"overrides"`
}

type expectICS struct {
	Class      string `json:"class"`
	LockReason string `json:"lock_reason"`
	Others     int    `json:"others_count"`
	Affecting  bool   `json:"affecting"`
}

type expectedRw struct {
	Class      string `json:"class"`
	LockReason string `json:"lock_reason"`
	Others     int    `json:"others_count"`
	Affecting  bool   `json:"affecting"`
	GuardEdit  string `json:"guard_summary_edit"`
	GuardDel   string `json:"guard_delete"`
}

func loadVectors(t *testing.T) vectorFile {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "classify_vectors.json"))
	if err != nil {
		t.Fatal(err)
	}
	var f vectorFile
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		t.Fatalf("classify_vectors.json: %v", err)
	}
	return f
}

var (
	classes     = []string{"personal", "organizer", "attendee", "foreign"}
	lockReasons = []string{"", "DELEGATED", "RESOURCE_ATTENDEE", "TOO_MANY_ATTENDEES", "TOO_MANY_OVERRIDES", "FOREIGN"}
	rowLocks    = []string{"", "TOO_MANY_ATTENDEES", "TOO_MANY_OVERRIDES", "FOREIGN"}
	guardValues = []string{"allow", "confirm_required", "item_locked"}
)

func normAddr(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 7 && strings.EqualFold(s[:7], "mailto:") {
		s = s[7:]
	}
	return strings.ToLower(s)
}

// TestClassifyVectorsWellFormed 校验向量文件的结构、规模与覆盖面（C.1 T0 验收 6）。
func TestClassifyVectorsWellFormed(t *testing.T) {
	f := loadVectors(t)
	if f.Version != 1 {
		t.Fatalf("version = %d", f.Version)
	}
	if len(f.Vectors) < 40 {
		t.Fatalf("need ≥40 vectors, have %d", len(f.Vectors))
	}
	if !slices.Equal(f.LockPrecedence, []string{"DELEGATED", "RESOURCE_ATTENDEE", "TOO_MANY_ATTENDEES", "TOO_MANY_OVERRIDES", "FOREIGN"}) {
		t.Fatalf("lock_precedence = %v", f.LockPrecedence)
	}
	if f.Limits.MaxOthers != 19 || f.Limits.MaxOverrides != 50 {
		t.Fatalf("limits = %+v", f.Limits)
	}
	for _, k := range []string{"self", "participants", "row", "class_ics", "class_row", "lock_reason", "affecting", "guard_summary_edit", "guard_delete"} {
		if _, ok := f.Semantics[k]; !ok {
			t.Errorf("semantics lacks %q", k)
		}
	}

	names := map[string]bool{}
	classSeen := map[string]bool{}
	lockSeen := map[string]bool{}
	rowOnly, icsOnly := 0, 0
	for _, v := range f.Vectors {
		if v.Name == "" || names[v.Name] {
			t.Errorf("empty or duplicate vector name %q", v.Name)
		}
		names[v.Name] = true
		if v.Ref == "" {
			t.Errorf("%s: missing ref", v.Name)
		}
		if len(v.Self) == 0 || len(v.Self) > 20 {
			t.Errorf("%s: self must have 1..20 addresses", v.Name)
		}
		for _, a := range v.Self {
			if a != normAddr(a) || strings.HasPrefix(strings.ToLower(a), "mailto:") || !strings.Contains(a, "@") {
				t.Errorf("%s: self address %q must be lowercase without mailto:", v.Name, a)
			}
		}
		if v.ICS == nil && v.Row == nil {
			t.Errorf("%s: needs ics and/or row", v.Name)
		}
		if (v.ICS == nil) != (v.Expect == nil) {
			t.Errorf("%s: ics and expect must be present together", v.Name)
		}
		if (v.Row == nil) != (v.ExpectRow == nil) {
			t.Errorf("%s: row and expect_row must be present together", v.Name)
		}
		if v.ICS == nil {
			rowOnly++
		}
		if v.Row == nil {
			icsOnly++
		}
		if v.ICS != nil {
			if !strings.HasPrefix(*v.ICS, "BEGIN:VCALENDAR\r\n") || !strings.HasSuffix(*v.ICS, "END:VCALENDAR\r\n") {
				t.Errorf("%s: ics is not a CRLF VCALENDAR document", v.Name)
			}
			if !slices.Contains(classes, v.Expect.Class) || !slices.Contains(lockReasons, v.Expect.LockReason) {
				t.Errorf("%s: invalid expect %+v", v.Name, v.Expect)
			}
			classSeen[v.Expect.Class] = true
			lockSeen[v.Expect.LockReason] = true
		}
		if v.Row != nil {
			if v.Row.Organizer != strings.ToLower(v.Row.Organizer) && !strings.HasPrefix(v.Name, "row-case") {
				t.Errorf("%s: row organizer must be lowercase", v.Name)
			}
			if v.Row.Overrides < 0 {
				t.Errorf("%s: negative overrides", v.Name)
			}
			e := v.ExpectRow
			if !slices.Contains(classes, e.Class) || !slices.Contains(rowLocks, e.LockReason) ||
				!slices.Contains(guardValues, e.GuardEdit) || !slices.Contains(guardValues, e.GuardDel) {
				t.Errorf("%s: invalid expect_row %+v", v.Name, e)
			}
			if e.Affecting != (e.Others > 0) {
				t.Errorf("%s: affecting must equal others_count>0", v.Name)
			}
		}
		if v.Expect != nil && v.Expect.Affecting != (v.Expect.Others > 0) {
			t.Errorf("%s: affecting must equal others_count>0", v.Name)
		}
	}
	if rowOnly == 0 {
		t.Error("need at least one row-only vector")
	}
	_ = icsOnly
	for _, c := range classes {
		if !classSeen[c] {
			t.Errorf("no vector expects class %s", c)
		}
	}
	for _, l := range lockReasons {
		if !lockSeen[l] {
			t.Errorf("no vector expects lock_reason %q", l)
		}
	}

	// 覆盖面：任务书点名的分支必须各有向量。
	wantNames := []string{
		"organizer-mixed-case", "personal-org-alias-attendee-primary", "sent-by-self-delegated", "delegated-from-on-own-attendee",
		"cutype-room", "foreign-no-organizer-with-attendees", "personal-org-self-attendee-self", "organizer-19-others-boundary-ok",
		"organizer-20-others-too-many", "organizer-with-51-overrides-locked", "foreign-lookalike-suffix-domain",
	}
	for _, n := range wantNames {
		if !names[n] {
			t.Errorf("missing required branch vector %q", n)
		}
	}
}

// ---- 参考实现（仅用于自检向量；真正的实现分别在 T1 SQL / T2b / T3a） ----

type icsView struct {
	organizer, sentBy string
	attendees         []string
	delegated, room   bool
	overrides         int
}

func unfold(raw string) []string {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, "\n ", "")
	raw = strings.ReplaceAll(raw, "\n\t", "")
	return strings.Split(raw, "\n")
}

// parseProp 拆 NAME;P=V;P="a;b":value，参数值可带双引号。
func parseProp(line string) (name string, params map[string]string, value string) {
	params = map[string]string{}
	i, inQ := 0, false
	var parts []string
	start := 0
	colon := -1
	for ; i < len(line); i++ {
		c := line[i]
		switch {
		case c == '"':
			inQ = !inQ
		case !inQ && c == ';':
			parts = append(parts, line[start:i])
			start = i + 1
		case !inQ && c == ':':
			colon = i
		}
		if colon >= 0 {
			break
		}
	}
	if colon < 0 {
		return "", nil, ""
	}
	parts = append(parts, line[start:colon])
	value = line[colon+1:]
	name = strings.ToUpper(parts[0])
	for _, p := range parts[1:] {
		k, v, _ := strings.Cut(p, "=")
		params[strings.ToUpper(k)] = strings.Trim(v, `"`)
	}
	return name, params, value
}

func viewICS(t *testing.T, raw string) icsView {
	t.Helper()
	var v icsView
	inEvent, isOverride := false, false
	var masterLines []string
	for _, l := range unfold(raw) {
		switch strings.ToUpper(l) {
		case "BEGIN:VEVENT":
			inEvent, isOverride = true, false
			masterLines = masterLines[:0:0]
			continue
		case "END:VEVENT":
			if isOverride {
				v.overrides++
			} else {
				for _, ml := range masterLines {
					name, params, value := parseProp(ml)
					switch name {
					case "ORGANIZER":
						v.organizer = normAddr(value)
						if sb, ok := params["SENT-BY"]; ok {
							v.sentBy = normAddr(sb)
						}
					case "ATTENDEE":
						a := normAddr(value)
						if !slices.Contains(v.attendees, a) {
							v.attendees = append(v.attendees, a)
						}
						if _, ok := params["DELEGATED-FROM"]; ok {
							v.delegated = true
						}
						if _, ok := params["DELEGATED-TO"]; ok {
							v.delegated = true
						}
						switch strings.ToUpper(params["CUTYPE"]) {
						case "ROOM", "RESOURCE", "GROUP":
							v.room = true
						}
					}
				}
			}
			inEvent = false
			continue
		}
		if !inEvent {
			continue
		}
		if strings.HasPrefix(strings.ToUpper(l), "RECURRENCE-ID") {
			isOverride = true
		}
		masterLines = append(masterLines, l)
	}
	return v
}

func participants(organizer string, attendees, self []string) []string {
	set := map[string]bool{}
	for _, a := range attendees {
		set[a] = true
	}
	if organizer != "" {
		set[organizer] = true
	}
	var out []string
	for a := range set {
		if !slices.Contains(self, a) {
			out = append(out, a)
		}
	}
	sort.Strings(out)
	return out
}

func refClassICS(v icsView, self []string) (class, lock string, others int) {
	parts := participants(v.organizer, v.attendees, self)
	others = len(parts)
	selfIsAttendee := false
	for _, a := range v.attendees {
		if slices.Contains(self, a) {
			selfIsAttendee = true
		}
	}
	switch {
	case v.organizer == "" && len(v.attendees) == 0:
		class = "personal"
	case v.organizer == "":
		class = "foreign"
	case slices.Contains(self, v.organizer):
		class = "personal"
		if others > 0 {
			class = "organizer"
		}
	case selfIsAttendee:
		class = "attendee"
	default:
		class = "foreign"
	}
	switch {
	case v.delegated || (v.sentBy != "" && slices.Contains(self, v.sentBy)):
		lock = "DELEGATED"
	case v.room:
		lock = "RESOURCE_ATTENDEE"
	case others > 19:
		lock = "TOO_MANY_ATTENDEES"
	case v.overrides > 50:
		lock = "TOO_MANY_OVERRIDES"
	case class == "foreign":
		lock = "FOREIGN"
	}
	return class, lock, others
}

func refClassRow(r vectorRow, self []string) (class, lock string, others int) {
	organizer := normAddr(r.Organizer)
	atts := make([]string, 0, len(r.Attendees))
	for _, a := range r.Attendees {
		atts = append(atts, normAddr(a))
	}
	parts := participants(organizer, atts, self)
	others = len(parts)
	selfIsAttendee := false
	for _, a := range atts {
		if slices.Contains(self, a) {
			selfIsAttendee = true
		}
	}
	orgIsSelf := slices.Contains(self, organizer)
	switch {
	case others > 0 && organizer != "" && !orgIsSelf && !selfIsAttendee:
		class = "foreign"
	case organizer != "" && !orgIsSelf && selfIsAttendee:
		class = "attendee"
	case (orgIsSelf || organizer == "") && others > 0:
		class = "organizer"
	default:
		class = "personal"
	}
	switch {
	case others > 19:
		lock = "TOO_MANY_ATTENDEES"
	case r.Overrides > 50:
		lock = "TOO_MANY_OVERRIDES"
	case class == "foreign":
		lock = "FOREIGN"
	}
	return class, lock, others
}

func refGuard(class string) (summary, del string) {
	switch class {
	case "personal":
		return "allow", "allow"
	case "organizer":
		return "confirm_required", "confirm_required"
	case "attendee":
		return "item_locked", "confirm_required"
	default:
		return "item_locked", "item_locked"
	}
}

// TestClassifyVectorsReferenceAgree 用一份独立的参考实现复算每条向量，防止向量自身写错。
// 它不是产品实现：T1 / T2b / T3a 各自实现并必须通过同一份向量。
func TestClassifyVectorsReferenceAgree(t *testing.T) {
	f := loadVectors(t)
	for _, v := range f.Vectors {
		t.Run(v.Name, func(t *testing.T) {
			if v.ICS != nil {
				view := viewICS(t, *v.ICS)
				class, lock, others := refClassICS(view, v.Self)
				if class != v.Expect.Class || lock != v.Expect.LockReason || others != v.Expect.Others || (others > 0) != v.Expect.Affecting {
					t.Errorf("ics: reference=(%s,%q,%d) vector=%+v", class, lock, others, *v.Expect)
				}
				if v.Row != nil {
					// 行投影必须与原文一致（organizer / attendees / 覆盖例外个数）。
					if v.Row.Organizer != view.organizer || !slices.Equal(v.Row.Attendees, view.attendees) || v.Row.Overrides != view.overrides {
						t.Errorf("row projection %+v disagrees with ics view %+v", *v.Row, view)
					}
				}
			}
			if v.Row != nil {
				class, lock, others := refClassRow(*v.Row, v.Self)
				sum, del := refGuard(class)
				e := v.ExpectRow
				if class != e.Class || lock != e.LockReason || others != e.Others || (others > 0) != e.Affecting || sum != e.GuardEdit || del != e.GuardDel {
					t.Errorf("row: reference=(%s,%q,%d,%s,%s) vector=%+v", class, lock, others, sum, del, *e)
				}
			}
		})
	}
}
