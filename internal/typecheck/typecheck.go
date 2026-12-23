// Package typecheck proves that a compiled model can only compare values of the same type. The engine never
// converts: `true` in a column of strings matches nothing, and says nothing. A table built on such a cell
// looks complete to the verifier, which reasons on the values the cells name, and gives null when it runs.
// The compiler refuses it here; the verifier asks again for a model that was compiled elsewhere (.ir.bin).
//
// The types are inferred from the IR, with the rules of the VM (internal/vm/expr.go).
package typecheck

import (
	"errors"
	"fmt"
	"strings"

	"github.com/maxgfr/feelc/internal/diag"
	"github.com/maxgfr/feelc/internal/ir"
)

// Kind is the type of a value: one of the constants, plus List for a list of them.
type Kind uint8

const (
	Null Kind = iota // nothing but null or non-applicable: goes with every type
	Number
	String
	Bool
	Date
	Duration
	Context
	List Kind = 1 << 7
)

func (k Kind) String() string {
	name := [...]string{"null", "number", "string", "boolean", "date", "duration", "context"}[k&^List]
	if k&List != 0 {
		return "list of " + name + "s"
	}
	return name
}

// Of returns the kind of the values of an input of type t. A type this version does not know, in a model
// compiled by another one, is a context: nothing can be compared with it.
func Of(t ir.Type) Kind {
	switch t {
	case ir.TypeNumber:
		return Number
	case ir.TypeString:
		return String
	case ir.TypeBool:
		return Bool
	case ir.TypeDate:
		return Date
	case ir.TypeDuration:
		return Duration
	}
	return Context
}

func ofValue(v ir.Value) Kind {
	switch v.Tag {
	case ir.TagNumber:
		return Number
	case ir.TagString:
		return String
	case ir.TagBool:
		return Bool
	case ir.TagDate:
		return Date
	case ir.TagDuration:
		return Duration
	case ir.TagContext:
		return Context
	case ir.TagList:
		return List
	}
	return Null
}

// Checker infers and checks the decisions of one model.
type Checker struct {
	cm      *ir.CompiledModel
	index   map[string]int
	results map[string]result
	path    []string       // decisions being inferred, to find a cycle
	depth   map[string]int // position of each of them in path
}

type result struct {
	kind Kind
	err  error
}

func New(cm *ir.CompiledModel) *Checker {
	c := &Checker{cm: cm, index: map[string]int{}, results: map[string]result{}, depth: map[string]int{}}
	for i := range cm.Decisions {
		c.index[cm.Decisions[i].Name] = i
	}
	return c
}

// Check returns the first error of the model.
func Check(cm *ir.CompiledModel) error {
	c := New(cm)
	for i := range cm.Decisions {
		if _, err := c.Decision(cm.Decisions[i].Name); err != nil {
			return err
		}
	}
	return nil
}

// Decision returns what a decision gives, or why it cannot be trusted.
func (c *Checker) Decision(name string) (Kind, error) {
	if r, ok := c.results[name]; ok {
		return r.kind, r.err
	}
	i, ok := c.index[name]
	if !ok {
		return Null, fmt.Errorf("%q is not declared", name)
	}
	d := &c.cm.Decisions[i]
	if j, ok := c.depth[name]; ok {
		return Null, diag.Newf(diag.CodeUnsupported, d.Line, "decision %q depends on itself: %s", name,
			strings.Join(append(c.path[j:len(c.path):len(c.path)], name), " -> "))
	}
	c.depth[name] = len(c.path)
	c.path = append(c.path, name)
	var r result
	if d.Kind == ir.KindTable {
		r.kind, r.err = c.table(d)
	} else if d.Expr == nil {
		r.err = errMalformed
	} else {
		r.kind, r.err = c.expr(d.Expr, 0, len(d.Expr.Code), nil)
	}
	c.path = c.path[:len(c.path)-1]
	delete(c.depth, name)
	var de *diag.Error
	if r.err != nil && !errors.As(r.err, &de) {
		r.err = diag.Newf(diag.CodeType, d.Line, "decision %q: %v", name, r.err)
	}
	c.results[name] = r
	return r.kind, r.err
}

// name returns the kind of an input or of a decision.
func (c *Checker) name(n string) (Kind, error) {
	if t, ok := c.cm.Inputs[n]; ok {
		return Of(t), nil
	}
	return c.Decision(n)
}

