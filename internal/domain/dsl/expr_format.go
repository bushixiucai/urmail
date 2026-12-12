package dsl

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// 日期与数字格式化：为保证 Go 与 TypeScript 逐字一致，不依赖各自标准库的格式化，
// 而是对十进制文本与「自 1970-01-01 的天数」做同一套整数运算。

// ---- format_number(n, decimals?, group?) ----

const maxFormatDecimals = 6

func fnFormatNumber(_ *evaluator, n *exprNode, a []any) (any, *ExprError) {
	if a[0] == nil {
		return "", nil
	}
	x, err := numberArg(n, "format_number", a[0])
	if err != nil {
		return nil, err
	}
	decimals := 0
	if len(a) > 1 && a[1] != nil {
		d, err := numberArg(n, "format_number decimals", a[1])
		if err != nil {
			return nil, err
		}
		if d != math.Trunc(d) || d < 0 || d > maxFormatDecimals {
			return nil, exprErr(ErrExprRange, n.pos, "decimals must be an integer in 0..%d", maxFormatDecimals)
		}
		decimals = int(d)
	}
	group := true
	if len(a) > 2 && a[2] != nil {
		g, ok := a[2].(bool)
		if !ok {
			return nil, typeErr(n, "format_number group expects a boolean, got %s", typeName(a[2]))
		}
		group = g
	}
	if math.Abs(x) >= maxSafeNumber {
		return nil, exprErr(ErrExprRange, n.pos, "format_number input is out of range")
	}
	return formatNumber(x, decimals, group), nil
}

// formatNumber 对最短十进制表示做「远离零的四舍五入」；绝对值小于 1e-6 的数按 0 处理。
func formatNumber(x float64, decimals int, group bool) string {
	neg := x < 0
	ax := math.Abs(x)
	var digits string
	if ax < 1e-6 {
		digits = "0"
	} else {
		digits = strconvShortest(ax)
	}
	intPart, frac := digits, ""
	if i := strings.IndexByte(digits, '.'); i >= 0 {
		intPart, frac = digits[:i], digits[i+1:]
	}
	roundUp := false
	if len(frac) > decimals {
		roundUp = frac[decimals] >= '5'
		frac = frac[:decimals]
	}
	for len(frac) < decimals {
		frac += "0"
	}
	whole := intPart + frac
	if roundUp {
		whole = incDecimal(whole)
	}
	intLen := len(whole) - decimals
	intPart, frac = whole[:intLen], whole[intLen:]
	intPart = strings.TrimLeft(intPart, "0")
	if intPart == "" {
		intPart = "0"
	}
	if group {
		intPart = groupThousands(intPart)
	}
	out := intPart
	if decimals > 0 {
		out += "." + frac
	}
	if neg && strings.Trim(out, "0.,") != "" {
		out = "-" + out
	}
	return out
}

func strconvShortest(ax float64) string { return strconv.FormatFloat(ax, 'f', -1, 64) }

// incDecimal 对十进制数字串加 1。
func incDecimal(s string) string {
	b := []byte(s)
	for i := len(b) - 1; i >= 0; i-- {
		if b[i] == '9' {
			b[i] = '0'
			continue
		}
		b[i]++
		return string(b)
	}
	return "1" + string(b)
}

func groupThousands(s string) string {
	if len(s) <= 3 {
		return s
	}
	var sb strings.Builder
	pre := len(s) % 3
	if pre > 0 {
		sb.WriteString(s[:pre])
	}
	for i := pre; i < len(s); i += 3 {
		if sb.Len() > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(s[i : i+3])
	}
	return sb.String()
}

// ---- format_date(v, layout?, tz?) ----

const (
	msPerDay     int64 = 86_400_000
	minEpochMs   int64 = -62_135_596_800_000 // 0001-01-01T00:00:00Z
	maxEpochMs   int64 = 253_402_300_799_999 // 9999-12-31T23:59:59.999Z
	maxTZMinutes       = 14 * 60
)

