package main

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Alias is another name for a profile, optionally with its own default model.
type Alias struct {
	Name    string `json:"name"`
	Profile string `json:"profile"`
	Model   string `json:"model,omitempty"`
	// Args are options added to every launch of the alias, before the ones typed.
	Args []string `json:"args,omitempty"`
}

// Provider is the program a profile runs and the model server it talks to.
// API says how BaseURL and the model reach the program: "anthropic" sets the
// ANTHROPIC_* variables Claude Code reads, "openai" the OPENAI_* ones openclaude reads.
type Provider struct {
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
	// SkipPermissions runs Claude Code without permission prompts unless the launch is safe.
	SkipPermissions bool              `json:"skipPermissions,omitempty"`
	Env             map[string]string `json:"env,omitempty"`
}

// Profile is what a launch resolves to.
type Profile struct {
	Name     string
	Account  *Account
	Provider Provider
	Model    string
	Mux      string
	// Safe keeps Claude's permission prompts on a backend that skips them, for this launch.
	Safe bool
	// Args are the alias's own options; models are the config's short model names.
	Args   []string
	models map[string]string
	tasks  string
	// peers are every configured account, whose logins this one may share history with.
	peers []Account
	// MuxSet marks a multiplexer chosen for this launch, which outranks CLAUDE_SWITCHER_MUX.
	MuxSet        bool
	RemoteControl bool
}

const defaultProvider = "claude"

var builtinProviders = []Provider{
	{Name: "claude", Command: "claude"},
	{Name: "omlx", Command: "claude", API: "anthropic", BaseURL: "http://127.0.0.1:8000",
		Start: []string{"/Applications/oMLX.app/Contents/MacOS/omlx-cli", "start"}},
	{Name: "mlxvlm", Command: "claude", API: "anthropic", BaseURL: "http://127.0.0.1:8012", Context: 131072,
		Start: []string{"uvx", "--from", "mlx-vlm==0.8.4", "mlx_vlm.server", "--host", "127.0.0.1", "--port", "8012", "--model-dir", "~/.omlx/models"}},
	{Name: "openclaude", Command: "openclaude", API: "openai"},
}

var muxes = []string{"tmux", "zellij", "screen", "zmx", "none"}

var apis = []string{"", "anthropic", "openai"}

// Provider finds a backend by name; one in the config replaces a built-in of the same name.
func (c *Config) Provider(name string) (Provider, bool) {
	if name == "" {
		name = defaultProvider
	}
	for _, b := range c.Providers {
		if b.Name == name {
			return b, true
		}
	}
	for _, b := range builtinProviders {
		if b.Name == name {
			return b, true
		}
	}
	return Provider{}, false
}

