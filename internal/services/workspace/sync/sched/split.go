package sched

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/teambition/rrule-go"

	"github.com/bushixiucai/urmail/internal/domain/collab"
)

// SplitResult 是 thisandfuture 拆分的结果（§15.2.7）：截断旧系列 + 新建新 UID 系列。
// 不使用 RANGE=THISANDFUTURE（互操作性差）。
type SplitResult struct {
	Truncated collab.Event
	Created   collab.Event
	// DroppedOverrides / DroppedExceptions 是未能迁移到新系列、被清除的未来例外个数（在预览里提示）。
	DroppedOverrides  int
	DroppedExceptions int
}

type ruleParts struct {
	base       []string // 除 COUNT / UNTIL / EXDATE 之外的片段（保持原序）
	count      int
	until      string
	exceptions []string
}

func parseRuleParts(rule string) ruleParts {
	var p ruleParts
	for _, part := range strings.Split(rule, ";") {
		key, value, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		switch strings.ToUpper(key) {
		case "COUNT":
			p.count, _ = strconv.Atoi(value)
		case "UNTIL":
			p.until = value
		case "EXDATE":
			p.exceptions = append(p.exceptions, strings.Split(strings.ToUpper(value), ",")...)
		default:
			p.base = append(p.base, part)
		}
	}
	return p
}

func (p ruleParts) join(count int, until string, exceptions []string) string {
	parts := append([]string{}, p.base...)
	if count > 0 {
		parts = append(parts, "COUNT="+strconv.Itoa(count))
	} else if until != "" {
		parts = append(parts, "UNTIL="+until)
	}
	if len(exceptions) > 0 {
		parts = append(parts, "EXDATE="+strings.Join(exceptions, ","))
	}
	return strings.Join(parts, ";")
}

func sameBase(a, b ruleParts) bool { return strings.Join(a.base, ";") == strings.Join(b.base, ";") }

// occurrencesBefore 统计规则（不含 EXDATE 过滤，COUNT 计的是规则产生的全部实例）在 rid 之前产生的实例数。
func occurrencesBefore(master collab.Event, rid time.Time) (int, error) {
	parts := parseRuleParts(master.RRule)
	loc, err := time.LoadLocation(master.Timezone)
	if err != nil {
		loc = time.UTC
	}
	opts, err := rrule.StrToROptionInLocation(strings.Join(parts.base, ";"), loc)
	if err != nil {
		return 0, err
	}
	opts.Dtstart = master.StartsAt.In(loc)
	rule, err := rrule.NewRRule(*opts)
	if err != nil {
		return 0, err
	}
	next := rule.Iterator()
	n := 0
	for scanned := 0; scanned < 20000; scanned++ {
		t, ok := next()
		if !ok || !t.UTC().Before(rid) {
			return n, nil
		}
		n++
	}
	return 0, collab.ErrInvalidEvent
}

// SplitSeries 在 rid（含）处拆分重复系列。master 是当前存储的系列；edited 是用户对「此次及以后」的编辑结果
// （StartsAt / EndsAt 对应 rid 那一次实例）；newUID 是新系列的 UID。
func SplitSeries(master collab.Event, rid time.Time, edited collab.Event, newUID string) (SplitResult, error) {
	rid = rid.UTC()
	if master.RRule == "" || !rid.After(master.StartsAt.UTC()) {
		return SplitResult{}, collab.ErrInvalidEvent
	}
	hits, err := collab.ExpandInstances(master, rid, rid.Add(time.Second))
	if err != nil {
		return SplitResult{}, err
	}
	found := false
	for _, h := range hits {
		if h.Equal(rid) {
			found = true
		}
	}
	if !found {
		return SplitResult{}, collab.ErrInvalidEvent
	}
	parts := parseRuleParts(master.RRule)
	var res SplitResult

	// ① 截断旧系列：UNTIL = rid 前一刻；保留 < rid 的 EXDATE 与覆盖。
	until := rid.Add(-time.Second).UTC().Format("20060102T150405Z")
	var keepEx []string
	for _, ex := range parts.exceptions {
		t, perr := time.Parse("20060102T150405Z", ex)
		if perr == nil && t.Before(rid) {
			keepEx = append(keepEx, ex)
		} else {
			res.DroppedExceptions++
		}
	}
	trunc := master
	trunc.RRule = parts.join(0, until, keepEx)
	trunc.Overrides = nil
	for _, o := range master.Overrides {
		if o.RecurrenceID.Before(rid) {
			trunc.Overrides = append(trunc.Overrides, o)
		}
	}
	trunc.Sequence = master.Sequence + 1
	res.Truncated = trunc

	// ② 新建新系列。
	created := edited
	created.UID = newUID
	created.Sequence = 0
	created.Organizer = ""
	created.RecurrenceID = ""
	created.Overrides = nil
	created.AttendeeStatus = nil
	editedParts := parseRuleParts(created.RRule)
	sameRule := created.RRule != "" && sameBase(parts, editedParts)
	unchangedStart := edited.StartsAt.UTC().Equal(rid)
	if sameRule && unchangedStart {
		// 规则与起点都没变：COUNT 扣减已过去的实例，EXDATE / 覆盖按基准迁移。
		count := editedParts.count
		if parts.count > 0 && editedParts.count == parts.count {
			before, cerr := occurrencesBefore(master, rid)
			if cerr != nil {
				return SplitResult{}, cerr
			}
			count = parts.count - before
			if count < 1 {
				return SplitResult{}, collab.ErrInvalidEvent
			}
		}
		var carryEx []string
		for _, ex := range parts.exceptions {
			if t, perr := time.Parse("20060102T150405Z", ex); perr == nil && !t.Before(rid) {
				carryEx = append(carryEx, ex)
			}
		}
		created.RRule = editedParts.join(count, editedParts.until, carryEx)
		for _, o := range master.Overrides {
			if !o.RecurrenceID.Before(rid) {
				created.Overrides = append(created.Overrides, o)
			}
		}
	} else {
		for _, o := range master.Overrides {
			if !o.RecurrenceID.Before(rid) {
				res.DroppedOverrides++
			}
		}
		res.DroppedExceptions = 0
		for _, ex := range parts.exceptions {
			if t, perr := time.Parse("20060102T150405Z", ex); perr == nil && !t.Before(rid) {
				res.DroppedExceptions++
			}
		}
	}
	if len(created.Overrides) > MaxOverrides {
		return SplitResult{}, fmt.Errorf("%w: too many overrides", collab.ErrInvalidEvent)
	}
	var verr error
	if res.Truncated, verr = collab.NormalizeEvent(res.Truncated); verr != nil {
		return SplitResult{}, verr
	}
	if res.Created, verr = collab.NormalizeEvent(created); verr != nil {
		return SplitResult{}, verr
	}
	return res, nil
}
