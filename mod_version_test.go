package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"testing"
)

// Claude Code installs a new copy of a mod only when its version changes, so a
// change that keeps the version never reaches anyone who already has the mod.
// Add a line for each version and leave the old ones as they are.
var inlineImagesReleases = map[string]string{
	"0.2.0": "0d51852f9e19103a28a72a8a3eba93674f799af4d16570d189756fc91c2a1867",
	"0.3.0": "ca747d91a86d9c6524b752cd7242b965a5254445e5ace1cf026067da6ed7b09b",
	"0.3.1": "79c018cf9e4035d5471bd175f87b9a6b8975bffc9d2043f77a72bcbb011b0d68",
	"0.3.2": "ecee8c347dbdd98cd5ebbff877259c17d64b1c7a8de10f706616586338276b32",
}

func hashFiles(t *testing.T, dir string) string {
	t.Helper()
	sum := sha256.New()
	files := os.DirFS(dir)
	err := fs.WalkDir(files, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		b, err := fs.ReadFile(files, path)
		if err != nil {
			return err
		}
		b = bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
		fmt.Fprintf(sum, "%s %d\n", path, len(b))
		sum.Write(b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", sum.Sum(nil))
}

func TestInlineImagesChangesGetANewVersion(t *testing.T) {
	b, err := os.ReadFile("mods/inline-images/.claude-plugin/plugin.json")
	if err != nil {
		t.Fatal(err)
	}
	var plugin struct{ Version string }
	if err := json.Unmarshal(b, &plugin); err != nil {
		t.Fatal(err)
	}

	got := hashFiles(t, "mods/inline-images/hooks")
	want, known := inlineImagesReleases[plugin.Version]
	if !known {
		t.Fatalf("inline-images %s is new: add %q: %q to inlineImagesReleases", plugin.Version, plugin.Version, got)
	}
	if got != want {
		t.Fatalf("inline-images changed but is still %s: raise the version in plugin.json, then add it to inlineImagesReleases with %q", plugin.Version, got)
	}
}
