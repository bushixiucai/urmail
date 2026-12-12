package contracts

import (
	"errors"
	"fmt"
	"strings"
)

// RangeExcludesBelow 报告 constraint 是否不会匹配任何低于 min 的核心版本，
// 即 constraint 的下限不低于 min。用于「含新字段的清单必须声明 urmail_version 下限」。
//
// 通过解析后的 OR / AND 比较器区间精确判定：任一 OR 分支与 [0.0.0, min) 的交集
// 若存在满足条件的合法发布版本，即返回 false。
func RangeExcludesBelow(constraint, minVersion string) (bool, error) {
	floor, err := ParseSemVer(minVersion)
	if err != nil {
		return false, fmt.Errorf("invalid floor %q: %w", minVersion, err)
	}
	orGroups, err := parseRange(constraint)
	if err != nil {
		return false, err
	}
	if floor.Major == 0 && floor.Minor == 0 && floor.Patch == 0 && floor.Pre == "" {
		return true, nil
	}
	for _, andGroup := range orGroups {
		if andGroupMatchesBelow(andGroup, floor) {
			return false, nil
		}
	}
	return true, nil
}

// andGroupMatchesBelow reports whether there exists at least one valid release
// SemVer v < floor that satisfies every comparator in group.
func andGroupMatchesBelow(group []comparator, floor SemVer) bool {
	lo := SemVer{Major: 0, Minor: 0, Patch: 0}
	loInc := true
	hi := floor
	hiInc := false

	tightenLo := func(v SemVer, inc bool) {
		cmp := CompareSemVer(v, lo)
		if cmp > 0 || (cmp == 0 && !inc) {
			lo, loInc = v, inc
		}
	}
	tightenHi := func(v SemVer, inc bool) {
		cmp := CompareSemVer(v, hi)
		if cmp < 0 || (cmp == 0 && !inc) {
			hi, hiInc = v, inc
		}
	}

	for _, c := range group {
		switch c.op {
		case opAny:
			// no constraint
		case opEq:
			tightenLo(c.ver, true)
			tightenHi(c.ver, true)
		case opGE:
			tightenLo(c.ver, true)
		case opGT:
			tightenLo(c.ver, false)
		case opLE:
			tightenHi(c.ver, true)
		case opLT:
			tightenHi(c.ver, false)
		}
	}

	// Compute the smallest release SemVer >= lo (or > lo when !loInc).
	candidate := lo
	if candidate.Pre != "" {
		// Any prerelease of X.Y.Z is strictly less than release X.Y.Z; if the
		// exact prerelease itself is allowed (loInc), check it directly first.
		if loInc {
			cmp := CompareSemVer(candidate, hi)
			if cmp < 0 || (cmp == 0 && hiInc) {
				return true
			}
		}
		candidate = SemVer{Major: lo.Major, Minor: lo.Minor, Patch: lo.Patch}
	} else if !loInc {
		candidate = SemVer{Major: lo.Major, Minor: lo.Minor, Patch: lo.Patch + 1}
	}

	cmp := CompareSemVer(candidate, hi)
	return cmp < 0 || (cmp == 0 && hiInc)
}

// ErrNewFieldsFloor 表示清单使用了 M0 新增字段却没有声明足够高的 urmail_version 下限。
var ErrNewFieldsFloor = errors.New("contracts: manifest uses fields newer than its urmail_version floor")

// ValidateNewFieldsFloor 校验使用了新字段（usedFields 非空）的清单声明了不低于
// NewFieldsMinCoreVersion 的 compatibility.urmail_version 下限。
// 没有使用新字段（usedFields 为空）时恒通过，旧清单零影响。
func ValidateNewFieldsFloor(urmailVersionRange string, usedFields []string) error {
	if len(usedFields) == 0 {
		return nil
	}
	list := strings.Join(usedFields, ", ")
	if strings.TrimSpace(urmailVersionRange) == "" {
		return fmt.Errorf("%w: %s require compatibility.urmail_version \">=%s\" or higher", ErrNewFieldsFloor, list, NewFieldsMinCoreVersion)
	}
	ok, err := RangeExcludesBelow(urmailVersionRange, NewFieldsMinCoreVersion)
	if err != nil {
		return fmt.Errorf("compatibility.urmail_version %q: %w", urmailVersionRange, err)
	}
	if !ok {
		return fmt.Errorf("%w: %s require compatibility.urmail_version to exclude cores older than %s (got %q)",
			ErrNewFieldsFloor, list, NewFieldsMinCoreVersion, urmailVersionRange)
	}
	return nil
}

// ErrDeclarativeFloor 表示声明式应用没有声明足够高的 urmail_version 下限。
var ErrDeclarativeFloor = errors.New("contracts: declarative app must declare a urmail_version floor of at least " + DeclarativeMinCoreVersion)

// ValidateDeclarativeFloor 校验纯声明式应用（runtime:"declarative"）声明了不低于
// DeclarativeMinCoreVersion 的 compatibility.urmail_version 下限。它严于 ValidateNewFieldsFloor：
// 声明式应用即使只用了旧字段，也只能由 2.7.0 及以上的核心运行。
func ValidateDeclarativeFloor(urmailVersionRange string) error {
	if strings.TrimSpace(urmailVersionRange) == "" {
		return fmt.Errorf("%w: compatibility.urmail_version \">=%s\" or higher is required", ErrDeclarativeFloor, DeclarativeMinCoreVersion)
	}
	ok, err := RangeExcludesBelow(urmailVersionRange, DeclarativeMinCoreVersion)
	if err != nil {
		return fmt.Errorf("compatibility.urmail_version %q: %w", urmailVersionRange, err)
	}
	if !ok {
		return fmt.Errorf("%w: got %q", ErrDeclarativeFloor, urmailVersionRange)
	}
	return nil
}
