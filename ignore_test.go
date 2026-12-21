package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestIgnoredStoresAreNotListed(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	own := filepath.Join(home, ".claude", "projects")
	app := filepath.Join(home, ".app", "projects")
	appNested := filepath.Join(home, ".app", "work", "projects")
	similar := filepath.Join(home, ".app-two", "projects")
	for _, d := range []string{own, app, appNested, similar} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	e := &engine{home: home, cacheDir: t.TempDir(), cfg: &Config{
		Accounts: []Account{{Name: "me", Dir: "~/.claude"}},
	}}
	if err := writeJSON(filepath.Join(e.cacheDir, "stores.json"),
		strayFile{Scanned: time.Now(), Dirs: []string{own, app, appNested, similar}}); err != nil {
		t.Fatal(err)
	}
	dirs := func() []string {
		var out []string
		for _, s := range e.stores() {
			out = append(out, s.Dir)
		}
		return out
	}

	if got := dirs(); len(got) != 4 {
		t.Fatalf("without ignore: %v, want all four", got)
	}
	e.cfg.Sessions.Ignore = []string{"~/.app"}
	if got := dirs(); !slices.Equal(got, []string{own, similar}) {
		t.Errorf("with ignore: %v, want %v", got, []string{own, similar})
	}
}
