// Package compiler transforms a *model.Model (DSL output) into an executable
// *ir.CompiledModel: typecheck (scope gatekeeper) + lowering (normalizing cells
// into CellTest, compiling expressions into bytecode).
//
// Anti-scope-creep discipline: any construct outside the v2 subset fails outright.
// Errors are positioned *diag.Error values (line, and column when they come from a cell),
// with a stable CMPxxx code and a suggestion when useful.
package compiler

import (
	"fmt"
	"sort"
	"strings"

	feel "github.com/pbinitiative/feel"

	"github.com/maxgfr/feelc/internal/decimal"
	"github.com/maxgfr/feelc/internal/diag"
	"github.com/maxgfr/feelc/internal/dsl"
	"github.com/maxgfr/feelc/internal/ir"
	"github.com/maxgfr/feelc/internal/model"
	"github.com/maxgfr/feelc/internal/typecheck"
	"github.com/maxgfr/feelc/internal/units"
)

// Compile typechecks then lowers the conceptual model into IR.
func Compile(m *model.Model) (*ir.CompiledModel, error) {
	cm := &ir.CompiledModel{Name: m.Name, Inputs: map[string]ir.Type{}, Domains: map[string]ir.Domain{}, InputMeta: map[string]ir.Meta{}, Units: map[string]string{}}
	if err := checkDuplicates(m); err != nil {
		return nil, err
	}
	inputUnits := map[string]units.Unit{}
	for _, in := range m.Inputs {
		cm.Inputs[in.Name] = irType(in.Type)
		dom, err := parseDomain(in.Domain)
		if err != nil {
			return nil, diag.Wrap(diag.CodeInputSyntax, in.Line, fmt.Sprintf("input %q", in.Name), err)
		}
		cm.Domains[in.Name] = dom
		if err := checkDomain(cm.Inputs[in.Name], dom); err != nil {
			return nil, diag.Wrap(diag.CodeInputSyntax, in.Line, fmt.Sprintf("input %q", in.Name), err)
		}
		if md := irMeta(in.Meta); !md.Empty() {
			cm.InputMeta[in.Name] = md
		}
		u, err := units.Parse(in.Unit)
		if err != nil {
			return nil, diag.Wrap(diag.CodeInputSyntax, in.Line, fmt.Sprintf("input %q unit", in.Name), err)
		}
		inputUnits[in.Name] = u
		if s := u.String(); s != "" {
			cm.Units[in.Name] = s
		}
	}
	// Resolvable names: external inputs + decisions (a cell/expr may reference an upstream decision).
	// BKMs are NOT resolvable names (not in `valid`): they are pure functions,
	// referenceable only via invocation `name(...)`, inlined by the lowerer.
	valid := map[string]bool{}
	for n := range cm.Inputs {
		valid[n] = true
	}
	for _, d := range m.Decisions {
		valid[d.Name] = true
	}
	decl := map[string]model.BKM{}
	for _, b := range m.BKMs {
		if reservedBuiltin[b.Name] {
			return nil, diag.Newf(diag.CodeUnsupported, b.Line, "BKM %q uses a reserved built-in name", b.Name).
				WithSuggestion("rename the BKM (reserved: " + strings.Join(sortedKeys(reservedBuiltin), ", ") + ")")
		}
		decl[b.Name] = b
	}
	bkms := newBKMTable(decl)
	declared := make(map[string]model.TypeDecl, len(m.Types))
	for _, t := range m.Types {
		declared[t.Name] = t
	}
	for _, d := range m.Decisions {
		dec, err := compileDecision(declared, valid, bkms, d)
		if err != nil {
			return nil, err
		}
		cm.Decisions = append(cm.Decisions, dec)
	}
	if err := checkTypes(m, declared, cm); err != nil {
		return nil, err
	}
	if err := checkUnits(cm, inputUnits); err != nil {
		return nil, err
	}
	for _, d := range m.Decisions {
		stated, err := units.Parse(d.Unit)
		if err != nil {
			return nil, diag.Wrap(diag.CodeDecisionHead, d.Line, fmt.Sprintf("decision %q unit", d.Name), err)
		}
		// Without units in the expression there is nothing to compare: constants go with every unit.
		if got := cm.Units[d.Name]; got != "" && d.Unit != "" && got != stated.String() {
			return nil, diag.Newf(diag.CodeUnsupported, d.Line, "decision %q is declared in %q, but its expression gives %q", d.Name, stated.String(), got)
		}
	}
	return cm, nil
}

// checkTypes refuses a comparison between two types, which no value can satisfy, and an expression that
// gives another type than its decision declares: the tables that read the decision rely on that type.
func checkTypes(m *model.Model, declared map[string]model.TypeDecl, cm *ir.CompiledModel) error {
	if err := typecheck.Check(cm); err != nil {
		return err
	}
	c := typecheck.New(cm)
	for _, d := range m.Decisions {
		if d.Expr == nil {
			continue // literalOutputs checked the cells of a table
		}
		got, err := c.Decision(d.Name)
		if err != nil {
			return err
		}
		want := typecheck.Context // a declared `type`: outputColumns refused the others
		if _, isContext := declared[d.TypeName]; !isContext {
			want = typecheck.Of(irType(model.Type(d.TypeName)))
		}
		if got = got &^ typecheck.List; got != want && got != typecheck.Null { // a list goes by the type of its items
			return diag.Newf(diag.CodeType, d.Expr.Line, "decision %q is declared %s, but its expression gives a %s", d.Name, d.TypeName, got).
				WithSuggestion("declare it `: " + got.String() + "`, or fix the expression")
		}
	}
	return nil
}

