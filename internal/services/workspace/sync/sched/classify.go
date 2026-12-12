package sched

import (
	"sort"

	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

// RowFacts 是本地事件行的分类投影（organizer / attendees 的地址、覆盖例外个数）。
type RowFacts struct {
	Organizer string
	Attendees []string
	Overrides int
}

// Participants 返回 (去重的参会人 ∪ {组织者}) − self，已小写、无 mailto:、按字典序。
func Participants(f RowFacts, self []string) []string {
	me := map[string]bool{}
	for _, a := range self {
		if n := normAddr(a); n != "" {
			me[n] = true
		}
	}
	set := map[string]bool{}
	if o := normAddr(f.Organizer); o != "" && !me[o] {
		set[o] = true
	}
	for _, a := range f.Attendees {
		if n := normAddr(a); n != "" && !me[n] {
			set[n] = true
		}
	}
	out := make([]string, 0, len(set))
	for a := range set {
		out = append(out, a)
	}
	sort.Strings(out)
	return out
}

func selfAttends(f RowFacts, self []string) bool {
	me := map[string]bool{}
	for _, a := range self {
		me[normAddr(a)] = true
	}
	for _, a := range f.Attendees {
		if me[normAddr(a)] {
			return true
		}
	}
	return false
}

// ClassifyRow 是 §4.10 ① 的行分类（与 SQL workspace.sync_event_class 逐向量一致）。
//
//	foreign  := 有他人 ∧ organizer≠'' ∧ organizer∉self ∧ self∩attendees=∅
//	attendee := organizer≠'' ∧ organizer∉self ∧ self∩attendees≠∅
//	organizer:= (organizer∈self ∨ organizer='') ∧ 有他人
//	personal := 其余
//
// 锁因只含行可推导的子集（TOO_MANY_ATTENDEES > TOO_MANY_OVERRIDES > FOREIGN）。
func ClassifyRow(f RowFacts, self []string) synctypes.Classification {
	others := Participants(f, self)
	org := normAddr(f.Organizer)
	me := map[string]bool{}
	for _, a := range self {
		me[normAddr(a)] = true
	}
	orgOther := org != "" && !me[org]
	attends := selfAttends(f, self)
	hasOthers := len(others) > 0

	cls := ClassPersonal
	switch {
	case hasOthers && orgOther && !attends:
		cls = ClassForeign
	case orgOther && attends:
		cls = ClassAttendee
	case !orgOther && hasOthers:
		cls = ClassOrganizer
	}
	lock := ""
	switch {
	case len(others) > MaxOthers:
		lock = LockTooManyAttendees
	case f.Overrides > MaxOverrides:
		lock = LockTooManyOverrides
	case cls == ClassForeign:
		lock = LockForeign
	}
	return synctypes.Classification{Class: cls, LockReason: lock, OthersCount: len(others)}
}

// lockRank 把锁因映射到优先级（越小越优先）；未知锁因排在 FOREIGN 之后。
func lockRank(l string) int {
	switch l {
	case "":
		return 99
	case LockDelegated:
		return 0
	case LockResourceAttendee:
		return 1
	case LockTooManyAttendees:
		return 2
	case LockTooManyOverrides:
		return 3
	case LockForeign:
		return 4
	}
	return 5
}

// firstLock 按 lock_precedence 取第一个非空锁因。
func firstLock(locks ...string) string {
	best := ""
	for _, l := range locks {
		if l == "" {
			continue
		}
		if best == "" || lockRank(l) < lockRank(best) {
			best = l
		}
	}
	return best
}
