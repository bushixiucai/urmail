package syncpatch

import (
	"sort"
	"strconv"
	"strings"
	"time"
)

// fieldView 是一个组件（主事件或覆盖例外）里「本地模型可见」的字段取值。
type fieldView struct {
	Summary, Description, Location, Status string
	Starts, Ends                           time.Time
	AllDay                                 bool
	TZ                                     string
}

// 时间属性的写法。
const (
	fUTC = iota
	fTZ
	fFloat
	fDate
)

type tform struct {
	kind  int
	tz    string
	loc   *time.Location
	raw   string // 原参数文本（同形式改写时原样保留）
	extra []param
}

// render 返回属性参数与值。keepRaw 时沿用原参数文本（形式不变的就地改写）。
func (f tform) render(t time.Time, keepRaw bool) (string, string) {
	loc := f.loc
	if loc == nil {
		loc = time.UTC
	}
	var ps []param
	var value string
	switch f.kind {
	case fUTC:
		value = stampUTC(t)
	case fFloat:
		value = t.In(loc).Format("20060102T150405")
	case fTZ:
		ps = append(ps, param{"TZID", f.tz})
		value = t.In(loc).Format("20060102T150405")
	case fDate:
		ps = append(ps, param{"VALUE", "DATE"})
		value = t.In(loc).Format("20060102")
	}
	if keepRaw {
		return f.raw, value
	}
	ps = append(ps, f.extra...)
	return joinParams(ps), value
}

// compPatcher 对一个组件的属性集合做字段级补丁，并记录改了哪些字段。
type compPatcher struct {
	st      propStore
	tzids   map[string]bool
	rootWR  string // VCALENDAR 级 X-WR-TIMEZONE
	defTZ   string // 浮动时间 / DATE 值的默认时区（基线模型的时区）
	sf      tform  // 补丁后 DTSTART 的写法（EXDATE 沿用）
	sfValid bool

	changed     []string
	significant bool
}

func (cp *compPatcher) mark(field string, significant bool) {
	for _, f := range cp.changed {
		if f == field {
			cp.significant = cp.significant || significant
			return
		}
	}
	cp.changed = append(cp.changed, field)
	cp.significant = cp.significant || significant
}

func (cp *compPatcher) formOf(pv propView) (tform, error) {
	ps := splitParams(pv.params)
	f := tform{raw: pv.params, extra: paramsWithout(ps, "TZID", "VALUE")}
	val := strings.TrimSpace(pv.value)
	tzp, hasTZ := paramGet(ps, "TZID")
	zone := cp.defTZ
	if hasTZ {
		zone = tzp.unquoted()
	}
	loc, err := loadLoc(zone)
	if err != nil {
		return tform{}, err
	}
	f.loc = loc
	switch {
	case len(val) == 8:
		f.kind = fDate
	case strings.HasSuffix(val, "Z"):
		f.kind = fUTC
		f.loc = time.UTC
	case hasTZ:
		f.kind = fTZ
		f.tz = strings.TrimSpace(zone)
	default:
		f.kind = fFloat
	}
	return f, nil
}

func (cp *compPatcher) setSimple(name, value string) {
	if refs := cp.st.find(name); len(refs) > 0 {
		pv := cp.st.get(refs[0])
		cp.st.replace(refs[0], mkLine(name, pv.params, value))
		return
	}
	cp.st.add(mkLine(name, "", value))
}

// setText 设置 SUMMARY / DESCRIPTION / LOCATION；空值删除该属性。
func (cp *compPatcher) setText(name, value string) error {
	refs := cp.st.find(name)
	if value == "" {
		for _, r := range refs {
			cp.st.remove(r)
		}
		return nil
	}
	esc, err := escapeText(value)
	if err != nil {
		return err
	}
	if len(refs) > 0 {
		pv := cp.st.get(refs[0])
		params := joinParams(paramsWithout(splitParams(pv.params), "ALTREP"))
		cp.st.replace(refs[0], mkLine(name, params, esc))
		return nil
	}
	cp.st.add(mkLine(name, "", esc))
	return nil
}

