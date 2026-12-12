// Package sessions finds Claude Code session transcripts, reads them and
// files them between projects, stores and machines.
package sessions

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Session is one transcript, identified by Machine and ID.
type Session struct {
	ID           string    `json:"id"`
	Machine      string    `json:"machine"`
	Store        string    `json:"store"`
	Accounts     []string  `json:"accounts,omitempty"`
	Owner        string    `json:"owner,omitempty"`
	Project      string    `json:"project"`
	Path         string    `json:"path"`
	Cwd          string    `json:"cwd"`
	Branch       string    `json:"branch,omitempty"`
	Entrypoint   string    `json:"entrypoint,omitempty"`
	Automated    bool      `json:"automated,omitempty"`
	Title        string    `json:"title,omitempty"`
	FirstPrompt  string    `json:"firstPrompt,omitempty"`
	LastPrompt   string    `json:"lastPrompt,omitempty"`
	Prompts      int       `json:"prompts"`
	Subagents    int       `json:"subagents"`
	Started      time.Time `json:"started"`
	LastPromptAt time.Time `json:"lastPromptAt"`
	LastReplyAt  time.Time `json:"lastReplyAt"`
	Ended        time.Time `json:"ended"`
	Live         *Live     `json:"live,omitempty"`
	Size         int64     `json:"size"`
	ModTime      time.Time `json:"modTime"`
}

// Key is unique across machines and stores. A session copied into a
// second store keeps its ID, so the ID alone is not enough.
func (s Session) Key() string { return s.Machine + ":" + s.Path }

// Name is the best short label for the session.
func (s Session) Name() string {
	if s.Title != "" {
		return s.Title
	}
	return clip(s.FirstPrompt, 80)
}

// ValidID reports whether id has the form Claude Code gives session ids.
func ValidID(id string) bool { return sessionFile.MatchString(id + ".jsonl") }

var sessionFile = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\.jsonl$`)

// ScanStore lists the sessions in a store. Entries in known whose size and
// modification time still match are reused without reading the file.
func ScanStore(st Store, known map[string]Session) ([]Session, error) {
	projects, err := os.ReadDir(st.Dir)
	if err != nil {
		return nil, err
	}
	var out []Session
	for _, p := range projects {
		if !p.IsDir() {
			continue
		}
		files, err := os.ReadDir(filepath.Join(st.Dir, p.Name()))
		if err != nil {
			continue
		}
		for _, f := range files {
			if f.IsDir() || !sessionFile.MatchString(f.Name()) {
				continue
			}
			path := filepath.Join(st.Dir, p.Name(), f.Name())
			s, err := statSession(st, p.Name(), path, known)
			if err != nil {
				continue
			}
			out = append(out, s)
		}
	}
	return out, nil
}

func statSession(st Store, project, path string, known map[string]Session) (Session, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return Session{}, err
	}
	if k, ok := known[path]; ok && k.Size == fi.Size() && k.ModTime.Equal(fi.ModTime()) {
		k.Accounts = st.Accounts
		return k, nil
	}
	s := Session{
		ID:       strings.TrimSuffix(filepath.Base(path), ".jsonl"),
		Store:    st.Dir,
		Accounts: st.Accounts,
		Project:  project,
		Path:     path,
		Size:     fi.Size(),
		ModTime:  fi.ModTime(),
	}
	if err := readMeta(&s); err != nil {
		return Session{}, err
	}
	s.Subagents = countSubagents(strings.TrimSuffix(path, ".jsonl"))
	return s, nil
}

type line struct {
	Type        string          `json:"type"`
	Cwd         string          `json:"cwd"`
	Entrypoint  string          `json:"entrypoint"`
	GitBranch   string          `json:"gitBranch"`
	Timestamp   time.Time       `json:"timestamp"`
	IsMeta      bool            `json:"isMeta"`
	IsSidechain bool            `json:"isSidechain"`
	AITitle     string          `json:"aiTitle"`
	CustomTitle string          `json:"customTitle"`
	AccountUUID string          `json:"accountUuid"`
	Message     json.RawMessage `json:"message"`
}

type message struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type block struct {
	Type  string          `json:"type"`
	Text  string          `json:"text"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