// checkDuplicates refuses a name declared twice: only one of the two would be used, silently. Inputs and
// decisions share one namespace (an expression refers to either by its bare name).
func checkDuplicates(m *model.Model) error {
	names, types, bkms := map[string]int{}, map[string]int{}, map[string]int{}
	fields := func(of []model.Field, where string, line int) error {
		seen := map[string]bool{}
		for _, f := range of {
			if seen[f.Name] {
				return diag.Newf(diag.CodeDuplicate, line, "%s: %q is given twice", where, f.Name).
					WithSuggestion("rename or remove one of the two")
			}
			seen[f.Name] = true
		}
		return nil
	}
	add := func(seen map[string]int, name string, line int) error {
		if first, ok := seen[name]; ok {
			return diag.Newf(diag.CodeDuplicate, line, "%q is already declared on line %d", name, first).
				WithSuggestion("rename or remove one of the two")
		}
		seen[name] = line
		return nil
	}
	for _, in := range m.Inputs {
		if err := add(names, in.Name, in.Line); err != nil {
			return err
		}
	}
	for _, t := range m.Types {
		if err := add(types, t.Name, t.Line); err != nil {
			return err
		}
		if err := fields(t.Fields, fmt.Sprintf("type %q", t.Name), t.Line); err != nil {
			return err
		}
	}
	for _, b := range m.BKMs {
		if err := add(bkms, b.Name, b.Line); err != nil {
			return err
		}
		if err := fields(b.Params, fmt.Sprintf("bkm %q", b.Name), b.Line); err != nil {
			return err
		}
	}
	for _, d := range m.Decisions {
		if err := add(names, d.Name, d.Line); err != nil {
			return err
		}
	}
	return nil
}

