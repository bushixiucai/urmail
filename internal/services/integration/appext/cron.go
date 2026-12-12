package appext

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// 5 段 cron 表达式（分 时 日 月 周）的小型内部实现，避免引入额外依赖。
//
// 支持：`*`、`*/n`、`a`、`a-b`、`a-b/n`、`a/n`（等价 a-max/n）、逗号列表、月份与星期英文缩写（jan..dec、sun..sat）。
// 星期取值 0-7（0 与 7 都表示周日）。日与星期都被限定（均非 `*`）时按标准 cron 语义取「或」。
// 不支持 `@daily` 之类的别名、秒级字段与 `?` `L` `W` `#` 扩展：任务最小粒度是 1 分钟。

// ErrInvalidCron 表示 cron 表达式或时区非法。
var ErrInvalidCron = errors.New("appext: invalid cron expression")

// CronSchedule 是已解析的 cron 计划。零值不可用，请用 ParseCron。
type CronSchedule struct {
	minutes uint64 // bit 0..59
	hours   uint32 // bit 0..23
	days    uint32 // bit 1..31
	months  uint16 // bit 1..12
	weekday uint8  // bit 0..6（0=周日）
	// domStar / dowStar 记录日、星期字段是否为 `*`，用于标准 cron 的「或」语义。
	domStar, dowStar bool
	loc              *time.Location
	expr             string
}

var monthNames = map[string]int{
	"jan": 1, "feb": 2, "mar": 3, "apr": 4, "may": 5, "jun": 6,
	"jul": 7, "aug": 8, "sep": 9, "oct": 10, "nov": 11, "dec": 12,
}

var weekdayNames = map[string]int{"sun": 0, "mon": 1, "tue": 2, "wed": 3, "thu": 4, "fri": 5, "sat": 6}

// ParseCron 解析 5 段 cron 表达式；tz 为空表示 UTC，否则必须是 IANA 时区名。
func ParseCron(expr, tz string) (*CronSchedule, error) {
	expr = strings.TrimSpace(expr)
	if expr == "" || len(expr) > 128 {
		return nil, fmt.Errorf("%w: expression must be 1-128 characters", ErrInvalidCron)
	}
	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return nil, fmt.Errorf("%w: expected 5 fields (minute hour day month weekday), got %d", ErrInvalidCron, len(fields))
	}
	loc := time.UTC
	if tz = strings.TrimSpace(tz); tz != "" && !strings.EqualFold(tz, "UTC") {
		l, err := time.LoadLocation(tz)
		if err != nil {
			return nil, fmt.Errorf("%w: unknown time zone %q", ErrInvalidCron, tz)
		}
		loc = l
	}
	c := &CronSchedule{loc: loc, expr: strings.Join(fields, " ")}
	minutes, _, err := parseCronField(fields[0], 0, 59, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: minute: %w", ErrInvalidCron, err)
	}
	hours, _, err := parseCronField(fields[1], 0, 23, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: hour: %w", ErrInvalidCron, err)
	}
	days, domStar, err := parseCronField(fields[2], 1, 31, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: day: %w", ErrInvalidCron, err)
	}
	months, _, err := parseCronField(fields[3], 1, 12, monthNames)
	if err != nil {
		return nil, fmt.Errorf("%w: month: %w", ErrInvalidCron, err)
	}
	weekdays, dowStar, err := parseCronField(fields[4], 0, 7, weekdayNames)
	if err != nil {
		return nil, fmt.Errorf("%w: weekday: %w", ErrInvalidCron, err)
	}
	// 7 与 0 都是周日。
	if weekdays&(1<<7) != 0 {
		weekdays |= 1
	}
	c.minutes = minutes
	c.hours = uint32(hours & 0x00ffffff)
	c.days = uint32(days & 0xffffffff)
	c.months = uint16(months & 0x1fff)
	c.weekday = uint8(weekdays & 0x7f)
	c.domStar, c.dowStar = domStar, dowStar
	return c, nil
}

