// Package verify is feelc's differentiator: it PROVES properties of a decision
// table by geometric decomposition into atomic cells.
//
// Principle: on each dimension (input column) we collect the cut points (cell
// boundaries + domain boundaries). The cartesian product of representative witness
// points exhaustively covers the space; for each point we count the rules that match
// (via the SAME ir.MatchCell function as the VM -> proof and execution agree). From this we derive:
//   - completeness: a point covered by 0 rules = GAP (with a concrete counterexample);
//   - conflicts   : depending on the hit policy (UNIQUE -> any overlap; ANY -> divergent outputs);
//   - dead / masked rules (FIRST/PRIORITY); useless `default` line;
//   - subsumption (ANY/PRIORITY): a rule whose region is included in another with the same
//     output -> REDUNDANT (removable), via an inclusion matrix (bitset) on the same grid.
//
// Honest degradation: a table with an Op=Prog (non-geometric) cell or a grid that is too
// large is reported "not formally proven" — never silently conformed.
package verify

import (
	"fmt"
	"sort"
	"strings"

	apd "github.com/cockroachdb/apd/v3"

	"github.com/maxgfr/feelc/internal/decimal"
	"github.com/maxgfr/feelc/internal/ir"
	"github.com/maxgfr/feelc/internal/typecheck"
)

// gridBudget bounds the size of the atomic grid (anti-explosion guard).
const gridBudget = 500_000

// budget bounds what one model can cost, all its tables together: a request can hold thousands of tables,
// each within gridBudget. work counts elementary steps, about a second for all of them; conflicts counts the
// rules named in the conflicts, which would otherwise take the square of the size of the table to list.
type budget struct{ work, conflicts int }

func newBudget() *budget { return &budget{work: 1_000_000_000, conflicts: 1_000_000} }

// maxWitnessesPerKind limits the number of counterexamples reported per category.
const maxWitnessesPerKind = 5

type Kind string

const (
	KindGap                Kind = "gap"
	KindConflict           Kind = "conflict"
	KindDeadRule           Kind = "dead-rule"
	KindUnreachableDefault Kind = "unreachable-default"
	KindNotVerifiable      Kind = "not-verifiable"
	KindSubsumed           Kind = "subsumed"     // rule whose region is included in another
	KindPriorityGap        Kind = "priority-gap" // HitPriority output value missing from the priority list
)

// maxSubsumeRules: the subsumption matrix fits in a uint64 bitset up to 64 rules
// (the 8×50 bench table fits). Beyond that, subsumption analysis is honestly omitted.
const maxSubsumeRules = 64

type Severity string

const (
	SevError   Severity = "error"
	SevWarning Severity = "warning"
	SevInfo    Severity = "info"
)

// Finding: a verification diagnostic.
type Finding struct {
	Decision string            `json:"decision"`
	Kind     Kind              `json:"kind"`
	Severity Severity          `json:"severity"`
	Message  string            `json:"message"`
	Witness  map[string]string `json:"witness,omitempty"` // witness point (input -> value)
	Rules    []int             `json:"rules,omitempty"`   // rules concerned (1-based)
}

// Report: the set of diagnostics.
type Report struct {
	Findings []Finding `json:"findings"`
}

func (r *Report) add(f Finding) { r.Findings = append(r.Findings, f) }

// Blockers counts the blocking findings (error severity).
func (r *Report) Blockers() int {
	n := 0
	for _, f := range r.Findings {
		if f.Severity == SevError {
			n++
		}
	}
	return n
}

// Verify analyzes all decision tables of a compiled model.
func Verify(cm *ir.CompiledModel) *Report {
	rep := &Report{}
	left := newBudget()
	types := typecheck.New(cm)
	for i := range cm.Decisions {
		d := &cm.Decisions[i]
		// The compiler refuses these. A model compiled elsewhere (.ir.bin) comes with what its compiler let
		// through, and no proof holds on values that are never equal.
		if _, err := types.Decision(d.Name); err != nil {
			rep.add(Finding{Decision: d.Name, Kind: KindNotVerifiable, Severity: SevError,
				Message: "nothing can be proven: " + err.Error()})
			continue
		}
		if d.Kind == ir.KindTable {
			verifyTable(cm, d, rep, left)
		}
	}
	return rep
}

