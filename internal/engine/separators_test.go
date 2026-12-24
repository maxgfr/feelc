package engine_test

import (
	"testing"

	"github.com/maxgfr/feelc/internal/engine"
	"github.com/maxgfr/feelc/internal/fmtrules"
)

// A comma, a bar or an arrow inside a string is text: a label can hold any of them.
func TestSeparatorsInsideAString(t *testing.T) {
	const rules = `model "m" {}
input s : string in {"a, b", "x | y", "p => q"}
decision d : string {
  needs: s
  hit: priority
  priority: "hold, review", "yes | no", "ok => go"
  "a, b", "p => q" => "yes | no"
  "a, b" => "hold, review"
  "x | y" => "ok => go"
}
decision all : boolean = every of {"a, b", "z"} satisfies ? != s
`
	formatted, err := fmtrules.Source(rules)
	if err != nil {
		t.Fatal(err)
	}
	for _, src := range []string{rules, formatted} {
		for in, want := range map[string]string{"a, b": "hold, review", "x | y": "ok => go", "p => q": "yes | no"} {
			got, err := engine.Run(src, "d", map[string]any{"s": in})
			if err != nil {
				t.Fatalf("%v\n%s", err, src)
			}
			if got != want {
				t.Errorf("d(%q) = %v, want %q", in, got, want)
			}
		}
		if got, err := engine.Run(src, "all", map[string]any{"s": "a, b"}); err != nil || got != false {
			t.Errorf("all = %v, %v", got, err)
		}
	}
}
