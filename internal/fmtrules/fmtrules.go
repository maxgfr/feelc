// Package fmtrules re-emits a .rules source in a canonical and idempotent form: spacing, indentation, blank
// lines and column alignment. It works on the source lines, in their order, and only changes the white space
// around what is on them, so that `feelc fmt -w` never loses what the author wrote: comments and the body of
// the `model` block included. Source checks that before it returns.
//
// Comments:
//   - on their own line, they keep their place, at the indentation of what surrounds them;
//   - at the end of a line, they follow it, aligned when consecutive lines have one;
//   - with the shape of a table row (`# score | dti => result`), they are aligned with the columns.
package fmtrules

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/maxgfr/feelc/internal/dsl"
	"github.com/maxgfr/feelc/internal/model"
)

// Source parses then re-formats a .rules source.
func Source(src string) (string, error) {
	m, err := dsl.Parse(src)
	if err != nil {
		return "", err
	}
	out := format(m, strings.Split(src, "\n"))
	if err := checkNothingLost(src, out); err != nil {
		return "", err
	}
	return out, nil
}

// outLine: a formatted line; code is "" for a comment on its own line.
type outLine struct{ code, comment string }

type formatter struct {
	src []string
	out []outLine
	i   int // next source line
}

func format(m *model.Model, src []string) string {
	f := &formatter{src: src}
	lines := map[int]string{} // canonical text of the one-line declarations, by source line
	blocks := map[int]model.Decision{}
	for _, t := range m.Types {
		lines[t.Line] = typeLine(t)
	}
	for _, b := range m.BKMs {
		lines[b.Line] = bkmLine(b)
	}
	for _, d := range m.Decisions {
		if d.Expr != nil && d.Expr.Line == d.Line {
			lines[d.Line] = fmt.Sprintf("decision %s : %s = %s", d.Name, typeText(d), d.Expr.Src)
		} else {
			blocks[d.Line] = d
		}
	}
	nameW := 0
	inputs := map[int]bool{}
	for _, in := range m.Inputs {
		inputs[in.Line] = true
		nameW = max(nameW, utf8.RuneCountInString(in.Name))
	}

	prev, start := "", 0 // kind of the last declaration, and the output index after it
	for f.i < len(f.src) {
		no := f.i + 1
		code, comment := f.next()
		if code == "" {
			f.add("", comment)
			continue
		}
		if code[0] == '@' {
			key, val, _ := strings.Cut(strings.TrimSpace(code[1:]), `"`)
			f.add(keep("@"+strings.TrimSpace(key)+` "`+val, code), comment)
			continue
		}
		kind, _, _ := strings.Cut(code, " ")
		if prev != "" && (prev != "input" || kind != "input") {
			f.separate(start)
		}
		d, isBlock := blocks[no]
		switch {
		case isBlock:
			f.add(keep(fmt.Sprintf("decision %s : %s {", d.Name, typeText(d)), code), comment)
			f.body(false, decisionWriter(d, f.src))
		case kind == "model":
			f.modelBlock(code, comment)
		case inputs[no]:
			f.add(keep(inputLine(code, nameW), code), comment)
		default:
			f.add(keep(lines[no], code), comment)
		}
		prev, start = kind, len(f.out)
	}
	return f.String()
}

// next consumes a source line and returns its code and its comment, trimmed.
func (f *formatter) next() (code, comment string) {
	code, comment = dsl.SplitComment(f.src[f.i])
	f.i++
	return strings.TrimSpace(code), strings.TrimRightFunc(comment, unicode.IsSpace)
}

// add appends a line. Blank lines are kept, one at a time, and none opens a file or a block.
func (f *formatter) add(code, comment string) {
	if code == "" && comment == "" {
		if n := len(f.out); n == 0 || f.out[n-1] == (outLine{}) || strings.HasSuffix(f.out[n-1].code, "{") {
			return
		}
	}
	f.out = append(f.out, outLine{code, comment})
}

// separate makes sure that there is a blank line after the output line `at`: before the comments and
// annotations of the next declaration, unless the author already left one among them.
func (f *formatter) separate(at int) {
	for _, l := range f.out[at:] {
		if l == (outLine{}) {
			return
		}
	}
	f.out = append(f.out[:at], append([]outLine{{}}, f.out[at:]...)...)
}