type dim struct {
	col       string
	witnesses []ir.Value
	other     string // the witness that stands for every string the rules do not name
}

// smtProve is the EXTENSION POINT for an SMT backend (z3), enabled by the build tag `smt`
// (cf. verify_smt.go, ADR 0007). nil by default: tables with Op=Prog cells (non-geometric)
// stay in honest degradation `not-verifiable`. A backend must return true if it HANDLED the
// decision (added its findings), false to leave the default not-verifiable.
var smtProve func(cm *ir.CompiledModel, d *ir.Decision, rep *Report) bool

func verifyTable(cm *ir.CompiledModel, d *ir.Decision, rep *Report, left *budget) {
	t := d.Table

	// Priority hygiene — checked independently of geometric provability (so it also covers Op=Prog
	// tables): every output value a HitPriority / HitOutputOrder rule can produce should appear in
	// the `priority:` list (both policies rank outputs by that list).
	if t.HitPolicy == ir.HitPriority || t.HitPolicy == ir.HitOutputOrder {
		checkPriorityCoverage(d.Name, t, rep)
	}

	// Op=Prog (non-geometric) cell: route to the SMT backend if it is plugged in, otherwise
	// honest degradation `not-verifiable`.
	for _, r := range t.Rules {
		for _, c := range r.Conds {
			if c.Op == ir.OpProg {
				if smtProve != nil && smtProve(cm, d, rep) {
					return
				}
				rep.add(Finding{Decision: d.Name, Kind: KindNotVerifiable, Severity: SevWarning,
					Message: "table not provable geometrically (expression cell Op=Prog) — residue not verified"})
				return
			}
		}
	}

	at := map[string][]int{} // the columns of each input: one that is written twice holds one value
	var names []string
	for j, col := range t.Inputs {
		if at[col] == nil {
			names = append(names, col)
		}
		at[col] = append(at[col], j)
	}
	dims := make([]dim, len(names))
	size := 1
	for j, col := range names {
		cells := make([]ir.Rule, 0, len(t.Rules)*len(at[col]))
		for _, r := range t.Rules {
			for _, k := range at[col] {
				cells = append(cells, ir.Rule{Conds: r.Conds[k : k+1]})
			}
		}
		dm, err := buildDim(col, cells, 0, cm.Domains[col])
		if err != nil {
			rep.add(Finding{Decision: d.Name, Kind: KindNotVerifiable, Severity: SevWarning,
				Message: fmt.Sprintf("the bounds of column %q are too far apart to be tested — not proven: %v", col, err)})
			return
		}
		if len(dm.witnesses) == 0 { // the compiler refuses an empty domain, an .ir.bin can hold one
			rep.add(Finding{Decision: d.Name, Kind: KindNotVerifiable, Severity: SevWarning,
				Message: fmt.Sprintf("no value of column %q is in its domain — not proven", col)})
			return
		}
		dims[j] = dm
		size *= len(dm.witnesses)
		if size > gridBudget {
			rep.add(Finding{Decision: d.Name, Kind: KindNotVerifiable, Severity: SevWarning,
				Message: fmt.Sprintf("verification grid too large (> %d) — not proven exhaustively", gridBudget)})
			return
		}
	}

	work := size * (64 + len(t.Rules) + len(dims)*(1+len(t.Rules)/64))
	for _, dm := range dims {
		for _, r := range t.Rules {
			for _, k := range at[dm.col] {
				work += len(dm.witnesses) * negatedLists(r.Conds[k])
			}
		}
	}
	if work > left.work {
		rep.add(Finding{Decision: d.Name, Kind: KindNotVerifiable, Severity: SevWarning,
			Message: "the model has too many cases to test in reasonable time — this table is not proven"})
		return
	}
	left.work -= work
	cols := make([]*column, len(dims))
	for j, dm := range dims {
		c, err := newColumn(dm.witnesses, t.Rules, at[dm.col]...)
		if err != nil {
			rep.add(Finding{Decision: d.Name, Kind: KindNotVerifiable, Severity: SevWarning,
				Message: "analysis impossible (type inconsistency in a cell): " + err.Error()})
			return
		}
		cols[j] = c
	}

	// Completeness (absence of gaps) only makes sense for single-hit policies:
	// for COLLECT / RULE ORDER, a region covered by 0 rules gives an expected empty result.
	singleHit := t.HitPolicy == ir.HitFirst || t.HitPolicy == ir.HitUnique ||
		t.HitPolicy == ir.HitAny || t.HitPolicy == ir.HitPriority

	nulls := make([]nullSet, len(t.Rules))
	for ri, r := range t.Rules {
		nulls[ri] = nullsOf(r, dims, at)
	}
	everCovers := make([]bool, len(t.Rules))
	everFirst := make([]bool, len(t.Rules))
	allCovered := true
	gaps := 0
	conflicts := map[string]Finding{}
	unlisted := false

	// Subsumption matrix (bitset): subset[a] has bit b set if "A ⊆ B" remains possible. Initialized
	// from what null allows, we clear bit b as soon as a witness point covered by A is NOT covered by B.
	// Relevant for ANY / PRIORITY (overlap with identical outputs = redundant rule, not
	// reported elsewhere). UNIQUE = already a conflict; COLLECT/RULE ORDER = intended overlaps;
	// FIRST = already covered by dead-rule. uint64 bitset -> O(1) per covering rule and per point.
	trackSub := len(t.Rules) >= 2 && len(t.Rules) <= maxSubsumeRules &&
		(t.HitPolicy == ir.HitAny || t.HitPolicy == ir.HitPriority)
	var subset []uint64
	if trackSub {
		subset = make([]uint64, len(t.Rules))
		for a := range subset {
			for b := range t.Rules { // no point of the grid is null: where A accepts it, B must too
				if nulls[a].within(nulls[b]) {
					subset[a] |= 1 << uint(b)
				}
			}
		}
	}

	eachPoint(cols, len(t.Rules), func(point []ir.Value, covering []int) {
		if trackSub {
			var coverMask uint64
			for _, ri := range covering {
				coverMask |= 1 << uint(ri)
			}
			for _, a := range covering {
				subset[a] &= coverMask // any b not covered here is a witness that A⊄B
			}
		}
		if len(covering) == 0 {
			allCovered = false
			if singleHit && gaps < maxWitnessesPerKind && (len(dims) > 0 || t.Default == nil) {
				sev, msg := SevError, "case not covered by any rule (completeness gap)"
				if t.Default != nil {
					sev, msg = SevWarning, "case not covered by an explicit rule (caught by the `default` line)"
				}
				rep.add(Finding{Decision: d.Name, Kind: KindGap, Severity: sev, Message: msg,
					Witness: witnessMap(dims, point)})
			}
			if singleHit {
				gaps++
			}
			return
		}
		for _, ri := range covering {
			everCovers[ri] = true
		}
		everFirst[covering[0]] = true
		if len(covering) >= 2 {
			if left.conflicts > 0 || len(conflicts) == 0 { // one is enough to block
				left.conflicts -= recordConflict(d.Name, t, covering, dims, point, conflicts)
			} else {
				unlisted = true
			}
		}
	})

	if singleHit && gaps > maxWitnessesPerKind {
		rep.add(Finding{Decision: d.Name, Kind: KindGap, Severity: SevInfo,
			Message: fmt.Sprintf("(%d additional uncovered cases not listed)", gaps-maxWitnessesPerKind)})
	}
	for _, f := range sortedConflicts(conflicts) {
		rep.add(f)
	}
	if unlisted {
		rep.add(Finding{Decision: d.Name, Kind: KindConflict, Severity: SevInfo, Message: "(there can be more conflicts, not listed)"})
	}

	// Dead / masked rules.
	for ri := range t.Rules {
		switch {
		case !everCovers[ri]:
			rep.add(Finding{Decision: d.Name, Kind: KindDeadRule, Severity: SevWarning, Rules: []int{ri + 1},
				Message: fmt.Sprintf("rule #%d never reachable (conditions impossible to satisfy)", ri+1)})
		case t.HitPolicy == ir.HitFirst && !everFirst[ri] && !firstForNull(cols, nulls, ri, left):
			rep.add(Finding{Decision: d.Name, Kind: KindDeadRule, Severity: SevWarning, Rules: []int{ri + 1},
				Message: fmt.Sprintf("rule #%d masked: an earlier rule already covers all its cases (never the first to match)", ri+1)})
		}
	}

	// Subsumption: redundant rule (region included in another, identical output).
	if trackSub {
		reportSubsumption(d.Name, t, subset, everCovers, rep)
	}

	if t.Default != nil && !singleHit {
		rep.add(Finding{Decision: d.Name, Kind: KindUnreachableDefault, Severity: SevInfo,
			Message: "`default` line never used: this hit policy gives an empty result when no rule matches"})
		return
	}

	// Useless `default` line. allCovered only proves the rules tile the DECLARED (non-null) domain;
	// it does NOT prove the `default` is dead, because a null/missing input on any column satisfies no
	// cell (ADR 0003 §2) and so falls through every constrained rule to the default. The default is
	// genuinely unreachable only if the explicit rules ALSO cover a null-bearing input — i.e. there is
	// a reachable catch-all rule (all cells `-`/OpAny), which rulesCoverNull tests via the shared
	// ir.MatchCell. Without this guard the verifier wrongly reports a still-needed default as useless
	// and an author who deletes it silently changes the decision's output on null inputs.
	if t.Default != nil && allCovered && rulesCoverNull(t) {
		rep.add(Finding{Decision: d.Name, Kind: KindUnreachableDefault, Severity: SevInfo,
			Message: "`default` line never used: the rules already cover all cases"})
	}
}

