package fmtrules_test

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/maxgfr/feelc/internal/dsl"
	"github.com/maxgfr/feelc/internal/fmtrules"
	"github.com/maxgfr/feelc/internal/ir"
	"github.com/maxgfr/feelc/internal/loader"
	"github.com/maxgfr/feelc/internal/model"
)

// everything holds each construct the parser stores: fmt rewrites the source of truth, so it must write
// all of them back.
const everything = `# Header of the file
model "all" { # one setting
  rounding: half_even   # the only way
}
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

// comments lists the comments of src, white space aside.
func comments(src string) []string {
	var out []string
	for _, l := range strings.Split(src, "\n") {
		if _, c := dsl.SplitComment(l); c != "" {
			out = append(out, strings.Join(strings.Fields(c), ""))
		}
	}
	return out
}

// hashWithoutLines is the hash of a compiled model, the line numbers it holds aside.
func hashWithoutLines(t *testing.T, cm *ir.CompiledModel) string {
	t.Helper()
	for i := range cm.Decisions {
		d := &cm.Decisions[i]
		d.Line = 0
		if d.Table == nil {
			continue
		}
		for j := range d.Table.Rules {
			d.Table.Rules[j].Line = 0
			for k := range d.Table.Rules[j].Conds {
				d.Table.Rules[j].Conds[k].Line = 0
			}
		}
	}
	h, err := ir.Hash(cm)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", h)
}

// Every model file of the repository, and one with every construct: formatting changes neither the meaning
// nor the comments, and formatting again changes nothing.
func TestFormatLosesNothing(t *testing.T) {
	srcs := map[string]string{"everything": everything, "crlf": strings.ReplaceAll(everything, "\n", "\r\n")}
	root := filepath.Join("..", "..")
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == "node_modules" || d.Name() == ".git") {
			return filepath.SkipDir
		}
		if filepath.Ext(p) == ".rules" {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			srcs[p] = string(b)
		}
		return nil
	})
	if err != nil || len(srcs) < 90 {
		t.Fatalf("model files: %d, %v", len(srcs), err)
	}
	compiled := 0
	for name, src := range srcs {
		out, err := fmtrules.Source(src)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if want, got := bare(t, src), bare(t, out); !reflect.DeepEqual(want, got) {
			t.Errorf("%s: formatting changed the model\nwant %+v\ngot  %+v\n%s", name, want, got, out)
		}
		if want, got := comments(src), comments(out); !reflect.DeepEqual(want, got) {
			t.Errorf("%s: comments\nwant %q\ngot  %q", name, want, got)
		}
		if strings.Contains(src, "rounding:") != strings.Contains(out, "rounding:") {
			t.Errorf("%s: the model body changed\n%s", name, out)
		}
		if again, err := fmtrules.Source(out); err != nil || again != out {
			t.Errorf("%s: not idempotent (%v)\n%s\n%s", name, err, out, again)
		}
		if cm, _, _, err := loader.Compile([]byte(src)); err == nil {
			compiled++
			after, _, _, err := loader.Compile([]byte(out))
			if err != nil {
				t.Errorf("%s: no longer compiles: %v", name, err)
			} else if h1, h2 := hashWithoutLines(t, cm), hashWithoutLines(t, after); h1 != h2 {
				t.Errorf("%s: the compiled model changed", name)
			}
		}
	}
	if compiled < 80 {
		t.Errorf("only %d models compile", compiled)
	}
}

func TestFormatPlacesComments(t *testing.T) {
	src := `# Aid rules, v3


# reviewed in May
model "m" {rounding: half_even}  # exact
input a:number # score
input longer : number   # the "other" # one
# --- decisions ---
@title   "Rate"   # shown in the UI
decision d : number {   # first match

      needs: a,longer
  hit:first
  #  a | longer => rate
     < 5 | - => 10 # low
  # < 7 | "x" => 20
     # nobody asked for more
     - | >= 100 => 20      # high

  default => 0

}
# end`
	want := `# Aid rules, v3

# reviewed in May
model "m" { rounding: half_even }  # exact

input a      : number  # score
input longer : number  # the "other" # one

# --- decisions ---
@title "Rate"          # shown in the UI
decision d : number {  # first match
  needs: a, longer
  hit: first
  # a     | longer => rate
  < 5     | -      => 10  # low
  # < 7   | "x"    => 20
  # nobody asked for more
  -       | >= 100 => 20  # high

  default |        => 0
}
# end
`
	got, err := fmtrules.Source(src)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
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
