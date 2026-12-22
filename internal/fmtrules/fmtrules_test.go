package fmtrules_test

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/maxgfr/feelc/internal/dsl"
	"github.com/maxgfr/feelc/internal/fmtrules"
	"github.com/maxgfr/feelc/internal/model"
)

func examplePaths(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, name := range []string{"credit", "benefits", "insurance", "promo"} {
		out = append(out, filepath.Join("..", "..", "examples", name, name+".rules"))
	}
	return out
}

// Idempotence: fmt(fmt(x)) == fmt(x) over the 4 examples + a mini one. And the output reparses without error.
func TestIdempotentAndReparses(t *testing.T) {
	srcs := map[string]string{
		"mini": `model "m" {}
input a : number
input bb : number
decision d : number {
  needs: a, bb
  hit: first
  >= 1 | < 2 => 10
  default => 0
}`,
	}
	for _, p := range examplePaths(t) {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		srcs[p] = string(b)
	}
	for name, src := range srcs {
		out1, err := fmtrules.Source(src)
		if err != nil {
			t.Fatalf("%s: fmt: %v", name, err)
		}
		out2, err := fmtrules.Source(out1)
		if err != nil {
			t.Fatalf("%s: formatted output does not reparse: %v\n%s", name, err, out1)
		}
		if out1 != out2 {
			t.Errorf("%s: non idempotent\n--- out1 ---\n%s\n--- out2 ---\n%s", name, out1, out2)
		}
	}
}

// Structural round-trip: Parse(Format(Parse(src))) preserves the structure (names, types, outputs).
func TestRoundTripStructure(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "examples", "credit", "credit.rules"))
	if err != nil {
		t.Fatal(err)
	}
	m1, err := dsl.Parse(string(b))
	if err != nil {
		t.Fatal(err)
	}
	out := fmtrules.Format(m1)
	m2, err := dsl.Parse(out)
	if err != nil {
		t.Fatalf("reformat does not reparse: %v\n%s", err, out)
	}
	if m1.Name != m2.Name {
		t.Errorf("name %q != %q", m1.Name, m2.Name)
	}
	if len(m1.Inputs) != len(m2.Inputs) {
		t.Errorf("inputs %d != %d", len(m1.Inputs), len(m2.Inputs))
	}
	if len(m1.Decisions) != len(m2.Decisions) {
		t.Fatalf("decisions %d != %d", len(m1.Decisions), len(m2.Decisions))
	}
	for i := range m1.Decisions {
		d1, d2 := m1.Decisions[i], m2.Decisions[i]
		if d1.Name != d2.Name || d1.TypeName != d2.TypeName {
			t.Errorf("decision %d: (%s:%s) != (%s:%s)", i, d1.Name, d1.TypeName, d2.Name, d2.TypeName)
		}
		if len(d1.Rules) != len(d2.Rules) {
			t.Errorf("decision %q: %d rules != %d", d1.Name, len(d1.Rules), len(d2.Rules))
		}
	}
}

// Accepted LOSSES: comments and the body of the `model` block (rounding:) are absent from the output.
func TestDocumentedLosses(t *testing.T) {
	src := `model "m" {
  rounding: half_even
}
input a : number   # the score
decision d : number {
  needs: a
  hit: first
  # col => out
  >= 1 => 10
  default => 0
}`
	out, err := fmtrules.Source(src)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "rounding") {
		t.Errorf("expected loss: `rounding:` must not survive\n%s", out)
	}
	if strings.Contains(out, "#") || strings.Contains(out, "the score") || strings.Contains(out, "col => out") {
		t.Errorf("expected loss: comments must not survive\n%s", out)
	}
	// The essential structure is preserved.
	if !strings.Contains(out, `model "m" {}`) || !strings.Contains(out, "decision d : number") {
		t.Errorf("structure not preserved\n%s", out)
	}
}

// everything holds each construct the parser stores: fmt rewrites the source of truth, so it must write
// all of them back.
const everything = `model "all" {}
@title "Income"
@doc "Before tax"
@question "What do you earn?"
@source "Form 1"
input income : number >= 0 unit "EUR"
input plan : string in {"unit price", "flat"}
input ok : boolean
type Out = context { rate: number, label: string }
bkm half(x: number): number = x / 2
@title "Aid"
decision aid : number {
  = 200
  applicable if income < 1500
}
decision malus : number {
  = half(income)
  not applicable if ok
}
decision share : number {
  = 30%
}
@source "Tax code"
decision tax : number {
  bracket: income
  [0..100) => 0%
  >= 100 => 11%
}
decision any_ok : boolean = some of {ok, ok} satisfies ?
decision grade : string {
  needs: income, plan
  hit: priority
  priority: "a", "b"
  >= 10 | "flat" => "a"
  - | - => "b"
}
decision out : Out {
  needs: ok
  hit: first
  true => 5% | "yes"
  default => 0 | "no"
}`

// bare drops what formatting changes on purpose: positions, and the AST that points into them.
func bare(t *testing.T, src string) *model.Model {
	t.Helper()
	m, err := dsl.Parse(src)
	if err != nil {
		t.Fatalf("%v\n%s", err, src)
	}
	cell := func(c *model.Cell) {
		if c != nil {
			c.Node, c.Line, c.Col = nil, 0, 0
		}
	}
	for i := range m.Inputs {
		m.Inputs[i].Line = 0
	}
	for i := range m.Types {
		m.Types[i].Line = 0
	}
	for i := range m.BKMs {
		m.BKMs[i].Line = 0
		cell(m.BKMs[i].Body)
	}
	for i := range m.Decisions {
		d := &m.Decisions[i]
		d.Line = 0
		cell(d.Expr)
		cell(d.Applicable)
		for j := range d.Priority {
			cell(&d.Priority[j])
		}
		for j := range d.Rules {
			d.Rules[j].Line = 0
			for k := range d.Rules[j].Conds {
				cell(&d.Rules[j].Conds[k])
			}
			for k := range d.Rules[j].Outputs {
				cell(&d.Rules[j].Outputs[k])
			}
		}
	}
	return m
}

func TestFormatLosesNothingTheParserReads(t *testing.T) {
	srcs := map[string]string{"everything": everything}
	paths, _ := filepath.Glob(filepath.Join("..", "..", "examples", "*", "*.rules"))
	more, _ := filepath.Glob(filepath.Join("..", "..", "sample-project", "*.rules"))
	if paths = append(paths, more...); len(paths) < 8 {
		t.Fatalf("examples not found: %v", paths)
	}
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		srcs[p] = string(b)
	}
	for name, src := range srcs {
		out, err := fmtrules.Source(src)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if want, got := bare(t, src), bare(t, out); !reflect.DeepEqual(want, got) {
			t.Errorf("%s: formatting changed the model\nwant %+v\ngot  %+v\n%s", name, want, got, out)
		}
		if again, err := fmtrules.Source(out); err != nil || again != out {
			t.Errorf("%s: not idempotent (%v)\n%s\n%s", name, err, out, again)
		}
	}
}

// A row with more cells than `needs` is an error of the source: fmt must not hide it by dropping a cell.
func TestFormatKeepsExtraCells(t *testing.T) {
	out, err := fmtrules.Source("model \"m\" {}\ninput a : number\ndecision d : number {\n  needs: a\n  hit: first\n  > 1 | > 2 => 3\n}")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "> 1 | > 2 => 3") {
		t.Errorf("cell dropped:\n%s", out)
	}
}