// nullSet tells which columns of a rule accept null. By ADR 0003 §2 null satisfies no cell but `-`.
type nullSet []bool

func nullsOf(r ir.Rule, dims []dim, at map[string][]int) nullSet {
	out := make(nullSet, len(dims))
	for j, dm := range dims {
		out[j] = true
		for _, k := range at[dm.col] {
			ok, err := ir.MatchCell(r.Conds[k], ir.Null())
			out[j] = out[j] && err == nil && ok
		}
	}
	return out
}

// within reports whether other accepts null in all the columns where n does.
func (n nullSet) within(other nullSet) bool {
	for j, ok := range n {
		if ok && !other[j] {
			return false
		}
	}
	return true
}

// firstForNull reports whether rule ri, which is first for no point of the grid, is first for an input that
// holds a null. Putting null in every column where ri accepts it leaves the fewest earlier rules, those that
// accept it there too: ri is first where none of these takes one of the values it accepts in the other
// columns. Without the budget to look, the answer is yes: a warning that is not proven is not given.
func firstForNull(cols []*column, nulls []nullSet, ri int, left *budget) bool {
	var others []*column
	size := 1
	for j, null := range nulls[ri] {
		if !null {
			others = append(others, cols[j])
			size *= len(cols[j].witnesses)
		}
	}
	if len(others) == len(cols) {
		return false
	}
	rules := len(nulls)
	work := size * (64 + rules + len(others)*(1+rules/64))
	if work > left.work {
		return true
	}
	left.work -= work
	first := false
	eachPoint(others, rules, func(_ []ir.Value, covering []int) {
		for _, e := range covering {
			if e >= ri {
				first = first || e == ri
				return
			}
			if nulls[ri].within(nulls[e]) {
				return
			}
		}
	})
	return first
}

