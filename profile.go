package main

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// Alias is a named launch profile: an account plus an optional backend, model and multiplexer.
type Alias struct {
	Name    string `json:"name"`
	Account string `json:"account,omitempty"`
	Backend string `json:"backend,omitempty"`
	Model   string `json:"model,omitempty"`
	Mux     string `json:"mux,omitempty"`
	// Safe keeps Claude's permission prompts on a backend that skips them.
	Safe bool `json:"safe,omitempty"`
}

// Backend is the program a profile runs and the model server it talks to.
// API says how BaseURL and the model reach the program: "anthropic" sets the
// ANTHROPIC_* variables Claude Code reads, "openai" the OPENAI_* ones openclaude reads.
type Backend struct {
	Name      string   `json:"name"`
	Command   string   `json:"command,omitempty"`
	API       string   `json:"api,omitempty"`
	BaseURL   string   `json:"baseURL,omitempty"`
	APIKeyEnv string   `json:"apiKeyEnv,omitempty"`
	Model     string   `json:"model,omitempty"`
	Context   int      `json:"context,omitempty"`
	Start     []string `json:"start,omitempty"`
	ConfigVar string   `json:"configVar,omitempty"`
	Args      []string `json:"args,omitempty"`
	// SkipPermissions runs Claude Code without permission prompts unless the profile is safe.
	SkipPermissions bool              `json:"skipPermissions,omitempty"`
	Env             map[string]string `json:"env,omitempty"`
}

// Profile is what a launch resolves to.
type Profile struct {
	Name    string
	Account *Account
	Backend Backend
	Model   string
	Mux     string
	Safe    bool
	// MuxSet marks a multiplexer chosen for this launch, which outranks CLAUDE_SWITCHER_MUX.
	MuxSet bool
}

const defaultBackend = "claude"

var builtinBackends = []Backend{
	{Name: "claude", Command: "claude"},
	{Name: "omlx", Command: "claude", API: "anthropic", BaseURL: "http://127.0.0.1:8000",
		Start: []string{"/Applications/oMLX.app/Contents/MacOS/omlx-cli", "start"}},
	{Name: "openclaude", Command: "openclaude", API: "openai"},
}

var muxes = []string{"tmux", "zellij", "screen", "none"}

var apis = []string{"", "anthropic", "openai"}

// Backend finds a backend by name; one in the config replaces a built-in of the same name.
func (c *Config) Backend(name string) (Backend, bool) {
	if name == "" {
		name = defaultBackend
	}
	for _, b := range c.Backends {
		if b.Name == name {
			return b, true
		}
	}
	for _, b := range builtinBackends {
		if b.Name == name {
			return b, true
		}
	}
	return Backend{}, false
}

func (c *Config) AllBackends() []Backend {
	all := make([]Backend, 0, len(builtinBackends)+len(c.Backends))
	for _, b := range builtinBackends {
		b, _ = c.Backend(b.Name)
		all = append(all, b)
	}
	for _, b := range c.Backends {
		if !slices.ContainsFunc(builtinBackends, func(x Backend) bool { return x.Name == b.Name }) {
			all = append(all, b)
		}
	}
	return all
}

// Names lists every account name and alias, each of which gets a <name>claude command.
func (c *Config) Names() []string {
	names := make([]string, 0, len(c.Accounts)+len(c.Aliases))
	for _, a := range c.Accounts {
		names = append(names, a.Name)
	}
	for _, a := range c.Aliases {
		names = append(names, a.Name)
	}
	return names
}

func (c *Config) alias(name string) *Alias {
	i := slices.IndexFunc(c.Aliases, func(a Alias) bool { return a.Name == name })
	if i < 0 {
		return nil
	}
	return &c.Aliases[i]
}

// Profile resolves a menu number, account name or alias into what to launch.
func (c *Config) Profile(choice string) (Profile, error) {
	choice = strings.ToLower(strings.TrimSpace(choice))
	al := c.alias(choice)
	if al == nil {
		a, err := c.Resolve(choice)
		if err != nil {
			return Profile{}, fmt.Errorf("no account or alias %q%s", choice, c.suggest(choice))
		}
		al = &Alias{Name: a.Name, Account: a.Name}
	}
	p := Profile{Name: al.Name, Model: al.Model, Mux: cmp.Or(al.Mux, c.Mux, "none"), Safe: al.Safe}
	if al.Account != "" {
		p.Account = c.account(al.Account)
	}
	b, ok := c.Backend(al.Backend)
	if !ok {
		return Profile{}, fmt.Errorf("%s: no backend %q", al.Name, al.Backend)
	}
	p.Backend = b
	if p.Model == "" {
		p.Model = b.Model
	}
	return p, nil
}

