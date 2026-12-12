package sessions

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Store is a Claude projects directory. Several accounts can share one.
type Store struct {
	Dir      string   `json:"dir"`
	Accounts []string `json:"accounts,omitempty"`
}

// AccountDir is an account's Claude config dir.
type AccountDir struct {
	Name string
	Dir  string
}

// Discover returns each distinct projects dir behind the accounts and the
// extra dirs, following symlinks so a shared store is listed once with all
// the accounts that use it.
func Discover(accounts []AccountDir, extra []string) []Store {
	var stores []Store
	add := func(dir, account string) {
		real, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return
		}
		if fi, err := os.Stat(real); err != nil || !fi.IsDir() {
			return
		}
		i := slices.IndexFunc(stores, func(s Store) bool { return s.Dir == real })
		if i < 0 {
			stores = append(stores, Store{Dir: real})
			i = len(stores) - 1
		}
		if account != "" {
			stores[i].Accounts = append(stores[i].Accounts, account)
		}
	}
	for _, a := range accounts {
		add(filepath.Join(a.Dir, "projects"), a.Name)
	}
	for _, d := range extra {
		add(d, "")
	}
	return stores
}

var skipDirs = map[string]bool{
	"Library": true, ".Trash": true, "node_modules": true, ".git": true, ".cache": true,
	"Caches": true, "DerivedData": true, "target": true, "dist": true, "build": true,
	".npm": true, ".cargo": true, ".rustup": true, "go": true, ".local": true, "Applications": true,
}

// FindStores walks root for projects dirs that hold session transcripts,
// such as config dirs a tool keeps inside a repo. It stays on root's
// filesystem: network mounts under the home dir can take hours to walk.
func FindStores(ctx context.Context, root string) ([]string, error) {
	var found []string
	rootDev, haveDev := deviceOf(root)
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil || !d.IsDir() {
			return nil
		}
		if skipDirs[d.Name()] && path != root {
			return filepath.SkipDir
		}
		if dev, ok := deviceOf(path); haveDev && ok && dev != rootDev {
			return filepath.SkipDir
		}
		if d.Name() == "projects" && holdsSessions(path) {
			found = append(found, path)
			return filepath.SkipDir
		}
		return nil
	})
	return found, err
}

func holdsSessions(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), "-") {
			continue
		}
		files, _ := os.ReadDir(filepath.Join(dir, e.Name()))
		for _, f := range files {
			if sessionFile.MatchString(f.Name()) {
				return true
			}
		}
	}
	return false
}
