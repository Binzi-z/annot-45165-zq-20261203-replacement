package main

import (
	"math/big"
	"os"
	"testing"
)

// TestSample 对 task/sample.json 做手算值核对。
func TestSample(t *testing.T) {
	in, err := LoadInput("task/sample.json")
	if err != nil {
		t.Fatal(err)
	}
	eng, err := Build(in)
	if err != nil {
		t.Fatal(err)
	}

	// v0：c1、c2 各权重 1，分母 2；note-a/note-b 同来源 team-a，c1 只算 1 个独立来源。
	v0 := eng.VersionSnapshot("v0")
	if v0 == nil {
		t.Fatal("缺少 v0 快照")
	}
	b0 := v0.Bills[mainBranch]
	if b0.Denom.Cmp(big.NewRat(2, 1)) != 0 {
		t.Fatalf("v0 分母应为 2，实际 %s", ratStr(b0.Denom))
	}
	if b0.CoveredWeight.Cmp(big.NewRat(1, 1)) != 0 {
		t.Fatalf("v0 一次覆盖应为 1，实际 %s", ratStr(b0.CoveredWeight))
	}
	c1 := b0.Lines[eng.nameToNode["c1"]]
	if len(c1.SourceNames) != 1 || c1.SourceNames[0] != "team-a" {
		t.Fatalf("同源重复未去重: %v", c1.SourceNames)
	}
	if len(c1.ReceiptNames) != 2 {
		t.Fatalf("两张同源票据都应计入有效票据，实际 %v", c1.ReceiptNames)
	}
	if len(b0.MissingMin) != 1 || eng.nodes[b0.MissingMin[0]].Name != "c2" {
		t.Fatalf("最少待复核集合应为 {c2}，实际 %v", b0.MissingMin)
	}

	// v2：c2 拆为 c2-a(2/3)、c2-b(1/3)，note-b 被撤销。
	v2 := eng.VersionSnapshot("v2")
	if v2 == nil {
		t.Fatal("缺少 v2 快照")
	}
	b2 := v2.Bills[mainBranch]
	if b2.Denom.Cmp(big.NewRat(2, 1)) != 0 {
		t.Fatalf("拆分后分母必须守恒为 2，实际 %s", ratStr(b2.Denom))
	}
	c2a := b2.Lines[eng.nameToNode["c2-a"]]
	c2b := b2.Lines[eng.nameToNode["c2-b"]]
	if c2a.Weight.Cmp(big.NewRat(2, 3)) != 0 || c2b.Weight.Cmp(big.NewRat(1, 3)) != 0 {
		t.Fatalf("拆分权重错误: %s / %s", ratStr(c2a.Weight), ratStr(c2b.Weight))
	}
	// c1 上只剩 note-a；撤销 note-b 不改变来源集合（同源），覆盖不丢失。
	if len(c1.SourceNames) != 1 {
		t.Fatalf("撤销同源副本后 c1 仍应有 team-a")
	}
	// 但有效票据数应降为 1。
	c1v2 := b2.Lines[eng.nameToNode["c1"]]
	if len(c1v2.ReceiptNames) != 1 || c1v2.ReceiptNames[0] != "note-a" {
		t.Fatalf("note-b 撤销后应只剩 note-a，实际 %v", c1v2.ReceiptNames)
	}

	// 撤销 note-a（独立来源）应使 c1 覆盖丢失，c2-* 不受影响。
	res, err := eng.RevokeDelta("note-a", "")
	if err != nil {
		t.Fatal(err)
	}
	if !res.Consistent {
		t.Fatal("增量重核与全量重算不一致")
	}
	if len(res.Changes) != 1 || res.Changes[0].CondName != "c1" || !res.Changes[0].LostCover {
		t.Fatalf("撤销 note-a 应仅使 c1 丢失覆盖，实际 %+v", res.Changes)
	}
}

