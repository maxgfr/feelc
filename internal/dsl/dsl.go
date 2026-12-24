// Package dsl parses the feelc .rules source language (the SOURCE OF TRUTH) into a
// *model.Model. In Slice 1 the DSL is deliberately minimal and line-oriented:
//
//	model "name" {}
//	input <name> : <type>
//	decision <name> : <type> {
//	  needs: <a>, <b>
//	  hit: first
//	  <cell> | <cell> => <output> | <output>
//	}
//
// Input/output cells are delegated to the FEEL parser (pbinitiative/feel, cf. ADR 0001),
// except "-" (any) which is handled here. Any construct outside the v1 subset fails outright
// (anti-scope-creep discipline: the parser refuses rather than accept-then-misinterpret).
//
// Errors: every failure site produces a positioned *diag.Error (1-based line + column,
// computed when splitting cells) with a stable code and, when useful, a suggestion.
// ParseFile propagates the file name; Parse delegates with file="" (historical text compat).
package dsl

import (
	"fmt"
	"strings"

	apd "github.com/cockroachdb/apd/v3"
	feel "github.com/pbinitiative/feel"

	"github.com/maxgfr/feelc/internal/decimal"
	"github.com/maxgfr/feelc/internal/diag"
	"github.com/maxgfr/feelc/internal/model"
)

// recognized ASCII whitespace (equivalent to unicode.IsSpace for ASCII) for offset computation.
const wsCutset = " \t\v\f\r\n"

// Parse reads a complete .rules source (without a file name; errors formatted as "line N:").
func Parse(src string) (*model.Model, error) {
	return ParseFile("", src)
}

// ParseFile reads a .rules source associating a file name (propagated onto errors).
func ParseFile(file, src string) (*model.Model, error) {
	lines := splitLines(src)
	p := &parser{lines: lines, file: file, names: declaredNames(lines)}
	m, err := p.parse()
	if err != nil {
		return nil, diag.WithFileIfDiag(err, file)
	}
	return m, nil
}

type line struct {
	text string // content without comment, not trimmed
	no   int    // 1-based line number
}

type parser struct {
	lines   []line
	i       int
	file    string
	pending model.Meta // annotations (`@title`, …) awaiting the next input/decision
	names   feel.Names // declared names, for the FEEL parser
}

// declaredNames collects the names of the inputs, decisions, BKMs and parameters, which can hold a keyword
// (`terms and conditions`).
func declaredNames(lines []line) feel.Names {
	names := feel.Names{}
	for _, l := range lines {
		kind, rest, _ := strings.Cut(strings.TrimSpace(l.text), " ")
		switch kind {
		case "input", "decision":
			name, _, _ := strings.Cut(rest, ":")
			names.Add(name)
		case "bkm":
			name, params, _ := strings.Cut(rest, "(")
			names.Add(name)
			params, _, _ = strings.Cut(params, ")")
			for _, param := range splitList(params) {
				name, _, _ := strings.Cut(param, ":")
				names.Add(name)
			}
		}
	}
	return names
}

// takeMeta returns the accumulated annotations and clears them (consumed by an input/decision).
func (p *parser) takeMeta() model.Meta {
	m := p.pending
	p.pending = model.Meta{}
	return m
}

// cellSeg: a trimmed cell and its 1-based column in the source line.
type cellSeg struct {
	text string
	col  int
}

func splitLines(src string) []line {
	raw := strings.Split(src, "\n")
	out := make([]line, len(raw))
	for i, t := range raw {
		code, _ := SplitComment(t)
		out[i] = line{text: code, no: i + 1}
	}
	return out
}

// SplitComment splits a source line into its code and its '#...' comment ("" without one). A '#' inside a
// string starts no comment.
func SplitComment(s string) (code, comment string) {
	inStr := false
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '"':
			inStr = !inStr
		case '#':
			if !inStr {
				return s[:i], s[i:]
			}
		}
	}
	return s, ""
}

// indentOf returns the number of leading whitespace characters of the raw line
// (0-based offset where the trimmed content begins).
func indentOf(raw string) int {
	return len(raw) - len(strings.TrimLeft(raw, wsCutset))
}

