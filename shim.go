package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// shimMarker identifies files claude-switcher wrote, so it only ever replaces or removes its own.
const shimMarker = "claude-switcher shim"

type shimResult struct {
	Added, Removed, Skipped []string
}

func shimFile(name string) string {
	if runtime.GOOS == "windows" {
		return name + "claude.cmd"
	}
	return name + "claude"
}

func shimBody(exe, name string) string {
	if runtime.GOOS == "windows" {
		return fmt.Sprintf("@echo off\r\nrem %s, rewritten when aliases change\r\n\"%s\" run %s %%*\r\n", shimMarker, exe, name)
	}
	return fmt.Sprintf("#!/bin/sh\n# %s, rewritten when aliases change\nexec %s run %s \"$@\"\n", shimMarker, posix.quote(exe), name)
}

func isShim(path string, e os.DirEntry) bool {
	info, err := e.Info()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 4096 {
		return false
	}
	b, err := os.ReadFile(path)
	return err == nil && strings.Contains(string(b), shimMarker)
}

// syncShims makes dir hold a <name>claude command for each name and none for names that are gone.
func syncShims(dir, exe string, names []string) (shimResult, error) {
	var r shimResult
	want := map[string]bool{}
	for _, n := range names {
		want[shimFile(n)] = true
		path := filepath.Join(dir, shimFile(n))
		body := shimBody(exe, n)
		old, err := os.ReadFile(path)
		switch {
		case err == nil && string(old) == body:
			continue
		case err == nil && !strings.Contains(string(old), shimMarker):
			r.Skipped = append(r.Skipped, shimFile(n))
			continue
		}
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			return r, err
		}
		r.Added = append(r.Added, shimFile(n))
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return r, err
	}
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		if want[e.Name()] || !strings.HasSuffix(strings.TrimSuffix(e.Name(), ".cmd"), "claude") || !isShim(path, e) {
			continue
		}
		if err := os.Remove(path); err != nil {
			return r, err
		}
		r.Removed = append(r.Removed, e.Name())
	}
	slices.Sort(r.Added)
	slices.Sort(r.Skipped)
	return r, nil
}

// shimDir is where the commands go: the configured dir, else next to the claude-switcher binary.
func (c *Config) shimDir(home, exe string) string {
	if c.ShimDir != "" {
		return expandHome(c.ShimDir, home)
	}
	return filepath.Dir(exe)
}

func reportShims(r shimResult, dir string, log io.Writer) {
	for _, n := range r.Added {
		fmt.Fprintf(log, "command %s is ready\n", n)
	}
	for _, n := range r.Removed {
		fmt.Fprintf(log, "removed command %s\n", n)
	}
	for _, n := range r.Skipped {
		fmt.Fprintf(log, "left %s alone: a file by that name already exists in %s\n", n, dir)
	}
}
