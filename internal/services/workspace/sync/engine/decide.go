package engine

import "time"

// 本文件是引擎里全部「判定」的纯函数：LWW 与时钟钳制（§7.2）、删除与编辑的歧义规则（§7.3）、
// 拉取阶段分类矩阵（§7.1）。没有 I/O、没有时钟读取，便于表驱动与属性测试。

// ClockEpsilon 是 LWW 的容差 ε：吸收两侧时钟 / 去抖误差（§7.2）。
const ClockEpsilon = 5 * time.Second

// ClockAnomalyWindow 是时钟异常阈值：远端自称时间与观测时间之差超过它即计入「时钟异常」。
const ClockAnomalyWindow = 24 * time.Hour

// ClampRemoteTime 返回 t_remote = clamp(claimed, [base, observed])。
//
//   - claimed 为空（无自称值，含删除事件）→ observed；
//   - claimed 晚于 observed → observed（远端无法把时间推到未来去永久压过后续本地编辑）；
//   - claimed 早于 base（零值 base = 无下界）→ base；
//   - anomaly 表示自称值与观测时间之差超过 24 小时（过去或未来），用于指标 / CLOCK_ANOMALY 降级。
func ClampRemoteTime(claimed *time.Time, base, observed time.Time) (t time.Time, anomaly bool) {
	if claimed == nil || claimed.IsZero() {
		return observed, false
	}
	c := *claimed
	diff := c.Sub(observed)
	if diff < 0 {
		diff = -diff
	}
	anomaly = diff > ClockAnomalyWindow
	if c.After(observed) {
		c = observed
	}
	if !base.IsZero() && c.Before(base) {
		c = base
	}
	if c.After(observed) { // base 本身晚于 observed（极端时钟回拨）时仍不越过观测时间
		c = observed
	}
	return c, anomaly
}

// SanitizeLocalTime 处理 PG 时钟回拨 / 跳变痕迹：本地条目时间晚于当前时间 60 秒以上，视为不可信，
// 按观测时间重置（§7.2 防护 3）。
func SanitizeLocalTime(tLocal, now, observed time.Time) time.Time {
	if tLocal.After(now.Add(time.Minute)) {
		return observed
	}
	return tLocal
}

// Winner 是冲突胜负。
type Winner string

// 胜负取值。
const (
	WinnerLocal  Winner = "local"
	WinnerRemote Winner = "remote"
)

// Resolution 是一次冲突的解决结果。
type Resolution struct {
	Winner Winner
	// Near 为真表示两侧时间差在 ε 内（平局取本地，败方照样保留并提示 near_simultaneous）。
	Near bool
}

// ResolveConflict 按链路冲突策略解决「本地变 + 远端变」。remote_wins / local_wins 绕过时钟。
func ResolveConflict(policy string, tLocal, tRemote time.Time) Resolution {
	switch policy {
	case "remote_wins":
		return Resolution{Winner: WinnerRemote}
	case "local_wins":
		return Resolution{Winner: WinnerLocal}
	}
	switch {
	case tLocal.After(tRemote.Add(ClockEpsilon)):
		return Resolution{Winner: WinnerLocal}
	case tRemote.After(tLocal.Add(ClockEpsilon)):
		return Resolution{Winner: WinnerRemote}
	default:
		return Resolution{Winner: WinnerLocal, Near: true}
	}
}

// EditWinsOverDelete 判断「本地已删 vs 远端编辑」（§7.3）：返回 true = 编辑胜（撤销本地删除）。
// 不确定（|Δ| ≤ ε）一律保编辑。
func EditWinsOverDelete(policy string, tLocalDelete, tRemoteEdit time.Time) bool {
	switch policy {
	case "remote_wins":
		return true
	case "local_wins":
		return false
	}
	return !tLocalDelete.After(tRemoteEdit.Add(ClockEpsilon))
}

// ActionKind 是拉取分类矩阵的动作。
type ActionKind string

// 动作取值。
const (
	// ActNone：无需任何动作。
	ActNone ActionKind = "none"
	// ActBaselineOnly：只更新基线（etag / raw / 摘要 / base_version），不写本地行（回环抑制，§8）。
	ActBaselineOnly ActionKind = "baseline_only"
	// ActCreateLocal：无映射的远端新增 → 新建本地行。
	ActCreateLocal ActionKind = "create_local"
	// ActApplyRemote：把远端内容写入本地行并更新基线。
	ActApplyRemote ActionKind = "apply_remote"
	// ActKeepLocal：留给推送阶段（本地版本胜出 / 本地独自变化）；同时刷新远端基线 etag 以便 If-Match 命中。
	ActKeepLocal ActionKind = "keep_local"
	// ActDeleteLocal：远端已删 → 本地软删除（trashed_by='source'），映射 remote_gone。
	ActDeleteLocal ActionKind = "delete_local"
	// ActMarkDeleted：两侧都已删除 → 映射转 deleted，无需推送。
	ActMarkDeleted ActionKind = "mark_deleted"
	// ActRestoreApply：本地已删 vs 远端编辑，编辑胜 → 撤销本地删除并应用远端内容。
	ActRestoreApply ActionKind = "restore_apply"
)