func (p *parser) parse() (*model.Model, error) {
	m := &model.Model{}
	for p.i < len(p.lines) {
		ln := p.lines[p.i]
		t := strings.TrimSpace(ln.text)
		if t == "" {
			p.i++
			continue
		}
		indent := indentOf(ln.text)
		switch {
		case strings.HasPrefix(t, "@"):
			if err := p.parseAnnotation(t, ln.no); err != nil {
				return nil, err
			}
			p.i++
		case strings.HasPrefix(t, "model "):
			if err := p.noDanglingMeta(ln.no); err != nil {
				return nil, err
			}
			if m.Name != "" {
				return nil, diag.New(diag.CodeModelHeader, ln.no, "a file has only one `model` line")
			}
			name, rest, err := parseModelHeader(t, ln.no)
			if err != nil {
				return nil, err
			}
			m.Name = name
			p.i++
			if err := p.parseModelBody(rest, ln.no); err != nil {
				return nil, err
			}
		case strings.HasPrefix(t, "input "):
			in, err := parseInput(t, ln.no)
			if err != nil {
				return nil, err
			}
			in.Meta = p.takeMeta()
			m.Inputs = append(m.Inputs, in)
			p.i++
		case strings.HasPrefix(t, "type "):
			if err := p.noDanglingMeta(ln.no); err != nil {
				return nil, err
			}
			td, err := parseTypeDecl(t, ln.no)
			if err != nil {
				return nil, err
			}
			m.Types = append(m.Types, td)
			p.i++
		case strings.HasPrefix(t, "bkm "):
			if err := p.noDanglingMeta(ln.no); err != nil {
				return nil, err
			}
			b, err := p.parseBKM(t, ln.no)
			if err != nil {
				return nil, err
			}
			m.BKMs = append(m.BKMs, b)
			p.i++
		case strings.HasPrefix(t, "decision "):
			if isTableHeader(t) {
				dec, err := p.parseDecision(t, ln.no, indent) // table (advances p.i)
				if err != nil {
					return nil, err
				}
				dec.Meta = p.takeMeta()
				m.Decisions = append(m.Decisions, dec)
				continue
			}
			dec, err := p.parseExprDecision(t, ln.no) // literal-expression (1 line)
			if err != nil {
				return nil, err
			}
			dec.Meta = p.takeMeta()
			m.Decisions = append(m.Decisions, dec)
			p.i++
		default:
			return nil, diag.Newf(diag.CodeUnknownStmt, ln.no, "unrecognized statement: %q", t).
				WithSuggestion("valid statements: `model`, `input`, `type`, `decision`")
		}
	}
	if err := p.noDanglingMeta(len(p.lines)); err != nil {
		return nil, err
	}
	if m.Name == "" {
		return nil, diag.New(diag.CodeNoModel, 0, `model without a `+"`model \"...\"`"+` declaration`).
			WithSuggestion("add a `model \"name\" {}` line at the top of the file")
	}
	return m, nil
}

// parseAnnotation parses a `@key "value"` documentation line into the pending Meta.
func (p *parser) parseAnnotation(t string, no int) error {
	rest := strings.TrimSpace(t[1:])
	key := rest
	if sp := strings.IndexAny(rest, " \t"); sp >= 0 {
		key = rest[:sp]
	}
	val, ok := firstQuoted(rest)
	if !ok {
		return diag.Newf(diag.CodeUnknownStmt, no, "annotation @%s expects a quoted value", key).
			WithSuggestion(`example: @title "Eligibility"`)
	}
	if _, after, _ := strings.Cut(rest, `"`+val+`"`); strings.TrimSpace(after) != "" {
		return diag.Newf(diag.CodeUnknownStmt, no, "unexpected %q after the value of @%s (a value holds no quote)", strings.TrimSpace(after), key)
	}
	field := map[string]*string{"title": &p.pending.Title, "doc": &p.pending.Doc,
		"question": &p.pending.Question, "source": &p.pending.Source}[key]
	if field == nil {
		return diag.Newf(diag.CodeUnknownStmt, no, "unknown annotation @%s", key).
			WithSuggestion("supported annotations: @title, @doc, @question, @source")
	}
	if *field != "" {
		return diag.Newf(diag.CodeUnknownStmt, no, "@%s is given twice for the same input or decision", key)
	}
	*field = val
	return nil
}

// noDanglingMeta errors if annotations were written but not immediately followed by an
// input/decision (they would otherwise silently attach to the wrong statement).
func (p *parser) noDanglingMeta(no int) error {
	if !p.pending.Empty() {
		return diag.New(diag.CodeUnknownStmt, no, "annotation (@…) must immediately precede an input or decision")
	}
	return nil
}

