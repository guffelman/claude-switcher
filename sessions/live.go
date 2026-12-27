package sessions

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Live describes a running Claude Code process that has a session open.
type Live struct {
	PID    int    `json:"pid"`
	Status string `json:"status"`
	Name   string `json:"name,omitempty"`
	Tmux   string `json:"tmux,omitempty"`
}

// LiveSessions reads the process records Claude Code keeps in each config
// dir's sessions/ folder and returns the ones whose process still runs,
// keyed by session id.
func LiveSessions(configDirs []string) map[string]Live {
	out := map[string]Live{}
	for _, p := range LiveProcesses(configDirs) {
		out[p.SessionID] = p.Live
	}
	return out
}

type LiveProcess struct {
	Live
	SessionID string
	Cwd       string
	Kind      string
	Started   time.Time
	// ConfigDir is the Claude config dir the process runs under.
	ConfigDir string
}

func LiveProcesses(configDirs []string) []LiveProcess {
	var out []LiveProcess
	for _, dir := range configDirs {
		files, _ := filepath.Glob(filepath.Join(dir, "sessions", "*.json"))
		for _, f := range files {
			var rec struct {
				Live
				SessionID string `json:"sessionId"`
				Cwd       string `json:"cwd"`
				Kind      string `json:"kind"`
				StartedAt int64  `json:"startedAt"`
			}
			b, err := os.ReadFile(f)
			if err != nil || json.Unmarshal(b, &rec) != nil || rec.SessionID == "" || rec.PID <= 0 {
				continue
			}
			if processAlive(rec.PID) {
				rec.Status, rec.Name = Printable(rec.Status), Printable(rec.Name)
				rec.Tmux, _, _ = strings.Cut(Printable(rec.Tmux), ":")
				out = append(out, LiveProcess{rec.Live, rec.SessionID, rec.Cwd, rec.Kind, time.UnixMilli(rec.StartedAt), dir})
			}
		}
	}
	return out
}

// Unprompted lists open interactive sessions that have no transcript yet,
// because nothing has been typed in them.
func Unprompted(processes []LiveProcess, listed map[string]bool, stores []Store) []Session {
	var out []Session
	for _, p := range processes {
		if listed[p.SessionID] || !ValidID(p.SessionID) || p.Cwd == "" || p.Kind != "" && p.Kind != "interactive" {
			continue
		}
		real, err := filepath.EvalSymlinks(filepath.Join(p.ConfigDir, "projects"))
		if err != nil {
			continue
		}
		i := slices.IndexFunc(stores, func(st Store) bool { return st.Dir == real })
		if i < 0 {
			continue
		}
		listed[p.SessionID] = true
		project := ProjectDirName(p.Cwd)
		live := p.Live
		s := Session{
			ID: p.SessionID, Store: real, Accounts: stores[i].Accounts, Project: project,
			Path: filepath.Join(real, project, p.SessionID+".jsonl"),
			Cwd:  p.Cwd, Title: "(nothing typed yet)", Started: p.Started, ModTime: p.Started, Live: &live,
		}
		s.Clean()
		out = append(out, s)
	}
	return out
}
