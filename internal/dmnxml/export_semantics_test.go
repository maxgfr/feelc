package dmnxml_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/maxgfr/feelc/internal/dmnxml"
	"github.com/maxgfr/feelc/internal/dsl"
	"github.com/maxgfr/feelc/internal/engine"
)

// A bracket has no DMN construct and was exported as a table without inputs, without a warning. What is
// exported must decide the same.
func TestExportKeepsBrackets(t *testing.T) {
	src := `model "m" {}
input income : number unit "EUR"
decision tax : number {
  bracket: income
  [0..100) => 0%
  [100..200) => 11%
  >= 200 => 30.5%
}
decision rate : number {
  needs: income
  hit: first
  < 100 => 5%
  - => 10%
}`
	m, err := dsl.Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	xml, warns, err := dmnxml.Export(m)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(warns, "\n"), `unit "EUR"`) {
		t.Errorf("no warning about the unit in %q", warns)
	}
	back, _, err := dmnxml.Import(xml)
	if err != nil {
		t.Fatal(err)
	}
	for _, income := range []string{"-5", "0", "99.5", "100", "150", "200", "1000"} {
		in := map[string]any{"income": json.Number(income)}
		for _, d := range []string{"tax", "rate"} {
			want, err := engine.Run(src, d, in)
			if err != nil {
				t.Fatal(err)
			}
			got, err := engine.Run(back, d, in)
			if err != nil {
				t.Fatalf("%s: %v\n%s", d, err, back)
			}
			if fmt.Sprint(got) != fmt.Sprint(want) {
				t.Errorf("%s(%s) = %v after export, want %v", d, income, got, want)
			}
		}
	}
}

// Applicability was dropped without a warning: the exported decision applied to everyone.
func TestExportKeepsApplicability(t *testing.T) {
	m, err := dsl.Parse(`model "m" {}
input income : number
decision aid : number {
  = 200
  applicable if income < 150
}
decision malus : number {
  = 20%
  not applicable if income < 150
}`)
	if err != nil {
		t.Fatal(err)
	}
	xml, warns, err := dmnxml.Export(m)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"if income &lt; 150 then 200 else null", "if income &lt; 150 then null else 0.2"} {
		if !strings.Contains(string(xml), want) {
			t.Errorf("no %q in\n%s", want, xml)
		}
	}
	if len(warns) != 2 || !strings.Contains(warns[0], "`applicable if`") {
		t.Errorf("warnings: %q", warns)
	}
}

// Only an expression can carry a condition: on a table, export used to leave it out without a word.
func TestExportRefusesWhatDoesNotCompile(t *testing.T) {
	m, err := dsl.Parse("model \"m\" {}\ninput a : number\ndecision d : number {\n  needs: a\n  hit: first\n  applicable if a > 1\n  - => 1\n}")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := dmnxml.Export(m); err == nil || !strings.Contains(err.Error(), "applicable if") {
		t.Errorf("got %v", err)
	}
}

// A date output is a date for another engine too, and it comes back as it was.
func TestExportDateOutputs(t *testing.T) {
	src := "model \"m\" {}\ninput a : number\ndecision d : date {\n  needs: a\n  hit: unique\n  > 1 => \"2026-01-31\"\n  <= 1 => date(\"2026-02-01\")\n}"
	m, err := dsl.Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	xml, _, err := dmnxml.Export(m)
	if err != nil {
		t.Fatal(err)
	}
	back, _, err := dmnxml.Import(xml)
	if err != nil {
		t.Fatal(err)
	}
	for a, want := range map[int]string{5: "2026-01-31", 0: "2026-02-01"} {
		if out, err := engine.Run(back, "d", map[string]any{"a": a}); err != nil || out != want {
			t.Errorf("a=%d: got %v, %v\n%s", a, out, err, back)
		}
	}
}

