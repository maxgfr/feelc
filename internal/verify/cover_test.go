package verify

import (
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/maxgfr/feelc/internal/decimal"
	"github.com/maxgfr/feelc/internal/ir"
)

// The proof looks for runs of accepted values, the engine asks ir.MatchCell: they must agree on every cell.
func TestColumnAgreesWithTheEngine(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	value := map[ir.Tag]func() ir.Value{
		ir.TagNumber: func() ir.Value { return ir.Num(decimal.FromInt(int64(r.IntN(9)))) },
		ir.TagString: func() ir.Value { return ir.Str(string(rune('a' + r.IntN(5)))) },
		ir.TagBool:   func() ir.Value { return ir.Bool(r.IntN(2) == 0) },
	}
	var cell func(tag ir.Tag, depth int) ir.CellTest
	cell = func(tag ir.Tag, depth int) ir.CellTest {
		ops := []ir.Op{ir.OpAny, ir.OpEq, ir.OpNe}
		if tag == ir.TagNumber {
			ops = append(ops, ir.OpLt, ir.OpLe, ir.OpGt, ir.OpGe, ir.OpInRange)
		}
		if depth > 0 {
			ops = append(ops, ir.OpInSet, ir.OpInSet)
		}
		ct := ir.CellTest{Op: ops[r.IntN(len(ops))], A: value[tag](), B: value[tag](), AOpen: r.IntN(2) == 0, BOpen: r.IntN(2) == 0, Negate: r.IntN(3) == 0}
		if ct.Op == ir.OpInSet {
			ct.A, ct.B = ir.Null(), ir.Null()
			for range r.IntN(4) {
				ct.Sub = append(ct.Sub, cell(tag, depth-1))
			}
		}
		return ct
	}
	for i := range 3000 {
		tag := []ir.Tag{ir.TagNumber, ir.TagString, ir.TagBool}[i%3]
		rules := make([]ir.Rule, r.IntN(70))
		for j := range rules {
			rules[j].Conds = []ir.CellTest{cell(tag, 2)}
		}
		dm, err := buildDim("c", rules, 0, ir.Domain{})
		if err != nil {
			t.Fatal(err)
		}
		if i%7 == 0 {
			dm.witnesses = append(dm.witnesses[:1:1], ir.Null())[1:] // nothing but null
		}
		c, err := newColumn(dm.witnesses, rules, 0)
		if err != nil {
			t.Fatal(err)
		}
		eachPoint([]*column{c}, len(rules), func(point []ir.Value, covering []int) {
			var want []int
			for ri := range rules {
				if ok, err := ruleMatches(rules[ri], point); err != nil {
					t.Fatal(err)
				} else if ok {
					want = append(want, ri)
				}
			}
			if fmt.Sprint(covering) != fmt.Sprint(append([]int{}, want...)) {
				t.Fatalf("%v: %v, want %v\n%+v", point[0].ToAny(), covering, want, rules)
			}
		})
	}
}