func (c *Checker) table(d *ir.Decision) (Kind, error) {
	t := d.Table
	if t == nil {
		return Null, errMalformed
	}
	seen := map[string]bool{}
	for _, o := range t.Outputs {
		if seen[o] {
			return Null, diag.Newf(diag.CodeDuplicate, d.Line, "decision %q: two outputs are named %q", d.Name, o)
		}
		seen[o] = true
	}
	cols := make([]Kind, len(t.Inputs))
	for i, n := range t.Inputs {
		k, err := c.name(n)
		if err != nil {
			return Null, err
		}
		cols[i] = k
	}
	outs := t.Rules
	if t.Default != nil {
		outs = append(outs[:len(outs):len(outs)], ir.Rule{Outputs: t.Default, Conds: make([]ir.CellTest, len(cols))})
	}
	out := Null
	for _, r := range outs {
		if len(r.Conds) != len(cols) || len(r.Outputs) != len(t.Outputs) {
			return Null, errMalformed
		}
		for i, cell := range r.Conds {
			if err := c.cell(cell, cols[i]); err != nil {
				return Null, diag.Newf(diag.CodeType, lineOf(cell, d), "decision %q: cell %s of column %q (%s): %v",
					d.Name, cell.Src, t.Inputs[i], cols[i], err).WithSuggestion(suggestion(cols[i]))
			}
		}
		if len(t.Outputs) == 1 {
			k, err := join(out, ofValue(r.Outputs[0]))
			if err != nil && t.Agg != ir.AggCount {
				return Null, err
			}
			out = k
		}
	}
	if len(t.Outputs) != 1 {
		out = Context
	}
	switch {
	case t.HitPolicy == ir.HitCollect && t.Agg == ir.AggCount:
		return Number, nil
	case t.HitPolicy == ir.HitCollect && t.Agg != ir.AggNone:
		if out != Number && out != Null {
			return Null, diag.Newf(diag.CodeCollect, d.Line, "decision %q: a sum, min or max needs numbers, not a %s", d.Name, out)
		}
	case t.HitPolicy == ir.HitCollect, t.HitPolicy == ir.HitRuleOrder, t.HitPolicy == ir.HitOutputOrder:
		return out | List, nil
	}
	return out, nil
}

// cell checks a condition against the values of its column.
func (c *Checker) cell(ct ir.CellTest, col Kind) error {
	switch ct.Op {
	case ir.OpAny:
		return nil
	case ir.OpEq, ir.OpNe:
		return sameKind(col, ofValue(ct.A))
	case ir.OpLt, ir.OpLe, ir.OpGt, ir.OpGe:
		return ordered(col, ofValue(ct.A))
	case ir.OpInRange:
		if err := ordered(Number, ofValue(ct.A)); err != nil {
			return err
		}
		if err := ordered(Number, ofValue(ct.B)); err != nil {
			return err
		}
		return sameKind(col, Number)
	case ir.OpInSet:
		for _, sub := range ct.Sub {
			if sub.Op == ir.OpProg {
				return fmt.Errorf("a list of tests takes no computed test, write one row for each, or join them with `or`")
			}
			if err := c.cell(sub, col); err != nil {
				return err
			}
		}
		return nil
	case ir.OpProg:
		if ct.Prog == nil {
			return errMalformed
		}
		k, err := c.expr(ct.Prog, 0, len(ct.Prog.Code), &col)
		if err == nil && k != Bool && k != Null {
			err = fmt.Errorf("the test gives a %s, not true or false: compare it with the column, `? = …`", k)
		}
		return err
	}
	return errMalformed
}

var errMalformed = errors.New("malformed model")