// TestParallelBranches 平行分支 + 共享证据 + 独立来源跨分支约束。
func TestParallelBranches(t *testing.T) {
	in := &Input{
		Branches: []string{"main", "dr"},
		Targets:  []JSONTarget{{ID: "g", Children: []string{"c1"}}},
		Sources: []JSONSource{
			{ID: "ext1", Kind: "external"}, {ID: "ext2", Kind: "external"},
		},
		Receipts: []JSONReceipt{
			// 同一张外部证据被两个分支共享（*）。
			{ID: "shared", Covered: []string{"c1"}, Source: "ext1", Branch: "*"},
			// dr 分支另有一个本地独立来源。
			{ID: "dr-local", Covered: []string{"c1"}, Source: "ext2", Branch: "dr"},
		},
		RequiredSources: map[string]int{"c1": 2},
	}
	eng, err := Build(in)
	if err != nil {
		t.Fatal(err)
	}
	b0 := eng.VersionSnapshot("v0").Bills
	mainLine := b0["main"].Lines[eng.nameToNode["c1"]]
	drLine := b0["dr"].Lines[eng.nameToNode["c1"]]
	if len(mainLine.SourceNames) != 1 || mainLine.CoveredK {
		t.Fatalf("main 只有 1 个独立来源，K=2 不应满足: %v", mainLine.SourceNames)
	}
	if len(drLine.SourceNames) != 2 || !drLine.CoveredK {
		t.Fatalf("dr 应有 2 个独立来源并满足 K: %v", drLine.SourceNames)
	}
	if len(b0["main"].MissingMin) != 1 {
		t.Fatalf("main 的最少未满足集合应包含 c1")
	}
	// 共享证据清单。
	snap := eng.VersionSnapshot("v0")
	shared := eng.sharedEvidenceAcrossBranches(snap)
	if len(shared) != 1 || shared[0].Source != "ext1" || len(shared[0].Branches) != 2 {
		t.Fatalf("跨分支共享证据识别错误: %+v", shared)
	}
	// 撤销共享票据：两个分支同时受影响。
	res, err := eng.RevokeDelta("shared", allBranches)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Consistent {
		t.Fatal("增量/全量不一致")
	}
	hitBranches := map[string]bool{}
	for _, ch := range res.Changes {
		hitBranches[ch.Branch] = true
	}
	if !hitBranches["main"] || !hitBranches["dr"] {
		t.Fatalf("共享票据撤销必须同时打击两个分支，实际 %v", hitBranches)
	}
	crossCheck(t, in, "parallel")
}

// TestSelfAndSameSource 自查不计独立确认；同源复制不增加来源数。
func TestSelfAndSameSource(t *testing.T) {
	in := &Input{
		Targets: []JSONTarget{{ID: "g", Children: []string{"c1"}}},
		Sources: []JSONSource{
			{ID: "self", Kind: "self"}, {ID: "team-a", Kind: "execution"},
		},
		Receipts: []JSONReceipt{
			{ID: "s1", Covered: []string{"c1"}, Source: "self", Kind: "self"},
			{ID: "s2", Covered: []string{"c1"}, Source: "self", Kind: "self"},
			{ID: "a1", Covered: []string{"c1"}, Source: "team-a"},
			{ID: "a2", Covered: []string{"c1"}, Source: "team-a"},
		},
	}
	eng, err := Build(in)
	if err != nil {
		t.Fatal(err)
	}
	line := eng.VersionSnapshot("v0").Bills[mainBranch].Lines[eng.nameToNode["c1"]]
	if !line.CoveredOnce {
		t.Fatal("team-a 应给出一次有效覆盖")
	}
	if len(line.SourceNames) != 1 || line.SourceNames[0] != "team-a" {
		t.Fatalf("自查与同源副本都不能增加独立来源: %v", line.SourceNames)
	}
	if len(line.SelfRejected) != 2 {
		t.Fatalf("两张自查票据都应被拒绝，实际 %v", line.SelfRejected)
	}
	if len(line.ReceiptNames) != 2 {
		t.Fatalf("team-a 两张票据应保留为有效票据: %v", line.ReceiptNames)
	}
	crossCheck(t, in, "self-same-source")
}