func (cp *compPatcher) patchStatus(base, local string) {
	if base == local {
		return
	}
	cp.mark("status", true)
	value := strings.ToUpper(local)
	if refs := cp.st.find("STATUS"); len(refs) > 0 {
		pv := cp.st.get(refs[0])
		cp.st.replace(refs[0], mkLine("STATUS", pv.params, value))
		return
	}
	cp.st.add(mkLine("STATUS", "", value))
}

func fmtDuration(d time.Duration) (string, bool) {
	if d <= 0 || d%time.Second != 0 {
		return "", false
	}
	if d%(24*time.Hour) == 0 {
		return "P" + strconv.FormatInt(int64(d/(24*time.Hour)), 10) + "D", true
	}
	secs := int64(d / time.Second)
	h, m, s := secs/3600, secs%3600/60, secs%60
	out := "PT"
	if h > 0 {
		out += strconv.FormatInt(h, 10) + "H"
	}
	if m > 0 {
		out += strconv.FormatInt(m, 10) + "M"
	}
	if s > 0 {
		out += strconv.FormatInt(s, 10) + "S"
	}
	return out, true
}

func localDays(v fieldView) int {
	loc, err := loadLoc(v.TZ)
	if err != nil {
		loc = time.UTC
	}
	a, b := v.Starts.In(loc), v.Ends.In(loc)
	first := time.Date(a.Year(), a.Month(), a.Day(), 0, 0, 0, 0, time.UTC)
	last := time.Date(b.Year(), b.Month(), b.Day(), 0, 0, 0, 0, time.UTC)
	return int(last.Sub(first) / (24 * time.Hour))
}

func durationEqual(base, local fieldView) bool {
	if base.AllDay && local.AllDay {
		return localDays(base) == localDays(local)
	}
	return local.Ends.Sub(local.Starts) == base.Ends.Sub(base.Starts)
}

// formFor 选择改写时间属性时的新写法，并给出需要对齐的 X-WR-TIMEZONE。
func (cp *compPatcher) formFor(local fieldView) (f tform, wantWR string, addWR bool, err error) {
	loc, err := loadLoc(local.TZ)
	if err != nil {
		return tform{}, "", false, errUnpatchable("unknown-timezone")
	}
	switch {
	case local.AllDay:
		return tform{kind: fDate, loc: loc}, local.TZ, local.TZ != "UTC", nil
	case local.TZ == "UTC":
		return tform{kind: fUTC, loc: time.UTC}, "UTC", false, nil
	case cp.tzids[local.TZ]:
		return tform{kind: fTZ, tz: local.TZ, loc: loc}, local.TZ, false, nil
	default:
		return tform{kind: fUTC, loc: time.UTC}, local.TZ, true, nil
	}
}

// ensureWR 让事件级 X-WR-TIMEZONE 与 want 一致（已存在则改写；需要时才新增）。
func (cp *compPatcher) ensureWR(want string, add bool) {
	refs := cp.st.find("X-WR-TIMEZONE")
	if len(refs) > 0 {
		if pv := cp.st.get(refs[0]); strings.TrimSpace(pv.value) != want {
			cp.st.replace(refs[0], mkLine("X-WR-TIMEZONE", pv.params, want))
		}
		return
	}
	if add && (want != "UTC" || (cp.rootWR != "" && !strings.EqualFold(cp.rootWR, "UTC"))) {
		cp.st.add("X-WR-TIMEZONE:" + want)
	}
}

