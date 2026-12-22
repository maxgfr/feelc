package atomicfile

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestWriteKeepsTheFileItReplaces(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permissions and links")
	}
	dir := t.TempDir()
	path, link := filepath.Join(dir, "a.rules"), filepath.Join(dir, "link.rules")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("a.rules", link); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []os.FileMode{0o600, 0o640, 0o666} { // the last one has a bit the umask takes off
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		if err := Write(link, []byte("new")); err != nil {
			t.Fatal(err)
		}
		info, err := os.Lstat(link)
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Errorf("the link was replaced: %v %v", info.Mode(), err)
		}
		if info, _ := os.Stat(path); info.Mode().Perm() != mode {
			t.Errorf("mode %v became %v", mode, info.Mode().Perm())
		}
		if b, _ := os.ReadFile(path); string(b) != "new" {
			t.Errorf("content %q", b)
		}
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 2 {
		t.Errorf("a temporary file is left: %v", entries)
	}
}

func TestWriteRefuses(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("permissions")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "a.rules")
	if err := os.WriteFile(path, []byte("old"), 0o400); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("missing", filepath.Join(dir, "dangling")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{path, dir, filepath.Join(dir, "dangling"), filepath.Join(dir, "no", "such")} {
		if err := Write(p, []byte("new")); err == nil {
			t.Errorf("%s was written", p)
		}
	}
	if b, _ := os.ReadFile(path); string(b) != "old" {
		t.Errorf("a read-only file was replaced: %q", b)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 2 {
		t.Errorf("a temporary file is left: %v", entries)
	}
}