// TestSplitConservation 穷举有理拆分：分母守恒、归因守恒、权重精确。
func TestSplitConservation(t *testing.T) {
	for _, w := range splitWeightEnum() {
		in := &Input{
			Targets: []JSONTarget{{ID: "g", Children: []string{"c1", "c2"}}},
			Sources: []JSONSource{{ID: "team-a", Kind: "execution"}},
			Receipts: []JSONReceipt{
				{ID: "r1", Covered: []string{"c1"}, Source: "team-a"},
				{ID: "r2", Covered: []string{"c2"}, Source: "team-a"},
			},
			Events: []JSONEvent{
				{Kind: "split", Version: "v2", Goal: "c2", Into: []string{"c2-a", "c2-b"}, Weights: w},
			},
		}
		crossCheck(t, in, "split-"+w[0])
		eng, err := Build(in)
		if err != nil {
			t.Fatal(err)
		}
		b2 := eng.VersionSnapshot("v2").Bills[mainBranch]
		if b2.Denom.Cmp(big.NewRat(2, 1)) != 0 {
			t.Fatalf("拆分分母不守恒: %s", ratStr(b2.Denom))
		}
		// c1 与 c2 都被 team-a 覆盖：归因回填到初始条件应各为 1。
		attr := eng.backAttribute(b2Snapshot(eng))
		if attr["c1"].Cmp(big.NewRat(1, 1)) != 0 || attr["c2"].Cmp(big.NewRat(1, 1)) != 0 {
			t.Fatalf("归因回填错误: c1=%s c2=%s", ratStr(attr["c1"]), ratStr(attr["c2"]))
		}
	}
}

func b2Snapshot(eng *Engine) *Snapshot { return eng.VersionSnapshot("v2") }

// TestSplitOrderIndependence 拆并顺序变化不影响最终分母与权重。
func TestSplitOrderIndependence(t *testing.T) {
	mk := func(events []JSONEvent) *Input {
		return &Input{
			Targets:  []JSONTarget{{ID: "g", Children: []string{"c1", "c2", "c3"}}},
			Sources:  []JSONSource{{ID: "team-a", Kind: "execution"}},
			Receipts: []JSONReceipt{{ID: "r", Covered: []string{"c1", "c2", "c3"}, Source: "team-a"}},
			Events:   events,
		}
	}
	orderA := []JSONEvent{
		{Kind: "split", Version: "v2", Goal: "c1", Into: []string{"c1-a", "c1-b"}, Weights: []string{"1/2", "1/2"}},
		{Kind: "split", Version: "v3", Goal: "c2", Into: []string{"c2-a", "c2-b"}, Weights: []string{"1/3", "2/3"}},
	}
	orderB := []JSONEvent{
		{Kind: "split", Version: "v2", Goal: "c2", Into: []string{"c2-a", "c2-b"}, Weights: []string{"1/3", "2/3"}},
		{Kind: "split", Version: "v3", Goal: "c1", Into: []string{"c1-a", "c1-b"}, Weights: []string{"1/2", "1/2"}},
	}
	engA, _ := Build(mk(orderA))
	engB, _ := Build(mk(orderB))
	ba := engA.VersionSnapshot("v3").Bills[mainBranch]
	bb := engB.VersionSnapshot("v3").Bills[mainBranch]
	if ba.Denom.Cmp(bb.Denom) != 0 || ba.Denom.Cmp(big.NewRat(3, 1)) != 0 {
		t.Fatalf("拆并顺序变化导致分母差异: %s vs %s", ratStr(ba.Denom), ratStr(bb.Denom))
	}
	for name := range map[string]bool{"c1-a": true, "c1-b": true, "c2-a": true, "c2-b": true, "c3": true} {
		wa := ba.Lines[engA.nameToNode[name]].Weight
		wb := bb.Lines[engB.nameToNode[name]].Weight
		if wa.Cmp(wb) != 0 {
			t.Fatalf("条件 %s 权重随拆并顺序漂移: %s vs %s", name, ratStr(wa), ratStr(wb))
		}
	}
}