// expr infers the kind of the region p.Code[lo:hi), straight code with nested ifs. input is the kind of `?`.
func (c *Checker) expr(p *ir.ExprProgram, lo, hi int, input *Kind) (Kind, error) {
	var st []Kind
	for i := lo; i < hi; i++ {
		in := p.Code[i]
		pops := 0
		switch in.Op {
		case ir.OpPushConst, ir.OpLoadVar, ir.OpLoadInput:
		case ir.OpNot, ir.OpFloor, ir.OpCeil, ir.OpRound, ir.OpAbs, ir.OpTrunc, ir.OpJmpFalse:
			pops = 1
		default:
			pops = 2
		}
		if len(st) < pops {
			return Null, errMalformed
		}
		args := st[len(st)-pops:]
		st = st[:len(st)-pops]

		k, err := Bool, error(nil)
		switch in.Op {
		case ir.OpPushConst:
			if int(in.Arg) >= len(p.Consts) {
				return Null, errMalformed
			}
			k = ofValue(p.Consts[in.Arg])
		case ir.OpLoadVar:
			if int(in.Arg) >= len(p.Vars) {
				return Null, errMalformed
			}
			k, err = c.name(p.Vars[in.Arg])
		case ir.OpLoadInput:
			if input == nil {
				return Null, errMalformed
			}
			k = *input
		case ir.OpAdd, ir.OpSub, ir.OpMul, ir.OpDivOp:
			k, err = arith(in.Op, args[0], args[1])
		case ir.OpFloor, ir.OpCeil, ir.OpRound, ir.OpAbs, ir.OpTrunc, ir.OpRoundN, ir.OpMod, ir.OpPow:
			k, err = Number, all(Number, "a rounding, abs, modulo or power", args)
		case ir.OpStartsWith, ir.OpEndsWith, ir.OpContains:
			err = all(String, "starts_with, ends_with or contains", args)
		case ir.OpEqOp, ir.OpNeOp:
			err = sameKind(args[0], args[1])
		case ir.OpLtOp, ir.OpLeOp, ir.OpGtOp, ir.OpGeOp:
			err = ordered(args[0], args[1])
		case ir.OpAnd, ir.OpOr, ir.OpNot:
			err = all(Bool, "and, or, not", args)
		case ir.OpJmpFalse:
			if err := all(Bool, "the condition of an if", args); err != nil {
				return Null, err
			}
			elseStart := int(in.Arg)
			if elseStart < i+2 || elseStart > hi || p.Code[elseStart-1].Op != ir.OpJmp {
				return Null, errMalformed
			}
			end := int(p.Code[elseStart-1].Arg)
			if end < elseStart || end > hi {
				return Null, errMalformed
			}
			yes, err := c.expr(p, i+1, elseStart-1, input)
			if err != nil {
				return Null, err
			}
			no, err := c.expr(p, elseStart, end, input)
			if err != nil {
				return Null, err
			}
			if k, err = join(yes, no); err != nil {
				return Null, err
			}
			st = append(st, k)
			i = end - 1
			continue
		default:
			return Null, errMalformed
		}
		if err != nil {
			return Null, err
		}
		st = append(st, k)
	}
	if len(st) != 1 {
		return Null, errMalformed
	}
	return st[0], nil
}

func arith(op ir.Opcode, a, b Kind) (Kind, error) {
	switch {
	case a == Null:
		return b, nil
	case b == Null, a == Number && b == Number:
		return a, nil
	case op == ir.OpAdd && a == Date && b == Duration, op == ir.OpAdd && a == Duration && b == Date,
		op == ir.OpSub && a == Date && b == Duration:
		return Date, nil
	case op == ir.OpSub && a == Date && b == Date, (op == ir.OpAdd || op == ir.OpSub) && a == Duration && b == Duration:
		return Duration, nil
	}
	sign := map[ir.Opcode]string{ir.OpAdd: "+", ir.OpSub: "-", ir.OpMul: "*", ir.OpDivOp: "/"}[op]
	return Null, fmt.Errorf("a %s %s a %s cannot be computed", a, sign, b)
}

func all(want Kind, what string, args []Kind) error {
	for _, k := range args {
		if k != want && k != Null {
			return fmt.Errorf("%s needs a %s, not a %s", what, want, k)
		}
	}
	return nil
}

// sameKind: values of two types are never equal, and a list or a context equals nothing.
func sameKind(a, b Kind) error {
	switch {
	case a == Null || b == Null:
		return nil
	case a != b:
		return fmt.Errorf("a %s is never equal to a %s", a, b)
	case a == Context || a&List != 0:
		return fmt.Errorf("a %s cannot be compared", a)
	}
	return nil
}

func ordered(a, b Kind) error {
	if a == Null || b == Null {
		return nil
	}
	if a != b || (a != Number && a != Date && a != Duration) {
		return fmt.Errorf("a %s has no order with a %s", a, b)
	}
	return nil
}

func join(a, b Kind) (Kind, error) {
	switch {
	case a == Null || a == b:
		return b, nil
	case b == Null:
		return a, nil
	}
	return Null, fmt.Errorf("the result is either a %s or a %s, depending on the case", a, b)
}

func lineOf(ct ir.CellTest, d *ir.Decision) int {
	if ct.Line > 0 {
		return ct.Line
	}
	return d.Line
}

// suggestion says how to write a test on a column of this kind.
func suggestion(col Kind) string {
	switch {
	case col == Number:
		return "tests on numbers: `18`, `>= 18`, `[18..65)`"
	case col == String:
		return `quote the value: "true", "18"`
	case col == Bool:
		return "write true or false, without quotes"
	case col == Date:
		return `compare with a date literal: ? = date("2026-01-31")`
	case col == Duration:
		return `compare with a duration literal: ? >= duration("P30D")`
	case col == Context || col&List != 0:
		return "only `-` can be written in this column: use a decision that gives a single value"
	}
	return ""
}