func (c *Config) checkProfiles() error {
	if !slices.Contains(muxes, cmp.Or(c.Mux, "none")) {
		return fmt.Errorf("mux %q: use one of %s", c.Mux, strings.Join(muxes, ", "))
	}
	seen := map[string]bool{}
	for _, b := range c.Backends {
		if !validName.MatchString(b.Name) || seen[b.Name] {
			return fmt.Errorf("backend %q: names must be unique and use lowercase letters, digits and _", b.Name)
		}
		seen[b.Name] = true
		if !slices.Contains(apis, b.API) {
			return fmt.Errorf("backend %s: api %q must be anthropic or openai", b.Name, b.API)
		}
	}
	for _, a := range c.Aliases {
		if a.Account == "" && a.Backend == "" {
			return fmt.Errorf("alias %s: needs an account or a backend", a.Name)
		}
		if a.Account != "" && c.account(a.Account) == nil {
			return fmt.Errorf("alias %s: no account %q", a.Name, a.Account)
		}
		if _, ok := c.Backend(a.Backend); !ok {
			return fmt.Errorf("alias %s: no backend %q", a.Name, a.Backend)
		}
		if a.Mux != "" && !slices.Contains(muxes, a.Mux) {
			return fmt.Errorf("alias %s: mux %q: use one of %s", a.Name, a.Mux, strings.Join(muxes, ", "))
		}
	}
	return nil
}

func (c *Config) AddAlias(a Alias) error {
	if old := c.alias(a.Name); old != nil {
		return fmt.Errorf("alias %q already exists (%s); change it with: alias edit %s", a.Name, describe(*old), a.Name)
	}
	if c.account(a.Name) != nil {
		return fmt.Errorf("%q is an account name; pick another alias", a.Name)
	}
	c.Aliases = append(c.Aliases, a)
	if err := c.check(); err != nil {
		c.Aliases = c.Aliases[:len(c.Aliases)-1]
		return err
	}
	return nil
}

// EditAlias applies change to a copy of the alias and keeps it only if the result is valid.
func (c *Config) EditAlias(name string, change func(*Alias)) error {
	a, err := c.existingAlias(name)
	if err != nil {
		return err
	}
	old := *a
	change(a)
	a.Name = old.Name
	if err := c.check(); err != nil {
		*a = old
		return err
	}
	return nil
}

func (c *Config) RemoveAlias(name string) error {
	if _, err := c.existingAlias(name); err != nil {
		return err
	}
	c.Aliases = slices.DeleteFunc(c.Aliases, func(a Alias) bool { return a.Name == name })
	return nil
}

func (c *Config) existingAlias(name string) (*Alias, error) {
	if a := c.alias(name); a != nil {
		return a, nil
	}
	if c.account(name) != nil {
		return nil, fmt.Errorf("%q is an account, not an alias; accounts are managed with add and remove", name)
	}
	return nil, fmt.Errorf("no alias %q%s", name, c.suggest(name))
}

func (c *Config) suggest(name string) string {
	best, dist := "", 3
	for _, a := range c.Aliases {
		if d := editDistance(name, a.Name); d < dist {
			best, dist = a.Name, d
		}
	}
	for _, a := range c.Accounts {
		if d := editDistance(name, a.Name); d < dist {
			best, dist = a.Name, d
		}
	}
	if best == "" {
		return ""
	}
	return fmt.Sprintf("; did you mean %q?", best)
}

func describe(a Alias) string {
	parts := []string{}
	if a.Account != "" {
		parts = append(parts, "account "+a.Account)
	}
	if a.Backend != "" {
		parts = append(parts, "backend "+a.Backend)
	}
	if a.Model != "" {
		parts = append(parts, "model "+a.Model)
	}
	if a.Mux != "" {
		parts = append(parts, "mux "+a.Mux)
	}
	if a.Safe {
		parts = append(parts, "safe")
	}
	return strings.Join(parts, ", ")
}

func editDistance(a, b string) int {
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(b)]
}