// TestMergeConservation 合并后分母守恒、归因不重复记账。
func TestMergeConservation(t *testing.T) {
	in := &Input{
		Targets: []JSONTarget{{ID: "g", Children: []string{"c1", "c2"}}},
		Sources: []JSONSource{
			{ID: "team-a", Kind: "execution"}, {ID: "ext1", Kind: "external"},
		},
		Receipts: []JSONReceipt{
			{ID: "r1", Covered: []string{"c1"}, Source: "team-a"},
			{ID: "r2", Covered: []string{"c2"}, Source: "ext1"},
		},
		Events: []JSONEvent{
			{Kind: "merge", Version: "v2", From: []string{"c1", "c2"}, Into: []string{"c12"},
				Weights: []string{"1", "1"}},
		},
	}
	crossCheck(t, in, "merge")
	eng, err := Build(in)
	if err != nil {
		t.Fatal(err)
	}
	b2 := eng.VersionSnapshot("v2").Bills[mainBranch]
	if b2.Denom.Cmp(big.NewRat(2, 1)) != 0 {
		t.Fatalf("合并后分母应守恒为 2，实际 %s", ratStr(b2.Denom))
	}
	attr := eng.backAttribute(eng.VersionSnapshot("v2"))
	if attr["c1"].Cmp(big.NewRat(1, 1)) != 0 || attr["c2"].Cmp(big.NewRat(1, 1)) != 0 {
		t.Fatalf("merge 归因重复或丢失: c1=%s c2=%s", ratStr(attr["c1"]), ratStr(attr["c2"]))
	}
}

// TestLateValidation 迟到验证不改写历史快照，只在到达后生效。
func TestLateValidation(t *testing.T) {
	in := &Input{
		Targets: []JSONTarget{{ID: "g", Children: []string{"c1"}}},
		Sources: []JSONSource{{ID: "ext1", Kind: "external"}},
		Events: []JSONEvent{
			{Kind: "signoff", Version: "v1", Signed: map[string]string{"c1": "0"}},
			{Kind: "late", Version: "v2",
				ReceiptObj: &JSONReceipt{ID: "late-1", Covered: []string{"c1"}, Source: "ext1"}},
		},
	}
	eng, err := Build(in)
	if err != nil {
		t.Fatal(err)
	}
	v1 := eng.VersionSnapshot("v1").Bills[mainBranch]
	if v1.CoveredWeight.Sign() != 0 {
		t.Fatal("迟到票据不得在 v1 生效")
	}
	v2 := eng.VersionSnapshot("v2").Bills[mainBranch]
	if v2.CoveredWeight.Cmp(big.NewRat(1, 1)) != 0 {
		t.Fatal("迟到票据应在 v2 生效")
	}
	crossCheck(t, in, "late")
}

// TestSignoffConservation 历史签收按当时口径严格守恒，错误声明必须被拒。
func TestSignoffConservation(t *testing.T) {
	good := &Input{
		Targets: []JSONTarget{{ID: "g", Children: []string{"c1", "c2"}}},
		Sources: []JSONSource{{ID: "team-a", Kind: "execution"}},
		Receipts: []JSONReceipt{
			{ID: "r1", Covered: []string{"c1"}, Source: "team-a"},
		},
		Events: []JSONEvent{
			{Kind: "split", Version: "v2", Goal: "c2", Into: []string{"c2-a", "c2-b"},
				Weights: []string{"2/3", "1/3"}},
			// 只有 c1 被覆盖，按当时口径回填：c1=1，c2=0。
			{Kind: "signoff", Version: "v3", Signed: map[string]string{"c1": "1", "c2": "0"}},
		},
	}
	eng, err := Build(good)
	if err != nil {
		t.Fatalf("正确签收应通过: %v", err)
	}
	if len(eng.signoffs) != 1 {
		t.Fatal("应留下 1 个签收快照")
	}

	bad := *good
	bad.Events = []JSONEvent{
		{Kind: "split", Version: "v2", Goal: "c2", Into: []string{"c2-a", "c2-b"},
			Weights: []string{"2/3", "1/3"}},
		{Kind: "signoff", Version: "v3", Signed: map[string]string{"c1": "1/2", "c2": "0"}},
	}
	if _, err := Build(&bad); err == nil {
		t.Fatal("与归因不一致的签收声明必须报错")
	}
}

