package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

type Account struct {
	Name    string   `json:"name"`
	Label   string   `json:"label,omitempty"`
	Dir     string   `json:"dir,omitempty"`
	Aliases []string `json:"aliases,omitempty"`
}

type Config struct {
	Accounts []Account     `json:"accounts"`
	Sessions SessionConfig `json:"sessions,omitzero"`
}

// SessionConfig is read by the sessions command.
type SessionConfig struct {
	Model    ModelConfig `json:"model,omitzero"`
	Machines []Machine   `json:"machines,omitempty"`
	Stores   []string    `json:"stores,omitempty"`
}

// ModelConfig picks the summarizer. Provider is apple (default), openai or anthropic.
type ModelConfig struct {
	Provider  string `json:"provider,omitempty"`
	Model     string `json:"model,omitempty"`
	BaseURL   string `json:"baseURL,omitempty"`
	APIKeyEnv string `json:"apiKeyEnv,omitempty"`
	Chars     int    `json:"chars,omitempty"`
	Workers   int    `json:"workers,omitempty"`
}

// Machine is another computer reached over ssh that has claude-switcher installed.
type Machine struct {
	Name    string `json:"name"`
	SSH     string `json:"ssh"`
	Command string `json:"command,omitempty"`
}

// Names become shell function names, so they must be valid identifiers in
// every supported shell and can never be mistaken for a menu number.
var validName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

func configPath() (string, error) {
	if p := os.Getenv("CLAUDE_SWITCHER_CONFIG"); p != "" {
		return p, nil
	}
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" && runtime.GOOS == "windows" {
		var err error
		if dir, err = os.UserConfigDir(); err != nil {
			return "", err
		}
	}
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "claude-switcher", "accounts.json"), nil
}

func LoadConfig(path string) (*Config, error) {
	cfg := &Config{}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, cfg); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := cfg.check(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, nil
}

func (c *Config) Save(path string) error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o600)
}

// Resolve accepts a 1-based menu number, an account name or an alias.
func (c *Config) Resolve(choice string) (*Account, error) {
	choice = strings.ToLower(strings.TrimSpace(choice))
	if n, err := strconv.Atoi(choice); err == nil && n >= 1 && n <= len(c.Accounts) {
		return &c.Accounts[n-1], nil
	}
	for i, a := range c.Accounts {
		if a.Name == choice || slices.Contains(a.Aliases, choice) {
			return &c.Accounts[i], nil
		}
	}
	return nil, fmt.Errorf("no account %q", choice)
}

func (c *Config) Add(a Account) error {
	c.Accounts = append(c.Accounts, a)
	if err := c.check(); err != nil {
		c.Accounts = c.Accounts[:len(c.Accounts)-1]
		return err
	}
	return nil
}

func (c *Config) check() error {
	seen := map[string]bool{}
	for _, a := range c.Accounts {
		for _, n := range append([]string{a.Name}, a.Aliases...) {
			if !validName.MatchString(n) {
				return fmt.Errorf("%q: names and aliases must start with a letter and use only lowercase letters, digits and _", n)
			}
			if seen[n] {
				return fmt.Errorf("%q is used more than once", n)
			}
			seen[n] = true
		}
		if a.Dir != "" && !filepath.IsAbs(a.Dir) && a.Dir != "~" && !strings.HasPrefix(a.Dir, "~/") && !strings.HasPrefix(a.Dir, `~\`) {
			return fmt.Errorf("%s: dir %q must be absolute or start with ~", a.Name, a.Dir)
		}
	}
	return nil
}

func (c *Config) Remove(choice string) error {
	a, err := c.Resolve(choice)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(c.Accounts, func(x Account) bool { return x.Name == a.Name })
	c.Accounts = slices.Delete(c.Accounts, i, i+1)
	return nil
}

// ConfigDir is where Claude Code keeps this account's state. The standard
// ~/.claude dir means CLAUDE_CONFIG_DIR is left unset, because Claude then
// keeps its state file at ~/.claude.json instead of inside the dir.
func (a Account) ConfigDir(home string) string {
	if a.Dir == "" {
		return filepath.Join(home, ".claude-"+a.Name)
	}
	return expandHome(a.Dir, home)
}

func expandHome(p, home string) string {
	if p == "~" {
		return home
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		return filepath.Join(home, p[2:])
	}
	return filepath.Clean(p)
}

func standardDir(home string) string {
	return filepath.Join(home, ".claude")
}

func samePath(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}
