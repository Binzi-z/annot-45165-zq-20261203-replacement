package main

import (
	"math/big"
	"testing"
)

// 本文件只在测试中使用：确定性生成小规模世界，覆盖任务要求的全部枚举轴。
// 生成器本身不依赖引擎的任何判定函数，只产出 Input。

type genFlags struct {
	branches     []string
	splitWeights [][]string // 拆分权重枚举
	merge        bool
	late         bool
	correct      bool
	withdrawSelf bool // 撤销同源副本之一
	kSource      int
}

// genBaseWorld 生成两条件目标 + 给定来源宇宙的票据矩阵。
func genBaseWorld(flags genFlags) *Input {
	in := &Input{
		Branches: flags.branches,
		Targets: []JSONTarget{{
			ID: "goal-a", Children: []string{"c1", "c2"},
		}},
		Sources: []JSONSource{
			{ID: "team-a", Kind: "execution"},
			{ID: "team-b", Kind: "execution"},
			{ID: "ext1", Kind: "external"},
			{ID: "human1", Kind: "human"},
			{ID: "self", Kind: "self"},
		},
	}
	if flags.kSource > 1 {
		in.RequiredSources = map[string]int{"c1": flags.kSource, "c2": flags.kSource}
	}
	return in
}

// receiptSpec 描述一张待枚举票据。
type receiptSpec struct {
	id, source, cond, branch string
	self                     bool
}

func enumReceipts(cond string, branches []string) []receiptSpec {
	sources := []struct {
		name string
		self bool
	}{
		{"team-a", false}, {"team-b", false}, {"ext1", false}, {"human1", false}, {"self", true},
	}
	scopes := append([]string{""}, branches...) // "" = main 默认
	var specs []receiptSpec
	idx := 0
	for _, s := range sources {
		for _, sc := range scopes {
			specs = append(specs, receiptSpec{
				id:     "r-" + cond + "-" + s.name + "-" + itoa(idx),
				source: s.name, cond: cond, branch: sc, self: s.self,
			})
			idx++
			// 同源副本：同来源再开一张票据，只能去重，不能算独立确认。
			specs = append(specs, receiptSpec{
				id:     "r-" + cond + "-" + s.name + "-dup-" + itoa(idx),
				source: s.name, cond: cond, branch: sc, self: s.self,
			})
			idx++
		}
	}
	return specs
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b []byte
	for i > 0 {
		b = append([]byte{byte('0' + i%10)}, b...)
		i /= 10
	}
	return string(b)
}

func specsToReceipts(specs []receiptSpec) []JSONReceipt {
	var out []JSONReceipt
	for _, sp := range specs {
		kind := "execution"
		if sp.self {
			kind = "self"
		} else if sp.source == "ext1" {
			kind = "external"
		} else if sp.source == "human1" {
			kind = "human"
		}
		out = append(out, JSONReceipt{
			ID: sp.id, Covered: []string{sp.cond}, Source: sp.source,
			Kind: kind, Branch: sp.branch,
		})
	}
	return out
}

// splitWeightEnum 覆盖均分、非均分、含大数分母三类有理拆分。
func splitWeightEnum() [][]string {
	return [][]string{
		{"1/2", "1/2"},
		{"2/3", "1/3"},
		{"1/4", "3/4"},
		{"7/11", "4/11"},
	}
}

// ---------- 引擎 vs oracle 逐字段核对 ----------

