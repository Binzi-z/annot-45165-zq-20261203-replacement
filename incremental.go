package main

import (
	"math/big"
	"sort"
)

// buildIndexes 收尾血缘：把票据依赖沿 split/merge 边传播到全部后代条件，
// 这样当前存活子条件 -> 票据的索引覆盖跨版本拆并，且只构建一次。
func (e *Engine) buildIndexes() {
	e.simWithdraw = map[int]bool{}

	// 血缘后代传播：从每个历史条件出发沿 Out 边收集所有后代（含自身）。
	seenMemo := map[int]map[int]bool{}
	var descendants func(id int) map[int]bool
	descendants = func(id int) map[int]bool {
		if m, ok := seenMemo[id]; ok {
			return m
		}
		m := map[int]bool{id: true}
		for _, ed := range e.nodes[id].Out {
			for d := range descendants(ed.To) {
				m[d] = true
			}
		}
		seenMemo[id] = m
		return m
	}

	// 以票据登记时的历史条件为种子，把依赖扩展到血缘闭包。
	seedToRecs := map[int][]int{}
	for rid, conds := range e.recToConds {
		for _, seed := range conds {
			seedToRecs[seed] = append(seedToRecs[seed], rid)
		}
	}
	e.condToRecs = map[int][]int{}
	recCondSeen := map[int]map[int]bool{}
	for seed, rids := range seedToRecs {
		for d := range descendants(seed) {
			for _, rid := range rids {
				if recCondSeen[rid] == nil {
					recCondSeen[rid] = map[int]bool{}
				}
				if !recCondSeen[rid][d] {
					recCondSeen[rid][d] = true
					e.condToRecs[d] = append(e.condToRecs[d], rid)
				}
			}
		}
	}
	for rid := range e.recToConds {
		var cs []int
		for c := range recCondSeen[rid] {
			cs = append(cs, c)
		}
		sort.Ints(cs)
		e.recToConds[rid] = cs
	}
	for c := range e.condToRecs {
		sort.Ints(e.condToRecs[c])
	}
}

// receiptClosure 计算一组票据的依赖闭包：到达的子条件与受影响目标组。
func (e *Engine) receiptClosure(recIDs []int) (conds map[int]bool, goals map[int]bool) {
	conds = map[int]bool{}
	goals = map[int]bool{}
	for _, rid := range recIDs {
		for _, cid := range e.recToConds[rid] {
			conds[cid] = true
			if g, ok := e.condToGoal[cid]; ok {
				goals[g] = true
			}
		}
	}
	return conds, goals
}

// recheckGoals 只对闭包内的组在指定分支/tick 重核，返回统计与新行。
func (e *Engine) recheckGoals(branch string, tick int, goals map[int]bool) (map[int]*CondLine, RecheckStats) {
	st := RecheckStats{}
	gids := make([]int, 0, len(goals))
	for g := range goals {
		gids = append(gids, g)
	}
	sort.Ints(gids)
	st.GoalIDs = gids
	st.RecheckedGoals = len(gids)

	lines := map[int]*CondLine{}
	condSeen := map[int]bool{}
	for _, gid := range gids {
		for _, line := range e.evaluateGoal(branch, tick, gid) {
			lines[line.ID] = line
			if !condSeen[line.ID] {
				condSeen[line.ID] = true
				st.CondIDs = append(st.CondIDs, line.ID)
			}
		}
	}
	sort.Ints(st.CondIDs)
	st.RecheckedConds = len(st.CondIDs)
	return lines, st
}