// parseCronField 返回字段的取值位集合，以及字段是否以 `*` 开头（通配）。
func parseCronField(field string, lo, hi int, names map[string]int) (uint64, bool, error) {
	var set uint64
	star := false
	for _, part := range strings.Split(field, ",") {
		if part == "" {
			return 0, false, errors.New("empty list element")
		}
		rangePart, stepPart, hasStep := strings.Cut(part, "/")
		step := 1
		if hasStep {
			n, err := strconv.Atoi(stepPart)
			if err != nil || n < 1 {
				return 0, false, fmt.Errorf("invalid step %q", stepPart)
			}
			step = n
		}
		var from, to int
		switch {
		case rangePart == "*":
			from, to = lo, hi
			// 与 Vixie cron 一致：字段以 `*` 开头（含 */n）即视为通配，用于日 / 星期的「或」语义。
			star = star || strings.HasPrefix(field, "*")
		case strings.Contains(rangePart, "-"):
			a, b, _ := strings.Cut(rangePart, "-")
			var err error
			if from, err = parseCronValue(a, lo, hi, names); err != nil {
				return 0, false, err
			}
			if to, err = parseCronValue(b, lo, hi, names); err != nil {
				return 0, false, err
			}
			if from > to {
				return 0, false, fmt.Errorf("range %q is reversed", rangePart)
			}
		default:
			v, err := parseCronValue(rangePart, lo, hi, names)
			if err != nil {
				return 0, false, err
			}
			from, to = v, v
			if hasStep {
				to = hi
			}
		}
		for v := from; v <= to; v += step {
			set |= 1 << uint(v)
		}
	}
	if set == 0 {
		return 0, false, errors.New("field selects no values")
	}
	return set, star, nil
}

func parseCronValue(s string, lo, hi int, names map[string]int) (int, error) {
	if names != nil {
		if v, ok := names[strings.ToLower(s)]; ok {
			return v, nil
		}
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("invalid value %q", s)
	}
	if v < lo || v > hi {
		return 0, fmt.Errorf("value %d out of range [%d, %d]", v, lo, hi)
	}
	return v, nil
}

// String 返回规范化的表达式。
func (c *CronSchedule) String() string { return c.expr }

// Location 返回计划使用的时区。
func (c *CronSchedule) Location() *time.Location { return c.loc }

// dayMatches 按标准 cron 语义判断某一天是否匹配（日与星期都被限定时取「或」）。
func (c *CronSchedule) dayMatches(t time.Time) bool {
	domOK := c.days&(1<<uint(t.Day())) != 0
	dowOK := c.weekday&(1<<uint(t.Weekday())) != 0
	switch {
	case c.domStar && c.dowStar:
		return true
	case c.domStar:
		return dowOK
	case c.dowStar:
		return domOK
	default:
		return domOK || dowOK
	}
}

// Next 返回严格晚于 after 的下一个触发时刻（计划时区内的整分钟，返回值带 UTC）。
// 搜索窗口为 5 年；窗口内没有触发点（例如 2 月 31 日）返回 ok=false。
func (c *CronSchedule) Next(after time.Time) (time.Time, bool) {
	t := after.In(c.loc).Truncate(time.Minute).Add(time.Minute)
	limit := t.AddDate(5, 0, 0)
	for t.Before(limit) {
		if c.months&(1<<uint(t.Month())) == 0 {
			t = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, c.loc)
			continue
		}
		if !c.dayMatches(t) {
			t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, c.loc)
			continue
		}
		if c.hours&(1<<uint(t.Hour())) == 0 {
			t = time.Date(t.Year(), t.Month(), t.Day(), t.Hour()+1, 0, 0, 0, c.loc)
			continue
		}
		if c.minutes&(1<<uint(t.Minute())) == 0 {
			t = t.Add(time.Minute)
			continue
		}
		return t.UTC(), true
	}
	return time.Time{}, false
}
