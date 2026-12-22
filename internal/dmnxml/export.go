package dmnxml

import (
	"fmt"
	"strings"

	feel "github.com/pbinitiative/feel"

	"github.com/maxgfr/feelc/internal/compiler"
	"github.com/maxgfr/feelc/internal/model"
)

// Export is the inverse of Import: a *model.Model -> DMN XML (OUTPUT interop). Reconstructed
// from the verbatim source strings (Cell.Src, Expr.Src). Returns warnings for everything
// the DMN standard does NOT capture (never conform silently):
//   - input domains (`in [..]`, `>= 0`): outside the DMN decisionTable;
//   - `priority:` list: DMN PRIORITY relies on the order of output values, not expressed here;
//   - BKM: inlined at compile time, not mapped to a DMN businessKnowledgeModel;
//   - `default` line: emitted as an "all any" rule (DMN has no default keyword);
//   - `applicable if`: DMN has no non-applicable value, null stands for it;
//   - units, and the bounded-quantifier sugar.
//
// A model that does not compile is refused: what the compiler rejects (`applicable if` on a table, say) has
// no meaning to export.
func Export(m *model.Model) ([]byte, []string, error) {
	if _, err := compiler.Compile(m); err != nil {
		return nil, nil, err
	}
	var warns []string
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	fmt.Fprintf(&b, `<definitions xmlns="https://www.omg.org/spec/DMN/20191111/MODEL/" name=%s>`+"\n", xmlAttr(m.Name))

	for _, in := range m.Inputs {
		fmt.Fprintf(&b, "  <inputData name=%s><variable typeRef=%s/></inputData>\n", xmlAttr(in.Name), xmlAttr(string(in.Type)))
		if in.Domain != "" {
			warns = append(warns, fmt.Sprintf("input %q: domain %q not exported (outside the DMN decisionTable)", in.Name, in.Domain))
		}
		if in.Unit != "" {
			warns = append(warns, fmt.Sprintf("input %q: unit %q not exported (no DMN mapping)", in.Name, in.Unit))
		}
	}
	for _, bkm := range m.BKMs {
		warns = append(warns, fmt.Sprintf("BKM %q not exported (inlined at compile time, no DMN mapping)", bkm.Name))
	}
	for _, d := range m.Decisions {
		writeDecisionXML(&b, m, d, &warns)
	}
	b.WriteString("</definitions>\n")
	return []byte(b.String()), warns, nil
}

func writeDecisionXML(b *strings.Builder, m *model.Model, d model.Decision, warns *[]string) {
	text := ""
	switch {
	case d.Expr != nil:
		text = exprText(d, warns)
	case d.Bracket != "":
		var ok bool
		if text, ok = bracketText(d); !ok {
			*warns = append(*warns, fmt.Sprintf("decision %q: bracket not exported (a tranche is not `[lo..hi) => rate` or `>= lo => rate`)", d.Name))
			return
		}
	}
	if text != "" {
		fmt.Fprintf(b, "  <decision name=%s>\n", xmlAttr(d.Name))
		fmt.Fprintf(b, "    <variable typeRef=%s/>\n", xmlAttr(d.TypeName))
		fmt.Fprintf(b, "    <literalExpression><text>%s</text></literalExpression>\n", xmlEsc(text))
		b.WriteString("  </decision>\n")
		return
	}

	hp, agg := mapHitPolicyOut(d.HitPolicy)
	if hp == "PRIORITY" && len(d.Priority) > 0 {
		*warns = append(*warns, fmt.Sprintf("decision %q: the `priority:` line is not expressible in standard DMN — lost on export", d.Name))
	}
	for _, r := range d.Rules {
		if r.IsDefault {
			*warns = append(*warns, fmt.Sprintf("decision %q: `default` line emitted as an \"all any\" rule (DMN has no default keyword) — semantics approximated", d.Name))
			break
		}
	}
	fmt.Fprintf(b, "  <decision name=%s>\n", xmlAttr(d.Name))
	outs := outputCols(m, d)
	if len(outs) == 1 {
		fmt.Fprintf(b, "    <variable typeRef=%s/>\n", xmlAttr(outs[0].typ))
	} else {
		fmt.Fprintf(b, "    <variable typeRef=%s/>\n", xmlAttr(d.TypeName))
	}
	if agg != "" {
		fmt.Fprintf(b, "    <decisionTable hitPolicy=%s aggregation=%s>\n", xmlAttr(hp), xmlAttr(agg))
	} else {
		fmt.Fprintf(b, "    <decisionTable hitPolicy=%s>\n", xmlAttr(hp))
	}
	for _, n := range d.Needs {
		fmt.Fprintf(b, "      <input><inputExpression typeRef=%s><text>%s</text></inputExpression></input>\n",
			xmlAttr(inputType(m, n)), xmlEsc(n))
	}
	for _, o := range outs {
		fmt.Fprintf(b, "      <output name=%s typeRef=%s/>\n", xmlAttr(o.name), xmlAttr(o.typ))
	}
	for _, r := range d.Rules {
		b.WriteString("      <rule>\n")
		for j := 0; j < len(d.Needs); j++ {
			cell := "" // `default` or absent column -> empty DMN entry (= any)
			if !r.IsDefault && j < len(r.Conds) && !r.Conds[j].Dash {
				cell = cellText(r.Conds[j])
			}
			fmt.Fprintf(b, "        <inputEntry><text>%s</text></inputEntry>\n", xmlEsc(cell))
		}
		for k, o := range r.Outputs {
			text := cellText(o)
			if _, ok := o.Node.(*feel.StringNode); ok && (outs[k].typ == "date" || outs[k].typ == "duration") {
				text = outs[k].typ + "(" + text + ")" // feelc also reads the bare ISO string
			}
			fmt.Fprintf(b, "        <outputEntry><text>%s</text></outputEntry>\n", xmlEsc(text))
		}
		b.WriteString("      </rule>\n")
	}
	b.WriteString("    </decisionTable>\n")
	b.WriteString("  </decision>\n")
}