func compileDecision(declared map[string]model.TypeDecl, valid map[string]bool, bkms *bkmTable, d model.Decision) (ir.Decision, error) {
	if d.Unit != "" && d.Expr == nil {
		return ir.Decision{}, diag.Newf(diag.CodeUnsupported, d.Line, "decision %q: only an expression can state its unit", d.Name).
			WithSuggestion("remove the unit")
	}
	if d.Bracket != "" {
		return compileBracket(valid, bkms, d)
	}
	if d.Expr != nil {
		if _, _, err := outputColumns(declared, d); err != nil {
			return ir.Decision{}, err
		}
		// Applicability: gate the expression so a non-applicable case yields a non-applicable value
		// (ADR 0013). Lowered to `if C then E else NA` (or the negation), reusing emitIf — the NA
		// sentinel becomes a non-applicable constant, so the VM and codec need no special path.
		node := d.Expr.Node
		if d.Applicable != nil {
			na := &feel.Var{Name: naSentinel}
			if d.ApplicableNeg {
				node = &feel.IfExpr{Cond: d.Applicable.Node, ThenBranch: na, ElseBranch: node}
			} else {
				node = &feel.IfExpr{Cond: d.Applicable.Node, ThenBranch: node, ElseBranch: na}
			}
		}
		prog, err := lowerExpr(node, bkms)
		if err != nil {
			return ir.Decision{}, diag.Wrap(diag.CodeUnsupported, d.Line, fmt.Sprintf("decision %q", d.Name), err).
				WithCol(d.Expr.Col)
		}
		// `?` (column value) only makes sense inside a table cell: outright refusal at
		// compile time (otherwise it would fail only at runtime — including via a BKM argument).
		if progUsesInput(prog) {
			return ir.Decision{}, diag.Newf(diag.CodeUnsupported, d.Line,
				"decision %q: `?` (column value) forbidden in a literal expression — reserved for table cells", d.Name).
				WithCol(d.Expr.Col)
		}
		if err := checkVars(prog.Vars, valid, d.Name, d.Line); err != nil {
			return ir.Decision{}, err
		}
		return ir.Decision{Name: d.Name, Kind: ir.KindLiteralExpr, Expr: prog, ExprSrc: d.Expr.Src, Deps: prog.Vars, Meta: irMeta(d.Meta), Line: d.Line}, nil
	}

	if d.Applicable != nil {
		return ir.Decision{}, diag.Newf(diag.CodeUnsupported, d.Line,
			"decision %q: `applicable if` is only supported on expression decisions (decision x : T { = <expr> applicable if ... })", d.Name)
	}
	hp, agg, err := parseHitPolicy(d.HitPolicy, d.Line)
	if err != nil {
		return ir.Decision{}, err
	}
	outNames, outTypes, err := outputColumns(declared, d)
	if err != nil {
		return ir.Decision{}, err
	}
	if agg != ir.AggNone && agg != ir.AggCount && len(outNames) != 1 {
		return ir.Decision{}, diag.Newf(diag.CodeCollect, d.Line,
			"decision %q: COLLECT aggregation requires a single scalar output", d.Name)
	}
	if agg == ir.AggCount {
		// The declared type is the one of the count: what is counted can be anything.
		if model.Type(d.TypeName) != model.TypeNumber {
			return ir.Decision{}, diag.Newf(diag.CodeType, d.Line,
				"decision %q: `collect count` gives a number, not a %s", d.Name, d.TypeName).
				WithSuggestion("declare it `: number`")
		}
		outTypes = nil
	}
	for _, n := range d.Needs {
		if !valid[n] {
			return ir.Decision{}, diag.Newf(diag.CodeUndeclared, d.Line,
				"decision %q: `needs` references %q, not declared", d.Name, n).
				WithSuggestion("declared names: " + strings.Join(sortedKeys(valid), ", "))
		}
	}
	table := &ir.DecisionTable{Inputs: d.Needs, Outputs: outNames, HitPolicy: hp, Agg: agg}
	if hp == ir.HitPriority || hp == ir.HitOutputOrder {
		// Both PRIORITY and OUTPUT ORDER rank outputs by the declared `priority:` list (DMN
		// outputValues). PRIORITY returns the single highest; OUTPUT ORDER returns them all, sorted.
		policy := "PRIORITY"
		if hp == ir.HitOutputOrder {
			policy = "OUTPUT ORDER"
		}
		if len(outNames) != 1 {
			return ir.Decision{}, diag.Newf(diag.CodePriority, d.Line,
				"decision %q: %s requires a single scalar output", d.Name, policy)
		}
		if len(d.Priority) == 0 {
			return ir.Decision{}, diag.Newf(diag.CodePriority, d.Line,
				"decision %q: %s requires a `priority:` line listing the outputs in decreasing priority order", d.Name, policy)
		}
		for _, c := range d.Priority {
			v, err := outputValue(c.Node)
			if err != nil {
				return ir.Decision{}, diag.Wrap(diag.CodeLiteral, c.Line,
					fmt.Sprintf("decision %q: priority value %q", d.Name, c.Src), err).WithCol(c.Col)
			}
			if v, err = ir.Coerce(outTypes[0], v); err != nil {
				return ir.Decision{}, diag.Wrap(diag.CodeType, c.Line,
					fmt.Sprintf("decision %q: priority value %s", d.Name, c.Src), err).WithCol(c.Col)
			}
			table.Priority = append(table.Priority, v)
		}
	}
	for _, r := range d.Rules {
		outs, err := literalOutputs(r.Outputs, outNames, outTypes, d.Name, r.Line)
		if err != nil {
			return ir.Decision{}, err
		}
		if r.IsDefault {
			if table.Default != nil {
				return ir.Decision{}, diag.Newf(diag.CodeDuplicate, r.Line, "decision %q: a table has only one `default` line", d.Name)
			}
			table.Default = outs
			continue
		}
		if len(r.Conds) != len(d.Needs) {
			return ir.Decision{}, diag.Newf(diag.CodeArity, r.Line,
				"decision %q: %d conditions for %d `needs` columns", d.Name, len(r.Conds), len(d.Needs))
		}
		rule := ir.Rule{Outputs: outs, Line: r.Line, OutputSrc: outputSrcs(r.Outputs)}
		for _, c := range r.Conds {
			ct, err := normalizeCell(c, valid, bkms, d.Name)
			if err != nil {
				return ir.Decision{}, err
			}
			rule.Conds = append(rule.Conds, ct)
		}
		table.Rules = append(table.Rules, rule)
	}
	return ir.Decision{Name: d.Name, Kind: ir.KindTable, Table: table, Deps: tableDeps(d.Needs, table.Rules), Meta: irMeta(d.Meta), Line: d.Line}, nil
}

// tableDeps returns the full dependency set of a decision table: its `needs:` columns PLUS any
// name referenced inside a non-geometric (Op=Prog) cell expression — e.g. a cell that compares the
// table column `?` against another input (the `?` itself is OpLoadInput, never a Var). Geometric
// cells contribute nothing beyond their column. Without these extra references, RequiredInputs,
// the DRG and the question-flow under-report what the decision actually consumes. Columns keep
// their declared order; the extra references are appended sorted (deterministic IR identity).
func tableDeps(needs []string, rules []ir.Rule) []string {
	deps := append([]string(nil), needs...)
	seen := make(map[string]bool, len(needs))
	for _, n := range needs {
		seen[n] = true
	}
	var extra []string
	var collect func(c ir.CellTest)
	collect = func(c ir.CellTest) {
		if c.Op == ir.OpProg && c.Prog != nil {
			for _, v := range c.Prog.Vars {
				if !seen[v] {
					seen[v] = true
					extra = append(extra, v)
				}
			}
		}
		for _, s := range c.Sub {
			collect(s)
		}
	}
	for _, r := range rules {
		for _, c := range r.Conds {
			collect(c)
		}
	}
	sort.Strings(extra)
	return append(deps, extra...)
}

