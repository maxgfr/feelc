package engine_test

import (
	"fmt"
	"testing"

	"github.com/maxgfr/feelc/internal/engine"
)

// A name took the keyword behind it: `a and b` was one unknown name, and `if ok then 1 else 2` had no `then`.
func TestKeywordAfterBareName(t *testing.T) {
	head := `model "m" {}
input a : boolean
input b : boolean
input x : number
input limit : number
input terms and conditions : boolean
input years in role : number
bkm pick(yes or no : boolean, v:number):number = if yes or no then v else 0
`
	in := map[string]any{"a": true, "b": false, "x": 3, "limit": 5, "terms and conditions": true, "years in role": 7}
	for expr, want := range map[string]any{
		"boolean = a and b":                                          false,
		"boolean = a or b":                                           true,
		"boolean = a and not(b) and a":                               true,
		"number = if a then x else limit":                            "3",
		"number = if x > limit then x else limit":                    "5",
		"boolean = some of {a, b} satisfies ? and a":                 true,
		"boolean = terms and conditions":                             true,
		"boolean = terms and conditions and b":                       false,
		"boolean = a and terms and conditions":                       true,
		"number = if terms and conditions then years in role else x": "7",
		"number = pick(a, limit) + pick(b, limit)":                   "5",
	} {
		got, err := engine.Run(head+"decision d : "+expr, "d", in)
		if err != nil || fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s: got %v, %v, want %v", expr, got, err, want)
		}
	}
	table := head + "decision d : string {\n  needs: x\n  hit: first\n  ? > limit and a => \"yes\"\n  a and ? < limit => \"low\"\n}"
	if got, err := engine.Run(table, "d", in); err != nil || got != "low" {
		t.Errorf("cell: got %v, %v", got, err)
	}
}