func (c *Config) AllProviders() []Provider {
	all := make([]Provider, 0, len(builtinProviders)+len(c.Providers))
	for _, b := range builtinProviders {
		b, _ = c.Provider(b.Name)
		all = append(all, b)
	}
	for _, b := range c.Providers {
		if !slices.ContainsFunc(builtinProviders, func(x Provider) bool { return x.Name == b.Name }) {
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

// Profile resolves a menu number, profile name or alias into what to launch.
// The model is the alias's, else the profile's, else the provider's.
func (c *Config) Profile(choice string) (Profile, error) {
	choice = strings.ToLower(strings.TrimSpace(choice))
	a, err := c.Resolve(choice)
	if err != nil {
		return Profile{}, fmt.Errorf("no profile or alias %q%s", choice, c.suggest(choice))
	}
	b, ok := c.Provider(a.Provider)
	if !ok {
		return Profile{}, fmt.Errorf("%s: no provider %q", a.Name, a.Provider)
	}
	p := Profile{Name: a.Name, Account: a, Provider: b, Model: cmp.Or(a.Model, b.Model), Mux: cmp.Or(a.Mux, c.Mux, c.muxFallback, "none"), RemoteControl: a.RemoteControl, models: c.Models, tasks: c.tasks, peers: c.Accounts}
	if al := c.alias(choice); al != nil {
		p.Name = al.Name
		p.Model = cmp.Or(al.Model, p.Model)
		p.Args = al.Args
	}
	return p, nil
}

// withLaunchArgs puts the alias's options before the typed ones, applies
// --model and --safe from either (the typed ones win), and expands a short
// model name. It returns the arguments left for the program.
func (p Profile) withLaunchArgs(args []string) (Profile, []string, error) {
	o, rest := takeLaunchFlags(append(slices.Clone(p.Args), args...))
	p, err := o.apply(p)
	if err != nil {
		return p, nil, err
	}
	if full, ok := p.models[p.Model]; ok {
		p.Model = full
	}
	if o.task != nil {
		task, err := taskArgs(p.tasks, *o.task)
		if err != nil {
			return p, nil, err
		}
		rest = append(task, rest...)
	}
	return p, rest, nil
}

var validModelName = regexp.MustCompile(`^[a-z][a-z0-9._-]*$`)

func (c *Config) AddModelName(short, full string) error {
	if !validModelName.MatchString(short) {
		return fmt.Errorf("%q: model names start with a letter and use lowercase letters, digits, '.', '-' and '_'", short)
	}
	if old, ok := c.Models[short]; ok {
		return fmt.Errorf("model name %q already exists (%s); remove it first", short, old)
	}
	if strings.TrimSpace(full) == "" {
		return fmt.Errorf("model name %q needs a model id", short)
	}
	if c.Models == nil {
		c.Models = map[string]string{}
	}
	c.Models[short] = full
	return nil
}

func (c *Config) RemoveModelName(short string) error {
	if _, ok := c.Models[short]; !ok {
		best, dist := "", 3
		for n := range c.Models {
			if d := editDistance(short, n); d < dist {
				best, dist = n, d
			}
		}
		if best != "" {
			return fmt.Errorf("no model name %q; did you mean %q?", short, best)
		}
		return fmt.Errorf("no model name %q", short)
	}
	delete(c.Models, short)
	return nil
}

// modelLabel is the short name for a model id when there is one.
func (c *Config) modelLabel(id string) string {
	for short, full := range c.Models {
		if full == id {
			return short
		}
	}
	return shortModel(id)
}

func (c *Config) checkProfiles() error {
	if !slices.Contains(muxes, cmp.Or(c.Mux, "none")) {
		return fmt.Errorf("mux %q: use one of %s", c.Mux, strings.Join(muxes, ", "))
	}
	seen := map[string]bool{}
	for _, b := range c.Providers {
		if !validName.MatchString(b.Name) || seen[b.Name] {
			return fmt.Errorf("provider %q: names must be unique and use lowercase letters, digits and _", b.Name)
		}
		seen[b.Name] = true
		if !slices.Contains(apis, b.API) {
			return fmt.Errorf("provider %s: api %q must be anthropic or openai", b.Name, b.API)
		}
	}
	for _, a := range c.Accounts {
		if _, ok := c.Provider(a.Provider); !ok {
			return fmt.Errorf("profile %s: no provider %q", a.Name, a.Provider)
		}
		if a.Mux != "" && !slices.Contains(muxes, a.Mux) {
			return fmt.Errorf("profile %s: mux %q: use one of %s", a.Name, a.Mux, strings.Join(muxes, ", "))
		}
	}
	for n := range c.Models {
		if !validModelName.MatchString(n) {
			return fmt.Errorf("model name %q: use lowercase letters, digits, '.', '-' and '_'", n)
		}
	}
	for _, a := range c.Aliases {
		if c.account(a.Profile) == nil {
			return fmt.Errorf("alias %s: no profile %q", a.Name, a.Profile)
		}
	}
	return nil
}

func (c *Config) AddAlias(a Alias) error {
	if old := c.alias(a.Name); old != nil {
		return fmt.Errorf("alias %q already exists (%s); change it with: alias edit %s", a.Name, describe(*old), a.Name)
	}
	if c.account(a.Name) != nil {
		return fmt.Errorf("%q is a profile name; pick another alias", a.Name)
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
		return nil, fmt.Errorf("%q is a profile, not an alias; profiles are managed with add, edit and remove", name)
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
	s := "profile " + a.Profile
	if a.Model != "" {
		s += ", model " + a.Model
	}
	if len(a.Args) > 0 {
		s += ", options " + strings.Join(a.Args, " ")
	}
	return s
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