// parseModelBody reads the `{ ... }` after the model name, on one line or several. The engine has one way to
// round, HALF_EVEN (ADR 0002): `rounding: half_even` states it, and anything else is refused, since a setting
// that is read and not applied would lie about the results.
func (p *parser) parseModelBody(rest string, no int) error {
	if !strings.HasPrefix(rest, "{") {
		return diag.New(diag.CodeModelHeader, no, "`model \"...\"` expects `{` after the name, on the same line").
			WithSuggestion(`example: model "credit" {}`)
	}
	text := rest[1:]
	for {
		body, after, closed := strings.Cut(text, "}")
		for _, s := range splitList(body) {
			key, val, _ := splitColon(s)
			if key != "rounding" {
				return diag.Newf(diag.CodeModelHeader, no, "unknown model setting %q", s).
					WithSuggestion("the only setting is `rounding: half_even`")
			}
			if val != "half_even" {
				return diag.Newf(diag.CodeModelHeader, no, "`rounding: %s` is not supported: the engine always rounds half_even", val).
					WithSuggestion("write `rounding: half_even`, or remove the line")
			}
		}
		if closed {
			if after = strings.TrimSpace(after); after != "" {
				return diag.Newf(diag.CodeModelHeader, no, "unexpected %q after the `}` of `model`", after).
					WithSuggestion("put it on the next line")
			}
			return nil
		}
		if p.i == len(p.lines) {
			return diag.New(diag.CodeModelHeader, no, "missing `}` for `model`")
		}
		text, no = p.lines[p.i].text, p.lines[p.i].no
		p.i++
	}
}

// parseModelHeader returns the name and what follows it.
func parseModelHeader(t string, no int) (name, rest string, err error) {
	name, ok := firstQuoted(t)
	if !ok {
		return "", "", diag.New(diag.CodeModelHeader, no, "`model` expects a quoted name").
			WithSuggestion(`example: model "credit" {}`)
	}
	_, rest, _ = strings.Cut(t, `"`+name+`"`)
	return name, strings.TrimSpace(rest), nil
}

func parseInput(t string, no int) (model.Input, error) {
	rest := strings.TrimSpace(strings.TrimPrefix(t, "input"))
	name, typespec, ok := splitColon(rest)
	if !ok {
		return model.Input{}, diag.New(diag.CodeInputSyntax, no, "`input` expects `name : type`").
			WithSuggestion("example: input credit_score : number")
	}
	// typespec = "<type>" optionally followed by a domain ("number in [300..850]", "number >= 0").
	fields := strings.Fields(typespec)
	if len(fields) == 0 {
		return model.Input{}, diag.New(diag.CodeInputSyntax, no, "missing input type")
	}
	mt, err := parseType(fields[0], no)
	if err != nil {
		return model.Input{}, err
	}
	domain := strings.TrimSpace(strings.TrimPrefix(typespec, fields[0]))
	// Optional trailing `unit "..."` clause (numeric inputs only — the grammar allows units only
	// there, and restricting it avoids the `unit ` substring colliding with a string-enum domain
	// like `in {"unit price", "qty"}`).
	unit := ""
	if mt == model.TypeNumber {
		if domain, unit, err = splitUnit(domain, diag.CodeInputSyntax, no); err != nil {
			return model.Input{}, err
		}
	}
	return model.Input{Name: name, Type: mt, Domain: domain, Unit: unit, Line: no}, nil
}

// splitUnit takes the trailing `unit "..."` off s.
func splitUnit(s, code string, no int) (rest, unit string, err error) {
	idx := strings.Index(s, "unit ")
	if idx < 0 {
		return s, "", nil
	}
	unit, ok := firstQuoted(s[idx:])
	if !ok {
		return "", "", diag.New(code, no, `a unit must be quoted, e.g. unit "EUR/month"`)
	}
	_, after, _ := strings.Cut(s[idx:], `"`+unit+`"`)
	if after = strings.TrimSpace(after); after != "" {
		return "", "", diag.Newf(code, no, "unexpected %q after the unit (a domain goes before it)", after)
	}
	return strings.TrimSpace(s[:idx]), unit, nil
}

// splitDecisionType reads what follows the `:` of a decision: a type name and, for a number, its unit.
func splitDecisionType(s string, no int) (typeName, unit string, err error) {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, string(model.TypeNumber)+" ") {
		return s, "", nil // resolved by the compiler
	}
	return splitUnit(s, diag.CodeDecisionHead, no)
}

