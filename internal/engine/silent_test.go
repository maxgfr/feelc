package engine_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/maxgfr/feelc/internal/engine"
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
		"reversed":          {"number in [10..0]", "> 0", "domain is empty"},
		"open on one point": {"number in (1..1)", "> 0", "domain is empty"},
		"no member":         {"number in {}", "> 0", "domain is empty"},
		"string bounds":     {`number in ["a".."b"]`, "> 0", "must be numbers"},
		"string bound":      {`number >= "a"`, "> 0", "must be numbers"},
		"range on a string": {"string >= 0", `"x"`, "needs a number input"},
		"string comparison": {"string", `< "b"`, "only numbers can be compared"},
		"string range":      {"string", `["a".."b"]`, "bounds must be numbers"},
		"in a set":          {"string", `"x", > "b"`, "only numbers can be compared"},
	} {
		src := "model \"m\" {}\ninput a : " + c[0] + "\ndecision d : number {\n  needs: a\n  hit: first\n  " + c[1] + " => 1\n  default => 2\n}"
		if _, _, _, err := loader.Compile([]byte(src)); err == nil || !strings.Contains(err.Error(), c[2]) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	if _, _, _, err := loader.Compile([]byte("model \"m\" {}\ninput a : number in [1..1]\ndecision d : number {\n  needs: a\n  hit: first\n  1 => 1\n}")); err != nil {
		t.Errorf("a domain of one value: %v", err)
	}
}

// The name of a decision replaced what the model computes, and a name the model does not have was ignored.
func TestUnknownInputsAreErrors(t *testing.T) {
	src := "model \"m\" {}\ninput income : number\ninput age : number\ndecision ratio : number = income / 2\ndecision d : number {\n  needs: ratio, age\n  hit: first\n  > 10 | - => 1\n  - | > 18 => 2\n  default => 3\n}"
	for name, want := range map[string]string{"ratio": "is a decision", "incom": "no such input (it has: age, income)"} {
		for _, v := range []any{1, nil} {
			_, err := engine.Run(src, "d", map[string]any{"income": 100, "age": 1, name: v})
			if err == nil || !strings.Contains(err.Error(), `input "`+name+`": `) || !strings.Contains(err.Error(), want) {
				t.Errorf("%s=%v: got %v", name, v, err)
			}
		}
	}
}
