package main

import (
	"math/big"
	"sort"
)

// CondLine 是账单里单个子条件的核验结果。
type CondLine struct {
	ID           int
	Name         string
	Weight       *big.Rat
	SourceNames  []string // 去重后的有效独立来源
	ReceiptNames []string // 实际计分的收据（含同源重复的归并说明）
	SelfRejected []string // 自查类、被排除的收据
	DeadRejected []string // 已撤销/被更正而排除的收据
	CoveredOnce  bool     // 一次有效覆盖
	CoveredK     bool     // 满足该条件要求的独立来源数 K
	Need         int      // K
}

// Bill 是某分支某版本时刻的一份账单。
type Bill struct {
	Branch        string
	Version       string
	Denom         *big.Rat // 分母：该分支当前存活子条件权重之和
	CoveredWeight *big.Rat // 一次有效覆盖的权重
	KWeight       *big.Rat // 满足 K 独立来源的权重
	Lines         map[int]*CondLine
	MissingMin    []int // 最少未满足集合：未达 K 的条件（该集合由规则唯一确定）
	// MinNewSources：补齐全部缺口所需的最少新增独立来源数
	// （单个新来源的一张收据可同时覆盖多个条件，故取下界 max 缺口，且可达）。
	MinNewSources int
	// 互斥/共享证据依赖
	SameSourceGroups []SourceGroup    // 同分支内同一来源支撑的条件组（线性存储，避免 O(k²) 展开）
	SharedEvidence   []SharedEvidence // 跨分支共享同一来源证据
}

// SourceGroup 表示同一来源在同分支内支撑的全部条件：
// 组内任意两个条件的证据都不相互独立，撤回该来源会同时打击整组。
type SourceGroup struct {
	Source     string
	Conditions []string
}

// PairCount 给出组内互斥证据对数量（按需推导，不物化）。
func (g SourceGroup) PairCount() int {
	k := len(g.Conditions)
	return k * (k - 1) / 2
}

// SameSourcePair 保留给小规模报告展开使用。
type SameSourcePair struct {
	Source string
	A, B   string
}

// Pairs 在条件数较少时展开互斥对；大例下不调用。
func (g SourceGroup) Pairs() []SameSourcePair {
	var out []SameSourcePair
	for i := 0; i < len(g.Conditions); i++ {
		for j := i + 1; j < len(g.Conditions); j++ {
			out = append(out, SameSourcePair{Source: g.Source, A: g.Conditions[i], B: g.Conditions[j]})
		}
	}
	return out
}

// SharedEvidence：同一来源在多个分支为同一血缘条件提供证据（允许共享，
// 但独立来源约束必须逐分支满足；撤回会沿所有列出分支同时生效）。
type SharedEvidence struct {
	Source        string
	ConditionName string
	Branches      []string
}

func (e *Engine) requiredK(condID int) int {
	if e.in.RequiredSources == nil {
		return 1
	}
	if k, ok := e.in.RequiredSources[e.nodes[condID].Name]; ok && k > 0 {
		return k
	}
	return 1
}

// receiptActiveAt：票据在指定分支、指定 tick 是否可计分。
// 票据生死完全由时间化台账决定（到达 tick、撤销/更正 tick、模拟撤销），
// 不使用永久失效标记，从而能精确还原任意历史快照。
func (e *Engine) receiptActiveAt(r *Receipt, branch string, tick int) bool {
	if r.ArriveTick > tick || e.simWithdraw[r.ID] {
		return false
	}
	if r.Branch != "" && r.Branch != allBranches && r.Branch != branch {
		return false
	}
	for _, w := range e.withdraws {
		if w.ReceiptID == r.ID && w.Tick <= tick && (w.Branch == "" || w.Branch == allBranches || w.Branch == branch) {
			return false
		}
	}
	return true
}