func (cp *compPatcher) patchTimes(base, local fieldView) error {
	ds := cp.st.find("DTSTART")
	if len(ds) != 1 {
		return errUnpatchable("missing-dtstart")
	}
	oldStart, err := cp.formOf(cp.st.get(ds[0]))
	if err != nil {
		return errUnpatchable("unknown-timezone")
	}
	cp.sf, cp.sfValid = oldStart, true
	adCh := base.AllDay != local.AllDay
	tzCh := base.TZ != local.TZ
	sCh := !base.Starts.Equal(local.Starts)
	eCh := !base.Ends.Equal(local.Ends)
	if !adCh && !tzCh && !sCh && !eCh {
		return nil
	}
	if adCh {
		cp.mark("all_day", true)
	}
	if tzCh {
		cp.mark("timezone", false)
	}
	if sCh {
		cp.mark("starts_at", true)
	}
	if eCh {
		cp.mark("ends_at", true)
	}
	de := cp.st.find("DTEND")
	du := cp.st.find("DURATION")
	rebuild := adCh || tzCh
	durEq := durationEqual(base, local)

	newForm := oldStart
	if rebuild {
		f, want, add, err := cp.formFor(local)
		if err != nil {
			return err
		}
		newForm = f
		cp.sf = f
		cp.ensureWR(want, add)
	}
	if rebuild || sCh {
		p, v := newForm.render(local.Starts, !rebuild)
		cp.st.replace(ds[0], mkLine("DTSTART", p, v))
	}
	switch {
	case rebuild:
		if len(du) > 0 && !adCh && durEq {
			break
		}
		for _, r := range du {
			cp.st.remove(r)
		}
		p, v := newForm.render(local.Ends, false)
		if len(de) > 0 {
			cp.st.replace(de[0], mkLine("DTEND", p, v))
		} else {
			cp.st.add(mkLine("DTEND", p, v))
		}
	case len(de) > 0 && eCh:
		ef, err := cp.formOf(cp.st.get(de[0]))
		if err != nil {
			return errUnpatchable("unknown-timezone")
		}
		p, v := ef.render(local.Ends, true)
		cp.st.replace(de[0], mkLine("DTEND", p, v))
	case len(du) > 0 && !durEq:
		text, ok := "", false
		if local.AllDay {
			text, ok = "P"+strconv.Itoa(localDays(local))+"D", localDays(local) > 0
		} else {
			text, ok = fmtDuration(local.Ends.Sub(local.Starts))
		}
		if !ok {
			return errUnpatchable("unrepresentable-duration")
		}
		pv := cp.st.get(du[0])
		cp.st.replace(du[0], mkLine("DURATION", pv.params, text))
	case len(de) == 0 && len(du) == 0 && eCh:
		p, v := oldStart.render(local.Ends, true)
		cp.st.add(mkLine("DTEND", p, v))
	}
	return nil
}

// splitRule 与 collab 的 RRule 字符串约定一致："FREQ=...;EXDATE=a,b"。
func splitRule(rule string) (string, []string) {
	var base, ex []string
	for _, part := range strings.Split(rule, ";") {
		if k, v, ok := strings.Cut(part, "="); ok && strings.EqualFold(k, "EXDATE") {
			for _, x := range strings.Split(strings.ToUpper(v), ",") {
				if x = strings.TrimSpace(x); x != "" {
					ex = append(ex, x)
				}
			}
		} else if part != "" {
			base = append(base, part)
		}
	}
	sort.Strings(ex)
	return strings.Join(base, ";"), ex
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func safeRuleText(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < 'A' || c > 'Z') && (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '=' && c != ';' && c != ',' && c != '+' && c != '-' {
			return false
		}
	}
	return s != ""
}

func (cp *compPatcher) patchRRule(base, local string) error {
	bRule, bEx := splitRule(base)
	lRule, lEx := splitRule(local)
	if bRule == lRule && equalStrings(bEx, lEx) {
		return nil
	}
	if bRule != lRule {
		cp.mark("rrule", true)
		refs := cp.st.find("RRULE")
		switch {
		case lRule == "":
			for _, r := range refs {
				cp.st.remove(r)
			}
		case !safeRuleText(lRule):
			return errUnpatchable("unsafe-rrule")
		case len(refs) > 0:
			pv := cp.st.get(refs[0])
			cp.st.replace(refs[0], mkLine("RRULE", pv.params, lRule))
		default:
			cp.st.add(mkLine("RRULE", "", lRule))
		}
	}
	if !equalStrings(bEx, lEx) || (lRule == "" && len(bEx) > 0) {
		cp.mark("rrule", true)
		for _, r := range cp.st.find("EXDATE") {
			cp.st.remove(r)
		}
		if lRule != "" && len(lEx) > 0 {
			if !cp.sfValid {
				return errUnpatchable("no-start-form")
			}
			var params string
			vals := make([]string, 0, len(lEx))
			for _, x := range lEx {
				t, err := time.Parse("20060102T150405Z", x)
				if err != nil {
					return errUnpatchable("bad-exdate")
				}
				p, v := cp.sf.render(t, false)
				params = p
				vals = append(vals, v)
			}
			cp.st.add(mkLine("EXDATE", params, strings.Join(vals, ",")))
		}
	}
	return nil
}

