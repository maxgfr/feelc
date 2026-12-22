package main

import (
	"errors"
	"flag"
	"strings"
	"testing"
)

// The flag package stops at the first word that is not a flag: what follows was ignored without a word,
// an --auth-token included.
func TestLeftoverArgumentsAreRefused(t *testing.T) {
	for name, err := range map[string]error{
		"serve":   cmdServe([]string{"--addr", "127.0.0.1:-1", "--ui", "true", "--auth-token", "made-up"}),
		"verify":  cmdVerify([]string{"--rules", "testdata/mini.rules", "extra"}),
		"run":     cmdRun([]string{"--rules", "testdata/mini.rules", "--decision", "d", "extra", "--json"}),
		"mcp":     cmdMCP([]string{"extra"}),
		"compile": cmdCompile([]string{"file.rules", "-o", "out"}),
	} {
		if err == nil || !strings.Contains(err.Error(), "unexpected argument") {
			t.Errorf("%s: got %v", name, err)
		}
	}
	if err := cmdRun([]string{"-h"}); !errors.Is(err, flag.ErrHelp) {
		t.Errorf("-h: got %v", err)
	}
}
