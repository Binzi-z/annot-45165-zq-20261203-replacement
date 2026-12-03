package main

import (
	"fmt"
	"math/big"
	"sort"
	"strings"
)

// 中文报告渲染：账单、撤销增量、快照序列、大例统计。

func pct(r *big.Rat) string {
	return fmt.Sprintf("%.4f%%", ratFloat(new(big.Rat).Mul(r, big.NewRat(100, 1))))
}

func ratPair(r *big.Rat) string {
	return fmt.Sprintf("%s（约 %s）", ratStr(r), trimFloat(ratFloat(r)))
}

func trimFloat(f float64) string {
	s := fmt.Sprintf("%.6f", f)
	s = strings.TrimRight(s, "0")
	s = strings.TrimRight(s, ".")
	return s
}

// RenderBill 渲染单分支账单：分母、一次有效覆盖、K 覆盖、最少待复核集合与互斥证据。
func RenderBill(b *Bill, e *Engine) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "  分支 %s\n", b.Branch)
	fmt.Fprintf(&sb, "    分母（存活子条件权重之和）: %s\n", ratPair(b.Denom))
	fmt.Fprintf(&sb, "    一次有效覆盖权重          : %s  占比 %s\n",
		ratPair(b.CoveredWeight), pct(quoRat(b.CoveredWeight, b.Denom)))
	fmt.Fprintf(&sb, "    满足 K 独立来源权重       : %s  占比 %s\n",
		ratPair(b.KWeight), pct(quoRat(b.KWeight, b.Denom)))

	// 子条件明细，按名字稳定排序。
	var cids []int
	for cid := range b.Lines {
		cids = append(cids, cid)
	}
	sort.Ints(cids)
	fmt.Fprintf(&sb, "    子条件明细（%d 条存活）:\n", len(cids))
	for _, cid := range cids {
		l := b.Lines[cid]
		status := "待复核"
		if l.CoveredK {
			status = fmt.Sprintf("已满足 K=%d", l.Need)
		} else if l.CoveredOnce {
			status = fmt.Sprintf("一次覆盖但缺独立来源（需 K=%d，现有 %d）", l.Need, len(l.SourceNames))
		}
		fmt.Fprintf(&sb, "      - %s 权重=%s 来源=%v 有效票据=%v => %s\n",
			l.Name, ratStr(l.Weight), l.SourceNames, l.ReceiptNames, status)
		if len(l.SelfRejected) > 0 {
			fmt.Fprintf(&sb, "          自查不计独立确认: %v\n", l.SelfRejected)
		}
		if len(l.DeadRejected) > 0 {
			fmt.Fprintf(&sb, "          已撤销/更正/未到达: %v\n", l.DeadRejected)
		}
	}

	// 最少未满足条件集合。
	if len(b.MissingMin) == 0 {
		fmt.Fprintf(&sb, "    最少未满足条件集合        : 空（全部达标）\n")
	} else {
		names := make([]string, len(b.MissingMin))
		for i, cid := range b.MissingMin {
			names[i] = e.nodes[cid].Name
		}
		fmt.Fprintf(&sb, "    最少未满足条件集合        : %v（至少还需 %d 个新增独立来源）\n",
			names, b.MinNewSources)
	}

	// 相互排斥的证据依赖：同来源不能互为独立确认。
	if len(b.SameSourceGroups) == 0 {
		fmt.Fprintf(&sb, "    同源互斥证据组            : 无\n")
	} else {
		fmt.Fprintf(&sb, "    同源互斥证据组（撤回该来源会同时打击整组）:\n")
		for _, g := range b.SameSourceGroups {
			preview := g.Conditions
			truncated := ""
			if len(preview) > 8 {
				preview = preview[:8]
				truncated = fmt.Sprintf(" …（共 %d 条，互斥对 %d 个）", len(g.Conditions), g.PairCount())
			}
			fmt.Fprintf(&sb, "      - 来源 %s 支撑 %d 条%s: %v%s\n",
				g.Source, len(g.Conditions), plural(len(g.Conditions)), preview, truncated)
			// 小规模直接展开互斥对，便于人工核对。
			if len(g.Conditions) <= 4 {
				for _, p := range g.Pairs() {
					fmt.Fprintf(&sb, "          互斥对: %s <-> %s\n", p.A, p.B)
				}
			}
		}
	}
	return sb.String()
}

func plural(n int) string {
	if n == 1 {
		return "条件"
	}
	return "条件"
}

func quoRat(a, b *big.Rat) *big.Rat {
	if b.Sign() == 0 {
		return new(big.Rat)
	}
	return new(big.Rat).Quo(a, b)
}