// irMeta copies source-level documentation annotations into the IR (descriptive only).
func irMeta(m model.Meta) ir.Meta {
	return ir.Meta{Title: m.Title, Doc: m.Doc, Question: m.Question, Source: m.Source}
}

// compileBracket lowers a progressive-bracket decision into ARITHMETIC bytecode (no new VM opcode):
// the marginal-rate tax of `x` is the sum over tranches [lo,hi) at rate r of
// (clamp(x, lo, hi) - lo) * r, expressed with if/then/else + arithmetic and reusing lowerExpr. The
// top tranche is written `>= lo` (unbounded). Rates may use percent literals (`30%`).
func compileBracket(valid map[string]bool, bkms *bkmTable, d model.Decision) (ir.Decision, error) {
	if model.Type(d.TypeName) != model.TypeNumber {
		return ir.Decision{}, diag.Newf(diag.CodeUnsupported, d.Line, "bracket decision %q must be `: number`", d.Name)
	}
	v := d.Bracket
	if !valid[v] {
		return ir.Decision{}, diag.Newf(diag.CodeUndeclared, d.Line, "bracket decision %q: input %q not declared", d.Name, v).
			WithSuggestion("declared names: " + strings.Join(sortedKeys(valid), ", "))
	}
	if len(d.Rules) == 0 {
		return ir.Decision{}, diag.Newf(diag.CodeDecisionBody, d.Line, "bracket decision %q has no tranches", d.Name)
	}
	varNode := func() feel.Node { return &feel.Var{Name: v} }
	numNode := func(val ir.Value) feel.Node { return &feel.NumberNode{Value: val.Num.Text('f')} }
	zero := &feel.NumberNode{Value: "0"}

	var total feel.Node = zero
	for _, r := range d.Rules {
		if r.IsDefault {
			return ir.Decision{}, diag.Newf(diag.CodeUnsupported, r.Line, "bracket decision %q: `default` is not allowed (tranches only)", d.Name)
		}
		if len(r.Conds) != 1 || len(r.Outputs) != 1 {
			return ir.Decision{}, diag.Newf(diag.CodeArity, r.Line, "bracket decision %q: each tranche is `<range or >= lo> => <rate>`", d.Name)
		}
		ct, err := normalizeCell(r.Conds[0], valid, bkms, d.Name)
		if err != nil {
			return ir.Decision{}, err
		}
		if ct.Negate {
			return ir.Decision{}, diag.Newf(diag.CodeUnsupported, r.Line,
				"bracket decision %q: a tranche must be a range `[lo..hi)` or `>= lo`, without `not`", d.Name)
		}
		rate, err := literalValue(r.Outputs[0].Node)
		if err != nil || rate.Tag != ir.TagNumber {
			return ir.Decision{}, diag.Newf(diag.CodeLiteral, r.Line, "bracket decision %q: rate must be a number or percent (e.g. 0.11 or 11%%)", d.Name)
		}
		// amount taxed within this tranche, as a function of x = the bracket input.
		var amount feel.Node
		diff := &feel.Binop{Op: "-", Left: varNode(), Right: numNode(ct.A)} // x - lo
		switch ct.Op {
		case ir.OpInRange: // [lo..hi): cap the amount at the tranche width
			span := &feel.Binop{Op: "-", Left: numNode(ct.B), Right: numNode(ct.A)} // hi - lo
			capped := &feel.IfExpr{Cond: &feel.Binop{Op: ">=", Left: varNode(), Right: numNode(ct.B)}, ThenBranch: span, ElseBranch: diff}
			amount = &feel.IfExpr{Cond: &feel.Binop{Op: "<=", Left: varNode(), Right: numNode(ct.A)}, ThenBranch: zero, ElseBranch: capped}
		case ir.OpGe, ir.OpGt: // top tranche `>= lo`: unbounded
			amount = &feel.IfExpr{Cond: &feel.Binop{Op: "<=", Left: varNode(), Right: numNode(ct.A)}, ThenBranch: zero, ElseBranch: diff}
		default:
			return ir.Decision{}, diag.Newf(diag.CodeUnsupported, r.Line,
				"bracket decision %q: a tranche must be a range `[lo..hi)` or `>= lo`", d.Name)
		}
		contribution := &feel.Binop{Op: "*", Left: amount, Right: numNode(rate)}
		total = &feel.Binop{Op: "+", Left: total, Right: contribution}
	}

	prog, err := lowerExpr(total, bkms)
	if err != nil {
		return ir.Decision{}, diag.Wrap(diag.CodeUnsupported, d.Line, fmt.Sprintf("bracket decision %q", d.Name), err)
	}
	if err := checkVars(prog.Vars, valid, d.Name, d.Line); err != nil {
		return ir.Decision{}, err
	}
	return ir.Decision{Name: d.Name, Kind: ir.KindLiteralExpr, Expr: prog, ExprSrc: "bracket(" + v + ")", Deps: prog.Vars, Meta: irMeta(d.Meta), Line: d.Line}, nil
}