// setStampLines 更新 DTSTAMP / LAST-MODIFIED，并按需递增 SEQUENCE。
func (cp *compPatcher) touch(now time.Time, bump bool) error {
	cp.setSimple("DTSTAMP", stampUTC(now))
	cp.setSimple("LAST-MODIFIED", stampUTC(now))
	if !bump {
		return nil
	}
	n := 0
	if refs := cp.st.find("SEQUENCE"); len(refs) > 0 {
		v, err := strconv.Atoi(strings.TrimSpace(cp.st.get(refs[0]).value))
		if err != nil || v < 0 || v >= 2147483647 {
			return errUnpatchable("bad-sequence")
		}
		n = v
	}
	cp.setSimple("SEQUENCE", strconv.Itoa(n+1))
	return nil
}

// attendeeLines 返回组件里 ATTENDEE 行 → 小写地址。
func attendeeRefs(st propStore) map[int]string {
	out := map[int]string{}
	for _, r := range st.find("ATTENDEE") {
		out[r] = normAddr(st.get(r).value)
	}
	return out
}

// removeAttendees 删除指定地址的全部 ATTENDEE 行。
func removeAttendees(st propStore, addrs map[string]bool) {
	for r, a := range attendeeRefs(st) {
		if addrs[a] {
			st.remove(r)
		}
	}
}

// newAttendeeLine 生成新增参会人行（CUTYPE=INDIVIDUAL;ROLE=REQ-PARTICIPANT;PARTSTAT=NEEDS-ACTION;RSVP=TRUE）。
func newAttendeeLine(email, partstat string, isSelf bool) string {
	if isSelf {
		if partstat == "" || partstat == "needs-action" {
			partstat = "accepted"
		}
		return "ATTENDEE;CUTYPE=INDIVIDUAL;ROLE=REQ-PARTICIPANT;PARTSTAT=" + strings.ToUpper(partstat) + ":mailto:" + email
	}
	return "ATTENDEE;CUTYPE=INDIVIDUAL;ROLE=REQ-PARTICIPANT;PARTSTAT=NEEDS-ACTION;RSVP=TRUE:mailto:" + email
}

// setPartStat 改写某地址 ATTENDEE 行上的 PARTSTAT 参数（保留其他参数）。
func setPartStat(st propStore, addrs map[string]bool, partstat string) int {
	n := 0
	for r, a := range attendeeRefs(st) {
		if !addrs[a] {
			continue
		}
		pv := st.get(r)
		ps := splitParams(pv.params)
		replaced := false
		for i := range ps {
			if ps[i].name == "PARTSTAT" {
				ps[i].value = strings.ToUpper(partstat)
				replaced = true
			}
		}
		if !replaced {
			ps = append(ps, param{"PARTSTAT", strings.ToUpper(partstat)})
		}
		st.replace(r, mkLine("ATTENDEE", joinParams(ps), pv.value))
		n++
	}
	return n
}

// ownPartStat 读取组件里本人 ATTENDEE 行的 PARTSTAT（小写；缺省 needs-action；无本人行返回 ok=false）。
func ownPartStat(st propStore, self map[string]bool) (string, bool) {
	for r, a := range attendeeRefs(st) {
		if !self[a] {
			continue
		}
		if p, ok := paramGet(splitParams(st.get(r).params), "PARTSTAT"); ok {
			return strings.ToLower(p.unquoted()), true
		}
		return "needs-action", true
	}
	return "", false
}
