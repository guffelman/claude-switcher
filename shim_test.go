package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSyncShims(t *testing.T) {
	dir := t.TempDir()
	exe := "/opt/bin/claude-switcher"
	foreign := filepath.Join(dir, shimFile("p"))
	must(t, os.WriteFile(foreign, []byte("#!/bin/sh\necho mine\n"), 0o755))

	r, err := syncShims(dir, exe, []string{"work", "w", "p"})
	must(t, err)
	if !slices.Equal(r.Added, []string{shimFile("w"), shimFile("work")}) || !slices.Equal(r.Skipped, []string{shimFile("p")}) {
		t.Errorf("first sync: %+v", r)
	}
	b, _ := os.ReadFile(filepath.Join(dir, shimFile("w")))
	if !strings.Contains(string(b), exe) || !strings.Contains(string(b), "run") || !strings.Contains(string(b), shimMarker) {
		t.Errorf("shim content:\n%s", b)
	}
	if b, _ := os.ReadFile(foreign); string(b) != "#!/bin/sh\necho mine\n" {
		t.Error("a file claude-switcher did not write was overwritten")
	}

	r, err = syncShims(dir, exe, []string{"work"})
	must(t, err)
	if !slices.Equal(r.Removed, []string{shimFile("w")}) || len(r.Added) != 0 {
		t.Errorf("second sync: %+v", r)
	}
	if _, err := os.Stat(filepath.Join(dir, shimFile("w"))); !os.IsNotExist(err) {
		t.Error("stale shim left behind")
	}
	if _, err := os.Stat(foreign); err != nil {
		t.Error("foreign file removed")
	}
}