// outputSrcs extracts the source text of the output cells (justification trace).
func outputSrcs(cells []model.Cell) []string {
	srcs := make([]string, len(cells))
	for i, c := range cells {
		srcs[i] = c.Src
	}
	return srcs
}

// outputColumns derives the output columns and their types from the decision's type:
// scalar builtin -> 1 output (name = decision); context type -> the fields, in order.
func outputColumns(declared map[string]model.TypeDecl, d model.Decision) ([]string, []ir.Type, error) {
	switch model.Type(d.TypeName) {
	case model.TypeNumber, model.TypeString, model.TypeBool, model.TypeDate, model.TypeDuration:
		return []string{d.Name}, []ir.Type{irType(model.Type(d.TypeName))}, nil
	}
	td, ok := declared[d.TypeName]
	if !ok {
		return nil, nil, diag.Newf(diag.CodeUnknownType2, d.Line, "decision %q: unknown type %q", d.Name, d.TypeName).
			WithSuggestion("types: number, string, boolean, or a declared `type ... = context { ... }`")
	}
	names, types := make([]string, len(td.Fields)), make([]ir.Type, len(td.Fields))
	for i, f := range td.Fields {
		names[i], types[i] = f.Name, irType(f.Type)
	}
	return names, types, nil
}

// literalOutputs reads the output cells of a row and checks them against the declared types, as strictly as
// an input is (types == nil: anything goes).
func literalOutputs(cells []model.Cell, names []string, types []ir.Type, dec string, line int) ([]ir.Value, error) {
	if len(cells) != len(names) {
		return nil, diag.Newf(diag.CodeArity, line, "decision %q: %d outputs, %d expected", dec, len(cells), len(names))
	}
	out := make([]ir.Value, len(cells))
	for i, c := range cells {
		v, err := outputValue(c.Node)
		if err != nil {
			return nil, diag.Wrap(diag.CodeLiteral, line, fmt.Sprintf("decision %q: output %q", dec, c.Src), err).WithCol(c.Col)
		}
		if types != nil {
			if v, err = ir.Coerce(types[i], v); err != nil {
				return nil, diag.Wrap(diag.CodeType, line, fmt.Sprintf("decision %q: output %s for %q", dec, c.Src, names[i]), err).WithCol(c.Col)
			}
		}
		out[i] = v
	}
	return out, nil
}

// outputValue is literalValue, plus the temporal literals `date("...")` and `duration("...")`.
func outputValue(node feel.Node) (ir.Value, error) {
	if fc, ok := node.(*feel.FunCall); ok {
		if ref, ok := fc.FunRef.(*feel.Var); ok && (ref.Name == "date" || ref.Name == "duration") {
			prog, err := lowerExpr(node, &bkmTable{})
			if err != nil {
				return ir.Value{}, err
			}
			return prog.Consts[0], nil
		}
	}
	return literalValue(node)
}

// normalizeCell transforms a condition cell into a geometric CellTest (or Op=Prog).
func normalizeCell(c model.Cell, valid map[string]bool, bkms *bkmTable, dec string) (ir.CellTest, error) {
	if c.Dash {
		return ir.CellTest{Op: ir.OpAny, Src: c.Src, Line: c.Line}, nil
	}
	ct, err := normalizeNode(c.Node, c.Src, valid, bkms, dec, c.Line, c.Col)
	if err != nil {
		return ir.CellTest{}, err
	}
	// Justification trace: Src/Line of the top-level cell (not the sub-tests).
	ct.Src = c.Src
	ct.Line = c.Line
	return ct, nil
}

