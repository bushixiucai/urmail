package collections

import (
	"encoding/json"
	"math/big"
	"sort"
	"time"
)

// SlotMap 是 字段名 -> 槽位列（s_t1 ...）。它由 reconcile 在安装 / 升级时确定并存入 collection_defs.slot_map，
// 此后对同一字段保持稳定：存量记录的槽位值依赖这个映射。
type SlotMap map[string]string

// Clone 复制映射。
func (m SlotMap) Clone() SlotMap {
	out := make(SlotMap, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// AllocateSlots 为集合的被索引字段分配槽位。
//
// previous 是已存映射：仍被索引且类型未变的字段保留原槽位；不再被索引的字段释放槽位；
// 新字段取同类型最小的空闲槽位。对 text + 时间戳的两字段索引，优先把两个字段放在相同序号的槽位，
// 这样能命中迁移里固定的配对复合索引（s_t_i, s_ts_i）。
// 返回的 added 是本次新分配（或槽位发生变化）的字段，需要对存量记录回填后才可查询。
func AllocateSlots(c *Collection, previous SlotMap) (slots SlotMap, added []string, err error) {
	slots = SlotMap{}
	used := map[string]bool{}
	for _, f := range c.IndexedFields {
		col, ok := previous[f]
		if !ok {
			continue
		}
		st, ok := SlotTypeOf(col)
		want, _ := SlotTypeForNode(c.Schema.Root.Props[f])
		if ok && st == want && !used[col] {
			slots[f] = col
			used[col] = true
		}
	}
	free := func(t SlotType, prefer int) (string, bool) {
		if prefer > 0 && prefer <= slotCapacity[t] {
			if col := SlotColumn(t, prefer); !used[col] {
				return col, true
			}
		}
		for i := 1; i <= slotCapacity[t]; i++ {
			if col := SlotColumn(t, i); !used[col] {
				return col, true
			}
		}
		return "", false
	}
	take := func(f string, prefer int) error {
		st, _ := SlotTypeForNode(c.Schema.Root.Props[f])
		col, ok := free(st, prefer)
		if !ok {
			return NewError(CodeInvalidRequest, "collection %s: no free %s slot for field %q", c.Name, st, f)
		}
		slots[f] = col
		used[col] = true
		added = append(added, f)
		return nil
	}
	// 先处理 text + 时间戳 配对索引，使两个字段落在同序号槽位。
	for _, ix := range c.Indexes {
		if len(ix.Fields) != 2 {
			continue
		}
		a, b := ix.Fields[0], ix.Fields[1]
		ta, _ := SlotTypeForNode(c.Schema.Root.Props[a])
		tb, _ := SlotTypeForNode(c.Schema.Root.Props[b])
		var textF, tsF string
		switch {
		case ta == SlotText && tb == SlotTimestamp:
			textF, tsF = a, b
		case ta == SlotTimestamp && tb == SlotText:
			textF, tsF = b, a
		default:
			continue
		}
		_, haveText := slots[textF]
		_, haveTS := slots[tsF]
		switch {
		case haveText && haveTS:
		case haveText:
			if err = take(tsF, slotOrdinal(slots[textF])); err != nil {
				return nil, nil, err
			}
		case haveTS:
			if err = take(textF, slotOrdinal(slots[tsF])); err != nil {
				return nil, nil, err
			}
		default:
			// 两个都是新字段：取两类槽位的最小公共空闲序号。
			ord := 0
			for i := 1; i <= SlotsText && i <= SlotsTimestamp; i++ {
				if !used[SlotColumn(SlotText, i)] && !used[SlotColumn(SlotTimestamp, i)] {
					ord = i
					break
				}
			}
			if err = take(textF, ord); err != nil {
				return nil, nil, err
			}
			if err = take(tsF, slotOrdinal(slots[textF])); err != nil {
				return nil, nil, err
			}
		}
	}
	for _, f := range c.IndexedFields {
		if _, ok := slots[f]; ok {
			continue
		}
		if err = take(f, 0); err != nil {
			return nil, nil, err
		}
	}
	// 槽位发生变化的字段也要回填（前面保留的都没变，这里只需处理新增）。
	sort.Strings(added)
	return slots, added, nil
}

func slotOrdinal(column string) int {
	if column == "" {
		return 0
	}
	return int(column[len(column)-1] - '0')
}

// SlotValues 是 列名 -> 待写入的槽位值（nil 表示 NULL）。
// numeric 以十进制文本传递（由 SQL 侧 ::numeric 转换），timestamptz 为 time.Time。
type SlotValues map[string]any

// ExtractSlots 按槽位映射从已校验的记录对象提取槽位值；映射中的每一列都会出现（缺失字段为 nil），
// 以便更新时清除过期值。
func ExtractSlots(c *Collection, slots SlotMap, obj map[string]any) (SlotValues, error) {
	out := make(SlotValues, len(slots))
	for field, col := range slots {
		node := c.Schema.Root.Props[field]
		raw, present := obj[field]
		if !present || raw == nil || node == nil {
			out[col] = nil
			continue
		}
		v, err := slotValue(node, raw)
		if err != nil {
			return nil, err
		}
		out[col] = v
	}
	return out, nil
}

// ExtractSlotsFromData 解码 data 后提取槽位值（回填用）。
func ExtractSlotsFromData(c *Collection, slots SlotMap, data json.RawMessage) (SlotValues, error) {
	obj, err := c.Schema.ValidateRecordLenient(data)
	if err != nil {
		return nil, err
	}
	return ExtractSlots(c, slots, obj)
}

func slotValue(node *Node, raw any) (any, error) {
	st, ok := SlotTypeForNode(node)
	if !ok {
		return nil, NewError(CodeInvalidRequest, "field is not indexable")
	}
	switch st {
	case SlotText:
		s, ok := raw.(string)
		if !ok {
			return nil, NewError(CodeSchemaViolation, "indexed text field has an unexpected type")
		}
		return s, nil
	case SlotNumeric:
		n, ok := raw.(json.Number)
		if !ok {
			return nil, NewError(CodeSchemaViolation, "indexed numeric field has an unexpected type")
		}
		r, ok := new(big.Rat).SetString(n.String())
		if !ok {
			return nil, NewError(CodeSchemaViolation, "indexed numeric field has an unexpected value")
		}
		_ = r
		return n.String(), nil
	case SlotTimestamp:
		s, ok := raw.(string)
		if !ok {
			return nil, NewError(CodeSchemaViolation, "indexed time field has an unexpected type")
		}
		var t time.Time
		var err error
		if node.Format == FormatDate {
			t, err = ParseDate(s)
		} else {
			t, err = ParseDateTime(s)
		}
		if err != nil {
			return nil, NewError(CodeSchemaViolation, "indexed time field has an unexpected value")
		}
		return t.UTC(), nil
	case SlotBoolean:
		b, ok := raw.(bool)
		if !ok {
			return nil, NewError(CodeSchemaViolation, "indexed boolean field has an unexpected type")
		}
		return b, nil
	}
	return nil, NewError(CodeInvalidRequest, "field is not indexable")
}
