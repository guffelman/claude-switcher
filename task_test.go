package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestTaskAddsItsSettingsAndInstructions(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"web.json", "web.md", "lab.md"} {
		must(t, os.WriteFile(filepath.Join(dir, f), []byte("{}"), 0o600))
	}
	cfg := localConfig()
	cfg.tasks = dir
	settings, text := filepath.Join(dir, "web.json"), filepath.Join(dir, "web.md")
	launch := func(args ...string) []string {
		t.Helper()
		p, err := cfg.Profile("local")
		must(t, err)
		_, rest, err := p.withLaunchArgs(args)
		must(t, err)
		return rest
	}
	want := []string{"--settings", settings, "--append-system-prompt-file", text, "hi"}
	if got := launch("--task", "web", "hi"); !slices.Equal(got, want) {
		t.Errorf("--task web: %q", got)
	}
	if got := launch("--task=web", "hi"); !slices.Equal(got, want) {
		t.Errorf("--task=web: %q", got)
	}
	if got := launch("--task", "lab"); !slices.Equal(got, []string{"--append-system-prompt-file", filepath.Join(dir, "lab.md")}) {
		t.Errorf("a task with only instructions: %q", got)
	}
	if got := launch("--task", "web", "--task", "lab"); len(got) != 2 || !strings.HasSuffix(got[1], "lab.md") {
		t.Errorf("the last task should win: %q", got)
	}
	if got := launch("hi", "--", "--task", "web"); !slices.Equal(got, []string{"hi", "--", "--task", "web"}) {
		t.Errorf("text after -- is the prompt: %q", got)
	}
}

func TestUnknownTaskNamesTheOnesThatExist(t *testing.T) {
	dir := t.TempDir()
	must(t, os.WriteFile(filepath.Join(dir, "web.md"), nil, 0o600))
	must(t, os.WriteFile(filepath.Join(dir, "lab.json"), []byte("{}"), 0o600))
	cfg := localConfig()
	cfg.tasks = dir
	for _, name := range []string{"wbe", "../web", ""} {
		p, err := cfg.Profile("local")
		must(t, err)
		if _, _, err = p.withLaunchArgs([]string{"--task", name}); err == nil || !strings.Contains(err.Error(), "lab, web") {
			t.Errorf("task %q: %v", name, err)
		}
	}
}

func TestRunPassesTheTaskOn(t *testing.T) {
	o, rest, err := parseOverrides([]string{"--task", "web", "gk", "hi"}, os.Stderr)
	must(t, err)
	if got := o.launchArgs(); !slices.Equal(got, []string{"--task", "web"}) || !slices.Equal(rest, []string{"gk", "hi"}) {
		t.Errorf("launch args %q, rest %q", got, rest)
	}
}
