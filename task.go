package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// taskArgs turns a task name into Claude options: <name>.json holds settings,
// such as which plugins are on, and <name>.md is added to the system prompt.
// Either file may be missing.
func taskArgs(dir, name string) ([]string, error) {
	names := taskNames(dir)
	if !slices.Contains(names, name) {
		if len(names) == 0 {
			return nil, fmt.Errorf("no tasks yet: add <name>.md or <name>.json to %s", dir)
		}
		return nil, fmt.Errorf("no task %q; there are: %s", name, strings.Join(names, ", "))
	}
	var args []string
	for _, f := range []struct{ flag, ext string }{{"--settings", ".json"}, {"--append-system-prompt-file", ".md"}} {
		path := filepath.Join(dir, name+f.ext)
		if _, err := os.Stat(path); err == nil {
			args = append(args, f.flag, path)
		}
	}
	return args, nil
}

func taskNames(dir string) []string {
	entries, _ := os.ReadDir(dir)
	var names []string
	for _, e := range entries {
		ext := filepath.Ext(e.Name())
		name := strings.TrimSuffix(e.Name(), ext)
		if (ext == ".json" || ext == ".md") && name != "" && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}
