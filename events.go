package main

import (
	"fmt"
	"math/big"
	"sort"
)

// applySplit：旧条件按声明权重拆为若干新条件，权重和必须为 1。
// 血缘边记录占比，使任意当前权重都能精确回填到历史条件。
func (e *Engine) applySplit(ev JSONEvent, tick int) (int, error) {
	old := ev.Goal
	if old == "" {
		old = ev.Old
	}
	parent, ok := e.nameToNode[old]
	if !ok {
		return tick, fmt.Errorf("split 未知条件 %q", old)
	}
	if len(ev.Into) == 0 || len(ev.Into) != len(ev.Weights) {
		return tick, fmt.Errorf("split %q 的新条件与权重数量不一致", old)
	}
	sum := new(big.Rat)
	fracs := make([]*big.Rat, len(ev.Weights))
	for i, ws := range ev.Weights {
		w, err := parseRat(ws)
		if err != nil {
			return tick, fmt.Errorf("split %q 权重: %w", old, err)
		}
		if w.Sign() < 0 {
			return tick, fmt.Errorf("split %q 出现负权重", old)
		}
		fracs[i] = w
		sum.Add(sum, w)
	}
	if sum.Cmp(big.NewRat(1, 1)) != 0 {
		return tick, fmt.Errorf("split %q 权重之和为 %s，必须严格等于 1", old, ratStr(sum))
	}

	pn := e.nodes[parent]
	tick++
	// 先记录各分支上父条件是否存活，再统一删除，避免循环中父条件被提前删走
	// 而使后续子条件漏入存活集（分母守恒的关键）。
	branchParentAlive := map[string]bool{}
	for _, b := range e.affectedBranches(ev.Branch) {
		branchParentAlive[b] = e.alive[b][parent]
	}
	for i, name := range ev.Into {
		cid, existed := e.nameToNode[name]
		nw := new(big.Rat).Mul(pn.Weight, fracs[i])
		if !existed {
			cid = e.addNode(name, kindCond, nw, pn.GoalID)
			e.condToGoal[cid] = pn.GoalID
			e.goalToConds[pn.GoalID] = append(e.goalToConds[pn.GoalID], cid)
		} else if e.nodes[cid].Weight.Cmp(nw) != 0 {
			return tick, fmt.Errorf("条件 %q 在不同分支被赋予冲突权重 %s != %s",
				name, ratStr(e.nodes[cid].Weight), ratStr(nw))
		}
		ed := &Edge{From: parent, To: cid, Frac: ratCopy(fracs[i]),
			Kind: "split", Version: ev.Version, Branch: ev.Branch}
		pn.Out = append(pn.Out, ed)
		e.nodes[cid].In = append(e.nodes[cid].In, ed)

		for b, alive := range branchParentAlive {
			if alive {
				e.alive[b][cid] = true
			}
		}
	}
	for b, alive := range branchParentAlive {
		if alive {
			delete(e.alive[b], parent)
		}
	}
	return tick, nil
}

// applyMerge：多个旧条件按各自占比并入新条件；占比无需和为 1，守恒按边逐条保证。
func (e *Engine) applyMerge(ev JSONEvent, tick int) (int, error) {
	if len(ev.From) == 0 || len(ev.From) != len(ev.Weights) || len(ev.Into) != 1 {
		return tick, fmt.Errorf("merge 事件需要等长 from/weights 且恰好一个 into")
	}
	fracs := make([]*big.Rat, len(ev.Weights))
	parents := make([]int, len(ev.From))
	goal := -1
	for i, ws := range ev.Weights {
		w, err := parseRat(ws)
		if err != nil {
			return tick, fmt.Errorf("merge 权重: %w", err)
		}
		fracs[i] = w
		pid, ok := e.nameToNode[ev.From[i]]
		if !ok {
			return tick, fmt.Errorf("merge 未知条件 %q", ev.From[i])
		}
		parents[i] = pid
		if goal == -1 {
			goal = e.nodes[pid].GoalID
		}
	}
	name := ev.Into[0]
	nw := new(big.Rat)
	for i, pid := range parents {
		nw.Add(nw, new(big.Rat).Mul(e.nodes[pid].Weight, fracs[i]))
	}
	tick++
	cid, existed := e.nameToNode[name]
	if !existed {
		cid = e.addNode(name, kindCond, nw, goal)
		e.condToGoal[cid] = goal
		e.goalToConds[goal] = append(e.goalToConds[goal], cid)
	}
	cn := e.nodes[cid]
	for i, pid := range parents {
		ed := &Edge{From: pid, To: cid, Frac: ratCopy(fracs[i]),
			Kind: "merge", Version: ev.Version, Branch: ev.Branch}
		e.nodes[pid].Out = append(e.nodes[pid].Out, ed)
		cn.In = append(cn.In, ed)
		for _, b := range e.affectedBranches(ev.Branch) {
			if e.alive[b][pid] {
				delete(e.alive[b], pid)
				e.alive[b][cid] = true
			}
		}
	}
	return tick, nil
}