// ConflictSpec 描述需要写入 sync_conflicts 的败方版本。
type ConflictSpec struct {
	Reason string // sync_conflicts.reason 枚举
	Loser  string // local | remote
	Near   bool
	// SchedRebase 为真表示调度类条目的「远端胜 + 本地版本进冲突区」：出站项转 held(SCHED_REBASE)（SY-48）。
	SchedRebase bool
}

// PullInput 是分类矩阵的输入（全部为已算好的布尔 / 时间，函数本身不做 I/O）。
type PullInput struct {
	HasMapping bool
	// LocalExists：映射指向的本地行是否存在（含已删除）；映射存在而本地行被清理时为 false。
	LocalExists   bool
	LocalDeleted  bool
	LocalChanged  bool // version ≠ base_version 或已软删除（未建立基线的条目由调用方置 false）
	RemoteDeleted bool // 服务器通知 / 两次确认缺失
	RemoteChanged bool // 远端语义摘要 ≠ 基线摘要
	// RemoteEqualsLocal：远端规范化模型 == 本地当前模型（两侧已收敛）。
	RemoteEqualsLocal bool
	SchedClass        string // personal | organizer | attendee | foreign
	Policy            string // lww | remote_wins | local_wins
	TLocal, TRemote   time.Time
}

// PullAction 是分类结果。
type PullAction struct {
	Kind     ActionKind
	Conflict *ConflictSpec
}

func isSchedClass(c string) bool { return c == "organizer" || c == "attendee" }

// ClassifyPull 实现 §7.1 分类矩阵与 §7.3 删除 / 编辑歧义规则。
func ClassifyPull(in PullInput) PullAction {
	if !in.HasMapping || !in.LocalExists {
		if in.RemoteDeleted {
			return PullAction{Kind: ActNone}
		}
		return PullAction{Kind: ActCreateLocal}
	}
	if in.LocalDeleted {
		switch {
		case in.RemoteDeleted:
			return PullAction{Kind: ActMarkDeleted}
		case !in.RemoteChanged:
			return PullAction{Kind: ActKeepLocal} // 推送删除（撤销窗口后）
		case in.RemoteEqualsLocal:
			return PullAction{Kind: ActKeepLocal}
		}
		if EditWinsOverDelete(in.Policy, in.TLocal, in.TRemote) {
			// 编辑胜：撤销本地删除，败方（删除意图）进冲突区。
			return PullAction{Kind: ActRestoreApply, Conflict: &ConflictSpec{Reason: "local_deleted_remote_edit", Loser: "local",
				Near: absDuration(in.TLocal.Sub(in.TRemote)) <= ClockEpsilon}}
		}
		return PullAction{Kind: ActKeepLocal, Conflict: &ConflictSpec{Reason: "local_deleted_remote_edit", Loser: "remote"}}
	}
	if in.RemoteDeleted {
		if in.LocalChanged {
			// 远端删除恒胜（§7.3）：本地改动版本进冲突区，30 天可恢复（恢复 = 上游重建）。
			return PullAction{Kind: ActDeleteLocal, Conflict: &ConflictSpec{Reason: "remote_deleted_local_edit", Loser: "local"}}
		}
		return PullAction{Kind: ActDeleteLocal}
	}
	if !in.RemoteChanged {
		if in.LocalChanged {
			return PullAction{Kind: ActKeepLocal}
		}
		return PullAction{Kind: ActNone}
	}
	if in.RemoteEqualsLocal {
		return PullAction{Kind: ActBaselineOnly}
	}
	if !in.LocalChanged {
		return PullAction{Kind: ActApplyRemote}
	}
	// 双边变更。
	if isSchedClass(in.SchedClass) {
		// SY-48：调度类条目从不自动推送本地版本。
		return PullAction{Kind: ActApplyRemote, Conflict: &ConflictSpec{Reason: "lww_lost_local", Loser: "local", SchedRebase: true}}
	}
	res := ResolveConflict(in.Policy, in.TLocal, in.TRemote)
	if res.Winner == WinnerRemote {
		return PullAction{Kind: ActApplyRemote, Conflict: &ConflictSpec{Reason: "lww_lost_local", Loser: "local", Near: res.Near}}
	}
	return PullAction{Kind: ActKeepLocal, Conflict: &ConflictSpec{Reason: "lww_lost_remote", Loser: "remote", Near: res.Near}}
}

func absDuration(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}
