package verify_test

import (
	"strings"
	"testing"

	"github.com/maxgfr/feelc/internal/ir"
	"github.com/maxgfr/feelc/internal/verify"
)

// Bounds longer than the 34 digits the engine computes with: a rounded witness fell on the bound itself, and
// the gap next to it was reported as covered.
func TestGapNextToALongBound(t *testing.T) {
	for _, c := range []struct{ domain, rules, witness string }{
		{"", "  >= 10000000000000000000000000000000000000000 => \"y\"", "9999999999999999999999999999999999999999"},
		{" in [0..1]", "  <= 0.10000000000000000000000000000000000000001 => \"y\"\n  >= 0.10000000000000000000000000000000000000002 => \"z\"", "0.100000000000000000000000000000000000000015"},
	} {
		rep := verify.Verify(compile(t, "model \"m\" {}\ninput n : number"+c.domain+"\ndecision d : string {\n  needs: n\n  hit: unique\n"+c.rules+"\n}"))
		if gap := has(rep, verify.KindGap); gap == nil || gap.Witness["n"] != c.witness {
			t.Errorf("%q: %+v, want a gap at %s", c.domain, rep.Findings, c.witness)
		}
	}
}

// A table without a rule answers nothing: it is not complete.
func TestEmptyTableIsAGap(t *testing.T) {
	for _, needs := range []string{"", "  needs: n\n"} {
		rep := verify.Verify(compile(t, "model \"m\" {}\ninput n : number\ndecision d : string {\n"+needs+"  hit: unique\n}"))
		if has(rep, verify.KindGap) == nil || rep.Blockers() == 0 {
			t.Errorf("needs %q: %+v", needs, rep.Findings)
		}
	}
}

// A model the compiler would refuse can still come from an .ir.bin: nothing is proven about it.
func TestNothingIsProvenAboutAnUntypedModel(t *testing.T) {
	cm := compile(t, "model \"m\" {}\ninput x : boolean\ndecision d : string {\n  needs: x\n  hit: unique\n  true => \"yes\"\n  false => \"no\"\n}")
	cm.Inputs["x"] = ir.TypeString
	rep := verify.Verify(cm)
	if f := has(rep, verify.KindNotVerifiable); f == nil || rep.Blockers() == 0 || !strings.Contains(f.Message, "nothing can be proven") {
		t.Errorf("%+v", rep.Findings)
	}
}

// The default line of a table that lists its matches is never read: the author is told.
func TestDefaultThatIsNeverRead(t *testing.T) {
	rep := verify.Verify(compile(t, "model \"m\" {}\ninput n : number\ndecision d : string {\n  needs: n\n  hit: collect\n  > 1 => \"a\"\n  default => \"b\"\n}"))
	for _, f := range rep.Findings {
		if strings.Contains(f.Message, "never used") && rep.Blockers() == 0 {
			return
		}
	}
	t.Errorf("%+v", rep.Findings)
}
