package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Login is what `claude auth status --json` reports for one config dir.
type Login struct {
	LoggedIn     bool       `json:"loggedIn"`
	AuthMethod   string     `json:"authMethod,omitempty"`
	Email        string     `json:"email,omitempty"`
	OrgName      string     `json:"orgName,omitempty"`
	Subscription string     `json:"subscriptionType,omitempty"`
	PlanTier     string     `json:"planTier,omitempty"`
	ExpiresAt    *time.Time `json:"loginExpiresAt,omitempty"`
	Checked      time.Time  `json:"checked,omitzero"`
	Err          string     `json:"error,omitempty"`
}

const (
	levelGood = iota
	levelWarn
	levelBad
)

func parseLogin(b []byte) (Login, error) {
	var l Login
	if err := json.Unmarshal(b, &l); err != nil {
		return Login{}, fmt.Errorf("unexpected auth status output: %.80s", strings.TrimSpace(string(b)))
	}
	return l, nil
}

func (l Login) Plan() string {
	return strings.ReplaceAll(cmp.Or(l.PlanTier, l.Subscription), "_", " ")
}

// State describes the login for people: whether it works and how long until it has to be renewed.
func (l Login) State(now time.Time) (string, int) {
	switch {
	case l.Err != "":
		return "unknown: " + l.Err, levelWarn
	case !l.LoggedIn:
		return "not logged in", levelBad
	case l.ExpiresAt == nil:
		return "no expiry", levelGood
	}
	left := l.ExpiresAt.Sub(now)
	if left <= 0 {
		return "expired " + span(-left) + " ago", levelBad
	}
	lvl := levelGood
	if left < 24*time.Hour {
		lvl = levelBad
	} else if left < 7*24*time.Hour {
		lvl = levelWarn
	}
	return "expires in " + span(left), lvl
}

func span(d time.Duration) string {
	d = d.Round(time.Minute)
	days, hours, mins := int(d/(24*time.Hour)), int(d%(24*time.Hour)/time.Hour), int(d%time.Hour/time.Minute)
	if days > 0 {
		return fmt.Sprintf("%dd %dh", days, hours)
	}
	return fmt.Sprintf("%dh %dm", hours, mins)
}

// authCommand runs `claude auth <args>` as the account, with the real claude
// binary rather than any multiplexer or backend.
func authCommand(a Account, home string, args ...string) (*exec.Cmd, error) {
	h := currentHost(home)
	path, err := commandPath("claude", h)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(path, append([]string{"auth"}, args...)...)
	cmd.Env = envFor(a, h.environ, home)
	return cmd, nil
}

func fetchLogin(a Account, home string) Login {
	cmd, err := authCommand(a, home, "status", "--json")
	if err != nil {
		return Login{Err: err.Error(), Checked: time.Now()}
	}
	out, err := cmd.Output()
	l, perr := parseLogin(out)
	if perr != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && !json.Valid(out) {
			perr = fmt.Errorf("auth status failed: %s", strings.TrimSpace(string(exit.Stderr)))
		}
		l = Login{Err: perr.Error()}
	}
	l.Checked = time.Now()
	return l
}

// fetchLogins asks Claude about every account at once; each probe takes about a second.
func fetchLogins(cfg *Config, home string) map[string]Login {
	var mu sync.Mutex
	var wg sync.WaitGroup
	logins := map[string]Login{}
	for _, a := range cfg.Accounts {
		wg.Go(func() {
			l := fetchLogin(a, home)
			mu.Lock()
			logins[a.Name] = l
			mu.Unlock()
		})
	}
	wg.Wait()
	return logins
}

func loginsPath() string {
	dir, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "claude-switcher", "logins.json")
}

func loadLogins(path string) map[string]Login {
	logins := map[string]Login{}
	if b, err := os.ReadFile(path); err == nil {
		json.Unmarshal(b, &logins)
	}
	return logins
}

func saveLogins(path string, logins map[string]Login) error {
	if path == "" {
		return nil
	}
	b, err := json.MarshalIndent(logins, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o600)
}
