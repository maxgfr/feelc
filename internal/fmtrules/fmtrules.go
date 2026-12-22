// Package fmtrules re-emits a .rules source in a CANONICAL and IDEMPOTENT form, from
// the *model.Model (NOT the FEEL AST: feel.Node.Repr() produces non-FEEL S-expressions that
// do not reparse). We reuse the verbatim source strings (Cell.Src, Expr.Src, Input.Domain),
// which the parser only TrimSpaces — hence idempotence: fmt(fmt(x)) == fmt(x).
//
// ACCEPTED LOSSES (the parser does not expose them — never conform in silence):
//   - COMMENTS (`# ...`, including column headers): dropped on read;
//   - the body of the `model` block (e.g. `rounding: half_even`): consumed, not stored;
//   - the original alignment/spacing and Cell.Col.
//
// These losses are documented and locked by a test; `feelc fmt` reports them on stderr. Everything else
// the parser stores (annotations, units, applicability, brackets, ...) must be written back: `fmt -w`
// rewrites the source of truth.
package fmtrules

import (
	"fmt"
	"strings"

	"github.com/maxgfr/feelc/internal/dsl"
	"github.com/maxgfr/feelc/internal/model"
)

// Source parses then re-formats a .rules source.
func Source(src string) (string, error) {
	m, err := dsl.Parse(src)
	if err != nil {
		return "", err
	}
	return Format(m), nil
}

// Format re-emits a model in canonical form.
func Format(m *model.Model) string {
	var b strings.Builder
	fmt.Fprintf(&b, "model %q {}\n", m.Name)

	if len(m.Inputs) > 0 {
		b.WriteString("\n")
		w := 0
		for _, in := range m.Inputs {
			if len(in.Name) > w {
				w = len(in.Name)
			}
		}
		for _, in := range m.Inputs {
			line := fmt.Sprintf("input %-*s : %s", w, in.Name, string(in.Type))
			if in.Domain != "" {
				line += " " + in.Domain
			}
			if in.Unit != "" {
				line += ` unit "` + in.Unit + `"`
			}
			writeMeta(&b, in.Meta)
			b.WriteString(strings.TrimRight(line, " ") + "\n")
		}
	}

	for _, td := range m.Types {
		b.WriteString("\n")
		fmt.Fprintf(&b, "type %s = context { ", td.Name)
		for i, f := range td.Fields {
			if i > 0 {
				b.WriteString(", ")
			}
			fmt.Fprintf(&b, "%s: %s", f.Name, string(f.Type))
		}
		b.WriteString(" }\n")
	}

	for _, bkm := range m.BKMs {
		b.WriteString("\n")
		params := make([]string, len(bkm.Params))
		for i, p := range bkm.Params {
			params[i] = fmt.Sprintf("%s: %s", p.Name, string(p.Type))
		}
		body := ""
		if bkm.Body != nil {
			body = bkm.Body.Src
		}
		fmt.Fprintf(&b, "bkm %s(%s): %s = %s\n", bkm.Name, strings.Join(params, ", "), string(bkm.Ret), body)
	}

	for _, d := range m.Decisions {
		b.WriteString("\n")
		writeDecision(&b, d)
	}
	return b.String()
}

// writeMeta writes the annotations of the next input/decision. A value holds no quote (the parser stops at it).
func writeMeta(b *strings.Builder, m model.Meta) {
	for _, a := range [][2]string{{"title", m.Title}, {"doc", m.Doc}, {"question", m.Question}, {"source", m.Source}} {
		if a[1] != "" {
			fmt.Fprintf(b, "@%s \"%s\"\n", a[0], a[1])
		}
	}
}

func writeDecision(b *strings.Builder, d model.Decision) {
	writeMeta(b, d.Meta)
	// One line when it can hold the whole decision; a percent literal is only read in block form.
	if d.Expr != nil && d.Applicable == nil && len(d.Needs) == 0 && d.HitPolicy == "" && len(d.Priority) == 0 &&
		!strings.HasSuffix(d.Expr.Src, "%") {
		fmt.Fprintf(b, "decision %s : %s = %s\n", d.Name, d.TypeName, d.Expr.Src)
		return
	}
	fmt.Fprintf(b, "decision %s : %s {\n", d.Name, d.TypeName)
	if len(d.Needs) > 0 {
		fmt.Fprintf(b, "  needs: %s\n", strings.Join(d.Needs, ", "))
	}
	if d.HitPolicy != "" {
		fmt.Fprintf(b, "  hit: %s\n", d.HitPolicy)
	}
	if len(d.Priority) > 0 {
		prio := make([]string, len(d.Priority))
		for i, c := range d.Priority {
			prio[i] = c.Src
		}
		fmt.Fprintf(b, "  priority: %s\n", strings.Join(prio, ", "))
	}
	if d.Bracket != "" {
		fmt.Fprintf(b, "  bracket: %s\n", d.Bracket)
	}
	if d.Expr != nil {
		fmt.Fprintf(b, "  = %s\n", d.Expr.Src)
	}
	if d.Applicable != nil {
		not := ""
		if d.ApplicableNeg {
			not = "not "
		}
		fmt.Fprintf(b, "  %sapplicable if %s\n", not, d.Applicable.Src)
	}

	// Max width per column (conditions and outputs), deterministic alignment -> idempotent.
	condW := make([]int, len(d.Needs))
	outW := []int{}
	widen := func(w []int, k, n int) []int {
		for len(w) <= k {
			w = append(w, 0)
		}
		w[k] = max(w[k], n)
		return w
	}
	for _, r := range d.Rules {
		if r.IsDefault {
			condW = widen(condW, 0, len("default"))
		}
		for j, c := range r.Conds {
			condW = widen(condW, j, len(c.Src))
		}
		for k, c := range r.Outputs {
			outW = widen(outW, k, len(c.Src))
		}
	}

	for _, r := range d.Rules {
		srcs := make([]string, len(r.Conds))
		for j, c := range r.Conds {
			srcs[j] = c.Src
		}
		if r.IsDefault {
			srcs = make([]string, len(condW))
			srcs[0] = "default"
		}
		cells := make([]string, len(srcs))
		for j, src := range srcs {
			cells[j] = fmt.Sprintf("%-*s", condW[j], src)
		}
		outs := make([]string, len(r.Outputs))
		for k, c := range r.Outputs {
			outs[k] = fmt.Sprintf("%-*s", outW[k], c.Src)
		}
		line := "  " + strings.Join(cells, " | ") + " => " + strings.Join(outs, " | ")
		b.WriteString(strings.TrimRight(line, " ") + "\n")
	}
	b.WriteString("}\n")
}