// rulesCoverNull reports whether some explicit rule matches an all-null input — i.e. a reachable
// catch-all (every cell `-`/OpAny), since by ADR 0003 §2 a null satisfies no other cell. If none does,
// a null/missing value on any column falls through every rule to the `default` line, so the default is
// reachable. Uses the same ir.MatchCell as the VM so proof and execution agree by construction.
func rulesCoverNull(t *ir.DecisionTable) bool {
	nullPt := make([]ir.Value, len(t.Inputs))
	for i := range nullPt {
		nullPt[i] = ir.Null()
	}
	for _, r := range t.Rules {
		if ok, err := ruleMatches(r, nullPt); err == nil && ok {
			return true
		}
	}
	return false
}

// checkPriorityCoverage warns when a HitPriority rule produces an output value that is absent from the
// `priority:` list. rank() (vm.go) ranks any unlisted value LAST (returns len(priority)), so such a
// value can lose to a listed one even when its rule matches first — a silent rule-order fallback the
// author probably did not intend, and one no other diagnostic surfaces. Matches rank()'s ValueEq
// comparison and dedupes by value so each unlisted output is reported once.
func checkPriorityCoverage(dec string, t *ir.DecisionTable, rep *Report) {
	if len(t.Priority) == 0 {
		return
	}
	seen := map[string]bool{} // by value, as valueStr writes it: one text per value
	for _, p := range t.Priority {
		seen[valueStr(p)] = true
	}
	for ri := range t.Rules {
		if len(t.Rules[ri].Outputs) == 0 {
			continue
		}
		key := valueStr(t.Rules[ri].Outputs[0]) // rank() ranks on the first output column
		if seen[key] {
			continue
		}
		seen[key] = true
		rep.add(Finding{Decision: dec, Kind: KindPriorityGap, Severity: SevWarning, Rules: []int{ri + 1},
			Message: fmt.Sprintf("output %s (rule #%d) is absent from the `priority:` list — it ranks last and may lose to a listed value (silent rule-order fallback)", key, ri+1)})
	}
}