// TestCorrectSnapshot 跨版本更正：旧票据失效、新快照生成、历史快照不变。
func TestCorrectSnapshot(t *testing.T) {
	in := &Input{
		Targets: []JSONTarget{{ID: "g", Children: []string{"c1"}}},
		Sources: []JSONSource{
			{ID: "team-a", Kind: "execution"}, {ID: "ext1", Kind: "external"},
		},
		Receipts: []JSONReceipt{{ID: "old", Covered: []string{"c1"}, Source: "team-a"}},
		Events: []JSONEvent{
			{Kind: "signoff", Version: "v1", Signed: map[string]string{"c1": "1"}},
			{Kind: "correct", Version: "v2", Receipt: "old",
				ReceiptObj: &JSONReceipt{ID: "new", Covered: []string{"c1"}, Source: "ext1"}},
		},
	}
	eng, err := Build(in)
	if err != nil {
		t.Fatal(err)
	}
	v1 := eng.VersionSnapshot("v1").Bills[mainBranch].Lines[eng.nameToNode["c1"]]
	if len(v1.SourceNames) != 1 || v1.SourceNames[0] != "team-a" {
		t.Fatal("v1 历史快照必须保留旧来源 team-a")
	}
	v2 := eng.VersionSnapshot("v2").Bills[mainBranch].Lines[eng.nameToNode["c1"]]
	if len(v2.SourceNames) != 1 || v2.SourceNames[0] != "ext1" {
		t.Fatalf("v2 更正后应只认 ext1，实际 %v", v2.SourceNames)
	}
	oldR := eng.receipts[eng.recName["old"]]
	if !eng.receiptActiveAt(oldR, mainBranch, eng.verTick["v1"]) {
		t.Fatal("v1 期末旧票据仍应有效（更正发生在 v2）")
	}
	if eng.receiptActiveAt(oldR, mainBranch, eng.finalTick) {
		t.Fatal("最终 tick 旧票据应已因更正而失效")
	}
	crossCheck(t, in, "correct")
}

// TestBranchLocalWithdraw 多来源分别在不同分支撤回。
func TestBranchLocalWithdraw(t *testing.T) {
	in := &Input{
		Branches: []string{"main", "dr"},
		Targets:  []JSONTarget{{ID: "g", Children: []string{"c1"}}},
		Sources: []JSONSource{
			{ID: "ext1", Kind: "external"}, {ID: "ext2", Kind: "external"},
		},
		Receipts: []JSONReceipt{
			{ID: "r-main", Covered: []string{"c1"}, Source: "ext1", Branch: "main"},
			{ID: "r-dr", Covered: []string{"c1"}, Source: "ext2", Branch: "dr"},
		},
		Events: []JSONEvent{
			{Kind: "withdraw", Version: "v2", Branch: "main", Receipt: "r-main"},
		},
	}
	eng, err := Build(in)
	if err != nil {
		t.Fatal(err)
	}
	v2 := eng.VersionSnapshot("v2").Bills
	if v2["main"].Lines[eng.nameToNode["c1"]].CoveredOnce {
		t.Fatal("main 分支撤销后不应再覆盖")
	}
	if !v2["dr"].Lines[eng.nameToNode["c1"]].CoveredOnce {
		t.Fatal("dr 分支票据不受 main 局部撤销影响")
	}
	crossCheck(t, in, "branch-withdraw")
}

