package verify_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/maxgfr/feelc/internal/decimal"
	"github.com/maxgfr/feelc/internal/ir"
	"github.com/maxgfr/feelc/internal/verify"
)

func table(name string, hit ir.HitPolicy, rows int, cell func(i int) ir.CellTest) ir.Decision {
	t := &ir.DecisionTable{HitPolicy: hit, Inputs: []string{"n"}, Outputs: []string{name}}
	for i := range rows {
		t.Rules = append(t.Rules, ir.Rule{Conds: []ir.CellTest{cell(i)}, Outputs: []ir.Value{ir.Num(decimal.FromInt(int64(i)))}})
	}
	return ir.Decision{Name: name, Kind: ir.KindTable, Table: t, Deps: t.Inputs}
}

func number(op ir.Op) func(i int) ir.CellTest {
	return func(i int) ir.CellTest { return ir.CellTest{Op: op, A: ir.Num(decimal.FromInt(int64(i)))} }
}

// A request of a few hundred kilobytes kept the server busy for minutes: the cost of a table grew with the
// square of its rows, at the price of a decimal comparison, and nothing bounded a model of many tables.
func TestCostIsBounded(t *testing.T) {
	if raceEnabled {
		t.Skip("a billion steps, ten times slower under -race")
	}
	long := ir.CellTest{Op: ir.OpInSet}
	for i := range 40_000 {
		long.Sub = append(long.Sub, number(ir.OpEq)(i))
	}
	var many []ir.Decision
	for i := range 50 {
		many = append(many, table(fmt.Sprintf("d%d", i), ir.HitFirst, 10_000, number(ir.OpEq)))
	}
	for name, c := range map[string]struct {
		decisions []ir.Decision
		proven    int // tables tested in full
		want      string
	}{
		"rows":          {[]ir.Decision{table("d", ir.HitFirst, 20_000, number(ir.OpEq))}, 1, "completeness gap"},
		"more rows":     {[]ir.Decision{table("d", ir.HitFirst, 100_000, number(ir.OpEq))}, 0, "not proven"},
		"a long list":   {[]ir.Decision{table("d", ir.HitUnique, 1, func(int) ir.CellTest { return long })}, 1, "completeness gap"},
		"many tables":   {many, 4, "this table is not proven"},
		"all conflicts": {[]ir.Decision{table("d", ir.HitUnique, 20_000, number(ir.OpGe)), table("e", ir.HitUnique, 10, number(ir.OpGe))}, 2, "there can be more conflicts"},
	} {
		start := time.Now()
		rep := verify.Verify(&ir.CompiledModel{Inputs: map[string]ir.Type{"n": ir.TypeNumber}, Decisions: c.decisions})
		if d := time.Since(start); d > 20*time.Second {
			t.Errorf("%s: %v", name, d)
		} else {
			t.Logf("%s: %v", name, d)
		}
		unproven, blocked, said := map[string]bool{}, map[string]bool{}, false
		for _, f := range rep.Findings {
			unproven[f.Decision] = unproven[f.Decision] || f.Kind == verify.KindNotVerifiable
			blocked[f.Decision] = blocked[f.Decision] || f.Severity == verify.SevError
			said = said || strings.Contains(f.Message, c.want)
		}
		for _, d := range c.decisions {
			if unproven[d.Name] == blocked[d.Name] {
				t.Errorf("%s: %s is neither blocked nor said to be unproven", name, d.Name)
			}
			if !unproven[d.Name] {
				c.proven--
			}
		}
		if c.proven != 0 || !said {
			t.Errorf("%s: %d tables tested too few, %q said: %v", name, c.proven, c.want, said)
		}
	}
}