// reportSubsumption reports REDUNDANT rules: region included in another rule with
// an identical output (thus removable without changing the decision under ANY/PRIORITY). subset[a]
// carries bit b iff A⊆B on the grid (EXACT inclusion: the witnesses cover all
// atomic cells). Different outputs (dominance) are out of v2 scope (too
// policy-dependent) to avoid noise. Capped at maxWitnessesPerKind.
func reportSubsumption(dec string, t *ir.DecisionTable, subset []uint64, everCovers []bool, rep *Report) {
	reported := 0
	for a := range t.Rules {
		if !everCovers[a] {
			continue // never covered -> already reported as dead-rule
		}
		for b := range t.Rules {
			if a == b || subset[a]&(1<<uint(b)) == 0 || !everCovers[b] {
				continue
			}
			mutual := subset[b]&(1<<uint(a)) != 0 // identical regions
			if mutual && b < a {
				continue // mutual pair reported only once (a<b)
			}
			if !outputsEqual(t.Rules[a].Outputs, t.Rules[b].Outputs) {
				continue // different outputs: not "redundant"
			}
			if reported >= maxWitnessesPerKind {
				return
			}
			reported++
			msg := fmt.Sprintf("rule #%d redundant: region included in rule #%d with an identical output (removable)", a+1, b+1)
			if mutual {
				msg = fmt.Sprintf("rules #%d and #%d: identical regions and outputs (one is redundant)", a+1, b+1)
			}
			rep.add(Finding{Decision: dec, Kind: KindSubsumed, Severity: SevWarning, Rules: []int{a + 1, b + 1}, Message: msg})
		}
	}
}

func ruleMatches(r ir.Rule, point []ir.Value) (bool, error) {
	for j, c := range r.Conds {
		ok, err := ir.MatchCell(c, point[j])
		if err != nil {
			return false, err
		}
		if !ok {
			return false, nil
		}
	}
	return true, nil
}

// recordConflict adds the conflict of a point, if there is one, and returns the number of rules it names.
func recordConflict(dec string, t *ir.DecisionTable, covering []int, dims []dim, point []ir.Value, out map[string]Finding) int {
	switch t.HitPolicy {
	case ir.HitUnique:
		out[ruleKey(covering)] = Finding{Decision: dec, Kind: KindConflict, Severity: SevError,
			Message: "hit policy UNIQUE: several rules overlap", Witness: witnessMap(dims, point), Rules: oneBased(covering)}
		return len(covering)
	case ir.HitAny:
		// Conflict only if the outputs diverge.
		ref := t.Rules[covering[0]].Outputs
		for _, ri := range covering[1:] {
			if !outputsEqual(t.Rules[ri].Outputs, ref) {
				out[ruleKey(covering)] = Finding{Decision: dec, Kind: KindConflict, Severity: SevError,
					Message: "hit policy ANY: overlapping rules with divergent outputs", Witness: witnessMap(dims, point), Rules: oneBased(covering)}
				return len(covering)
			}
		}
	}
	// FIRST/PRIORITY/COLLECT/RULE ORDER: the overlap is resolved/expected -> no conflict.
	return 0
}

func outputsEqual(a, b []ir.Value) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !ir.ValueEq(a[i], b[i]) {
			return false
		}
	}
	return true
}