func normalizeNode(node feel.Node, src string, valid map[string]bool, bkms *bkmTable, dec string, line, col int) (ir.CellTest, error) {
	switch n := node.(type) {
	case *feel.RangeNode:
		lo, err := literalValue(n.Start)
		if err != nil {
			return ir.CellTest{}, diag.Wrap(diag.CodeLiteral, line, fmt.Sprintf("lower bound of %q", src), err).WithCol(col)
		}
		hi, err := literalValue(n.End)
		if err != nil {
			return ir.CellTest{}, diag.Wrap(diag.CodeLiteral, line, fmt.Sprintf("upper bound of %q", src), err).WithCol(col)
		}
		if lo.Tag != ir.TagNumber || hi.Tag != ir.TagNumber {
			return ir.CellTest{}, diag.Newf(diag.CodeLiteral, line, "range %q: the bounds must be numbers", src).WithCol(col)
		}
		if decimal.Cmp(lo.Num, hi.Num) > 0 {
			return ir.CellTest{}, diag.Newf(diag.CodeLiteral, line, "range %q is reversed: no value is in it", src).
				WithSuggestion("write the smaller bound first: [" + hi.Num.Text('f') + ".." + lo.Num.Text('f') + "]").WithCol(col)
		}
		return ir.CellTest{Op: ir.OpInRange, A: lo, B: hi, AOpen: n.StartOpen, BOpen: n.EndOpen}, nil
	case *feel.MultiTests:
		ct := ir.CellTest{Op: ir.OpInSet}
		for _, el := range n.Elements {
			sub, err := normalizeNode(el, src, valid, bkms, dec, line, col)
			if err != nil {
				return ir.CellTest{}, err
			}
			ct.Sub = append(ct.Sub, sub)
		}
		return ct, nil
	case *feel.Binop:
		if v, ok := n.Left.(*feel.Var); ok && v.Name == "?" {
			if lit, err := literalValue(n.Right); err == nil {
				op, err := mapOp(n.Op, line, col)
				if err != nil {
					return ir.CellTest{}, err
				}
				if op != ir.OpEq && op != ir.OpNe && lit.Tag != ir.TagNumber {
					return ir.CellTest{}, diag.Newf(diag.CodeLiteral, line, "cell %q: only numbers can be compared with %s", src, n.Op).WithCol(col)
				}
				return ir.CellTest{Op: op, A: lit}, nil
			}
			// "? op <non-literal expr>" (e.g. "< monthly_debt") -> Op=Prog cell
			return progCell(node, valid, bkms, dec, line, col)
		}
		return progCell(node, valid, bkms, dec, line, col)
	case *feel.NumberNode, *feel.StringNode, *feel.BoolNode:
		lit, err := literalValue(node)
		if err != nil {
			return ir.CellTest{}, diag.Wrap(diag.CodeLiteral, line, fmt.Sprintf("cell %q", src), err).WithCol(col)
		}
		return ir.CellTest{Op: ir.OpEq, A: lit}, nil
	case *feel.FunCall:
		// `not(<test>)` in a cell: GEOMETRIC negation (stays analyzable by the checker).
		// not(x) -> negated test(x); not(a, b, ...) -> outside the set {a, b, ...}.
		if v, ok := n.FunRef.(*feel.Var); ok && v.Name == "not" {
			return negateCell(n, src, valid, bkms, dec, line, col)
		}
		// Other invocation (BKM, floor/round) used as a boolean test -> Op=Prog cell.
		return progCell(node, valid, bkms, dec, line, col)
	case *feel.IfExpr:
		// `if c then a else b` as a boolean test -> Op=Prog cell (non-geometric). Compiled to
		// jumps by the same lowerer as a literal-expression decision; the SMT backend (ADR 0007)
		// re-encodes it as `ite` for completeness/conflict proofs, the geometric layer degrades.
		return progCell(node, valid, bkms, dec, line, col)
	default:
		return ir.CellTest{}, diag.Newf(diag.CodeUnsupported, line, "cell %q: construct not supported in v2", src).WithCol(col)
	}
}

// negateCell normalizes `not(...)` into a cell: an inverted geometric test (Negate), or an
// OpNot applied to the program for a non-geometric test (Op=Prog). Outright failure on kwargs / 0 args.
func negateCell(n *feel.FunCall, src string, valid map[string]bool, bkms *bkmTable, dec string, line, col int) (ir.CellTest, error) {
	if len(n.Args) == 0 {
		return ir.CellTest{}, diag.Newf(diag.CodeUnsupported, line, "cell %q: `not()` expects at least one test", src).WithCol(col)
	}
	for _, a := range n.Args {
		if a.Name != "" {
			return ir.CellTest{}, diag.Newf(diag.CodeUnsupported, line, "cell %q: `not(...)` does not accept named arguments", src).WithCol(col)
		}
	}
	if len(n.Args) == 1 {
		inner, err := normalizeNode(n.Args[0].Arg, src, valid, bkms, dec, line, col)
		if err != nil {
			return ir.CellTest{}, err
		}
		if inner.Op == ir.OpProg {
			// non-geometric: negation at runtime (OpNot on the boolean result).
			inner.Prog.Code = append(inner.Prog.Code, ir.Instr{Op: ir.OpNot})
			return inner, nil
		}
		inner.Negate = !inner.Negate // toggle (handles not(not(...)))
		return inner, nil
	}
	// not(a, b, ...): outside the set — OR of the sub-tests, the whole thing negated.
	ct := ir.CellTest{Op: ir.OpInSet, Negate: true}
	for _, a := range n.Args {
		sub, err := normalizeNode(a.Arg, src, valid, bkms, dec, line, col)
		if err != nil {
			return ir.CellTest{}, err
		}
		if sub.Op == ir.OpProg {
			return ir.CellTest{}, diag.Newf(diag.CodeUnsupported, line, "cell %q: multi-test `not(...)` requires geometric tests", src).WithCol(col)
		}
		ct.Sub = append(ct.Sub, sub)
	}
	return ct, nil
}

// progCell compiles a cell into a boolean expression (bytecode layer), `?` = column value.
func progCell(node feel.Node, valid map[string]bool, bkms *bkmTable, dec string, line, col int) (ir.CellTest, error) {
	prog, err := lowerExpr(node, bkms)
	if err != nil {
		return ir.CellTest{}, diag.Wrap(diag.CodeUnsupported, line, "cell", err).WithCol(col)
	}
	if err := checkVars(prog.Vars, valid, dec, line); err != nil {
		return ir.CellTest{}, err
	}
	return ir.CellTest{Op: ir.OpProg, Prog: prog}, nil
}