func readMeta(s *Session) error {
	custom := ""
	err := eachLine(s.Path, func(l line) {
		if !l.Timestamp.IsZero() {
			if s.Started.IsZero() {
				s.Started = l.Timestamp
			}
			s.Ended = l.Timestamp
		}
		if l.Cwd != "" {
			s.Cwd = l.Cwd
		}
		if l.GitBranch != "" {
			s.Branch = l.GitBranch
		}
		if l.Entrypoint != "" {
			s.Entrypoint = l.Entrypoint
		}
		switch l.Type {
		case "ai-title":
			s.Title = l.AITitle
		case "custom-title":
			custom = l.CustomTitle
		case "session-owner":
			s.Owner = l.AccountUUID
		case "user":
			if p := prompt(l); p != "" {
				if s.FirstPrompt == "" {
					s.FirstPrompt = clip(p, 300)
				}
				s.LastPrompt = clip(p, 300)
				s.LastPromptAt = l.Timestamp
				s.Prompts++
			}
		case "assistant":
			if !l.IsSidechain && bytes.Contains(l.Message, textBlock) {
				s.LastReplyAt = l.Timestamp
			}
		}
	})
	if custom != "" {
		s.Title = custom
	}
	s.Automated = strings.HasPrefix(s.Entrypoint, "sdk")
	s.Clean()
	return err
}

var textBlock = []byte(`"type":"text"`)

// prompt returns what the person typed in a user line, or "" for tool
// results, meta lines and command wrappers.
func prompt(l line) string {
	if l.IsMeta || l.IsSidechain || len(l.Message) == 0 {
		return ""
	}
	var m message
	if json.Unmarshal(l.Message, &m) != nil {
		return ""
	}
	var parts []string
	for _, b := range blocks(m.Content) {
		if b.Type == "text" {
			if t := cleanText(b.Text); t != "" {
				parts = append(parts, t)
			}
		}
	}
	return strings.Join(parts, "\n")
}

func blocks(content json.RawMessage) []block {
	var s string
	if json.Unmarshal(content, &s) == nil {
		return []block{{Type: "text", Text: s}}
	}
	var bs []block
	json.Unmarshal(content, &bs)
	return bs
}

var wrapper = regexp.MustCompile(`(?s)<(command-name|command-message|command-args|local-command-stdout|local-command-stderr|local-command-caveat|system-reminder|bash-input|bash-stdout|bash-stderr)>.*?</[a-z-]+>`)

func cleanText(t string) string {
	return strings.TrimSpace(wrapper.ReplaceAllString(t, ""))
}

const maxLine = 256 << 20

func eachLine(path string, fn func(line)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 1<<20)
	for {
		b, err := r.ReadBytes('\n')
		if len(b) > 0 && len(b) < maxLine {
			var l line
			if json.Unmarshal(b, &l) == nil {
				fn(l)
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func countSubagents(sidecar string) int {
	files, _ := filepath.Glob(filepath.Join(sidecar, "subagents", "*.jsonl"))
	return len(files)
}

// Printable drops control characters other than newline and tab, and
// invalid bytes, so text
// taken from a transcript cannot send escape sequences to a terminal.
func Printable(s string) string {
	return strings.Map(func(r rune) rune {
		if r == utf8.RuneError || r != '\n' && r != '\t' && unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

// Clean makes every field read from a transcript printable. Sessions
// listed by another machine go through it too.
func (s *Session) Clean() {
	for _, f := range []*string{&s.Title, &s.FirstPrompt, &s.LastPrompt, &s.Cwd, &s.Branch, &s.Entrypoint, &s.Project} {
		*f = Printable(*f)
	}
	for i := range s.Accounts {
		s.Accounts[i] = Printable(s.Accounts[i])
	}
	if s.Live != nil {
		live := *s.Live
		live.Status, live.Name = Printable(live.Status), Printable(live.Name)
		s.Live = &live
	}
}

// Plausible reports whether a session listed by another machine names a
// transcript the way a real one would: a valid id, a path ending in that
// id's file, and no control characters in its path or store.
func (s Session) Plausible() bool {
	return ValidID(s.ID) &&
		(strings.HasSuffix(s.Path, "/"+s.ID+".jsonl") || strings.HasSuffix(s.Path, `\`+s.ID+".jsonl")) &&
		Printable(s.Path) == s.Path && !strings.ContainsAny(s.Path, "\n\t") &&
		Printable(s.Store) == s.Store && !strings.ContainsAny(s.Store, "\n\t")
}

func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}