func (p *parser) parseDecision(header string, no, indent int) (model.Decision, error) {
	dec := model.Decision{Line: no}
	// `decision <name> : <type> {`
	if !strings.Contains(header, "{") {
		return dec, diag.New(diag.CodeDecisionHead, no, "missing `{` at end of decision header")
	}
	if idx := strings.IndexByte(header, '{'); strings.TrimSpace(header[idx+1:]) != "" {
		return dec, diag.New(diag.CodeBraceTrailing, no,
			"place `{` at end of line; the decision body goes on the following lines")
	}
	h := strings.TrimSpace(strings.TrimPrefix(header, "decision"))
	h = strings.TrimSuffix(strings.TrimSpace(h), "{")
	name, typ, ok := splitColon(h)
	if !ok {
		return dec, diag.New(diag.CodeDecisionHead, no, "expected decision header `decision name : type {`")
	}
	dec.Name = strings.TrimSpace(name)
	var err error
	if dec.TypeName, dec.Unit, err = splitDecisionType(typ, no); err != nil {
		return dec, err
	}
	p.i++                    // consume the header (the trailing `{` was already validated above)
	seen := map[string]int{} // line of each clause: a second one would replace the first

	for p.i < len(p.lines) {
		ln := p.lines[p.i]
		t := strings.TrimSpace(ln.text)
		if t == "" {
			p.i++
			continue
		}
		lineIndent := indentOf(ln.text)
		if t == "}" {
			p.i++
			return dec, checkDecisionBody(dec, seen)
		}
		if c := clause(t); c != "" {
			if first, ok := seen[c]; ok {
				return dec, diag.Newf(diag.CodeDecisionBody, ln.no, "decision %q: `%s` is already given on line %d", dec.Name, c, first)
			}
			seen[c] = ln.no
		}
		switch {
		case strings.HasPrefix(t, "needs:"):
			dec.Needs = splitList(strings.TrimPrefix(t, "needs:"))
		case strings.HasPrefix(t, "bracket:"):
			dec.Bracket = strings.TrimSpace(strings.TrimPrefix(t, "bracket:"))
			if dec.Bracket == "" {
				return dec, diag.New(diag.CodeDecisionBody, ln.no, "`bracket:` requires an input name, e.g. `bracket: income`")
			}
		case strings.HasPrefix(t, "= "):
			// expression decision in block form (so it can carry `applicable if`)
			cell, err := p.parseCell(strings.TrimSpace(t[1:]), ln.no, lineIndent+2, true)
			if err != nil {
				return dec, err
			}
			dec.Expr = &cell
		case strings.HasPrefix(t, "not applicable if "):
			cell, err := p.parseCell(strings.TrimSpace(strings.TrimPrefix(t, "not applicable if")), ln.no, lineIndent+18, true)
			if err != nil {
				return dec, err
			}
			dec.Applicable, dec.ApplicableNeg = &cell, true
		case strings.HasPrefix(t, "applicable if "):
			cell, err := p.parseCell(strings.TrimSpace(strings.TrimPrefix(t, "applicable if")), ln.no, lineIndent+14, true)
			if err != nil {
				return dec, err
			}
			dec.Applicable, dec.ApplicableNeg = &cell, false
		case strings.HasPrefix(t, "hit:"):
			dec.HitPolicy = strings.TrimSpace(strings.TrimPrefix(t, "hit:"))
		case strings.HasPrefix(t, "priority:"):
			for _, c := range splitListCol(strings.TrimPrefix(t, "priority:"), len("priority:"), lineIndent) {
				cell, err := p.parseCell(c.text, ln.no, c.col, true)
				if err != nil {
					return dec, err
				}
				dec.Priority = append(dec.Priority, cell)
			}
		case index(t, "=>") >= 0:
			r, err := p.parseRule(t, ln.no, lineIndent)
			if err != nil {
				return dec, err
			}
			dec.Rules = append(dec.Rules, r)
		default:
			return dec, diag.Newf(diag.CodeDecisionBody, ln.no, "unrecognized decision line: %q", t)
		}
		p.i++
	}
	return dec, diag.Newf(diag.CodeDecisionBody, no, "missing `}` for decision %q", dec.Name)
}

