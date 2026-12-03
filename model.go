package main

// 输入模型：JSON 是 task/sample.json 的超集。
//
// 顶层 targets 描述目标树（目标 -> 子条件）；receipts 是初始票据台账；
// events 给出带版本号/分支的事件流（拆分、合并、签收、撤销、迟到回执、更正）。
// 为兼容样例，revisions/revision（单数）会在装载阶段折算成等价事件。

import "math/big"

// ---------- JSON 输入 ----------

type Input struct {
	Targets  []JSONTarget  `json:"targets"`
	Receipts []JSONReceipt `json:"receipts"`
	Sources  []JSONSource  `json:"sources,omitempty"`
	Branches []string      `json:"branches,omitempty"` // 默认只有 main
	Events   []JSONEvent   `json:"events,omitempty"`
	// 每个子条件要求的最少独立来源数 K；缺省为 1。
	RequiredSources map[string]int `json:"requiredSources,omitempty"`
	// 样例兼容字段
	Revisions []JSONRevision   `json:"revisions,omitempty"`
	Revision  *JSONRevisionBag `json:"revision,omitempty"`

	// 内部统计（不参与 JSON 序列化）
	bigSplitCount int `json:"-"`
}

type JSONTarget struct {
	ID       string   `json:"id"`
	Children []string `json:"children"`
	// 可选：目标组权重（默认 1），子条件权重（默认均分）
	Weight          string   `json:"weight,omitempty"`
	ChildrenWeights []string `json:"childWeights,omitempty"`
}

type JSONReceipt struct {
	ID       string   `json:"id"`
	Covered  []string `json:"covered"` // 仅这些明确覆盖的子条件可记分
	Source   string   `json:"source"`
	Kind     string   `json:"kind,omitempty"` // external | human | execution | self，默认 execution
	Branch   string   `json:"branch,omitempty"`
	Version  string   `json:"version,omitempty"`  // 到达版本（迟到验证用）
	Corrects string   `json:"corrects,omitempty"` // 跨版本更正：被替换的旧票据
}

type JSONSource struct {
	ID   string `json:"id"`
	Kind string `json:"kind"` // external | human | execution | self
}

type JSONEvent struct {
	Kind       string            `json:"kind"` // split | merge | signoff | withdraw | late | correct
	Version    string            `json:"version"`
	Branch     string            `json:"branch,omitempty"`
	Goal       string            `json:"goal,omitempty"` // split/merge 操作的旧条件
	Old        string            `json:"old,omitempty"`
	From       []string          `json:"from,omitempty"`       // merge 的多个来源条件
	Into       []string          `json:"into,omitempty"`       // 新条件
	Weights    []string          `json:"weights,omitempty"`    // 有理数；split 须和为 1
	Receipt    string            `json:"receipt,omitempty"`    // withdraw/late/correct 指向的票据
	ReceiptObj *JSONReceipt      `json:"receiptObj,omitempty"` // late/correct 携带的新票据
	Signed     map[string]string `json:"signed,omitempty"`     // signoff 声明的历史口径（条件 -> 比例）
}

type JSONRevision struct {
	Old string   `json:"old"`
	New []string `json:"new"`
}

// JSONRevisionBag 对应样例里的 "revision" 单数对象。
type JSONRevisionBag struct {
	Version  string         `json:"version"`
	Split    *JSONSplitDecl `json:"split,omitempty"`
	Withdraw []string       `json:"withdraw,omitempty"`
}

type JSONSplitDecl struct {
	Goal    string   `json:"goal"`
	Weights []string `json:"weights"`
}

// ---------- 内部模型（字符串 ID 仅在 I/O 层出现，引擎内转整数 ID） ----------

type nodeKind int

const (
	kindGoal nodeKind = iota
	kindCond
)

// Node 是目标或子条件的血缘节点。
type Node struct {
	ID     int
	Name   string
	Kind   nodeKind
	Weight *big.Rat // 条件权重；目标节点权重不参与分母
	GoalID int      // 所属目标组（合并时归并到其中一个祖先组）
	// 血缘：按时间顺序追加
	Out []*Edge // 旧 -> 新（split/merge）
	In  []*Edge
}

// Edge 记录一次拆并。Frac 是父条件的该条边占比：
// split 时各边 Frac 之和为 1；merge 时多条边汇入同一子节点。
type Edge struct {
	From, To int
	Frac     *big.Rat
	Kind     string // split | merge
	Version  string
	Branch   string
}

type receiptKind int

const (
	kindExecution receiptKind = iota
	kindExternal
	kindHuman
	kindSelf
)

type Receipt struct {
	ID         int
	Name       string
	Source     string
	Kind       receiptKind
	Covered    []int // 票据签发时明确列出的条件（按当时名字解析）
	ArriveTick int
	Branch     string
	Corrects   int // 被其更正的旧票据 ID，-1 表示无
}

type sourceKind int

const (
	srcExecution sourceKind = iota
	srcExternal
	srcHuman
	srcSelf
)

// Withdraw 记录撤销（可按分支局部生效）。
type Withdraw struct {
	ReceiptID int
	Tick      int
	Branch    string // 空串表示全分支撤销
}

// CondChange 是撤销模拟中单个子条件的前后差异。
type CondChange struct {
	GoalName  string
	CondName  string
	Branch    string
	Before    *CondLine
	After     *CondLine
	LostCover bool // 一次有效覆盖丢失
	LostK     bool // K 独立来源不再满足
}
