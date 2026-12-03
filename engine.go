package main

import (
	"fmt"
	"math/big"
	"sort"
)

const mainBranch = "main"
const allBranches = "*" // 票据分支为 * 时在所有分支有效（跨分支共享证据）

// Engine 持有血缘图、票据台账与增量索引。
type Engine struct {
	in *Input

	nodes      []*Node
	nameToNode map[string]int
	goals      []int // 目标组节点 ID

	receipts  []*Receipt
	recName   map[string]int
	withdraws []Withdraw

	branches []string
	alive    map[string]map[int]bool // 分支 -> 当前存活条件集合

	// 版本顺序
	versions  []string
	finalTick int

	// 版本快照按需惰性物化（snapCache），签收快照立即物化
	snapCache    map[string]*Snapshot
	signoffs     []*Snapshot
	verTick      map[string]int // 版本 -> 期末 tick
	signoffQueue []signoffReq   // 待物化的签收请求

	// 增量重核索引（见 incremental.go）
	recToConds  map[int][]int // 票据覆盖到的（历史）条件
	condToRecs  map[int][]int // 条件 -> 触及它的票据
	condToGoal  map[int]int
	goalToConds map[int][]int

	// 撤销模拟用的临时失效票据集合（不写入真实台账）
	simWithdraw map[int]bool

	// 每个 tick 的存活位集：延迟物化账单时按 tick 还原历史存活条件。
	aliveAtTick map[int]map[string]*bitSet
}

type signoffReq struct {
	version string
	branch  string
	tick    int
	signed  map[string]*big.Rat
}

// RecheckStats 报告一次增量重核实际触碰的范围。
type RecheckStats struct {
	TriggerReceipts int   // 触发事件涉及的票据数
	ReachedConds    int   // 票据依赖闭包到达的子条件数（去重）
	RecheckedGoals  int   // 实际重核的目标组数（跨分支去重）
	RecheckedConds  int   // 实际重核的存活子条件数（跨分支去重）
	GoalBranchEvals int   // 组 × 分支 的实际评估次数
	CondBranchEvals int   // 子条件 × 分支 的实际评估次数
	GoalIDs         []int // 重核的组（稳定排序）
	CondIDs         []int // 重核的子条件（稳定排序）
}

// Snapshot 是某一版本时刻的不可变账本。
type Snapshot struct {
	Version   string
	Tick      int
	Branch    string
	IsSignoff bool
	Bills     map[string]*Bill // 分支 -> 账单（签收时刻冻结当时口径）
	// 签收时声明并冻结的历史口径：初始条件名 -> 已签收比例
	Signed map[string]*big.Rat
}

// Build 从输入构建引擎，重放全部事件并生成快照。
func Build(in *Input) (*Engine, error) {
	events, branches, err := in.normalize()
	if err != nil {
		return nil, err
	}
	e := &Engine{
		in:          in,
		nameToNode:  map[string]int{},
		recName:     map[string]int{},
		alive:       map[string]map[int]bool{},
		verTick:     map[string]int{},
		recToConds:  map[int][]int{},
		condToRecs:  map[int][]int{},
		condToGoal:  map[int]int{},
		goalToConds: map[int][]int{},
		aliveAtTick: map[int]map[string]*bitSet{},
		snapCache:   map[string]*Snapshot{},
	}
	e.branches = branches
	for _, b := range branches {
		e.alive[b] = map[int]bool{}
	}

	if err := e.buildTargets(); err != nil {
		return nil, err
	}
	if err := e.buildInitialReceipts(); err != nil {
		return nil, err
	}
	if err := e.replay(events); err != nil {
		return nil, err
	}
	// 索引必须在事件重放之后构建：此时 split/merge 血缘边已齐全，
	// 票据对历史条件的依赖才能传播到全部后代条件。
	e.buildIndexes()
	// 快照统一在索引就绪后物化，保证账单能看到跨版本传播后的票据依赖；
	// evaluate 按 tick 重放票据生死，历史时刻口径仍被精确还原。
	if err := e.materializeSnapshots(); err != nil {
		return nil, err
	}
	return e, nil
}

func (e *Engine) addNode(name string, kind nodeKind, weight *big.Rat, goal int) int {
	if id, ok := e.nameToNode[name]; ok {
		return id
	}
	id := len(e.nodes)
	e.nodes = append(e.nodes, &Node{
		ID: id, Name: name, Kind: kind, Weight: ratCopy(weight), GoalID: goal,
	})
	e.nameToNode[name] = id
	return id
}

func (e *Engine) buildTargets() error {
	for _, t := range e.in.Targets {
		gw := big.NewRat(1, 1)
		if t.Weight != "" {
			w, err := parseRat(t.Weight)
			if err != nil {
				return fmt.Errorf("目标 %s 权重: %w", t.ID, err)
			}
			gw = w
		}
		gid := e.addNode(t.ID, kindGoal, gw, -1)
		e.goals = append(e.goals, gid)

		n := len(t.Children)
		if n == 0 {
			continue
		}
		// 子条件默认权重 1；若声明了 childWeights 则按声明，保证显式有理记账。
		for i, ch := range t.Children {
			w := big.NewRat(1, 1)
			if len(t.ChildrenWeights) == n {
				pw, err := parseRat(t.ChildrenWeights[i])
				if err != nil {
					return fmt.Errorf("目标 %s 子条件 %s 权重: %w", t.ID, ch, err)
				}
				w = pw
			}
			cid := e.addNode(ch, kindCond, w, gid)
			e.condToGoal[cid] = gid
			e.goalToConds[gid] = append(e.goalToConds[gid], cid)
			for _, b := range e.branches {
				e.alive[b][cid] = true
			}
		}
	}
	return nil
}

