package engine_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/maxgfr/feelc/internal/engine"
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
