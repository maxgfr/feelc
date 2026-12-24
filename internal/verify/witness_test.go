package verify_test

import (
	"testing"

	"github.com/maxgfr/feelc/internal/ir"
	"github.com/maxgfr/feelc/internal/verify"
	"github.com/maxgfr/feelc/internal/vm"
)

// null satisfies no cell but `-` (ADR 0003): a rule that only null reaches is neither masked nor removable.
func TestRulesReachedByNull(t *testing.T) {
	x, y := ir.Bool(true), ir.Null()
	for name, tc := range map[string]struct {
		hit, rows string
		reported  int // the rule that can go, 0 for none
	}{
		"catch-all after a full cover":      {"first", "true | - => 1\nfalse | - => 2\n- | - => 3", 0},
		"catch-all after a catch-all":       {"first", "true | - => 1\n- | - => 2\n- | - => 3", 3},
		"masked on one column":              {"first", "- | true => 1\n- | false => 2\ntrue | - => 3", 0},
		"masked, null included":             {"first", "true | true => 1\ntrue | - => 2\n- | false => 4\ntrue | - => 3", 4},
		"masked by two rules together":      {"first", "true | - => 1\nfalse | - => 2\ntrue, false | - => 3", 3},
		"an equal region, but not for null": {"any", "- | - => 1\n- | true, false => 1", 2},
		"redundant, null included":          {"any", "- | - => 1\ntrue | - => 1", 2},
	} {
		src := "model \"m\" {}\ninput a : boolean\ninput b : boolean\ndecision d : number {\nneeds: a, b\nhit: " + tc.hit + "\n" + tc.rows + "\n}"
		got := 0
		for _, f := range verify.Verify(compile(t, src)).Findings {
			if f.Kind == verify.KindDeadRule || f.Kind == verify.KindSubsumed {
				if got == 0 {
					got = f.Rules[0]
				}
			}
		}
		if got != tc.reported {
			t.Errorf("%s: rule %d reported, want %d", name, got, tc.reported)
		}
	}
	// What the first case is about: without its last rule, the answer is another one.
	cm := compile(t, "model \"m\" {}\ninput a : boolean\ninput b : boolean\ndecision d : number {\nneeds: a, b\nhit: first\ntrue | - => 1\nfalse | - => 2\n- | - => 3\n}")
	if out, err := vm.Eval(cm, "d", map[string]ir.Value{"a": y, "b": x}); err != nil || out.Tag != ir.TagNumber {
		t.Errorf("%+v %v", out, err)
	}
}

// A boolean restricted to one value was tested with the other one too.
func TestBooleanEnumDomain(t *testing.T) {
	rep := verify.Verify(compile(t, "model \"m\" {}\ninput ok : boolean in {true}\ndecision d : number {\nneeds: ok\nhit: unique\ntrue => 1\n}"))
	if len(rep.Findings) != 0 {
		t.Errorf("false findings: %+v", rep.Findings)
	}
}

// A column written twice holds one value, not two.
func TestRepeatedColumn(t *testing.T) {
	src := "model \"m\" {}\ninput n : number\ninput b : boolean\ndecision d : number {\nneeds: n, b, n\nhit: unique\n>= 0 | - | < 10 => 1\n< 0 | - | - => 2\n- | true | >= 10 => 3\n}"
	rep := verify.Verify(compile(t, src))
	if len(rep.Findings) != 2 {
		t.Fatalf("want the two gaps n=10 and n=11 with b=false, got %+v", rep.Findings)
	}
	for _, f := range rep.Findings {
		if f.Kind != verify.KindGap || f.Witness["b"] != "false" || f.Witness["n"][0] != '1' {
			t.Errorf("%+v", f)
		}
	}
}

// The value that stands for "any other string" was a string that a rule can name.
func TestOtherStringIsNoneOfTheRules(t *testing.T) {
	rep := verify.Verify(compile(t, "model \"m\" {}\ninput s : string\ndecision d : number {\nneeds: s\nhit: first\n\"\x00__autre__\" => 1\n}"))
	if has(rep, verify.KindGap) == nil {
		t.Errorf("gap expected, findings: %+v", rep.Findings)
	}
}
