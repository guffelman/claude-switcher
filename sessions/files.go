package sessions

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

// ProjectDirName is the folder name Claude Code files a working directory's
// sessions under: every character other than a letter or digit becomes '-'.
func ProjectDirName(cwd string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, cwd)
}

func sidecar(path string) string { return strings.TrimSuffix(path, ".jsonl") }

// Move re-files a session under cwd in the same store, so `claude --resume`
// finds it from that directory, and records cwd as its working directory.
func Move(s Session, cwd string) (Session, error) {
	if ProjectDirName(cwd) == s.Project {
		return s, fmt.Errorf("session is already filed under %s", cwd)
	}
	moved, err := CopyTo(s, Store{Dir: s.Store, Accounts: s.Accounts}, cwd)
	if err != nil {
		return s, err
	}
	if err := os.RemoveAll(sidecar(s.Path)); err != nil {
		return moved, fmt.Errorf("copied, but the old subagent folder remains: %w", err)
	}
	if err := os.Remove(s.Path); err != nil {
		return moved, fmt.Errorf("copied, but the old transcript remains: %w", err)
	}
	return moved, nil
}

// CopyTo copies a session and its subagent folder into another store, filed
// under cwd, with cwd recorded as its working directory.
func CopyTo(s Session, st Store, cwd string) (Session, error) {
	if !filepath.IsAbs(cwd) {
		return s, fmt.Errorf("%q is not an absolute path", cwd)
	}
	dst := filepath.Join(st.Dir, ProjectDirName(cwd), s.ID+".jsonl")
	if _, err := os.Stat(dst); err == nil {
		return s, fmt.Errorf("%s already exists", dst)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return s, err
	}
	fix := cwdFixer(s.Cwd, cwd)
	if err := copyFile(s.Path, dst, fix); err != nil {
		return s, err
	}
	if _, err := os.Stat(sidecar(s.Path)); err == nil {
		if err := copyTree(sidecar(s.Path), sidecar(dst), fix); err != nil {
			return s, err
		}
	}
	s.Store, s.Accounts, s.Project, s.Path, s.Cwd = st.Dir, st.Accounts, ProjectDirName(cwd), dst, cwd
	if fi, err := os.Stat(dst); err == nil {
		s.Size, s.ModTime = fi.Size(), fi.ModTime()
	}
	return s, nil
}

// cwdFixer returns a line rewriter that swaps the recorded working
// directory, or nil when it is unchanged. Only exact "cwd" values change.
func cwdFixer(from, to string) func([]byte) []byte {
	if from == "" || from == to {
		return nil
	}
	old, _ := json.Marshal(from)
	repl, _ := json.Marshal(to)
	key := []byte(`"cwd":`)
	oldField, newField := append(slices.Clone(key), old...), append(slices.Clone(key), repl...)
	return func(line []byte) []byte { return bytes.ReplaceAll(line, oldField, newField) }
}

// Trash moves a session and its subagent folder to the user's trash.
func Trash(s Session) error {
	paths := []string{s.Path}
	if _, err := os.Stat(sidecar(s.Path)); err == nil {
		paths = append(paths, sidecar(s.Path))
	}
	for _, p := range paths {
		if err := trash(p); err != nil {
			return fmt.Errorf("trashing %s: %w", p, err)
		}
	}
	return nil
}

func trash(path string) error {
	if p, err := exec.LookPath("trash"); err == nil && runtime.GOOS == "darwin" {
		return exec.Command(p, path).Run()
	}
	if p, err := exec.LookPath("gio"); err == nil {
		return exec.Command(p, "trash", path).Run()
	}
	dir, err := trashDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	name := fmt.Sprintf("%s-%d", filepath.Base(path), time.Now().UnixNano())
	return os.Rename(path, filepath.Join(dir, name))
}

func trashDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	switch runtime.GOOS {
	case "darwin":
		return filepath.Join(home, ".Trash"), nil
	case "windows":
		return "", errors.New("no trash on windows without a helper; delete the files by hand")
	}
	if d := os.Getenv("XDG_DATA_HOME"); d != "" {
		return filepath.Join(d, "Trash", "files"), nil
	}
	return filepath.Join(home, ".local", "share", "Trash", "files"), nil
}

func copyTree(src, dst string, fix func([]byte) []byte) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		if !strings.HasSuffix(path, ".jsonl") {
			return copyFile(path, target, nil)
		}
		return copyFile(path, target, fix)
	})
}

// copyFile copies src to a new file dst, passing each line through fix when set.
func copyFile(src, dst string, fix func([]byte) []byte) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	err = transcribe(out, in, fix)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(dst)
	}
	return err
}

func transcribe(w io.Writer, r io.Reader, fix func([]byte) []byte) error {
	if fix == nil {
		_, err := io.Copy(w, r)
		return err
	}
	br := bufio.NewReaderSize(r, 1<<20)
	bw := bufio.NewWriterSize(w, 1<<20)
	for {
		line, err := br.ReadBytes('\n')
		if _, werr := bw.Write(fix(line)); werr != nil {
			return werr
		}
		if errors.Is(err, io.EOF) {
			return bw.Flush()
		}
		if err != nil {
			return err
		}
	}
}