// evaluate 在给定 tick 对某分支出一份账单（逐组评估后汇总）。
func (e *Engine) evaluate(branch string, tick int) *Bill {
	b := &Bill{
		Branch:        branch,
		Denom:         new(big.Rat),
		CoveredWeight: new(big.Rat),
		KWeight:       new(big.Rat),
		Lines:         map[int]*CondLine{},
	}
	maxDeficit := 0
	for _, gid := range e.goals {
		lines := e.evaluateGoal(branch, tick, gid)
		for _, line := range lines {
			node := e.nodes[line.ID]
			b.Denom.Add(b.Denom, node.Weight)
			b.Lines[line.ID] = line
			if line.CoveredOnce {
				b.CoveredWeight.Add(b.CoveredWeight, node.Weight)
			}
			if line.CoveredK {
				b.KWeight.Add(b.KWeight, node.Weight)
			} else {
				b.MissingMin = append(b.MissingMin, line.ID)
				if d := line.Need - len(line.SourceNames); d > maxDeficit {
					maxDeficit = d
				}
			}
		}
	}
	sort.Ints(b.MissingMin)
	b.MinNewSources = maxDeficit

	// 同分支同源条件组：线性收集，绝不展开成 O(k²) 对。
	bySource := map[string][]string{}
	var condIDs []int
	for cid := range b.Lines {
		condIDs = append(condIDs, cid)
	}
	sort.Ints(condIDs)
	for _, cid := range condIDs {
		for _, s := range b.Lines[cid].SourceNames {
			bySource[s] = append(bySource[s], e.nodes[cid].Name)
		}
	}
	srcNames := make([]string, 0, len(bySource))
	for s := range bySource {
		srcNames = append(srcNames, s)
	}
	sort.Strings(srcNames)
	for _, s := range srcNames {
		names := bySource[s]
		sort.Strings(names)
		if len(names) >= 2 {
			b.SameSourceGroups = append(b.SameSourceGroups, SourceGroup{Source: s, Conditions: names})
		}
	}
	return b
}

// aliveAt 返回某分支在指定 tick 的存活位集（历史快照还原）。
func (e *Engine) aliveAt(branch string, tick int) *bitSet {
	if snap, ok := e.aliveAtTick[tick]; ok {
		if b, ok := snap[branch]; ok {
			return b
		}
	}
	return bitSetFromMap(e.alive[branch], len(e.nodes))
}

// evaluateGoal 只评估单个目标组当前存活的子条件，是增量重核的最小单位。
func (e *Engine) evaluateGoal(branch string, tick, gid int) []*CondLine {
	alive := e.aliveAt(branch, tick)
	var condIDs []int
	for _, cid := range e.goalToConds[gid] {
		if alive.has(cid) {
			condIDs = append(condIDs, cid)
		}
	}
	sort.Ints(condIDs)

	var lines []*CondLine
	for _, cid := range condIDs {
		node := e.nodes[cid]
		line := &CondLine{ID: cid, Name: node.Name, Weight: ratCopy(node.Weight), Need: e.requiredK(cid)}

		sourceSet := map[string]bool{}
		receiptSet := map[string]bool{}
		for _, rid := range e.condToRecs[cid] {
			r := e.receipts[rid]
			if !e.receiptActiveAt(r, branch, tick) {
				if r.ArriveTick <= tick {
					line.DeadRejected = append(line.DeadRejected, r.Name)
				}
				continue
			}
			if r.Kind == kindSelf {
				line.SelfRejected = append(line.SelfRejected, r.Name)
				continue
			}
			receiptSet[r.Name] = true
			sourceSet[r.Source] = true
		}
		line.SourceNames = sortedKeys(sourceSet)
		line.ReceiptNames = sortedNameSet(receiptSet)
		line.CoveredOnce = len(sourceSet) >= 1
		line.CoveredK = len(sourceSet) >= line.Need
		lines = append(lines, line)
	}
	return lines
}