// --- dimension construction ---

func buildDim(col string, rules []ir.Rule, idx int, dom ir.Domain) (dim, error) {
	var nums []*apd.Decimal
	strVals := map[string]bool{}
	hasNum, hasStr, hasBool := false, false, false

	var scan func(c ir.CellTest)
	scan = func(c ir.CellTest) {
		switch c.Op {
		case ir.OpEq, ir.OpNe:
			switch c.A.Tag {
			case ir.TagNumber:
				hasNum = true
				nums = append(nums, c.A.Num)
			case ir.TagString:
				hasStr = true
				strVals[c.A.Str] = true
			case ir.TagBool:
				hasBool = true
			}
		case ir.OpLt, ir.OpLe, ir.OpGt, ir.OpGe:
			hasNum = true
			nums = append(nums, c.A.Num)
		case ir.OpInRange:
			hasNum = true
			nums = append(nums, c.A.Num, c.B.Num)
		case ir.OpInSet:
			for _, sub := range c.Sub {
				scan(sub)
			}
		}
	}
	for _, r := range rules {
		scan(r.Conds[idx])
	}

	switch dom.Kind {
	case ir.DomNumeric:
		hasNum = true
		if !dom.LoInf {
			nums = append(nums, dom.Lo.Num)
		}
		if !dom.HiInf {
			nums = append(nums, dom.Hi.Num)
		}
	case ir.DomEnum:
		for _, v := range dom.Enum {
			switch v.Tag {
			case ir.TagString:
				hasStr = true
				strVals[v.Str] = true
			case ir.TagNumber:
				hasNum = true
				nums = append(nums, v.Num)
			case ir.TagBool:
				hasBool = true
			}
		}
	}

	switch {
	case dom.Kind == ir.DomEnum && hasNum:
		// Numeric enum (`in {1,2,3}`): the only legal inputs are exactly the enumerated members — a
		// DISCRETE set, like a string enum. Witness at each member only; never fabricate midpoints or
		// neighbours (1.5, 0, 4) the way numericWitnesses does for a continuous range — those are illegal
		// inputs and would be reported as false completeness gaps, and a rule that matches only outside
		// the set must surface as a dead rule, not be "covered" by a fabricated point.
		return dim{col: col, witnesses: numericEnumWitnesses(dom)}, nil
	case hasNum:
		w, err := numericWitnesses(nums, dom)
		return dim{col: col, witnesses: w}, err
	case hasBool:
		var both []ir.Value
		for _, v := range []ir.Value{ir.Bool(false), ir.Bool(true)} {
			if InDomain(dom, v) {
				both = append(both, v)
			}
		}
		return dim{col: col, witnesses: both}, nil
	case hasStr:
		other := "\x00"
		for strVals[other] {
			other += "\x00"
		}
		return dim{col: col, witnesses: discreteWitnesses(strVals, dom, other), other: other}, nil
	default:
		return dim{col: col, witnesses: []ir.Value{ir.Null()}}, nil // free column (always Any)
	}
}

// numericEnumWitnesses returns exactly the (deduped) numeric members of an enum domain — the discrete
// numeric analogue of the string-enum branch of discreteWitnesses.
func numericEnumWitnesses(dom ir.Domain) []ir.Value {
	var out []ir.Value
	seen := map[string]bool{}
	for _, v := range dom.Enum {
		if v.Tag != ir.TagNumber || v.Num == nil {
			continue
		}
		r := new(apd.Decimal)
		r.Reduce(v.Num)
		k := r.Text('f')
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, ir.Num(v.Num))
	}
	if len(out) == 0 {
		return []ir.Value{ir.Null()} // degenerate empty enum: nothing legal to witness
	}
	return out
}