func fnFormatDate(_ *evaluator, n *exprNode, a []any) (any, *ExprError) {
	if a[0] == nil {
		return "", nil
	}
	ms, err := toEpochMs(n, a[0])
	if err != nil {
		return nil, err
	}
	layout := "date"
	if len(a) > 1 && a[1] != nil {
		s, ok := a[1].(string)
		if !ok {
			return nil, typeErr(n, "format_date layout expects a string, got %s", typeName(a[1]))
		}
		layout = s
	}
	tz := 0
	if len(a) > 2 && a[2] != nil {
		s, ok := a[2].(string)
		if !ok {
			return nil, typeErr(n, "format_date tz expects a string, got %s", typeName(a[2]))
		}
		off, perr := parseTZ(s)
		if perr {
			return nil, exprErr(ErrExprInvalidDate, n.pos, "tz must be UTC, Z or ±HH:MM within ±14:00")
		}
		tz = off
	}
	if layout == "iso" {
		tz = 0
	}
	local := ms + int64(tz)*60_000
	if local < minEpochMs || local > maxEpochMs {
		return nil, exprErr(ErrExprInvalidDate, n.pos, "date is out of range")
	}
	days := floorDiv(local, msPerDay)
	rem := local - days*msPerDay
	y, mo, d := civilFromDays(days)
	hh := rem / 3_600_000
	mm := (rem % 3_600_000) / 60_000
	ss := (rem % 60_000) / 1000
	frac := rem % 1000
	switch layout {
	case "date":
		return fmt.Sprintf("%04d-%02d-%02d", y, mo, d), nil
	case "datetime":
		return fmt.Sprintf("%04d-%02d-%02d %02d:%02d", y, mo, d, hh, mm), nil
	case "time":
		return fmt.Sprintf("%02d:%02d", hh, mm), nil
	case "iso":
		return fmt.Sprintf("%04d-%02d-%02dT%02d:%02d:%02d.%03dZ", y, mo, d, hh, mm, ss, frac), nil
	}
	return nil, exprErr(ErrExprInvalidDate, n.pos, "layout must be one of date, datetime, time, iso")
}

func floorDiv(a, b int64) int64 {
	q := a / b
	if (a%b != 0) && ((a < 0) != (b < 0)) {
		q--
	}
	return q
}

// daysFromCivil / civilFromDays 是 Howard Hinnant 的公历日算法（与 TS 侧同式）。
func daysFromCivil(y, m, d int64) int64 {
	if m <= 2 {
		y--
	}
	era := floorDiv(y, 400)
	yoe := y - era*400
	mp := (m + 9) % 12
	doy := (153*mp+2)/5 + d - 1
	doe := yoe*365 + yoe/4 - yoe/100 + doy
	return era*146097 + doe - 719468
}

func civilFromDays(z int64) (y, m, d int64) {
	z += 719468
	era := floorDiv(z, 146097)
	doe := z - era*146097
	yoe := (doe - doe/1460 + doe/36524 - doe/146096) / 365
	y = yoe + era*400
	doy := doe - (365*yoe + yoe/4 - yoe/100)
	mp := (5*doy + 2) / 153
	d = doy - (153*mp+2)/5 + 1
	if mp < 10 {
		m = mp + 3
	} else {
		m = mp - 9
	}
	if m <= 2 {
		y++
	}
	return
}

func daysInMonth(y, m int64) int64 {
	switch m {
	case 1, 3, 5, 7, 8, 10, 12:
		return 31
	case 4, 6, 9, 11:
		return 30
	}
	if (y%4 == 0 && y%100 != 0) || y%400 == 0 {
		return 29
	}
	return 28
}

// parseTZ 解析 "UTC" / "Z" / "+08:00" / "-05:30"；返回偏移分钟与是否出错。
func parseTZ(s string) (int, bool) {
	if s == "UTC" || s == "Z" {
		return 0, false
	}
	if len(s) != 6 || (s[0] != '+' && s[0] != '-') || s[3] != ':' {
		return 0, true
	}
	h, ok1 := digits2(s[1:3])
	m, ok2 := digits2(s[4:6])
	if !ok1 || !ok2 || m > 59 {
		return 0, true
	}
	off := h*60 + m
	if off > maxTZMinutes {
		return 0, true
	}
	if s[0] == '-' {
		off = -off
	}
	return off, false
}

