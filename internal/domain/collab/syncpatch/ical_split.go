package syncpatch

import (
	"strconv"
	"strings"
	"time"

	"github.com/bushixiucai/urmail/internal/domain/collab"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

// Split 实现「此次及以后」（thisandfuture）的编辑：先截断旧系列（UNTIL 重算、移走之后的覆盖与 EXDATE、SEQUENCE+1），
// 再以新 UID 创建新系列（以原系列原文为模板，保留会议链接 / X- 属性 / VALARM；SEQUENCE 重置为 0；
// 覆盖例外按偏移迁移；去掉旧资源陈旧的 SCHEDULE-STATUS）。两份结果都经 collab 回读校验。
//
// 约定：in.Edited 是新系列的完整本地模型（StartsAt 为新系列首个实例的开始时间）。
// Edited.Overrides 非 nil 时按其给出的覆盖创建；为 nil 时把原系列中 RECURRENCE-ID ≥ FromInstance 的覆盖
// 按 (Edited.StartsAt − FromInstance) 平移后迁入新系列。覆盖超过 50 个一律 ErrUnpatchable。
func (p *icalPatcher) Split(in synctypes.SplitInput) (synctypes.SplitOutput, error) {
	d, err := parseDoc(in.BaseRaw)
	if err != nil {
		return synctypes.SplitOutput{}, errUnpatchable("malformed")
	}
	an := analyze(d)
	if an.why != "" {
		return synctypes.SplitOutput{}, errUnpatchable(an.why)
	}
	cls := classifyDoc(d, in.Self)
	if (cls.Class != "personal" && cls.Class != "organizer") || cls.LockReason != "" {
		return synctypes.SplitOutput{}, errUnpatchable("split-class")
	}
	base, err := parseBase(in.BaseRaw)
	if err != nil {
		return synctypes.SplitOutput{}, err
	}
	from, err := time.Parse(time.RFC3339, strings.TrimSpace(in.FromInstance))
	if err != nil {
		return synctypes.SplitOutput{}, errUnpatchable("bad-from-instance")
	}
	from = from.UTC()
	if base.RRule == "" {
		return synctypes.SplitOutput{}, errUnpatchable("split-not-recurring")
	}
	if !from.After(base.StartsAt) {
		return synctypes.SplitOutput{}, errUnpatchable("split-at-series-start")
	}
	if len(base.Overrides) > maxOverrides {
		return synctypes.SplitOutput{}, errUnpatchable("too-many-overrides")
	}
	now := in.Now
	if now.IsZero() {
		now = time.Now()
	}
	fromStamp := stampUTC(from)

	// ---- 截断旧系列 ----
	basePart, baseEx := splitRule(base.RRule)
	loc, err := loadLoc(base.Timezone)
	if err != nil {
		return synctypes.SplitOutput{}, errUnpatchable("unknown-timezone")
	}
	var keep []string
	for _, part := range strings.Split(basePart, ";") {
		if k, _, ok := strings.Cut(part, "="); ok && (strings.EqualFold(k, "UNTIL") || strings.EqualFold(k, "COUNT")) {
			continue
		}
		keep = append(keep, part)
	}
	until := stampUTC(from.Add(-time.Second))
	if base.AllDay {
		until = from.In(loc).AddDate(0, 0, -1).Format("20060102")
	}
	truncPart := strings.Join(append(keep, "UNTIL="+until), ";")
	var exOld []string
	for _, x := range baseEx {
		if x < fromStamp {
			exOld = append(exOld, x)
		}
	}
	truncRule := truncPart
	if len(exOld) > 0 {
		truncRule += ";EXDATE=" + strings.Join(exOld, ",")
	}
	lt := base
	lt.RRule = truncRule
	lt.Overrides = nil
	for _, o := range base.Overrides {
		if o.RecurrenceID.UTC().Before(from) {
			lt.Overrides = append(lt.Overrides, o)
		}
	}
	lt, err = collab.NormalizeEvent(lt)
	if err != nil {
		return synctypes.SplitOutput{}, errUnpatchable("split-truncated-invalid")
	}
	truncated, err := patchDoc(d, an, base, lt, cls.Class, in.Self, now, patchOpts{})
	if err != nil {
		return synctypes.SplitOutput{}, err
	}
	if truncated.Diff.NoChange {
		return synctypes.SplitOutput{}, errUnpatchable("split-no-change")
	}

	// ---- 创建新系列 ----
	edited := in.Edited
	createdRule := ""
	if edited.RRule != "" {
		er, eex := splitRule(edited.RRule)
		if er == basePart {
			n, hasCount := countOf(basePart)
			if hasCount {
				pre := base
				pre.Overrides, pre.Status, pre.RRule = nil, "confirmed", basePart
				before, err := collab.ExpandInstances(pre, base.StartsAt.Add(-24*time.Hour), from)
				if err != nil || n-len(before) < 1 {
					return synctypes.SplitOutput{}, errUnpatchable("split-count")
				}
				er = replaceCount(er, n-len(before))
			}
		}
		createdRule = er
		var exNew []string
		for _, x := range eex {
			if x >= fromStamp {
				exNew = append(exNew, x)
			}
		}
		if len(exNew) > 0 {
			createdRule += ";EXDATE=" + strings.Join(exNew, ",")
		}
	}
	edited.RRule = createdRule
	switch {
	case createdRule == "":
		edited.Overrides = nil
	case in.Edited.Overrides == nil:
		delta := in.Edited.StartsAt.Sub(from)
		for _, o := range base.Overrides {
			if o.RecurrenceID.UTC().Before(from) {
				continue
			}
			o.RecurrenceID = o.RecurrenceID.Add(delta)
			o.StartsAt = o.StartsAt.Add(delta)
			o.EndsAt = o.EndsAt.Add(delta)
			edited.Overrides = append(edited.Overrides, o)
		}
	}
	if len(edited.Overrides) > maxOverrides {
		return synctypes.SplitOutput{}, errUnpatchable("too-many-overrides")
	}
	ce, err := collab.NormalizeEvent(edited)
	if err != nil {
		return synctypes.SplitOutput{}, errUnpatchable("split-created-invalid")
	}
	uid := in.NewUID
	if !validUID(uid) || rewrittenUID(uid) || uid == an.uid {
		uid = randomUID()
	}
	d2, err := parseDoc(in.BaseRaw)
	if err != nil {
		return synctypes.SplitOutput{}, errUnpatchable("malformed")
	}
	an2 := analyze(d2)
	created, err := patchDoc(d2, an2, base, ce, cls.Class, in.Self, now, patchOpts{force: true, newUID: uid, resetSeq: true})
	if err != nil {
		return synctypes.SplitOutput{}, err
	}
	got, err := collab.ParseICalendar(string(created.Raw))
	if err != nil || got.UID != uid {
		return synctypes.SplitOutput{}, errUnpatchable("split-created-roundtrip")
	}
	return synctypes.SplitOutput{TruncatedRaw: truncated.Raw, CreatedRaw: created.Raw,
		TruncatedDiff: truncated.Diff, CreatedDiff: created.Diff}, nil
}

func countOf(rule string) (int, bool) {
	for _, part := range strings.Split(rule, ";") {
		if k, v, ok := strings.Cut(part, "="); ok && strings.EqualFold(k, "COUNT") {
			n, err := strconv.Atoi(v)
			return n, err == nil
		}
	}
	return 0, false
}

func replaceCount(rule string, n int) string {
	parts := strings.Split(rule, ";")
	for i, part := range parts {
		if k, _, ok := strings.Cut(part, "="); ok && strings.EqualFold(k, "COUNT") {
			parts[i] = "COUNT=" + strconv.Itoa(n)
		}
	}
	return strings.Join(parts, ";")
}