func numericWitnesses(cuts []*apd.Decimal, dom ir.Domain) ([]ir.Value, error) {
	pts := sortUnique(cuts)
	if len(pts) == 0 {
		if dom.Kind == ir.DomNumeric && !dom.LoInf {
			return []ir.Value{ir.Num(dom.Lo.Num)}, nil
		}
		return []ir.Value{ir.Num(decimal.FromInt(0))}, nil
	}
	// Computed without rounding: a bound can have more digits than the 34 of decimal.Ctx, and a rounded
	// point between two of them can fall on one of them, which leaves the interval untested.
	exact := apd.MakeErrDecimal(apd.BaseContext.WithPrecision(0))
	cand := append([]*apd.Decimal(nil), pts...)
	for i := 0; i+1 < len(pts); i++ {
		mid := new(apd.Decimal)
		exact.Mul(mid, exact.Add(mid, pts[i], pts[i+1]), apd.New(5, -1))
		cand = append(cand, mid)
	}
	one := decimal.FromInt(1)
	cand = append(cand, exact.Sub(new(apd.Decimal), pts[0], one), exact.Add(new(apd.Decimal), pts[len(pts)-1], one))
	if err := exact.Err(); err != nil {
		return nil, err
	}

	var out []ir.Value
	seen := map[string]bool{}
	for _, c := range cand {
		if !inNumericDomain(dom, c) {
			continue
		}
		k := c.Text('f')
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, ir.Num(c))
	}
	return out, nil
}

func discreteWitnesses(strVals map[string]bool, dom ir.Domain, other string) []ir.Value {
	var out []ir.Value
	if dom.Kind == ir.DomEnum {
		for _, v := range dom.Enum {
			if v.Tag == ir.TagString {
				out = append(out, v)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	keys := make([]string, 0, len(strVals))
	for k := range strVals {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		out = append(out, ir.Str(k))
	}
	return append(out, ir.Str(other))
}

// InDomain reports whether v is one of the values of dom.
func InDomain(dom ir.Domain, v ir.Value) bool {
	switch dom.Kind {
	case ir.DomNumeric:
		return v.Tag == ir.TagNumber && inNumericDomain(dom, v.Num)
	case ir.DomEnum:
		for _, e := range dom.Enum {
			if ir.ValueEq(e, v) {
				return true
			}
		}
		return false
	}
	return true
}

func inNumericDomain(dom ir.Domain, v *apd.Decimal) bool {
	if dom.Kind != ir.DomNumeric {
		return true
	}
	if !dom.LoInf {
		c := decimal.Cmp(v, dom.Lo.Num)
		if c < 0 || (c == 0 && dom.LoOpen) {
			return false
		}
	}
	if !dom.HiInf {
		c := decimal.Cmp(v, dom.Hi.Num)
		if c > 0 || (c == 0 && dom.HiOpen) {
			return false
		}
	}
	return true
}

// --- decimal helpers ---

func sortUnique(xs []*apd.Decimal) []*apd.Decimal {
	sort.Slice(xs, func(i, j int) bool { return decimal.Cmp(xs[i], xs[j]) < 0 })
	var out []*apd.Decimal
	for i, x := range xs {
		if i == 0 || decimal.Cmp(x, xs[i-1]) != 0 {
			out = append(out, x)
		}
	}
	return out
}

// --- formatage ---

func witnessMap(dims []dim, point []ir.Value) map[string]string {
	m := make(map[string]string, len(dims))
	for j, dm := range dims {
		m[dm.col] = valueStr(point[j])
		if dm.other != "" && point[j].Str == dm.other {
			m[dm.col] = "<any other value>"
		}
	}
	return m
}

func valueStr(v ir.Value) string {
	switch v.Tag {
	case ir.TagNumber:
		r := new(apd.Decimal)
		r.Reduce(v.Num)
		return r.Text('f')
	case ir.TagString:
		return fmt.Sprintf("%q", v.Str)
	case ir.TagBool:
		if v.Bool {
			return "true"
		}
		return "false"
	case ir.TagDate, ir.TagDuration:
		return fmt.Sprint(v.ToAny())
	default:
		return "null"
	}
}

func oneBased(idx []int) []int {
	out := make([]int, len(idx))
	for i, v := range idx {
		out[i] = v + 1
	}
	return out
}

func ruleKey(idx []int) string {
	parts := make([]string, len(idx))
	for i, v := range idx {
		parts[i] = fmt.Sprint(v)
	}
	return strings.Join(parts, ",")
}

func sortedConflicts(m map[string]Finding) []Finding {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]Finding, 0, len(m))
	for _, k := range keys {
		out = append(out, m[k])
	}
	return out
}