func (f *formatter) trimBlank() {
	for n := len(f.out); n > 0 && f.out[n-1] == (outLine{}); n-- {
		f.out = f.out[:n-1]
	}
}

// body formats the lines of a block up to its `}`; write gives the canonical text of a line, from its number
// (from 1), its code and its comment.
func (f *formatter) body(inModel bool, write func(no int, code, comment string) (string, string)) {
	for f.i < len(f.src) {
		no := f.i + 1
		code, comment := f.next()
		if strings.HasPrefix(code, "}") {
			f.trimBlank()
			f.add(code, comment)
			return
		}
		if code == "" && comment == "" {
			f.add("", "")
			continue
		}
		text, note := write(no, code, comment)
		if code == "" {
			f.add("", "  "+note)
		} else {
			f.add("  "+keep(text, code), note)
		}
		if inModel && strings.Contains(code, "}") { // a `model` body closed on the line of its last setting
			return
		}
	}
}

func (f *formatter) modelBlock(code, comment string) {
	head, rest, _ := strings.Cut(code, "{")
	name := strings.TrimSpace(strings.TrimPrefix(head, "model"))
	inner, tail, closed := strings.Cut(rest, "}")
	if inner = strings.TrimSpace(inner); inner != "" {
		inner = " " + inner
		if closed {
			inner += " "
		}
	}
	text := "model " + name + " {" + inner
	if closed {
		text += "}" + tail
	}
	f.add(keep(text, code), comment)
	if !closed {
		f.body(true, func(_ int, code, comment string) (string, string) { return code, comment })
	}
}

func inputLine(code string, nameW int) string {
	name, spec, _ := strings.Cut(strings.TrimPrefix(code, "input"), ":")
	typ := ""
	if fields := strings.Fields(spec); len(fields) > 0 {
		typ = fields[0]
	}
	rest := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(spec), typ))
	return strings.TrimSpace("input " + pad(strings.TrimSpace(name), nameW) + " : " + typ + " " + rest)
}

func typeText(d model.Decision) string {
	if d.Unit != "" {
		return d.TypeName + ` unit "` + d.Unit + `"`
	}
	return d.TypeName
}

func typeLine(t model.TypeDecl) string {
	return "type " + t.Name + " = context { " + fieldList(t.Fields) + " }"
}

func bkmLine(b model.BKM) string {
	return fmt.Sprintf("bkm %s(%s): %s = %s", b.Name, fieldList(b.Params), b.Ret, b.Body.Src)
}

func fieldList(fields []model.Field) string {
	parts := make([]string, len(fields))
	for i, f := range fields {
		parts[i] = f.Name + ": " + string(f.Type)
	}
	return strings.Join(parts, ", ")
}

// row: the cells of a table line.
type row struct{ conds, outs []string }

// decisionWriter returns the canonical text of the lines of d's body.
func decisionWriter(d model.Decision, src []string) func(int, string, string) (string, string) {
	rows := map[int]row{}
	for _, r := range d.Rules {
		t := row{conds: srcs(r.Conds), outs: srcs(r.Outputs)}
		if r.IsDefault {
			t.conds = append([]string{"default"}, make([]string, max(len(d.Needs), 1)-1)...)
		}
		rows[r.Line] = t
	}
	if len(d.Rules) > 0 { // comments with the shape of a row: the usual column header, or a disabled row
		for no := d.Line + 1; no <= len(src); no++ {
			code, comment := dsl.SplitComment(src[no-1])
			if code = strings.TrimSpace(code); code == "}" {
				break
			}
			if t, ok := commentRow(comment); ok && code == "" && sameShape(t, rows[d.Rules[0].Line]) {
				rows[no] = t
			}
		}
	}
	var condW, outW []int
	for _, t := range rows {
		condW, outW = widen(condW, t.conds), widen(outW, t.outs)
	}

	return func(no int, code, comment string) (string, string) {
		if t, ok := rows[no]; ok {
			text := strings.TrimSpace(line(t.conds, condW) + " => " + line(t.outs, outW))
			if code == "" {
				return "", text
			}
			return text, comment
		}
		for _, k := range []string{"needs:", "priority:"} {
			if v, ok := strings.CutPrefix(code, k); ok {
				return k + " " + commaList(v), comment
			}
		}
		for _, k := range []string{"hit:", "bracket:", "not applicable if", "applicable if", "="} {
			if v, ok := strings.CutPrefix(code, k); ok {
				return k + " " + strings.TrimSpace(v), comment
			}
		}
		return code, comment
	}
}

