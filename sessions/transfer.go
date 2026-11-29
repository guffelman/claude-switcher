package sessions

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Export writes a session and its subagent folder to w as a tar stream,
// with paths relative to the project dir.
func Export(s Session, w io.Writer) error {
	tw := tar.NewWriter(w)
	base := filepath.Dir(s.Path)
	if err := addFile(tw, base, s.Path); err != nil {
		return err
	}
	if _, err := os.Stat(sidecar(s.Path)); err == nil {
		err := filepath.WalkDir(sidecar(s.Path), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			return addFile(tw, base, path)
		})
		if err != nil {
			return err
		}
	}
	return tw.Close()
}

func addFile(tw *tar.Writer, base, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	hdr, err := tar.FileInfoHeader(fi, "")
	if err != nil {
		return err
	}
	rel, _ := filepath.Rel(base, path)
	hdr.Name = filepath.ToSlash(rel)
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	_, err = io.Copy(tw, f)
	return err
}

var entryName = regexp.MustCompile(`^[0-9a-f-]{36}(\.jsonl|/[^\\]+)$`)

// Import reads an Export stream into st, filed under cwd, and returns the
// session id. Transcripts recorded in fromCwd are rewritten to cwd. It
// refuses to overwrite a session that is already there.
func Import(r io.Reader, st Store, cwd, fromCwd string) (string, error) {
	if !filepath.IsAbs(cwd) {
		return "", fmt.Errorf("%q is not an absolute path", cwd)
	}
	fix := cwdFixer(fromCwd, cwd)
	dir := filepath.Join(st.Dir, ProjectDirName(cwd))
	tr := tar.NewReader(r)
	id := ""
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", err
		}
		name := hdr.Name
		if !entryName.MatchString(name) || strings.Contains(name, "..") {
			return "", fmt.Errorf("unexpected entry %q", name)
		}
		if strings.HasSuffix(name, ".jsonl") && !strings.Contains(name, "/") {
			id = strings.TrimSuffix(name, ".jsonl")
		}
		target := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return "", err
		}
		out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return "", err
		}
		if strings.HasSuffix(name, ".jsonl") {
			err = transcribe(out, tr, fix)
		} else {
			_, err = io.Copy(out, tr)
		}
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return "", err
		}
	}
	if id == "" {
		return "", errors.New("stream held no session transcript")
	}
	return id, nil
}
