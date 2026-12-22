package fmtrules

import (
	"strings"
	"testing"
)

// The check Source makes before it returns: what would be lost is named with its line, and nothing is written.
func TestCheckNothingLost(t *testing.T) {
	src := "model \"m\" {}\ninput a : number # score\n# note\ndecision d : number = a"
	for name, c := range map[string]struct{ old, new, want string }{
		"nothing":          {"", "", ""},
		"spacing":          {"a : number #", "a  :  number   #", ""},
		"trailing comment": {" # score", "", "line 2 "},
		"comment line":     {"# note\n", "", "line 3 "},
		"code":             {"= a", "= b", "line 4 "},
		"a line more":      {"= a", "= a\n# new", "would add"},
	} {
		err := checkNothingLost(src, strings.Replace(src, c.old, c.new, 1))
		if (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want %q", name, err, c.want)
		}
	}
}
