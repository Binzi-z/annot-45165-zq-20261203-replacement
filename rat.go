package main

// 分母与进度归因全部以有理数记账，禁止浮点，保证拆分/合并/回填严格守恒。

import (
	"fmt"
	"math/big"
	"strings"
)

// parseRat 接受 "2/3"、"1"、"0.25" 等写法。
func parseRat(s string) (*big.Rat, error) {
	s = strings.TrimSpace(s)
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		return nil, fmt.Errorf("无法解析有理数 %q", s)
	}
	return r, nil
}

func ratCopy(r *big.Rat) *big.Rat { return new(big.Rat).Set(r) }

// ratStr 输出最简分数；整数不带分母。
func ratStr(r *big.Rat) string {
	if r == nil {
		return "0"
	}
	if r.IsInt() {
		return r.Num().String()
	}
	return r.Num().String() + "/" + r.Denom().String()
}

// ratFloat 仅用于报告里给人类阅读，不参与任何判定。
func ratFloat(r *big.Rat) float64 {
	f, _ := r.Float64()
	return f
}

func ratAdd(a, b *big.Rat) *big.Rat {
	if a == nil {
		a = new(big.Rat)
	}
	if b == nil {
		b = new(big.Rat)
	}
	return new(big.Rat).Add(a, b)
}

func ratZero() *big.Rat { return new(big.Rat) }
