package main

import (
	"fmt"
	"time"
)

// BigCaseReport 是十万目标大例的实测结果。
type BigCaseReport struct {
	NGoals         int
	NConds         int
	NReceipts      int
	NSplits        int
	BuildMillis    int64
	Rechecks       []BigRecheck
	FullEvalMillis int64
}

type BigRecheck struct {
	Label           string
	Receipt         string
	Trigger         int
	ReachedConds    int
	RecheckedGoals  int
	RecheckedConds  int
	GoalBranchEvals int
	CondBranchEvals int
	Consistent      bool
	Changes         int
	Millis          int64
}

// GenerateBigCase 确定性生成 n 个目标组（每组 2 个子条件）、双分支、
// 多来源票据矩阵，以及拆分/撤销/迟到/更正事件流。全程不使用随机数。
func GenerateBigCase(n int) *Input {
	in := &Input{
		Branches: []string{"main", "dr"},
		Targets:  make([]JSONTarget, 0, n),
		Sources: []JSONSource{
			{ID: "self", Kind: "self"},
		},
	}
	for i := 0; i < 100; i++ {
		in.Sources = append(in.Sources, JSONSource{ID: fmt.Sprintf("team-%d", i), Kind: "execution"})
	}
	for i := 0; i < 10; i++ {
		in.Sources = append(in.Sources, JSONSource{ID: fmt.Sprintf("ext-%d", i), Kind: "external"})
	}

	for g := 0; g < n; g++ {
		in.Targets = append(in.Targets, JSONTarget{
			ID:       fmt.Sprintf("goal-%06d", g),
			Children: []string{fmt.Sprintf("c-%06d-a", g), fmt.Sprintf("c-%06d-b", g)},
		})
	}

	// 票据矩阵：每条件一张执行组票据；按固定周期叠加外部证据、同源副本、自查票据。
	for g := 0; g < n; g++ {
		for _, suf := range []string{"a", "b"} {
			cond := fmt.Sprintf("c-%06d-%s", g, suf)
			team := fmt.Sprintf("team-%d", g%100)
			in.Receipts = append(in.Receipts, JSONReceipt{
				ID: fmt.Sprintf("r-%s", cond), Covered: []string{cond}, Source: team, Branch: "main",
			})
			if g%5 == 0 {
				in.Receipts = append(in.Receipts, JSONReceipt{
					ID: fmt.Sprintf("rx-%s", cond), Covered: []string{cond},
					Source: fmt.Sprintf("ext-%d", g%10), Branch: allBranches,
				})
			}
			if g%7 == 0 {
				// 同源副本：只能去重，不算独立来源。
				in.Receipts = append(in.Receipts, JSONReceipt{
					ID: fmt.Sprintf("rd-%s", cond), Covered: []string{cond}, Source: team, Branch: "main",
				})
			}
			if g%13 == 0 {
				in.Receipts = append(in.Receipts, JSONReceipt{
					ID: fmt.Sprintf("rs-%s", cond), Covered: []string{cond},
					Source: "self", Kind: "self", Branch: "main",
				})
			}
		}
	}

	// 每 1000 组拆分一个 b 条件（1/2, 1/2），共 n/1000 次拆分。
	splits := 0
	for g := 0; g < n; g += 1000 {
		old := fmt.Sprintf("c-%06d-b", g)
		in.Events = append(in.Events, JSONEvent{
			Kind: "split", Version: "v2", Goal: old,
			Into:    []string{old + "-x", old + "-y"},
			Weights: []string{"1/2", "1/2"},
		})
		splits++
	}
	// v3：撤销两张票据（不同来源、不同分支作用域）。
	in.Events = append(in.Events,
		JSONEvent{Kind: "withdraw", Version: "v3", Branch: "main",
			Receipt: fmt.Sprintf("r-%s", fmt.Sprintf("c-%06d-a", 1))},
		JSONEvent{Kind: "withdraw", Version: "v3", Branch: allBranches,
			Receipt: fmt.Sprintf("rx-%s", fmt.Sprintf("c-%06d-a", 5))},
	)
	// v4：一张迟到的外部验证。
	in.Events = append(in.Events, JSONEvent{
		Kind: "v4-late", Version: "v4",
		ReceiptObj: &JSONReceipt{
			ID: "late-big-1", Covered: []string{fmt.Sprintf("c-%06d-a", 2)},
			Source: "ext-2", Branch: "dr",
		},
	})
	// 修正上面的事件类型。
	in.Events[len(in.Events)-1].Kind = "late"
	// v5：跨版本更正一张票据，留下新快照。
	in.Events = append(in.Events, JSONEvent{
		Kind: "correct", Version: "v5",
		Receipt: fmt.Sprintf("r-%s", fmt.Sprintf("c-%06d-a", 3)),
		ReceiptObj: &JSONReceipt{
			ID: "corrected-1", Covered: []string{fmt.Sprintf("c-%06d-a", 3)},
			Source: "ext-3", Branch: "main",
		},
	})

	in.bigSplitCount = splits
	return in
}

