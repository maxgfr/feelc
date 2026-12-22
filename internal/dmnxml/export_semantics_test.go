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