// RecheckReceipts 模拟一组票据变更（撤销 recIDs）后的增量重核，
// 不修改真实台账；对每个相关分支分别重核闭包内的组，并与全量重算对账。
func (e *Engine) RecheckReceipts(recIDs []int, branch string, tick int) (*RecheckResult, error) {
	recSet := map[int]bool{}
	for _, rid := range recIDs {
		recSet[rid] = true
	}
	st0 := RecheckStats{TriggerReceipts: len(recSet)}
	conds, goals := e.receiptClosure(recIDs)
	st0.ReachedConds = len(conds)

	branchSet := e.affectedBranches(branch)

	for rid := range recSet {
		e.simWithdraw[rid] = true
	}
	newLines := map[string]map[int]*CondLine{}
	inc := RecheckStats{TriggerReceipts: st0.TriggerReceipts, ReachedConds: st0.ReachedConds}
	allGoals := map[int]bool{}
	allConds := map[int]bool{}
	for _, br := range branchSet {
		lines, st := e.recheckGoals(br, tick, goals)
		newLines[br] = lines
		inc.GoalBranchEvals += st.RecheckedGoals
		inc.CondBranchEvals += st.RecheckedConds
		for _, g := range st.GoalIDs {
			allGoals[g] = true
		}
		for _, c := range st.CondIDs {
			allConds[c] = true
		}
	}
	for g := range allGoals {
		inc.GoalIDs = append(inc.GoalIDs, g)
	}
	for c := range allConds {
		inc.CondIDs = append(inc.CondIDs, c)
	}
	sort.Ints(inc.GoalIDs)
	sort.Ints(inc.CondIDs)
	inc.RecheckedGoals = len(inc.GoalIDs)
	inc.RecheckedConds = len(inc.CondIDs)

	// 全量重算（朴素参考路径），用于对账。
	full := map[string]*Bill{}
	before := map[string]*Bill{}
	for _, br := range branchSet {
		full[br] = e.evaluate(br, tick)
	}
	for rid := range recSet {
		delete(e.simWithdraw, rid)
	}
	for _, br := range branchSet {
		before[br] = e.evaluate(br, tick)
	}

	var changes []CondChange
	consistent := true
	for _, br := range branchSet {
		for cid, oldLine := range before[br].Lines {
			if conds[cid] {
				continue
			}
			fl := full[br].Lines[cid]
			if !sameStringSet(oldLine.SourceNames, fl.SourceNames) ||
				oldLine.CoveredOnce != fl.CoveredOnce || oldLine.CoveredK != fl.CoveredK {
				consistent = false
			}
		}
		for cid := range conds {
			il, ok1 := newLines[br][cid]
			fl, ok2 := full[br].Lines[cid]
			if !ok1 || !ok2 || !linesEqual(il, fl) {
				consistent = false
			}
		}
		for cid := range conds {
			oldLine := before[br].Lines[cid]
			newLine := full[br].Lines[cid]
			if oldLine == nil || newLine == nil {
				continue
			}
			if oldLine.CoveredOnce != newLine.CoveredOnce || oldLine.CoveredK != newLine.CoveredK ||
				!sameStringSet(oldLine.SourceNames, newLine.SourceNames) {
				changes = append(changes, CondChange{
					GoalName:  e.nodes[e.condToGoal[cid]].Name,
					CondName:  newLine.Name,
					Branch:    br,
					Before:    oldLine,
					After:     newLine,
					LostCover: oldLine.CoveredOnce && !newLine.CoveredOnce,
					LostK:     oldLine.CoveredK && !newLine.CoveredK,
				})
			}
		}
	}
	sort.Slice(changes, func(i, j int) bool {
		if changes[i].Branch != changes[j].Branch {
			return changes[i].Branch < changes[j].Branch
		}
		return changes[i].CondName < changes[j].CondName
	})

	return &RecheckResult{
		Stats:         inc,
		BranchResults: full,
		BranchBefore:  before,
		Changes:       changes,
		Consistent:    consistent,
	}, nil
}

// RecheckResult 是撤销模拟 + 增量/全量对账的结果。
type RecheckResult struct {
	Stats         RecheckStats
	BranchResults map[string]*Bill // 撤销后每分支全量账单
	BranchBefore  map[string]*Bill
	Changes       []CondChange
	Consistent    bool
}

func (e *Engine) nodeName(id int) string {
	if id >= 0 && id < len(e.nodes) {
		return e.nodes[id].Name
	}
	return ""
}

func sameStringSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func linesEqual(a, b *CondLine) bool {
	return sameStringSet(a.SourceNames, b.SourceNames) &&
		sameStringSet(a.ReceiptNames, b.ReceiptNames) &&
		a.CoveredOnce == b.CoveredOnce && a.CoveredK == b.CoveredK &&
		a.Weight.Cmp(b.Weight) == 0
}

// revokeDelta 按票据名做撤销分析（CLI 入口）；跨分支票据会逐分支分析。
func (e *Engine) RevokeDelta(receiptName, branch string) (*RecheckResult, error) {
	rid, ok := e.recName[receiptName]
	if !ok {
		return nil, errUnknownReceipt(receiptName)
	}
	if branch == "" {
		branch = e.receipts[rid].Branch
	}
	return e.RecheckReceipts([]int{rid}, branch, e.finalTick)
}

func errUnknownReceipt(name string) error {
	return &namedError{msg: "未知票据 " + name}
}

type namedError struct{ msg string }

func (n *namedError) Error() string { return n.msg }

// billRatDelta 便于报告分母/覆盖的精确变化量。
func billRatDelta(before, after *big.Rat) *big.Rat {
	return new(big.Rat).Sub(after, before)
}
