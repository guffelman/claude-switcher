package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestPaneSessionsParsesListPanes(t *testing.T) {
	got := parsePanes("101 vd-0b9a1c2d-0000-4000-8000-000000000001\n202 claude-proj-77\nbad line\n")
	if got[101] != "vd-0b9a1c2d-0000-4000-8000-000000000001" || got[202] != "claude-proj-77" || len(got) != 2 {
		t.Fatalf("parsePanes = %v", got)
	}
}

func TestSessionOfWalksUpToThePane(t *testing.T) {
	panes := map[int]string{100: "claude-proj-7"}
	parents := map[int]int{300: 200, 200: 100, 100: 1}
	parent := func(pid int) int { return parents[pid] }
	if name, ok := sessionOf(300, panes, parent); !ok || name != "claude-proj-7" {
		t.Fatalf("sessionOf(300) = %q, %v", name, ok)
	}
	if _, ok := sessionOf(999, panes, parent); ok {
		t.Fatal("a process outside tmux has no session")
	}
}

func TestClaudePathPrefersTheTmuxWrapper(t *testing.T) {
	dir := t.TempDir()
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	for _, name := range []string{"claude", "claude-tmux"} {
		if err := os.WriteFile(filepath.Join(dir, name+ext), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	t.Setenv("CLAUDE_SWITCHER_CLAUDE", "")
	if p, err := claudePath(); err != nil || filepath.Base(p) != "claude-tmux"+ext {
		t.Fatalf("claudePath = %q, %v", p, err)
	}
	os.Remove(filepath.Join(dir, "claude-tmux"+ext))
	if p, err := claudePath(); err != nil || filepath.Base(p) != "claude"+ext {
		t.Fatalf("without the wrapper claudePath = %q, %v", p, err)
	}
}
