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

// Account is a profile: a Claude config dir with its provider, default model and multiplexer.
type Account struct {
	Name     string `json:"name"`
	Label    string `json:"label,omitempty"`
	Dir      string `json:"dir,omitempty"`
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
	Mux      string `json:"mux,omitempty"`
	// RemoteControl starts interactive sessions with Claude's Remote Control.
	RemoteControl bool `json:"remoteControl,omitempty"`
	// Aliases is the old per-account form, read only; LoadConfig moves it to Config.Aliases.
	Aliases []string `json:"aliases,omitempty"`
}

type Config struct {
	Accounts  []Account  `json:"accounts"`
	Aliases   []Alias    `json:"aliases,omitempty"`
	Providers []Provider `json:"providers,omitempty"`
	Mux       string     `json:"mux,omitempty"`
	// Models maps short model names to the ids providers know, e.g. fable5 -> claude-fable-5-2.
	Models   map[string]string `json:"models,omitempty"`
	ShimDir  string            `json:"shimDir,omitempty"`
	Sessions SessionConfig     `json:"sessions,omitzero"`
	// tasks is the folder of task files, next to the config file.
	tasks string
	// muxFallback applies when neither the config nor the profile names a multiplexer.
	muxFallback string
}

// SessionConfig is read by the sessions command.
type SessionConfig struct {
	Model    ModelConfig `json:"model,omitzero"`
	Machines []Machine   `json:"machines,omitempty"`
	Stores   []string    `json:"stores,omitempty"`
	Ignore   []string    `json:"ignore,omitempty"`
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
	Name string `json:"name"`
	SSH  string `json:"ssh"`
	// RunAs is the user whose sessions these are, when ssh logs in as another one that may sudo.
	RunAs   string `json:"runAs,omitempty"`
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
	cfg := &Config{tasks: filepath.Join(filepath.Dir(path), "tasks")}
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
	for i, a := range cfg.Accounts {
		for _, n := range a.Aliases {
			cfg.Aliases = append(cfg.Aliases, Alias{Name: n, Profile: a.Name})
		}
		cfg.Accounts[i].Aliases = nil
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

// Resolve accepts a 1-based menu number, a profile name or an alias.
func (c *Config) Resolve(choice string) (*Account, error) {
	choice = strings.ToLower(strings.TrimSpace(choice))
	if n, err := strconv.Atoi(choice); err == nil && n >= 1 && n <= len(c.Accounts) {
		return &c.Accounts[n-1], nil
	}
	if al := c.alias(choice); al != nil {
		choice = al.Profile
	}
	if a := c.account(choice); a != nil {
		return a, nil
	}
	return nil, fmt.Errorf("no profile %q", choice)
}

func (c *Config) account(name string) *Account {
	i := slices.IndexFunc(c.Accounts, func(a Account) bool { return a.Name == name })
	if i < 0 {
		return nil
	}
	return &c.Accounts[i]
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
	for _, n := range c.Names() {
		if !validName.MatchString(n) {
			return fmt.Errorf("%q: names and aliases must start with a letter and use only lowercase letters, digits and _", n)
		}
		if seen[n] {
			return fmt.Errorf("%q is used more than once", n)
		}
		seen[n] = true
	}
	for _, a := range c.Accounts {
		if a.Dir != "" && !filepath.IsAbs(a.Dir) && a.Dir != "~" && !strings.HasPrefix(a.Dir, "~/") && !strings.HasPrefix(a.Dir, `~\`) {
			return fmt.Errorf("%s: dir %q must be absolute or start with ~", a.Name, a.Dir)
		}
	}
	return c.checkProfiles()
}

func (c *Config) Remove(choice string) error {
	a, err := c.Resolve(choice)
	if err != nil {
		return err
	}
	name := a.Name
	i := slices.IndexFunc(c.Accounts, func(x Account) bool { return x.Name == name })
	c.Accounts = slices.Delete(c.Accounts, i, i+1)
	c.Aliases = slices.DeleteFunc(c.Aliases, func(x Alias) bool { return x.Profile == name })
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