// RenderSnapshot 渲染一张版本快照（全分支）。
func RenderSnapshot(snap *Snapshot, e *Engine) string {
	var sb strings.Builder
	head := fmt.Sprintf("版本快照 %s（tick=%d）", snap.Version, snap.Tick)
	if snap.IsSignoff {
		head += "【历史签收·按当时口径冻结】"
	}
	fmt.Fprintln(&sb, head)
	branches := append([]string{}, e.branches...)
	sort.Strings(branches)
	for _, br := range branches {
		sb.WriteString(RenderBill(snap.Bills[br], e))
	}
	if snap.IsSignoff && len(snap.Signed) > 0 {
		var keys []string
		for k := range snap.Signed {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var parts []string
		for _, k := range keys {
			parts = append(parts, fmt.Sprintf("%s=%s", k, ratStr(snap.Signed[k])))
		}
		fmt.Fprintf(&sb, "  签收声明并守恒校验通过: %s\n", strings.Join(parts, ", "))
	}
	shared := e.sharedEvidenceAcrossBranches(snap)
	if len(shared) > 0 {
		fmt.Fprintf(&sb, "  跨分支共享证据（允许共享，但 K 约束逐分支独立满足）:\n")
		for _, s := range shared {
			fmt.Fprintf(&sb, "      - 来源 %s 证据 %s 被分支 %v 共享\n", s.Source, s.ConditionName, s.Branches)
		}
	}
	return sb.String()
}

// RenderRevoke 渲染撤销一条收据导致的变化。
func RenderRevoke(name string, r *RecheckResult, e *Engine) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "撤销模拟：收据 %s\n", name)
	fmt.Fprintf(&sb, "  增量重核统计: 触发票据=%d 依赖闭包子条件=%d\n",
		r.Stats.TriggerReceipts, r.Stats.ReachedConds)
	fmt.Fprintf(&sb, "    实际重核组=%d（组×分支评估 %d 次）；实际重核子条件=%d（条件×分支评估 %d 次）\n",
		r.Stats.RecheckedGoals, r.Stats.GoalBranchEvals,
		r.Stats.RecheckedConds, r.Stats.CondBranchEvals)
	fmt.Fprintf(&sb, "  增量结果与全量重算一致: %v\n", r.Consistent)
	if len(r.Changes) == 0 {
		fmt.Fprintf(&sb, "  变化: 无（该票据为同源副本或本就不计分，撤销不改变任何覆盖判定）\n")
	}
	branchSeen := map[string]bool{}
	for _, ch := range r.Changes {
		branchSeen[ch.Branch] = true
		fmt.Fprintf(&sb, "  - [%s] 组 %s 条件 %s：来源 %v -> %v\n",
			ch.Branch, ch.GoalName, ch.CondName, ch.Before.SourceNames, ch.After.SourceNames)
		if ch.LostCover {
			fmt.Fprintf(&sb, "      一次有效覆盖丢失\n")
		}
		if ch.LostK {
			fmt.Fprintf(&sb, "      K=%d 独立来源不再满足\n", ch.After.Need)
		}
	}
	for _, br := range e.branches {
		before, after := r.BranchBefore[br], r.BranchResults[br]
		if before == nil {
			continue
		}
		dCov := billRatDelta(before.CoveredWeight, after.CoveredWeight)
		dK := billRatDelta(before.KWeight, after.KWeight)
		fmt.Fprintf(&sb, "  [%s] 分母 %s -> %s（拆分/撤销本身不改分母）；一次覆盖变化 %s；K 覆盖变化 %s\n",
			br, ratStr(before.Denom), ratStr(after.Denom), ratStr(dCov), ratStr(dK))
	}
	return sb.String()
}

// RenderBigCase 渲染十万目标大例报告。
func RenderBigCase(rep *BigCaseReport) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "十万目标大例实测\n")
	fmt.Fprintf(&sb, "  目标组=%d 血缘节点(含拆分产物)=%d 票据=%d 拆分事件=%d\n",
		rep.NGoals, rep.NConds, rep.NReceipts, rep.NSplits)
	fmt.Fprintf(&sb, "  构建耗时=%dms；对照全量重算耗时=%dms\n", rep.BuildMillis, rep.FullEvalMillis)
	for _, rc := range rep.Rechecks {
		fmt.Fprintf(&sb, "  重核：%s\n", rc.Label)
		fmt.Fprintf(&sb, "    票据=%s 触发=%d 闭包子条件=%d\n", rc.Receipt, rc.Trigger, rc.ReachedConds)
		fmt.Fprintf(&sb, "    实际重核组=%d（组×分支 %d 次）、子条件=%d（条件×分支 %d 次）；变化行=%d 对账一致=%v\n",
			rc.RecheckedGoals, rc.GoalBranchEvals, rc.RecheckedConds, rc.CondBranchEvals,
			rc.Changes, rc.Consistent)
	}
	return sb.String()
}
