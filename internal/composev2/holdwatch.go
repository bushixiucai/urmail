package composev2

// HoldWatch 对账（PM 84335817 修正版）：严格区分三类运行中服务——
//   ①写者服务（配置写者清单内）：hold 语义＝写者全部停（经 ControlEntry 白名单路径留痕）；
//   ②获准保持在线的非写服务（冻结拓扑 PG/探针依赖面）：**绝不停**，逐服务留证；
//   ③TEMP-START 本轮获准集：有界临时验证启动者——不重停已获准者；
//   ④未知/越权服务：**保守阻断**——不在白名单内 ControlEntry 拒绝盲停，
//     记 BLOCKED-UNKNOWN 边界证据（不静默扩清单、不跨项目触碰）；
//   ⑤跨项目容器不可能出现在项目级 PS 集合中（runner 按项目取态）；若出现
//     未知名称一律走④，绝不盲停。
//
// 获准保持在线清单与 TEMP-START 本轮集由拓扑/状态机注入（非本函数拼凑）。

// HoldWatchPassResult is one reconciliation pass transcript.
type HoldWatchPassResult struct {
	HeldWriters   []string // 本次被 hold-stop 的写者
	KeptOnline    []string // 获准保持在线的非写服务（留证未触碰）
	TempApproved  []string // 本轮 TEMP-START 获准运行中（未重停，留证）
	BlockedUnknwn []string // 未知/越权：保守留证未盲停（BLOCKED-UNKNOWN 事件已入 log）
}

// HoldReconcile performs one reconciliation pass. e carries the control log
// and (for writer stops) the whitelisted control path; stayOnline lists the
// approved non-write services that must stay online (e.g. PG/probe deps);
// tempApproved lists the current bounded TEMP-START round's approved starts.
func HoldReconcile(e *ControlEntry, runner Runner, project string, writers []string, stayOnline []string, tempApproved []string) (HoldWatchPassResult, error) {
	var res HoldWatchPassResult
	st, err := e.PS()
	if err != nil {
		return res, err
	}
	writersSet := map[string]bool{}
	for _, w := range writers {
		writersSet[w] = true
	}
	staySet := map[string]bool{}
	for _, s := range stayOnline {
		staySet[s] = true
	}
	tempSet := map[string]bool{}
	for _, s := range tempApproved {
		tempSet[s] = true
	}
	for svc, state := range st {
		if state != "running" {
			continue
		}
		switch {
		case tempSet[svc]:
			// 本轮 TEMP-START 获准的有界启动（含写者）：不重停已获准者——
			// 必须先于 writersSet 检查，否则 hold 会误停获准 TEMP-START 的写者
			res.TempApproved = append(res.TempApproved, svc)
			e.Log.Add("KEEP temp-start approved (bounded round): %s", svc)
		case staySet[svc]:
			// 获准保持在线的非写服务：绝不停（PM 84335817 修正点）
			res.KeptOnline = append(res.KeptOnline, svc)
			e.Log.Add("KEEP stay-online approved non-write service: %s", svc)
		case writersSet[svc]:
			// hold = writers down：经 ControlEntry 白名单路径停（留痕）
			if err := e.Stop([]string{svc}); err != nil {
				return res, err
			}
			res.HeldWriters = append(res.HeldWriters, svc)
			e.Log.Add("ENFORCE hold stop (writer): %s", svc)
		default:
			// 未知/越权：保守阻断＝留证上报，不盲停未知名称（防跨项目误伤）
			res.BlockedUnknwn = append(res.BlockedUnknwn, svc)
			e.Log.Add("BLOCKED-UNKNOWN conservative (not stopped, evidence recorded): %s", svc)
		}
	}
	return res, nil
}