func checkVars(vars []string, valid map[string]bool, dec string, line int) error {
	for _, v := range vars {
		if !valid[v] {
			return diag.Newf(diag.CodeUndeclared, line,
				"decision %q: references %q, not declared (input or decision)", dec, v).
				WithSuggestion("declared names: " + strings.Join(sortedKeys(valid), ", "))
		}
	}
	return nil
}

// literalValue converts a literal FEEL node into a Value (exact re-parse of numbers via apd).
func literalValue(node feel.Node) (ir.Value, error) {
	switch n := node.(type) {
	case *feel.NumberNode:
		d, err := decimal.Parse(n.Value)
		if err != nil {
			return ir.Value{}, err
		}
		return ir.Num(d), nil
	case *feel.StringNode:
		return ir.Str(n.Content()), nil // Content() strips the quotes + unescapes (Value keeps them)
	case *feel.BoolNode:
		return ir.Bool(n.Value), nil
	default:
		return ir.Value{}, diag.Newf(diag.CodeLiteral, 0, "literal expected, got %T", node)
	}
}

func mapOp(op string, line, col int) (ir.Op, error) {
	switch op {
	case "<":
		return ir.OpLt, nil
	case "<=":
		return ir.OpLe, nil
	case ">":
		return ir.OpGt, nil
	case ">=":
		return ir.OpGe, nil
	case "=":
		return ir.OpEq, nil
	case "!=":
		return ir.OpNe, nil
	default:
		return 0, diag.Newf(diag.CodeUnsupported, line, "cell operator not supported in v2: %q", op).WithCol(col)
	}
}

func parseHitPolicy(s string, no int) (ir.HitPolicy, ir.Aggregation, error) {
	switch s {
	case "":
		return 0, 0, diag.New(diag.CodeHitPolicy, no, "`hit:` missing").
			WithSuggestion("e.g.: hit: first")
	case "first":
		return ir.HitFirst, ir.AggNone, nil
	case "unique":
		return ir.HitUnique, ir.AggNone, nil
	case "any":
		return ir.HitAny, ir.AggNone, nil
	case "priority":
		return ir.HitPriority, ir.AggNone, nil
	case "rule order":
		return ir.HitRuleOrder, ir.AggNone, nil
	case "output order":
		return ir.HitOutputOrder, ir.AggNone, nil
	case "collect":
		return ir.HitCollect, ir.AggNone, nil
	case "collect sum":
		return ir.HitCollect, ir.AggSum, nil
	case "collect min":
		return ir.HitCollect, ir.AggMin, nil
	case "collect max":
		return ir.HitCollect, ir.AggMax, nil
	case "collect count":
		return ir.HitCollect, ir.AggCount, nil
	default:
		return 0, 0, diag.Newf(diag.CodeHitPolicy, no, "unsupported hit policy: %q", s).
			WithSuggestion("policies: first, unique, any, priority, rule order, output order, collect[ sum|min|max|count]")
	}
}

// checkDomain rejects a domain the input can never be in: no value at all, or bounds of another type. The
// verifier has no point to test there.
func checkDomain(t ir.Type, dom ir.Domain) error {
	switch dom.Kind {
	case ir.DomEnum:
		if len(dom.Enum) == 0 {
			return fmt.Errorf("the domain is empty: no value is allowed")
		}
		return checkEnumMemberTypes(t, dom)
	case ir.DomNumeric:
		if t != ir.TypeNumber {
			return fmt.Errorf("a range domain needs a number input, not a %s", typeText(t))
		}
		if (!dom.LoInf && dom.Lo.Tag != ir.TagNumber) || (!dom.HiInf && dom.Hi.Tag != ir.TagNumber) {
			return fmt.Errorf("the bounds of the domain must be numbers")
		}
		if !dom.LoInf && !dom.HiInf {
			if c := decimal.Cmp(dom.Lo.Num, dom.Hi.Num); c > 0 {
				return fmt.Errorf("the domain is reversed, no value is allowed: write the smaller bound first")
			} else if c == 0 && (dom.LoOpen || dom.HiOpen) {
				return fmt.Errorf("the domain is empty: no value is allowed")
			}
		}
	}
	return nil
}

// checkEnumMemberTypes rejects an `in {..}` domain whose members do not all match the input's declared
// scalar type (e.g. `number in {1,2,"x"}`). Without it the verifier's discrete-enum witnesses silently
// drop the mistyped member, yielding a false "complete" verdict and a false dead-rule (NE-1).
func checkEnumMemberTypes(t ir.Type, dom ir.Domain) error {
	if dom.Kind != ir.DomEnum {
		return nil
	}
	want, ok := enumMemberTag(t)
	if !ok {
		return nil // non-scalar declared type: leave to other checks
	}
	for _, v := range dom.Enum {
		if v.Tag != want {
			return fmt.Errorf("enum member of type %s does not match the declared input type %s (mixed-type enums are not allowed)",
				tagText(v.Tag), typeText(t))
		}
	}
	return nil
}

