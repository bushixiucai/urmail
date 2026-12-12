package syncpatch

import (
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bushixiucai/urmail/internal/domain/collab"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

// patchEnv 是一次补丁的共享上下文。
type patchEnv struct {
	d        *doc
	an       analysis
	e        *editor
	base     collab.Event
	local    collab.Event
	class    string
	self     map[string]bool
	selfList []string
	now      time.Time
	tzids    map[string]bool
	rootWR   string

	fields      []string
	significant bool
	added       []string
	removed     []string
	ownPartStat string
	bumped      bool
	opts        patchOpts
}

func (pe *patchEnv) markField(f string) {
	for _, x := range pe.fields {
		if x == f {
			return
		}
	}
	pe.fields = append(pe.fields, f)
}

func (pe *patchEnv) newCP(st propStore) *compPatcher {
	return &compPatcher{st: st, tzids: pe.tzids, rootWR: pe.rootWR, defTZ: pe.base.Timezone}
}

func viewOf(e collab.Event) fieldView {
	return fieldView{Summary: e.Summary, Description: e.Description, Location: e.Location, Status: e.Status,
		Starts: e.StartsAt, Ends: e.EndsAt, AllDay: e.AllDay, TZ: e.Timezone}
}

func viewOfOverride(o collab.OccurrenceOverride, tz string) fieldView {
	return fieldView{Summary: o.Summary, Description: o.Description, Location: o.Location, Status: o.Status,
		Starts: o.StartsAt, Ends: o.EndsAt, AllDay: o.AllDay, TZ: tz}
}

func (cp *compPatcher) patchContent(base, local fieldView) error {
	if base.Summary != local.Summary {
		cp.mark("summary", false)
		if err := cp.setText("SUMMARY", local.Summary); err != nil {
			return err
		}
	}
	if base.Description != local.Description {
		cp.mark("description", false)
		if err := cp.setText("DESCRIPTION", local.Description); err != nil {
			return err
		}
	}
	if base.Location != local.Location {
		cp.mark("location", false)
		if err := cp.setText("LOCATION", local.Location); err != nil {
			return err
		}
	}
	cp.patchStatus(base.Status, local.Status)
	return nil
}

func equalInts(a, b []int) bool {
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

func sortedInts(in []int) []int {
	out := append([]int{}, in...)
	sort.Ints(out)
	return out
}

func sameStringSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	m := map[string]bool{}
	for _, x := range a {
		m[x] = true
	}
	for _, x := range b {
		if !m[x] {
			return false
		}
	}
	return true
}

func diffSets(from, to []string) (added, removed []string) {
	inFrom, inTo := map[string]bool{}, map[string]bool{}
	for _, x := range from {
		inFrom[x] = true
	}
	for _, x := range to {
		inTo[x] = true
		if !inFrom[x] {
			added = append(added, x)
		}
	}
	for _, x := range from {
		if !inTo[x] {
			removed = append(removed, x)
		}
	}
	return added, removed
}

func statusOf(e collab.Event, who string) string {
	if s, ok := e.AttendeeStatus[who]; ok && collab.ValidPartStat(s) {
		return s
	}
	return collab.PartStatNeedsAction
}

func (pe *patchEnv) ownAddr(e collab.Event) string {
	for _, a := range e.Attendees {
		if pe.self[a] {
			return a
		}
	}
	return ""
}

// patchOpts 是 Split 创建新系列时对补丁流程的少量定制。
type patchOpts struct {
	force    bool   // 即使字段无差异也写出（新 UID 的新系列）
	newUID   string // 非空：替换 UID
	resetSeq bool   // SEQUENCE 重置为 0
}

// patchDoc 把本地模型相对基线的差异落到 d 上，返回新原文与 Diff。
func patchDoc(d *doc, an analysis, base, local collab.Event, class string, self []string, now time.Time, opts patchOpts) (synctypes.PatchOutput, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	local.Description = normalizeNewlines(local.Description)
	for i := range local.Overrides {
		local.Overrides[i].Description = normalizeNewlines(local.Overrides[i].Description)
	}
	pe := &patchEnv{d: d, an: an, e: newEditor(d), base: base, local: local, class: class, self: lowerSet(self),
		now: now.UTC(), tzids: d.timezoneIDs(), opts: opts}
	for _, s := range self {
		if s = normAddr(s); s != "" {
			pe.selfList = append(pe.selfList, s)
		}
	}
	for _, i := range d.root.props {
		if d.lines[i].name == "X-WR-TIMEZONE" {
			pe.rootWR = strings.TrimSpace(d.lines[i].value)
		}
	}
	switch class {
	case "", "personal", "organizer", "attendee":
	default:
		return synctypes.PatchOutput{}, errUnpatchable("class-" + class)
	}
	if class == "attendee" {
		if err := pe.checkAttendeeOnly(); err != nil {
			return synctypes.PatchOutput{}, err
		}
	}

	st := docStore{e: pe.e, c: an.master}
	cp := pe.newCP(st)
	bv, lv := viewOf(base), viewOf(local)
	if err := cp.patchContent(bv, lv); err != nil {
		return synctypes.PatchOutput{}, err
	}
	if err := cp.patchTimes(bv, lv); err != nil {
		return synctypes.PatchOutput{}, err
	}
	if err := cp.patchRRule(base.RRule, local.RRule); err != nil {
		return synctypes.PatchOutput{}, err
	}
	masterAdded, masterRemoved, err := pe.patchAttendees(cp)
	if err != nil {
		return synctypes.PatchOutput{}, err
	}
	remChanged, err := pe.patchReminders()
	if err != nil {
		return synctypes.PatchOutput{}, err
	}
	for _, f := range cp.changed {
		pe.markField(f)
	}
	pe.significant = cp.significant
	if remChanged {
		pe.markField("reminders")
	}
	masterChanged := len(cp.changed) > 0 || remChanged || len(masterAdded) > 0 || len(masterRemoved) > 0 || pe.ownPartStat != ""
	ovChanged, err := pe.patchOverrides(cp)
	if err != nil {
		return synctypes.PatchOutput{}, err
	}
	if !masterChanged && !ovChanged && !opts.force {
		return synctypes.PatchOutput{Raw: append([]byte(nil), d.raw...), Diff: synctypes.Diff{NoChange: true}}, nil
	}
	bump := pe.significant && class != "attendee" && !opts.resetSeq
	if masterChanged || opts.force {
		if err := cp.touch(pe.now, bump); err != nil {
			return synctypes.PatchOutput{}, err
		}
		pe.bumped = pe.bumped || bump
	}
	if opts.newUID != "" {
		uid, err := escapeText(opts.newUID)
		if err != nil {
			return synctypes.PatchOutput{}, err
		}
		for _, ev := range an.events {
			if refs := d.propsNamed(ev, "UID"); len(refs) == 1 {
				pe.e.replace(refs[0], mkLine("UID", d.lines[refs[0]].params, uid))
			}
		}
	}
	if opts.resetSeq {
		if refs := cp.st.find("SEQUENCE"); len(refs) > 0 {
			pe.e.replace(refs[0], mkLine("SEQUENCE", cp.st.get(refs[0]).params, "0"))
		} else {
			cp.st.add("SEQUENCE:0")
		}
		pe.stripScheduleStatus()
	}
	out := pe.e.render()
	diff := synctypes.Diff{Fields: pe.fields, Significant: pe.significant, SequenceBumped: pe.bumped,
		AddedAttendees: pe.added, RemovedAttendees: pe.removed, OwnPartStat: pe.ownPartStat}
	if err := pe.verify(out); err != nil {
		return synctypes.PatchOutput{}, err
	}
	return synctypes.PatchOutput{Raw: out, Diff: diff}, nil
}

// stripScheduleStatus 去掉主事件 ATTENDEE 行上陈旧的 SCHEDULE-STATUS 参数（新资源不应继承旧资源的投递结果）。
func (pe *patchEnv) stripScheduleStatus() {
	for _, ev := range pe.an.events {
		for _, r := range pe.d.propsNamed(ev, "ATTENDEE") {
			text := pe.d.lines[r].text
			if t, ok := pe.e.repl[r]; ok {
				text = t
			}
			pv, ok := parseLogical(text)
			if !ok {
				continue
			}
			ps := splitParams(pv.params)
			if _, has := paramGet(ps, "SCHEDULE-STATUS"); has {
				pe.e.replace(r, mkLine(pv.name, joinParams(paramsWithout(ps, "SCHEDULE-STATUS")), pv.value))
			}
		}
	}
}

// checkAttendeeOnly：参会人类只允许改本人 PARTSTAT / 本人提醒；其余字段不同即拒绝（绝不篡改他人的会议）。
func (pe *patchEnv) checkAttendeeOnly() error {
	b, l := pe.base, pe.local
	if b.Summary != l.Summary || b.Description != l.Description || b.Location != l.Location || b.Status != l.Status ||
		!b.StartsAt.Equal(l.StartsAt) || !b.EndsAt.Equal(l.EndsAt) || b.AllDay != l.AllDay || b.Timezone != l.Timezone ||
		b.RRule != l.RRule || !sameStringSet(b.Attendees, l.Attendees) {
		return errUnpatchable("attendee-edit")
	}
	bo, lo := b.Overrides, l.Overrides
	if len(bo) != len(lo) {
		return errUnpatchable("attendee-edit")
	}
	for i := range bo {
		x, y := bo[i], lo[i]
		if !x.RecurrenceID.Equal(y.RecurrenceID) || x.Summary != y.Summary || x.Description != y.Description ||
			x.Location != y.Location || !x.StartsAt.Equal(y.StartsAt) || !x.EndsAt.Equal(y.EndsAt) || x.AllDay != y.AllDay || x.Status != y.Status {
			return errUnpatchable("attendee-edit")
		}
	}
	return nil
}

// patchAttendees 处理主事件的参会人集合与本人 PARTSTAT，并把增删同步到所有覆盖例外组件。
func (pe *patchEnv) patchAttendees(cp *compPatcher) (added, removed []string, err error) {
	b, l := pe.base, pe.local
	added, removed = diffSets(b.Attendees, l.Attendees)
	if len(added) > 0 || len(removed) > 0 {
		if pe.class == "attendee" {
			return nil, nil, errUnpatchable("attendee-edit")
		}
		for _, a := range added {
			if !validEmail(a) {
				return nil, nil, errUnpatchable("bad-attendee")
			}
		}
		pe.markField("attendees")
		pe.added, pe.removed = added, removed
		if len(removed) > 0 {
			rm := lowerSet(removed)
			removeAttendees(cp.st, rm)
			for _, oc := range pe.an.overrides {
				removeAttendees(docStore{e: pe.e, c: oc}, rm)
			}
		}
		for _, a := range added {
			line := newAttendeeLine(a, statusOf(l, a), pe.self[a])
			cp.st.add(line)
			for _, oc := range pe.an.overrides {
				docStore{e: pe.e, c: oc}.add(line)
			}
		}
		if len(l.Attendees) > 0 && len(cp.st.find("ORGANIZER")) == 0 {
			if len(pe.selfList) == 0 {
				return nil, nil, errUnpatchable("no-organizer-address")
			}
			cp.st.add("ORGANIZER:mailto:" + pe.selfList[0])
		}
	}
	// 本人 PARTSTAT（只向「已作答」方向写；不写他人的状态）。
	own := pe.ownAddr(l)
	if own != "" {
		want := statusOf(l, own)
		if inBase := containsFold(b.Attendees, own); inBase && want != statusOf(b, own) && want != collab.PartStatNeedsAction {
			if setPartStat(cp.st, map[string]bool{own: true}, want) > 0 {
				pe.markField("partstat")
				pe.ownPartStat = want
			}
		}
	}
	return added, removed, nil
}

// patchReminders 增删主事件上「模型可见」的 DISPLAY VALARM；其他动作 / 形状的 VALARM 原样保留。
func (pe *patchEnv) patchReminders() (bool, error) {
	d, master := pe.d, pe.an.master
	type alarm struct {
		c       *comp
		minutes int
	}
	var visible []alarm
	for _, k := range master.kids {
		if m, ok := displayAlarmMinutes(d, k); ok {
			visible = append(visible, alarm{k, m})
		}
	}
	got := make([]int, 0, len(visible))
	for _, a := range visible {
		got = append(got, a.minutes)
	}
	sort.Ints(got)
	if !equalInts(got, sortedInts(pe.base.ReminderMinutes)) {
		return false, errUnpatchable("reminder-mismatch")
	}
	want := sortedInts(pe.local.ReminderMinutes)
	if equalInts(got, want) {
		return false, nil
	}
	if pe.class == "foreign" {
		return false, errUnpatchable("class-foreign")
	}
	wantSet := map[int]bool{}
	for _, m := range want {
		wantSet[m] = true
	}
	haveSet := map[int]bool{}
	for _, a := range visible {
		haveSet[a.minutes] = true
		if !wantSet[a.minutes] {
			pe.e.removeComp(a.c)
		}
	}
	esc, err := escapeText(pe.local.Summary)
	if err != nil {
		return false, err
	}
	for _, m := range want {
		if haveSet[m] {
			continue
		}
		pe.e.insertBefore(master.end, "BEGIN:VALARM", "TRIGGER:-PT"+strconv.Itoa(m)+"M", "ACTION:DISPLAY", "DESCRIPTION:"+esc, "END:VALARM")
	}
	return true, nil
}

// displayAlarmMinutes 复刻 collab.parseDisplayAlarm：只认「相对开始、DISPLAY、有描述」的提前提醒。
func displayAlarmMinutes(d *doc, k *comp) (int, bool) {
	action, trigger, description := "", "", ""
	for _, i := range k.props {
		l := d.lines[i]
		key := l.name
		if l.params != "" {
			key += ";" + l.params
		}
		switch strings.ToUpper(key) {
		case "ACTION":
			action = l.value
		case "TRIGGER", "TRIGGER;RELATED=START":
			trigger = l.value
		case "DESCRIPTION":
			description = l.value
		default:
			return 0, false
		}
	}
	if action != "DISPLAY" || description == "" || trigger == "" {
		return 0, false
	}
	switch {
	case strings.HasPrefix(trigger, "-P"):
		trigger = strings.TrimPrefix(trigger, "-P")
	case trigger == "PT0M":
		return 0, true
	default:
		return 0, false
	}
	duration := time.Duration(0)
	if days, rest, ok := strings.Cut(trigger, "D"); ok {
		n, err := strconv.Atoi(days)
		if err != nil || n < 0 || n > 28 {
			return 0, false
		}
		duration = time.Duration(n) * 24 * time.Hour
		trigger = rest
	}
	if trigger != "" {
		if !strings.HasPrefix(trigger, "T") {
			return 0, false
		}
		dd, err := time.ParseDuration(strings.ToLower(strings.TrimPrefix(trigger, "T")))
		if err != nil || dd < 0 {
			return 0, false
		}
		duration += dd
	}
	if duration%time.Minute != 0 || duration < 0 || duration > 28*24*time.Hour {
		return 0, false
	}
	return int(duration / time.Minute), true
}

func parseStampForm(val string, f tform) (time.Time, error) {
	val = strings.TrimSpace(val)
	switch f.kind {
	case fDate:
		return time.ParseInLocation("20060102", val, f.loc)
	case fUTC:
		return time.Parse("20060102T150405Z", val)
	default:
		return time.ParseInLocation("20060102T150405", val, f.loc)
	}
}

// overrideComps 返回 RECURRENCE-ID（UTC 纳秒）→ 组件。
func (pe *patchEnv) overrideComps(cp *compPatcher) (map[int64]*comp, error) {
	out := map[int64]*comp{}
	for _, oc := range pe.an.overrides {
		refs := pe.d.propsNamed(oc, "RECURRENCE-ID")
		l := pe.d.lines[refs[0]]
		f, err := cp.formOf(propView{l.name, l.params, l.value})
		if err != nil {
			return nil, errUnpatchable("unknown-timezone")
		}
		t, err := parseStampForm(l.value, f)
		if err != nil {
			return nil, errUnpatchable("bad-recurrence-id")
		}
		out[t.UTC().UnixNano()] = oc
	}
	return out, nil
}

// patchOverrides 对比基线与本地的覆盖例外：更新 / 新增 / 删除对应的 RECURRENCE-ID 组件。
func (pe *patchEnv) patchOverrides(master *compPatcher) (bool, error) {
	baseOv := map[int64]collab.OccurrenceOverride{}
	localOv := map[int64]collab.OccurrenceOverride{}
	var ids []int64
	for _, o := range pe.base.Overrides {
		k := o.RecurrenceID.UTC().UnixNano()
		baseOv[k] = o
		ids = append(ids, k)
	}
	for _, o := range pe.local.Overrides {
		k := o.RecurrenceID.UTC().UnixNano()
		localOv[k] = o
		if _, ok := baseOv[k]; !ok {
			ids = append(ids, k)
		}
	}
	if len(ids) == 0 {
		return false, nil
	}
	if len(ids) > maxOverrides {
		return false, errUnpatchable("too-many-overrides")
	}
	comps, err := pe.overrideComps(master)
	if err != nil {
		return false, err
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	changed := false
	for _, id := range ids {
		b, hasB := baseOv[id]
		l, hasL := localOv[id]
		oc := comps[id]
		switch {
		case hasB && !hasL:
			if pe.class == "attendee" || oc == nil {
				return false, errUnpatchable("override-removal")
			}
			pe.e.removeComp(oc)
			pe.markField("overrides")
			pe.significant = true
			changed = true
		case hasB && hasL:
			if oc == nil {
				return false, errUnpatchable("override-missing")
			}
			ch, err := pe.patchOverride(oc, b, l)
			if err != nil {
				return false, err
			}
			changed = changed || ch
		default:
			if pe.class == "attendee" && l.PartStat == "" {
				return false, errUnpatchable("override-add")
			}
			if err := pe.addOverride(master, l); err != nil {
				return false, err
			}
			pe.markField("overrides")
			pe.significant = true
			changed = true
		}
	}
	return changed, nil
}

func (pe *patchEnv) patchOverride(oc *comp, b, l collab.OccurrenceOverride) (bool, error) {
	cp := pe.newCP(docStore{e: pe.e, c: oc})
	bv, lv := viewOfOverride(b, pe.base.Timezone), viewOfOverride(l, pe.base.Timezone)
	if err := cp.patchContent(bv, lv); err != nil {
		return false, err
	}
	if err := cp.patchTimes(bv, lv); err != nil {
		return false, err
	}
	ownChanged := false
	if l.PartStat != "" && l.PartStat != collab.PartStatNeedsAction {
		if cur, ok := ownPartStat(cp.st, pe.self); ok && cur != l.PartStat {
			setPartStat(cp.st, pe.self, l.PartStat)
			ownChanged = true
			pe.markField("partstat")
		}
	}
	if len(cp.changed) == 0 && !ownChanged {
		return false, nil
	}
	if len(cp.changed) > 0 {
		pe.markField("overrides")
	}
	if cp.significant {
		pe.significant = true
	}
	bump := cp.significant && pe.class != "attendee"
	if err := cp.touch(pe.now, bump); err != nil {
		return false, err
	}
	pe.bumped = pe.bumped || bump
	return true, nil
}

// addOverride 以主事件为模板新增一个 RECURRENCE-ID 组件：逐字节沿用主事件的 ORGANIZER / ATTENDEE / X- 等属性。
func (pe *patchEnv) addOverride(master *compPatcher, l collab.OccurrenceOverride) error {
	d := pe.d
	skip := map[string]bool{"DTSTAMP": true, "LAST-MODIFIED": true, "CREATED": true, "RRULE": true, "RDATE": true,
		"EXDATE": true, "EXRULE": true, "RECURRENCE-ID": true, "DTSTART": true, "DTEND": true, "DURATION": true}
	ms := &memStore{}
	for _, i := range pe.an.master.props {
		line := d.lines[i]
		if skip[line.name] {
			continue
		}
		v := propView{line.name, line.params, line.value}
		if v.name == "ATTENDEE" {
			v.params = joinParams(paramsWithout(splitParams(v.params), "SCHEDULE-STATUS"))
		}
		ms.items = append(ms.items, memItem{v: v})
	}
	cp := pe.newCP(ms)
	bv := viewOf(pe.base)
	lv := viewOfOverride(l, pe.base.Timezone)
	// 时间属性：沿用主事件 DTSTART 的写法。
	form := master.sf
	if !master.sfValid || l.AllDay != pe.base.AllDay {
		f, want, add, err := master.formFor(lv)
		if err != nil {
			return err
		}
		form = f
		cp.ensureWR(want, add)
	}
	rp, rv := form.render(l.RecurrenceID, false)
	ms.add(mkLine("RECURRENCE-ID", rp, rv))
	sp, sv := form.render(l.StartsAt, false)
	ms.add(mkLine("DTSTART", sp, sv))
	ep, ev := form.render(l.EndsAt, false)
	ms.add(mkLine("DTEND", ep, ev))
	bv.Starts, bv.Ends, bv.AllDay = lv.Starts, lv.Ends, lv.AllDay
	if err := cp.patchContent(bv, lv); err != nil {
		return err
	}
	if l.PartStat != "" && l.PartStat != collab.PartStatNeedsAction {
		setPartStat(ms, pe.self, l.PartStat)
		pe.markField("partstat")
	}
	if len(pe.removed) > 0 {
		removeAttendees(ms, lowerSet(pe.removed))
	}
	for _, a := range pe.added {
		ms.add(newAttendeeLine(a, statusOf(pe.local, a), pe.self[a]))
	}
	if pe.opts.newUID != "" {
		uid, err := escapeText(pe.opts.newUID)
		if err != nil {
			return err
		}
		if refs := ms.find("UID"); len(refs) > 0 {
			ms.replace(refs[0], mkLine("UID", ms.get(refs[0]).params, uid))
		}
	}
	bump := pe.class != "attendee" && !pe.opts.resetSeq
	if err := cp.touch(pe.now, bump); err != nil {
		return err
	}
	if pe.opts.resetSeq {
		if refs := ms.find("SEQUENCE"); len(refs) > 0 {
			ms.replace(refs[0], mkLine("SEQUENCE", ms.get(refs[0]).params, "0"))
		}
	}
	pe.bumped = pe.bumped || bump
	lines := append([]string{"BEGIN:VEVENT"}, ms.lines()...)
	lines = append(lines, "END:VEVENT")
	pe.e.insertBefore(d.root.end, lines...)
	return nil
}

// verify 把补丁结果交回 collab 解析，与「基线 + 声明的改动」逐字段比对；任何偏差一律拒绝（不推送会走样的内容）。
func (pe *patchEnv) verify(out []byte) error {
	events, err := collab.ParseCalendar(string(out))
	if err != nil || len(events) != 1 {
		return errUnpatchable("verify-parse")
	}
	got := events[0]
	want := pe.base
	changed := map[string]bool{}
	for _, f := range pe.fields {
		changed[f] = true
	}
	l := pe.local
	if changed["summary"] {
		want.Summary = l.Summary
	}
	if changed["description"] {
		want.Description = l.Description
	}
	if changed["location"] {
		want.Location = l.Location
	}
	if changed["status"] {
		want.Status = l.Status
	}
	if changed["starts_at"] || changed["all_day"] || changed["timezone"] {
		want.StartsAt, want.EndsAt, want.AllDay, want.Timezone = l.StartsAt, l.EndsAt, l.AllDay, l.Timezone
	}
	if changed["ends_at"] {
		want.EndsAt = l.EndsAt
	}
	if changed["rrule"] {
		want.RRule = l.RRule
	}
	if changed["reminders"] {
		want.ReminderMinutes = l.ReminderMinutes
	}
	if got.Summary != want.Summary || got.Description != want.Description || got.Location != want.Location ||
		got.Status != want.Status || !got.StartsAt.Equal(want.StartsAt) || !got.EndsAt.Equal(want.EndsAt) ||
		got.AllDay != want.AllDay || got.Timezone != want.Timezone {
		return errUnpatchable("verify-fields")
	}
	gRule, gEx := splitRule(got.RRule)
	wRule, wEx := splitRule(want.RRule)
	if gRule != wRule || !equalStrings(gEx, wEx) {
		return errUnpatchable("verify-rrule")
	}
	if !equalInts(sortedInts(got.ReminderMinutes), sortedInts(want.ReminderMinutes)) {
		return errUnpatchable("verify-reminders")
	}
	wantAtt := pe.base.Attendees
	if changed["attendees"] {
		wantAtt = l.Attendees
	}
	if !sameStringSet(got.Attendees, wantAtt) {
		return errUnpatchable("verify-attendees")
	}
	own := pe.ownAddr(l)
	for _, a := range got.Attendees {
		if !containsFold(pe.base.Attendees, a) {
			continue
		}
		exp := statusOf(pe.base, a)
		if changed["partstat"] && a == own && pe.ownPartStat != "" {
			exp = pe.ownPartStat
		}
		if statusOf(got, a) != exp {
			return errUnpatchable("verify-partstat")
		}
	}
	return pe.verifyOverrides(got)
}

func (pe *patchEnv) verifyOverrides(got collab.Event) error {
	baseOv := map[int64]collab.OccurrenceOverride{}
	for _, o := range pe.base.Overrides {
		baseOv[o.RecurrenceID.UTC().UnixNano()] = o
	}
	want := map[int64]collab.OccurrenceOverride{}
	if pe.class == "attendee" {
		for k, o := range baseOv {
			want[k] = o
		}
	} else {
		for _, o := range pe.local.Overrides {
			want[o.RecurrenceID.UTC().UnixNano()] = o
		}
	}
	if len(got.Overrides) != len(want) {
		return errUnpatchable("verify-overrides")
	}
	for _, g := range got.Overrides {
		w, ok := want[g.RecurrenceID.UTC().UnixNano()]
		if !ok || g.Summary != w.Summary || g.Description != w.Description || g.Location != w.Location ||
			!g.StartsAt.Equal(w.StartsAt) || !g.EndsAt.Equal(w.EndsAt) || g.AllDay != w.AllDay || g.Status != w.Status {
			return errUnpatchable("verify-overrides")
		}
	}
	return nil
}