func srcs(cells []model.Cell) []string {
	out := make([]string, len(cells))
	for i, c := range cells {
		out[i] = c.Src
	}
	return out
}

func commentRow(comment string) (row, bool) {
	conds, outs, ok := strings.Cut(strings.TrimPrefix(comment, "#"), "=>")
	if !ok {
		return row{}, false
	}
	t := row{conds: trimAll(strings.Split(conds, "|")), outs: trimAll(strings.Split(outs, "|"))}
	t.conds[0] = strings.TrimSpace("# " + t.conds[0])
	return t, true
}

func sameShape(a, b row) bool { return len(a.conds) == len(b.conds) && len(a.outs) == len(b.outs) }

func trimAll(xs []string) []string {
	for i := range xs {
		xs[i] = strings.TrimSpace(xs[i])
	}
	return xs
}

func commaList(s string) string {
	var out []string
	for _, x := range trimAll(strings.Split(s, ",")) {
		if x != "" {
			out = append(out, x)
		}
	}
	return strings.Join(out, ", ")
}

func widen(w []int, cells []string) []int {
	for i, c := range cells {
		if i == len(w) {
			w = append(w, 0)
		}
		w[i] = max(w[i], utf8.RuneCountInString(c))
	}
	return w
}

func line(cells []string, w []int) string {
	out := make([]string, len(cells))
	for i, c := range cells {
		out[i] = pad(c, w[i])
	}
	return strings.Join(out, " | ")
}

func pad(s string, w int) string {
	return s + strings.Repeat(" ", max(0, w-utf8.RuneCountInString(s)))
}

// String joins the lines, end-of-line comments of consecutive lines aligned.
func (f *formatter) String() string {
	f.trimBlank()
	var b strings.Builder
	for i := 0; i < len(f.out); {
		end, w := i, 0
		for end < len(f.out) && f.out[end].code != "" && f.out[end].comment != "" {
			w = max(w, utf8.RuneCountInString(f.out[end].code))
			end++
		}
		if end == i {
			b.WriteString(f.out[i].code + f.out[i].comment + "\n")
			i++
			continue
		}
		for ; i < end; i++ {
			b.WriteString(pad(f.out[i].code, w) + "  " + f.out[i].comment + "\n")
		}
	}
	return b.String()
}

// keep returns the canonical text of a line, or the line as it was if the canonical text says anything else.
func keep(canonical, code string) string {
	if squeeze(canonical) == squeeze(code) {
		return canonical
	}
	return code
}

// squeeze drops what formatting may change: white space, and the separators of empty cells and items.
// Strings are left alone.
func squeeze(s string) string {
	inStr := false
	return strings.Map(func(r rune) rune {
		if r == '"' {
			inStr = !inStr
		}
		if !inStr && (unicode.IsSpace(r) || r == '|' || r == ',') {
			return -1
		}
		return r
	}, s)
}

// checkNothingLost compares, line by line, what the two texts say. format is written so that they always
// agree; `fmt -w` replaces the only copy of the rules, so that is checked and not assumed.
func checkNothingLost(before, after string) error {
	type said struct {
		no                  int
		text, code, comment string
	}
	read := func(src string) []said {
		var out []said
		for i, l := range strings.Split(src, "\n") {
			code, comment := dsl.SplitComment(l)
			comment = strings.Join(strings.Fields(comment), "")
			if c := squeeze(code); c != "" || comment != "" {
				out = append(out, said{i + 1, strings.TrimSpace(l), c, comment})
			}
		}
		return out
	}
	a, b := read(before), read(after)
	for i, l := range a {
		if i >= len(b) || l.code != b[i].code || l.comment != b[i].comment {
			return fmt.Errorf("line %d would be lost or changed, nothing was formatted: %s", l.no, l.text)
		}
	}
	if len(b) > len(a) {
		return fmt.Errorf("formatting would add a line, nothing was formatted: %s", b[len(a)].text)
	}
	return nil
}