// clause names the decision line t starts with ("" for a table row): a decision has at most one of each.
func clause(t string) string {
	for _, c := range []string{"needs:", "hit:", "priority:", "bracket:", "= ", "applicable if ", "not applicable if "} {
		if strings.HasPrefix(t, c) {
			return strings.TrimPrefix(strings.TrimSpace(c), "not ")
		}
	}
	return ""
}

// checkDecisionBody refuses a body holding two definitions, or a clause its kind of decision does not read:
// one of them would be ignored. seen holds the line of each clause.
func checkDecisionBody(d model.Decision, seen map[string]int) error {
	ignored := func(why string, clauses ...string) error {
		for _, c := range clauses {
			if line, ok := seen[c]; ok {
				return diag.Newf(diag.CodeDecisionBody, line, "decision %q: `%s` has no effect here, %s", d.Name, c, why).
					WithSuggestion("remove the line")
			}
		}
		return nil
	}
	clash := ""
	switch {
	case d.Bracket != "" && d.Expr != nil:
		clash = "`bracket:` and `= expression`"
	case d.Bracket != "" && d.Applicable != nil:
		clash = "`bracket:` and `applicable if`"
	case d.Expr != nil && len(d.Rules) > 0:
		clash = "`= expression` and table rules"
	case d.Bracket != "":
		return ignored("a bracket is computed from its input alone", "needs:", "hit:", "priority:")
	case d.Expr != nil:
		return ignored("the result is the expression", "needs:", "hit:", "priority:")
	case d.HitPolicy != "" && d.HitPolicy != "priority" && d.HitPolicy != "output order":
		return ignored("only `hit: priority` and `hit: output order` rank the outputs", "priority:")
	default:
		return nil
	}
	return diag.Newf(diag.CodeDecisionBody, d.Line, "decision %q: %s cannot be combined", d.Name, clash).
		WithSuggestion("split it into two decisions, one using the other")
}

func (p *parser) parseRule(t string, no, indent int) (model.Rule, error) {
	idx := index(t, "=>")
	if idx < 0 {
		return model.Rule{}, diag.New(diag.CodeRuleSyntax, no, "rule without `=>`")
	}
	lhs := t[:idx]
	rhs := t[idx+2:]
	r := model.Rule{Line: no}
	condCells := splitCellsCol(lhs, 0, indent)
	if isDefaultLHS(condCells) {
		r.IsDefault = true // `default` line: no conditions
	} else {
		for _, c := range condCells {
			cell, err := p.parseCell(c.text, no, c.col, false)
			if err != nil {
				return model.Rule{}, err
			}
			r.Conds = append(r.Conds, cell)
		}
	}
	for _, c := range splitCellsCol(rhs, idx+2, indent) {
		cell, err := p.parseCell(c.text, no, c.col, true)
		if err != nil {
			return model.Rule{}, err
		}
		r.Outputs = append(r.Outputs, cell)
	}
	return r, nil
}

// isDefaultLHS recognizes a `default` line (its other cells are only empty alignment).
func isDefaultLHS(cells []cellSeg) bool {
	if len(cells) == 0 || cells[0].text != "default" {
		return false
	}
	for _, c := range cells[1:] {
		if c.text != "" {
			return false
		}
	}
	return true
}

// isTableHeader reports whether a `decision …` line opens a table block (`… : type {`) rather than a
// literal-expression decision (`… : type = expr`). A `{` that appears AFTER the `=` belongs to the
// expression body (e.g. `= every of {a, b} satisfies ? < 26`), not a table header.
func isTableHeader(t string) bool {
	brace := strings.IndexByte(t, '{')
	if brace < 0 {
		return false
	}
	eq := strings.IndexByte(t, '=')
	return eq < 0 || eq > brace
}

