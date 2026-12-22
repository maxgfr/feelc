package project

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const moduleA = "model \"a\" {}\ninput age : number in [0..120]\ndecision adult : boolean = age >= 18\n"

func open(t *testing.T, dir string) *Workspace {
	t.Helper()
	ws, err := OpenWorkspace(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	return ws
}

func read(t *testing.T, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func etag(t *testing.T, p *Project, name string) string {
	t.Helper()
	m, ok := p.Module(name)
	if !ok {
		t.Fatalf("no module %q", name)
	}
	return m.SourceHash()
}

// Two people open the same text; one adds a comment, which changes nothing in the compiled rules. The other
// one must not save over it.
func TestIfMatchSeesAComment(t *testing.T) {
	dir := writeTempProject(t)
	ws := open(t, dir)
	opened := etag(t, ws.Current(), "a")
	commented := moduleA + "# agreed with the legal team\n"
	p, err := ws.PutModuleIfMatch("a", commented, opened)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ws.PutModuleIfMatch("a", moduleA, opened); !errors.Is(err, ErrPreconditionFailed) {
		t.Errorf("save with the hash of an older text: %v", err)
	}
	if _, err := ws.DeleteModuleIfMatch("a", opened); !errors.Is(err, ErrPreconditionFailed) {
		t.Errorf("delete with the hash of an older text: %v", err)
	}
	if got := read(t, dir, "a.rules"); got != commented {
		t.Errorf("the comment is lost:\n%s", got)
	}
	if _, err := ws.PutModuleIfMatch("a", moduleA, etag(t, p, "a")); err != nil {
		t.Errorf("save with the hash of the current text: %v", err)
	}
}

// The file was edited by hand and nothing watches the directory: the hash of the text in memory is stale.
func TestIfMatchSeesAnEditMadeOutside(t *testing.T) {
	dir := writeTempProject(t)
	ws := open(t, dir)
	opened, edited := etag(t, ws.Current(), "a"), moduleA+"# by hand\n"
	writeFile(t, dir, "a.rules", edited)
	if _, err := ws.PutModuleIfMatch("a", moduleA, opened); !errors.Is(err, ErrPreconditionFailed) {
		t.Fatalf("%v", err)
	}
	if got := read(t, dir, "a.rules"); got != edited {
		t.Errorf("the edit is lost:\n%s", got)
	}
	if m, _ := ws.Current().Module("a"); string(m.Source) != edited {
		t.Errorf("the project still serves the old text:\n%s", m.Source)
	}
	if _, err := ws.PutModuleIfMatch("a", moduleA, etag(t, ws.Current(), "a")); err != nil {
		t.Errorf("save after reading it again: %v", err)
	}

	writeFile(t, dir, "a.rules", "not rules")
	if _, err := ws.PutModuleIfMatch("a", moduleA, hashSource([]byte(moduleA))); !errors.Is(err, ErrPreconditionFailed) || !strings.Contains(err.Error(), "a.rules on disk cannot be loaded") {
		t.Errorf("the file on disk is broken: %v", err)
	}
	if got := read(t, dir, "a.rules"); got != "not rules" {
		t.Errorf("overwritten: %s", got)
	}
}

func TestSavingKeepsThePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permissions")
	}
	dir := writeTempProject(t)
	for _, name := range []string{"a.rules", ManifestName} {
		if err := os.Chmod(filepath.Join(dir, name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ws := open(t, dir)
	if _, err := ws.PutModule("a", moduleA+"# edited\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := ws.CreateModule("c", strings.ReplaceAll(moduleA, `"a"`, `"c"`)); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.rules", ManifestName} {
		if info, err := os.Stat(filepath.Join(dir, name)); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v, want 0600", name, info.Mode().Perm(), err)
		}
	}
}

// Adding and removing a module touches the list of modules, not the rest of the file.
func TestManifestKeepsWhatFeelcDoesNotKnow(t *testing.T) {
	dir := writeTempProject(t)
	writeFile(t, dir, ManifestName, `{"$schema":"x","owner":{"id":9007199254740993},"modules":[{"name":"a","path":"a.rules","team":"<risk>"},{"name":"b","path":"b.rules"}],"name":"tmp"}`)
	ws := open(t, dir)
	if _, err := ws.CreateModule("c", strings.ReplaceAll(moduleA, `"a"`, `"c"`)); err != nil {
		t.Fatal(err)
	}
	if _, err := ws.DeleteModule("b"); err != nil {
		t.Fatal(err)
	}
	const want = `{"$schema":"x","owner":{"id":9007199254740993},"modules":[{"name":"a","path":"a.rules","team":"<risk>"},{"name":"c","path":"c.rules"}],"name":"tmp"}`
	if got := strings.NewReplacer("\n", "", " ", "").Replace(read(t, dir, ManifestName)); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}

	// Without a list, the modules are the files of the directory: writing one would hide the next file.
	const auto = `{"name": "auto"}`
	writeFile(t, dir, ManifestName, auto)
	ws = open(t, dir)
	if _, err := ws.CreateModule("d", strings.ReplaceAll(moduleA, `"a"`, `"d"`)); err != nil {
		t.Fatal(err)
	}
	if got := read(t, dir, ManifestName); got != auto {
		t.Errorf("the manifest was rewritten: %s", got)
	}
}

// A module is proven with the type it declares for the input it takes from another one.
func TestBindingToAnotherType(t *testing.T) {
	const kyc = "model \"kyc\" {}\ninput n : number\ndecision tier : string {\n  needs: n\n  hit: first\n  > 1 => \"high\"\n  default => \"low\"\n}\n"
	loan := func(typ string) []SourceModule {
		return []SourceModule{{Name: "kyc", Source: kyc}, {Name: "loan", Uses: map[string]string{"tier": "kyc.tier"},
			Source: "model \"loan\" {}\ninput tier : " + typ + "\ndecision ok : boolean {\n  needs: tier\n  hit: first\n  default => true\n}\n"}}
	}
	if _, err := Compile("p", loan("boolean")); err == nil || !strings.Contains(err.Error(), `input "tier" is declared boolean, but kyc.tier gives a string`) {
		t.Errorf("%v", err)
	}
	for typ, assumed := range map[string]bool{"string": false, `string in {"high", "low"}`: false, `string in {"high"}`: true} {
		p, err := Compile("p", loan(typ))
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, a := range p.Health().CrossModule {
			found = found || a.Kind == "assumed-domain"
		}
		if found != assumed {
			t.Errorf("%s: assumed-domain %v, want %v", typ, found, assumed)
		}
	}
}
