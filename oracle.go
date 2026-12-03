package main

// 独立参考模型（oracle）：与引擎刻意不同构的朴素实现。
//   - 全部用字符串键的 map，不用整数 ID、不建增量索引；
//   - 血缘用正向传播（初始条件 -> 当前条件），引擎用反向 DFS（当前 -> 初始）；
//   - 每个版本边界从头重放，绝不复用引擎的任何中间结果。
// 两者在穷举实例上逐字段一致，才算交叉验证通过。

import (
	"math/big"
	"sort"
)

type oracleEdge struct {
	from, to string
	frac     *big.Rat
}

type oracleReceipt struct {
	id        string
	source    string
	self      bool
	branch    string
	covered   []string // 登记时的历史条件名
	arriveOrd int      // 到达的版本序号（0 = 初始态）
	deadOrd   int      // 失效版本序号，-1 表示始终有效
}

type OracleWorld struct {
	branches     []string
	weights      map[string]*big.Rat
	alive        map[string]map[string]bool
	edges        []oracleEdge
	receipts     []*oracleReceipt
	initialConds []string
	condGoal     map[string]string
	required     map[string]int
	ord          int
}

// oracleReplay 从输入在第 ord 个版本边界（含）从头重放。
func oracleReplay(in *Input, ord int) (*OracleWorld, error) {
	events, branches, err := in.normalize()
	if err != nil {
		return nil, err
	}
	w := &OracleWorld{
		branches: branches,
		weights:  map[string]*big.Rat{},
		alive:    map[string]map[string]bool{},
		condGoal: map[string]string{},
		required: in.RequiredSources,
		ord:      ord,
	}
	for _, b := range branches {
		w.alive[b] = map[string]bool{}
	}
	for _, t := range in.Targets {
		for i, ch := range t.Children {
			w.initialConds = append(w.initialConds, ch)
			w.condGoal[ch] = t.ID
			cw := big.NewRat(1, 1)
			if len(t.ChildrenWeights) == len(t.Children) {
				cw, err = parseRat(t.ChildrenWeights[i])
				if err != nil {
					return nil, err
				}
			}
			w.weights[ch] = cw
			for _, b := range branches {
				w.alive[b][ch] = true
			}
		}
	}

	recState := map[string]*oracleReceipt{}
	for _, jr := range in.Receipts {
		sk := in.sourceKindOf(jr.Source)
		recState[jr.ID] = &oracleReceipt{
			id: jr.ID, source: jr.Source, self: sk == srcSelf,
			branch: jr.Branch, covered: append([]string{}, jr.Covered...),
			arriveOrd: 0, deadOrd: -1,
		}
	}

	// 版本分组（与引擎相同的稳定规则，独立实现一遍）。
	verOrder := map[string]int{}
	n := 0
	for _, ev := range events {
		if _, ok := verOrder[ev.Version]; !ok {
			verOrder[ev.Version] = n
			n++
		}
	}
	type se struct {
		ord int
		ev  JSONEvent
	}
	var sorted []se
	for _, ev := range events {
		sorted = append(sorted, se{verOrder[ev.Version], ev})
	}
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].ord != sorted[j].ord {
			return sorted[i].ord < sorted[j].ord
		}
		return i < j
	})

	register := func(jr JSONReceipt, boundary int) {
		sk := in.sourceKindOf(jr.Source)
		recState[jr.ID] = &oracleReceipt{
			id: jr.ID, source: jr.Source, self: sk == srcSelf,
			branch: jr.Branch, covered: append([]string{}, jr.Covered...),
			arriveOrd: boundary, deadOrd: -1,
		}
	}

	for _, s := range sorted {
		if s.ord+1 > ord {
			break // 该边界之后的事件尚未发生
		}
		ev := s.ev
		affectedBranches := w.branches
		if ev.Branch != "" {
			affectedBranches = []string{ev.Branch}
		}
		switch ev.Kind {
		case "split":
			old := ev.Goal
			if old == "" {
				old = ev.Old
			}
			pw := w.weights[old]
			// 先快照父条件存活状态，循环结束后再统一删除，与引擎实现保持同一语义。
			parentAlive := map[string]bool{}
			for _, b := range affectedBranches {
				parentAlive[b] = w.alive[b][old]
			}
			for i, name := range ev.Into {
				fr, _ := parseRat(ev.Weights[i])
				if _, ok := w.weights[name]; !ok {
					w.weights[name] = new(big.Rat).Mul(pw, fr)
					w.condGoal[name] = w.condGoal[old]
				}
				w.edges = append(w.edges, oracleEdge{old, name, ratCopy(fr)})
				for b, alive := range parentAlive {
					if alive {
						w.alive[b][name] = true
					}
				}
			}
			for b, alive := range parentAlive {
				if alive {
					delete(w.alive[b], old)
				}
			}
		case "merge":
			nw := new(big.Rat)
			for i, from := range ev.From {
				fr, _ := parseRat(ev.Weights[i])
				nw.Add(nw, new(big.Rat).Mul(w.weights[from], fr))
			}
			name := ev.Into[0]
			if _, ok := w.weights[name]; !ok {
				w.weights[name] = nw
				w.condGoal[name] = w.condGoal[ev.From[0]]
			}
			for i, from := range ev.From {
				fr, _ := parseRat(ev.Weights[i])
				w.edges = append(w.edges, oracleEdge{from, name, fr})
				for _, b := range affectedBranches {
					if w.alive[b][from] {
						delete(w.alive[b], from)
						w.alive[b][name] = true
					}
				}
			}
		case "withdraw":
			if r, ok := recState[ev.Receipt]; ok && r.deadOrd < 0 {
				r.deadOrd = s.ord + 1
			}
		case "late":
			if ev.ReceiptObj != nil {
				register(*ev.ReceiptObj, s.ord+1)
			}
		case "correct":
			if r, ok := recState[ev.Receipt]; ok {
				r.deadOrd = s.ord + 1
			}
			if ev.ReceiptObj != nil {
				register(*ev.ReceiptObj, s.ord+1)
			}
		case "signoff":
			// 参考模型不负责签收判定，仅推进时间。
		}
	}

	for _, r := range recState {
		w.receipts = append(w.receipts, r)
	}
	sort.Slice(w.receipts, func(i, j int) bool { return w.receipts[i].id < w.receipts[j].id })
	return w, nil
}

