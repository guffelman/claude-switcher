package sessions

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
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
}

func LiveProcesses(configDirs []string) []LiveProcess {
	var out []LiveProcess
	for _, dir := range configDirs {
		files, _ := filepath.Glob(filepath.Join(dir, "sessions", "*.json"))
		for _, f := range files {
			var rec struct {
				Live
				SessionID string `json:"sessionId"`
			}
			b, err := os.ReadFile(f)
			if err != nil || json.Unmarshal(b, &rec) != nil || rec.SessionID == "" || rec.PID <= 0 {
				continue
			}
			if processAlive(rec.PID) {
				rec.Status, rec.Name = Printable(rec.Status), Printable(rec.Name)
				rec.Tmux, _, _ = strings.Cut(Printable(rec.Tmux), ":")
				out = append(out, LiveProcess{rec.Live, rec.SessionID})
			}
		}
	}
	return out
}