// TestExhaustiveReceipts 对票据子集做小规模独立穷举，
// 覆盖平行分支、同源重复、自查与拆分结构，引擎与 oracle 全量对账。
func TestExhaustiveReceipts(t *testing.T) {
	if testing.Short() {
		t.Skip("short 模式跳过穷举")
	}
	branches := []string{"main", "dr"}
	specs := append(enumReceipts("c1", branches), enumReceipts("c2", branches)...)
	// 控制规模：取来源轴的代表票据，子集枚举 2^10。
	var picked []receiptSpec
	for _, sp := range specs {
		if sp.cond == "c1" || sp.source == "team-a" || sp.source == "self" {
			picked = append(picked, sp)
		}
	}
	if len(picked) > 10 {
		picked = picked[:10]
	}
	count := 0
	for mask := 0; mask < 1<<len(picked); mask++ {
		var chosen []receiptSpec
		for i := range picked {
			if mask&(1<<i) != 0 {
				chosen = append(chosen, picked[i])
			}
		}
		in := genBaseWorld(genFlags{branches: branches})
		in.Receipts = specsToReceipts(chosen)
		in.Events = []JSONEvent{
			{Kind: "split", Version: "v2", Goal: "c2", Into: []string{"c2-a", "c2-b"},
				Weights: []string{"2/3", "1/3"}},
		}
		crossCheck(t, in, "exhaustive")
		count++
	}
	t.Logf("穷举实例数: %d", count)
}

// TestExhaustiveWithdrawCombinations 多来源在不同分支撤回的组合枚举。
func TestExhaustiveWithdrawCombinations(t *testing.T) {
	receipts := []JSONReceipt{
		{ID: "r1", Covered: []string{"c1"}, Source: "ext1", Branch: "main"},
		{ID: "r2", Covered: []string{"c1"}, Source: "ext2", Branch: "dr"},
		{ID: "r3", Covered: []string{"c1"}, Source: "human1", Branch: "*"},
	}
	ids := []string{"r1", "r2", "r3"}
	branchOf := map[string]string{"r1": "main", "r2": "dr", "r3": allBranches}
	for mask := 0; mask < 1<<len(ids); mask++ {
		in := &Input{
			Branches: []string{"main", "dr"},
			Targets:  []JSONTarget{{ID: "g", Children: []string{"c1"}}},
			Sources: []JSONSource{
				{ID: "ext1", Kind: "external"}, {ID: "ext2", Kind: "external"},
				{ID: "human1", Kind: "human"},
			},
			Receipts: receipts,
		}
		var evs []JSONEvent
		for i, id := range ids {
			if mask&(1<<i) != 0 {
				evs = append(evs, JSONEvent{Kind: "withdraw", Version: "v2",
					Branch: branchOf[id], Receipt: id})
			}
		}
		in.Events = evs
		crossCheck(t, in, "withdraw-combo")
	}
}

func TestMain(m *testing.M) {
	os.Exit(m.Run())
}

// TestBigCaseScaled 用缩小规模跑大例同一路径，断言增量重核只触及个位数组/条件。
func TestBigCaseScaled(t *testing.T) {
	if testing.Short() {
		t.Skip("short 模式跳过大例")
	}
	const n = 3000
	eng, rep, err := RunBigCase(n)
	if err != nil {
		t.Fatal(err)
	}
	if rep.NGoals != n {
		t.Fatalf("目标组数不符: %d", rep.NGoals)
	}
	// 每个版本快照的分母都必须守恒为初始分母（n 组 × 2 条件 × 权重 1）。
	wantDenom := big.NewRat(int64(2*n), 1)
	for _, ver := range eng.versions {
		for _, br := range eng.branches {
			if d := eng.VersionSnapshot(ver).Bills[br].Denom; d.Cmp(wantDenom) != 0 {
				t.Fatalf("版本 %s 分支 %s 分母不守恒: %s != %s", ver, br, ratStr(d), ratStr(wantDenom))
			}
		}
	}
	for _, rc := range rep.Rechecks {
		if !rc.Consistent {
			t.Fatalf("重核 %s 增量/全量不一致", rc.Label)
		}
		if rc.RecheckedGoals > 2 || rc.RecheckedConds > 4 {
			t.Fatalf("重核 %s 范围超出依赖闭包: 组=%d 条件=%d",
				rc.Label, rc.RecheckedGoals, rc.RecheckedConds)
		}
		if rc.ReachedConds != 1 {
			t.Fatalf("单票据闭包应只到 1 个登记条件，实际 %d", rc.ReachedConds)
		}
	}
}
