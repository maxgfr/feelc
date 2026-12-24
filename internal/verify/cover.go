package verify

import (
	"math/bits"
	"sort"
	"strings"

	"github.com/maxgfr/feelc/internal/decimal"
	"github.com/maxgfr/feelc/internal/ir"
)

// column tells which rules accept each witness of an input column. Testing every cell on every point costs
// the square of the size of the table; a cell accepts one or two runs of the sorted witnesses, whose ends a
// binary search finds.
type column struct {
	witnesses []ir.Value
	order     []int    // the witnesses in ascending order
	words     int      // length of a set of rules, one bit each
	rules     []uint64 // the set of rules of each witness, one after the other
}

// newColumn reads the cells at idx, more than one when the input is written in several columns: all of them
// have to accept its value.
func newColumn(witnesses []ir.Value, rules []ir.Rule, idx ...int) (*column, error) {
	c := &column{witnesses: witnesses, order: make([]int, len(witnesses)), words: (len(rules) + 63) / 64}
	c.rules = make([]uint64, c.words*len(witnesses))
	for i := range c.order {
		c.order[i] = i
	}
	sort.SliceStable(c.order, func(i, j int) bool { return compare(c.at(i), c.at(j)) < 0 })
	steps := make([]int, len(witnesses)+1)
	for r := range rules {
		for i, col := range idx {
			clear(steps)
			if err := c.accept(rules[r].Conds[col], steps); err != nil {
				return nil, err
			}
			n, bit := 0, uint64(1)<<(r%64)
			for k, w := range c.order {
				if n += steps[k]; n > 0 && i == 0 {
					c.rules[w*c.words+r/64] |= bit
				} else if n == 0 {
					c.rules[w*c.words+r/64] &^= bit
				}
			}
		}
	}
	return c, nil
}

// at returns the i-th witness in ascending order.
func (c *column) at(i int) ir.Value { return c.witnesses[c.order[i]] }

// accept adds one to steps where a run of accepted witnesses starts and takes one where it ends, in ascending
// order: a witness is accepted when the sum up to it is positive. The result is the one of ir.MatchCell.
func (c *column) accept(ct ir.CellTest, steps []int) error {
	n := len(c.order)
	run := func(from, to int) {
		if from < to {
			steps[from]++
			steps[to]--
		}
	}
	if ct.Op == ir.OpInSet && !ct.Negate {
		for _, sub := range ct.Sub {
			if err := c.accept(sub, steps); err != nil {
				return err
			}
		}
		return nil
	}
	if ct.Op == ir.OpInSet && c.comparable(c.at(0)) {
		in := make([]int, n+1)
		ct.Negate = false
		if err := c.accept(ct, in); err != nil {
			return err
		}
		sum := 0
		for i := range n {
			if sum += in[i]; sum == 0 {
				run(i, i+1)
			}
		}
		return nil
	}

	from, to, negate := 0, n, ct.Negate
	below := func(v ir.Value) int { return sort.Search(n, func(i int) bool { return compare(c.at(i), v) >= 0 }) }
	upTo := func(v ir.Value) int { return sort.Search(n, func(i int) bool { return compare(c.at(i), v) > 0 }) }
	number := ct.A.Tag == ir.TagNumber
	switch {
	case ct.Op == ir.OpAny && !negate:
	case !c.comparable(ct.A):
		return c.acceptEach(ct, run)
	case ct.Op == ir.OpEq:
		from, to = below(ct.A), upTo(ct.A)
	case ct.Op == ir.OpNe:
		from, to, negate = below(ct.A), upTo(ct.A), !negate
	case ct.Op == ir.OpLt && number:
		to = below(ct.A)
	case ct.Op == ir.OpLe && number:
		to = upTo(ct.A)
	case ct.Op == ir.OpGt && number:
		from = upTo(ct.A)
	case ct.Op == ir.OpGe && number:
		from = below(ct.A)
	case ct.Op == ir.OpInRange && number && ct.B.Tag == ir.TagNumber:
		from, to = below(ct.A), upTo(ct.B)
		if ct.AOpen {
			from = upTo(ct.A)
		}
		if ct.BOpen {
			to = below(ct.B)
		}
	default:
		return c.acceptEach(ct, run)
	}
	if !negate {
		run(from, to)
		return nil
	}
	if from >= to {
		from, to = n, n
	}
	run(0, from)
	run(to, n)
	return nil
}

// acceptEach asks ir.MatchCell for every witness: the way that has an answer for everything.
func (c *column) acceptEach(ct ir.CellTest, run func(from, to int)) error {
	for i := range c.order {
		ok, err := ir.MatchCell(ct, c.at(i))
		if err != nil {
			return err
		}
		if ok {
			run(i, i+1)
		}
	}
	return nil
}

// comparable reports whether v has a place among the witnesses, which are all of one type.
func (c *column) comparable(v ir.Value) bool {
	switch v.Tag {
	case ir.TagNumber, ir.TagString, ir.TagBool:
		return v.Tag == c.at(0).Tag
	}
	return false
}

func compare(a, b ir.Value) int {
	switch {
	case a.Tag != b.Tag:
		return int(a.Tag) - int(b.Tag)
	case a.Tag == ir.TagNumber:
		return decimal.Cmp(a.Num, b.Num)
	case a.Tag == ir.TagString:
		return strings.Compare(a.Str, b.Str)
	case a.Bool == b.Bool:
		return 0
	case b.Bool:
		return -1
	}
	return 1
}

// eachPoint calls fn with every point of the grid and the rules that accept it, in order. Both slices are
// only valid during the call.
func eachPoint(cols []*column, rules int, fn func(point []ir.Value, covering []int)) {
	idx := make([]int, len(cols)) // no column: one point, the empty one
	point := make([]ir.Value, len(cols))
	set := make([]uint64, (rules+63)/64)
	covering := make([]int, 0, rules)
	for {
		for i := range set {
			set[i] = ^uint64(0)
		}
		if rules%64 != 0 {
			set[len(set)-1] = 1<<(rules%64) - 1
		}
		for j, c := range cols {
			point[j] = c.witnesses[idx[j]]
			for i, w := range c.rules[idx[j]*c.words : (idx[j]+1)*c.words] {
				set[i] &= w
			}
		}
		covering = covering[:0]
		for i, w := range set {
			for ; w != 0; w &= w - 1 {
				covering = append(covering, i*64+bits.TrailingZeros64(w))
			}
		}
		fn(point, covering)
		k := len(cols) - 1
		for ; k >= 0; k-- {
			if idx[k]++; idx[k] < len(cols[k].witnesses) {
				break
			}
			idx[k] = 0
		}
		if k < 0 {
			return
		}
	}
}

// negatedLists counts the `not(a, b)` in a cell: each one goes over all the witnesses.
func negatedLists(ct ir.CellTest) int {
	n := 0
	if ct.Op == ir.OpInSet && ct.Negate {
		n = 1
	}
	for _, sub := range ct.Sub {
		n += negatedLists(sub)
	}
	return n
}