func (e *Engine) createReceipt(jr JSONReceipt, tick int) (int, error) {
	if jr.ID == "" {
		return -1, fmt.Errorf("存在缺少 id 的回执")
	}
	if id, dup := e.recName[jr.ID]; dup {
		return id, nil // 同 ID 重复装载按同一张票据处理
	}
	sk := e.in.sourceKindOf(jr.Source)
	rk := receiptKindFromSource(sk)
	// 票据显式 kind 优先于来源目录推断。
	if jr.Kind != "" {
		k, err := parseReceiptKind(jr.Kind)
		if err != nil {
			return -1, fmt.Errorf("回执 %s: %w", jr.ID, err)
		}
		rk = k
	}

	var covered []int
	seen := map[int]bool{}
	rid := len(e.receipts)
	for _, name := range jr.Covered {
		cid, ok := e.nameToNode[name]
		if !ok {
			return -1, fmt.Errorf("回执 %s 覆盖了未知条件 %q", jr.ID, name)
		}
		if !seen[cid] {
			seen[cid] = true
			covered = append(covered, cid)
			e.recToConds[rid] = append(e.recToConds[rid], cid)
			e.condToRecs[cid] = append(e.condToRecs[cid], rid)
		}
	}
	e.recName[jr.ID] = rid
	// 空分支表示全局票据（在所有分支有效）；显式分支名则受限。
	branch := jr.Branch
	corrects := -1
	if jr.Corrects != "" {
		cid, ok := e.recName[jr.Corrects]
		if !ok {
			return -1, fmt.Errorf("回执 %s 更正了未知票据 %q", jr.ID, jr.Corrects)
		}
		corrects = cid
	}
	e.receipts = append(e.receipts, &Receipt{
		ID: rid, Name: jr.ID, Source: jr.Source, Kind: rk,
		Covered: covered, ArriveTick: tick, Branch: branch, Corrects: corrects,
	})
	return rid, nil
}

func (e *Engine) buildInitialReceipts() error {
	for _, jr := range e.in.Receipts {
		if _, err := e.createReceipt(jr, 0); err != nil {
			return err
		}
	}
	return nil
}

// replay 按版本顺序重放事件；每个版本结束落一张不可变快照，
// 另在初始态落 v0 快照。迟到事件只能影响之后版本，历史快照不被改写。
func (e *Engine) replay(events []JSONEvent) error {
	order := map[string]int{}
	idx := 0
	ensureVer := func(v string) int {
		if t, ok := order[v]; ok {
			return t
		}
		order[v] = idx
		idx++
		return order[v]
	}
	type ev struct {
		ord int
		seq int
		e   JSONEvent
	}
	var sorted []ev
	for i, evn := range events {
		sorted = append(sorted, ev{ord: ensureVer(evn.Version), seq: i, e: evn})
	}
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].ord != sorted[j].ord {
			return sorted[i].ord < sorted[j].ord
		}
		return sorted[i].seq < sorted[j].seq
	})

	// 初始态（v0）。
	e.finalTick = 0
	e.versions = append(e.versions, "v0")
	e.verTick["v0"] = 0
	e.captureAlive(0)

	tick := 0
	curVersion := ""
	for _, sv := range sorted {
		evn := sv.e
		if evn.Version != curVersion {
			if curVersion != "" {
				e.versions = append(e.versions, curVersion)
				e.verTick[curVersion] = tick
			}
			curVersion = evn.Version
		}
		branch := evn.Branch
		if branch == "" {
			branch = mainBranch
		}
		var err error
		switch evn.Kind {
		case "split":
			tick, err = e.applySplit(evn, tick)
		case "merge":
			tick, err = e.applyMerge(evn, tick)
		case "withdraw":
			tick, err = e.applyWithdraw(evn, branch, tick)
		case "late":
			tick, err = e.applyLate(evn, branch, tick)
		case "correct":
			tick, err = e.applyCorrect(evn, branch, tick)
		case "signoff":
			tick, err = e.applySignoff(evn, branch, tick)
		default:
			err = fmt.Errorf("未知事件类型 %q", evn.Kind)
		}
		if err != nil {
			return fmt.Errorf("版本 %s 事件: %w", evn.Version, err)
		}
		e.captureAlive(tick)
	}
	if curVersion != "" {
		e.versions = append(e.versions, curVersion)
		e.verTick[curVersion] = tick
	}
	e.finalTick = tick
	return nil
}

// captureAlive 把当前各分支存活集压成位集并绑定到 tick。
func (e *Engine) captureAlive(tick int) {
	if _, ok := e.aliveAtTick[tick]; ok {
		return
	}
	cp := map[string]*bitSet{}
	n := len(e.nodes)
	for b, m := range e.alive {
		cp[b] = bitSetFromMap(m, n)
	}
	e.aliveAtTick[tick] = cp
}

// VersionSnapshot 惰性物化并缓存某版本的期末快照（大例下避免全量预建）。
func (e *Engine) VersionSnapshot(ver string) *Snapshot {
	if s, ok := e.snapCache[ver]; ok {
		return s
	}
	tick, ok := e.verTick[ver]
	if !ok {
		return nil
	}
	s := e.makeSnapshot(ver, tick, false, nil)
	e.snapCache[ver] = s
	return s
}

// materializeSnapshots 只物化签收快照（需立即守恒校验）；版本快照按需惰性构建。
func (e *Engine) materializeSnapshots() error {
	for _, req := range e.signoffQueue {
		snap := e.makeSnapshot(req.version, req.tick, true, req.signed)
		if err := e.verifySignoff(snap, req.signed, req.branch); err != nil {
			return err
		}
		e.signoffs = append(e.signoffs, snap)
	}
	return nil
}
