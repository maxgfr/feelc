package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	old := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = w
	fn()
	_ = w.Close()
	os.Stderr = old
	b, _ := io.ReadAll(r)
	return string(b)
}

// A record with more fields than the model has still runs, the extra ones named on stderr; a likely typo does not.
func TestUnknownInputsOnTheCommandLine(t *testing.T) {
	const extra, typo = `{"score": 600, "id": 7}`, `{"scor": 600}`
	claims := func(input string) string {
		p := filepath.Join(t.TempDir(), "claims.json")
		c := `{"decision": "eligibility", "input": ` + input + `, "expect": "approved"}`
		if err := os.WriteFile(p, []byte(`{"claims": [`+c+","+c+`]}`), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	rules, decision := "testdata/mini.rules", "eligibility"
	for name, cmd := range map[string]func(input string) error{
		"run": func(in string) error {
			return cmdRun([]string{"--rules", rules, "--decision", decision, "--input", in, "--json"})
		},
		"explain": func(in string) error {
			return cmdExplain([]string{"--rules", rules, "--decision", decision, "--input", in})
		},
		"check": func(in string) error { return cmdCheck([]string{"--rules", rules, "--claims", claims(in)}) },
	} {
		var err error
		var out, warnings string
		run := func(in string) {
			warnings = captureStderr(t, func() { out = captureStdout(t, func() { err = cmd(in) }) })
		}
		if run(extra); err != nil || strings.Count(warnings, "warning: ") != 1 || !strings.Contains(warnings, `input "id" is ignored`) || strings.Contains(out, "warning") {
			t.Errorf("%s: %v\nstderr %s\nstdout %s", name, err, warnings, out)
		}
		run(typo)
		if said := out; err == nil || !strings.Contains(said+err.Error(), `did you mean "score"?`) {
			t.Errorf("%s, typo: %v\n%s", name, err, said)
		}
	}
}