// RunBigCase 构建大例并执行两次互不相关的增量重核。
func RunBigCase(n int) (*Engine, *BigCaseReport, error) {
	in := GenerateBigCase(n)
	t0 := time.Now()
	eng, err := Build(in)
	if err != nil {
		return nil, nil, err
	}
	buildMs := time.Since(t0).Milliseconds()

	rep := &BigCaseReport{
		NGoals:      n,
		NConds:      len(eng.nodes),
		NReceipts:   len(eng.receipts),
		NSplits:     in.bigSplitCount,
		BuildMillis: buildMs,
	}

	// 重核 1：main 分支一张普通票据，闭包应只含 1 个组、2 个存活子条件。
	g1 := 42 % n
	rcpt1 := fmt.Sprintf("r-%s", fmt.Sprintf("c-%06d-a", g1))
	r1, err := eng.RevokeDelta(rcpt1, "main")
	if err != nil {
		return nil, nil, err
	}
	rep.Rechecks = append(rep.Rechecks, BigRecheck{
		Label: "普通票据撤销（main，局部闭包）", Receipt: rcpt1,
		Trigger: r1.Stats.TriggerReceipts, ReachedConds: r1.Stats.ReachedConds,
		RecheckedGoals: r1.Stats.RecheckedGoals, RecheckedConds: r1.Stats.RecheckedConds,
		GoalBranchEvals: r1.Stats.GoalBranchEvals, CondBranchEvals: r1.Stats.CondBranchEvals,
		Consistent: r1.Consistent, Changes: len(r1.Changes),
	})

	// 重核 2：一张跨分支共享票据，闭包到达两个分支，但仍是同一小组。
	g2 := 10 % n
	rcpt2 := fmt.Sprintf("rx-%s", fmt.Sprintf("c-%06d-a", g2))
	if _, ok := eng.recName[rcpt2]; !ok {
		// 该组无外部票据时退回到普通票据。
		rcpt2 = fmt.Sprintf("r-%s", fmt.Sprintf("c-%06d-a", g2))
	}
	r2, err := eng.RevokeDelta(rcpt2, allBranches)
	if err != nil {
		return nil, nil, err
	}
	rep.Rechecks = append(rep.Rechecks, BigRecheck{
		Label: "跨分支共享票据撤销（*，双分支闭包）", Receipt: rcpt2,
		Trigger: r2.Stats.TriggerReceipts, ReachedConds: r2.Stats.ReachedConds,
		RecheckedGoals: r2.Stats.RecheckedGoals, RecheckedConds: r2.Stats.RecheckedConds,
		GoalBranchEvals: r2.Stats.GoalBranchEvals, CondBranchEvals: r2.Stats.CondBranchEvals,
		Consistent: r2.Consistent, Changes: len(r2.Changes),
	})

	// 重核 3：与前两者完全无关的远端票据，证明只重查对应票据依赖。
	g3 := n - 1
	rcpt3 := fmt.Sprintf("r-%s", fmt.Sprintf("c-%06d-a", g3))
	r3, err := eng.RevokeDelta(rcpt3, "main")
	if err != nil {
		return nil, nil, err
	}
	rep.Rechecks = append(rep.Rechecks, BigRecheck{
		Label: "远端无关票据撤销（依赖隔离核对）", Receipt: rcpt3,
		Trigger: r3.Stats.TriggerReceipts, ReachedConds: r3.Stats.ReachedConds,
		RecheckedGoals: r3.Stats.RecheckedGoals, RecheckedConds: r3.Stats.RecheckedConds,
		GoalBranchEvals: r3.Stats.GoalBranchEvals, CondBranchEvals: r3.Stats.CondBranchEvals,
		Consistent: r3.Consistent, Changes: len(r3.Changes),
	})

	// 全量重算计时（对照基线）。
	t1 := time.Now()
	full := eng.evaluate("main", eng.finalTick)
	rep.FullEvalMillis = time.Since(t1).Milliseconds()
	if full.Denom.Sign() == 0 {
		return nil, nil, fmt.Errorf("大例全量账单分母异常")
	}
	return eng, rep, nil
}
