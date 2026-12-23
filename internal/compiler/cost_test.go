package compiler_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/maxgfr/feelc/internal/loader"
)

// lines writes n lines, the i-th from format with i (%[1]d) and i+1 (%[2]d).
func lines(n int, format string) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, format+"\n", i, i+1)
	}
	return b.String()
}

// Every /v1 endpoint compiles the model it receives: none of these may keep it busy. Each one took from tens of
// seconds to minutes, because a step was done again for every declaration, or for every pair of them.
func TestCostIsBounded(t *testing.T) {
	if raceEnabled {
		t.Skip("a second of work, twenty times slower under -race")
	}
	const header = "model \"m\" {}\ninput x : number\n"
	doubling := "bkm f0(a: number): number = a + 1\n" + lines(15, "bkm f%[2]d(a: number): number = f%[1]d(a) + f%[1]d(a)")
	for name, c := range map[string]struct{ source, refused string }{
		"a chain of decisions": {source: lines(100_000, "decision d%[1]d : number = d%[2]d + 1") + "decision d100000 : number = x\n"},
		"many BKMs":            {source: lines(40_000, "bkm f%[1]d(a: number): number = a + 1") + lines(40_000, "decision d%[1]d : number = f%[1]d(x)")},
		"a chain of BKMs":      {source: lines(40_000, "bkm f%[1]d(a: number): number = f%[2]d(a) + 1") + "bkm f40000(a: number): number = a\ndecision d : number = x\n"},
		"many types":           {source: lines(60_000, "type T%[1]d = context { a: number }") + lines(60_000, "decision d%[1]d : T59999 {\n  needs: x\n  hit: first\n  - => %[1]d\n}")},
		"BKMs that double":     {source: doubling + lines(400, "decision d%[1]d : number = f15(x)"), refused: "model too large to compile"},
		"a long number":        {source: "decision d : number = " + strings.Repeat("9", 4_000_000) + "\n", refused: "number too long"},
		"many units":           {source: lines(20_000, "input i%[1]d : number unit \"u%[1]d\"") + "decision d : number = i0" + strings.ReplaceAll(lines(20_000, " * i%[1]d"), "\n", "") + "\n", refused: "at most 64 symbols"},
	} {
		t.Run(name, func(t *testing.T) {
			source := header + c.source
			done := make(chan error, 1)
			start := time.Now()
			go func() {
				_, _, _, err := loader.Compile([]byte(source))
				done <- err
			}()
			select {
			case err := <-done:
				t.Logf("%d bytes: %v", len(source), time.Since(start))
				switch {
				case c.refused == "" && err != nil:
					t.Fatal(err)
				case c.refused != "" && (err == nil || !strings.Contains(err.Error(), c.refused)):
					t.Fatalf("got error %.200v, want one with %q", err, c.refused)
				}
			case <-time.After(10 * time.Second):
				t.Fatalf("%d bytes still compiling after 10 s", len(source))
			}
		})
	}
}
