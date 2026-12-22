package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxgfr/feelc/internal/engine"
)

// The rules of the README's quick start: the first thing a newcomer runs.
func TestReadmeQuickStart(t *testing.T) {
	b, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, _ := strings.Cut(string(b), "<<'RULES'\n")
	src, _, ok := strings.Cut(rest, "\nRULES\n")
	if !ok {
		t.Fatal("quick start not found")
	}
	if out, err := engine.Run(src, "band", map[string]any{"income": 30000}); err != nil || out != "medium" {
		t.Errorf("got %v, %v", out, err)
	}
}

// The skill's wrapper finds feelc on the PATH without the help of a `command` executable, which most
// Linux systems do not have.
func TestSkillWrapperFindsFeelcOnPath(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "feelc"), []byte("#!/bin/sh\necho found \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	wrapper, err := filepath.Abs("../../skills/feelc-rules/scripts/feelc-skill.mjs")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, wrapper, "version")
	cmd.Env = []string{"PATH=" + dir}
	if out, err := cmd.CombinedOutput(); err != nil || string(out) != "found version\n" {
		t.Errorf("got %q, %v", out, err)
	}
}
