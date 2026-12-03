package main

import (
	"encoding/json"
	"fmt"
	"os"
)

// LoadInput 读取并解析输入 JSON。
func LoadInput(path string) (*Input, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var in Input
	if err := json.Unmarshal(b, &in); err != nil {
		return nil, fmt.Errorf("解析 %s 失败: %w", path, err)
	}
	return &in, nil
}

func parseSourceKind(s string) (sourceKind, error) {
	switch s {
	case "", "execution":
		return srcExecution, nil
	case "external":
		return srcExternal, nil
	case "human":
		return srcHuman, nil
	case "self":
		return srcSelf, nil
	default:
		return 0, fmt.Errorf("未知来源类型 %q", s)
	}
}

func (in *Input) sourceKindOf(name string) sourceKind {
	for _, s := range in.Sources {
		if s.ID == name {
			k, _ := parseSourceKind(s.Kind)
			return k
		}
	}
	// 未声明的来源按命名约定识别自查，其余视为执行组。
	if name == "self" || name == "self-check" {
		return srcSelf
	}
	return srcExecution
}

func receiptKindFromSource(k sourceKind) receiptKind {
	switch k {
	case srcExternal:
		return kindExternal
	case srcHuman:
		return kindHuman
	case srcSelf:
		return kindSelf
	default:
		return kindExecution
	}
}

func parseReceiptKind(s string) (receiptKind, error) {
	switch s {
	case "external":
		return kindExternal, nil
	case "human":
		return kindHuman, nil
	case "self":
		return kindSelf, nil
	case "execution", "":
		return kindExecution, nil
	default:
		return 0, fmt.Errorf("未知回执类型 %q", s)
	}
}

// normalize 把样例里的 revisions/revision 折算成统一事件流，并补齐默认分支。
// 显式 events 与折算事件合并后按版本号排序，同版本保持输入顺序。
func (in *Input) normalize() ([]JSONEvent, []string, error) {
	var events []JSONEvent
	events = append(events, in.Events...)

	usedVersions := map[string]bool{}
	for _, e := range in.Events {
		usedVersions[e.Version] = true
	}

	// 复数 revisions：无权重声明时均分；若单数 revision.split 已显式声明
	// 同一 goal 的权重，则不再生成默认均分事件，避免重复拆分冲突。
	explicitSplit := map[string]bool{}
	if in.Revision != nil && in.Revision.Split != nil {
		explicitSplit[in.Revision.Split.Goal] = true
	}
	for i, rev := range in.Revisions {
		if explicitSplit[rev.Old] {
			continue
		}
		ver := "v2"
		if in.Revision != nil && in.Revision.Version != "" && i == 0 {
			ver = in.Revision.Version
		}
		w := make([]string, len(rev.New))
		n := len(rev.New)
		for j := range w {
			w[j] = fmt.Sprintf("1/%d", n)
		}
		events = append(events, JSONEvent{
			Kind: "split", Version: ver, Goal: rev.Old, Into: rev.New, Weights: w,
		})
	}

	// 单数 revision：带显式 split 权重和 withdraw 清单。
	if in.Revision != nil {
		ver := in.Revision.Version
		if ver == "" {
			ver = "v2"
		}
		if sp := in.Revision.Split; sp != nil {
			if len(sp.Weights) != 0 {
				goal := sp.Goal
				// 找到该 goal 对应的新条件名（优先 revisions 声明）。
				var into []string
				for _, rev := range in.Revisions {
					if rev.Old == goal {
						into = rev.New
						break
					}
				}
				if len(into) != len(sp.Weights) {
					return nil, nil, fmt.Errorf("revision.split 权重数与拆分结果不一致")
				}
				events = append(events, JSONEvent{
					Kind: "split", Version: ver, Goal: goal, Into: into, Weights: sp.Weights,
				})
			}
		}
		for _, rcpt := range in.Revision.Withdraw {
			events = append(events, JSONEvent{
				Kind: "withdraw", Version: ver, Receipt: rcpt,
			})
		}
	}

	branches := in.Branches
	if len(branches) == 0 {
		branches = []string{mainBranch}
	}
	return events, branches, nil
}