func digits2(s string) (int, bool) {
	if len(s) != 2 || s[0] < '0' || s[0] > '9' || s[1] < '0' || s[1] > '9' {
		return 0, false
	}
	return int(s[0]-'0')*10 + int(s[1]-'0'), true
}

func toEpochMs(n *exprNode, v any) (int64, *ExprError) {
	switch x := v.(type) {
	case float64:
		if x != math.Trunc(x) || x < float64(minEpochMs) || x > float64(maxEpochMs) {
			return 0, exprErr(ErrExprInvalidDate, n.pos, "epoch milliseconds out of range")
		}
		return int64(x), nil
	case string:
		ms, ok := parseDateString(x)
		if !ok {
			return 0, exprErr(ErrExprInvalidDate, n.pos, "unrecognized date %q (use YYYY-MM-DD or RFC 3339)", truncateForMsg(x))
		}
		return ms, nil
	}
	return 0, typeErr(n, "format_date expects a date string or epoch milliseconds, got %s", typeName(v))
}

func truncateForMsg(s string) string {
	if len(s) > 40 {
		return s[:40] + "…"
	}
	return s
}

func atoiFixed(s string) (int64, bool) {
	if s == "" {
		return 0, false
	}
	var v int64
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
		v = v*10 + int64(s[i]-'0')
	}
	return v, true
}

// parseDateString 接受 YYYY-MM-DD 与 YYYY-MM-DDTHH:MM[:SS[.fff…]][Z|±HH:MM]（无时区按 UTC）。
func parseDateString(s string) (int64, bool) {
	if len(s) < 10 || len(s) > 40 {
		return 0, false
	}
	if s[4] != '-' || s[7] != '-' {
		return 0, false
	}
	y, ok1 := atoiFixed(s[0:4])
	mo, ok2 := atoiFixed(s[5:7])
	d, ok3 := atoiFixed(s[8:10])
	if !ok1 || !ok2 || !ok3 || y < 1 || mo < 1 || mo > 12 || d < 1 || d > daysInMonth(y, mo) {
		return 0, false
	}
	ms := daysFromCivil(y, mo, d) * msPerDay
	rest := s[10:]
	if rest == "" {
		return ms, true
	}
	if rest[0] != 'T' || len(rest) < 6 || rest[3] != ':' {
		return 0, false
	}
	hh, ok1 := atoiFixed(rest[1:3])
	mm, ok2 := atoiFixed(rest[4:6])
	if !ok1 || !ok2 || hh > 23 || mm > 59 {
		return 0, false
	}
	rest = rest[6:]
	var ss, frac int64
	if len(rest) > 0 && rest[0] == ':' {
		if len(rest) < 3 {
			return 0, false
		}
		var ok bool
		ss, ok = atoiFixed(rest[1:3])
		if !ok || ss > 59 {
			return 0, false
		}
		rest = rest[3:]
		if len(rest) > 0 && rest[0] == '.' {
			j := 1
			for j < len(rest) && rest[j] >= '0' && rest[j] <= '9' {
				j++
			}
			if j == 1 || j > 10 {
				return 0, false
			}
			f := rest[1:j]
			for len(f) < 3 {
				f += "0"
			}
			frac, _ = atoiFixed(f[:3])
			rest = rest[j:]
		}
	}
	off := 0
	if rest != "" {
		o, bad := parseTZ(rest)
		if bad {
			return 0, false
		}
		off = o
	}
	ms += hh*3_600_000 + mm*60_000 + ss*1000 + frac - int64(off)*60_000
	if ms < minEpochMs || ms > maxEpochMs {
		return 0, false
	}
	return ms, true
}