// makeSnapshot 冻结当前时刻全部分支的账单与来源明细。
func (e *Engine) makeSnapshot(version string, tick int, isSignoff bool, signed map[string]*big.Rat) *Snapshot {
	snap := &Snapshot{
		Version: version, Tick: tick, IsSignoff: isSignoff,
		Bills:  map[string]*Bill{},
		Signed: map[string]*big.Rat{},
	}
	for _, b := range e.branches {
		snap.Bills[b] = e.evaluate(b, tick)
	}
	for k, v := range signed {
		snap.Signed[k] = ratCopy(v)
	}
	return snap
}

// backAttribute 把某分支快照里的一次有效覆盖量回填到初始条件。
// 关键语义：边 p->c 的前向占比 f 表示 p 的 f 份额流入 c，
// 因此 c 中可归属于 p 的份额是 (w_p*f)/w_c（各入边份额之和恰为 1）。
// 纯拆分链下该份额为 1；merge 节点按各方贡献权重拆分，绝不重复记账。
// 必须逐分支计算：同一条件在多个分支被覆盖时不能跨分支累加。
func (e *Engine) backAttribute(snap *Snapshot, branches ...string) map[string]*big.Rat {
	out := map[string]*big.Rat{}
	add := func(name string, v *big.Rat) {
		if out[name] == nil {
			out[name] = new(big.Rat)
		}
		out[name].Add(out[name], v)
	}
	targetBranches := e.branches
	if len(branches) > 0 {
		targetBranches = branches
	}

	// 记忆化 DFS：nodeID -> 该节点归属于各初始条件的份额（向量之和为 1）。
	mem := map[int]map[int]*big.Rat{}
	var dfs func(id int) map[int]*big.Rat
	dfs = func(id int) map[int]*big.Rat {
		if m, ok := mem[id]; ok {
			return m
		}
		node := e.nodes[id]
		res := map[int]*big.Rat{}
		if len(node.In) == 0 {
			res[id] = big.NewRat(1, 1) // 初始条件：全部归属自身
		} else {
			for _, ed := range node.In {
				// 该入边贡献的权重占当前节点权重的份额。
				contrib := new(big.Rat).Mul(e.nodes[ed.From].Weight, ed.Frac)
				share := new(big.Rat).Quo(contrib, node.Weight)
				for anc, ancShare := range dfs(ed.From) {
					part := new(big.Rat).Mul(share, ancShare)
					if res[anc] == nil {
						res[anc] = new(big.Rat)
					}
					res[anc].Add(res[anc], part)
				}
			}
		}
		mem[id] = res
		return res
	}

	for _, branch := range targetBranches {
		bill := snap.Bills[branch]
		if bill == nil {
			continue
		}
		for cid, line := range bill.Lines {
			if !line.CoveredOnce {
				continue
			}
			for anc, share := range dfs(cid) {
				add(e.nodes[anc].Name, new(big.Rat).Mul(line.Weight, share))
			}
		}
	}
	return out
}

// sharedEvidenceAcrossBranches 汇总跨分支共享来源证据。
func (e *Engine) sharedEvidenceAcrossBranches(snap *Snapshot) []SharedEvidence {
	type key struct {
		source, cond string
	}
	seen := map[key][]string{}
	var keys []key
	for _, branch := range e.branches {
		for _, line := range snap.Bills[branch].Lines {
			for _, s := range line.SourceNames {
				k := key{s, line.Name}
				if _, ok := seen[k]; !ok {
					keys = append(keys, k)
				}
				seen[k] = append(seen[k], branch)
			}
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].source != keys[j].source {
			return keys[i].source < keys[j].source
		}
		return keys[i].cond < keys[j].cond
	})
	var res []SharedEvidence
	for _, k := range keys {
		br := seen[k]
		if len(br) >= 2 {
			sort.Strings(br)
			res = append(res, SharedEvidence{Source: k.source, ConditionName: k.cond, Branches: br})
		}
	}
	return res
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sortedNameSet(m map[string]bool) []string { return sortedKeys(m) }