// parseExprDecision parses `decision <name> : <type> = <FEEL expr>` (literal-expression decision).
func (p *parser) parseExprDecision(t string, no int) (model.Decision, error) {
	h := strings.TrimSpace(strings.TrimPrefix(t, "decision"))
	name, rest, ok := splitColon(h)
	if !ok {
		return model.Decision{}, diag.New(diag.CodeDecisionHead, no, "decision: expected `name : type ...`")
	}
	typeName, exprSrc, ok := strings.Cut(rest, "=")
	if !ok {
		return model.Decision{}, diag.Newf(diag.CodeDecisionHead, no,
			"decision %q: expected `{` (table) or `= expression`", name)
	}
	typeName, unit, err := splitDecisionType(typeName, no)
	if err != nil {
		return model.Decision{}, err
	}
	exprSrc = strings.TrimSpace(exprSrc)
	// Bounded-quantifier sugar is expanded to a plain FEEL AND/OR chain BEFORE parsing (ADR 0025);
	// the original text is kept as Src for traceability, the expanded form drives the AST.
	parseSrc, err := expandBoundedQuantifier(exprSrc)
	if err != nil {
		return model.Decision{}, diag.Wrap(diag.CodeFeelSyntax, no,
			fmt.Sprintf("invalid bounded quantifier %q", exprSrc), err)
	}
	node, err := feel.ParseStringWithNames(parseSrc, p.names)
	if err != nil {
		return model.Decision{}, diag.Wrap(diag.CodeFeelSyntax, no,
			fmt.Sprintf("invalid FEEL expression %q", exprSrc), err)
	}
	return model.Decision{
		Name:     name,
		TypeName: typeName,
		Unit:     unit,
		Expr:     &model.Cell{Src: exprSrc, Node: node, Line: no},
		Line:     no,
	}, nil
}

// expandBoundedQuantifier rewrites the bounded-quantifier sugar
//
//	every of {a, b, c} satisfies <body>  ->  ((<body|?→a>) and (<body|?→b>) and (<body|?→c>))
//	some  of {a, b, c} satisfies <body>  ->  ((<body|?→a>) or  (<body|?→b>) or  (<body|?→c>))
//
// where {a,b,c} is a FIXED, compile-time tuple of scalar names/literals and `?` is the element
// placeholder. The result is plain and/or over a finite set, so the input space stays
// hyper-rectangular and BOTH the geometric and SMT verifiers stay sound for free (ADR 0025). A string
// that is not this sugar is returned unchanged. Native FEEL `every x in <list> satisfies …` (the list
// may be runtime-sized) is deliberately NOT matched here and stays rejected by the lowerer.
func expandBoundedQuantifier(src string) (string, error) {
	s := strings.TrimSpace(src)
	var op, joiner string
	switch {
	case strings.HasPrefix(s, "every of "):
		op, joiner = "every", " and "
	case strings.HasPrefix(s, "some of "):
		op, joiner = "some", " or "
	default:
		return src, nil
	}
	rest := strings.TrimSpace(s[len(op)+len(" of "):])
	if !strings.HasPrefix(rest, "{") {
		return "", fmt.Errorf("expected `{` after `%s of`", op)
	}
	closeIdx := strings.IndexByte(rest, '}')
	if closeIdx < 0 {
		return "", fmt.Errorf("missing `}` in `%s of {...}`", op)
	}
	inner := strings.TrimSpace(rest[1:closeIdx])
	after := strings.TrimSpace(rest[closeIdx+1:])
	const sat = "satisfies"
	if !strings.HasPrefix(after, sat) {
		return "", fmt.Errorf("expected `satisfies` after `{...}`")
	}
	body := strings.TrimSpace(after[len(sat):])
	if body == "" {
		return "", fmt.Errorf("empty `satisfies` body")
	}
	var elems []string
	if inner != "" {
		for _, e := range SplitComma(inner) {
			if e = strings.TrimSpace(e); e == "" {
				return "", fmt.Errorf("empty element in `{...}`")
			}
			elems = append(elems, e)
		}
	}
	if len(elems) == 0 { // vacuous: every of {} = true ; some of {} = false
		if op == "every" {
			return "true", nil
		}
		return "false", nil
	}
	parts := make([]string, len(elems))
	for i, e := range elems {
		parts[i] = "(" + substitutePlaceholder(body, e) + ")"
	}
	return "(" + strings.Join(parts, joiner) + ")", nil
}