func crossCheck(t *testing.T, in *Input, label string) {
	eng, err := Build(in)
	if err != nil {
		t.Fatalf("%s: 引擎构建失败: %v", label, err)
	}
	// 版本边界数 = 去重版本数 + 初始态。
	verCount := len(eng.versions)
	for ord := 0; ord < verCount; ord++ {
		w, err := oracleReplay(in, ord)
		if err != nil {
			t.Fatalf("%s: oracle 重放失败 ord=%d: %v", label, ord, err)
		}
		snap := eng.VersionSnapshot(eng.versions[ord])
		if snap == nil {
			t.Fatalf("%s: 缺少版本快照 %s", label, eng.versions[ord])
		}
		for _, branch := range eng.branches {
			bill := snap.Bills[branch]
			oe := w.eval(branch)

			// 分母：引擎 == oracle == 初始分母（守恒）。
			od := w.denom(branch)
			if bill.Denom.Cmp(od) != 0 {
				t.Fatalf("%s ord=%d branch=%s 分母不一致 engine=%s oracle=%s",
					label, ord, branch, ratStr(bill.Denom), ratStr(od))
			}
			initD := w.initialDenom()
			if od.Cmp(initD) != 0 {
				t.Fatalf("%s ord=%d branch=%s 分母不守恒 now=%s init=%s",
					label, ord, branch, ratStr(od), ratStr(initD))
			}

			// 存活条件集合一致。
			if len(bill.Lines) != len(w.alive[branch]) {
				t.Fatalf("%s ord=%d branch=%s 存活条件数不一致", label, ord, branch)
			}
			for cond, ores := range oe {
				line := bill.Lines[eng.nameToNode[cond]]
				if line == nil {
					t.Fatalf("%s ord=%d branch=%s 条件 %s 引擎缺失", label, ord, branch, cond)
				}
				if !sameStringSet(line.SourceNames, sortedKeys(ores.sources)) {
					t.Fatalf("%s ord=%d branch=%s cond=%s 来源集合不一致 engine=%v oracle=%v",
						label, ord, branch, cond, line.SourceNames, sortedKeys(ores.sources))
				}
				if !sameStringSet(line.ReceiptNames, sortedKeys(ores.receipts)) {
					t.Fatalf("%s ord=%d branch=%s cond=%s 有效票据集合不一致 engine=%v oracle=%v",
						label, ord, branch, cond, line.ReceiptNames, sortedKeys(ores.receipts))
				}
				wantOnce := len(ores.sources) >= 1
				wantK := len(ores.sources) >= w.need(cond)
				if line.CoveredOnce != wantOnce || line.CoveredK != wantK {
					t.Fatalf("%s ord=%d branch=%s cond=%s 覆盖标志不一致", label, ord, branch, cond)
				}
				if line.Weight.Cmp(w.weights[cond]) != 0 {
					t.Fatalf("%s ord=%d branch=%s cond=%s 权重不一致 %s vs %s",
						label, ord, branch, cond, ratStr(line.Weight), ratStr(w.weights[cond]))
				}
			}

			// 回填归因：引擎反向 DFS 与 oracle 反向迭代必须逐项相等，
			// 且每分支归因总和恰等于该分支一次覆盖权重。
			engAttr := eng.backAttribute(snap, branch)
			oraAttr := w.attribute(branch, oe)
			allInit := map[string]bool{}
			for k := range engAttr {
				allInit[k] = true
			}
			for k := range oraAttr {
				allInit[k] = true
			}
			sumEng, sumOra := new(big.Rat), new(big.Rat)
			for name := range allInit {
				a := engAttr[name]
				if a == nil {
					a = new(big.Rat)
				}
				b := oraAttr[name]
				if b == nil {
					b = new(big.Rat)
				}
				if a.Cmp(b) != 0 {
					t.Fatalf("%s ord=%d branch=%s 归因不一致 %s engine=%s oracle=%s",
						label, ord, branch, name, ratStr(a), ratStr(b))
				}
				sumEng.Add(sumEng, a)
				sumOra.Add(sumOra, b)
				// 任一初始条件的归因不得超过其初始权重。
				if a.Cmp(w.weights[name]) > 0 {
					t.Fatalf("%s ord=%d branch=%s 归因 %s 超过初始权重", label, ord, branch, name)
				}
			}
			if sumEng.Cmp(bill.CoveredWeight) != 0 {
				t.Fatalf("%s ord=%d branch=%s 归因总和 %s != 一次覆盖权重 %s",
					label, ord, branch, ratStr(sumEng), ratStr(bill.CoveredWeight))
			}
			if sumOra.Cmp(sumEng) != 0 {
				t.Fatalf("%s ord=%d branch=%s 两套归因总和不一致", label, ord, branch)
			}
		}
	}
}