// The order of the outputs decides the result of these two policies: it travels as <outputValues>, for every
// type of output, and the imported table answers the same.
func TestPriorityRoundTrip(t *testing.T) {
	for _, hit := range []string{"priority", "output order"} {
		for typ, v := range map[string][3]string{
			"string":  {`"reject <now>"`, `"review"`, `"approve"`},
			"number":  {"30%", "1", "2"},
			"boolean": {"true", "false", "null"},
			"date":    {`"2026-01-03"`, `date("2026-01-02")`, `"2026-01-01"`},
		} {
			outs := []string{v[1], v[0]}
			priority := v[0] + ", " + v[1]
			if v[2] != "null" {
				outs, priority = append(outs, v[2]), priority+", "+v[2]
			}
			src := "model \"m\" {}\ninput n : number\ndecision d : " + typ + " {\n  needs: n\n  hit: " + hit + "\n  priority: " + priority + "\n"
			for i, o := range outs {
				src += fmt.Sprintf("  >= %d => %s\n", i, o)
			}
			m, err := dsl.Parse(src + "}\n")
			if err != nil {
				t.Fatal(err)
			}
			xml, warns, err := dmnxml.Export(m)
			if err != nil {
				t.Fatal(err)
			}
			back, more, err := dmnxml.Import(xml)
			if err != nil || len(warns)+len(more) != 0 {
				t.Fatalf("%v %v %v", err, warns, more)
			}
			for n := range 4 {
				in := map[string]any{"n": n}
				want, err := engine.Run(src+"}\n", "d", in)
				if err != nil {
					t.Fatal(err)
				}
				if got, err := engine.Run(back, "d", in); err != nil || fmt.Sprint(got) != fmt.Sprint(want) {
					t.Errorf("%s of %ss, n=%d: %v, %v, want %v\n%s", hit, typ, n, got, err, want, back)
				}
			}
		}
	}
}

// What the import does not carry over is said, and the output of a table when no rule matches is carried over.
func TestImportOfOutputClauses(t *testing.T) {
	table := func(clause string) string {
		return `<definitions name="m"><inputData name="n"><variable typeRef="number"/></inputData><decision name="d"><decisionTable hitPolicy="FIRST">` +
			`<input><inputExpression typeRef="number"><text>n</text></inputExpression></input><output name="d" typeRef="string">` + clause + `</output>` +
			`<rule><inputEntry><text>&gt; 1</text></inputEntry><outputEntry><text>"a"</text></outputEntry></rule></decisionTable></decision></definitions>`
	}
	back, warns, err := dmnxml.Import([]byte(table(`<defaultOutputEntry><text>"b"</text></defaultOutputEntry>`)))
	if err != nil || len(warns) != 0 {
		t.Fatal(err, warns)
	}
	if got, err := engine.Run(back, "d", map[string]any{"n": 0}); err != nil || got != "b" {
		t.Errorf("%v %v\n%s", got, err, back)
	}
	if _, warns, err = dmnxml.Import([]byte(table(`<outputValues><text>"a","b"</text></outputValues>`))); err != nil || !strings.Contains(strings.Join(warns, ""), "outputValues") {
		t.Errorf("%v %v", warns, err)
	}
}

// `default` went out as one more rule: a conflict under UNIQUE and ANY, one more result under the policies
// that collect.
func TestExportKeepsDefault(t *testing.T) {
	for _, tc := range []struct{ typ, hit, rules string }{
		{"number", "hit: first", "< 5 => 1\ndefault => 9"},
		{"number", "hit: unique", "< 5 => 1\ndefault => 9"},
		{"number", "hit: any", "< 5 => 1\n< 3 => 1\ndefault => 9"},
		{"string", "hit: priority\npriority: \"c\", \"b\", \"a\"", "< 5 => \"a\"\n< 3 => \"b\"\ndefault => \"c\""},
		{"number", "hit: collect sum", "< 5 => 1\n< 3 => 2\ndefault => 9"},
		{"number", "hit: collect", "< 5 => 1\n< 3 => 2\ndefault => 9"},
		{"number", "hit: collect count", "< 5 => 1\n< 3 => 2\ndefault => 9"},
		{"number", "hit: rule order", "< 5 => 1\n< 3 => 2\ndefault => 9"},
	} {
		src := fmt.Sprintf("model \"m\" {}\ninput n : number\ndecision d : %s {\nneeds: n\n%s\n%s\n}", tc.typ, tc.hit, tc.rules)
		m, err := dsl.Parse(src)
		if err != nil {
			t.Fatal(err)
		}
		xml, _, err := dmnxml.Export(m)
		if err != nil {
			t.Fatalf("%s: %v", tc.hit, err)
		}
		back, _, err := dmnxml.Import(xml)
		if err != nil {
			t.Fatalf("%s: %v", tc.hit, err)
		}
		for _, n := range []string{"1", "4", "7"} {
			in := map[string]any{"n": json.Number(n)}
			want, err := engine.Run(src, "d", in)
			if err != nil {
				t.Fatalf("%s: %v", tc.hit, err)
			}
			if got, err := engine.Run(back, "d", in); err != nil || fmt.Sprint(got) != fmt.Sprint(want) {
				t.Errorf("%s: d(%s) = %v, %v after export, want %v", tc.hit, n, got, err, want)
			}
		}
	}
}
