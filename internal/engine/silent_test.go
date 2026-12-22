package engine_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/maxgfr/feelc/internal/diag"
	"github.com/maxgfr/feelc/internal/engine"
	"github.com/maxgfr/feelc/internal/explain"
	"github.com/maxgfr/feelc/internal/ir"
	"github.com/maxgfr/feelc/internal/loader"
)

const typedModel = `model "m" {}
input member : boolean
input plan : string
input age : number
input since : date
decision fee : number {
  needs: member, plan, age
  hit: first
  true  | -    | -    => 0
  -     | "pro" | -   => 5
  -     | -    | = 18 => 7
  default => 10
}
decision d : date = since`

// An input of another type than declared matched no cell and fell to the `default` line: a wrong answer
// with no error (ADR 0003 wants one).
func TestInputOfAnotherTypeIsAnError(t *testing.T) {
	ok := map[string]any{"member": false, "plan": "free", "age": json.Number("18")}
	if out, err := engine.Run(typedModel, "fee", ok); err != nil || numText(t, out) != "7" {
		t.Fatalf("well typed: %v, %v", out, err)
	}
	for name, bad := range map[string]any{"member": "true", "plan": json.Number("1"), "age": "18"} {
		in := map[string]any{"member": false, "plan": "free", "age": json.Number("18"), name: bad}
		if out, err := engine.Run(typedModel, "fee", in); err == nil || !strings.Contains(err.Error(), `input "`+name+`": expected a `) {
			t.Errorf("%s=%#v: got %v, %v", name, bad, out, err)
		}
		in[name] = nil // null stays a value
		if _, err := engine.Run(typedModel, "fee", in); err != nil {
			t.Errorf("%s=null: %v", name, err)
		}
	}
	// Several bad inputs: the same message every time.
	for i := 0; i < 20; i++ {
		_, err := engine.Run(typedModel, "fee", map[string]any{"member": 1, "plan": 1, "age": "x"})
		if err == nil || !strings.Contains(err.Error(), `"age"`) {
			t.Fatalf("got %v", err)
		}
	}
}

// What the parser or the compiler used to accept and then ignore.
func TestIgnoredDeclarationsAreErrors(t *testing.T) {
	head := "model \"m\" {}\ninput a : number\n"
	for name, c := range map[string][2]string{
		"decision twice":           {"decision d : number = 1\ndecision d : number = 2", "already declared on line 3"},
		"input twice":              {"input a : string\ndecision d : number = 1", "already declared on line 2"},
		"input and decision":       {"decision a : number = 1", "already declared on line 2"},
		"type twice":               {"type T = context { x: number }\ntype T = context { y: number }", "already declared"},
		"bkm twice":                {"bkm f(x: number): number = x\nbkm f(x: number): number = 2 * x", "already declared"},
		"two default lines":        {"decision d : number {\n  needs: a\n  hit: first\n  > 1 => 1\n  default => 2\n  default => 3\n}", "only one `default`"},
		"applicability of bracket": {"decision d : number {\n  bracket: a\n  >= 0 => 10%\n  applicable if a > 5\n}", "cannot be combined"},
		"expression and rules":     {"decision d : number {\n  needs: a\n  hit: first\n  = 1\n  > 1 => 2\n}", "cannot be combined"},
		"expression and bracket":   {"decision d : number {\n  = 1\n  bracket: a\n  >= 0 => 10%\n}", "cannot be combined"},
	} {
		if out, err := engine.Run(head+c[0], "d", map[string]any{"a": 1}); err == nil || !strings.Contains(err.Error(), c[1]) {
			t.Errorf("%s: got %v, %v; want an error with %q", name, out, err, c[1])
		}
	}
}

