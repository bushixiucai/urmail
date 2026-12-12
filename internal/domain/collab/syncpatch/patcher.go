package syncpatch

import (
	"crypto/sha256"
	"strings"

	"github.com/bushixiucai/urmail/internal/domain/collab"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

type icalPatcher struct{ salt []byte }

// NewICalPatcher 返回日历（iCalendar）补丁器。salt 用于 ParseScheduleStatus 的地址哈希
// （sha256(盐 || 小写地址)），必须与调度闸 / 账本使用的租户盐一致（见 sched.TenantSalt）。
//
// 通讯录（vCard）补丁归 T7：本实现对 Kind=contacts 的 Classify 恒返回 personal，
// Patch / New / Split 返回 ErrUnpatchable（引擎据此把写回挂起，而不是写坏数据）。
func NewICalPatcher(salt []byte) synctypes.Patcher {
	return &icalPatcher{salt: append([]byte(nil), salt...)}
}

var _ synctypes.Patcher = (*icalPatcher)(nil)

// New 是引擎使用的单一入口（附录 C·T7）：日历走 iCalendar 补丁器（NewICalPatcher），通讯录走 vCard 补丁器
// （NewVCardPatcher），按 Kind 分派；Split / ParseScheduleStatus 只属于日历。salt 的含义同 NewICalPatcher。
func New(salt []byte) synctypes.Patcher {
	return composite{ical: NewICalPatcher(salt), vcard: NewVCardPatcher()}
}

type composite struct{ ical, vcard synctypes.Patcher }

var _ synctypes.Patcher = composite{}

func (c composite) pick(kind synctypes.Kind) synctypes.Patcher {
	if kind == synctypes.KindContacts {
		return c.vcard
	}
	return c.ical
}

func (c composite) Classify(kind synctypes.Kind, raw []byte, self []string) (synctypes.Classification, error) {
	return c.pick(kind).Classify(kind, raw, self)
}

func (c composite) Patch(in synctypes.PatchInput) (synctypes.PatchOutput, error) {
	return c.pick(in.Kind).Patch(in)
}

func (c composite) New(in synctypes.NewInput) (synctypes.PatchOutput, error) {
	return c.pick(in.Kind).New(in)
}

func (c composite) Split(in synctypes.SplitInput) (synctypes.SplitOutput, error) {
	return c.ical.Split(in)
}

func (c composite) ParseScheduleStatus(raw []byte) map[[32]byte]string {
	return c.ical.ParseScheduleStatus(raw)
}

// Classify 按原文分类（日历）；通讯录恒 personal。
func (p *icalPatcher) Classify(kind synctypes.Kind, raw []byte, self []string) (synctypes.Classification, error) {
	switch kind {
	case synctypes.KindContacts:
		return synctypes.Classification{Class: "personal"}, nil
	case synctypes.KindCalendar:
	default:
		return synctypes.Classification{}, errUnpatchable("kind")
	}
	d, err := parseDoc(raw)
	if err != nil {
		return synctypes.Classification{}, err
	}
	if len(d.events()) == 0 {
		return synctypes.Classification{}, errBadICS
	}
	return classifyDoc(d, self), nil
}

// parseBase 用 collab 解析基线原文：补丁以「collab 看到的模型」为准。
func parseBase(raw []byte) (collab.Event, error) {
	events, err := collab.ParseCalendar(string(raw))
	if err != nil || len(events) != 1 {
		return collab.Event{}, errUnpatchable("base-unparseable")
	}
	return events[0], nil
}

// Patch 对基线原文做属性级补丁；无法无损补丁返回 ErrUnpatchable。
func (p *icalPatcher) Patch(in synctypes.PatchInput) (synctypes.PatchOutput, error) {
	if in.Kind != synctypes.KindCalendar {
		return synctypes.PatchOutput{}, errUnpatchable("kind")
	}
	if in.LocalEvent == nil {
		return synctypes.PatchOutput{}, errUnpatchable("no-local-event")
	}
	d, err := parseDoc(in.BaseRaw)
	if err != nil {
		return synctypes.PatchOutput{}, errUnpatchable("malformed")
	}
	an := analyze(d)
	if an.why != "" {
		return synctypes.PatchOutput{}, errUnpatchable(an.why)
	}
	base, err := parseBase(in.BaseRaw)
	if err != nil {
		return synctypes.PatchOutput{}, err
	}
	local, err := collab.NormalizeEvent(*in.LocalEvent)
	if err != nil {
		return synctypes.PatchOutput{}, errUnpatchable("local-invalid")
	}
	return patchDoc(d, an, base, local, in.Class, in.Self, in.Now, patchOpts{})
}

// ParseScheduleStatus 提取读回原文里各参会人的 SCHEDULE-STATUS（地址哈希 → 原样码）。
func (p *icalPatcher) ParseScheduleStatus(raw []byte) map[[32]byte]string {
	return ScheduleStatusByHash(raw, p.salt)
}

// HashAddress 是 sha256(盐 || 小写地址)，与 sched.HashAddress / davfixture.AddressHash 同一定义。
func HashAddress(salt []byte, addr string) [32]byte {
	h := sha256.New()
	h.Write(salt)
	h.Write([]byte(normAddr(addr)))
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

// ScheduleStatusByHash 解析 ICS 里每位参会人的 SCHEDULE-STATUS（RFC 6638），键为 HashAddress(salt, 地址)。
// 同一地址在多个组件里出现时取先出现的非空值（主事件优先）。无法解析的原文返回空 map。
func ScheduleStatusByHash(raw []byte, salt []byte) map[[32]byte]string {
	out := map[[32]byte]string{}
	d, err := parseDoc(raw)
	if err != nil {
		return out
	}
	for _, ev := range d.events() {
		for _, i := range d.propsNamed(ev, "ATTENDEE") {
			l := d.lines[i]
			p, ok := paramGet(splitParams(l.params), "SCHEDULE-STATUS")
			if !ok {
				continue
			}
			code := strings.TrimSpace(p.unquoted())
			if !validStatusCode(code) {
				continue
			}
			addr := normAddr(l.value)
			if addr == "" {
				continue
			}
			h := HashAddress(salt, addr)
			if _, dup := out[h]; !dup {
				out[h] = code
			}
		}
	}
	return out
}

// validStatusCode 只接受 RFC 5545 REQUEST-STATUS 风格的码："1.1" / "2.0" / "3.7" / "5.1"（可逗号分隔多个）。
func validStatusCode(s string) bool {
	if s == "" || len(s) > 32 {
		return false
	}
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if len(part) < 3 || part[0] < '1' || part[0] > '5' {
			return false
		}
		dots := 0
		for i := 1; i < len(part); i++ {
			switch c := part[i]; {
			case c == '.':
				dots++
			case c >= '0' && c <= '9':
			default:
				return false
			}
		}
		if dots == 0 || part[1] != '.' || part[len(part)-1] == '.' {
			return false
		}
	}
	return true
}
