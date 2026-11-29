package summary

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// Entry is a cached summary and the transcript state it describes.
type Entry struct {
	Size    int64     `json:"size"`
	ModTime time.Time `json:"modTime"`
	Created time.Time `json:"created"`
	Summary Summary   `json:"summary"`
}

// settle is how long a transcript must sit unchanged before a changed
// session is summarized again, so a live session is not redone every turn.
const settle = 10 * time.Minute

// Fresh reports whether the entry can stand for a transcript of this size
// and modification time.
func (e Entry) Fresh(size int64, mod, now time.Time) bool {
	if e.Size == size && e.ModTime.Equal(mod) {
		return true
	}
	return now.Sub(mod) < settle
}

// Cache keeps one JSON file per machine and session under Dir.
type Cache struct {
	Dir string
}

func (c Cache) path(machine, id string) string {
	return filepath.Join(c.Dir, machine, id+".json")
}

func (c Cache) Get(machine, id string) (Entry, bool) {
	b, err := os.ReadFile(c.path(machine, id))
	if err != nil {
		return Entry{}, false
	}
	var e Entry
	if json.Unmarshal(b, &e) != nil {
		return Entry{}, false
	}
	return e, true
}

func (c Cache) Put(machine, id string, e Entry) error {
	p := c.path(machine, id)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	return WriteFile(p, b)
}

// WriteFile replaces path with b atomically, through a temp file of its own
// so concurrent writers never share one.
func WriteFile(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}

// Drop forgets a session's summary.
func (c Cache) Drop(machine, id string) error {
	err := os.Remove(c.path(machine, id))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}