// applyWithdraw：在时间化台账上登记撤销；分支为空/* 表示全分支撤销。
// 不修改票据本身，历史 tick 的快照仍可看到撤销前的有效状态。
func (e *Engine) applyWithdraw(ev JSONEvent, branch string, tick int) (int, error) {
	rid, ok := e.recName[ev.Receipt]
	if !ok {
		return tick, fmt.Errorf("撤销未知票据 %q", ev.Receipt)
	}
	tick++
	e.withdraws = append(e.withdraws, Withdraw{ReceiptID: rid, Tick: tick, Branch: ev.Branch})
	return tick, nil
}

// applyLate：迟到验证在到达 tick 才入账，历史快照已冻结，不会被改写。
func (e *Engine) applyLate(ev JSONEvent, branch string, tick int) (int, error) {
	if ev.ReceiptObj == nil {
		return tick, fmt.Errorf("late 事件缺少 receiptObj")
	}
	jr := *ev.ReceiptObj
	if jr.Branch == "" {
		jr.Branch = branch
	}
	tick++
	if _, err := e.createReceipt(jr, tick); err != nil {
		return tick, err
	}
	return tick, nil
}

// applyCorrect：新票据替换旧票据，旧票据立即失效，并留下新版本快照。
func (e *Engine) applyCorrect(ev JSONEvent, branch string, tick int) (int, error) {
	if ev.ReceiptObj == nil {
		return tick, fmt.Errorf("correct 事件缺少 receiptObj")
	}
	oldID, ok := e.recName[ev.Receipt]
	if !ok {
		return tick, fmt.Errorf("更正未知票据 %q", ev.Receipt)
	}
	jr := *ev.ReceiptObj
	if jr.Corrects == "" {
		jr.Corrects = ev.Receipt
	}
	if jr.Branch == "" {
		jr.Branch = branch
	}
	tick++
	if _, err := e.createReceipt(jr, tick); err != nil {
		return tick, err
	}
	// 旧票据在该 tick 全局失效（时间化登记，历史快照不受影响）。
	e.withdraws = append(e.withdraws, Withdraw{ReceiptID: oldID, Tick: tick, Branch: ""})
	return tick, nil
}

// applySignoff：记录签收请求；快照与守恒校验延迟到索引物化阶段执行。
func (e *Engine) applySignoff(ev JSONEvent, branch string, tick int) (int, error) {
	tick++
	signed := map[string]*big.Rat{}
	for k, v := range ev.Signed {
		r, err := parseRat(v)
		if err != nil {
			return tick, fmt.Errorf("signoff 比例 %q: %w", v, err)
		}
		signed[k] = r
	}
	e.signoffQueue = append(e.signoffQueue, signoffReq{
		version: ev.Version, branch: branch, tick: tick, signed: signed,
	})
	return tick, nil
}

// affectedBranches 把空分支或 * 解释为全部分支。
func (e *Engine) affectedBranches(branch string) []string {
	if branch != "" && branch != allBranches {
		return []string{branch}
	}
	return e.branches
}

// verifySignoff 把指定分支的当前覆盖量沿血缘边按份额回填到初始条件，
// 与签收声明逐项严格比对（big.Rat 等值，无浮点容差）。
func (e *Engine) verifySignoff(snap *Snapshot, declared map[string]*big.Rat, branch string) error {
	attrib := e.backAttribute(snap, branch)
	names := make([]string, 0, len(declared))
	for k := range declared {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, name := range names {
		got := attrib[name]
		if got == nil {
			got = new(big.Rat)
		}
		if got.Cmp(declared[name]) != 0 {
			return fmt.Errorf("签收守恒失败：%s 声明 %s，实际归因 %s",
				name, ratStr(declared[name]), ratStr(got))
		}
	}
	// 反向检查：归因里出现而声明遗漏的初始条件也必须为零。
	for name, got := range attrib {
		want, ok := declared[name]
		if !ok && got.Sign() != 0 {
			return fmt.Errorf("签收守恒失败：%s 未声明但实际归因 %s", name, ratStr(got))
		}
		if ok && got.Cmp(want) != 0 {
			return fmt.Errorf("签收守恒失败：%s 声明 %s，实际归因 %s",
				name, ratStr(want), ratStr(got))
		}
	}
	return nil
}