// substitutePlaceholder replaces each `?` token (outside string literals) in body with repl.
func substitutePlaceholder(body, repl string) string {
	var b strings.Builder
	inStr := false
	for i := 0; i < len(body); i++ {
		switch c := body[i]; {
		case c == '"':
			inStr = !inStr
			b.WriteByte(c)
		case c == '?' && !inStr:
			b.WriteString(repl)
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// parseBKM parses `bkm <name>(p1:t1, p2:t2):ret = <FEEL expr>`.
// The `(p:t):ret` signature is feelc DSL syntax (not standard FEEL) — split here;
// only the `= expr` body is delegated to the FEEL parser.
func (p *parser) parseBKM(t string, no int) (model.BKM, error) {
	rest := strings.TrimSpace(strings.TrimPrefix(t, "bkm"))
	op := strings.IndexByte(rest, '(')
	cp := strings.IndexByte(rest, ')')
	if op < 0 || cp < 0 || cp < op {
		return model.BKM{}, diag.New(diag.CodeBKM, no,
			"`bkm` expects `name(p1:t1, ...):type = expression`").
			WithSuggestion("example: bkm dti(debt:number, income:number):number = debt / (income / 12)")
	}
	name := strings.TrimSpace(rest[:op])
	if name == "" {
		return model.BKM{}, diag.New(diag.CodeBKM, no, "missing BKM name before `(`")
	}
	bkm := model.BKM{Name: name, Line: no}
	for _, p := range splitList(rest[op+1 : cp]) {
		pn, pt, ok := splitColon(p)
		if !ok {
			return model.BKM{}, diag.Newf(diag.CodeBKM, no, "BKM parameter: expected `name: type`, got %q", p)
		}
		mt, err := parseType(pt, no)
		if err != nil {
			return model.BKM{}, err
		}
		bkm.Params = append(bkm.Params, model.Field{Name: pn, Type: mt})
	}
	after := strings.TrimSpace(rest[cp+1:])
	if !strings.HasPrefix(after, ":") {
		return model.BKM{}, diag.New(diag.CodeBKM, no, "expected return type after `)`: `):type = expr`")
	}
	retName, bodySrc, ok := strings.Cut(after[1:], "=")
	if !ok {
		return model.BKM{}, diag.New(diag.CodeBKM, no, "expected BKM body: `= expression`")
	}
	ret, err := parseType(strings.TrimSpace(retName), no)
	if err != nil {
		return model.BKM{}, err
	}
	bkm.Ret = ret
	bodySrc = strings.TrimSpace(bodySrc)
	node, err := feel.ParseStringWithNames(bodySrc, p.names)
	if err != nil {
		return model.BKM{}, diag.Wrap(diag.CodeFeelSyntax, no,
			fmt.Sprintf("invalid FEEL BKM body %q", bodySrc), err)
	}
	bkm.Body = &model.Cell{Src: bodySrc, Node: node, Line: no}
	return bkm, nil
}

// parseTypeDecl parses `type <Name> = context { f1: t1, f2: t2 }` (on one line in v2).
func parseTypeDecl(t string, no int) (model.TypeDecl, error) {
	rest := strings.TrimSpace(strings.TrimPrefix(t, "type"))
	name, rhs, ok := strings.Cut(rest, "=")
	if !ok {
		return model.TypeDecl{}, diag.New(diag.CodeTypeDecl, no, "expected `type Name = context { ... }`")
	}
	rhs = strings.TrimSpace(rhs)
	if !strings.HasPrefix(rhs, "context") {
		return model.TypeDecl{}, diag.New(diag.CodeTypeDecl, no,
			"only `context { ... }` types are supported in v2")
	}
	open := strings.IndexByte(rhs, '{')
	closeB := strings.LastIndexByte(rhs, '}')
	if open < 0 || closeB < 0 || closeB < open {
		return model.TypeDecl{}, diag.New(diag.CodeTypeDecl, no, "context type: expected `{ ... }` on one line")
	}
	td := model.TypeDecl{Name: strings.TrimSpace(name), Line: no}
	for _, f := range strings.Split(rhs[open+1:closeB], ",") {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		fn, ft, ok := splitColon(f)
		if !ok {
			return model.TypeDecl{}, diag.Newf(diag.CodeTypeDecl, no,
				"context field: expected `name: type`, got %q", f)
		}
		mt, err := parseType(ft, no)
		if err != nil {
			return model.TypeDecl{}, err
		}
		td.Fields = append(td.Fields, model.Field{Name: fn, Type: mt})
	}
	return td, nil
}

// parseCell normalizes a cell. isOutput=false for a condition, true for an output.
// col is the 1-based column of the cell in the source line (0 if unknown).
func (p *parser) parseCell(src string, no, col int, isOutput bool) (model.Cell, error) {
	s := strings.TrimSpace(src)
	cell := model.Cell{Src: s, Line: no, Col: col}
	if s == "-" && !isOutput {
		cell.Dash = true
		return cell, nil
	}
	if s == "" {
		return model.Cell{}, diag.New(diag.CodeEmptyCell, no, "empty cell").WithCol(col)
	}
	// Percent literal: `30%` is the exact decimal 0.30 (useful for bracket rates).
	if frac, ok := percentLiteral(s); ok {
		cell.Node = &feel.NumberNode{Value: frac}
		return cell, nil
	}
	node, err := feel.ParseStringWithNames(s, p.names)
	if err != nil {
		return model.Cell{}, diag.Wrap(diag.CodeFeelSyntax, no,
			fmt.Sprintf("invalid FEEL cell %q", s), err).WithCol(col)
	}
	cell.Node = node
	return cell, nil
}

// percentLiteral converts a whole-cell percent literal (e.g. "30%", "2.5%") into its exact decimal
// fraction string ("0.30", "0.025"). Returns ok=false if the cell is not a bare percentage.
func percentLiteral(s string) (string, bool) {
	if !strings.HasSuffix(s, "%") {
		return "", false
	}
	num := strings.TrimSpace(s[:len(s)-1])
	d, err := decimal.Parse(num)
	if err != nil || d.Form != apd.Finite {
		return "", false // reject "Inf%"/"NaN%": never inject a non-finite constant
	}
	res := decimal.FromInt(0)
	if _, err := decimal.Ctx.Quo(res, d, decimal.FromInt(100)); err != nil {
		return "", false
	}
	res.Reduce(res) // canonical, compact form: 30% -> "0.3" (matches the hand-written literal)
	return res.Text('f'), true
}

// --- splitting helpers ---

// index is strings.Index, for a separator that is not inside a string.
func index(s, sep string) int {
	inStr := false
	for i := 0; i < len(s); i++ {
		if s[i] == '"' {
			inStr = !inStr
		} else if !inStr && strings.HasPrefix(s[i:], sep) {
			return i
		}
	}
	return -1
}

// SplitComma splits s at each ',' that is not inside a string.
func SplitComma(s string) []string {
	var out []string
	for i := index(s, ","); i >= 0; i = index(s, ",") {
		out, s = append(out, s[:i]), s[i+1:]
	}
	return append(out, s)
}

// splitCellsCol splits s by '|' and returns each trimmed cell with its 1-based
// column in the source line. baseOff = 0-based offset of s in the trimmed line;
// indent = number of leading whitespace characters of the raw line.
func splitCellsCol(s string, baseOff, indent int) []cellSeg {
	var out []cellSeg
	start := 0
	for {
		rel := index(s[start:], "|")
		end := len(s)
		if rel >= 0 {
			end = start + rel
		}
		part := s[start:end]
		leading := len(part) - len(strings.TrimLeft(part, wsCutset))
		out = append(out, cellSeg{
			text: strings.TrimSpace(part),
			col:  indent + baseOff + start + leading + 1,
		})
		if rel < 0 {
			break
		}
		start = end + 1
	}
	return out
}

// splitListCol splits s by ',' (ignoring empty segments) with 1-based columns.
func splitListCol(s string, baseOff, indent int) []cellSeg {
	var out []cellSeg
	start := 0
	for {
		rel := index(s[start:], ",")
		end := len(s)
		if rel >= 0 {
			end = start + rel
		}
		part := s[start:end]
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			leading := len(part) - len(strings.TrimLeft(part, wsCutset))
			out = append(out, cellSeg{text: trimmed, col: indent + baseOff + start + leading + 1})
		}
		if rel < 0 {
			break
		}
		start = end + 1
	}
	return out
}

func splitList(s string) []string {
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func splitColon(s string) (left, right string, ok bool) {
	l, r, found := strings.Cut(s, ":")
	if !found {
		return "", "", false
	}
	return strings.TrimSpace(l), strings.TrimSpace(r), true
}

func firstQuoted(s string) (string, bool) {
	a := strings.IndexByte(s, '"')
	if a < 0 {
		return "", false
	}
	b := strings.IndexByte(s[a+1:], '"')
	if b < 0 {
		return "", false
	}
	return s[a+1 : a+1+b], true
}

func parseType(s string, no int) (model.Type, error) {
	switch strings.TrimSpace(s) {
	case "number":
		return model.TypeNumber, nil
	case "string":
		return model.TypeString, nil
	case "boolean", "bool":
		return model.TypeBool, nil
	case "date":
		return model.TypeDate, nil
	case "duration":
		return model.TypeDuration, nil
	default:
		return "", diag.Newf(diag.CodeUnknownType, no, "type not supported: %q", s).
			WithSuggestion("supported types: number, string, boolean, date, duration")
	}
}