// cellText is the FEEL text of a cell: `30%` is feelc syntax for 0.3.
func cellText(c model.Cell) string {
	if n, ok := c.Node.(*feel.NumberNode); ok && strings.HasSuffix(c.Src, "%") {
		return n.Value
	}
	return c.Src
}

// exprText is the FEEL text of an expression decision, its applicability condition included.
func exprText(d model.Decision, warns *[]string) string {
	text := cellText(*d.Expr)
	if strings.HasPrefix(text, "every of ") || strings.HasPrefix(text, "some of ") {
		*warns = append(*warns, fmt.Sprintf("decision %q: %q is feelc syntax, not standard FEEL — rewrite it for another engine", d.Name, text))
	}
	if d.Applicable == nil {
		return text
	}
	*warns = append(*warns, fmt.Sprintf("decision %q: `applicable if` exported with null for non-applicable — a sum that skips it in feelc is null in DMN, and feelc itself does not read null back", d.Name))
	yes, no := text, "null"
	if d.ApplicableNeg {
		yes, no = no, yes
	}
	return fmt.Sprintf("if %s then %s else %s", d.Applicable.Src, yes, no)
}

// bracketText is the arithmetic a `bracket:` decision stands for (compiler.compileBracket computes the
// same): the sum over the tranches of the part of the input inside the tranche times its rate.
func bracketText(d model.Decision) (string, bool) {
	num := func(n feel.Node) (string, bool) {
		v, ok := n.(*feel.NumberNode)
		if !ok {
			return "", false
		}
		return v.Value, true
	}
	parts := make([]string, 0, len(d.Rules))
	for _, r := range d.Rules {
		if len(r.Conds) != 1 || len(r.Outputs) != 1 {
			return "", false
		}
		rate, ok := num(r.Outputs[0].Node)
		if !ok {
			return "", false
		}
		var lo, inside string
		switch n := r.Conds[0].Node.(type) {
		case *feel.RangeNode:
			l, okLo := num(n.Start)
			hi, okHi := num(n.End)
			if !okLo || !okHi {
				return "", false
			}
			lo, inside = l, fmt.Sprintf("if %s >= %s then %s - %s else %s - %s", d.Bracket, hi, hi, l, d.Bracket, l)
		case *feel.Binop:
			l, okLo := num(n.Right)
			if !okLo || (n.Op != ">=" && n.Op != ">") {
				return "", false
			}
			lo, inside = l, fmt.Sprintf("%s - %s", d.Bracket, l)
		default:
			return "", false
		}
		parts = append(parts, fmt.Sprintf("(if %s <= %s then 0 else %s) * %s", d.Bracket, lo, inside, rate))
	}
	return strings.Join(parts, " + "), len(parts) > 0
}

type outCol struct{ name, typ string }

// outputCols infers the output columns: scalar -> 1 (name = decision); context -> fields.
func outputCols(m *model.Model, d model.Decision) []outCol {
	switch model.Type(d.TypeName) {
	case model.TypeNumber, model.TypeString, model.TypeBool, model.TypeDate, model.TypeDuration:
		return []outCol{{name: d.Name, typ: d.TypeName}}
	}
	if td, ok := m.Type(d.TypeName); ok {
		cols := make([]outCol, len(td.Fields))
		for i, f := range td.Fields {
			cols[i] = outCol{name: f.Name, typ: string(f.Type)}
		}
		return cols
	}
	return []outCol{{name: d.Name, typ: "string"}}
}

// inputType: DMN type of a `needs` column (type of the referenced input, else decision, else number).
func inputType(m *model.Model, name string) string {
	for _, in := range m.Inputs {
		if in.Name == name {
			return string(in.Type)
		}
	}
	for _, d := range m.Decisions {
		if d.Name == name && model.Type(d.TypeName) != "" {
			switch model.Type(d.TypeName) {
			case model.TypeNumber, model.TypeString, model.TypeBool, model.TypeDate, model.TypeDuration:
				return d.TypeName
			}
		}
	}
	return "number"
}

func mapHitPolicyOut(hp string) (policy, agg string) {
	switch strings.TrimSpace(hp) {
	case "first":
		return "FIRST", ""
	case "unique", "":
		return "UNIQUE", ""
	case "any":
		return "ANY", ""
	case "priority":
		return "PRIORITY", ""
	case "rule order":
		return "RULE ORDER", ""
	case "output order":
		return "OUTPUT ORDER", ""
	case "collect":
		return "COLLECT", ""
	case "collect sum":
		return "COLLECT", "SUM"
	case "collect min":
		return "COLLECT", "MIN"
	case "collect max":
		return "COLLECT", "MAX"
	case "collect count":
		return "COLLECT", "COUNT"
	default:
		return "UNIQUE", ""
	}
}

// xmlEsc escapes text for XML content (cells may contain <, >, &, ").
func xmlEsc(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;")
	return r.Replace(s)
}

// xmlAttr renders an escaped, quoted XML attribute value (and NOT via %q, which applies
// Go escaping, not XML).
func xmlAttr(s string) string { return `"` + xmlEsc(s) + `"` }