// Domains and cells nothing can satisfy. The verifier found no point to test, or no number to sort, and
// panicked: one such line stopped the CLI and the MCP server.
func TestImpossibleDomainsAndBoundsAreErrors(t *testing.T) {
	for name, c := range map[string][3]string{
		"reversed":          {"number in [10..0]", "> 0", "domain is reversed"},
		"reversed cell":     {"number", "[10..0]", "is reversed"},
		"reversed in a not": {"number", "not([10..0))", "is reversed"},
		"open on one point": {"number in (1..1)", "> 0", "domain is empty"},
		"no member":         {"number in {}", "> 0", "domain is empty"},
		"string bounds":     {`number in ["a".."b"]`, "> 0", "must be numbers"},
		"string bound":      {`number >= "a"`, "> 0", "must be numbers"},
		"range on a string": {"string >= 0", `"x"`, "needs a number input"},
		"string comparison": {"string", `< "b"`, "only numbers can be compared"},
		"string range":      {"string", `["a".."b"]`, "bounds must be numbers"},
		"dates":             {`date >= date("2026-01-01")`, "-", "is not supported"},
		"range of dates":    {`date in [date("2026-01-01")..date("2026-12-31")]`, "-", "is not supported"},
		"computed":          {"number >= 5 * 2", "> 0", "is not supported"},
		"words":             {"number between 1 and 5", "> 0", "is not supported"},
		"another operator":  {"number != 0", "> 0", "is not supported"},
		"in a set":          {"string", `"x", > "b"`, "only numbers can be compared"},
	} {
		src := "model \"m\" {}\ninput a : " + c[0] + "\ndecision d : number {\n  needs: a\n  hit: first\n  " + c[1] + " => 1\n  default => 2\n}"
		if _, _, _, err := loader.Compile([]byte(src)); err == nil || !strings.Contains(err.Error(), c[2]) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	_, _, _, err := loader.Compile([]byte("model \"m\" {}\ninput a : number\ndecision d : number {\n  bracket: a\n  [10..0) => 10%\n}"))
	if e, ok := asDiag(err); !ok || !strings.Contains(e.Suggestion, "[0..10]") {
		t.Errorf("reversed tranche: got %v", err)
	}
	if _, _, _, err := loader.Compile([]byte("model \"m\" {}\ninput a : number in [1..1]\ndecision d : number {\n  needs: a\n  hit: first\n  1 => 1\n}")); err != nil {
		t.Errorf("a domain of one value: %v", err)
	}
}

// Bounds that are computed are written as two comparisons, which is what FEEL says a range means
// (`? in [lo..hi]` is `? >= lo and ? <= hi`): a reversed one holds nothing, and that is no error.
func TestReversedComputedBoundsHoldNothing(t *testing.T) {
	src := "model \"m\" {}\ninput a : number\ninput lo : number\ninput hi : number\ndecision d : string {\n  needs: a\n  hit: first\n  (? >= lo) and (? <= hi) => \"in\"\n  default => \"out\"\n}"
	for hi, want := range map[int]string{10: "in", 0: "out"} {
		if out, err := engine.Run(src, "d", map[string]any{"a": 5, "lo": 3, "hi": hi}); err != nil || out != want {
			t.Errorf("hi=%d: got %v, %v", hi, out, err)
		}
	}
}

// A table output of another type than declared was returned as it was.
func TestTableOutputsHaveTheDeclaredType(t *testing.T) {
	table := func(typ, hit, out string) string {
		return "model \"m\" {}\ninput a : number\ntype T = context { n: number, s: string }\ndecision d : " + typ + " {\n  needs: a\n  hit: " + hit + "\n  > 1 => " + out + "\n  default => " + out + "\n}"
	}
	for name, c := range map[string][3]string{
		"string for a number":    {"number", "first", `"abc"`},
		"number for a string":    {"string", "first", "1"},
		"string for a boolean":   {"boolean", "first", `"true"`},
		"field of a context":     {"T", "first", `"x" | "y"`},
		"not a date":             {"date", "first", `"soon"`},
		"number for a duration":  {"duration", "first", "3"},
		"date for a duration":    {"duration", "first", `date("2026-01-01")`},
		"collected":              {"number", "collect", `"abc"`},
		"count that is a string": {"string", "collect count", `"abc"`},
		"priority value":         {"string", "priority\n  priority: \"a\", 1", `"a"`},
	} {
		_, _, _, err := loader.Compile([]byte(table(c[0], c[1], c[2])))
		if e, ok := asDiag(err); !ok || e.Code != diag.CodeType {
			t.Errorf("%s: got %v", name, err)
		}
	}
	for name, c := range map[string][4]string{
		"number":        {"number", "first", "30%", "0.3"},
		"date":          {"date", "first", `date("2026-01-31")`, "2026-01-31"},
		"date string":   {"date", "first", `"2026-01-31"`, "2026-01-31"},
		"duration":      {"duration", "first", `"P3D"`, "P3D"},
		"count strings": {"number", "collect count", `"abc"`, "1"},
	} {
		if out, err := engine.Run(table(c[0], c[1], c[2]), "d", map[string]any{"a": 5}); err != nil || fmt.Sprint(out) != c[3] {
			t.Errorf("%s: got %v, %v", name, out, err)
		}
	}
	// A date output is a date for the decisions that use it, and not only text that looks like one.
	src := table("date", "first", `"2026-01-31"`) + "\ndecision next : date = d + duration(\"P1D\")"
	if out, err := engine.Run(src, "next", map[string]any{"a": 5}); err != nil || out != "2026-02-01" {
		t.Errorf("next: got %v, %v", out, err)
	}
}

// The name of a decision replaced what the model computes. A name the model does not have is a likely typo
// when an input is missing, and an extra field of the caller's record when none is.
func TestUnknownInputs(t *testing.T) {
	src := "model \"m\" {}\ninput income : number\ninput age : number\ninput other : number\ndecision ratio : number = income / 2\ndecision d : number {\n  needs: ratio, age\n  hit: first\n  > 10 | - => 1\n  - | > 18 => 2\n  default => 3\n}\ndecision fixed : number = 1"
	cm, _, _, err := loader.Compile([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	type in = map[string]any
	for name, c := range map[string]struct {
		decision string
		input    in
		want     []string // parts of the error; none: the input is accepted
	}{
		"complete":             {"d", in{"income": 100, "age": 1}, nil},
		"extra fields":         {"d", in{"income": 100, "age": 1, "id": "x", "incom": 1, "address": in{"city": "x"}, "tags": []any{1}}, nil},
		"unneeded is missing":  {"ratio", in{"income": 100, "id": "x"}, nil},
		"nothing needed":       {"fixed", in{"id": "x"}, nil},
		"null is not missing":  {"d", in{"income": 100, "age": nil, "id": 1}, nil},
		"typo":                 {"d", in{"incom": 100, "age": 1}, []string{`input "incom"`, `lacks "income"`, `did you mean "income"?`}},
		"typo in the case":     {"d", in{"Income": 100, "age": 1}, []string{`did you mean "income"?`}},
		"typo among the extra": {"d", in{"address": "x", "zip": 1, "income": 100, "agee": 1}, []string{`input "agee"`, `did you mean "age"?`}},
		"typo below":           {"d", in{"incomes": 100, "age": 1}, []string{`input "incomes"`}},
		"two missing":          {"d", in{"incom": 100}, []string{`lacks "age", "income"`, `did you mean "income"?`}},
		"nothing alike":        {"d", in{"income": 100, "customer": 1}, []string{`input "customer"`, `lacks "age"`}},
		"decision":             {"d", in{"income": 100, "age": 1, "ratio": 50}, []string{`input "ratio"`, "is a decision"}},
		"decision, null":       {"d", in{"income": 100, "age": 1, "ratio": nil}, []string{"is a decision"}},
	} {
		_, runErr := engine.Eval(cm, c.decision, c.input)
		_, explainErr := explain.Explain(cm, c.decision, c.input)
		_, fullErr := explain.ExplainFull(cm, c.decision, c.input)
		for path, err := range map[string]error{"run": runErr, "explain": explainErr, "explain full": fullErr} {
			if (err == nil) != (c.want == nil) {
				t.Errorf("%s, %s: got %v", name, path, err)
			}
			for _, part := range c.want {
				if err != nil && !strings.Contains(err.Error(), part) {
					t.Errorf("%s, %s: got %v, want %q", name, path, err, part)
				}
			}
		}
		if name == "nothing alike" && strings.Contains(fmt.Sprint(runErr), "did you mean") {
			t.Errorf("got a guess: %v", runErr)
		}
	}
	if got := ir.UnknownInputs(cm, in{"income": 1, "ratio": 1, "b": 1, "a": 1}); fmt.Sprint(got) != "[a b]" {
		t.Errorf("unknown: %v", got)
	}
}

// What the parser read and then ignored.
func TestIgnoredLinesAreErrors(t *testing.T) {
	const rest = "\ninput a : number\ndecision d : number = a"
	table := func(lines string) string {
		return "model \"m\" {}\ninput a : number\ndecision d : number {\n" + lines + "\n  > 1 => 1\n}"
	}
	for name, c := range map[string][2]string{
		"rounding":        {"model \"m\" { rounding: half_up }" + rest, "always rounds half_even"},
		"rounding block":  {"model \"m\" {\n  rounding: up\n}" + rest, "line 2: "},
		"setting":         {"model \"m\" {\n  precision: 3\n}" + rest, "unknown model setting"},
		"after the model": {"model \"m\" {} input b : number" + rest, "unexpected"},
		"no brace":        {"model \"m\"" + rest, "expects `{`"},
		"model open":      {"model \"m\" {" + "\n", "missing `}`"},
		"model twice":     {"model \"m\" {}\nmodel \"n\" {}" + rest, "only one"},
		"hit twice":       {table("  needs: a\n  hit: first\n  hit: unique"), "already given on line 5"},
		"needs twice":     {table("  needs: a\n  needs: a\n  hit: first"), "already given on line 4"},
		"both applicable": {"model \"m\" {}\ninput a : number\ndecision d : number {\n  = a\n  applicable if a > 1\n  not applicable if a > 5\n}", "already given on line 5"},
		"title twice":     {"model \"m\" {}\n@title \"x\"\n@title \"y\"" + rest, "given twice"},
		"quote in title":  {"model \"m\" {}\n@title \"the \"x\" rate\"" + rest, "holds no quote"},
		"after the unit":  {"model \"m\" {}\ninput b : number unit \"EUR\" >= 0" + rest, "after the unit"},
	} {
		if _, _, _, err := loader.Compile([]byte(c[0])); err == nil || !strings.Contains(err.Error(), c[1]) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func asDiag(err error) (*diag.Error, bool) {
	var e *diag.Error
	ok := errors.As(err, &e)
	return e, ok
}