// enumMemberTag maps a declared scalar type to the ir.Tag its enum members must carry.
func enumMemberTag(t ir.Type) (ir.Tag, bool) {
	switch t {
	case ir.TypeNumber:
		return ir.TagNumber, true
	case ir.TypeString:
		return ir.TagString, true
	case ir.TypeBool:
		return ir.TagBool, true
	case ir.TypeDate:
		return ir.TagDate, true
	case ir.TypeDuration:
		return ir.TagDuration, true
	}
	return 0, false
}

func tagText(t ir.Tag) string {
	switch t {
	case ir.TagNumber:
		return "number"
	case ir.TagString:
		return "string"
	case ir.TagBool:
		return "boolean"
	case ir.TagDate:
		return "date"
	case ir.TagDuration:
		return "duration"
	}
	return "value"
}

func typeText(t ir.Type) string {
	switch t {
	case ir.TypeNumber:
		return "number"
	case ir.TypeString:
		return "string"
	case ir.TypeBool:
		return "boolean"
	case ir.TypeDate:
		return "date"
	case ir.TypeDuration:
		return "duration"
	case ir.TypeContext:
		return "context"
	}
	return "value"
}

// parseDomain interprets an input domain constraint (`in [a..b]`, `>= 0`, `in {..}`)
// into an ir.Domain for completeness checking. Any other form is an error: ignored, it would let the author
// believe that the verifier knows about it.
func parseDomain(s string) (ir.Domain, error) {
	rest := strings.TrimSpace(s)
	if rest == "" {
		return ir.Domain{Kind: ir.DomNone}, nil
	}
	if strings.HasPrefix(rest, "in ") {
		rest = strings.TrimSpace(rest[len("in "):])
	}
	// Enum : { v1, v2, ... }
	if strings.HasPrefix(rest, "{") {
		body := strings.TrimSuffix(strings.TrimPrefix(rest, "{"), "}")
		dom := ir.Domain{Kind: ir.DomEnum}
		for _, part := range dsl.SplitComma(body) {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			node, err := feel.ParseString(part)
			if err != nil {
				return ir.Domain{}, diag.Wrap(diag.CodeFeelSyntax, 0, fmt.Sprintf("enum domain %q", part), err)
			}
			v, err := literalValue(node)
			if err != nil {
				return ir.Domain{}, diag.Wrap(diag.CodeLiteral, 0, fmt.Sprintf("enum domain %q", part), err)
			}
			dom.Enum = append(dom.Enum, v)
		}
		return dom, nil
	}
	unknown := diag.Newf(diag.CodeInputSyntax, 0, "domain %q is not supported", s).
		WithSuggestion("forms: `in [1..9]`, `in (0..9)`, `>= 0`, `> 0`, `<= 9`, `< 9`, `in {\"a\", \"b\"}`, with literal numbers in ranges and comparisons")
	node, err := feel.ParseString(rest)
	if err != nil {
		return ir.Domain{}, unknown
	}
	switch n := node.(type) {
	case *feel.RangeNode:
		lo, err := literalValue(n.Start)
		if err != nil {
			return ir.Domain{}, unknown
		}
		hi, err := literalValue(n.End)
		if err != nil {
			return ir.Domain{}, unknown
		}
		return ir.Domain{Kind: ir.DomNumeric, Lo: lo, Hi: hi, LoOpen: n.StartOpen, HiOpen: n.EndOpen}, nil
	case *feel.Binop:
		if v, ok := n.Left.(*feel.Var); ok && v.Name == "?" {
			lit, err := literalValue(n.Right)
			if err != nil {
				return ir.Domain{}, unknown
			}
			switch n.Op {
			case ">=":
				return ir.Domain{Kind: ir.DomNumeric, Lo: lit, HiInf: true}, nil
			case ">":
				return ir.Domain{Kind: ir.DomNumeric, Lo: lit, LoOpen: true, HiInf: true}, nil
			case "<=":
				return ir.Domain{Kind: ir.DomNumeric, Hi: lit, LoInf: true}, nil
			case "<":
				return ir.Domain{Kind: ir.DomNumeric, Hi: lit, HiOpen: true, LoInf: true}, nil
			}
		}
	}
	return ir.Domain{}, unknown
}

// reservedBuiltin lists the function names that emitCall handles itself; a BKM may not shadow them.
var reservedBuiltin = map[string]bool{
	"floor": true, "ceiling": true, "round": true, "not": true, "date": true, "duration": true,
	"abs": true, "trunc": true, "modulo": true, "power": true, "starts_with": true, "ends_with": true, "contains": true,
}

func irType(t model.Type) ir.Type {
	switch t {
	case model.TypeString:
		return ir.TypeString
	case model.TypeBool:
		return ir.TypeBool
	case model.TypeDate:
		return ir.TypeDate
	case model.TypeDuration:
		return ir.TypeDuration
	default:
		return ir.TypeNumber
	}
}

// sortedKeys returns the true keys of a set, sorted (for deterministic suggestions).
func sortedKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k, ok := range set {
		if ok {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}
