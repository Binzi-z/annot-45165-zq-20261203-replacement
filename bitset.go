package main

// bitSet 是条件 ID 的紧凑位集：20 万条件仅需约 3KB，
// 相比 map[int]bool 在逐版本快照场景节省两个数量级内存。
type bitSet struct {
	words []uint64
}

func newBitSet(n int) *bitSet {
	return &bitSet{words: make([]uint64, (n+63)/64)}
}

func bitSetFromMap(m map[int]bool, n int) *bitSet {
	b := newBitSet(n)
	for id := range m {
		b.words[id>>6] |= 1 << uint(id&63)
	}
	return b
}

func (b *bitSet) has(id int) bool {
	w := id >> 6
	if w < 0 || w >= len(b.words) {
		return false
	}
	return b.words[w]&(1<<uint(id&63)) != 0
}

// count 返回置位数量（用于账单分母的条件计数核对）。
func (b *bitSet) count() int {
	c := 0
	for _, w := range b.words {
		// 逐位统计，避免引入 math/bits 的额外依赖说明。
		for w != 0 {
			w &= w - 1
			c++
		}
	}
	return c
}