// descendants 正向 BFS：历史条件 seed 沿边到达的当前条件及占比。
func (w *OracleWorld) descendants(seed string) map[string]*big.Rat {
	res := map[string]*big.Rat{seed: big.NewRat(1, 1)}
	queue := []string{seed}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, ed := range w.edges {
			if ed.from != cur {
				continue
			}
			part := new(big.Rat).Mul(res[cur], ed.frac)
			if old, ok := res[ed.to]; !ok {
				res[ed.to] = part
				queue = append(queue, ed.to)
			} else {
				old.Add(old, part) // 多路径汇入求和
			}
		}
	}
	return res
}

type oracleCondResult struct {
	sources    map[string]bool
	receipts   map[string]bool
	selfReject map[string]bool
	deadReject map[string]bool
}

// eval 计算某分支当前边界每个存活条件的有效来源。
func (w *OracleWorld) eval(branch string) map[string]*oracleCondResult {
	out := map[string]*oracleCondResult{}
	for cond := range w.alive[branch] {
		out[cond] = &oracleCondResult{
			sources: map[string]bool{}, receipts: map[string]bool{},
			selfReject: map[string]bool{}, deadReject: map[string]bool{},
		}
	}
	for _, r := range w.receipts {
		active := r.arriveOrd <= w.ord && r.deadOrd < 0
		branchOK := r.branch == "" || r.branch == allBranches || r.branch == branch
		for _, seed := range r.covered {
			for desc := range w.descendants(seed) {
				line, ok := out[desc]
				if !ok || !w.alive[branch][desc] {
					continue
				}
				if !active || !branchOK {
					line.deadReject[r.id] = true
					continue
				}
				if r.self {
					line.selfReject[r.id] = true
					continue
				}
				line.receipts[r.id] = true
				line.sources[r.source] = true
			}
		}
	}
	return out
}

func (w *OracleWorld) denom(branch string) *big.Rat {
	s := new(big.Rat)
	for cond := range w.alive[branch] {
		s.Add(s, w.weights[cond])
	}
	return s
}

func (w *OracleWorld) need(cond string) int {
	if k, ok := w.required[cond]; ok && k > 0 {
		return k
	}
	return 1
}

// attribute 用反向迭代的份额法把覆盖量回填到初始条件：
// 边 p->c 贡献权重 w_p*f，占 c 的份额 (w_p*f)/w_c，各入边份额和为 1。
// 与引擎的记忆化 DFS 独立编写，便于交叉捕捉实现错误。
func (w *OracleWorld) attribute(branch string, eval map[string]*oracleCondResult) map[string]*big.Rat {
	// 反向邻接。
	rev := map[string][]oracleEdge{}
	for _, ed := range w.edges {
		rev[ed.to] = append(rev[ed.to], ed)
	}
	share := map[string]map[string]*big.Rat{} // 节点 -> 各初始条件份额
	// 按名字拓扑顺序迭代：边总是先建父后建子，单次扫描 + 不动点即可。
	var nodes []string
	seen := map[string]bool{}
	addNode := func(n string) {
		if !seen[n] {
			seen[n] = true
			nodes = append(nodes, n)
		}
	}
	for _, c := range w.initialConds {
		addNode(c)
	}
	for _, ed := range w.edges {
		addNode(ed.from)
		addNode(ed.to)
	}
	for _, n := range nodes {
		ins := rev[n]
		if len(ins) == 0 {
			share[n] = map[string]*big.Rat{n: big.NewRat(1, 1)}
			continue
		}
		m := map[string]*big.Rat{}
		for _, ed := range ins {
			contrib := new(big.Rat).Mul(w.weights[ed.from], ed.frac)
			edgeShare := new(big.Rat).Quo(contrib, w.weights[n])
			for anc, as := range share[ed.from] {
				v := new(big.Rat).Mul(edgeShare, as)
				if m[anc] == nil {
					m[anc] = new(big.Rat)
				}
				m[anc].Add(m[anc], v)
			}
		}
		share[n] = m
	}

	out := map[string]*big.Rat{}
	for cond, line := range eval {
		if !w.alive[branch][cond] || len(line.sources) == 0 {
			continue
		}
		for anc, s := range share[cond] {
			v := new(big.Rat).Mul(w.weights[cond], s)
			out[anc] = ratAdd(out[anc], v)
		}
	}
	return out
}

// initialDenom 初始分母（守恒基准）。
func (w *OracleWorld) initialDenom() *big.Rat {
	s := new(big.Rat)
	for _, c := range w.initialConds {
		s.Add(s, w.weights[c])
	}
	return s
}
