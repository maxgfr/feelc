package compiler_test

import (
	"strings"
	"testing"

	"github.com/maxgfr/feelc/internal/loader"
)

// What the compiler cannot fully interpret is refused, on the right line: it used to compile, `verify` called
// it complete and consistent, and it gave null, an error or the wrong value when it ran.
func TestRefusesWhatItCannotInterpret(t *testing.T) {
	table := func(typ, body string) string {
		return "model \"m\" {}\ninput x : " + typ + "\ndecision d : string {\n  needs: x\n  hit: unique\n" + body + "\n}"
	}
	for name, c := range map[string]struct{ src, want string }{
		"booleans in a string column": {table("string", "  true  => \"yes\"\n  false => \"no\""), `6: decision "d": cell true of column "x" (string): a string is never equal to a boolean`},
		"booleans in a number column": {table("number", "  true  => \"yes\"\n  false => \"no\""), `a number is never equal to a boolean`},
		"a string in a number column": {table("number", "  \"1\" => \"yes\"\n  - => \"no\""), `a number is never equal to a string`},
		"a string in a date column":   {table("date", "  \"2026-01-01\" => \"yes\"\n  not(\"2026-01-01\") => \"no\""), `a date is never equal to a string`},
		"a range on strings":          {table("string", "  < 5 => \"yes\"\n  >= 5 => \"no\""), `a string has no order with a number`},
		"a list with one odd value":   {table("string", "  \"a\", 1 => \"yes\"\n  not(\"a\", 1) => \"no\""), `a string is never equal to a number`},
		"a test that is not a test":   {table("number", "  floor(?) => \"yes\"\n  - => \"no\""), `the test gives a number, not true or false`},
		"the result of another decision": {"model \"m\" {}\ninput x : number\ndecision a : string = \"y\"\ndecision d : string {\n  needs: a\n  hit: unique\n  true => \"yes\"\n  false => \"no\"\n}",
			`7: decision "d": cell true of column "a" (string)`},
		"a list as a value": {"model \"m\" {}\ninput x : number\ndecision a : string {\n  needs: x\n  hit: collect\n  - => \"y\"\n}\ndecision d : string {\n  needs: a\n  hit: unique\n  \"y\" => \"yes\"\n  not(\"y\") => \"no\"\n}",
			`a list of strings is never equal to a string`},
		"an equality in an expression":      {"model \"m\" {}\ninput x : number\ndecision d : boolean = x = \"1\"", `a number is never equal to a string`},
		"an expression of another type":     {"model \"m\" {}\ninput x : number\ndecision d : string = x + 1", `declared string, but its expression gives a number`},
		"branches of two types":             {"model \"m\" {}\ninput x : number\ndecision d : number = if x > 1 then 1 else \"no\"", `either a number or a string`},
		"an undeclared type":                {"model \"m\" {}\ninput x : number\ndecision d : money = x", `money`},
		"a sum of strings":                  {"model \"m\" {}\ninput x : number\ndecision d : string {\n  needs: x\n  hit: collect sum\n  - => \"y\"\n}", `needs numbers, not a string`},
		"a decision that depends on itself": {"model \"m\" {}\ninput x : number\ndecision a : number = b\ndecision b : number = a", `depends on itself: a -> b -> a`},
		"a field given twice":               {"model \"m\" {}\ntype R = context { fee: string, fee: string }\ninput x : number\ndecision d : R {\n  needs: x\n  hit: unique\n  - => \"keep\" | \"replace\"\n}", `2: type "R": "fee" is given twice`},
		"a parameter given twice":           {"model \"m\" {}\ninput x : number\nbkm f(a: number, a: number): number = a\ndecision d : number = f(1, 2)", `3: bkm "f": "a" is given twice`},
		"a negated tranche":                 {"model \"m\" {}\ninput x : number\ndecision d : number {\n  bracket: x\n  not([0..10)) => 10%\n  >= 10 => 20%\n}", "without `not`"},
		"a clause nothing reads":            {"model \"m\" {}\ninput x : number\ndecision d : number {\n  hit: unique\n  = x\n}", "4: decision \"d\": `hit:` has no effect here"},
		"a priority nothing reads":          {table("number", "  priority: \"no\", \"yes\"\n  - => \"yes\""), "`priority:` has no effect here"},
		"a unit the expression contradicts": {"model \"m\" {}\ninput x : number unit \"EUR\"\ndecision d : number unit \"USD\" = x * 2", `declared in "USD", but its expression gives "EUR"`},
		"a unit on a table":                 {"model \"m\" {}\ninput x : number\ndecision d : number unit \"USD\" {\n  needs: x\n  hit: unique\n  - => 1\n}", `only an expression can state its unit`},
	} {
		if _, _, rep, err := loader.Compile([]byte(c.src)); err == nil {
			t.Errorf("%s: compiled, with the findings %v", name, rep.Findings)
		} else if !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v\nwant %s", name, err, c.want)
		}
	}
}

// The same constructs, well typed, still compile.
func TestAcceptsWhatItCanInterpret(t *testing.T) {
	for name, src := range map[string]string{
		"dates as computed tests": "model \"m\" {}\ninput x : date\ndecision d : string {\n  needs: x\n  hit: first\n  ? >= date(\"2026-01-01\") => \"new\"\n  default => \"old\"\n}",
		"booleans":                "model \"m\" {}\ninput x : boolean\ndecision d : string {\n  needs: x\n  hit: unique\n  true => \"yes\"\n  false => \"no\"\n}",
		"a date minus a date":     "model \"m\" {}\ninput x : date\ndecision d : duration = x - date(\"2026-01-01\")",
		"the unit it has":         "model \"m\" {}\ninput x : number unit \"EUR\"\ndecision d : number unit \"EUR\" = x * 2",
		"a count of strings":      "model \"m\" {}\ninput x : number\ndecision d : number {\n  needs: x\n  hit: collect count\n  > 1 => \"a\"\n  > 2 => \"b\"\n}",
	} {
		if _, _, _, err := loader.Compile([]byte(src)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
